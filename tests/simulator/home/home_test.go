package home

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

const testGroup = 46 // loopback 127.46.x.y

// world is a home with one owner, and that owner's cloud client.
type world struct {
	t      *testing.T
	fake   *cloudtest.Cloud
	home   *Home
	client *cloud.Client
}

func newWorld(t *testing.T) *world {
	t.Helper()
	fake := cloudtest.New(t)
	fake.AddUser("owner@example.com", "owner-secret", "owner_a")
	certificate, _, err := netvuetest.Certificate("nvts.co")
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Cloud: fake, Certificate: certificate, RebootTime: 300 * time.Millisecond,
		StepTime: 50 * time.Millisecond, JoinTime: 50 * time.Millisecond, Logf: t.Logf})
	t.Cleanup(h.Close)
	return &world{t: t, fake: fake, home: h,
		client: cloud.NewClient(cloud.NewAccount("owner@example.com", "owner-secret"), fake.Endpoints(), fake.HTTPClient())}
}

func (w *world) add(name, serial, owner string) *Camera {
	w.t.Helper()
	camera, err := w.home.Add(CameraOptions{Name: name, Serial: serial, Host: netvuetest.AllocHost(testGroup), Owner: owner})
	if err != nil {
		netvuetest.RequireIntegration(w.t, "start simulated camera: %v", err)
	}
	return camera
}

// answers is whether the camera accepts a login on the LAN right now.
func answers(c *Camera) bool {
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort(c.sim.Host(), "5555"), time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	key := "local-key-" + c.Serial
	if _, err := conn.Write(netvuetest.Command(map[string]any{"Q": 1, "V": 1, "P": []any{key, "", "", "", ""}})); err != nil {
		return false
	}
	_, _, body, err := netvuetest.ReadPacket(conn)
	return err == nil && bytes.Contains(body, []byte(`"C":0`))
}

// eventually waits until condition holds.
func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// command sends an MQTT command as the bridge does.
func (w *world) command(serial, topic string, payload map[string]any) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	devices, err := w.client.Devices(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, device := range devices {
		if device.Serial != serial {
			continue
		}
		if payload == nil {
			payload = map[string]any{}
		}
		if topic != "control" {
			payload["username"] = device.OwnerName
		}
		if _, err := w.client.Command(ctx, device, w.fake.Reported(serial), topic, payload, false); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	w.t.Fatalf("camera %s is not on the account", serial)
}

func TestSleepThroughTheCloudTakesTheCameraOffTheLAN(t *testing.T) {
	w := newWorld(t)
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	eventually(t, "the camera on the LAN", func() bool { return answers(camera) })

	w.command("SN-GARDEN", "control", map[string]any{"sleep": true})
	eventually(t, "the sleep", func() bool { return !answers(camera) })
	// Real: a sleeping camera stays connected for the cloud.
	if reported := w.fake.Reported("SN-GARDEN"); reported["sleep"] != true || reported["connected"] != true {
		t.Fatalf("asleep: reported = %v", reported)
	}

	w.command("SN-GARDEN", "control", map[string]any{"sleep": false})
	eventually(t, "the wake", func() bool { return answers(camera) })
}

func TestRebootLeavesTheLANThenComesBack(t *testing.T) {
	w := newWorld(t)
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	w.command("SN-GARDEN", "reboot", nil)
	eventually(t, "the camera away", func() bool {
		return !answers(camera) && w.fake.Reported("SN-GARDEN")["connected"] == false
	})
	eventually(t, "the camera back", func() bool {
		return answers(camera) && w.fake.Reported("SN-GARDEN")["connected"] == true
	})
}

func TestFirmwareUpdateEndsOnTheOfferedVersion(t *testing.T) {
	w := newWorld(t)
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	w.fake.SetNewestFirmware("SN-GARDEN", "4203411801")
	w.command("SN-GARDEN", "sysupgrade", nil)
	var states []any
	eventually(t, "the update", func() bool {
		reported := w.fake.Reported("SN-GARDEN")
		if state := reported["upgradeState"]; len(states) == 0 || states[len(states)-1] != state {
			states = append(states, state)
		}
		return reported["romVersion"] == "4203411801" && reported["upgradeState"] == 0 && answers(camera)
	})
	if len(states) < 2 {
		t.Fatalf("upgrade states seen: %v, want the steps before 0", states)
	}
}

func TestFormattingAndUnpluggedCamera(t *testing.T) {
	w := newWorld(t)
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	w.fake.SetReported("SN-GARDEN", "extStorage.status", 1)
	w.command("SN-GARDEN", "extformat", nil)
	eventually(t, "the formatting", func() bool {
		storage, _ := w.fake.Reported("SN-GARDEN")["extStorage"].(map[string]any)
		return storage["status"] == 3
	})
	eventually(t, "the card back", func() bool {
		storage, _ := w.fake.Reported("SN-GARDEN")["extStorage"].(map[string]any)
		return storage["status"] == 1
	})

	camera.SetPower(false)
	if answers(camera) || w.fake.Reported("SN-GARDEN")["connected"] != false {
		t.Fatal("an unplugged camera still answers or shows connected")
	}
	camera.SetPower(true)
	eventually(t, "the camera plugged back", func() bool { return answers(camera) })
}

func TestResetCameraJoinsTheWiFiThenBinds(t *testing.T) {
	w := newWorld(t)
	camera := w.add("new", "1234567890123456", "")
	if answers(camera) {
		t.Fatal("a reset camera answers before it has a Wi-Fi network")
	}
	if err := camera.Scan("home\nwrong-password\nfr\n"); err == nil {
		t.Fatal("a wrong Wi-Fi password was accepted")
	}
	if err := camera.Scan("home\nhome-password\nfr\n"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the camera on the Wi-Fi", func() bool { return answers(camera) })
	if err := camera.Scan("home\nhome-password\nfr\n"); err == nil {
		t.Fatal("a camera on the Wi-Fi read a QR code again")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	device, err := w.client.Bind(ctx, cloud.Binding{Serial: camera.Serial, Name: "New", OfflineToken: offlineToken(camera.Serial),
		SSID: "home", Address: net.JoinHostPort(camera.sim.Host(), "5555")})
	if err != nil {
		t.Fatal(err)
	}
	if owner, _, _ := w.fake.Binding(camera.Serial); owner != "owner_a" || device.Serial != camera.Serial {
		t.Fatalf("bound to %q, device %+v", owner, device)
	}
}

func TestChangingTheWiFiMovesTheCamera(t *testing.T) {
	w := newWorld(t)
	w.home.opts.WiFi = append(w.home.opts.WiFi, Network{"guests", "guests-password"})
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	w.command("SN-GARDEN", "control", map[string]any{"wifi": map[string]any{"ssid": "guests", "pwd": "nope"}})
	w.command("SN-GARDEN", "control", map[string]any{"wifi": map[string]any{"ssid": "guests", "pwd": "guests-password"}})
	eventually(t, "the new network", func() bool {
		status, _ := w.fake.Reported("SN-GARDEN")["netStatus"].(map[string]any)
		return status["wifiSsid"] == "guests" && answers(camera)
	})
}

func TestSleepScheduleSetsTheSleep(t *testing.T) {
	monday := time.Date(2026, 12, 21, 23, 30, 0, 0, time.UTC)
	night := cloud.Slot{Days: []string{"mon"}, Start: "23:00", End: "07:00"}
	for _, test := range []struct {
		name string
		slot cloud.Slot
		at   time.Time
		want bool
	}{
		{"inside, before midnight", night, monday, true},
		{"inside, after midnight", night, monday.Add(2 * time.Hour), true},
		{"at the end", night, monday.Add(7*time.Hour + 30*time.Minute), false},
		{"before the start", night, monday.Add(-time.Hour), false},
		{"the next evening, another day", night, monday.Add(24 * time.Hour), false},
		{"day slot inside", cloud.Slot{Days: []string{"mon"}, Start: "08:00", End: "18:00"}, monday.Add(-12 * time.Hour), true},
		{"day slot at its end", cloud.Slot{Days: []string{"mon"}, Start: "08:00", End: "18:00"}, monday.Add(-330 * time.Minute), false},
		{"whole day", cloud.Slot{Days: []string{"mon"}, Start: "00:00", End: "00:00"}, monday, true},
		{"whole day, other day", cloud.Slot{Days: []string{"tue"}, Start: "00:00", End: "00:00"}, monday, false},
	} {
		if got := inSlot(test.slot, test.at); got != test.want {
			t.Errorf("%s: inSlot = %v, want %v", test.name, got, test.want)
		}
	}

	w := newWorld(t)
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	record, err := cloud.EncodeSlot(night)
	if err != nil {
		t.Fatal(err)
	}
	// The schedule is read in the camera's time zone: 23:30 in Paris.
	paris := monday.Add(-time.Hour)
	camera.Reported(map[string]any{"sleepTimer": record})
	camera.followSchedule(paris)
	eventually(t, "the scheduled sleep", func() bool {
		return !answers(camera) && w.fake.Reported("SN-GARDEN")["sleep"] == true
	})
	camera.followSchedule(paris.Add(12 * time.Hour))
	eventually(t, "the end of the scheduled sleep", func() bool {
		return answers(camera) && w.fake.Reported("SN-GARDEN")["sleep"] == false
	})
}

func TestControlAPI(t *testing.T) {
	w := newWorld(t)
	camera := w.add("garden", "SN-GARDEN", "owner_a")
	server := httptest.NewServer(w.home.ControlHandler())
	defer server.Close()
	post := func(path, body string, want int) map[string]any {
		t.Helper()
		response, err := http.Post(server.URL+path, "text/plain", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var reply map[string]any
		_ = json.NewDecoder(response.Body).Decode(&reply)
		if response.StatusCode != want {
			t.Fatalf("POST %s = %d %v, want %d", path, response.StatusCode, reply, want)
		}
		return reply
	}
	status := post("/cameras/garden/power/off", "", http.StatusOK)
	first := status["cameras"].([]any)[0].(map[string]any)
	if first["power"] != false || first["name"] != "garden" || answers(camera) {
		t.Fatalf("after power off: %v", first)
	}
	if reported := first["reported"].(map[string]any); reported["localKey"] != nil {
		t.Fatal("the status gives the local key")
	}
	post("/cameras/garden/power/on", "", http.StatusOK)
	post("/cameras/garden/signal/-80", "", http.StatusOK)
	if signal := w.fake.Reported("SN-GARDEN")["netStatus"].(map[string]any)["wifiSignalStrength"]; signal != -80 {
		t.Fatalf("signal = %v", signal)
	}
	// Cut from the local network only: the relay still reaches the camera.
	status = post("/cameras/garden/lan/off", "", http.StatusOK)
	if first := status["cameras"].([]any)[0].(map[string]any); first["lan"] != false || answers(camera) {
		t.Fatalf("after lan off: %v", first)
	}
	if _, err := tls.Dial("tcp", camera.relay.Address(), &tls.Config{InsecureSkipVerify: true}); err != nil {
		t.Fatalf("the relay of a camera cut from the local network: %v", err)
	}
	post("/cameras/garden/lan/on", "", http.StatusOK)
	if !answers(camera) {
		t.Fatal("the camera does not answer on the local network again")
	}
	post("/cameras/garden/lan/maybe", "", http.StatusBadRequest)
	post("/cameras/garden/relay/rejoin", "", http.StatusOK)
	post("/cameras/garden/relay/stop", "", http.StatusOK)
	post("/cameras/garden/relay/shout", "", http.StatusBadRequest)
	post("/cameras/attic/power/off", "", http.StatusNotFound)
	post("/cameras/garden/scan", "home\nhome-password\n\n", http.StatusBadRequest)
	post("/cameras/garden/fault/login/nope", "", http.StatusBadRequest)
	post("/cameras/garden/power/of", "", http.StatusBadRequest)
	post("/cameras/garden/signal/weak", "", http.StatusBadRequest)
	if signal := w.fake.Reported("SN-GARDEN")["netStatus"].(map[string]any)["wifiSignalStrength"]; signal != -80 {
		t.Fatalf("a refused signal was written: %v", signal)
	}

	post("/cloud/delay/soon", "", http.StatusBadRequest)
	post("/cloud/down", "", http.StatusOK)
	if _, err := w.client.Devices(context.Background()); err == nil {
		t.Fatal("the cloud answers while down")
	}
	post("/cloud/up", "", http.StatusOK)
}

func TestBroadcastDiscoveryReachesEveryCamera(t *testing.T) {
	w := newWorld(t)
	w.add("garden", "SN-GARDEN", "owner_a")
	w.add("entry", "SN-ENTRY", "owner_a")
	listen := net.JoinHostPort(netvuetest.AllocHost(testGroup), "36868")
	if err := w.home.ListenBroadcast(listen); err != nil {
		netvuetest.RequireIntegration(t, "listen for discovery: %v", err)
	}
	// The answers come from the cameras' own addresses: an unconnected socket.
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	target, _ := net.ResolveUDPAddr("udp4", listen)
	if _, err := socket.WriteTo(netvuetest.Command(map[string]any{"Q": 8, "V": 2, "P": []any{}}), target); err != nil {
		t.Fatal(err)
	}
	_ = socket.SetDeadline(time.Now().Add(5 * time.Second))
	seen := map[string]bool{}
	buffer := make([]byte, 65535)
	for len(seen) < 2 {
		n, remote, err := socket.ReadFrom(buffer)
		if err != nil {
			t.Fatalf("answers from %v only: %v", seen, err)
		}
		for _, serial := range []string{"SN-GARDEN", "SN-ENTRY"} {
			if bytes.Contains(buffer[:n], []byte(serial)) {
				seen[remote.(*net.UDPAddr).IP.String()+" "+serial] = true
			}
		}
	}
}
