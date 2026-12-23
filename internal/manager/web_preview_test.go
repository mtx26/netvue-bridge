//go:build webpreview

package manager

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// previewNewSerial is the reset camera's: a Vigil's label holds 16 digits.
const previewNewSerial = "1234567890123456"

// TestWebPreview serves the web page at NETVUE_TEST_WEB_PREVIEW (host:port)
// until it is stopped, to look at the page or take screenshots without a
// camera nor the real cloud: three cameras, two that stream and one asleep,
// and a fake Netvue cloud whose account owner@example.com, password
// owner-secret, owns two of them, and whose account guest@example.com,
// password guest-secret, has the third shared. The garden camera is shared
// with two accounts, one of them paused. A reset camera,
// previewNewSerial, waits on the LAN to be set up as a new one. The API token
// is webTestToken. Built only with the webpreview tag, as CI allows no skipped
// test; run it in a container on an internal network (docs/testing.md).
func TestWebPreview(t *testing.T) {
	address := os.Getenv("NETVUE_TEST_WEB_PREVIEW")
	if address == "" {
		t.Fatal("NETVUE_TEST_WEB_PREVIEW is not set")
	}
	fake := newFakeCloud(t)
	fake.AddCamera("SN-GARDEN", ourCameras, "owner_a", "marie@example.com", "paul.dupont")
	fake.PauseShare("SN-GARDEN", "paul.dupont")
	fake.AddCamera("SN-ENTRY", ourCameras, "owner_a")
	fake.AddCamera("SN-GARAGE", ourCameras, "neighbour", "guest_b")
	// Not on the LAN: once the owner's account is entered, the bridge adds it
	// by itself, through the relay.
	fake.AddCamera("SN-CHALET", ourCameras, "owner_a")
	fake.SetReported("SN-ENTRY", "netStatus.wifiSignalStrength", -66)
	// Values for the settings panel: a volume, the middle row of the grid, a
	// weekday detection schedule and a sleep schedule.
	weekdays, err := cloud.EncodeSchedule([]cloud.Slot{{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "08:00", End: "18:00"}})
	if err != nil {
		t.Fatal(err)
	}
	nights, err := cloud.EncodeSlot(cloud.Slot{Days: []string{"sat", "sun"}, Start: "23:00", End: "07:00"})
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]any{"speakerVolume": 60, "statusLight": true, "nightVisionMode": 0, "vcodec": 0,
		"motion.on": true, "motion.sensitivity": 50, "motion.zone2": 0xf0, "motion.time2": weekdays, "sleepTimer": nights} {
		fake.SetReported("SN-GARDEN", key, value)
	}
	// Commands: a newer firmware, a card to format, the networks the garden
	// camera picks up; the entry camera is asleep.
	fake.SetNewestFirmware("SN-GARDEN", "4203411801")
	fake.SetReported("SN-GARDEN", "extStorage.status", 1)
	fake.SetReported("SN-ENTRY", "sleep", true)
	fake.WiFiNetworks = []map[string]any{{"ssid": "Home", "cryptType": 4, "signalLevel": -48},
		{"ssid": "Home-guests", "cryptType": 1, "signalLevel": -63}, {"ssid": "Neighbour", "cryptType": 4, "signalLevel": -79}}
	fake.AddUnbound(previewNewSerial, "ab12cd34", ourCameras)
	manager := newCloudManager(t, fake)
	// The reset camera stays to be set up as a new one: not added by itself.
	manager.settings.autoAddLAN = false
	manager.runRelay = func(ctx context.Context, _, _, _ string, _ *netvue.LiveTalkback, _ *slog.Logger,
		event func(netvue.SessionEvent)) error {
		for {
			event(netvue.SessionEvent{FrameAt: time.Now(), FrameRate: 12, BitrateKbps: 300, Width: 640, Height: 360})
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	lan := []netvue.DiscoveryResult{{Host: "192.168.1.23", ConnectionPort: 36868, OfflineToken: "ab12cd34",
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: previewNewSerial, WiFiSSID: "Home"}}}
	for host, serial := range map[string]string{"192.168.1.20": "SN-GARDEN", "192.168.1.21": "SN-ENTRY", "192.168.1.22": "SN-GARAGE"} {
		lan = append(lan, netvue.DiscoveryResult{Host: host, ConnectionPort: 36868,
			Metadata: &netvue.DiscoveryMetadata{SerialNumber: serial, WiFiSSID: "Home"}})
	}
	// As a real search, a round lasts its whole duration.
	manager.discoverLAN = func(ctx context.Context, _ string, duration time.Duration) ([]netvue.DiscoveryResult, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(duration):
			return lan, nil
		}
	}
	manager.runSession = func(ctx context.Context, _, _, _, _ string, _ *netvue.LiveTalkback, _ *slog.Logger,
		event func(netvue.SessionEvent)) error {
		for {
			event(netvue.SessionEvent{FrameAt: time.Now(), FrameRate: 15, BitrateKbps: 1200, Width: 1920, Height: 1080})
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	for _, camera := range []struct{ host, stream, serial, name string }{
		{"192.168.1.20", "garden", "SN-GARDEN", "Garden"},
		{"192.168.1.21", "entry", "SN-ENTRY", "Entry"},
		{"192.168.1.22", "garage", "SN-GARAGE", "Garage"},
	} {
		addSerialCamera(t, manager, camera.host, camera.stream, camera.serial)
		manager.updateDiscoveryMetadata(netvue.DiscoveryResult{Host: camera.host, ConnectionPort: 36868,
			Metadata: &netvue.DiscoveryMetadata{SerialNumber: camera.serial, WiFiSSID: "Home"}})
		if _, err := manager.UpdateCamera(context.Background(), camera.host, updateCameraRequest{Name: &camera.name}); err != nil {
			t.Fatal(err)
		}
	}
	auth, err := newWebAuth(filepath.Join(filepath.Dir(manager.camerasFile), "admin.json"), webTestToken)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	manager.startCloud()
	server := &http.Server{Handler: auth.Handler(manager.Handler()), ReadHeaderTimeout: 3 * time.Second}
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	t.Logf("web page at http://%s/, API token %s", address, webTestToken)
	stopped, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-stopped.Done()
	_ = server.Close()
}
