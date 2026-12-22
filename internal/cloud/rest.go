package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Ability holds the capability bits the app tests to offer a setting.
type Ability struct {
	CN, CN2, VI uint64
}

// Device is a camera of the account's list.
type Device struct {
	Serial, DeviceID, Name, GroupID, IoTRegion, IoTEndpoint, OwnerName, WebEndpoint string
	// Integers as text, comparable as text.
	CurrentFirmware, NewestFirmware string
	Ability                         Ability
}

// OwnedBy is the app's rule: the owner's user name is the login's, case ignored.
func (d Device) OwnedBy(username string) bool {
	return username != "" && strings.EqualFold(d.OwnerName, username)
}

// text decodes a JSON string or number.
type text string

func (t *text) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err == nil {
		*t = text(value)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*t = text(number)
	return nil
}

// Devices lists the account's cameras, owned and shared.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	if err := c.ensureLogin(ctx); err != nil {
		return nil, err
	}
	var reply struct {
		Devices []struct {
			Serial          text   `json:"serialNumber"`
			DeviceID        text   `json:"deviceID"`
			Name            string `json:"deviceName"`
			GroupID         text   `json:"groupId"`
			IoTRegion       string `json:"iotRegion"`
			IoTEndpoint     string `json:"iotEndpoint"`
			OwnerName       string `json:"ownerName"`
			WebEndpoint     string `json:"webEndpoint"`
			CurrentFirmware text   `json:"currentFirmware"`
			NewestFirmware  text   `json:"newestFirmware"`
			Ability         string `json:"ability"`
		} `json:"devices"`
	}
	if err := c.do(ctx, http.MethodGet, c.localURL("/v1/devices/v3?type=all"), nil, &reply); err != nil {
		return nil, err
	}
	devices := make([]Device, 0, len(reply.Devices))
	for _, item := range reply.Devices {
		device := Device{
			Serial: string(item.Serial), DeviceID: string(item.DeviceID), Name: item.Name,
			GroupID: string(item.GroupID), IoTRegion: item.IoTRegion, IoTEndpoint: item.IoTEndpoint,
			OwnerName: item.OwnerName, WebEndpoint: strings.TrimSuffix(item.WebEndpoint, "/"),
			CurrentFirmware: string(item.CurrentFirmware), NewestFirmware: string(item.NewestFirmware),
		}
		// Absent or unreadable: nothing is offered.
		if item.Ability != "" {
			var bits struct{ CN, CN2, VI text }
			if json.Unmarshal([]byte(item.Ability), &bits) == nil {
				device.Ability = Ability{CN: parseBits(bits.CN), CN2: parseBits(bits.CN2), VI: parseBits(bits.VI)}
			}
		}
		devices = append(devices, device)
	}
	return devices, nil
}

// parseBits reads a word of 32 bits; the app reads Java ints, so bit 31 may
// come negative.
func parseBits(value text) uint64 {
	bits, _ := strconv.ParseInt(string(value), 10, 64)
	return uint64(uint32(bits))
}

// Credentials sign the camera's shadow and MQTT requests (AWS STS).
type Credentials struct {
	AccessKeyID, SecretAccessKey, SessionToken string
	Expires                                    time.Time
	lifetime                                   time.Duration
}

// fresh is the app's rule: renewed when less than min(20 %, 10 min) of its
// life is left.
func (credentials Credentials) fresh(now time.Time) bool {
	margin := min(credentials.lifetime/5, 10*time.Minute)
	return credentials.AccessKeyID != "" && now.Before(credentials.Expires.Add(-margin))
}

type credentialsKey struct {
	groupID string
	owner   bool
}

// Credentials gives the AWS credentials of a camera group: STS type 1 for its
// owner, type 2 for an account it is shared with.
func (c *Client) Credentials(ctx context.Context, groupID string, owner bool) (Credentials, error) {
	key := credentialsKey{groupID, owner}
	c.mu.Lock()
	cached := c.credentials[key]
	c.mu.Unlock()
	if cached.fresh(c.now()) {
		return cached, nil
	}
	if err := c.ensureLogin(ctx); err != nil {
		return Credentials{}, err
	}
	kind := "2"
	if owner {
		kind = "1"
	}
	query := url.Values{"groupId": {groupID}, "area": {"global"}, "type": {kind}}
	var reply struct {
		AccessKeyID     string `json:"accessKeyId"`
		SecretAccessKey string `json:"secretAccessKey"`
		SessionToken    string `json:"sessionToken"`
		ExpireTime      text   `json:"expireTime"`
	}
	if err := c.do(ctx, http.MethodGet, c.localURL("/v1/sts/client?"+query.Encode()), nil, &reply); err != nil {
		return Credentials{}, err
	}
	seconds, err := strconv.Atoi(string(reply.ExpireTime))
	if err != nil || seconds <= 0 || reply.AccessKeyID == "" {
		return Credentials{}, fmt.Errorf("%w: unexpected STS reply", ErrUnavailable)
	}
	lifetime := time.Duration(seconds) * time.Second
	credentials := Credentials{
		AccessKeyID: reply.AccessKeyID, SecretAccessKey: reply.SecretAccessKey, SessionToken: reply.SessionToken,
		Expires: c.now().Add(lifetime), lifetime: lifetime,
	}
	c.mu.Lock()
	c.credentials[key] = credentials
	c.mu.Unlock()
	return credentials, nil
}

// AlertSettings are the cloud's alert settings of a camera (REST).
func (c *Client) AlertSettings(ctx context.Context, serial string) (map[string]any, error) {
	if err := c.ensureLogin(ctx); err != nil {
		return nil, err
	}
	var settings map[string]any
	err := c.do(ctx, http.MethodGet, c.endpoints.API2+"/devices/"+url.PathEscape(serial)+"/settings", nil, &settings)
	return settings, err
}

// PutAlertSettings sends patch as it is: only the fields it holds.
func (c *Client) PutAlertSettings(ctx context.Context, serial string, patch map[string]any) error {
	return c.do(ctx, http.MethodPut, c.endpoints.API2+"/devices/"+url.PathEscape(serial)+"/settings", patch, nil)
}

// TimeZone is the camera's, which the app never sets through the shadow.
type TimeZone struct {
	Name string `json:"timezoneName"`
	// Offset is hhmm: the summer offset all year from the app's settings
	// screen, the standard one after binding (APK).
	Offset     int  `json:"timezone"`
	SummerTime bool `json:"summerTime"`
}

// webURL is path on the camera's web endpoint, the account's local host if none.
func (c *Client) webURL(device Device, path string) string {
	if device.WebEndpoint != "" {
		return device.WebEndpoint + path
	}
	return c.localURL(path)
}

func (c *Client) TimeZone(ctx context.Context, device Device) (TimeZone, error) {
	var zone TimeZone
	if err := c.ensureLogin(ctx); err != nil {
		return zone, err
	}
	err := c.do(ctx, http.MethodGet, c.webURL(device, "/v1/device/"+url.PathEscape(device.Serial)+"/timezone"), nil, &zone)
	return zone, err
}

func (c *Client) SetTimeZone(ctx context.Context, device Device, zone TimeZone) error {
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, c.webURL(device, "/v1/device/"+url.PathEscape(device.Serial)+"/timezone"), zone, nil)
}

// Rename changes the camera's name in the cloud.
func (c *Client) Rename(ctx context.Context, device Device, name string) error {
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPut, c.webURL(device, "/v1/device/"+url.PathEscape(device.DeviceID)),
		map[string]string{"name": name}, nil)
}
