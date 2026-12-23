package netvue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/netvue/netvuetest"
)

// startRelay runs a simulated camera behind a relay, and the Relay that
// reaches it with a fresh ticket per session.
func startRelay(t *testing.T) (*netvuetest.Camera, *netvuetest.Relay, Relay) {
	t.Helper()
	camera := netvuetest.Start(t, netvuetest.Options{Host: netvuetest.AllocHost(simulatorGroup), Audio: true})
	server := netvuetest.StartRelay(t, camera)
	return camera, server, Relay{Roots: server.Roots, CertificateName: "relay.test", Ticket: func(context.Context) (RelayTicket, error) {
		return RelayTicket{Address: server.Address(), Ticket: server.Ticket(), User: "someone"}, nil
	}}
}

func runRelayAsync(t *testing.T, ctx context.Context, relay Relay, frames *atomic.Int64) (context.CancelFunc, <-chan error) {
	t.Helper()
	server, _ := startTestRTSPServer(t)
	ctx, cancel := context.WithCancel(ctx)
	done, stopped := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(stopped)
		done <- RunRelayObserved(ctx, relay, RTSPOutput{Server: server, Path: "/relay"}, NewLiveTalkback(),
			func(event SessionEvent) {
				if !event.FrameAt.IsZero() {
					frames.Add(1)
				}
			}, QualitySD)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("relay supervisor did not stop")
		}
	})
	return cancel, done
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A relay session logs in with the ticket, asks the camera for video and
// audio as on the LAN, publishes it and stops the session when it ends.
func TestRelaySessionPublishesAndStops(t *testing.T) {
	camera, server, relay := startRelay(t)
	var frames atomic.Int64
	cancel, done := runRelayAsync(t, simulatorContext(t, 15*time.Second), relay, &frames)
	waitFor(t, "published frames", func() bool { return frames.Load() >= 2 })

	logins := server.Logins()
	if len(logins) != 1 || !logins[0].Accepted || logins[0].ClientID != "someone" || logins[0].CallType != 0 {
		t.Fatalf("relay logins = %+v", logins)
	}
	state := camera.State()
	if state.Logins != 0 || state.LiveRequests != 1 || len(state.Qualities) != 1 || state.Qualities[0] != QualitySD {
		t.Fatalf("camera state = %+v, want one SD LIVE request and no local login", state)
	}
	waitFor(t, "audio", func() bool { return camera.State().AudioFrames > 0 })

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("supervisor error = %v", err)
	}
	waitFor(t, "session stop", func() bool { return server.Stops() == 1 })
}

// The relay ending the session (type 247) is an outage like another: the
// supervisor comes back with a new ticket.
func TestRelayStoppedSessionReconnectsWithNewTicket(t *testing.T) {
	_, server, relay := startRelay(t)
	var frames atomic.Int64
	runRelayAsync(t, simulatorContext(t, 20*time.Second), relay, &frames)
	waitFor(t, "published frames", func() bool { return frames.Load() >= 2 })
	server.StopSessions()
	waitFor(t, "second login", func() bool { return len(server.Logins()) == 2 })
	logins := server.Logins()
	if !logins[1].Accepted || logins[1].Ticket == logins[0].Ticket {
		t.Fatalf("relay logins = %+v, want a second accepted login with another ticket", logins)
	}
	seen := frames.Load()
	waitFor(t, "frames after the reconnection", func() bool { return frames.Load() > seen+1 })
}

// What the supervisor must not hammer the cloud with ends it: a refused
// ticket, a camera that does not join, a failing cloud, an untrusted relay.
func TestRelayFailuresEndTheSupervisor(t *testing.T) {
	for name, change := range map[string]func(*netvuetest.Relay, *Relay){
		"refused ticket": func(server *netvuetest.Relay, relay *Relay) {
			relay.Ticket = func(context.Context) (RelayTicket, error) {
				return RelayTicket{Address: server.Address(), Ticket: "unknown", User: "someone"}, nil
			}
		},
		"camera absent": func(server *netvuetest.Relay, relay *Relay) {
			server.SetCameraAbsent(true)
			relay.joinTimeout = 200 * time.Millisecond
		},
		"cloud failure": func(_ *netvuetest.Relay, relay *Relay) {
			relay.Ticket = func(context.Context) (RelayTicket, error) { return RelayTicket{}, errors.New("cloud down") }
		},
		"untrusted relay": func(_ *netvuetest.Relay, relay *Relay) { relay.Roots = nil },
		// A certificate of a trusted authority for another domain.
		"relay of another name": func(_ *netvuetest.Relay, relay *Relay) { relay.CertificateName = "" },
	} {
		t.Run(name, func(t *testing.T) {
			camera, server, relay := startRelay(t)
			change(server, &relay)
			var frames atomic.Int64
			_, done := runRelayAsync(t, simulatorContext(t, 15*time.Second), relay, &frames)
			select {
			case err := <-done:
				if !errors.Is(err, ErrRelayUnavailable) {
					t.Fatalf("supervisor error = %v, want ErrRelayUnavailable", err)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("supervisor kept running")
			}
			if logins := server.Logins(); len(logins) > 1 {
				t.Fatalf("%d relay logins, want one at most", len(logins))
			}
			if requests := camera.State().LiveRequests; requests != 0 {
				t.Fatalf("%d LIVE requests, want none", requests)
			}
		})
	}
}
