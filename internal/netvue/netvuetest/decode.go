package netvuetest

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"sync/atomic"
	"time"
)

// PixelFilter scales each frame to one pixel for colour checks and makes
// FFmpeg fail on a frame of any other geometry: crop re-evaluates its size
// at every input change (select only knows iw and ih from FFmpeg 7.1).
func PixelFilter(width, height int) string {
	return fmt.Sprintf(`crop=w=if(eq(iw\,%d)*eq(ih\,%d)\,iw\,0):h=ih,scale=1:1`, width, height)
}

// DecodeVideoPixel decodes the first frames from a stream URL with an
// independent decoder (ffmpeg) and returns the RGB colour of the first one.
// It fails if a frame does not have the wanted geometry.
func DecodeVideoPixel(ctx context.Context, ffmpeg, url string, width, height int) ([3]byte, error) {
	command := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-rtsp_transport", "tcp",
		"-i", url, "-an", "-vf", PixelFilter(width, height), "-frames:v", "2", "-fps_mode", "passthrough",
		"-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil || len(output) < 3 {
		return [3]byte{}, fmt.Errorf("decode %dx%d video from %s: %v (%d bytes): %s", width, height, url, err, len(output), stderr.String())
	}
	return [3]byte{output[0], output[1], output[2]}, nil
}

// Follower is a long-lived FFmpeg reader of a stream URL.
type Follower struct {
	frames atomic.Int64
	done   chan error
}

// FollowVideo reads a stream URL until ctx ends, with the input options of
// Frigate's preset-rtsp-generic (a 10 s socket timeout, wall-clock
// timestamps), and counts the decoded video frames.
func FollowVideo(ctx context.Context, ffmpeg, url string) (*Follower, error) {
	command := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error",
		"-avoid_negative_ts", "make_zero", "-fflags", "+genpts+discardcorrupt", "-rtsp_transport", "tcp",
		"-timeout", "10000000", "-use_wallclock_as_timestamps", "1",
		"-i", url, "-an", "-vf", "scale=1:1", "-fps_mode", "passthrough", "-pix_fmt", "rgb24",
		"-flush_packets", "1", "-f", "rawvideo", "pipe:1")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	follower := &Follower{done: make(chan error, 1)}
	go func() {
		// One RGB pixel per frame.
		buffer := make([]byte, 3*64)
		var read int64
		for {
			n, err := stdout.Read(buffer)
			read += int64(n)
			follower.frames.Store(read / 3)
			if err != nil {
				break
			}
		}
		err := command.Wait()
		follower.done <- fmt.Errorf("ffmpeg reader of %s stopped: %v: %s", url, err, stderr.String())
	}()
	return follower, nil
}

// Frames returns the number of frames decoded so far.
func (follower *Follower) Frames() int64 { return follower.frames.Load() }

// Done receives the end of FFmpeg.
func (follower *Follower) Done() <-chan error { return follower.done }

// IsRed and IsBlue classify a decoded pixel of the solid fixtures.
func IsRed(p [3]byte) bool  { return p[0] > 200 && p[1] < 60 && p[2] < 60 }
func IsBlue(p [3]byte) bool { return p[2] > 200 && p[0] < 60 && p[1] < 60 }

// DecodeAudioPeak decodes one second of audio from a stream URL and returns
// the peak sample amplitude (0 means silence).
func DecodeAudioPeak(ctx context.Context, ffmpeg, url string) (int, error) {
	command := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-rtsp_transport", "tcp",
		"-i", url, "-vn", "-t", "1", "-ac", "1", "-ar", "8000", "-f", "s16le", "pipe:1")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil || len(output) < 4000 {
		return 0, fmt.Errorf("decode audio from %s: %v (%d bytes): %s", url, err, len(output), stderr.String())
	}
	return PeakS16LE(output), nil
}

// PeakS16LE returns the largest absolute sample of little-endian 16-bit PCM.
func PeakS16LE(pcm []byte) int {
	peak := 0
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(pcm[i:])))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	return peak
}

// Within returns a context bounded by limit.
func Within(limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), limit)
}
