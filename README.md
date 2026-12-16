# Netvue Bridge

Use **Netvue** (Vigil) cameras locally, without the cloud: live view, sound,
microphone, detection and recording. The bridge talks to the cameras on the
LAN only; the cameras keep their own connection to the Netvue cloud.

Unofficial project, not affiliated with or endorsed by Netvue. The LAN
protocol was reverse-engineered and may stop working after a camera firmware
update.

```text
Netvue cameras ──(LAN, Netvue protocol)──► Go bridge netvue-bridge
                                             │ camera list (reference), web page
                                             │ API  127.0.0.1:8765 ◄──► HA integration (optional)
                                             │ RTSP 127.0.0.1:8554 /<stream> (1080p + sound + microphone), /<stream>_sd (360p)
                  ┌──────────────────────────┼──────────────────────────┐
                  ▼                          ▼                          ▼
     Frigate (detection,         Home Assistant via its go2rtc     Other RTSP players
     recording, playback)        (live view, microphone)           (VLC, NVR, go2rtc…)
```

**The bridge is enough on its own.** Add the cameras in its web page, then
read their streams `rtsp://127.0.0.1:8554/<stream>` and `…/<stream>_sd` in
Frigate, go2rtc, VLC, an NVR or any other RTSP player on the bridge's
machine. From another machine, the bridge needs a token and `--rtsp-listen`
([players on another machine](docs/network-and-security.md#players-and-recorders-on-another-machine)).
Home Assistant is not required.

**The Home Assistant integration is optional.** It adds the cameras to HA
(live view, microphone, diagnostics) and drives the bridge on top: the list is
synchronized both ways, with a single name per camera. Away from home, the
relay is set up in HA ([remote access](docs/remote-access.md)). Alerts on
phones come from the BP2 blueprint of
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

## Quick start

Before you start: the cameras are already set up with the Netvue app and
connected to the LAN, with H.264 video (the bridge does not read H.265)
([prerequisites](docs/installation.md#1-prerequisites)).

1. In Portainer, deploy [deployment/go-stack.yaml](deployment/go-stack.yaml)
   with `NETVUE_NODE` (the HA node) and `NETVUE_SOURCE` (the node's LAN IPv4).
   Without Swarm: the bridge alone with Docker Compose; on Home Assistant OS:
   the Netvue Bridge app ([Installation](docs/installation.md#2-deploy-the-bridge)).
2. Without Home Assistant: open the bridge's web page,
   `http://127.0.0.1:8765/` on its machine (from another computer:
   `ssh -L 8765:127.0.0.1:8765 <server>`), and add the cameras
   ([bridge alone](docs/bridge.md#web-interface)). With Home Assistant, this
   step is optional (the Home Assistant OS app has no web page): cameras are
   added in step 3.
3. With Home Assistant: in the Marketplace (formerly HACS), add the custom
   repository `https://github.com/mtx26/netvue-bridge` (category
   Integration), install
   **Netvue Bridge**, restart HA, then add the integration:

   [![Add the integration](https://my.home-assistant.io/badges/config_flow_start.svg)](https://my.home-assistant.io/redirect/config_flow_start/?domain=netvue_bridge)

   The bridge's cameras appear on their own; **Add camera** adds others, to
   the bridge too.

Detailed guide: [Installation](docs/installation.md).

## Tested with

The bridge has run every day since 2026-11-18, in its current RTSP
architecture with Frigate since 2026-12-08; today with:

- three Netvue Vigil cameras on the LAN, one of them on weak Wi-Fi;
- the bridge in a Portainer stack (Docker Swarm, amd64);
- Home Assistant 2026.12 (container), with the integration installed from the
  Marketplace: live view in its player, diagnostics, cameras linked to
  Frigate;
- Frigate 0.18.4: detection on the SD substream, recording, playback, AI
  descriptions with Gemini, microphone through Frigate's go2rtc, over 4G too;
- phone alerts on iOS and Android with the
  [`ha-blueprints`](https://github.com/mtx26/ha-blueprints) blueprints.

Tested offline only, not yet on real hardware:
[arm64 machines](https://github.com/mtx26/netvue-bridge/issues/16),
[the Home Assistant OS app](https://github.com/mtx26/netvue-bridge/issues/17),
[the microphone of Home Assistant 2026.12's own player](https://github.com/mtx26/netvue-bridge/issues/62),
and the bridge on another machine than Home Assistant.

Not tested (at most from the software's documentation, or an isolated test
for Homebridge):
[NAS, HomeKit, Google Cast, Echo Show and OBS](https://github.com/mtx26/netvue-bridge/issues/18),
and [other Netvue models](https://github.com/mtx26/netvue-bridge/issues/19).
Details per software: [compatibility](docs/compatibility.md).

## Documentation

Everything is in the **[documentation](docs/README.md)**: installation, use in Home
Assistant, network and security, remote access, Frigate, troubleshooting, how
it works, Go bridge, tests and protocol.

## Licence

Netvue Bridge is released under the [MIT licence](LICENSE). You may reuse it,
commercially too, if you keep the copyright and licence notice.

Third-party components keep their own licences. The bridge image holds
their texts under `/usr/share/licenses/`:

- Go libraries compiled into the bridge: gortsplib, mediacommon and pion
  under MIT; Google uuid, gorilla/websocket and the Go standard library
  under BSD.
- FFmpeg 8.1.4, built without GPL parts, under the LGPL 2.1 or later
  ([FFmpeg licence](https://ffmpeg.org/legal.html)). It is statically linked
  with the GNU C Library of Debian bookworm (LGPL 2.1 or later). Source: the
  release tarball
  [`ffmpeg-8.1.4.tar.gz`](https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.gz),
  checked by the SHA-256 and built with the `configure` options of the
  [Dockerfile](Dockerfile), unmodified; the C library is the Debian `glibc`
  source package. If either source is no longer available there, ask for it
  in an issue.
- The image's Debian `bookworm-slim` base keeps its package licences
  (`/usr/share/doc/*/copyright`).
- Home Assistant, Frigate and go2rtc are separate projects with their own
  licences.

## Security

By default, the bridge's API and RTSP listen on `127.0.0.1` without
authentication; outside the loopback interface, they require a token
([Network and security](docs/network-and-security.md)).
The Netvue LAN protocol is not encrypted, and a camera gives its local key to
any device on its network that asks: anyone on that network can watch the
cameras and use their speakers without the bridge. Use a trusted LAN and
never expose these ports. Synthetic tests prove neither compatibility with
all models nor long-term stability.

Report a vulnerability privately: see [SECURITY.md](SECURITY.md).
