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
	logins  []RelayLogin
	stops   int
}

// RelayLogin is a login the relay received.
type RelayLogin struct {
	ClientID, Ticket string
	CallType         int
	Accepted         bool
}

// StartRelay runs a relay for the lifetime of the test.
func StartRelay(t TB, camera *Camera) *Relay {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("relay key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay.test"}, DNSNames: []string{"relay.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("relay certificate: %v", err)
	}
	certificate, _ := x509.ParseCertificate(der)
	roots := x509.NewCertPool()
	roots.AddCert(certificate)
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		RequireIntegration(t, "start simulated relay: %v", err)
		return nil
	}
	relay := &Relay{camera: camera, listener: listener, Roots: roots, tickets: map[string]bool{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go relay.serve(conn)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return relay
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
