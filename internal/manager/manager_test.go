package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/netvue"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

func TestManagerRunsFiveIndependentCameras(t *testing.T) {
	started := make(chan string, 5)
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		started <- host
		<-ctx.Done()
		return nil
	})

	for i := 10; i < 15; i++ {
		host := fmt.Sprintf("192.168.10.%d", i)
		stream := fmt.Sprintf("camera_%d", i)
		camera, added, err := manager.AddCamera(host, stream, "")
		if err != nil || !added {
			t.Fatalf("AddCamera(%q) = %v, %v", host, added, err)
		}
		if camera.RTSPURL != "rtsp://127.0.0.1:8554/"+stream {
			t.Fatalf("camera RTSP URL = %q", camera.RTSPURL)
		}
	}
	for range 5 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("camera session did not start")
		}
	}

	cameras := manager.Cameras()
	if len(cameras) != 5 {
		t.Fatalf("camera count = %d, want 5", len(cameras))
	}
	for i := 1; i < len(cameras); i++ {
		if cameras[i-1].Host >= cameras[i].Host {
			t.Fatalf("camera list is not sorted: %q >= %q", cameras[i-1].Host, cameras[i].Host)
		}
	}
	if _, added, err := manager.AddCamera("192.168.10.10", "camera_10", ""); err != nil || added {
		t.Fatalf("idempotent AddCamera() = added %v, error %v", added, err)
	}
	if _, _, err := manager.AddCamera("192.168.10.10", "different", ""); !errors.Is(err, ErrCameraConflict) {
		t.Fatalf("same host with another stream error = %v", err)
	}
	if _, _, err := manager.AddCamera("192.168.10.20", "camera_10", ""); !errors.Is(err, ErrCameraConflict) {
		t.Fatalf("duplicate stream error = %v", err)
	}
}

func TestCameraHealthTracksMediaRecoveryWithoutAffectingOtherCameras(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	for _, host := range []string{"192.168.10.20", "192.168.10.21"} {
		if _, _, err := manager.AddCamera(host, "camera_"+host[len(host)-2:], ""); err != nil {
			t.Fatal(err)
		}
	}
	manager.mu.RLock()
	first := manager.cameras["192.168.10.20"]
	second := manager.cameras["192.168.10.21"]
	firstDone, secondDone := first.done, second.done
	manager.mu.RUnlock()
	now := time.Now()
	manager.observeSession(first, firstDone, netvue.SessionEvent{FrameAt: now.Add(-15 * time.Second), FrameRate: 12.5})
	manager.observeSession(second, secondDone, netvue.SessionEvent{FrameAt: now, FrameRate: 0.8, BitrateKbps: 950, Width: 1920, Height: 1080})
	camera, _ := manager.Camera(first.Host)
	if camera.State != stateDegraded || camera.Health.DowntimeSeconds < 15 || camera.Health.FrameRate != 0 ||
		camera.Health.BitrateKbps != 0 || camera.Health.Width != 0 {
		t.Fatalf("stalled camera = %+v, health %+v", camera, camera.Health)
	}
	for range 2 {
		manager.observeSession(first, firstDone, netvue.SessionEvent{Error: "Connection error", Cause: "connection_failed"})
	}
	camera, _ = manager.Camera(first.Host)
	other, _ := manager.Camera(second.Host)
	if camera.State != stateUnavailable || camera.Cause != "connection_failed" || camera.Error != "Connection error" ||
		camera.Health.ReconnectionCount != 2 ||
		camera.Health.LastError != "Connection error" || camera.Health.FrameRate != 0 ||
		other.State != stateLive ||
		other.Health.FrameRate != 0.8 || other.Health.BitrateKbps != 950 ||
		other.Health.Width != 1920 || other.Health.Height != 1080 {
		t.Fatalf("camera after retries = %+v, health %+v; other camera = %+v", camera, camera.Health, other.Health)
	}
	manager.observeSession(first, firstDone, netvue.SessionEvent{FrameAt: time.Now()})
	camera, _ = manager.Camera(first.Host)
	if camera.State != stateLive || camera.Cause != "" || camera.Error != "" ||
		camera.Health.DowntimeSeconds < 15 || camera.Health.LastFrameAt == nil ||
		camera.Health.LastError != "Connection error" {
		t.Fatalf("camera after recovery = %+v, health %+v", camera, camera.Health)
	}
	manager.observeSession(first, make(chan struct{}), netvue.SessionEvent{Error: "obsolete"})
	camera, _ = manager.Camera(first.Host)
	if camera.Health.LastError != "Connection error" || camera.Health.ReconnectionCount != 2 {
		t.Fatalf("obsolete callback changed health: %+v", camera.Health)
	}
}

// healthEvent is a frame at an offset from the test's origin, or a session error.
type healthEvent struct {
	frameAt time.Duration
	err     string
}

// startHealthTestCamera returns a supervised camera, with a sub-stream, and
// its session's done channel.
func startHealthTestCamera(t *testing.T) (*Manager, *cameraSession, chan struct{}) {
	t.Helper()
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.runSubStream = func(ctx context.Context, _, _, _ string, _ *slog.Logger, _ func(netvue.SessionEvent)) error {
		<-ctx.Done()
		return nil
	}
	if _, _, err := manager.AddCamera("192.168.10.20", "camera", ""); err != nil {
		t.Fatal(err)
	}
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	session := manager.cameras["192.168.10.20"]
	return manager, session, session.done
}

func TestCameraStateTransitions(t *testing.T) {
	const failure = "Connection error"
	tests := []struct {
		name          string
		events        []healthEvent
		at            time.Duration
		want          string
		reconnections uint64
	}{
		{"starting", nil, 0, stateReconnecting, 0},
		{"last frame just under 10 s ago", []healthEvent{{frameAt: 0}}, 10*time.Second - time.Millisecond, stateLive, 0},
		{"last frame 10 s ago", []healthEvent{{frameAt: 0}}, 10 * time.Second, stateDegraded, 0},
		// The first session published nothing: its path is not published.
		{"first session without an image", []healthEvent{{err: failure}}, 0, stateUnavailable, 1},
		// A session that published keeps its path for the next one (#96).
		{"failure after images", []healthEvent{{frameAt: 0}, {err: failure}}, 0, stateReconnecting, 1},
		{"retry without an image", []healthEvent{{frameAt: 0}, {err: failure}, {err: failure}}, 0, stateUnavailable, 2},
		{"frame after an outage", []healthEvent{{err: failure}, {err: failure}, {frameAt: 0}}, 0, stateLive, 2},
		{
			"a frame keeps the path again",
			[]healthEvent{{err: failure}, {frameAt: 0}, {err: failure}},
			0, stateReconnecting, 2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manager, session, done := startHealthTestCamera(t)
			origin := time.Now()
			for _, event := range test.events {
				if event.err != "" {
					manager.observeSession(session, done, netvue.SessionEvent{Error: event.err, Cause: "connection_failed"})
				} else {
					manager.observeSession(session, done, netvue.SessionEvent{FrameAt: origin.Add(event.frameAt)})
				}
			}
			manager.mu.RLock()
			camera := session.snapshot(origin.Add(test.at), defaultSettings.staleAfter)
			manager.mu.RUnlock()
			wantCause := ""
			if test.want == stateUnavailable {
				wantCause = "connection_failed"
			}
			if camera.State != test.want || camera.Cause != wantCause || camera.Health.ReconnectionCount != test.reconnections {
				t.Fatalf("camera = %+v, health %+v; want state %q, cause %q and %d reconnections",
					camera, camera.Health, test.want, wantCause, test.reconnections)
			}
		})
	}
}

func TestCameraHealthFollowsConfiguredStaleAfter(t *testing.T) {
	manager, session, done := startHealthTestCamera(t)
	manager.settings.staleAfter = 20 * time.Second
	origin := time.Now()
	// 15 s between frames: an outage for the default 10 s, not for 20 s.
	for _, at := range []time.Duration{0, 15 * time.Second} {
		manager.observeSession(session, done, netvue.SessionEvent{FrameAt: origin.Add(at)})
	}
	manager.observeSubStream(session, done, netvue.SessionEvent{FrameAt: origin.Add(15 * time.Second)})
	for _, test := range []struct {
		at        time.Duration
		main, sub string
	}{
		{35*time.Second - time.Millisecond, stateLive, stateLive},
		{35 * time.Second, stateDegraded, stateUnavailable},
	} {
		manager.mu.RLock()
		camera := session.snapshot(origin.Add(test.at), manager.settings.staleAfter)
		manager.mu.RUnlock()
		if camera.State != test.main || camera.SubStream.State != test.sub {
			t.Fatalf("at %v: camera %+v, health %+v, sub-stream %+v, want %q and %q", test.at, camera, camera.Health, camera.SubStream, test.main, test.sub)
		}
	}
}

func TestSubStreamStateAfterItsLastFrame(t *testing.T) {
	for _, test := range []struct {
		at   time.Duration
		want string
	}{
		{10*time.Second - time.Millisecond, stateLive},
		{10 * time.Second, stateUnavailable},
	} {
		manager, session, done := startHealthTestCamera(t)
		origin := time.Now()
		manager.observeSubStream(session, done, netvue.SessionEvent{FrameAt: origin})
		manager.mu.RLock()
		status := session.snapshot(origin.Add(test.at), defaultSettings.staleAfter).SubStream
		manager.mu.RUnlock()
		if status == nil || status.State != test.want {
			t.Fatalf("sub-stream %v after its last frame = %+v, want %q", test.at, status, test.want)
		}
	}
}

func TestCameraSubStreamRunsAndStopsWithTheCamera(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.settings.failedRetry = time.Millisecond
	started, stopped := make(chan string, 1), make(chan struct{})
	attempts := 0
	manager.runSubStream = func(ctx context.Context, _, _, rtspURL string, _ *slog.Logger, observe func(netvue.SessionEvent)) error {
		if attempts++; attempts == 1 {
			// An error the supervisor does not retry must not end the sub-stream for good.
			return netvue.ErrProtocol
		}
		observe(netvue.SessionEvent{FrameAt: time.Now()})
		started <- rtspURL
		<-ctx.Done()
		close(stopped)
		return nil
	}
	if _, _, err := manager.AddCamera("192.168.10.20", "camera_sd", ""); !errors.Is(err, ErrInvalidCamera) {
		t.Fatalf("reserved sub-stream name error = %v", err)
	}
	camera, _, err := manager.AddCamera("192.168.10.20", "camera", "")
	if err != nil {
		t.Fatal(err)
	}
	if url := <-started; url != camera.RTSPURL+"_sd" {
		t.Fatalf("sub-stream URL = %q", url)
	}
	if current, _ := manager.Camera(camera.Host); current.State != stateReconnecting ||
		current.SubStream == nil || current.SubStream.State != stateLive || current.SubStream.Error != "" {
		t.Fatalf("after a sub-stream failure and a frame: state %q, sub-stream %+v",
			current.State, current.SubStream)
	}
	if _, err := manager.StopCamera(context.Background(), camera.Host); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("camera reported stopped while its sub-stream was still running")
	}
}

func TestSDCameraServesItsSubStreamFromItsOnlySession(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	qualities := make(chan string, 1)
	manager.runSession = func(
		ctx context.Context, _, _, _, quality string, _ *netvue.LiveTalkback, _ *slog.Logger, _ func(netvue.SessionEvent),
	) error {
		qualities <- quality
		<-ctx.Done()
		return nil
	}
	manager.runSubStream = func(context.Context, string, string, string, *slog.Logger, func(netvue.SessionEvent)) error {
		t.Error("an SD camera opened a second session")
		return nil
	}
	handler := manager.Handler()
	request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"camera","quality":"4k"}`, http.StatusBadRequest)
	body := request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"camera","quality":"sd"}`, http.StatusAccepted).Body.String()
	if !strings.Contains(body, `"quality":"sd"`) || strings.Contains(body, "sub_stream") {
		t.Fatalf("SD camera = %s", body)
	}
	if quality := <-qualities; quality != "sd" {
		t.Fatalf("main session quality = %q", quality)
	}
	// Another quality is another camera: Home Assistant deletes it first.
	request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"camera"}`, http.StatusConflict)
	if _, added, err := manager.AddCamera("192.168.10.20", "camera", "sd"); err != nil || added {
		t.Fatalf("same SD camera again: added %v, error %v", added, err)
	}
}

// A camera switched from HD to SD drops its substream from its status: its
// `_sd` stream is then its main stream.
func TestCameraSwitchedToSDLosesItsSubStreamStatus(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.runSubStream = func(ctx context.Context, _, _, _ string, _ *slog.Logger, _ func(netvue.SessionEvent)) error {
		<-ctx.Done()
		return nil
	}
	handler := manager.Handler()
	body := request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"camera"}`, http.StatusAccepted).Body.String()
	if !strings.Contains(body, `"sub_stream"`) {
		t.Fatalf("HD camera = %s", body)
	}
	body = request(t, handler, http.MethodPatch, "/api/v1/cameras/192.168.10.20",
		`{"quality":"sd"}`, http.StatusOK).Body.String()
	if !strings.Contains(body, `"quality":"sd"`) || strings.Contains(body, "sub_stream") {
		t.Fatalf("camera switched to SD = %s", body)
	}
}

func TestSubStreamFailureIsReported(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	// Unbuffered: the camera is checked before the sub-stream fails.
	failed := make(chan struct{})
	manager.runSubStream = func(ctx context.Context, _, _, _ string, _ *slog.Logger, observe func(netvue.SessionEvent)) error {
		<-failed
		observe(netvue.SessionEvent{Error: "Camera refused the session"})
		failed <- struct{}{}
		<-ctx.Done()
		return nil
	}
	camera, _, err := manager.AddCamera("192.168.10.20", "camera", "")
	if err != nil {
		t.Fatal(err)
	}
	if camera.SubStream == nil || camera.SubStream.State != stateReconnecting {
		t.Fatalf("new camera sub-stream = %+v", camera.SubStream)
	}
	failed <- struct{}{}
	<-failed
	if current, _ := manager.Camera(camera.Host); current.SubStream.State != stateUnavailable ||
		current.SubStream.Error != "Camera refused the session" {
		t.Fatalf("failed sub-stream = %+v", current.SubStream)
	}
}

func TestFailedSessionIsRetriedSlowly(t *testing.T) {
	var attempts atomic.Int32
	retried := make(chan struct{})
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		if attempts.Add(1) == 1 {
			return netvue.ErrAuthenticationRejected
		}
		close(retried)
		<-ctx.Done()
		return nil
	})
	manager.settings.failedRetry = 10 * time.Millisecond
	if _, _, err := manager.AddCamera("192.168.10.20", "camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForSignal(t, retried, "retried session")
	// Supervised again, without video yet: its path is still not published.
	if camera, _ := manager.Camera("192.168.10.20"); lifecycleOf(manager, camera.Host) != stateSupervising ||
		camera.State != stateUnavailable || camera.Cause != "authentication_failed" {
		t.Fatalf("retried camera = %+v", camera)
	}
}

// The automatic retry of a failed camera is no manual restart: the outage and
// its errors stay counted, and the first frame back ends it.
func TestRetriedFailedSessionRecoversWithItsCounters(t *testing.T) {
	var attempts atomic.Int32
	framed := make(chan struct{})
	manager := newTestManager(t, nil)
	manager.settings.failedRetry = 10 * time.Millisecond
	manager.runSession = func(
		ctx context.Context, _, _, _, _ string, _ *netvue.LiveTalkback, _ *slog.Logger, observe func(netvue.SessionEvent),
	) error {
		if attempts.Add(1) == 1 {
			observe(netvue.SessionEvent{Error: "Connection error"})
			observe(netvue.SessionEvent{Error: "Connection error"})
			return netvue.ErrAuthenticationRejected
		}
		observe(netvue.SessionEvent{FrameAt: time.Now()})
		close(framed)
		<-ctx.Done()
		return nil
	}
	if _, _, err := manager.AddCamera("192.168.10.20", "camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForSignal(t, framed, "frame after the retry")
	camera, _ := manager.Camera("192.168.10.20")
	if camera.State != stateLive ||
		camera.Health.ReconnectionCount != 2 || camera.Health.DowntimeSeconds <= 0 {
		t.Fatalf("camera after the retry = %+v, health %+v", camera, camera.Health)
	}
}

// A stopped camera stays stopped when its settings change: they apply at its next start.
func TestUpdatingAStoppedCameraKeepsItStopped(t *testing.T) {
	qualities := make(chan string, 2)
	manager := newTestManager(t, nil)
	manager.runSession = func(
		ctx context.Context, _, _, _, quality string, _ *netvue.LiveTalkback, _ *slog.Logger, _ func(netvue.SessionEvent),
	) error {
		qualities <- quality
		<-ctx.Done()
		return nil
	}
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	api := manager.Handler()
	request(t, api, http.MethodPost, "/api/v1/cameras", `{"host":"192.168.10.20","stream_name":"garage"}`, http.StatusAccepted)
	<-qualities
	request(t, api, http.MethodPost, "/api/v1/cameras/192.168.10.20/stop", "", http.StatusOK)

	body := request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.20",
		`{"host":"192.168.10.30","quality":"sd"}`, http.StatusOK).Body.String()
	if !strings.Contains(body, `"state":"stopped"`) || !strings.Contains(body, `"quality":"sd"`) {
		t.Fatalf("stopped camera after a change = %s", body)
	}
	time.Sleep(20 * time.Millisecond)
	select {
	case quality := <-qualities:
		t.Fatalf("a change started the stopped camera in %q", quality)
	default:
	}
	saved, _ := os.ReadFile(manager.camerasFile)
	if !strings.Contains(string(saved), `{"host":"192.168.10.30","stream_name":"garage","quality":"sd"}`) {
		t.Fatalf("saved cameras = %s", saved)
	}
	request(t, api, http.MethodPost, "/api/v1/cameras/192.168.10.30/start", "", http.StatusAccepted)
	if quality := <-qualities; quality != qualitySD {
		t.Fatalf("started in %q, want the changed quality", quality)
	}
}

// A start never sees a camera stopping: it waits for the stop under way, then
// starts the stopped camera.
func TestStartDuringAStopStartsTheCameraOnceStopped(t *testing.T) {
	ending := make(chan struct{})
	var starts atomic.Int32
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		starts.Add(1)
		<-ctx.Done()
		<-ending
		return nil
	})
	if _, _, err := manager.AddCamera("192.168.10.20", "garage", ""); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() {
		_, err := manager.StopCamera(context.Background(), "192.168.10.20")
		stopped <- err
	}()
	waitForState(t, manager, "192.168.10.20", stateStopping)
	type result struct {
		started bool
		err     error
	}
	start := make(chan result, 1)
	go func() {
		_, started, err := manager.StartCamera(context.Background(), "192.168.10.20")
		start <- result{started, err}
	}()
	select {
	case got := <-start:
		t.Fatalf("StartCamera() = %+v while the camera was stopping", got)
	case <-time.After(50 * time.Millisecond):
	}
	close(ending)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if got := <-start; got.err != nil || !got.started {
		t.Fatalf("StartCamera() after the stop = %+v", got)
	}
	if camera, _ := manager.Camera("192.168.10.20"); camera.State != stateReconnecting {
		t.Fatalf("camera state = %q", camera.State)
	}
}

func TestStoppingAFailedSessionCancelsItsRetry(t *testing.T) {
	manager := newTestManager(t, func(context.Context, string, string, string) error {
		return netvue.ErrAuthenticationRejected
	})
	manager.settings.failedRetry = 20 * time.Millisecond
	if _, _, err := manager.AddCamera("192.168.10.20", "camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForState(t, manager, "192.168.10.20", stateFailed)
	if _, err := manager.StopCamera(context.Background(), "192.168.10.20"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * manager.settings.failedRetry)
	if camera, _ := manager.Camera("192.168.10.20"); camera.State != stateStopped {
		t.Fatalf("stopped camera state = %q after the retry delay", camera.State)
	}
}

func TestCamerasAreRestoredAfterARestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cameras.json")
	block := func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	}
	first := newTestManager(t, block)
	first.camerasFile = file
	if _, _, err := first.AddCamera("192.168.10.20", "garage", "sd"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := first.AddCamera("192.168.10.21", "jardin", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := first.DeleteCamera(context.Background(), "192.168.10.21"); err != nil {
		t.Fatal(err)
	}

	restarted := newTestManager(t, block)
	restarted.camerasFile = file
	restarted.restoreCameras()
	cameras := restarted.Cameras()
	if len(cameras) != 1 || cameras[0].Host != "192.168.10.20" || cameras[0].StreamName != "garage" ||
		cameras[0].Quality != "sd" || cameras[0].State != stateReconnecting {
		t.Fatalf("restored cameras = %+v", cameras)
	}

	if err := os.WriteFile(file, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := newTestManager(t, block)
	unreadable.camerasFile = file
	unreadable.restoreCameras()
	if cameras := unreadable.Cameras(); len(cameras) != 0 {
		t.Fatalf("cameras restored from an invalid file: %+v", cameras)
	}
}

// A camera saved with NETVUE_ALLOW_NONPRIVATE=1, the option since removed,
// stays listed as failed and can be deleted.
func TestNonPrivateCameraStaysListedOnceNoLongerAllowed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cameras.json")
	if err := os.WriteFile(file, []byte(`[{"host":"100.64.0.10","stream_name":"vpn"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.camerasFile = file
	if err := manager.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	if camera, ok := manager.Camera("100.64.0.10"); !ok || camera.State != stateUnavailable ||
		!strings.Contains(camera.Error, "not a private or loopback IPv4 address") {
		t.Fatalf("camera no longer allowed = %+v", camera)
	}
	request(t, manager.Handler(), http.MethodDelete, "/api/v1/cameras/100.64.0.10", "", http.StatusOK)
	if _, ok := manager.Camera("100.64.0.10"); ok {
		t.Fatal("camera still listed after its deletion")
	}
}

// A saved camera the bridge cannot restore stays listed, failed with the
// reason, and saved: Home Assistant keeps it, and no camera is lost silently
// (#97).
func TestUnrestoredCameraStaysListedAsFailed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cameras.json")
	// After a DHCP change, the bridge's source address (192.168.10.2 in
	// newTestManager) is a saved camera's.
	if err := os.WriteFile(file, []byte(`[{"host":"192.168.10.20","stream_name":"garage"},`+
		`{"host":"192.168.10.2","stream_name":"jardin","quality":"sd","name":"Jardin"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	started := map[string]int{}
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		mu.Lock()
		started[host]++
		mu.Unlock()
		<-ctx.Done()
		return nil
	})
	manager.camerasFile = file
	if err := manager.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	camera, ok := manager.Camera("192.168.10.2")
	if !ok || camera.State != stateUnavailable || !strings.Contains(camera.Error, "camera and source addresses must differ") ||
		camera.StreamName != "jardin" || camera.Quality != "sd" || camera.Name != "Jardin" ||
		camera.Health == nil || camera.Cause != causeInvalidSettings || camera.Health.LastError != camera.Error {
		t.Fatalf("unrestored camera = %+v", camera)
	}
	if garage, _ := manager.Camera("192.168.10.20"); garage.State != stateReconnecting {
		t.Fatalf("restored camera = %+v", garage)
	}

	api := manager.Handler()
	// Saved again with the next change.
	request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.20", `{"name":"Garage"}`, http.StatusOK)
	if saved, _ := os.ReadFile(file); !strings.Contains(string(saved), `"jardin"`) {
		t.Fatalf("saved cameras = %s", saved)
	}
	// A restart (Home Assistant's button stops first) keeps the reason: the
	// start gives it and starts nothing.
	request(t, api, http.MethodPost, "/api/v1/cameras/192.168.10.2/stop", "", http.StatusOK)
	request(t, api, http.MethodPost, "/api/v1/cameras/192.168.10.2/start", "", http.StatusBadRequest)
	if camera, _ := manager.Camera("192.168.10.2"); camera.State != stateUnavailable ||
		camera.Cause != causeInvalidSettings || !strings.Contains(camera.Error, "camera and source addresses must differ") {
		t.Fatalf("camera after a refused restart = %+v", camera)
	}
	// A new address starts it.
	request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.2", `{"host":"192.168.10.21"}`, http.StatusOK)
	if camera, ok := manager.Camera("192.168.10.21"); !ok || camera.State != stateReconnecting ||
		camera.Error != "" || camera.StreamName != "jardin" {
		t.Fatalf("camera at its new address = %+v", camera)
	}
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		count, never := started["192.168.10.21"], started["192.168.10.2"]
		mu.Unlock()
		if never != 0 {
			t.Fatal("the unrestored camera was started at the source's address")
		}
		if count == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the camera did not start at its new address")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A stream name refused, the sub-stream path of another camera, is never
	// published: neither a start nor a new address starts the camera.
	if err := os.WriteFile(file, []byte(`[{"host":"192.168.10.2","stream_name":"porte"},`+
		`{"host":"192.168.10.3","stream_name":"porte_sd"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	other := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	other.camerasFile = file
	if err := other.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	otherAPI := other.Handler()
	request(t, otherAPI, http.MethodPost, "/api/v1/cameras/192.168.10.3/start", "", http.StatusBadRequest)
	request(t, otherAPI, http.MethodPatch, "/api/v1/cameras/192.168.10.3", `{"host":"192.168.10.31"}`, http.StatusBadRequest)
	if camera, ok := other.Camera("192.168.10.3"); !ok || camera.State != stateUnavailable {
		t.Fatalf("camera with a refused stream name = %+v", camera)
	}
	if _, err := other.DeleteCamera(context.Background(), "192.168.10.3"); err != nil {
		t.Fatal(err)
	}

	// Deleting an unrestored camera removes it from the list and the file.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if deleted, err := other.DeleteCamera(ctx, "192.168.10.2"); err != nil || !deleted {
		t.Fatalf("delete the unrestored camera: %v %v", deleted, err)
	}
	if saved, _ := os.ReadFile(file); string(saved) != "[]" {
		t.Fatalf("saved cameras after the deletion = %s", saved)
	}
}

func TestManagerCanonicalizesCameraAddressAcrossOperations(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})

	camera, added, err := manager.AddCamera("::ffff:192.168.10.20", "one_camera", "")
	if err != nil || !added || camera.Host != "192.168.10.20" {
		t.Fatalf("AddCamera() = %+v, added %v, error %v", camera, added, err)
	}
	if _, added, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil || added {
		t.Fatalf("duplicate AddCamera() = added %v, error %v", added, err)
	}
	if _, found := manager.Camera("::ffff:192.168.10.20"); !found {
		t.Fatal("camera not found by its IPv4-mapped address")
	}
	if _, err := manager.StopCamera(context.Background(), "::ffff:192.168.10.20"); err != nil {
		t.Fatalf("StopCamera() error = %v", err)
	}
}

func TestManagerConcurrentAddStartsOneSession(t *testing.T) {
	var starts atomic.Int32
	started := make(chan struct{}, 1)
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		starts.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		return nil
	})

	const attempts = 20
	var workers sync.WaitGroup
	var added atomic.Int32
	for range attempts {
		workers.Add(1)
		go func() {
			defer workers.Done()
			_, wasAdded, err := manager.AddCamera("192.168.10.20", "one_camera", "")
			if err != nil {
				t.Errorf("AddCamera() error = %v", err)
				return
			}
			if wasAdded {
				added.Add(1)
			}
		}()
	}
	workers.Wait()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("camera session did not start")
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("session starts = %d, want 1", got)
	}
	if got := added.Load(); got != 1 {
		t.Fatalf("successful additions = %d, want 1", got)
	}
}

func TestManagerStopDeleteAndRestart(t *testing.T) {
	var starts atomic.Int32
	started := make(chan int32, 2)
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		count := starts.Add(1)
		started <- count
		<-ctx.Done()
		return nil
	})

	if _, _, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForStart(t, started, 1)
	stopped, err := manager.StopCamera(context.Background(), "192.168.10.20")
	if err != nil || stopped.State != stateStopped {
		t.Fatalf("StopCamera() = %+v, %v", stopped, err)
	}

	if _, startedAgain, err := manager.StartCamera(context.Background(), "192.168.10.20"); err != nil || !startedAgain {
		t.Fatalf("StartCamera() = started %v, error %v", startedAgain, err)
	}
	waitForStart(t, started, 2)
	if deleted, err := manager.DeleteCamera(context.Background(), "192.168.10.20"); err != nil || !deleted {
		t.Fatalf("DeleteCamera() = deleted %v, error %v", deleted, err)
	}
	if _, found := manager.Camera("192.168.10.20"); found {
		t.Fatal("camera remains after deletion")
	}
}

func TestLifecycleOperationsRespectContextWhileWaitingForCameraOperation(t *testing.T) {
	tests := []struct {
		name string
		run  func(*Manager, context.Context) (bool, error)
	}{
		{
			name: "start",
			run: func(manager *Manager, ctx context.Context) (bool, error) {
				_, _, err := manager.StartCamera(ctx, "192.168.10.20")
				return false, err
			},
		},
		{
			name: "stop",
			run: func(manager *Manager, ctx context.Context) (bool, error) {
				_, err := manager.StopCamera(ctx, "192.168.10.20")
				return false, err
			},
		},
		{
			name: "delete",
			run: func(manager *Manager, ctx context.Context) (bool, error) {
				return manager.DeleteCamera(ctx, "192.168.10.20")
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			started := make(chan struct{}, 1)
			manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
				started <- struct{}{}
				<-ctx.Done()
				return nil
			})
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				if err := manager.Close(ctx); err != nil {
					t.Errorf("Close() error = %v", err)
				}
			})
			if _, _, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil {
				t.Fatal(err)
			}
			waitForSignal(t, started, "camera session")

			manager.mu.RLock()
			session := manager.cameras["192.168.10.20"]
			manager.mu.RUnlock()
			if err := session.lockOperation(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer session.unlockOperation()

			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan struct {
				deleted bool
				err     error
			}, 1)
			go func() {
				deleted, err := test.run(manager, ctx)
				result <- struct {
					deleted bool
					err     error
				}{deleted: deleted, err: err}
			}()
			cancel()

			select {
			case got := <-result:
				if !errors.Is(got.err, context.Canceled) {
					t.Fatalf("operation error = %v, want context.Canceled", got.err)
				}
				if got.deleted {
					t.Fatal("camera was deleted after operation cancellation")
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("operation did not promptly return after context cancellation")
			}

			camera, found := manager.Camera("192.168.10.20")
			if !found || camera.State != stateReconnecting {
				t.Fatalf("camera after canceled operation = %+v, found %v", camera, found)
			}
		})
	}
}

func TestManagerStoppingOneCameraLeavesOtherRunning(t *testing.T) {
	active := make(map[string]bool)
	var mu sync.Mutex
	started := make(chan string, 2)
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		mu.Lock()
		active[host] = true
		mu.Unlock()
		started <- host
		<-ctx.Done()
		mu.Lock()
		delete(active, host)
		mu.Unlock()
		return nil
	})

	for i := 20; i < 22; i++ {
		host := fmt.Sprintf("192.168.10.%d", i)
		if _, _, err := manager.AddCamera(host, fmt.Sprintf("camera_%d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("camera session did not start")
		}
	}
	if _, err := manager.StopCamera(context.Background(), "192.168.10.20"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	firstActive, secondActive := active["192.168.10.20"], active["192.168.10.21"]
	mu.Unlock()
	if firstActive || !secondActive {
		t.Fatalf("active cameras after stopping first = first:%v second:%v", firstActive, secondActive)
	}
}

func TestDeleteSerializesWithConcurrentRestart(t *testing.T) {
	stopping := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSession := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseSession()
	var starts atomic.Int32
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		if starts.Add(1) == 1 {
			<-ctx.Done()
			stopping <- struct{}{}
			<-release
			return nil
		}
		<-ctx.Done()
		return nil
	})
	if _, _, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil {
		t.Fatal(err)
	}

	type deleteResult struct {
		deleted bool
		err     error
	}
	deleted := make(chan deleteResult, 1)
	go func() {
		ok, err := manager.DeleteCamera(context.Background(), "192.168.10.20")
		deleted <- deleteResult{deleted: ok, err: err}
	}()
	select {
	case <-stopping:
	case <-time.After(time.Second):
		t.Fatal("camera session was not canceled")
	}

	restarted := make(chan error, 1)
	go func() {
		_, _, err := manager.StartCamera(context.Background(), "192.168.10.20")
		restarted <- err
	}()
	releaseSession()

	select {
	case result := <-deleted:
		if result.err != nil || !result.deleted {
			t.Fatalf("DeleteCamera() = %v, %v", result.deleted, result.err)
		}
	case <-time.After(time.Second):
		t.Fatal("camera deletion did not finish")
	}
	select {
	case err := <-restarted:
		if !errors.Is(err, ErrCameraNotFound) {
			t.Fatalf("StartCamera() after delete error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent start did not finish")
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("session starts = %d, want 1", got)
	}
	if _, found := manager.Camera("192.168.10.20"); found {
		t.Fatal("deleted camera remains registered")
	}
}

func TestManagerFatalSessionCanBeRestartedExplicitly(t *testing.T) {
	var starts atomic.Int32
	started := make(chan struct{}, 1)
	secondStarted := make(chan struct{}, 1)
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		if host == "192.168.10.21" {
			secondStarted <- struct{}{}
			<-ctx.Done()
			return nil
		}
		if starts.Add(1) == 1 {
			return fmt.Errorf("%w: sensitive detail", netvue.ErrAuthenticationRejected)
		}
		started <- struct{}{}
		<-ctx.Done()
		return nil
	})

	if _, _, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.AddCamera("192.168.10.21", "second_camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForSignal(t, secondStarted, "second camera session")
	waitForState(t, manager, "192.168.10.20", stateFailed)
	failed, found := manager.Camera("192.168.10.20")
	if !found || failed.Error != "Camera authentication rejected" {
		t.Fatalf("failed camera diagnostic = %+v, found %v", failed, found)
	}
	get := request(t, manager.Handler(), http.MethodGet, "/api/v1/cameras/192.168.10.20", "", http.StatusOK)
	if strings.Contains(get.Body.String(), "sensitive detail") {
		t.Fatalf("camera response contains sensitive detail: %s", get.Body.String())
	}
	if _, added, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil || added {
		t.Fatalf("duplicate add restarted failed camera: added %v, error %v", added, err)
	}
	start := request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras/192.168.10.20/start", "", http.StatusAccepted)
	var camera Camera
	if err := json.Unmarshal(start.Body.Bytes(), &camera); err != nil || camera.Error != "" || camera.State != stateReconnecting {
		t.Fatalf("restart response = %+v, error %v", camera, err)
	}
	waitForSignal(t, started, "explicit restart")
	other, found := manager.Camera("192.168.10.21")
	if !found || other.State != stateReconnecting {
		t.Fatalf("other camera after restart = %+v, found %v", other, found)
	}
	select {
	case <-secondStarted:
		t.Fatal("restarting the first camera restarted the second")
	default:
	}
}

func TestSessionErrorDiagnosticsAndCausesDoNotExposeUnderlyingErrors(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		want, cause string
	}{
		{"authentication", fmt.Errorf("%w: secret", netvue.ErrAuthenticationRejected), "Camera authentication rejected", "authentication_failed"},
		{"camera refusal", fmt.Errorf("%w: secret", netvue.ErrCameraError), "Camera reported an error", "camera_refused"},
		{"live version", fmt.Errorf("%w: secret", netvue.ErrLiveResponseVersion), "Unsupported Netvue LIVE response version", "invalid_data"},
		{"protocol", fmt.Errorf("%w: secret", netvue.ErrProtocol), "Invalid Netvue protocol data", "invalid_data"},
		{"media frame", fmt.Errorf("%w: secret", netvue.ErrMediaFrame), "Invalid Netvue media frame", "invalid_data"},
		{"audio", fmt.Errorf("%w: secret", netvue.ErrAudioFrame), "Unsupported or malformed Netvue audio", "invalid_data"},
		{"connection", fmt.Errorf("%w: secret", netvue.ErrConnectionClosed), "Connection error", "connection_failed"},
		{"discovery", fmt.Errorf("%w: secret", netvue.ErrDiscoveryTimeout), "Connection error", "connection_failed"},
		{"relay outage", fmt.Errorf("%w: secret", netvue.ErrRelayUnreachable), "Connection error", "connection_failed"},
		{"relay refusal", fmt.Errorf("%w: secret", netvue.ErrRelayUnavailable), "Netvue relay unavailable", "relay_unavailable"},
		{"interrupted video", fmt.Errorf("%w: secret", netvue.ErrStreamInterrupted), "Video stream not ready or interrupted", "video_interrupted"},
		{"video startup", fmt.Errorf("%w: secret", netvue.ErrVideoStartup), "Video publication startup failed", "video_interrupted"},
		{"video publication", fmt.Errorf("%w: secret", netvue.ErrVideoFatal), "Video publication failed", "publication_failed"},
		{"unknown error", errors.New("secret"), "Unexpected camera session error", "other"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := netvue.SessionDiagnostic(test.err); got != test.want {
				t.Errorf("SessionDiagnostic() = %q, want %q", got, test.want)
			}
			if got := netvue.SessionCause(test.err); got != test.cause {
				t.Errorf("SessionCause() = %q, want %q", got, test.cause)
			}
		})
	}
}

// lockedBuffer collects the logs of running sessions.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// NETVUE_ALLOW_NONPRIVATE=1 lets serve take a source and cameras outside the
// private ranges, behind a VPN for example; by default the source is refused.
func TestNewAllowsNonPrivateCamerasOnlyWhenAsked(t *testing.T) {
	server, err := netvue.ListenRTSP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	t.Cleanup(func() { netvue.AllowNonPrivateIPv4(false) })
	for _, allow := range []string{"", "1"} {
		t.Setenv("NETVUE_ALLOW_NONPRIVATE", allow)
		// The source too: it is checked when the manager is made.
		manager, err := New(context.Background(), "100.64.0.2", server)
		if allow == "" {
			if !errors.Is(err, ErrInvalidCamera) {
				t.Fatalf("source 100.64.0.2 without the option: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := manager.validCameraSettings("100.64.0.10", "", nil); err != nil {
			t.Errorf("camera 100.64.0.10 with the option: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := manager.Close(ctx); err != nil {
			t.Error(err)
		}
		cancel()
	}
}

// Several cameras run two sessions each: every session message must name its
// camera and its stream.
func TestManagerSessionLogsNameCameraAndStream(t *testing.T) {
	var logs lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	server, err := netvue.ListenRTSP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	camera := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(managerCameraGroup)})
	manager, err := New(context.Background(), "127.0.0.1", server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if _, _, err := manager.AddCamera(camera.Host(), "logged", ""); err != nil {
		t.Fatal(err)
	}
	// Without a name, the stream name names the camera.
	published := `msg="Netvue camera stream published" camera=logged host=` + camera.Host()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		text := logs.String()
		if strings.Contains(text, published+" stream=/logged width=") &&
			strings.Contains(text, published+" stream=/logged_sd width=") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no first publication named by camera and stream for both sessions:\n%s", text)
		}
	}
}

func TestFailedSessionDoesNotLogSensitiveError(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	manager := newTestManager(t, func(context.Context, string, string, string) error {
		return errors.New("sensitive detail")
	})
	if _, _, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForState(t, manager, "192.168.10.20", stateFailed)
	camera, found := manager.Camera("192.168.10.20")
	if !found || camera.Error != "Unexpected camera session error" ||
		strings.Contains(logs.String(), "sensitive detail") {
		t.Fatalf("unsafe session diagnostic or log: camera=%+v log=%s", camera, logs.String())
	}
}

func TestFailedSessionExposesSafeProtocolReason(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	manager := newTestManager(t, func(context.Context, string, string, string) error {
		_, err := netvue.ParseUnits([]byte("secret-payload"))
		return err
	})
	if _, _, err := manager.AddCamera("192.168.10.20", "one_camera", ""); err != nil {
		t.Fatal(err)
	}
	waitForState(t, manager, "192.168.10.20", stateFailed)
	response := request(t, manager.Handler(), http.MethodGet, "/api/v1/cameras/192.168.10.20", "", http.StatusOK)
	for _, output := range []string{response.Body.String(), logs.String()} {
		if !strings.Contains(output, "invalid command JSON") || strings.Contains(output, "secret-payload") {
			t.Fatalf("unsafe or missing diagnostic: %s", output)
		}
	}
}

func TestManagerCloseStopsSessionsAndRejectsAdds(t *testing.T) {
	started := make(chan struct{}, 2)
	var active atomic.Int32
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		active.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		active.Add(-1)
		return nil
	})
	for i := 20; i < 22; i++ {
		if _, _, err := manager.AddCamera(
			fmt.Sprintf("192.168.10.%d", i),
			fmt.Sprintf("camera_%d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("camera session did not start")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if got := active.Load(); got != 0 {
		t.Fatalf("active sessions after close = %d", got)
	}
	if _, _, err := manager.AddCamera("192.168.10.30", "late_camera", ""); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("AddCamera() after close error = %v", err)
	}
}

func TestManagerHTTPRoutesReconcileAndDeleteCameras(t *testing.T) {
	var starts atomic.Int32
	started := make(chan struct{}, 1)
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		starts.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		return nil
	})
	handler := manager.Handler()
	requestBody := `{"host":"192.168.10.20","stream_name":"living_room"}`

	addResult := request(t, handler, http.MethodPost, "/api/v1/cameras", requestBody, http.StatusAccepted)
	var response Camera
	if err := json.Unmarshal(addResult.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.RTSPURL != "rtsp://127.0.0.1:8554/living_room" || response.Host != "192.168.10.20" {
		t.Fatalf("POST camera response = %+v", response)
	}
	waitForSignal(t, started, "camera session")

	request(t, handler, http.MethodPost, "/api/v1/cameras", requestBody, http.StatusOK)
	if starts.Load() != 1 {
		t.Fatalf("duplicate POST session starts = %d", starts.Load())
	}

	request(t, handler, http.MethodGet, "/api/v1/cameras/192.168.10.20", "", http.StatusOK)
	status := request(t, handler, http.MethodGet, "/api/v1/status", "", http.StatusOK)
	if !strings.Contains(status.Body.String(), "living_room") {
		t.Fatalf("status response = %s", status.Body.String())
	}

	request(t, handler, http.MethodDelete, "/api/v1/cameras/192.168.10.20", "", http.StatusOK)
	request(t, handler, http.MethodGet, "/api/v1/cameras/192.168.10.20", "", http.StatusNotFound)
}

// Home Assistant reads the bridge build and the revision of its code.
func TestStatusReportsBridgeVersionAndRevision(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	status := request(t, manager.Handler(), http.MethodGet, "/api/v1/status", "", http.StatusOK)
	var body map[string]json.RawMessage
	if err := json.Unmarshal(status.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if string(body["version"]) != `"dev"` || string(body["revision"]) != fmt.Sprint(revision) || string(body["cameras"]) != "[]" {
		t.Fatalf("status = %s, want version \"dev\" without build flag, revision %d and no camera", status.Body.String(), revision)
	}
}

func TestManagerHTTPDiscovery(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	audio := true
	discoveredCamera := netvue.DiscoveryResult{
		Host:           "192.168.10.20",
		ConnectionPort: 9000,
		Metadata: &netvue.DiscoveryMetadata{
			SerialNumber:    "synthetic-serial",
			FirmwareVersion: "synthetic-firmware",
			Capabilities:    &netvue.DeviceCapabilities{Audio: &audio},
			WiFiSSID:        "synthetic-wifi",
		},
	}
	manager.settings.discoveryDuration = 5 * time.Second
	manager.discoverLAN = func(_ context.Context, source string, duration time.Duration) ([]netvue.DiscoveryResult, error) {
		if source != "192.168.10.2" || duration != 5*time.Second {
			t.Errorf("unexpected source %q or duration %v", source, duration)
		}
		return []netvue.DiscoveryResult{discoveredCamera}, nil
	}
	handler := manager.Handler()
	result := request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusOK)
	var response struct {
		Cameras []netvue.DiscoveryResult `json:"cameras"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Cameras) != 1 || response.Cameras[0].Host != discoveredCamera.Host ||
		response.Cameras[0].ConnectionPort != discoveredCamera.ConnectionPort ||
		response.Cameras[0].Metadata == nil ||
		response.Cameras[0].Metadata.FirmwareVersion != "synthetic-firmware" {
		t.Fatalf("discovery response = %+v", response.Cameras)
	}
	for _, sensitive := range []string{
		"synthetic-key", "offline-token", "secretAccessKey",
		`"key"`, `"offline_token"`, `"ability"`, `"client_version"`,
	} {
		if strings.Contains(result.Body.String(), sensitive) {
			t.Fatalf("discovery response exposed %q: %s", sensitive, result.Body.String())
		}
	}
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return nil, nil
	}
	result = request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusOK)
	if result.Body.String() != "{\"cameras\":[]}\n" {
		t.Fatalf("empty discovery response = %q", result.Body.String())
	}
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return nil, errors.New("discovery failed")
	}
	request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusInternalServerError)
}

func TestManagerDiscoveryUpdatesMetadataWithoutRestartingCamera(t *testing.T) {
	var starts atomic.Int32
	started := make(chan string, 2)
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		starts.Add(1)
		started <- host
		<-ctx.Done()
		return nil
	})
	handler := manager.Handler()

	audio := true
	initialMetadata := &netvue.DiscoveryMetadata{
		SerialNumber:    "duplicate-serial",
		FirmwareVersion: "fw-1",
		Capabilities:    &netvue.DeviceCapabilities{Audio: &audio},
		WiFiSSID:        "local-network",
	}
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return []netvue.DiscoveryResult{
			{Host: "192.168.10.20", ConnectionPort: 9000, Metadata: initialMetadata},
			{Host: "192.168.10.21", ConnectionPort: 9001, Metadata: initialMetadata},
		}, nil
	}
	result := request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusOK)
	var discoveryResponse struct {
		Cameras []netvue.DiscoveryResult `json:"cameras"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &discoveryResponse); err != nil {
		t.Fatal(err)
	}
	if len(discoveryResponse.Cameras) != 2 ||
		discoveryResponse.Cameras[0].Host != "192.168.10.20" ||
		discoveryResponse.Cameras[1].Host != "192.168.10.21" {
		t.Fatalf("discovery results were not kept distinct and sorted: %+v", discoveryResponse.Cameras)
	}

	for _, host := range []string{"192.168.10.20", "192.168.10.21"} {
		body := fmt.Sprintf(`{"host":%q,"stream_name":%q}`, host, "camera_"+strings.ReplaceAll(host, ".", "_"))
		request(t, handler, http.MethodPost, "/api/v1/cameras", body, http.StatusAccepted)
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("camera session did not start")
		}
	}
	first, found := manager.Camera("192.168.10.20")
	if !found || first.Metadata == nil || first.Metadata.SerialNumber != "duplicate-serial" ||
		first.Metadata.FirmwareVersion != "fw-1" || first.ConnectionPort != 9000 {
		t.Fatalf("camera metadata after registration = %+v, found %v", first, found)
	}
	second, found := manager.Camera("192.168.10.21")
	if !found || second.Metadata == nil || second.Metadata.SerialNumber != "duplicate-serial" {
		t.Fatalf("duplicate serial cameras were conflated: %+v, found %v", second, found)
	}

	noAudio := false
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return []netvue.DiscoveryResult{{
			Host:           "192.168.10.20",
			ConnectionPort: 9010,
			Metadata: &netvue.DiscoveryMetadata{
				FirmwareVersion: "fw-2",
				Capabilities:    &netvue.DeviceCapabilities{Audio: &noAudio},
			},
		}}, nil
	}
	request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusOK)
	first, found = manager.Camera("192.168.10.20")
	if !found || first.Metadata == nil ||
		first.Metadata.SerialNumber != "duplicate-serial" ||
		first.Metadata.FirmwareVersion != "fw-2" ||
		first.Metadata.WiFiSSID != "" ||
		first.Metadata.Capabilities == nil ||
		first.Metadata.Capabilities.Audio == nil || *first.Metadata.Capabilities.Audio ||
		first.ConnectionPort != 9010 {
		t.Fatalf("camera metadata after refresh = %+v, found %v", first, found)
	}
	// The metadata shared with the first discovery was not modified.
	if second, _ := manager.Camera("192.168.10.21"); second.Metadata.FirmwareVersion != "fw-1" ||
		second.Metadata.WiFiSSID != "local-network" || !*second.Metadata.Capabilities.Audio {
		t.Fatalf("refreshing one camera changed another: %+v", second.Metadata)
	}
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return []netvue.DiscoveryResult{{
			Host: "192.168.10.20", ConnectionPort: 9020,
		}}, nil
	}
	request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusOK)
	first, found = manager.Camera("192.168.10.20")
	if !found || first.Metadata == nil ||
		first.Metadata.SerialNumber != "duplicate-serial" ||
		first.Metadata.FirmwareVersion != "fw-2" ||
		first.Metadata.WiFiSSID != "" || first.Metadata.Capabilities != nil ||
		first.ConnectionPort != 9020 {
		t.Fatalf("camera metadata after omitted fields = %+v, found %v", first, found)
	}
	if got := starts.Load(); got != 2 {
		t.Fatalf("metadata refresh restarted camera sessions: starts = %d, want 2", got)
	}
	status := request(t, handler, http.MethodGet, "/api/v1/status", "", http.StatusOK)
	var managerStatus struct {
		Cameras []Camera `json:"cameras"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &managerStatus); err != nil {
		t.Fatal(err)
	}
	foundUpdatedFirmware := false
	for _, camera := range managerStatus.Cameras {
		if camera.Host == "192.168.10.20" {
			foundUpdatedFirmware = camera.Metadata != nil &&
				camera.Metadata.FirmwareVersion == "fw-2"
		}
	}
	if !foundUpdatedFirmware {
		t.Fatalf("status API did not expose updated firmware: %s", status.Body.String())
	}
}

func TestManagerHTTPDiscoveryConcurrentAndShutdown(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	started := make(chan struct{})
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	handler := manager.Handler()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, httptest.NewRequest(http.MethodPost, "/api/v1/discovery", nil))
		done <- result
	}()
	waitForSignal(t, started, "discovery")
	request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusConflict)
	if err := manager.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.Code != http.StatusServiceUnavailable {
			t.Fatalf("canceled discovery status = %d", result.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("discovery did not stop on shutdown")
	}
	request(t, handler, http.MethodPost, "/api/v1/discovery", "", http.StatusServiceUnavailable)
}

func TestManagerHTTPRejectsInvalidRequestsAndReportsMissingDelete(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	handler := manager.Handler()
	for _, test := range []struct {
		name string
		body string
	}{
		{"invalid stream", `{"host":"192.168.10.20","stream_name":"../invalid"}`},
		{"unknown field", `{"host":"192.168.10.20","stream_name":"valid","extra":true}`},
		{"trailing JSON", `{"host":"192.168.10.20","stream_name":"valid"} {"extra":true}`},
		{"body over 4 KiB", `{"host":"192.168.10.20","stream_name":"valid"` + strings.Repeat(" ", 4096) + `}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			request(t, handler, http.MethodPost, "/api/v1/cameras", test.body, http.StatusBadRequest)
		})
	}
	request(t, handler, http.MethodDelete, "/api/v1/cameras/192.168.10.20", "", http.StatusNotFound)
	if cameras := manager.Cameras(); len(cameras) != 0 {
		t.Fatalf("cameras added by invalid requests: %+v", cameras)
	}
}

func TestManagerHTTPStopsAndRestartsCamera(t *testing.T) {
	var starts atomic.Int32
	started := make(chan struct{}, 2)
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		starts.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		return nil
	})
	handler := manager.Handler()
	request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"living_room"}`, http.StatusAccepted)
	waitForSignal(t, started, "camera session")

	request(t, handler, http.MethodPost, "/api/v1/cameras/192.168.10.20/stop", "", http.StatusOK)
	if camera, found := manager.Camera("192.168.10.20"); !found || camera.State != stateStopped {
		t.Fatalf("camera after stop = %+v, found = %v", camera, found)
	}

	request(t, handler, http.MethodPost, "/api/v1/cameras/192.168.10.20/start", "", http.StatusAccepted)
	waitForSignal(t, started, "camera restart")
	if got := starts.Load(); got != 2 {
		t.Fatalf("session starts = %d, want 2", got)
	}
}

func TestManagerHasNoPersistentCameraState(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	if got := manager.Cameras(); len(got) != 0 {
		t.Fatalf("new manager cameras = %v", got)
	}
}

func TestControlAPIListensOffTheLoopbackOnlyWithAToken(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8765", "127.0.0.1:18765"} {
		if err := validateListenAddress(address, false); err != nil {
			t.Errorf("validateListenAddress(%q) error = %v", address, err)
		}
	}
	for _, address := range []string{"0.0.0.0:8765", "[::]:8765"} {
		if err := validateListenAddress(address, false); err == nil {
			t.Errorf("validateListenAddress(%q) accepted a non-loopback address without a token", address)
		}
		if err := validateListenAddress(address, true); err != nil {
			t.Errorf("validateListenAddress(%q, token) error = %v", address, err)
		}
	}
	// The healthcheck calls 127.0.0.1: another IP would make the bridge unhealthy.
	for _, address := range []string{"localhost:8765", "192.168.10.2", "0.0.0.0:0",
		"192.168.10.2:8765", "[::1]:8765", "127.0.0.2:8765"} {
		if err := validateListenAddress(address, true); err == nil {
			t.Errorf("validateListenAddress(%q) accepted an invalid address", address)
		}
	}
}

func TestRTSPListensOnAnyPortOffTheLoopbackOnlyWithAToken(t *testing.T) {
	for address, authenticated := range map[string]bool{
		"127.0.0.1:8554": false, "127.0.0.1:8555": false, "0.0.0.0:8554": true, "[::]:9554": true,
		"127.0.0.1:1": false, "127.0.0.1:65535": false,
	} {
		if err := validateRTSPAddress(address, authenticated); err != nil {
			t.Errorf("validateRTSPAddress(%q, %v) error = %v", address, authenticated, err)
		}
	}
	for _, address := range []string{"0.0.0.0:8554", "[::]:8554"} {
		if err := validateRTSPAddress(address, false); err == nil {
			t.Errorf("validateRTSPAddress(%q) accepted a non-loopback address without a token", address)
		}
	}
	// Frigate on the bridge's host reads the loopback: a single other IP would cut it off.
	// Readers find the streams at a fixed port: never an ephemeral one.
	for _, address := range []string{"127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:rtsp", "localhost:8554",
		"127.0.0.1", "192.168.10.2:8554", "[::1]:8554", "127.0.0.2:8554"} {
		if err := validateRTSPAddress(address, true); err == nil {
			t.Errorf("validateRTSPAddress(%q) accepted an invalid address", address)
		}
	}
}

// The stream URLs and the status give the port the RTSP server listens on:
// Home Assistant and Frigate read the streams there.
func TestManagerPublishesTheRTSPServerPort(t *testing.T) {
	server, err := netvue.ListenRTSP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	manager, err := New(context.Background(), "192.168.10.2", server)
	if err != nil {
		t.Fatal(err)
	}
	manager.runSession = func(ctx context.Context, _, _, _, _ string, _ *netvue.LiveTalkback, _ *slog.Logger,
		_ func(netvue.SessionEvent)) error {
		<-ctx.Done()
		return nil
	}
	manager.runSubStream = nil
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	port := server.Port()
	if port == 0 || port == 8554 {
		t.Fatalf("ephemeral RTSP port = %d", port)
	}
	handler := manager.Handler()
	request(t, handler, http.MethodPost, "/api/v1/cameras",
		`{"host":"192.168.10.20","stream_name":"living_room"}`, http.StatusAccepted)
	camera, _ := manager.Camera("192.168.10.20")
	if want := fmt.Sprintf("rtsp://127.0.0.1:%d/living_room", port); camera.RTSPURL != want {
		t.Fatalf("RTSP URL = %q, want %q", camera.RTSPURL, want)
	}
	var status struct {
		RTSPPort int `json:"rtsp_port"`
	}
	if err := json.Unmarshal(request(t, handler, http.MethodGet, "/api/v1/status", "", http.StatusOK).Body.Bytes(),
		&status); err != nil || status.RTSPPort != port {
		t.Fatalf("status rtsp_port = %d (%v), want %d", status.RTSPPort, err, port)
	}
}

func TestRTSPPasswordIsDerivedFromTheAPIToken(t *testing.T) {
	// Same value as rtsp.py's rtsp_password: Home Assistant derives it too.
	if got := RTSPPassword("0123456789abcdef-token"); got != "ed37bd689a9995a470cb30b018eeeb7f" {
		t.Fatalf("RTSPPassword = %s", got)
	}
	if RTSPPassword("a-token-0123456789") == RTSPPassword("another-token-0123") ||
		len(RTSPPassword("a-token-0123456789")) != 32 {
		t.Fatal("RTSP password not derived from the token")
	}
}

func TestAPITokenComesFromItsFile(t *testing.T) {
	t.Setenv(apiTokenFileEnv, "")
	if token, err := APIToken(); token != "" || err != nil {
		t.Fatalf("unset APIToken() = %q, %v", token, err)
	}
	path := filepath.Join(t.TempDir(), "token")
	t.Setenv(apiTokenFileEnv, path)
	if _, err := APIToken(); err == nil {
		t.Fatal("missing token file accepted")
	}
	for content, want := range map[string]string{
		"short\n": "", "  0123456789abcdef-token\n": "0123456789abcdef-token",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		token, err := APIToken()
		if token != want || (want == "") != (err != nil) {
			t.Errorf("APIToken(%q) = %q, %v", content, token, err)
		}
	}
}

func TestControlAPIWithATokenRefusesOtherClients(t *testing.T) {
	const token = "0123456789abcdef-token"
	auth, err := newWebAuth("", token)
	if err != nil {
		t.Fatal(err)
	}
	handler := auth.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for header, want := range map[string]int{
		"":                      http.StatusUnauthorized,
		"Bearer wrong":          http.StatusUnauthorized,
		token:                   http.StatusUnauthorized,
		"Bearer " + token + "x": http.StatusUnauthorized,
		"Bearer " + token:       http.StatusOK,
	} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
		if header != "" {
			request.Header.Set("Authorization", header)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Errorf("Authorization %q: status %d, want %d", header, response.Code, want)
		}
		if want == http.StatusUnauthorized && response.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("Authorization %q: no WWW-Authenticate challenge", header)
		}
	}
}

func TestRunWithATokenServesOnlyAuthenticatedRequests(t *testing.T) {
	const token = "0123456789abcdef-token"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- run(ctx, "192.168.10.2", address, "127.0.0.1:0", token) }()
	defer func() {
		cancel()
		if err := <-result; err != nil {
			t.Errorf("run() error = %v", err)
		}
	}()
	status := func(authorization string) int {
		request, _ := http.NewRequest(http.MethodGet, "http://"+address+"/api/v1/status", nil)
		if authorization != "" {
			request.Header.Set("Authorization", authorization)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return 0
		}
		response.Body.Close()
		return response.StatusCode
	}
	deadline := time.Now().Add(2 * time.Second)
	for status("") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := status(""); got != http.StatusUnauthorized {
		t.Fatalf("status without token = %d", got)
	}
	if got := status("Bearer " + token); got != http.StatusOK {
		t.Fatalf("status with token = %d", got)
	}
}

// With a token, the RTSP server asks readers off the loopback for credentials;
// a loopback reader, the only one these tests have, is let in either way.
func TestRunWithATokenRequiresRTSPCredentials(t *testing.T) {
	type credentials struct{ user, password string }
	required := make(chan credentials, 1)
	previous := requireRTSPCredentials
	requireRTSPCredentials = func(server *netvue.RTSPServer, user, password string) {
		required <- credentials{user, password}
		previous(server, user, password)
	}
	t.Cleanup(func() { requireRTSPCredentials = previous })
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // run configures the servers, then stops
	for _, token := range []string{"", "0123456789abcdef-token"} {
		if err := run(ctx, "192.168.10.2", "127.0.0.1:0", "127.0.0.1:0", token); err != nil {
			t.Fatalf("run(token %q) = %v", token, err)
		}
		select {
		case got := <-required:
			if want := (credentials{RTSPUser, RTSPPassword(token)}); token == "" || got != want {
				t.Errorf("token %q: RTSP credentials %+v, want %+v", token, got, want)
			}
		default:
			if token != "" {
				t.Error("RTSP readers off the loopback need no credentials with a token")
			}
		}
	}
}

func TestRunStopsControlAPIWhenContextIsCanceled(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- run(ctx, "192.168.10.2", address, "127.0.0.1:0", "")
	}()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", address, 10*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			cancel()
			select {
			case err := <-result:
				if err != nil {
					t.Fatalf("Run() shutdown error = %v", err)
				}
				return
			case <-time.After(time.Second):
				t.Fatal("Run() did not stop after cancellation")
			}
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	t.Fatal("control API did not start")
}

// During a stack update the previous bridge may still hold the RTSP port.
func TestRunWaitsForTheRTSPPortThenGivesUp(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	previous := rtspListenRetry
	rtspListenRetry = 1500 * time.Millisecond
	t.Cleanup(func() { rtspListenRetry = previous })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	api := free.Addr().String()
	_ = free.Close()
	started := time.Now()
	err = run(context.Background(), "192.168.10.2", api, busy.Addr().String(), "")
	if err == nil || time.Since(started) < time.Second {
		t.Fatalf("run() = %v after %v, want an error after retrying", err, time.Since(started))
	}
	// Freed in time: the bridge starts.
	address := busy.Addr().String()
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = busy.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := run(ctx, "192.168.10.2", api, address, ""); err != nil {
		t.Fatalf("run() after the port was freed = %v", err)
	}
}

// A stopped RTSP server leaves every camera dark: the bridge must exit so that
// Swarm restarts it, instead of keeping a healthy control API.
func TestRunFailsWhenTheRTSPServerStops(t *testing.T) {
	servers := make(chan *netvue.RTSPServer, 1)
	previous := listenRTSP
	listenRTSP = func(address string) (*netvue.RTSPServer, error) {
		server, err := previous(address)
		if err == nil {
			servers <- server
		}
		return server, err
	}
	t.Cleanup(func() { listenRTSP = previous })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	api := free.Addr().String()
	_ = free.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- run(ctx, "192.168.10.2", api, "127.0.0.1:0", "") }()
	select {
	case server := <-servers:
		server.Close()
	case <-ctx.Done():
		t.Fatal("the RTSP server did not start")
	}
	if err := <-result; err == nil || ctx.Err() != nil {
		t.Fatalf("run() = %v (context %v), want an error as soon as the RTSP server stops", err, ctx.Err())
	}
}

// AddCamera adds a camera as the API does. added is false for an existing identical camera.
func (manager *Manager) AddCamera(host, streamName, quality string) (Camera, bool, error) {
	return manager.addAndSaveCamera(addCameraRequest{Host: host, StreamName: streamName, Quality: quality})
}

// newTestManager runs each camera's main session as run(ctx, source, host,
// rtspURL); tests that need its other arguments replace runSession.
func newTestManager(t testing.TB, run func(context.Context, string, string, string) error) *Manager {
	t.Helper()
	manager, err := newManager(context.Background(), "192.168.10.2")
	if err != nil {
		t.Fatalf("newManager() error = %v", err)
	}
	manager.runSession = func(
		ctx context.Context, source, host, rtspURL, _ string, _ *netvue.LiveTalkback, _ *slog.Logger,
		_ func(netvue.SessionEvent),
	) error {
		return run(ctx, source, host, rtspURL)
	}
	// No search leaves a test: real cameras may share the network.
	manager.discoverCamera = func(context.Context, string, string) (netvue.DiscoveryResult, error) {
		return netvue.DiscoveryResult{}, netvue.ErrDiscoveryTimeout
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Errorf("Manager.Close() error = %v", err)
		}
	})
	return manager
}

func request(t *testing.T, handler http.Handler, method, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	result := httptest.NewRecorder()
	handler.ServeHTTP(result, httptest.NewRequest(method, path, strings.NewReader(body)))
	if result.Code != want {
		t.Fatalf("%s %s: status = %d, want %d, body = %s", method, path, result.Code, want, result.Body.String())
	}
	return result
}

func waitForSignal(t *testing.T, started <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatalf("%s did not start", description)
	}
}

func waitForStart(t *testing.T, started <-chan int32, want int32) {
	t.Helper()
	select {
	case got := <-started:
		if got != want {
			t.Fatalf("session start sequence = %d, want %d", got, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("session %d did not start", want)
	}
}

// waitForState waits for the lifecycle of the camera's session.
func waitForState(t *testing.T, manager *Manager, host, lifecycle string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if lifecycleOf(manager, host) == lifecycle {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("camera lifecycle = %q, want %q", lifecycleOf(manager, host), lifecycle)
}

func lifecycleOf(manager *Manager, host string) string {
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	if session := manager.cameras[host]; session != nil {
		return session.lifecycle
	}
	return ""
}

func TestUpdateCameraChangesItInPlace(t *testing.T) {
	started := make(chan string, 4)
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		started <- host
		<-ctx.Done()
		return nil
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	api := manager.Handler()
	for _, host := range []string{"192.168.10.20", "192.168.10.21"} {
		request(t, api, http.MethodPost, "/api/v1/cameras",
			`{"host":"`+host+`","stream_name":"camera_`+host[len(host)-2:]+`"}`, http.StatusAccepted)
		waitForSignal(t, wait(started, host), "session of "+host)
	}

	// The name alone: the session goes on.
	request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.20", `{"name":"Garage"}`, http.StatusOK)
	// The address and quality: the session moves, under the same stream.
	moved := request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.20",
		`{"host":"192.168.10.30","quality":"sd"}`, http.StatusOK)
	waitForSignal(t, wait(started, "192.168.10.30"), "session at the new address")
	var camera Camera
	if err := json.Unmarshal(moved.Body.Bytes(), &camera); err != nil || camera.Host != "192.168.10.30" ||
		camera.StreamName != "camera_20" || camera.Quality != qualitySD || camera.Name != "Garage" ||
		camera.State != stateReconnecting {
		t.Fatalf("moved camera = %+v, %v", camera, err)
	}
	if _, found := manager.Camera("192.168.10.20"); found {
		t.Fatal("camera left at its previous address")
	}
	saved, _ := os.ReadFile(manager.camerasFile)
	if !strings.Contains(string(saved), `{"host":"192.168.10.30","stream_name":"camera_20","quality":"sd","name":"Garage"}`) {
		t.Fatalf("saved cameras = %s", saved)
	}

	for _, test := range []struct{ path, body string }{
		{"/api/v1/cameras/192.168.10.30", `{"host":"192.168.10.21"}`}, // taken
	} {
		request(t, api, http.MethodPatch, test.path, test.body, http.StatusConflict)
	}
	request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.99", `{"name":"x"}`, http.StatusNotFound)
	for _, body := range []string{`{"host":"8.8.8.8"}`, `{"quality":"4k"}`, `{"name":"a\u0001"}`,
		`{"stream_name":"other"}`, `{"frigate":"copy"}`, `{"host":"192.168.10.2"}`} {
		request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.30", body, http.StatusBadRequest)
	}
	if camera, _ := manager.Camera("192.168.10.30"); camera.StreamName != "camera_20" || camera.Quality != qualitySD {
		t.Fatalf("camera changed by a refused request: %+v", camera)
	}
}

// A change is applied whole, once the old session has ended: the caller
// leaving meanwhile does not leave the camera stopped, and a second change
// waiting for the first keeps what it did not ask to change.
func TestUpdateCameraFinishesAndKeepsAnEarlierChange(t *testing.T) {
	started, stopping := make(chan string, 8), make(chan string, 8)
	manager := newTestManager(t, func(ctx context.Context, _, host, _ string) error {
		started <- host
		<-ctx.Done()
		stopping <- host
		time.Sleep(200 * time.Millisecond)
		return nil
	})
	api := manager.Handler()
	request(t, api, http.MethodPost, "/api/v1/cameras", `{"host":"192.168.10.20","stream_name":"garage"}`, http.StatusAccepted)
	waitForSignal(t, wait(started, "192.168.10.20"), "first session")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	moved := "192.168.10.30"
	_, _ = manager.UpdateCamera(ctx, "192.168.10.20", updateCameraRequest{Host: &moved})
	waitForSignal(t, wait(started, moved), "session at the new address")
	if camera, found := manager.Camera(moved); !found || camera.State != stateReconnecting {
		t.Fatalf("camera after a caller left = %+v, %v", camera, found)
	}

	quality := make(chan struct{})
	go func() {
		defer close(quality)
		request(t, api, http.MethodPatch, "/api/v1/cameras/"+moved, `{"quality":"sd"}`, http.StatusOK)
	}()
	waitForSignal(t, wait(stopping, moved), "first change under way")
	request(t, api, http.MethodPatch, "/api/v1/cameras/"+moved, `{"name":"Garage"}`, http.StatusOK)
	<-quality
	if camera, _ := manager.Camera(moved); camera.Quality != qualitySD || camera.Name != "Garage" {
		t.Fatalf("camera after two changes = %+v", camera)
	}
}

// wait returns a channel closed once host is read from started.
func wait(started <-chan string, host string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		for got := range started {
			if got == host {
				close(done)
				return
			}
		}
	}()
	return done
}

func TestRestoreReadsTheCamerasOfEarlierVersions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cameras.json")
	// 0.23 marked the cameras of the web interface; 0.24 kept their Frigate link,
	// which the bridge no longer has (#15).
	if err := os.WriteFile(file, []byte(`[{"host":"192.168.10.20","stream_name":"garage","managed_by":"web"},`+
		`{"host":"192.168.10.21","stream_name":"jardin","frigate":"link","frigate_name":"Jardin","frigate_key":"jardin"},`+
		`{"host":"192.168.10.22","stream_name":"porte","frigate":{"mode":""}}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	newRestoredManager := func() *Manager {
		manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
			<-ctx.Done()
			return nil
		})
		manager.camerasFile = file
		return manager
	}
	manager := newRestoredManager()
	if err := manager.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	if cameras := manager.Cameras(); len(cameras) != 3 {
		t.Fatalf("restored cameras = %+v", cameras)
	}
	api := manager.Handler()
	if status := request(t, api, http.MethodGet, "/api/v1/status", "", http.StatusOK).Body.String(); strings.Contains(status, "frigate") {
		t.Fatalf("status names Frigate: %s", status)
	}
	request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.21", `{"frigate":"link"}`, http.StatusBadRequest)
	// The next save drops the old fields.
	request(t, api, http.MethodPatch, "/api/v1/cameras/192.168.10.21", `{"name":"Jardin"}`, http.StatusOK)
	if saved, _ := os.ReadFile(file); strings.Contains(string(saved), "frigate") {
		t.Fatalf("saved cameras = %s", saved)
	}

	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Started without its cameras, the bridge would have Home Assistant remove them.
	if err := newRestoredManager().restoreCameras(); err == nil {
		t.Fatal("unreadable cameras file accepted")
	}
}

func TestInstanceIDIsKeptNextToTheCameras(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bridge_id")
	first, err := loadInstanceID(file)
	if err != nil || len(first) != 32 {
		t.Fatalf("new identity = %q, %v", first, err)
	}
	if again, err := loadInstanceID(file); err != nil || again != first {
		t.Fatalf("identity after a restart = %q, %v; want %q", again, err, first)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadInstanceID(file); err == nil {
		t.Fatal("empty identity file accepted")
	}

	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error { <-ctx.Done(); return nil })
	status := request(t, manager.Handler(), http.MethodGet, "/api/v1/status", "", http.StatusOK)
	if !strings.Contains(status.Body.String(), `"instance_id":"`+manager.instanceID+`"`) || len(manager.instanceID) != 32 {
		t.Fatalf("status = %s", status.Body)
	}
}

// The logs name a camera by its current name, also after a rename that keeps
// its session running.
func TestSessionLogsFollowCameraRename(t *testing.T) {
	var logs lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	stop := make(chan struct{})
	started := make(chan struct{}, 2)
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		started <- struct{}{}
		select {
		case <-stop:
			return errors.New("camera rejected")
		case <-ctx.Done():
			return nil
		}
	})
	name, renamed := "Front door", "Porch"
	if _, _, err := manager.addAndSaveCamera(addCameraRequest{
		Host: "192.168.10.20", StreamName: "front_door", Name: &name,
	}); err != nil {
		t.Fatal(err)
	}
	<-started // the session's logger exists: the rename must reach it
	if _, err := manager.UpdateCamera(context.Background(), "192.168.10.20", updateCameraRequest{Name: &renamed}); err != nil {
		t.Fatal(err)
	}
	close(stop)
	waitForState(t, manager, "192.168.10.20", stateFailed)
	if len(started) != 0 {
		t.Fatal("the rename restarted the session")
	}
	if text := logs.String(); !strings.Contains(text, `msg="Camera supervisor stopped" camera=Porch host=192.168.10.20 error=`) {
		t.Fatalf("supervisor message without the camera's current name and address:\n%s", text)
	}
}

// A change the bridge cannot save stays applied, but is answered 500: a
// restarted bridge would lose it.
func TestUnsavedCameraChangeAnswers500(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	handler := manager.Handler()
	request(t, handler, http.MethodPost, "/api/v1/cameras", `{"host":"192.168.10.20","stream_name":"garage"}`,
		http.StatusAccepted)
	// Saved by the addition itself, not by a later change.
	if saved, err := os.ReadFile(manager.camerasFile); err != nil ||
		string(saved) != `[{"host":"192.168.10.20","stream_name":"garage","quality":"hd"}]` {
		t.Fatalf("cameras file after the first addition = %s, %v", saved, err)
	}
	// A directory in the temporary file's place makes every save fail, even as root.
	if err := os.Mkdir(manager.camerasFile+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/cameras", `{"host":"192.168.10.21","stream_name":"garden"}`},
		{http.MethodPatch, "/api/v1/cameras/192.168.10.20", `{"name":"Garage"}`},
		{http.MethodPatch, "/api/v1/cameras/192.168.10.21", `{"quality":"sd"}`},
		{http.MethodDelete, "/api/v1/cameras/192.168.10.21", ""},
	} {
		response := request(t, handler, change.method, change.path, change.body, http.StatusInternalServerError)
		if !strings.Contains(response.Body.String(), "not saved") {
			t.Errorf("%s %s: %s", change.method, change.path, response.Body)
		}
	}
	if camera, found := manager.Camera("192.168.10.20"); !found || camera.Name != "Garage" {
		t.Fatalf("renamed camera = %+v, found %v", camera, found)
	}
	if _, found := manager.Camera("192.168.10.21"); found {
		t.Fatal("deleted camera still there")
	}
}

// A deletion the client gives up on still finishes: the camera is not left
// stopped in the list.
func TestAbandonedDeleteStillDeletesTheCamera(t *testing.T) {
	ending := make(chan struct{})
	end := sync.OnceFunc(func() { close(ending) })
	defer end()
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		<-ending
		return nil
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	if _, _, err := manager.AddCamera("192.168.10.20", "garage", ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := manager.DeleteCamera(ctx, "192.168.10.20")
		result <- err
	}()
	waitForState(t, manager, "192.168.10.20", stateStopping)
	cancel()
	select {
	case err := <-result:
		t.Fatalf("DeleteCamera() = %v before its session ended", err)
	case <-time.After(50 * time.Millisecond):
	}
	end()
	if err := <-result; err != nil {
		t.Fatalf("DeleteCamera() = %v", err)
	}
	if camera, found := manager.Camera("192.168.10.20"); found {
		t.Fatalf("camera left after its deletion: %+v", camera)
	}
	if saved, err := os.ReadFile(manager.camerasFile); err != nil || string(saved) != "[]" {
		t.Fatalf("cameras file = %s, %v", saved, err)
	}
}

// The end of a video gap (10 s or more without a frame) is logged with its length.
func TestVideoGapIsLoggedWhenFramesResume(t *testing.T) {
	var logs lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	if _, _, err := manager.AddCamera("192.168.10.20", "garage", ""); err != nil {
		t.Fatal(err)
	}
	manager.mu.RLock()
	session := manager.cameras["192.168.10.20"]
	done := session.done
	manager.mu.RUnlock()
	now := time.Now()
	manager.observeSession(session, done, netvue.SessionEvent{FrameAt: now.Add(-15 * time.Second)})
	manager.observeSession(session, done, netvue.SessionEvent{FrameAt: now.Add(-14 * time.Second)})
	if text := logs.String(); strings.Contains(text, "resumed") {
		t.Fatalf("video resumed without a gap:\n%s", text)
	}
	manager.observeSession(session, done, netvue.SessionEvent{FrameAt: now})
	want := `level=INFO msg="Camera video resumed" camera=garage host=192.168.10.20 downtime=14s`
	if text := logs.String(); !strings.Contains(text, want) {
		t.Fatalf("logs lack %q:\n%s", want, text)
	}
}
