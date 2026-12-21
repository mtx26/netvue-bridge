package manager

import (
	"strings"
	"testing"
	"time"
)

func TestReadTimings(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want timings
		err  string
	}{
		{name: "defaults", want: defaultTimings},
		{
			name: "all at their minimum",
			env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "15s", "NETVUE_RETRY_MAX_DELAY": "2s",
				"NETVUE_FAILED_RETRY_DELAY": "10s", "NETVUE_STALE_AFTER": "2s"},
			want: timings{videoSilence: 15 * time.Second, retryMaxDelay: 2 * time.Second,
				failedRetry: 10 * time.Second, staleAfter: 2 * time.Second},
		},
		{
			name: "all at their maximum",
			env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "2m", "NETVUE_RETRY_MAX_DELAY": "5m",
				"NETVUE_FAILED_RETRY_DELAY": "1h", "NETVUE_STALE_AFTER": "119s"},
			want: timings{videoSilence: 2 * time.Minute, retryMaxDelay: 5 * time.Minute,
				failedRetry: time.Hour, staleAfter: 119 * time.Second},
		},
		{name: "silence too short", env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "14.999s"}, err: "NETVUE_VIDEO_SILENCE_TIMEOUT"},
		{name: "silence too long", env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "121s"}, err: "NETVUE_VIDEO_SILENCE_TIMEOUT"},
		{name: "retry under the first delay", env: map[string]string{"NETVUE_RETRY_MAX_DELAY": "1s"}, err: "NETVUE_RETRY_MAX_DELAY"},
		{name: "retry too long", env: map[string]string{"NETVUE_RETRY_MAX_DELAY": "6m"}, err: "NETVUE_RETRY_MAX_DELAY"},
		{name: "failed retry too short", env: map[string]string{"NETVUE_FAILED_RETRY_DELAY": "9s"}, err: "NETVUE_FAILED_RETRY_DELAY"},
		{name: "failed retry too long", env: map[string]string{"NETVUE_FAILED_RETRY_DELAY": "61m"}, err: "NETVUE_FAILED_RETRY_DELAY"},
		{name: "stale too short", env: map[string]string{"NETVUE_STALE_AFTER": "1s"}, err: "NETVUE_STALE_AFTER"},
		{name: "no unit", env: map[string]string{"NETVUE_STALE_AFTER": "10"}, err: "NETVUE_STALE_AFTER"},
		{name: "negative", env: map[string]string{"NETVUE_FAILED_RETRY_DELAY": "-1m"}, err: "NETVUE_FAILED_RETRY_DELAY"},
		{name: "stale equal to the default silence", env: map[string]string{"NETVUE_STALE_AFTER": "30s"}, err: "shorter than"},
		{
			name: "stale over a shorter silence",
			env:  map[string]string{"NETVUE_STALE_AFTER": "20s", "NETVUE_VIDEO_SILENCE_TIMEOUT": "15s"},
			err:  "shorter than",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, name := range []string{"NETVUE_VIDEO_SILENCE_TIMEOUT", "NETVUE_RETRY_MAX_DELAY",
				"NETVUE_FAILED_RETRY_DELAY", "NETVUE_STALE_AFTER"} {
				t.Setenv(name, test.env[name])
			}
			got, err := readTimings()
			if test.err != "" {
				if err == nil || !strings.Contains(err.Error(), test.err) {
					t.Fatalf("readTimings() = %+v, %v; want an error naming %s", got, err, test.err)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("readTimings() = %+v, %v; want %+v", got, err, test.want)
			}
		})
	}
}
