package manager

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// Setting up a new or reset camera without the Netvue app (docs/bridge.md):
// once the camera has read its Wi-Fi QR code, the search finds it on the LAN
// and the binding gives it to the bridge's Netvue account. Adding it to the
// bridge is then the usual POST /api/v1/cameras.

// setupCamera is a camera the search found that the account lacks.
type setupCamera struct {
	Host     string `json:"host"`
	Serial   string `json:"serial"`
	WiFiSSID string `json:"wifi_ssid,omitempty"`
}

type setupBindRequest struct {
	Host     string `json:"host"`
	Name     string `json:"name"`
	TimeZone string `json:"time_zone"`
}

// setupClient is the account's client, nil without an account that logs in.
func (manager *Manager) setupClient(w http.ResponseWriter) *cloud.Client {
	manager.cloud.mu.Lock()
	client := manager.cloud.client
	if manager.cloud.status.State == cloudAuthenticationFailed {
		client = nil
	}
	manager.cloud.mu.Unlock()
	if client == nil {
		writeAPIError(w, http.StatusConflict, "cloud_account_needed")
	}
	return client
}

// handleSetupSearch searches the LAN until a camera that the account lacks
// answers with its offline token, for setupWait at most, as the app does.
func (manager *Manager) handleSetupSearch(w http.ResponseWriter, r *http.Request) {
	client := manager.setupClient(w)
	if client == nil {
		return
	}
	ctx, done := manager.startDiscovery(w, r)
	if ctx == nil {
		return
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, manager.setupWait)
	defer cancel()
	devices, err := client.Devices(ctx)
	if err != nil {
		manager.noteLoginRefused(client, err)
		writeCloudError(w, err, "search", "setup")
		return
	}
	known := make(map[string]bool, len(devices))
	for _, device := range devices {
		known[strings.ToUpper(device.Serial)] = true
	}
	for ctx.Err() == nil {
		results, err := manager.discoverLAN(ctx, manager.source, manager.settings.discoveryDuration)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			writeManagerError(w, err)
			return
		}
		found, cameras := map[string]netvue.DiscoveryResult{}, []setupCamera{}
		for _, result := range results {
			// Without an offline token the camera cannot be bound.
			if result.OfflineToken == "" || result.Metadata == nil || result.Metadata.SerialNumber == "" ||
				known[strings.ToUpper(result.Metadata.SerialNumber)] {
				continue
			}
			found[result.Host] = result
			cameras = append(cameras, setupCamera{Host: result.Host, Serial: result.Metadata.SerialNumber,
				WiFiSSID: result.Metadata.WiFiSSID})
		}
		if len(cameras) == 0 {
			continue
		}
		// Also for the add that follows the binding: it takes the serial.
		if _, err := manager.cacheDiscoveryResults(results); err != nil {
			writeManagerError(w, err)
			return
		}
		manager.mu.Lock()
		manager.setupFound = found
		manager.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string][]setupCamera{"cameras": cameras})
		return
	}
	switch {
	case r.Context().Err() != nil:
	case manager.ctx.Err() != nil:
		writeManagerError(w, ErrManagerClosed)
	default:
		writeJSON(w, http.StatusOK, map[string][]setupCamera{"cameras": {}})
	}
}

// handleSetupBind gives a camera of the last search to the account, then
// writes the time zone as the app does; that write failing is not fatal.
func (manager *Manager) handleSetupBind(w http.ResponseWriter, r *http.Request) {
	var request setupBindRequest
	if !decodeJSONRequest(w, r, &request, "invalid setup request") {
		return
	}
	client := manager.setupClient(w)
	if client == nil {
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" || !validCameraName(name) {
		writeAPIError(w, http.StatusBadRequest, "invalid camera name")
		return
	}
	zone, err := cloud.BindingTimeZone(request.TimeZone, time.Now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid time zone")
		return
	}
	host, _ := normalizeCameraHost(request.Host)
	manager.mu.RLock()
	result, found := manager.setupFound[host]
	manager.mu.RUnlock()
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found")
		return
	}
	device, err := client.Bind(r.Context(), cloud.Binding{
		Serial: result.Metadata.SerialNumber, Name: name, OfflineToken: result.OfflineToken,
		SSID: result.Metadata.WiFiSSID, Address: net.JoinHostPort(result.Host, strconv.Itoa(result.ConnectionPort)),
	})
	switch {
	case errors.Is(err, cloud.ErrOwnedElsewhere):
		writeAPIError(w, http.StatusConflict, "owned_elsewhere")
		return
	case errors.Is(err, cloud.ErrBindingRefused):
		slog.Warn("Netvue binding refused", "error", err)
		writeAPIError(w, http.StatusConflict, "binding_refused")
		return
	case err != nil:
		manager.noteLoginRefused(client, err)
		writeCloudError(w, err, "binding", "setup")
		return
	}
	if err := client.SetTimeZone(r.Context(), device, zone); err != nil {
		slog.Warn("Netvue time zone not written after binding", "error", err)
	}
	manager.mu.Lock()
	delete(manager.setupFound, host)
	manager.mu.Unlock()
	manager.wakeCloud()
	writeJSON(w, http.StatusOK, map[string]string{"serial": device.Serial})
}
