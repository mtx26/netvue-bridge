package cloud

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var (
	// ErrOwnedElsewhere: another Netvue account has the camera (ret 12); only
	// its owner can remove it.
	ErrOwnedElsewhere = errors.New("the camera is on another Netvue account")
	// ErrBindingRefused: the cloud answered the binding with an error of
	// its own, such as a token it does not accept.
	ErrBindingRefused = errors.New("the Netvue cloud refused the binding")
)

// Binding is what the app sends to give a camera it found on the LAN to the
// account (DeviceBindingTask): the discovery's serial and offline token, the
// camera's network and address.
type Binding struct {
	Serial, Name, OfflineToken, SSID, Address string
}

// Bind gives the camera to the account and returns it from the account's list.
// A camera already on this account counts as bound. As the app, it makes 3
// attempts on a network failure, and reads the list 3 times, 2 s apart.
func (c *Client) Bind(ctx context.Context, binding Binding) (Device, error) {
	if len(binding.OfflineToken) != 8 {
		return Device{}, fmt.Errorf("%w: the camera sent no offline token", ErrBindingRefused)
	}
	if err := c.ensureLogin(ctx); err != nil {
		return Device{}, err
	}
	key := bindingKey(binding.SSID, binding.Address)
	for attempt := 1; ; attempt++ {
		c.mu.Lock()
		now := time.Now().Add(c.offset)
		c.mu.Unlock()
		body := map[string]string{"serialNumber": binding.Serial, "name": binding.Name,
			"token": bindingToken(binding.OfflineToken, now), "key": key}
		err := c.do(ctx, http.MethodPost, c.localURL("/v1/device/0/v2"), body, nil)
		var api *apiError
		cloudError := errors.As(err, &api) && api.ret != 0
		switch {
		case cloudError && api.ret == 28:
			err = nil
		case cloudError && api.ret == 12:
			return Device{}, ErrOwnedElsewhere
		case errors.Is(err, ErrUnavailable) && !cloudError && attempt < 3:
			// What the app calls NET_ERROR (90003): no answer, or none it reads.
			if !c.bindWait(ctx) {
				return Device{}, ctx.Err()
			}
			continue
		}
		if errors.As(err, &api) && api.status < http.StatusInternalServerError && !errors.Is(err, ErrForbidden) {
			return Device{}, fmt.Errorf("%w: %w", ErrBindingRefused, err)
		}
		if err != nil {
			return Device{}, err
		}
		break
	}
	for attempt := 1; ; attempt++ {
		devices, err := c.Devices(ctx)
		if err != nil {
			return Device{}, err
		}
		for _, device := range devices {
			if device.Serial == binding.Serial {
				return device, nil
			}
		}
		if attempt == 3 {
			return Device{}, fmt.Errorf("%w: the camera is missing from the account after binding", ErrUnavailable)
		}
		if !c.bindWait(ctx) {
			return Device{}, ctx.Err()
		}
	}
}

// bindWait spaces the binding's attempts; false when ctx ends first.
func (c *Client) bindWait(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(c.bindRetryDelay):
		return true
	}
}

// bindingToken is the app's Java token1: the hours since the epoch on six hex
// digits, the offline token's first four characters and the first four of
// HMAC-SHA256(hours, offline token).
func bindingToken(offlineToken string, now time.Time) string {
	hours := fmt.Sprintf("%06x", now.UnixMilli()/int64(time.Hour/time.Millisecond))
	return hours + offlineToken[:4] + hmacHex(offlineToken, hours)[:4]
}

// bindingKey is the registration key: MD5 of the SSID and "ip:port".
func bindingKey(ssid, address string) string {
	sum := md5.Sum([]byte(ssid + address))
	return hex.EncodeToString(sum[:])
}

// BindingTimeZone is what the app writes after binding: the zone's standard
// offset in whole hours as hhmm and no summer time
// (DeviceBindingTask.updateDeviceTimeZone).
func BindingTimeZone(name string, now time.Time) (TimeZone, error) {
	if name == "" || name == "Local" {
		return TimeZone{}, errors.New("want a time zone name such as Europe/Paris")
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return TimeZone{}, errors.New("want a time zone name such as Europe/Paris")
	}
	_, january := time.Date(now.Year(), time.January, 1, 12, 0, 0, 0, location).Zone()
	_, july := time.Date(now.Year(), time.July, 1, 12, 0, 0, 0, location).Zone()
	return TimeZone{Name: name, Offset: min(january, july) / 3600 * 100}, nil
}
