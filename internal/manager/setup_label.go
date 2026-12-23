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
	// JPEG decoded on its planes: about 80 MB for a phone's 4:2:0 photo, 155
	// at most.
	maxLabelPixels = 51_000_000
	// maxLabelOtherPixels bounds any other image, a screenshot or a scan,
	// which costs more than its header tells: a progressive JPEG keeps all its
	// coefficients, a PNG is read pixel by pixel, and a grey one with a
	// transparent colour becomes NRGBA. Half as many at 16 bits.
	// A phone's 12-megapixel photo (up to 4080 × 3072) stays within it.
	maxLabelOtherPixels = 12_600_000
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
		if format == "jpeg" && planarJPEG(data) {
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

// planarJPEG tells whether Go decodes this JPEG on its planes, which the
// label is read from: a baseline frame (a progressive one keeps all its
// coefficients), with no Adobe segment and no components named R, G and B,
// which make Go convert it to RGB, even when DecodeConfig did not see it
// (after a scan, or once a later APP0 cancels the JFIF one). It walks the
// markers as Go does and says no to anything else, such as a restart marker,
// a stuffed byte or any byte out of place, which Go skips.
func planarJPEG(data []byte) bool {
	frame := false
	for i := 2; i+3 < len(data); {
		marker := data[i+1]
		switch {
		case data[i] != 0xff:
			return false
		case marker == 0xff: // fill byte
			i++
			continue
		case marker == 0xd9: // end of image
			return frame
		case marker == 0xc0 || marker == 0xc1:
			if i+17 > len(data) || data[i+9] == 3 && data[i+10] == 'R' && data[i+13] == 'G' && data[i+16] == 'B' {
				return false
			}
			frame = true
		case marker == 0xda && frame, marker == 0xc4, marker == 0xdb, marker == 0xdd, marker == 0xfe,
			0xe0 <= marker && marker <= 0xef && marker != 0xee:
		default:
			return false
		}
		length := int(binary.BigEndian.Uint16(data[i+2:]))
		if length < 2 {
			return false
		}
		i += 2 + length
		if marker == 0xda { // coded data, up to the next marker
			for i+1 < len(data) && (data[i] != 0xff || data[i+1] == 0 || 0xd0 <= data[i+1] && data[i+1] <= 0xd7) {
				i++
			}
		}
	}
	return frame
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
