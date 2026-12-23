# Camera states

The bridge gives each camera one `state` in its
[API](../bridge.md#http-api-serve), which Home Assistant shows as its
**Camera state** sensor ([states](../home-assistant.md#camera-states)). It is
worked out when the camera is read (`snapshot`), from the two internal states
drawn below: the supervision's life cycle and the main stream's health.
Durations are the defaults
([variables](../netvue-connections-and-reconnection.md)). The code is in
`internal/manager/manager.go` and `internal/manager/cloud.go`.

## Public state: `state`

| `state` | Life cycle and main stream health |
|---|---|
| `live` | `supervising`, health `live`, a frame within 10 s (`NETVUE_STALE_AFTER`) |
| `degraded` | `supervising`, health `live`, no frame for 10 s: the session is still open |
| `reconnecting` | `supervising` with health `reconnecting`, or `stopping` |
| `unavailable` | `supervising` with health `unavailable`, or `failed` |
| `asleep` | `asleep` |
| `stopped` | `stopped` |

`cause` and `error`, with `unavailable` only, say why: `error` is the
diagnostic text, `cause` its code.

| `cause` | Errors |
|---|---|
| `authentication_failed` | Camera password refused |
| `camera_refused` | The camera answers with an error (`A=11`), most often its session limit |
| `connection_failed` | No answer: discovery, TCP connection, connection closed, Netvue relay unreachable |
| `relay_unavailable` | The Netvue relay refuses the camera |
| `invalid_data` | Invalid protocol, media frame, H.264 or audio |
| `video_interrupted` | Video not ready, interrupted, or its publication did not start |
| `publication_failed` | The RTSP publication failed |
| `invalid_settings` | A saved camera the bridge could not restore |
| `other` | Any other error |

Frame rate, bitrate and resolution are given in `live` only. The `_sd`
substream has its own `sub_stream.state`: `live` while frames arrive,
`reconnecting` before its first frame, `unavailable` otherwise (it retries
alone every minute), `asleep` or `stopped` with the camera.

## Supervision: life cycle

Whether a supervisor runs the camera's sessions. Recoverable session errors
stay inside `supervising`: the supervisor retries them itself
([camera session](./camera-session.md#connection-and-supervision)). The
events are the API's camera operations and the Netvue cloud's reads; a new
name alone changes no state.

```mermaid
stateDiagram-v2
    %% sync: states cameraSession.lifecycle
    state ended <<choice>>
    state restart <<choice>>
    [*] --> supervising : add
    [*] --> failed : saved camera refused<br/>at startup / error "not restored"
    note right of supervising
        entry / start the supervisor of the main
        stream and of the _sd substream, new health
    end note
    supervising --> failed : supervisor ends with a fatal error<br/>/ error, retry in 1 min
    failed --> supervising : retry timer [same failure,<br/>bridge not shutting down]
    failed --> supervising : start [settings valid]
    stopped --> supervising : start [settings valid]
    supervising --> stopping : stop, delete, address<br/>or quality change, shutdown<br/>/ cancel the supervisor
    failed --> stopping : stop, delete, address<br/>or quality change
    stopping --> ended : supervisor ended
    ended --> stopped : [stop or shutdown]
    ended --> [*] : [delete]
    ended --> restart : [address or quality change]
    stopped --> stopped : address or quality change<br/>/ saved for the next start
    stopped --> [*] : delete
    restart --> supervising : [settings valid]
    restart --> failed : [else]
    supervising --> asleep : cloud shows it asleep<br/>/ cancel the supervisor
    failed --> asleep : cloud shows it asleep,<br/>unless it was not restored
    asleep --> supervising : cloud shows it awake or cannot tell<br/>(serial unknown after a move), search answer
    asleep --> asleep : start, address or quality change
    asleep --> stopping : stop, delete
```

- A fatal error is a refused login, the Netvue relay's refusal, an invalid
  protocol or frame, or a fatal video error; it is retried every minute without limit, as its cause may go
  away (session limit, Netvue app open).
- A change of address or quality restarts the camera, except a stopped or
  asleep one: it stays so, and its next start uses the new settings. An
  asleep camera moved to an address whose serial the bridge does not know
  yet wakes at the next cloud read, as it may be another camera.
- `asleep`: the last read of the Netvue account it goes through shows the
  camera asleep: its sleep setting, from the bridge, the app or a sleep
  schedule. A sleeping camera neither streams nor answers, so no supervisor
  runs. A stopped camera stays stopped, and one the bridge could not restore
  keeps its failure.
- A sleep the bridge did not set (schedule, app) is looked for when a camera
  that streamed loses its video: the bridge reads the cloud at once, 5 s and
  10 s later while the video stays lost, if a connected account reads the
  camera, at most once every `NETVUE_CHECK_INTERVAL`
  per camera, so that a camera that drops often does not read the cloud at
  each loss. Otherwise it shows at the next read (5 min). Real, 2026-12-23
  ([#141](https://github.com/mtx26/netvue-bridge/issues/141), one two-minute
  schedule): the cloud showed the sleep within 2 s of the video loss, the
  read at the loss found it, and the camera was `asleep` 4 s after the loss;
  the search woke it 1 s after the end of the schedule, `live` 4 s after it.
- An asleep camera wakes when a read shows it awake, when the cloud cannot
  tell (read failed, login refused, account removed) and when it answers a
  search: on the LAN, the bridge asks it alone every 10 s
  (`searchWhileAsleep`), so the end of a schedule shows within seconds; a
  relay camera wakes at the next read.

## Main stream health: `cameraHealth.state`

Only while the camera is `supervising` do its session events change its
health: a frame (sampled at most once a second) or the error of a session
that the supervisor retries. `degraded` is worked out when the state is read.

```mermaid
stateDiagram-v2
    %% sync: states cameraHealth.state
    [*] --> reconnecting : start / new health
    reconnecting --> live : frame / measure the downtime, after a loss
    unavailable --> live : frame / measure the downtime
    live --> reconnecting : session error<br/>/ path kept, look for a sleep
    reconnecting --> reconnecting : session error [sleep looked for]
    reconnecting --> unavailable : session error [no sleep looked for]
    reconnecting --> unavailable : sleep not found<br/>[a session error came meanwhile]
    unavailable --> unavailable : session error
    live --> unavailable : fatal error (life cycle failed)
    reconnecting --> unavailable : fatal error (life cycle failed)
```

- A camera that streamed keeps its RTSP path while it reconnects (#96); one
  whose session ends without a frame loses it (404), and is `unavailable`.
- While the bridge looks for a sleep (up to 10 s), a failed retry stays
  `reconnecting`, so that a sleep schedule raises no problem. A camera that
  no connected account reads is `unavailable` at its first failed retry.
- A fatal error makes the camera `unavailable` at once (life cycle `failed`).

Each session error adds one to `reconnection_count`. Coming back to
`supervising` through an operation starts a new health, with no downtime.
The automatic retry of a `failed` camera keeps its counters and its outage.
