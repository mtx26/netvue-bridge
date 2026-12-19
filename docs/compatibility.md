# Compatibility: players, home automation and recorders

Ticket [#18](https://github.com/mtx26/netvue-bridge/issues/18). The bridge serves
each camera as a standard RTSP IP camera:

| Stream | Content |
|---|---|
| `rtsp://<host>:8554/<name>` | H.264 (camera resolution, 1080p), AAC (8 kHz on the cameras tested) or PCM, ONVIF backchannel in Opus for the microphone |
| `…/<name>_sd` | H.264 360p, no sound and no microphone. A camera in `sd` quality serves the same 360p stream on both paths, with sound and microphone |

RTSP over **TCP** only. From another machine: `--rtsp-listen`, a token and
the `netvue` user ([network and security](./network-and-security.md#players-and-recorders-on-another-machine)).
Settings proven per software: [Recorders and other software](./recorders.md).

## Tested setup

In real use:

- three Netvue Vigil cameras on the LAN, one of them on weak Wi-Fi;
- the bridge in a Portainer stack (Docker Swarm, amd64);
- Home Assistant 2026.12 (container), with the integration installed from the
  Marketplace: live view in its player, diagnostics, cameras linked to
  Frigate;
- Frigate 0.18.4: detection on the SD substream, recording, playback, AI
  descriptions with Gemini, microphone through Frigate's go2rtc, over 4G too;
- phone alerts on iOS and Android with the
  [`ha-blueprints`](https://github.com/mtx26/ha-blueprints) blueprints.

Tested offline only:
[arm64 machines](https://github.com/mtx26/netvue-bridge/issues/16),
[the Home Assistant OS app](https://github.com/mtx26/netvue-bridge/issues/17),
[the microphone of Home Assistant 2026.12's own player](https://github.com/mtx26/netvue-bridge/issues/62),
and the bridge on another machine than Home Assistant.

Not tested in real use (at most from the software's documentation):
[NAS, Google Cast, Echo Show and OBS](https://github.com/mtx26/netvue-bridge/issues/18),
and [other Netvue models](https://github.com/mtx26/netvue-bridge/issues/19).
Synthetic tests prove neither compatibility with all models nor long-term
stability.

## Levels of evidence

| Level | Meaning |
|---|---|
| `real` | Validated on a real camera (report or issue cited) |
| `isolated` | Test in a container, internal Docker network, against the simulator (64×64 or replayed 1080p) |
| `auto` | Covered by an automated test in the repository |
| `doc` | From the software's documentation only |
| `partial` | Part of it works, part does not (see "Limits") |
| `incompatible` | Does not work with the bridge, whatever the cause |
| `not tested` | No evidence |
| — | Not applicable: the software has no such function (a player does not record) |

Columns: **HD** and **SD** = streams `/<name>` and `/<name>_sd`; **Microphone** =
voice sent to the camera; **Recovery** = images coming back after a camera or
bridge outage; **Simultaneous** = played at the same time as other players. An
`isolated` cell proves neither real compatibility nor long-term stability.
Reading the stream with FFmpeg does not mean the microphone or playback work.

References: [rm] roadmap of 2026-12-19, before its finished rows were removed
(deployment of 2026-12-08, real microphone of 2026-12-09, web interface used by
the owner on 2026-12-15), [77]
phase 77 report, [53] issue #53; [R],
[N], [E], [H] and [A] batches `rtsp`, `nvr`, `ecosystems`, `ha-frigate` and
`architecture` of the phase 78 report (versions, commands, measurements); the
other references lead to the software's documentation.

## Bridge alone and API

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| Bridge RTSP server | real [rm] | real [rm] | real [rm] | real [rm] | — | — | isolated [R] | real [rm] | Recovery in 3 s after an isolated outage, 27 to 29 s when outages follow each other within 5 min [R], rule changed since ([#60](https://github.com/mtx26/netvue-bridge/issues/60)); one camera session per stream, whatever the number of players [A] |
| Bridge web interface (live MP4) | partial [77] | partial [77] | not tested | — | — | — | not tested | isolated [A] | Live view used by the owner on the real cameras on 2026-12-15 [rm] (browser and stream not recorded); in an isolated test, MP4 received but image not decoded (Chromium without H.264) [77]; 4 live views at most |

Access and permissions, without a media column:

- Credentials off the loopback interface: 401 without credentials or with a
  wrong password, Basic and Digest MD5 accepted: `isolated` [R], `auto`
  (`TestRTSPServerAsksReadersOffTheLoopbackForCredentials`).
- The RTSP password does not open the API (401): `isolated` [R]. It does,
  however, open **playback and the microphone** (`/<name>` only): `isolated` [A].
  On the host's loopback interface, everything is open without credentials
  (choice documented in [bridge.md](./bridge.md)).
- No RTSP publishing possible: `auto` (`TestRTSPServerRejectsPublishers`).
- API: token required off the loopback interface: `isolated` [A]; `Host` checked
  and CSRF: `auto` (`web_test.go`).
- Home Assistant OS app: simulated Supervisor only, `partial`
  ([installation](./installation.md#variant-home-assistant-os-app)).

## Players

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| FFmpeg, ffprobe 7.1 and 8.1 | isolated [R] | isolated [R] | isolated [R] | incompatible [E] | not tested | — | incompatible [R] | isolated [R] | Falls back to TCP on its own after the 461; does not reconnect; cannot open the backchannel |
| VLC 3.0.21 (live555) | isolated [R] | isolated [R] | isolated [R] | incompatible [R] | isolated [R] | — | incompatible [R] | not tested | Frozen image after an outage; the VLC of Debian 13 has no live555 and cannot play RTSP |
| OBS Studio | not tested | not tested | not tested | — | not tested | — | not tested | not tested | Media source through libavformat, like FFmpeg (forum only) |

## Relays

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| go2rtc 1.10.0 standalone | isolated [R] | isolated [R] | isolated [R] | partial [E] | — | — | isolated [R] | isolated [E] | Microphone pushed through its API: works; offered again to an RTSP client (`?backchannel=1`): on the third client on a stream that stayed open, go2rtc configures the backchannel twice, the bridge refuses (400) and go2rtc reconnects with no delay until it is restarted. Since 0.25.1, the bridge holds each 400 for 1 s: 1 reconnection per second instead of 400 to 860 (`TestRTSPServerDelaysABadRequest`). A go2rtc defect, reported upstream ([go2rtc#2860](https://github.com/AlexxIT/go2rtc/issues/2860), [#62](https://github.com/mtx26/netvue-bridge/issues/62)); its WebRTC and MJPEG need transcoding |
| MediaMTX 1.22.1 | isolated [R] | isolated [R] | isolated [R] | incompatible [R] | isolated [R] | isolated [R] | partial [R] | isolated [R] | No backchannel; `alwaysAvailable` refused on the HD stream (AAC at 8 kHz); the only tested relay that serves UDP |

## Home Assistant

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| HA 2026.11, built-in go2rtc, same machine | real [rm] | auto [H] | real [rm] | real [rm] | — | — | not tested | real [rm] | Microphone: native player (Labs, HTTPS); SD = thumbnails, taken by HA's FFmpeg. HA 2026.12 (go2rtc 1.10): live view in production [H], microphone in isolated test only [E] |
| HA, bridge on another machine ([#13](https://github.com/mtx26/netvue-bridge/issues/13)) | auto [H] | auto [H] | not tested | partial [H] | — | — | not tested | not tested | URL, token and probe tested with a fake bridge; between containers, only the FFmpeg of the HA image read the stream [77]; microphone proven by Frigate's go2rtc, not by HA's |
| Remote access over 4G, WebRTC, Cloudflare TURN in HA | partial [53] | — | not tested | partial [53] | — | — | not tested | not tested | Real live view in 0.5 s through Frigate's go2rtc (`stun:8555`), relay never used; HA's go2rtc not revalidated since the TURN was removed from the bridge |
| Advanced Camera Card (fork, #33) | not tested | not tested | not tested | not tested | — | auto [H] | not tested | not tested | One video per Frigate review, tested in the fork only |

## Frigate

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| Frigate 0.18.4, same machine | real [H] | real [H] | real [H] | real [53] | real [H] | partial [H] | isolated [H] | real [H] | Playback: reviews used in real conditions, video playback in isolated test only; recovery measured with Frigate on another machine; microphone through the Cameras page (go2rtc 1.9.14) |
| Frigate 0.18.4, other machine | isolated [H] | isolated [H] | isolated [H] | isolated [H] | isolated [H] | isolated [H] | isolated [H] | isolated [H] | About 6 s lost in the recording during an outage; adding through HA tested offline only |

## NVR and NAS

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| Agent DVR 7.0 and 8.4.2 | isolated [N] | isolated [N] | partial [N] | isolated [N] | isolated [N] | isolated [N] | isolated [N] | isolated [N] | Sound recorded in 7.0, absent in 8.4.2 after an add through the API; microphone (8.4.2) through the "go2rtc" model with live view on `/<name>` |
| ZoneMinder 1.38.6 | isolated [N] | isolated [N] | isolated [N] | incompatible [N] | isolated [N] | isolated [N] | isolated [N] | isolated [N] | MP4 and sound only with `VideoWriter` in passthrough and `RecordAudio`; no microphone in ZM |
| Shinobi (dev, 2026-12) | isolated [N] | isolated [N] | isolated [N] | incompatible [N] | isolated [N] | isolated [N] | partial [N] | isolated [N] | Recovery up to 10 min after 3 failures (Shinobi); G.711 microphone only, unpublished branch |
| motionEye edge (motion 4.7.1) | isolated [N] | isolated [N] | incompatible [N] | incompatible [N] | isolated [N] | isolated [N] | isolated [N] | isolated [N] | motion does not record sound |
| Synology Surveillance Station 9 | doc [syno] | doc [syno] | not tested | incompatible [N] | doc [syno] | not tested | not tested | not tested | "User Define"; AAC absent from the listed codecs; microphone through the vendor integration only (doc) |
| QNAP QVR Pro, Elite | doc [qnap] | doc [qnap] | not tested | not tested | not tested | not tested | not tested | not tested | "Generic RTSP"; audio might depend on ONVIF |
| Blue Iris 5 and 6 | doc [bi] | doc [bi] | doc [bi] | not tested | not tested | not tested | not tested | not tested | AAC sometimes silent without the "alternate AAC" decoder (forum); microphone probably PCMU only (forum) |
| Nx Witness | doc [N] | doc [N] | not tested | incompatible [N] | not tested | not tested | not tested | not tested | Microphone through ONVIF only (doc) |
| Milestone XProtect | not tested | not tested | not tested | incompatible [ms] | not tested | not tested | not tested | not tested | Audio in and out through the ONVIF driver (doc) |
| UniFi Protect | incompatible [unifi] | incompatible [unifi] | not tested | not tested | not tested | not tested | not tested | not tested | Third-party cameras through ONVIF only (doc); through go2rtc's ONVIF: not tested |
| Viseron | doc [viseron] | doc [viseron] | doc [viseron] | — | doc [viseron] | not tested | not tested | not tested | YAML configuration |
| Kerberos Agent | doc [kerberos] | doc [kerberos] | doc [kerberos] | incompatible [kerberos] | doc [kerberos] | not tested | not tested | not tested | PCMU microphone only (doc) |
| Moonfire NVR | doc [moonfire] | doc [moonfire] | not tested | — | doc [moonfire] | not tested | not tested | not tested | Audio not documented |

## Ecosystems

| Software | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| Scrypted 0.150 (RTSP, Rebroadcast, Snapshot plugins) | isolated [E] | isolated [E] | isolated [E] | incompatible [E] | not tested | not tested | isolated [E] | isolated [E] | The RTSP plugin has no intercom; the ONVIF plugin refuses the bridge; microphone proven only through a disposable ONVIF facade [E] |
| HomeKit through HA's HomeKit Bridge | doc [hk] | — | doc [hk] | incompatible [hk] | doc [hk] | doc [hk] | not tested | not tested | No microphone (doc); HKSV in accessory mode; GOP of the HD stream (4 s at most) not measured: HomeKit tests dropped (2026-12-19) |
| HomeKit and HKSV through Scrypted | doc [scry-hk] | — | doc [scry-hk] | incompatible [E] | doc [scry-hk] | doc [scry-hk] | not tested | not tested | HomePod or Apple TV; Docker in `host` network; no microphone for lack of an intercom |
| Homebridge 2.5.1, camera-ffmpeg 3.1.4 | partial [E] | partial [E] | partial [E] | incompatible [E] | — | — | not tested | not tested | Accessory published, stream and capture produced; display in the Home app not tested; `returnAudioTarget`: 501 |
| Google Home, Nest Hub, Cast through HA | doc [google] | — | doc [google] | incompatible [google] | — | — | not tested | not tested | No microphone (doc); HA reachable from outside; through Scrypted: Scrypted Cloud account |
| Alexa, Echo Show through HA | doc [alexa] | — | not tested | incompatible [alexa] | — | — | not tested | not tested | No microphone (doc); public HTTPS on 443, or WebRTC through go2rtc; through Scrypted: Scrypted Cloud account |
| Jeedom (`camera` plugin) | doc [jeedom] | doc [jeedom] | not tested | incompatible [jeedom] | not tested | not tested | not tested | not tested | No microphone (doc); capture through FFmpeg |
| openHAB (`ipcamera`, `generic`) | doc [openhab] | doc [openhab] | not tested | incompatible [openhab] | not tested | not tested | not tested | not tested | No microphone (doc); HLS and capture through FFmpeg |
| Node-RED | doc [nodered] | doc [nodered] | not tested | incompatible [nodered] | not tested | not tested | not tested | not tested | No microphone (doc); no native node: FFmpeg (exec) or `node-red-mp4frag` |

## Protocols

| Protocol | HD | SD | Audio | Microphone | Recording | Playback | Recovery | Simultaneous | Limits |
|---|---|---|---|---|---|---|---|---|---|
| RTSP/UDP, direct to the bridge | incompatible [R] | incompatible [R] | incompatible [R] | incompatible [R] | — | — | — | — | Response `461 Unsupported Transport`; go through MediaMTX |
| ONVIF, go2rtc 1.10 output (no WS-Discovery) | isolated [E] | partial [E] | isolated [E] | incompatible [E] | — | — | not tested | not tested | Profiles and stream URIs; no WS-Discovery (neither bridge, nor go2rtc, nor MediaMTX); SD profile announced as 1920×1080; no `AudioOutput` and no backchannel URL; open without credentials by default |
| HLS (go2rtc, MediaMTX) | isolated [R] | not tested | isolated [R] | — | — | — | not tested | not tested | "non-existing PPS" warnings at the start of each playback through go2rtc |
| MJPEG (go2rtc) | partial [R] | not tested | — | — | — | — | not tested | not tested | Only with a `#video=mjpeg` transcode |
| JPEG captures (go2rtc, Scrypted, HA) | isolated [R] | auto [H] | — | — | — | — | not tested | not tested | The bridge does not produce them; HA takes thumbnails on `_sd` |
| WebRTC (HA's or Frigate's go2rtc) | real [rm] | — | real [rm] | real [rm] | — | — | not tested | not tested | AAC does not exist in WebRTC: go2rtc transcodes it to Opus (`#audio=opus` standalone) |

MQTT: the bridge does not publish any. Events come from Frigate (real,
[frigate.md](./frigate.md)).

## Choosing a path

| Need | Recommended path |
|---|---|
| Live view, sound and microphone in HA | Netvue Bridge integration, HA's go2rtc ([home-assistant.md](./home-assistant.md)) |
| Detection, recording, playback | Frigate, added by the integration ([frigate.md](./frigate.md)) |
| Another recorder | RTSP/TCP with credentials; microphone only in Agent DVR ([guide](./recorders.md)) |
| Apple Home, HomeKit, HKSV | HA's HomeKit Bridge, or Scrypted (no microphone in either case today) |
| Google Home, Alexa | Through HA exposed to the outside; Scrypted requires its cloud account |
| HLS, MJPEG, JPEG captures, WebRTC outside HA | go2rtc or MediaMTX in front of the bridge |
| Player that requires RTSP/UDP | MediaMTX in front of the bridge |
| Software that requires ONVIF | `onvif` output of a go2rtc that reads the bridge (see below) |

## ONVIF ([#20](https://github.com/mtx26/netvue-bridge/issues/20))

**Decision: no ONVIF server in the bridge for now.** None of the NVRs tried
needs one for video, sound or recording, and Agent DVR's microphone works
without it [N].

The alternative is go2rtc's `onvif` output ([README](https://github.com/AlexxIT/go2rtc/blob/master/internal/onvif/README.md)),
on an instance that reads `rtsp://…:8554/<name>`. Measured in isolated test [E]:

- `GetProfiles`, `GetStreamUri` and `GetSnapshotUri` respond: one profile per
  stream;
- neither `GetAudioOutputs` nor a backchannel URL: no microphone through this
  path;
- no WS-Discovery: the address is entered by hand;
- open without credentials as long as go2rtc has none for its RTSP and its
  API;
- `_sd` profile announced as 1920×1080.

Cases that would justify reopening the question:

- **Nx Witness** and **Milestone XProtect**: microphone, and sound for
  Milestone, through ONVIF only (doc);
- **UniFi Protect**: adopts a third-party camera only through ONVIF (doc);
  go2rtc's output has not been tried with it;
- **Scrypted's microphone**, and through it those of HomeKit and Alexa: its
  intercom reads the backchannel URL from the ONVIF profiles. A disposable
  `GetProfiles`/`GetStreamUri` facade that returns the bridge's URL is enough
  (`talk_frames` 0 → 39) [E]. A contribution to Scrypted (use the RTSP URL
  entered) or to go2rtc (URL with backchannel) would cost less than an ONVIF
  server in the bridge.

A server in the bridge would then be limited to `GetSystemDateAndTime`,
`GetCapabilities`, `GetDeviceInformation`, `GetProfiles` and `GetStreamUri`,
authenticated, without WS-Discovery. Reopen only on a real user request
and after a test through go2rtc.

## Reproducing a test

`scripts/remote-rtsp-check.sh` replays the FFmpeg test between containers. For
other software, follow the bench of the [phase 78 report](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md#méthode): `--internal` Docker
network, `netvue-sim -audio` simulator, bridge with
`--rtsp-listen 0.0.0.0:8554` and a token, then the software. The microphone is
checked with the simulator's `talk_frames` counter (`GET :5556/status`).
Note the version, the function, the command and the result.

[rm]: https://github.com/mtx26/netvue-bridge/blob/f6027cb33a4c5643def5a8a676d88ab2cf81ebb1/docs/roadmap.md
[77]: https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase77-feuille-de-route-32.md
[53]: https://github.com/mtx26/netvue-bridge/issues/53
[R]: https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md#lot-rtsp
[N]: https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md#lot-nvr
[E]: https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md#lot-écosystèmes
[H]: https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md#lot-ha-frigate
[A]: https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md#lot-architecture
[syno]: https://kb.synology.com/en-my/SurveillanceStation/help/SurveillanceStation/Tutorial/generic_camera_setup
[qnap]: https://www.qnap.com/en/how-to/faq/article/i-bought-a-new-camera-but-cannot-find-the-camera-model-in-qnap
[bi]: https://blueirissoftware.com/BlueIris.pdf
[ms]: https://doc.milestonesys.com/latest/en-US/onvifdriver/audio_in_out.htm
[unifi]: https://help.ui.com/hc/en-us/articles/26301104828439
[viseron]: https://viseron.netlify.app/components-explorer/components/ffmpeg
[kerberos]: https://github.com/kerberos-io/agent
[moonfire]: https://github.com/scottlamb/moonfire-nvr
[hk]: https://www.home-assistant.io/integrations/homekit/
[scry-hk]: https://docs.scrypted.app/homekit.html
[google]: https://www.home-assistant.io/integrations/google_assistant/
[alexa]: https://www.home-assistant.io/integrations/alexa.smart_home/
[jeedom]: https://github.com/jeedom/plugin-camera/blob/master/docs/fr_FR/index.md
[nodered]: https://flows.nodered.org/node/@kevingodell/node-red-mp4frag
