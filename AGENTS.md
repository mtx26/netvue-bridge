# Netvue Bridge — shared instructions for agents

Shared by Claude Code, GitHub Copilot and Codex; tool-specific files point
here.

## Project

Netvue cameras on the LAN → the bridge's RTSP server → any RTSP reader
(Home Assistant, Frigate, NVRs).

- Go bridge: `cmd/netvue-bridge/`, `internal/netvue/` (protocol, media,
  `netvuetest` simulator), `internal/manager/` (sessions, API, talkback).
- Home Assistant integration: `custom_components/netvue_bridge/`, a thin
  client of the bridge. Detection and recording are Frigate's.
- `deployment/` (Portainer, Docker Compose, Home Assistant OS app), `docs/`.
- Removed on purpose, not to be rebuilt (Git history; `archive/` in tag
  `v0.22.0`): the Python gateway, the bridge's WebRTC, home-made AI and
  recording, Cloudflare TURN, the bridge's own Frigate link.

**Goal: the simplest solution that correctly meets the need; quality and
reliability first.**

## Development

Decision order: **REUSE** what exists (repository, standard library,
dependencies, native capabilities of Go, Home Assistant, go2rtc, Frigate,
FFmpeg) **→ REPLACE** in-house logic with a reliable library or native
capability **→ SIMPLIFY** (remove, merge) **→ IMPLEMENT**, as simply as
possible.

- Fix the root cause: no workaround of a symptom, no hidden error.
- New complexity (abstraction, state, dependency, constant) needs a
  demonstrated need, and a change a concrete benefit.
- One implementation per responsibility: migrate the callers, then delete
  the old code. No internal compatibility layer.

## Tests

- A fix starts with a test that reproduces the defect (`netvuetest`
  simulator, `tests/ha/harness.py`, fuzzing); a failing fuzz input stays in
  `testdata/fuzz/`.
- Before concluding, run the CI checks of the modified areas
  ([docs/testing.md](docs/testing.md)).
- An intermittent failure is a failure. A synthetic test proves neither real
  compatibility nor long-term stability.

## Autonomy

Reading and changing the repository, installing development tools,
research, local and synthetic tests and subagents need no confirmation. An
implementation request authorizes the local changes it needs: do not stop at
a diagnosis, nor ask about ordinary technical choices. Preserve the user's
uncommitted changes.

## Security and real operations

An **explicit authorization**, naming the cameras, the operations and the
limits, is required to:

- contact a real camera or a Netvue cloud account or service;
- modify a camera's firmware or permanent settings;
- modify, restart or deploy a production service (Portainer stack, Docker,
  installed Home Assistant);
- delete or replace real data;
- publish code or images (a push to `main` publishes the `edge` images; a
  `vX.Y.Z` tag publishes `latest` and the release the Home Assistant
  Marketplace follows).

Real tests: bounded duration and attempts, one session at a time, clean
shutdown. Server diagnostics are read-only.

The test bench (`scripts/bench.sh`: fake cameras, a fake Netvue cloud and the
bridge image on an isolated Docker network, [docs/testing.md](docs/testing.md))
is not concerned: everything is allowed there without asking. A change to
sessions, the Netvue account, settings, commands, setup or an interface is
tried there, and a bug reproduced there, before any real-camera test is asked
for. It proves nothing about real cameras; what it lacks is added to it
(`tests/simulator/home`). Its scenario (`tests/bench/scenario.mjs`) is
updated with the interface or logic it plays, in the same pull request.
Before the merge, the zones the change touches are run locally, without
`QUICK` (`ONLY`, [docs/testing.md](docs/testing.md#scenario)); CI runs the
whole of it in its quick form.

Never bypass an access restriction, log or publish a secret, or expose a
stream on the Internet. Mask credentials, account identifiers, Device IDs,
MAC addresses and keys in reports. Keep experimental data until its
abandonment is authorized. Protections stay proportionate to the real risks,
without redundancy.

## Netvue protocol

Before changing discovery, authentication, connections, the protocol, media
reception, talkback, RTSP publishing, sessions or reconnections, read the
relevant sections of `docs/netvue-protocol.md`,
`docs/netvue-lan-client-spec.md` and
`docs/netvue-connections-and-reconnection.md`, and the tests.

A claim has its level: confirmed by the APK analysis, confirmed on a real
camera, a choice of the Go implementation, or an unverified hypothesis.
Preserve verified behaviors: never replace one with a guess, nor invent a
field, a constant or a structure (a string in a binary is a clue, not an
observed communication). A verified finding that contradicts the
documentation updates it.

## Home Assistant integration

`custom_components/netvue_bridge/` follows Home Assistant's own practices, in
its behavior and in the form and structure of its code: the
[Integration Quality Scale rules](https://developers.home-assistant.io/docs/core/integration-quality-scale/rules)
(every tier, as a checklist) and the
[integration file structure](https://developers.home-assistant.io/docs/creating_integration_file_structure).
They are the rule, not an option.

Before changing or reviewing it, read the rule of the area and how core does
it, in its source ([docs/testing.md](docs/testing.md)), not from memory. A
deviation needs a reason tied to this project, written in the pull request,
which names the rules it follows or leaves for later.

## Documentation

- The work to do is in the GitHub project and its issues, not in a file.
  `docs/roadmap.md` records the product's real state (implemented, tested
  offline, validated in real use; never finished without proof): update it
  when that state changes. A state, not a change log.
- Documentation changes with the code, without repetition between files. No
  phase reports: the details go to the issue or pull request.
- Documentation and issues are in English. The user interfaces
  (integration, web page, Home Assistant OS app) are bilingual: their French
  and English strings stay in sync.

## Commits and pull requests

Commit messages and pull request titles are English
[Conventional Commits](https://www.conventionalcommits.org/). Pull requests
are squash-merged.

## Communication

Separate verified facts from hypotheses; never present a test that was not
run as passed. Give a separate verdict for the offline code and for real
validation or deployment.

## graphify

When `graphify-out/graph.json` exists, run `graphify query "<question>"`
before the first grep or source read for a codebase question
(`graphify path "<A>" "<B>"` for relations, `graphify explain "<concept>"`,
`graphify section "<heading>"` for a Markdown section), and put this rule in
the prompt of every subagent that explores code. Dirty graph files are
expected. After modifying code, run `graphify update .`. On `/graphify`, use
the installed skill first.
