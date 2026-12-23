package netvue

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Relay packets around the LAN protocol (docs/netvue-protocol.md).
const (
	packetRelayLoginAck = 237
	packetRelayStarted  = 246
	packetRelayStopped  = 247
	packetRelayLogin    = 274
	packetRelayStop     = 275

	// relayTimeout bounds the connection to the relay and its login.
	relayTimeout = 10 * time.Second

	// relayCertificateName is the domain the relay's certificate names (Real,
	// a relay in Frankfurt, 2026-12-23); the ticket gives an address only.
	relayCertificateName = "nvts.co"
)

// ErrRelayUnavailable ends the supervisor: a ticket refused by the cloud or
// the relay, a relay that is not Netvue's, a camera that does not join. Each
// try asks the Netvue cloud, so the caller decides when the next one is.
var ErrRelayUnavailable = errors.New("Netvue relay session unavailable")

// ErrRelayUnreachable is an outage on the way to the relay, retried as a
// lost session is.
var ErrRelayUnreachable = errors.New("Netvue relay unreachable")

// RelayTicket opens one session through a Netvue relay.
type RelayTicket struct {
	// Address is the relay's TLS host:port.
	Address string
	Ticket  string
	// User is the account's lower-case user name.
	User string
}

// Relay reaches a camera through the Netvue cloud instead of the LAN.
type Relay struct {
	// Ticket asks the cloud for a ticket; each session takes a new one. An
	// error that is an ErrRelayUnavailable ends the supervisor, any other is
	// an outage.
	Ticket func(context.Context) (RelayTicket, error)
	// Roots check the relay's certificate; nil for the system's.
	Roots *x509.CertPool
	// CertificateName is the domain its certificate must name; empty for
	// Netvue's.
	CertificateName string
	// joinTimeout is how long the camera may take to join; zero for
	// videoStartupTimeout.
	joinTimeout time.Duration
}

// RunRelayObserved is RunContinuousObserved for a camera reached through the
// relay: the same LIVE session, video, audio and talkback, without discovery
// or local key.
func RunRelayObserved(
	ctx context.Context, relay Relay, output RTSPOutput, live *LiveTalkback, observe func(SessionEvent), quality int,
) error {
	publisher := newVideoPublisher(output)
	defer publisher.Close()
	runSession := func(ctx context.Context, observe func(SessionEvent)) error {
		return runSession(ctx, publisher, live, observe, quality, func(ctx context.Context) (net.Conn, bool, error) {
			conn, err := relay.connect(ctx)
			return conn, true, err
		})
	}
	return superviseObserved(ctx, output.logger(), runSession, output.retryPolicy(), waitForRetry, observe)
}

func relayFailure(kind error, reason string, err error) error {
	return atStage("relay", withReason(reason, fmt.Errorf("%w: %s: %w", kind, reason, err)))
}

// connect returns a connection on which the camera's session has started.
func (relay Relay) connect(ctx context.Context) (net.Conn, error) {
	ticket, err := relay.Ticket(ctx)
	if err != nil {
		if ctxErr := contextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		if errors.Is(err, ErrRelayUnavailable) {
			return nil, relayFailure(ErrRelayUnavailable, "no ticket", err)
		}
		return nil, relayFailure(ErrRelayUnreachable, "no ticket", err)
	}
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: relayTimeout}, Config: &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The ticket names the relay by address and its certificate names
		// Netvue's domain: the chain is checked for that domain, here, since
		// the address dialed cannot be. The app checks the chain alone (APK).
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			options := x509.VerifyOptions{Roots: relay.Roots, Intermediates: x509.NewCertPool(),
				DNSName: cmp.Or(relay.CertificateName, relayCertificateName)}
			for _, certificate := range state.PeerCertificates[1:] {
				options.Intermediates.AddCert(certificate)
			}
			if _, err := state.PeerCertificates[0].Verify(options); err != nil {
				return &tls.CertificateVerificationError{UnverifiedCertificates: state.PeerCertificates, Err: err}
			}
			return nil
		},
	}}
	conn, err := dialer.DialContext(ctx, "tcp", ticket.Address)
	if err != nil {
		if ctxErr := contextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		var untrusted *tls.CertificateVerificationError
		if errors.As(err, &untrusted) {
			return nil, relayFailure(ErrRelayUnavailable, "certificate refused", err)
		}
		return nil, relayFailure(ErrRelayUnreachable, "connection failed", err)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	fail := func(reason string, err error) (net.Conn, error) {
		stopCancel()
		_ = conn.Close()
		if ctxErr := contextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, relayFailure(ErrRelayUnavailable, reason, err)
	}
	login, err := json.Marshal(map[string]any{"clientID": ticket.User, "ticket": ticket.Ticket, "callType": 0})
	if err != nil {
		return fail("login", err)
	}
	_ = conn.SetDeadline(time.Now().Add(relayTimeout))
	if err := writeFull(conn, relayPacket(packetRelayLogin, login)); err != nil {
		return fail("login not sent", err)
	}
	// The relay acknowledges the login, then starts the session once the
	// camera has joined: never, for one asleep or offline.
	for accepted := false; ; {
		packet, err := ReadPacket(conn)
		if err != nil {
			if accepted {
				return fail("the camera did not join", err)
			}
			return fail("no login answer", err)
		}
		switch packet.Kind {
		case packetRelayLoginAck:
			var answer []json.RawMessage
			var ok bool
			if json.Unmarshal(packet.Body, &answer) != nil || len(answer) == 0 || json.Unmarshal(answer[0], &ok) != nil || !ok {
				return fail("login refused", fmt.Errorf("answer %.40s", packet.Body))
			}
			accepted = true
			_ = conn.SetDeadline(time.Now().Add(cmp.Or(relay.joinTimeout, videoStartupTimeout)))
		case packetRelayStarted:
			if !stopCancel() {
				return fail("canceled", context.Canceled)
			}
			_ = conn.SetDeadline(time.Time{})
			return &relayConn{Conn: conn}, nil
		case packetRelayStopped:
			return fail("session stopped", fmt.Errorf("answer %.40s", packet.Body))
		}
	}
}

func relayPacket(kind uint16, body []byte) []byte {
	packet := make([]byte, headerSize+len(body))
	binary.LittleEndian.PutUint32(packet[0:4], uint32(len(body)))
	binary.LittleEndian.PutUint16(packet[14:16], kind)
	copy(packet[headerSize:], body)
	return packet
}

// relayConn stops the relay session before closing, as the app does.
type relayConn struct {
	net.Conn
	once sync.Once
}

func (conn *relayConn) Close() error {
	conn.once.Do(func() {
		_ = conn.Conn.SetWriteDeadline(time.Now().Add(connectTimeout))
		_ = writeFull(conn.Conn, relayPacket(packetRelayStop, []byte("[0]")))
	})
	return conn.Conn.Close()
}
