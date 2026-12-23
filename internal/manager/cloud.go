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

// The states of a Netvue account in the status.
const (
	cloudConnected            = "connected"
	cloudAuthenticationFailed = "authentication_failed"
	cloudUnreachable          = "unreachable"
)

// AccountStatus is one Netvue account of the bridge; never its password.
type AccountStatus struct {
	Email string `json:"email"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// CameraCloud is what the Netvue cloud last gave about a camera.
type CameraCloud struct {
	// Account is the e-mail of the account the camera goes through.
	Account string `json:"account"`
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

// cloudAccount is one Netvue account: what cloud.json keeps, its client and
// its state.
type cloudAccount struct {
	saved  cloud.Account
	client *cloud.Client
	status AccountStatus
}

// setState sets the account's state; called with cloudState.mu held, or before
// the account is listed.
func (account *cloudAccount) setState(state string, err error) {
	account.status = AccountStatus{Email: account.saved.Email, State: state}
	if err != nil {
		account.status.Error = err.Error()
	}
}

// cloudState is the accounts and the last read, by upper-case serial.
type cloudState struct {
	mu sync.Mutex
	// accounts, in the order added; a camera in several goes through the one
	// with the most access (chooseAccounts).
	accounts []*cloudAccount
	cameras  map[string]*CameraCloud
	// devices are the cameras the accounts listed at the last read, the
	// bridge's or not, by upper-case serial.
	devices map[string]listedDevice
	// changeMu runs one account change at a time: cloud.json follows the list.
	changeMu sync.Mutex
	// wake asks the read loop for a read now.
	wake chan struct{}
	// writeMu runs one write or command at a time, each on a fresh read.
	writeMu sync.Mutex
	// follow ends, by serial, the quick reads that follow a firmware install.
	follow map[string]time.Time
}

// listedDevice is a camera an account lists; owned when one of the accounts
// that list it owns it.
type listedDevice struct {
	cloud.Device
	owned bool
}

// cloudFollowFor is how long the bridge follows a firmware install.
const cloudFollowFor = 15 * time.Minute

// Setting write errors; the cloud's own failures stay as they are.
var (
	errCloudNotOffered = errors.New("setting not offered")
	// errCameraNotServed: no account of the bridge lists the camera.
	errCameraNotServed = errors.New("camera_not_served")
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

func (manager *Manager) newCloudAccount(saved cloud.Account) *cloudAccount {
	account := &cloudAccount{saved: saved, client: cloud.NewClient(saved, manager.cloudEndpoints, manager.cloudHTTP)}
	account.setState(cloudConnected, nil)
	return account
}

// dropServedBy forgets the cameras read through the account of that e-mail;
// called with mu held.
func (state *cloudState) dropServedBy(email string) {
	for serial, camera := range state.cameras {
		if strings.EqualFold(camera.Account, email) {
			delete(state.cameras, serial)
		}
	}
}

// listed tells whether the account is still the bridge's, not replaced;
// called with mu held.
func (state *cloudState) listed(account *cloudAccount) bool {
	return slices.Contains(state.accounts, account)
}

// wakeCloud asks the read loop for a read now.
func (manager *Manager) wakeCloud() {
	select {
	case manager.cloud.wake <- struct{}{}:
	default:
	}
}

// loadCloud takes the saved accounts: a list, or the single account a bridge
// of 1.10 or before saved. The streams do not depend on the cloud: an
// unreadable file leaves no account.
func (manager *Manager) loadCloud() {
	if manager.camerasFile == "" {
		return
	}
	data, err := os.ReadFile(manager.cloudFile())
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var saved []cloud.Account
	if err == nil {
		if err = json.Unmarshal(data, &saved); err != nil {
			var single cloud.Account
			if json.Unmarshal(data, &single) == nil {
				saved, err = []cloud.Account{single}, nil
			}
		}
	}
	for _, account := range saved {
		if err == nil && (account.Email == "" || account.PasswordMD5 == "" || account.UDID == "") {
			err = errors.New("incomplete account")
		}
	}
	if err != nil {
		slog.Error("Unable to read the Netvue accounts; set them again", "error", err)
		return
	}
	accounts := make([]*cloudAccount, len(saved))
	for index, account := range saved {
		accounts[index] = manager.newCloudAccount(account)
	}
	// The loop's first read follows: no wake, which would read twice.
	manager.cloud.mu.Lock()
	manager.cloud.accounts = accounts
	manager.cloud.mu.Unlock()
}

// saveAccounts writes the list to cloud.json.
func (manager *Manager) saveAccounts(accounts []*cloudAccount) error {
	saved := make([]cloud.Account, len(accounts))
	for index, account := range accounts {
		saved[index] = account.saved
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return writeFileSynced(manager.cloudFile(), data)
}

// startCloud reads the cloud every checkInterval, and at once when the
// account changes.
func (manager *Manager) startCloud() {
	manager.loadCloud()
	// Between two reads, a camera whose path has just failed changes path at
	// the reconnections' pace.
	manager.wg.Add(1)
	go func() {
		defer manager.wg.Done()
		ticker := time.NewTicker(manager.settings.retryMaxDelay)
		defer ticker.Stop()
		for {
			select {
			case <-manager.ctx.Done():
				return
			case <-ticker.C:
				manager.followAccounts(manager.ctx, true)
			}
		}
	}()
	manager.wg.Add(1)
	go func() {
		defer manager.wg.Done()
		failures := 0
		for {
			var next <-chan time.Time
			if err := manager.readCloud(manager.ctx); err != nil && manager.ctx.Err() == nil {
				failures++
				delay := cloudRetryDelay(failures)
				next = time.After(delay)
				slog.Warn("Netvue cloud read failed", "retry_in", delay, "error", err)
			} else {
				failures = 0
				next = time.After(manager.cloudDelay())
			}
			// Whatever the read gave: without the cloud, the network's cameras
			// are still added, and a relay camera still comes back to the LAN.
			if manager.ctx.Err() == nil {
				manager.followAccounts(manager.ctx, false)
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
	delay := manager.settings.checkInterval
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

// cloudRetryDelay is 1 min after a failure, doubling up to 1 h.
func cloudRetryDelay(failures int) time.Duration {
	return min(time.Minute<<min(failures-1, 6), time.Hour)
}

// readCloud reads the cameras that the bridge streams, each through the
// account with the most access to it (chooseAccounts). An account's outage
// keeps the cameras it served; a refused login drops them, which another
// account may serve, and that account is not read again: only setting it
// again or a restart tries its password, as Netvue's lockout policy is
// unknown. An account removed or replaced meanwhile drops its part of this
// read. The error is the outages', for the backoff.
func (manager *Manager) readCloud(ctx context.Context) error {
	defer manager.syncAsleep() // once writeMu is released
	// Not during a write: this read would bring back the values from before
	// it, and the account is checked after the write that may refuse it.
	manager.cloud.writeMu.Lock()
	defer manager.cloud.writeMu.Unlock()
	manager.cloud.mu.Lock()
	var accounts []*cloudAccount
	for _, account := range manager.cloud.accounts {
		if account.status.State != cloudAuthenticationFailed {
			accounts = append(accounts, account)
		}
	}
	if len(accounts) == 0 {
		// No account lists a camera any more.
		manager.cloud.devices = nil
	}
	manager.cloud.mu.Unlock()
	if len(accounts) == 0 {
		return nil
	}
	lists, usernames, errs := make([][]cloud.Device, len(accounts)), make([]string, len(accounts)),
		make([]error, len(accounts))
	for index, account := range accounts {
		lists[index], errs[index] = account.client.Devices(ctx)
		usernames[index] = account.client.Username()
	}
	read, servedBy, now := map[string]*CameraCloud{}, map[string]*cloudAccount{}, time.Now()
	for serial, choice := range chooseAccounts(lists, usernames, manager.cameraSerials()) {
		account := accounts[choice.account]
		if errs[choice.account] != nil {
			continue // failed on another of its cameras
		}
		state, err := readCameraState(ctx, account.client, choice.device, choice.owner)
		if err != nil {
			errs[choice.account] = err
			continue
		}
		read[serial] = cameraCloud(account.saved.Email, choice.device, choice.owner, state, now)
		servedBy[serial] = account
	}
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	unreachable, listed, outages := map[string]bool{}, map[string]bool{}, []error(nil)
	for index, account := range accounts {
		if !manager.cloud.listed(account) {
			continue
		}
		switch err := errs[index]; {
		case err == nil:
			account.setState(cloudConnected, nil)
		case errors.Is(err, cloud.ErrLoginRefused):
			account.refuse(err)
		default:
			account.setState(cloudUnreachable, err)
			unreachable[strings.ToLower(account.saved.Email)] = true
			outages = append(outages, err)
		}
	}
	for _, account := range manager.cloud.accounts {
		if account.status.State != cloudAuthenticationFailed {
			listed[strings.ToLower(account.saved.Email)] = true
		}
	}
	for serial, account := range servedBy {
		if !manager.cloud.listed(account) {
			delete(read, serial)
		}
	}
	manager.cloud.cameras = mergeRead(manager.cloud.cameras, read, unreachable, listed)
	manager.cloud.devices = map[string]listedDevice{}
	for index, account := range accounts {
		if errs[index] != nil && lists[index] == nil || !manager.cloud.listed(account) {
			continue
		}
		for _, device := range lists[index] {
			serial := strings.ToUpper(device.Serial)
			owned := manager.cloud.devices[serial].owned || device.OwnedBy(usernames[index])
			manager.cloud.devices[serial] = listedDevice{device, owned}
		}
	}
	// An account's outage is its own, said by its state: the other accounts'
	// cameras keep their pace. Only a read that reached no account backs off.
	if len(outages) < len(accounts) {
		return nil
	}
	return errors.Join(outages...)
}

// chosen is the account that serves a camera, and the camera as it lists it.
type chosen struct {
	account int
	device  cloud.Device
	owner   bool
}

// chooseAccounts picks, by upper-case serial in serials, the account that serves
// each camera: an owner before a share, then the first added. lists[i] is nil
// when account i was not read.
func chooseAccounts(lists [][]cloud.Device, usernames []string, serials map[string]bool) map[string]chosen {
	result := map[string]chosen{}
	for index, devices := range lists {
		for _, device := range devices {
			serial := strings.ToUpper(device.Serial)
			if !serials[serial] {
				continue
			}
			owner := device.OwnedBy(usernames[index])
			if previous, found := result[serial]; found && (previous.owner || !owner) {
				continue
			}
			result[serial] = chosen{account: index, device: device, owner: owner}
		}
	}
	return result
}

// mergeRead is the camera map after a read: read's cameras, plus the previous
// ones of each still-listed account the read could not reach that no other
// account now serves. Cameras of removed or refused accounts are dropped. The
// e-mails of unreachable and listed are lower-case.
func mergeRead(previous, read map[string]*CameraCloud, unreachable, listed map[string]bool) map[string]*CameraCloud {
	merged := map[string]*CameraCloud{}
	for serial, camera := range read {
		if listed[strings.ToLower(camera.Account)] {
			merged[serial] = camera
		}
	}
	for serial, camera := range previous {
		account := strings.ToLower(camera.Account)
		if _, served := merged[serial]; !served && unreachable[account] && listed[account] {
			merged[serial] = camera
		}
	}
	return merged
}

// noteLoginRefused refuses the account when err is its refused login, unless
// it was removed or replaced meanwhile; another account may then serve its
// cameras.
func (manager *Manager) noteLoginRefused(account *cloudAccount, err error) {
	if account == nil || !errors.Is(err, cloud.ErrLoginRefused) {
		return
	}
	manager.cloud.mu.Lock()
	refused := manager.cloud.listed(account) && account.status.State != cloudAuthenticationFailed
	if refused {
		account.refuse(err)
		manager.cloud.dropServedBy(account.saved.Email)
	}
	manager.cloud.mu.Unlock()
	if refused {
		manager.wakeCloud()
	}
}

// refuse marks the account refused; only setting it again or a restart tries
// its password again. Called with cloudState.mu held.
func (account *cloudAccount) refuse(err error) {
	if account.status.State != cloudAuthenticationFailed {
		slog.Warn("Netvue login refused; set the Netvue account again", "error", err)
	}
	account.setState(cloudAuthenticationFailed, err)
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
func cameraCloud(account string, device cloud.Device, owner bool, state cloud.State, now time.Time) *CameraCloud {
	camera := &CameraCloud{Account: account, Access: "shared", ReadAt: now, Settings: map[string]CloudSetting{},
		Commands: []string{},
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

// accountStatuses are the accounts' states, in the order added.
func (manager *Manager) accountStatuses() []AccountStatus {
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	statuses := make([]AccountStatus, 0, len(manager.cloud.accounts))
	for _, account := range manager.cloud.accounts {
		statuses = append(statuses, account.status)
	}
	return statuses
}

// handlePutCloudAccount adds the account once the cloud accepts it, or
// replaces the one of the same e-mail, case ignored. Its errors are never
// 401, which Home Assistant reads as a refused bridge token.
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
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	manager.addAccount(ctx, w, cloud.NewAccount(email, request.Password))
}

// addAccount logs in with saved, then adds the account or replaces the one
// of the same e-mail, case ignored, and answers its status.
func (manager *Manager) addAccount(ctx context.Context, w http.ResponseWriter, saved cloud.Account) {
	email := saved.Email
	added := manager.newCloudAccount(saved)
	// Outside changeMu: a slow login holds back no other change.
	switch err := added.client.Login(ctx); {
	case errors.Is(err, cloud.ErrLoginRefused):
		writeAPIError(w, http.StatusUnprocessableEntity, "netvue_login_refused")
		return
	case err != nil:
		slog.Warn("Netvue login failed", "error", err)
		writeAPIError(w, http.StatusBadGateway, "netvue_unreachable")
		return
	}
	status := added.status
	manager.cloud.changeMu.Lock()
	defer manager.cloud.changeMu.Unlock()
	manager.cloud.mu.Lock()
	accounts := slices.Clone(manager.cloud.accounts)
	manager.cloud.mu.Unlock()
	replaced := slices.IndexFunc(accounts, func(account *cloudAccount) bool {
		return strings.EqualFold(account.saved.Email, email)
	})
	if replaced >= 0 {
		accounts[replaced] = added
	} else {
		accounts = append(accounts, added)
	}
	if err := manager.saveAccounts(accounts); err != nil {
		slog.Error("Unable to save the Netvue accounts", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "unable to save the account")
		return
	}
	manager.cloud.mu.Lock()
	manager.cloud.accounts = accounts
	// What the account read before is read again with the new one.
	manager.cloud.dropServedBy(email)
	manager.cloud.mu.Unlock()
	manager.wakeCloud()
	writeJSON(w, http.StatusOK, status)
}

// handleDeleteCloudAccount removes the account of that e-mail, case ignored;
// another account may then serve its cameras.
func (manager *Manager) handleDeleteCloudAccount(w http.ResponseWriter, r *http.Request) {
	email := r.PathValue("email")
	manager.cloud.changeMu.Lock()
	defer manager.cloud.changeMu.Unlock()
	manager.cloud.mu.Lock()
	accounts := slices.Clone(manager.cloud.accounts)
	manager.cloud.mu.Unlock()
	index := slices.IndexFunc(accounts, func(account *cloudAccount) bool {
		return strings.EqualFold(account.saved.Email, email)
	})
	if index < 0 {
		writeAPIError(w, http.StatusNotFound, "unknown_account")
		return
	}
	accounts = slices.Delete(accounts, index, index+1)
	if err := manager.saveAccounts(accounts); err != nil {
		slog.Error("Unable to remove the Netvue account", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "unable to remove the account")
		return
	}
	manager.cloud.mu.Lock()
	manager.cloud.accounts = accounts
	manager.cloud.dropServedBy(email)
	manager.cloud.mu.Unlock()
	manager.syncAsleep()
	manager.wakeCloud()
	w.WriteHeader(http.StatusNoContent)
}

// syncAsleep ends as asleep the session of each camera the last read shows
// asleep, and restarts each asleep camera it no longer shows so: a sleeping
// camera neither streams nor answers, and its session would only fail.
// A camera is taken for asleep only through an account that reads; a camera
// the user stopped stays stopped.
func (manager *Manager) syncAsleep() {
	asleep, connected := map[string]bool{}, map[string]bool{}
	manager.cloud.mu.Lock()
	for _, account := range manager.cloud.accounts {
		if account.status.State == cloudConnected {
			connected[strings.ToLower(account.saved.Email)] = true
		}
	}
	for serial, camera := range manager.cloud.cameras {
		if connected[strings.ToLower(camera.Account)] {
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
	case sleeping && (session.lifecycle == stateSupervising || session.lifecycle == stateFailed && manager.startable(session) == nil):
		session.lifecycle = stateStopping
		session.cancel()
		done := session.done
		manager.mu.Unlock()
		<-done
		manager.mu.Lock()
		if manager.cameras[session.Host] == session {
			session.lifecycle, session.failure = stateAsleep, ""
			session.health = &cameraHealth{}
			manager.searchWhileAsleep(session)
		}
	case !sleeping && session.lifecycle == stateAsleep:
		session.lifecycle = stateSupervising
		manager.startLocked(session)
	}
}

// checkAsleep reads the cloud at asleepReads from now, while the camera that
// has just lost its video stays without, if an account reads it: a sleep
// schedule or the Netvue app puts it to sleep without the bridge knowing
// (#141). Called with mu held, at the first failure of an outage only: a
// camera really offline then costs a few reads, not one per retry, and one
// that drops often at most one check per checkInterval, the regular reads'
// pace. Until the check ends, a failed retry shows reconnecting
// (observeSession).
func (manager *Manager) checkAsleep(session *cameraSession, done chan struct{}) {
	if session.Metadata == nil || session.Metadata.SerialNumber == "" ||
		time.Since(session.lastSleepCheck) < manager.settings.checkInterval {
		return
	}
	session.lastSleepCheck = time.Now()
	serial := strings.ToUpper(session.Metadata.SerialNumber)
	health := session.health
	check := &sleepCheck{reconnections: health.reconnections}
	health.sleepCheck = check
	lost := time.Now()
	manager.wg.Add(1)
	go func() {
		defer manager.wg.Done()
		defer manager.endSleepCheck(session, health, check)
		for _, at := range manager.asleepReads {
			select {
			case <-manager.ctx.Done():
				return
			case <-time.After(time.Until(lost.Add(at))):
			}
			manager.mu.RLock()
			down := manager.cameras[session.Host] == session && session.done == done &&
				session.lifecycle == stateSupervising && health.sleepCheck == check
			manager.mu.RUnlock()
			if !down || !manager.readsCamera(serial) {
				return
			}
			// Read here, not by the cloud loop, to end the check once its
			// last read is applied. A failed read tells nothing; the next may.
			_ = manager.readCloud(manager.ctx)
		}
	}()
}

// endSleepCheck ends check, which found no sleep unless the camera is asleep
// or back: after a failed retry, the camera is unavailable.
func (manager *Manager) endSleepCheck(session *cameraSession, health *cameraHealth, check *sleepCheck) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if health.sleepCheck != check {
		return
	}
	health.sleepCheck = nil
	if session.health == health && health.reconnections > check.reconnections {
		health.state = stateUnavailable
	}
}

// searchWhileAsleep asks the camera alone every asleepSearch while it sleeps:
// an asleep camera, put to sleep by MQTT or by its schedule, answered no
// session's discovery (Real, 2026-12-22, #141), so an answer is its wake,
// which the cloud would show only at its next read. Called with mu held.
func (manager *Manager) searchWhileAsleep(session *cameraSession) {
	if _, relay := relaySerial(session.Host); relay || session.Metadata == nil || manager.closed {
		return
	}
	host, health, serial, log := session.Host, session.health, session.Metadata.SerialNumber, session.log()
	manager.wg.Add(1)
	go func() {
		defer manager.wg.Done()
		for {
			select {
			case <-manager.ctx.Done():
				return
			case <-time.After(manager.asleepSearch):
			}
			manager.mu.RLock()
			asleep := manager.cameras[host] == session && session.health == health && session.lifecycle == stateAsleep
			manager.mu.RUnlock()
			if !asleep {
				return
			}
			result, err := manager.discoverCamera(manager.ctx, manager.source, host)
			if err == nil && result.Metadata != nil && strings.EqualFold(result.Metadata.SerialNumber, serial) {
				log.Info("The asleep camera answered a search; waking it")
				manager.answeredAwake([]string{serial})
				return
			}
		}
	}()
}

// readsCamera tells whether a connected account has the camera of this
// upper-case serial.
func (manager *Manager) readsCamera(serial string) bool {
	manager.cloud.mu.Lock()
	defer manager.cloud.mu.Unlock()
	camera := manager.cloud.cameras[serial]
	if camera == nil {
		return false
	}
	for _, account := range manager.cloud.accounts {
		if account.status.State == cloudConnected && strings.EqualFold(account.saved.Email, camera.Account) {
			return true
		}
	}
	return false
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
	waking := key == "sleep" && value == false && manager.cameras[host] != nil && manager.cameras[host].lifecycle == stateAsleep
	manager.mu.RUnlock()
	err = manager.cloudOperation(ctx, host, func(account *cloudAccount, device cloud.Device, owner bool,
		state cloud.State) error {
		client := account.client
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
		if manager.cloud.listed(account) && manager.cloud.cameras != nil {
			manager.cloud.cameras[strings.ToUpper(device.Serial)] = cameraCloud(account.saved.Email, device, owner,
				state, time.Now())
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
		starting := session != nil && session.lifecycle == stateSupervising && session.health.lastFrame.IsZero()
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

// cloudOperation runs operate on a fresh read of the camera at host, through
// the account that serves it, after the writes and commands before it and
// never during a cloud read, then follows the sleep that the cloud shows. The
// account is checked once the operations before are done: one of them may
// have found it refused.
func (manager *Manager) cloudOperation(ctx context.Context, host string,
	operate func(account *cloudAccount, device cloud.Device, owner bool, state cloud.State) error) error {
	return manager.cloudCamera(ctx, host, func(account *cloudAccount, device cloud.Device, owner bool) error {
		state, err := readCameraState(ctx, account.client, device, owner)
		if err != nil {
			return err
		}
		return operate(account, device, owner, state)
	})
}

// cloudCamera runs operate, under writeMu, with the account that serves the
// camera at host and the camera as it lists it.
func (manager *Manager) cloudCamera(ctx context.Context, host string,
	operate func(account *cloudAccount, device cloud.Device, owner bool) error) (err error) {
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
	if serial == "" {
		return errCameraNotServed
	}
	account, device, owner, err := manager.cloudAccountFor(ctx, serial)
	defer func() { manager.noteLoginRefused(account, err) }()
	if err != nil {
		return err
	}
	return operate(account, device, owner)
}

// cloudAccountFor is the account that serves the camera of that serial now,
// by the read's rule (chooseAccounts), and the camera as it lists it: an
// operation need not wait for a read after an account is added. A camera the
// last read found through its owner goes through that account alone, as none
// ranks above it: another account's outage does not hold it back. Otherwise
// every account is asked; one that fails is left out, and its error is
// returned when no other lists the camera.
func (manager *Manager) cloudAccountFor(ctx context.Context, serial string) (*cloudAccount, cloud.Device, bool, error) {
	serial = strings.ToUpper(serial)
	manager.cloud.mu.Lock()
	var accounts []*cloudAccount
	var owner *cloudAccount
	last := manager.cloud.cameras[serial]
	for _, account := range manager.cloud.accounts {
		if account.status.State == cloudAuthenticationFailed {
			continue
		}
		accounts = append(accounts, account)
		if last != nil && last.Access == "owner" && strings.EqualFold(last.Account, account.saved.Email) {
			owner = account
		}
	}
	manager.cloud.mu.Unlock()
	if owner != nil {
		device, err := readDevice(ctx, owner.client, serial)
		if err != nil && !errors.Is(err, errCloudNotOffered) {
			return owner, cloud.Device{}, false, err
		}
		if err == nil && device.OwnedBy(owner.client.Username()) {
			return owner, device, true, nil
		}
	}
	lists, usernames := make([][]cloud.Device, len(accounts)), make([]string, len(accounts))
	var failure error
	for index, account := range accounts {
		var err error
		if lists[index], err = account.client.Devices(ctx); err != nil {
			manager.noteLoginRefused(account, err)
			if failure == nil {
				failure = err
			}
		}
		usernames[index] = account.client.Username()
	}
	choice, found := chooseAccounts(lists, usernames, map[string]bool{serial: true})[serial]
	switch {
	case found:
		return accounts[choice.account], choice.device, choice.owner, nil
	case failure != nil:
		return nil, cloud.Device{}, false, failure
	}
	return nil, cloud.Device{}, false, errCameraNotServed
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
	err := manager.cloudOperation(ctx, host, func(account *cloudAccount, device cloud.Device, owner bool,
		state cloud.State) error {
		client := account.client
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
	case errors.Is(err, errCloudNotOffered), errors.Is(err, errCameraNotServed):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errOwnerOnly):
		writeAPIError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, cloud.ErrNoCategory):
		writeAPIError(w, http.StatusBadRequest, "category_needed")
	case errors.Is(err, errCloudValue):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrInvalidCamera), errors.Is(err, ErrCameraNotFound):
		writeManagerError(w, err)
	case errors.Is(err, errNotShared):
		writeAPIError(w, http.StatusConflict, err.Error())
	case errors.Is(err, cloud.ErrNoSuchUser):
		writeAPIError(w, http.StatusUnprocessableEntity, "netvue_no_such_user")
	case errors.Is(err, cloud.ErrOwnAccount):
		writeAPIError(w, http.StatusUnprocessableEntity, "own_account")
	case errors.Is(err, cloud.ErrAlreadyShared):
		writeAPIError(w, http.StatusConflict, "already_shared")
	case errors.Is(err, cloud.ErrUnknownShare):
		writeAPIError(w, http.StatusNotFound, "unknown_share")
	case errors.Is(err, cloud.ErrForbidden):
		writeAPIError(w, http.StatusForbidden, "netvue_refused")
	case errors.Is(err, cloud.ErrLoginRefused):
		writeAPIError(w, http.StatusUnprocessableEntity, "netvue_login_refused")
	default:
		slog.Warn("Netvue "+kind+" failed", kind, name, "error", err)
		writeAPIError(w, http.StatusBadGateway, "netvue_unreachable")
	}
}
