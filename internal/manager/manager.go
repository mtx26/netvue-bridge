package manager

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

const (
	// Without an RTSP server (tests of the session logic), the default port.
	defaultRTSPPort = 8554
	// The SD sub-stream of a camera is published on <stream name>_sd.
	subStreamSuffix = "_sd"
	qualityHD       = "hd"
	qualitySD       = "sd"
	// NETVUE_SUB_STREAM=0 keeps one session per camera.
	subStreamEnv = "NETVUE_SUB_STREAM"
	// NETVUE_CAMERAS_FILE keeps the cameras across bridge restarts.
	camerasFileEnv = "NETVUE_CAMERAS_FILE"
)

// A camera's state, the same in the API, the web page and Home Assistant
// (docs/bridge.md); stopped and asleep are lifecycles too.
const (
	stateLive         = "live"
	stateDegraded     = "degraded"
	stateReconnecting = "reconnecting"
	stateUnavailable  = "unavailable"
	stateAsleep       = "asleep"
	stateStopped      = "stopped"
)

// The lifecycle of a camera's session, besides stopped and asleep.
const (
	stateSupervising = "supervising"
	stateStopping    = "stopping"
	stateFailed      = "failed"
)

// causeInvalidSettings is the cause of a camera kept unrestored (keepUnrestored).
const causeInvalidSettings = "invalid_settings"

var (
	ErrInvalidCamera  = errors.New("invalid camera configuration")
	ErrCameraConflict = errors.New("camera or stream already exists")
	ErrCameraNotFound = errors.New("camera not found")
	ErrManagerClosed  = errors.New("camera manager is shutting down")
)

type Camera struct {
	Host       string `json:"host"`
	StreamName string `json:"stream_name"`
	RTSPURL    string `json:"rtsp_url"`
	// Quality is qualityHD, or qualitySD for a weak link: one SD session then
	// serves the main stream and the sub-stream, in 360p.
	Quality string `json:"quality"`
	// State is one of the states above; Cause, a SessionCause or
	// causeInvalidSettings, and Error, its text, come with stateUnavailable.
	State          string                    `json:"state"`
	Cause          string                    `json:"cause,omitempty"`
	Error          string                    `json:"error,omitempty"`
	ConnectionPort int                       `json:"connection_port,omitempty"`
	Metadata       *netvue.DiscoveryMetadata `json:"metadata,omitempty"`
	Health         *CameraHealth             `json:"health,omitempty"`
	// SubStream is the SD stream Frigate detects on; absent when disabled or
	// when the main stream is SD.
	SubStream *SubStreamStatus `json:"sub_stream,omitempty"`
	// Name, given by the user, is the camera's name; "" for its stream name.
	Name string `json:"name,omitempty"`
	// Connection is "relay" for a camera reached through the Netvue cloud's
	// relay, absent for one on the LAN.
	Connection string `json:"connection,omitempty"`
	// RelayQuality is qualityHD or qualitySD: the one quality of the camera's
	// streams while it goes through the relay.
	RelayQuality string `json:"relay_quality"`
	// Cloud is what the Netvue account last read; absent without an account
	// or when the account does not have the camera.
	Cloud *CameraCloud `json:"cloud,omitempty"`
}

// SubStreamStatus: reconnecting until the first frame, live while frames
// arrive, unavailable otherwise, asleep or stopped as the camera.
type SubStreamStatus struct {
	State       string     `json:"state"`
	LastFrameAt *time.Time `json:"last_frame_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

type CameraHealth struct {
	LastFrameAt *time.Time `json:"last_frame_at,omitempty"`
	// FrameRate is the published cadence; under 3 the camera is likely
	// sending keyframes only.
	FrameRate         float64 `json:"frame_rate"`
	BitrateKbps       float64 `json:"bitrate_kbps"`
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	ReconnectionCount uint64  `json:"reconnection_count"`
	DowntimeSeconds   float64 `json:"downtime_seconds"`
	LastError         string  `json:"last_error,omitempty"`
}

type cameraSession struct {
	Camera
	// lifecycle is stateSupervising, stateStopping, stateStopped, stateFailed or
	// stateAsleep; failure is the text of a failed one.
	lifecycle, failure string
	// operation serializes lifecycle operations (see lockOperation).
	operation chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}
	talkback  *netvue.LiveTalkback
	// fromLAN marks a relay camera that the bridge moved there from its
	// address: it is looked for on the LAN again at the reconnections' pace.
	fromLAN bool
	// lastSleepCheck is when checkAsleep last looked for a sleep.
	lastSleepCheck time.Time
	health         *cameraHealth
	subStream      *subStreamHealth
	// logName, set by setName, names the camera in the logs; read without the lock.
	logName atomic.Pointer[string]
}

// setName also renames the camera in the logs of its running session.
func (session *cameraSession) setName(name string) {
	session.Name = name
	logName := cmp.Or(name, session.StreamName)
	session.logName.Store(&logName)
}

// log names the camera's messages: its current name, then its address.
func (session *cameraSession) log() *slog.Logger {
	return slog.New(cameraLogHandler{handler: slog.Default().Handler(), session: session}).With("host", session.Host)
}

// cameraLogHandler writes the camera's name, as it is when the message is
// written, before the other attributes: slog fixes those given to With, and a
// rename keeps the session.
type cameraLogHandler struct {
	handler slog.Handler
	session *cameraSession
	attrs   []slog.Attr // given to With, written after the name
}

func (h cameraLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.handler.Enabled(ctx, level)
}

func (h cameraLogHandler) Handle(ctx context.Context, record slog.Record) error {
	named := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	named.AddAttrs(slog.String("camera", *h.session.logName.Load()))
	named.AddAttrs(h.attrs...)
	record.Attrs(func(attr slog.Attr) bool {
		named.AddAttrs(attr)
		return true
	})
	return h.handler.Handle(ctx, named)
}

func (h cameraLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrs = append(slices.Clip(h.attrs), attrs...)
	return h
}

// WithGroup puts the name in the group too; the bridge uses no groups.
func (h cameraLogHandler) WithGroup(name string) slog.Handler {
	return cameraLogHandler{handler: h.handler.WithAttrs(h.attrs).WithGroup(name), session: h.session}
}

// lockOperation waits for the camera's other lifecycle operations, or for ctx.
// Recheck manager.cameras afterwards: the camera may have been deleted meanwhile.
func (session *cameraSession) lockOperation(ctx context.Context) error {
	select {
	case session.operation <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		session.unlockOperation()
		return err
	}
	return nil
}

func (session *cameraSession) unlockOperation() { <-session.operation }

type subStreamHealth struct {
	lastFrame time.Time
	lastError string
}

// cameraHealth follows a supervised session: its state is stateReconnecting,
// stateUnavailable or stateLive (snapshot tells degraded apart).
type cameraHealth struct {
	state         string
	lastFrame     time.Time
	frameRate     float64
	bitrateKbps   float64
	width, height int
	downSince     time.Time
	downtime      time.Duration
	reconnections uint64
	// published: a frame since the start or the last failure. A session that
	// ends without one unpublishes its path (netvue.runSession).
	published bool
	lastError string
	lastCause string
	// sleepCheck is the cloud check under way since the video was lost
	// (checkAsleep), nil when none.
	sleepCheck *sleepCheck
}

// sleepCheck holds the reconnection count at the loss: one more is a failed
// retry, shown unavailable once the check finds no sleep.
type sleepCheck struct{ reconnections uint64 }

func (session *cameraSession) snapshot(now time.Time, staleAfter time.Duration) Camera {
	camera := session.Camera
	if _, relay := relaySerial(session.Host); relay {
		camera.Connection = connectionRelay
	}
	health := session.health
	switch session.lifecycle {
	case stateStopped, stateAsleep:
		camera.State = session.lifecycle
	case stateStopping:
		camera.State = stateReconnecting
	case stateFailed:
		camera.State, camera.Cause, camera.Error = stateUnavailable, health.lastCause, session.failure
	default:
		camera.State = health.state
		if camera.State == stateUnavailable {
			camera.Cause, camera.Error = health.lastCause, health.lastError
		}
	}
	live := camera.State == stateLive
	if live && now.Sub(health.lastFrame) >= staleAfter {
		camera.State, live = stateDegraded, false
	}
	if sub := session.subStream; sub != nil {
		status := &SubStreamStatus{State: stateUnavailable, Error: sub.lastError}
		if !sub.lastFrame.IsZero() {
			lastFrame := sub.lastFrame
			status.LastFrameAt = &lastFrame
		}
		switch {
		case session.lifecycle == stateStopped || session.lifecycle == stateAsleep:
			status.State = session.lifecycle
		case session.lifecycle != stateSupervising:
		case !sub.lastFrame.IsZero() && now.Sub(sub.lastFrame) < staleAfter:
			status.State = stateLive
		case sub.lastFrame.IsZero() && sub.lastError == "":
			status.State = stateReconnecting
		}
		camera.SubStream = status
	}
	result := &CameraHealth{
		ReconnectionCount: health.reconnections, DowntimeSeconds: health.downtime.Seconds(), LastError: health.lastError,
	}
	if !health.lastFrame.IsZero() {
		lastFrame := health.lastFrame
		result.LastFrameAt = &lastFrame
	}
	if live {
		result.FrameRate, result.BitrateKbps = health.frameRate, health.bitrateKbps
		result.Width, result.Height = health.width, health.height
	} else if camera.State == stateDegraded {
		result.DowntimeSeconds = now.Sub(health.lastFrame).Seconds()
	}
	if !health.downSince.IsZero() {
		result.DowntimeSeconds = now.Sub(health.downSince).Seconds()
	}
	camera.Health = result
	return camera
}

func (manager *Manager) observeSession(session *cameraSession, done chan struct{}, event netvue.SessionEvent) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.cameras[session.Host] != session || session.done != done ||
		session.lifecycle != stateSupervising {
		return
	}
	health := session.health
	if event.Error != "" {
		health.lastError, health.lastCause = event.Error, event.Cause
		health.frameRate, health.bitrateKbps = 0, 0
		health.reconnections++
		// The path stays published after a session that published (#96).
		health.state = stateUnavailable
		if health.published {
			health.state = stateReconnecting
			manager.checkAsleep(session, done)
		} else if health.sleepCheck != nil {
			// A sleep schedule raises no problem while the cloud is read (#141).
			health.state = stateReconnecting
		}
		health.published = false
		if health.downSince.IsZero() {
			health.downSince = time.Now()
			if !health.lastFrame.IsZero() {
				health.downSince = health.lastFrame
			}
		}
		return
	}
	if event.FrameAt.IsZero() {
		return
	}
	if health.downSince.IsZero() && !health.lastFrame.IsZero() &&
		event.FrameAt.Sub(health.lastFrame) >= manager.settings.staleAfter {
		health.downSince = health.lastFrame
	}
	if !health.downSince.IsZero() {
		health.downtime = event.FrameAt.Sub(health.downSince)
		session.log().Info("Camera video resumed", "downtime", health.downtime.Round(100*time.Millisecond))
		health.downSince = time.Time{}
	}
	health.state, health.published, health.sleepCheck = stateLive, true, nil
	health.lastFrame = event.FrameAt
	if event.FrameRate > 0 {
		health.frameRate, health.bitrateKbps = event.FrameRate, event.BitrateKbps
	}
	if event.Width > 0 {
		health.width, health.height = event.Width, event.Height
	}
}

func (manager *Manager) observeSubStream(session *cameraSession, done chan struct{}, event netvue.SessionEvent) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.cameras[session.Host] != session || session.done != done || session.subStream == nil {
		return
	}
	if event.Error != "" {
		session.subStream.lastError = event.Error
	} else if !event.FrameAt.IsZero() {
		session.subStream.lastFrame, session.subStream.lastError = event.FrameAt, ""
	}
}

type Manager struct {
	mu          sync.RWMutex
	discoveryMu sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	source      string
	runSession  func(
		context.Context, string, string, string, string, *netvue.LiveTalkback, *slog.Logger, func(netvue.SessionEvent),
	) error
	runSubStream func(context.Context, string, string, string, *slog.Logger, func(netvue.SessionEvent)) error
	// runRelay is runSession for a relay camera, by its serial.
	runRelay func(
		context.Context, string, string, string, *netvue.LiveTalkback, *slog.Logger, func(netvue.SessionEvent),
	) error
	// ignored are the upper-case serials of the cameras deleted from the
	// bridge (ignoredFile).
	// followMu runs one followAccounts at a time.
	followMu  sync.Mutex
	ignoredMu sync.Mutex
	ignored   map[string]bool
	// lastLANAdding is when the cameras found on the network were last added
	// by themselves; under ignoredMu. It starts at the bridge's start: a
	// bridge that lost its data first lets Home Assistant give its cameras
	// back, with their streams, names and qualities.
	lastLANAdding time.Time
	// relayRoots and relayName check the relay's certificate; nil and empty
	// for the system's authorities and Netvue's domain.
	relayRoots  *x509.CertPool
	relayName   string
	ffmpegPath  func() (string, error)
	liveViewers chan struct{} // web live views, each an FFmpeg process
	stills      chan struct{} // the web page's still images, taken one at a time
	discoverLAN func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error)
	// discoverCamera asks one camera (netvue.DiscoverCamera).
	discoverCamera func(ctx context.Context, source, host string) (netvue.DiscoveryResult, error)
	discovered     map[string]netvue.DiscoveryResult
	// setupFound is the camera of the last setup search; one search runs at a
	// time (discoveryMu).
	setupFound netvue.DiscoveryResult
	// setupWait bounds a setup search: 120 s, as the app on Wi-Fi.
	setupWait time.Duration
	// setupBindWait bounds a binding, its retries and its time zone: 50 s,
	// under Home Assistant's 60 s.
	setupBindWait time.Duration
	// labelMu reads one label photo at a time, its body included.
	labelMu     sync.Mutex
	cameras     map[string]*cameraSession
	camerasFile string
	// rtspPort is where readers find the streams on the loopback.
	rtspPort int
	settings settings
	// instanceID identifies the bridge (loadInstanceID); random without a
	// cameras file, as the cameras are then forgotten at each restart.
	instanceID    string
	saveMu        sync.Mutex
	closed        bool
	closeOnce     sync.Once
	closeComplete chan struct{}
	wg            sync.WaitGroup
	// cloudEndpoints and cloudHTTP reach the Netvue cloud; tests use a fake.
	cloudEndpoints cloud.Endpoints
	cloudHTTP      *http.Client
	// cloudLogin bounds the check of a new account below Home Assistant's 30 s,
	// so that a slow cloud is not taken for an unreachable bridge.
	cloudLogin time.Duration
	// signUpSettle is the app's wait between a sign-up and the first login
	// (APK, Register2Presenter).
	signUpSettle time.Duration
	// cloudReadBack are the waits between the reads that follow a setting
	// write, until the camera shows the value.
	cloudReadBack []time.Duration
	// wakeWait bounds the wait for the first frame after a wake, within the
	// write's own bound.
	wakeWait time.Duration
	// cloudFollow is the wait between reads while a firmware update runs.
	cloudFollow time.Duration
	// asleepReads are the times, from a camera's loss, of the cloud reads
	// that look for a sleep the bridge did not set (checkAsleep). Real,
	// 2026-12-23: the cloud showed a scheduled sleep within 2 s of the loss,
	// and the read at the loss found it (#141); the later reads are a margin.
	asleepReads []time.Duration
	// asleepSearch is the wait between the searches of an asleep camera
	// (searchWhileAsleep).
	asleepSearch time.Duration
	cloud        cloudState
}

// New serves the camera streams on rtsp, the bridge's RTSP server.
func New(ctx context.Context, source string, rtsp *netvue.RTSPServer) (*Manager, error) {
	settings, err := readSettings()
	if err != nil {
		return nil, err
	}
	netvue.AllowNonPrivateIPv4(settings.allowNonPrivate)
	manager, err := newManager(ctx, source)
	if err == nil {
		manager.rtspPort, manager.settings = rtsp.Port(), settings
		manager.liveViewers = make(chan struct{}, settings.webViewers)
		output := func(log *slog.Logger, rtspURL string) netvue.RTSPOutput {
			path := "/" + strings.TrimPrefix(rtspURL, manager.streamURL(""))
			return netvue.RTSPOutput{
				Server: rtsp, Path: path, Log: log.With("stream", path),
				VideoSilence: settings.videoSilence, RetryMaxDelay: settings.retryMaxDelay,
			}
		}
		// mainOutput is the output of a camera's main stream, its microphone and
		// the level of its quality; the caller calls the function it returns.
		mainOutput := func(ctx context.Context, log *slog.Logger, rtspURL, quality string, live *netvue.LiveTalkback,
		) (netvue.RTSPOutput, int, func()) {
			main := output(log, rtspURL)
			talk := manager.newBackchannelTalk(ctx, live, main.Log)
			main.Backchannel = talk.deliver
			level := netvue.QualityHD
			if quality == qualitySD {
				level, main.Alias = netvue.QualitySD, main.Path+subStreamSuffix
			}
			return main, level, talk.close
		}
		manager.runSession = func(
			ctx context.Context,
			source, target, rtspURL, quality string,
			live *netvue.LiveTalkback,
			log *slog.Logger,
			observe func(netvue.SessionEvent),
		) error {
			main, level, done := mainOutput(ctx, log, rtspURL, quality, live)
			defer done()
			return netvue.RunContinuousObserved(
				ctx, source, target, main, live, manager.updateDiscoveryMetadata, observe, level,
			)
		}
		manager.runRelay = func(
			ctx context.Context,
			serial, rtspURL, quality string,
			live *netvue.LiveTalkback,
			log *slog.Logger,
			observe func(netvue.SessionEvent),
		) error {
			main, level, done := mainOutput(ctx, log, rtspURL, quality, live)
			defer done()
			// One relay session for the camera (Real): it serves the SD
			// stream's path too, whatever its quality.
			main.Alias = main.Path + subStreamSuffix
			relay := netvue.Relay{Roots: manager.relayRoots, CertificateName: manager.relayName, Ticket: func(ctx context.Context) (netvue.RelayTicket, error) {
				return manager.relayTicket(ctx, serial)
			}}
			return netvue.RunRelayObserved(ctx, relay, main, live, observe, level)
		}
		// A second camera session: its encoder is independent (phase 71).
		if os.Getenv(subStreamEnv) != "0" {
			manager.runSubStream = func(
				ctx context.Context, source, target, rtspURL string, log *slog.Logger, observe func(netvue.SessionEvent),
			) error {
				return netvue.RunSubStream(ctx, source, target, output(log, rtspURL), observe)
			}
		}
		manager.camerasFile = os.Getenv(camerasFileEnv)
	}
	return manager, err
}

// newBackchannelTalk sends the backchannel microphone to the camera's talkback.
func (manager *Manager) newBackchannelTalk(
	ctx context.Context, live *netvue.LiveTalkback, log *slog.Logger,
) *backchannelTalk {
	// Speeches are sequential: each one sets the encoder before converting.
	var ffmpeg string
	return newBackchannelTalk(ctx, log, manager.settings.talkMax,
		func(ctx context.Context) (talkSink, error) {
			path, err := manager.ffmpeg()
			if err != nil {
				return nil, fmt.Errorf("audio encoder unavailable: %w", err)
			}
			ffmpeg = path
			return live.Open(ctx)
		},
		func(ctx context.Context, source rtpAudioReader, sink talkSink) error {
			return transcodeOpusToAAC(ctx, ffmpeg, source, sink, log)
		})
}

func newManager(ctx context.Context, source string) (*Manager, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: missing context", ErrInvalidCamera)
	}
	sourceIP := net.ParseIP(source)
	if sourceIP == nil || sourceIP.To4() == nil {
		return nil, fmt.Errorf("%w: source address must be IPv4", ErrInvalidCamera)
	}
	if err := netvue.ValidateLANIPv4(sourceIP.String()); err != nil {
		return nil, fmt.Errorf("%w: invalid source address: %v", ErrInvalidCamera, err)
	}
	source = sourceIP.To4().String()

	managerCtx, cancel := context.WithCancel(ctx)
	manager := &Manager{
		rtspPort:       defaultRTSPPort,
		settings:       defaultSettings,
		ctx:            managerCtx,
		cancel:         cancel,
		source:         source,
		discoverLAN:    netvue.DiscoverLANMetadata,
		discoverCamera: netvue.DiscoverCamera,
		discovered:     make(map[string]netvue.DiscoveryResult),
		cameras:        make(map[string]*cameraSession),
		closeComplete:  make(chan struct{}),
		liveViewers:    make(chan struct{}, defaultSettings.webViewers),
		stills:         make(chan struct{}, 1),
		instanceID:     randomHex(16),
		lastLANAdding:  time.Now(),
		// The camera list takes up to 60 s (APK).
		cloudEndpoints: cloud.ProductionEndpoints,
		cloudHTTP:      &http.Client{Timeout: time.Minute},
		cloudLogin:     25 * time.Second,
		signUpSettle:   time.Second,
		cloudReadBack:  []time.Duration{time.Second, 2 * time.Second, 3 * time.Second},
		wakeWait:       10 * time.Second,
		cloudFollow:    10 * time.Second,
		asleepReads:    []time.Duration{0, 5 * time.Second, 10 * time.Second},
		asleepSearch:   10 * time.Second,
		setupWait:      120 * time.Second,
		setupBindWait:  50 * time.Second,
		cloud:          cloudState{wake: make(chan struct{}, 1)},
	}
	return manager, nil
}

func (manager *Manager) addAndSaveCamera(request addCameraRequest) (Camera, bool, error) {
	camera, added, err := manager.addCamera(request)
	if err == nil {
		// Also when an existing camera got a new name.
		err = manager.saveCameras()
	}
	// Added after a search, it has its serial: read the cloud for it at once.
	if added && camera.Metadata != nil && camera.Metadata.SerialNumber != "" {
		manager.setIgnored(camera.Metadata.SerialNumber, false)
		manager.wakeCloud()
	}
	return camera, added, err
}

// validCameraSettings normalizes host and quality ("" for HD) and checks name,
// which may be nil.
func (manager *Manager) validCameraSettings(host, quality string, name *string) (string, string, error) {
	host, err := normalizeCameraHost(host)
	if err != nil {
		return "", "", err
	}
	_, relay := relaySerial(host)
	if !relay {
		if err := netvue.ValidateLANIPv4(host); err != nil {
			return "", "", fmt.Errorf("%w: invalid camera address: %v", ErrInvalidCamera, err)
		}
	}
	if name != nil && !validCameraName(*name) {
		return "", "", fmt.Errorf("%w: invalid camera name", ErrInvalidCamera)
	}
	if quality, err = validQuality(quality); err != nil {
		return "", "", err
	}
	if host == manager.source {
		return "", "", fmt.Errorf("%w: camera and source addresses must differ", ErrInvalidCamera)
	}
	return host, quality, nil
}

// validQuality is quality, qualityHD when empty.
func validQuality(quality string) (string, error) {
	if quality == "" {
		quality = qualityHD
	}
	if quality != qualityHD && quality != qualitySD {
		return "", fmt.Errorf("%w: quality must be %s or %s", ErrInvalidCamera, qualityHD, qualitySD)
	}
	return quality, nil
}

func checkStreamName(name string) error {
	if !validStreamName(name) || strings.HasSuffix(name, subStreamSuffix) {
		return fmt.Errorf("%w: invalid RTSP stream name", ErrInvalidCamera)
	}
	return nil
}

// addCamera adds and starts a camera. Added again with the same address,
// stream and quality, a camera only takes the name the request gives.
func (manager *Manager) addCamera(request addCameraRequest) (Camera, bool, error) {
	host, quality, err := manager.validCameraSettings(request.Host, request.Quality, request.Name)
	if err != nil {
		return Camera{}, false, err
	}
	relayQuality, err := validQuality(request.RelayQuality)
	if err != nil {
		return Camera{}, false, err
	}
	streamName := request.StreamName
	if err := checkStreamName(streamName); err != nil {
		return Camera{}, false, err
	}
	rtspURL := manager.streamURL(streamName)

	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.ctx.Err() != nil {
		return Camera{}, false, ErrManagerClosed
	}
	if existing := manager.cameras[host]; existing != nil {
		if existing.StreamName != streamName || existing.Quality != quality {
			return Camera{}, false, ErrCameraConflict
		}
		if request.Name != nil {
			existing.setName(*request.Name)
		}
		return existing.snapshot(time.Now(), manager.settings.staleAfter), false, nil
	}
	for _, existing := range manager.cameras {
		if existing.StreamName == streamName {
			return Camera{}, false, ErrCameraConflict
		}
	}

	session := &cameraSession{Camera: Camera{
		Host: host, StreamName: streamName, RTSPURL: rtspURL, Quality: quality, RelayQuality: relayQuality,
	}, lifecycle: stateSupervising, operation: make(chan struct{}, 1), talkback: netvue.NewLiveTalkback()}
	var name string
	if request.Name != nil {
		name = *request.Name
	}
	session.setName(name)
	discovery, discovered := manager.discovered[host]
	if discovered {
		manager.applyDiscoveryResultLocked(session, discovery)
	}
	if metadata := relayMetadata(host); metadata != nil {
		session.Metadata = metadata
	}
	manager.cameras[host] = session
	manager.startLocked(session)
	return session.snapshot(time.Now(), manager.settings.staleAfter), true, nil
}

// UpdateCamera changes a camera in place: its stream stays. A new address or
// quality restarts its session, unless it is stopped; a name alone does not.
func (manager *Manager) UpdateCamera(ctx context.Context, host string, request updateCameraRequest) (Camera, error) {
	host, err := normalizeCameraHost(host)
	if err != nil {
		return Camera{}, err
	}
	manager.mu.RLock()
	session := manager.cameras[host]
	manager.mu.RUnlock()
	if session == nil {
		return Camera{}, ErrCameraNotFound
	}
	if err := session.lockOperation(ctx); err != nil {
		return Camera{}, err
	}
	defer session.unlockOperation()
	// Read once the operations before this one are done: none of them is undone.
	manager.mu.RLock()
	newHost, quality := host, session.Quality
	manager.mu.RUnlock()
	if request.Host != nil {
		newHost = *request.Host
	}
	if request.Quality != nil {
		quality = *request.Quality
	}
	if newHost, quality, err = manager.validCameraSettings(newHost, quality, request.Name); err != nil {
		return Camera{}, err
	}
	var relayQuality string
	if request.RelayQuality != nil {
		if relayQuality, err = validQuality(*request.RelayQuality); err != nil {
			return Camera{}, err
		}
	}
	if err := checkStreamName(session.StreamName); err != nil {
		return Camera{}, err // kept unrestored: deleted and added again under a valid one
	}

	manager.mu.Lock()
	if manager.closed || manager.ctx.Err() != nil {
		manager.mu.Unlock()
		return Camera{}, ErrManagerClosed
	}
	if manager.cameras[host] != session {
		manager.mu.Unlock()
		return Camera{}, ErrCameraNotFound
	}
	if other := manager.cameras[newHost]; other != nil && other != session {
		manager.mu.Unlock()
		return Camera{}, ErrCameraConflict
	}
	if request.Name != nil {
		session.setName(*request.Name)
	}
	// The relay's quality restarts only a session that goes through it.
	relayQuality = cmp.Or(relayQuality, session.RelayQuality)
	_, relayed := relaySerial(host)
	if newHost == host && quality == session.Quality && (!relayed || relayQuality == session.RelayQuality) {
		session.RelayQuality = relayQuality
		camera := session.snapshot(time.Now(), manager.settings.staleAfter)
		manager.mu.Unlock()
		return camera, manager.saveCameras()
	}
	// The session reads its address and quality: they change once it ends.
	stopped := session.lifecycle == stateStopped || session.lifecycle == stateAsleep
	if !stopped {
		session.lifecycle = stateStopping
		session.cancel()
	}
	done := session.done
	manager.mu.Unlock()
	// Not given up with ctx: the session is ending, and must start again.
	<-done

	manager.mu.Lock()
	if manager.closed || manager.ctx.Err() != nil {
		manager.mu.Unlock()
		return Camera{}, ErrManagerClosed
	}
	// Taken meanwhile: the camera starts again as it was.
	if other := manager.cameras[newHost]; other != nil && other != session {
		err = ErrCameraConflict
	} else {
		delete(manager.cameras, host)
		_, toRelay := relaySerial(newHost)
		session.fromLAN = toRelay && (session.fromLAN || !relayed)
		session.Host, session.Quality, session.RelayQuality = newHost, quality, relayQuality
		manager.cameras[newHost] = session
		if newHost != host {
			// Learnt again from the camera at the new address.
			session.ConnectionPort, session.Metadata = 0, relayMetadata(newHost)
			if discovery, discovered := manager.discovered[newHost]; discovered {
				manager.applyDiscoveryResultLocked(session, discovery)
			}
		}
	}
	switch {
	case stopped:
		// Stays stopped or asleep: its next start uses the new settings.
		if session.lifecycle == stateAsleep && session.Host != host {
			manager.searchWhileAsleep(session) // at its new address
		}
	case manager.startable(session) != nil:
		session.lifecycle = stateFailed // kept unrestored and taken meanwhile: its old address
	default:
		session.lifecycle, session.failure = stateSupervising, ""
		manager.startLocked(session)
	}
	camera := session.snapshot(time.Now(), manager.settings.staleAfter)
	manager.mu.Unlock()
	err = errors.Join(err, manager.saveCameras()) // the name, applied even on a conflict
	if err != nil {
		return Camera{}, err
	}
	return camera, nil
}

// StartCamera starts a stopped camera; started is false if already supervising.
func (manager *Manager) StartCamera(ctx context.Context, host string) (Camera, bool, error) {
	host, err := normalizeCameraHost(host)
	if err != nil {
		return Camera{}, false, err
	}
	manager.mu.RLock()
	session := manager.cameras[host]
	closed := manager.closed || manager.ctx.Err() != nil
	manager.mu.RUnlock()
	if closed {
		return Camera{}, false, ErrManagerClosed
	}
	if session == nil {
		return Camera{}, false, ErrCameraNotFound
	}
	if err := session.lockOperation(ctx); err != nil {
		return Camera{}, false, err
	}
	defer session.unlockOperation()

	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.ctx.Err() != nil {
		return Camera{}, false, ErrManagerClosed
	}
	if manager.cameras[host] != session {
		return Camera{}, false, ErrCameraNotFound
	}
	// Never stopping here: the other operations hold the camera until it is
	// stopped, and Close marks the manager closed first.
	switch session.lifecycle {
	case stateSupervising, stateAsleep: // only the sleep setting wakes it
		return session.snapshot(time.Now(), manager.settings.staleAfter), false, nil
	default:
		if err := manager.startable(session); err != nil {
			return Camera{}, false, err
		}
		session.lifecycle = stateSupervising
		session.failure = ""
		manager.startLocked(session)
		return session.snapshot(time.Now(), manager.settings.staleAfter), true, nil
	}
}

func (manager *Manager) StopCamera(ctx context.Context, host string) (Camera, error) {
	camera, _, err := manager.stopSession(ctx, host, false)
	if err != nil {
		return Camera{}, err
	}
	return camera, nil
}

// DeleteCamera stops and removes a camera. Deleting an absent camera succeeds
// with deleted false.
func (manager *Manager) DeleteCamera(ctx context.Context, host string) (bool, error) {
	camera, deleted, err := manager.stopSession(ctx, host, true)
	if errors.Is(err, ErrCameraNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if deleted && camera.Metadata != nil {
		manager.setIgnored(camera.Metadata.SerialNumber, true)
	}
	return deleted, manager.saveCameras()
}

type savedCamera struct {
	Host       string `json:"host"`
	StreamName string `json:"stream_name"`
	Quality    string `json:"quality,omitempty"`
	// RelayQuality is absent from a file of 1.12 or before: HD then.
	RelayQuality string `json:"relay_quality,omitempty"`
	Name         string `json:"name,omitempty"`
	// SerialNumber, from discovery, matches the camera in the Netvue cloud
	// while it sleeps and does not answer discovery.
	SerialNumber string `json:"serial_number,omitempty"`
}

// saveCameras keeps the cameras across restarts: the bridge holds the list,
// which Home Assistant follows. On error, the change stays applied in memory.
func (manager *Manager) saveCameras() error {
	if manager.camerasFile == "" {
		return nil
	}
	manager.saveMu.Lock()
	defer manager.saveMu.Unlock()
	manager.mu.RLock()
	saved := make([]savedCamera, 0, len(manager.cameras))
	for _, session := range manager.cameras {
		camera := savedCamera{Host: session.Host, StreamName: session.StreamName,
			Quality: session.Quality, Name: session.Name}
		// As a file of 1.12: HD is the absent value.
		if session.RelayQuality != qualityHD {
			camera.RelayQuality = session.RelayQuality
		}
		if session.Metadata != nil {
			camera.SerialNumber = session.Metadata.SerialNumber
		}
		saved = append(saved, camera)
	}
	manager.mu.RUnlock()
	sort.Slice(saved, func(i, j int) bool { return saved[i].Host < saved[j].Host })
	data, err := json.Marshal(saved)
	if err == nil {
		err = writeFileSynced(manager.camerasFile, data)
	}
	if err != nil {
		slog.Error("Unable to save the cameras; a restarted bridge would lose the changes", "error", err)
		return fmt.Errorf("change applied but not saved, a restarted bridge would lose it: %w", err)
	}
	return nil
}

// writeFileSynced replaces name whole, its data on disk before the rename: a
// power cut must not leave an empty file, which would stop the bridge. The
// directory is synced last, or the rename itself could be lost.
func writeFileSynced(name string, data []byte) error {
	temporary := name + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary, name); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(name))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// restoreCameras starts the cameras saved before a restart. An unreadable
// file is an error: a bridge started without its cameras would have Home
// Assistant remove them. Fields of earlier versions (managed_by, and the
// Frigate link of 0.24: frigate, frigate_name, frigate_key) are ignored.
func (manager *Manager) restoreCameras() error {
	if manager.camerasFile == "" {
		return nil
	}
	manager.loadIgnored()
	data, err := os.ReadFile(manager.camerasFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var saved []savedCamera
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil {
		return fmt.Errorf("restore the saved cameras: %w", err)
	}
	for _, camera := range saved {
		request := addCameraRequest{Host: camera.Host, StreamName: camera.StreamName, Quality: camera.Quality,
			RelayQuality: camera.RelayQuality, Name: &camera.Name}
		if _, _, err := manager.addCamera(request); err != nil {
			slog.Warn("Unable to restore a saved camera", "camera", cmp.Or(camera.Name, camera.StreamName),
				"host", camera.Host, "error", err)
			manager.keepUnrestored(camera, err)
		}
		manager.restoreSerial(camera)
	}
	return nil
}

// restoreSerial gives a restored camera its saved serial until discovery
// answers.
func (manager *Manager) restoreSerial(saved savedCamera) {
	host, err := normalizeCameraHost(saved.Host)
	if saved.SerialNumber == "" || err != nil {
		return
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if session := manager.cameras[host]; session != nil && (session.Metadata == nil || session.Metadata.SerialNumber == "") {
		session.Metadata = mergeDiscoveryMetadata(session.Metadata,
			&netvue.DiscoveryMetadata{SerialNumber: saved.SerialNumber})
	}
}

// keepUnrestored lists a saved camera that addCamera refused, failed with the
// reason and not started: it stays saved, and Home Assistant keeps it (#97).
// A PATCH correcting the refused setting, or a deletion, fixes it. A camera without
// a valid address, or with the address or stream of another one, cannot be listed.
func (manager *Manager) keepUnrestored(saved savedCamera, reason error) {
	host, err := normalizeCameraHost(saved.Host)
	if err != nil {
		return
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.ctx.Err() != nil || manager.cameras[host] != nil {
		return
	}
	for _, existing := range manager.cameras {
		if existing.StreamName == saved.StreamName {
			return
		}
	}
	diagnostic := "not restored: " + reason.Error()
	done := make(chan struct{})
	close(done)
	session := &cameraSession{Camera: Camera{
		Host: host, StreamName: saved.StreamName, RTSPURL: manager.streamURL(saved.StreamName),
		Quality: cmp.Or(saved.Quality, qualityHD), RelayQuality: cmp.Or(saved.RelayQuality, qualityHD),
	}, lifecycle: stateFailed, failure: diagnostic, operation: make(chan struct{}, 1), talkback: netvue.NewLiveTalkback(),
		cancel: func() {}, done: done,
		health: &cameraHealth{state: stateUnavailable, lastError: diagnostic, lastCause: causeInvalidSettings}}
	session.setName(saved.Name)
	manager.cameras[host] = session
}

// loadInstanceID reads the bridge's identity from file, created at the first
// start. Home Assistant sends its cameras again to a bridge whose identity
// changed: another bridge, or one that lost its data.
func loadInstanceID(file string) (string, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		id := randomHex(16)
		return id, writeFileSynced(file, []byte(id))
	}
	id := strings.TrimSpace(string(data))
	if err == nil && id == "" {
		err = errors.New("empty file")
	}
	if err != nil {
		return "", fmt.Errorf("read the bridge identity %s: %w", file, err)
	}
	return id, nil
}

func (manager *Manager) Camera(host string) (Camera, bool) {
	host, err := normalizeCameraHost(host)
	if err != nil {
		return Camera{}, false
	}
	manager.mu.RLock()
	session := manager.cameras[host]
	if session == nil {
		manager.mu.RUnlock()
		return Camera{}, false
	}
	camera := session.snapshot(time.Now(), manager.settings.staleAfter)
	manager.mu.RUnlock()
	return manager.withCloud([]Camera{camera})[0], true
}

func (manager *Manager) Cameras() []Camera {
	manager.mu.RLock()
	cameras := make([]Camera, 0, len(manager.cameras))
	for _, session := range manager.cameras {
		cameras = append(cameras, session.snapshot(time.Now(), manager.settings.staleAfter))
	}
	manager.mu.RUnlock()
	sort.Slice(cameras, func(i, j int) bool {
		return cameras[i].Host < cameras[j].Host
	})
	return manager.withCloud(cameras)
}

// Close begins shutdown once. If ctx expires, shutdown continues until workers exit.
func (manager *Manager) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("shutdown context is required")
	}
	manager.closeOnce.Do(func() {
		manager.mu.Lock()
		manager.closed = true
		manager.cancel()
		for _, session := range manager.cameras {
			if session.lifecycle == stateSupervising {
				session.lifecycle = stateStopping
			}
		}
		manager.mu.Unlock()
		go func() {
			manager.wg.Wait()
			close(manager.closeComplete)
		}()
	})
	select {
	case <-manager.closeComplete:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (manager *Manager) stopSession(ctx context.Context, host string, remove bool) (Camera, bool, error) {
	if ctx == nil {
		return Camera{}, false, errors.New("request context is required")
	}
	host, err := normalizeCameraHost(host)
	if err != nil {
		return Camera{}, false, err
	}
	manager.mu.RLock()
	session := manager.cameras[host]
	manager.mu.RUnlock()
	if session == nil {
		return Camera{}, false, ErrCameraNotFound
	}
	if err := session.lockOperation(ctx); err != nil {
		return Camera{}, false, err
	}
	defer session.unlockOperation()

	manager.mu.Lock()
	if manager.cameras[host] != session {
		manager.mu.Unlock()
		return Camera{}, false, ErrCameraNotFound
	}
	if !remove && session.lifecycle == stateFailed && manager.startable(session) != nil {
		// Kept unrestored, it runs nothing to stop and keeps its reason until
		// a correction (keepUnrestored).
		defer manager.mu.Unlock()
		return session.snapshot(time.Now(), manager.settings.staleAfter), false, nil
	}
	if session.lifecycle != stateStopped {
		session.lifecycle = stateStopping
		session.cancel()
	}
	done := session.done
	manager.mu.Unlock()
	// Not given up with ctx: the session is ending, and the operation finishes.
	<-done

	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.cameras[host] != session {
		return Camera{}, false, ErrCameraNotFound
	}
	session.lifecycle = stateStopped
	session.failure = ""
	if remove {
		delete(manager.cameras, host)
		return session.snapshot(time.Now(), manager.settings.staleAfter), true, nil
	}
	return session.snapshot(time.Now(), manager.settings.staleAfter), false, nil
}

// startable refuses the settings of a camera kept unrestored (see keepUnrestored)
// until they are valid.
func (manager *Manager) startable(session *cameraSession) error {
	if _, _, err := manager.validCameraSettings(session.Host, session.Quality, &session.Name); err != nil {
		return err
	}
	return checkStreamName(session.StreamName)
}

func (manager *Manager) startLocked(session *cameraSession) {
	ctx, cancel := context.WithCancel(manager.ctx)
	done := make(chan struct{})
	session.cancel = cancel
	session.done = done
	session.health = &cameraHealth{state: stateReconnecting}
	// An SD camera, or one switched to SD, has no substream of its own.
	session.subStream = nil
	if manager.subStreamed(session) {
		session.subStream = &subStreamHealth{}
	}
	manager.wg.Add(1)
	go manager.run(ctx, session, done)
}

// subStreamed tells whether the camera has a second session for its SD
// stream: not an SD camera, whose session serves both streams, nor a relay
// camera, whose relay sessions share one quality (Real).
func (manager *Manager) subStreamed(session *cameraSession) bool {
	_, relay := relaySerial(session.Host)
	return manager.runSubStream != nil && session.Quality == qualityHD && !relay
}

// applyDiscoveryResultLocked reports whether the camera's serial changed.
func (manager *Manager) applyDiscoveryResultLocked(
	session *cameraSession,
	result netvue.DiscoveryResult,
) bool {
	before := ""
	if session.Metadata != nil {
		before = session.Metadata.SerialNumber
	}
	session.ConnectionPort = result.ConnectionPort
	session.Metadata = mergeDiscoveryMetadata(session.Metadata, result.Metadata)
	return session.Metadata != nil && session.Metadata.SerialNumber != before
}

// serialLearned saves a new serial, which finds the camera in the cloud while
// it sleeps, and reads the cloud for it at once.
func (manager *Manager) serialLearned() {
	_ = manager.saveCameras()
	manager.wakeCloud()
}

func (manager *Manager) updateDiscoveryMetadata(result netvue.DiscoveryResult) {
	host, err := normalizeCameraHost(result.Host)
	if err != nil || host != result.Host ||
		result.ConnectionPort < 1 || result.ConnectionPort > 65535 {
		slog.Warn("Ignoring invalid camera metadata from discovery")
		return
	}

	manager.mu.Lock()
	if manager.closed {
		manager.mu.Unlock()
		return
	}
	session := manager.cameras[host]
	if session == nil {
		manager.mu.Unlock()
		return
	}
	learned := manager.applyDiscoveryResultLocked(session, result)
	manager.discovered[host] = result
	manager.mu.Unlock()
	if learned {
		manager.serialLearned()
	}
}

func (manager *Manager) cacheDiscoveryResults(
	results []netvue.DiscoveryResult,
) ([]netvue.DiscoveryResult, error) {
	discovered := make(map[string]netvue.DiscoveryResult, len(results))
	for _, result := range results {
		host, err := normalizeCameraHost(result.Host)
		if err != nil || host != result.Host ||
			result.ConnectionPort < 1 || result.ConnectionPort > 65535 {
			return nil, fmt.Errorf("%w: invalid discovery result", ErrInvalidCamera)
		}
		if _, exists := discovered[host]; exists {
			continue
		}
		discovered[host] = result
	}

	cameras := make([]netvue.DiscoveryResult, 0, len(discovered))
	for _, result := range discovered {
		cameras = append(cameras, result)
	}
	sort.Slice(cameras, func(i, j int) bool {
		return cameras[i].Host < cameras[j].Host
	})

	manager.mu.Lock()
	if manager.closed || manager.ctx.Err() != nil {
		manager.mu.Unlock()
		return nil, ErrManagerClosed
	}
	manager.discovered = discovered
	learned := false
	var awake []string
	for _, result := range cameras {
		if session := manager.cameras[result.Host]; session != nil {
			learned = manager.applyDiscoveryResultLocked(session, result) || learned
			if session.lifecycle == stateAsleep && session.Metadata != nil {
				awake = append(awake, session.Metadata.SerialNumber)
			}
		}
	}
	manager.mu.Unlock()
	if learned {
		manager.serialLearned()
	}
	if awake != nil {
		manager.answeredAwake(awake)
	}
	return cameras, nil
}

// mergeDiscoveryMetadata keeps the serial number and firmware that a newer
// response omits. Metadata is never modified once built: it is shared.
func mergeDiscoveryMetadata(current, next *netvue.DiscoveryMetadata) *netvue.DiscoveryMetadata {
	if current == nil && next == nil {
		return nil
	}
	var merged netvue.DiscoveryMetadata
	if current != nil {
		merged = *current
	}
	if next == nil {
		next = &netvue.DiscoveryMetadata{}
	}
	if next.SerialNumber != "" {
		merged.SerialNumber = next.SerialNumber
	}
	if next.FirmwareVersion != "" {
		merged.FirmwareVersion = next.FirmwareVersion
	}
	merged.WiFiSSID = next.WiFiSSID
	merged.Capabilities = next.Capabilities
	return &merged
}

func (manager *Manager) run(ctx context.Context, session *cameraSession, done chan struct{}) {
	log := session.log()
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		// The main stream does not depend on it; its consumers fall back to the main stream.
		observe := func(event netvue.SessionEvent) { manager.observeSubStream(session, done, event) }
		for manager.subStreamed(session) {
			err := manager.runSubStream(ctx, manager.source, session.Host, session.RTSPURL+subStreamSuffix, log, observe)
			if ctx.Err() != nil {
				return
			}
			diagnostic := netvue.SessionDiagnostic(err)
			observe(netvue.SessionEvent{Error: diagnostic})
			log.Error("Camera sub-stream stopped; it will retry", "error", diagnostic, "delay", manager.settings.failedRetry)
			select {
			case <-ctx.Done():
				return
			case <-time.After(manager.settings.failedRetry):
			}
		}
	}()
	observe := func(event netvue.SessionEvent) { manager.observeSession(session, done, event) }
	var err error
	if serial, relay := relaySerial(session.Host); relay {
		err = manager.runRelay(ctx, serial, session.RTSPURL, session.RelayQuality, session.talkback, log, observe)
	} else {
		err = manager.runSession(ctx, manager.source, session.Host, session.RTSPURL, session.Quality, session.talkback,
			log, observe)
	}
	canceled := ctx.Err() != nil
	session.cancel()
	<-subDone
	var diagnostic string
	if err != nil && !canceled {
		diagnostic = netvue.SessionDiagnostic(err)
		log.Error("Camera supervisor stopped", "error", diagnostic)
	}

	manager.mu.Lock()
	if manager.cameras[session.Host] == session && session.done == done {
		switch {
		case canceled:
			session.lifecycle = stateStopped
			session.failure = ""
		case err != nil:
			session.lifecycle = stateFailed
			session.failure = diagnostic
			time.AfterFunc(manager.retryDelay(session), func() { manager.retryFailed(session, done) })
			health := session.health
			health.state, health.published = stateUnavailable, false
			health.lastError, health.lastCause = diagnostic, netvue.SessionCause(err)
			if health.downSince.IsZero() {
				health.downSince = time.Now()
				if !health.lastFrame.IsZero() {
					health.downSince = health.lastFrame
				}
			}
		default:
			session.lifecycle = stateStopped
			session.failure = ""
		}
	}
	close(done)
	manager.mu.Unlock()
	manager.wg.Done()
}

// retryFailed restarts a session still failed since the run that ended with
// done; a manual restart, stop or deletion in between wins.
func (manager *Manager) retryFailed(session *cameraSession, done chan struct{}) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.ctx.Err() != nil || manager.cameras[session.Host] != session ||
		session.done != done || session.lifecycle != stateFailed {
		return
	}
	session.log().Info("Retrying the failed camera session")
	session.lifecycle = stateSupervising
	session.failure = ""
	health := session.health
	manager.startLocked(session)
	// Not a manual restart: the outage stays counted, and the new run has not
	// published the path yet.
	session.health = health
}

// normalizeCameraHost gives an IPv4 address its canonical form; a relay
// camera's host stays as it is. Which addresses a camera may have is checked
// when it is added or moved (validCameraSettings): a saved camera the bridge
// no longer accepts is still found, to be listed and deleted.
func normalizeCameraHost(host string) (string, error) {
	if _, relay := relaySerial(host); relay {
		return host, nil
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("%w: camera address must be IPv4", ErrInvalidCamera)
	}
	return ip.To4().String(), nil
}

// validCameraName accepts a name of 64 characters at most, without control characters.
func validCameraName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func validStreamName(name string) bool {
	if len(name) == 0 || len(name) > 128 {
		return false
	}
	for _, char := range name {
		if (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') &&
			char != '_' && char != '-' {
			return false
		}
	}
	return true
}

// streamURL is where readers on the bridge's host find a stream.
func (manager *Manager) streamURL(streamName string) string {
	return fmt.Sprintf("rtsp://127.0.0.1:%d/%s", manager.rtspPort, streamName)
}
