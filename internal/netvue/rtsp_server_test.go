package netvue

import (
	"bufio"
	"encoding/base64"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"
)

var (
	testIDR    = []byte{0, 0, 0, 1, 0x67, 0x42, 0, 0x1e, 0xf4, 0x21, 0x32, 0, 0, 0, 1, 0x68, 0xc0, 0, 0, 0, 1, 0x65, 0x80}
	testPFrame = []byte{0, 0, 0, 1, 0x41, 0x80}
)

// startTestRTSPServer serves on an ephemeral loopback port and returns the
// server and its rtsp://host:port prefix.
func startTestRTSPServer(t *testing.T) (*RTSPServer, string) {
	t.Helper()
	server, err := ListenRTSP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	return server, "rtsp://" + server.server.NetListener().Addr().String()
}

func publishTestStream(t *testing.T, output RTSPOutput) *videoPublisher {
	t.Helper()
	publisher := newVideoPublisher(output)
	t.Cleanup(publisher.Close)
	if _, err := publisher.Push(testIDR, 0); err != nil {
		t.Fatal(err)
	}
	return publisher
}

type testRTSPReader struct {
	client  *gortsplib.Client
	desc    *description.Session
	packets chan *rtp.Packet
	done    chan error
}

// readTestRTSP describes, sets up every offered media and plays rawURL.
func readTestRTSP(t *testing.T, rawURL string, backchannel bool) (*testRTSPReader, error) {
	t.Helper()
	u, err := base.ParseURL(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	protocol := gortsplib.ProtocolTCP
	client := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &protocol, RequestBackChannels: backchannel}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	desc, _, err := client.Describe(u)
	if err != nil {
		return nil, err
	}
	if err := client.SetupAll(desc.BaseURL, desc.Medias); err != nil {
		t.Fatal(err)
	}
	reader := &testRTSPReader{client: client, desc: desc, packets: make(chan *rtp.Packet, 256), done: make(chan error, 1)}
	client.OnPacketRTPAny(func(media *description.Media, _ format.Format, packet *rtp.Packet) {
		if media.Type == description.MediaTypeVideo {
			select {
			case reader.packets <- packet.Clone():
			default:
			}
		}
	})
	if _, err := client.Play(nil); err != nil {
		t.Fatal(err)
	}
	go func() { reader.done <- client.Wait() }()
	return reader, nil
}

func (reader *testRTSPReader) backchannel() *description.Media {
	for _, media := range reader.desc.Medias {
		if media.IsBackChannel {
			return media
		}
	}
	return nil
}

func (reader *testRTSPReader) expectVideo(t *testing.T) {
	t.Helper()
	select {
	case <-reader.packets:
	case err := <-reader.done:
		t.Fatalf("reader stopped: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("reader received no video")
	}
}

func requireRTSPStatus(t *testing.T, err error, want base.StatusCode) {
	t.Helper()
	var status liberrors.ErrClientBadStatusCode
	if !errors.As(err, &status) || status.Code != want {
		t.Fatalf("RTSP error = %v, want status %d", err, want)
	}
}

// gortsplib stops the whole server at the first Accept error.
func TestRTSPServerWaitReturnsWhenAcceptFails(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	stopped := make(chan error, 1)
	go func() { stopped <- server.Wait() }()
	_ = server.server.NetListener().Close()
	select {
	case err := <-stopped:
		if err == nil {
			t.Fatal("Wait() = nil after an Accept error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait() did not return after an Accept error")
	}
}

// setRTSPNotFoundDelay changes the delay of the 404 for one test.
func setRTSPNotFoundDelay(t *testing.T, delay time.Duration) {
	saved := rtspNotFoundDelay
	rtspNotFoundDelay = delay
	t.Cleanup(func() { rtspNotFoundDelay = saved })
}

func TestRTSPServerDescribeOfUnpublishedPathIsNotFound(t *testing.T) {
	setRTSPNotFoundDelay(t, 0)
	server, address := startTestRTSPServer(t)
	publisher := publishTestStream(t, RTSPOutput{Server: server, Path: "/camera"})
	_, err := readTestRTSP(t, address+"/other", false)
	requireRTSPStatus(t, err, base.StatusNotFound)
	if _, err := readTestRTSP(t, address+"/camera", false); err != nil {
		t.Fatalf("published path: %v", err)
	}
	publisher.Close()
	_, err = readTestRTSP(t, address+"/camera", false)
	requireRTSPStatus(t, err, base.StatusNotFound)
}

func TestRTSPServerServesAnAliasUntilUnpublished(t *testing.T) {
	setRTSPNotFoundDelay(t, 0)
	server, address := startTestRTSPServer(t)
	publisher := publishTestStream(t, RTSPOutput{Server: server, Path: "/camera", Alias: "/camera_sd"})
	for _, path := range []string{"/camera", "/camera_sd"} {
		if _, err := readTestRTSP(t, address+path, false); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	// The alias is taken: another stream cannot be published there.
	second := newVideoPublisher(RTSPOutput{Server: server, Path: "/camera_sd"})
	defer second.Close()
	if _, err := second.Push(testIDR, 0); !errors.Is(err, ErrVideoFatal) {
		t.Fatalf("publish on a taken alias: %v", err)
	}
	publisher.Close()
	for _, path := range []string{"/camera", "/camera_sd"} {
		_, err := readTestRTSP(t, address+path, false)
		requireRTSPStatus(t, err, base.StatusNotFound)
	}
}

func TestRTSPServerRejectsPublishers(t *testing.T) {
	_, address := startTestRTSPServer(t)
	u, err := base.ParseURL(address + "/camera")
	if err != nil {
		t.Fatal(err)
	}
	protocol := gortsplib.ProtocolTCP
	client := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &protocol}
	desc := &description.Session{Medias: []*description.Media{{
		Type: description.MediaTypeVideo, Formats: []format.Format{&format.H264{PayloadTyp: 96, PacketizationMode: 1}},
	}}}
	err = client.StartRecording(u.String(), desc)
	if err == nil {
		client.Close()
		t.Fatal("the bridge accepted an RTSP publisher")
	}
}

func TestRTSPServerRejectsAlreadyPublishedPath(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	publishTestStream(t, RTSPOutput{Server: server, Path: "/camera"})
	second := newVideoPublisher(RTSPOutput{Server: server, Path: "/camera"})
	defer second.Close()
	_, err := second.Push(testIDR, 0)
	if !errors.Is(err, ErrVideoFatal) || retryableSessionError(err) {
		t.Fatalf("second publisher error = %v, want a fatal error", err)
	}
}

// Two readers at once, and a publication restart (audio format change)
// disconnects them so that they describe the new stream.
func TestRTSPServerServesTwoReadersAndRestarts(t *testing.T) {
	server, address := startTestRTSPServer(t)
	publisher := publishTestStream(t, RTSPOutput{Server: server, Path: "/camera"})
	readers := make([]*testRTSPReader, 2)
	for i := range readers {
		reader, err := readTestRTSP(t, address+"/camera", false)
		if err != nil {
			t.Fatal(err)
		}
		readers[i] = reader
	}
	if _, err := publisher.Push(testPFrame, 100); err != nil {
		t.Fatal(err)
	}
	for _, reader := range readers {
		reader.expectVideo(t)
	}

	au := &mpeg4audio.ADTSPacket{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 8000, ChannelConfig: 1, AU: []byte{1, 2, 3}}
	audio, err := (mpeg4audio.ADTSPackets{au}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := publisher.PushAudio(audioFrame{timestamp: 100, payload: audio}, &audioParameters{sampleRate: 8000, channels: 1}); err != nil {
		t.Fatal(err)
	}
	for _, reader := range readers {
		select {
		case <-reader.done:
		case <-time.After(2 * time.Second):
			t.Fatal("restarted publication kept its old readers")
		}
	}
	if _, err := publisher.Push(testIDR, 200); err != nil || publisher.Generation() != 2 {
		t.Fatalf("restart: generation %d, error %v", publisher.Generation(), err)
	}
	reader, err := readTestRTSP(t, address+"/camera", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(reader.desc.Medias) != 2 {
		t.Fatalf("restarted stream has %d medias, want video and audio", len(reader.desc.Medias))
	}
}

type testBackchannelPacket struct {
	speaker any
	packet  *rtp.Packet
}

func TestRTSPServerBackchannel(t *testing.T) {
	server, address := startTestRTSPServer(t)
	received := make(chan testBackchannelPacket, 8)
	main := publishTestStream(t, RTSPOutput{Server: server, Path: "/camera", Backchannel: func(speaker any, packet *rtp.Packet) {
		received <- testBackchannelPacket{speaker, packet.Clone()}
	}})
	publishTestStream(t, RTSPOutput{Server: server, Path: "/camera_sd"})

	// Without camera audio there is no talkback, so no backchannel either.
	silent, err := readTestRTSP(t, address+"/camera", true)
	if err != nil {
		t.Fatal(err)
	}
	if silent.backchannel() != nil {
		t.Fatal("a stream without camera audio offers a backchannel")
	}
	au := &mpeg4audio.ADTSPacket{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 8000, ChannelConfig: 1, AU: []byte{1, 2, 3}}
	audio, err := (mpeg4audio.ADTSPackets{au}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := main.PushAudio(audioFrame{timestamp: 100, payload: audio}, &audioParameters{sampleRate: 8000, channels: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := main.Push(testIDR, 200); err != nil {
		t.Fatal(err)
	}

	// The backchannel is offered only to readers that require it.
	plain, err := readTestRTSP(t, address+"/camera", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.desc.Medias) != 2 || plain.backchannel() != nil {
		t.Fatalf("plain reader medias = %d, want video and audio", len(plain.desc.Medias))
	}
	sub, err := readTestRTSP(t, address+"/camera_sd", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.desc.Medias) != 1 || sub.backchannel() != nil {
		t.Fatal("the sub-stream offers a backchannel")
	}

	speak := func(reader *testRTSPReader, sequence uint16) {
		t.Helper()
		media := reader.backchannel()
		if media == nil {
			t.Fatal("no backchannel offered")
		}
		opus, ok := media.Formats[0].(*format.Opus)
		if !ok || opus.ChannelCount != 2 || opus.PayloadTyp != 111 {
			t.Fatalf("backchannel format = %#v, want Opus/48000/2", media.Formats[0])
		}
		err := reader.client.WritePacketRTP(media, &rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 111, SequenceNumber: sequence, Timestamp: 960 * uint32(sequence), SSRC: 1},
			Payload: []byte{0xfc, 0xff, 0xfe},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	receive := func() testBackchannelPacket {
		t.Helper()
		select {
		case packet := <-received:
			return packet
		case <-time.After(2 * time.Second):
			t.Fatal("backchannel packet not received")
			return testBackchannelPacket{}
		}
	}
	first, err := readTestRTSP(t, address+"/camera", true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := readTestRTSP(t, address+"/camera", true)
	if err != nil {
		t.Fatal(err)
	}
	speak(first, 1)
	one := receive()
	speak(second, 2)
	two := receive()
	if one.speaker == nil || one.speaker == two.speaker {
		t.Fatal("backchannel speakers are not told apart")
	}
	if one.packet.SequenceNumber != 1 || two.packet.SequenceNumber != 2 ||
		string(one.packet.Payload) != "\xfc\xff\xfe" {
		t.Fatal("backchannel packet altered")
	}
}

func TestRTSPServerAsksReadersOffTheLoopbackForCredentials(t *testing.T) {
	server, address := startTestRTSPServer(t)
	publishTestStream(t, RTSPOutput{Server: server, Path: "/camera", Backchannel: func(any, *rtp.Packet) {}})
	server.RequireCredentials("netvue", "reader-secret")
	host := strings.TrimPrefix(address, "rtsp://")
	// Loopback readers, like a Frigate on the same host, need none.
	if _, err := readTestRTSP(t, address+"/camera", true); err != nil {
		t.Fatalf("loopback reader: %v", err)
	}
	server.mu.Lock()
	server.trustLoopback = false // as a reader on another host
	server.mu.Unlock()
	_, err := readTestRTSP(t, address+"/camera", false)
	requireRTSPStatus(t, err, base.StatusUnauthorized)
	if _, err := readTestRTSP(t, "rtsp://netvue:wrong@"+host+"/camera", false); err == nil {
		t.Fatal("wrong credentials accepted")
	}
	// The microphone's backchannel works with the credentials.
	if _, err := readTestRTSP(t, "rtsp://netvue:reader-secret@"+host+"/camera", true); err != nil {
		t.Fatalf("reader with credentials: %v", err)
	}
}

// A reader can skip DESCRIBE: SETUP and PLAY ask for the credentials too.
func TestRTSPSetupAndPlayNeedCredentials(t *testing.T) {
	server, address := startTestRTSPServer(t)
	publishTestStream(t, RTSPOutput{Server: server, Path: "/camera"})
	server.RequireCredentials("netvue", "reader-secret")
	server.mu.Lock()
	server.trustLoopback = false // as a reader on another host
	server.mu.Unlock()
	const transport = "RTP/AVP/TCP;unicast;interleaved=0-1"
	response, err := dialRawRTSP(t, address).do(t, base.Setup, address+"/camera/trackID=0", transport)
	if err != nil || response.StatusCode != base.StatusUnauthorized {
		t.Fatalf("SETUP without credentials = %v, %v; want 401", response, err)
	}
	client := dialRawRTSP(t, address)
	client.authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte("netvue:reader-secret"))
	if response, err := client.do(t, base.Setup, address+"/camera/trackID=0", transport); err != nil || response.StatusCode != base.StatusOK {
		t.Fatalf("SETUP with credentials = %v, %v", response, err)
	}
	client.authorization = ""
	if response, err := client.do(t, base.Play, address+"/camera/", ""); err != nil || response.StatusCode != base.StatusUnauthorized {
		t.Fatalf("PLAY without credentials = %v, %v; want 401", response, err)
	}
}

// Only a reader on this host is trusted, never one on the network.
func TestRTSPServerTrustsOnlyLoopbackReaders(t *testing.T) {
	for _, test := range []struct {
		address net.Addr
		want    bool
	}{
		{address: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}, want: true},
		{address: &net.TCPAddr{IP: net.IPv6loopback, Port: 50000}, want: true},
		{address: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 20), Port: 50000}},
		{address: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}},
	} {
		if got := loopbackReader(test.address); got != test.want {
			t.Errorf("loopbackReader(%v %v) = %t, want %t", test.address.Network(), test.address, got, test.want)
		}
	}
}

// rawRTSPClient sends requests one by one, like go2rtc, to replay a sequence
// that the gortsplib client refuses to send.
type rawRTSPClient struct {
	conn          net.Conn
	reader        *bufio.Reader
	cseq          int
	session       string
	authorization string
}

func dialRawRTSP(t *testing.T, address string) *rawRTSPClient {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(address, "rtsp://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &rawRTSPClient{conn: conn, reader: bufio.NewReader(conn)}
}

func (client *rawRTSPClient) do(t *testing.T, method base.Method, rawURL, transport string) (*base.Response, error) {
	t.Helper()
	u, err := base.ParseURL(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	client.cseq++
	header := base.Header{
		"CSeq":    base.HeaderValue{strconv.Itoa(client.cseq)},
		"Require": base.HeaderValue{"www.onvif.org/ver20/backchannel"},
	}
	if transport != "" {
		header["Transport"] = base.HeaderValue{transport}
	}
	if client.session != "" {
		header["Session"] = base.HeaderValue{client.session}
	}
	if client.authorization != "" {
		header["Authorization"] = base.HeaderValue{client.authorization}
	}
	request, err := base.Request{Method: method, URL: u, Header: header}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	_ = client.conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.conn.Write(request); err != nil {
		return nil, err
	}
	var response base.Response
	if err := response.Unmarshal(client.reader); err != nil {
		return nil, err
	}
	if session, ok := response.Header["Session"]; ok {
		client.session, _, _ = strings.Cut(session[0], ";")
	}
	return &response, nil
}

// D1: go2rtc 1.10 sets up the backchannel twice in one session once three
// backchannel clients of its own came and went. gortsplib answers 400 and
// closes the connection, and go2rtc reconnects without delay, 400 to 860
// times a second on a test bench, until it restarts. The 400 waits before it
// is sent; the other requests and clients do not.
func TestRTSPServerDelaysABadRequest(t *testing.T) {
	saved := rtspBadRequestDelay
	rtspBadRequestDelay = 300 * time.Millisecond
	t.Cleanup(func() { rtspBadRequestDelay = saved })
	server, address := startTestRTSPServer(t)
	main := publishTestStream(t, RTSPOutput{Server: server, Path: "/camera", Backchannel: func(any, *rtp.Packet) {}})
	au := &mpeg4audio.ADTSPacket{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 8000, ChannelConfig: 1, AU: []byte{1, 2, 3}}
	audio, err := (mpeg4audio.ADTSPackets{au}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := main.PushAudio(audioFrame{timestamp: 100, payload: audio}, &audioParameters{sampleRate: 8000, channels: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := main.Push(testIDR, 200); err != nil {
		t.Fatal(err)
	}

	// The sequence of go2rtc 1.10, from a trace of its loop.
	client := dialRawRTSP(t, address)
	for _, step := range []struct {
		method    base.Method
		path      string
		transport string
		want      base.StatusCode
	}{
		{base.Describe, "/camera", "", base.StatusOK},
		{base.Setup, "/camera/trackID=0", "RTP/AVP/TCP;unicast;interleaved=0-1", base.StatusOK},
		{base.Setup, "/camera/trackID=1", "RTP/AVP/TCP;unicast;interleaved=2-3", base.StatusOK},
		{base.Setup, "/camera/trackID=2", "RTP/AVP/TCP;unicast;interleaved=4-5", base.StatusOK},
		{base.Setup, "/camera/trackID=2", "RTP/AVP/TCP;unicast;interleaved=4-5", base.StatusBadRequest},
	} {
		start := time.Now()
		response, err := client.do(t, step.method, address+step.path, step.transport)
		if err != nil || response.StatusCode != step.want {
			t.Fatalf("%s %s = %v, %v; want %d", step.method, step.path, response, err, step.want)
		}
		elapsed := time.Since(start)
		if step.want == base.StatusBadRequest && elapsed < rtspBadRequestDelay {
			t.Fatalf("400 answered in %v, want %v", elapsed, rtspBadRequestDelay)
		}
		if step.want == base.StatusOK && elapsed >= rtspBadRequestDelay {
			t.Fatalf("%s %s waited %v", step.method, step.path, elapsed)
		}
	}
	if _, err := client.do(t, base.Play, address+"/camera/", ""); err == nil {
		t.Fatal("the connection stays open after the refused SETUP")
	}
	start := time.Now()
	if response, err := dialRawRTSP(t, address).do(t, base.Describe, address+"/camera", ""); err != nil || response.StatusCode != base.StatusOK {
		t.Fatalf("DESCRIBE after the refusal = %v, %v", response, err)
	}
	if elapsed := time.Since(start); elapsed >= rtspBadRequestDelay {
		t.Fatalf("the next connection waited %v", elapsed)
	}
}

// While a camera reconnects, its path is not published. Frigate's
// recording FFmpeg exits on the 404 and Frigate restarts it every second,
// logging each failure. The 404 waits; a published path does not.
func TestRTSPServerDelaysANotFound(t *testing.T) {
	setRTSPNotFoundDelay(t, 300*time.Millisecond)
	server, address := startTestRTSPServer(t)
	publishTestStream(t, RTSPOutput{Server: server, Path: "/camera"})
	client := dialRawRTSP(t, address)
	for _, step := range []struct {
		path string
		want base.StatusCode
	}{
		{"/reconnecting", base.StatusNotFound},
		{"/camera", base.StatusOK},
	} {
		start := time.Now()
		response, err := client.do(t, base.Describe, address+step.path, "")
		if err != nil || response.StatusCode != step.want {
			t.Fatalf("DESCRIBE %s = %v, %v; want %d", step.path, response, err, step.want)
		}
		if elapsed := time.Since(start); (elapsed >= rtspNotFoundDelay) != (step.want == base.StatusNotFound) {
			t.Fatalf("DESCRIBE %s answered %d after %v", step.path, step.want, elapsed)
		}
	}
}
