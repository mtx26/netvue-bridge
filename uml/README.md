# UML diagrams of the Netvue bridge

These diagrams describe the active architecture: the Go bridge, the cameras'
reference, which serves their streams like a standard RTSP camera, and
everything that connects to it: Home Assistant (optional, built-in go2rtc,
Frigate link), Frigate, the relays (go2rtc, MediaMTX), players, NVRs and
ecosystems.
The old WebRTC diagram of the bridge is in
[`archive/webrtc-talk/uml/`](https://github.com/mtx26/netvue-bridge/tree/v0.22.0/archive/webrtc-talk/uml/) (tag `v0.22.0`). The versions and libraries shown are those
of the repository. The diagrams describe the present code; the level of
evidence of each connection is in [docs/compatibility.md](../docs/compatibility.md).

## Diagrams

| File | What it shows |
|---|---|
| [01-architecture.puml](./01-architecture.puml) | Go bridge (camera list, web page, RTSP server, microphone backchannel) and all its connections: HA (go2rtc, Cloudflare TURN, Frigate link), Frigate and its go2rtc, go2rtc and MediaMTX relays, players, NVRs, Scrypted and home automation systems; solid line = proven, dashed = documentation or fallback. |
| [02-session-camera.puml](./02-session-camera.puml) | Netvue session, protocol controls, RTSP service by the bridge and supervision. |
| [03-cycle-home-assistant.puml](./03-cycle-home-assistant.puml) | Configuration, tracking of the bridge's list in both directions, address tracking, optional Frigate link, removal. |

The `.puml` files can be opened with a PlantUML viewer or a PlantUML
extension for VS Code. Rendering checked offline:

```bash
docker run --rm --network none -v "$PWD/uml:/data" -w /data plantuml/plantuml -tsvg -failfast2 -o /tmp *.puml
```

The tests that cover these components and the validation commands are listed
in [docs/testing.md](../docs/testing.md).
In particular, unit and synthetic tests are not a validation in real
conditions; the known state is tracked in
[docs/roadmap.md](../docs/roadmap.md).

## Code landmarks

- Startup and command validation: `cmd/netvue-bridge/main.go`
- HTTP API, lifecycle and multi-camera supervisor: `internal/manager/`
- Discovery, protocol, session, video, audio and supervision: `internal/netvue/`
- Configuration, HTTP client and Home Assistant coordinator: `custom_components/netvue_bridge/`
- Go tests: `internal/`, `cmd/` and `tests/e2e/`
- Home Assistant tests: `tests/ha/` and `tests/test_home_assistant_*.py`
