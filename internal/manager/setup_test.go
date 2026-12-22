package manager

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// The LAN as a search sees it: cameras of this account and of another, a
// reset one and one whose firmware sends no offline token. Bound cameras
// announce their offline token too (docs/netvue-commands.md).
var setupLAN = []netvue.DiscoveryResult{
	{Host: "192.168.10.30", ConnectionPort: 5555, OfflineToken: "zz11yy22",
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNKNOWN"}},
	{Host: "192.168.10.33", ConnectionPort: 5555, OfflineToken: "ff00ee11",
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNFOREIGN"}},
	{Host: "192.168.10.31", ConnectionPort: 5555, OfflineToken: "ab12cd34",
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNNEW", WiFiSSID: "home"}},
	{Host: "192.168.10.32", ConnectionPort: 5555, Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNOLD"}},
}

// newSetupManager has the owner's account; newOwner is who has SNNEW in the
// cloud, "" for nobody.
func newSetupManager(t *testing.T, newOwner string) (*Manager, *cloudtest.Cloud) {
	t.Helper()
	fake := newFakeCloud(t)
	fake.AddCamera("SNKNOWN", ourCameras, "owner_a")
	fake.AddCamera("SNFOREIGN", ourCameras, "someone_c")
	if newOwner == "" {
		fake.AddUnbound("SNNEW", "ab12cd34", ourCameras)
	} else {
		fake.AddCamera("SNNEW", ourCameras, newOwner)
	}
	manager := newCloudManager(t, fake)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		return setupLAN, ctx.Err()
	}
	return manager, fake
}

func setupSearch(t *testing.T, manager *Manager, serial string) setupCamera {
	t.Helper()
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/search",
		`{"serial":"`+serial+`"}`, http.StatusOK)
	var camera setupCamera
	if err := json.Unmarshal(result.Body.Bytes(), &camera); err != nil {
		t.Fatalf("reply %s, %v", result.Body.String(), err)
	}
	return camera
}

func setupBindBody(serial string) string {
	return `{"serial":"` + serial + `","name":"Jardin","time_zone":"Europe/Paris"}`
}

var setupBind = setupBindBody("SNNEW")

// The search waits for the label's camera: the other cameras on the LAN, of
// this account or of another, do not stop it.
func TestSetupSearchFindsTheLabelCamera(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	if camera := setupSearch(t, manager, "snnew"); camera != (setupCamera{Host: "192.168.10.31", Serial: "SNNEW"}) {
		t.Fatalf("camera %+v", camera)
	}
}

func TestSetupSearchGivesUp(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	manager.setupWait = 50 * time.Millisecond
	rounds := 0
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		rounds++
		time.Sleep(5 * time.Millisecond)
		return setupLAN[:2], nil
	}
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/search", `{"serial":"SNNEW"}`,
		http.StatusNotFound)
	if !strings.Contains(result.Body.String(), "not_found") || rounds < 2 {
		t.Fatalf("reply %s after %d rounds", result.Body.String(), rounds)
	}
}

func TestSetupSearchNeedsASerial(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		t.Error("searched without a serial")
		return nil, nil
	}
	for _, body := range []string{`{}`, `{"serial":""}`, `{"serial":"12 34"}`, `{"serial":"` + strings.Repeat("1", 33) + `"}`} {
		request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/search", body, http.StatusBadRequest)
	}
}

func TestSetupSearchStopsWithTheRequest(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	started := make(chan struct{}, 1)
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		manager.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx,
			http.MethodPost, "/api/v1/setup/search", strings.NewReader(`{"serial":"SNNEW"}`)))
	}()
	waitForSignal(t, started, "search")
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the search went on without its caller")
	}
	if !manager.discoveryMu.TryLock() {
		t.Fatal("the search kept the discovery lock")
	}
	manager.discoveryMu.Unlock()
}

func TestSetupBindWritesTheTimeZone(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager, "SNNEW")
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusOK)
	if strings.TrimSpace(result.Body.String()) != `{"serial":"SNNEW"}` {
		t.Fatalf("reply %s", result.Body.String())
	}
	sum := md5.Sum([]byte("home192.168.10.31:5555"))
	owner, key, zone := fake.Binding("SNNEW")
	if owner != "owner_a" || key != hex.EncodeToString(sum[:]) ||
		zone != (cloud.TimeZone{Name: "Europe/Paris", Offset: 100}) {
		t.Fatalf("owner %q, key %q, zone %+v", owner, key, zone)
	}
	// Bound, it is no longer offered.
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusNotFound)
}

// A reset camera that the cloud still lists on this account (ret 28) is set
// up all the same.
func TestSetupBindAlreadyOnTheAccount(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	setupSearch(t, manager, "SNKNOWN")
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBindBody("SNKNOWN"),
		http.StatusOK)
	if strings.TrimSpace(result.Body.String()) != `{"serial":"SNKNOWN"}` {
		t.Fatalf("reply %s", result.Body.String())
	}
}

func TestSetupBindWithoutOfflineToken(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	setupSearch(t, manager, "SNOLD")
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBindBody("SNOLD"),
		http.StatusConflict)
	if !strings.Contains(result.Body.String(), "binding_refused") {
		t.Fatalf("reply %s", result.Body.String())
	}
}

func TestSetupBindRefusesBeforeBinding(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager, "SNNEW")
	for _, body := range []string{
		`{"serial":"SNNEW","name":"Jardin","time_zone":"Mars/Olympus"}`,
		`{"serial":"SNNEW","name":"Jardin","time_zone":""}`,
		`{"serial":"SNNEW","name":" ","time_zone":"Europe/Paris"}`,
		`{"serial":"SNNEW","name":"Jar\ndin","time_zone":"Europe/Paris"}`,
	} {
		request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", body, http.StatusBadRequest)
	}
	if owner, _, _ := fake.Binding("SNNEW"); owner != "" {
		t.Fatalf("bound to %q", owner)
	}
}

func TestSetupBindOwnedElsewhere(t *testing.T) {
	manager, _ := newSetupManager(t, "someone_c")
	setupSearch(t, manager, "SNNEW")
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusConflict)
	if !strings.Contains(result.Body.String(), "owned_elsewhere") {
		t.Fatalf("reply %s", result.Body.String())
	}
}

func TestSetupNeedsAnAccount(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		t.Error("searched without an account")
		return nil, nil
	}
	for path, body := range map[string]string{"/api/v1/setup/search": `{"serial":"SNNEW"}`, "/api/v1/setup/bind": setupBind} {
		result := request(t, manager.Handler(), http.MethodPost, path, body, http.StatusConflict)
		if !strings.Contains(result.Body.String(), "cloud_account_needed") {
			t.Fatalf("%s: %s", path, result.Body.String())
		}
	}
}

// Only the last search's camera can be bound.
func TestSetupBindOnlyTheLastSearch(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusNotFound)
	setupSearch(t, manager, "SNNEW")
	setupSearch(t, manager, "SNKNOWN")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusNotFound)
}

// refuseLater makes the account's next login fail, as a changed password does.
func refuseLater(fake *cloudtest.Cloud) {
	fake.RefuseLogins(true)
	fake.ExpireTokens()
}

func TestSetupRefusedAccount(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	refuseLater(fake)
	_ = manager.readCloud(context.Background())
	for path, body := range map[string]string{"/api/v1/setup/search": `{"serial":"SNNEW"}`, "/api/v1/setup/bind": setupBind} {
		result := request(t, manager.Handler(), http.MethodPost, path, body, http.StatusConflict)
		if !strings.Contains(result.Body.String(), "cloud_account_needed") {
			t.Fatalf("%s: %s", path, result.Body.String())
		}
	}
}

// A login refused while binding is the account's state, as for a setting.
func TestSetupBindLoginRefused(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager, "SNNEW")
	refuseLater(fake)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind,
		http.StatusUnprocessableEntity)
	if !strings.Contains(result.Body.String(), "netvue_login_refused") {
		t.Fatalf("reply %s", result.Body.String())
	}
	if status, _ := cloudStatus(t, manager); status.Cloud.State != cloudAuthenticationFailed {
		t.Fatalf("state %q", status.Cloud.State)
	}
}

func TestSetupBindRefusedByTheCloud(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager, "SNNEW")
	fake.FailNext(http.StatusBadRequest)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusConflict)
	if !strings.Contains(result.Body.String(), "binding_refused") {
		t.Fatalf("reply %s", result.Body.String())
	}
}

// failPath fails the requests whose path ends with suffix.
type failPath struct {
	base   http.RoundTripper
	suffix string
}

func (f failPath) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, f.suffix) {
		return nil, errors.New("connection reset")
	}
	return f.base.RoundTrip(r)
}

// As in the app, the camera stays bound when its time zone is not written.
func TestSetupBindWithoutTheTimeZone(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager, "SNNEW")
	manager.cloudHTTP.Transport = failPath{base: manager.cloudHTTP.Transport, suffix: "/timezone"}
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusOK)
	if owner, _, zone := fake.Binding("SNNEW"); owner != "owner_a" || zone != (cloud.TimeZone{}) {
		t.Fatalf("owner %q, zone %+v", owner, zone)
	}
}

// labelImage is a photo-like image: the label's QR code of text, small, on a
// large grey background.
func labelImage(t *testing.T, text string, format string) string {
	t.Helper()
	code, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 300, 300, nil)
	if err != nil {
		t.Fatal(err)
	}
	photo := image.NewGray(image.Rect(0, 0, 3000, 2000))
	draw.Draw(photo, photo.Bounds(), image.NewUniform(color.Gray{Y: 170}), image.Point{}, draw.Src)
	draw.Draw(photo, image.Rect(1200, 700, 1500, 1000), code, image.Point{}, draw.Src)
	var data bytes.Buffer
	if format == "png" {
		err = png.Encode(&data, photo)
	} else {
		err = jpeg.Encode(&data, photo, &jpeg.Options{Quality: 80})
	}
	if err != nil {
		t.Fatal(err)
	}
	return data.String()
}

func TestSetupLabelReadsTheSerial(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	for _, format := range []string{"jpeg", "png"} {
		result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/label",
			labelImage(t, "1234567890123456", format), http.StatusOK)
		if strings.TrimSpace(result.Body.String()) != `{"serial":"1234567890123456"}` {
			t.Fatalf("%s: reply %s", format, result.Body.String())
		}
	}
}

func TestSetupLabelRefusesWhatIsNotALabel(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	blank := labelImage(t, "x", "png")
	blank = blank[:len(blank)/2] // a truncated photo
	for body, reason := range map[string]string{
		labelImage(t, "https://example.com/1234567890123456", "jpeg"): "not_a_label",
		labelImage(t, "123456789012345", "jpeg"):                      "not_a_label",
		blank:                                                         "label_unreadable",
		"not an image":                                                "label_unreadable",
	} {
		result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/label", body,
			http.StatusUnprocessableEntity)
		if !strings.Contains(result.Body.String(), reason) {
			t.Errorf("reply %s, want %s", result.Body.String(), reason)
		}
	}
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/label",
		strings.Repeat("x", maxLabelPhoto+1), http.StatusRequestEntityTooLarge)
}
