package cloudtest

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
)

var ourCameras = cloud.Ability{CN: 546849463, CN2: 99548441, VI: 32}

func setup(t *testing.T) (*Cloud, *cloud.Client, *cloud.Client) {
	fake := New(t)
	fake.AddUser("owner@example.com", "owner-password", "owner_1")
	fake.AddUser("guest@example.com", "guest-password", "guest_2")
	fake.AddCamera("SERIAL1", ourCameras, "owner_1", "guest_2")
	owner := cloud.NewClient(cloud.NewAccount("owner@example.com", "owner-password"), fake.Endpoints(), fake.HTTPClient())
	guest := cloud.NewClient(cloud.NewAccount("guest@example.com", "guest-password"), fake.Endpoints(), fake.HTTPClient())
	return fake, owner, guest
}

func device(t *testing.T, client *cloud.Client) cloud.Device {
	devices, err := client.Devices(context.Background())
	if err != nil || len(devices) != 1 {
		t.Fatalf("Devices = %+v, %v", devices, err)
	}
	return devices[0]
}

func TestFakeCloudRejectsBadSignature(t *testing.T) {
	fake, owner, _ := setup(t)
	device(t, owner)
	request, _ := http.NewRequest(http.MethodGet, fake.Endpoints().Local+"/v1/devices/v3?type=all", nil)
	request.Header.Set("x-nvs-userid", "1000")
	request.Header.Set("x-nvs-signature", "forged")
	response, err := fake.HTTPClient().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged signature: HTTP %d", response.StatusCode)
	}
}

func TestFakeCloudRefusesWrongPassword(t *testing.T) {
	fake := New(t)
	fake.AddUser("owner@example.com", "owner-password", "owner_1")
	client := cloud.NewClient(cloud.NewAccount("owner@example.com", "wrong"), fake.Endpoints(), fake.HTTPClient())
	if err := client.Login(context.Background()); !errors.Is(err, cloud.ErrLoginRefused) {
		t.Fatalf("Login = %v, want ErrLoginRefused", err)
	}
}

func TestFakeCloudAppliesDesired(t *testing.T) {
	fake, owner, _ := setup(t)
	camera := device(t, owner)
	if camera.Ability != ourCameras || !camera.OwnedBy("owner_1") {
		t.Fatalf("device = %+v", camera)
	}
	if err := owner.UpdateShadow(context.Background(), camera, map[string]any{"flip": true}); err != nil {
		t.Fatal(err)
	}
	shadow, err := owner.Shadow(context.Background(), camera, true)
	if err != nil {
		t.Fatal(err)
	}
	if shadow.Reported["flip"] != true || shadow.Desired["flip"] != true {
		t.Fatalf("shadow = %+v", shadow)
	}
	if writes := fake.Writes("SERIAL1"); len(writes) != 1 || len(writes[0]) != 1 {
		t.Fatalf("writes = %v", writes)
	}
}

func TestFakeCloudSharedAccessRules(t *testing.T) {
	_, _, guest := setup(t)
	camera := device(t, guest)
	if camera.OwnedBy("guest_2") {
		t.Fatal("the guest owns the camera")
	}
	if _, err := guest.Shadow(context.Background(), camera, false); err != nil {
		t.Fatalf("shared read: %v", err)
	}
	if _, err := guest.Shadow(context.Background(), camera, true); !errors.Is(err, cloud.ErrForbidden) {
		t.Fatalf("type 1 read by a guest = %v, want ErrForbidden", err)
	}
	if err := guest.UpdateShadow(context.Background(), camera, map[string]any{"flip": true}); !errors.Is(err, cloud.ErrForbidden) {
		t.Fatalf("shared write = %v, want ErrForbidden", err)
	}
}

func TestFakeCloudCommands(t *testing.T) {
	fake, _, guest := setup(t)
	camera := device(t, guest)
	shadow, err := guest.Shadow(context.Background(), camera, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := guest.Command(context.Background(), camera, shadow.Reported, "control",
		map[string]any{"sleep": true}, false); err != nil {
		t.Fatal(err)
	}
	// Nothing acknowledges a command sent without a reply (QoS 0): the broker
	// applies it after the client has left.
	for deadline := time.Now().Add(5 * time.Second); fake.Reported("SERIAL1")["sleep"] != true; {
		if time.Now().After(deadline) {
			t.Fatal("sleep not applied")
		}
		time.Sleep(time.Millisecond)
	}
	reply, err := guest.Command(context.Background(), camera, shadow.Reported, "wifilist", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := reply["wifilist"].([]any); len(list) != 1 {
		t.Fatalf("wifilist reply = %v", reply)
	}
	if commands := fake.Commands("SERIAL1"); len(commands) != 2 || commands[0].Topic != "dc/SERIAL1/control" {
		t.Errorf("commands = %+v", commands)
	}
}

func TestFakeCloudFailures(t *testing.T) {
	fake, owner, _ := setup(t)
	fake.SetDown(true)
	if _, err := owner.Devices(context.Background()); !errors.Is(err, cloud.ErrUnavailable) {
		t.Fatalf("down: %v, want ErrUnavailable", err)
	}
	fake.SetDown(false)
	fake.FailNext(http.StatusBadGateway)
	if _, err := owner.Devices(context.Background()); !errors.Is(err, cloud.ErrUnavailable) {
		t.Fatalf("injected 502: %v, want ErrUnavailable", err)
	}
	device(t, owner)
}

func TestFakeCloudAlertsAndTimeZone(t *testing.T) {
	fake, owner, _ := setup(t)
	camera := device(t, owner)
	patch := map[string]any{"motion": map[string]any{"cooldownInS": 600}}
	if err := owner.PutAlertSettings(context.Background(), "SERIAL1", patch); err != nil {
		t.Fatal(err)
	}
	settings, err := owner.AlertSettings(context.Background(), "SERIAL1")
	if err != nil || settings["motion"].(map[string]any)["cooldownInS"] != float64(600) {
		t.Fatalf("alerts = %v, %v", settings, err)
	}
	if len(fake.AlertWrites("SERIAL1")) != 1 {
		t.Error("alert write not recorded")
	}
	if err := owner.SetTimeZone(context.Background(), camera, cloud.TimeZone{Name: "Europe/London"}); err != nil {
		t.Fatal(err)
	}
	if zone, err := owner.TimeZone(context.Background(), camera); err != nil || zone.Name != "Europe/London" {
		t.Fatalf("zone = %+v, %v", zone, err)
	}
	if err := owner.Rename(context.Background(), camera, "Garden"); err != nil {
		t.Fatal(err)
	}
	if renamed := device(t, owner); renamed.Name != "Garden" {
		t.Errorf("name = %q", renamed.Name)
	}
}

func TestSignUpThenLogin(t *testing.T) {
	fake := New(t)
	client := cloud.NewClient(cloud.NewAccount("new@example.com", "Exemple2026"), fake.Endpoints(), fake.HTTPClient())
	if err := client.SignUp(context.Background(), "fr"); err != nil {
		t.Fatal(err)
	}
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	// As the real cloud, the user name is not the e-mail.
	if name := client.Username(); name == "" || name == "new@example.com" {
		t.Errorf("user name %q", name)
	}
}

func TestSignUpExistingEmail(t *testing.T) {
	fake, _, _ := setup(t)
	client := cloud.NewClient(cloud.NewAccount("owner@example.com", "Other2026"), fake.Endpoints(), fake.HTTPClient())
	if err := client.SignUp(context.Background(), "en"); !errors.Is(err, cloud.ErrAccountExists) {
		t.Fatalf("sign-up = %v, want ErrAccountExists", err)
	}
}

// ownCamera is a camera of owner_1 shared with nobody, with guest_2 known.
func ownCamera(t *testing.T) (*Cloud, *cloud.Client, *cloud.Client, cloud.Device) {
	fake := New(t)
	fake.AddUser("owner@example.com", "owner-password", "owner_1")
	fake.AddUser("guest@example.com", "guest-password", "guest_2")
	fake.AddCamera("SERIAL1", ourCameras, "owner_1")
	owner := cloud.NewClient(cloud.NewAccount("owner@example.com", "owner-password"), fake.Endpoints(), fake.HTTPClient())
	guest := cloud.NewClient(cloud.NewAccount("guest@example.com", "guest-password"), fake.Endpoints(), fake.HTTPClient())
	return fake, owner, guest, device(t, owner)
}

func TestShareListPauseResumeStop(t *testing.T) {
	fake, owner, guest, camera := ownCamera(t)
	ctx := context.Background()
	share, err := owner.Share(ctx, camera, "guest@example.com")
	if err != nil || share.ID == "" || !share.Enabled {
		t.Fatalf("Share = %+v, %v", share, err)
	}
	// The list names the invitee by its user name.
	want := []cloud.Share{{ID: share.ID, User: "guest_2", Enabled: true}}
	if shares, err := owner.Shares(ctx, camera); err != nil || !slices.Equal(shares, want) {
		t.Fatalf("Shares = %+v, %v, want %+v", shares, err, want)
	}
	device(t, guest)
	if err := owner.SetShareEnabled(ctx, camera, share.ID, false); err != nil {
		t.Fatal(err)
	}
	want[0].Enabled = false
	if shares, err := owner.Shares(ctx, camera); err != nil || !slices.Equal(shares, want) {
		t.Fatalf("paused: Shares = %+v, %v", shares, err)
	}
	if views := fake.Shares("SERIAL1"); len(views) != 1 || views[0] != (ShareView{User: "guest_2", Enabled: false}) {
		t.Fatalf("fake shares = %+v", views)
	}
	if err := owner.SetShareEnabled(ctx, camera, share.ID, true); err != nil {
		t.Fatal(err)
	}
	if views := fake.Shares("SERIAL1"); len(views) != 1 || !views[0].Enabled {
		t.Fatalf("resumed: fake shares = %+v", views)
	}
	if err := owner.StopShare(ctx, camera, share.ID); err != nil {
		t.Fatal(err)
	}
	if shares, err := owner.Shares(ctx, camera); err != nil || len(shares) != 0 {
		t.Fatalf("stopped: Shares = %+v, %v", shares, err)
	}
	if devices, err := guest.Devices(ctx); err != nil || len(devices) != 0 {
		t.Fatalf("guest still sees %+v, %v", devices, err)
	}
}

func TestShareErrors(t *testing.T) {
	_, owner, guest, camera := ownCamera(t)
	ctx := context.Background()
	if _, err := owner.Share(ctx, camera, "nobody@example.com"); !errors.Is(err, cloud.ErrNoSuchUser) {
		t.Errorf("unknown user = %v, want ErrNoSuchUser", err)
	}
	if _, err := owner.Share(ctx, camera, "owner_1"); !errors.Is(err, cloud.ErrOwnAccount) {
		t.Errorf("with the owner = %v, want ErrOwnAccount", err)
	}
	// By user name this time, as the app allows.
	if _, err := owner.Share(ctx, camera, "guest_2"); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Share(ctx, camera, "guest@example.com"); !errors.Is(err, cloud.ErrAlreadyShared) {
		t.Errorf("twice = %v, want ErrAlreadyShared", err)
	}
	shared := device(t, guest)
	if _, err := guest.Share(ctx, shared, "owner@example.com"); !errors.Is(err, cloud.ErrForbidden) {
		t.Errorf("share by the guest = %v, want ErrForbidden", err)
	}
	if _, err := guest.Shares(ctx, shared); !errors.Is(err, cloud.ErrForbidden) {
		t.Errorf("list by the guest = %v, want ErrForbidden", err)
	}
	// A share stopped elsewhere meanwhile: ret 43, the app's "sharing not exists".
	if err := owner.SetShareEnabled(ctx, camera, "9999", false); !errors.Is(err, cloud.ErrUnknownShare) {
		t.Errorf("pause an unknown share = %v, want ErrUnknownShare", err)
	}
	if err := owner.StopShare(ctx, camera, "9999"); !errors.Is(err, cloud.ErrUnknownShare) {
		t.Errorf("stop an unknown share = %v, want ErrUnknownShare", err)
	}
}

func TestLeaveShare(t *testing.T) {
	_, owner, guest := setup(t)
	ctx := context.Background()
	camera := device(t, guest)
	if err := guest.LeaveShare(ctx, camera); err != nil {
		t.Fatal(err)
	}
	if devices, err := guest.Devices(ctx); err != nil || len(devices) != 0 {
		t.Fatalf("guest still sees %+v, %v", devices, err)
	}
	if shares, err := owner.Shares(ctx, device(t, owner)); err != nil || len(shares) != 0 {
		t.Fatalf("owner's shares = %+v, %v", shares, err)
	}
	// Nothing left to leave: ret 15.
	if err := guest.LeaveShare(ctx, camera); !errors.Is(err, cloud.ErrForbidden) {
		t.Errorf("second leave = %v, want ErrForbidden", err)
	}
}

// recorder is a device that keeps what the cloud tells it.
type recorder struct {
	reported chan map[string]any
	commands chan string
}

func (r recorder) Reported(state map[string]any)           { r.reported <- state }
func (r recorder) Command(action string, _ map[string]any) { r.commands <- action }

func TestAttachedDeviceFollowsTheCloud(t *testing.T) {
	fake, owner, _ := setup(t)
	attached := recorder{make(chan map[string]any, 8), make(chan string, 8)}
	fake.Attach("SERIAL1", attached)
	camera := device(t, owner)
	next := func() map[string]any {
		t.Helper()
		select {
		case state := <-attached.reported:
			return state
		case <-time.After(5 * time.Second):
			t.Fatal("the device was not told")
			return nil
		}
	}

	if err := owner.UpdateShadow(context.Background(), camera, map[string]any{"flip": true}); err != nil {
		t.Fatal(err)
	}
	if state := next(); state["flip"] != true {
		t.Fatalf("after the shadow write, the device got %v", state)
	}
	// What the camera reports itself is not sent back to it.
	fake.SetReported("SERIAL1", "connected", false)

	if _, err := owner.Command(context.Background(), camera, fake.Reported("SERIAL1"), "control",
		map[string]any{"sleep": true}, false); err != nil {
		t.Fatal(err)
	}
	if state := next(); state["sleep"] != true || state["connected"] != false {
		t.Fatalf("after the sleep command, the device got %v", state)
	}
	if action := <-attached.commands; action != "control" {
		t.Fatalf("command %q, want control", action)
	}
	// A command the cloud refuses, with a wrong local key, does not reach it.
	wrong := fake.Reported("SERIAL1")
	wrong["localKey"] = "wrong"
	if _, err := owner.Command(context.Background(), camera, wrong, "reboot",
		map[string]any{"username": "owner_1"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Command(context.Background(), camera, fake.Reported("SERIAL1"), "reboot",
		map[string]any{"username": "owner_1"}, false); err != nil {
		t.Fatal(err)
	}
	next()
	if action := <-attached.commands; action != "reboot" || len(attached.commands) != 0 {
		t.Fatalf("command %q and %d more, want reboot alone", action, len(attached.commands))
	}
}

func TestDelayAndNewestFirmware(t *testing.T) {
	fake, owner, _ := setup(t)
	if newest := fake.NewestFirmware("SERIAL1"); newest != "4203411735" {
		t.Fatalf("newest firmware %q, want the installed one", newest)
	}
	fake.SetNewestFirmware("SERIAL1", "4203411801")
	if newest := fake.NewestFirmware("SERIAL1"); newest != "4203411801" {
		t.Fatalf("newest firmware %q", newest)
	}
	if listed := device(t, owner); listed.NewestFirmware != "4203411801" || listed.CurrentFirmware != "4203411735" {
		t.Fatalf("listed firmware %q, newest %q", listed.CurrentFirmware, listed.NewestFirmware)
	}
	fake.SetDelay(150 * time.Millisecond)
	start := time.Now()
	if err := owner.Login(context.Background()); err != nil || time.Since(start) < 150*time.Millisecond {
		t.Fatalf("login in %v, %v: want the delay", time.Since(start), err)
	}
}

func TestNewHandlerAnnouncesItsAddress(t *testing.T) {
	fake, _ := NewHandler("https://api2.example")
	if endpoints := fake.Endpoints(); endpoints.API2 != "https://api2.example" || fake.host() != "api2.example" {
		t.Fatalf("endpoints %+v, host %q", endpoints, fake.host())
	}
}

// slow is a device that calls the cloud back, as a simulated camera does.
type slow struct {
	fake *Cloud
	seen chan struct{}
}

func (s slow) Reported(map[string]any) {
	s.fake.SetReported("SERIAL1", "connected", true)
	s.seen <- struct{}{}
}
func (slow) Command(string, map[string]any) {}

func TestManyChangesNeverBlockTheCloud(t *testing.T) {
	fake, _, _ := setup(t)
	const changes = 3000
	device := slow{fake, make(chan struct{}, changes)}
	fake.Attach("SERIAL1", device)
	for range changes {
		fake.Tell("SERIAL1")
	}
	for range changes {
		select {
		case <-device.seen:
		case <-time.After(10 * time.Second):
			t.Fatal("the cloud and its device wait for each other")
		}
	}
}

// As the real cloud: an e-mail, then "too often" that the client takes as
// sent, and an unknown e-mail refused.
func TestResetPassword(t *testing.T) {
	fake, _, _ := setup(t)
	reset := func(email string) error {
		return cloud.NewClient(cloud.NewAccount(email, ""), fake.Endpoints(), fake.HTTPClient()).ResetPassword(context.Background())
	}
	for range 2 {
		if err := reset("Owner@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if err := reset("nobody@example.com"); !errors.Is(err, cloud.ErrNoSuchUser) {
		t.Fatalf("unknown e-mail = %v, want ErrNoSuchUser", err)
	}
}
