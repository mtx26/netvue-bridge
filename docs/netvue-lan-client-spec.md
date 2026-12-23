# LAN client reconstruction specification

> Developer reference - see the [documentation home](./README.md).

## Purpose and limits

This document allows a **classic LAN** client to be rebuilt: one able to
discover a compatible camera, authenticate, receive video and audio, and
attempt to send audio. It describes the data and the behavior, without
reproducing the application code. It is not an official specification nor a
guarantee that it works on all cameras.

The local APK studied is Netvue Android 5.27.0, versionCode 121868, SHA-256
`9907dbd62af295dd3bb2b17209edb1f2f87172b749079c27b1d9902ba44ef2be`.
The JADX 1.5.6 decompilation had 155 errors: the conclusions apply to the
paths inspected, not necessarily to the whole application.

Levels of evidence (defined in the [protocol page](./netvue-protocol.md)):

- **APK**: behavior of the Android code, examined statically.
- **Real**: observation on one specific unit, not proof for all models.
- **Go**: choices of the current implementation, covered by local tests; a
  Go limit is not necessarily a limit imposed by the camera.
- **Hypothesis**: interpretation verified neither in the APK nor on a camera.

This page is a reconstruction recipe: the messages and their evidence are in
the [protocol page](./netvue-protocol.md), the bridge delays in
[Connections and reconnection](./netvue-connections-and-reconnection.md), and
the details of the analyses in
[phase 40](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase40-analyse-protocole-lan.md) and
[41](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase41-detail-protocole-lan.md).

## 1. Architecture and components

### Path studied

This UML sequence diagram shows the messages any LAN client exchanges with the
camera and its players, at the protocol level. The calls of the Go bridge are
in [Camera session](./model/camera-session.md).

```mermaid
sequenceDiagram
    participant C as Client
    participant K as Netvue camera
    participant P as Player or Home Assistant
    C->>K: UDP discovery
    K-->>C: address, TCP port, local key, audio capability
    C->>K: TCP connection
    C->>K: authentication
    C->>K: LIVE video/audio selection
    loop multiplexed reception of commands and media
        K-->>C: commands, video, audio
        C->>P: H.264 video in RTP/RTSP
        C->>P: AAC or PCM audio in RTP/RTSP
    end
    opt microphone
        P->>C: microphone audio
        C->>C: AAC encoding
        C->>K: audio direction, then media on the same TCP
    end
```

The Android service also selects other branches, notably CameraII, the
Netvue relay ([protocol](./netvue-protocol.md#netvue-relay)) and Agora; apart
from the relay's session, they are not interchangeable with this protocol (selection:
`NvCameraServiceCenter.java:340`).
CameraII messages or headers must not be transposed here.

### APK references by responsibility

| Responsibility | Class or method | Observed role |
|---|---|---|
| Discovery | `NvCameraFinder.startSearch` (`NvCameraFinder.java:61`) | LAN search and processing of the responses. |
| Connection | `NvCameraLANService.onCameraServiceStart` (`NvCameraLANService.java:38`) | Gets the endpoint from the configuration and starts the TCP connector. |
| Login | `makeLoginUnit` (`NvCameraRequestMaker.java:91`); `doLogin` (`NvCameraLANService.java:113`) | Prepares then sends the local command. |
| Framing | `NetviewPacketHead`; `NvMINADecoderTCP` | Header and TCP decoding. |
| LIVE | `doSelectChannelAndReadPlugins` (`NvCameraServiceTpl.java:358`); `makeSelectChannel` (`NvCameraRequestMaker.java:111`) | Prepares the selection and some setting/plugin-reading commands. |
| Reception | `onCameraPacketReceived` (`NvCameraLANService.java:97`); `handleCameraDataPacket` (`NvCameraServiceTpl.java:459`) | Tells commands from media, then forwards the frames. |
| Frames | `NvCameraMediaFrame.decode` (`NvCameraMediaFrame.java:142`) | Interprets type, flags, PTS and payload. |
| Audio direction | `handleCameraSelectedChannels` (`NvCameraServiceTpl.java:532`) | Requests the bidirectional direction after audio selection. |
| Microphone | `AndroidAECVoiceService` (`AndroidAECVoiceService.java:321`); `NVAudioHandlerV2` (`NVAudioHandlerV2.java:294`) | Android capture, chunking and native AAC encoding. |
| Media sending | `onAudioRecorded` (`NVCameraPlayerImpl.java:88`); `sendMediaFrame` (`NvCameraServiceTpl.java:185`) | Builds an AAC frame and passes it to the active service. |
| Stop | `stop` (`NvCameraServiceTpl.java:193`); `onCameraDisconnected` (`NvCameraLANService.java:109`) | Stops the service and closes the connector. |

The classes cited come from the local decompilation of the APK
(`decompiled/`, not tracked by Git): they are landmarks, not links.
They are internal Android components, some of them non-public, using in
particular the Android classes, Apache MINA and native libraries.
Their presence does not prove that they can be imported as a standalone JAR
into a Go or Java SE program.

## 2. Security and prerequisites

- Use only a camera and a network that you are authorized to use.
  Have a local address and the ability to receive the UDP response; the local
  key and the port are provided by discovery or by an already authorized
  configuration.
- The observed LAN login has no apparent application-level encryption. The key
  may be visible to a network observer; limit this transport to a trusted
  LAN. Add TLS only if both ends support it: imposing it unilaterally would
  break interoperability.
- Do not publish or log the key, the credentials, the raw discovery/login
  JSON, the media or the captures. The Android `doLogin` examined itself
  contains a call that logs sensitive fields: reusing it directly without
  controlling its logs may expose secrets.
- Do not expose RTSP or a control interface on the Internet by default.
  Prefer an isolated network and an authentication suited to the deployment.
- The user names and addresses in the following examples are **fictitious**.
  Do not replace these examples with real data in the tests or in the
  repository.

## 3. Common network envelope

A command or a media packet consists of a 16-byte header followed by the
body, with integers in **little-endian**; fields and evidence:
[Envelope](./netvue-protocol.md#envelope). Type `200`: JSON command;
`201`: media. Go sends sequence, CRC and flags set to 0, and rejects non-zero
flags.

**Real:** the sequence, CRC and outer flags were zero in the packets observed
in phase 41. This does not demonstrate the camera's behavior with non-zero
values. Do not invent a CRC computation.

**Go:** body size strictly greater than 0 and less than 1 MiB.
Read exactly 16 bytes then exactly the announced length; a TCP read may be
partial and several packets may arrive together. A write must also handle
partial writes. A UDP datagram must contain exactly one complete packet.
Validate the length before allocating, the flags before interpreting, and the
expected type at each step.

### Synthetic discovery vector

UTF-8 body, without spaces: `[{"P":[],"Q":8,"V":2}]`. It is **22 bytes** long.
Go emits the keys sorted (`P`, `Q`, `V`); this is the order that the tested
cameras accept. The order `Q`, `V`, `P` has the same length.
Its header is:

```text
16 00 00 00  00 00 00 00  00 00 00 00  00 00  c8 00
```

Concatenate this header and the 22 UTF-8 bytes of the body. The number `0x16`
represents the size in bytes, not the number of characters of an arbitrary
JSON. Commands contain an **array** of objects: a single packet may carry
several units.

## 4. Discovery

**APK:** `Q=8`, `V=2`, `P=[]` over UDP to destination port **36868**, notably
as a broadcast on the LAN. **Go:** also uses a targeted unicast and waits up
to 2 seconds, resending the request every 500 ms (Wi-Fi losses observed); the
broadcast search resends the same way and collects the responses for
`NETVUE_DISCOVERY_DURATION` (2 s by default).
These delays are a client policy, not a protocol delay.
The APK may also put a list of identifiers in `P` to filter the search; the
bridge sends an empty array.

A useful response is a command packet containing a unit `A=8`, `V=2`.
The positions the bridge uses in its `P` array are:

| Position | Use | Precaution |
|---:|---|---|
| 0 | Serial number | The Android parser calls it `deviceID`; Go exposes it if the string is valid. |
| 1 | Announced firmware | The Android parser calls it `version`; Go exposes it if the string is valid. |
| 2 | Announced IPv4 address | Check that it matches the sender and the expected target. |
| 3 | Announced TCP port | Integer from 1 to 65535; do not assume 5555 is universal. |
| 4 | Local key | Non-empty and sensitive string; excluded from the API and the logs. |
| 5, indices 0-3 | Audio, flip, light, SD card (current state according to the APK, not a capability, see [inventory](./netvue-commands.md)) | Each boolean remains optional; absent ≠ `false`. |
| 5, indices 4-5 | SSID and `wifiSL` | Optional; SSID exposed, `wifiSL` ignored (always 0 in real use, phase 75). |

The Android V2 parser (`NvCameraCMDBroadcastDiscoveryAckV2.java:32`)
also reads in `P[5]` the flip and light indicators, the SD card, the SSID and
an integer named `wifiSL`. The optional positions `P[6]`, `P[7]` and `P[8]`
are named respectively `ability`, `clientVersion` and `offlineToken` by this
parser. The finder (`NvCameraFinder.java:136`)
copies these fields into the application's node; their name is not enough to
establish their full semantics on the firmware side. The fields that Go
publishes in its API are described in [bridge.md](./bridge.md); the key
`P[4]`, `offlineToken`, `ability` and `clientVersion` are not exposed. Go keeps
`offlineToken` in memory to bind a reset camera
([commissioning](./netvue-cloud.md#commissioning-a-vigil)).

Go accepts an absent result `C` in discovery; if present, it must be a zero
integer. The response, its address and its length must be validated before any
use. A successful discovery does not prove that the stream or the talkback
will work.

## 5. Connection and authentication

1. Connect over TCP to the announced address and port. The APK uses a 2 s
   connection attempt; Go also applies 2 s.
2. Send a type 200 packet containing a unit of the following form:

   ```json
   [{"Q":1,"V":1,"P":["fictitious-key",123456,"localUser","192.0.2.10",12345]}]
   ```

   The address `192.0.2.10` is reserved for documentation. The fields are, in
   order: local key, signed 32-bit random integer, user, host and port of the
   node. The APK uses `localUser` if the supplied name is empty; Go uses this
   value. The role of the random integer on the camera side is not
   established: do not present it as a cryptographic challenge.
3. Wait for a response unit with `A=1`, `V=1` or `V=2`. Fictitious example:

   ```json
   [{"A":1,"V":1,"C":0}]
   ```

4. **Recommended Go policy:** require an integer `C` that is explicitly present
   and equal to 0 before LIVE; any other result is a refusal. The Android
   handler examined does not make this explicit check. Go bounds the wait to
   4 s and 8 packets, then closes on failure.

The login values and the complete responses must never be printed. An
authentication error is not a partial success and must not trigger unlimited
retries.

## 6. LIVE selection and audio commands

### Channel selection

After a successful login, send for example:

```json
[{"Q":3,"V":2,"P":[1,[[1,0],[2,0]],[1700000000,1731536000]]}]
```

The dates are fictitious. `P[0]=1` is the LIVE task; `P[1]` contains the
`[type,level]` pairs: video `1`, audio `2`. Go choice: in `hd` quality,
`serve` opens two sessions per camera, the main stream at level `1` and the
`_sd` substream at level `3`, without audio (except with
`NETVUE_SUB_STREAM=0`); in `sd` quality, a single session at level `3` serves
both names. The `test` and `run` commands request level `0`.
Audio is at level `0`. The level is the quality (0 AUTO, 1 HD, 2 BALANCE, 3
SD); on the cameras tested, `1` gives 1080p, `2` and `3` 360p; `0` starts at
360p then may rise to 1080p on its own
([protocol, phase 71](./netvue-protocol.md)). `P[2]` contains start and end in
**Unix seconds**; Go now uses now and now + 31,536,000 s. The APK code
converts its configuration from milliseconds to seconds.

Wait for `A=3`, version `1` or `2`, with `C=0`. A channel entry decoded by
the bridge has the form `[channel,task,type,parameters]`. For audio, the
parameters are `[frequency,samplesize,channels]`. On the unit tested, they
were `[8000,1,1]`: **`samplesize=1` is not demonstrated to be a 1-bit
depth**.

Go requests audio if discovery announces it; if the A/V selection is
refused, it tries once with video only. It requires the LIVE ACK before any
media packet and accepts other command units in the stream. A second `A=3`
ACK arrives mid-stream when AUTO changes resolution or after a re-selection;
Go handles it like the first
([protocol, phases 71 and 72](./netvue-protocol.md)).

**Go**: audio parameters that are malformed (not three integers) or out of
range (8 to 48 kHz, 1 or 2 channels) disable the audio and the video
continues; a malformed channel list or entry ends the session. A later `A=3`
without the audio channel stops the received audio until one lists it again,
with a warning in the log; this has never been observed.

### Audio direction

The command is `Q=5`, `V=1`, `P=[direction]` (APK values: `0` stop,
`1` camera to client, `2` client to camera, `3` bidirectional; see the
[LIVE table](./netvue-protocol.md#live-selection-and-audio-direction)). After
audio selection, the Android path studied sends `[3]` without explicitly
waiting for its ACK.
Go requests `[1]` for reception and `[3]` when the talkback opens;
when it closes, it requests `[1]` again. **Go**: an `A=5` response without a
zero integer `C` disables the talkback until the end of the session; the video
continues.
A successful write **does not prove** acceptance.
In the historical 3.53 s test, no `A=5` ACK was observed.

The APK also sends a `Q=7`, `V=1`, `P=[[0,1,[true]]]` setting, named
`audioOn`, before the selection. Its effect and persistence are unknown; Go
does not send it. The absence of Q7 did not prevent the LAN tests reported for
this unit: do not modify a camera configuration on a mere assumption.

## 7. Media format

The body of a type `201` packet starts with a 5-byte header (type, flags,
32-bit little-endian PTS), described in
[Media packets](./netvue-protocol.md#media-packets).

**Go**: a media type other than `1` (video) or `2` (audio), or a packet of a
type other than `200`/`201` during LIVE, is a fatal error; in `serve`, the
session is restarted after 1 min
([reconnection](./netvue-connections-and-reconnection.md#reconnection)).

The APK treats the classic LAN video type as H.264 and the audio as PCM if
bit `0x02` is set, AAC otherwise. Empty or truncated payloads must be
rejected before being processed. The PTS appears to be in milliseconds in the
available paths and observations, but this is not a guarantee for all
firmware versions. At 1 ms per unit, a 32-bit counter wraps after about 49.7
days; a reset to zero and a clock going backwards are not necessarily a
natural wraparound.

### H.264 video

- The current bridge interprets each video payload as an H.264 Annex B access
  unit, with NAL delimiters. This hypothesis works on the unit tested, not
  necessarily on all models or fragments.
- Read the NALs, keep SPS and PPS, wait for an IDR picture before starting;
  determine the IDR from the NAL type, not only from the Netvue flag. Reject
  invalid or oversized NALs. Go limit: at most 50 NAL units per access unit
  (fixed `MaxNALUsPerAccessUnit` of mediacommon); beyond, the session fails
  with "Invalid H.264 data [H.264]: invalid Annex B access unit", retried every
  minute. The tested cameras stay below; other models are not known.
- For RTP H.264, the standard clock used is 90 kHz. Go applies
  `delta_ms × 90`; it advances by 1 ms for a collision, a backwards step or a
  jump longer than the video silence that ends a session (30 s by default,
  `NETVUE_VIDEO_SILENCE_TIMEOUT`). A shorter
  gap (video stops of about 9 s were observed, phase 72) is kept: the audio,
  which can go on while the video stops, stays aligned with it. This is a
  recovery policy of the bridge, not a demonstrated property of the protocol.
  Also handle SPS/PPS changes and wait for a new IDR.
- Any WebRTC conversion is done by go2rtc, downstream of the bridge's RTSP;
  it changes neither this stream nor the camera commands.
- **Real:** H.264 was decoded from a camera; a non-increasing PTS transition
  was also observed. B-frames, generic fragments and endurance are not fully
  established.

### Received audio

- **Real:** mono 8 kHz AAC-LC/ADTS was decoded simultaneously with H.264.
  This does not prove the codec of every model.
- For AAC/ADTS, check the headers, extract frequency, number of channels and
  AAC units; compare frequency/channels with the selection if it is known.
  For RTP MPEG-4 audio, use a library that builds the SDP and the
  fragmentation; do not blindly send the ADTS as an RTP packet.
- The bridge treats PCM as 16-bit and reorders the bytes for RTP L16. The
  byte order of this camera's PCM is not validated; do not infer it from the
  `samplesize` field.
- The audio and video clocks must be linked and monotonic. The hypothesis of
  a common origin and the perceptual synchronization remain to be measured on
  each device; a short RTSP playback does not prove stability.

## 8. Microphone sending (real on Vigil; APK details partial)

### What the APK path studied does

1. After audio selection, request `Q=5`, `V=1`, `P=[3]`.
2. Capture the Android microphone with `AudioRecord`; the `NVAudioHandlerV2`
   path splits the data into 2048-byte blocks for its AAC processing. This
   size is a detail of this pipeline, not a proven network requirement.
3. `NVAudioCodec` calls the JNI functions `nvAACEncInit`,
   `nvAACEncOneFrame` and `nvAACEncFinish`. The ARM64 analyses identified a
   reference to FDK AAC and an AAC-LC configuration in
   `libmobileffmpeg.so`. The effective ADTS/LATM/global-header options
   **are not established**.
4. For each AAC output, build an audio media frame; the first byte is `0x20`,
   then the four low-order bytes of the current time in milliseconds,
   little-endian, then the bytes supplied by the encoder.
   The outer envelope uses type `201`. The writes share the same connector as
   the other commands.

### Current choice of the Go bridge

The experimental path accepts **AAC-LC/ADTS** units whose frequency and number
of channels match the selected channel. It sends one ADTS frame per Netvue
packet, paces the units and avoids catch-up bursts. For an AAC unit of 1024
samples, the duration is `1024 / frequency` seconds, that is 128 ms at 8 kHz.
The Go code checks in particular for an AAC-LC profile, a single block and a
valid ADTS size; these are limits of its implementation, not proven universal
requirements.

For Home Assistant, the browser sends WebRTC Opus to HA's go2rtc, which
relays it as RTP Opus on the bridge's RTSP backchannel. The bridge decodes the
Opus to PCM in Go, FFmpeg encodes it to AAC-LC/ADTS, and the frames go to the
camera on its TCP session. The camera's AAC or PCM audio comes back over RTSP,
and go2rtc converts it for WebRTC
([sequence](./model/camera-session.md#rtsp-readers-and-microphone)).

The bridge never produces Opus. A TURN relay, configured in Home Assistant,
changes neither these formats nor the Netvue LAN session.

The bridge counts the RTP packets made up only of padding in the sequence,
without decoding them as Opus or changing the audio clock. This case is
covered synthetically; empty packets without padding remain rejected.

Go choice: the microphone arrives through the bridge's RTSP backchannel (see
[how it works](./how-it-works.md)); its opening and closing thresholds are in
[Connections and reconnection](./netvue-connections-and-reconnection.md#live-view-and-push-to-talk). The camera
announces half-duplex speech (`canTalk` without `canTwoWay`) and, in real use,
mutes its microphone during transmission; Netvue full-duplex is neither
demonstrated nor supported. The `P=3` command is the only one attested by the
APK; playback on the speaker is confirmed on a real camera since December 2026
(HA player microphone, browser and iPhone, through the bridge's RTSP
backchannel). Only one microphone transmission is allowed per camera;
a reconnection invalidates the old session. Serialize all writes on the
socket.

**Real:** seven synthetic ADTS frames were written
over TCP after audio selection; no sound from the speaker had been confirmed
at that time (it was confirmed afterwards, see above).
This demonstrates neither the acceptance of the format, nor that it is
identical to the Android stream. [Phase 43](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase43-microphone-ha.md) further states that
its FFmpeg media test was skipped in the environment of that phase.

## 9. Stop, delays and concurrency

- The Android LAN stop studied closes the connector; no periodic LAN
  heartbeat nor sending of a `Q=13` close was demonstrated. `Q=15`
  exists and may be received; its existence does not justify an invented
  timer.
- Distinguish an **application policy** from the protocol: the Go delays
  (first frame, video silence, backoff, restart of failed sessions) are in
  [Connections and reconnection](./netvue-connections-and-reconnection.md).
  The APK configures a read idle timeout of 30 s. None of these numbers is
  demonstrated to be mandatory for all models.
- Cancel blocked reads and writes by closing the socket; release the encoder,
  the processes, the goroutines and the RTSP reader on stop.
  Prevent two talkback senders for the same camera, and isolate the states of
  different cameras. The camera accepts several simultaneous sessions
  (phase 71); in `hd` quality, Go opens two per camera, of different
  qualities, only one of which carries the audio and the talkback; in `sd`
  quality, only one.
- Distinguish authentication refusal, invalid packet, timeout, missing stream,
  audio error and requested stop. Bound the buffers, the allocations and the
  media queues; an audio failure should not mask a viable video.

## 10. Useful tools and dependencies

| Tool | Use | Limit |
|---|---|---|
| JADX 1.5.6 | Static reading of DEX/resources. | 155 errors on this decompilation; does not faithfully restore all of the original source. |
| `javap` / JDK | Inspection of a separate Java JAR. | The reconstituted JAR is not the original APK code and does not load the DEX directly. |
| Android ART / SDK | Experimentally run original classes in a controlled Android environment. | Android dependencies, native libraries, resources, CPU architecture and initialization to resolve. No ART test was performed here. |
| Go `net`, `encoding/binary`, `encoding/json` | UDP/TCP, little-endian framing and commands. | The checks and the delays still have to be implemented explicitly. |
| `gortsplib/v5`, `mediacommon/v2` | H.264, AAC and RTP/RTSP encapsulation of the bridge. | Do not replace the Netvue protocol. |
| Bridge RTSP server (gortsplib) | Serves the streams like an IP camera, microphone backchannel included. | TCP only, port 8554 by default (`--rtsp-listen`); loopback by default, all interfaces only with `NETVUE_API_TOKEN_FILE`, and then with credentials; no publishing accepted. |
| `pion/rtp`, `pion/opus` | RTP and Opus decoding of the microphone received through the backchannel. | Do not validate the AAC format accepted by the camera. |
| FFmpeg | AAC-LC/ADTS encoding of the microphone; live view and camera images of the web interface. | Encoder different from Android's; bounded execution. |

The Go versions actually used are in [go.mod](../go.mod); the image build and
its FFmpeg in [Dockerfile](../Dockerfile).
The APK dependencies and the ARM ABIs do not automatically become
dependencies of the Go bridge.

## 11. Reconstruction plan and tests

1. **Offline framing:** implement and test the discovery vector above, partial
   reads and writes, sizes 0/limit, unknown flags, truncated JSON, several
   units and unexpected types.
2. **Fictitious TCP/UDP peer:** simulate discovery, accepted/refused login,
   absent or wrong-type `C`, LIVE ACK V1/V2, rejected audio selection,
   video-only fallback, repeated ACK, disconnection and cancellation. No real
   device.
3. **Synthetic media:** test truncated frames, invalid AAC/PCM, Annex B,
   SPS/PPS, IDR, parameter changes, clocks, reset and PTS wrap;
   check RTP/RTSP decoding with the bridge RTSP server (gortsplib) and FFmpeg
   in an isolated environment. Check the delays, the closing and the
   multi-camera concurrency.
4. **Simulated talkback:** check `Q=5`, `P=[3]`, the type 201 framing,
   the pacing of the units, the possible refusal, the mutual exclusion and the
   return to receive-only. A simulator validates the client implementation,
   not the physical playback.
5. **Separate real validation:** only with an explicit authorization
   naming the camera, the operations and the limits; check the existing
   sessions, bound the duration and the attempts, use an isolated local
   receiver and close cleanly. An acoustic confirmation must be observed
   independently before announcing the talkback as working.

The existing bridge makes it possible to start from the code in
[`internal/netvue`](../internal/netvue/) rather than starting over; the
associated tests are in that same folder. The steps above also serve as
acceptance criteria for another implementation.

## 12. Summary and unknowns

The classic LAN path and the H.264/AAC reception are described well enough
for a targeted prototype; they do not guarantee universal support. The points
that prevent a "everything works" claim are in particular:

- Generation, model, firmware and real capabilities of each camera; origin
  and validity of its local information.
- Algorithm/use of the CRC and of the sequence, non-zero options and flags,
  behavior of other response versions and meaning of the second LIVE ACK.
- Effect and persistence of Q7, exact meaning of `samplesize`, PCM order,
  codecs and frequency actually announced by other firmware versions.
- Unit and origin of the PTS for each model, prolonged synchronization,
  H.264 fragmentation and behavior on reconnection.
- AAC encapsulation actually produced by Android and effect of the audio ACKs
  (playback on the speaker is confirmed on the production cameras).
