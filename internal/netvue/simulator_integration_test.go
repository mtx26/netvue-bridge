package netvue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
	"github.com/pion/rtp"
)

// Loopback group of this package's simulated cameras (see netvuetest.AllocHost).
const simulatorGroup = 20

func simulatorContext(t *testing.T, limit time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	t.Cleanup(cancel)
	return ctx
}

// runContinuousAsync runs the production supervisor against a camera and
// stops it, waiting for its exit, at cleanup.
func runContinuousAsync(t *testing.T, target string, output RTSPOutput) context.CancelFunc {
	return runContinuousObservedAsync(t, target, output, nil)
}

func runContinuousObservedAsync(
	t *testing.T, target string, output RTSPOutput, observe func(SessionEvent),
) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunContinuousObserved(ctx, "127.0.0.1", target, output, nil, nil, observe, QualityAuto)
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Error("RunContinuous did not stop after cancellation")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func captureAudioPeak(t *testing.T, ffmpeg, url string) int {
	t.Helper()
	ctx, cancel := netvuetest.Within(30 * time.Second)
	defer cancel()
	peak, err := netvuetest.DecodeAudioPeak(ctx, ffmpeg, url)
	if err != nil {
		t.Fatal(err)
	}
	return peak
}

func isColor(pixel [3]byte, red bool) bool {
	if red {
		return netvuetest.IsRed(pixel)
	}
	return netvuetest.IsBlue(pixel)
}

func waitForVideo(t *testing.T, ffmpeg, url string, width, height int, red bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		pixel, err := netvuetest.DecodeVideoPixel(ctx, ffmpeg, url, width, height)
		cancel()
		if err == nil && isColor(pixel, red) {
			return
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("decoded pixel %v does not match the expected fixture", pixel)
		}
		timer := time.NewTimer(100 * time.Millisecond)
		<-timer.C
	}
	t.Fatalf("video %dx%d was not published before the deadline: %v", width, height, lastErr)
}

// waitForPublication waits until path is published by a stream other than previous.
func waitForPublication(t *testing.T, server *RTSPServer, path string, previous *gortsplib.ServerStream) *gortsplib.ServerStream {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if published := server.path(path); published != nil && published.stream != previous {
			return published.stream
		}
	}
	t.Fatalf("RTSP path %s was not published", path)
	return nil
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// Each fault must produce a diagnostic error before RunSession's deadline.
func TestSimulatorFaultsStopRunSession(t *testing.T) {
	faults := []struct{ stage, fault string }{
		{"login", "close-connection"},
		{"login", "flagged-header"},
		{"login", "wrong-packet-kind"},
		{"login", "invalid-json"},
		{"login", "missing-result"},
		{"login", "unsupported-version"},
		{"live", "invalid-json"},
		{"live", "missing-result"},
		{"live", "rejected-result"},
	}
	for _, f := range faults {
		t.Run(f.stage+"/"+f.fault, func(t *testing.T) {
			camera := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
			if err := camera.FailNext(f.stage, f.fault); err != nil {
				t.Fatal(err)
			}
			rtspURL := fmt.Sprintf("rtsp://127.0.0.1:%d/netvue", freeLoopbackPort(t))
			ctx := simulatorContext(t, 10*time.Second)
			err := RunSession(ctx, "127.0.0.1", camera.Host(), rtspURL, 5*time.Second)
			if err == nil {
				t.Fatal("RunSession succeeded despite the injected camera fault")
			}
			if ctx.Err() != nil {
				t.Fatalf("RunSession hung until the deadline: %v", err)
			}
			if got := camera.State().LastFault[f.stage]; got != f.fault {
				t.Fatalf("fault not applied: last %q (error: %v)", got, err)
			}
			if SessionDiagnostic(err) == "" {
				t.Fatalf("no diagnostic for %v", err)
			}
		})
	}
}

// The camera answers the LIVE request with A=11 P=[4] and keeps the
// connection open: the session must not wait for the 15 s startup deadline.
func TestSimulatorSessionLimitErrorStopsRunSessionAtOnce(t *testing.T) {
	camera := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
	if err := camera.FailNext("live", "sessions-limit"); err != nil {
		t.Fatal(err)
	}
	rtspURL := fmt.Sprintf("rtsp://127.0.0.1:%d/netvue", freeLoopbackPort(t))
	ctx := simulatorContext(t, 10*time.Second)
	started := time.Now()
	err := RunSession(ctx, "127.0.0.1", camera.Host(), rtspURL, 0)
	if !errors.Is(err, ErrCameraError) || time.Since(started) > 5*time.Second {
		t.Fatalf("RunSession() = %v after %v, want the camera error at once", err, time.Since(started))
	}
	if got := SessionDiagnostic(err); !strings.Contains(got, "SESSIONS_LIMIT_EXCESS") {
		t.Fatalf("diagnostic = %q, want the session limit named", got)
	}
}

// Each session message names its camera and stream (several cameras, two
// sessions each), and the first published image of a connection is reported
// once, so that a recovery shows in the logs.
func TestSessionLogsNameCameraAndStream(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	sim := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
	var logs bytes.Buffer
	output := RTSPOutput{Server: server, Path: "/sim"}
	output.Log = slog.New(slog.NewTextHandler(&logs, nil)).With("camera", sim.Host(), "stream", output.Path)
	ctx := simulatorContext(t, 10*time.Second)
	done := make(chan error, 1)
	go func() {
		publisher := newVideoPublisher(output)
		defer publisher.Close()
		done <- runSessionWithCachedCamera(ctx, "127.0.0.1", sim.Host(), publisher, 3*time.Second, nil, nil, nil, nil, QualityAuto, false)
	}()
	if err := sim.Wait(ctx, "video", func(s netvuetest.Snapshot) bool { return s.VideoFrames >= 3 }); err != nil {
		t.Fatal(err)
	}
	sim.SetVideo(netvuetest.SolidH264(128, 64, 0, 0, 255, 10))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	text := logs.String()
	if got := strings.Count(text, `msg="Netvue camera stream published"`); got != 1 {
		t.Fatalf("%d first-publication messages, want 1:\n%s", got, text)
	}
	if !strings.Contains(text, "H.264 parameters changed") {
		t.Fatalf("no publisher message in:\n%s", text)
	}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if !strings.Contains(line, "camera="+sim.Host()+" stream=/sim") {
			t.Fatalf("message without camera and stream: %s", line)
		}
	}
}

// RTSPOutput.VideoSilence reaches the LIVE receiver: a camera that stops its
// video ends the session after the configured silence, not the default 30 s.
func TestSessionEndsAfterConfiguredVideoSilence(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	sim := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
	output := RTSPOutput{Server: server, Path: "/sim", VideoSilence: time.Second}
	ctx := simulatorContext(t, 10*time.Second)
	done := make(chan error, 1)
	go func() {
		publisher := newVideoPublisher(output)
		defer publisher.Close()
		done <- runSessionWithCachedCamera(ctx, "127.0.0.1", sim.Host(), publisher, 0, nil, nil, nil, nil, QualityAuto, false)
	}()
	if err := sim.Wait(ctx, "video", func(s netvuetest.Snapshot) bool { return s.VideoFrames >= 3 }); err != nil {
		t.Fatal(err)
	}
	stopped := time.Now()
	sim.Degrade("no-video", true)
	select {
	case err := <-done:
		if !errors.Is(err, ErrStreamInterrupted) {
			t.Fatalf("session error = %v, want %v", err, ErrStreamInterrupted)
		}
		if elapsed := time.Since(stopped); elapsed > 5*time.Second {
			t.Fatalf("session ended %v after the video stopped, want about 1 s", elapsed)
		}
	case <-ctx.Done():
		t.Fatal("session still running 10 s after the video stopped")
	}
}

func TestReconnectUsesAuthenticatedEndpointWhenDiscoveryRepliesAreLost(t *testing.T) {
	sim := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
	ctx := simulatorContext(t, 5*time.Second)
	var cached camera
	discoveries := 0
	onDiscovery := func(DiscoveryResult) { discoveries++ }
	conn, _, err := connectCamera(ctx, "127.0.0.1", sim.Host(), &cached, onDiscovery)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	sim.DropDiscoveryReplies(true)
	conn, _, err = connectCamera(ctx, "127.0.0.1", sim.Host(), &cached, onDiscovery)
	if err != nil {
		t.Fatalf("reconnect with cached endpoint: %v", err)
	}
	_ = conn.Close()
	if discoveries != 1 || sim.State().Logins != 2 {
		t.Fatalf("discoveries = %d, logins = %d; want one discovery and two logins",
			discoveries, sim.State().Logins)
	}
}

func TestReconnectRediscoveryAfterCachedAuthenticationRejection(t *testing.T) {
	sim := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
	ctx := simulatorContext(t, 5*time.Second)
	cached := camera{host: sim.Host(), port: sim.Port(), key: "obsolete"}
	discoveries := 0
	conn, _, err := connectCamera(ctx, "127.0.0.1", sim.Host(), &cached, func(DiscoveryResult) {
		discoveries++
	})
	if err != nil {
		t.Fatalf("rediscover after stale authentication: %v", err)
	}
	_ = conn.Close()
	if discoveries != 1 || cached.key != netvuetest.DefaultKey || sim.State().Logins != 2 {
		t.Fatalf("rediscovery did not replace the obsolete authenticated endpoint")
	}
}

func TestSupervisorRecoversAfterDisconnectWhenDiscoveryIsLost(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	sim := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup)})
	events := make(chan SessionEvent, 32)
	var logs bytes.Buffer
	output := RTSPOutput{Server: server, Path: "/sim"}
	output.Log = slog.New(slog.NewTextHandler(&logs, nil)).With("camera", "Porch", "stream", output.Path)
	stop := runContinuousObservedAsync(t, sim.Host(), output, func(event SessionEvent) {
		select {
		case events <- event:
		default:
		}
	})
	ctx := simulatorContext(t, 12*time.Second)
	if err := sim.Wait(ctx, "initial video", func(s netvuetest.Snapshot) bool {
		return s.Streaming == 1 && s.VideoFrames > 0
	}); err != nil {
		t.Fatal(err)
	}
	first := waitForPublication(t, server, output.Path, nil)
	sim.DropDiscoveryReplies(true)
	sim.Drop()
	if err := sim.Wait(ctx, "reconnected video", func(s netvuetest.Snapshot) bool {
		return s.Logins >= 2 && s.Streaming == 1
	}); err != nil {
		t.Fatal(err)
	}
	var firstFrame, failure, resumed bool
	for !resumed {
		select {
		case event := <-events:
			if !event.FrameAt.IsZero() {
				if failure {
					resumed = true
				} else {
					firstFrame = true
				}
			} else if event.Error != "" && firstFrame {
				failure = true
			}
		case <-ctx.Done():
			t.Fatalf("missing media recovery events: first=%v failure=%v resumed=%v", firstFrame, failure, resumed)
		}
	}
	if current := server.path(output.Path); current == nil || current.stream != first {
		t.Fatal("the RTSP path was published again after a recoverable failure")
	}
	stop()
	// The retry message goes through the session's logger, which names the camera.
	if !strings.Contains(logs.String(), `msg="Camera session will retry" camera=Porch stream=/sim error=`) {
		t.Fatalf("retry message without the session's camera and stream:\n%s", logs.String())
	}
}

func TestSupervisorRediscoveriesAfterCameraRestartChangesPort(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	output := RTSPOutput{Server: server, Path: "/sim"}
	host := netvuetest.AllocHost(simulatorGroup)
	first := netvuetest.Start(t, netvuetest.Options{Host: host})
	firstPort := first.Port()
	reserved, err := net.Listen("tcp4", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	newPort := reserved.Addr().(*net.TCPAddr).Port
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	discoveries := make(chan DiscoveryResult, 4)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- RunContinuousObserved(ctx, "127.0.0.1", host, output, nil,
			func(result DiscoveryResult) { discoveries <- result }, nil, QualityAuto)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("supervisor stopped: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("supervisor did not stop")
		}
	})
	published := waitForPublication(t, server, output.Path, nil)
	first.Close()
	second := netvuetest.Start(t, netvuetest.Options{Host: host, TCPPort: newPort})
	restartCtx := simulatorContext(t, 12*time.Second)
	if err := second.Wait(restartCtx, "video after restart", func(state netvuetest.Snapshot) bool {
		return state.Logins > 0 && state.Streaming > 0
	}); err != nil {
		t.Fatal(err)
	}
	if current := server.path(output.Path); current == nil || current.stream != published {
		t.Fatal("the RTSP path was published again after the camera restart")
	}
	if got := <-discoveries; got.ConnectionPort != firstPort {
		t.Fatalf("initial discovery port = %d, want %d", got.ConnectionPort, firstPort)
	}
	select {
	case got := <-discoveries:
		if got.ConnectionPort != second.Port() {
			t.Fatalf("rediscovery port = %d, want %d", got.ConnectionPort, second.Port())
		}
	case <-time.After(time.Second):
		t.Fatal("camera restart did not trigger rediscovery")
	}
}

// timedRTSPReader records the arrival time and RTP timestamp of every packet.
type timedRTSPReader struct {
	mu    sync.Mutex
	video []timedPacket
	audio []timedPacket
	done  chan error
}

type timedPacket struct {
	at        time.Time
	timestamp uint32
}

func readTimedRTSP(t *testing.T, rawURL string) *timedRTSPReader {
	t.Helper()
	u, err := base.ParseURL(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	protocol := gortsplib.ProtocolTCP
	client := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &protocol}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	desc, _, err := client.Describe(u)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetupAll(desc.BaseURL, desc.Medias); err != nil {
		t.Fatal(err)
	}
	reader := &timedRTSPReader{done: make(chan error, 1)}
	client.OnPacketRTPAny(func(media *description.Media, _ format.Format, packet *rtp.Packet) {
		reader.mu.Lock()
		defer reader.mu.Unlock()
		received := timedPacket{at: time.Now(), timestamp: packet.Timestamp}
		if media.Type == description.MediaTypeVideo {
			reader.video = append(reader.video, received)
		} else {
			reader.audio = append(reader.audio, received)
		}
	})
	if _, err := client.Play(nil); err != nil {
		t.Fatal(err)
	}
	go func() { reader.done <- client.Wait() }()
	return reader
}

func (reader *timedRTSPReader) videoPackets() []timedPacket {
	reader.mu.Lock()
	defer reader.mu.Unlock()
	return append([]timedPacket(nil), reader.video...)
}

// waitVideo waits for at least count video packets, failing if the reader stops.
func (reader *timedRTSPReader) waitVideo(t *testing.T, ctx context.Context, count int) {
	t.Helper()
	for len(reader.videoPackets()) < count {
		select {
		case err := <-reader.done:
			t.Fatalf("RTSP reader disconnected: %v", err)
		case <-ctx.Done():
			t.Fatalf("RTSP reader got %d of %d video packets", len(reader.videoPackets()), count)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// checkMonotonic fails if an RTP timestamp goes back within one media.
func checkMonotonic(t *testing.T, media string, packets []timedPacket) {
	t.Helper()
	for i := 1; i < len(packets); i++ {
		if int32(packets[i].timestamp-packets[i-1].timestamp) < 0 {
			t.Fatalf("%s RTP timestamp went back at packet %d: %d after %d",
				media, i, packets[i].timestamp, packets[i-1].timestamp)
		}
	}
}

// A recoverable reconnection keeps the RTSP path published: its readers, such
// as Frigate's FFmpeg, see a pause instead of EOF then 404 (#96).
func TestSupervisorKeepsReadersAcrossReconnects(t *testing.T) {
	server, address := startTestRTSPServer(t)
	output := RTSPOutput{Server: server, Path: "/sim"}
	url := address + output.Path
	camera := netvuetest.Start(t, netvuetest.Options{
		Host: netvuetest.AllocHost(simulatorGroup), Audio: true,
		Video: netvuetest.SolidH264(160, 96, 255, 0, 0, 10),
	})
	runContinuousAsync(t, camera.Host(), output)
	ctx := simulatorContext(t, 60*time.Second)
	published := waitForPublication(t, server, output.Path, nil)
	reader := readTimedRTSP(t, url)
	reader.waitVideo(t, ctx, 5)

	reconnect := func(what string, change func()) {
		t.Helper()
		before := camera.State()
		from := len(reader.videoPackets())
		camera.Drop()
		if change != nil {
			change()
		}
		if err := camera.Wait(ctx, what, func(s netvuetest.Snapshot) bool {
			return s.LiveRequests > before.LiveRequests && s.Streaming == 1
		}); err != nil {
			t.Fatal(err)
		}
		reader.waitVideo(t, ctx, from+5)
		if current := server.path(output.Path); current == nil || current.stream != published {
			t.Fatalf("%s: the RTSP path was published again", what)
		}
		// The longest silence is the reconnection: the video clock covers it,
		// so that players timing by RTP do not squeeze the pause.
		packets := reader.videoPackets()[max(from-1, 0):]
		var gap time.Duration
		var advance int32
		for i := 1; i < len(packets); i++ {
			if pause := packets[i].at.Sub(packets[i-1].at); pause > gap {
				gap, advance = pause, int32(packets[i].timestamp-packets[i-1].timestamp)
			}
		}
		if clock := time.Duration(advance) * time.Second / 90_000; clock < gap/2 {
			t.Fatalf("%s: RTP clock advanced %v over a pause of %v", what, clock, gap)
		}
	}
	reconnect("reconnection", nil)
	// A new resolution in the next session keeps the path too: its SPS comes in
	// band, and new readers get it in the description.
	reconnect("reconnection with a new resolution", func() {
		camera.SetVideo(netvuetest.SolidH264(320, 192, 0, 0, 255, 10))
	})
	later, err := readTestRTSP(t, url, false)
	if err != nil {
		t.Fatal(err)
	}
	var sps h264.SPS
	for _, media := range later.desc.Medias {
		if h264Format, ok := media.Formats[0].(*format.H264); ok {
			if err := sps.Unmarshal(h264Format.SPS); err != nil {
				t.Fatal(err)
			}
		}
	}
	if sps.Width() != 320 || sps.Height() != 192 {
		t.Fatalf("description after the new resolution = %dx%d, want 320x192", sps.Width(), sps.Height())
	}

	checkMonotonic(t, "video", reader.videoPackets())
	reader.mu.Lock()
	audio := append([]timedPacket(nil), reader.audio...)
	reader.mu.Unlock()
	if len(audio) == 0 {
		t.Fatal("RTSP reader got no audio")
	}
	checkMonotonic(t, "audio", audio)
	select {
	case err := <-reader.done:
		t.Fatalf("RTSP reader disconnected: %v", err)
	default:
	}

	// A session without an image closes the path, as for a camera that is away.
	if err := camera.FailNext("live", "sessions-limit"); err != nil {
		t.Fatal(err)
	}
	camera.Drop()
	select {
	case <-reader.done:
	case <-ctx.Done():
		t.Fatal("the RTSP reader stayed connected after a session without an image")
	}
	if server.path(output.Path) != nil {
		t.Fatal("the RTSP path stayed published after a session without an image")
	}
}

// Separate FFmpeg readers check reconnect and resolution changes.
func TestSimulatorPublishesDecodableAudioVideoAcrossReconnects(t *testing.T) {
	ffmpeg := netvuetest.Executable(t, "NETVUE_TEST_FFMPEG", "ffmpeg")
	server, address := startTestRTSPServer(t)
	output := RTSPOutput{Server: server, Path: "/sim"}
	url := address + output.Path

	tone, err := netvuetest.ToneADTS(ffmpeg, 8000, 440, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	camera := netvuetest.Start(t, netvuetest.Options{
		Host: netvuetest.AllocHost(simulatorGroup), Audio: true, AudioFrames: tone,
		Video: netvuetest.SolidH264(160, 96, 255, 0, 0, 10),
	})
	stop := runContinuousAsync(t, camera.Host(), output)

	ctx := simulatorContext(t, 60*time.Second)
	streaming := func(s netvuetest.Snapshot) bool { return s.Streaming == 1 && s.VideoFrames >= 5 }
	if err := camera.Wait(ctx, "first stream", streaming); err != nil {
		t.Fatal(err)
	}
	if s := camera.State(); s.Logins < 1 || s.LiveRequests < 1 {
		t.Fatalf("camera did not authenticate and receive a LIVE request: %+v", s)
	}
	waitForVideo(t, ffmpeg, url, 160, 96, true)
	if peak := captureAudioPeak(t, ffmpeg, url); peak < 1000 {
		t.Fatalf("decoded audio is silent (peak %d)", peak)
	}

	// Dropped connection: the supervisor reconnects and publishing resumes,
	// without stopping a reader with the options of Frigate's FFmpeg (#96).
	followCtx, stopFollowing := context.WithCancel(ctx)
	defer stopFollowing()
	follower, err := netvuetest.FollowVideo(followCtx, ffmpeg, url)
	if err != nil {
		t.Fatal(err)
	}
	waitFrames := func(count int64, what string) {
		t.Helper()
		for follower.Frames() < count {
			select {
			case err := <-follower.Done():
				t.Fatalf("%s: %v", what, err)
			case <-ctx.Done():
				t.Fatalf("%s: %d of %d frames", what, follower.Frames(), count)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	waitFrames(5, "FFmpeg reader before the reconnection")
	before := camera.State()
	atDrop := follower.Frames()
	camera.Drop()
	if err := camera.Wait(ctx, "reconnection", func(s netvuetest.Snapshot) bool {
		return s.LiveRequests > before.LiveRequests && s.Streaming == 1
	}); err != nil {
		t.Fatal(err)
	}
	// At EOF, FFmpeg still drains the frames its decoder holds (about ten with
	// eight threads): only frames beyond those prove that it stayed connected.
	waitFrames(atDrop+10, "FFmpeg reader after the reconnection")
	waitFrames(follower.Frames()+10, "FFmpeg reader after the reconnection")
	stopFollowing()
	waitForVideo(t, ffmpeg, url, 160, 96, true)

	// Resolution change without restarting the reader's source URL.
	camera.SetVideo(netvuetest.SolidH264(320, 192, 0, 0, 255, 10))
	waitForVideo(t, ffmpeg, url, 320, 192, false)

	stop()
	if err := camera.Wait(ctx, "cleanup", func(s netvuetest.Snapshot) bool { return s.Connections == 0 && s.Streaming == 0 }); err != nil {
		t.Fatalf("camera connection leaked after stop: %v", err)
	}
}
