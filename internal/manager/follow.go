package manager

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
)

// ignoredFile keeps, next to the cameras file, the serials of the cameras
// deleted from the bridge: the accounts still list them, and the bridge does
// not add them again by itself.
func (manager *Manager) ignoredFile() string {
	return filepath.Join(filepath.Dir(manager.camerasFile), "ignored.json")
}

// loadIgnored takes the saved list; an unreadable file ignores nothing.
func (manager *Manager) loadIgnored() {
	if manager.camerasFile == "" {
		return
	}
	var serials []string
	if data, err := os.ReadFile(manager.ignoredFile()); err != nil || json.Unmarshal(data, &serials) != nil {
		return
	}
	manager.ignoredMu.Lock()
	defer manager.ignoredMu.Unlock()
	manager.ignored = map[string]bool{}
	for _, serial := range serials {
		manager.ignored[strings.ToUpper(serial)] = true
	}
}

// setIgnored remembers that the camera of that serial was deleted, or
// forgets it once it is added again.
func (manager *Manager) setIgnored(serial string, ignored bool) {
	serial = strings.ToUpper(serial)
	manager.ignoredMu.Lock()
	defer manager.ignoredMu.Unlock()
	if serial == "" || manager.ignored[serial] == ignored {
		return
	}
	if manager.ignored == nil {
		manager.ignored = map[string]bool{}
	}
	if ignored {
		manager.ignored[serial] = true
	} else {
		delete(manager.ignored, serial)
	}
	if manager.camerasFile == "" {
		return
	}
	// Not nil when empty: it would be written as null.
	serials := slices.AppendSeq([]string{}, maps.Keys(manager.ignored))
	slices.Sort(serials)
	data, err := json.Marshal(serials)
	if err == nil {
		err = writeFileSynced(manager.ignoredFile(), data)
	}
	if err != nil {
		slog.Error("Unable to save the ignored cameras", "error", err)
	}
}

var notStreamName = regexp.MustCompile(`[^a-z0-9]+`)

// serialStreamName names a camera's stream after its serial, as Home
// Assistant and the web page do; "" if it cannot be.
func serialStreamName(serial string) string {
	name := "netvue_" + strings.Trim(notStreamName.ReplaceAllString(strings.ToLower(serial), "_"), "_")
	if len(name) <= len("netvue_") || checkStreamName(name) != nil {
		return ""
	}
	return name
}

// followAccounts makes the cameras of the network and of the Netvue accounts
// the bridge's, each on the path that reaches it: the LAN when it answers a
// search there, the relay otherwise.
//   - A camera that answers the search and that the bridge does not have is
//     added (autoAddLAN), with or without an account.
//   - A camera an account lists, which does not answer, is added through the
//     relay (autoAddRelay, for the owned ones or all).
//   - Neither is added when it was deleted from the bridge.
//   - A relay camera that answers on the LAN moves there.
//   - A LAN camera without video for relayAfter, which does not answer the
//     search either, moves to the relay: a shorter outage is the LAN's to
//     recover from, at its own pace. Zero never moves it.
//
// It runs after each read of the cloud, so every checkInterval, with or
// without an account; the search runs only when one of these may apply.
//
// Between two reads it runs quick, at the reconnections' pace
// (retryMaxDelay): it adds nothing, and searches only for a camera whose path
// has just failed, a LAN camera down for relayAfter or a relay camera that
// came from the LAN and has no video. A camera thus changes path within one
// reconnection delay, not one checkInterval.
func (manager *Manager) followAccounts(ctx context.Context, quick bool) {
	manager.followMu.Lock()
	defer manager.followMu.Unlock()
	manager.cloud.mu.Lock()
	devices := maps.Clone(manager.cloud.devices)
	manager.cloud.mu.Unlock()
	if devices == nil {
		devices = map[string]listedDevice{}
	}
	type camera struct {
		host    string
		relayed bool
		down    bool
		// waiting: a relay camera come from the LAN, without video.
		waiting bool
	}
	cameras, hosts := map[string]camera{}, map[string]bool{}
	// A camera at an address whose serial is not known yet may be any of the
	// accounts': none is added through the relay next to it meanwhile.
	unidentified := false
	manager.mu.RLock()
	for host, session := range manager.cameras {
		hosts[host] = true
		if session.Metadata == nil || session.Metadata.SerialNumber == "" {
			unidentified = true
			continue
		}
		_, relayed := relaySerial(host)
		health := session.health
		down := manager.settings.relayAfter > 0 &&
			(session.lifecycle == stateSupervising || session.lifecycle == stateFailed) && health != nil &&
			!health.downSince.IsZero() && time.Since(health.downSince) >= manager.settings.relayAfter
		live := session.lifecycle == stateSupervising && health != nil && health.state == stateLive
		cameras[strings.ToUpper(session.Metadata.SerialNumber)] = camera{host, relayed, down,
			relayed && session.fromLAN && !live}
	}
	manager.mu.RUnlock()
	manager.ignoredMu.Lock()
	ignored := maps.Clone(manager.ignored)
	manager.ignoredMu.Unlock()

	// Through the relay, every camera an account lists, or only those it
	// owns: a share is not always asked for.
	relayed := func(device listedDevice) bool {
		return !quick && !unidentified &&
			(manager.settings.autoAddRelay == autoAddAll || manager.settings.autoAddRelay == autoAddOwned && device.owned)
	}
	// Any camera may be on the network: its adding searches, once per
	// checkInterval whatever asks for a check meanwhile, an added camera
	// among them: what answers a search cannot make the bridge search on.
	manager.ignoredMu.Lock()
	addLAN := !quick && manager.settings.autoAddLAN &&
		time.Since(manager.lastLANAdding) >= manager.settings.checkInterval
	manager.ignoredMu.Unlock()
	search := addLAN
	for serial, device := range devices {
		known, added := cameras[serial]
		search = search || known.down || known.waiting ||
			!quick && known.relayed || !added && !ignored[serial] && relayed(device)
	}
	// A relay camera no account lists any more is still looked for.
	for _, known := range cameras {
		search = search || known.waiting
	}
	// A search already runs for a client: the next read follows.
	if !search || !manager.discoveryMu.TryLock() {
		return
	}
	results, err := manager.discoverLAN(ctx, manager.source, manager.settings.discoveryDuration)
	if err == nil {
		results, err = manager.cacheDiscoveryResults(results)
	}
	manager.discoveryMu.Unlock()
	if err != nil {
		slog.Warn("Camera search failed; the Netvue accounts' cameras are followed at the next read", "error", err)
		return
	}
	if addLAN {
		// Counted from a search that answered: one that could not run, or that
		// failed, leaves the adding to the next check.
		manager.ignoredMu.Lock()
		manager.lastLANAdding = time.Now()
		manager.ignoredMu.Unlock()
	}
	// A serial is only what a device on the LAN announces: two that announce
	// the same one move or add nothing.
	found, claimed := map[string]string{}, map[string]int{}
	for _, result := range results {
		if result.Metadata != nil && result.Metadata.SerialNumber != "" {
			serial := strings.ToUpper(result.Metadata.SerialNumber)
			found[serial] = result.Host
			claimed[serial]++
			// A camera no account lists is known by what it announces.
			if _, listed := devices[serial]; !listed {
				devices[serial] = listedDevice{Device: cloud.Device{Serial: result.Metadata.SerialNumber}}
			}
		}
	}
	for serial, count := range claimed {
		if count > 1 {
			slog.Warn("Several devices announce the same serial on the network; its camera is left as it is")
			delete(found, serial)
			delete(devices, serial)
		}
	}
	for _, serial := range slices.Sorted(maps.Keys(devices)) {
		device := devices[serial]
		known, added := cameras[serial]
		host, onLAN := found[serial]
		relayHost := relayHostPrefix + device.Serial
		if _, valid := relaySerial(relayHost); !valid {
			relayHost = ""
		}
		target := ""
		switch {
		case !added && !ignored[serial] && onLAN && addLAN:
			target = host
		case !added && !ignored[serial] && !onLAN && relayed(device):
			target = relayHost
		case added && known.relayed && onLAN, added && !known.relayed && known.down && !onLAN:
			if target = host; !onLAN {
				target = relayHost
			}
		}
		if target == "" || hosts[target] {
			continue
		}
		hosts[target] = true
		if added {
			if _, err := manager.UpdateCamera(ctx, known.host, updateCameraRequest{Host: &target}); err != nil {
				slog.Warn("Unable to move a camera to the path that reaches it", "host", known.host, "to", target, "error", err)
			} else {
				slog.Info("Camera moved to the path that reaches it", "from", known.host, "host", target)
			}
			continue
		}
		name, stream := device.Name, serialStreamName(device.Serial)
		if !validCameraName(name) {
			name = ""
		}
		if stream == "" {
			continue
		}
		if _, _, err := manager.addAndSaveCamera(addCameraRequest{Host: target, StreamName: stream, Name: &name}); err != nil {
			slog.Warn("Unable to add a camera by itself", "host", target, "error", err)
		} else {
			slog.Info("Camera added by itself", "camera", cmp.Or(name, stream), "host", target)
		}
	}
}
