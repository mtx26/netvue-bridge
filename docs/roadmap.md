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
| 🧪 | Readers kept across reconnections ([#96](https://github.com/mtx26/netvue-bridge/issues/96)) | The RTSP path stays published from one session to the next, and closes after a session without an image: readers that wait longer than the pause (10 s for Frigate's FFmpeg) see a pause instead of EOF then 404. Tested offline with a Go reader and an FFmpeg reader with Frigate's options. Real validation: Frigate's `crashed unexpectedly` count for Entrance over 24 h (466 in 10 h with 1.3.0); the camera's Wi-Fi stays the root cause |
| 🧪 | Bridge on another machine ([#13](https://github.com/mtx26/netvue-bridge/issues/13), closed) | API token (`NETVUE_API_TOKEN_FILE`) required on all routes; API and RTSP outside the loopback only with it, remote RTSP readers authenticated by a password derived from the token; in HA, a "Connection to the bridge" section (URL and token) when adding and in Reconfigure, streams read on the bridge host, cameras kept. Tested between containers on an internal network (API and RTSP). HA reauthentication when the bridge refuses the token (1.2.0, [#75](https://github.com/mtx26/netvue-bridge/issues/75)): validated in real use on 2026-12-19 with a token added to the production bridge, API and RTSP still on the loopback (HA asked for the token by itself and kept the cameras). Remaining: real test on two machines |
| 🧪 | Remote Frigate after a token change ([#78](https://github.com/mtx26/netvue-bridge/issues/78)) | Implemented: at each Netvue Bridge load and Frigate start, the Frigate URLs of the offered cameras' bridge streams get the new token's RTSP password, camera by camera and go2rtc stream by stream, once the bridge accepts HA's token ([frigate.md](./frigate.md#new-bridge-token)). Tested against a fake Frigate written from Frigate 0.18.4's API. Remaining: one real token change with a Frigate on another machine |
| 🧪 | Compatibility ([#18](https://github.com/mtx26/netvue-bridge/issues/18)) | [compatibility.md](./compatibility.md): one row per software or protocol, one cell per function and evidence level; guide [recorders.md](./recorders.md). In real use: Frigate, Home Assistant's player (go2rtc), the bridge's web page. Isolated (phase 78, players on another machine, [#14](https://github.com/mtx26/netvue-bridge/issues/14)): FFmpeg, VLC, go2rtc, MediaMTX, four NVRs and Scrypted read HD and `_sd`, 401 without credentials, UDP refused (461), simultaneous readers; after an outage NVRs, relays and Scrypted reconnect, FFmpeg and VLC do not. Remaining in real use: Synology and QNAP NAS, Google Cast, Nest Hub, Echo Show, OBS, Agent DVR 8.x added through its interface, players on a second machine, the web live view per browser. HomeKit and HKSV: not tested, dropped (owner's decision, 2026-12-19). Limit: the remote RTSP password also opens the microphone (read-only user not planned, [#61](https://github.com/mtx26/netvue-bridge/issues/61)) |
| 🔄 | LAN command inventory ([#19](https://github.com/mtx26/netvue-bridge/issues/19)) | [netvue-commands.md](./netvue-commands.md): each app function with its LAN command, implementation, evidence level and proposed test. `Q6`/`Q7` settings known only from the APK: a real read-only test on 2026-12-15 (one camera) got no `A=6` answer; events through the cloud only. Remaining: decompile the app modules that carry `Q6`/`Q7`, bounded real tests with authorization (read, write, read back), other Netvue models |
| 🧪 | Home Assistant OS app ([#17](https://github.com/mtx26/netvue-bridge/issues/17)) | `repository.yaml` and the app `deployment/home-assistant-app/netvue_bridge`, built by the Supervisor from the stable image `X.Y.Z`; host network, `source`, `rtsp_port`, `sub_stream`, `api_token` and `listen_lan` options, bridge under its own user. Supervisor simulated between containers (refusal without a source, camera connected, `cameras.json` kept across restart); the CI builds and starts the app on amd64 and arm64 before publishing. Remaining: a real HA OS (install, add a camera, live view, settings kept after a restart, update and restore; amd64 or aarch64), with HA OS's Frigate app (not on the host network: unsupported today) |
| 🧪 | English documentation ([#29](https://github.com/mtx26/netvue-bridge/issues/29)) | Documentation and README in English since 2026-12-16; the integration, the web page and the Home Assistant OS app stay in French and English. Remaining: a fresh installation on a blank machine by following the guide (Compose or Portainer, Home Assistant, Frigate), noting every gap |
| 🧪 | Bridge, camera reference ([#52](https://github.com/mtx26/netvue-bridge/issues/52), closed) | Since 0.24.0 the bridge's list is the only one and HA follows it in both directions. Tested offline. In real use on 2026-12-15: update of the three production cameras (none added or renamed wrongly, bridge 0.26 on the production `cameras.json`), web page used by the owner. Remaining: record that the update kept the `entity_id` values and stream names, rerun `scripts/restore-check.sh` since 0.24 |

## 2. Audio

| State | Feature | Goal |
|---|---|---|
| 🧪 | Microphone through Home Assistant 2026.12's go2rtc, forced relay ([#62](https://github.com/mtx26/netvue-bridge/issues/62)) | Native talkback validated on 2026-12-09 with HA 2026.11, through the bridge's TURN (removed in 0.24.0: the relay is set up in HA, [#53](https://github.com/mtx26/netvue-bridge/issues/53), [remote access](./remote-access.md)). go2rtc 1.10 sends the backchannel SETUP twice then reconnects without delay ([go2rtc#2860](https://github.com/AlexxIT/go2rtc/issues/2860)); since 0.25.1 the bridge delays its 400 answer by 1 s (in production). On 4G on 2026-12-14: Frigate live view in about 0.5 s on the direct path, microphone through Frigate's go2rtc. Remaining in real use: microphone from HA 2026.12's native player on the LAN and on 4G, with no reconnection loop; 4G with the relay forced (time to open the stream, microphone) |

## 3. User experience

| State | Feature | Goal |
|---|---|---|
| 🧪 | README and documentation | README rewritten (purpose, My Home Assistant buttons, sequence diagram, install, configure, use, links); documentation in `docs/` (home, installation, HA use, remote access, Frigate, troubleshooting, how it works, bridge, tests), redundant guides merged, the outdated GitHub wiki disabled on 2026-12-16. Remaining: user review |
| ⬜ | Do without the Netvue app ([#58](https://github.com/mtx26/netvue-bridge/issues/58)) | From APK 5.27.0: the Vigil cameras in use are IoT cameras (`clientVersion` ≥ 100) with no local setting (`Q6` unanswered in real use on 2026-12-15); flip, exposure, night vision, Wi-Fi change, firmware, reboot and account linking go through the cloud ([netvue-commands.md](./netvue-commands.md), [netvue-cloud.md](./netvue-cloud.md)). Cloud read with a shared account works (2026-12-15). Wi-Fi QR code for setup implemented in [PR #74](https://github.com/mtx26/netvue-bridge/pull/74), which stays unmerged (owner's decision, 2026-12-19). Remaining: set up a reset camera without the app, change a camera's Wi-Fi from the bridge or document the fallback, write a setting through a shared account (authorization needed) and read it back, show the firmware version and report an update without installing it |
| 🧪 | `amd64` and `arm64` image ([#16](https://github.com/mtx26/netvue-bridge/issues/16)) | Cross-build without emulation (static Go and FFmpeg); the CI builds and starts the image natively on amd64 and arm64 before publishing; Compose example of the bridge alone. amd64 in production since 2026-11-18. Remaining: arm64 on a real ARM machine (startup, API, persistence after the container is recreated, video and sound of one camera), update then rollback outside production |
| 🔄 | Settings for other homes ([#105](https://github.com/mtx26/netvue-bridge/issues/105)) | Values chosen for this home become documented settings with today's value as default. Done, tested offline: RTSP and API addresses (`NETVUE_RTSP_LISTEN`, `NETVUE_LISTEN`, any RTSP port; HA follows it from the status, the health check from `NETVUE_LISTEN`); HA OS app options `rtsp_port`, `sub_stream`, `api_token`, `listen_lan` (simulated Supervisor); Frigate cameras follow Frigate's own `objects.track` and `detect.fps`, and detect on the main stream without the substream; Frigate's MQTT topic prefix read from its API, 5-minute wait for Frigate's API; session and health delays (`NETVUE_VIDEO_SILENCE_TIMEOUT`, `NETVUE_RETRY_MAX_DELAY`, `NETVUE_FAILED_RETRY_DELAY`, `NETVUE_STALE_AFTER`); talk limit and web page limits (`NETVUE_TALK_MAX_DURATION`, `NETVUE_WEB_SESSION_TTL`, `NETVUE_WEB_MAX_VIEWERS`); Swarm limits (`NETVUE_CPUS`, `NETVUE_MEMORY`). Remaining, low priority: LAN discovery timeout, private-address guard opt-out |
| 🔄 | Bridge web page redesign ([#113](https://github.com/mtx26/netvue-bridge/issues/113)) | Mockups approved by the owner (2026-12-22): camera tiles, state in words, ⋯ menu, add/edit and live view in dialogs above the list, two-step setup explaining the token, login saying which password and how to recover it; CSP without `unsafe-inline`. Merged ([#116](https://github.com/mtx26/netvue-bridge/pull/116)); checked in Chromium against simulated cameras (no page error or CSP violation) and by the owner on the simulator test bench. Camera images on the tiles (owner's variant: image and its time; once a minute while the page is visible), from `still.jpg` (FFmpeg decodes one keyframe; +1.8 MB of FFmpeg in the image), checked in Chromium against simulated cameras. Remaining: real cameras after the next release (stills included), live playback in a browser with H.264 |
| 💡 | Daylight saving time check | Make sure the system handles clock changes correctly and that events and statistics are timestamped correctly |

## Tracking rules

- Update the states after each development.
- Distinguish implementation from real validation.
- Add a feature when a new need appears.
- Avoid redundant features.
- Keep detailed technical decisions in the appropriate documents.
- Use this roadmap as the reference for the next phases.
