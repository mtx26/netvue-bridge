# Historical observations

Facts reported by the owner; they do not necessarily describe the current
state of the devices or the network.

## Devices and network

- At the first scan, two cameras were announced as Netvue Vigil; model
  references unknown. No microSD card installed. Their firmware versions were
  read afterwards (phase 71, see [commands](./netvue-commands.md)).
- Both were reachable on the LAN during the first scan. A full TCP scan
  (1-65535) found only `5555/tcp` open; `23/tcp` and the standard RTSP port
  `554/tcp` were closed.
- `nmap -sV --version-light` identified no protocol on 5555; `freeciv?` was
  only a guess of the service name. One camera temporarily stopped responding
  during a later check: this does not prove a failure.
- HA runs on Debian/Docker. Its network access does not automatically give
  access to the unicast mobile-to-camera traffic.

## Hypotheses and unproven leads

- Some first-generation Vigil cameras would be based on Goke GK7101, with no
  proof for these devices: [Netvue comparison](https://www.netvue.com/blogs/netvue-blog/compare-netvue-cameras).
- [CamStream GK7101](https://github.com/Nicooow/netvue-camstream-GK7101)
  depends on a recording buffer on an SD card and on Linux root access;
  unavailable in the situation described.
- [Netvue-Hacks](https://github.com/WelterRocks/Netvue-Hacks) also requires
  prior Linux access; no direct support for 5555 demonstrated.
- The [Netvue](https://github.com/netvue) repositories and their
  [Android release page](https://resource.netvue.com/android/netvue/release.html)
  do not prove that a public video API exists.

## Questions resolved since

TCP/5555 carries the classic LAN protocol (login, LIVE, talkback); a route
with no root access and no SD card exists: this bridge. Still open: the
compatibility of other generations and models. The protocol facts and their
limits are in [netvue-protocol.md](./netvue-protocol.md).

## See also

- [Netvue LAN protocol](./netvue-protocol.md)
- [Documentation home](./README.md)
