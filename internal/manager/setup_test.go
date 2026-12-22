package manager

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// The LAN as a search sees it: a camera of the account, a reset one and one
// whose firmware sends no offline token.
var setupLAN = []netvue.DiscoveryResult{
	{Host: "192.168.10.30", ConnectionPort: 5555, OfflineToken: "zz11yy22",
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNKNOWN"}},
	{Host: "192.168.10.31", ConnectionPort: 5555, OfflineToken: "ab12cd34",
		Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNNEW", WiFiSSID: "home"}},
	{Host: "192.168.10.32", ConnectionPort: 5555, Metadata: &netvue.DiscoveryMetadata{SerialNumber: "SNOLD"}},
}

// newSetupManager has the owner's account; newOwner is who has SNNEW in the
// cloud, "" for nobody.
func newSetupManager(t *testing.T, newOwner string) (*Manager, *cloudtest.Cloud) {
	t.Helper()
	fake := newFakeCloud(t)
	fake.AddCamera("SNKNOWN", ourCameras, "owner_a")
	if newOwner == "" {
		fake.AddUnbound("SNNEW", "ab12cd34", ourCameras)
	} else {
		fake.AddCamera("SNNEW", ourCameras, newOwner)
	}
	manager := newCloudManager(t, fake)
	putAccount(t, manager, ownerEmail, ownerPassword, http.StatusOK)
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		return setupLAN, ctx.Err()
	}
	return manager, fake
}

func setupSearch(t *testing.T, manager *Manager) []setupCamera {
	t.Helper()
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/search", "", http.StatusOK)
	var reply struct{ Cameras []setupCamera }
	if err := json.Unmarshal(result.Body.Bytes(), &reply); err != nil || reply.Cameras == nil {
		t.Fatalf("reply %s, %v", result.Body.String(), err)
	}
	return reply.Cameras
}

func TestSetupSearchOffersOnlyCamerasTheAccountLacks(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	cameras := setupSearch(t, manager)
	if len(cameras) != 1 || cameras[0] != (setupCamera{Host: "192.168.10.31", Serial: "SNNEW", WiFiSSID: "home"}) {
		t.Fatalf("cameras %+v", cameras)
	}
}

func TestSetupSearchGivesUpEmpty(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	manager.setupWait = 50 * time.Millisecond
	rounds := 0
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		rounds++
		time.Sleep(5 * time.Millisecond)
		return setupLAN[:1], nil
	}
	if cameras := setupSearch(t, manager); len(cameras) != 0 || rounds < 2 {
		t.Fatalf("cameras %+v after %d rounds", cameras, rounds)
	}
}

func TestSetupSearchStopsWithTheRequest(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	started := make(chan struct{}, 1)
	manager.discoverLAN = func(ctx context.Context, _ string, _ time.Duration) ([]netvue.DiscoveryResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		manager.Handler().ServeHTTP(httptest.NewRecorder(),
			httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/setup/search", nil))
	}()
	waitForSignal(t, started, "search")
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the search went on without its caller")
	}
	if !manager.discoveryMu.TryLock() {
		t.Fatal("the search kept the discovery lock")
	}
	manager.discoveryMu.Unlock()
}

func TestSetupBindWritesTheTimeZone(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind",
		`{"host":"192.168.10.31","name":"Jardin","time_zone":"Europe/Paris"}`, http.StatusOK)
	if strings.TrimSpace(result.Body.String()) != `{"serial":"SNNEW"}` {
		t.Fatalf("reply %s", result.Body.String())
	}
	sum := md5.Sum([]byte("home192.168.10.31:5555"))
	owner, key, zone := fake.Binding("SNNEW")
	if owner != "owner_a" || key != hex.EncodeToString(sum[:]) ||
		zone != (cloud.TimeZone{Name: "Europe/Paris", Offset: 100}) {
		t.Fatalf("owner %q, key %q, zone %+v", owner, key, zone)
	}
	// Bound, it is no longer offered.
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind",
		`{"host":"192.168.10.31","name":"Jardin","time_zone":"Europe/Paris"}`, http.StatusNotFound)
}

func TestSetupBindRefusesBeforeBinding(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager)
	for _, body := range []string{
		`{"host":"192.168.10.31","name":"Jardin","time_zone":"Mars/Olympus"}`,
		`{"host":"192.168.10.31","name":"Jardin","time_zone":""}`,
		`{"host":"192.168.10.31","name":" ","time_zone":"Europe/Paris"}`,
		`{"host":"192.168.10.31","name":"Jar\ndin","time_zone":"Europe/Paris"}`,
	} {
		request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", body, http.StatusBadRequest)
	}
	if owner, _, _ := fake.Binding("SNNEW"); owner != "" {
		t.Fatalf("bound to %q", owner)
	}
}

func TestSetupBindOwnedElsewhere(t *testing.T) {
	manager, _ := newSetupManager(t, "someone_c")
	setupSearch(t, manager)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind",
		`{"host":"192.168.10.31","name":"Jardin","time_zone":"Europe/Paris"}`, http.StatusConflict)
	if !strings.Contains(result.Body.String(), "owned_elsewhere") {
		t.Fatalf("reply %s", result.Body.String())
	}
}

func TestSetupNeedsAnAccount(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	manager.discoverLAN = func(context.Context, string, time.Duration) ([]netvue.DiscoveryResult, error) {
		t.Error("searched without an account")
		return nil, nil
	}
	for path, body := range map[string]string{
		"/api/v1/setup/search": "",
		"/api/v1/setup/bind":   `{"host":"192.168.10.31","name":"Jardin","time_zone":"Europe/Paris"}`,
	} {
		result := request(t, manager.Handler(), http.MethodPost, path, body, http.StatusConflict)
		if !strings.Contains(result.Body.String(), "cloud_account_needed") {
			t.Fatalf("%s: %s", path, result.Body.String())
		}
	}
}

func TestSetupBindWithoutSearch(t *testing.T) {
	manager, _ := newSetupManager(t, "")
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind",
		`{"host":"192.168.10.31","name":"Jardin","time_zone":"Europe/Paris"}`, http.StatusNotFound)
}

// refuseLater makes the account's next login fail, as a changed password does.
func refuseLater(fake *cloudtest.Cloud) {
	fake.RefuseLogins(true)
	fake.ExpireTokens()
}

const setupBind = `{"host":"192.168.10.31","name":"Jardin","time_zone":"Europe/Paris"}`

func TestSetupRefusedAccount(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	refuseLater(fake)
	_ = manager.readCloud(context.Background())
	for path, body := range map[string]string{"/api/v1/setup/search": "", "/api/v1/setup/bind": setupBind} {
		result := request(t, manager.Handler(), http.MethodPost, path, body, http.StatusConflict)
		if !strings.Contains(result.Body.String(), "cloud_account_needed") {
			t.Fatalf("%s: %s", path, result.Body.String())
		}
	}
}

// A login refused while binding is the account's state, as for a setting.
func TestSetupBindLoginRefused(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager)
	refuseLater(fake)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind,
		http.StatusUnprocessableEntity)
	if !strings.Contains(result.Body.String(), "netvue_login_refused") {
		t.Fatalf("reply %s", result.Body.String())
	}
	if status, _ := cloudStatus(t, manager); status.Cloud.State != cloudAuthenticationFailed {
		t.Fatalf("state %q", status.Cloud.State)
	}
}

func TestSetupBindRefusedByTheCloud(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager)
	fake.FailNext(http.StatusBadRequest)
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusConflict)
	if !strings.Contains(result.Body.String(), "binding_refused") {
		t.Fatalf("reply %s", result.Body.String())
	}
}

// failPath fails the requests whose path ends with suffix.
type failPath struct {
	base   http.RoundTripper
	suffix string
}

func (f failPath) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, f.suffix) {
		return nil, errors.New("connection reset")
	}
	return f.base.RoundTrip(r)
}

// As in the app, the camera stays bound when its time zone is not written.
func TestSetupBindWithoutTheTimeZone(t *testing.T) {
	manager, fake := newSetupManager(t, "")
	setupSearch(t, manager)
	manager.cloudHTTP.Transport = failPath{base: manager.cloudHTTP.Transport, suffix: "/timezone"}
	request(t, manager.Handler(), http.MethodPost, "/api/v1/setup/bind", setupBind, http.StatusOK)
	if owner, _, zone := fake.Binding("SNNEW"); owner != "owner_a" || zone != (cloud.TimeZone{}) {
		t.Fatalf("owner %q, zone %+v", owner, zone)
	}
}
