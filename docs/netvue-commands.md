# Netvue hardware commands and LAN events

This document answers ticket [#19](https://github.com/mtx26/netvue-bridge/issues/19).
It inventories, function by function, what the official application offers.
How these functions appear in the interfaces is covered by
[#30](https://github.com/mtx26/netvue-bridge/issues/30).

## Code index

APK name: only when it was found in the APK; the details and the evidence are
in the tables below.

| Code | APK name | Function | Bridge |
|---|---|---|---|
| `Q=1` | — | Connection (LAN login) | Yes |
| `Q=2` | — | Channel list | No |
| `Q=3` | — | LIVE selection (task `1`) or replay (task `REPLAY`) | LIVE only |
| `Q=4` | `UpdateReplayTime` | SD replay | No |
| `Q=5` | — | Audio direction (reception, talkback) | Yes |
| `Q=6` | `ListPluginInfo` | Plugin read, `V=1` only | No |
| `Q=7` | `SetPluginInfo` | Plugin settings (including `audioOn`), `V=1` only | No |
| `Q=8` | — | UDP discovery | Yes |
| `Q=9` | — | End of Wi-Fi configuration, sent by the camera on UDP/36869; receiver never started by the application (hint) | No |
| `Q=12` | — | `{key, action, value}` request, reply with `lkey`: dead code (hint) | No |
| `Q=10` | — | Download, task `DOWNLOAD` (hint) | No |
| `Q=13` | `CloseChannel` | Close | No: the bridge closes the socket |
| `Q=14` | `FaceDetect` | Face detection (hint) | No |
| `Q=15` | — | Heartbeat sent by the camera | Received, no reply |
| `A=11` | `ENvCameraCMDError` | Camera error, code in `P[0]` | Yes: session ends before the LIVE ACK |

## Levels of evidence

The levels are those of the [protocol page](./netvue-protocol.md):

- **APK**: APK analysis;
- **Real**: real camera;
- **Go**: choice of the Go implementation;
- **Hypothesis**: interpretation verified neither in the APK nor on a camera;
- **Cloud only**: the APK goes through the cloud only.

A **hint** is a class or enumeration name found in the APK, with no observed
exchange.

The plugin and command names come from the report of
[phase 71](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase71-exploration-possibilites.md); their format comes
from the decompiled APK 5.27.0 (jadx, 2026-12-15, [#58](https://github.com/mtx26/netvue-bridge/issues/58)).

## `Q6`/`Q7` plugins and settings transport

Format (APK, never observed on a real camera):

- read: `{"Q":6,"V":1,"P":[[ids…],[types…]]}`; reply
  `{"A":6,"V":1,"C":0,"P":[[id, type, [params]], …]}`;
- write: `{"Q":7,"V":1,"P":[[0, type, [params]], …]}`; reply `A=7`,
  `P=[]`, which no application code reads;
- `[params]`: `AUDIO` (1) `[on]`, `FLIP` (2) `[on]`, `LIGHT` (3) `[on]`,
  `SDCARD` (4) `[on]`, `WIFI` (5) `[ssid, 0, false, password, 100]`
  (password in clear text), `TH` (6) `[t, h]`, `WIFILIST` (9), `SYNCTIME` (10)
  `[auto, ms]`, `TIMEZONE` (11) `[zone]`, `LOCK` (12) `[on]`, `VOLUME` (13)
  `[volume]`, `DYNAMIC_EXPOSURE` (14) `[w, h]`.

After login, the application sends a single packet: `Q7 [[0,1,[true]]]`,
the LIVE `Q3`, `Q6 [[],[]]` and, in LIVE, `Q6 [[],[3]]`. It adds factory
values to this `Q7` (`[0,13,[100]]`, `[0,2,[false]]`) only for a camera
**without** volume or flip settings. It only logs the `Q6` reply.

**A camera whose `clientVersion` (`P[7]`) is 100 or more is "IoT"** (APK): the
application sends it its commands through AWS IoT and writes its preferences to
the cloud shadow, read back afterwards as confirmation. The observed cameras
report 104 (Real): for them, **settings go through the cloud**, and `Q7` is
used only for factory values. On a Vigil (2026-12-15), `Q6` stays unanswered,
alone or grouped as in the application (Real): no setting can be read over the
LAN. A `Q7` would be applied blindly, with no way to read it back; it is not
tried.

Capabilities: `ability` masks (`P[6]`, then REST, then shadow): flip
`VI & 32`, volume `CN2 & 1024`, sleep `CN2 & 2048`, night vision
`CN2 & 8192`, beep `CN2 & 16384`, status light `CN2 & 32768`, SD formatting
`CN2 & 262144` (APK). The plugin list is never used as a capability.

## Observed cameras

Cameras 1 and 2 are Vigil units with firmware `4203411735`; their exact
reference is not known. The cloud list gives product code `J11` and
firmware `4203411735` for two cameras, `J29` and `4204111735` for the third
(Real, 2026-12-22).

## Discovery, connection and metadata

| Function | LAN command or message | In the bridge | Evidence | Observed on | Proposed test |
|---|---|---|---|---|---|
| Discovery, serial, firmware | UDP/36868 `Q=8,V=2,P=[]` → `A=8,V=2`; `P[0]` serial, `P[1]` firmware | Yes: `internal/netvue/discovery.go`; firmware in HA's `sw_version` | APK + Real | Cameras 1 and 2 (`4203411735`) | Simulator (`discovery_test.go`). Real: read each camera's firmware in `/api/v1/status`, passively |
| Audio, flip, light, SD card | `P[5]` indices 0 to 3 (booleans) | Yes: `DeviceCapabilities`, `capabilities` attribute in HA | APK (names) + Real (values received); state, not capability: APK | Camera 2: audio and light true, flip and SD card false | Simulator (`Options.Flip/Light/SDCard`). Real: read `P[5]` again after a flip done in the official application |
| Detailed capabilities | `P[6]` `ability`, masks `{CN, CN2, VI}` | No | APK + Real | Cameras 1 and 2: `canTalk` without `canTwoWay`, `canFlip`, `supportLight=false`, `canPTZ=false` | Offline test of the mask decoding, if #30 needs it |
| Client version, offline token | `P[7]` `clientVersion` (≥ 100: IoT camera); `P[8]` `offlineToken`, token sent to the cloud to bind the camera to the account, also announced by bound cameras | Offline token: for the binding of the setup only, kept in memory, never exposed (`internal/manager/setup.go`) | APK + Real | Cameras 1 and 2 | Simulator (`Options.OfflineToken`); real: test 5 of [netvue-cloud.md](./netvue-cloud.md#proposed-real-tests) |
| SSID | `P[5][4]` | Yes: in the local API only, never logged | APK + Real | Real cameras | Simulator (`Options.WiFiSSID`) |
| Wi-Fi signal | `P[5][5]` `wifiSL` | No: removed in phase 75 | APK (name); Real: always 0 | Three real cameras | To revisit on another model |
| Connection | TCP `Q=1,V=1` → `A=1` (`C=0` required) | Yes: `internal/netvue/authentication.go` | APK + Real; `C=0` requirement: Go | Cameras 1 and 2 (port 5555 announced, not universal) | Simulator (`login` faults) |

## Live view, audio and speech

| Function | LAN command or message | In the bridge | Evidence | Observed on | Proposed test |
|---|---|---|---|---|---|
| HD live view | `Q=3,V=2,P=[1,[[1,1],…],[start,end]]` → `A=3` | Yes: `internal/netvue/session.go` (main stream) | APK + Real (1920×1080, ~2 Mbit/s) + Go | Cameras 1 and 2 | Already validated in real use (phases 71 to 73) |
| SD live view, BALANCE, AUTO | Same `Q3`, quality 3, 2 or 0 | Yes: SD for `_sd`, AUTO for `test`/`run`; BALANCE not used | APK + Real (SD and BALANCE at 640×360) + Go | Cameras 1 and 2 | Simulator (`Snapshot.Qualities`) |
| Smoothness recovery | Same `Q3`, sent again on the session | Yes: `live_receiver.go` | Real (remedy) + Go (thresholds) | Cameras 1 and 2 | Simulator (`congestion_test.go`) |
| Received audio | Channel `[2,0]` in `Q3`, then `Q=5,V=1,P=[1]`; media type 201/2 | Yes; video only if audio is refused | APK + Real (AAC-LC ADTS, 8 kHz mono); `A=5` reply: unknown | Cameras 1 and 2 | Simulator (audio and `RejectAudioSelection`) |
| Application audio activation | `Q=7,V=1,P=[[0,1,[true]]]` (`audioOn`) | No (effect and persistence unknown) | APK; Real: not needed to receive audio | Camera 2 | None needed |
| Speech (talkback) | `Q=5,V=1,P=[3]`, then type 201 with first byte `0x20`, AAC-LC ADTS | Yes: `live_talkback.go`, RTSP backchannel | APK + Real (sound heard on the speaker through HA on 2026-12-09); push-to-talk: APK | Production cameras | Simulator (`TestLiveTalk*`, backchannel) |
| Speaker volume | Cloud shadow `speakerVolume` (0–100); over the LAN, `[0,13,[volume]]` is sent only as a factory value | No | APK + Real (cloud write with the owner's account, 2026-12-22) | Cameras 1 and 2 | Done through the cloud ([cloud](./netvue-cloud.md#aws-iot)) |

## Camera settings

| Function | LAN command or message | In the bridge | Evidence | Observed on | Proposed test |
|---|---|---|---|---|---|
| Light, floodlight | IoT camera: AWS IoT command `light`; LAN `[0,3,[on]]` for the others; `Q6 [[],[3]]` in LIVE, reply logged; state in `P[5][2]` | No | APK | Camera 2 | Bounded real: `Q6 LIGHT` read during a LIVE, 20 s at most |
| Siren | IoT camera: shadow `buzzer`, `control` field `buzzer_ring`; offered when `CN2 & 1073741824` | No | APK; capability false on our cameras | — | Not applicable |
| Image flip | IoT camera: shadow `flip` (180° turn); LAN `[0,2,[on]]`, sent by the application only as a factory value | No | APK + Real (cloud write with the owner's account, image turned 180° then restored, 2026-12-22); `canFlip` true | Cameras 1 and 2 | Done through the cloud ([cloud](./netvue-cloud.md#aws-iot)) |
| Dynamic exposure | IoT camera: AWS IoT command; LAN `[0,14,[w,h]]` for the others | No | APK | — | Same as flip |
| Brightness | No command | No | APK + Real: `isBrightnessAdjustable=false` | Cameras 1 and 2 | Not applicable |
| Night vision, status light, startup beep, sleep | Cloud shadow (`nightVisionMode` 0 auto, 1 always, 2 never; `statusLight`; `startUpTone`; `sleepTimer` ranges); sleep: AWS IoT command `control.sleep`; the application's LAN sleep always returns a failure | No | Cloud only: APK + Real (writes with the owner's account, `sleep` with a shared account, 2026-12-22) | Cameras 1 and 2 | Done through the cloud ([cloud](./netvue-cloud.md#aws-iot)) |
| Detection settings | Not over the LAN: AWS IoT (`control`/`shadow`) | No (detection by Frigate) | Cloud only | — | Not applicable over the LAN |

## Events

| Function | LAN command or message | In the bridge | Evidence | Observed on | Proposed test |
|---|---|---|---|---|---|
| Motion, PIR | Not over the LAN: AWS IoT, notifications, REST | No (Frigate) | Cloud only; Real: only TCP/5555 and UDP/36868 answer | Cameras 1 and 2 | Bounded passive real: LIVE open during a passage, headers only |
| Face detection | `Q=14` `FaceDetect` | No | Hint (meaning and sender unknown) | — | The same passive test |
| Doorbell | Not over the LAN | No | Cloud only; `isDoorBell=false` | No doorbell | On a Netvue doorbell, if available |
| Battery | No LAN command | No | APK: `canBattery=false` | No battery model | On a battery model |

## SD card, replay and images

| Function | LAN command or message | In the bridge | Evidence | Observed on | Proposed test |
|---|---|---|---|---|---|
| SD card (state, formatting) | State: shadow `extStorage` and `P[5][3]`; formatting: AWS IoT `extFormat` ("Only for IoT device!" over the LAN) | No (only the `P[5]` indicator) | APK; formatting: cloud only | No card | With a card: `Q6 SDCARD` read; never format without authorization |
| SD replay | `Q3` task `REPLAY` (`P[0]=2`); `Q=4` `UpdateReplayTime` | No | APK + Real: `A=11 P=[2]` without a card | Camera 2, no card | With a card, 20 s at most |
| Download | Task `DOWNLOAD` (3); `Q=10` | No | Hint | — | With a card only |
| Snapshot | Media `IMAGE` `[3,x]` | No (image taken from RTSP) | APK + Real: ignored | Camera 2 | Not applicable |
| PTZ | Plugin `PTZ` (7) | No | APK; `canPTZ=false` | Cameras 1 and 2 | Not applicable |

## Channels, system and maintenance

| Function | LAN command or message | In the bridge | Evidence | Observed on | Proposed test |
|---|---|---|---|---|---|
| Channel list | `Q=2` | No | APK + Real: no reply | Camera 2 | Real: try `V=2` |
| Plugin read | `Q=6,V=1`, `P=[[],[]]` or `[[],[types]]` | No | APK + Real: no `A=6` reply (2026-12-15: `[[],[3]]` alone, `[[],[]]` alone, then grouped with an SD LIVE like the application; only `Q=15` and `A=3` come back) | Camera 2; "Garden" camera on 2026-12-15 (`clientVersion` 104) | Not applicable: the firmware does not serve `Q6` |
| Wi-Fi change | IoT camera: AWS IoT `wifi {ssid, pwd}`; LAN `Q7` `WIFI` (clear-text password, no confirmation) for the others; offline camera: new commissioning | No | APK + Real (version 104) | — | None: permanent change, contains a secret |
| Time, time zone | REST `/v1/device/{serial}/timezone` for an IoT camera; `SYNCTIME`/`TIMEZONE` with no sender in the application | No | APK + Real (cloud read, 2026-12-22) | Cameras 1 and 2 | Cloud write not tried |
| Reboot | AWS IoT `reboot`, owner only; exception over the LAN | No | Cloud only (APK) | — | None |
| Factory reset | No command: camera button | No | Hint | — | None |
| Firmware update | AWS IoT `sysupgrade`; the camera downloads it itself; exception over the LAN; version offered by the cloud (`newestFirmware`) | No | Cloud only (APK) | — | No real test |
| Heartbeat | `Q=15,V=1`, sent by the camera | No (no reply, like the APK) | APK + Real + Go | Cameras 1 and 2 | Simulator (`Q15` burst) |
| Camera errors | `A=11`, code in `P[0]` (0 to 4) | Yes: `live_receiver.go` | APK + Real (only `P=[2]` observed) + Go | Camera 2 | Simulator (session limit) |
| Close | `Q=13` `CloseChannel` | No: the bridge closes the socket | APK (inconsistent between V1 and V2) | — | None |

## Commissioning and cloud

Commissioning, local key, REST API, shadow and AWS IoT commands:
[Netvue cloud and commissioning](./netvue-cloud.md).

## Gaps and next real tests

These tests are to be authorized one by one.

- **Only one camera family observed.** Only Vigil units have been seen,
  with no doorbell, no battery or floodlight model, and no SD card.
- **Settings through `Q6`/`Q7`.** The format is known (APK); on Vigil, `Q6`
  does not answer, even like the application (Real, 2026-12-15, one 15 s
  session, no `Q7`). The settings of these cameras go through the cloud
  (flip tried there, Real, 2026-12-22).
- **Events.** The APK routes them through the cloud. A passive test, LIVE
  open during a motion, would confirm that no message arrives over the LAN.
