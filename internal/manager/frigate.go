package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// The Frigate link (#15): with NETVUE_FRIGATE_URL, the bridge adds to Frigate
// the cameras the user chose ("link"), or takes on the Frigate camera already
// named after the stream or reading it ("adopt", such as one Home Assistant
// added under its own key), then keeps its name in Frigate
// (friendly_name). It never changes anything else in Frigate, never removes
// anything, and writes only after reading Frigate's configuration: its
// PUT /api/config/set merges without any conflict check (phase 77).
const (
	frigateURLEnv = "NETVUE_FRIGATE_URL"
	frigateLink   = "link"
	frigateAdopt  = "adopt"

	frigateOff         = "off"
	frigatePending     = "pending"
	frigateLinked      = "linked"
	frigateConflict    = "conflict"
	frigateUnavailable = "unavailable"
)

// frigateRetryDelay paces the retries while Frigate does not answer.
var frigateRetryDelay = time.Minute

// FrigateStatus is a camera's link to Frigate. Key, the camera's name in
// Frigate, is its stream name, or the adopted camera's: neither its address
// nor its name changes it. An adopted camera's key is "" until it is found.
type FrigateStatus struct {
	Mode  string `json:"mode"`
	Key   string `json:"key"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type frigateClient struct {
	url  string
	http *http.Client
	wake chan struct{}
}

func frigateFromEnv() (*frigateClient, error) {
	raw := os.Getenv(frigateURLEnv)
	if raw == "" {
		return nil, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("%s must be the URL of Frigate's internal API, such as http://127.0.0.1:5000", frigateURLEnv)
	}
	// shortcut: Frigate's internal port (5000) only, which needs no login; its
	// authenticated port (8971) answers 401. Add a login if Frigate must be
	// reached from another host.
	return &frigateClient{
		url:  strings.TrimRight(raw, "/"),
		http: &http.Client{Timeout: 10 * time.Second},
		wake: make(chan struct{}, 1),
	}, nil
}

// frigateRefused is Frigate's 4xx answer: sent again, the request would fail again.
type frigateRefused struct{ status int }

func (err frigateRefused) Error() string {
	return fmt.Sprintf("refused by Frigate (HTTP %d)", err.status)
}

func (client *frigateClient) call(ctx context.Context, method, path string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, client.url+"/api/"+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	// Frigate's nginx keeps its GET answers 5 s: the read after a write must be fresh.
	request.Header.Set("X-Cache-Bypass", "1")
	response, err := client.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 && response.StatusCode < 500 {
		return frigateRefused{response.StatusCode}
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s /api/%s: HTTP %d", method, path, response.StatusCode)
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(result)
}

// frigateConfig is the part of GET /api/config the link reads.
type frigateConfig struct {
	Cameras map[string]struct {
		FriendlyName string `json:"friendly_name"`
		FFmpeg       struct {
			Inputs []struct {
				Path string `json:"path"`
			} `json:"inputs"`
		} `json:"ffmpeg"`
	} `json:"cameras"`
	Go2RTC struct {
		Streams map[string]any `json:"streams"` // a source or a list of sources
	} `json:"go2rtc"`
}

// bridgePath is the path of a source on the bridge's RTSP port, whatever its
// host or options; "" for another source.
func bridgePath(source any) string {
	text, _ := source.(string)
	text, _, _ = strings.Cut(strings.TrimPrefix(text, "ffmpeg:"), "#")
	parsed, err := url.Parse(text)
	if err != nil || parsed.Scheme != "rtsp" || parsed.Port() != "8554" {
		return ""
	}
	return parsed.Path
}

func readsStream(stream string) func(source any) bool {
	return func(source any) bool {
		path := bridgePath(source)
		return path == "/"+stream || path == "/"+stream+subStreamSuffix
	}
}

// cameraReading names the Frigate camera that reads the bridge stream or its
// sub-stream; "" if none does.
func (config *frigateConfig) cameraReading(stream string) string {
	reads := readsStream(stream)
	for _, key := range slices.Sorted(maps.Keys(config.Cameras)) {
		for _, input := range config.Cameras[key].FFmpeg.Inputs {
			if reads(input.Path) {
				return key
			}
		}
	}
	return ""
}

// readerOf names the Frigate camera, or else the go2rtc stream, that reads the
// bridge stream or its sub-stream; "" if none does.
func (config *frigateConfig) readerOf(stream string) string {
	if key := config.cameraReading(stream); key != "" {
		return key
	}
	reads := readsStream(stream)
	for _, key := range slices.Sorted(maps.Keys(config.Go2RTC.Streams)) {
		sources, isList := config.Go2RTC.Streams[key].([]any)
		if !isList {
			sources = []any{config.Go2RTC.Streams[key]}
		}
		if slices.ContainsFunc(sources, reads) {
			return key
		}
	}
	return ""
}

// Objects Frigate tracks, and the camera's clock and logo, which Frigate would
// take for motion: as the integration's frigate_camera.
var (
	frigateObjects     = []string{"person", "car", "dog", "cat"}
	frigateMotionMasks = map[string]any{
		"timestamp": map[string]string{"friendly_name": "Timestamp", "coordinates": "0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13"},
		"logo":      map[string]string{"friendly_name": "Netvue logo", "coordinates": "0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13"},
	}
)

// frigateCamera is the configuration Frigate's "Add Camera" wizard would write:
// detection on the 640×360 sub-stream, recording of the main stream with sound.
func frigateCamera(name, stream, quality string, subStream bool) map[string]any {
	main := "rtsp://" + defaultRTSPAddress + "/" + stream
	inputs := []map[string]any{{"path": main, "roles": []string{"detect", "record"}}}
	switch {
	case quality == qualitySD:
		// One 360p session serves both paths: its sub-stream path does it all.
		inputs[0]["path"] = main + subStreamSuffix
	case subStream:
		inputs = []map[string]any{
			{"path": main + subStreamSuffix, "roles": []string{"detect"}},
			{"path": main, "roles": []string{"record"}},
		}
	}
	return map[string]any{
		"enabled":       true,
		"friendly_name": name,
		"ffmpeg": map[string]any{
			"inputs":      inputs,
			"output_args": map[string]string{"record": "preset-record-generic-audio-copy"},
		},
		// Frigate 0.18 leaves detection off unless asked.
		"detect":  map[string]any{"enabled": true, "width": 640, "height": 360, "fps": 5},
		"objects": map[string]any{"track": frigateObjects},
		"motion":  map[string]any{"mask": frigateMotionMasks},
	}
}

// frigateTarget is a camera to link, as it was when the pass began.
type frigateTarget struct {
	session           *cameraSession
	mode, key, stream string
	// name is the camera's name; written, the last name the bridge gave it in
	// Frigate, "" until the link is made: then the key is not the bridge's.
	name, written string
	quality       string
	subStream     bool
}

// plan decides, from Frigate's configuration, the camera's state and the one
// write it needs, if any. Problems are codes for Home Assistant and the page.
func (target *frigateTarget) plan(config *frigateConfig) (state, problem string, write map[string]any) {
	if target.key == "" {
		// Adopted: the camera named after the stream, or else the one reading it.
		if _, named := config.Cameras[target.stream]; named {
			target.key = target.stream
		} else if target.key = config.cameraReading(target.stream); target.key == "" {
			return frigateConflict, "not_in_frigate", nil
		}
	}
	camera, present := config.Cameras[target.key]
	if !present {
		_, streamNamed := config.Go2RTC.Streams[target.key]
		switch {
		case target.mode == frigateAdopt || target.written != "":
			// Removed from Frigate, a linked camera does not come back.
			return frigateConflict, "not_in_frigate", nil
		case streamNamed:
			return frigateConflict, "key_exists", nil
		}
		if reader := config.readerOf(target.key); reader != "" {
			return frigateConflict, "stream_in_use:" + reader, nil
		}
		return frigatePending, "", map[string]any{
			"requires_restart": 1,
			"update_topic":     "config/cameras/" + target.key + "/add",
			"config_data": map[string]any{"cameras": map[string]any{
				target.key: frigateCamera(target.name, target.stream, target.quality, target.subStream),
			}},
		}
	}
	switch {
	case target.mode == frigateLink && target.written == "":
		return frigateConflict, "key_exists", nil
	case camera.FriendlyName == target.name:
		return frigateLinked, "", nil
	case camera.FriendlyName != "" && camera.FriendlyName != target.written &&
		(target.mode != frigateAdopt || target.written != ""):
		// Adopting, the user chose to give the camera its name once.
		return frigateConflict, "renamed_in_frigate", nil
	}
	// friendly_name alone applies at once, without a restart; on an absent
	// camera Frigate would refuse it (400).
	return frigatePending, "", map[string]any{
		"requires_restart": 0,
		"config_data": map[string]any{"cameras": map[string]any{
			target.key: map[string]string{"friendly_name": target.name},
		}},
	}
}

// wakeFrigate asks the link's worker for a pass; passes asked meanwhile merge.
func (manager *Manager) wakeFrigate() {
	if manager.frigate != nil {
		select {
		case manager.frigate.wake <- struct{}{}:
		default:
		}
	}
}

// runFrigate is the link's only writer: one pass at each change, and every
// frigateRetryDelay while Frigate does not answer.
func (manager *Manager) runFrigate() {
	defer manager.wg.Done()
	var retry <-chan time.Time
	for {
		select {
		case <-manager.ctx.Done():
			return
		case <-manager.frigate.wake:
		case <-retry:
		}
		retry = nil
		if !manager.syncFrigate(manager.ctx) && manager.ctx.Err() == nil {
			retry = time.After(frigateRetryDelay)
		}
	}
}

// syncFrigate links the cameras that ask for it; false if Frigate did not answer.
func (manager *Manager) syncFrigate(ctx context.Context) bool {
	manager.mu.RLock()
	var targets []frigateTarget
	for _, session := range manager.cameras {
		if session.Frigate.Mode != "" {
			targets = append(targets, frigateTarget{
				session: session, mode: session.Frigate.Mode, key: session.Frigate.Key, stream: session.StreamName,
				name: session.frigateName(), written: session.frigateWritten, quality: session.Quality,
				subStream: manager.runSubStream != nil && session.Quality == qualityHD,
			})
		}
	}
	manager.mu.RUnlock()
	if len(targets) == 0 {
		return true
	}
	slices.SortFunc(targets, func(a, b frigateTarget) int { return strings.Compare(a.session.Host, b.session.Host) })
	client := manager.frigate
	var config frigateConfig
	if err := client.call(ctx, http.MethodGet, "config", nil, &config); err != nil {
		for _, target := range targets {
			manager.setFrigateState(target, frigateUnavailable, err.Error(), "")
		}
		return false
	}
	answered := true
	for i, target := range targets {
		key := target.key // as copied under manager.mu
		state, problem, write := target.plan(&config)
		if target.key != key {
			manager.setFrigateKey(target)
		}
		written := ""
		if write != nil {
			if err := client.call(ctx, http.MethodPut, "config/set", write, nil); err != nil {
				var refused frigateRefused
				if errors.As(err, &refused) {
					manager.setFrigateState(target, frigateConflict, err.Error(), "")
				} else {
					manager.setFrigateState(target, frigateUnavailable, err.Error(), "")
					answered = false
				}
				continue
			}
			written, target.written = target.name, target.name
			slog.Info("Camera linked to Frigate", "camera", target.session.Host, "key", target.key)
			// Read back: the next cameras start from it too.
			config = frigateConfig{}
			if err := client.call(ctx, http.MethodGet, "config", nil, &config); err != nil {
				// Without it, the next cameras' collision checks would see nothing:
				// the pass stops.
				manager.setFrigateState(target, frigateUnavailable, err.Error(), written)
				for _, rest := range targets[i+1:] {
					manager.setFrigateState(rest, frigateUnavailable, err.Error(), "")
				}
				return false
			}
			if state, problem, write = target.plan(&config); write != nil {
				state, problem = frigateConflict, "not_applied"
			}
		} else if state == frigateLinked && target.written != target.name {
			// Adopted under the bridge's name already: that name is now the bridge's.
			written = target.name
		}
		manager.setFrigateState(target, state, problem, written)
	}
	return answered
}

// setFrigateState records a pass's result, unless the camera was removed or
// unlinked meanwhile; written, if any, is the name the bridge gave it in Frigate.
func (manager *Manager) setFrigateState(target frigateTarget, state, problem, written string) {
	manager.mu.Lock()
	session := target.session
	current := manager.cameras[session.Host] == session && session.Frigate.Mode != "" && !manager.closed
	// Changed meanwhile, the camera waits for the next pass.
	unchanged := current && session.Frigate.Mode == target.mode && session.Frigate.Key == target.key
	if unchanged && written != "" {
		session.frigateWritten = written
	}
	reported := session.Frigate.State == state && session.Frigate.Error == problem
	if unchanged && session.frigateName() == target.name {
		session.Frigate.State, session.Frigate.Error = state, problem
	}
	manager.mu.Unlock()
	if unchanged && written != "" {
		manager.saveCameras()
	}
	if current && state != frigateLinked && !reported {
		slog.Warn("Camera not linked to Frigate", "camera", session.Host, "key", target.key,
			"state", state, "error", problem)
	}
}

// setFrigateKey records the key an adopted camera was found under, unless the
// camera changed meanwhile.
func (manager *Manager) setFrigateKey(target frigateTarget) {
	manager.mu.Lock()
	session := target.session
	current := manager.cameras[session.Host] == session && session.Frigate.Mode == target.mode &&
		session.Frigate.Key == "" && !manager.closed
	if current {
		session.Frigate.Key = target.key
	}
	manager.mu.Unlock()
	if current {
		manager.saveCameras()
	}
}

// frigateName is the camera's name in Frigate.
func (session *cameraSession) frigateName() string {
	if session.Name != "" {
		return session.Name
	}
	return session.StreamName
}

// setFrigateModeLocked applies a camera's link mode and asks for a pass; ""
// forgets the link, without removing anything from Frigate. key is the key
// found earlier for this mode, if any.
func (manager *Manager) setFrigateModeLocked(session *cameraSession, mode, key string) {
	if key == "" && mode == frigateLink {
		key = session.StreamName
	}
	session.Frigate.Mode, session.Frigate.Key, session.Frigate.Error = mode, key, ""
	switch {
	case mode == "":
		session.Frigate.State, session.frigateWritten = frigateOff, ""
	case manager.frigate == nil:
		session.Frigate.State, session.Frigate.Error = frigateOff, frigateURLEnv+" is not set"
	default:
		session.Frigate.State = frigatePending
		manager.wakeFrigate()
	}
}
