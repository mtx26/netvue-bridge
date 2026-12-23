package manager

import (
	"bytes"
	"errors"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// wifiQRLanguages are the voice prompt languages of the Netvue app's QR; the
// app sends an empty language for any other, the caller does the same.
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
	case strings.Contains(request.Password, " "):
		// As the app: whether the camera takes one is unknown.
		return "", errors.New("the Wi-Fi password cannot contain a space")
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
	// As the app's ZXing: level L, the most readable mask and UTF-8 behind its
	// ECI header. The bridge's choices: 12 pixels per module, for a screen at
	// arm's length, and the 4-module white border (the app draws none).
	hints := map[gozxing.EncodeHintType]any{gozxing.EncodeHintType_CHARACTER_SET: "UTF-8"}
	writer := qrcode.NewQRCodeWriter()
	code, err := writer.Encode(text, gozxing.BarcodeFormat_QR_CODE, 0, 0, hints)
	if err == nil {
		code, err = writer.Encode(text, gozxing.BarcodeFormat_QR_CODE, code.GetWidth()*12, code.GetHeight()*12, hints)
	}
	var image bytes.Buffer
	if err == nil {
		err = png.Encode(&image, code)
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "cannot draw the QR code")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(image.Bytes())
}
