package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

// deviceJSON is a camera of the list as the cloud gives it (Real shapes:
// ability is JSON in a string, firmware an integer as text).
func deviceJSON(url, serial, owner string) map[string]any {
	return map[string]any{
		"serialNumber": serial, "deviceID": 987654, "deviceName": "Garden", "groupId": "group-1",
		"iotRegion": "eu-central-1", "iotEndpoint": "iot.example", "ownerName": owner,
		"webEndpoint": url, "currentFirmware": "4203411735", "newestFirmware": "4203411736",
		"ability": `{"CN":546849463,"CN2":99548441,"VI":32}`,
	}
}

func TestDevicesParsesRealShapes(t *testing.T) {
	fake := newFakeREST(t)
	fake.handle("GET /v1/devices/v3", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") != "all" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		json.NewEncoder(w).Encode(map[string]any{"devices": []any{deviceJSON(fake.server.URL, "SERIAL1", "User_ABC")}})
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	devices, err := client.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Device{
		Serial: "SERIAL1", DeviceID: "987654", Name: "Garden", GroupID: "group-1", IoTRegion: "eu-central-1",
		IoTEndpoint: "iot.example", OwnerName: "User_ABC", WebEndpoint: fake.server.URL,
		CurrentFirmware: "4203411735", NewestFirmware: "4203411736",
		Ability: Ability{CN: 546849463, CN2: 99548441, VI: 32},
	}
	if len(devices) != 1 || devices[0] != want {
		t.Fatalf("devices = %+v, want %+v", devices, want)
	}
	// The app's rule: the login reply's user name, case ignored.
	if !devices[0].OwnedBy("user_abc") || devices[0].OwnedBy("someone_else") || devices[0].OwnedBy("") {
		t.Error("OwnedBy does not follow the owner's user name")
	}
}

func TestCredentialsTypeByOwner(t *testing.T) {
	fake := newFakeREST(t)
	var types []string
	fake.handle("GET /v1/sts/client", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("groupId") != "group-1" || query.Get("area") != "global" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		types = append(types, query.Get("type"))
		fmt.Fprintf(w, `{"accessKeyId":"AK%s","secretAccessKey":"SK","sessionToken":"ST","expireTime":3600}`, query.Get("type"))
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	owner, err := client.Credentials(context.Background(), "group-1", true)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := client.Credentials(context.Background(), "group-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if owner.AccessKeyID != "AK1" || shared.AccessKeyID != "AK2" || fmt.Sprint(types) != "[1 2]" {
		t.Fatalf("owner %q, shared %q, types %v", owner.AccessKeyID, shared.AccessKeyID, types)
	}
}

func TestCredentialsRenewedBeforeExpiry(t *testing.T) {
	fake := newFakeREST(t)
	requests := 0
	fake.handle("GET /v1/sts/client", func(w http.ResponseWriter, _ *http.Request) {
		requests++
		fmt.Fprint(w, `{"accessKeyId":"AK","secretAccessKey":"SK","sessionToken":"ST","expireTime":3600}`)
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	start := time.Now()
	clock := start
	client.now = func() time.Time { return clock }
	for _, step := range []struct {
		after time.Duration
		want  int
	}{
		{0, 1},
		// Renewed with less than min(20 %, 10 min) left: after 3000 s of 3600.
		{2990 * time.Second, 1},
		{3010 * time.Second, 2},
	} {
		clock = start.Add(step.after)
		if _, err := client.Credentials(context.Background(), "group-1", true); err != nil {
			t.Fatal(err)
		}
		if requests != step.want {
			t.Fatalf("after %v: %d requests, want %d", step.after, requests, step.want)
		}
	}
}

func TestAlertSettingsPutSendsPatchOnly(t *testing.T) {
	fake := newFakeREST(t)
	var put string
	fake.handle("GET /devices/SERIAL1/settings", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"motion":{"cooldownInS":300},"push":{"motion":{"enable":true}}}`)
	})
	fake.handle("PUT /devices/SERIAL1/settings", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		put = string(body)
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	settings, err := client.AlertSettings(context.Background(), "SERIAL1")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(settings["motion"]) != "map[cooldownInS:300]" {
		t.Errorf("settings = %v", settings)
	}
	if err := client.PutAlertSettings(context.Background(), "SERIAL1",
		map[string]any{"motion": map[string]any{"cooldownInS": 600}}); err != nil {
		t.Fatal(err)
	}
	if put != `{"motion":{"cooldownInS":600}}` {
		t.Errorf("PUT body = %s", put)
	}
}

func TestTimeZoneRoundTrip(t *testing.T) {
	fake := newFakeREST(t)
	stored := `{"timezoneName":"Europe/Paris","timezone":100,"summerTime":true}`
	fake.handle("GET /v1/device/SERIAL1/timezone", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, stored)
	})
	fake.handle("POST /v1/device/SERIAL1/timezone", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stored = string(body)
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	device := Device{Serial: "SERIAL1", WebEndpoint: fake.server.URL}
	zone, err := client.TimeZone(context.Background(), device)
	if err != nil {
		t.Fatal(err)
	}
	if zone != (TimeZone{Name: "Europe/Paris", Offset: 100, SummerTime: true}) {
		t.Fatalf("zone = %+v", zone)
	}
	if err := client.SetTimeZone(context.Background(), device, TimeZone{Name: "Europe/London"}); err != nil {
		t.Fatal(err)
	}
	if stored != `{"timezoneName":"Europe/London","timezone":0,"summerTime":false}` {
		t.Errorf("POST body = %s", stored)
	}
}

func TestRenameUsesDeviceID(t *testing.T) {
	fake := newFakeREST(t)
	var body string
	fake.handle("PUT /v1/device/987654", func(_ http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	// Without a web endpoint, the account's local host serves the camera.
	if err := client.Rename(context.Background(), Device{DeviceID: "987654"}, "Garden"); err != nil {
		t.Fatal(err)
	}
	if body != `{"name":"Garden"}` {
		t.Errorf("PUT body = %s", body)
	}
}

// TestAbilityBit31: the app reads Java ints, so bit 31 may come negative.
func TestAbilityBit31(t *testing.T) {
	for value, want := range map[text]uint64{"-2147483648": 1 << 31, "-1": 0xffffffff, "99548441": 99548441, "": 0, "x": 0} {
		if got := parseBits(value); got != want {
			t.Errorf("parseBits(%q) = %d, want %d", value, got, want)
		}
	}
}
