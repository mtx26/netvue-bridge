package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Share is a camera's share with another account, as its owner sees it.
type Share struct {
	ID string `json:"id"`
	// User is the invitee as the cloud names it.
	User    string `json:"user"`
	Enabled bool   `json:"enabled"`
}

// flag decodes a JSON boolean or number, 0 being false.
type flag bool

func (f *flag) UnmarshalJSON(data []byte) error {
	var value bool
	if err := json.Unmarshal(data, &value); err == nil {
		*f = flag(value)
		return nil
	}
	var number float64
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*f = number != 0
	return nil
}

// Shares lists the camera's shares; only its owner may.
func (c *Client) Shares(ctx context.Context, device Device) ([]Share, error) {
	if err := c.ensureLogin(ctx); err != nil {
		return nil, err
	}
	var reply struct {
		Sharings []struct {
			ID      text `json:"SID"`
			User    text `json:"TE"`
			Enabled flag `json:"EE"`
		} `json:"sharings"`
	}
	if err := c.do(ctx, http.MethodGet, c.localURL("/v1/sharings/device/"+url.PathEscape(device.DeviceID)+"?v=v1"), nil, &reply); err != nil {
		return nil, err
	}
	shares := make([]Share, 0, len(reply.Sharings))
	for _, item := range reply.Sharings {
		shares = append(shares, Share{ID: string(item.ID), User: string(item.User), Enabled: bool(item.Enabled)})
	}
	return shares, nil
}

// Share shares the camera with a user name or an e-mail; the invitee accepts
// nothing and the share is enabled at once (Real).
func (c *Client) Share(ctx context.Context, device Device, user string) (Share, error) {
	if err := c.ensureLogin(ctx); err != nil {
		return Share{}, err
	}
	body := map[string]any{"deviceid": json.Number(device.DeviceID), "username": user}
	var reply struct {
		ID text `json:"sharingid"`
	}
	err := c.do(ctx, http.MethodPost, c.webURL(device, "/v1/sharings"), body, &reply)
	var api *apiError
	if errors.As(err, &api) {
		switch api.ret {
		case 2:
			return Share{}, fmt.Errorf("%w (ret 2)", ErrNoSuchUser)
		case 29:
			return Share{}, fmt.Errorf("%w (ret 29)", ErrAlreadyShared)
		case 30:
			return Share{}, fmt.Errorf("%w (ret 30)", ErrOwnAccount)
		}
	}
	if err != nil {
		return Share{}, err
	}
	if reply.ID == "" {
		return Share{}, fmt.Errorf("%w: share reply without its id", ErrUnavailable)
	}
	return Share{ID: string(reply.ID), User: user, Enabled: true}, nil
}

// SetShareEnabled pauses or resumes a share.
func (c *Client) SetShareEnabled(ctx context.Context, device Device, id string, enabled bool) error {
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	return unknownShare(c.do(ctx, http.MethodPut, c.webURL(device, "/v1/sharing/"+url.PathEscape(id)), map[string]bool{"enable": enabled}, nil))
}

// StopShare removes a share.
func (c *Client) StopShare(ctx context.Context, device Device, id string) error {
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	return unknownShare(c.do(ctx, http.MethodDelete, c.webURL(device, "/v1/sharing/"+url.PathEscape(id)), map[string]any{}, nil))
}

// unknownShare names the app's "sharing not exists" (ret 43): a share
// stopped elsewhere meanwhile.
func unknownShare(err error) error {
	var api *apiError
	if errors.As(err, &api) && api.ret == 43 {
		return fmt.Errorf("%w (ret 43)", ErrUnknownShare)
	}
	return err
}

// LeaveShare removes a camera shared with the account from it.
func (c *Client) LeaveShare(ctx context.Context, device Device) error {
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	err := c.do(ctx, http.MethodDelete, c.webURL(device, "/v1/device/"+url.PathEscape(device.DeviceID)+"?type=shared"), nil, nil)
	var api *apiError
	// 15: the camera is not shared with the account.
	if errors.As(err, &api) && api.ret == 15 {
		return fmt.Errorf("%w (ret 15)", ErrForbidden)
	}
	return err
}
