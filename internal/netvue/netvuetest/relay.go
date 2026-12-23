package netvuetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"sync"
	"time"
)

// Relay packet kinds (docs/netvue-protocol.md).
const (
	kindRelayLoginAck = 237
	kindRelayStarted  = 246
	kindRelayStopped  = 247
	kindRelayLogin    = 274
	kindRelayStop     = 275
)

// Relay is a fake Netvue relay in front of a simulated camera: a client that
// logs in with a ticket reaches the camera's LIVE protocol, with no local key.
type Relay struct {
	camera   *Camera
	listener net.Listener
	// Roots trust the relay's certificate, which names a domain and not the
	// address clients dial, as the real one.
	Roots *x509.CertPool

	mu      sync.Mutex
	tickets map[string]bool
	next    int
	absent  bool
	done    chan struct{}
	logins  []RelayLogin
	stops   int
}

// RelayLogin is a login the relay received.
type RelayLogin struct {
	ClientID, Ticket string
	CallType         int
	Accepted         bool
}

// StartRelay runs a relay for the lifetime of the test, with a certificate of
// its own.
func StartRelay(t TB, camera *Camera) *Relay {
	t.Helper()
	certificate, roots, err := Certificate("relay.test")
	if err != nil {
		t.Fatalf("relay certificate: %v", err)
	}
	relay, err := ListenRelay(camera, "127.0.0.1:0", certificate)
	if err != nil {
		RequireIntegration(t, "start simulated relay: %v", err)
		return nil
	}
	relay.Roots = roots
	t.Cleanup(relay.Close)
	return relay
}

// ListenRelay runs a relay at address until Close.
func ListenRelay(camera *Camera, address string, certificate tls.Certificate) (*Relay, error) {
	listener, err := tls.Listen("tcp4", address, &tls.Config{Certificates: []tls.Certificate{certificate}})
	if err != nil {
		return nil, err
	}
	relay := &Relay{camera: camera, listener: listener, tickets: map[string]bool{}, done: make(chan struct{})}
	go func() {
		defer close(relay.done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go relay.serve(conn)
		}
	}()
	return relay, nil
}

// Close stops the relay's listener.
func (r *Relay) Close() {
	_ = r.listener.Close()
	<-r.done
}

// Certificate makes a self-signed authority that is also a server
// certificate for names, and the pool that trusts it.
func Certificate(names ...string) (tls.Certificate, *x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, roots, nil
}

// Address is the relay's TLS address.
func (r *Relay) Address() string { return r.listener.Addr().String() }

// Ticket issues a ticket good for one login.
func (r *Relay) Ticket() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	ticket := fmt.Sprintf("ticket-%d", r.next)
	r.tickets[ticket] = true
	return ticket
}

// SetCameraAbsent makes the camera never join the sessions, as an asleep or
// offline one: logins are accepted and no session starts.
func (r *Relay) SetCameraAbsent(absent bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.absent = absent
}

// Logins are the logins received, in order.
func (r *Relay) Logins() []RelayLogin {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]RelayLogin(nil), r.logins...)
}

// Stops counts the sessions their client stopped before closing.
func (r *Relay) Stops() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stops
}

func (r *Relay) serve(conn net.Conn) {
	defer conn.Close()
	flag, kind, body, err := ReadPacket(conn)
	var login struct {
		ClientID string `json:"clientID"`
		Ticket   string `json:"ticket"`
		CallType int    `json:"callType"`
	}
	if err != nil || flag != 0 || kind != kindRelayLogin || json.Unmarshal(body, &login) != nil {
		return
	}
	r.mu.Lock()
	accepted := r.tickets[login.Ticket]
	delete(r.tickets, login.Ticket)
	absent := r.absent
	r.logins = append(r.logins, RelayLogin{login.ClientID, login.Ticket, login.CallType, accepted})
	r.mu.Unlock()
	if !accepted {
		_, _ = conn.Write(Packet(kindRelayLoginAck, 0, []byte("[false,2]")))
		return
	}
	if _, err := conn.Write(Packet(kindRelayLoginAck, 0, []byte("[true,0]"))); err != nil {
		return
	}
	if absent {
		// Until the client gives up.
		_, _, _, _ = ReadPacket(conn)
		return
	}
	// The real relay's session start has an empty body.
	if _, err := conn.Write(Packet(kindRelayStarted, 0, nil)); err != nil {
		return
	}
	if r.camera.serveLoggedIn(conn) {
		r.mu.Lock()
		r.stops++
		r.mu.Unlock()
	}
}

// StopSessions makes the relay end every session with the application's
// type 247 (APK); the real one's body was never observed.
func (r *Relay) StopSessions(body []byte) {
	r.camera.mu.Lock()
	defer r.camera.mu.Unlock()
	for conn := range r.camera.conns {
		_, _ = conn.Write(Packet(kindRelayStopped, 0, body))
	}
}

// Rejoin tells every session that another client joined the camera's (type
// 246, Real).
func (r *Relay) Rejoin() {
	r.camera.mu.Lock()
	defer r.camera.mu.Unlock()
	for conn := range r.camera.conns {
		_, _ = conn.Write(Packet(kindRelayStarted, 0, nil))
	}
}
