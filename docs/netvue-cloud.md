# Netvue cloud and commissioning: specification for doing without the application

This document answers [#58](https://github.com/mtx26/netvue-bridge/issues/58).
It describes what the Netvue Android application 5.27.0 does to commission a
camera, bind it to the account, configure it and maintain it, in enough detail
to redo it in the bridge or in Home Assistant. The LAN is described in
[the protocol](./netvue-protocol.md) and
[the commands](./netvue-commands.md).

**Level of evidence.** Everything comes from the static analysis of the APK,
decompiled by jadx on 2026-12-15: **APK** in the tables, unless marked **Real**
(observed on our cameras or account), **Hint** (name with no caller)
or **Hypothesis**. Test 1 of 2026-12-15 (read-only, see the end) confirmed the
login, the signature, the list, the STS and the shadow read; tests 2 and 3 of
2026-12-22 showed the shadow write refused to a shared account (both STS
types) and accepted from the owner's account, and the MQTT Wi-Fi list and sleep
working with a shared account; test 4 of the same day ran the owner's
commands, a sleep schedule, a sign-up and a share. The secret values
embedded in the APK (application identifier, SmartLink key) are not copied
here.

## Who does what

Our Vigil units report `clientVersion` 104 in discovery (`P[7]`, Real).
Any camera at 100 or more is "IoT" for the application: it configures it
through AWS IoT, never through `Q6`/`Q7` (which do not answer anyway, Real).
The dispatch is `NvCameraControlServiceFactory.createService`: IoT →
`NvCameraIoTControlService` (cloud), otherwise `NvCameraLiveControlService`
(LAN, where reboot, firmware and formatting throw "Only for IoT
device!"). No other local path exists for an installed camera: access point
mode, BLE (AddX classes) and SmartLink are used only for commissioning, and
the native libraries carry only the media (APK).

| Need | Path | Without cloud? |
|---|---|---|
| Wi-Fi of a new camera | QR displayed by the phone (SmartLink in parallel) | Yes |
| Binding to the account, rename, unbinding | REST | No |
| Live view, sound, microphone | LAN (`Q1`, `Q3`, `Q5`) | Yes (the bridge does it) |
| Settings (flip, night vision, status light, beep, volume, codec, sleep ranges, detection) | AWS IoT shadow | No |
| Sleep, light, exposure, reboot, firmware, SD formatting, Wi-Fi list and change | AWS IoT MQTT command | No |
| Time zone | REST | No |
| Factory reset | Camera button (Hint) | Yes |

## Commissioning a Vigil

Flow described by the asset `assets/ui/models/Netvue_Vigil.json`:

1. **Serial number**: QR on the label, 16 digits (`^\d{16}$`), the first 4
   give the model.
2. **MAC addresses**: `GET {api2}/devices/{sn}/mac`, display only; a failure
   does not block.
3. **Wired**: the application only checks the phone's Wi-Fi, then moves on to
   discovery. No QR and no password.
4. **Wi-Fi**: camera Wi-Fi button (flashing green light), then the phone
   displays a UTF-8 QR, margin 0:

   ```
   SSID\nPASSWORD\nLANGUAGE\n
   ```

   `LANGUAGE` ∈ {en, zh, de, es, fr, it, ja, pt, ru}, otherwise empty; no
   space in the password; 5 GHz refused if the model does not support it. The
   camera announces "ding-dong" when it has read it. No token or account
   identifier appears in it: **Wi-Fi setup works without the cloud**.
5. **LAN discovery**: `Q8` in broadcast `255.255.255.255:36868`, one packet
   per second, until the reply whose `P[0]` is the serial number (120 s on
   Wi-Fi, 60 s wired). The application keeps `ip:port`, `offlineToken`
   (`P[8]`) and the SSID (`P[5][4]`).
6. **Binding** (`DeviceBindingTask`), 120 s at most:
   - `POST {local}/v1/device/0/v2`, body
     `{"serialNumber","name","token","key"}`:
     - `token` = `token1(offlineToken)`, native function, `null` if
       `offlineToken` is not 8 characters long. A Java version of the same
       derivation exists: `hh` = hours since the Unix epoch on 6 hexadecimal
       digits, `token = hh + offlineToken[0:4] +
       hex(HMAC(key=hh, offlineToken))[0:4]` (14 characters); the equivalence
       of the two is a Hypothesis;
     - `key` = `MD5(SSID + "ip:port")`, registration token, not the local
       key;
   - errors: a network failure (`NVAPIException.NET_ERROR`, 90003: no reply,
     or one without a `ret`), 3 attempts 2 s apart; `ret=28` (already on this
     account): read the list again (`getDeviceFromList`, 3 times 2 s apart);
     `ret=12` (other account): give up;
   - fallback if the reply is empty: `GET {wep}/v1/device/open/v2?serialNumber=`
     every 3 s until `online`, then `POST {wep}/v1/device/0` with
     `{platform, serialNumber, key}` (reading of the decompiled code is
     uncertain);
   - success: `POST /v1/device/{sn}/timezone` with the phone's zone,
     `{timezoneName, timezone: standard offset in whole hours × 100
     (getRawOffset, truncated: Kolkata 500), summerTime: false}`, 3 more
     attempts, failure ignored. This is what our cameras hold (**Real**
     `100`, `false`), unlike the settings screen's formula.
7. **Name**: `PUT {wep}/v1/device/{deviceID}` `{"name"}`.

**SmartLink** (Elian MediaTek, `libelianjni.so` 5.1.1) runs as long as the QR
is displayed: UDP port 8888, data encrypted with AES-128 ECB using a fixed
embedded key, encoded in the multicast addresses `234.x.y.z` (V1, V2) or in
the length of broadcast datagrams (not decoded). Useless for the Vigil, which
reads the QR; it is not known whether its firmware listens to it.

**Local key** (`P[4]` of discovery): the camera announces it; the client sends
it back in `P[0]` of the `Q1` login. The application also reads it from the
shadow (`reported.localKey`) and, as a fallback, from the `KEY` field of the
old REST list (absent from `devices/v3`, Real).
It never provides it to the camera; its origin, its stability and its
presence on a camera that was never bound are unknown. The APK accepts an
empty key, the bridge refuses it.

## REST API

Production hosts (defaults of `EndpointPreferences`, overridden by the
manifest):

| Service | Host | Usage |
|---|---|---|
| `local` | `https://localweb.nvts.co` | `/v1/...`: list, STS, binding, token |
| `api2` | `https://api2.nvts.co` | login, MAC, alert settings |

`{wep}` is the camera's `webEndpoint` (list field), `local` by default. JSON
body, `null` fields omitted; 30 s timeout, 60 s for the list and the binding.

**Headers** of every request:

| Header | Value |
|---|---|
| `x-nvs-ucid` | Application identifier (manifest metadata `UNIQUE_CLIENT_APP_ID`), the same for all installations, and the one the bridge sends. Another one of 10 hexadecimal characters is accepted by the login and the signed requests (Real); a sign-up with one got `ret` 35, and the same sign-up with the application's id worked (Real, 2026-12-23) |
| `x-nvs-udid` | Installation identifier: hexadecimal MD5 of `ucid\|android_id\|fingerprint`, stable; a random UDID of 32 hexadecimal characters is accepted (Real) |
| `x-nvs-uuid` | Random UUID per request |
| `x-nvs-time` | Time in ms, resynchronized with the server after `ret=84` |
| `x-nvs-version` | `{"signature":2}` |
| `x-nvs-userid`, `x-nvs-signature` | Authenticated requests |
| `Content-Type`, `Accept` | `application/json` |

The application also sends `Cache-Control`, `Accept-Language` and
`User-Agent`; requests without them are accepted (Real).

**Signature**: `H(msg, key)` = HMAC-SHA256 rendered as lowercase hexadecimal;
the key of the next step is that hexadecimal string.

```
k1 = H(ucid, "nvs1" + token)
k2 = H(udid, k1)
k3 = H(userId, k2)
k4 = H(x-nvs-time, k3)
x-nvs-signature = H("nvs1_request", k4)
```

Neither the method, nor the path, nor the body is signed; the secret is the
user's `token`: no application secret.

**Login**: `POST {api2}/users/login`, unsigned, body
`{"username": e-mail, "password": hexadecimal MD5 of the password}`;
reply `userId`, `token`, `refreshToken`, `username` (not the e-mail, Real),
`region`, `localEndpoint` (Real:
`region` `eu-central-1`, `localEndpoint` `https://eu-central-1-localweb.nvts.co`;
list and STS answer on the latter as on `local`). This hash is equivalent to
the password: keep it in a Docker secret. The application itself logs in
through `POST {local}/v1/users/login/v2`, body `{username, password, locale,
platform}`, reply `userID`, `userName`, `token`, `refreshToken`, `region`,
`localEndpoint`, `isTempPassword` (APK); the bridge keeps the `api2` route,
checked for real.

**Errors**: body `{"ret", "msg"}` other than HTTP 200/204:

| `ret` | Meaning | Application action |
|---|---|---|
| 84 | Invalid time (`msg` = `{"time": ms}`) | Resynchronize the time, replay once |
| 73, 113 | Invalid signature, expired token | `POST {local}/v1/auth/refreshtoken` `{"token","refreshToken"}`, signed with the old token, then replay |
| 117, 118, 128 | Invalid refresh token | New login |
| 12, 13, 14, 18, 28 | Camera on another account, nonexistent, not on the account, offline, already on the account | — |
| 35 | Unknown client (`ERR_CLIENT_NOT_EXISTS`, APK). Real: a sign-up with a random `x-nvs-ucid`, refused before its e-mail was checked; the same request with the application's `ucid` worked | "40035: Unknown error" (APK) |

**Operations** (signed):

| Operation | Request | Reply |
|---|---|---|
| Camera list | `GET {local}/v1/devices/v3?type=all` | `{"devices":[…]}` (Real, `NVDevice` object): `serialNumber`, `deviceID`, `deviceName`, `groupId`, `iotRegion`, `iotEndpoint`, `onIot`, `ownerID`, `ownerName`, `ownerEmail`, `webEndpoint`, `region`, `timezone`, `currentFirmware`, `newestFirmware` (integers as text), `ability` (JSON `{"CN","CN2","VI"}`), `productCode`, `libVersion`, `enabled`, `rtsaAvailable`, `onAddx`, S3 buckets. Neither `clientVersion` nor local key |
| AWS credentials | `GET {local}/v1/sts/client?groupId={groupId}&area={global\|cn}&type={1 owner, 2 share}` | `accessKeyId`, `secretAccessKey`, `sessionToken`, `expireTime` (duration in s, Real: 3600); renew when less than `min(20%, 10 min)` remains |
| Time zone | `GET`/`POST {wep}/v1/device/{DSN}/timezone` | `{timezoneName, timezone, summerTime}`: `timezone` is the zone's summer offset all year as hhmm (Paris 200, Kolkata 530), `summerTime` whether the zone has summer time, not whether it is in force (APK, settings screen). Real read: a camera of ours, set up by the application in a zone with summer time, holds `100` and `false`, which is commissioning's encoding (step 6): the bridge shows the zone, and writes it only after binding a camera, with commissioning's encoding. The application never uses the shadow for it |
| Rename | `PUT {wep}/v1/device/{deviceID}` | `{"name"}` |
| Unbinding | `DELETE {wep}/v1/device/{deviceID}?type=owned`, `?type=shared` for a camera shared with the account (it leaves the share), empty body | — |
| Sign-up | `POST https://localweb.nvts.co/v1/users/v4`, unsigned (the login's `x-nvs-*` headers with no user id or signature, with the application's `x-nvs-ucid`: a random one got `ret` 35, Real), `{"email","locale","password": lowercase hex MD5,"phone":""}`; `locale` is the phone's first language as a tag such as `fr-FR` (APK), the bridge sends the language alone; no code, captcha or region | `{"userID"}`, no token (Real). The login works at once (Real, region `eu-central-1`); Netvue then e-mails a welcome and an activation link (`…/v1/user/emailverify?key=…`, Real), whose use is unknown. `ret` 3 user name taken and 4 e-mail taken (both shown as "Email has already been taken"), 5 user name and password don't match (the application keeps the e-mail and opens its sign-in) (APK). The application checks, before sending, 8 characters with an uppercase letter, a lowercase letter and a digit (APK) |
| Password reset | `POST https://localweb.nvts.co/v1/user/passreset`, unsigned as the sign-up, `{"username": e-mail}` (APK, Real; e-mail case ignored, Real). The application then blocks its button for 60 s (APK) | HTTP 204, empty (Real, 2026-12-24). A second later Netvue e-mails, in the account's language, a link `{regional local}/v1/user/passreset?token=…&locale=…&displayType=…` to its own web page, whose form posts `userId`, `token` and the new password, as typed, to `/v1/user/password/update` (the sign-up's rule, checked by the page); the new password then logs in and the old one is refused (HTTP 400), and the link used again says it is invalid or expired (Real). Asking, and opening the link, change nothing: the old password still logs in (Real). `ret` 27 "reset too often" for another request within the minute, which the application shows as sent (APK), `ret` 2 "user not exists" for an unknown e-mail (Real). The link's lifetime is unknown; the temporary password of the application's strings (`isTempPassword`) was not seen |
| Share a camera (owner) | `POST {wep}/v1/sharings` `{"deviceid": numeric deviceID, "username": the invitee's user name or e-mail}` | `{"sharingid"}` (Real). The invitee accepts nothing: the camera is in its list at once, as shared (Real). `ret` 2 no such user and 29 already shared with this user (Real), 14 not the owner, 15 not shared with you, 30 the invitee owns the camera (APK; the application displays them as 40002, 40014…, "4" and the code on four digits) |
| A camera's shares | `GET {local}/v1/sharings/device/{deviceID}?v=v1` | `{"sharings":[{"SID","TE","EE","IC"}]}`, absent when empty: share id (a number), invitee (text, user name or e-mail unknown), enabled (a boolean), invitee's avatar URL (APK; Real: the keys `SID`, `TE`, `EE`, a new share enabled at once, types not noted). `PUT {wep}/v1/sharing/{id}` `{"enable": boolean}` suspends or enables it, `DELETE {wep}/v1/sharing/{id}` with body `{}` removes it (APK); no permission levels (APK). A paused share stays listed, and the camera leaves the invitee's list until it is enabled again (Real); `ret` 43 for a share that no longer exists (Real) |
| Cloud alert settings | `GET`/`PUT {api2}/devices/{sn}/settings` | `motion.cooldownInS` (0, 60, 120, 180, 300, 600, 1800 or 3600 s; below 300 the application asks for a subscription; PUT `{"motion":{"cooldownInS":N}}`), `push.{motion,doorbell}.{enable,useFilter,filters}`, filters among `other_motion`, `person`, `pet`, `animal`, `vehicle`, `package`, `bird` (APK; Real: 300 s, notifications on, no filter). `filters` is a whitelist read only when `useFilter` is true, and only the `motion` group has one: a category change PUTs `{"push":{"motion":{"useFilter","filters":[the whole selection]}}}`, a group switch `{"push":{group:{"enable"}}}`. Filtering with no category is refused by the application ("pick at least one", `AlertFilterSettingPresenter.showAtLeastPickOneDialog`), and by the bridge. Without the AI subscription only `other_motion` works (APK). Offered with `CN & 16384` (motion), `CN2 & 4` (doorbell), the cooldown with either (APK). The reply also holds `desiredSettings.*`, a copy of the shadow that the application never reads (Real: it differs from the shadow on two cameras), and `motion.sensitivity`, `motion.userSettingOn`, `light.{enable,mode}`, `story.sensitivityMode`, unknown to APK 5.27.0 |

## AWS IoT

The STS credentials sign with SigV4 (service `iotdata`, region `iotRegion`)
two channels of the standard AWS API, with no certificate or native code: the
official AWS libraries are enough.

**Shadow** (unnamed): `GET` and `POST https://{iotEndpoint}/things/{DSN}/shadow`, `{DSN}` being the `serialNumber` from the list.

- Read (Real: shared account with STS type 2, owner's account with type 1;
  type 1 answers 403 `ForbiddenException` to a non-owner account):
  `state.reported` is the camera's state. The application uses STS type 1
  when the user owns the camera, type 2 otherwise (APK), and displays the
  whole `desired` document when it exists, not key by key, with `extStorage`,
  `netStatus` and `sleep` taken from `reported` (APK). Real `desired`:
  `connected`, `flip`, `motion`, `nightVisionMode`, `sleepTimer`,
  `speakerVolume`, `startUpTone`, `statusLight` (no `ldc` or `vcodec`).
- Write: `{"state":{"desired":{…}}}`; success is HTTP 200, the camera then
  applies it, updates `reported`, and `desired` keeps the written value.
  Real (owner's account, 2026-12-22): `startUpTone`, `speakerVolume` and
  `nightVisionMode` already in `reported` at the first read back, about 1 s
  later; `statusLight` within 3.2 s (read back every 3 s). A shared account
  is refused with either STS type (Real: HTTP 403; with type 2, a read back
  shows nothing changed).
- The application's General screen writes `flip`, `ldc`, `startUpTone`,
  `statusLight`, `vcodec` and `speakerVolume` together on every change (APK):
  another client should write only the key it changes.
- The application's `speaker` and `video` groups are flattened at the root
  (`speakerVolume`, not `speaker.volume`); `null` keys are omitted.

The last column is the condition under which the application offers the
setting (APK: `ability` bits). It never tests `productCode`, and it shows a
shared account none of these settings: every row also needs the owner (APK),
and the cloud refuses a shared account's shadow writes (Real).

| Key | Values | Meaning | Offered when |
|---|---|---|---|
| `flip` | bool | Turns the image 180° (skews Frigate zones); Real: applied in about 2 s, the bridge's stream goes on | `VI & 32` |
| `nightVisionMode` | 0 auto, 1 always, 2 never | Night vision | `CN2 & 8192` |
| `statusLight` | bool | Status light | `CN2 & 32768` |
| `startUpTone` | bool | Startup beep | `CN2 & 16384` |
| `speakerVolume` | 0–100 | Speaker volume | `CN2 & 1024` |
| `ldc` | bool | Distortion correction | `VI & 128` |
| `vcodec` | 0 H.264, 1 H.265 | Codec (**H.265 breaks the bridge**) | `CN2 & 67108864` and `CN2 & 134217728` |
| `motion.on`, `motion.sensitivity` | bool, 0–100 | Netvue cloud motion detection, which notifies the application | `CN & 16384`; sensitivity `CN2 & 8`, shown while detection is on |
| `motion.time2` | Up to 5 schedule records in one string | Detection schedule | `CN2 & 4096` |
| `motion.zone2` | 12-bit mask, grid of 4 columns × 3 rows, cells 1–12 are bits 0–11 (4095: all); cell 1 top left, row by row (APK) | Detection zones | `CN2 & 16` and `CN2 & 4096` |
| `motion.pir` | Always true | PIR-assisted detection | Not offered |
| `motion.time`, `motion.zone` | `"H:MM-H:MM"`, cells of the same grid | Old format, written back as read | Not offered with `CN2 & 4096` |
| `motion.bd` | — | Human detection ("Lab" menu) | `CN2 & 4194304` and the build flag `USE_LAB_FEATURES`, true in 5.27.0 |
| `sleepTimer` | One schedule record, `""` none | Sleep schedule; Real: the camera sets `reported.sleep` true for the period, then false | `CN2 & 2048` |
| `soundDetect{on,sensitivity}` | bool, 0–100 | Sound detection | `VI & 256` |
| `lightBrightness`, `lightTimer{manual,pir,scheduler,pirTriggerType}` | 0–100; `manual` 30, 60, 300, 600, 1200, 1800, 3600 or 7200 s; `pir` 10, 20, 30, 60, 120, 300, 600, 900 or 1200 s; `scheduler` one schedule record, `00100100` off; `pirTriggerType` 0 off, 1 day and night, 2 night only | Floodlight | Brightness `CN2 & 536870912`; `scheduler` `CN2 & 33554432`; `manual` `CN2 & 32` or `& 64`; `pir` the same or bit 31; `pirTriggerType` bit 31 |
| `chime{type,shortcutTime}` | 0 digital, 1 mechanical, 2 none; written together with the ring in ms: 1000 to 10000 by 1000 (digital), 300 (mechanical), 0 (none) | Doorbell chime | `CN2 & 512` or `CN & 67108864` |
| `smartGuard` | bool | Netvue X (AI guard) | `CN2 & 128` |
| `buzzer`, `buzzer_ring` | object; bool | Siren settings; siren sounding, set by the MQTT `control` command | `CN2 & 1073741824` |
| `switchTimer` | Schedule records in one string | ESP plugs and bulbs | `CN2 & 65536` |
| `connected` | bool | Online; the application never writes it, origin of `desired.connected` unknown | — |
| `sleep` | bool | Sleep state, set by the MQTT `control` command; the application ignores `desired.sleep` | `CN2 & 2048` |
| `light` | bool | Floodlight on, set by the MQTT `control` command; the player offers it to shared accounts too | `CN & 1024` |
| `extStorage{status,totalSize,freeSize,recordedSize}` | 0 absent, 1 normal, 2 mount failure, 3 to 5 formatting | SD card | — |
| `netStatus{wifiSsid,wifiIp,wifiPort,wifiSignalStrength,wifiNoiseStrength}` | — | Network (Real) | — |
| `romVersion`, `upgradeState` | text; 0 nothing, 1 download, 2 and 4 reboot, 3 update, 5 verification, 6 final reboot, −1 failure | Firmware | — |
| `localKey` | text | Local key (secret) | — |
| `gitSha`, `libVersion`, `extStorageAvailable` | — | Seen on real cameras | — |
| `ability`, `protocolVersion` | object | Capabilities, version (Real: `protocolVersion.client` is text, `"104"`) | — |

The application's shadow model has other keys for other device types (plugs,
locks, battery models); they are not listed here.

Schedule record: 8 hexadecimal digits, a 32-bit value. Bit 0 active, 1 to 7
Sunday to Saturday, 8 start set, 9–13 start hour, 14–19 start minute, 20 end
set, 21–25 end hour, 26–31 end minute (APK). Real `motion.time2`
`001001ff`: every day, 00:00 to 00:00, so all day.

Our three cameras report the same `ability` (Real: `CN` 546849463, `CN2`
99548441, `VI` 32). Decoded with the application's bit tests (APK), they
offer: video, listening, talk without full duplex, Wi-Fi and Ethernet
details, SmartLink, SD card, HD/SD choice, motion detection with
sensitivity, zones and schedule, human detection, sleep and its schedule, night vision, startup beep, status light,
volume, flip, remote reboot and SD formatting; H.264 only, with no codec
choice. No light, doorbell, chime, Netvue X, sound detection, distortion
correction, H.265, manual exposure or siren: the `chime`, `lightTimer` and `smartGuard` keys of the
`J29` hold values the application does not offer (`lightTimer.pir` 33 is its
default when the key is absent).

**MQTT**: `wss://{iotEndpoint}:443/mqtt` presigned with SigV4
(`X-Amz-SignedHeaders=host`, `X-Amz-Security-Token` appended after the
signature), MQTT 3.1.1,
client id `{username}:NNNNNNNN` (8 random digits), keepalive 300 s, clean
session. The application always uses STS type 1, whatever the account
(APK); a shared account obtains it and connects (Real). `{username}` is the
login reply's `username`, lowercased (APK). The application signs the host
with `:443`; signed without the port, the URL is accepted too (Real).
Subscriptions `cs/{username}/#` and `cd/{username}/#`: shadow pushes (Real:
`cs/{username}/shadow_update_document/{DSN}`, about 0.5 s after a command), replies, errors (topic action
`error`, `payload` `{"ret","message"}`, APK); Real: both granted to a shared
account. Commands at QoS 0, envelope:

```json
{"clientId":"…","messageId":"<uuid>","replyTo":"","version":"1",
 "payload":{"token":"<localKey>", …}}
```

| Topic (`clientVersion` ≥ 102; before, the topics depend on the account and the command, APK) | `payload` in addition to `token` | Reply |
|---|---|---|
| `dc/{DSN}/control` | `sleep` (bool), `light` (bool), `buzzer_ring{on,duration}` (`duration` optional), `exposure{x,y}` or `wifi{ssid,pwd}` (clear-text password); no `username` | None; the state comes back through the shadow. Real (`sleep`, shared and owner's accounts): shadow push about 0.5 s after `sleep:true`, then `reported.sleep` true and `connected` still true; `sleep:false` wakes it the same way |
| `dc/{DSN}/reboot` | `username` = the REST `ownerName`, as is | None; the app says "sent" at once. Real (owner): the camera left the LAN 2 s later and was back after 24 s |
| `dc/{DSN}/sysupgrade` | `username` | `cd/{username}/sysupgrade/…` (15 s), content unread; then `upgradeState` |
| `dc/{DSN}/extformat` | `username` | None; then `extStorage.status` |
| `dc/{DSN}/wifilist` | `username` | `cd/{username}/wifilist` (15 s), `replyTo` = `messageId`, `payload.wifilist` = `[{ssid, cryptType, hidden, signalLevel}]` (Real, shared and owner's accounts: 11 networks in about 4 s, the camera's own among them), possibly `payload.serialNumber` (APK) |

The application offers every command, sleep and its wake button included,
to the owner alone; it checks the owner itself before reboot, formatting and
firmware (APK). Reboot needs `CN2 & 524288`, the SD card screen `CN & 1048576`
and the IoT path (`onIot` or `clientVersion` ≥ 100); the application never
tests `CN2 & 262144` (remote formatting) (APK). The type 1
STS policy lets a shared account publish `wifilist` and `control` `sleep`
(Real); the other commands were not tried with it. From the owner's account,
`sleep`, wake, `wifilist` and `reboot` work (Real); firmware, formatting and
`control` `wifi` were not tried.

How the application handles them (APK):

- A reply is a message on `cd/{username}/{action}…` whose `replyTo` is the
  command's `messageId` or empty; a `cd/{username}/error` message (`ret`,
  `message`) is a failure.
- Firmware install is offered when the last four characters of the installed
  version (`romVersion`) sort, as text, before those of `newestFirmware`. The
  app then reads the shadow every 2 s, with no limit, until `upgradeState` is
  no longer 1 to 6 or −1 and the version is up to date. The value after a real
  update is unknown.
- Formatting is offered when `extStorage.status` is 1, 2, 4 or 5; 3 is
  "formatting", 0 or another value "no card".
- `wifilist`: `cryptType` −1 unknown, 0 auto, 1 open, 2 WEP64, 3 WEP128, 4 WPA,
  5 WPA2, 6 WPA/WPA2; only 1 has no padlock, the others ask a password of 6
  characters at least. `signalLevel` is the RSSI. `hidden` is never used. One
  entry per SSID, at its best level, the best first.
- After `control` `wifi`, the app reads the shadow every 3 s until
  `netStatus.wifiSsid` is the new SSID, and gives up after 180 s. What the
  camera does on a wrong password is unknown.

### Live ticket

Away from the camera's network, the application asks the cloud for a ticket
to the camera's live session (APK, `NvIoTClientImpl.getPlayTicket`; Real
with a shared account, 2026-12-23). Same connection as the commands (STS
type 1), subscribed to `cs/{username}/#`:

- Publish on `sc/{username}_{DSN}/play`, envelope `version` `"2"` (cameras
  of protocol 103 and later, APK), payload `{"callType": 0, "provider":
  "NV_RELAY", "serialNumber", "uname": "{ucid}/{udid}", "username"}`.
  `provider` `AGORA_RTSA` asks for an Agora channel instead (APK).
- Answer on `cs/{username}/play`, `replyTo` the request's `messageId`, in
  well under a second (Real). `payload.param` lists the tickets: `address`,
  `port`, `sslPort`, `ticket`, `type` (Real: one, `type` 3, ports 6688 and
  6699), and fields the application does not read (`sessionId`, `serverId`,
  `sessionKey`, …).
- The cloud gives a ticket to a shared account, for a camera that supports
  Agora and for an asleep one (Real).

The session it opens: [Netvue relay](./netvue-protocol.md#netvue-relay).

## In the bridge

`internal/cloud` implements this document's client side: login on `api2`,
signature, token refresh and clock resynchronization, camera list, STS,
time zone, rename, alert settings, shadow read and write, one-shot MQTT
commands, the catalog of settings and commands with the application's
conditions (`Settings`, `Commands`), and the binding of a reset camera with
the time zone written after it (`Bind`, `BindingTimeZone`: steps 6 above,
except the fallback for an empty reply and the time zone's 3 more attempts:
the bridge writes it once), sign-up, a camera's shares (list, add, pause or
resume, stop), leaving a share and the live ticket (`RelayTicket`). `internal/cloud/cloudtest` is a fake
cloud for offline tests. The manager uses them for its Netvue accounts,
each camera through the one with the most access to it (a Go choice; the
application has one account at a time; [bridge API](./bridge.md#http-api-serve)), and to set up a camera without
the application: its Wi-Fi QR code, the serial read from a photo of the
label (no scanner: Home Assistant forms and the bridge's HTTP page have
none), the search for that serial, the binding. The application takes the
camera's announced SSID (`P[5][4]`) for the registration key when there is
one, the typed SSID otherwise; the bridge takes the announced one, trimmed
of surrounding spaces by its discovery (a Go choice), and an empty one when
the camera announces none.

## Unknowns

- MQTT commands other than `wifilist` and `sleep` with a shared account
  (`control` `wifi`, owner commands); alert settings, time zone and rename
  from a shared account (the application never offers them).
- The time zone encoding the firmware applies: the settings screen's
  formula (Paris `200`, `true`) or commissioning's (`100`, `false`, what our
  cameras hold); the bridge writes the latter once, after binding only, and
  has never written it for real.
- Whether the Java `token1` the bridge computes, dated with the
  server-corrected clock, equals the native one, and whether the cloud checks
  the registration key against the camera's SSID (and which SSID the
  application takes for a wired camera, which announces none).
- Whether a label holds one QR code only: the bridge reads the first it finds.
- Whether a factory reset removes the camera from its account (the bridge
  binds it either way: ret 28 counts as bound), and whether the label's QR
  holds exactly the 16 digits (the asset's pattern, never read on a real
  label).
- Floodlight, siren and chime: none of our cameras has them.
- Whether a sleep survives a power cut.
- Does a login from the bridge disconnect the phone? (no e-mail verification
  was requested in test 1)
- What a new account's e-mail activation is needed for (the login and a
  share worked once it was activated; before it, only the login was tried).
- Equality of `reported.localKey` and `P[4]`.
- Whether the camera ever clears `desired`; origin of `desired.connected` and
  of the REST `desiredSettings` copy.
- Camera never bound: does it have a local key, does it work over the LAN?
- SmartLink in broadcast, `Q9` on UDP 36869 (receiver never started by the
  application).

## Proposed real tests

Each one requires explicit authorization; no secret is logged.

1. **Read-only** (done on 2026-12-15, four bounded passes; shadow read on the
   fourth with type 2): account login, camera list (note `CTV`,
   `onIot`, the presence of `iotEndpoint`), STS of the account's type (1 owner, 2 share), read of a camera's shadow
   (key names and non-sensitive values). No write.
2. **Reversible settings** (done on 2026-12-22: shared account HTTP 403 with
   both STS types; owner's account `statusLight`, `startUpTone`,
   `speakerVolume`, `nightVisionMode` and `flip` applied then restored): one
   key changed in `desired`, read back until `reported` (30 s at most), then
   return to the initial value. Never `vcodec`.
3. **MQTT Wi-Fi list and sleep** (done on 2026-12-22, shared account): one
   `wifilist`, 15 s of listening; `sleep` then wake 10 s later; no
   reconnection.
4. **Owner's commands, sign-up and sharing** (done on 2026-12-22, one
   camera): from Home Assistant through the bridge, sleep and wake, a Wi-Fi
   scan, a reboot, and a two-minute sleep schedule then removed; a test
   account created and activated, and the camera shared with it by the
   owner. Not tried: firmware install, formatting, Wi-Fi change.
5. **Reset test camera**, through the bridge's setup
   ([#132](https://github.com/mtx26/netvue-bridge/issues/132)): QR, search,
   binding to the bridge's account, time zone write, then the usual add and
   20 s of live view: the label's photo read, whether the camera stayed on
   its account after the reset.
6. **Sign-up, sharing and leaving through the bridge**
   ([#133](https://github.com/mtx26/netvue-bridge/issues/133)): sharing done
   on 2026-12-23 with 1.11.0, one camera, the test account: shared by the
   owner's account, paused, resumed, stopped, shared again, then left from
   the test account. A paused share stays listed and the camera leaves the
   invitee's list. The sign-up through the bridge got `ret` 35 with a
   random `x-nvs-ucid` (1.11.0), then worked with the application's
   (1.11.1), the account `connected` at once.
