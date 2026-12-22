package manager

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg" // the phones' photos
	_ "image/png"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

const (
	// maxLabelPhoto is a phone's photo at full size.
	maxLabelPhoto = 24 << 20
	// maxLabelPixels refuses an image that would not fit in memory decoded.
	maxLabelPixels = 50_000_000
)

// labelSerial is what the label's QR code holds: the 16-digit serial number
// (Netvue_Vigil.json, ^\d{16}$).
var labelSerial = regexp.MustCompile(`^\d{16}$`)

var errLabelUnreadable = errors.New("label_unreadable")

// readLabel reads the serial from a photo of the camera's label. One at a time:
// a 12-megapixel photo takes about 70 MB to read.
func (manager *Manager) readLabel(data []byte) (string, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width*config.Height > maxLabelPixels {
		return "", errLabelUnreadable
	}
	manager.labelMu.Lock()
	defer manager.labelMu.Unlock()
	photo, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errLabelUnreadable
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(photo)
	if err != nil {
		return "", errLabelUnreadable
	}
	result, err := qrcode.NewQRCodeReader().Decode(bitmap,
		map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil {
		return "", errLabelUnreadable
	}
	return strings.TrimSpace(result.GetText()), nil
}

// handleSetupLabel reads the serial number of the camera to set up from a
// photo of its label, which the web page and Home Assistant cannot scan.
func (manager *Manager) handleSetupLabel(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLabelPhoto))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "photo too large")
		return
	case err != nil:
		writeAPIError(w, http.StatusBadRequest, "invalid photo")
		return
	}
	serial, err := manager.readLabel(data)
	switch {
	case err != nil:
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
	case !labelSerial.MatchString(serial):
		writeAPIError(w, http.StatusUnprocessableEntity, "not_a_label")
	default:
		writeJSON(w, http.StatusOK, map[string]string{"serial": serial})
	}
}
