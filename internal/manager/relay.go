package manager

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// A relay camera is reached through the Netvue cloud's relay instead of the
// LAN: it has no address, so "relay-" and its serial stand for it wherever a
// camera's host goes. Everything else is a camera's: stream, name, quality,
// sound, microphone, Netvue settings and sleep.
const (
	relayHostPrefix = "relay-"
	connectionRelay = "relay"
)

// relaySerial is the serial of a relay camera's host; false for an address.
func relaySerial(host string) (string, bool) {
	serial, found := strings.CutPrefix(host, relayHostPrefix)
	return serial, found && len(serial) <= 64 && validStreamName(serial)
}

// RelayCandidate is a camera of a Netvue account that the bridge can add as a
// relay camera.
type RelayCandidate struct {
	Host         string `json:"host"`
	Name         string `json:"name"`
	SerialNumber string `json:"serial_number"`
}

// relayCandidates lists the accounts' cameras that neither the bridge has nor
// the search just found on the LAN (found holds their upper-case serials). An
// account that does not answer offers nothing: the search is the LAN's first.
func (manager *Manager) relayCandidates(ctx context.Context, found map[string]bool) []RelayCandidate {
	manager.cloud.mu.Lock()
	var accounts []*cloudAccount
	for _, account := range manager.cloud.accounts {
		if account.status.State != cloudAuthenticationFailed {
			accounts = append(accounts, account)
		}
	}
	manager.cloud.mu.Unlock()
	known := manager.cameraSerials()
	candidates := []RelayCandidate{}
	for _, account := range accounts {
		devices, err := account.client.Devices(ctx)
		if err != nil {
			manager.noteLoginRefused(account, err)
			slog.Warn("Netvue account not read for the camera search", "error", err)
			continue
		}
		for _, device := range devices {
			serial := strings.ToUpper(device.Serial)
			if _, valid := relaySerial(relayHostPrefix + device.Serial); !valid || known[serial] || found[serial] {
				continue
			}
			known[serial] = true
			candidates = append(candidates, RelayCandidate{Host: relayHostPrefix + device.Serial, Name: device.Name,
				SerialNumber: device.Serial})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Host < candidates[j].Host })
	return candidates
}

// relayTicket asks the account that serves the camera for a ticket to its
// live session.
func (manager *Manager) relayTicket(ctx context.Context, serial string) (ticket netvue.RelayTicket, err error) {
	account, device, _, err := manager.cloudAccountFor(ctx, serial)
	defer func() { manager.noteLoginRefused(account, err) }()
	if err != nil {
		return netvue.RelayTicket{}, err
	}
	var granted cloud.RelayTicket
	if granted, err = account.client.RelayTicket(ctx, device); err != nil {
		return netvue.RelayTicket{}, err
	}
	return netvue.RelayTicket{Address: granted.Address, Ticket: granted.Ticket,
		User: strings.ToLower(account.client.Username())}, nil
}

// retryDelay is the wait before a failed session is tried again. Each try of
// a relay camera asks the Netvue cloud: it keeps the pace of the cloud reads.
func (manager *Manager) retryDelay(session *cameraSession) time.Duration {
	if _, relay := relaySerial(session.Host); relay {
		return max(manager.settings.failedRetry, manager.settings.cloudInterval)
	}
	return manager.settings.failedRetry
}
