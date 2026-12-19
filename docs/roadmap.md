# Netvue Bridge — Roadmap

## Goal

Build a local Netvue to RTSP and Home Assistant gateway that is reliable,
fast, modular and simple to install.

## States

- 🧪 Implemented, real validation needed
- 🔄 In development
- ⬜ To do
- 💡 To study
- Finished work is removed from the tables; the remaining rows are the
  developments or validations still needed. Earlier rows stay in the Git
  history ([last version with them](https://github.com/mtx26/netvue-bridge/blob/f6027cb33a4c5643def5a8a676d88ab2cf81ebb1/docs/roadmap.md)).

## 1. Reliability and integration

| State | Feature | Goal |
|---|---|---|
| 💡 | Additional device information | Study model, hardware version, MAC, Wi-Fi/Ethernet IP, owner and cloud state; sources and local feasibility to check, with no mandatory cloud dependency |
| 💡 | Late first IDR on weak Wi-Fi | 1.2.0 counts the audio wait from the first IDR: Entrance's publication restarts went from 73 for 138 publications in the 37 h before the update to 3 for 141 in the 24 h after (2026-12-18). In those 24 h Entrance had more session errors of every kind (1.2 to 2 times), and `no publication before startup deadline` went from about 10 to 23 a day: check whether the audio wait delays a late first IDR's publication |
| 🔄 | Simultaneous camera outages | In production on 2026-12-16, the three cameras, on two Wi-Fi networks, lose their connection within 200 ms of each other on a grid of about 19 min, about ten times a day; the bridge recovers each time without intervention. Not a bridge fault: the cause is on the network side, most likely a periodic action of the router or of its 2.4 GHz radio (cloud cause not excluded). Diagnostic pings of a 2.4 GHz device and of the router every 20 s since 2026-12-16. None since 2026-12-16 19:21 UTC (bridge logs up to 2026-12-17 21:00 UTC), the evening when Frigate's memory limit went from 4 to 6 GB; cause not established. Router settings (automatic channel, group key renewal) to check if they come back |
| 🧪 | Bridge on another machine ([#13](https://github.com/mtx26/netvue-bridge/issues/13), closed) | API token (`NETVUE_API_TOKEN_FILE`) required on all routes; API and RTSP outside the loopback only with it, remote RTSP readers authenticated by a password derived from the token; in HA, a "Connection to the bridge" section (URL and token) when adding and in Reconfigure, streams read on the bridge host, cameras kept. Tested between containers on an internal network (API and RTSP). HA reauthentication when the bridge refuses the token (1.2.0, [#75](https://github.com/mtx26/netvue-bridge/issues/75)): validated in real use on 2026-12-19 with a token added to the production bridge, API and RTSP still on the loopback (HA asked for the token by itself and kept the cameras). Remaining: real test on two machines |
| ⬜ | Remote Frigate after a token change ([#78](https://github.com/mtx26/netvue-bridge/issues/78)) | Frigate keeps the RTSP password the integration wrote when it offered the camera, so a Frigate on another machine than the bridge fails with 401 after a token change (workaround in [troubleshooting](./troubleshooting.md#connection-refused-401-421)). Not designed yet: after reauthentication or Reconfigure, rewrite only the Frigate URLs of this bridge's streams (find them safely, Frigate restart, URLs already edited by hand). Validation: fake Frigate of `tests/ha`, then one real token change with a remote Frigate |
| 🧪 | Compatibility ([#18](https://github.com/mtx26/netvue-bridge/issues/18)) | [compatibility.md](./compatibility.md): one row per software or protocol, one cell per function and evidence level; guide [recorders.md](./recorders.md). In real use: Frigate, Home Assistant's player (go2rtc), Advanced Camera Card, the bridge's web page. Isolated (phase 78, players on another machine, [#14](https://github.com/mtx26/netvue-bridge/issues/14)): FFmpeg, VLC, go2rtc, MediaMTX, four NVRs and Scrypted read HD and `_sd`, 401 without credentials, UDP refused (461), simultaneous readers; after an outage NVRs, relays and Scrypted reconnect, FFmpeg and VLC do not. Remaining in real use: Synology and QNAP NAS, Google Cast, Nest Hub, Echo Show, OBS, Agent DVR 8.x added through its interface, players on a second machine, the web live view per browser. HomeKit and HKSV: not tested, dropped (owner's decision, 2026-12-19). Limit: the remote RTSP password also opens the microphone (read-only user not planned, [#61](https://github.com/mtx26/netvue-bridge/issues/61)) |
| 🔄 | LAN command inventory ([#19](https://github.com/mtx26/netvue-bridge/issues/19)) | [netvue-commands.md](./netvue-commands.md): each app function with its LAN command, implementation, evidence level and proposed test. `Q6`/`Q7` settings known only from the APK: a real read-only test on 2026-12-15 (one camera) got no `A=6` answer; events through the cloud only. Remaining: decompile the app modules that carry `Q6`/`Q7`, bounded real tests with authorization (read, write, read back), other Netvue models |
| 🧪 | Home Assistant OS app ([#17](https://github.com/mtx26/netvue-bridge/issues/17)) | `repository.yaml` and the app `deployment/home-assistant-app/netvue_bridge`, built by the Supervisor from the stable image `X.Y.Z`; host network, `source` option, bridge under its own user. Supervisor simulated between containers (refusal without a source, camera connected, `cameras.json` kept across restart); the CI builds and starts the app on amd64 and arm64 before publishing. Remaining: a real HA OS (install, add a camera, live view, settings kept after a restart, update and restore; amd64 or aarch64), with HA OS's Frigate app (not on the host network: unsupported today) |
| 💡 | Protection of `v*` tags | Release channels in place ([#28](https://github.com/mtx26/netvue-bridge/issues/28)): tag `vX.Y.Z` → image `X.Y.Z` + `latest` and GitHub release, `main` → `edge`. Open decision: protect the `v*` tags (no tag rule on 2026-12-19) |
| 🧪 | English documentation ([#29](https://github.com/mtx26/netvue-bridge/issues/29)) | Documentation and README in English since 2026-12-16; the integration, the web page and the Home Assistant OS app stay in French and English. Remaining: a fresh installation on a blank machine by following the guide (Compose or Portainer, Home Assistant, Frigate), noting every gap |
| 🧪 | Bridge, camera reference ([#52](https://github.com/mtx26/netvue-bridge/issues/52), closed) | Since 0.24.0 the bridge's list is the only one and HA follows it in both directions. Tested offline. In real use on 2026-12-15: update of the three production cameras (none added or renamed wrongly, bridge 0.26 on the production `cameras.json`), web page used by the owner. Remaining: record that the update kept the `entity_id` values and stream names, rerun `scripts/restore-check.sh` since 0.24 |

## 2. Audio

| State | Feature | Goal |
|---|---|---|
| 🧪 | Microphone through Home Assistant 2026.12's go2rtc, forced relay ([#62](https://github.com/mtx26/netvue-bridge/issues/62)) | Native talkback validated on 2026-12-09 with HA 2026.11, through the bridge's TURN (removed in 0.24.0: the relay is set up in HA, [#53](https://github.com/mtx26/netvue-bridge/issues/53), [remote access](./remote-access.md)). go2rtc 1.10 sends the backchannel SETUP twice then reconnects without delay ([go2rtc#2860](https://github.com/AlexxIT/go2rtc/issues/2860)); since 0.25.1 the bridge delays its 400 answer by 1 s (in production). On 4G on 2026-12-14: Frigate live view in about 0.5 s on the direct path, microphone through Frigate's go2rtc. Remaining in real use: microphone from HA 2026.12's native player on the LAN and on 4G, with no reconnection loop; 4G with the relay forced (time to open the stream, microphone) |

## 3. Detection, recording and playback

| State | Feature | Goal |
|---|---|---|
| 🧪 | AI chosen in Frigate ([#26](https://github.com/mtx26/netvue-bridge/issues/26), closed) | Since 0.22.0 the integration no longer writes Frigate's AI; [guide](./frigate-ai.md) to the three paths (local Ollama, Gemini, OpenAI/Azure) and to the JSON fields read by BP1 and BP2. In production with Gemini. Remaining: a real Ollama test |
| 🧪 | Alerts through BP2 Frigate Smart Notifications ([ha-blueprints#9](https://github.com/mtx26/ha-blueprints/issues/9)) | BP2 of [`mtx26/ha-blueprints`](https://github.com/mtx26/ha-blueprints) sends the alerts since 0.23.0 ([#25](https://github.com/mtx26/netvue-bridge/issues/25)); in production since 2026-12-14, real alerts on iOS and Android on 2026-12-15. MQTT broker stopped 66 s during a real review on 2026-12-18: BP2 followed the review to its end (a review end that Frigate publishes during an outage is lost). Remaining: tap a notification and its Video button on iOS and Android (exact review), several rules in the real form. Open: a tap during an alert still in progress starts the video at the beginning ([ha-blueprints#10](https://github.com/mtx26/ha-blueprints/issues/10)) |

## 4. User experience

| State | Feature | Goal |
|---|---|---|
| ⬜ | Dashboard | Centralize the information |
| 🧪 | README and documentation | README rewritten (overview, diagram, quick start, link to the documentation); documentation in `docs/` (home, installation, HA use, remote access, Frigate, troubleshooting, how it works, bridge, tests), redundant guides merged, the outdated GitHub wiki disabled on 2026-12-16. Remaining: user review |
| 🔄 | Do without the Netvue app ([#58](https://github.com/mtx26/netvue-bridge/issues/58)) | From APK 5.27.0: the Vigil cameras in use are IoT cameras (`clientVersion` ≥ 100) with no local setting (`Q6` unanswered in real use on 2026-12-15); flip, exposure, night vision, Wi-Fi change, firmware, reboot and account linking go through the cloud ([netvue-commands.md](./netvue-commands.md), [netvue-cloud.md](./netvue-cloud.md)). Cloud read with a shared account works (2026-12-15). Wi-Fi QR code for setup implemented in [PR #74](https://github.com/mtx26/netvue-bridge/pull/74), which stays unmerged (owner's decision, 2026-12-19). Remaining: set up a reset camera without the app, change a camera's Wi-Fi from the bridge or document the fallback, write a setting through a shared account (authorization needed) and read it back, show the firmware version and report an update without installing it |
| 🧪 | `amd64` and `arm64` image ([#16](https://github.com/mtx26/netvue-bridge/issues/16)) | Cross-build without emulation (static Go and FFmpeg); the CI builds and starts the image natively on amd64 and arm64 before publishing; Compose example of the bridge alone. amd64 in production since 2026-11-18. Remaining: arm64 on a real ARM machine (startup, API, persistence after the container is recreated, video and sound of one camera), update then rollback outside production |
| 💡 | Daylight saving time check | Make sure the system handles clock changes correctly and that events and statistics are timestamped correctly |

## Tracking rules

- Update the states after each development.
- Distinguish implementation from real validation.
- Add a feature when a new need appears.
- Avoid redundant features.
- Keep detailed technical decisions in the appropriate documents.
- Use this roadmap as the reference for the next phases.
