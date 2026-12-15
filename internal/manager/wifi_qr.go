package manager

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	qrcode "github.com/skip2/go-qrcode"
)

// wifiQRLanguages are the voice prompt languages of the Netvue app's QR; any
// other language is sent empty, as the app does.
var wifiQRLanguages = []string{"en", "zh", "de", "es", "fr", "it", "ja", "pt", "ru"}

type wifiQRRequest struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
	Language string `json:"language"`
}

// wifiQRText is what a Netvue camera in Wi-Fi setup mode reads from the QR
// code the app shows: "SSID\nPASSWORD\nLANGUAGE\n" (docs/netvue-cloud.md).
func wifiQRText(request wifiQRRequest) (string, error) {
	switch {
	case request.SSID == "" || len(request.SSID) > 32:
		return "", errors.New("the Wi-Fi name must have 1 to 32 bytes")
	case len(request.Password) > 63:
		return "", errors.New("the Wi-Fi password must have at most 63 bytes")
	case strings.ContainsAny(request.SSID+request.Password, "\r\n"):
		return "", errors.New("the Wi-Fi name and password cannot contain a line break")
	case !utf8.ValidString(request.SSID + request.Password):
		return "", errors.New("the Wi-Fi name and password must be UTF-8")
	case request.Language != "" && !slices.Contains(wifiQRLanguages, request.Language):
		return "", errors.New("unknown camera language")
	}
	return request.SSID + "\n" + request.Password + "\n" + request.Language + "\n", nil
}

// handleWiFiQR draws that QR code as a PNG. The password only passes through:
// it is neither stored nor logged, and the image is not cached.
func handleWiFiQR(w http.ResponseWriter, r *http.Request) {
	var request wifiQRRequest
	if !decodeJSONRequest(w, r, &request, "invalid Wi-Fi QR request") {
		return
	}
	text, err := wifiQRText(request)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Level L and the most readable mask, as the app's ZXing; 8 pixels per
	// module and the 4-module white border.
	// shortcut: byte mode without the UTF-8 ECI header of the app's ZXing;
	// enough for ASCII names, to revisit if a non-ASCII name is not read.
	image, err := qrcode.Encode(text, qrcode.Low, -8)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "cannot draw the QR code")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(image)
}
