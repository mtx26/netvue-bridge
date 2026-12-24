package manager

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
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

// A search the network refuses fails at once, and frees the bridge's search.
func TestSetupSearchFailsWithTheNetwork(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		return nil, errors.New("no such network interface")
	}
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/search", `{"serial":"SNNEW"}`,
		http.StatusInternalServerError)
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		return setupLAN, ctx.Err()
	}
	setupSearch(t, manager, "SNNEW")
}

// After the binding, the camera is added as an installed one, with the
// serial its search found: what the web page and Home Assistant do.
func TestSetupAddsTheBoundCamera(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	camera := setupSearch(t, manager, "SNNEW")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusOK)
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras",
		`{"host":"`+camera.Host+`","stream_name":"netvue_snnew","quality":"hd","name":"Jardin"}`, http.StatusAccepted)
	status, _ := cloudStatus(t, manager)
	for _, added := range status.Cameras {
		if added.Host == camera.Host && added.Metadata != nil && added.Metadata.SerialNumber == "SNNEW" {
			return
		}
	}
	t.Fatalf("cameras %+v", status.Cameras)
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
	if status, _ := cloudStatus(t, manager); accountState(status, ownerEmail) != cloudAuthenticationFailed {
		t.Fatalf("accounts %+v", status.Accounts)
	}
}

// The camera goes to the account asked, else to the first added.
func TestSetupBindUsesChosenAccount(t *testing.T) {
	for account, owner := range map[string]string{guestEmail: "guest_b", "": "owner_a"} {
		manager, fake := newSetupManager(t, "")
		putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
		setupSearch(t, manager, "SNNEW")
		body := `{"serial":"SNNEW","name":"Jardin","time_zone":"Europe/Paris","account":"` + account + `"}`
		request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", body, http.StatusOK)
		if got, _, _ := fake.Binding("SNNEW"); got != owner {
			t.Errorf("account %q: bound to %q, want %q", account, got, owner)
		}
	}
	manager, _ := newSetupManager(t, "")
	setupSearch(t, manager, "SNNEW")
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind",
		`{"serial":"SNNEW","name":"Jardin","time_zone":"Europe/Paris","account":"nobody@example.com"}`, http.StatusBadRequest)
	if !strings.Contains(result.Body.String(), "unknown_account") {
		t.Errorf("reply %s", result.Body.String())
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

// hangPath holds the requests whose path ends with suffix until they are
// given up.
type hangPath failPath

func (f hangPath) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, f.suffix) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return f.base.RoundTrip(r)
}

// A binding the cloud does not answer is given up before Home Assistant
// stops waiting (60 s).
func TestSetupBindGivesUp(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	manager.setupBindWait = 100 * time.Millisecond
	setupSearch(t, manager, "SNNEW")
	manager.cloudHTTP.Transport = hangPath{base: manager.cloudHTTP.Transport, suffix: "/device/0/v2"}
	started := time.Now()
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusBadGateway)
	if !strings.Contains(result.Body.String(), "netvue_unreachable") || time.Since(started) > 5*time.Second {
		t.Fatalf("reply %s after %s", result.Body.String(), time.Since(started))
	}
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
// larger beige background. Its JPEG is in colour, as a phone's photo.
func labelImage(t *testing.T, text string, format string) string {
	t.Helper()
	code, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 300, 300, nil)
	if err != nil {
		t.Fatal(err)
	}
	photo := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	draw.Draw(photo, photo.Bounds(), image.NewUniform(color.RGBA{R: 205, G: 190, B: 160, A: 255}), image.Point{}, draw.Src)
	draw.Draw(photo, image.Rect(600, 400, 900, 700), code, image.Point{}, draw.Src)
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
	} {
		result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/label", body,
			http.StatusUnprocessableEntity)
		if !strings.Contains(result.Body.String(), reason) {
			t.Errorf("reply %s, want %s", result.Body.String(), reason)
		}
	}
}

// pngHeader is the start of a PNG of that size, bit depth and colour type:
// enough to read its size, not its pixels.
func pngHeader(width, height uint32, depth, colorType byte) string {
	chunk := binary.BigEndian.AppendUint32([]byte("IHDR"), width)
	chunk = binary.BigEndian.AppendUint32(chunk, height)
	chunk = append(chunk, depth, colorType, 0, 0, 0)
	data := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), 13)
	data = append(data, chunk...)
	return string(binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(chunk)))
}

// jpegHeader is the start of a colour JFIF of that size, baseline (SOF0) or
// progressive (SOF2): enough to read its size.
// jpegOf is a JPEG cut short: its start, then the given segments and bytes.
func jpegOf(parts ...[]byte) string {
	data := []byte{0xff, 0xd8}
	for _, part := range parts {
		data = append(data, part...)
	}
	return string(data)
}

func jpegFrame(kind byte, width, height uint16) []byte {
	segment := []byte{0xff, kind, 0, 17, 8}
	segment = binary.BigEndian.AppendUint16(segment, height)
	segment = binary.BigEndian.AppendUint16(segment, width)
	return append(segment, 3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1)
}

// rgbFrame is a baseline frame whose components are named R, G and B.
func rgbFrame(width, height uint16) []byte {
	frame := jpegFrame(0xc0, width, height)
	frame[10], frame[13], frame[16] = 'R', 'G', 'B'
	return frame
}

var (
	jfif = []byte{0xff, 0xe0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	exif = []byte{0xff, 0xe1, 0, 8, 'E', 'x', 'i', 'f', 0, 0}
	// jpegScan is a scan of the three components, then its coded data.
	jpegScan = []byte{0xff, 0xda, 0, 12, 3, 1, 0, 2, 0x11, 3, 0x11, 0, 63, 0, 0x12, 0xff, 0, 0x34}
	// adobeRGB says the three components are R, G and B (transform 0).
	adobeRGB = []byte{0xff, 0xee, 0, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 0}
)

// What the bridge does not read says why: a format it does not decode (HEIC,
// WebP), or a photo too large to decode within the stack's memory. A baseline
// JPEG is read on its luminance plane, up to a phone's 50 megapixels; any
// other image costs far more than its header says (a progressive JPEG keeps
// its coefficients, an Adobe one may be RGB, a grey PNG with a transparent
// colour becomes NRGBA): a phone's 12 megapixels, half at 16 bits.
func TestSetupLabelSaysWhyItCannotRead(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	for body, want := range map[string]struct {
		status int
		reason string
	}{
		"not an image": {http.StatusUnsupportedMediaType, "unsupported_image"},
		"\x00\x00\x00\x1cftypheic\x00\x00\x00\x00":                    {http.StatusUnsupportedMediaType, "unsupported_image"},
		jpegOf(jfif, jpegFrame(0xc0, 9000, 6000)):                     {http.StatusRequestEntityTooLarge, "photo_too_large"},
		jpegOf(jfif, jpegFrame(0xc0, 5000, 4000)):                     {http.StatusUnprocessableEntity, "label_unreadable"}, // allowed, cut short
		jpegOf(exif, jpegFrame(0xc0, 5000, 4000), jpegScan, jpegScan): {http.StatusUnprocessableEntity, "label_unreadable"},
		jpegOf(jfif, jpegFrame(0xc2, 5000, 4000)):                     {http.StatusRequestEntityTooLarge, "photo_too_large"},
		// Go skips a restart marker or a stuffed byte, then any byte up to
		// the next marker: here a progressive frame, not the baseline one
		// its two bytes would point to as a length.
		jpegOf(jfif, []byte{0xff, 0xd0, 0, 21}, jpegFrame(0xc2, 5000, 4000), jpegFrame(0xc0, 5000, 4000)): {http.StatusRequestEntityTooLarge, "photo_too_large"},
		jpegOf(jfif, []byte{0xff, 0, 0, 21}, jpegFrame(0xc2, 5000, 4000), jpegFrame(0xc0, 5000, 4000)):    {http.StatusRequestEntityTooLarge, "photo_too_large"},
		// Without JFIF, an Adobe segment after a scan, where DecodeConfig
		// no longer looks, turns the image into RGB.
		jpegOf(jpegFrame(0xc0, 5000, 4000), jpegScan, adobeRGB, jpegScan): {http.StatusRequestEntityTooLarge, "photo_too_large"},
		// Components named R, G and B are RGB once a later APP0 that is not
		// JFIF cancels the first one.
		jpegOf(jfif, rgbFrame(5000, 4000), jpegScan, []byte{0xff, 0xe0, 0, 7, 'J', 'F', 'X', 'X', 0}, jpegScan): {http.StatusRequestEntityTooLarge, "photo_too_large"},
		pngHeader(4000, 3500, 8, 0):          {http.StatusRequestEntityTooLarge, "photo_too_large"},
		pngHeader(4000, 3500, 8, 6):          {http.StatusRequestEntityTooLarge, "photo_too_large"},
		pngHeader(4080, 3072, 8, 6):          {http.StatusUnprocessableEntity, "label_unreadable"}, // a phone's 12 megapixels
		pngHeader(3000, 2500, 16, 6):         {http.StatusRequestEntityTooLarge, "photo_too_large"},
		pngHeader(2000, 2000, 16, 6):         {http.StatusUnprocessableEntity, "label_unreadable"},
		strings.Repeat("x", maxLabelPhoto+1): {http.StatusRequestEntityTooLarge, "photo_too_large"},
	} {
		result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/label", body, want.status)
		if !strings.Contains(result.Body.String(), want.reason) {
			t.Errorf("reply %s, want %s", result.Body.String(), want.reason)
		}
	}
}

// FuzzPlanarJPEG: a JPEG given the higher limit decodes on its planes, never
// into RGB or CMYK, whatever its markers.
func FuzzPlanarJPEG(f *testing.F) {
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 32, 24)), nil); err != nil {
		f.Fatal(err)
	}
	plain := encoded.Bytes()
	body, end := plain[2:len(plain)-2], plain[len(plain)-2:]
	named := bytes.Clone(body)
	frame, scan := bytes.Index(named, []byte{0xff, 0xc0}), bytes.Index(named, []byte{0xff, 0xda})
	named[frame+10], named[frame+13], named[frame+16] = 'R', 'G', 'B'
	named[scan+5], named[scan+7], named[scan+9] = 'R', 'G', 'B'
	jfxx := []byte{0xff, 0xe0, 0, 7, 'J', 'F', 'X', 'X', 0}
	f.Add(plain)
	f.Add([]byte(jpegOf(jfif, body, end)))
	f.Add([]byte(jpegOf(body, adobeRGB, end)))
	f.Add([]byte(jpegOf(jfif, named, jfxx, end)))
	f.Fuzz(func(t *testing.T, data []byte) {
		config, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width*config.Height > 1<<16 ||
			config.ColorModel != color.YCbCrModel && config.ColorModel != color.GrayModel || !planarJPEG(data) {
			return
		}
		switch photo, _ := jpeg.Decode(bytes.NewReader(data)); photo.(type) {
		case nil, *image.YCbCr, *image.Gray:
		default:
			t.Errorf("decoded into %T", photo)
		}
	})
}

// A phone sends its photo for longer than the server's 5 s read time.
func TestSetupLabelWaitsForASlowUpload(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	server := httptest.NewUnstartedServer(manager.Handler())
	server.Config.ReadTimeout = 200 * time.Millisecond
	server.Start()
	defer server.Close()
	photo := labelImage(t, "1234567890123456", "jpeg")
	body, writer := io.Pipe()
	go func() {
		for part := range 4 {
			time.Sleep(100 * time.Millisecond)
			_, _ = writer.Write([]byte(photo[part*len(photo)/4 : (part+1)*len(photo)/4]))
		}
		writer.Close()
	}()
	response, err := http.Post(server.URL+"/api/v1/setup/label", "image/jpeg", body)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reply, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", response.StatusCode, reply)
	}
}

// The bridge's own search of the network, or another client's, does not
// refuse the setup search: it waits for it (#191).
func TestSetupSearchWaitsForASearchAlreadyRunning(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	manager.discoveryMu.Lock()
	found := make(chan setupCamera, 1)
	go func() { found <- setupSearch(t, manager, "SNNEW") }()
	select {
	case <-found:
		t.Fatal("the setup search ran during another search")
	case <-time.After(50 * time.Millisecond):
	}
	manager.discoveryMu.Unlock()
	select {
	case camera := <-found:
		if camera.Serial != "SNNEW" {
			t.Fatalf("camera %+v", camera)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the setup search did not run after the other search")
	}
}
