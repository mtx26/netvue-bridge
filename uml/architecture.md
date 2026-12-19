# Architecture and connections

Mermaid has no UML component diagram, so this flowchart stands in for one. It
shows the components of the Go bridge and everything that connects to them.
The bridge holds the camera list and serves each camera like a standard RTSP
camera. It knows neither Home Assistant nor Frigate.

```mermaid
---
config:
  # Mermaid 12's default look draws some dashed edges solid.
  look: classic
  flowchart:
    # Mermaid 12 wraps node text at 120 px by default, Mermaid 11 at 200 px.
    wrappingWidth: 200
    nodeSpacing: 30
    rankSpacing: 40
---
flowchart TB
    %% Declared first so that the layout puts the RTSP server above the session that publishes to it.
    rtsp["RTSP server :8554<br/>TCP only<br/>/#lt;name#gt;: H.264,<br/>AAC or PCM,<br/>Opus backchannel<br/>/#lt;name#gt;_sd: H.264 360p<br/>credentials off<br/>the loopback"]

    user(["User"])
    lan(["Browser on the LAN"])
    away(["Browser away<br/>from home"])
    health(["Docker healthcheck"])
    readers["Players, NVRs,<br/>ecosystems<br/>FFmpeg, VLC,<br/>Agent DVR, ZoneMinder,<br/>Shinobi, motionEye,<br/>Scrypted, Homebridge<br/>microphone:<br/>Agent DVR only"]
    doconly["Not tested,<br/>documentation only<br/>OBS, Synology, QNAP,<br/>Blue Iris, Nx Witness,<br/>Jeedom, openHAB,<br/>Node-RED"]
    unifi["UniFi Protect<br/>ONVIF only"]
    mqtt[("MQTT broker<br/>not in the stack")]

    subgraph ha ["Home Assistant (optional)"]
        integ["Netvue Bridge<br/>integration<br/>cameras, entities,<br/>Frigate link"]
        hago2rtc["HA's go2rtc<br/>WebRTC player,<br/>microphone,<br/>reads /#lt;name#gt;"]
        haeco["HomeKit Bridge,<br/>Google, Alexa<br/>documentation only"]
    end

    subgraph fr ["Frigate (optional)"]
        frigate["Frigate<br/>detects on /#lt;name#gt;_sd,<br/>records /#lt;name#gt;"]
        fgo2rtc["Frigate's go2rtc<br/>WebRTC on 8555,<br/>stun:8555 for 4G,<br/>microphone,<br/>reads /#lt;name#gt;"]
    end

    relays["Relays<br/>go2rtc, MediaMTX<br/>HLS, MJPEG, WebRTC,<br/>ONVIF, RTSP over UDP"]

    subgraph bridge ["netvue-bridge serve: Go, one container on the host network"]
        api["HTTP :8765<br/>web page and API<br/>bearer token<br/>if configured"]
        rtsp
        manager["Manager<br/>camera sessions,<br/>supervision"]
        files[("NETVUE_CAMERAS_FILE,<br/>bridge_id, admin.json")]
        talk["Microphone<br/>backchannel<br/>Opus to AAC-LC,<br/>one speaker at a time"]
        client["Netvue client<br/>discovery, session,<br/>media"]
    end

    camera["Netvue camera<br/>on the LAN"]

    %% The bridge holds the camera list; HA follows it and edits it through the same API.
    user -- "web page" --> api
    user -- "HA UI" --> integ
    integ -- "status every 30 s,<br/>edits, LAN search" --> api
    health -- "GET /api/v1/status<br/>every 30 s" --> api
    api --> manager
    api -- "web login: admin.json;<br/>bridge_id read at start" --> files
    %% The web live view is FFmpeg copying the loopback RTSP stream to MP4.
    api -- "live MP4<br/>by FFmpeg" --> rtsp
    manager -- "cameras:<br/>save, reload" --> files
    manager -- "sessions,<br/>LAN search" --> client
    client -- "H.264, audio" --> rtsp
    rtsp -- "Opus" --> talk
    %% Voice goes on the open session: a second one could hit the camera's session limit.
    talk -- "AAC" --> client
    %% Only the Go client speaks the Netvue protocol.
    client -- "UDP 36868 discovery;<br/>TCP login, LIVE, talk" --> camera

    integ -- "DESCRIBE probe,<br/>_sd thumbnails" --> rtsp
    hago2rtc -- "with backchannel" --> rtsp
    lan -- "WebRTC" --> hago2rtc
    away -. "HA's ICE<br/>servers" .-> hago2rtc
    haeco -. "camera entity" .-> integ
    integ -- "HTTP API at the URL of<br/>HA's Frigate integration" --> frigate
    frigate -- "frigate/available,<br/>if its MQTT is on" --> mqtt
    %% frigate/available: Frigate restarted, so names and RTSP passwords are checked again.
    integ -- "subscribes to frigate/available<br/>if HA has MQTT" --> mqtt

    frigate --> rtsp
    fgo2rtc -- "with backchannel" --> rtsp
    lan -- "WebRTC" --> fgo2rtc
    away -- "WebRTC" --> fgo2rtc

    relays --> rtsp
    readers --> rtsp
    readers -. "RTSP over UDP" .-> relays
    doconly -.-> rtsp
    %% UniFi Protect adopts third-party cameras through ONVIF only; the bridge has no ONVIF server.
    unifi -. "ONVIF" .-> relays
```

- Solid line: proven in real use or by a test (isolated or automated).
- Dashed line: documentation only, not tested, or a fallback.
- An arrow goes from the component that connects to the one it reaches.
  An unlabeled arrow into the RTSP server is RTSP over TCP.
- `<name>` is the camera's stream name. `/<name>_sd` is a second camera
  session, 360p and video only, unless `NETVUE_SUB_STREAM=0`. A camera set to
  `sd` quality has one 360p session, which serves both paths with sound and
  microphone.
- Evidence for each connection: [Compatibility](../docs/compatibility.md).
