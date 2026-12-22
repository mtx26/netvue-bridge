# Structural model

These UML class diagrams (logical view) show the main types of the code,
with their names as written there. They leave out private helpers, log and
lock fields, the types of the Go and Home Assistant libraries, and the
stored data, drawn in the [data model](./data.md). Go has no classes: a
`struct` is drawn as a class, its methods as operations, and package
functions that play one role as a `«utility»` class. Go embedding is drawn
as a composition.

## Bridge: cameras and sessions (`internal/manager`)

The manager holds one `cameraSession` per camera. The `Camera` that the API
returns is built from it by `snapshot`, with the health worked out at that
moment ([camera states](./camera-states.md)).

```mermaid
classDiagram
    direction LR
    class Manager {
        -source string
        -camerasFile string
        -instanceID string
        -rtspPort int
        +UpdateCamera(host, request) Camera
        +StartCamera(host) Camera
        +StopCamera(host) Camera
        +DeleteCamera(host) bool
        +Cameras() Camera[]
        +Close()
        -addCamera(request) Camera
        -restoreCameras()
        -saveCameras()
        -run(session)
        -retryFailed(session)
    }
    class settings {
        -videoSilence Duration
        -retryMaxDelay Duration
        -failedRetry Duration
        -staleAfter Duration
        -talkMax Duration
        -webSession Duration
        -webViewers int
    }
    class cameraSession {
        -snapshot(now, staleAfter) Camera
    }
    class Camera {
        +Host string
        +StreamName string
        +RTSPURL string
        +Quality string
        +State string
        +Error string
        +ConnectionPort int
        +Name string
    }
    class cameraHealth {
        -state string
        -lastFrame Time
        -frameRate float64
        -bitrateKbps float64
        -downSince Time
        -recoveredUntil Time
        -reconnections uint64
        -failures int
        -lastError string
    }
    class subStreamHealth {
        -lastFrame Time
        -lastError string
    }
    class CameraHealth {
        +State string
        +FrameRate float64
        +ReconnectionCount uint64
        +DowntimeSeconds float64
        +LastError string
    }
    class SubStreamStatus {
        +State string
        +Error string
    }
    class backchannelTalk {
        -maxDuration Duration
        -deliver(session, packet)
        -close()
    }
    class webAuth {
        -apiToken string
        -sessionLifetime Duration
        +Handler(api) Handler
    }
    class `netvue.DiscoveryResult` {
        +Host string
        +ConnectionPort int
    }
    class `netvue.DiscoveryMetadata` {
        +SerialNumber string
        +FirmwareVersion string
        +WiFiSSID string
    }
    class `netvue.LiveTalkback` {
        +Open() TalkStream
    }

    Manager "1" *-- "1" settings
    Manager "1" *-- "0..*" cameraSession : cameras, by host
    Manager "1" o-- "0..*" `netvue.DiscoveryResult` : discovered, by host
    cameraSession *-- "1" Camera : embeds
    cameraSession "1" *-- "1" cameraHealth : health
    cameraSession "1" *-- "0..1" subStreamHealth : subStream
    cameraSession "1" *-- "1" `netvue.LiveTalkback` : talkback
    Camera --> "0..1" `netvue.DiscoveryMetadata` : Metadata
    Camera --> "0..1" CameraHealth : Health
    Camera --> "0..1" SubStreamStatus : SubStream
    `netvue.DiscoveryResult` --> "0..1" `netvue.DiscoveryMetadata` : Metadata
    cameraHealth ..> CameraHealth : snapshot
    subStreamHealth ..> SubStreamStatus : snapshot
    Manager ..> backchannelTalk : one per main supervisor
    backchannelTalk ..> `netvue.LiveTalkback` : Open
    webAuth ..> Manager : guards its Handler
```

- `Camera.Health` and `Camera.SubStream` are set only in the copy that
  `snapshot` returns; the session keeps `cameraHealth` and
  `subStreamHealth`.
- The metadata is shared and never modified once built
  (`mergeDiscoveryMetadata` makes a new one).
- `backchannelTalk` lives as long as one main supervisor run; it reaches the
  camera through the talkback of its `cameraSession`.

## Bridge: one camera session (`internal/netvue`)

What one supervisor builds to serve one stream: a `videoPublisher` that
outlives each camera session, and, for each session, a `liveReceiver` on its
TCP connection.

```mermaid
classDiagram
    direction LR
    class supervisor {
        <<utility>>
        +RunContinuousObserved(...)
        +RunSubStream(...)
        -superviseObserved(...)
    }
    class session {
        <<utility>>
        -runSessionWithCachedCamera(...)
        -discover(...) camera
        -authenticate(...)
        -receiveLiveObserved(...)
    }
    class retryPolicy {
        -initialDelay Duration
        -maxDelay Duration
        -stableAfter Duration
    }
    class camera {
        -host string
        -port int
        -key string
        -audio bool
    }
    class liveReceiver {
        -quality int
        -selectedAudio audioParameters
        -keyframesAlone int
        -reselections int
    }
    class SessionEvent {
        +FrameAt Time
        +FrameRate float64
        +BitrateKbps float64
        +Error string
    }
    class sessionWriter
    class livePublisher {
        <<interface>>
        +Push(accessUnit, timestamp)
        +Resolution() int, int
    }
    class videoPublisher {
        -sps bytes
        -pps bytes
        -audioExpected bool
        +Push(accessUnit, timestamp)
        +ExpectAudio()
        +PushAudio(frame, parameters)
        +Close()
    }
    class RTSPOutput {
        +Path string
        +Alias string
        +VideoSilence Duration
        +RetryMaxDelay Duration
    }
    class RTSPServer {
        -user string
        -password string
        +RequireCredentials(user, password)
        -publish(output, desc) ServerStream
        -unpublish(output, stream)
    }
    class rtspPath {
        -backchannel BackchannelFunc
    }
    class LiveTalkback {
        +Open() TalkStream
    }
    class liveTalkSession
    class TalkStream {
        +AudioFormat() int, int
        +WriteADTS(frame)
        +Close()
    }

    supervisor ..> retryPolicy
    supervisor ..> videoPublisher : one per supervisor
    supervisor ..> session : runs again after a recoverable error
    session ..> camera : cached between sessions
    session ..> liveReceiver : one per session
    liveReceiver --> "1" livePublisher : publisher
    liveReceiver --> "1" sessionWriter : writer
    liveReceiver --> "0..1" LiveTalkback : live
    liveReceiver ..> SessionEvent : observe
    videoPublisher ..|> livePublisher
    videoPublisher *-- "1" RTSPOutput : output
    RTSPOutput --> "1" RTSPServer : Server
    RTSPServer "1" *-- "0..*" rtspPath : paths
    LiveTalkback --> "0..1" liveTalkSession : session
    liveTalkSession --> "1" sessionWriter : writer
    liveTalkSession "1" -- "0..1" TalkStream : active
    TalkStream --> "1" LiveTalkback : owner
```

- `camera` holds the key the camera announces in discovery; it stays in
  memory, never in a file or the API.
- `sessionWriter` is the session's TCP connection with a lock: the LIVE
  requests and the microphone frames share it, never a second connection.
- A `TalkStream` belongs to one session: once that session ends, its writes
  fail.

## Home Assistant integration (`custom_components/netvue_bridge`)

The coordinator reads the bridge every 30 s and keeps what the entities
show. The flows and the coordinator reach the bridge through the
`bridge_api` module.

```mermaid
classDiagram
    direction LR
    class NetvueConfigFlow {
        +async_step_user(user_input)
        +async_step_migrate(user_input)
        +async_step_reconfigure(user_input)
        +async_step_reauth_confirm(user_input)
    }
    class CameraSubentryFlow {
        +async_step_user(user_input)
        +async_step_reconfigure(user_input)
    }
    class bridge_api {
        <<utility>>
        +async_get_status(hass, address) BridgeStatus
        +async_add_camera(...)
        +async_update_camera(...)
        +async_start_camera(hass, host, stream_name)
        +async_stop_camera(hass, host)
        +async_delete_camera(...)
        +async_discover_cameras(hass)
    }
    class BridgeAddress {
        +url str
        +token str
        +rtsp_port int
    }
    class BridgeStatus {
        +version str
        +revision int
        +instance_id str
        +rtsp_port int
    }
    class NetvueCoordinator {
        +bridge_version str
        +bridge_cameras dict
        +stream_url(name) str
        +async_send_name(subentry_id)
        -_async_update_data() dict
    }
    class CameraSettings {
        +title str
        +host str
        +quality str
        +stream_name str
        +frigate bool
    }
    class CameraData {
        +rtsp_available bool
        +manager_error str
    }
    class SessionStatus {
        +state str
        +error str
        +connection_port int
        +sub_stream str
        +quality str
    }
    class CameraHealth {
        +state str
        +last_frame_at str
        +reconnection_count int
        +downtime_seconds float
        +frame_rate float
    }
    class CameraMetadata {
        +serial_number str
        +firmware_version str
        +wifi_ssid str
    }

    NetvueConfigFlow ..> bridge_api
    CameraSubentryFlow ..> bridge_api
    NetvueCoordinator ..> bridge_api
    bridge_api ..> BridgeStatus : returns
    NetvueCoordinator *-- "1" BridgeAddress : address
    NetvueCoordinator "1" *-- "0..*" CameraSettings : cameras, by subentry
    NetvueCoordinator "1" *-- "0..*" CameraData : data, by subentry
    CameraData --> "0..1" SessionStatus : session
    SessionStatus --> "0..1" CameraHealth : health
    SessionStatus --> "0..1" CameraMetadata : metadata
```

The entities read the coordinator; each camera entity belongs to one camera
subentry.

```mermaid
classDiagram
    direction TB
    class NetvueCoordinator
    class NetvueEntity {
        +subentry_id str
        +device_info DeviceInfo
    }
    class NetvueCamera
    class NetvueSessionSensor
    class NetvueDiagnosticSensor
    class _VideoSensor
    class NetvueRestartButton
    class NetvueCameraUnavailableSensor
    class NetvueDetectionUnavailableSensor
    class NetvueBridgeConnectivitySensor {
        +is_on bool
    }
    class CameraSettings

    NetvueEntity "0..*" --> "1" NetvueCoordinator : coordinator
    NetvueEntity --> "1" CameraSettings : camera
    NetvueBridgeConnectivitySensor --> "1" NetvueCoordinator : coordinator
    NetvueCamera --|> NetvueEntity
    NetvueSessionSensor --|> NetvueEntity
    NetvueDiagnosticSensor --|> NetvueEntity
    _VideoSensor --|> NetvueEntity
    NetvueRestartButton --|> NetvueEntity
    NetvueCameraUnavailableSensor --|> NetvueEntity
    NetvueDetectionUnavailableSensor --|> NetvueEntity
```

- `_VideoSensor` is the base of the frame rate, bitrate and resolution
  sensors (`NetvueFrameRateSensor`, `NetvueBitrateSensor`,
  `NetvueResolutionSensor`).
- Each entity also inherits its Home Assistant platform class (`Camera`,
  `SensorEntity`, `BinarySensorEntity`, `ButtonEntity`) and
  `CoordinatorEntity`, left out.
- The Frigate link (`frigate.py`) and the migration from Netvue Local
  (`migration.py`) are modules of functions, with no class of their own.
