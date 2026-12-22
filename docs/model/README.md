# Software model

This model describes Netvue Bridge as the code is today: the Go bridge,
which serves each Netvue camera of the LAN like a standard RTSP camera, and
its Home Assistant integration. It is for contributors who need to
understand the design before changing it. It follows Philippe Kruchten's 4+1
views, drawn in UML with Mermaid, so GitHub draws them.

| Model | 4+1 view | Diagrams |
|---|---|---|
| Architectural | Development view, physical view | [Components, deployment](./architecture.md) |
| Structural | Logical view | [Classes of the bridge and the integration](./structure.md) |
| Dynamic | Scenarios (+1), process view | [Use cases](./behaviour.md), [camera session](./camera-session.md), [Home Assistant integration life cycle](./home-assistant-cycle.md), [camera states](./camera-states.md) |
| Data | Persistent data | [Files of the bridge, Home Assistant entries](./data.md) |

- Architectural model: the development view shows the components of each
  package and their dependencies; the physical view, where they run (host,
  container, Home Assistant, Frigate, cameras).
- Structural model: the logical view shows the main types of the code.
- Dynamic model: the scenarios are the use cases, two of them written out;
  the process view, the sequences and the state machines.
- Data model: what outlives a restart, where it is stored, who writes it.

The names in the diagrams are those of the code, so that a name in the model
can be searched in the code. The evidence level of each connection is in
[Compatibility](../compatibility.md). A diagram is not a test: what remains
to be validated is in the [roadmap](../roadmap.md).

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
