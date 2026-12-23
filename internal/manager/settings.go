package manager

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// settings are the tolerances and limits of serve, read from the environment
// by New so that another home can adapt them (docs/bridge.md).
type settings struct {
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
	// talkMax ends a speech through the backchannel.
	talkMax time.Duration
	// webSession is how long a web login lasts.
	webSession time.Duration
	// webViewers bounds the web live views, each an FFmpeg process.
	webViewers int
	// discoveryDuration is how long a search of the cameras on the network
	// listens for their answers.
	discoveryDuration time.Duration
	// checkInterval is the wait between two checks of the cameras: a read of
	// the Netvue accounts, then the cameras to add or to move (followAccounts).
	checkInterval time.Duration
	// mdns announces a bridge whose API listens beyond the loopback.
	mdns bool
	// allowNonPrivate accepts cameras and a source outside the private
	// ranges (netvue.AllowNonPrivateIPv4).
	allowNonPrivate bool
	// autoAddLAN adds by themselves the cameras that answer a search of the
	// LAN, with or without an account; autoAddRelay those of the Netvue
	// accounts reached through the relay:
	// autoAddOwned for the cameras an account owns, autoAddAll for the shared
	// ones too, "" for none (followAccounts).
	autoAddLAN   bool
	autoAddRelay string
	// relayAfter without video moves a LAN camera that no longer answers a
	// search to the relay; 0 never moves it. Above the outages of a weak
	// Wi-Fi, of about a minute (#96).
	relayAfter time.Duration
}

const (
	autoAddOwned = "owner"
	autoAddAll   = "all"
)

var defaultSettings = settings{
	videoSilence:      30 * time.Second,
	retryMaxDelay:     30 * time.Second,
	failedRetry:       time.Minute,
	staleAfter:        10 * time.Second,
	talkMax:           time.Minute,
	webSession:        7 * 24 * time.Hour,
	webViewers:        4,
	discoveryDuration: 2 * time.Second,
	checkInterval:     5 * time.Minute,
	autoAddLAN:        true,
	autoAddRelay:      autoAddAll,
	relayAfter:        2 * time.Minute,
	mdns:              true,
}

func readSettings() (settings, error) {
	result := defaultSettings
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
		{"NETVUE_TALK_MAX_DURATION", &result.talkMax, 10 * time.Second, 10 * time.Minute},
		{"NETVUE_WEB_SESSION_TTL", &result.webSession, time.Hour, 90 * 24 * time.Hour},
		// Home Assistant waits 30 s for a search.
		{"NETVUE_DISCOVERY_DURATION", &result.discoveryDuration, time.Second, 20 * time.Second},
		{"NETVUE_CHECK_INTERVAL", &result.checkInterval, time.Minute, time.Hour},
	} {
		text := os.Getenv(setting.env)
		if text == "" {
			continue
		}
		value, err := time.ParseDuration(text)
		if err != nil || value < setting.minimum || value > setting.maximum {
			return settings{}, fmt.Errorf("%s=%q: want a duration from %v to %v, such as 30s or 2m",
				setting.env, text, setting.minimum, setting.maximum)
		}
		*setting.value = value
	}
	for _, setting := range []struct {
		env   string
		value *bool
	}{{"NETVUE_ALLOW_NONPRIVATE", &result.allowNonPrivate}, {"NETVUE_MDNS", &result.mdns}} {
		switch text := os.Getenv(setting.env); text {
		case "":
		case "0", "1":
			*setting.value = text == "1"
		default:
			return settings{}, fmt.Errorf("%s=%q: want 0 or 1", setting.env, text)
		}
	}
	switch text := os.Getenv("NETVUE_AUTO_ADD_LAN"); text {
	case "", "1":
	case "0":
		result.autoAddLAN = false
	default:
		return settings{}, fmt.Errorf("NETVUE_AUTO_ADD_LAN=%q: want 0 or 1", text)
	}
	switch text := os.Getenv("NETVUE_AUTO_ADD_RELAY"); text {
	case "":
	case "0":
		result.autoAddRelay = ""
	case autoAddOwned, autoAddAll:
		result.autoAddRelay = text
	default:
		return settings{}, fmt.Errorf("NETVUE_AUTO_ADD_RELAY=%q: want 0, %s or %s", text, autoAddOwned, autoAddAll)
	}
	if text := os.Getenv("NETVUE_RELAY_AFTER"); text != "" && text != "0" {
		value, err := time.ParseDuration(text)
		if err != nil || value < 30*time.Second || value > 24*time.Hour {
			return settings{}, fmt.Errorf("NETVUE_RELAY_AFTER=%q: want 0 or a duration from 30s to 24h", text)
		}
		result.relayAfter = value
	} else if text == "0" {
		result.relayAfter = 0
	}
	if text := os.Getenv("NETVUE_WEB_MAX_VIEWERS"); text != "" {
		value, err := strconv.Atoi(text)
		if err != nil || value < 1 || value > 32 {
			return settings{}, fmt.Errorf("NETVUE_WEB_MAX_VIEWERS=%q: want a number from 1 to 32", text)
		}
		result.webViewers = value
	}
	// A stream must turn degraded before its session ends for lack of video.
	if result.staleAfter >= result.videoSilence {
		return settings{}, fmt.Errorf("NETVUE_STALE_AFTER (%v) must be shorter than NETVUE_VIDEO_SILENCE_TIMEOUT (%v)",
			result.staleAfter, result.videoSilence)
	}
	return result, nil
}
