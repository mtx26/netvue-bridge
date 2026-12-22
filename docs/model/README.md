# Software model

This model describes Netvue Bridge as the code is today: the Go bridge,
which serves each Netvue camera of the LAN like a standard RTSP camera, and
its Home Assistant integration. It is for contributors who need to
understand the design before changing it. It follows Philippe Kruchten's 4+1
views, drawn in UML with Mermaid, so GitHub draws them.

| Model | 4+1 view | Diagrams |
|---|---|---|
| Architectural | Development view, physical view | [Components, deployment](./architecture.md) |
| Structural | Logical view | [Cameras and sessions of the bridge](./structure.md) |
| Dynamic | Scenarios (+1), process view | [Use cases](./behaviour.md), [camera session](./camera-session.md), [Home Assistant integration life cycle](./home-assistant-cycle.md), [camera states](./camera-states.md) |
| Data | Persistent data | [Files of the bridge, Home Assistant entries](./data.md) |

The names in the diagrams are those of the code. Two tests keep them in sync:
a diagram marked `%% sync: …` must name the same states, types and stored
fields as the code (`internal/manager/model_sync_test.go`,
`tests/ha/test_model_sync.py`), and CI renders every diagram of `docs/`.
The evidence level of each connection is in
[Compatibility](../compatibility.md); what remains to be validated in real use,
in the [roadmap](../roadmap.md).

## Check a diagram

Render each `mermaid` block offline with
[mermaid-cli](https://github.com/mermaid-js/mermaid-cli). Save the block as
`diagram.mmd`, then:

```bash
docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/data" \
  minlag/mermaid-cli:11.4.2 -i /data/diagram.mmd -o /data/diagram.svg
```

## Code landmarks

- Commands: `cmd/netvue-bridge/main.go`
- HTTP API, web page, camera sessions, microphone backchannel: `internal/manager/`
- Discovery, protocol, session, video, audio, RTSP server: `internal/netvue/`
- Home Assistant integration: `custom_components/netvue_bridge/`
