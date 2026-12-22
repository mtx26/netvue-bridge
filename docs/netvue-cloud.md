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
2026-12-22 showed the shadow write refused to a shared account (STS type 2)
and accepted from the owner's account, and the MQTT Wi-Fi list working with a
shared account. The secret values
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
   - errors: network, 3 attempts at 2 s; `ret=28` (already on this account):
     read the list again; `ret=12` (other account): give up;
   - fallback if the reply is empty: `GET {wep}/v1/device/open/v2?serialNumber=`
     every 3 s until `online`, then `POST {wep}/v1/device/0` with
     `{platform, serialNumber, key}` (reading of the decompiled code is
     uncertain);
   - success: `POST /v1/device/{sn}/timezone`
     `{timezoneName, timezone = offset in hours × 100}`, failure ignored.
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
| `x-nvs-ucid` | Application identifier (manifest metadata `UNIQUE_CLIENT_APP_ID`), the same for all installations |
| `x-nvs-udid` | Installation identifier: hexadecimal MD5 of `ucid\|android_id\|fingerprint`, stable; a random UDID of 32 hexadecimal characters is accepted (Real) |
| `x-nvs-uuid` | Random UUID per request |
| `x-nvs-time` | Time in ms, resynchronized with the server after `ret=84` |
| `x-nvs-version` | `{"signature":2}` |
| `x-nvs-userid`, `x-nvs-signature` | Authenticated requests |
| `Content-Type`, `Accept` | `application/json` |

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
the password: keep it in a Docker secret.

**Errors**: body `{"ret", "msg"}` other than HTTP 200/204:

| `ret` | Meaning | Application action |
|---|---|---|
| 84 | Invalid time (`msg` = `{"time": ms}`) | Resynchronize the time, replay once |
| 73, 113 | Invalid signature, expired token | `POST {local}/v1/auth/refreshtoken` `{"token","refreshToken"}`, signed with the old token, then replay |
| 117, 118, 128 | Invalid refresh token | New login |
| 12, 13, 14, 18, 28 | Camera on another account, nonexistent, not on the account, offline, already on the account | — |

**Operations** (signed):

| Operation | Request | Reply |
|---|---|---|
| Camera list | `GET {local}/v1/devices/v3?type=all` | `{"devices":[…]}` (Real, `NVDevice` object): `serialNumber`, `deviceID`, `deviceName`, `groupId`, `iotRegion`, `iotEndpoint`, `onIot`, `ownerID`, `ownerName`, `ownerEmail`, `webEndpoint`, `region`, `timezone`, `currentFirmware`, `newestFirmware` (integers as text), `ability` (JSON `{"CN","CN2","VI"}`), `productCode`, `libVersion`, `enabled`, `rtsaAvailable`, `onAddx`, S3 buckets. Neither `clientVersion` nor local key |
| AWS credentials | `GET {local}/v1/sts/client?groupId={groupId}&area={global\|cn}&type={1 owner, 2 share}` | `accessKeyId`, `secretAccessKey`, `sessionToken`, `expireTime` (duration in s, Real: 3600); renew when less than `min(20%, 10 min)` remains |
| Time zone | `GET`/`POST {wep}/v1/device/{DSN}/timezone` | `{timezoneName, timezone}` |
| Rename | `PUT {wep}/v1/device/{deviceID}` | `{"name"}` |
| Unbinding | `DELETE {wep}/v1/device/{deviceID}?type=owned` | — |
| Cloud alert settings | `GET`/`PUT {api2}/devices/{sn}/settings` | `motion.cooldownInS`, `push.*` (names: strong Hypothesis) |

## AWS IoT

The STS credentials sign with SigV4 (service `iotdata`, region `iotRegion`)
two channels of the standard AWS API, with no certificate or native code: the
official AWS libraries are enough.

**Shadow** (unnamed): `GET` and `POST https://{iotEndpoint}/things/{DSN}/shadow`, `{DSN}` being the `serialNumber` from the list.

- Read (Real, shared account, STS type 2; type 1 answers 403
  `ForbiddenException` to a non-owner account): `state.reported` is the state; the application displays `desired`
  if it exists, otherwise `reported`. Real `desired` keys: `connected`,
  `flip`, `motion`, `nightVisionMode`, `sleepTimer`, `speakerVolume`,
  `startUpTone`, `statusLight`.
- Write: `{"state":{"desired":{…}}}`; success is HTTP 200, the camera then
  applies it and updates `reported`. Real (owner's account, STS type 1,
  `statusLight`): HTTP 200, `reported` follows in about 3 s, `desired` keeps
  the written value. With STS type 2, a shared account cannot write (Real:
  HTTP 403, nothing changes); a type 1 write by a shared account was not
  tried (its read is already refused).
- Enumerations are written by their rank, `speaker`, `video`, `time` objects
  flattened at the root (`speakerVolume`, not `speaker.volume`).

| Key | Type | Meaning | Written by the application |
|---|---|---|---|
| `flip` | bool | Flip (skews Frigate zones) | Yes |
| `nightVisionMode` | int | 0 auto, 1 always, 2 never | Yes |
| `statusLight` | bool | Status light | Yes |
| `startUpTone` | bool | Startup beep | Yes |
| `ldc` | bool | Distortion correction | Yes |
| `speakerVolume` | int | Volume (bounds unknown) | Yes |
| `vcodec` | int | 1 H.265, otherwise H.264 (**H.265 breaks the bridge**; Real: 0, `reported` only) | Yes |
| `sleepTimer`, `switchTimer` | string | Ranges: records of 8 hexadecimal digits | Yes |
| `motion{…}`, `soundDetect{…}`, `lightTimer{…}`, `chime{…}` | object | Cloud detection and accessories | Yes |
| `sleep`, `light` | bool | Command state | No |
| `extStorage{status,totalSize,freeSize,recordedSize}` | object | SD card: 0 absent, 1 normal, 2 mount failure, 3 to 5 formatting | No |
| `netStatus{wifiSsid,wifiIp,wifiSignalStrength,…}` | object | Network | No |
| `romVersion`, `upgradeState` | string, int | Firmware; 0 nothing, 1 download, 2 and 4 reboot, 3 update, 5 verification, 6 final reboot, −1 failure | No |
| `localKey` | string | Local key (secret) | No |
| `connected`, `lightBrightness`, `gitSha`, `libVersion`, `extStorageAvailable` | — | Seen on real cameras, meaning not analyzed | — |
| `ability`, `protocolVersion` | object | Capabilities, version (Real: `protocolVersion.client` is text, `"104"`) | No |

**MQTT**: `wss://{iotEndpoint}:443/mqtt` presigned with SigV4
(`X-Amz-SignedHeaders=host`, `X-Amz-Security-Token` appended after the
signature), MQTT 3.1.1,
client id `{username}:NNNNNNNN` (8 random digits), keepalive 300 s, clean
session. The application always uses STS type 1, whatever the account
(APK); a shared account obtains it and connects (Real). `{username}` is the
login reply's `username`, lowercased (APK). The application signs the host
with `:443`; signed without the port, the URL is accepted too (Real).
Subscriptions `cs/{username}/#` and `cd/{username}/#` (shadow pushes,
replies, errors `{"ret","message"}`; Real: both granted to a shared
account). Commands at QoS 0, envelope:

```json
{"clientId":"…","messageId":"<uuid>","replyTo":"","version":"1",
 "payload":{"token":"<localKey>", …}}
```

| Topic (`clientVersion` ≥ 102) | `payload` in addition to `token` | Reply |
|---|---|---|
| `dc/{DSN}/control` | `sleep`, `light`, `exposure{x,y}` or `wifi{ssid,pwd}` (clear-text password) | None; the state comes back through the shadow |
| `dc/{DSN}/reboot` | `username` | None |
| `dc/{DSN}/sysupgrade` | `username` | `cd/{username}/sysupgrade/…` (15 s), then `upgradeState` |
| `dc/{DSN}/extformat` | `username` | `extStorage.status` |
| `dc/{DSN}/wifilist` | `username` | `cd/{username}/wifilist` (15 s), `replyTo` = `messageId`, `payload.wifilist` = `[{ssid, cryptType, hidden, signalLevel}]` (Real, shared account; `signalLevel` negative, presumably dBm) |

Reboot, firmware and formatting are reserved to the owner by the application;
the type 1 STS policy lets a shared account publish `wifilist` (Real), the
other commands were not tried.

## Unknowns

- Shadow write by a shared account with STS type 1 (unlikely: its read is
  refused).
- MQTT commands other than `wifilist` with a shared account (`control`,
  including `wifi`).
- Does a login from the bridge disconnect the phone? (no e-mail verification
  was requested in test 1)
- Equality of `reported.localKey` and `P[4]`.
- Delay before `desired` is applied for settings other than `statusLight`.
- Camera never bound: does it have a local key, does it work over the LAN?
- SmartLink in broadcast, `Q9` on UDP 36869 (receiver never started by the
  application).

## Proposed real tests

Each one requires explicit authorization; no secret is logged.

1. **Read-only** (done on 2026-12-15, four bounded passes; shadow read on the
   fourth with type 2): account login, camera list (note `CTV`,
   `onIot`, the presence of `iotEndpoint`), STS of the account's type (1 owner, 2 share), read of a camera's shadow
   (key names and non-sensitive values). No write.
2. **Reversible setting** (done on 2026-12-22: shared account HTTP 403;
   owner's account HTTP 200, `reported` in about 3 s, restored): `statusLight`
   inverted in `desired`, read back until `reported` (30 s at most), then
   return to the initial value. Never `vcodec` or `flip`.
3. **MQTT Wi-Fi list** (done on 2026-12-22): one `wifilist`, 15 s of
   listening, no reconnection.
4. **Reset test camera**: QR produced locally, then discovery: key present?
   login and 20 s live view? It would leave the Netvue account.
