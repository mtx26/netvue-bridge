# Camera states

These UML state diagrams show the three states the bridge reports for each
camera in its API (`GET /api/v1/status`, [fields](../bridge.md#http-api-serve)):
the supervision `state`, the main stream's `health.state`, and the `_sd`
substream's `sub_stream.state`. Home Assistant builds its **Camera
diagnosis** sensor from them
([states](../home-assistant.md#camera-diagnosis-states)). Durations are the
defaults; their variables are in
[Connections and reconnections](../netvue-connections-and-reconnection.md).

## Supervision: `state`

The manager's view of a camera: whether a supervisor runs its sessions.
Recoverable session errors stay inside `supervising`; the supervisor retries
them itself ([camera session](./camera-session.md#connection-and-supervision)).
The events are the API's camera operations: add (`POST /cameras`), `start`,
`stop`, delete (`DELETE`) and a change of address or quality (`PATCH`); a
name alone changes no state.

```mermaid
stateDiagram-v2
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
    stopped --> restart : address or quality change
    stopped --> [*] : delete
    restart --> supervising : [settings valid]
    restart --> failed : [else]
```

- Only one operation runs at a time per camera; `start` during `stopping` is
  refused (409), and `start` of a camera whose settings are still invalid
  leaves it as it is.
- A fatal error is a refused login, an invalid protocol or frame, or a fatal
  video error. The bridge retries it every minute without limit, because the
  cause may go away (session limit, Netvue app open). A camera refused at
  startup has no retry: a `PATCH` that corrects it restarts it.
- During an address or quality change, the API can read `stopped` for a
  moment before the restart.
- The **Restart bridge session** button of Home Assistant is `stop` (when
  `supervising`), then `start`.
- The `_sd` substream does not change this state: it retries alone every
  minute after a fatal error.

## Main stream health: `health.state`

Only while the camera is `supervising` do session events change its health:
a frame (sampled at most once a second) or the error of a session that the
supervisor will retry. `degraded` and the end of `recovered` are worked out
when the state is read.

```mermaid
stateDiagram-v2
    [*] --> supervised
    state "camera supervising" as supervised {
        state "unavailable" as retrying
        state failure <<choice>>
        [*] --> reconnecting
        reconnecting --> connected : frame [no error since the start]
        reconnecting --> recovered : frame [after an error]<br/>/ measure the downtime
        connected --> degraded : 10 s without a frame
        recovered --> degraded : 10 s without a frame
        degraded --> recovered : frame / measure the downtime
        recovered --> connected : 35 s after the recovery
        retrying --> recovered : frame / measure the downtime
        connected --> failure : session error
        recovered --> failure : session error
        degraded --> failure : session error
        reconnecting --> failure : session error
        retrying --> failure : session error
        failure --> reconnecting : [fewer than 3 in a row]
        failure --> retrying : [3 or more in a row]
    }
    state "unavailable" as off
    supervised --> off : state leaves supervising
    off --> supervised : state back to supervising<br/>/ reset the counters
```

- Each session error adds one to `reconnection_count`; a frame resets the
  run of errors.
- A camera `degraded` for 30 s more without video gets a session error: the
  supervisor ends the session and retries it.
- `downtime_seconds` runs from the last frame, or from the first error if
  there was no frame.

## Substream: `sub_stream.state`

The `_sd` session Frigate detects on. It is absent from the API when the
substream is off (`NETVUE_SUB_STREAM=0`) or the camera is in `sd` quality.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> connecting : camera supervising
    connecting --> connected : frame
    connecting --> unavailable : session error, or the<br/>camera leaves supervising
    connected --> unavailable : 10 s without a frame, or the<br/>camera leaves supervising
    unavailable --> connected : frame [camera supervising]<br/>/ clear the error
    unavailable --> connecting : camera back to supervising
```

## Where in the code

All in `internal/manager/manager.go`.

| Diagram | Code |
|---|---|
| Supervision | `addCamera`, `keepUnrestored`, `StartCamera`, `stopSession` (stop, delete), `UpdateCamera`, `Close`, `startable`, `startLocked`, `run`, `retryFailed` |
| Main stream health | `observeSession` (events), `snapshot` (states worked out when read), `run` (fatal error) |
| Substream | `observeSubStream` (events), `snapshot` (states) |
