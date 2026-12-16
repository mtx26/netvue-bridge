package netvue

import (
	"context"
	"encoding/binary"
	"log/slog"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

// FuzzHandleMedia sends two camera media packets through the LIVE receiver to
// a publication on a real RTSP server: a panic there would stop every camera.
// Two packets reach the parameter changes and the wait for an IDR.
func FuzzHandleMedia(f *testing.F) {
	video := func(timestamp uint32, accessUnit []byte) []byte {
		return mediaBody(videoFrameType<<4, timestamp, accessUnit)
	}
	// Small images: the fuzzer minimizes every new input, at a cost per byte.
	small := netvuetest.SolidH264(16, 16, 255, 0, 0, 2)
	resized := netvuetest.SolidH264(32, 16, 0, 0, 255, 2)
	f.Add(video(0, small[0].Data), video(40, small[1].Data))
	f.Add(video(0, small[0].Data), video(40, resized[0].Data))
	f.Add(video(0, resized[1].Data), video(40, resized[0].Data))
	f.Add(video(0, testIDR), video(0, testPFrame))
	f.Add(video(0, small[0].Data), []byte{audioFrameType << 4, 0, 0, 0, 0, 0xff, 0xf1})
	f.Add([]byte{videoFrameType << 4, 0, 0, 0, 0, 0, 0, 1}, []byte{})

	server, err := ListenRTSP("127.0.0.1:0")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(server.Close)
	discard := slog.New(slog.DiscardHandler)
	f.Fuzz(func(t *testing.T, first, second []byte) {
		publisher := newVideoPublisher(RTSPOutput{Server: server, Path: "/fuzz", Log: discard})
		defer publisher.Close()
		receiver := liveReceiver{
			ctx: context.Background(), publisher: publisher, log: discard, channelReady: true,
			startupTimeout: time.Minute, silenceTimeout: time.Minute,
		}
		for _, body := range [][]byte{first, second} {
			if _, err := receiver.handleMedia(body); err != nil {
				return
			}
		}
		if width, height := publisher.Resolution(); publisher.PublishedFrames() > 0 &&
			(width <= 0 || height <= 0 || width > maxH264Width || height > maxH264Height) {
			t.Fatalf("published a %dx%d stream", width, height)
		}
	})
}

// FuzzHandleMediaWithAudio sends two camera audio packets, between IDRs, on a
// selected audio channel: ADTS, PCM, audio RTP and its clock, and the restart
// of the publication when the audio format changes.
func FuzzHandleMediaWithAudio(f *testing.F) {
	adts, err := (mpeg4audio.ADTSPackets{{
		Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 8000, ChannelConfig: 1, AU: []byte{1, 2, 3},
	}}).Marshal()
	if err != nil {
		f.Fatal(err)
	}
	aac := func(timestamp uint32, payload []byte) []byte {
		return mediaBody(audioFrameType<<4, timestamp, payload)
	}
	pcm := func(timestamp uint32, payload []byte) []byte {
		return mediaBody(audioFrameType<<4|audioPCMFlag, timestamp, payload)
	}
	// Small packets, as above.
	f.Add(uint16(0), uint8(0), aac(10, adts), aac(138, adts))
	f.Add(uint16(0), uint8(0), aac(10, append(append([]byte{}, adts...), adts...)), aac(0xffffff00, adts))
	f.Add(uint16(8000), uint8(1), pcm(10, make([]byte, 32)), pcm(14, make([]byte, 34)))
	f.Add(uint16(0), uint8(0), pcm(10, make([]byte, 32)), aac(138, adts))

	server, err := ListenRTSP("127.0.0.1:0")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(server.Close)
	discard := slog.New(slog.DiscardHandler)
	// The type of a packet is its high nibble: make both audio.
	audio := func(body []byte) []byte {
		if len(body) == 0 {
			return []byte{audioFrameType << 4}
		}
		return append([]byte{audioFrameType<<4 | body[0]&0x0f}, body[1:]...)
	}
	f.Fuzz(func(t *testing.T, rate uint16, channels uint8, first, second []byte) {
		publisher := newVideoPublisher(RTSPOutput{Server: server, Path: "/fuzz-audio", Log: discard})
		defer publisher.Close()
		receiver := liveReceiver{
			ctx: context.Background(), publisher: publisher, log: discard, channelReady: true,
			startupTimeout: time.Minute, silenceTimeout: time.Minute,
			// What parseAudioParameters accepts: rtplpcm divides by the
			// channel count.
			selectedAudio: &audioParameters{sampleRate: 8000 + int(rate)%40_001, channels: 1 + int(channels)%2},
		}
		first, second = audio(first), audio(second)
		for index, body := range [][]byte{
			first, mediaBody(videoFrameType<<4, 0, testIDR), first, second,
			mediaBody(videoFrameType<<4, 40, testIDR), second,
		} {
			// Audio, valid or not, never ends the session.
			if _, err := receiver.handleMedia(body); err != nil {
				t.Fatalf("packet %d ended the session: %v", index, err)
			}
		}
	})
}

func mediaBody(header byte, timestamp uint32, payload []byte) []byte {
	body := make([]byte, mediaHeaderSize+len(payload))
	body[0] = header
	binary.LittleEndian.PutUint32(body[1:], timestamp)
	copy(body[mediaHeaderSize:], payload)
	return body
}

func FuzzParseAudioFrame(f *testing.F) {
	f.Add([]byte{0x20, 1, 0, 0, 0, 0xaa})
	f.Add([]byte{0x22, 1, 0, 0, 0, 0xaa, 0xbb})
	f.Add([]byte{0x10, 0, 0, 0, 0, 1})
	f.Add([]byte{0x20, 0, 0, 0, 0})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, body []byte) {
		frame, audio, err := parseAudioFrame(body)
		if err != nil && audio {
			t.Fatalf("parseAudioFrame returned audio with error %v", err)
		}
		if err != nil {
			return
		}
		if audio && (len(frame.payload) == 0 || len(frame.payload) != len(body)-mediaHeaderSize) {
			t.Fatalf("audio payload length %d for body length %d", len(frame.payload), len(body))
		}
		if audio && frame.pcm != (body[0]&audioPCMFlag != 0) {
			t.Fatal("PCM flag does not match header")
		}
	})
}

func FuzzParseAudioParameters(f *testing.F) {
	for _, seed := range []string{
		`{"P":[[1,1,2,[8000,16,1]]]}`,
		`{"P":[[1,1,1,[0,0,0]],[1,1,2,[48000,16,2]]]}`,
		`{"P":[[1,1,2,[1,16,1]]]}`,
		`{"P":[[1,1,2,[8000,null,1]]]}`,
		`{"P":null}`,
		`{"P":"x"}`,
		`{}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		// The same JSON object model as ParseUnits: one command unit.
		units, err := ParseUnits(append(append([]byte{'['}, body...), ']'))
		if err != nil || len(units) != 1 {
			return
		}
		parameters, err := parseAudioParameters(units[0])
		if err != nil {
			if parameters != nil {
				t.Fatal("parseAudioParameters returned values with an error")
			}
			return
		}
		if parameters != nil && (parameters.sampleRate < 8000 || parameters.sampleRate > 48000 ||
			parameters.channels < 1 || parameters.channels > 2) {
			t.Fatalf("accepted out-of-range parameters %+v", *parameters)
		}
	})
}

func FuzzParseADTSFrame(f *testing.F) {
	frame := testADTS(11, 1, 42)
	f.Add(frame)
	f.Add(append(append([]byte{}, frame...), frame...))
	f.Add(testADTS(3, 2, 1))
	f.Add(frame[:6])
	f.Add([]byte{0xff, 0xf1})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		rate, channels, err := parseADTSFrame(data)
		if err != nil {
			return
		}
		if rate < 8000 || rate > 48000 || channels < 1 || channels > 2 {
			t.Fatalf("accepted invalid audio: rate=%d channels=%d", rate, channels)
		}
	})
}
