package manager

import (
	"context"
	"log/slog"
	"net"
	"strconv"

	"github.com/brutella/dnssd"
)

// mdnsServiceType is the service Home Assistant looks for on the LAN (the
// integration's manifest, "zeroconf").
const mdnsServiceType = "_netvue-bridge._tcp"

// mdnsService is the bridge as it announces itself on the LAN: the API's
// port and the bridge's identity, on the interface of the source address
// alone (a Docker host has many others). None for an API on the loopback,
// which no other machine reaches.
func mdnsService(source, listenAddress, instanceID string) (dnssd.Config, bool) {
	host, portText, err := net.SplitHostPort(listenAddress)
	port, portErr := strconv.Atoi(portText)
	if ip := net.ParseIP(host); err != nil || portErr != nil || ip == nil || ip.IsLoopback() || instanceID == "" {
		return dnssd.Config{}, false
	}
	interfaces, _ := net.Interfaces()
	for _, candidate := range interfaces {
		addresses, _ := candidate.Addrs()
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok && network.IP.Equal(net.ParseIP(source)) {
				return dnssd.Config{
					Name: "Netvue Bridge", Type: mdnsServiceType, Port: port,
					// Its own host name: the machine's may already be announced, by Avahi for instance.
					Host:   "netvue-bridge-" + instanceID[:min(8, len(instanceID))],
					Text:   map[string]string{"instance_id": instanceID},
					Ifaces: []string{candidate.Name},
				}, true
			}
		}
	}
	return dnssd.Config{}, false
}

// announceMDNS answers for the service until ctx ends, then withdraws it. A
// failure only costs the discovery: the bridge is still added by its URL.
func announceMDNS(ctx context.Context, config dnssd.Config) {
	service, err := dnssd.NewService(config)
	var responder dnssd.Responder
	if err == nil {
		responder, err = dnssd.NewResponder()
	}
	if err == nil {
		_, err = responder.Add(service)
	}
	if err == nil {
		slog.Info("Bridge announced on the LAN (mDNS)", "interface", config.Ifaces[0], "port", config.Port)
		err = responder.Respond(ctx)
	}
	if ctx.Err() == nil {
		slog.Warn("mDNS announcement stopped: Home Assistant no longer finds the bridge by itself", "error", err)
	}
}
