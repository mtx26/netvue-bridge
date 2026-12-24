package netvuetest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"testing"
	"time"
)

const testGroup = 201 // loopback 127.201.x.y; other packages use other groups

func within(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// dial connects directly to the simulator's TCP endpoint.
func dial(t *testing.T, c *Camera) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp4", net.JoinHostPort(c.Host(), strconv.Itoa(c.Port())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func send(t *testing.T, conn net.Conn, unit map[string]any) {
	t.Helper()
	if _, err := conn.Write(Command(unit)); err != nil {
		t.Fatal(err)
	}
}

func readUnit(t *testing.T, conn net.Conn) unit {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	flag, kind, body, err := ReadPacket(conn)
	if err != nil || flag != 0 || kind != kindCommand {
		t.Fatalf("read command: flag=%d kind=%d err=%v", flag, kind, err)
	}
	u, ok := firstUnit(body)
	if !ok {
		t.Fatalf("invalid command %q", body)
	}
	return u
}

func login(t *testing.T, conn net.Conn, key string) unit {
	t.Helper()
	send(t, conn, map[string]any{"Q": 1, "V": 1, "P": []any{key, 7, "localUser", "127.0.0.1", 1}})
	return readUnit(t, conn)
}

func liveRequest(audio bool) map[string]any {
	channels := [][]int{{1, 0}}
	if audio {
		channels = append(channels, []int{2, 0})
	}
	return map[string]any{"Q": 3, "V": 2, "P": []any{1, channels, []int64{1, 2}}}
}

func code(u unit) int {
	if u.C == nil {
		return -1
	}
	return *u.C
}

func TestDiscoveryLoginLiveAndMedia(t *testing.T) {
	frames := SolidH264(64, 64, 0, 0, 255, 3)
	c := Start(t, Options{Host: AllocHost(testGroup), Audio: true, Video: frames, FrameInterval: 10 * time.Millisecond})

	udp, err := net.Dial("udp4", net.JoinHostPort(c.Host(), "36868"))
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	if _, err := udp.Write(Command(map[string]any{"Q": 8, "V": 2, "P": []any{}})); err != nil {
		t.Fatal(err)
	}
	_ = udp.SetReadDeadline(time.Now().Add(5 * time.Second))
	buffer := make([]byte, 2048)
	n, err := udp.Read(buffer)
	if err != nil {
		t.Fatal(err)
	}
	var reply []struct {
		A, V, C int
		P       []json.RawMessage
	}
	if err := json.Unmarshal(buffer[headerSize:n], &reply); err != nil || len(reply) != 1 || reply[0].A != 8 || reply[0].V != 2 || len(reply[0].P) != 6 {
		t.Fatalf("discovery reply %q: %v", buffer[headerSize:n], err)
	}
	var announcedPort int
	_ = json.Unmarshal(reply[0].P[3], &announcedPort)
	if announcedPort != c.Port() {
		t.Fatalf("announced port %d, listening on %d", announcedPort, c.Port())
	}

	conn := dial(t, c)
	if ack := login(t, conn, DefaultKey); ack.A != 1 || code(ack) != 0 {
		t.Fatalf("login ack %+v", ack)
	}
	send(t, conn, liveRequest(true))
	if ack := readUnit(t, conn); ack.A != 3 || len(ack.P) != 2 {
		t.Fatalf("LIVE ack %+v", ack)
	}
	// Media: video flows at once, audio only after a direction request.
	var previous uint32
	for i := 0; i < 3; i++ {
		flag, kind, body, err := ReadPacket(conn)
		if err != nil || flag != 0 || kind != kindMedia || body[0]>>4 != 1 {
			t.Fatalf("expected video packet: %d %d %v", flag, kind, err)
		}
		pts := binary.LittleEndian.Uint32(body[1:5])
		if i > 0 && pts != previous+10 {
			t.Fatalf("video PTS step %d -> %d, want +10", previous, pts)
		}
		previous = pts
		if !bytes.Equal(body[5:], frames[i].Data) {
			t.Fatalf("frame %d differs from the fixture", i)
		}
	}
	send(t, conn, map[string]any{"Q": 5, "V": 1, "P": []int{1}})
	for sawAudio := false; !sawAudio; {
		_, _, body, err := ReadPacket(conn)
		if err != nil {
			t.Fatal(err)
		}
		if body[0]>>4 == 2 {
			sawAudio = true
		}
	}
	if s := c.State(); s.Logins != 1 || s.LiveRequests != 1 || len(s.Directions) != 1 {
		t.Fatalf("state %+v", s)
	}
}

func TestSetVideoPreservesMediaPTS(t *testing.T) {
	const interval = 20*time.Millisecond + 500*time.Microsecond
	const videoStep = uint32(interval / time.Millisecond)
	const audioStep = 128 // milliseconds per 1024 samples at 8 kHz
	initial := SolidH264(64, 64, 255, 0, 0, 2)
	replacement := SolidH264(96, 64, 0, 0, 255, 2)
	c := Start(t, Options{Host: AllocHost(testGroup), Video: initial, FrameInterval: interval, Audio: true})
	conn := dial(t, c)
	if ack := login(t, conn, DefaultKey); ack.A != 1 || code(ack) != 0 {
		t.Fatalf("login ack %+v", ack)
	}
	send(t, conn, liveRequest(true))
	if ack := readUnit(t, conn); ack.A != 3 || code(ack) != 0 || len(ack.P) != 2 {
		t.Fatalf("LIVE ack %+v", ack)
	}
	send(t, conn, map[string]any{"Q": 5, "V": 1, "P": []int{1}})

	var nextVideoPTS, nextAudioPTS uint32
	var videos, audios, newVideos int
	var switched, audioAfterChange bool
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for newVideos < 3 || !audioAfterChange {
		flag, kind, body, err := ReadPacket(conn)
		if err != nil || flag != 0 {
			t.Fatalf("read packet: flag=%d kind=%d err=%v", flag, kind, err)
		}
		if kind == kindCommand {
			if ack, ok := firstUnit(body); !ok || ack.A != 5 || code(ack) != 0 {
				t.Fatalf("audio direction ack %q", body)
			}
			continue
		}
		if kind != kindMedia || len(body) < 6 {
			t.Fatalf("unexpected packet: kind=%d length=%d", kind, len(body))
		}
		pts := binary.LittleEndian.Uint32(body[1:5])
		switch body[0] >> 4 {
		case 1:
			if videos == 0 {
				nextVideoPTS, nextAudioPTS = pts, pts
			}
			if pts != nextVideoPTS {
				t.Fatalf("video packet %d PTS = %d, want %d", videos, pts, nextVideoPTS)
			}
			nextVideoPTS += videoStep
			// Old frames can already be queued when SetVideo is called.
			if newVideos > 0 || (switched && !bytes.Equal(body[5:], initial[videos%len(initial)].Data)) {
				if !bytes.Equal(body[5:], replacement[newVideos%len(replacement)].Data) {
					t.Fatalf("replacement frame %d differs from fixture", newVideos)
				}
				newVideos++
			} else if !bytes.Equal(body[5:], initial[videos%len(initial)].Data) {
				t.Fatalf("initial frame %d differs from fixture", videos)
			}
			videos++
		case 2:
			if videos == 0 || pts != nextAudioPTS {
				t.Fatalf("audio packet %d PTS = %d, want %d after the video starts", audios, pts, nextAudioPTS)
			}
			nextAudioPTS += audioStep
			audios++
			audioAfterChange = newVideos > 0
		default:
			t.Fatalf("unexpected media header %#x", body[0])
		}
		if !switched && videos >= 2 && audios > 0 {
			c.SetVideo(replacement)
			switched = true
		}
	}
}

func TestRejectedLoginsAndWrongKey(t *testing.T) {
	c := Start(t, Options{Host: AllocHost(testGroup), RejectLogins: 1})
	first := dial(t, c)
	if ack := login(t, first, DefaultKey); ack.A != 1 || code(ack) != 5 {
		t.Fatalf("ack %+v", ack)
	}
	if _, _, _, err := ReadPacket(first); err == nil {
		t.Fatal("rejected login kept the connection open")
	}
	ctx := within(t)
	if err := c.Wait(ctx, "first connection closed", func(s Snapshot) bool { return s.Logins == 1 && s.Connections == 0 }); err != nil {
		t.Fatal(err)
	}
	wrong := dial(t, c)
	if ack := login(t, wrong, "other-key"); code(ack) != 5 {
		t.Fatalf("wrong key accepted: %+v", ack)
	}
	second := dial(t, c)
	if ack := login(t, second, DefaultKey); code(ack) != 0 {
		t.Fatalf("second login rejected: %+v", ack)
	}
	send(t, second, liveRequest(false))
	if ack := readUnit(t, second); ack.A != 3 {
		t.Fatalf("second login did not reach LIVE: %+v", ack)
	}
}

func TestFaultsDropAndVideoChange(t *testing.T) {
	c := Start(t, Options{Host: AllocHost(testGroup), FrameInterval: 5 * time.Millisecond})

	for _, stage := range []string{"login", "live", "media"} {
		for _, fault := range faultModes[stage] {
			if fault == "login-timeout" || fault == "stall" {
				continue // Timeout and cancellation behavior is not asserted in this test.
			}
			if err := c.FailNext(stage, fault); err != nil {
				t.Fatal(err)
			}
			if err := c.FailNext(stage, fault); err == nil {
				t.Fatal("second pending fault accepted")
			}
			conn := dial(t, c)
			send(t, conn, map[string]any{"Q": 1, "V": 1, "P": []any{DefaultKey, 7, "localUser", "127.0.0.1", 1}})
			if stage != "login" {
				readUnit(t, conn)
				send(t, conn, liveRequest(false))
			}
			// Some faults leave the connection open: wait for the fault itself.
			if err := c.Wait(within(t), "fault "+stage+"/"+fault, func(s Snapshot) bool { return s.LastFault[stage] == fault }); err != nil {
				t.Fatal(err)
			}
			_ = conn.Close()
		}
	}
	if err := c.FailNext("media", "nope"); err == nil {
		t.Fatal("unknown fault accepted")
	}

	conn := dial(t, c)
	login(t, conn, DefaultKey)
	send(t, conn, liveRequest(false))
	readUnit(t, conn)
	ctx := within(t)
	if err := c.Wait(ctx, "streaming", func(s Snapshot) bool { return s.Streaming == 1 && s.VideoFrames > 0 }); err != nil {
		t.Fatal(err)
	}
	c.SetVideo(SolidH264(96, 64, 255, 0, 0, 2))
	want := SolidH264(96, 64, 255, 0, 0, 1)[0].Data
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, _, body, err := ReadPacket(conn)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(body[5:], want) {
			break
		}
	}
	c.Drop()
	if err := c.Wait(ctx, "drop", func(s Snapshot) bool { return s.Connections == 0 && s.Streaming == 0 }); err != nil {
		t.Fatal(err)
	}
}

func TestTalkbackFramesAreRecorded(t *testing.T) {
	c := Start(t, Options{Host: AllocHost(testGroup), Audio: true})
	conn := dial(t, c)
	login(t, conn, DefaultKey)
	send(t, conn, liveRequest(true))
	readUnit(t, conn)
	send(t, conn, map[string]any{"Q": 5, "V": 1, "P": []int{3}})
	adts := SilentADTS(8000, 1, 2)
	for i, frame := range adts {
		body := append([]byte{0x20, byte(i), 0, 0, 0}, frame...)
		if _, err := conn.Write(Packet(kindMedia, 0, body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Wait(within(t), "talk frames", func(s Snapshot) bool { return s.TalkFrames == 2 }); err != nil {
		t.Fatal(err)
	}
	talk := c.Talk()
	if talk[1].PTS != 1 || !bytes.Equal(talk[0].Payload, adts[0]) {
		t.Fatalf("recorded talk frames %+v", talk)
	}
	if frames, rate, channels, err := SplitADTS(append(talk[0].Payload, talk[1].Payload...)); err != nil || len(frames) != 2 || rate != 8000 || channels != 1 {
		t.Fatalf("ADTS round trip: %v %d %d %d", err, len(frames), rate, channels)
	}
}

// The fixture is the base of every decode check, so verify it with an
// independent decoder.
func TestSolidH264DecodesWithFFmpeg(t *testing.T) {
	ffmpeg := Executable(t, "NETVUE_TEST_FFMPEG", "ffmpeg")
	for _, geometry := range [][2]int{{64, 64}, {96, 64}, {320, 192}} {
		for name, color := range map[string][3]byte{"red": {255, 0, 0}, "blue": {0, 0, 255}} {
			var stream bytes.Buffer
			for _, f := range SolidH264(geometry[0], geometry[1], color[0], color[1], color[2], 3) {
				stream.Write(f.Data)
			}
			command := exec.CommandContext(within(t), ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "h264", "-i", "pipe:0",
				"-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
			command.Stdin = &stream
			var stderr bytes.Buffer
			command.Stderr = &stderr
			output, err := command.Output()
			if err != nil {
				t.Fatalf("%dx%d %s: %v: %s", geometry[0], geometry[1], name, err, stderr.String())
			}
			size := geometry[0] * geometry[1] * 3
			if len(output) != 3*size {
				t.Fatalf("%dx%d %s decoded %d bytes, want 3 frames of %d", geometry[0], geometry[1], name, len(output), size)
			}
			p := output[:3]
			if (name == "red" && (p[0] < 235 || p[1] > 20 || p[2] > 20)) || (name == "blue" && (p[2] < 235 || p[0] > 20 || p[1] > 20)) {
				t.Fatalf("%dx%d %s decoded RGB=%v", geometry[0], geometry[1], name, p)
			}
		}
	}
}

func TestToneADTSDecodesWithFFmpeg(t *testing.T) {
	ffmpeg := Executable(t, "NETVUE_TEST_FFMPEG", "ffmpeg")
	frames, err := ToneADTS(ffmpeg, 8000, 440, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) < 7 {
		t.Fatalf("only %d frames", len(frames))
	}
	command := exec.CommandContext(within(t), ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "aac", "-i", "pipe:0",
		"-f", "s16le", "pipe:1")
	command.Stdin = bytes.NewReader(bytes.Join(frames, nil))
	output, err := command.Output()
	if err != nil || len(output) < 8000 {
		t.Fatalf("decode: %v, %d bytes", err, len(output))
	}
	var peak int16
	for i := 0; i+1 < len(output); i += 2 {
		if v := int16(binary.LittleEndian.Uint16(output[i:])); v > peak {
			peak = v
		}
	}
	if peak < 1000 {
		t.Fatalf("decoded tone is silent (peak %d)", peak)
	}
}

// discovered is whether the camera answers a discovery request sent to
// address within a short wait.
func discovered(t *testing.T, address string) bool {
	t.Helper()
	udp, err := net.Dial("udp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	if _, err := udp.Write(Command(map[string]any{"Q": 8, "V": 2, "P": []any{}})); err != nil {
		t.Fatal(err)
	}
	_ = udp.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err = udp.Read(make([]byte, 2048))
	return err == nil
}

func TestOfflineCameraAnswersNothing(t *testing.T) {
	c := Start(t, Options{Host: AllocHost(testGroup), FrameInterval: 10 * time.Millisecond})
	address := net.JoinHostPort(c.Host(), "36868")
	conn := dial(t, c)
	login(t, conn, DefaultKey)

	c.SetOffline(true)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, _, err := ReadPacket(conn); err == nil {
		t.Fatal("the session of a camera gone offline is still open")
	}
	if discovered(t, address) {
		t.Fatal("an offline camera answers discovery")
	}
	refused := dial(t, c)
	_ = refused.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := refused.Read(make([]byte, 1)); err == nil {
		t.Fatal("an offline camera accepts a connection")
	}

	c.SetOffline(false)
	if !discovered(t, address) {
		t.Fatal("the camera does not answer discovery once back")
	}
	if ack := login(t, dial(t, c), DefaultKey); code(ack) != 0 {
		t.Fatalf("login once back: %+v", ack)
	}
}

func TestOwnKeySubVideoAndAnnouncedChanges(t *testing.T) {
	main, sub := SolidH264(64, 64, 255, 0, 0, 3), SolidH264(64, 64, 0, 255, 0, 3)
	c := Start(t, Options{Host: AllocHost(testGroup), Key: "own-key", Video: main, SubVideo: sub,
		FrameInterval: 10 * time.Millisecond})
	if ack := login(t, dial(t, c), DefaultKey); code(ack) != 5 {
		t.Fatalf("login with the default key: %+v, want the refusal", ack)
	}
	first := func(quality int, want []Frame) {
		t.Helper()
		conn := dial(t, c)
		if ack := login(t, conn, "own-key"); code(ack) != 0 {
			t.Fatalf("login: %+v", ack)
		}
		send(t, conn, map[string]any{"Q": 3, "V": 2, "P": []any{1, [][]int{{1, quality}}, []int64{1, 2}}})
		readUnit(t, conn)
		_, _, body, err := ReadPacket(conn)
		if err != nil || !bytes.Equal(body[5:], want[0].Data) {
			t.Fatalf("quality %d: first frame is not the expected sequence's (%v)", quality, err)
		}
	}
	first(1, main)
	first(3, sub)
	c.SetSubVideo(main)
	first(3, main)

	// A broadcast request passed on is answered from the camera's socket,
	// with the firmware and network it has now.
	c.SetFirmware("2.0")
	c.SetWiFi("guests")
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	if !c.Discover(Command(map[string]any{"Q": 8, "V": 2, "P": []any{}}), socket.LocalAddr()) {
		t.Fatal("Discover reports a closed socket")
	}
	_ = socket.SetReadDeadline(time.Now().Add(5 * time.Second))
	buffer := make([]byte, 2048)
	n, remote, err := socket.ReadFrom(buffer)
	if err != nil || remote.(*net.UDPAddr).IP.String() != c.Host() ||
		!bytes.Contains(buffer[:n], []byte(`"2.0"`)) || !bytes.Contains(buffer[:n], []byte(`"guests"`)) {
		t.Fatalf("discovery answer %q from %v: %v", buffer[:n], remote, err)
	}
}

func TestSplitH264(t *testing.T) {
	aud := []byte{0, 0, 0, 1, 0x09, 0xf0}
	stream := slices.Concat(
		aud, []byte{0, 0, 0, 1, 0x67, 1, 2}, []byte{0, 0, 1, 0x68, 3}, []byte{0, 0, 0, 1, 0x65, 4, 5},
		aud, []byte{0, 0, 0, 1, 0x41, 6},
		aud, []byte{0, 0, 1, 0x41, 7, 0},
	)
	frames := SplitH264(stream)
	want := []Frame{
		{Data: []byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 3, 0, 0, 0, 1, 0x65, 4, 5}, Key: true},
		{Data: []byte{0, 0, 0, 1, 0x41, 6}},
		{Data: []byte{0, 0, 0, 1, 0x41, 7, 0}},
	}
	if len(frames) != len(want) {
		t.Fatalf("%d access units, want %d", len(frames), len(want))
	}
	for index := range want {
		if !bytes.Equal(frames[index].Data, want[index].Data) || frames[index].Key != want[index].Key {
			t.Errorf("access unit %d = %v key %v, want %v key %v", index, frames[index].Data, frames[index].Key,
				want[index].Data, want[index].Key)
		}
	}
	if frames := SplitH264([]byte{1, 2, 3}); len(frames) != 0 {
		t.Fatalf("no start code: %d access units", len(frames))
	}
}

func TestEncodeH264GivesACameraLikeLoop(t *testing.T) {
	ffmpeg := Executable(t, "NETVUE_TEST_FFMPEG_FULL", "ffmpeg")
	frames, err := EncodeH264(ffmpeg, "", "hflip,vflip", 320, 180, 10, 200, 4*time.Second)
	if err != nil {
		RequireIntegration(t, "FFmpeg with libx264: %v", err)
	}
	keys := 0
	for _, frame := range frames {
		if frame.Key {
			keys++
		}
	}
	// 4 s at 10 images per second, a key frame every 2 s.
	if len(frames) != 40 || keys != 2 || !frames[0].Key || !frames[20].Key {
		t.Fatalf("%d access units, %d key frames", len(frames), keys)
	}
	var stream bytes.Buffer
	for _, frame := range frames {
		stream.Write(frame.Data)
	}
	command := exec.CommandContext(within(t), ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "h264", "-i", "pipe:0",
		"-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
	command.Stdin = &stream
	output, err := command.Output()
	if err != nil || len(output) != 40*320*180*3 {
		t.Fatalf("decoded %d bytes, want 40 images of 320x180: %v", len(output), err)
	}
}

func TestLANDownCutsTheLocalNetworkOnce(t *testing.T) {
	c := Start(t, Options{Host: AllocHost(testGroup), FrameInterval: 10 * time.Millisecond})
	conn := dial(t, c)
	login(t, conn, DefaultKey)
	c.SetLANDown(true)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, _, err := ReadPacket(conn); err == nil {
		t.Fatal("the session of a camera cut from the local network is still open")
	}
	if discovered(t, net.JoinHostPort(c.Host(), "36868")) {
		t.Fatal("a camera cut from the local network answers discovery")
	}
	// A relay still reaches it, and telling it again that the network is
	// down does not end that session.
	relay := StartRelay(t, c)
	session, err := tls.Dial("tcp", relay.Address(), &tls.Config{RootCAs: relay.Roots, ServerName: "relay.test"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	body, _ := json.Marshal(map[string]any{"clientID": "test", "ticket": relay.Ticket(), "callType": 0})
	if _, err := session.Write(Packet(kindRelayLogin, 0, body)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []uint16{kindRelayLoginAck, kindRelayStarted} {
		_ = session.SetReadDeadline(time.Now().Add(5 * time.Second))
		header := make([]byte, headerSize)
		if _, err := io.ReadFull(session, header); err != nil || binary.LittleEndian.Uint16(header[14:]) != want {
			t.Fatalf("relay packet: kind %d, %v, want %d", binary.LittleEndian.Uint16(header[14:]), err, want)
		}
		if size := binary.LittleEndian.Uint32(header); size > 0 {
			_, _ = io.ReadFull(session, make([]byte, size))
		}
	}
	c.SetLANDown(true)
	if _, err := session.Write(Command(liveRequest(false))); err != nil {
		t.Fatal(err)
	}
	if ack := readUnit(t, session); ack.A != 3 {
		t.Fatalf("LIVE through the relay after a repeated cut: %+v", ack)
	}
	c.SetLANDown(false)
	if !discovered(t, net.JoinHostPort(c.Host(), "36868")) {
		t.Fatal("the camera does not answer discovery once back on the local network")
	}
}
