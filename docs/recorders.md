# Recorders and other software

Settings tried in containers to read the bridge with a recorder, a relay or a
player, outside Home Assistant and Frigate. Evidence level of each function:
[compatibility matrix](./compatibility.md). Isolated trials
(simulator, internal Docker network), not on real cameras:
[phase 78 report](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase78-audit-connexions.md).

## Common to all

For a camera whose stream is `front`, with the bridge started with
`--rtsp-listen 0.0.0.0:8554` and a token
([network and security](./network-and-security.md#players-and-recorders-on-another-machine)):

| Stream | URL |
|---|---|
| HD, sound, microphone | `rtsp://netvue:<password>@<bridge>:8554/front` |
| SD, no sound | `rtsp://netvue:<password>@<bridge>:8554/front_sd` |

- **TCP only.** The bridge answers `461 Unsupported Transport` over UDP.
  FFmpeg and VLC fall back to TCP on their own; software that insists on UDP
  goes through [MediaMTX](#mediamtx).
- **Microphone in Opus only**, on the HD stream only. Shinobi, Kerberos and
  probably Blue Iris send G.711 only: no microphone there.
- **The playback password also opens the microphone.** Software that asks
  for the backchannel can speak through the camera: give the URL to trusted
  software only.
- **Recovery.** A reconnection pauses the stream without closing it: the
  next session starts about 3 s after a drop if the session that dropped had
  published at least 30 s of images, up to 30 s when drops come faster. A
  reader that waits longer than the pause stays connected. After a session
  without an image, the stream closes, and the software must reconnect by
  itself (tested offline, not yet on a real camera).

## Agent DVR

Tried with 7.0 and 8.4.2, added through the API (encoded URLs).
`mainstream` is recorded, `substream` is the live view:

```bash
curl "http://<agent>/command/addCamera?name=Entrance&raw=1\
&mainstream=rtsp://<bridge>:8554/front&substream=rtsp://<bridge>:8554/front_sd\
&username=netvue&password=<password>"
```

- Recording, playback and recovery (9 s) work; TCP is chosen by itself.
- **Microphone (8.4.2)**: the live view must be on `/front`, so
  `substream=rtsp://<bridge>:8554/front`, then *Edit camera → Talk*, model
  **go2rtc**. With `substream` on `/front_sd`, Agent reports "SDP contains
  no audio tracks". The "ONVIF" model fails without an ONVIF service.
- **Sound in 8.x**: a camera added through the API gets no paired
  microphone (`micpair`), so recordings have no audio track. Adding it in the
  UI was not tried. 7.0 records the sound.
- Changing a camera with `addCamera` clears the parameters left out,
  `substream` included.

## ZoneMinder

Tried with 1.38.6. Monitor type **Ffmpeg**, method **RTP/RTSP**, user
`netvue` and password:

- **Storage**: `Video Writer` = *Camera Passthrough* and `Record Audio`
  checked. Without them, no MP4 and no sound.
- Through the API: `POST /zm/api/monitors.json` with `Monitor[Type]=Ffmpeg`,
  `Monitor[Method]=rtpRtsp`, `Monitor[User]`, `Monitor[Pass]`,
  `Monitor[VideoWriter]=2`, `Monitor[RecordAudio]=1`; validation also needs a
  `Monitor[Device]` (`/dev/video0`).
- Recovers within 20 s. ZoneMinder has no microphone.

## Shinobi

Tried with the `dev` image (December 2026). RTSP monitor, **TCP** transport,
recording in copy mode: one-minute MP4 segments, sound included on HD.

- **Slow recovery**: Shinobi retries after 5 s, then every **10 min** from
  the third failure. After a long outage, restart the monitor instead of
  waiting (advice, not tried).
- No microphone: its talkback, on an unreleased branch, takes G.711 only.

## motionEye

Tried with `edge` (motion 4.7.1), through the API: `POST /config/add/` with
`"proto": "netcam"`, `"scheme": "rtsp"`, the host, port 8554, path `/front`,
user `netvue` and TCP transport; continuous recording with *passthrough* to
avoid re-encoding. In the UI, the equivalent is an RTSP network camera (not
tried).

- **No sound**: motion records video only, even when the stream has AAC.
  No microphone.
- Recovers in 46 s.

## Scrypted

Tried with server 0.150. **RTSP Camera** plugin: two URLs (HD then SD), user
`netvue` and password.

- **Rebroadcast** prebuffers the first stream only: enable SD too if
  something reads it.
- Install the **Snapshot** plugin: the RTSP plugin alone refuses snapshots.
- Recovery: Rebroadcast restarts the session 5 s after the outage.
- **No microphone**: the RTSP plugin has no intercom, and the ONVIF plugin
  rejects the bridge (it has no ONVIF service). See
  [ONVIF](./compatibility.md#onvif-20).
- HomeKit through Scrypted needs Docker in `host` network mode (Scrypted
  documentation).

## go2rtc

Tried with 1.10.0, the version in Home Assistant 2026.12, one stream per
line:

```yaml
streams:
  front: rtsp://netvue:<password>@<bridge>:8554/front
  front_sd: rtsp://netvue:<password>@<bridge>:8554/front_sd
  front_opus: ffmpeg:front#audio=opus     # WebRTC sound: WebRTC has no AAC
  front_mjpeg: ffmpeg:front#video=mjpeg   # MJPEG, at the cost of transcoding
```

For a single stream with live view, WebRTC sound and microphone, Frigate's
go2rtc 1.9.14 takes three sources (validated in real use,
[Add a camera](./frigate.md#add-a-camera)): `rtsp://…/front#backchannel=0`, `rtsp://…/front` and
`ffmpeg:front#audio=opus`; that go2rtc cannot add the backchannel to a
connection already open.

- Outputs measured: RTSP (`rtsp://<go2rtc>:8554/front`, TCP only),
  `api/frame.jpeg?src=front`, `api/stream.m3u8?src=front`,
  `api/stream.mp4?src=front`,
  `api/stream.mjpeg?src=front_mjpeg`, WebRTC.
- **Microphone**: pushing sound into a stream already playing works, as
  Home Assistant does:
  `POST /api/streams?dst=front&src=ffmpeg:/path/sound.wav#input=file#audio=opus`.
  Offering the backchannel again to another RTSP client (`?backchannel=1`)
  failed, and once caused a reconnection loop.
- Recovery: readers stay connected and frames come back when the bridge
  serves the stream again.
- The `onvif` output serves one profile per stream, without microphone or
  discovery. It stays open until go2rtc has `api` and `rtsp` credentials
  (from its code; protection not tried).

## MediaMTX

Tried with 1.22.1. It is the only relay tried that serves UDP, and it records
and plays back:

```yaml
playback: yes
paths:
  front:
    source: rtsp://netvue:<password>@<bridge>:8554/front
    record: yes
  front_sd:
    source: rtsp://netvue:<password>@<bridge>:8554/front_sd
    alwaysAvailable: yes
```

- Outputs measured: RTSP over TCP and UDP, HLS
  (`http://<mediamtx>:8888/front/index.m3u8`), playback (`/list`, `/get`).
- **8 kHz audio**: `alwaysAvailable` is refused on HD
  (`sampleRate must be >= 22050 for MPEG4Audio`), because the camera sends
  8 kHz AAC. Keep it on `_sd`, which has no sound.
- No microphone: MediaMTX does not relay the backchannel.
- Recovery: readers are dropped at the outage; the source comes back about
  5 s after the bridge. The `RTP packets are too big` message is harmless.

## VLC

Tried with 3.0.21 and live555:

```bash
vlc --rtsp-tcp "rtsp://netvue:<password>@<bridge>:8554/front"
```

- Without `--rtsp-tcp`, VLC falls back to TCP after the 461.
- Debian 13's VLC lacks the live555 module and cannot play RTSP.
- No microphone. After an outage the picture stays frozen: start playback
  again.

## See also

- [Home Assistant](./home-assistant.md) and [Frigate](./frigate.md), the two
  main paths
- [Troubleshooting](./troubleshooting.md): refused connections (401, 421)
