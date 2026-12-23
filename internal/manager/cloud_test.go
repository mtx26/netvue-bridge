package manager

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// ourCameras is the ability of our three cameras (Real).
var ourCameras = cloud.Ability{CN: 546849463, CN2: 99548441, VI: 32}

const (
	ownerEmail    = "owner@example.com"
	ownerPassword = "owner-secret"
	guestEmail    = "guest@example.com"
	guestPassword = "guest-secret"
)

// newCloudManager is a test manager with a data directory, on fake.
func newCloudManager(t *testing.T, fake *cloudtest.Cloud) *Manager {
	t.Helper()
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	manager.cloudEndpoints, manager.cloudHTTP = fake.Endpoints(), fake.HTTPClient()
	manager.signUpSettle = 0
	return manager
}

func newFakeCloud(t *testing.T) *cloudtest.Cloud {
	fake := cloudtest.New(t)
	fake.AddUser(ownerEmail, ownerPassword, "owner_a")
	fake.AddUser(guestEmail, guestPassword, "guest_b")
	return fake
}

// addSerialCamera adds a camera whose discovery gave serial.
func addSerialCamera(t *testing.T, manager *Manager, host, stream, serial string) {
	t.Helper()
	if _, _, err := manager.AddCamera(host, stream, qualityHD); err != nil {
		t.Fatal(err)
	}
	manager.updateDiscoveryMetadata(netvue.DiscoveryResult{Host: host, ConnectionPort: 36868,
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: serial}})
}

func putAccount(t *testing.T, manager *Manager, email, password string, want int) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	result := request(t, manager.Handler(), http.MethodPut, "/api/v1/cloud/accounts", string(body), want)
	var reply map[string]any
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	return reply
}

func deleteAccount(t *testing.T, manager *Manager, email string, want int) map[string]any {
	t.Helper()
	result := request(t, manager.Handler(), http.MethodDelete, "/api/v1/cloud/accounts/"+url.PathEscape(email), "", want)
	var reply map[string]any
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	return reply
}

type statusWithCloud struct {
	Accounts []AccountStatus `json:"accounts"`
	Cameras  []Camera        `json:"cameras"`
}

// accountState is the state of the account of that e-mail, empty without it.
func accountState(status statusWithCloud, email string) string {
	for _, account := range status.Accounts {
		if strings.EqualFold(account.Email, email) {
			return account.State
		}
	}
	return ""
}

// savedAccounts are the accounts of cloud.json.
func savedAccounts(t *testing.T, manager *Manager) []cloud.Account {
	t.Helper()
	data, err := os.ReadFile(manager.cloudFile())
	if err != nil {
		t.Fatal(err)
	}
	var accounts []cloud.Account
	if err := json.Unmarshal(data, &accounts); err != nil {
		t.Fatalf("cloud.json %s: %v", data, err)
	}
	return accounts
}

func cloudStatus(t *testing.T, manager *Manager) (statusWithCloud, string) {
	t.Helper()
	result := request(t, manager.Handler(), http.MethodGet, "/api/v1/status", "", http.StatusOK)
	var status statusWithCloud
	if err := json.Unmarshal(result.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	return status, result.Body.String()
}

func TestCloudNoAccountByDefault(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, body := cloudStatus(t, manager)
	if !strings.Contains(body, `"accounts":[]`) || status.Cameras[0].Cloud != nil {
		t.Errorf("status %s", body)
	}
}

func TestCloudAccountsAddedInOrder(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if reply := putAccount(t, manager, guestEmail, guestPassword, http.StatusOK); reply["email"] != guestEmail ||
		reply["state"] != cloudConnected {
		t.Errorf("reply %v", reply)
	}
	status, _ := cloudStatus(t, manager)
	if len(status.Accounts) != 2 || status.Accounts[0].Email != ownerEmail || status.Accounts[1].Email != guestEmail ||
		accountState(status, ownerEmail) != cloudConnected || accountState(status, guestEmail) != cloudConnected {
		t.Errorf("accounts %+v", status.Accounts)
	}
	if saved := savedAccounts(t, manager); len(saved) != 2 || saved[0].Email != ownerEmail || saved[1].Email != guestEmail {
		t.Errorf("saved %+v", saved)
	}
	if info, err := os.Stat(manager.cloudFile()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("cloud.json %v, %v", info, err)
	}
}

// The same e-mail, case ignored, replaces the account: a new password for it.
func TestCloudAccountReplacedBySameEmail(t *testing.T) {
	fake := newFakeCloud(t)
	upper := strings.ToUpper(ownerEmail)
	fake.AddUser(upper, ownerPassword, "owner_a")
	manager := newCloudManager(t, fake)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	putAccount(t, manager, upper, ownerPassword, http.StatusOK)
	status, _ := cloudStatus(t, manager)
	if len(status.Accounts) != 1 || status.Accounts[0].Email != upper {
		t.Errorf("accounts %+v", status.Accounts)
	}
	if saved := savedAccounts(t, manager); len(saved) != 1 || saved[0].Email != upper {
		t.Errorf("saved %+v", saved)
	}
}

// An e-mail is one account whatever its case, and its "+" and "@" may come
// escaped in the path.
func TestCloudAccountEmailCaseAndEscaping(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddUser("Owner+Cam@Example.com", ownerPassword, "owner_a")
	fake.AddUser("owner+cam@example.com", ownerPassword, "owner_a")
	manager := newCloudManager(t, fake)
	putAccount(t, manager, "Owner+Cam@Example.com", ownerPassword, http.StatusOK)
	putAccount(t, manager, "owner+cam@example.com", ownerPassword, http.StatusOK)
	if status, _ := cloudStatus(t, manager); len(status.Accounts) != 1 {
		t.Fatalf("accounts %+v", status.Accounts)
	}
	request(t, manager.Handler(), http.MethodDelete, "/api/v1/cloud/accounts/OWNER%2Bcam%40example.com", "",
		http.StatusNoContent)
	if status, _ := cloudStatus(t, manager); len(status.Accounts) != 0 {
		t.Errorf("accounts %+v", status.Accounts)
	}
}

func TestCloudAccountWithoutEmailRefused(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	if reply := putAccount(t, manager, " ", ownerPassword, http.StatusBadRequest); reply["error"] == nil {
		t.Errorf("reply %v", reply)
	}
}

// A new password the cloud refuses leaves the account as it was.
func TestCloudAccountFailedReplacementKeepsOld(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	before := savedAccounts(t, manager)
	putAccount(t, manager, ownerEmail, "wrong", http.StatusUnprocessableEntity)
	if saved := savedAccounts(t, manager); !reflect.DeepEqual(saved, before) {
		t.Errorf("saved %+v, want %+v", saved, before)
	}
	if status, _ := cloudStatus(t, manager); accountState(status, ownerEmail) != cloudConnected {
		t.Errorf("accounts %+v", status.Accounts)
	}
}

func TestCloudAccountRemovedByEmail(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	deleteAccount(t, manager, guestEmail, http.StatusNoContent)
	status, _ := cloudStatus(t, manager)
	if len(status.Accounts) != 1 || status.Accounts[0].Email != ownerEmail {
		t.Errorf("accounts %+v", status.Accounts)
	}
	if saved := savedAccounts(t, manager); len(saved) != 1 || saved[0].Email != ownerEmail {
		t.Errorf("saved %+v", saved)
	}
	if reply := deleteAccount(t, manager, "nobody@example.com", http.StatusNotFound); reply["error"] != "unknown_account" {
		t.Errorf("reply %v", reply)
	}
}

// A bridge of 1.10 or before saved one account, as an object, and up to
// 1.11.0 a random client id, now ignored: the account is kept.
func TestCloudOldAccountFilesLoad(t *testing.T) {
	sum := md5.Sum([]byte(ownerPassword))
	old := fmt.Sprintf(`{"email":%q,"password_md5":%q,"ucid":"0123456789","udid":"0123456789abcdef0123456789abcdef"}`,
		ownerEmail, hex.EncodeToString(sum[:]))
	for _, data := range []string{old, "[" + old + "]"} {
		manager := newCloudManager(t, newFakeCloud(t))
		if err := os.WriteFile(manager.cloudFile(), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		manager.loadCloud()
		if accounts := manager.accountStatuses(); len(accounts) != 1 || accounts[0] != (AccountStatus{
			Email: ownerEmail, State: cloudConnected}) {
			t.Errorf("%s: accounts %+v", data, accounts)
		}
	}
}

func TestChooseAccountsOwnerBeforeShare(t *testing.T) {
	device := cloud.Device{Serial: "sn1", OwnerName: "owner_a"}
	chosen := chooseAccounts([][]cloud.Device{{device}, {device}}, []string{"guest_b", "owner_a"},
		map[string]bool{"SN1": true})
	if choice, found := chosen["SN1"]; !found || choice.account != 1 || !choice.owner {
		t.Errorf("chosen %+v", chosen)
	}
}

func TestChooseAccountsFirstAddedOnTie(t *testing.T) {
	device := cloud.Device{Serial: "SN1", OwnerName: "owner_a"}
	other := cloud.Device{Serial: "SN2", OwnerName: "owner_a"}
	chosen := chooseAccounts([][]cloud.Device{nil, {device, other}, {device}}, []string{"owner_a", "guest_b", "guest_c"},
		map[string]bool{"SN1": true})
	if choice := chosen["SN1"]; len(chosen) != 1 || choice.account != 1 || choice.owner {
		t.Errorf("chosen %+v", chosen)
	}
}

// A read that ends after its account was removed brings none of its cameras back.
func TestMergeReadDropsRemovedAccount(t *testing.T) {
	previous := map[string]*CameraCloud{"SN1": {Account: "a@example.com"}}
	merged := mergeRead(previous, map[string]*CameraCloud{}, map[string]bool{"a@example.com": true},
		map[string]bool{"b@example.com": true})
	if len(merged) != 0 {
		t.Errorf("merged %+v", merged)
	}
}

func TestMergeReadKeepsUnreachableAccountsCameras(t *testing.T) {
	kept := &CameraCloud{Account: "A@example.com"}
	previous := map[string]*CameraCloud{"SN1": kept}
	unreachable, listed := map[string]bool{"a@example.com": true}, map[string]bool{"a@example.com": true, "b@example.com": true}
	if merged := mergeRead(previous, map[string]*CameraCloud{}, unreachable, listed); merged["SN1"] != kept {
		t.Errorf("merged %+v", merged)
	}
	other := &CameraCloud{Account: "b@example.com"}
	if merged := mergeRead(previous, map[string]*CameraCloud{"SN1": other}, unreachable, listed); merged["SN1"] != other {
		t.Errorf("merged %+v", merged)
	}
}

// A camera in two accounts goes through its owner's, whichever was added first.
func TestCloudCameraServedByOwnerAccount(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	manager := newCloudManager(t, fake)
	manager.cloudReadBack = []time.Duration{10 * time.Millisecond}
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, _ := cloudStatus(t, manager)
	if camera := status.Cameras[0].Cloud; camera == nil || camera.Account != ownerEmail || camera.Access != "owner" {
		t.Fatalf("camera cloud %+v", camera)
	}
	putSetting(t, manager, "flip", true, http.StatusOK)
}

// A refused account leaves its cameras to the others, and its password is not
// tried again.
func TestCloudRefusedAccountFallsBackToOther(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.AddUser(ownerEmail, "changed", "owner_a") // changed in the Netvue app
	fake.ExpireTokens()
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatalf("a refused account delays the reads: %v", err)
	}
	status, _ := cloudStatus(t, manager)
	if accountState(status, ownerEmail) != cloudAuthenticationFailed || accountState(status, guestEmail) != cloudConnected {
		t.Errorf("accounts %+v", status.Accounts)
	}
	if camera := status.Cameras[0].Cloud; camera == nil || camera.Account != guestEmail || camera.Access != "shared" {
		t.Fatalf("camera cloud %+v", camera)
	}
	attempts := fake.LoginAttempts(ownerEmail)
	if err := manager.readCloud(context.Background()); err != nil || fake.LoginAttempts(ownerEmail) != attempts {
		t.Errorf("read: %v, owner logins %d → %d", err, attempts, fake.LoginAttempts(ownerEmail))
	}
}

func TestCloudAccountSavedOnlyAfterLogin(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	file := filepath.Join(filepath.Dir(manager.camerasFile), "cloud.json")
	if reply := putAccount(t, manager, ownerEmail, "wrong", http.StatusUnprocessableEntity); reply["error"] != "netvue_login_refused" {
		t.Errorf("refused login reply %v", reply)
	}
	fake.SetDown(true)
	if reply := putAccount(t, manager, ownerEmail, ownerPassword, http.StatusBadGateway); reply["error"] != "netvue_unreachable" {
		t.Errorf("unreachable reply %v", reply)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("account saved without a login: %v", err)
	}
	if status, _ := cloudStatus(t, manager); len(status.Accounts) != 0 {
		t.Errorf("accounts %+v", status.Accounts)
	}

	withoutData := newTestManager(t, func(context.Context, string, string, string) error { return nil })
	request(t, withoutData.Handler(), http.MethodPut, "/api/v1/cloud/accounts",
		`{"email":"owner@example.com","password":"owner-secret"}`, http.StatusBadRequest)
}

func TestCloudAccountFileMode0600(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	if reply := putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK); reply["state"] != cloudConnected {
		t.Errorf("reply %v", reply)
	}
	file := filepath.Join(filepath.Dir(manager.camerasFile), "cloud.json")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(file)
	var saved []map[string]string
	if err := json.Unmarshal(data, &saved); err != nil || len(saved) != 1 {
		t.Fatalf("cloud.json %s: %v", data, err)
	}
	for _, key := range []string{"email", "password_md5", "udid"} {
		if saved[0][key] == "" {
			t.Errorf("%s missing from %v", key, saved)
		}
	}
	if strings.Contains(string(data), ownerPassword) {
		t.Error("the password itself is saved")
	}
}

func TestCloudMatchesSavedSerialWithoutDiscovery(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	first := newCloudManager(t, fake)
	addSerialCamera(t, first, "192.168.10.20", "front", "SN1")
	putAccount(t, first, ownerEmail, ownerPassword, http.StatusOK)

	// A restart while the camera sleeps: no discovery answers.
	restarted := newCloudManager(t, fake)
	restarted.camerasFile = first.camerasFile
	if err := restarted.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	restarted.loadCloud()
	if err := restarted.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, _ := cloudStatus(t, restarted)
	if accountState(status, ownerEmail) != cloudConnected || status.Cameras[0].Cloud == nil {
		t.Fatalf("status %+v, cameras %+v", status.Accounts, status.Cameras)
	}
	if status.Cameras[0].Cloud.Access != "owner" {
		t.Errorf("access %q", status.Cameras[0].Cloud.Access)
	}
}

func TestCloudOwnerAndSharedAccess(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	for _, test := range []struct {
		email, password, access string
		settings                []string
		commands                int
	}{
		// Not install (no newer version) nor format (no card): the app's rules.
		{ownerEmail, ownerPassword, "owner", []string{"flip", "motion_zones", "alert_pause", "time_zone", "name", "sleep"}, 3},
		{guestEmail, guestPassword, "shared", []string{"sleep"}, 0},
	} {
		manager := newCloudManager(t, fake)
		addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
		putAccount(t, manager, test.email, test.password, http.StatusOK)
		if err := manager.readCloud(context.Background()); err != nil {
			t.Fatal(err)
		}
		status, _ := cloudStatus(t, manager)
		got := status.Cameras[0].Cloud
		if got == nil || got.Access != test.access || len(got.Commands) != test.commands {
			t.Fatalf("%s: cloud %+v", test.access, got)
		}
		for _, key := range test.settings {
			if _, ok := got.Settings[key]; !ok {
				t.Errorf("%s: %s not offered", test.access, key)
			}
		}
		if test.access == "shared" && len(got.Settings) != 1 {
			t.Errorf("shared account offered %v", got.Settings)
		}
		// Whatever a shared account is offered, it may change: sleep only here.
		// The time zone is read-only (TestCloudTimeZoneReadOnly).
		for key, setting := range got.Settings {
			if !setting.Writable && key != "time_zone" {
				t.Errorf("%s: %s not writable", test.access, key)
			}
		}
		if got.Settings["sleep"].Value != false || got.Firmware.Installed == "" || got.WiFiSignal == nil ||
			*got.WiFiSignal != -55 || got.Asleep {
			t.Errorf("%s: values %+v", test.access, got)
		}
		if test.access == "owner" {
			volume := got.Settings["speaker_volume"]
			if volume.Kind != "number" || volume.Min == nil || *volume.Max != 100 {
				t.Errorf("speaker volume %+v", volume)
			}
			if got.Settings["time_zone"].Value != "Europe/Paris" || got.Settings["alert_pause"].Value != "300" {
				t.Errorf("REST values %+v", got.Settings)
			}
		}
	}
}

func TestCloudUnmatchedCamerasIgnored(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.AddCamera("SN9", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	if _, _, err := manager.AddCamera("192.168.10.21", "back", qualityHD); err != nil {
		t.Fatal(err)
	}
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, _ := cloudStatus(t, manager)
	if status.Cameras[0].Cloud == nil || status.Cameras[1].Cloud != nil {
		t.Errorf("cameras %+v", status.Cameras)
	}
	if len(manager.cloud.cameras) != 1 {
		t.Errorf("%d cloud cameras kept, want 1", len(manager.cloud.cameras))
	}
}

func TestCloudFailureKeepsStreams(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, _ := cloudStatus(t, manager)

	fake.SetDown(true)
	if err := manager.readCloud(context.Background()); err == nil {
		t.Fatal("a read of a down cloud succeeded")
	}
	after, _ := cloudStatus(t, manager)
	if accountState(after, ownerEmail) != cloudUnreachable || after.Cameras[0].State != before.Cameras[0].State {
		t.Errorf("accounts %+v, camera %s → %s", after.Accounts, before.Cameras[0].State, after.Cameras[0].State)
	}
	// The last read stays, with its time.
	if after.Cameras[0].Cloud == nil || !after.Cameras[0].Cloud.ReadAt.Equal(before.Cameras[0].Cloud.ReadAt) {
		t.Errorf("cloud data %+v", after.Cameras[0].Cloud)
	}

	fake.SetDown(false)
	fake.RefuseLogins(true)
	manager.loadCloud() // a fresh client, which logs in
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatalf("error %v", err)
	}
	if status, _ := cloudStatus(t, manager); accountState(status, ownerEmail) != cloudAuthenticationFailed {
		t.Errorf("accounts %+v", status.Accounts)
	}
}

func TestCloudBackoffDoubles(t *testing.T) {
	for failures, want := range map[int]time.Duration{1: time.Minute, 2: 2 * time.Minute, 3: 4 * time.Minute,
		6: 32 * time.Minute, 7: time.Hour, 100: time.Hour} {
		if got := cloudRetryDelay(failures); got != want {
			t.Errorf("cloudRetryDelay(%d) = %v, want %v", failures, got, want)
		}
	}
}

func TestCloudAccountReadsAtOnce(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	manager.settings.checkInterval = time.Hour
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	manager.startCloud()
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if status, _ := cloudStatus(t, manager); status.Cameras[0].Cloud != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no read after the account was set")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCloudSecretsNeverInStatusOrLogs(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	fake := newFakeCloud(t)
	fake.AddCamera("SN-HIDDEN-1", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	manager.settings.checkInterval = time.Hour
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN-HIDDEN-1")
	manager.startCloud()
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.SetDown(true)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusBadGateway)
	_ = manager.readCloud(context.Background())
	fake.SetDown(false)
	fake.RefuseLogins(true)
	manager.loadCloud()
	_ = manager.readCloud(context.Background())

	_, status := cloudStatus(t, manager)
	// The read loop logs too: stop it before reading the logs.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.Close(ctx); err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum([]byte(ownerPassword))
	secrets := []string{ownerPassword, hex.EncodeToString(sum[:]), "token-", "local-key-"}
	for _, secret := range secrets {
		if strings.Contains(status, secret) {
			t.Errorf("status holds %q", secret)
		}
	}
	// The status names the account's e-mail in accounts, and the camera's serial
	// on purpose (the page shows them); the logs do neither.
	if n := strings.Count(status, ownerEmail); n != 1 {
		t.Errorf("status names the e-mail %d times, want once (accounts):\n%s", n, status)
	}
	for _, secret := range append(secrets, ownerEmail, "SN-HIDDEN-1") {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("logs hold %q:\n%s", secret, logs.String())
		}
	}
}

func TestCloudAccountRemoved(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	deleteAccount(t, manager, ownerEmail, http.StatusNoContent)
	if saved := savedAccounts(t, manager); len(saved) != 0 {
		t.Errorf("saved %+v", saved)
	}
	status, _ := cloudStatus(t, manager)
	if len(status.Accounts) != 0 || status.Cameras[0].Cloud != nil {
		t.Errorf("accounts %+v, camera cloud %+v", status.Accounts, status.Cameras[0].Cloud)
	}
}

// The status names the account the bridge uses, also once Netvue refuses it,
// so the user knows which one to type again; never its password.
func TestCloudStatusNamesTheAccount(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	if reply := putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK); reply["email"] != ownerEmail {
		t.Errorf("reply %v", reply)
	}
	fake.RefuseLogins(true)
	fake.ExpireTokens()
	_ = manager.readCloud(context.Background())
	status, body := cloudStatus(t, manager)
	if accountState(status, ownerEmail) != cloudAuthenticationFailed || strings.Contains(body, ownerPassword) {
		t.Errorf("status %s", body)
	}
}

func TestSerialSavedWithCamera(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	data, err := os.ReadFile(manager.camerasFile)
	if err != nil || !strings.Contains(string(data), `"serial_number":"SN1"`) {
		t.Errorf("cameras file %s (%v)", data, err)
	}
}

// A password changed in the Netvue app: the last read is not shown as current,
// and the refused password is not tried again until the account is set anew.
func TestCloudRefusedLoginDropsReads(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.RefuseLogins(true)
	fake.ExpireTokens()
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatalf("error %v", err)
	}
	status, _ := cloudStatus(t, manager)
	if accountState(status, ownerEmail) != cloudAuthenticationFailed || status.Cameras[0].Cloud != nil {
		t.Errorf("accounts %+v, camera data %+v", status.Accounts, status.Cameras[0].Cloud)
	}
	// Nor does a wake (a learned serial, an added camera) try it again.
	logins := fake.Logins()
	fake.RefuseLogins(false)
	if err := manager.readCloud(context.Background()); err != nil || fake.Logins() != logins {
		t.Errorf("read after a refusal: %v, logins %d → %d", err, logins, fake.Logins())
	}
	if state := manager.accountStatuses()[0].State; state != cloudAuthenticationFailed {
		t.Errorf("state %q", state)
	}
}

// A bridge restarted with a saved account reads the cloud once, not twice.
func TestCloudSavedAccountAsksNoSecondRead(t *testing.T) {
	fake := newFakeCloud(t)
	first := newCloudManager(t, fake)
	putAccount(t, first, ownerEmail, ownerPassword, http.StatusOK)
	restarted := newCloudManager(t, fake)
	restarted.camerasFile = first.camerasFile
	restarted.loadCloud()
	if accounts := restarted.accountStatuses(); len(accounts) != 1 || accounts[0].State != cloudConnected {
		t.Fatalf("accounts %+v", accounts)
	}
	if len(restarted.cloud.wake) != 0 {
		t.Error("loading the saved account asks for a read besides the loop's first one")
	}
}

// A serial that a search learns before the session's own discovery is saved
// too, and asks for a cloud read.
func TestSerialFromSearchSaved(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	if _, _, err := manager.AddCamera("192.168.10.20", "front", qualityHD); err != nil {
		t.Fatal(err)
	}
	result := netvue.DiscoveryResult{Host: "192.168.10.20", ConnectionPort: 36868,
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN1"}}
	if _, err := manager.cacheDiscoveryResults([]netvue.DiscoveryResult{result}); err != nil {
		t.Fatal(err)
	}
	manager.updateDiscoveryMetadata(result) // the session's own discovery, later
	data, err := os.ReadFile(manager.camerasFile)
	if err != nil || !strings.Contains(string(data), `"serial_number":"SN1"`) {
		t.Errorf("saved %s, %v", data, err)
	}
	if len(manager.cloud.wake) == 0 {
		t.Error("a learned serial does not ask for a cloud read")
	}
}

// The firmware fields are text in the application's model; a number is taken too.
func TestCloudUpgradeStateAsText(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.SetReported("SN1", "upgradeState", "3")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, _ := cloudStatus(t, manager)
	if state := status.Cameras[0].Cloud.Firmware.UpgradeState; state == nil || *state != 3 {
		t.Errorf("upgrade_state %v", state)
	}
}

// blockingTransport answers nothing until the request is given up.
type blockingTransport struct{}

func (blockingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// A slow cloud is reported as such before Home Assistant gives up (30 s).
func TestCloudAccountLoginBounded(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	manager.cloudHTTP = &http.Client{Transport: blockingTransport{}}
	manager.cloudLogin = 50 * time.Millisecond
	reply := putAccount(t, manager, ownerEmail, ownerPassword, http.StatusBadGateway)
	if reply["error"] != "netvue_unreachable" {
		t.Errorf("reply %v", reply)
	}
}

// A camera added after a search, its serial known, is read from the cloud at once.
func TestCloudReadAtOnceForCameraAddedAfterSearch(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	result := netvue.DiscoveryResult{Host: "192.168.10.20", ConnectionPort: 36868,
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN1"}}
	if _, err := manager.cacheDiscoveryResults([]netvue.DiscoveryResult{result}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.AddCamera("192.168.10.20", "front", qualityHD); err != nil {
		t.Fatal(err)
	}
	if len(manager.cloud.wake) == 0 {
		t.Error("the added camera waits for the next periodic read")
	}
}

// ownerManager has the owner's account and one read of SN1 at 192.168.10.20.
func ownerManager(t *testing.T, fake *cloudtest.Cloud) *Manager {
	t.Helper()
	manager := newCloudManager(t, fake)
	manager.cloudReadBack = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond}
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	return manager
}

func putSetting(t *testing.T, manager *Manager, key string, value any, want int) Camera {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"value": value})
	result := request(t, manager.Handler(), http.MethodPut,
		"/api/v1/cameras/192.168.10.20/cloud/settings/"+key, string(body), want)
	var camera Camera
	_ = json.Unmarshal(result.Body.Bytes(), &camera)
	return camera
}

// The app changed other settings meanwhile: the write sends its key alone,
// so it never reverts them.
func TestCloudWriteSendsOnlyItsKey(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	fake.SetReported("SN1", "statusLight", true)
	fake.SetReported("SN1", "speakerVolume", 40.0)
	camera := putSetting(t, manager, "flip", true, http.StatusOK)
	writes, _ := json.Marshal(fake.Writes("SN1"))
	if string(writes) != `[{"flip":true}]` {
		t.Errorf("shadow writes %s", writes)
	}
	if setting := camera.Cloud.Settings["flip"]; setting.Value != true || !setting.Writable {
		t.Errorf("flip after the write: %+v", setting)
	}
}

// The write waits for the camera to apply the value, within its read-backs.
func TestCloudWriteReadsBack(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	fake.ApplyDelay = 15 * time.Millisecond
	camera := putSetting(t, manager, "status_light", true, http.StatusOK)
	if fake.Reported("SN1")["statusLight"] != true {
		t.Error("the write returned before the camera applied it")
	}
	if camera.Cloud.Settings["status_light"].Pending {
		t.Error("an applied value is pending")
	}
	// A camera that does not apply it (asleep): the write ends after the last read-back.
	fake.ApplyDelay = time.Hour
	started := time.Now()
	camera = putSetting(t, manager, "status_light", false, http.StatusOK)
	if elapsed := time.Since(started); elapsed < 40*time.Millisecond || elapsed > 5*time.Second {
		t.Errorf("returned after %v", elapsed)
	}
	if camera.Cloud.Settings["status_light"].Value != false {
		t.Errorf("status_light %v: the desired value is shown", camera.Cloud.Settings["status_light"].Value)
	}
	// The value shown is the desired one: pending says the camera has not applied it.
	if !camera.Cloud.Settings["status_light"].Pending {
		t.Error("a value the camera has not applied is not pending")
	}
}

func TestCloudWriteSharedForbidden(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	var reply map[string]string
	result := request(t, manager.Handler(), http.MethodPut, "/api/v1/cameras/192.168.10.20/cloud/settings/flip",
		`{"value":true}`, http.StatusForbidden)
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	if reply["error"] != "owner_only" {
		t.Errorf("reply %v", reply)
	}
	// The cloud takes sleep from a shared account (Real); the alert keys stay
	// owner-only until a real test shows they work.
	status, _ := cloudStatus(t, manager)
	if setting, ok := status.Cameras[0].Cloud.Settings["sleep"]; !ok || !setting.Writable {
		t.Errorf("sleep for a shared account: %+v", setting)
	}
	if len(fake.Writes("SN1")) != 0 {
		t.Errorf("writes %v", fake.Writes("SN1"))
	}
	request(t, manager.Handler(), http.MethodPut, "/api/v1/cameras/192.168.10.99/cloud/settings/flip",
		`{"value":true}`, http.StatusNotFound)
}

func TestCloudWriteOwnerOnlyRefused(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	// The owner gave the camera away meanwhile and shares it back: the
	// bridge's last read still offers flip, the write is refused.
	fake.AddCamera("SN1", ourCameras, "other_c", "owner_a")
	var reply map[string]string
	result := request(t, manager.Handler(), http.MethodPut, "/api/v1/cameras/192.168.10.20/cloud/settings/flip",
		`{"value":true}`, http.StatusForbidden)
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	if reply["error"] != "owner_only" || len(fake.Writes("SN1")) != 0 {
		t.Errorf("reply %v, writes %v", reply, fake.Writes("SN1"))
	}
}

func TestCloudWriteBadValue(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	for key, value := range map[string]any{"speaker_volume": 150, "flip": "yes", "night_vision": "dark",
		"motion_zones": []int{0, 13}, "nope": true} {
		want := http.StatusBadRequest
		if key == "nope" {
			want = http.StatusNotFound
		}
		putSetting(t, manager, key, value, want)
	}
	if len(fake.Writes("SN1")) != 0 {
		t.Errorf("writes %v", fake.Writes("SN1"))
	}
}

// Filtering needs a category, as in the app: the refusal says so, for the
// web page and Home Assistant to tell what to do.
func TestCloudWriteFilterWithoutCategory(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	var reply map[string]string
	result := request(t, manager.Handler(), http.MethodPut, "/api/v1/cameras/192.168.10.20/cloud/settings/alert_all_motion",
		`{"value":false}`, http.StatusBadRequest)
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	if reply["error"] != "category_needed" || len(fake.AlertWrites("SN1")) != 0 {
		t.Errorf("reply %v, writes %v", reply, fake.AlertWrites("SN1"))
	}
}

func TestCloudWriteZonesAndSchedules(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	camera := putSetting(t, manager, "motion_zones", []int{1, 2, 12}, http.StatusOK)
	if got, _ := json.Marshal(camera.Cloud.Settings["motion_zones"].Value); string(got) != "[1,2,12]" {
		t.Errorf("zones %s", got)
	}
	mask, _ := cloud.EncodeZones([]int{1, 2, 12})
	if writes := fake.Writes("SN1"); len(writes) != 1 || !jsonEqual(writes[0], map[string]any{"motion": map[string]any{"zone2": mask}}) {
		t.Errorf("zone writes %v", writes)
	}
	slots := []cloud.Slot{{Days: []string{"mon", "tue"}, Start: "08:00", End: "18:30"}}
	camera = putSetting(t, manager, "motion_schedule", slots, http.StatusOK)
	var got []cloud.Slot
	if err := json.Unmarshal([]byte(mustJSON(camera.Cloud.Settings["motion_schedule"].Value)), &got); err != nil ||
		!jsonEqual(got, slots) {
		t.Errorf("schedule %v, want %v", got, slots)
	}
}

// H.265 is offered, and written only when asked: never by a read.
func TestCloudCodecH265Allowed(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", cloud.Ability{CN: ourCameras.CN, CN2: ourCameras.CN2 | 67108864 | 134217728, VI: ourCameras.VI}, "owner_a")
	manager := ownerManager(t, fake)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.Writes("SN1")) != 0 {
		t.Fatalf("reads wrote %v", fake.Writes("SN1"))
	}
	camera := putSetting(t, manager, "codec", "h265", http.StatusOK)
	if writes, _ := json.Marshal(fake.Writes("SN1")); string(writes) != `[{"vcodec":1}]` || camera.Cloud.Settings["codec"].Value != "h265" {
		t.Errorf("writes %s, codec %v", writes, camera.Cloud.Settings["codec"].Value)
	}
}

// Each channel: alert settings, time zone and name through REST, sleep through MQTT.
func TestCloudWriteEachChannel(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	putSetting(t, manager, "motion_notifications", false, http.StatusOK)
	if writes, _ := json.Marshal(fake.AlertWrites("SN1")); string(writes) != `[{"push":{"motion":{"enable":false}}}]` {
		t.Errorf("alert writes %s", writes)
	}
	camera := putSetting(t, manager, "name", "Front door", http.StatusOK)
	if camera.Cloud.Settings["name"].Value != "Front door" {
		t.Errorf("name %v", camera.Cloud.Settings["name"].Value)
	}
	camera = putSetting(t, manager, "sleep", true, http.StatusOK)
	commands := fake.Commands("SN1")
	if len(commands) != 1 || !strings.HasSuffix(commands[0].Topic, "/control") || commands[0].Payload["sleep"] != true {
		t.Errorf("commands %+v", commands)
	}
	if camera.Cloud.Settings["sleep"].Value != true {
		t.Errorf("sleep %v", camera.Cloud.Settings["sleep"].Value)
	}
}

func jsonEqual(a, b any) bool { return mustJSON(a) == mustJSON(b) }

func mustJSON(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// gateTransport holds the first request that matches until released, and
// counts them.
type gateTransport struct {
	base    http.RoundTripper
	match   func(*http.Request) bool
	mu      sync.Mutex
	held    bool
	matched int
	hit     chan struct{}
	release chan struct{}
}

func (gate *gateTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	gate.mu.Lock()
	hold := !gate.held && gate.match(r)
	gate.held = gate.held || hold
	if gate.match(r) {
		gate.matched++
	}
	gate.mu.Unlock()
	if hold {
		close(gate.hit)
		<-gate.release
	}
	return gate.base.RoundTrip(r)
}

// A periodic read that began before a write never brings back the value
// from before it.
func TestCloudReadKeepsConcurrentWrite(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	gate := newGate(manager, func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/timezone")
	})
	read := make(chan error)
	go func() { read <- manager.readCloud(context.Background()) }()
	<-gate.hit
	written := make(chan int, 1)
	go func() { written <- putSettingCode(manager, "flip", true) }()
	time.Sleep(200 * time.Millisecond) // the write is done, or waits for the read
	close(gate.release)
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	if code := <-written; code != http.StatusOK {
		t.Fatalf("write %d", code)
	}
	status, _ := cloudStatus(t, manager)
	if got := status.Cameras[0].Cloud.Settings["flip"].Value; got != true {
		t.Errorf("flip %v after the read, the camera has %v", got, fake.Reported("SN1")["flip"])
	}
}

// An account removed while a read is under way stays removed: the read
// brings back neither the account nor what it read through it.
func TestCloudAccountRemovedDuringRead(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	gate := newGate(manager, func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/timezone")
	})
	read := make(chan error)
	go func() { read <- manager.readCloud(context.Background()) }()
	<-gate.hit
	deleteAccount(t, manager, ownerEmail, http.StatusNoContent)
	close(gate.release)
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	status, _ := cloudStatus(t, manager)
	if len(status.Accounts) != 0 || status.Cameras[0].Cloud != nil {
		t.Errorf("after the read: accounts %+v, cloud %+v", status.Accounts, status.Cameras[0].Cloud)
	}
	if saved := savedAccounts(t, manager); len(saved) != 0 {
		t.Errorf("saved %+v", saved)
	}
}

// A password changed in the Netvue app, met during a write, is not tried
// again by the next writes.
func TestCloudWriteLoginRefused(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	gate := newGate(manager, isLogin)
	close(gate.release)
	fake.RefuseLogins(true)
	fake.ExpireTokens()
	result := request(t, manager.Handler(), http.MethodPut, "/api/v1/cameras/192.168.10.20/cloud/settings/flip",
		`{"value":true}`, http.StatusUnprocessableEntity)
	if !strings.Contains(result.Body.String(), "netvue_login_refused") {
		t.Errorf("reply %s", result.Body)
	}
	if status, _ := cloudStatus(t, manager); accountState(status, ownerEmail) != cloudAuthenticationFailed {
		t.Errorf("accounts %+v", status.Accounts)
	}
	putSetting(t, manager, "flip", true, http.StatusNotFound)
	if gate.logins() != 1 {
		t.Errorf("%d logins with the refused password, want 1", gate.logins())
	}
}

// The time zone is shown, not written, until a real camera shows which
// encoding its firmware applies (netvue-cloud.md, Unknowns).
func TestCloudTimeZoneReadOnly(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	status, _ := cloudStatus(t, manager)
	zone := status.Cameras[0].Cloud.Settings["time_zone"]
	if zone.Value == nil || zone.Writable {
		t.Errorf("time zone %+v", zone)
	}
	logins := fake.Logins()
	putSetting(t, manager, "time_zone", "America/New_York", http.StatusNotFound)
	status, _ = cloudStatus(t, manager)
	if got := status.Cameras[0].Cloud.Settings["time_zone"].Value; got != zone.Value || fake.Logins() != logins {
		t.Errorf("time zone %v, was %v", got, zone.Value)
	}
}

// A cloud that does not answer is reported before Home Assistant gives up,
// and frees the writes of the other cameras.
func TestCloudWriteBounded(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	manager.cloudHTTP.Transport = blockingTransport{}
	manager.cloudLogin = 50 * time.Millisecond
	done := make(chan int, 1)
	go func() { done <- putSettingCode(manager, "flip", true) }()
	select {
	case code := <-done:
		if code != http.StatusBadGateway {
			t.Errorf("write %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the write still waits for the cloud")
	}
}

func (gate *gateTransport) logins() int {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.matched
}

func isLogin(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/users/login") }

func newGate(manager *Manager, match func(*http.Request) bool) *gateTransport {
	gate := &gateTransport{base: manager.cloudHTTP.Transport, match: match,
		hit: make(chan struct{}), release: make(chan struct{})}
	manager.cloudHTTP.Transport = gate
	return gate
}

// putSettingCode is putSetting for another goroutine: the test checks the status.
func putSettingCode(manager *Manager, key string, value any) int {
	body, _ := json.Marshal(map[string]any{"value": value})
	result := httptest.NewRecorder()
	manager.Handler().ServeHTTP(result, httptest.NewRequest(http.MethodPut,
		"/api/v1/cameras/192.168.10.20/cloud/settings/"+key, bytes.NewReader(body)))
	return result.Code
}

// The write, then the read, queued behind a write that met a refused login
// do not try that password again.
func TestCloudRefusalStopsQueuedRequests(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	gate := newGate(manager, isLogin)
	fake.RefuseLogins(true)
	fake.ExpireTokens()
	first, queued, read := make(chan int, 1), make(chan int, 1), make(chan error, 1)
	go func() { first <- putSettingCode(manager, "flip", true) }()
	<-gate.hit
	go func() { queued <- putSettingCode(manager, "status_light", false) }()
	go func() { read <- manager.readCloud(context.Background()) }()
	time.Sleep(100 * time.Millisecond) // both wait for the write
	close(gate.release)
	if code := <-first; code != http.StatusUnprocessableEntity {
		t.Errorf("first write %d", code)
	}
	if code := <-queued; code != http.StatusNotFound {
		t.Errorf("queued write %d", code)
	}
	<-read
	if gate.logins() != 1 {
		t.Errorf("%d logins with the refused password, want 1", gate.logins())
	}
}

// sessionCounter counts the sessions of a test manager.
type sessionCounter struct{ started, running atomic.Int32 }

// sleepyManager is ownerManager whose sessions are counted.
func sleepyManager(t *testing.T, fake *cloudtest.Cloud) (*Manager, *sessionCounter) {
	t.Helper()
	counter := &sessionCounter{}
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		counter.started.Add(1)
		counter.running.Add(1)
		defer counter.running.Add(-1)
		<-ctx.Done()
		return ctx.Err()
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	manager.cloudEndpoints, manager.cloudHTTP = fake.Endpoints(), fake.HTTPClient()
	manager.cloudReadBack = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond}
	// No frame comes in these sessions: a wake answers after this wait.
	manager.wakeWait = 50 * time.Millisecond
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForRunning(t, counter, 1)
	return manager, counter
}

func waitForRunning(t *testing.T, counter *sessionCounter, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for counter.running.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions running, want %d", counter.running.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func cameraNow(t *testing.T, manager *Manager) Camera {
	t.Helper()
	camera, found := manager.Camera("192.168.10.20")
	if !found {
		t.Fatal("camera gone")
	}
	return camera
}

func assertAsleep(t *testing.T, camera Camera) {
	t.Helper()
	if camera.State != stateAsleep || camera.Health == nil {
		t.Fatalf("state %q, health %+v, want asleep", camera.State, camera.Health)
	}
}

// Sleep from the bridge ends the session as asleep, not stopped: nothing to
// read, nothing to report as a failure.
func TestSleepStopsSessionAsAsleep(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	assertAsleep(t, putSetting(t, manager, "sleep", true, http.StatusOK))
	waitForRunning(t, counter, 0)
	// Starting it does not wake it: only the sleep setting does.
	if _, started, err := manager.StartCamera(context.Background(), "192.168.10.20"); err != nil || started {
		t.Fatalf("StartCamera: started %v, error %v", started, err)
	}
	assertAsleep(t, cameraNow(t, manager))
}

func TestWakeRestartsAtOnce(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	putSetting(t, manager, "sleep", true, http.StatusOK)
	if camera := putSetting(t, manager, "sleep", false, http.StatusOK); camera.State != stateReconnecting {
		t.Fatalf("state %q after wake", camera.State)
	}
	waitForRunning(t, counter, 1)
	if counter.started.Load() != 2 {
		t.Errorf("%d session starts, want 2", counter.started.Load())
	}
}

// A wake answers once the camera streams again: Home Assistant reads the
// stream right after it, and would otherwise show the camera unavailable
// until its next poll.
func TestWakeAnswersOnceTheVideoIsBack(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	manager.wakeWait = 5 * time.Second
	putSetting(t, manager, "sleep", true, http.StatusOK)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result := httptest.NewRecorder()
		manager.Handler().ServeHTTP(result, httptest.NewRequest(http.MethodPut,
			"/api/v1/cameras/192.168.10.20/cloud/settings/sleep", strings.NewReader(`{"value":false}`)))
		answered <- result
	}()
	waitForRunning(t, counter, 1)
	select {
	case result := <-answered:
		t.Fatalf("wake answered before the first frame: %d %s", result.Code, result.Body)
	case <-time.After(100 * time.Millisecond):
	}
	manager.mu.RLock()
	session := manager.cameras["192.168.10.20"]
	done := session.done
	manager.mu.RUnlock()
	manager.observeSession(session, done, netvue.SessionEvent{FrameAt: time.Now(), FrameRate: 10})
	select {
	case result := <-answered:
		var camera Camera
		_ = json.Unmarshal(result.Body.Bytes(), &camera)
		if result.Code != http.StatusOK || camera.State != stateLive {
			t.Fatalf("wake answered %d with state %q, want live", result.Code, camera.State)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wake still waiting after the first frame")
	}
}

// Turning sleep off on an awake camera wakes nothing: no wait, even before
// its first frame (an automation turning sleep off each morning).
func TestSleepOffOnAwakeCameraAnswersAtOnce(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, _ := sleepyManager(t, fake)
	manager.wakeWait = 5 * time.Second
	started := time.Now()
	putSetting(t, manager, "sleep", false, http.StatusOK)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("sleep off on an awake camera answered after %v", elapsed)
	}
}

// Without a cloud that says it sleeps, the bridge streams as usual.
func TestCloudFailureEndsAsleep(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	putSetting(t, manager, "sleep", true, http.StatusOK)
	fake.SetDown(true)
	if err := manager.readCloud(context.Background()); err == nil {
		t.Fatal("a read of a down cloud succeeded")
	}
	waitForRunning(t, counter, 1)

	fake.SetDown(false)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertAsleep(t, cameraNow(t, manager))
	deleteAccount(t, manager, ownerEmail, http.StatusNoContent)
	waitForRunning(t, counter, 1)
}

// A camera that answers a search is awake, whatever the last read said.
func TestDiscoveryAnswerEndsAsleep(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	putSetting(t, manager, "sleep", true, http.StatusOK)
	waitForRunning(t, counter, 0)
	if _, err := manager.cacheDiscoveryResults([]netvue.DiscoveryResult{{Host: "192.168.10.20",
		ConnectionPort: 36868, Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN1"}}}); err != nil {
		t.Fatal(err)
	}
	waitForRunning(t, counter, 1)
}

// A view handed out earlier is not changed under its reader: the API encodes
// it once the lock is released.
func TestDiscoveryAnswerLeavesEarlierViews(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	putSetting(t, manager, "sleep", true, http.StatusOK)
	waitForRunning(t, counter, 0)
	earlier := cameraNow(t, manager)
	manager.answeredAwake([]string{"SN1"})
	if earlier.Cloud == nil || !earlier.Cloud.Asleep {
		t.Fatalf("an earlier view changed: %+v", earlier.Cloud)
	}
	waitForRunning(t, counter, 1)
}

// A saved camera the bridge cannot restore keeps its failure and starts
// nothing, asleep or awake: waking it is a start, under the same rules.
func TestUnrestoredCameraNeitherSleepsNorWakes(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	counter := &sessionCounter{}
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		counter.started.Add(1)
		<-ctx.Done()
		return ctx.Err()
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	manager.cloudEndpoints, manager.cloudHTTP = fake.Endpoints(), fake.HTTPClient()
	// The bridge's own address (newTestManager): refused at restore.
	if err := os.WriteFile(manager.camerasFile, []byte(
		`[{"host":"192.168.10.2","stream_name":"front","serial_number":"SN1"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.restoreCameras(); err != nil {
		t.Fatal(err)
	}
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	for _, sleep := range []bool{true, false} {
		fake.SetReported("SN1", "sleep", sleep)
		if err := manager.readCloud(context.Background()); err != nil {
			t.Fatal(err)
		}
		camera, _ := manager.Camera("192.168.10.2")
		if camera.State != stateUnavailable || !strings.HasPrefix(camera.Error, "not restored") {
			t.Fatalf("sleep %v: state %q, error %q", sleep, camera.State, camera.Error)
		}
	}
	if started := counter.started.Load(); started != 0 {
		t.Errorf("%d sessions started", started)
	}
}

// Put to sleep by the app, or (not verified) by its schedule: the next read
// sees it.
func TestSleepSetElsewhereSeenAtRead(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	fake.SetReported("SN1", "sleep", true)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertAsleep(t, cameraNow(t, manager))
	waitForRunning(t, counter, 0)
	fake.SetReported("SN1", "sleep", false)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForRunning(t, counter, 1)
	// A camera the user stopped stays stopped, asleep or awake.
	if _, err := manager.StopCamera(context.Background(), "192.168.10.20"); err != nil {
		t.Fatal(err)
	}
	for _, asleep := range []bool{true, false} {
		fake.SetReported("SN1", "sleep", asleep)
		if err := manager.readCloud(context.Background()); err != nil {
			t.Fatal(err)
		}
		if state := cameraNow(t, manager).State; state != stateStopped {
			t.Fatalf("stopped camera %q after a read with sleep %v", state, asleep)
		}
	}
}

func postCommand(t *testing.T, manager *Manager, command, body string, want int) map[string]any {
	t.Helper()
	result := request(t, manager.Handler(), http.MethodPost,
		"/api/v1/cameras/192.168.10.20/cloud/commands/"+command, body, want)
	var reply map[string]any
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	return reply
}

// waitCommands waits for the fake to receive want commands: published at
// QoS 0, as by the app, they may arrive after the bridge answered.
func waitCommands(t *testing.T, fake *cloudtest.Cloud, serial string, want int) []cloudtest.Published {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		commands := fake.Commands(serial)
		if len(commands) >= want || time.Now().After(deadline) {
			return commands
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRebootOwnerOnly(t *testing.T) {
	fake := newFakeCloud(t)
	// The cloud's owner name, in its own case, is what reboot sends (APK).
	fake.AddCamera("SN1", ourCameras, "Owner_A", "guest_b")
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	if reply := postCommand(t, manager, "reboot", "", http.StatusForbidden); reply["error"] != "owner_only" {
		t.Errorf("shared account: %v", reply)
	}
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	postCommand(t, manager, "reboot", "", http.StatusOK)
	if commands := waitCommands(t, fake, "SN1", 1); len(commands) != 1 || commands[0].Topic != "dc/SN1/reboot" ||
		commands[0].Payload["username"] != "Owner_A" {
		t.Errorf("published %+v", commands)
	}
	postCommand(t, manager, "self_destruct", "", http.StatusNotFound)
	// The camera has no remote reboot.
	fake.AddCamera("SN2", cloud.Ability{CN: ourCameras.CN, CN2: ourCameras.CN2 &^ 524288, VI: 32}, "owner_a")
	addSerialCamera(t, manager, "192.168.10.21", "back", "SN2")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/cameras/192.168.10.21/cloud/commands/reboot", "",
		http.StatusNotFound)
}

// As the app shows them: one entry per name, at its best signal, the best
// first; only cryptType 1 is open (APK).
func TestScanWiFiReturnsNetworks(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.WiFiNetworks = []map[string]any{
		{"ssid": "home", "cryptType": 4, "hidden": false, "signalLevel": -60},
		{"ssid": "cafe", "cryptType": 1, "hidden": false, "signalLevel": -70},
		{"ssid": "home", "cryptType": 5, "hidden": false, "signalLevel": -48},
		{"ssid": "auto", "cryptType": 0, "hidden": true, "signalLevel": -50},
		// A hidden network without its name cannot be joined by name.
		{"ssid": "", "cryptType": 4, "hidden": true, "signalLevel": -40},
	}
	manager := ownerManager(t, fake)
	reply := postCommand(t, manager, "scan_wifi", "", http.StatusOK)
	want := map[string]any{"result": map[string]any{"networks": []any{
		map[string]any{"ssid": "home", "signal_dbm": -48.0, "secured": true},
		map[string]any{"ssid": "auto", "signal_dbm": -50.0, "secured": true},
		map[string]any{"ssid": "cafe", "signal_dbm": -70.0, "secured": false}}}}
	if !jsonEqual(reply, want) {
		t.Errorf("reply %v, want %v", reply, want)
	}
}

func TestChangeWiFiPasswordNotLogged(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	postCommand(t, manager, "change_wifi", `{"ssid":"garden"}`, http.StatusBadRequest)
	// The app wants 6 characters at least (APK).
	postCommand(t, manager, "change_wifi", `{"ssid":"garden","password":"12345"}`, http.StatusBadRequest)
	postCommand(t, manager, "change_wifi", `{"ssid":"garden","password":"wifi-secret-123"}`, http.StatusOK)
	commands := waitCommands(t, fake, "SN1", 1)
	if len(commands) != 1 || commands[0].Topic != "dc/SN1/control" ||
		!jsonEqual(commands[0].Payload["wifi"], map[string]any{"ssid": "garden", "pwd": "wifi-secret-123"}) {
		t.Errorf("published %+v", commands)
	}
	fake.SetDown(true)
	postCommand(t, manager, "change_wifi", `{"ssid":"garden","password":"wifi-secret-123"}`, http.StatusBadGateway)
	_, status := cloudStatus(t, manager)
	saved, _ := os.ReadFile(manager.cloudFile())
	for name, text := range map[string]string{"logs": logs.String(), "status": status, "account file": string(saved)} {
		if strings.Contains(text, "wifi-secret-123") {
			t.Errorf("the Wi-Fi password is in the %s", name)
		}
	}
}

// Offered, as by the app, when the cloud has a newer version (APK). After
// the install, the bridge reads every few seconds until the camera runs it,
// then goes back to its usual pace.
func TestInstallFirmwareFollowsUpgradeState(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	manager.settings.checkInterval = time.Hour
	manager.cloudFollow = 20 * time.Millisecond
	if slices.Contains(cameraNow(t, manager).Cloud.Commands, "install_firmware") {
		t.Fatal("install offered without a newer version")
	}
	postCommand(t, manager, "install_firmware", "", http.StatusNotFound)
	fake.SetNewestFirmware("SN1", "4203419999")
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cameraNow(t, manager).Cloud.Commands, "install_firmware") {
		t.Fatal("install not offered with a newer version")
	}
	manager.startCloud()
	upgradeState := func() *int {
		cloud := cameraNow(t, manager).Cloud
		if cloud == nil {
			return nil
		}
		return cloud.Firmware.UpgradeState
	}
	waitUpgrade := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for state := upgradeState(); state == nil || *state != want; state = upgradeState() {
			if time.Now().After(deadline) {
				t.Fatalf("upgrade state %v, want %d", state, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	postCommand(t, manager, "install_firmware", "", http.StatusOK)
	if commands := fake.Commands("SN1"); len(commands) != 1 || commands[0].Topic != "dc/SN1/sysupgrade" {
		t.Fatalf("published %+v", commands)
	}
	fake.SetReported("SN1", "upgradeState", 3)
	waitUpgrade(3)
	// Not started yet, or between two steps: the version is still old.
	fake.SetReported("SN1", "upgradeState", 0)
	waitUpgrade(0)
	fake.SetReported("SN1", "upgradeState", 6)
	waitUpgrade(6)
	// Done: the new version runs.
	fake.SetReported("SN1", "romVersion", "4203419999")
	fake.SetReported("SN1", "upgradeState", 0)
	waitUpgrade(0)
	fake.SetReported("SN1", "upgradeState", 5)
	time.Sleep(200 * time.Millisecond)
	if state := upgradeState(); state == nil || *state != 0 {
		t.Errorf("upgrade state %v read after the update ended", state)
	}
}

// Formatting is offered, as by the app, only with a card in (APK).
func TestFormatSDNeedsCard(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	if slices.Contains(cameraNow(t, manager).Cloud.Commands, "format_sd") {
		t.Fatal("format offered without a card")
	}
	postCommand(t, manager, "format_sd", "", http.StatusNotFound)
	for _, status := range []int{1, 2, 4, 5} {
		fake.SetReported("SN1", "extStorage.status", status)
		if err := manager.readCloud(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(cameraNow(t, manager).Cloud.Commands, "format_sd") {
			t.Errorf("format not offered with card status %d", status)
		}
	}
	postCommand(t, manager, "format_sd", "", http.StatusOK)
	if commands := waitCommands(t, fake, "SN1", 1); len(commands) != 1 || commands[0].Topic != "dc/SN1/extformat" {
		t.Errorf("published %+v", commands)
	}
	fake.SetReported("SN1", "extStorage.status", 3) // formatting
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cameraNow(t, manager).Cloud.Commands, "format_sd") {
		t.Error("format offered while formatting")
	}
}

// Reads, the account and startup never send a command: the cameras change
// only when someone asks.
func TestNoCommandWithoutRequest(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.SetReported("SN1", "sleep", true)
	manager := ownerManager(t, fake)
	for range 3 {
		if err := manager.readCloud(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	fake.SetReported("SN1", "sleep", false)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	if commands, writes := fake.Commands("SN1"), fake.Writes("SN1"); len(commands)+len(writes) != 0 {
		t.Errorf("commands %+v, writes %+v without a request", commands, writes)
	}
}

// accountTransport fails every request of one Netvue user, by its
// x-nvs-userid: with a 503, or by hanging until the request gives up.
type accountTransport struct {
	base  http.RoundTripper
	mu    sync.Mutex
	first string // the user of the first camera list seen
	user  string
	hang  bool
}

func (transport *accountTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	user := r.Header.Get("x-nvs-userid")
	transport.mu.Lock()
	if transport.first == "" && strings.Contains(r.URL.Path, "/v1/devices/v3") {
		transport.first = user
	}
	failed, hang := transport.user != "" && user == transport.user, transport.hang
	transport.mu.Unlock()
	switch {
	case failed && hang:
		<-r.Context().Done()
		return nil, r.Context().Err()
	case failed:
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody, Header: http.Header{},
			Request: r}, nil
	}
	return transport.base.RoundTrip(r)
}

// failFirstAccount makes the first account added, the guest, fail from now on.
func failFirstAccount(transport *accountTransport, hang bool) {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	transport.user, transport.hang = transport.first, hang
}

// guestThenOwner is a manager whose guest account was added before the owner
// of its camera, read once.
func guestThenOwner(t *testing.T) (*Manager, *accountTransport) {
	t.Helper()
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := newCloudManager(t, fake)
	manager.cloudReadBack = []time.Duration{10 * time.Millisecond}
	transport := &accountTransport{base: manager.cloudHTTP.Transport}
	manager.cloudHTTP = &http.Client{Transport: transport}
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	return manager, transport
}

// A camera read through its owner is written through it alone: another
// account that hangs does not hold the write back.
func TestCloudWriteThroughOwnerIgnoresAHangingAccount(t *testing.T) {
	manager, transport := guestThenOwner(t)
	failFirstAccount(transport, true)
	manager.cloudLogin = 300 * time.Millisecond
	if code := putSettingCode(manager, "flip", true); code != http.StatusOK {
		t.Errorf("write through the owner, the guest hanging: HTTP %d", code)
	}
}

// One account's outage is that account's: the others' cameras are read, and
// the read is not an error that slows them all down.
func TestCloudOneAccountOutageKeepsTheOthersRead(t *testing.T) {
	manager, transport := guestThenOwner(t)
	failFirstAccount(transport, false)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Errorf("read: %v", err)
	}
	status, _ := cloudStatus(t, manager)
	if status.Cameras[0].Cloud == nil || status.Cameras[0].Cloud.Account != ownerEmail {
		t.Errorf("owner's camera: %+v", status.Cameras[0].Cloud)
	}
	states := map[string]string{}
	for _, account := range status.Accounts {
		states[account.Email] = account.State
	}
	if states[guestEmail] != cloudUnreachable || states[ownerEmail] != cloudConnected {
		t.Errorf("accounts %v", states)
	}
}

// A sleep the bridge did not set, a schedule's or the Netvue app's, shows
// when the camera is lost, not at the next periodic read: the loss reads the
// cloud, a few times, once per outage (#141).
func TestCameraLossLooksForASleepNotSetByTheBridge(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	manager.asleepReads = []time.Duration{0, 100 * time.Millisecond}
	checkEvery := func(interval time.Duration) {
		manager.mu.Lock()
		manager.settings.checkInterval = interval
		manager.mu.Unlock()
	}
	checkEvery(0)
	addSerialCamera(t, manager, "192.168.10.21", "back", "SN2") // no account has it
	waitForRunning(t, counter, 2)
	events := func(host string) (frame, lose func()) {
		manager.mu.RLock()
		session := manager.cameras[host]
		done := session.done
		manager.mu.RUnlock()
		return func() { manager.observeSession(session, done, netvue.SessionEvent{FrameAt: time.Now()}) },
			func() {
				manager.observeSession(session, done, netvue.SessionEvent{Error: "Connection error", Cause: "connection_failed"})
			}
	}
	assertState := func(host, want string) {
		t.Helper()
		if camera, _ := manager.Camera(host); camera.State != want {
			t.Fatalf("camera %s = %+v, want %s", host, camera, want)
		}
	}
	waitState := func(host, want string) {
		t.Helper()
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if camera, _ := manager.Camera(host); camera.State == want {
				return
			}
		}
		assertState(host, want)
	}
	// checkEnded waits for the end of the camera's sleep check.
	checkEnded := func(host string) {
		t.Helper()
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			manager.mu.RLock()
			ended := manager.cameras[host].health.sleepCheck == nil
			manager.mu.RUnlock()
			if ended {
				return
			}
		}
		t.Fatalf("the sleep check of %s did not end", host)
	}
	base := fake.ShadowReads("SN1")
	reads := func(want int) {
		t.Helper()
		for deadline := time.Now().Add(time.Second); fake.ShadowReads("SN1") < base+want && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		if got := fake.ShadowReads("SN1") - base; got != want {
			t.Fatalf("cloud reads = %d, want %d", got, want)
		}
	}

	// No account reads it: no read, and its first failed retry is a problem.
	frame, lose := events("192.168.10.21")
	frame()
	lose()
	checkEnded("192.168.10.21")
	reads(0)
	assertState("192.168.10.21", stateReconnecting)
	lose()
	assertState("192.168.10.21", stateUnavailable)

	frame, lose = events("192.168.10.20")
	frame()
	lose()
	reads(1) // at the loss
	lose()   // a retry that fails while the cloud is read: perhaps a sleep
	assertState("192.168.10.20", stateReconnecting)
	reads(2)
	waitState("192.168.10.20", stateUnavailable) // no sleep found
	time.Sleep(150 * time.Millisecond)
	reads(2) // none at a retry, none after the check

	frame()
	lose()
	reads(3)
	frame() // back before the second read
	time.Sleep(150 * time.Millisecond)
	reads(3)
	assertState("192.168.10.20", stateLive)

	lose() // no retry fails during the check: still reconnecting after it
	reads(5)
	checkEnded("192.168.10.20")
	assertState("192.168.10.20", stateReconnecting)
	lose()
	assertState("192.168.10.20", stateUnavailable)

	// One check per checkInterval: a camera that drops often costs no more reads.
	checkEvery(time.Hour)
	frame()
	lose()
	assertState("192.168.10.20", stateReconnecting)
	lose()
	assertState("192.168.10.20", stateUnavailable)
	time.Sleep(50 * time.Millisecond)
	reads(5)

	checkEvery(0)
	frame()
	fake.SetReported("SN1", "sleep", true)
	lose()
	waitState("192.168.10.20", stateAsleep) // the read at the loss
	waitForRunning(t, counter, 1)
}

func TestAsleepCameraWakesWhenItAnswersASearch(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager, counter := sleepyManager(t, fake)
	manager.asleepSearch = 10 * time.Millisecond
	var mu sync.Mutex
	searches, answer, searchedHost := 0, "", ""
	manager.discoverCamera = func(_ context.Context, _, host string) (netvue.DiscoveryResult, error) {
		mu.Lock()
		defer mu.Unlock()
		searches++
		searchedHost = host
		if answer == "" {
			return netvue.DiscoveryResult{}, netvue.ErrDiscoveryTimeout
		}
		return netvue.DiscoveryResult{Host: host, ConnectionPort: 36868,
			Metadata: &netvue.DiscoveryMetadata{SerialNumber: answer}}, nil
	}
	searched := func(more int) {
		t.Helper()
		mu.Lock()
		want := searches + more
		mu.Unlock()
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			mu.Lock()
			got := searches
			mu.Unlock()
			if got >= want {
				return
			}
		}
		t.Fatalf("fewer than %d more searches", more)
	}
	setAnswer := func(serial string) {
		mu.Lock()
		answer = serial
		mu.Unlock()
	}

	fake.SetReported("SN1", "sleep", true)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForRunning(t, counter, 0)
	searched(2)
	assertAsleep(t, cameraNow(t, manager))
	setAnswer("SN9") // another device now has its address
	searched(2)
	assertAsleep(t, cameraNow(t, manager))

	// Moved while asleep: asked at its new address.
	const moved = "192.168.10.30"
	manager.mu.Lock()
	manager.discovered[moved] = netvue.DiscoveryResult{Host: moved, ConnectionPort: 36868,
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SN1"}}
	manager.mu.Unlock()
	host := moved
	if _, err := manager.UpdateCamera(context.Background(), "192.168.10.20", updateCameraRequest{Host: &host}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	searchedHost = ""
	mu.Unlock()
	searched(2)
	mu.Lock()
	if searchedHost != moved {
		t.Errorf("searched %q after the move, want %q", searchedHost, moved)
	}
	mu.Unlock()
	setAnswer("sn1")
	waitForRunning(t, counter, 1)
	if camera, _ := manager.Camera(moved); camera.State != stateReconnecting {
		t.Fatalf("camera after its answer = %+v", camera)
	}
	mu.Lock()
	after := searches
	mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if searches != after {
		t.Fatalf("%d searches of an awake camera", searches-after)
	}
}
