# Netvue Bridge documentation

Documentation home: where to start depending on what you want to do.
**Netvue Bridge** makes Netvue (Vigil) cameras usable locally, without the
cloud, in Home Assistant and Frigate.

## User

In reading order:

| Page | For… |
|---|---|
| [Installation](./installation.md) | Deploy the bridge (Portainer stack, Docker Compose or HA OS app), install Netvue Bridge through the Marketplace, add the cameras, update, back up |
| [Network and security](./network-and-security.md) | Who can reach the bridge; a token that keeps the API to Home Assistant when other containers share the host network; bridge or players on another machine (token, RTSP password) |
| [Use in Home Assistant](./home-assistant.md) | Manage the cameras, understand the entities and the diagnosis, watch and talk, create an alert |
| [Frigate](./frigate.md) | Object detection, recording and playback; alerts on phones with the BP2 blueprint of [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) |
| [AI descriptions](./frigate-ai.md) | Optional: have an AI describe objects in Frigate (local or remote), JSON answer read by the blueprints |
| [Remote access](./remote-access.md) | Microphone and video away from home: relay set up in Home Assistant |
| [Troubleshooting](./troubleshooting.md) | Find the cause of a problem from the symptom, read the logs |
| [Migration from Netvue Local](./migration-netvue-local.md) | Move from the old Netvue Local integration to Netvue Bridge |
| [Recorders and other software](./recorders.md) | Agent DVR, ZoneMinder, Shinobi, motionEye, Scrypted, go2rtc, MediaMTX, VLC: proven settings and limits |

## Developer

| Page | For… |
|---|---|
| [How it works](./how-it-works.md) | Understand the architecture, the life cycle of a camera, video, sound and microphone, security |
| [Go bridge](./bridge.md) | Reference: commands, options, variables, ports, HTTP API and validation, web interface, RTSP server, video limits |
| [Tests and development](./testing.md) | Build, run the Go and HA tests (including with Docker), simulator, CI, versions and delivery |
| [Migration from Netvue Local](./migration-netvue-local.md#developer-reference) | How the migration runs, inventory of the moved settings and their former location |
| [Compatibility](./compatibility.md) | Software that reads, records or uses the streams, and level of evidence |
| [Third-party licences](./licences.md) | Licences of the libraries, FFmpeg and the image base shipped with the bridge |
| [Roadmap](./roadmap.md) | What remains to develop or to validate in real use |
| [UML diagrams](../uml/README.md) | Architecture and sequence diagrams |
| [AGENTS.md](../AGENTS.md) | Common contribution rules |

The old phase reports were removed on 2026-12-16; the pages cite them by permanent link, and the last version is [in the Git history](https://github.com/mtx26/netvue-bridge/tree/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings).

## Protocol reference

| Page | Content |
|---|---|
| [Netvue LAN protocol](./netvue-protocol.md) | Established facts, evidence and limits of the protocol |
| [LAN client specification](./netvue-lan-client-spec.md) | What is needed to rebuild a client: envelope, discovery, login, LIVE, media, microphone |
| [Commands by function](./netvue-commands.md) | What works on the LAN, what requires the cloud, evidence and tests to authorize ([#19](https://github.com/mtx26/netvue-bridge/issues/19)) |
| [Netvue cloud and onboarding](./netvue-cloud.md) | Onboarding, REST API and AWS IoT of the app, to do without them ([#58](https://github.com/mtx26/netvue-bridge/issues/58)) |
| [Connections and reconnections](./netvue-connections-and-reconnection.md) | Timeouts, watchdog, reconnections |
| [Historical observations](./observations.md) | Initial findings on the cameras and unproven leads |

These pages label each fact: **APK** (confirmed by analysis of the app),
**Real** (observed on a real camera), **Go** (implementation choice) or
**Hypothesis** (unverified). The
[compatibility](./compatibility.md#levels-of-evidence) matrix uses its own
levels for third-party software (`real`, `isolated`, `auto`, `doc`, `partial`,
`incompatible`, `not tested`).

## Glossary

| Term | Meaning |
|---|---|
| Bridge | The Go program `netvue-bridge`, the only one that speaks the Netvue protocol; it serves each camera over RTSP like an IP camera |
| Session | Supervised connection of the bridge to a camera (discovery, login, LIVE); two per camera in HD (main stream and `_sd` substream), a single one in SD |
| LIVE | Request for a live stream from the camera (Netvue command `Q=3`) |
| IDR, SPS/PPS | H.264 full frame and its parameters, needed to start playing a stream |
| `A=11` | Error returned by the camera, most often its session limit |
| Main stream | `rtsp://127.0.0.1:8554/netvue_…`: 1080p, sound, microphone |
| `_sd` substream | `…_sd`: 360p without sound, read by Frigate for detection |
| Backchannel | RTSP return channel (ONVIF standard) through which a player sends the microphone to the camera |
| go2rtc | Media server built into Home Assistant (and Frigate) that reads the RTSP and serves it to the browser over WebRTC |
| TURN | Network relay, set up in Home Assistant, that carries the WebRTC media when the browser cannot reach the server directly |
| Frigate | Open source NVR: object detection, recording, playback |
| Netvue Bridge config entry | The integration's single config entry in HA; each camera is a subentry of it |
| Node, stack | Docker Swarm machine, and set of services deployed by Portainer |
| API token | Bridge secret (`NETVUE_API_TOKEN_FILE`), required outside the loopback interface; on the loopback, it keeps the API to Home Assistant |
| Marketplace | Home Assistant's integration store (formerly HACS), which follows the versions published on GitHub |
