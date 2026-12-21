# Architecture and connections

This UML component diagram shows the components of the Go bridge and
everything that connects to them. Mermaid has no component diagram type, so
it is drawn as a class diagram with UML stereotypes: `«component»`,
`«actor»`, `«artifact»` (a file) and `«device»`. The bridge
(`netvue-bridge serve`) runs in one Go container on the host network. It
holds the camera list and serves each camera like a standard RTSP camera. It
knows neither Home Assistant nor Frigate.

```mermaid
---
config:
  class:
    hideEmptyMembersBox: true
---
classDiagram
    direction TB

    class user["User"] {
        <<actor>>
    }
    class lan["Browser on the LAN"] {
        <<actor>>
    }
    class away["Browser away from home"] {
        <<actor>>
    }
    class health["Docker healthcheck"] {
        <<component>>
    }
    class readers["Players, NVRs, ecosystems"] {
        <<component>>
        FFmpeg, VLC, Agent DVR, ZoneMinder
        Shinobi, motionEye, Scrypted, Homebridge
        microphone: Agent DVR only
    }
    class doconly["Not tested, documentation only"] {
        <<component>>
        OBS, Synology, QNAP, Blue Iris
        Nx Witness, Jeedom, openHAB, Node-RED
    }
    class unifi["UniFi Protect"] {
        <<component>>
        ONVIF only
    }
    class mqtt["MQTT broker, optional"] {
        <<component>>
    }
    class relays["Relays"] {
        <<component>>
        go2rtc, MediaMTX
        HLS, MJPEG, WebRTC, ONVIF, RTSP over UDP
    }

    namespace Home_Assistant_optional {
        class integ["Netvue Bridge integration"] {
            <<component>>
            cameras, entities, Frigate link
        }
        class hago2rtc["HA's go2rtc"] {
            <<component>>
            WebRTC player, microphone
            reads /‹name›
        }
        class haeco["HomeKit Bridge, Google, Alexa"] {
            <<component>>
            documentation only
        }
    }

    namespace Frigate_optional {
        class frigate["Frigate"] {
            <<component>>
            detects on /‹name›_sd
            records /‹name›
        }
        class fgo2rtc["Frigate's go2rtc"] {
            <<component>>
            WebRTC on 8555, stun:8555 for 4G
            microphone, reads /‹name›
        }
    }

    namespace netvue_bridge_serve {
        class api["HTTP :8765"] {
            <<component>>
            web page and API
            bearer token if configured
        }
        class rtsp["RTSP server :8554"] {
            <<component>>
            TCP only, credentials off the loopback
            /‹name›: H.264, AAC or PCM, Opus backchannel
            /‹name›_sd: H.264 360p
        }
        class manager["Manager"] {
            <<component>>
            camera sessions, supervision
        }
        class files["NETVUE_CAMERAS_FILE, bridge_id, admin.json"] {
            <<artifact>>
        }
        class talk["Microphone backchannel"] {
            <<component>>
            Opus to AAC-LC
            one speaker at a time
        }
        class client["Netvue client"] {
            <<component>>
            discovery, session, media
        }
    }

    class camera["Netvue camera on the LAN"] {
        <<device>>
    }

    %% The bridge holds the camera list; HA follows it and edits it through the same API.
    user --> api : web page
    user --> integ : HA UI
    integ --> api : status every 30 s, edits, LAN search
    health --> api : GET /api/v1/status every 30 s
    api --> manager
    api --> files : web login admin.json, bridge_id read at start
    %% The web live view is FFmpeg copying the loopback RTSP stream to MP4.
    api --> rtsp : live MP4 by FFmpeg
    manager --> files : cameras, save, reload
    manager --> client : sessions, LAN search
    client --> rtsp : H.264, audio
    rtsp --> talk : Opus
    %% Voice goes on the open session: a second one could hit the camera's session limit.
    talk --> client : AAC
    %% Only the Go client speaks the Netvue protocol.
    client --> camera : UDP 36868 discovery, TCP login, LIVE, talk

    integ --> rtsp : DESCRIBE probe, _sd thumbnails
    hago2rtc --> rtsp : with backchannel
    lan --> hago2rtc : WebRTC
    away ..> hago2rtc : HA's ICE servers
    haeco ..> integ : camera entity
    integ --> frigate : HTTP API at the URL of HA's Frigate integration
    frigate --> mqtt : <prefix>/available, if its MQTT is on
    %% <prefix>/available: Frigate restarted, so names and RTSP passwords are checked again.
    integ --> mqtt : subscribes to <prefix>/available if HA has MQTT and a Frigate is chosen

    frigate --> rtsp
    fgo2rtc --> rtsp : with backchannel
    lan --> fgo2rtc : WebRTC
    away --> fgo2rtc : WebRTC

    relays --> rtsp
    readers --> rtsp
    readers ..> relays : RTSP over UDP
    doconly ..> rtsp
    %% UniFi Protect adopts third-party cameras through ONVIF only; the bridge has no ONVIF server.
    unifi ..> relays : ONVIF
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
- Evidence for each connection: [Compatibility](../compatibility.md).
