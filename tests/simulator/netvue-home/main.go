// Command netvue-home runs a simulated home for a test bench: a fake Netvue
// cloud, its relays and cameras that follow what the cloud is told
// (tests/simulator/home), with an HTTP control API. scripts/bench.sh starts
// it next to the bridge on an internal Docker network (docs/testing.md).
//
//	netvue-home -lan 172.31.251.21,172.31.251.22,172.31.251.23,172.31.251.24,172.31.251.25 -certs /certs
//	netvue-home forward 0.0.0.0:8765 172.31.251.10:8765
package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
	"github.com/mtx26/netvue-bridge/tests/simulator/home"
)

func main() {
	err := error(nil)
	if len(os.Args) == 4 && os.Args[1] == "forward" {
		err = forward(os.Args[2], os.Args[3])
	} else {
		err = run()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "netvue-home:", err)
		os.Exit(1)
	}
}

// forward relays TCP connections, to publish a port of the bench's internal
// network without giving the bridge a way out of it.
func forward(listen, target string) error {
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			peer, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				return
			}
			defer peer.Close()
			go func() { _, _ = io.Copy(peer, conn); _ = peer.(*net.TCPConn).CloseWrite() }()
			_, _ = io.Copy(conn, peer)
		}()
	}
}

func run() error {
	lan := flag.String("lan", "", "IPv4 addresses of the cameras garden, entry, garage and of the two reset ones, in that order (required)")
	listen := flag.String("listen", "0.0.0.0:443", "address of the fake cloud (HTTPS)")
	url := flag.String("url", "https://api2.nvts.co", "address the cloud's clients reach it at")
	relayHost := flag.String("relay-host", "", "address the relays listen on, reachable by the bridge (default: the first of -lan)")
	control := flag.String("control", "0.0.0.0:5556", "address of the control API (HTTP)")
	broadcast := flag.String("broadcast", "", "broadcast addresses to answer discovery on, host:port separated by commas")
	certs := flag.String("certs", "", "directory to write ca.pem in, the authority of the cloud's and the relays' certificate")
	ffmpeg := flag.String("ffmpeg", "", "FFmpeg with libx264, to encode the cameras' image; empty: one solid colour")
	video := flag.String("video", "", "video file the cameras show instead of FFmpeg's test pattern")
	size := flag.String("size", "1920x1080", "size of the main stream")
	reboot := flag.Duration("reboot-time", 24*time.Second, "how long a camera that reboots is away")
	step := flag.Duration("step-time", 5*time.Second, "how long each step of a firmware update, a formatting or joining a Wi-Fi network takes")
	tick := flag.Duration("schedule-tick", 20*time.Second, "how often the cameras look at their sleep schedule")
	flag.Parse()
	hosts := strings.Split(*lan, ",")
	if len(hosts) != 5 {
		return errors.New("-lan needs five addresses")
	}
	var width, height int
	if _, err := fmt.Sscanf(*size, "%dx%d", &width, &height); err != nil {
		return errors.New("-size must be WIDTHxHEIGHT")
	}
	certificate, _, err := netvuetest.Certificate("nvts.co", "*.nvts.co")
	if err != nil {
		return err
	}
	if *certs != "" {
		authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]})
		if err := os.WriteFile(filepath.Join(*certs, "ca.pem"), authority, 0o644); err != nil {
			return err
		}
	}
	logf := func(format string, args ...any) { fmt.Printf(format+"\n", args...) }

	fake, handler := cloudtest.NewHandler(*url)
	fake.ApplyDelay = time.Second // Real: a setting is reported about 1 s after its write.
	fake.AddUser("owner@example.com", "owner-secret", "owner_a")
	fake.AddUser("guest@example.com", "guest-secret", "guest_b")
	fake.AddUser("neighbour@example.com", "neighbour-secret", "neighbour")
	simulated := home.New(home.Options{
		Cloud: fake, Certificate: certificate, RelayHost: cmp.Or(*relayHost, hosts[0]), FFmpeg: *ffmpeg, Video: *video,
		Width: width, Height: height, RebootTime: *reboot, StepTime: *step, JoinTime: *step, ScheduleTick: *tick,
		WiFi: []home.Network{{SSID: "Home", Password: "home-password"}, {SSID: "Home-guests", Password: "guests-password"}},
		Logf: logf,
	})
	defer simulated.Close()
	for _, camera := range []home.CameraOptions{
		{Name: "garden", Title: "Garden", Serial: "SN-GARDEN", Host: hosts[0], Owner: "owner_a", Shared: []string{"guest_b"}},
		{Name: "entry", Title: "Entry", Serial: "SN-ENTRY", Host: hosts[1], Owner: "owner_a"},
		{Name: "garage", Title: "Garage", Serial: "SN-GARAGE", Host: hosts[2], Owner: "neighbour", Shared: []string{"owner_a"}},
		// Not on the LAN: the bridge reaches it through the relay only.
		{Name: "chalet", Title: "Chalet", Serial: "SN-CHALET", Host: "127.0.0.2", Owner: "owner_a"},
		{Name: "new", Serial: "1234567890123456", Host: hosts[3]},
		{Name: "new2", Serial: "6543210987654321", Host: hosts[4]},
	} {
		if _, err := simulated.Add(camera); err != nil {
			return fmt.Errorf("camera %s: %w", camera.Name, err)
		}
	}
	fake.SetNewestFirmware("SN-GARDEN", "4203411801")
	fake.SetReported("SN-GARDEN", "extStorage.status", 1)
	for _, address := range strings.Split(*broadcast, ",") {
		if address != "" {
			if err := simulated.ListenBroadcast(address); err != nil {
				return err
			}
		}
	}

	failed := make(chan error, 2)
	cloudServer := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 3 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}}}
	controlServer := &http.Server{Addr: *control, Handler: simulated.ControlHandler(), ReadHeaderTimeout: 3 * time.Second}
	go func() { failed <- cloudServer.ListenAndServeTLS("", "") }()
	go func() { failed <- controlServer.ListenAndServe() }()
	logf("simulated home ready: cloud at %s, control at %s", *listen, *control)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		return nil
	}
}
