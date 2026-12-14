package manager

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// fakeFrigate keeps a configuration in memory and applies PUT /api/config/set
// as Frigate 0.18.4 does (phase 77): a deep merge where a list replaces the
// list, then a check of the result (a camera without inputs: 400).
type fakeFrigate struct {
	mu       sync.Mutex
	config   map[string]any
	writes   []map[string]any // every request but GET /api/config
	requests int
	down     bool
	// failRead, if positive, is the GET /api/config that fails (1 for the first).
	failRead, reads int
}

func newFakeFrigate(t *testing.T, config string) (*fakeFrigate, string) {
	t.Helper()
	frigate := &fakeFrigate{}
	if err := json.Unmarshal([]byte(config), &frigate.config); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(frigate.serve))
	t.Cleanup(server.Close)
	return frigate, server.URL
}

func (frigate *fakeFrigate) serve(w http.ResponseWriter, r *http.Request) {
	frigate.mu.Lock()
	defer frigate.mu.Unlock()
	frigate.requests++
	if frigate.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/config" {
		if frigate.reads++; frigate.reads == frigate.failRead {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, frigate.config)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	frigate.writes = append(frigate.writes, map[string]any{"method": r.Method, "path": r.URL.Path, "body": body})
	data, valid := body["config_data"].(map[string]any)
	if r.Method != http.MethodPut || r.URL.Path != "/api/config/set" || !valid {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	merged := cloneJSON(frigate.config)
	deepMerge(merged, data)
	for _, camera := range merged["cameras"].(map[string]any) {
		if inputs, _ := camera.(map[string]any)["ffmpeg"].(map[string]any)["inputs"].([]any); len(inputs) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false})
			return
		}
	}
	frigate.config = merged
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func deepMerge(target, source map[string]any) {
	for key, value := range source {
		inner, isMap := value.(map[string]any)
		current, currentIsMap := target[key].(map[string]any)
		if isMap && currentIsMap {
			deepMerge(current, inner)
		} else if isMap {
			target[key] = cloneJSON(inner)
		} else {
			target[key] = value
		}
	}
}

func cloneJSON(value map[string]any) map[string]any {
	data, _ := json.Marshal(value)
	var clone map[string]any
	_ = json.Unmarshal(data, &clone)
	return clone
}

func (frigate *fakeFrigate) snapshot() (config map[string]any, writes []map[string]any, requests int) {
	frigate.mu.Lock()
	defer frigate.mu.Unlock()
	return cloneJSON(frigate.config), append([]map[string]any(nil), frigate.writes...), frigate.requests
}

func (frigate *fakeFrigate) camera(key string) map[string]any {
	config, _, _ := frigate.snapshot()
	camera, _ := config["cameras"].(map[string]any)[key].(map[string]any)
	return camera
}

func (frigate *fakeFrigate) setFriendlyName(key, name string) {
	frigate.mu.Lock()
	defer frigate.mu.Unlock()
	frigate.config["cameras"].(map[string]any)[key].(map[string]any)["friendly_name"] = name
}

// porte is a camera of Frigate's own, with its zones, AI and recording.
const frigateWithPorte = `{"cameras": {"porte": {"friendly_name": "Porte",
	"ffmpeg": {"inputs": [{"path": "rtsp://192.168.1.5:554/live", "roles": ["detect", "record"]}]},
	"zones": {"allee": {"coordinates": "0,0,1,0,1,1"}}, "genai": {"enabled": true},
	"record": {"enabled": true}, "motion": {"threshold": 30}}},
	"go2rtc": {"streams": {"porte": ["rtsp://192.168.1.5:554/live"]}}}`

// newFrigateManager is a bridge linked to frigateURL ("": no link), with the
// sub-stream on and its cameras saved in file.
func newFrigateManager(t *testing.T, frigateURL, file string) *Manager {
	t.Helper()
	t.Setenv(frigateURLEnv, frigateURL)
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.runSubStream = func(ctx context.Context, _, _, _ string, _ func(netvue.SessionEvent)) error {
		<-ctx.Done()
		return nil
	}
	manager.camerasFile = file
	return manager
}

func waitFrigateState(t *testing.T, manager *Manager, host, state string) FrigateStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		camera, _ := manager.Camera(host)
		if camera.Frigate.State == state {
			return camera.Frigate
		}
		if time.Now().After(deadline) {
			t.Fatalf("Frigate link of %s = %+v, want state %s", host, camera.Frigate, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func wantFrigateWrites(t *testing.T, frigate *fakeFrigate, want int) []map[string]any {
	t.Helper()
	_, writes, _ := frigate.snapshot()
	if len(writes) != want {
		t.Fatalf("Frigate writes = %v, want %d", writes, want)
	}
	return writes
}

func linkGarage(t *testing.T, manager *Manager, host, mode string) {
	t.Helper()
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"`+host+`","stream_name":"garage","name":"Garage","frigate":"`+mode+`"}`, http.StatusAccepted)
}

func TestFrigateLinkWithoutItsURLSendsNothing(t *testing.T) {
	frigate, _ := newFakeFrigate(t, frigateWithPorte) // its URL is never given to the bridge
	file := filepath.Join(t.TempDir(), "cameras.json")
	manager := newFrigateManager(t, "", file)
	linkGarage(t, manager, "192.168.10.20", frigateLink)
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"garage","name":"Garage 2"}`, http.StatusOK)
	restarted := newFrigateManager(t, "", file)
	restarted.restoreCameras()

	camera, _ := restarted.Camera("192.168.10.20")
	if camera.Name != "Garage 2" || camera.Frigate != (FrigateStatus{Mode: frigateLink, Key: "garage", State: frigateOff,
		Error: frigateURLEnv + " is not set"}) {
		t.Fatalf("restored camera = %+v", camera)
	}
	status := request(t, restarted.Handler(), http.MethodGet, "/api/v1/status", "", http.StatusOK)
	if !strings.Contains(status.Body.String(), `"frigate_link":false`) {
		t.Fatalf("status = %s", status.Body.String())
	}
	if _, _, requests := frigate.snapshot(); requests != 0 || restarted.frigate != nil {
		t.Fatalf("Frigate got %d requests without %s", requests, frigateURLEnv)
	}
}

func TestFrigateLinkCreatesTheCameraOnce(t *testing.T) {
	main, sub := "rtsp://127.0.0.1:8554/garage", "rtsp://127.0.0.1:8554/garage_sd"
	for _, test := range []struct {
		name, quality string
		subStream     bool
		inputs        string
	}{
		{"HD and its sub-stream", "hd", true,
			`[{"path":"` + sub + `","roles":["detect"]},{"path":"` + main + `","roles":["record"]}]`},
		// The SD session publishes both paths: one input does it all.
		{"SD only", "sd", true, `[{"path":"` + sub + `","roles":["detect","record"]}]`},
		{"HD without sub-stream", "hd", false, `[{"path":"` + main + `","roles":["detect","record"]}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
			file := filepath.Join(t.TempDir(), "cameras.json")
			manager := newFrigateManager(t, frigateURL, file)
			if !test.subStream {
				manager.runSubStream = nil
			}
			request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras", `{"host":"192.168.10.20",
				"stream_name":"garage","quality":"`+test.quality+`","name":"Garage","frigate":"link"}`, http.StatusAccepted)
			if state := waitFrigateState(t, manager, "192.168.10.20", frigateLinked); state.Key != "garage" {
				t.Fatalf("Frigate link = %+v", state)
			}
			body := wantFrigateWrites(t, frigate, 1)[0]["body"].(map[string]any)
			camera := body["config_data"].(map[string]any)["cameras"].(map[string]any)["garage"].(map[string]any)
			inputs, _ := json.Marshal(camera["ffmpeg"].(map[string]any)["inputs"])
			if body["update_topic"] != "config/cameras/garage/add" || body["requires_restart"] != 1.0 ||
				string(inputs) != test.inputs || camera["friendly_name"] != "Garage" ||
				camera["ffmpeg"].(map[string]any)["output_args"].(map[string]any)["record"] != "preset-record-generic-audio-copy" ||
				!reflect.DeepEqual(camera["detect"], map[string]any{"enabled": true, "width": 640.0, "height": 360.0, "fps": 5.0}) ||
				!reflect.DeepEqual(camera["objects"], map[string]any{"track": []any{"person", "car", "dog", "cat"}}) ||
				len(camera["motion"].(map[string]any)["mask"].(map[string]any)) != 2 {
				t.Fatalf("Frigate camera added = %v", body)
			}
			status := request(t, manager.Handler(), http.MethodGet, "/api/v1/status", "", http.StatusOK)
			if !strings.Contains(status.Body.String(), `"frigate_link":true`) {
				t.Fatalf("status = %s", status.Body.String())
			}

			// A restarted bridge finds its camera and writes nothing.
			restarted := newFrigateManager(t, frigateURL, file)
			restarted.restoreCameras()
			waitFrigateState(t, restarted, "192.168.10.20", frigateLinked)
			wantFrigateWrites(t, frigate, 1)
		})
	}
}

func TestFrigateRenameChangesOnlyTheFriendlyName(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
	manager := newFrigateManager(t, frigateURL, filepath.Join(t.TempDir(), "cameras.json"))
	linkGarage(t, manager, "192.168.10.20", frigateLink)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	// Set up in Frigate since: zones, AI, recording and motion.
	frigate.mu.Lock()
	deepMerge(frigate.config, map[string]any{"cameras": map[string]any{"garage": map[string]any{
		"zones": map[string]any{"rampe": map[string]any{"coordinates": "0,0,1,1"}}, "genai": map[string]any{"enabled": true},
		"record": map[string]any{"enabled": true}, "motion": map[string]any{"threshold": 40.0}}}})
	frigate.mu.Unlock()

	// Added again, as Home Assistant does at each start, with or without its name.
	handler := manager.Handler()
	request(t, handler, http.MethodPost, "/api/v1/cameras", `{"host":"192.168.10.20","stream_name":"garage"}`, http.StatusOK)
	request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"garage","name":"Garage","frigate":"link"}`, http.StatusOK)
	before, _, _ := frigate.snapshot()
	request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"garage","name":"Garage du fond"}`, http.StatusOK)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)

	writes := wantFrigateWrites(t, frigate, 2)
	rename, _ := json.Marshal(writes[1]["body"])
	if string(rename) != `{"config_data":{"cameras":{"garage":{"friendly_name":"Garage du fond"}}},"requires_restart":0}` {
		t.Fatalf("rename = %s", rename)
	}
	after, _, _ := frigate.snapshot()
	before["cameras"].(map[string]any)["garage"].(map[string]any)["friendly_name"] = "Garage du fond"
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("Frigate configuration after the rename = %v, want %v", after, before)
	}
}

func TestFrigateLinkLeavesATakenKeyOrStreamAlone(t *testing.T) {
	for _, test := range []struct{ name, config, problem string }{
		{"camera of the same key", `{"cameras": {"garage": {"ffmpeg": {"inputs": [{"path": "rtsp://192.168.1.9:554/x"}]}}}}`,
			"key_exists"},
		{"go2rtc stream of the same key", `{"cameras": {}, "go2rtc": {"streams": {"garage": "rtsp://192.168.1.9:554/x"}}}`,
			"key_exists"},
		{"camera reading the stream", `{"cameras": {"porte": {"ffmpeg": {"inputs": [{"path": "rtsp://127.0.0.1:8554/garage_sd"}]}}}}`,
			"stream_in_use:porte"},
		{"go2rtc stream reading the stream", `{"cameras": {}, "go2rtc": {"streams": {"cour":
			["rtsp://netvue:secret@192.168.1.4:8554/garage#backchannel=0", "ffmpeg:cour#audio=opus"]}}}`,
			"stream_in_use:cour"},
	} {
		t.Run(test.name, func(t *testing.T) {
			frigate, frigateURL := newFakeFrigate(t, test.config)
			manager := newFrigateManager(t, frigateURL, "")
			linkGarage(t, manager, "192.168.10.20", frigateLink)
			if state := waitFrigateState(t, manager, "192.168.10.20", frigateConflict); state.Error != test.problem {
				t.Fatalf("Frigate link = %+v, want error %s", state, test.problem)
			}
			wantFrigateWrites(t, frigate, 0)
		})
	}
}

func TestFrigateAdoptWritesOnlyTheFriendlyName(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, `{"cameras": {"garage": {
		"ffmpeg": {"inputs": [{"path": "rtsp://127.0.0.1:8554/garage", "roles": ["detect", "record"]}]},
		"zones": {"rampe": {"coordinates": "0,0,1,1"}}}}}`)
	manager := newFrigateManager(t, frigateURL, "")
	before, _, _ := frigate.snapshot()
	linkGarage(t, manager, "192.168.10.20", frigateAdopt)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	wantFrigateWrites(t, frigate, 1)
	after, _, _ := frigate.snapshot()
	before["cameras"].(map[string]any)["garage"].(map[string]any)["friendly_name"] = "Garage"
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("Frigate configuration after the adoption = %v, want %v", after, before)
	}

	// Adopting needs the camera in Frigate: an absent one is not created.
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.21","stream_name":"jardin","frigate":"adopt"}`, http.StatusAccepted)
	if state := waitFrigateState(t, manager, "192.168.10.21", frigateConflict); state.Error != "not_in_frigate" {
		t.Fatalf("Frigate link = %+v", state)
	}
	wantFrigateWrites(t, frigate, 1)
}

// A camera Home Assistant added keeps its key, named after the camera, when
// the bridge adopts it, also after the bridge restarts.
func TestFrigateAdoptKeepsTheKeyOfTheCameraReadingTheStream(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, `{"cameras": {"entree": {"friendly_name": "Entrée",
		"ffmpeg": {"inputs": [{"path": "rtsp://127.0.0.1:8554/netvue_192_168_10_20_sd", "roles": ["detect"]},
			{"path": "rtsp://127.0.0.1:8554/netvue_192_168_10_20", "roles": ["record"]}]}}}}`)
	file := filepath.Join(t.TempDir(), "cameras.json")
	manager := newFrigateManager(t, frigateURL, file)
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"netvue_192_168_10_20","name":"Entrée","frigate":"adopt"}`,
		http.StatusAccepted)
	if state := waitFrigateState(t, manager, "192.168.10.20", frigateLinked); state.Key != "entree" {
		t.Fatalf("Frigate link = %+v, want the key entree", state)
	}
	wantFrigateWrites(t, frigate, 0)
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"netvue_192_168_10_20","name":"Entrée principale"}`,
		http.StatusOK)
	// The pending state can end before the first look: wait for the write instead.
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, writes, _ := frigate.snapshot(); len(writes) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the new name was never written to Frigate")
		}
	}
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	writes := wantFrigateWrites(t, frigate, 1)
	if want := map[string]any{"entree": map[string]any{"friendly_name": "Entrée principale"}}; !reflect.DeepEqual(
		writes[0]["body"].(map[string]any)["config_data"].(map[string]any)["cameras"], want) {
		t.Fatalf("Frigate write = %v, want %v", writes[0], want)
	}

	restarted := newFrigateManager(t, frigateURL, file)
	restarted.restoreCameras()
	if state := waitFrigateState(t, restarted, "192.168.10.20", frigateLinked); state.Key != "entree" {
		t.Fatalf("Frigate link after a restart = %+v", state)
	}
	wantFrigateWrites(t, frigate, 1)
}

func TestFrigateLinkWaitsForAnUnavailableFrigate(t *testing.T) {
	previous := frigateRetryDelay
	frigateRetryDelay = 20 * time.Millisecond
	t.Cleanup(func() { frigateRetryDelay = previous })
	frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
	frigate.down = true
	manager := newFrigateManager(t, frigateURL, "")
	linkGarage(t, manager, "192.168.10.20", frigateLink)
	waitFrigateState(t, manager, "192.168.10.20", frigateUnavailable)
	frigate.mu.Lock()
	frigate.down = false
	frigate.mu.Unlock()
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	wantFrigateWrites(t, frigate, 1)

	// Linked, the bridge stops asking.
	_, _, requests := frigate.snapshot()
	time.Sleep(10 * frigateRetryDelay)
	if _, _, later := frigate.snapshot(); later != requests {
		t.Fatalf("Frigate requests went from %d to %d once linked", requests, later)
	}
}

func TestFrigateLinkSurvivesAnAddressChangeWithoutADuplicate(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
	manager := newFrigateManager(t, frigateURL, "")
	linkGarage(t, manager, "192.168.10.20", frigateLink)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	// As Home Assistant moves a camera: removed, then added at its new address.
	request(t, manager.Handler(), http.MethodDelete, "/api/v1/cameras/192.168.10.20", "", http.StatusOK)
	linkGarage(t, manager, "192.168.10.21", frigateLink)
	if state := waitFrigateState(t, manager, "192.168.10.21", frigateConflict); state.Error != "key_exists" {
		t.Fatalf("Frigate link = %+v", state)
	}
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.21","stream_name":"garage","frigate":"adopt"}`, http.StatusOK)
	waitFrigateState(t, manager, "192.168.10.21", frigateLinked)

	wantFrigateWrites(t, frigate, 1)
	config, _, _ := frigate.snapshot()
	if cameras := config["cameras"].(map[string]any); len(cameras) != 2 || cameras["garage"] == nil {
		t.Fatalf("Frigate cameras = %v", cameras)
	}
}

func TestFrigateUnlinkAndDeleteRemoveNothingFromFrigate(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
	file := filepath.Join(t.TempDir(), "cameras.json")
	manager := newFrigateManager(t, frigateURL, file)
	linkGarage(t, manager, "192.168.10.20", frigateLink)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	before, _, _ := frigate.snapshot()

	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"garage","frigate":""}`, http.StatusOK)
	if camera, _ := manager.Camera("192.168.10.20"); camera.Frigate.State != frigateOff {
		t.Fatalf("unlinked camera = %+v", camera.Frigate)
	}
	if saved, _ := os.ReadFile(file); strings.Contains(string(saved), "frigate") {
		t.Fatalf("saved cameras keep the link: %s", saved)
	}
	request(t, manager.Handler(), http.MethodDelete, "/api/v1/cameras/192.168.10.20", "", http.StatusOK)
	time.Sleep(20 * time.Millisecond)
	wantFrigateWrites(t, frigate, 1)
	if after, _, _ := frigate.snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("Frigate configuration = %v, want %v", after, before)
	}
}

func TestFrigateNameChangedInFrigateIsNotOverwritten(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
	manager := newFrigateManager(t, frigateURL, "")
	linkGarage(t, manager, "192.168.10.20", frigateLink)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	frigate.setFriendlyName("garage", "Garage du fond")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"garage","name":"Garage 2"}`, http.StatusOK)
	if state := waitFrigateState(t, manager, "192.168.10.20", frigateConflict); state.Error != "renamed_in_frigate" {
		t.Fatalf("Frigate link = %+v", state)
	}
	wantFrigateWrites(t, frigate, 1)
	if name := frigate.camera("garage")["friendly_name"]; name != "Garage du fond" {
		t.Fatalf("friendly_name = %v", name)
	}
}

func TestFrigateLinkRejectsInvalidSettings(t *testing.T) {
	manager := newFrigateManager(t, "", "")
	for _, body := range []string{
		`{"host":"192.168.10.20","stream_name":"garage","frigate":"take"}`,
		`{"host":"192.168.10.20","stream_name":"garage","name":"a\nb"}`,
		`{"host":"192.168.10.20","stream_name":"garage","name":"` + strings.Repeat("é", 65) + `"}`,
	} {
		request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras", body, http.StatusBadRequest)
	}
	t.Setenv(frigateURLEnv, "127.0.0.1:5000")
	if _, err := newManager(context.Background(), "192.168.10.2"); err == nil {
		t.Fatal("newManager() accepted a Frigate URL without scheme")
	}
}

// A read-back that fails stops the pass: the next camera's collision check
// would otherwise see an empty configuration and write over Frigate's camera.
func TestFrigateFailedReadBackStopsThePass(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, frigateWithPorte)
	frigate.failRead = 2 // the pass's first read answers, its read-back fails
	// Both cameras in one pass: the link is set once they are added.
	manager := newFrigateManager(t, "", "")
	for _, camera := range []string{`"192.168.10.20","stream_name":"garage"`, `"192.168.10.21","stream_name":"porte"`} {
		request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
			`{"host":`+camera+`,"frigate":"link"}`, http.StatusAccepted)
	}
	t.Setenv(frigateURLEnv, frigateURL)
	manager.frigate, _ = frigateFromEnv()
	if manager.syncFrigate(context.Background()) {
		t.Fatal("pass answered despite the failed read-back")
	}
	for _, write := range wantFrigateWrites(t, frigate, 1) {
		if _, porte := write["body"].(map[string]any)["config_data"].(map[string]any)["cameras"].(map[string]any)["porte"]; porte {
			t.Fatalf("Frigate's own camera written: %v", write)
		}
	}
	if camera, _ := manager.Camera("192.168.10.21"); camera.Frigate.State != frigateUnavailable {
		t.Fatalf("Frigate link of porte = %+v", camera.Frigate)
	}
}

// Modes changed while the worker runs: no data race (run with -race).
func TestFrigateModeChangesDuringPasses(t *testing.T) {
	_, frigateURL := newFakeFrigate(t, frigateWithPorte)
	manager := newFrigateManager(t, frigateURL, filepath.Join(t.TempDir(), "cameras.json"))
	modes := []string{frigateLink, frigateAdopt, ""}
	for i := range 300 {
		if _, _, err := manager.addCamera(addCameraRequest{Host: "192.168.10.20", StreamName: "garage",
			Frigate: &modes[i%3]}, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// Adopting gives the camera its name once, even if Frigate showed another.
func TestFrigateAdoptGivesItsNameOnce(t *testing.T) {
	frigate, frigateURL := newFakeFrigate(t, `{"cameras": {"garage": {"friendly_name": "Garage Frigate",
		"ffmpeg": {"inputs": [{"path": "rtsp://127.0.0.1:8554/garage", "roles": ["detect", "record"]}]}}}}`)
	manager := newFrigateManager(t, frigateURL, "")
	linkGarage(t, manager, "192.168.10.20", frigateAdopt)
	waitFrigateState(t, manager, "192.168.10.20", frigateLinked)
	wantFrigateWrites(t, frigate, 1)
	if name := frigate.camera("garage")["friendly_name"]; name != "Garage" {
		t.Fatalf("friendly_name = %v", name)
	}
	// Renamed in Frigate afterwards, it keeps that name.
	frigate.setFriendlyName("garage", "Garage Frigate")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"garage","name":"Garage nord"}`, http.StatusOK)
	if state := waitFrigateState(t, manager, "192.168.10.20", frigateConflict); state.Error != "renamed_in_frigate" {
		t.Fatalf("Frigate link = %+v", state)
	}
	wantFrigateWrites(t, frigate, 1)
}
