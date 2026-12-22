package manager

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
)

// The Netvue account's states in the status.
const (
	cloudNotConfigured        = "not_configured"
	cloudConnected            = "connected"
	cloudAuthenticationFailed = "authentication_failed"
	cloudUnreachable          = "unreachable"
)

// CloudStatus is the Netvue account's state; it never names the account.
type CloudStatus struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// CameraCloud is what the Netvue cloud last gave about a camera.
type CameraCloud struct {
	// Access is "owner" or "shared": a shared account changes fewer settings.
	Access   string                  `json:"access"`
	ReadAt   time.Time               `json:"read_at"`
	Settings map[string]CloudSetting `json:"settings"`
	Commands []string                `json:"commands"`
	Firmware CloudFirmware           `json:"firmware"`
	// WiFiSignal is netStatus.wifiSignalStrength (Real: -51 to -66).
	WiFiSignal *int `json:"wifi_signal_dbm,omitempty"`
	Asleep     bool `json:"asleep"`
}

// CloudSetting is a setting this account may see on the camera; Value is
// null when the cloud did not give it.
type CloudSetting struct {
	Kind     string   `json:"kind"`
	Value    any      `json:"value"`
	Min      *int     `json:"min,omitempty"`
	Max      *int     `json:"max,omitempty"`
	Options  []string `json:"options,omitempty"`
	Writable bool     `json:"writable"`
}

type CloudFirmware struct {
	Installed    string `json:"installed"`
	Latest       string `json:"latest"`
	UpgradeState *int   `json:"upgrade_state,omitempty"`
}

// cloudState is the account and the last read, by upper-case serial.
type cloudState struct {
	mu      sync.Mutex
	client  *cloud.Client
	status  CloudStatus
	cameras map[string]*CameraCloud
	// wake asks the read loop for a read now.
	wake chan struct{}
}

type cloudAccountRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (manager *Manager) cloudFile() string {
	return filepath.Join(filepath.Dir(manager.camerasFile), "cloud.json")
}

// setCloudClient replaces the account, forgets what the last one read and
// asks for a read.
func (manager *Manager) setCloudClient(client *cloud.Client, state string) {
	manager.cloud.mu.Lock()
	manager.cloud.client, manager.cloud.status = client, CloudStatus{State: state}
	manager.cloud.cameras = nil
	manager.cloud.mu.Unlock()
	manager.wakeCloud()
}

// wakeCloud asks the read loop for a read now.
func (manager *Manager) wakeCloud() {
	select {
	case manager.cloud.wake <- struct{}{}:
	default:
	}
}

// loadCloud takes the saved account. The streams do not depend on the
// cloud: an unreadable file leaves the account unset.
func (manager *Manager) loadCloud() {
	if manager.camerasFile == "" {
		return
	}
	data, err := os.ReadFile(manager.cloudFile())
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var account cloud.Account
	if err == nil {
		err = json.Unmarshal(data, &account)
	}
	if err == nil && (account.Email == "" || account.PasswordMD5 == "" || account.UCID == "" || account.UDID == "") {
		err = errors.New("incomplete account")
	}
	if err != nil {
		slog.Error("Unable to read the Netvue account; set it again", "error", err)
		return
	}
	// The loop's first read follows: no wake, which would read twice.
	manager.cloud.mu.Lock()
	manager.cloud.client = cloud.NewClient(account, manager.cloudEndpoints, manager.cloudHTTP)
	manager.cloud.status = CloudStatus{State: cloudConnected}
	manager.cloud.mu.Unlock()
}

// startCloud reads the cloud every cloudInterval, and at once when the
// account changes.
func (manager *Manager) startCloud() {
	manager.loadCloud()
	manager.wg.Add(1)
	go func() {
		defer manager.wg.Done()
		failures := 0
		for {
			var next <-chan time.Time
			if err := manager.readCloud(manager.ctx); err != nil && manager.ctx.Err() == nil {
				failures++
				if delay := cloudRetryDelay(err, failures); delay > 0 {
					next = time.After(delay)
					slog.Warn("Netvue cloud read failed", "retry_in", delay, "error", err)
				} else {
					slog.Warn("Netvue login refused; set the Netvue account again", "error", err)
				}
			} else {
				failures = 0
				next = time.After(manager.settings.cloudInterval)
			}
			select {
			case <-manager.ctx.Done():
				return
			case <-manager.cloud.wake: // the backoff goes on: a success resets it
			case <-next:
			}
		}
	}()
}

// cloudRetryDelay is 1 min after a failure, doubling up to 1 h. A refused
// login gets 0: only a new account or a restart tries the password again
// (readCloud), as Netvue's lockout policy is unknown.
func cloudRetryDelay(err error, failures int) time.Duration {
	if errors.Is(err, cloud.ErrLoginRefused) {
		return 0
	}
	return min(time.Minute<<min(failures-1, 6), time.Hour)
}

// readCloud reads the account's cameras that the bridge streams. An outage
// keeps the last read, a refused login drops it (it would never be renewed);
// a change of account meanwhile drops this read. A refused account is not
// read again: only a new account or a restart tries its password.
func (manager *Manager) readCloud(ctx context.Context) error {
	manager.cloud.mu.Lock()
	client := manager.cloud.client
	refused := manager.cloud.status.State == cloudAuthenticationFailed
	manager.cloud.mu.Unlock()
	if client == nil || refused {
		return nil
	}
	cameras, err := readCloudCameras(ctx, client, manager.cameraSerials(), time.Now())
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	if manager.cloud.client != client {
		return nil
	}
	switch {
	case err == nil:
		manager.cloud.status, manager.cloud.cameras = CloudStatus{State: cloudConnected}, cameras
	case errors.Is(err, cloud.ErrLoginRefused):
		manager.cloud.status = CloudStatus{State: cloudAuthenticationFailed, Error: err.Error()}
		manager.cloud.cameras = nil
	default:
		manager.cloud.status = CloudStatus{State: cloudUnreachable, Error: err.Error()}
	}
	return err
}

// cameraSerials are the upper-case serials of the bridge's cameras,
// discovered or saved.
func (manager *Manager) cameraSerials() map[string]bool {
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	serials := map[string]bool{}
	for _, session := range manager.cameras {
		if session.Metadata != nil && session.Metadata.SerialNumber != "" {
			serials[strings.ToUpper(session.Metadata.SerialNumber)] = true
		}
	}
	return serials
}

func readCloudCameras(ctx context.Context, client *cloud.Client, serials map[string]bool,
	now time.Time) (map[string]*CameraCloud, error) {
	devices, err := client.Devices(ctx)
	if err != nil {
		return nil, err
	}
	cameras := map[string]*CameraCloud{}
	for _, device := range devices {
		serial := strings.ToUpper(device.Serial)
		if !serials[serial] {
			continue
		}
		owner := device.OwnedBy(client.Username())
		shadow, err := client.Shadow(ctx, device, owner)
		if err != nil {
			return nil, err
		}
		state := cloud.State{Reported: shadow.Reported, Desired: shadow.Desired, Name: device.Name}
		// The rest only serves owner settings.
		if owner {
			if state.Alerts, err = client.AlertSettings(ctx, device.Serial); err != nil {
				return nil, err
			}
			zone, err := client.TimeZone(ctx, device)
			if err != nil {
				return nil, err
			}
			state.TimeZone = &zone
		}
		cameras[serial] = cameraCloud(device, owner, state, now)
	}
	return cameras, nil
}

// cameraCloud keeps the settings and commands this account may use.
func cameraCloud(device cloud.Device, owner bool, state cloud.State, now time.Time) *CameraCloud {
	camera := &CameraCloud{Access: "shared", ReadAt: now, Settings: map[string]CloudSetting{}, Commands: []string{},
		Firmware: CloudFirmware{Installed: device.CurrentFirmware, Latest: device.NewestFirmware}}
	if owner {
		camera.Access = "owner"
	}
	for _, setting := range cloud.Settings {
		if !setting.Available(device.Ability) || setting.OwnerOnly && !owner {
			continue
		}
		entry := CloudSetting{Kind: string(setting.Kind), Options: setting.Options}
		if setting.Kind == cloud.KindNumber {
			entry.Min, entry.Max = &setting.Min, &setting.Max
		}
		if value, ok := setting.Value(state); ok {
			entry.Value = value
		}
		camera.Settings[setting.Key] = entry
	}
	for command, spec := range cloud.Commands {
		if spec.Available(device.Ability) && (owner || !spec.OwnerOnly) {
			camera.Commands = append(camera.Commands, string(command))
		}
	}
	slices.Sort(camera.Commands)
	camera.Firmware.UpgradeState = reportedInt(state.Reported, "upgradeState")
	if status, ok := state.Reported["netStatus"].(map[string]any); ok {
		camera.WiFiSignal = reportedInt(status, "wifiSignalStrength")
	}
	camera.Asleep, _ = state.Reported["sleep"].(bool)
	return camera
}

// reportedInt reads a number, or a number as text, as the application's
// model has the firmware fields.
func reportedInt(document map[string]any, key string) *int {
	switch value := document[key].(type) {
	case float64:
		number := int(value)
		return &number
	case string:
		if number, err := strconv.Atoi(value); err == nil {
			return &number
		}
	}
	return nil
}

// withCloud adds to each camera what the cloud last gave about it.
func (manager *Manager) withCloud(cameras []Camera) []Camera {
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	for index := range cameras {
		if metadata := cameras[index].Metadata; metadata != nil && metadata.SerialNumber != "" {
			cameras[index].Cloud = manager.cloud.cameras[strings.ToUpper(metadata.SerialNumber)]
		}
	}
	return cameras
}

func (manager *Manager) cloudStatus() CloudStatus {
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	return manager.cloud.status
}

// handlePutCloudAccount saves the account once the cloud accepts it. Its
// errors are never 401, which Home Assistant reads as a refused bridge token.
func (manager *Manager) handlePutCloudAccount(w http.ResponseWriter, r *http.Request) {
	var request cloudAccountRequest
	if !decodeJSONRequest(w, r, &request, "invalid account request") {
		return
	}
	if manager.camerasFile == "" {
		writeAPIError(w, http.StatusBadRequest, "a data directory is required")
		return
	}
	email := strings.TrimSpace(request.Email)
	if email == "" || request.Password == "" {
		writeAPIError(w, http.StatusBadRequest, "email and password are required")
		return
	}
	account := cloud.NewAccount(email, request.Password)
	client := cloud.NewClient(account, manager.cloudEndpoints, manager.cloudHTTP)
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	switch err := client.Login(ctx); {
	case errors.Is(err, cloud.ErrLoginRefused):
		writeAPIError(w, http.StatusUnprocessableEntity, "netvue_login_refused")
		return
	case err != nil:
		slog.Warn("Netvue login failed", "error", err)
		writeAPIError(w, http.StatusBadGateway, "netvue_unreachable")
		return
	}
	data, err := json.Marshal(account)
	if err == nil {
		err = writeFileSynced(manager.cloudFile(), data)
	}
	if err != nil {
		slog.Error("Unable to save the Netvue account", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "unable to save the account")
		return
	}
	manager.setCloudClient(client, cloudConnected)
	writeJSON(w, http.StatusOK, manager.cloudStatus())
}

func (manager *Manager) handleDeleteCloudAccount(w http.ResponseWriter, _ *http.Request) {
	if manager.camerasFile != "" {
		if err := os.Remove(manager.cloudFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Error("Unable to remove the Netvue account", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "unable to remove the account")
			return
		}
	}
	manager.setCloudClient(nil, cloudNotConfigured)
	w.WriteHeader(http.StatusNoContent)
}
