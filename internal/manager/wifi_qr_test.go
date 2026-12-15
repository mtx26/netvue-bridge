package manager

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWiFiQRTextFollowsTheNetvueApp(t *testing.T) {
	text, err := wifiQRText(wifiQRRequest{SSID: "Maison", Password: "mot de passe", Language: "fr"})
	if err != nil || text != "Maison\nmot de passe\nfr\n" {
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
	// Version 1 at least (21 modules) plus the 4-module border, 8 pixels each.
	if size := image.Bounds().Dx(); size < (21+8)*8 || size != image.Bounds().Dy() {
		t.Fatalf("image %v", image.Bounds())
	}
	for _, body := range []string{`{"ssid":""}`, `{"ssid":"a","extra":1}`, `not json`} {
		if response := post(body); response.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, response.Code)
		}
	}
}
