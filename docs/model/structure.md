# Structural model

This UML class diagram (logical view) shows how the bridge keeps its cameras:
the types of `internal/manager`, with their names in the code. Locks, logs
and stored data ([data model](./data.md)) are left out. A Go `struct` is
drawn as a class; Go embedding as a composition.

## Cameras and sessions

The manager holds one `cameraSession` per camera. The `Camera` that the API
returns is built from it by `snapshot`, with its state and health worked out
at that moment ([camera states](./camera-states.md)).

```mermaid
classDiagram
    direction LR
    %% sync: go-classes
    class Manager {
        -camerasFile string
        -instanceID string
        +UpdateCamera(host, request) Camera
        +StartCamera(host) Camera
        +StopCamera(host) Camera
        +DeleteCamera(host) bool
        +Cameras() Camera[]
        +Close()
        -addCamera(request) Camera
        -run(session)
        -retryFailed(session)
    }
    class cameraSession {
        -lifecycle string
        -failure string
        -snapshot(now, staleAfter) Camera
    }
    class Camera {
        +Host string
        +StreamName string
        +Quality string
        +State string
        +Cause string
        +Error string
        +Name string
    }
    class cameraHealth {
        -state string
        -lastFrame Time
        -downSince Time
        -reconnections uint64
        -published bool
        -lastCause string
        -sleepCheck sleepCheck
    }
    class subStreamHealth {
        -lastFrame Time
        -lastError string
    }
    class CameraHealth {
        +ReconnectionCount uint64
        +DowntimeSeconds float64
    }
    class SubStreamStatus {
        +State string
    }
    class `netvue.DiscoveryMetadata` {
        +SerialNumber string
        +FirmwareVersion string
    }
    class `netvue.LiveTalkback` {
        +Open() TalkStream
    }

    Manager "1" *-- "0..*" cameraSession : cameras, by host
    cameraSession *-- "1" Camera : embeds
    cameraSession "1" *-- "1" cameraHealth : health
    cameraSession "1" *-- "0..1" subStreamHealth : subStream
    cameraSession "1" *-- "1" `netvue.LiveTalkback` : talkback
    Camera --> "0..1" `netvue.DiscoveryMetadata` : Metadata
    Camera --> "0..1" CameraHealth : Health
    Camera --> "0..1" SubStreamStatus : SubStream
    cameraHealth ..> CameraHealth : snapshot
    subStreamHealth ..> SubStreamStatus : snapshot
```

- `Camera.State`, `Cause`, `Error`, `Health` and `SubStream` are set only in
  the copy that `snapshot` returns: the session's own are empty. The session
  keeps its `lifecycle`, `cameraHealth` and `subStreamHealth`.
- The microphone (`backchannelTalk`) reaches the camera through the
  session's `talkback`, never through a second connection.

## Other types

- `internal/netvue`: the supervisor and the camera session are functions
  (`RunContinuousObserved`, `runSessionWithCachedCamera`). Each supervisor
  keeps one `videoPublisher`, which publishes on the `RTSPServer`; each
  session reads the camera through a `liveReceiver`. Their calls are in
  [Camera session](./camera-session.md).
- `custom_components/netvue_bridge`: `NetvueCoordinator` reads the bridge
  every 30 s through the `bridge_api` functions; every camera entity derives
  from `NetvueEntity` and reads the coordinator. Their calls are in
  [Home Assistant integration life cycle](./home-assistant-cycle.md).
