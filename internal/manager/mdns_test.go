package manager

import (
	"net"
	"testing"
)

// The bridge announces itself only where another machine reaches it, on the
// interface of its source address, with the API's port and its identity.
func TestMDNSServiceFollowsTheListenAddress(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	loopback := ""
	interfaces, _ := net.Interfaces()
	for _, candidate := range interfaces {
		if candidate.Flags&net.FlagLoopback != 0 {
			loopback = candidate.Name
		}
	}
	if loopback == "" {
		t.Skip("no loopback interface")
	}
	// 127.0.0.1 stands for the LAN address: it is on an interface everywhere.
	service, wanted := mdnsService("127.0.0.1", "0.0.0.0:9765", id)
	if !wanted {
		t.Fatal("an API on all interfaces is not announced")
	}
	if service.Name != "Netvue Bridge" || service.Type != "_netvue-bridge._tcp" || service.Port != 9765 ||
		service.Host != "netvue-bridge-01234567" || len(service.Text) != 1 || service.Text["instance_id"] != id ||
		len(service.Ifaces) != 1 || service.Ifaces[0] != loopback {
		t.Errorf("service %+v", service)
	}
	for name, arguments := range map[string][3]string{
		"API on the loopback":       {"127.0.0.1", "127.0.0.1:8765", id},
		"source on no interface":    {"192.0.2.77", "0.0.0.0:8765", id},
		"no identity":               {"127.0.0.1", "0.0.0.0:8765", ""},
		"address without a port":    {"127.0.0.1", "0.0.0.0", id},
		"address that is not an IP": {"127.0.0.1", "bridge.local:8765", id},
	} {
		if _, wanted := mdnsService(arguments[0], arguments[1], arguments[2]); wanted {
			t.Errorf("%s: announced", name)
		}
	}
	// A short identity is used whole.
	if service, _ := mdnsService("127.0.0.1", "0.0.0.0:8765", "abc"); service.Host != "netvue-bridge-abc" {
		t.Errorf("host %q", service.Host)
	}
}
