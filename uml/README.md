# UML diagrams

These diagrams describe the current code: the Go bridge, which serves each
Netvue camera like a standard RTSP camera, and everything that connects to it.
They are written in Mermaid, so GitHub draws them.

| File | What it shows |
|---|---|
| [Architecture and connections](./architecture.md) | The bridge's components and every client: Home Assistant, Frigate, relays, players, NVRs and ecosystems. |
| [Camera session](./camera-session.md) | Discovery, login, LIVE request, video and audio reception, RTSP serving, microphone backchannel, supervision and reconnection. |
| [Home Assistant integration life cycle](./home-assistant-cycle.md) | Bridge entry, camera list in both directions, moved cameras, optional Frigate link. |

The evidence level of each connection is in
[Compatibility](../docs/compatibility.md). A diagram is not a test: what
remains to be validated is in the [roadmap](../docs/roadmap.md).

## Check a diagram

Render each `mermaid` block offline with
[mermaid-cli](https://github.com/mermaid-js/mermaid-cli). Save the block as
`diagram.mmd`, then:

```bash
docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/data" \
  minlag/mermaid-cli -i /data/diagram.mmd -o /data/diagram.svg
```

## Code landmarks

- Commands: `cmd/netvue-bridge/main.go`
- HTTP API, web page, camera sessions, microphone backchannel: `internal/manager/`
- Discovery, protocol, session, video, audio, RTSP server: `internal/netvue/`
- Home Assistant integration: `custom_components/netvue_bridge/`
