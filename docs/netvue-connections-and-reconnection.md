# Netvue connection timeouts and reconnection

> Developer reference — see the [documentation home](./README.md).

Concise reference of the rules used by the Go bridge. These are implementation
limits unless stated otherwise.

References: [protocol](./netvue-protocol.md),
[LAN specification](./netvue-lan-client-spec.md),
[bridge](./bridge.md).

## Camera connection

| Step | Timeout | Rule |
|---|---:|---|
| UDP discovery | 2 s | `Q=8,V=2,P=[]`, port 36868; target or broadcast. The search on the network listens for `NETVUE_DISCOVERY_DURATION` (2 s by default). |
| Camera TCP | 2 s | Connection to the announced address and port. |
| Command write | 2 s | LOGIN, LIVE, audio direction and talkback. |
| LOGIN | 4 s | At most 8 packets; requirement `A=1,V=1/2,C=0`. |
| Local RTSP port at startup | 30 s | Retried every second: the old bridge may still hold it during a stack update. |
| RTSP server (gortsplib) | 10 s | Read and write: gortsplib defaults. |
| RTSP 400 reply | 1 s | Held back before sending, in the faulty connection only; gortsplib then closes that connection. Bounds the go2rtc 1.10 reconnection loop (backchannel configured twice) to one attempt per second. |

After LOGIN, the camera receives `Q=3,V=2` with HD video `[1,1]` (main stream)
or SD `[1,3]` (`_sd` substream, or camera set to `sd` quality), then audio
`[2,0]` if its discovery announces it, except for the substream. The `test`
and `run` commands request AUTO `[1,0]`. The LIVE interval is limited to now
plus one year.

- If A/V is refused, a new video-only request is tried once.
- No media is accepted before `A=3,V=1/2,C=0`.
- After audio selection, the direction is `P=[1]` for reception.
- Talkback: `P=[3]`, then back to `P=[1]`.
- A successful write of `P=[3]` proves neither hardware acceptance nor sound
  emission.

## Video watchdog

| Situation | Timeout | Effect |
|---|---:|---|
| First publishable frame | 15 s | Close: video start impossible. |
| After the first frame | 30 s (`NETVUE_VIDEO_SILENCE_TIMEOUT`) | Close: video stream interrupted. |
| SPS/PPS change | same | Wait for the next IDR; none within that delay after the last published frame: close, video stream interrupted. |
| Keyframes only (3 IDR without a P frame, over 2 s or more) | ~2.5 s | Same `Q3` sent again; after 2 resends without a P frame, close: video stream interrupted. |

Detection covers video reception and publication, not audio. After congestion,
the camera sends only keyframes (~1 per 1.2 s) until the next `Q3`; this mode
satisfies the 30 s timeout, hence the re-selection
([phase 72](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase72-fluidite-congestion.md)).
A camera's status exposes the published frame rate (`health.frame_rate`).
In `serve` mode and `hd` quality, the bridge opens two sessions per camera:
the main stream (1080p, sound, microphone) and the 360p `_sd` substream
(video only), except with `NETVUE_SUB_STREAM=0`. In `sd` quality, a single
360p session serves both names. Each session has its own timeouts and its own
reconnection. A fatal substream error does not stop the camera: it is
restarted every minute.
A video packet repeated exactly with the same PTS is not republished; a PTS
that stays unchanged for 30 s interrupts the session. An isolated collision or
a PTS going backwards is still accepted. The APK tolerates 30 s of read
inactivity over the LAN, but this does not demonstrate its video watchdog.

## Reconnection

The supervisor discovers the camera, then keeps in memory the information from
a successful authentication. After a drop, it first tries TCP and LOGIN
directly; on a network error or a login refusal, it rediscovers before
retrying. A fresh discovery followed by a login refusal remains fatal. The key
is neither persisted nor logged.

```text
2 s -> 4 s -> 8 s -> 16 s -> 30 s -> 30 s...
```

- Maximum: 30 s (`NETVUE_RETRY_MAX_DELAY`), with a random variation between 75% and 100% of the delay.
- Return to 2 s when the session that just dropped published video for at
  least 30 s (from the first to the last frame); failures before publication,
  or after less than 30 s of frames, keep the growing wait. Threshold taken
  from the logs of a weak Wi-Fi camera (2026-12-15, 44 published sessions):
  the keyframe-only drops came after 48 s of frames or more; a single session
  had fewer than 30 s (about 8 s, then 30 s of silence). Not yet validated in
  real use.
- Recoverable errors: discovery, network, EOF, closed connection, interruption,
  timeout exceeded, first video missing, camera error `A=11` received before
  the LIVE ACK.
- Fatal errors: login rejected after a fresh discovery, invalid protocol or
  frame, invalid URL, fatal video error (RTSP listen impossible, path already
  served, RTP encoder).
- No global cap on recoverable attempts.
- Explicit cancellation: immediate closing of the sockets.

The RTSP path stays published from one session to the next: a reader that
waits longer than the pause, such as Frigate's FFmpeg (10 s socket timeout)
after a 2 s retry, sees a pause instead of EOF then 404; after longer retry
delays it reconnects to the same path. The next session resumes at an IDR; the RTP clock advances by the
pause, and the audio resumes with the first video frame. A new resolution
reaches the readers in band and new readers in the description. A session
that ends without an image closes the path, so that a camera that is away
answers 404, which Home Assistant's stream probe reports. The path also
closes when the supervisor stops (fatal error, camera removed, new address or
quality, shutdown), and is published again when the audio format changes.

A fatal error ends the session's supervisor, without the quick 2 to 30 s
attempts: the camera goes to `failed` (`health.state` = `unavailable`). In
`serve` mode, the manager restarts it once a minute (`NETVUE_FAILED_RETRY_DELAY`), without limit, because
the cause may go away (session limit, Netvue application open). The `run` and
`test` commands stop.

During recoverable retries, the camera's `state` field in the bridge API stays
`supervising`.

A camera put to sleep from the Netvue cloud ([MQTT `sleep`](./netvue-cloud.md#aws-iot))
answers neither the session nor discovery: recoverable errors (`LIVE packet`,
then `discovery`). Real, 2026-12-22: for a 10 s sleep, `health` turned
`unavailable` after about 10 s, and video resumed about 8 s after the wake, at
the next retry: 17.9 s without video in all.

With a Netvue account in the bridge, a camera that the last cloud read shows
asleep has no session: its `state` and `health.state` are `asleep`, not a
failure. A sleep set from the bridge shows at once; one set by the app, at
the next read (5 min, `NETVUE_CHECK_INTERVAL`). A sleep schedule sets the
same value (Real, 2026-12-22), but until that read the camera fails as before:
2 min 17 s shown unavailable for a two-minute schedule
([#169](https://github.com/mtx26/netvue-bridge/issues/169)). The session
starts again at once when a read shows the camera awake, when the cloud
cannot tell (read failed, login refused, account removed) and when the camera
answers a search ([transitions](./model/camera-states.md)).

### Per-camera health

The API exposes `health` separately: `connected` after video publication,
`degraded` after 10 s (`NETVUE_STALE_AFTER`) without a published frame, `reconnecting` during
attempts, `unavailable` after three consecutive failures or a fatal error, and
`recovered` for 35 s after recovery. Degradation does not close the session.
The HA **Camera diagnosis** sensor shows the reconnection. State machine:
[Camera states](./model/camera-states.md#main-stream-health-healthstate).

The last published frame is sampled at most once per second. The counter
counts failed recoverable sessions, not successful connections. The
unavailability duration is that of the current drop or of the last drop,
estimated from the last observed frame. The counters are reset on a manual
restart of the supervision, not by the automatic retry of a failed camera. The last error is a sanitized diagnostic.

## Audio

- Audio requested only if announced in discovery.
- AAC/ADTS: published as RTP; only format observed on a real camera: AAC-LC
  mono 8 kHz.
- PCM: published as 16-bit L16; the byte order is not established for all
  firmwares.
- Invalid or unsupported audio, in the LIVE parameters or in the frames,
  disables audio without closing the video.
- No separate watchdog monitors audio silence.

## Netvue talkback

The microphone arrives through the RTSP backchannel of the main stream (next
section). Go choice: the received Opus is decoded in Go, then encoded to
AAC-LC/ADTS by FFmpeg, in the format of the LIVE audio channel, and sent on
the running video session between `Q=5,P=[3]` (the only command attested by
the APK) and `Q=5,P=[1]`. Playback on the speaker confirmed on a real camera
(December 2026).

| Item | Value |
|---|---:|
| Opening (sending `Q=5,P=[3]`, no ACK expected) | 5 s |
| Writing a command or a frame | 2 s |
| Closing (`P=[1]`) | 4 s |
| Rate | 1024 samples per frame |

Frames are paced at the announced frequency, without catching up on slow
writes in bursts; a frame of a format other than the selected audio channel is
refused. Speech is tied to the active session; it does not survive a
reconnection.

## Live view and push-to-talk

Live video, sound and microphone go through a single WebRTC connection served
by the go2rtc built into Home Assistant; its timeouts are those of HA and
go2rtc. go2rtc relays the microphone to the bridge's RTSP backchannel.

| Item (bridge backchannel) | Value |
|---|---:|
| Speech opening | 200 ms of voice (10 distinct 20 ms frames) |
| Closing after silence | 1 s without a distinct voice frame |
| Maximum continuous speech | 60 s (`NETVUE_TALK_MAX_DURATION`) |
| Simultaneous speakers per camera | 1 |

A microphone muted in the browser repeats the same silence frame: it counts
as silence. After that limit or an error, the speaker stays muted until a
1 s pause. No speech error cuts the video.

The WebRTC retries of the in-house card disappeared with it in 0.5.0
([archive](https://github.com/mtx26/netvue-bridge/tree/v0.22.0/archive/ha-cards/README.md)): those of the native player
are those of Home Assistant.

## HTTP

The integration's HTTP timeouts (bridge API, discovery, RTSP probe, Frigate)
are in [Home Assistant](./home-assistant.md#integration-timeouts).

## Shutdown

Cancellation closes the Netvue sockets and the RTSP server, stops the speech
in progress, cancels the FFmpeg conversions and waits for the workers. The
global shutdown has a 20 s deadline.
