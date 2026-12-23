package manager

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

func TestWiFiQRTextFollowsTheNetvueApp(t *testing.T) {
	text, err := wifiQRText(wifiQRRequest{SSID: "Ma maison", Password: "motdepasse", Language: "fr"})
	if err != nil || text != "Ma maison\nmotdepasse\nfr\n" {
		t.Fatalf("text %q, %v", text, err)
	}
	if text, err := wifiQRText(wifiQRRequest{SSID: "Ouvert"}); err != nil || text != "Ouvert\n\n\n" {
		t.Fatalf("open network without language: %q, %v", text, err)
	}
	for name, request := range map[string]wifiQRRequest{
		"empty name":          {},
		"long name":           {SSID: strings.Repeat("a", 33)},
		"long password":       {SSID: "a", Password: strings.Repeat("p", 64)},
		"line break in name":  {SSID: "a\nb"},
		"line break password": {SSID: "a", Password: "p\rq"},
		"space in password":   {SSID: "a", Password: "mot de passe"},
		"invalid UTF-8":       {SSID: "a\xff"},
		"unknown language":    {SSID: "a", Language: "nl"},
	} {
		if _, err := wifiQRText(request); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestWiFiQRIsAnUncachedPNG(t *testing.T) {
	api := (&Manager{}).Handler()
	post := func(body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		api.ServeHTTP(response, httptest.NewRequest("POST", "/api/v1/wifi-qr", strings.NewReader(body)))
		return response
	}
	response := post(`{"ssid":"Maison","password":"secret123","language":"fr"}`)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/png" ||
		response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, headers %v", response.Code, response.Header())
	}
	image, err := png.Decode(bytes.NewReader(response.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	// Version 1 at least (21 modules) plus the 4-module border, 12 pixels
	// each: large enough for the camera at arm's length.
	if size := image.Bounds().Dx(); size < (21+8)*12 || size%12 != 0 || size != image.Bounds().Dy() {
		t.Fatalf("image %v", image.Bounds())
	}
	for _, body := range []string{`{"ssid":""}`, `{"ssid":"a","extra":1}`, `not json`} {
		if response := post(body); response.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, response.Code)
		}
	}
}

// The code holds the text in UTF-8 behind its ECI header, as the app's ZXing
// draws it, so that a camera reads a non-ASCII name.
func TestWiFiQRReadsBackInUTF8(t *testing.T) {
	api := (&Manager{}).Handler()
	response := httptest.NewRecorder()
	api.ServeHTTP(response, httptest.NewRequest("POST", "/api/v1/wifi-qr",
		strings.NewReader(`{"ssid":"Café","password":"clé-é","language":"fr"}`)))
	image, err := png.Decode(bytes.NewReader(response.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(image)
	if err != nil {
		t.Fatal(err)
	}
	result, err := qrcode.NewQRCodeReader().Decode(bitmap, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.GetText() != "Café\nclé-é\nfr\n" ||
		result.GetResultMetadata()[gozxing.ResultMetadataType_SYMBOLOGY_IDENTIFIER] != "]Q2" {
		t.Fatalf("text %q, metadata %v", result.GetText(), result.GetResultMetadata())
	}
}
