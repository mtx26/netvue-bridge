// Package home is a simulated home: Netvue cameras that answer on the LAN and
// through a relay, tied to a fake Netvue cloud as the real ones are to AWS
// IoT. A sleep, a reboot, a firmware update or a setting sent through the
// cloud changes what the camera does on the network and in its image. It is
// a synthetic stand-in: the timings and reactions marked as choices in
// docs/testing.md were not all observed on a real camera.
package home

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

// Vigil is the ability our three real cameras report.
var Vigil = cloud.Ability{CN: 546849463, CN2: 99548441, VI: 32}

// Options configures a home; only Cloud and Certificate are required.
type Options struct {
	Cloud *cloudtest.Cloud
	// Certificate is the relays' and RelayHost the address they listen on
	// (127.0.0.1 when empty), which the cloud gives to its clients.
	Certificate tls.Certificate
	RelayHost   string
	// FFmpeg encodes the cameras' image: its test pattern, or the video file
	// Video. Empty, the cameras send one solid colour, 64×64.
	FFmpeg, Video string
	// Width, Height and Rate are the main stream's; 1920×1080 at 15 images
	// per second like the real cameras. The substream is 640×360.
	Width, Height, Rate int
	// WiFi are the networks the cameras can join, by SSID, with their
	// password. A camera that is not reset starts on the first one.
	WiFi []Network
	// RebootTime is how long a camera that reboots is away (Real: 24 s),
	// StepTime each step of a firmware update or a formatting, and JoinTime
	// what joining a Wi-Fi network takes.
	RebootTime, StepTime, JoinTime time.Duration
	// ScheduleTick is how often the cameras look at their sleep schedule.
	ScheduleTick time.Duration
	Logf         func(format string, args ...any)
}

// Network is a Wi-Fi network of the home.
type Network struct{ SSID, Password string }

// CameraOptions describes one camera.
type CameraOptions struct {
	// Name is the camera's name in the control API, Serial its serial
	// number and Host its IPv4 address: a loopback one for a camera the
	// bridge reaches only through the relay. Title is its name in the
	// cloud, for a camera with an owner.
	Name, Serial, Host, Title string
	// Owner is the user name of the account that owns it, Shared the ones it
	// is shared with. A camera without an owner is reset: off the network
	// until Scan gives it a Wi-Fi network, then to bind.
	Owner  string
	Shared []string
	// DiscoveryBind is netvuetest's; empty for the camera's own address.
	DiscoveryBind string
}

// Home is a running simulated home.
type Home struct {
	opts    Options
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	cameras []*Camera
	// encoding lets one FFmpeg run at a time.
	encoding sync.Mutex
}

// Camera is one simulated camera and its place in the cloud.
type Camera struct {
	Name, Serial string
	home         *Home
	sim          *netvuetest.Camera
	relay        *netvuetest.Relay
	hue          int

	mu sync.Mutex
	// power is false for an unplugged camera, joined for one on no Wi-Fi
	// network and away while it reboots.
	power, joined, away, asleep bool
	flip, night, scheduled      bool
	// lanDown is a camera the local network no longer reaches, its relay still.
	lanDown      bool
	sleepTimer   string
	images       map[string][2][]netvuetest.Frame
	imageVersion int
}

// New starts an empty home.
func New(opts Options) *Home {
	if opts.RelayHost == "" {
		opts.RelayHost = "127.0.0.1"
	}
	if opts.Width == 0 {
		opts.Width, opts.Height = 1920, 1080
	}
	if opts.Rate == 0 {
		opts.Rate = 15
	}
	if len(opts.WiFi) == 0 {
		opts.WiFi = []Network{{"home", "home-password"}}
	}
	opts.RebootTime = cmp.Or(opts.RebootTime, 24*time.Second)
	opts.StepTime = cmp.Or(opts.StepTime, 5*time.Second)
	opts.JoinTime = cmp.Or(opts.JoinTime, 5*time.Second)
	opts.ScheduleTick = cmp.Or(opts.ScheduleTick, 20*time.Second)
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	networks := []map[string]any{}
	for index, network := range opts.WiFi {
		networks = append(networks, map[string]any{"ssid": network.SSID, "cryptType": 4, "hidden": false, "signalLevel": -48 - 9*index})
	}
	opts.Cloud.WiFiNetworks = networks
	ctx, cancel := context.WithCancel(context.Background())
	h := &Home{opts: opts, ctx: ctx, cancel: cancel}
	go func() {
		ticker := time.NewTicker(opts.ScheduleTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				for _, camera := range h.Cameras() {
					camera.followSchedule(now)
				}
			}
		}
	}()
	return h
}

// Close stops the cameras and their relays.
func (h *Home) Close() {
	h.cancel()
	for _, camera := range h.Cameras() {
		camera.relay.Close()
		camera.sim.Close()
	}
}

// Cameras are the home's cameras, in the order added.
func (h *Home) Cameras() []*Camera {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.cameras)
}

// Camera finds a camera by name, nil when there is none.
func (h *Home) Camera(name string) *Camera {
	for _, camera := range h.Cameras() {
		if camera.Name == name {
			return camera
		}
	}
	return nil
}

// after runs action once delay has passed, unless the home is closed.
func (h *Home) after(delay time.Duration, action func()) {
	time.AfterFunc(delay, func() {
		if h.ctx.Err() == nil {
			action()
		}
	})
}

// Add starts a camera and puts it in the cloud.
func (h *Home) Add(o CameraOptions) (*Camera, error) {
	fake := h.opts.Cloud
	token := offlineToken(o.Serial)
	if o.Owner == "" {
		fake.AddUnbound(o.Serial, token, Vigil)
	} else {
		fake.AddCamera(o.Serial, Vigil, o.Owner, o.Shared...)
		if o.Title != "" {
			fake.SetName(o.Serial, o.Title)
		}
	}
	reported := fake.Reported(o.Serial)
	key, _ := reported["localKey"].(string)
	firmware, _ := reported["romVersion"].(string)
	ssid := ""
	if o.Owner != "" {
		ssid = h.opts.WiFi[0].SSID
	}
	sim, err := netvuetest.Listen(netvuetest.Options{
		Host: o.Host, TCPPort: 5555, DiscoveryBind: o.DiscoveryBind, SerialNumber: o.Serial, FirmwareVersion: firmware,
		Key: key, OfflineToken: token, WiFiSSID: ssid, Audio: true, Flip: true,
		FrameInterval: time.Second / time.Duration(h.opts.Rate),
		Logf:          func(format string, args ...any) { h.opts.Logf(o.Name+": "+format, args...) },
	})
	if err != nil {
		return nil, err
	}
	relay, err := netvuetest.ListenRelay(sim, net.JoinHostPort(h.opts.RelayHost, "0"), h.opts.Certificate)
	if err != nil {
		sim.Close()
		return nil, err
	}
	h.mu.Lock()
	camera := &Camera{Name: o.Name, Serial: o.Serial, home: h, sim: sim, relay: relay, hue: 97 * len(h.cameras),
		power: true, joined: o.Owner != "", images: map[string][2][]netvuetest.Frame{}}
	h.cameras = append(h.cameras, camera)
	h.mu.Unlock()
	fake.SetReported(o.Serial, "netStatus.wifiSsid", ssid)
	// What a real camera reports of its settings (docs/netvue-cloud.md).
	for path, value := range map[string]any{"flip": false, "nightVisionMode": 0, "statusLight": true, "startUpTone": true,
		"speakerVolume": 80, "sleepTimer": "", "motion.on": true, "motion.sensitivity": 50, "motion.pir": true,
		"motion.zone2": 4095, "motion.time2": "001001ff"} {
		fake.SetReported(o.Serial, path, value)
	}
	fake.SetRelay(o.Serial, func() (string, string) { return relay.Address(), relay.Ticket() })
	fake.Attach(o.Serial, camera)
	camera.mu.Lock()
	camera.apply()
	camera.mu.Unlock()
	camera.show()
	return camera, nil
}

// apply puts the camera on or off the network and tells the cloud whether it
// is connected; a sleeping camera stays connected (Real). Called with mu held.
func (c *Camera) apply() {
	connected := c.power && c.joined && !c.away
	reachable := connected && !c.asleep
	c.sim.SetOffline(!reachable)
	c.sim.SetLANDown(c.lanDown)
	c.relay.SetCameraAbsent(!reachable)
	c.home.opts.Cloud.SetReported(c.Serial, "connected", connected)
}

// Reported follows the state the cloud holds for the camera.
func (c *Camera) Reported(state map[string]any) {
	asleep, _ := state["sleep"].(bool)
	flip, _ := state["flip"].(bool)
	mode, _ := state["nightVisionMode"].(float64)
	timer, _ := state["sleepTimer"].(string)
	c.mu.Lock()
	redraw := flip != c.flip || (mode == 1) != c.night
	c.asleep, c.flip, c.night, c.sleepTimer = asleep, flip, mode == 1, timer
	c.apply()
	c.mu.Unlock()
	if redraw {
		c.show()
	}
}

// Command does what the camera does of an MQTT command.
func (c *Camera) Command(action string, payload map[string]any) {
	c.home.opts.Logf("%s: command %s", c.Name, action)
	fake, step := c.home.opts.Cloud, c.home.opts.StepTime
	switch action {
	case "reboot":
		// Real: the camera left the LAN 2 s after the command.
		c.home.after(c.home.opts.RebootTime/12, func() { c.reboot(nil) })
	case "sysupgrade":
		// The cloud has set upgradeState 1, the download. The state after an
		// update is unknown: 0 here.
		newest := fake.NewestFirmware(c.Serial)
		c.home.after(step, func() { fake.SetReported(c.Serial, "upgradeState", 3) })
		c.home.after(2*step, func() {
			fake.SetReported(c.Serial, "upgradeState", 6)
			c.reboot(func() {
				c.sim.SetFirmware(newest)
				fake.SetReported(c.Serial, "romVersion", newest)
				fake.SetReported(c.Serial, "upgradeState", 0)
			})
		})
	case "extformat":
		fake.SetReported(c.Serial, "extStorage.status", 3)
		c.home.after(step, func() { fake.SetReported(c.Serial, "extStorage.status", 1) })
	case "control":
		if wifi, ok := payload["wifi"].(map[string]any); ok {
			ssid, _ := wifi["ssid"].(string)
			password, _ := wifi["pwd"].(string)
			// What a camera does of a wrong password is unknown: it stays
			// on its network here.
			_ = c.join(ssid, password)
		}
	}
}

// reboot takes the camera away for the reboot time, then runs back.
func (c *Camera) reboot(back func()) {
	c.mu.Lock()
	c.away = true
	c.apply()
	c.mu.Unlock()
	c.home.after(c.home.opts.RebootTime, func() {
		if back != nil {
			back()
		}
		c.mu.Lock()
		c.away = false
		c.apply()
		c.mu.Unlock()
	})
}

// join moves the camera to a Wi-Fi network of the home, which takes the join
// time; a network the home does not have or a wrong password is an error.
func (c *Camera) join(ssid, password string) error {
	if !slices.Contains(c.home.opts.WiFi, Network{ssid, password}) {
		return fmt.Errorf("no Wi-Fi network %q with that password", ssid)
	}
	c.mu.Lock()
	c.away = true
	c.apply()
	c.mu.Unlock()
	c.home.after(c.home.opts.JoinTime, func() {
		c.sim.SetWiFi(ssid)
		c.home.opts.Cloud.SetReported(c.Serial, "netStatus.wifiSsid", ssid)
		c.mu.Lock()
		c.joined, c.away = true, false
		c.apply()
		c.mu.Unlock()
	})
	return nil
}

// Scan shows the camera a Wi-Fi QR code's text, "SSID\nPASSWORD\nLANGUAGE\n":
// a reset camera joins that network.
func (c *Camera) Scan(text string) error {
	lines := strings.Split(text, "\n")
	if len(lines) < 3 {
		return errors.New("not a Wi-Fi QR code text: want SSID, password and language lines")
	}
	c.mu.Lock()
	joined := c.joined
	c.mu.Unlock()
	if joined {
		return errors.New("the camera is not in Wi-Fi setup mode")
	}
	return c.join(lines[0], lines[1])
}

// SetPower plugs or unplugs the camera.
func (c *Camera) SetPower(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.power = on
	c.apply()
}

// SetLAN cuts the camera from the local network, or gives it back; its relay
// reaches it either way.
func (c *Camera) SetLAN(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lanDown = !on
	c.apply()
}

// followSchedule reports the sleep the camera's schedule asks for when a
// period starts or ends (Real: the camera then reports sleep itself), in the
// time zone the cloud holds for the camera. The camera then follows that
// report as any other, in order with the cloud's changes.
func (c *Camera) followSchedule(now time.Time) {
	fake := c.home.opts.Cloud
	if _, _, zone := fake.Binding(c.Serial); zone.Name != "" {
		if location, err := time.LoadLocation(zone.Name); err == nil {
			now = now.In(location)
		}
	}
	c.mu.Lock()
	slots, _ := cloud.DecodeSchedule(c.sleepTimer)
	scheduled := slices.ContainsFunc(slots, func(slot cloud.Slot) bool { return inSlot(slot, now) })
	changed := scheduled != c.scheduled
	c.scheduled = scheduled
	c.mu.Unlock()
	if changed {
		fake.SetReported(c.Serial, "sleep", scheduled)
		fake.Tell(c.Serial)
	}
}

// inSlot is whether now is in the slot: an end before the start runs past
// midnight and belongs to the day it started, equal ones are the whole day.
func inSlot(slot cloud.Slot, now time.Time) bool {
	minutes := func(clock string) int {
		hour, _ := strconv.Atoi(clock[:2])
		minute, _ := strconv.Atoi(clock[3:])
		return hour*60 + minute
	}
	day := func(t time.Time) bool { return slices.Contains(slot.Days, strings.ToLower(t.Weekday().String()[:3])) }
	start, end, at := minutes(slot.Start), minutes(slot.End), now.Hour()*60+now.Minute()
	switch {
	case start < end:
		return day(now) && at >= start && at < end
	case at >= start:
		return day(now)
	default:
		return at < end && day(now.AddDate(0, 0, -1))
	}
}

// show gives the camera the image of its settings: turned by flip, grey with
// night vision always on. A first use of a setting encodes its image.
func (c *Camera) show() {
	c.mu.Lock()
	c.imageVersion++
	version, flip, night := c.imageVersion, c.flip, c.night
	key := fmt.Sprint(flip, night)
	images, known := c.images[key]
	c.mu.Unlock()
	set := func(images [2][]netvuetest.Frame) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.images[key] = images
		if version == c.imageVersion {
			c.sim.SetVideo(images[0])
			c.sim.SetSubVideo(images[1])
		}
	}
	if known {
		set(images)
		return
	}
	opts := c.home.opts
	if opts.FFmpeg == "" {
		colour := [3]uint8{uint8(60 + c.hue%180), uint8(200 - c.hue%160), uint8(90 + c.hue%120)}
		if night {
			colour = [3]uint8{128, 128, 128}
		}
		frames := netvuetest.SolidH264(64, 64, colour[0], colour[1], colour[2], 32)
		set([2][]netvuetest.Frame{frames, frames})
		return
	}
	filters := []string{fmt.Sprintf("hue=h=%d", c.hue)}
	if night {
		filters = []string{"hue=s=0"}
	}
	if flip {
		filters = append(filters, "hflip", "vflip")
	}
	// Encoded aside: a session meanwhile gets the last image.
	go func() {
		c.home.encoding.Lock()
		defer c.home.encoding.Unlock()
		chain := strings.Join(filters, ",")

		main, err := netvuetest.EncodeH264(opts.FFmpeg, opts.Video, chain, opts.Width, opts.Height, opts.Rate, 2000, 10*time.Second)
		if err != nil {
			opts.Logf("%s: %v", c.Name, err)
			return
		}
		sub, err := netvuetest.EncodeH264(opts.FFmpeg, opts.Video, chain, 640, 360, opts.Rate, 300, 10*time.Second)
		if err != nil {
			opts.Logf("%s: %v", c.Name, err)
			return
		}
		set([2][]netvuetest.Frame{main, sub})
	}()
}

// offlineToken is the token a camera announces for its binding.
func offlineToken(serial string) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(serial)))
}
