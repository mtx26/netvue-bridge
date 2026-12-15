# Netvue Bridge

Use **Netvue** (Vigil) cameras locally, without the cloud: live view, sound,
microphone, detection and recording.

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
read their streams `rtsp://<host>:8554/<stream>` and `…/<stream>_sd` in
Frigate, go2rtc, VLC, an NVR or any other RTSP player. Home Assistant is not
required.

**The Home Assistant integration is optional.** It adds the cameras to HA
(live view, microphone, diagnostics) and drives the bridge on top: the list is
synchronized both ways, with a single name per camera. Away from home, the
relay is set up in HA ([remote access](docs/remote-access.md)). Alerts on
phones come from the BP2 blueprint of
[`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints).

## Quick start

1. In Portainer, deploy [deployment/go-stack.yaml](deployment/go-stack.yaml)
   with `NETVUE_NODE` (the HA node) and `NETVUE_SOURCE` (the node's LAN IPv4).
   Without Swarm: the bridge alone with Docker Compose; on Home Assistant OS:
   the Netvue Bridge app ([Installation](docs/installation.md#2-deploy-the-bridge)).
2. Open the bridge's web page, `http://127.0.0.1:8765/` on its host, and add
   the cameras ([bridge alone](docs/bridge.md#web-interface)).
3. With Home Assistant: in the Marketplace (formerly HACS), add the custom
   repository `https://github.com/mtx26/netvue-bridge` (category
   Integration), install
   **Netvue Bridge**, restart HA, then add the integration:

   [![Add the integration](https://my.home-assistant.io/badges/config_flow_start.svg)](https://my.home-assistant.io/redirect/config_flow_start/?domain=netvue_bridge)

   The bridge's cameras appear on their own; **Add camera** adds others, to
   the bridge too.

Detailed guide: [Installation](docs/installation.md).

## Tested with

The bridge has run every day since 2026-11-18 with:

- three Netvue Vigil cameras on the LAN, one of them on weak Wi-Fi;
- the bridge in a Portainer stack (Docker Swarm, amd64);
- Home Assistant 2026.12 (container), with the integration installed from the
  Marketplace: live view in its player, diagnostics, cameras added to Frigate;
- Frigate 0.18.4: detection on the SD substream, recording, playback, AI
  descriptions with Gemini, microphone through Frigate's go2rtc, over 4G too;
- phone alerts on iOS and Android with the
  [`ha-blueprints`](https://github.com/mtx26/ha-blueprints) blueprints.

Tested offline only, not yet on real hardware:
[arm64 machines](https://github.com/mtx26/netvue-bridge/issues/16),
[the Home Assistant OS app](https://github.com/mtx26/netvue-bridge/issues/17),
[NAS, HomeKit, Google Cast, Echo Show and OBS](https://github.com/mtx26/netvue-bridge/issues/18),
[other Netvue models](https://github.com/mtx26/netvue-bridge/issues/19),
[the microphone of Home Assistant 2026.12's own player](https://github.com/mtx26/netvue-bridge/issues/62),
and the bridge on another machine than Home Assistant. Details per software:
[compatibility](docs/compatibility.md).

## Documentation

Everything is in the **[documentation](docs/README.md)**: installation, use in Home
Assistant, network and security, remote access, Frigate, troubleshooting, how
it works, Go bridge, tests and protocol.

## Licence

Netvue Bridge is released under the [MIT licence](LICENSE). You may reuse it,
commercially too, if you keep the copyright and licence notice.

Third-party components keep their own licences:

- Go libraries: gortsplib, mediacommon, pion, astits and go-astikit under MIT;
  Google uuid, gorilla/websocket and golang.org/x under BSD.
- The bridge image ships FFmpeg, built without GPL parts, under the LGPL 2.1
  or later, on a Debian `bookworm-slim` base with its own package licences.
- Home Assistant, Frigate and go2rtc are separate projects with their own
  licences.

## Security

By default, the bridge's API and RTSP listen on `127.0.0.1` without
authentication; outside the loopback interface, they require a token
([Network and security](docs/network-and-security.md)).
The observed Netvue protocol is not encrypted: use a trusted LAN and never
expose these ports. Synthetic tests prove neither compatibility with all
models nor long-term stability.
