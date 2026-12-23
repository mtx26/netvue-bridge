# Camera states

These UML state diagrams show two of the states the bridge reports for each
camera ([API](../bridge.md#http-api-serve)), from which Home Assistant builds
its **Camera diagnosis** sensor
([states](../home-assistant.md#camera-diagnosis-states)). Durations are the
defaults ([variables](../netvue-connections-and-reconnection.md)). All the
code is in `internal/manager/manager.go`.

## Supervision: `state`

Whether a supervisor runs the camera's sessions. Recoverable session errors
stay inside `supervising`: the supervisor retries them itself
([camera session](./camera-session.md#connection-and-supervision)). The
events are the API's camera operations and the Netvue cloud's reads
(`internal/manager/cloud.go`); a new name alone changes no state.

```mermaid
stateDiagram-v2
    %% sync: states Camera.State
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

- A fatal error is a refused login, an invalid protocol or frame, or a fatal
  video error; it is retried every minute without limit, as its cause may go
  away (session limit, Netvue app open).
- A change of address or quality restarts the camera, except a stopped or
  asleep one: it stays so, and its next start uses the new settings. An
  asleep camera moved to an address whose serial the bridge does not know
  yet wakes at the next cloud read, as it may be another camera.
- `asleep`: the last read of the Netvue account it goes through shows the
  camera asleep (its sleep setting, from the bridge, the app or a sleep schedule;
  the bridge sees a schedule or the app only at its next read,
  [#169](https://github.com/mtx26/netvue-bridge/issues/169)). A
  sleeping camera neither streams nor answers, so no supervisor runs. It
  wakes when a read shows it awake, when the cloud cannot tell (read failed,
  login refused, account removed) and when it answers a search. A stopped
  camera stays stopped, and one the bridge could not restore keeps its
  failure.
- The `_sd` substream does not change this state: it retries alone every
  minute. Its own `sub_stream.state` is `connecting` until its first frame,
  `connected` while frames arrive, `unavailable` otherwise.

## Main stream health: `health.state`

Only while the camera is `supervising` do its session events change its
health: a frame (sampled at most once a second) or the error of a session
that the supervisor retries. `degraded` and the end of `recovered` are
worked out when the state is read (`snapshot`).

```mermaid
stateDiagram-v2
    %% sync: states CameraHealth.State cameraHealth.state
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
    supervised --> asleep : state becomes asleep
    asleep --> supervised : woken / new health
    off --> supervised : start, address or quality change<br/>/ new health, counters at zero
    off --> supervised : retry timer / counters kept
```

Each session error adds one to `reconnection_count`; a frame ends the run of
errors. Coming back to `supervising` through an operation starts a new
health: the first frame then reads `connected`, with no downtime. The
automatic retry of a `failed` camera keeps its counters and its outage: the
first frame then reads `recovered`.
