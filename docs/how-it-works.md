# How it works

This page explains how the chain works, from the camera to the browser, to
understand a behavior or to contribute. Protocol details are in the
[protocol references](./README.md#protocol-reference).

## Overview

UML component diagram (a class diagram with UML stereotypes, since Mermaid
has no component diagram type). An arrow goes from the component that
connects to the one it reaches. Every connection is in
[Architecture and connections](./uml/architecture.md).

```mermaid
---
config:
  class:
    hideEmptyMembersBox: true
---
classDiagram
    direction LR
    class camera["Netvue cameras on the LAN"] {
        <<device>>
    }
    class bridge["Go bridge: netvue-bridge serve"] {
        <<component>>
        one session and one supervisor per stream
        camera list, the reference: NETVUE_CAMERAS_FILE
        web page and API on 127.0.0.1:8765
        RTSP on 127.0.0.1:8554
        /‹stream›: 1080p, sound, microphone backchannel
        /‹stream›_sd: 360p, video only
    }
    class integ["HA integration, optional"] {
        <<component>>
        follows the camera list, edits it
    }
    class frigate["Frigate"] {
        <<component>>
        detection, recording, playback
    }
    class hago2rtc["go2rtc built into Home Assistant"] {
        <<component>>
        WebRTC to the browser
    }
    class players["Other RTSP players"] {
        <<component>>
        VLC, NVR, go2rtc
    }
    bridge --> camera : Netvue UDP/TCP, discovery, login, LIVE, microphone in AAC
    integ --> bridge : HTTP API
    frigate --> bridge : RTSP
    hago2rtc --> bridge : RTSP
    players --> bridge : RTSP
```

| Component | Folder | Role |
|---|---|---|
| Go bridge | `cmd/netvue-bridge/`, `internal/` | The only one speaking the Netvue protocol; serves each camera as an RTSP IP camera |
| HA integration | `custom_components/netvue_bridge/` | Optional: follows the bridge's list in both directions, entities, live view and microphone |
| Deployment | `deployment/` | Runs the bridge on the host network: Portainer stack, Docker Compose, Home Assistant OS app |
| Frigate | installed separately | Optional: detection, recording, playback ([Frigate](./frigate.md)) |

`internal/netvue/` holds the protocol, video, audio and supervision (with no
dependency on HA); `internal/manager/` handles multi-camera sessions, the
HTTP API, the RTSP server and the microphone.

## Camera lifecycle

1. The user adds the camera in the bridge's web interface, or in HA (subentry
   of **Netvue Bridge**), which sends it to the bridge
   (`POST /api/v1/cameras`).
2. The bridge saves it in `NETVUE_CAMERAS_FILE`. The HA coordinator, which
   polls the bridge every 30 s (`GET /api/v1/status`), creates the subentry
   of a camera added in the bridge.
3. In `hd` quality, the bridge opens two sessions per camera: the main stream
   (1080p, sound, microphone) and the 360p `_sd` substream (video only, for
   Frigate detection), except with `NETVUE_SUB_STREAM=0`. Their encoders are
   independent; stopping the substream does not affect the main stream, and
   the bridge retries it every minute after a permanent error. In `sd`
   quality, a single 360p session serves both names.
4. Each session goes through UDP discovery, TCP connection, login with the
   key announced by the camera, then the LIVE request.
5. The bridge publishes the video once it has the SPS/PPS parameters and an
   IDR frame, then serves the stream over RTSP. Nobody can publish on this
   server.
6. HA probes the RTSP stream (`DESCRIBE`, H.264 expected) for its sensors.

**The bridge is the reference for the cameras.** It keeps their list
(address, quality, name, stream name, no secret) in `NETVUE_CAMERAS_FILE`,
with its identity: after a restart, it restarts them by itself, and Frigate
finds its streams again even without HA. They are added, edited or deleted in
its web interface, through its API, or from HA, which calls the same API. The
HA integration, optional, follows the list at each update: a camera added,
edited or removed in the bridge is likewise in HA
([details](./home-assistant.md#organization)). HA sends its cameras back to a
bridge with another identity (lost volume, other bridge), without deleting
anything. HA never restarts a stopped session by itself: that is the job of
the **Restart bridge session** button.

## Supervision and reconnections

- Recoverable errors (network, discovery, end of stream, timeout…): new
  attempt, spaced further and further apart, with no limit on the number of
  attempts. The session stays `supervising`.
- Fatal errors (login refused, invalid protocol or frame, fatal video error):
  the session goes to `failed`, then the bridge restarts it every minute,
  because the cause may go away (session limit, Netvue app open). **Restart
  bridge session** restarts without waiting.
- The `_sd` substream follows the same rule, independently of the main
  stream; its state is in `sub_stream` and in the **Frigate detection
  unavailable** sensor.
- A video watchdog reconnects a session with no first frame, or that stayed
  too long without frames. If the camera sends only keyframes after
  congestion, the bridge renews the LIVE request to get the normal frame rate
  back.

Exact values: [Connections and reconnections](./netvue-connections-and-reconnection.md).

## Video, sound and microphone

- **Video**: H.264 as received, with no transcoding. **Sound**: AAC (mostly
  8 kHz mono on the cameras tested) or PCM, published in the main stream.
- **Live view**: HA's go2rtc reads the bridge's RTSP and serves the browser
  over WebRTC; it converts the sound to Opus. Away from home, the relay is
  HA's ([Remote access](./remote-access.md)).
- **Microphone**: the browser sends Opus to go2rtc, which relays it to the
  main stream's **ONVIF RTSP backchannel**. The bridge decodes the Opus,
  encodes it to AAC-LC/ADTS with FFmpeg and sends it on the camera session
  that is already open (never a second session). It opens talk when voice
  arrives and closes it after a silence or an overlong utterance; one speaker
  per camera
  ([thresholds](./netvue-connections-and-reconnection.md#live-view-and-push-to-talk)).
  The camera is half-duplex.
- **Frigate** reads `_sd` for detection and the main stream for recording.

The bridge writes neither video nor key to disk.

## Security

By default, the API (`8765`) and RTSP (`8554`) listen only on `127.0.0.1`,
with no authentication: any process on the machine's host network can call
them. Listening off the loopback requires a token. Once a token is set,
every API request needs it or a web session, from the loopback too. The
observed Netvue protocol is not encrypted. The bridge container runs
unprivileged, read-only, with a non-root user. Details and settings: [Network and security](./network-and-security.md).

## What is validated

The evidence level of each function (real, isolated, automated test…) is kept
in [Compatibility](./compatibility.md); what remains to be validated, in the
[roadmap](./roadmap.md). Report on the redesign toward the RTSP bridge:
[phase 73](https://github.com/mtx26/netvue-bridge/blob/ba769abef7b27f3dddec4d6e3425d5553215b41e/findings/phase73-nouvelle-architecture.md). Diagrams:
[uml/](./uml/README.md).

## See also

- [Go bridge: commands and API](./bridge.md)
- [Network and security](./network-and-security.md)
- [Netvue LAN protocol](./netvue-protocol.md)
- [LAN client specification](./netvue-lan-client-spec.md)
- [Connections and reconnections](./netvue-connections-and-reconnection.md)
