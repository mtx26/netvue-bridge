package manager

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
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
	// Email names the account in use, never its password.
	Email string `json:"email,omitempty"`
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
	// Pending: the value shown is the one asked of the camera, which has not
	// applied it yet (asleep or offline).
	Pending bool `json:"pending,omitempty"`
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
	// writeMu runs one write or command at a time, each on a fresh read.
	writeMu sync.Mutex
	// follow ends, by serial, the quick reads that follow a firmware install.
	follow map[string]time.Time
}

// cloudFollowFor is how long the bridge follows a firmware install.
const cloudFollowFor = 15 * time.Minute

// Setting write errors; the cloud's own failures stay as they are.
var (
	errCloudNotOffered = errors.New("setting not offered")
	errOwnerOnly       = errors.New("owner_only")
	errCloudValue      = errors.New("invalid setting value")
)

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
				next = time.After(manager.cloudDelay())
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

// cloudDelay is the wait before the next read: cloudFollow, within
// cloudFollowFor of a firmware install, until the camera runs the new
// version and its upgradeState is no longer 1 to 6, as the app follows it
// (APK).
func (manager *Manager) cloudDelay() time.Duration {
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	delay := manager.settings.cloudInterval
	for serial, until := range manager.cloud.follow {
		camera := manager.cloud.cameras[serial]
		state := (*int)(nil)
		if camera != nil {
			state = camera.Firmware.UpgradeState
		}
		switch {
		case time.Now().After(until):
		case camera == nil, state != nil && *state >= 1 && *state <= 6,
			slices.Contains(camera.Commands, string(cloud.CommandInstallFirmware)):
			delay = manager.cloudFollow
			continue
		}
		delete(manager.cloud.follow, serial)
	}
	return delay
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
	defer manager.syncAsleep() // once writeMu is released
	// Not during a write: this read would bring back the values from before
	// it, and the account is checked after the write that may refuse it.
	manager.cloud.writeMu.Lock()
	defer manager.cloud.writeMu.Unlock()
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
		manager.cloud.refuse(err)
	default:
		manager.cloud.status = CloudStatus{State: cloudUnreachable, Error: err.Error()}
	}
	return err
}

// noteLoginRefused refuses the account when err is its refused login, unless
// another account replaced it meanwhile.
func (manager *Manager) noteLoginRefused(client *cloud.Client, err error) {
	if !errors.Is(err, cloud.ErrLoginRefused) {
		return
	}
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	if manager.cloud.client == client {
		manager.cloud.refuse(err)
	}
}

// refuse drops what a refused account read; only a new account or a restart
// tries its password again. Called with mu held.
func (state *cloudState) refuse(err error) {
	state.status = CloudStatus{State: cloudAuthenticationFailed, Error: err.Error()}
	state.cameras = nil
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
		state, err := readCameraState(ctx, client, device, owner)
		if err != nil {
			return nil, err
		}
		cameras[serial] = cameraCloud(device, owner, state, now)
	}
	return cameras, nil
}

func readCameraState(ctx context.Context, client *cloud.Client, device cloud.Device, owner bool) (cloud.State, error) {
	shadow, err := client.Shadow(ctx, device, owner)
	if err != nil {
		return cloud.State{}, err
	}
	state := cloud.State{Reported: shadow.Reported, Desired: shadow.Desired, Name: device.Name}
	// The rest only serves owner settings.
	if owner {
		if state.Alerts, err = client.AlertSettings(ctx, device.Serial); err != nil {
			return cloud.State{}, err
		}
		zone, err := client.TimeZone(ctx, device)
		if err != nil {
			return cloud.State{}, err
		}
		state.TimeZone = &zone
	}
	return state, nil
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
		entry := CloudSetting{Kind: string(setting.Kind), Options: setting.Options, Writable: !setting.ReadOnly}
		if setting.Kind == cloud.KindNumber {
			entry.Min, entry.Max = &setting.Min, &setting.Max
		}
		if value, ok := setting.Value(state); ok {
			entry.Value = value
			entry.Pending = setting.Channel == cloud.ChannelShadow && !applied(setting, state, value)
		}
		camera.Settings[setting.Key] = entry
	}
	for command, spec := range cloud.Commands {
		if (owner || !spec.OwnerOnly) && command.Offered(device, state) {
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
	status := manager.cloud.status
	if manager.cloud.client != nil {
		status.Email = manager.cloud.client.Email()
	}
	return status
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
	manager.syncAsleep()
	w.WriteHeader(http.StatusNoContent)
}

// syncAsleep ends as asleep the session of each camera the last read shows
// asleep, and restarts each asleep camera it no longer shows so: a sleeping
// camera neither streams nor answers, and its session would only fail.
// Without an account that reads, no camera is taken for asleep; a camera the
// user stopped stays stopped.
func (manager *Manager) syncAsleep() {
	asleep := map[string]bool{}
	manager.cloud.mu.Lock()
	if manager.cloud.status.State == cloudConnected {
		for serial, camera := range manager.cloud.cameras {
			asleep[serial] = camera.Asleep
		}
	}
	manager.cloud.mu.Unlock()
	manager.mu.RLock()
	sessions := slices.Collect(maps.Values(manager.cameras))
	manager.mu.RUnlock()
	for _, session := range sessions {
		manager.syncSessionAsleep(session, asleep)
	}
}

func (manager *Manager) syncSessionAsleep(session *cameraSession, asleep map[string]bool) {
	if session.lockOperation(manager.ctx) != nil {
		return
	}
	defer session.unlockOperation()
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.cameras[session.Host] != session {
		return
	}
	sleeping := session.Metadata != nil && asleep[strings.ToUpper(session.Metadata.SerialNumber)]
	switch {
	// A camera the bridge could not restore keeps its failure: waking it
	// would start it against the rules a start follows.
	case sleeping && (session.State == stateSupervising || session.State == stateFailed && manager.startable(session) == nil):
		session.State = stateStopping
		session.cancel()
		done := session.done
		manager.mu.Unlock()
		<-done
		manager.mu.Lock()
		if manager.cameras[session.Host] == session {
			session.State, session.Error = stateAsleep, ""
			session.health = &cameraHealth{state: stateAsleep}
		}
	case !sleeping && session.State == stateAsleep:
		session.State = stateSupervising
		manager.startLocked(session)
	}
}

// answeredAwake wakes the asleep cameras of these serials, which answered a
// search, and reads the cloud again.
func (manager *Manager) answeredAwake(serials []string) {
	manager.cloud.mu.Lock()
	for _, serial := range serials {
		key := strings.ToUpper(serial)
		if camera := manager.cloud.cameras[key]; camera != nil {
			// Replaced, not changed: views handed out share the old one.
			awake := *camera
			awake.Asleep = false
			manager.cloud.cameras[key] = &awake
		}
	}
	manager.cloud.mu.Unlock()
	manager.syncAsleep()
	manager.wakeCloud()
}

// writeCloudSetting changes one setting of the camera at host: it reads the
// camera afresh, sends that key alone on its channel, then reads it back
// until the camera shows the value or the read-backs end: a camera that does
// not show it yet, asleep for instance, answers with its value unchanged.
func (manager *Manager) writeCloudSetting(ctx context.Context, host, key string, value any) (Camera, error) {
	host, err := normalizeCameraHost(host)
	if err != nil {
		return Camera{}, err
	}
	index := slices.IndexFunc(cloud.Settings, func(setting cloud.Setting) bool { return setting.Key == key })
	if index < 0 || cloud.Settings[index].ReadOnly {
		return Camera{}, errCloudNotOffered
	}
	setting := cloud.Settings[index]
	// Only a wake has a first frame to wait for.
	manager.mu.RLock()
	waking := key == "sleep" && value == false && manager.cameras[host] != nil && manager.cameras[host].State == stateAsleep
	manager.mu.RUnlock()
	err = manager.cloudOperation(ctx, host, func(client *cloud.Client, device cloud.Device, owner bool,
		state cloud.State) error {
		if !setting.Available(device.Ability) {
			return errCloudNotOffered
		}
		if setting.OwnerOnly && !owner {
			return errOwnerOnly
		}
		patch, err := setting.Patch(value, state)
		if err != nil {
			return fmt.Errorf("%w: %w", errCloudValue, err)
		}
		if err := sendCloudSetting(ctx, client, device, setting, patch, state); err != nil {
			return err
		}
		for _, wait := range manager.cloudReadBack {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			// The device too: it holds the name.
			if device, err = readDevice(ctx, client, device.Serial); err != nil {
				return err
			}
			if state, err = readCameraState(ctx, client, device, owner); err != nil {
				return err
			}
			if applied(setting, state, value) {
				break
			}
		}
		manager.cloud.mu.Lock()
		if manager.cloud.client == client && manager.cloud.cameras != nil {
			manager.cloud.cameras[strings.ToUpper(device.Serial)] = cameraCloud(device, owner, state, time.Now())
		}
		manager.cloud.mu.Unlock()
		return nil
	})
	if err != nil {
		return Camera{}, err
	}
	if waking {
		manager.awaitFirstFrame(ctx, host)
	}
	camera, found := manager.Camera(host)
	if !found {
		return Camera{}, ErrCameraNotFound
	}
	return camera, nil
}

// awaitFirstFrame waits, up to wakeWait, for the first frame of a camera
// just woken: a client that reads the stream right after the wake, such as
// Home Assistant, then finds it instead of waiting for its next poll.
func (manager *Manager) awaitFirstFrame(ctx context.Context, host string) {
	deadline := time.Now().Add(manager.wakeWait)
	for time.Now().Before(deadline) {
		manager.mu.RLock()
		session := manager.cameras[host]
		starting := session != nil && session.State == stateSupervising && session.health.lastFrame.IsZero()
		manager.mu.RUnlock()
		if !starting {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// cloudOperation runs operate on a fresh read of the camera at host, after
// the writes and commands before it and never during a cloud read, then
// follows the sleep that the cloud shows. The account is checked once the
// operations before are done: one of them may have found it refused.
func (manager *Manager) cloudOperation(ctx context.Context, host string,
	operate func(client *cloud.Client, device cloud.Device, owner bool, state cloud.State) error) (err error) {
	host, err = normalizeCameraHost(host)
	if err != nil {
		return err
	}
	manager.mu.RLock()
	session := manager.cameras[host]
	serial := ""
	if session != nil && session.Metadata != nil {
		serial = session.Metadata.SerialNumber
	}
	manager.mu.RUnlock()
	if session == nil {
		return ErrCameraNotFound
	}
	defer manager.syncAsleep() // once writeMu is released
	manager.cloud.writeMu.Lock()
	defer manager.cloud.writeMu.Unlock()
	manager.cloud.mu.Lock()
	client := manager.cloud.client
	refused := manager.cloud.status.State == cloudAuthenticationFailed
	manager.cloud.mu.Unlock()
	if serial == "" || client == nil || refused {
		return errCloudNotOffered
	}
	defer func() { manager.noteLoginRefused(client, err) }()
	device, err := readDevice(ctx, client, serial)
	if err != nil {
		return err
	}
	owner := device.OwnedBy(client.Username())
	state, err := readCameraState(ctx, client, device, owner)
	if err != nil {
		return err
	}
	return operate(client, device, owner, state)
}

// cloudCommandRequest is change_wifi's network. The password goes to the
// camera alone: it is neither logged nor kept.
type cloudCommandRequest struct {
	SSID     string  `json:"ssid"`
	Password *string `json:"password"`
}

// wifiNetwork is a network the camera sees. Only cryptType 1 is open: the
// app asks a password for the others, unknown ones included (APK).
type wifiNetwork struct {
	SSID      string `json:"ssid"`
	SignalDBM *int   `json:"signal_dbm"`
	Secured   bool   `json:"secured"`
}

// runCloudCommand sends one command to the camera at host and gives its
// result: the networks for scan_wifi, null for the others.
func (manager *Manager) runCloudCommand(ctx context.Context, host, name string,
	request cloudCommandRequest) (any, error) {
	command := cloud.Command(name)
	spec, known := cloud.Commands[command]
	if !known {
		return nil, errCloudNotOffered
	}
	var payload map[string]any
	if command == cloud.CommandChangeWiFi {
		// A wrong network takes the camera off line, until the app sets it up again.
		// The app asks 6 characters at least of a secured network's password (APK).
		if request.SSID == "" || len(request.SSID) > 32 || request.Password == nil ||
			*request.Password != "" && (len(*request.Password) < 6 || len(*request.Password) > 64) {
			return nil, fmt.Errorf("%w: an SSID of 1 to 32 bytes and a password, empty or of 6 to 64 characters",
				errCloudValue)
		}
		payload = map[string]any{"wifi": map[string]any{"ssid": request.SSID, "pwd": *request.Password}}
	}
	var result any
	err := manager.cloudOperation(ctx, host, func(client *cloud.Client, device cloud.Device, owner bool,
		state cloud.State) error {
		if !command.Offered(device, state) {
			return errCloudNotOffered
		}
		if spec.OwnerOnly && !owner {
			return errOwnerOnly
		}
		message := payload
		if command == cloud.CommandReboot {
			message = map[string]any{"username": device.OwnerName} // the cloud's, as is (APK)
		}
		reply, err := client.Command(ctx, device, state.Reported, spec.Topic, message, spec.Reply)
		if err != nil {
			return err
		}
		switch command {
		case cloud.CommandScanWiFi:
			result = map[string]any{"networks": wifiNetworks(reply)}
		case cloud.CommandInstallFirmware:
			manager.cloud.mu.Lock()
			if manager.cloud.follow == nil {
				manager.cloud.follow = map[string]time.Time{}
			}
			manager.cloud.follow[strings.ToUpper(device.Serial)] = time.Now().Add(cloudFollowFor)
			manager.cloud.mu.Unlock()
			manager.wakeCloud()
		}
		return nil
	})
	return result, err
}

// wifiNetworks lists the wifilist reply as the app does: one entry per name,
// at its best signal, the best first (APK). A network without its name, which
// change_wifi could not join, is left out.
func wifiNetworks(reply map[string]any) []wifiNetwork {
	list, _ := reply["wifilist"].([]any)
	networks := []wifiNetwork{}
	for _, entry := range list {
		fields, _ := entry.(map[string]any)
		ssid, _ := fields["ssid"].(string)
		if ssid == "" {
			continue
		}
		crypt := reportedInt(fields, "cryptType")
		network := wifiNetwork{SSID: ssid, SignalDBM: reportedInt(fields, "signalLevel"), Secured: crypt == nil || *crypt != 1}
		at := slices.IndexFunc(networks, func(known wifiNetwork) bool { return known.SSID == ssid })
		switch {
		case at < 0:
			networks = append(networks, network)
		case network.signal() > networks[at].signal():
			networks[at] = network
		}
	}
	slices.SortStableFunc(networks, func(a, b wifiNetwork) int {
		return cmp.Or(cmp.Compare(b.signal(), a.signal()), strings.Compare(a.SSID, b.SSID))
	})
	return networks
}

func (network wifiNetwork) signal() int {
	if network.SignalDBM == nil {
		return math.MinInt
	}
	return *network.SignalDBM
}

// readDevice is the account's camera of that serial, errCloudNotOffered if
// the account no longer has it.
func readDevice(ctx context.Context, client *cloud.Client, serial string) (cloud.Device, error) {
	devices, err := client.Devices(ctx)
	if err != nil {
		return cloud.Device{}, err
	}
	at := slices.IndexFunc(devices, func(device cloud.Device) bool { return strings.EqualFold(device.Serial, serial) })
	if at < 0 {
		return cloud.Device{}, errCloudNotOffered
	}
	return devices[at], nil
}

func sendCloudSetting(ctx context.Context, client *cloud.Client, device cloud.Device, setting cloud.Setting,
	patch any, state cloud.State) error {
	switch setting.Channel {
	case cloud.ChannelShadow:
		return client.UpdateShadow(ctx, device, patch.(map[string]any))
	case cloud.ChannelAlerts:
		return client.PutAlertSettings(ctx, device.Serial, patch.(map[string]any))
	case cloud.ChannelTimeZone:
		return client.SetTimeZone(ctx, device, patch.(cloud.TimeZone))
	case cloud.ChannelName:
		return client.Rename(ctx, device, patch.(string))
	case cloud.ChannelControl:
		_, err := client.Command(ctx, device, state.Reported, "control", patch.(map[string]any), false)
		return err
	}
	return fmt.Errorf("unknown channel of %s", setting.Key)
}

// applied: the camera shows the value. A shadow setting counts once reported,
// not only desired; the other channels are read where they are written.
func applied(setting cloud.Setting, state cloud.State, value any) bool {
	shown, ok := setting.Value(state)
	if setting.Channel == cloud.ChannelShadow {
		reported := state
		reported.Desired = nil
		applied, appliedOK := setting.Value(reported)
		return ok && appliedOK && sameJSON(shown, applied)
	}
	return ok && sameJSON(shown, value)
}

func sameJSON(a, b any) bool {
	first, errA := json.Marshal(a)
	second, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(first) == string(second)
}

func (manager *Manager) handlePutCloudSetting(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Value any `json:"value"`
	}
	if !decodeJSONRequest(w, r, &request, "invalid setting request") {
		return
	}
	// Bounded like an account check: Home Assistant waits 30 s, and the
	// other cameras' writes and the reads wait for this one.
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	camera, err := manager.writeCloudSetting(ctx, r.PathValue("host"), r.PathValue("key"), request.Value)
	if err != nil {
		writeCloudError(w, err, "setting", r.PathValue("key"))
		return
	}
	writeJSON(w, http.StatusOK, camera)
}

func (manager *Manager) handleCloudCommand(w http.ResponseWriter, r *http.Request) {
	var request cloudCommandRequest
	if r.ContentLength != 0 && !decodeJSONRequest(w, r, &request, "invalid command request") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	result, err := manager.runCloudCommand(ctx, r.PathValue("host"), r.PathValue("command"), request)
	if err != nil {
		writeCloudError(w, err, "command", r.PathValue("command"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result})
}

// writeCloudError answers a failed write or command; the log names what
// failed, never what was sent.
func writeCloudError(w http.ResponseWriter, err error, kind, name string) {
	switch {
	case errors.Is(err, errCloudNotOffered):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errOwnerOnly):
		writeAPIError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, cloud.ErrNoCategory):
		writeAPIError(w, http.StatusBadRequest, "category_needed")
	case errors.Is(err, errCloudValue):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrInvalidCamera), errors.Is(err, ErrCameraNotFound):
		writeManagerError(w, err)
	case errors.Is(err, cloud.ErrForbidden):
		writeAPIError(w, http.StatusForbidden, "netvue_refused")
	case errors.Is(err, cloud.ErrLoginRefused):
		writeAPIError(w, http.StatusUnprocessableEntity, "netvue_login_refused")
	default:
		slog.Warn("Netvue "+kind+" failed", kind, name, "error", err)
		writeAPIError(w, http.StatusBadGateway, "netvue_unreachable")
	}
}
