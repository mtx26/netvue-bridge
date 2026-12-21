package manager

import (
	"fmt"
	"os"
	"time"
)

// timings are the session and health tolerances, read from the environment
// by New so that a slow network or host can widen them (docs/bridge.md).
type timings struct {
	// videoSilence ends a session without video (netvue.RTSPOutput.VideoSilence).
	videoSilence time.Duration
	// retryMaxDelay caps the wait between sessions (netvue.RTSPOutput.RetryMaxDelay).
	retryMaxDelay time.Duration
	// failedRetry is the wait before a session stopped for good is tried
	// again: session limit, the Netvue app holding the camera, refused
	// selection. The sub-stream waits as long after each failure.
	failedRetry time.Duration
	// staleAfter without a frame marks a connected stream degraded.
	staleAfter time.Duration
}

var defaultTimings = timings{
	videoSilence:  30 * time.Second,
	retryMaxDelay: 30 * time.Second,
	failedRetry:   time.Minute,
	staleAfter:    10 * time.Second,
}

func readTimings() (timings, error) {
	result := defaultTimings
	// A camera can send no video for about 9 s after congestion, and AUTO
	// switches to 1080p after 10 to 11 s: a shorter silence would cut healthy
	// sessions. The first retry waits 2 s, and frames are sampled every second.
	for _, setting := range []struct {
		env              string
		value            *time.Duration
		minimum, maximum time.Duration
	}{
		{"NETVUE_VIDEO_SILENCE_TIMEOUT", &result.videoSilence, 15 * time.Second, 2 * time.Minute},
		{"NETVUE_RETRY_MAX_DELAY", &result.retryMaxDelay, 2 * time.Second, 5 * time.Minute},
		{"NETVUE_FAILED_RETRY_DELAY", &result.failedRetry, 10 * time.Second, time.Hour},
		{"NETVUE_STALE_AFTER", &result.staleAfter, 2 * time.Second, 2 * time.Minute},
	} {
		text := os.Getenv(setting.env)
		if text == "" {
			continue
		}
		value, err := time.ParseDuration(text)
		if err != nil || value < setting.minimum || value > setting.maximum {
			return timings{}, fmt.Errorf("%s=%q: want a duration from %v to %v, such as 30s or 2m",
				setting.env, text, setting.minimum, setting.maximum)
		}
		*setting.value = value
	}
	// A stream must turn degraded before its session ends for lack of video.
	if result.staleAfter >= result.videoSilence {
		return timings{}, fmt.Errorf("NETVUE_STALE_AFTER (%v) must be shorter than NETVUE_VIDEO_SILENCE_TIMEOUT (%v)",
			result.staleAfter, result.videoSilence)
	}
	return result, nil
}
