package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// Shadow is a camera's AWS IoT shadow: reported is its state, desired what
// clients last asked for.
type Shadow struct {
	Reported, Desired map[string]any
}

// Shadow reads the camera's unnamed shadow, with the STS type of the access.
func (c *Client) Shadow(ctx context.Context, device Device, owner bool) (Shadow, error) {
	var reply struct {
		State struct {
			Reported map[string]any `json:"reported"`
			Desired  map[string]any `json:"desired"`
		} `json:"state"`
	}
	err := c.sendShadow(ctx, http.MethodGet, device, owner, nil, &reply)
	return Shadow{Reported: reply.State.Reported, Desired: reply.State.Desired}, err
}

// UpdateShadow writes desired as it is: only the keys it holds. Only an
// owner may write (Real: a shared account is refused with HTTP 403).
func (c *Client) UpdateShadow(ctx context.Context, device Device, desired map[string]any) error {
	body, err := json.Marshal(map[string]any{"state": map[string]any{"desired": desired}})
	if err != nil {
		return err
	}
	return c.sendShadow(ctx, http.MethodPost, device, true, body, nil)
}

func (c *Client) sendShadow(ctx context.Context, method string, device Device, owner bool, body []byte, reply any) error {
	credentials, err := c.Credentials(ctx, device.GroupID, owner)
	if err != nil {
		return err
	}
	target := "https://" + device.IoTEndpoint + "/things/" + url.PathEscape(device.Serial) + "/shadow"
	request, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	signRequest(request, body, credentials, device.IoTRegion, c.now())
	return c.exchange(request, reply)
}
