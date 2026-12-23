package cloudtest

import (
	"context"
	"errors"
	"net/http"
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
