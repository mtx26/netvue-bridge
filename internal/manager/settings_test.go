package manager

import (
	"strings"
	"testing"
	"time"
)

func TestReadSettings(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want settings
		err  string
	}{
		{name: "defaults", want: defaultSettings},
		{
			name: "all at their minimum",
			env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "15s", "NETVUE_RETRY_MAX_DELAY": "2s",
				"NETVUE_FAILED_RETRY_DELAY": "10s", "NETVUE_STALE_AFTER": "2s",
				"NETVUE_TALK_MAX_DURATION": "10s", "NETVUE_WEB_SESSION_TTL": "1h", "NETVUE_WEB_MAX_VIEWERS": "1",
				"NETVUE_DISCOVERY_DURATION": "1s", "NETVUE_CHECK_INTERVAL": "1m",
				"NETVUE_AUTO_ADD_LAN": "0", "NETVUE_AUTO_ADD_RELAY": "0", "NETVUE_RELAY_AFTER": "30s"},
			want: settings{videoSilence: 15 * time.Second, retryMaxDelay: 2 * time.Second,
				failedRetry: 10 * time.Second, staleAfter: 2 * time.Second,
				talkMax: 10 * time.Second, webSession: time.Hour, webViewers: 1, discoveryDuration: time.Second,
				checkInterval: time.Minute, relayAfter: 30 * time.Second, mdns: true},
		},
		{
			name: "all at their maximum",
			env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "2m", "NETVUE_RETRY_MAX_DELAY": "5m",
				"NETVUE_FAILED_RETRY_DELAY": "1h", "NETVUE_STALE_AFTER": "119s",
				"NETVUE_TALK_MAX_DURATION": "10m", "NETVUE_WEB_SESSION_TTL": "2160h", "NETVUE_WEB_MAX_VIEWERS": "32",
				"NETVUE_DISCOVERY_DURATION": "20s", "NETVUE_ALLOW_NONPRIVATE": "1", "NETVUE_CHECK_INTERVAL": "1h",
				"NETVUE_AUTO_ADD_LAN": "1", "NETVUE_AUTO_ADD_RELAY": "all", "NETVUE_RELAY_AFTER": "24h"},
			want: settings{videoSilence: 2 * time.Minute, retryMaxDelay: 5 * time.Minute,
				failedRetry: time.Hour, staleAfter: 119 * time.Second,
				talkMax: 10 * time.Minute, webSession: 90 * 24 * time.Hour, webViewers: 32, discoveryDuration: 20 * time.Second,
				checkInterval: time.Hour, allowNonPrivate: true, autoAddLAN: true, autoAddRelay: autoAddAll,
				relayAfter: 24 * time.Hour, mdns: true},
		},
		{name: "cloud read too often", env: map[string]string{"NETVUE_CHECK_INTERVAL": "59s"}, err: "NETVUE_CHECK_INTERVAL"},
		{name: "cloud read too rarely", env: map[string]string{"NETVUE_CHECK_INTERVAL": "61m"}, err: "NETVUE_CHECK_INTERVAL"},
		{name: "silence too short", env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "14.999s"}, err: "NETVUE_VIDEO_SILENCE_TIMEOUT"},
		{name: "silence too long", env: map[string]string{"NETVUE_VIDEO_SILENCE_TIMEOUT": "121s"}, err: "NETVUE_VIDEO_SILENCE_TIMEOUT"},
		{name: "retry under the first delay", env: map[string]string{"NETVUE_RETRY_MAX_DELAY": "1s"}, err: "NETVUE_RETRY_MAX_DELAY"},
		{name: "retry too long", env: map[string]string{"NETVUE_RETRY_MAX_DELAY": "6m"}, err: "NETVUE_RETRY_MAX_DELAY"},
		{name: "failed retry too short", env: map[string]string{"NETVUE_FAILED_RETRY_DELAY": "9s"}, err: "NETVUE_FAILED_RETRY_DELAY"},
		{name: "failed retry too long", env: map[string]string{"NETVUE_FAILED_RETRY_DELAY": "61m"}, err: "NETVUE_FAILED_RETRY_DELAY"},
		{name: "stale too short", env: map[string]string{"NETVUE_STALE_AFTER": "1s"}, err: "NETVUE_STALE_AFTER"},
		{name: "no unit", env: map[string]string{"NETVUE_STALE_AFTER": "10"}, err: "NETVUE_STALE_AFTER"},
		{name: "negative", env: map[string]string{"NETVUE_FAILED_RETRY_DELAY": "-1m"}, err: "NETVUE_FAILED_RETRY_DELAY"},
		{name: "talk too short", env: map[string]string{"NETVUE_TALK_MAX_DURATION": "9s"}, err: "NETVUE_TALK_MAX_DURATION"},
		{name: "talk too long", env: map[string]string{"NETVUE_TALK_MAX_DURATION": "601s"}, err: "NETVUE_TALK_MAX_DURATION"},
		{name: "web session too short", env: map[string]string{"NETVUE_WEB_SESSION_TTL": "59m"}, err: "NETVUE_WEB_SESSION_TTL"},
		{name: "web session in days", env: map[string]string{"NETVUE_WEB_SESSION_TTL": "7d"}, err: "NETVUE_WEB_SESSION_TTL"},
		{name: "web session too long", env: map[string]string{"NETVUE_WEB_SESSION_TTL": "2161h"}, err: "NETVUE_WEB_SESSION_TTL"},
		{name: "discovery too short", env: map[string]string{"NETVUE_DISCOVERY_DURATION": "999ms"}, err: "NETVUE_DISCOVERY_DURATION"},
		{name: "discovery too long", env: map[string]string{"NETVUE_DISCOVERY_DURATION": "21s"}, err: "NETVUE_DISCOVERY_DURATION"},
		{name: "non-private refused explicitly", env: map[string]string{"NETVUE_ALLOW_NONPRIVATE": "0"}, want: defaultSettings},
		{name: "non-private not 0 or 1", env: map[string]string{"NETVUE_ALLOW_NONPRIVATE": "yes"}, err: "NETVUE_ALLOW_NONPRIVATE"},
		{name: "only the LAN's cameras added", env: map[string]string{"NETVUE_AUTO_ADD_RELAY": "0"},
			want: func() settings { result := defaultSettings; result.autoAddRelay = ""; return result }()},
		{name: "LAN adding not 0 or 1", env: map[string]string{"NETVUE_AUTO_ADD_LAN": "all"}, err: "NETVUE_AUTO_ADD_LAN"},
		{name: "relay adding of anything else", env: map[string]string{"NETVUE_AUTO_ADD_RELAY": "1"}, err: "NETVUE_AUTO_ADD_RELAY"},
		{name: "never to the relay", env: map[string]string{"NETVUE_RELAY_AFTER": "0"},
			want: func() settings { result := defaultSettings; result.relayAfter = 0; return result }()},
		{name: "to the relay too soon", env: map[string]string{"NETVUE_RELAY_AFTER": "29s"}, err: "NETVUE_RELAY_AFTER"},
		{name: "to the relay too late", env: map[string]string{"NETVUE_RELAY_AFTER": "25h"}, err: "NETVUE_RELAY_AFTER"},
		{name: "mDNS announced explicitly", env: map[string]string{"NETVUE_MDNS": "1"}, want: defaultSettings},
		{name: "mDNS off", env: map[string]string{"NETVUE_MDNS": "0"}, want: func() settings {
			changed := defaultSettings
			changed.mdns = false
			return changed
		}()},
		{name: "mDNS not 0 or 1", env: map[string]string{"NETVUE_MDNS": "off"}, err: "NETVUE_MDNS"},
		{name: "no viewer", env: map[string]string{"NETVUE_WEB_MAX_VIEWERS": "0"}, err: "NETVUE_WEB_MAX_VIEWERS"},
		{name: "too many viewers", env: map[string]string{"NETVUE_WEB_MAX_VIEWERS": "33"}, err: "NETVUE_WEB_MAX_VIEWERS"},
		{name: "viewers not a number", env: map[string]string{"NETVUE_WEB_MAX_VIEWERS": "four"}, err: "NETVUE_WEB_MAX_VIEWERS"},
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
				"NETVUE_FAILED_RETRY_DELAY", "NETVUE_STALE_AFTER", "NETVUE_TALK_MAX_DURATION",
				"NETVUE_WEB_SESSION_TTL", "NETVUE_WEB_MAX_VIEWERS", "NETVUE_DISCOVERY_DURATION",
				"NETVUE_ALLOW_NONPRIVATE", "NETVUE_CHECK_INTERVAL", "NETVUE_AUTO_ADD_LAN", "NETVUE_AUTO_ADD_RELAY", "NETVUE_RELAY_AFTER", "NETVUE_MDNS"} {
				t.Setenv(name, test.env[name])
			}
			got, err := readSettings()
			if test.err != "" {
				if err == nil || !strings.Contains(err.Error(), test.err) {
					t.Fatalf("readSettings() = %+v, %v; want an error naming %s", got, err, test.err)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("readSettings() = %+v, %v; want %+v", got, err, test.want)
			}
		})
	}
}
