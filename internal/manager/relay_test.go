package manager

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

// relayManager is a cloud test manager whose relay sessions run as run.
func relayManager(t *testing.T, fake *cloudtest.Cloud, run func(ctx context.Context, serial, quality string) error) *Manager {
	t.Helper()
	manager := newCloudManager(t, fake)
	manager.runRelay = func(ctx context.Context, serial, _, quality string, _ *netvue.LiveTalkback, _ *slog.Logger,
		_ func(netvue.SessionEvent)) error {
		return run(ctx, serial, quality)
	}
	return manager
}

func untilCanceled(ctx context.Context, _, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

// The whole chain: the account's ticket, the relay, the camera's LIVE
// session and the bridge's stream.
func TestRelayCameraStreamsThroughTheRelay(t *testing.T) {
	server, err := netvue.ListenRTSP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	camera := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(managerCameraGroup), SerialNumber: "SN1",
		Audio: true})
	relay := netvuetest.StartRelay(t, camera)
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	fake.SetRelay("SN1", func() (string, string) { return relay.Address(), relay.Ticket() })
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
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	manager.cloudEndpoints, manager.cloudHTTP = fake.Endpoints(), fake.HTTPClient()
	manager.relayRoots, manager.relayName = relay.Roots, "relay.test"
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)

	added := request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"relay-SN1","stream_name":"away","relay_quality":"sd"}`, http.StatusAccepted)
	var status Camera
	if err := json.Unmarshal(added.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Connection != connectionRelay || status.Quality != qualityHD || status.RelayQuality != qualitySD ||
		status.SubStream != nil ||
		status.Metadata == nil || status.Metadata.SerialNumber != "SN1" {
		t.Fatalf("added camera = %+v", status)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		current, _ := manager.Camera("relay-SN1")
		if current.State == stateLive && current.Health.Width == 64 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no video through the relay: %+v, health %+v", current, current.Health)
		}
	}
	logins := relay.Logins()
	if len(logins) != 1 || logins[0].ClientID != "guest_b" || !logins[0].Accepted {
		t.Fatalf("relay logins = %+v", logins)
	}
	if state := camera.State(); state.Logins != 0 || !reflect.DeepEqual(state.Qualities, []int{netvue.QualitySD}) {
		t.Fatalf("camera state = %+v", state)
	}
}

func TestRelayCameraAddedSavedAndRestored(t *testing.T) {
	fake := newFakeCloud(t)
	var serials atomic.Value
	manager := relayManager(t, fake, func(ctx context.Context, serial, quality string) error {
		serials.Store(serial + " " + quality)
		return untilCanceled(ctx, serial, quality)
	})
	// The relay's quality is its own: the LAN's does not apply there.
	if _, added, err := manager.addAndSaveCamera(addCameraRequest{Host: "relay-SN9", StreamName: "away",
		Quality: qualityHD, RelayQuality: qualitySD}); err != nil || !added {
		t.Fatalf("add: added %v, error %v", added, err)
	}
	for deadline := time.Now().Add(time.Second); serials.Load() != "SN9 sd"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("relay session = %v, want SN9 in SD", serials.Load())
		}
	}
	camera, _ := manager.Camera("relay-SN9")
	// One relay session for the camera: no sub-stream.
	if camera.Connection != connectionRelay || camera.SubStream != nil || camera.State != stateReconnecting {
		t.Fatalf("camera = %+v", camera)
	}
	// Changing it restarts the relay session with the new one.
	hd := qualityHD
	if _, err := manager.UpdateCamera(context.Background(), "relay-SN9", updateCameraRequest{RelayQuality: &hd}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); serials.Load() != "SN9 hd"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("relay session = %v, want SN9 in HD", serials.Load())
		}
	}
	sd := qualitySD
	if _, err := manager.UpdateCamera(context.Background(), "relay-SN9", updateCameraRequest{RelayQuality: &sd}); err != nil {
		t.Fatal(err)
	}

	restored := relayManager(t, fake, untilCanceled)
	restored.camerasFile = manager.camerasFile
	if err := restored.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	again, found := restored.Camera("relay-SN9")
	if !found || again.Connection != connectionRelay || again.Quality != qualityHD || again.RelayQuality != qualitySD ||
		again.StreamName != "away" || again.Metadata == nil || again.Metadata.SerialNumber != "SN9" {
		t.Fatalf("restored camera = %+v (found %v)", again, found)
	}
}

// On the LAN the relay's quality is only kept: the session goes on.
func TestRelayQualityDoesNotRestartALANSession(t *testing.T) {
	var starts atomic.Int32
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		starts.Add(1)
		<-ctx.Done()
		return ctx.Err()
	})
	if _, _, err := manager.AddCamera("192.168.10.20", "garage", ""); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); starts.Load() != 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("session not started")
		}
	}
	for _, value := range []string{"sd", "bad"} {
		camera, err := manager.UpdateCamera(context.Background(), "192.168.10.20", updateCameraRequest{RelayQuality: &value})
		if value == "bad" {
			if !errors.Is(err, ErrInvalidCamera) {
				t.Fatalf("relay quality %q: error = %v", value, err)
			}
			continue
		}
		if err != nil || camera.RelayQuality != qualitySD || camera.Quality != qualityHD {
			t.Fatalf("camera = %+v, error %v", camera, err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if starts.Load() != 1 {
		t.Fatalf("%d session starts, want 1", starts.Load())
	}
}

func TestRelayHostsRefused(t *testing.T) {
	manager := relayManager(t, newFakeCloud(t), untilCanceled)
	for _, host := range []string{"relay-", "relay-a/b", "relay-a b", "RELAY-SN1", "relay-" + string(make([]byte, 65))} {
		if _, _, err := manager.AddCamera(host, "away", ""); !errors.Is(err, ErrInvalidCamera) {
			t.Errorf("AddCamera(%q) error = %v, want ErrInvalidCamera", host, err)
		}
	}
}

// The search offers the accounts' cameras that are neither the bridge's nor
// on the LAN.
func TestDiscoveryOffersRelayCandidates(t *testing.T) {
	fake := newFakeCloud(t)
	for _, serial := range []string{"SN-LAN", "SN-HERE", "SN-AWAY", "SN-RELAY"} {
		fake.AddCamera(serial, ourCameras, "owner_a", "guest_b")
	}
	manager := relayManager(t, fake, untilCanceled)
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return []netvue.DiscoveryResult{{Host: "192.168.10.30", ConnectionPort: 5555,
			Metadata: &netvue.DiscoveryMetadata{SerialNumber: "sn-lan"}}}, nil
	}
	search := func() map[string]json.RawMessage {
		var reply map[string]json.RawMessage
		result := request(t, manager.Handler(), http.MethodPost, "/api/v1/discovery?relay=1", "", http.StatusOK)
		if err := json.Unmarshal(result.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	// Without an account the search is the LAN's alone.
	if got := string(search()["relay"]); got != "[]" {
		t.Fatalf("relay candidates without an account = %s", got)
	}
	// Two accounts list the cameras: each is offered once.
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	addSerialCamera(t, manager, "192.168.10.20", "here", "SN-HERE")
	if _, _, err := manager.AddCamera("relay-SN-RELAY", "away", ""); err != nil {
		t.Fatal(err)
	}
	var candidates []RelayCandidate
	if err := json.Unmarshal(search()["relay"], &candidates); err != nil {
		t.Fatal(err)
	}
	want := []RelayCandidate{{Host: "relay-SN-AWAY", Name: "Camera SN-AWAY", SerialNumber: "SN-AWAY"}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("relay candidates = %+v, want %+v", candidates, want)
	}
	// A cloud outage leaves the LAN's search.
	fake.SetDown(true)
	if reply := search(); string(reply["relay"]) != "[]" || len(reply["cameras"]) < 10 {
		t.Fatalf("search during an outage = %s", reply)
	}
}

func TestRelayTicketComesFromTheServingAccount(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	fake.SetRelay("SN1", func() (string, string) { return "192.0.2.9:6699", "one-ticket" })
	manager := relayManager(t, fake, untilCanceled)
	if _, err := manager.relayTicket(context.Background(), "SN1"); !errors.Is(err, netvue.ErrRelayUnavailable) {
		t.Fatalf("ticket without an account: error = %v", err)
	}
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	ticket, err := manager.relayTicket(context.Background(), "SN1")
	if err != nil {
		t.Fatal(err)
	}
	// The owner's account ranks above the share.
	if want := (netvue.RelayTicket{Address: "192.0.2.9:6699", Ticket: "one-ticket", User: "owner_a"}); ticket != want {
		t.Fatalf("ticket = %+v, want %+v", ticket, want)
	}
}

// A relay session that fails asks the cloud again no sooner than the cloud
// is read; a LAN camera keeps its own pace.
func TestFailedRelayCameraRetriesAtTheCloudPace(t *testing.T) {
	manager := relayManager(t, newFakeCloud(t), untilCanceled)
	manager.settings.failedRetry, manager.settings.checkInterval = time.Minute, 5*time.Minute
	if got := manager.retryDelay(&cameraSession{Camera: Camera{Host: "relay-SN1"}}); got != 5*time.Minute {
		t.Errorf("relay retry delay = %v", got)
	}
	if got := manager.retryDelay(&cameraSession{Camera: Camera{Host: "192.168.10.20"}}); got != time.Minute {
		t.Errorf("LAN retry delay = %v", got)
	}
	manager.settings.failedRetry = time.Hour
	if got := manager.retryDelay(&cameraSession{Camera: Camera{Host: "relay-SN1"}}); got != time.Hour {
		t.Errorf("relay retry delay under a longer failed retry = %v", got)
	}
}

// An asleep relay camera stops as a LAN one does: the cloud read finds it by
// the serial its host carries.
func TestRelayCameraFollowsSleep(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.SetReported("SN1", "sleep", true)
	manager := relayManager(t, fake, untilCanceled)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if _, _, err := manager.AddCamera("relay-SN1", "away", ""); err != nil {
		t.Fatal(err)
	}
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	camera, _ := manager.Camera("relay-SN1")
	if camera.State != stateAsleep || camera.Cloud == nil || !camera.Cloud.Asleep {
		t.Fatalf("camera = %+v, cloud %+v", camera, camera.Cloud)
	}
}

// A camera moved between an address and the relay keeps its stream, and its
// serial: the cloud finds it by it.
func TestCameraMovesBetweenTheLANAndTheRelay(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := relayManager(t, fake, untilCanceled)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	addSerialCamera(t, manager, "192.168.10.20", "moving", "SN1")

	relayHost, address := "relay-SN1", "192.168.10.21"
	camera, err := manager.UpdateCamera(context.Background(), "192.168.10.20", updateCameraRequest{Host: &relayHost})
	if err != nil {
		t.Fatal(err)
	}
	if camera.Connection != connectionRelay || camera.StreamName != "moving" || camera.SubStream != nil ||
		camera.Metadata == nil || camera.Metadata.SerialNumber != "SN1" {
		t.Fatalf("camera moved to the relay = %+v", camera)
	}
	if candidates := manager.relayCandidates(context.Background(), nil); len(candidates) != 0 {
		t.Fatalf("its own camera offered again: %+v", candidates)
	}
	camera, err = manager.UpdateCamera(context.Background(), relayHost, updateCameraRequest{Host: &address})
	if err != nil {
		t.Fatal(err)
	}
	if camera.Connection != "" || camera.Host != address || camera.StreamName != "moving" {
		t.Fatalf("camera moved to the LAN = %+v", camera)
	}
}

// Asked without relay=1, as by the search that follows a camera on the LAN,
// the search does not ask the cloud.
func TestDiscoveryAsksTheCloudOnlyWhenAsked(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := relayManager(t, fake, untilCanceled)
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) { return nil, nil }
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	fake.SetDown(true)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/discovery", "", http.StatusOK)
	if result.Body.String() != "{\"cameras\":[]}\n" {
		t.Fatalf("discovery response = %q", result.Body.String())
	}
}

// followManager is a relay test manager with two accounts' worth of fake
// cloud, read once, whose LAN search answers found (serial by address).
func followManager(t *testing.T, fake *cloudtest.Cloud, found map[string]string) *Manager {
	t.Helper()
	manager := relayManager(t, fake, untilCanceled)
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		var results []netvue.DiscoveryResult
		for host, serial := range found {
			results = append(results, netvue.DiscoveryResult{Host: host, ConnectionPort: 5555,
				Metadata: &netvue.DiscoveryMetadata{SerialNumber: serial}})
		}
		return results, nil
	}
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	lanAddingDue(manager)
	return manager
}

// lanAddingDue lets the next check add the network's cameras, which a bridge
// first does one check interval after its start.
func lanAddingDue(manager *Manager) {
	manager.ignoredMu.Lock()
	manager.lastLANAdding = time.Time{}
	manager.ignoredMu.Unlock()
}

func follow(t *testing.T, manager *Manager) map[string]Camera {
	t.Helper()
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	manager.followAccounts(context.Background(), false)
	cameras := map[string]Camera{}
	for _, camera := range manager.Cameras() {
		cameras[camera.Host] = camera
	}
	return cameras
}

// The accounts' cameras become the bridge's: on the LAN when they answer
// there, through the relay otherwise, named as in the account.
func TestAccountCamerasAreAddedOnThePathThatReachesThem(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN-HOME", ourCameras, "owner_a")
	fake.AddCamera("SN-AWAY", ourCameras, "owner_a")
	manager := followManager(t, fake, map[string]string{"192.168.10.40": "SN-HOME"})
	cameras := follow(t, manager)
	home, away := cameras["192.168.10.40"], cameras["relay-SN-AWAY"]
	if len(cameras) != 2 || home.StreamName != "netvue_sn_home" || home.Name != "Camera SN-HOME" || home.Connection != "" ||
		away.StreamName != "netvue_sn_away" || away.Name != "Camera SN-AWAY" || away.Connection != connectionRelay ||
		home.Quality != qualityHD || away.RelayQuality != qualityHD {
		t.Fatalf("cameras = %+v", cameras)
	}
	// Followed again, nothing is added twice.
	if again := follow(t, manager); len(again) != 2 {
		t.Fatalf("cameras after a second read = %+v", again)
	}
}

func TestAutomaticAddingFollowsItsTwoSettings(t *testing.T) {
	for name, test := range map[string]struct {
		lan   bool
		relay string
		want  []string
	}{
		"both off": {false, "", nil},
		// On the LAN, owned or shared alike.
		"LAN only":     {true, "", []string{"192.168.10.40", "192.168.10.41"}},
		"relay, owned": {false, autoAddOwned, []string{"relay-SN-AWAY"}},
		// By default, every camera, shared ones too.
		"default": {defaultSettings.autoAddLAN, defaultSettings.autoAddRelay,
			[]string{"192.168.10.40", "192.168.10.41", "relay-SN-AWAY", "relay-SN-SHARED-AWAY"}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeCloud(t)
			fake.AddCamera("SN-HOME", ourCameras, "owner_a")
			fake.AddCamera("SN-AWAY", ourCameras, "owner_a")
			fake.AddCamera("SN-SHARED-HOME", ourCameras, "guest_b", "owner_a")
			fake.AddCamera("SN-SHARED-AWAY", ourCameras, "guest_b", "owner_a")
			manager := followManager(t, fake, map[string]string{"192.168.10.40": "SN-HOME", "192.168.10.41": "SN-SHARED-HOME"})
			manager.settings.autoAddLAN, manager.settings.autoAddRelay = test.lan, test.relay
			var hosts []string
			for host := range follow(t, manager) {
				hosts = append(hosts, host)
			}
			slices.Sort(hosts)
			if !reflect.DeepEqual(hosts, test.want) {
				t.Fatalf("cameras = %v, want %v", hosts, test.want)
			}
		})
	}
}

// A camera deleted from the bridge does not come back by itself, across a
// restart too; added by hand, it is the bridge's again.
func TestDeletedCameraIsNotAddedAgain(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN-AWAY", ourCameras, "owner_a")
	manager := followManager(t, fake, nil)
	if cameras := follow(t, manager); len(cameras) != 1 {
		t.Fatalf("cameras = %+v", cameras)
	}
	if deleted, err := manager.DeleteCamera(context.Background(), "relay-SN-AWAY"); err != nil || !deleted {
		t.Fatalf("delete: %v, %v", deleted, err)
	}
	if cameras := follow(t, manager); len(cameras) != 0 {
		t.Fatalf("deleted camera added again: %+v", cameras)
	}
	restarted := followManager(t, fake, nil)
	restarted.camerasFile = manager.camerasFile
	if err := restarted.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	if cameras := follow(t, restarted); len(cameras) != 0 {
		t.Fatalf("deleted camera added again after a restart: %+v", cameras)
	}
	if _, _, err := restarted.AddCamera("relay-SN-AWAY", "away", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.DeleteCamera(context.Background(), "relay-SN-AWAY"); err != nil {
		t.Fatal(err)
	}
	restarted.setIgnored("SN-AWAY", false)
	if cameras := follow(t, restarted); len(cameras) != 1 {
		t.Fatalf("camera no longer ignored not added: %+v", cameras)
	}
}

// A relay camera that answers on the LAN moves there; a LAN camera without
// video for a whole cloud interval, which does not answer either, moves to
// the relay; a shorter outage stays the LAN's.
func TestCamerasMoveToThePathThatReachesThem(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	found := map[string]string{}
	manager := followManager(t, fake, found)
	if cameras := follow(t, manager); cameras["relay-SN1"].Connection != connectionRelay {
		t.Fatalf("cameras = %+v", cameras)
	}
	found["192.168.10.41"] = "SN1"
	cameras := follow(t, manager)
	if home := cameras["192.168.10.41"]; len(cameras) != 1 || home.StreamName != "netvue_sn1" || home.Connection != "" {
		t.Fatalf("cameras after it answered on the LAN = %+v", cameras)
	}

	delete(found, "192.168.10.41")
	down := func(since time.Duration) {
		manager.mu.Lock()
		manager.cameras["192.168.10.41"].health.downSince = time.Now().Add(-since)
		manager.mu.Unlock()
	}
	down(manager.settings.relayAfter - time.Second)
	if cameras := follow(t, manager); cameras["192.168.10.41"].StreamName == "" {
		t.Fatalf("camera moved after a short outage: %+v", cameras)
	}
	manager.settings.relayAfter = 0
	down(24 * time.Hour)
	if cameras := follow(t, manager); cameras["192.168.10.41"].StreamName == "" {
		t.Fatalf("camera moved though the relay is never taken: %+v", cameras)
	}
	manager.settings.relayAfter = 2 * time.Minute
	down(manager.settings.relayAfter + time.Second)
	// Between two reads of the cloud, at the reconnections' pace.
	manager.followAccounts(context.Background(), true)
	cameras = follow(t, manager)
	if away := cameras["relay-SN1"]; len(cameras) != 1 || away.StreamName != "netvue_sn1" || away.Connection != connectionRelay {
		t.Fatalf("cameras after a long LAN outage = %+v", cameras)
	}
}

// Without an account that lists it, a LAN camera never leaves the LAN, and
// no search runs for nothing.
func TestCamerasOutsideTheAccountsStayAsTheyAre(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := followManager(t, fake, nil)
	manager.settings.autoAddLAN = false
	var searches atomic.Int32
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		searches.Add(1)
		return nil, nil
	}
	addSerialCamera(t, manager, "192.168.10.20", "known", "SN1")
	addSerialCamera(t, manager, "192.168.10.21", "other", "SN-NOT-LISTED")
	manager.mu.Lock()
	manager.cameras["192.168.10.21"].health.downSince = time.Now().Add(-time.Hour)
	manager.mu.Unlock()
	if cameras := follow(t, manager); len(cameras) != 2 || cameras["192.168.10.21"].StreamName != "other" {
		t.Fatalf("cameras = %+v", cameras)
	}
	if searches.Load() != 0 {
		t.Fatalf("%d searches, want none", searches.Load())
	}
}

// On the LAN a camera is added with or without an account: it is in the
// house. One without a serial is left to the search by hand, as it could not
// be remembered once deleted.
func TestLANCamerasAreAddedWithoutAnAccount(t *testing.T) {
	manager := relayManager(t, newFakeCloud(t), untilCanceled)
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return []netvue.DiscoveryResult{
			{Host: "192.168.10.50", ConnectionPort: 5555, Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN-A"}},
			{Host: "192.168.10.51", ConnectionPort: 5555},
		}, nil
	}
	// Not right after the start: Home Assistant first gives back the cameras of
	// a bridge that lost its data.
	if cameras := follow(t, manager); len(cameras) != 0 {
		t.Fatalf("cameras added right after the start: %+v", cameras)
	}
	lanAddingDue(manager)
	cameras := follow(t, manager)
	if camera := cameras["192.168.10.50"]; len(cameras) != 1 || camera.StreamName != "netvue_sn_a" || camera.Name != "" {
		t.Fatalf("cameras = %+v", cameras)
	}
	if _, err := manager.DeleteCamera(context.Background(), "192.168.10.50"); err != nil {
		t.Fatal(err)
	}
	due := func() { lanAddingDue(manager) }
	due()
	if cameras := follow(t, manager); len(cameras) != 0 {
		t.Fatalf("deleted camera added again: %+v", cameras)
	}
	manager.setIgnored("SN-A", false)
	// Within a check interval, nothing that asks for a check adds from the
	// network again: a device there cannot make the bridge search on.
	if cameras := follow(t, manager); len(cameras) != 0 {
		t.Fatalf("camera added twice within a check interval: %+v", cameras)
	}
	manager.settings.autoAddLAN = false
	due()
	if cameras := follow(t, manager); len(cameras) != 0 {
		t.Fatalf("camera added though the LAN's adding is off: %+v", cameras)
	}
	manager.settings.autoAddLAN = true
	if cameras := follow(t, manager); len(cameras) != 1 {
		t.Fatalf("camera not added once due: %+v", cameras)
	}
}

// A camera added by its address before its serial is known (asleep, turned
// off) may be one the accounts list: no relay camera is added next to it.
func TestNoRelayCameraNextToAnUnidentifiedOne(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := followManager(t, fake, nil)
	if _, _, err := manager.AddCamera("192.168.10.60", "typed", ""); err != nil {
		t.Fatal(err)
	}
	if cameras := follow(t, manager); len(cameras) != 1 {
		t.Fatalf("cameras = %+v, want the typed one alone", cameras)
	}
	// Known by its serial, it is the account's camera: still one.
	manager.updateDiscoveryMetadata(netvue.DiscoveryResult{Host: "192.168.10.60", ConnectionPort: 5555,
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN1"}})
	if cameras := follow(t, manager); len(cameras) != 1 || cameras["192.168.10.60"].Cloud == nil {
		t.Fatalf("cameras = %+v, want the typed one, read in the cloud", cameras)
	}
}

// A search that could not run, a client's being in progress, leaves the
// network's adding to the next check instead of a whole interval later.
func TestLANAddingWaitsForASearchThatRan(t *testing.T) {
	manager := relayManager(t, newFakeCloud(t), untilCanceled)
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return []netvue.DiscoveryResult{{Host: "192.168.10.50", ConnectionPort: 5555,
			Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN-A"}}}, nil
	}
	lanAddingDue(manager)
	manager.discoveryMu.Lock()
	if cameras := follow(t, manager); len(cameras) != 0 {
		t.Fatalf("cameras added during a client's search: %+v", cameras)
	}
	manager.discoveryMu.Unlock()
	if cameras := follow(t, manager); len(cameras) != 1 {
		t.Fatalf("cameras = %+v, want the network's camera at the next check", cameras)
	}
}

// Between two reads of the cloud, a camera the bridge moved to the relay
// comes back to the LAN as soon as it answers there, when the relay gives no
// video; a relay camera that streams, or one that was never on the LAN, waits
// for the next read, and nothing is added meanwhile.
func TestQuickCheckBringsACameraBackToTheLAN(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.AddCamera("SN-AWAY", ourCameras, "owner_a")
	found := map[string]string{"192.168.10.41": "SN1"}
	manager := followManager(t, fake, found)
	manager.runRelay = func(ctx context.Context, _, _, _ string, _ *netvue.LiveTalkback, _ *slog.Logger,
		_ func(netvue.SessionEvent)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	if cameras := follow(t, manager); len(cameras) != 2 {
		t.Fatalf("cameras = %+v", cameras)
	}
	var searches atomic.Int32
	search := manager.discoverLAN
	manager.discoverLAN = func(ctx context.Context, source string, duration time.Duration) ([]netvue.DiscoveryResult, error) {
		searches.Add(1)
		return search(ctx, source, 0)
	}
	quick := func() map[string]Camera {
		manager.followAccounts(context.Background(), true)
		cameras := map[string]Camera{}
		for _, camera := range manager.Cameras() {
			cameras[camera.Host] = camera
		}
		return cameras
	}
	// Nothing has failed: no search, though a relay camera exists.
	if quick(); searches.Load() != 0 {
		t.Fatalf("%d searches with nothing failed", searches.Load())
	}
	delete(found, "192.168.10.41")
	manager.mu.Lock()
	manager.cameras["192.168.10.41"].health.downSince = time.Now().Add(-manager.settings.relayAfter - time.Second)
	manager.mu.Unlock()
	if cameras := quick(); cameras["relay-SN1"].Connection != connectionRelay {
		t.Fatalf("camera not moved to the relay by the quick check: %+v", cameras)
	}
	// Its relay session gives no video: it is looked for, and found.
	found["192.168.10.42"] = "SN1"
	if cameras := quick(); cameras["192.168.10.42"].StreamName != "netvue_sn1" || len(cameras) != 2 {
		t.Fatalf("camera not back on the LAN by the quick check: %+v", cameras)
	}
	// A new camera of the network is not added by a quick check.
	found["192.168.10.50"] = "SN-NEW"
	lanAddingDue(manager)
	if cameras := quick(); len(cameras) != 2 {
		t.Fatalf("camera added by a quick check: %+v", cameras)
	}
}

// A camera the bridge moved to the relay, whose relay streams, is not looked
// for at the reconnections' pace: it has video, the next check is enough.
func TestQuickCheckLeavesAStreamingRelayCamera(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := followManager(t, fake, map[string]string{"192.168.10.41": "SN1"})
	manager.runRelay = func(ctx context.Context, _, _, _ string, _ *netvue.LiveTalkback, _ *slog.Logger,
		event func(netvue.SessionEvent)) error {
		event(netvue.SessionEvent{FrameAt: time.Now(), FrameRate: 12, Width: 640, Height: 360})
		<-ctx.Done()
		return ctx.Err()
	}
	follow(t, manager)
	relayHost := "relay-SN1"
	if _, err := manager.UpdateCamera(context.Background(), "192.168.10.41", updateCameraRequest{Host: &relayHost}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		if camera, _ := manager.Camera(relayHost); camera.State == stateLive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("relay session without video")
		}
	}
	var searches atomic.Int32
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		searches.Add(1)
		return nil, nil
	}
	manager.followAccounts(context.Background(), true)
	if searches.Load() != 0 {
		t.Fatalf("%d searches for a relay camera that streams", searches.Load())
	}
}

// Once nothing is ignored any more, the file holds an empty list, not null.
func TestIgnoredFileHoldsAnEmptyListOnceItEmpties(t *testing.T) {
	manager := &Manager{camerasFile: filepath.Join(t.TempDir(), "cameras.json")}
	manager.setIgnored("SN-A", true)
	manager.setIgnored("SN-A", false)
	data, err := os.ReadFile(manager.ignoredFile())
	if err != nil || string(data) != "[]" {
		t.Fatalf("ignored.json = %q, %v; want []", data, err)
	}
}
