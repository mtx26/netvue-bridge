package home

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// ListenBroadcast passes the discovery requests sent to a broadcast address
// (host:port) on to every camera, which answers from its own address. Cameras
// that share one machine need it: a socket on a camera's own address does not
// get the broadcasts.
func (h *Home) ListenBroadcast(address string) error {
	conn, err := net.ListenPacket("udp4", address)
	if err != nil {
		return err
	}
	go func() {
		<-h.ctx.Done()
		_ = conn.Close()
	}()
	go func() {
		buffer := make([]byte, 65535)
		for {
			n, remote, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			for _, camera := range h.Cameras() {
				camera.sim.Discover(buffer[:n], remote)
			}
		}
	}()
	return nil
}

// ControlHandler drives the home from outside its process (docs/testing.md):
// what a person does to a camera, and the faults of a camera or of the cloud.
func (h *Home) ControlHandler() http.Handler {
	fake := h.opts.Cloud
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	done := func(w http.ResponseWriter, err error) {
		if err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		reply(w, http.StatusOK, h.status())
	}
	// camera wraps an action on the camera named in the path.
	camera := func(action func(c *Camera, r *http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			c := h.Camera(r.PathValue("name"))
			if c == nil {
				reply(w, http.StatusNotFound, map[string]string{"error": "no such camera"})
				return
			}
			done(w, action(c, r))
		}
	}
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, h.status()) })
	mux.HandleFunc("POST /cameras/{name}/power/{state}", camera(func(c *Camera, r *http.Request) error {
		state := r.PathValue("state")
		if state != "on" && state != "off" {
			return errors.New("power is on or off")
		}
		c.SetPower(state == "on")
		return nil
	}))
	mux.HandleFunc("POST /cameras/{name}/lan/{state}", camera(func(c *Camera, r *http.Request) error {
		state := r.PathValue("state")
		if state != "on" && state != "off" {
			return errors.New("lan is on or off")
		}
		c.SetLAN(state == "on")
		return nil
	}))
	mux.HandleFunc("POST /cameras/{name}/relay/{message}", camera(func(c *Camera, r *http.Request) error {
		switch r.PathValue("message") {
		case "stop":
			c.relay.StopSessions(nil)
		case "rejoin":
			c.relay.Rejoin()
		default:
			return errors.New("the relay's message is stop or rejoin")
		}
		return nil
	}))
	mux.HandleFunc("POST /cameras/{name}/scan", camera(func(c *Camera, r *http.Request) error {
		text, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
		return c.Scan(string(text))
	}))
	mux.HandleFunc("POST /cameras/{name}/signal/{dbm}", camera(func(c *Camera, r *http.Request) error {
		dbm, err := strconv.Atoi(r.PathValue("dbm"))
		if err == nil {
			fake.SetReported(c.Serial, "netStatus.wifiSignalStrength", dbm)
		}
		return err
	}))
	mux.HandleFunc("POST /cameras/{name}/firmware/{version}", camera(func(c *Camera, r *http.Request) error {
		fake.SetNewestFirmware(c.Serial, r.PathValue("version"))
		return nil
	}))
	mux.HandleFunc("POST /cameras/{name}/card/{status}", camera(func(c *Camera, r *http.Request) error {
		status, err := strconv.Atoi(r.PathValue("status"))
		if err == nil {
			fake.SetReported(c.Serial, "extStorage.status", status)
		}
		return err

	}))
	mux.HandleFunc("POST /cameras/{name}/drop", camera(func(c *Camera, _ *http.Request) error {
		c.sim.Drop()
		return nil
	}))
	mux.HandleFunc("POST /cameras/{name}/degrade/{mode}", camera(func(c *Camera, r *http.Request) error {
		mode := r.PathValue("mode")
		if mode == "normal" {
			mode = ""
		}
		// Sticky: a new LIVE selection does not bring the video back.
		c.sim.Degrade(mode, mode != "")
		return nil
	}))
	mux.HandleFunc("POST /cameras/{name}/fault/{stage}/{fault}", camera(func(c *Camera, r *http.Request) error {
		err := c.sim.FailNext(r.PathValue("stage"), r.PathValue("fault"))
		c.sim.Drop()
		return err
	}))
	mux.HandleFunc("POST /cloud/down", func(w http.ResponseWriter, _ *http.Request) { fake.SetDown(true); done(w, nil) })
	mux.HandleFunc("POST /cloud/up", func(w http.ResponseWriter, _ *http.Request) { fake.SetDown(false); done(w, nil) })
	mux.HandleFunc("POST /cloud/expire-tokens", func(w http.ResponseWriter, _ *http.Request) { fake.ExpireTokens(); done(w, nil) })
	mux.HandleFunc("POST /cloud/delay/{duration}", func(w http.ResponseWriter, r *http.Request) {
		delay, err := time.ParseDuration(r.PathValue("duration"))
		if err == nil {
			fake.SetDelay(delay)
		}
		done(w, err)
	})
	return mux
}

// status is the state of every camera, as the control API gives it.
func (h *Home) status() map[string]any {
	cameras := []map[string]any{}
	for _, c := range h.Cameras() {
		reported := h.opts.Cloud.Reported(c.Serial)
		delete(reported, "localKey")
		owner, _, _ := h.opts.Cloud.Binding(c.Serial)
		sim := c.sim.State()
		c.mu.Lock()
		cameras = append(cameras, map[string]any{
			"name": c.Name, "serial": c.Serial, "host": c.sim.Host(), "owner": owner,
			"power": c.power, "on_wifi": c.joined, "away": c.away, "asleep": c.asleep, "lan": !c.lanDown,
			"relay_logins": len(c.relay.Logins()),
			"logins":       sim.Logins, "streaming": sim.Streaming, "video_frames": sim.VideoFrames,
			"talk_frames": sim.TalkFrames, "protocol_errors": sim.ProtocolError, "reported": reported,
		})
		c.mu.Unlock()
	}
	return map[string]any{"cameras": cameras}
}
