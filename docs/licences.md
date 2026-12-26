# Third-party licences

The bridge ships third-party components under their own licences. The bridge
image holds their texts under `/usr/share/licenses/`, and each release's
executable archive under `licenses/`.

| Component | Licence | Notes |
|---|---|---|
| Go libraries compiled into the bridge: gortsplib, mediacommon, pion | MIT | Parts of pion/opus are also under BSD-2-Clause or BSD-3-Clause. |
| brutella/dnssd | MIT | The mDNS announcement (the mtx26/dnssd fork until brutella/dnssd#75 is released). |
| Google uuid, gorilla/websocket, miekg/dns, the Go standard library | BSD | |
| vishvananda/netlink and netns | Apache 2.0 | Used by brutella/dnssd. |
| FFmpeg 8.1.4 | LGPL 2.1 or later ([FFmpeg licence](https://ffmpeg.org/legal.html)) | Source: [`ffmpeg-8.1.4.tar.gz`](https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.gz), unmodified. The [Dockerfile](../Dockerfile) checks its SHA-256 and builds it without GPL parts. |
| GNU C Library of Debian bookworm | LGPL 2.1 or later | FFmpeg links it statically. Source: the Debian bookworm `glibc` source package ([snapshot.debian.org](https://snapshot.debian.org/package/glibc/)). |
| Debian `bookworm-slim` base of the image | Each package's own licence | Texts in `/usr/share/doc/*/copyright`. |

If a source above is no longer available, ask for it in an issue.

Home Assistant, Frigate and go2rtc are separate projects with their own
licences.
