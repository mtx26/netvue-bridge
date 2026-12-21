package netvue

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

func TestParseAudioFrame(t *testing.T) {
	tests := []struct {
		name      string
		header    byte
		wantAudio bool
		wantPCM   bool
	}{
		{name: "AAC", header: 0x20, wantAudio: true},
		{name: "PCM", header: 0x22, wantAudio: true, wantPCM: true},
		{name: "video", header: 0x10},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := []byte{test.header, 0, 0, 0, 0, 1, 2}
			binary.LittleEndian.PutUint32(body[1:5], 0x12345678)
			frame, isAudio, err := parseAudioFrame(body)
			if err != nil {
				t.Fatal(err)
			}
			if isAudio != test.wantAudio {
				t.Fatalf("isAudio = %t, want %t", isAudio, test.wantAudio)
			}
			if isAudio && (frame.timestamp != 0x12345678 || frame.pcm != test.wantPCM ||
				!bytes.Equal(frame.payload, []byte{1, 2})) {
				t.Fatalf("unexpected frame: %+v", frame)
			}
		})
	}
	if _, _, err := parseAudioFrame([]byte{0x20, 0, 0, 0, 0}); !errors.Is(err, ErrAudioFrame) {
		t.Fatalf("truncated audio frame error = %v, want ErrAudioFrame", err)
	}
}

func TestParseAudioParameters(t *testing.T) {
	for _, test := range []struct {
		name       string
		raw        string
		want       *audioParameters
		wantErrors []error
	}{
		{
			name: "audio parameters after a non-audio channel",
			raw:  `[[0,1,1,[1,0]], [1,1,2,[16000,16,1]]]`,
			want: &audioParameters{sampleRate: 16000, sampleSize: 16, channels: 1},
		},
		{
			name: "observed mono LIVE parameters",
			raw:  `[[1,1,2,[8000,1,1]]]`,
			want: &audioParameters{sampleRate: 8000, sampleSize: 1, channels: 1},
		},
		{name: "null channel list", raw: `null`, wantErrors: []error{ErrProtocol}},
		{name: "invalid channel entry", raw: `[[1,1,2]]`, wantErrors: []error{ErrProtocol}},
		// Malformed audio parameters disable audio only, like unsupported ones.
		{name: "missing channel parameter", raw: `[[1,1,2,[16000,16]]]`, wantErrors: []error{ErrProtocol, ErrUnsupportedAudioParameters}},
		{name: "null sample size", raw: `[[1,1,2,[8000,null,1]]]`, wantErrors: []error{ErrProtocol, ErrUnsupportedAudioParameters}},
		{name: "non-integer sample rate", raw: `[[1,1,2,[8000.5,16,1]]]`, wantErrors: []error{ErrProtocol, ErrUnsupportedAudioParameters}},
		{name: "unsupported channel count", raw: `[[1,1,2,[16000,16,3]]]`, wantErrors: []error{ErrProtocol, ErrUnsupportedAudioParameters}},
		{
			name: "unsupported sample rate",
			raw:  `[[1,1,2,[96000,16,1]]]`,
			wantErrors: []error{
				ErrProtocol,
				ErrUnsupportedAudioParameters,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			parameters, err := parseAudioParameters(map[string]json.RawMessage{
				"P": json.RawMessage(test.raw),
			})
			if test.want != nil {
				if err != nil || parameters == nil || *parameters != *test.want {
					t.Fatalf("parameters=%+v error=%v, want %+v", parameters, err, *test.want)
				}
				return
			}
			for _, want := range test.wantErrors {
				if !errors.Is(err, want) {
					t.Fatalf("parseAudioParameters() error = %v, want errors.Is(_, %v)", err, want)
				}
			}
			// The other errors end the session: they concern every channel.
			audioOnly := slices.Contains(test.wantErrors, ErrUnsupportedAudioParameters)
			if errors.Is(err, ErrUnsupportedAudioParameters) != audioOnly {
				t.Fatalf("parseAudioParameters() error = %v, want audio-only %t", err, audioOnly)
			}
		})
	}
}

// newTestAudioTrack returns the track of frame with its RTP format.
func newTestAudioTrack(t *testing.T, frame audioFrame, parameters *audioParameters) (*audioTrack, mpeg4audio.ADTSPackets) {
	t.Helper()
	track, aac, err := newAudioTrack(frame, parameters)
	if err == nil {
		err = track.setFormat()
	}
	if err != nil {
		t.Fatal(err)
	}
	return &track, aac
}

func TestNewAACTrackParsesADTSAndCreatesRTPPackets(t *testing.T) {
	adts, err := (mpeg4audio.ADTSPackets{{
		Type:          mpeg4audio.ObjectTypeAACLC,
		SampleRate:    8000,
		ChannelConfig: 1,
		AU:            []byte{1, 2, 3},
	}}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	frame := audioFrame{payload: adts}
	parameters := &audioParameters{sampleRate: 8000, sampleSize: 1, channels: 1}
	track, aac := newTestAudioTrack(t, frame, parameters)
	audioFormat, ok := track.format.(*format.MPEG4Audio)
	if !ok || audioFormat.Config.SampleRate != 8000 || audioFormat.Config.ChannelConfig != 1 {
		t.Fatalf("unexpected AAC format: %#v", track.format)
	}
	encoder, err := audioFormat.CreateEncoder()
	if err != nil {
		t.Fatal(err)
	}
	packets, err := track.encode(frame, aac, encoder, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 1 || packets[0].packet.PayloadType != 97 {
		t.Fatalf("unexpected AAC RTP packets: %+v", packets)
	}
}

func TestAudioRTPClockDoesNotOverlapMultiAUPayload(t *testing.T) {
	au := &mpeg4audio.ADTSPacket{
		Type:          mpeg4audio.ObjectTypeAACLC,
		SampleRate:    8000,
		ChannelConfig: 1,
		AU:            []byte{1, 2, 3},
	}
	multi, err := (mpeg4audio.ADTSPackets{au, au}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	single, err := (mpeg4audio.ADTSPackets{au}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	track, multiAUs := newTestAudioTrack(t, audioFrame{payload: multi}, nil)
	encoder, err := track.format.(*format.MPEG4Audio).CreateEncoder()
	if err != nil {
		t.Fatal(err)
	}
	publisher := &videoPublisher{audioTrack: track, videoRTPStart: 90_000}
	publisher.clock.update(1000, videoSilenceTimeout)
	first, err := track.encode(audioFrame{payload: multi}, multiAUs, encoder, nil)
	if err != nil || len(first) != 2 {
		t.Fatalf("two-AU packetization: packets=%d err=%v", len(first), err)
	}
	publisher.timestampAudioPackets(1000, first)
	second, err := track.encode(audioFrame{payload: single}, mpeg4audio.ADTSPackets{au}, encoder, nil)
	if err != nil || len(second) != 1 {
		t.Fatalf("one-AU packetization: packets=%d err=%v", len(second), err)
	}
	publisher.timestampAudioPackets(1064, second)
	if delta := int32(second[0].packet.Timestamp -
		first[len(first)-1].packet.Timestamp); delta != 1024 {
		t.Fatalf("next AAC timestamp advances %d samples after previous AU, want 1024", delta)
	}
}

func TestAudioRTPClockHandlesFragmentsWrapAndSourceGap(t *testing.T) {
	au := &mpeg4audio.ADTSPacket{
		Type:          mpeg4audio.ObjectTypeAACLC,
		SampleRate:    8000,
		ChannelConfig: 1,
		AU:            make([]byte, 3000),
	}
	data, err := (mpeg4audio.ADTSPackets{au, au}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	frame := audioFrame{payload: data}
	track, aac := newTestAudioTrack(t, frame, nil)
	encoder, err := track.format.(*format.MPEG4Audio).CreateEncoder()
	if err != nil {
		t.Fatal(err)
	}
	packets, err := track.encode(frame, aac, encoder, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) <= 2 {
		t.Fatalf("expected fragmented AUs, got %d packets", len(packets))
	}
	publisher := &videoPublisher{audioTrack: track}
	publisher.clock.update(1000, videoSilenceTimeout)
	publisher.clock.elapsedMS = 536_870_900
	publisher.timestampAudioPackets(1000, packets)
	firstTimestamp := packets[0].packet.Timestamp
	for _, packet := range packets {
		if got := packet.packet.Timestamp - firstTimestamp; got != packet.sampleOffset {
			t.Fatalf("fragment RTP offset = %d, want %d", got, packet.sampleOffset)
		}
	}
	if packets[len(packets)-1].packet.Timestamp >= firstTimestamp {
		t.Fatal("test did not cross the RTP uint32 timestamp wrap")
	}
	next, err := track.encode(frame, aac, encoder, nil)
	if err != nil {
		t.Fatal(err)
	}
	publisher.timestampAudioPackets(1064, next)
	if got := next[0].packet.Timestamp - firstTimestamp; got != 2048 {
		t.Fatalf("next frame RTP offset across wrap = %d, want 2048", got)
	}
	later, err := track.encode(frame, aac, encoder, nil)
	if err != nil {
		t.Fatal(err)
	}
	publisher.timestampAudioPackets(2000, later)
	if got := later[0].packet.Timestamp - firstTimestamp; got != 8000 {
		t.Fatalf("source gap was not preserved: offset=%d, want 8000", got)
	}
}

func TestAudioRTPClockAvoidsOverlapBetweenFragmentedPCMFrames(t *testing.T) {
	frame := audioFrame{pcm: true, payload: make([]byte, 4000)}
	track, _ := newTestAudioTrack(t, frame, &audioParameters{sampleRate: 8000, channels: 1})
	encoder, err := track.format.(*format.LPCM).CreateEncoder()
	if err != nil {
		t.Fatal(err)
	}
	first, err := track.encode(frame, nil, nil, encoder)
	if err != nil || len(first) < 2 {
		t.Fatalf("fragmented PCM: packets=%d err=%v", len(first), err)
	}
	publisher := &videoPublisher{audioTrack: track}
	publisher.clock.update(1000, videoSilenceTimeout)
	publisher.timestampAudioPackets(1000, first)
	second, err := track.encode(frame, nil, nil, encoder)
	if err != nil {
		t.Fatal(err)
	}
	publisher.timestampAudioPackets(1010, second)
	if got := second[0].packet.Timestamp - first[0].packet.Timestamp; got != 2000 {
		t.Fatalf("next PCM timestamp advances %d samples, want 2000", got)
	}
}

func TestNewPCMTrackPacketizesNetworkByteOrderL16(t *testing.T) {
	frame := audioFrame{payload: []byte{0x34, 0x12}, pcm: true}
	parameters := &audioParameters{sampleRate: 16000, sampleSize: 1, channels: 1}
	track, _ := newTestAudioTrack(t, frame, parameters)
	pcmFormat, ok := track.format.(*format.LPCM)
	if !ok {
		t.Fatalf("audio format = %T, want LPCM", track.format)
	}
	encoder, err := pcmFormat.CreateEncoder()
	if err != nil {
		t.Fatal(err)
	}
	packets, err := track.encode(frame, nil, nil, encoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 1 || !bytes.Equal(packets[0].packet.Payload, []byte{0x12, 0x34}) {
		t.Fatalf("unexpected LPCM RTP packets: %+v", packets)
	}
}

func TestNewAudioTrackRejectsUnsupportedPCMAndMalformedAAC(t *testing.T) {
	if _, _, err := newAudioTrack(
		audioFrame{payload: []byte{1}, pcm: true},
		nil,
	); !errors.Is(err, ErrAudioFrame) || errors.Is(err, ErrProtocol) {
		t.Fatalf("unsupported PCM error = %v, want ErrAudioFrame without ErrProtocol", err)
	}
	if _, _, err := newAudioTrack(audioFrame{payload: []byte{1}}, nil); !errors.Is(err, ErrAudioFrame) {
		t.Fatalf("malformed AAC error = %v, want ErrAudioFrame", err)
	}
}

func TestPushAudioClassifiesMalformedFramesAsAudioOnly(t *testing.T) {
	tests := []struct {
		name       string
		frame      audioFrame
		parameters *audioParameters
	}{
		{name: "empty payload", frame: audioFrame{}},
		{
			name:       "oversized payload",
			frame:      audioFrame{payload: make([]byte, audioMaxSize+2), pcm: true},
			parameters: &audioParameters{sampleRate: 8000, channels: 1},
		},
		{name: "PCM without selected parameters", frame: audioFrame{payload: []byte{1, 2}, pcm: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			publisher := &videoPublisher{}
			err := publisher.PushAudio(test.frame, test.parameters)
			if !errors.Is(err, ErrAudioFrame) || errors.Is(err, ErrProtocol) {
				t.Fatalf("PushAudio() error = %v, want ErrAudioFrame without ErrProtocol", err)
			}
		})
	}
}

func TestAudioRTPClockUsesTheVideoPresentationOrigin(t *testing.T) {
	publisher := &videoPublisher{
		audioTrack:    &audioTrack{sampleRate: 16000},
		videoRTPStart: 90_000,
	}
	publisher.clock.update(1_000, videoSilenceTimeout)
	publisher.videoElapsedMSStart = publisher.clock.elapsedMS
	if got := publisher.audioRTPTimestamp(1_500, 16); got != 24_000 {
		t.Fatalf("audio RTP timestamp = %d, want 24000 for the shared 500 ms offset", got)
	}
	if got := publisher.audioRTPTimestamp(1_200, 16); got != 24_016 {
		t.Fatalf("audio RTP timestamp after a source regression = %d, want 24016", got)
	}

	wrappingPublisher := &videoPublisher{
		audioTrack:    &audioTrack{sampleRate: 16000},
		videoRTPStart: 90_000,
	}
	wrappingPublisher.clock.update(0xfffffff0, videoSilenceTimeout)
	wrappingPublisher.videoElapsedMSStart = wrappingPublisher.clock.elapsedMS
	if got := wrappingPublisher.audioRTPTimestamp(0x10, 16); got != 16_512 {
		t.Fatalf("audio RTP timestamp across millisecond wrap = %d, want 16512", got)
	}
}

func TestAudioRTPClockFollowsVideoTimestampCorrections(t *testing.T) {
	tests := []struct {
		name        string
		videoStart  uint32
		videoNext   uint32
		wantElapsed uint32
	}{
		{name: "duplicate", videoStart: 1_000, videoNext: 1_000, wantElapsed: 1},
		{name: "regression", videoStart: 1_000, videoNext: 500, wantElapsed: 1},
		{name: "large gap", videoStart: 1_000, videoNext: 31_001, wantElapsed: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			publisher := &videoPublisher{
				audioTrack:    &audioTrack{sampleRate: 16000},
				videoRTPStart: 90_000,
			}
			publisher.clock.update(test.videoStart, videoSilenceTimeout)
			publisher.videoElapsedMSStart = publisher.clock.elapsedMS
			videoElapsed := publisher.clock.update(test.videoNext, videoSilenceTimeout)
			audioTimestamp := publisher.audioRTPTimestamp(test.videoNext, 16)
			want := uint32(16_000 + test.wantElapsed*16)
			if got := uint32(16_000 + videoElapsed*16/90); got != want {
				t.Fatalf("normalized video RTP timestamp = %d, want %d", got, want)
			}
			if audioTimestamp != want {
				t.Fatalf("audio RTP timestamp = %d, want %d", audioTimestamp, want)
			}
		})
	}
}

// The camera can stop its video for seconds while its audio goes on
// (about 9 s observed, phase 72), and the session waits up to 30 s. The video
// clock must keep such a gap, or audio stays ahead of video for good.
func TestAudioStaysAlignedWithVideoAcrossAVideoGap(t *testing.T) {
	for _, gap := range []uint32{12_100, 29_900} {
		publisher := &videoPublisher{
			audioTrack:    &audioTrack{sampleRate: 8000},
			videoRTPStart: 90_000,
		}
		publisher.clock.update(1_000, videoSilenceTimeout)
		publisher.videoElapsedMSStart = publisher.clock.elapsedMS
		audio := uint32(1_000) // AAC frames of 1024 samples, 128 ms
		for ; audio < 1_000+gap; audio += 128 {
			publisher.audioRTPTimestamp(audio, 1024)
		}
		videoRTP := 8_000 + publisher.clock.update(1_000+gap, videoSilenceTimeout)*8/90
		audioRTP := publisher.audioRTPTimestamp(audio, 1024)
		if want := (audio - 1_000 - gap) * 8; audioRTP-videoRTP != want {
			t.Fatalf("after a %d ms video gap, audio is %d samples after video, want %d",
				gap, int32(audioRTP-videoRTP), want)
		}
	}
}

func TestAudioRTPClocksAreIsolatedPerPublisher(t *testing.T) {
	first := &videoPublisher{
		audioTrack:    &audioTrack{sampleRate: 8000},
		videoRTPStart: 90_000,
	}
	second := &videoPublisher{
		audioTrack:    &audioTrack{sampleRate: 8000},
		videoRTPStart: 180_000,
	}
	first.clock.update(1_000, videoSilenceTimeout)
	first.videoElapsedMSStart = first.clock.elapsedMS
	second.clock.update(5_000, videoSilenceTimeout)
	second.videoElapsedMSStart = second.clock.elapsedMS

	first.clock.update(1_500, videoSilenceTimeout)
	second.clock.update(5_250, videoSilenceTimeout)
	if got := first.audioRTPTimestamp(1_500, 8); got != 12_000 {
		t.Fatalf("first camera audio RTP timestamp = %d, want 12000", got)
	}
	if got := second.audioRTPTimestamp(5_250, 8); got != 18_000 {
		t.Fatalf("second camera audio RTP timestamp = %d, want 18000", got)
	}
}

func TestAudioRTPClockRemainsContinuousBeyondSignedTimestampRange(t *testing.T) {
	publisher := &videoPublisher{
		audioTrack:    &audioTrack{sampleRate: 8000},
		videoRTPStart: 90_000,
	}
	sourceTimestamp := uint32(1000)
	publisher.clock.update(sourceTimestamp, videoSilenceTimeout)
	publisher.videoElapsedMSStart = publisher.clock.elapsedMS

	elapsedMS := int64(1<<31) + 10_000
	for remaining := elapsedMS; remaining > 0; {
		step := min(uint32(remaining), uint32(videoSilenceTimeout/time.Millisecond))
		sourceTimestamp += step
		publisher.clock.update(sourceTimestamp, videoSilenceTimeout)
		remaining -= int64(step)
	}

	got := publisher.audioRTPTimestamp(sourceTimestamp, 8)
	want := uint32(uint64(8000) + uint64(elapsedMS)*8)
	if got != want {
		t.Fatalf("audio RTP timestamp after %d ms = %d, want %d", elapsedMS, got, want)
	}
}

func TestPublisherWaitsForSelectedAudioBeforeTheFirstDescription(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	publisher := newVideoPublisher(RTSPOutput{Server: server, Path: "/expected-audio"})
	t.Cleanup(publisher.Close)
	parameters := &audioParameters{sampleRate: 8000, sampleSize: 1, channels: 1}
	audio := netvuetest.SilentADTS(8000, 1, 2)
	publisher.ExpectAudio()
	// The camera sends its first IDR before its first audio frame.
	if _, err := publisher.Push(testIDR, 0); err != nil || publisher.Generation() != 0 {
		t.Fatalf("published before the selected audio: generation=%d err=%v", publisher.Generation(), err)
	}
	if err := publisher.PushAudio(audioFrame{timestamp: 10, payload: audio[0]}, parameters); err != nil {
		t.Fatal(err)
	}
	// The IDR held for the audio is dropped, not published when the audio
	// arrives: its P frames are dropped too and the publication starts one GOP
	// later (roadmap question "Late first IDR on weak Wi-Fi").
	if _, err := publisher.Push(testPFrame, 20); err != nil || publisher.Generation() != 0 || publisher.PublishedFrames() != 0 {
		t.Fatalf("P frame of the first GOP: generation=%d published=%d err=%v",
			publisher.Generation(), publisher.PublishedFrames(), err)
	}
	if _, err := publisher.Push(testIDR, 40); err != nil || publisher.audioMedia == nil {
		t.Fatalf("first description without audio: err=%v", err)
	}
	if err := publisher.PushAudio(audioFrame{timestamp: 50, payload: audio[1]}, parameters); err != nil {
		t.Fatal(err)
	}
	if publisher.Generation() != 1 || publisher.CurrentPublicationFrames() != 1 {
		t.Fatalf("publication restarted: generation=%d current=%d",
			publisher.Generation(), publisher.CurrentPublicationFrames())
	}
}

// As in production on weak Wi-Fi: the first IDR comes more than firstAudioWait
// after the LIVE acknowledgement, its audio right behind it.
func TestPublisherWaitsForAudioAfterALateFirstIDR(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	publisher := newVideoPublisher(RTSPOutput{Server: server, Path: "/late-idr"})
	t.Cleanup(publisher.Close)
	parameters := &audioParameters{sampleRate: 8000, sampleSize: 1, channels: 1}
	audio := netvuetest.SilentADTS(8000, 1, 2)
	publisher.ExpectAudio()
	time.Sleep(firstAudioWait + 100*time.Millisecond)
	for i, frame := range audio {
		timestamp := uint32(i * 1000)
		if _, err := publisher.Push(testIDR, timestamp); err != nil {
			t.Fatal(err)
		}
		if err := publisher.PushAudio(audioFrame{timestamp: timestamp + 5, payload: frame}, parameters); err != nil {
			t.Fatal(err)
		}
	}
	if publisher.Generation() != 1 || publisher.audioMedia == nil {
		t.Fatalf("publication with audio once: generation=%d audio=%v",
			publisher.Generation(), publisher.audioMedia != nil)
	}
}

// A resumed publication follows a camera whose timestamps start again: the
// video clock advances by the pause, and the audio waits for the first video
// frame of the new session, then lines up with it (#96).
func TestPublisherResumesWithARestartedCameraClock(t *testing.T) {
	server, address := startTestRTSPServer(t)
	publisher := newVideoPublisher(RTSPOutput{Server: server, Path: "/resumed"})
	t.Cleanup(publisher.Close)
	parameters := &audioParameters{sampleRate: 8000, sampleSize: 1, channels: 1}
	audio := netvuetest.SilentADTS(8000, 1, 4)
	push := func(frame []byte, timestamp uint32) {
		t.Helper()
		if _, err := publisher.Push(frame, timestamp); err != nil {
			t.Fatal(err)
		}
	}
	pushAudio := func(index int, timestamp uint32) {
		t.Helper()
		if err := publisher.PushAudio(audioFrame{timestamp: timestamp, payload: audio[index]}, parameters); err != nil {
			t.Fatal(err)
		}
	}
	pushAudio(0, 900)
	push(testIDR, 1000)
	reader := readTimedRTSP(t, address+"/resumed")
	push(testPFrame, 1100)
	pushAudio(1, 1105)
	ctx := simulatorContext(t, 5*time.Second)
	waitPackets := func(video, audioPackets int) ([]timedPacket, []timedPacket) {
		t.Helper()
		for {
			reader.mu.Lock()
			gotVideo, gotAudio := append([]timedPacket(nil), reader.video...), append([]timedPacket(nil), reader.audio...)
			reader.mu.Unlock()
			if len(gotVideo) >= video && len(gotAudio) >= audioPackets {
				return gotVideo, gotAudio
			}
			select {
			case <-ctx.Done():
				t.Fatalf("got %d video and %d audio packets, want %d and %d", len(gotVideo), len(gotAudio), video, audioPackets)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	videoBefore, audioBefore := waitPackets(1, 1)
	last := videoBefore[len(videoBefore)-1].timestamp

	// The next session: its first audio comes before its first video frame,
	// and its clock starts again at zero.
	publisher.resume()
	pushAudio(2, 5)
	const pause = 300 * time.Millisecond
	time.Sleep(pause)
	push(testIDR, 0)
	pushAudio(3, 5)
	videoAfter, audioAfter := waitPackets(len(videoBefore)+1, len(audioBefore)+1)
	// Ordered on the one TCP connection: the frame before the video is not sent.
	time.Sleep(50 * time.Millisecond)
	reader.mu.Lock()
	if extra := len(reader.audio) - len(audioBefore); extra != 1 {
		reader.mu.Unlock()
		t.Fatalf("%d audio packets after the resume, want 1: the frame before the video is dropped", extra)
	}
	reader.mu.Unlock()
	idr := videoAfter[len(videoBefore)].timestamp
	if advance := time.Duration(int32(idr-last)) * time.Second / 90_000; advance < pause {
		t.Fatalf("video clock advanced %v over a pause of at least %v", advance, pause)
	}
	videoMS := int64(int32(idr-publisher.videoRTPStart)) / 90
	audioBase := uint32(int64(publisher.videoRTPStart) * 8000 / 90_000)
	audioMS := int64(int32(audioAfter[len(audioBefore)].timestamp-audioBase)) / 8
	if offset := audioMS - videoMS; offset < 0 || offset > 10 {
		t.Fatalf("audio %d ms after the IDR, want 5 ms", offset)
	}
}

func TestPublisherStartsWithoutSelectedAudioThatNeverComes(t *testing.T) {
	server, _ := startTestRTSPServer(t)
	publisher := newVideoPublisher(RTSPOutput{Server: server, Path: "/missing-audio"})
	t.Cleanup(publisher.Close)
	publisher.ExpectAudio()
	// The first IDR starts the wait.
	if _, err := publisher.Push(testIDR, 0); err != nil || publisher.Generation() != 0 || publisher.audioDeadline.IsZero() {
		t.Fatalf("first IDR during the audio wait: generation=%d err=%v", publisher.Generation(), err)
	}
	publisher.audioDeadline = publisher.audioDeadline.Add(-firstAudioWait - time.Millisecond)
	if _, err := publisher.Push(testIDR, 40); err != nil || publisher.Generation() != 1 || publisher.audioMedia != nil {
		t.Fatalf("video-only publication after the audio wait: generation=%d err=%v", publisher.Generation(), err)
	}
}
