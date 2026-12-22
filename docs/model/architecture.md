# Architectural model

The bridge (`netvue-bridge serve`) runs in one container on the host
network. It holds the camera list and serves each camera like a standard
RTSP camera. It knows neither Home Assistant nor Frigate. Mermaid has no
component or deployment diagram type, so both diagrams are flowcharts: a
`subgraph` is a package or a deployment node, and a box is a component,
unless its stereotype says `«actor»`, `«device»` or `«artifact»` (a file).

## Components

This UML component diagram (development view) shows the components of each
package of the repository and how they call each other.

```mermaid
flowchart TB
    browser(["«actor»<br/>Browser"])
    readers(["RTSP readers:<br/>HA, Frigate, relays, players"])
    subgraph cmd["cmd/netvue-bridge"]
        main["Commands<br/>serve, run, test, healthcheck"]
    end
    subgraph mgr["internal/manager"]
        api["HTTP :8765<br/>web page and API<br/>bearer token if configured"]
        manager["Manager<br/>camera list, sessions, supervision"]
        talk["Microphone backchannel<br/>Opus to AAC-LC<br/>one speaker at a time"]
    end
    subgraph nv["internal/netvue"]
        client["Netvue client<br/>discovery, session, supervisor, media"]
        rtsp["RTSP server :8554<br/>TCP only, credentials off the loopback<br/>/‹name›: H.264, AAC or PCM, Opus backchannel<br/>/‹name›_sd: H.264 360p"]
    end
    subgraph py["custom_components/netvue_bridge"]
        integ["Home Assistant integration"]
    end
    files["«artifact»<br/>NETVUE_CAMERAS_FILE,<br/>bridge_id, admin.json"]
    camera["«device»<br/>Netvue camera"]

    main -- "serve" --> manager
    main -- "run, test" --> client
    main -- "healthcheck:<br/>GET /api/v1/status" --> api
    browser -- "web page" --> api
    integ -- "HTTP API" --> api
    integ -- "DESCRIBE probe" --> rtsp
    readers --> rtsp
    api --> manager
    api -- "web login admin.json,<br/>bridge_id read at start" --> files
    %% The web live view is FFmpeg copying the loopback RTSP stream to MP4.
    api -- "live MP4 by FFmpeg" --> rtsp
    manager -- "cameras, save, reload" --> files
    manager -- "sessions, LAN search" --> client
    client -- "H.264, audio" --> rtsp
    rtsp -- Opus --> talk
    %% Voice goes on the open session: a second one could hit the camera's session limit.
    talk -- AAC --> client
    %% Only the Go client speaks the Netvue protocol.
    client -- "UDP 36868 discovery,<br/>TCP login, LIVE, talk" --> camera
```

`run` and `test` serve one camera without the manager, for diagnosis
([commands](../bridge.md#commands)). The integration is a separate deliverable: it
reaches the bridge only through its HTTP API and its RTSP streams.

## Deployment

This UML deployment diagram (physical view) shows where each part runs and
everything that connects to the bridge: Home Assistant, Frigate, relays,
players, NVRs and ecosystems.

```mermaid
flowchart LR
    user(["«actor»<br/>User"])
    lan(["«actor»<br/>Browser on the LAN"])
    away(["«actor»<br/>Browser away from home"])
    subgraph ha["Home Assistant, optional"]
        integ["Netvue Bridge integration<br/>cameras, entities, Frigate link"]
        hago2rtc["HA's go2rtc<br/>WebRTC player, microphone<br/>reads /‹name›"]
        haeco["HomeKit Bridge, Google, Alexa<br/>documentation only"]
    end
    subgraph fr["Frigate, optional"]
        frigate["Frigate<br/>detects on /‹name›_sd<br/>records /‹name›"]
        fgo2rtc["Frigate's go2rtc<br/>WebRTC on 8555, stun:8555 for 4G<br/>microphone, reads /‹name›"]
    end
    mqtt["MQTT broker, optional"]
    subgraph host["Host, host network"]
        subgraph bridge["Container: netvue-bridge serve"]
            api["HTTP :8765"]
            rtsp["RTSP server :8554"]
        end
        subgraph volume["Data volume"]
            files["«artifact»<br/>NETVUE_CAMERAS_FILE,<br/>bridge_id, admin.json"]
        end
    end
    subgraph lannet["LAN"]
        camera["«device»<br/>Netvue cameras"]
    end
    relays["Relays<br/>go2rtc, MediaMTX<br/>HLS, MJPEG, WebRTC, ONVIF, RTSP over UDP"]
    readers["Players, NVRs, ecosystems<br/>FFmpeg, VLC, Agent DVR, ZoneMinder<br/>Shinobi, motionEye, Scrypted, Homebridge<br/>microphone: Agent DVR only"]
    doconly["Not tested, documentation only<br/>OBS, Synology, QNAP, Blue Iris<br/>Nx Witness, Jeedom, openHAB, Node-RED"]
    unifi["UniFi Protect<br/>ONVIF only"]

    bridge -- "Netvue UDP/TCP" --> camera
    bridge -- "read, write" --> files
    %% The bridge holds the camera list; HA follows it and edits it through the same API.
    user -- "web page" --> api
    user -- "HA UI" --> integ
    integ -- "status every 30 s,<br/>edits, LAN search" --> api
    integ -- "DESCRIBE probe,<br/>_sd thumbnails" --> rtsp
    hago2rtc -- "with backchannel" --> rtsp
    lan -- WebRTC --> hago2rtc
    away -. "HA's ICE servers" .-> hago2rtc
    haeco -. "camera entity" .-> integ
    integ -- "HTTP API at the URL of<br/>HA's Frigate integration" --> frigate
    frigate -- "#lt;prefix#gt;/available,<br/>if its MQTT is on" --> mqtt
    %% <prefix>/available: Frigate restarted, so names and RTSP passwords are checked again.
    integ -- "subscribes to #lt;prefix#gt;/available<br/>if HA has MQTT and a Frigate is chosen" --> mqtt
    frigate --> rtsp
    fgo2rtc -- "with backchannel" --> rtsp
    lan -- WebRTC --> fgo2rtc
    away -- WebRTC --> fgo2rtc
    relays --> rtsp
    readers --> rtsp
    readers -. "RTSP over UDP" .-> relays
    doconly -.-> rtsp
    %% UniFi Protect adopts third-party cameras through ONVIF only; the bridge has no ONVIF server.
    unifi -. ONVIF .-> relays
```

- Solid arrow (UML association): proven in real use or by a test (isolated
  or automated).
- Dashed arrow (UML dependency): documentation only, not tested, or a
  fallback.
- An arrow goes from the component that connects to the one it reaches.
  An unlabeled arrow into the RTSP server is RTSP over TCP.
- `‹name›` is the camera's stream name. `/‹name›_sd` is a second camera
  session, 360p and video only, unless `NETVUE_SUB_STREAM=0`. A camera set to
  `sd` quality has one 360p session, which serves both paths with sound and
  microphone.
- The host network lets the bridge find the cameras by LAN broadcast; the
  container options are in [Installation](../installation.md).
- Evidence for each connection: [Compatibility](../compatibility.md).
