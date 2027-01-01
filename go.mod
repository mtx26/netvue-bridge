module github.com/mtx26/netvue-bridge

go 1.26.0

toolchain go1.26.12

require (
	github.com/bluenviron/gortsplib/v5 v5.8.0
	github.com/bluenviron/mediacommon/v2 v2.11.0
	github.com/brutella/dnssd v1.2.14
	github.com/gorilla/websocket v1.5.3
	github.com/makiuchi-d/gozxing v0.1.1
	github.com/pion/opus v0.2.0
	github.com/pion/rtp v1.10.6
)

require (
	github.com/asticode/go-astikit v0.30.0 // indirect
	github.com/asticode/go-astits v1.17.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/miekg/dns v1.1.61 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pion/randutil v0.1.0 // indirect
	github.com/pion/rtcp v1.2.21 // indirect
	github.com/pion/sdp/v3 v3.0.20 // indirect
	github.com/pion/srtp/v3 v3.1.3 // indirect
	github.com/pion/transport/v5 v5.1.4 // indirect
	github.com/vishvananda/netlink v1.2.1-beta.2 // indirect
	github.com/vishvananda/netns v0.0.0-20200728191858-db3c7e526aae // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	golang.org/x/xerrors v0.0.0-20200804184101-5ec99f83aff1 // indirect
)

// v1.2.14 with brutella/dnssd#75 (link updates subscribed again after netlink
// ends them, mtx26/netvue-bridge#234); remove once a release includes it.
replace github.com/brutella/dnssd => github.com/mtx26/dnssd v1.2.15-0.20261226202938-b35ec12e8f80
