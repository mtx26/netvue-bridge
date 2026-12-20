# Netvue Bridge

[![Open in the Marketplace](https://my.home-assistant.io/badges/hacs_repository.svg)](https://my.home-assistant.io/redirect/hacs_repository/?owner=mtx26&repository=netvue-bridge&category=integration)
[![Add the integration](https://my.home-assistant.io/badges/config_flow_start.svg)](https://my.home-assistant.io/redirect/config_flow_start/?domain=netvue_bridge)

[![Latest release](https://img.shields.io/github/v/release/mtx26/netvue-bridge)](https://github.com/mtx26/netvue-bridge/releases/latest)
[![CI on main](https://github.com/mtx26/netvue-bridge/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/mtx26/netvue-bridge/actions/workflows/ci.yml?query=branch%3Amain)

Netvue Bridge lets you use **Netvue** (Vigil) cameras locally, without the
cloud: live view, sound, microphone, detection and recording. The bridge talks
to the cameras on the LAN only and serves each one over RTSP, like an IP
camera. Home Assistant is optional. The cameras keep their own connection to
the Netvue cloud.

Unofficial project, not affiliated with or endorsed by Netvue. The bridge
speaks a reverse-engineered LAN protocol, which a camera firmware update may
break.

```mermaid
sequenceDiagram
    participant Camera as Netvue camera
    participant Bridge as netvue-bridge
    participant HA as Home Assistant integration (optional)
    participant Player as RTSP player (Frigate, go2rtc, VLC, NVR)
    HA->>Bridge: API on 127.0.0.1:8765: camera list, kept in sync both ways
    Bridge->>Camera: LAN, Netvue protocol: discovery, login, live
    Camera-->>Bridge: video and sound
    Player->>Bridge: RTSP over TCP on 127.0.0.1:8554: /#lt;stream#gt; (1080p, sound) or /#lt;stream#gt;_sd (360p)
    Bridge-->>Player: video, and sound on /#lt;stream#gt;
    Player->>Bridge: RTSP backchannel on /#lt;stream#gt;: microphone
    Bridge->>Camera: microphone sound to the speaker
```

## Install

1. Check that each camera is set up in the Netvue app, is on the LAN and
   sends H.264 video. The bridge does not read H.265
   ([prerequisites](docs/installation.md#1-prerequisites)).
2. Deploy the bridge ([deploy the bridge](docs/installation.md#2-deploy-the-bridge)):
   - Docker Swarm with Portainer: deploy
     [deployment/go-stack.yaml](deployment/go-stack.yaml) with
     `NETVUE_NODE` (the Home Assistant node) and `NETVUE_SOURCE` (that
     node's LAN IPv4).
   - Docker without Swarm: deploy the bridge alone with Docker Compose, also
     as a Portainer stack.
   - Linux without Docker: run the executable attached to each release.
   - Home Assistant OS: install the Netvue Bridge app, tested offline only
     ([#17](https://github.com/mtx26/netvue-bridge/issues/17)).
3. With Home Assistant: install **Netvue Bridge** with the first button above
   (Marketplace, category Integration), then restart Home Assistant.

## Configure

- With Home Assistant: add the integration with the second button. The
  bridge's cameras appear on their own; **Add camera** adds others, to the
  bridge too.
- Without Home Assistant: add the cameras in the bridge's web page,
  `http://127.0.0.1:8765/` on its machine. From another computer, open it
  through `ssh -L 8765:127.0.0.1:8765 <server>`
  ([web interface](docs/bridge.md#web-interface)). The Home Assistant OS app
  does not offer the web page (no ingress): add the cameras from Home
  Assistant.
- Players on another machine: give the bridge a token and `--rtsp-listen`
  ([network and security](docs/network-and-security.md#players-and-recorders-on-another-machine)).

## Use

- Read a camera in an RTSP player over TCP on the bridge's machine:
  `rtsp://127.0.0.1:8554/<stream>` (1080p by default, sound and microphone)
  or `rtsp://127.0.0.1:8554/<stream>_sd` (360p, no sound).
- Watch and talk in Home Assistant
  ([use in Home Assistant](docs/home-assistant.md)), also away from home
  ([remote access](docs/remote-access.md)).
- Detect, record and play back with Frigate ([Frigate](docs/frigate.md)).
  Phone alerts come from
  [mtx26/ha-blueprints](https://github.com/mtx26/ha-blueprints).

## Documentation

- [Documentation home](docs/README.md): installation, network and security,
  troubleshooting, how it works, Go bridge, tests and protocol.
- [Compatibility](docs/compatibility.md): the tested setup and each
  software's level of evidence.
- [Roadmap](docs/roadmap.md): what remains to develop or to validate in real
  use.

## Security

Keep the cameras on a trusted LAN: the Netvue LAN protocol is not encrypted,
and anyone on that network can watch them without the bridge. Never expose the
bridge's ports. Details: [network and security](docs/network-and-security.md).
Report a vulnerability privately: [SECURITY.md](SECURITY.md).

## Licence

Netvue Bridge is released under the [MIT licence](LICENSE). Third-party
components keep their own licences: see
[third-party licences](docs/licences.md).
