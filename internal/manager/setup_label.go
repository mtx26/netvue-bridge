package manager

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg" // the phones' photos
	_ "image/png"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

const (
	// maxLabelPhoto is a phone's photo at full size.
	maxLabelPhoto = 24 << 20
	// maxLabelPixels is a phone's 50-megapixel mode (8160 × 6144), in a
	// baseline JPEG read on its luminance plane: about 80 MB decoded.
	maxLabelPixels = 51_000_000
	// maxLabelOtherPixels bounds any other image, a screenshot or a scan,
	// which costs more than its header tells: a progressive JPEG keeps all its
	// coefficients, a PNG is read pixel by pixel, and a grey one with a
	// transparent colour becomes NRGBA. Half as many at 16 bits.
	maxLabelOtherPixels = 12_000_000
	// labelUploadTime is a phone's upload over a slow Wi-Fi, instead of the
	// server's 5 s read time of an API call.
	labelUploadTime = 60 * time.Second
)

// labelSerial is what the label's QR code holds: the 16-digit serial number
// (Netvue_Vigil.json, ^\d{16}$).
var labelSerial = regexp.MustCompile(`^\d{16}$`)

var (
	errLabelUnreadable = errors.New("label_unreadable")
	// errLabelFormat: neither JPEG nor PNG, such as a HEIC or WebP photo.
	errLabelFormat = errors.New("unsupported_image")
	errLabelLarge  = errors.New("photo_too_large")
)

// readLabel reads the serial from a photo of the camera's label.
func readLabel(data []byte) (string, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	switch {
	case errors.Is(err, image.ErrFormat):
		return "", errLabelFormat
	case err != nil:
		return "", errLabelUnreadable
	}
	limit := maxLabelOtherPixels
	switch config.ColorModel {
	case color.YCbCrModel, color.GrayModel:
		if format == "jpeg" && baselineJPEG(data) {
			limit = maxLabelPixels
		}
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
		limit /= 2
	}
	if config.Width*config.Height > limit {
		return "", errLabelLarge
	}
	photo, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errLabelUnreadable
	}
	bitmap, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(luminance(photo)))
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

// baselineJPEG tells a baseline JPEG (SOF0, SOF1) from a progressive one
// (SOF2), the frames Go decodes, by its first frame header.
func baselineJPEG(data []byte) bool {
	for i := 2; i+4 <= len(data); {
		switch {
		case data[i] != 0xff:
			return false
		case data[i+1] == 0xff: // fill byte
			i++
		case data[i+1] == 0xc0 || data[i+1] == 0xc1:
			return true
		case data[i+1] == 0xc2:
			return false
		default:
			i += 2 + int(binary.BigEndian.Uint16(data[i+2:]))
		}
	}
	return false
}

// luminance is the photo's grey level: a JPEG's or a grey image's own plane,
// not copied; any other image is converted pixel by pixel.
func luminance(photo image.Image) gozxing.LuminanceSource {
	var plane []byte
	stride := 0
	switch photo := photo.(type) {
	case *image.YCbCr:
		plane, stride = photo.Y, photo.YStride
	case *image.Gray:
		plane, stride = photo.Pix, photo.Stride
	}
	bounds := photo.Bounds()
	if plane != nil {
		source, err := gozxing.NewPlanarYUVLuminanceSource(plane, stride, bounds.Dy(), 0, 0, bounds.Dx(), bounds.Dy(), false)
		if err == nil {
			return source
		}
	}
	return gozxing.NewLuminanceSourceFromImage(photo)
}

// handleSetupLabel reads the serial number of the camera to set up from a
// photo of its label, which the web page and Home Assistant cannot scan.
func (manager *Manager) handleSetupLabel(w http.ResponseWriter, r *http.Request) {
	// One photo at a time, its body read only then: memory holds a single one.
	manager.labelMu.Lock()
	defer manager.labelMu.Unlock()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(labelUploadTime))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLabelPhoto))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeAPIError(w, http.StatusRequestEntityTooLarge, errLabelLarge.Error())
		return
	case err != nil:
		writeAPIError(w, http.StatusBadRequest, "invalid photo")
		return
	}
	serial, err := readLabel(data)
	switch {
	case errors.Is(err, errLabelFormat):
		writeAPIError(w, http.StatusUnsupportedMediaType, err.Error())
	case errors.Is(err, errLabelLarge):
		writeAPIError(w, http.StatusRequestEntityTooLarge, err.Error())
	case err != nil:
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
	case !labelSerial.MatchString(serial):
		writeAPIError(w, http.StatusUnprocessableEntity, "not_a_label")
	default:
		writeJSON(w, http.StatusOK, map[string]string{"serial": serial})
	}
}
