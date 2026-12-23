package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

// The vector was computed apart, with Python's hmac and hashlib, from the
// app's Java version of token1 (EncryptionUtils.getThirdPartyToken1).
func TestBindingTokenMatchesTheApp(t *testing.T) {
	now := time.Date(2026, 12, 22, 22, 0, 0, 0, time.UTC)
	if token := bindingToken("ab12cd34", now); token != "079eeeab120c9d" {
		t.Fatalf("token %q", token)
	}
	if key := bindingKey("Maison-WiFi", "192.168.1.42:5555"); key != "3277dc865ee4dcc77bd55295303dfc09" {
		t.Fatalf("key %q", key)
	}
}

// The app writes the zone's standard offset in whole hours and no summer
// time (DeviceBindingTask.updateDeviceTimeZone).
func TestBindingTimeZone(t *testing.T) {
	summer := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for name, offset := range map[string]int{
		"Europe/Paris": 100, "Asia/Kolkata": 500, "America/New_York": -500, "Australia/Sydney": 1000, "UTC": 0,
	} {
		zone, err := BindingTimeZone(name, summer)
		if err != nil || zone != (TimeZone{Name: name, Offset: offset}) {
			t.Errorf("%s: %+v, %v", name, zone, err)
		}
	}
	for _, name := range []string{"", "Mars/Olympus", "Local"} {
		if _, err := BindingTimeZone(name, summer); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

// bindFake answers the binding as the cloud does: ret 28 when the camera is
// already on this account, ret 12 when another account has it. replies come
// first, and the account's list leaves the camera out hidden times.
type bindFake struct {
	*fakeREST
	mu      sync.Mutex
	owner   string // "" until bound, "me" once bound to this account
	bodies  []map[string]string
	replies []func(http.ResponseWriter)
	hidden  int
	lists   int
}

// bindings and listings are read under the lock: a cut connection orders
// nothing between the handler and the test.
func (f *bindFake) bindings() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

func (f *bindFake) listings() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

// refusal is a cloud error with its ret.
func refusal(ret int) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"ret":%d,"msg":"refused"}`, ret)
	}
}

// networkFailure cuts the connection, then fails without a ret: what the app
// calls NET_ERROR (90003).
var networkFailures = []func(http.ResponseWriter){
	func(w http.ResponseWriter) {
		connection, _, _ := w.(http.Hijacker).Hijack()
		connection.Close()
	},
	func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
}

func newBindFake(t *testing.T, owner string) *bindFake {
	f := &bindFake{fakeREST: newFakeREST(t), owner: owner}
	f.handle("POST /v1/device/0/v2", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.bodies = append(f.bodies, body)
		if len(f.replies) > 0 {
			reply := f.replies[0]
			f.replies = f.replies[1:]
			reply(w)
			return
		}
		switch f.owner {
		case "me":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ret":28,"msg":"device already added"}`)
		case "":
			f.owner = "me"
			fmt.Fprint(w, `{}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ret":12,"msg":"device owned by another user"}`)
		}
	})
	f.handle("GET /v1/devices/v3", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		devices := []any{}
		f.lists++
		if f.owner == "me" && f.lists > f.hidden {
			devices = append(devices, deviceJSON(f.server.URL, "SERIAL9", "me"))
		}
		json.NewEncoder(w).Encode(map[string]any{"devices": devices})
	})
	return f
}

var testBinding = Binding{Serial: "SERIAL9", Name: "Jardin", OfflineToken: "ab12cd34",
	SSID: "Maison-WiFi", Address: "192.168.1.42:5555"}

func TestBindGivesTheCameraToTheAccount(t *testing.T) {
	fake := newBindFake(t, "")
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	device, err := client.Bind(context.Background(), testBinding)
	if err != nil || device.Serial != "SERIAL9" || device.DeviceID != "987654" {
		t.Fatalf("device %+v, %v", device, err)
	}
	body := fake.bodies[0]
	if body["serialNumber"] != "SERIAL9" || body["name"] != "Jardin" ||
		body["key"] != bindingKey("Maison-WiFi", "192.168.1.42:5555") ||
		body["token"] != bindingToken("ab12cd34", time.Now()) && body["token"] != bindingToken("ab12cd34", time.Now().Add(-time.Hour)) {
		t.Fatalf("body %v", body)
	}
}

func TestBindAlreadyOnThisAccount(t *testing.T) {
	fake := newBindFake(t, "me")
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if device, err := client.Bind(context.Background(), testBinding); err != nil || device.Serial != "SERIAL9" {
		t.Fatalf("device %+v, %v", device, err)
	}
}

func TestBindOwnedElsewhere(t *testing.T) {
	fake := newBindFake(t, "someone else")
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if _, err := client.Bind(context.Background(), testBinding); !errors.Is(err, ErrOwnedElsewhere) {
		t.Fatalf("err %v", err)
	}
}

func newTestBind(t *testing.T, fake *bindFake) *Client {
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	client.bindRetryDelay = time.Millisecond
	return client
}

// A network failure is retried as the app retries its NET_ERROR (90003): 3
// attempts, 2 s apart. A cloud error is not.
func TestBindRetriesANetworkFailure(t *testing.T) {
	fake := newBindFake(t, "")
	fake.replies = networkFailures
	if device, err := newTestBind(t, fake).Bind(context.Background(), testBinding); err != nil || device.Serial != "SERIAL9" {
		t.Fatalf("device %+v, %v", device, err)
	}
	if fake.bindings() != 3 {
		t.Fatalf("%d attempts", fake.bindings())
	}
	fake = newBindFake(t, "")
	fake.replies = append(networkFailures, networkFailures...)
	if _, err := newTestBind(t, fake).Bind(context.Background(), testBinding); !errors.Is(err, ErrUnavailable) || fake.bindings() != 3 {
		t.Fatalf("err %v after %d attempts", err, fake.bindings())
	}
	fake = newBindFake(t, "")
	fake.replies = []func(http.ResponseWriter){refusal(400)}
	if _, err := newTestBind(t, fake).Bind(context.Background(), testBinding); !errors.Is(err, ErrBindingRefused) || fake.bindings() != 1 {
		t.Fatalf("err %v after %d attempts", err, fake.bindings())
	}
}

// The account's list is read again until it shows the camera, as the app's
// getDeviceFromList: 3 times, 2 s apart.
func TestBindWaitsForTheAccountList(t *testing.T) {
	fake := newBindFake(t, "")
	fake.hidden = 2
	if device, err := newTestBind(t, fake).Bind(context.Background(), testBinding); err != nil || device.Serial != "SERIAL9" {
		t.Fatalf("device %+v, %v", device, err)
	}
	fake = newBindFake(t, "")
	fake.hidden = 3
	if _, err := newTestBind(t, fake).Bind(context.Background(), testBinding); !errors.Is(err, ErrUnavailable) || fake.listings() != 3 {
		t.Fatalf("err %v after %d lists", err, fake.listings())
	}
}

func TestBindNeedsAnEightCharacterOfflineToken(t *testing.T) {
	fake := newBindFake(t, "")
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	binding := testBinding
	binding.OfflineToken = "short"
	if _, err := client.Bind(context.Background(), binding); err == nil || len(fake.bodies) != 0 {
		t.Fatalf("err %v, %d requests", err, len(fake.bodies))
	}
}
