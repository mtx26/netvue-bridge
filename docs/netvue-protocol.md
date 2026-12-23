# Netvue LAN protocol: facts and limits

> Developer reference — see the [documentation home](./README.md).

Summary of the evidence from the analyzed Android code and from earlier
authorized tests. This is neither a manufacturer specification nor a
guarantee of compatibility. The active code is `internal/netvue/` (protocol,
media, supervision) and `internal/manager/` (sessions, RTSP, backchannel).
The phase reports cited below are kept in the [Git history](https://github.com/mtx26/netvue-bridge/tree/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings); the decompiled sources stay local
(`decompiled/`, ignored by Git).

Levels of evidence, shared by the protocol pages:

- **APK**: behavior of the Android code, examined statically;
- **Real**: observed on a specific camera, not proof for all models;
- **Go**: choice made by the bridge implementation, covered by local tests;
- **Hypothesis**: interpretation verified neither in the APK nor on a camera.

## Confirmed by the available evidence

- **APK**: the analyzed Android code contains a UDP broadcast discovery.
  **Real**: a unicast request and its response were also tested.
- **Go**: the user search sends a V2 UDP/36868 request to the broadcast
  address of the configured interface's subnet, resends it every 500 ms and
  collects for two seconds (`NETVUE_DISCOVERY_DURATION`) the responses
  compatible with the Go session, deduplicated by address. The unicast
  discovery of a session also resends its request. Go choice: in
  production, a camera behind a Wi-Fi repeater missed 1 search out of 17
  with a single request. The announced address
  must match the sender; other packets are ignored.
  **Real**: an authorized search found camera 2 from the server.
  This filtering does not by itself establish the video compatibility of the
  model.
- **APK, Real**: discovery responses are framed and contain JSON units. A
  response observed on camera 2 announced its source address, a TCP endpoint
  and local authentication information.
- **APK, Real**: the historical framing has a fixed 16-byte binary header, a
  bounded body length, a flag field and a packet type. Commands are JSON
  units; media use a distinct type.
- **APK**: the application has paths other than the classic LAN:
  CameraII (another camera/session protocol), the Netvue TCP relay and Agora
  (cloud media SDK). Only the relay is covered, [below](#netvue-relay).
- **Real**: during earlier, explicitly authorized tests on camera 2, the
  login and the LIVE request succeeded; H.264 was received and an RTSP/TCP
  publication was decoded.
- **Real, APK, Go**: camera 2 answered a version 2 LIVE request with a `V=1`
  confirmation and an explicit result equal to zero. The code accepts `V=1`
  and `V=2`, but only the `V=1` response is documented as observed on a
  camera. The analyzed Android code also uses `V` to choose a version 1 or 2
  ACK decoder on the classic LAN path. It maps a missing or unknown version to
  an unrecognized packet. Keep both accepted values and reject missing or
  unknown versions; the offline tests cover these cases. This APK observation
  does not describe the CameraII branch.

## Binary envelope and classic LAN exchanges

The elements below describe the classic LAN branch of the APK, not
CameraII. They bring together the static code, the packets crafted by the Go
tests and the current implementation; they are not a manufacturer
specification.

### Envelope

The APK serializes commands as packets of type `200` and media as packets of
type `201`. Over TCP, Go reads the 16 header bytes, then exactly the announced
number of bytes; a UDP datagram must contain a complete packet.

| Offset | Size | Field | Encoding and finding |
|---:|---:|---|---|
| 0 | 4 | Body length | Little-endian integer, excluding the header. |
| 4 | 4 | Sequence | Little-endian integer in the APK; meaning/use on the LAN not established. Go emits zero. |
| 8 | 4 | CRC | 32-bit field; algorithm and coverage not established. Go emits zero. |
| 12 | 2 | Flags | Little-endian; zero in the packets described. Go rejects a non-zero value. |
| 14 | 2 | Type | Little-endian; `200` command, `201` media. |
| 16 | variable | Body | UTF-8 JSON array for a command; media body below for type 201. |

Go bounds the body to less than 1 MiB. The APK has a bound of that size in a
packet parser, but this does not show that its TCP decoder also applies it.
Go checks length and flags, but not the sequence and CRC fields: they are
emitted as zero, and their semantics are not established.

### Discovery and authentication

| Step | Message | Established behavior |
|---|---|---|
| Discovery | UDP/36868, request `Q=8`, `V=2`, `P=[]`; response `A=8`, `V=2`. | Go checks the sender and that the announced address matches the target. `P[0]` (serial), `P[1]` (firmware) and the properties of `P[5]` are kept as optional metadata; `P[2]` is the host, `P[3]` the TCP port, `P[4]` the local key. `C` may be missing; if present, Go requires a zero integer. |
| Classic LAN login | TCP, command `Q=1`, `V=1`; `P` contains the local key, a random 32-bit integer, the local user name, the announced host and port. | The integer is present in the Android request; its function on the camera side is unknown. The Android code uses a TCP login with no apparent application-level encryption. Go keeps the key in memory and does not log it. |
| Login ACK | `A=1`, `V=1` or `V=2`, result `C`. | The Android ACK objects may keep a default "success" value if `C` is missing; no explicit validation of `C` is visible in the LAN handler studied. Go requires an explicit integer result and continues only with `C=0`. This is a deliberate strict validation, not an exact reproduction of the APK. |

CameraII uses another authentication, another transport and distinct session
data; these details are not represented by the Go client.

The discovery fields exposed by the bridge API (`connection_port`,
`metadata`) are described in [bridge.md](./bridge.md); they come from the UDP
response already needed for the connection, with no additional request and no
cloud access. The local key, `offlineToken`, `ability` and `clientVersion` are
never exposed or logged; the SSID is never logged. `offlineToken` stays in
memory, to bind a reset camera to the Netvue account
([commissioning](./netvue-cloud.md#commissioning-a-vigil)). The Wi-Fi level (`wifiSL`)
has no longer been read since phase 75 (**Real**: always 0 on the three
cameras).

### LIVE, selection and audio direction

| Step | Message | Fields and handling |
|---|---|---|
| LIVE selection | Request `Q=3`, `V=2`, `P=[1, channels, [start, end]]`. | `1` is the LIVE task. A channel is `[mediaType, quality]`; the quality is `ENvMediaQuality` (APK: 0 AUTO, 1 HD, 2 BALANCE, 3 SD), the APK sets the same level for audio and video. Go choice: `serve` requests HD video `[1,1]` for the main stream and SD `[1,3]` for the second session of the `_sd` substream; a camera set to `sd` quality opens only one `[1,3]` session, which serves both paths. The `test` and `run` commands request AUTO `[1,0]`. Audio `[2,0]` is added if discovery announces this capability, never for the substream. The Go interval is in Unix seconds, from now to one year later. |
| LIVE confirmation | Response `A=3`, `V=1` or `V=2`, result `C`, channels under `P`. | A channel entry is `[channel, task, mediaType, parameters]`; video type `1`, audio `2`. The audio parameters are `[samplerate, samplesize, channels]`; the unit of `samplesize` is not established. Go accepts V1/V2, requires `C=0`, and rejects a missing/invalid version or result. |
| Audio direction | `Q=5`, `V=1`, `P=[direction]`. | Values in the Android code: `0` stop, `1` camera to client, `2` client to camera, `3` bidirectional. Go requests `1` to receive audio and `3` during microphone speech (RTSP backchannel). |
| APK audio setting | `Q=7`, `V=1`, `P=[[0,1,[true]]]` before the LIVE selection in the Android command array. | The code associates it with `audioOn`. Its hardware effect and persistence are unknown; Go does not send it because it could change a camera configuration. **Real** (camera 2): without Q7, the video then A/V selections and the talkback sending worked, without establishing its effect on other models. |

After the audio selection ACK, the Android talkback path sends
`Q=5,V=1,P=[3]` without explicitly waiting for its ACK. For audio reception,
Go sends `P=[1]`; this camera-to-client direction differs from the
bidirectional setting used by talkback.

**Go**: an `A=5` response without a zero integer `C` disables talkback until
the end of the session; video and received audio continue. No `A=5` response
has been observed in real use.

### Media packets

The body of type `201` starts with a five-byte media header:

| Offset in the body | Size | Field | Interpretation |
|---:|---:|---|---|
| 0 | 1 | Type/flags | High nibble: type (`1` video, `2` audio). Bit `0x01`: keyframe flag in the Android parser. Bit `0x02`: OSD for video or PCM for audio. |
| 1 | 4 | PTS | 32-bit little-endian integer; consistent with milliseconds in the code and the available observations, with no guarantee for all models. |
| 5 | variable | Payload | Classic LAN video treated as H.264; audio with the PCM bit as PCM, otherwise AAC in the code studied. |

Go tells audio from video by the high nibble. For video publication, it
validates Annex B, NAL, SPS/PPS and IDR; the keyframe is determined by the
IDR NAL, not by the protocol bit alone. For PCM, it publishes 16-bit L16 and
converts the byte order; the PCM order of all firmwares is not confirmed.
Responses and codecs may vary by model.

### Heartbeat, end and reconnection

- In the classic LAN Android connector, the read inactivity timeout is
  30 seconds (**APK**). The APK builds a `Q=15,V=1` class and logs a received
  heartbeat, but no periodic LAN sending was found; the 10 s timer observed
  belongs to Agora. On stop, the application closes the connector. The closing
  class builds `Q=13,V=2`, whereas the response dispatch examined only knows
  Q13 V1, and no LAN sending was found: this DEX inconsistency does not prove
  that a protocol-level close is used.
- **Real** (phase 71): the camera itself emits `Q15`, about 3 s after login
  with no channel selected and in a burst (~50/s) when a fixed-level LIVE
  session no longer receives video ([detail](#authorized-real-observation--phase-71-quality-sessions-commands)).
- **Go** sends no application heartbeat and does not answer `Q15`; its
  timeouts, its video watchdog and its reconnections are described in
  [Connections and reconnection](./netvue-connections-and-reconnection.md).
- The Android choice between LAN, Agora and relay, as well as reconnections,
  depend on the login state, the transport and the failure counter; the
  `TCP_TRAN_RING` timeouts must not be generalized to the classic LAN.
  Durable multi-model reconnection is not established by the offline tests.
- The LIVE ACK V1/V2 classes have inverted parents, but their reading selects
  the received version. The Q13 dispatch also shows a request/response version
  difference; these static anomalies do not establish an actual failure on the
  cameras.

## Probable or limited

- Media units were interpreted as H.264 Annex B with a 32-bit timestamp in
  milliseconds. This is consistent with the observations and tests, without
  being a universal specification.
- Responses and the effective path may depend on the model, firmware,
  capabilities, dynamic endpoint and the application's service choice.
- Port 5555 was announced and used during historical tests, but is not a
  universal port.

## LAN audio — static analysis of the APK

The elements below come mainly from the decompiled Android code, not from a
network capture. They describe the application's classic LAN path and do not
guarantee compatibility with Vigil models.

- Audio media frames follow the header described in
  [Media packets](#media-packets): type `2`, bit `0x02` for PCM, AAC otherwise.
- The V2 selection requests video with `[1, 0]` and may add audio with
  `[2, 0]`. The audio response exposes a channel identifier, the media type
  and the parameters `samplerate`, `samplesize` and `channels`. The unit of
  `samplesize` in this response is not established: the Android player uses
  the frequency and the channels, but not this field, to configure the sound.
  It must not be interpreted as a bit depth. The APK contains AAC formats at
  8/16 kHz and PCMU at 8 kHz; their presence in the application does not prove
  that a given camera announces or uses them.
- Directions of `Q=5`: see the [LIVE table](#live-selection-and-audio-direction).
  The APK statically uses AAC-LC; the effective ADTS/LATM choice remains
  unknown until the executed options and the emitted stream are observed.
- In the decompiled code, `AndroidAECVoiceService.initAndStartRecord` starts
  the capture, `NVAudioHandlerV2.onChunkRec` processes the 2048-byte
  microphone blocks as AAC and the path encapsulates them in
  `NvCameraDataPacket` for the classic LAN transport.
  It requests `Q=5`, `V=1`, `P=[3]` (direction `TWOWAY`) after the audio
  selection, without explicitly waiting for an ACK. The type 201 envelope
  contains `0x20`, the 32 low-order bits of `System.currentTimeMillis()` in
  little-endian, then the bytes returned by the native encoder. In the ARM64
  `libmobileffmpeg.so` of APK 5.27.0, the symbol `nvAACEncInit` (`0x18a4b0`)
  and a reference to `libfdk_aac` are verified; the native analysis confirms
  the AAC-LC profile and the conditional ADTS/LATM/global-header branches of
  the FDK wrapper (`0x4cdeb0`). The effective setting of these options and the
  format actually emitted by Android remain unknown. **Real**: playback on the
  speaker of the bridge's AAC-LC/ADTS frames is confirmed on the production
  cameras (December 2026).
  CameraII uses a different envelope and must not serve as proof for the
  classic LAN.
- The bridge selects audio only if discovery announces the corresponding
  capability and falls back to a video-only selection if the device rejects
  the A/V selection. It publishes AAC/ADTS and 16-bit PCM over RTP with the
  audio clock derived from the video time origin. The ACK does not say whether
  the audio will be AAC or PCM: when audio is selected, the bridge waits for
  the first audio frame, at most 1 s after the first IDR (IDRs received
  meanwhile are dropped), before publishing, so that the first RTSP
  description already contains the audio (Go choice: otherwise the publication
  restarted, disconnecting go2rtc and Frigate, on every connection). Up to
  1.1.1 the wait started at the LIVE ACK. **Real** (production logs, December
  2026): on a weak Wi-Fi camera, 85 of 168 publications restarted, 72 of them
  within 5 ms of the publication. Inferred from the code (the ACK time is not
  logged): the IDR that started them came after the 1 s window, before any
  audio. The
  standard Android player also uses 16-bit PCM regardless of `samplesize`; the
  PCM byte order on this camera remains unverified. The application's PCMU
  decoder is not implemented by the bridge.
- Camera 2 answered `[8000, 1, 1]` for its audio channel. The initial
  rejection came from the incorrect interpretation of `1` as a bit depth.
  A frame without a PCM flag contained ADTS; with the fix, FFmpeg decoded
  H.264 and mono 8 kHz AAC-LC in parallel. Perceptual synchronization and
  prolonged stability remain to be measured.

The static analysis and the bridge's synthetic tests are recorded in
[the phase 37 report](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase37-audio-ha.md). The exact encoding of
the frames received by each model and the real synchronization remain to be
validated; simultaneous duplex is not demonstrated (the cameras announce
`canTalk` without `canTwoWay`).

## Additional DEX and ARM64 evidence

The additional analysis of the DEX and the ARM64 libraries specifies what the
code builds and handles, without removing the unknowns on the firmware side:

- `NetviewPacketHead` places the sequence at offset 4 and the CRC at offset 8.
  `NvProtocolPacket.withEmptyHead` starts from 16 zero bytes; the classic Java
  path fills in the length, the flags and the type, with no visible
  calculation of sequence or CRC. The classic TCP decoder consumes the length
  and the type, but does not check these two fields. The examination of the
  DEX references found only zeroing in the CameraII NAT classes; no increment
  or call to the getters was established. The CRC's coverage, its algorithm
  and the firmware's use of the sequence remain unknown.
- The classic login path builds `Q=1,V=1` from
  `NvCameraLANService.doLogin`, via `NvCameraRequestMaker.makeLoginUnit` and
  `NvCameraCMDClientLoginReq.writeToTarget`, then the encoder and the TCP
  connector. The random integer comes from a generator seeded with the time;
  no challenge-response using it was found. The V2 ACK exposes two strings
  named random and MD5, but no later use was established.
  The Android handler does not explicitly check `C` before success;
  Go deliberately keeps the stricter requirement of an explicit result.
- `Q15` heartbeat, `Q13` close and talkback: see
  [Heartbeat, end and reconnection](#heartbeat-end-and-reconnection) and
  [LAN audio](#lan-audio--static-analysis-of-the-apk).
- CameraII follows a distinct protocol: session login/ACK, then a media
  socket with a session identifier and internal envelopes. Its internal frame
  sequence is not the sequence field of the outer header; these facts do not
  allow inferring the classic LAN behavior.

The calls, offsets, search limits and Go comparison are detailed in
[the phase 41 report](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase41-detail-protocole-lan.md).

## Authorized real observation — camera 2

Two sequential sessions were observed from the Debian server after prior
confirmation that no connection was established; the production service
`netvue_netvue-bridge` was then stopped (`0/0`). The temporary observer
decoded headers and metadata in memory, with no PCAP, no raw JSON content, no
audio/video payload, no RTSP publication and no service modification. The
received video and audio were passed to a memory sink that immediately
discarded them.

| Observed exchange | Result and interpretation |
|---|---|
| Targeted UDP discovery | Request Q8/V2, `P=[]`, 22-byte body; response A8/V2, C=0, 197-byte body. The device announced the TCP endpoint 5555 and audio. The port is specific to this observation, not universal. |
| TCP login | Request Q1/V1, 85-byte body (control) then 84 (talkback); ACK A1/V1/C=0, 28-byte body in both sessions. The values of P, including key and nonce, were omitted. |
| Video-only selection | Q3/V2, 55-byte body; two responses A3/V1/C=0 (68- and 70-byte bodies) were observed for one request. The second arrived after the media started; its meaning is not established. |
| A/V selection and talk direction | Q3/V2 with two channels, 61-byte body; ACK A3/V1/C=0, 87-byte body. The audio parameters observed were `[8000,1,1]`. The client then sent Q5/V1/P=[3], 23-byte body. No A5 ACK was observed during the 3.53 s of this session. |
| Downstream media | 25 s control: 206 type 201 video packets, bodies of 465 to 67,740 bytes; initial/final PTS 0/13,546, one non-increasing transition. 3.53 s talkback: 24 video packets and 22 audio-type media packets; no content was kept. |
| Talkback frames emitted | Seven type 201 audio media packets, with mono 8 kHz AAC-LC ADTS (ADTS frequency index 11), ADTS lengths 370, 333, 253, 225, 235, 226 and 435 bytes. The generated signal was a 700 Hz sine of 0.70 s at 3% of full scale; the AAC framing lasted 0.896 s. This confirms the TCP sending, not audible playback on the speaker. |
| Outer header | Sequence and CRC were both zero on the datagrams, commands and media observed. Outer flags zero. This confirms the values emitted/accepted during these sessions, not the behavior with non-zero values. No Q15 appeared during the 25 s control window; the duration proves nothing beyond that. |

Go carried the exchanges through to LIVE and sent the talkback signal with no
protocol error detected. The observation demonstrates neither acoustic
acceptance nor sound at the speaker (confirmed afterwards on a real camera in
December 2026, through the bridge's RTSP backchannel). The received bodies were
not recorded or decoded independently; the non-increasing PTS transition must
be tracked, but one occurrence with no exact timestamp and no publication
failure is not enough to justify a fix. The test sink did not exercise RTSP
publication; the Go normalizer already handles collisions and clock
regressions by advancing one millisecond, with dedicated synthetic tests. No
demonstrated Go defect was therefore fixed.

## Authorized real observation — phase 71 (quality, sessions, commands)

Read-only tests on cameras 1 and 2 (firmware `4203411735`), alongside
production, with no interruption measured on the MediaMTX side (the
production publication of the time).
Detail: [phase 71](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase71-exploration-possibilites.md).

- **Quality**: `[1,1]` (HD) gave 1920×1080 H.264 Main@4.1, ~2 Mbit/s;
  `[1,0]`, `[1,2]` and `[1,3]` 640×360 Main@3.0, ~0.3 Mbit/s, ~12–15 fps, GOP
  ~1 s. The video ACK carries `[bitrate, framerate, width, height, …,
  playTime]` (APK `NvCameraChannelParamVideo`); bitrate and framerate were 0
  there. The audio stays `[8000,1,1]` whatever the level.
- **AUTO (`0`)**: the session starts at 640×360, then the camera switches to
  1080p by itself after ~10–11 s, with a new `A=3` ACK and a new SPS (4
  observations). Production recordings alternate 360p and 1080p.
- **Degradation after congestion**: 12 s of back-pressure on the session
  (reading suspended) makes the camera switch to **keyframes only** (~1 IDR
  every 1.2 s, no P frame). AUTO goes back to 360p at the same time. At fixed
  SD or HD levels, the video can even disappear for several seconds, with ~50
  `Q15` per second. A 5 s pause has no effect. No spontaneous recovery: a
  production session stayed in I-only for more than 10 h, and another for 23 h.
  Resending the same `Q3` on the session restores 12.5 fps immediately
  (verified in AUTO and in fixed HD). The APK sends no stream feedback on the
  LAN.
- **Sessions**: up to five simultaneous sessions per camera (production +
  four, two of them HD) were accepted; the HD and SD encoders are
  independent. No `SESSIONS_LIMIT_EXCESS` error (APK, code 4) appeared; the
  exact limit is not established.
- **Re-selection**: a new `Q3` on the same session changes quality in
  ~0.2 s, with a second `A=3` ACK and a new SPS. The two historical ACKs of 68
  then 70 bytes are explained by the AUTO rise 360p → 1080p (width and height
  at 3 then 4 digits).
- **Heartbeat**: the camera emits `Q=15,V=1,C=0` about 3 s after login
  when no channel is selected, and in a burst (~50/s) when a fixed-level LIVE
  session no longer receives video; never observed during a normal LIVE.
  The APK logs it without answering; Go does not answer it either.
- **Ignored commands**: `Q2` (channel list), `Q6 [[],[]]` (plugin list, alone,
  grouped or after LIVE) and the IMAGE media type `[3,x]` produced no response
  and no media. The REPLAY task (`P[0]=2`) caused a burst of `A=11,P=[2]` (APK:
  `PLAYBACK_FILE_NOT_FOUND`), consistent with the absence of an SD card.
- **Camera errors `A=11`**: the code is `P[0]` (APK `ENvCameraCMDError`:
  0 UNKNOWN, 1 TOKEN_INVALID, 2 PLAYBACK_FILE_NOT_FOUND, 3 CODEC_ERROR,
  4 SESSIONS_LIMIT_EXCESS); only `P=[2]` was observed in real use. Go choice:
  an `A=11` received before the LIVE `A=3` ACK ends the session at once with
  a diagnostic naming the code, then the supervisor retries as after a
  disconnection; during an established LIVE, it stays ignored for lack of
  proof of its effect.
- **Discovery `ability`** (`P[6]`): dictionary `{CN, CN2, VI}` of masks
  decoded by the APK `NvCameraAbility`; these cameras notably declare
  `canVideoSelect`, `canTalk` without `canTwoWay`, H.264 without HEVC and no
  PTZ.
- **Network surface**: only TCP/5555 and UDP/36868 respond; there is no RTSP,
  no ONVIF/WS-Discovery, no HTTP, no SSDP, no mDNS (full TCP scan and targeted
  UDP probes).

## Re-selection after congestion — phase 72 (Go choice and real tests)

Go choice: when three IDR access units follow each other with no P frame over
at least 2 s, the bridge resends the same `Q3` (same channels, no `Q5`
afterwards). After two re-selections with no P frame, the session ends and the
usual reconnection takes over. Detail: [phase 72](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase72-fluidite-congestion.md).

Confirmed on cameras 1 and 2 (test sessions, AUTO level, congestion by
suspending the client for 15 s):

- a `Q3` sent once keyframes-only have set in restores 12–13 fps in less than
  a second; the session restarts at 360p and AUTO goes back up to 1080p
  10–11 s later, with a new `A=3` and a new SPS each time;
- a `Q3` sent at the moment the congestion stops has no effect;
- after the congestion, the camera sometimes stopped all video for ~9 s before
  switching to keyframes-only (camera 2, two tests); in other tests it did so
  in 1 s (cameras 1 and 2). The cause of this difference is not established;
- received audio and a talkback in progress (`Q5 P=[3]`, client media)
  continue during and after the re-selection, with no new `Q5`; the output
  through the speaker was not listened to;
- during an AUTO resolution change, up to three IDRs arrive within the same
  second, followed by P frames;
- two simultaneous sessions of the same camera at fixed levels `[1,1]` and
  `[1,3]`, in addition to production, give 1920×1080 and 640×360 from the
  first second, whether the second requests audio or not. After the same
  congestion, each switches to keyframes-only and returns to 12–13 fps after
  its `Q3`, without changing resolution (camera 2,
  [phase 73](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase73-nouvelle-architecture.md)).

## Netvue relay

Away from the camera's network the application reaches it through the Netvue
cloud: Agora when the camera list says `rtsaAvailable` (Real: true for our
cameras), else a Netvue TCP relay, which it also falls back to (APK,
`NvCameraServiceCenter`). The bridge implements the relay alone: Agora needs
its proprietary SDK.

- **Ticket** (APK, Real): asked of the cloud over MQTT
  ([Netvue cloud](./netvue-cloud.md#live-ticket)); it gives the relay's
  address, a plain port, a TLS port and a ticket.
- **Connection** (APK, Real): TLS to the TLS port; the application falls back
  to the plain port when the ticket has none (APK), the bridge does not. The certificate names Netvue's domain `nvts.co`, not
  the address (Real, a relay in Frankfurt): the application checks the chain
  alone (APK); the bridge also asks for that domain (a Go choice).
- **Envelope** (APK, Real): the LAN's 16-byte header.
- **Login** (APK, Real): type 274, `{"clientID": user name, "ticket",
  "callType": 0}`. No local key and no `Q1`.
- **Answers** (APK, Real): type 237 `[true,0]` (the second value is 0 success,
  1 already logged in, 2 bad request, 3 session closed, APK), then type 246
  with an empty body once the camera has joined, 0 to 2 s later. An asleep
  camera never joins: 237 alone (Real, 15 s).
- **Session** (APK, Real): the LAN's packets from there on: type 200 commands
  (`Q3` selection, `Q5` direction) and type 201 media, video, AAC audio and
  talkback included (Real: HD 1920×1080 at 12 frames/s and about 1.6 Mbit/s,
  SD 640×360, AAC-LC 8 kHz mono, a 2 s talk during which the camera muted its
  microphone on its LAN session too).
- **One session per camera** (Real): two clients with two tickets share the
  camera's relay session; the second one's quality replaced the first one's,
  which received a second type 246 and a new `A3`. A LAN session of the same
  camera stayed connected; whether its quality follows is not tested.
- **End** (APK): type 275 `[0]` before closing; type 247 when the relay stops
  the session, never observed: the bridge takes it with or without a body.

Go choices: a new ticket for each session; the TLS port alone; a session
that the relay ends or that loses its video, and an outage on the way to the
cloud or the relay, are retried as on the LAN; a ticket refused, a
certificate that is not Netvue's or a camera that does not join end the
supervisor, and the manager tries again no sooner than it reads the cloud
(`NETVUE_CLOUD_INTERVAL`).

Not verified: the length a relay session may last, a camera on another
network than the bridge's, relays of other regions and their certificates,
the plain port, an account that owns the camera.

## Unverified

The universality of TCP/5555 (camera 2 historically announced this endpoint
and accepted a session); authentication without the cloud and the path chosen
for all models; the meaning of
some sequence/CRC fields and of `samplesize`; the audio transport of each
firmware; generic fragments, B-frames and 24/7 stability; the result of an
audio `A=5` ACK after the Go request `Q=5,P=[1]` (Go behavior
[above](#live-selection-and-audio-direction)); the effective `Q=13` close
despite the observed version inconsistency.

## Safeguards and security

- Accept discovery only if the source and endpoint match the targeted
  address (or the sender on the subnet for a broadcast search); bound lengths,
  number of responses and timeouts.
- Require an explicit integer result at each login/LIVE selection step;
  reject `null` as well as incomplete or unexpected packets. In discovery,
  the result remains optional, but must be a zero integer if present.
- Do not log the local key, identifier, token, media or raw frame.
- The camera gives its local key to anyone who asks: the discovery request
  `Q=8,V=2,P=[]` carries no secret, and the response carries the key in
  `P[4]` (**APK, Real**). That key alone is enough for the login, LIVE and
  the speaker: the bridge has no other secret and does all three on real
  cameras (**Real**, through the bridge). Any device on the camera's network
  can therefore watch it and talk through it, with no pairing nor account,
  without the bridge and without evicting it (five simultaneous sessions
  were accepted, phase 71). Unknown: whether the response is unicast or
  broadcast, and the behavior across subnets or VLANs.
- The observed TCP login also sends the key with no apparent
  application-level encryption; the Go implementation keeps this behavior,
  which is necessary for interoperability. The bridge keeps the key in
  memory, out of the logs, the files and the API: it does not widen this
  exposure. Use only a trusted or isolated LAN: this protocol protects
  neither the key nor the media.
- The Go tests use crafted responses or a local peer.
