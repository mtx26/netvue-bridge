package manager

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// Setting up a new or reset camera without the Netvue app (docs/bridge.md):
// once the camera has read its Wi-Fi QR code, the search waits for its serial
// number on the LAN, as the app does, and the binding gives it to the
// bridge's Netvue account. Adding it to the bridge is then the usual
// POST /api/v1/cameras.

// setupCamera is the camera that the search found.
type setupCamera struct {
	Host   string `json:"host"`
	Serial string `json:"serial"`
}

type setupSearchRequest struct {
	Serial string `json:"serial"`
}

type setupBindRequest struct {
	Serial   string `json:"serial"`
	Name     string `json:"name"`
	TimeZone string `json:"time_zone"`
	// Account is the e-mail of the account to bind to; empty for the first
	// not refused.
	Account string `json:"account"`
}

// setupSerial is a serial number to wait for: the label's 16 digits for a
// Vigil, letters and digits for another model.
var setupSerial = regexp.MustCompile(`^[0-9A-Za-z]{1,32}$`)

// setupAccount is the account of that e-mail, case ignored, or the first not
// refused when it is empty; nil, with the error written, without an account
// that logs in.
func (manager *Manager) setupAccount(w http.ResponseWriter, email string) *cloudAccount {
	manager.cloud.mu.Lock()
	index := slices.IndexFunc(manager.cloud.accounts, func(account *cloudAccount) bool {
		if email == "" {
			return account.status.State != cloudAuthenticationFailed
		}
		return strings.EqualFold(account.saved.Email, email)
	})
	var account *cloudAccount
	if index >= 0 {
		account = manager.cloud.accounts[index]
	}
	refused := account != nil && account.status.State == cloudAuthenticationFailed
	manager.cloud.mu.Unlock()
	switch {
	case account == nil && email != "":
		writeAPIError(w, http.StatusBadRequest, "unknown_account")
	case account == nil || refused:
		writeAPIError(w, http.StatusConflict, "cloud_account_needed")
	default:
		return account
	}
	return nil
}

// handleSetupSearch searches the LAN until the camera with the label's serial
// answers, for setupWait at most. The account is needed only to bind, but
// checked first: the search would be for nothing.
func (manager *Manager) handleSetupSearch(w http.ResponseWriter, r *http.Request) {
	var request setupSearchRequest
	if !decodeJSONRequest(w, r, &request, "invalid setup request") {
		return
	}
	if !setupSerial.MatchString(request.Serial) {
		writeAPIError(w, http.StatusBadRequest, "invalid serial number")
		return
	}
	if manager.setupAccount(w, "") == nil {
		return
	}
	// The bridge searches the network by itself too: its search is waited
	// for, within the time this one has.
	deadline := time.Now().Add(manager.setupWait)
	ctx, done := manager.startDiscovery(w, r, manager.setupWait)
	if ctx == nil {
		return
	}
	defer done()
	manager.mu.Lock()
	manager.setupFound = netvue.DiscoveryResult{}
	manager.mu.Unlock()
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for ctx.Err() == nil {
		results, err := manager.discoverLAN(ctx, manager.source, manager.settings.discoveryDuration)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			writeManagerError(w, err)
			return
		}
		index := slices.IndexFunc(results, func(result netvue.DiscoveryResult) bool {
			return result.Metadata != nil && strings.EqualFold(result.Metadata.SerialNumber, request.Serial)
		})
		if index < 0 {
			continue
		}
		// Also for the add that follows the binding: it takes the serial.
		if _, err := manager.cacheDiscoveryResults(results); err != nil {
			writeManagerError(w, err)
			return
		}
		found := results[index]
		manager.mu.Lock()
		manager.setupFound = found
		manager.mu.Unlock()
		writeJSON(w, http.StatusOK, setupCamera{Host: found.Host, Serial: found.Metadata.SerialNumber})
		return
	}
	switch {
	case r.Context().Err() != nil:
	case manager.ctx.Err() != nil:
		writeManagerError(w, ErrManagerClosed)
	default:
		writeAPIError(w, http.StatusNotFound, "not_found")
	}
}

// handleSetupBind gives the last search's camera to the account, then writes
// the time zone as the app does; that write failing is not fatal.
func (manager *Manager) handleSetupBind(w http.ResponseWriter, r *http.Request) {
	var request setupBindRequest
	if !decodeJSONRequest(w, r, &request, "invalid setup request") {
		return
	}
	account := manager.setupAccount(w, request.Account)
	if account == nil {
		return
	}
	client := account.client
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
	manager.mu.RLock()
	result := manager.setupFound
	manager.mu.RUnlock()
	if result.Metadata == nil || !strings.EqualFold(result.Metadata.SerialNumber, request.Serial) {
		writeAPIError(w, http.StatusNotFound, "not_found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), manager.setupBindWait)
	defer cancel()
	device, err := client.Bind(ctx, cloud.Binding{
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
		manager.noteLoginRefused(account, err)
		writeCloudError(w, err, "binding", "setup")
		return
	}
	if err := client.SetTimeZone(ctx, device, zone); err != nil {
		slog.Warn("Netvue time zone not written after binding", "error", err)
	}
	manager.mu.Lock()
	if manager.setupFound.Host == result.Host {
		manager.setupFound = netvue.DiscoveryResult{}
	}
	manager.mu.Unlock()
	manager.wakeCloud()
	writeJSON(w, http.StatusOK, map[string]string{"serial": device.Serial})
}
