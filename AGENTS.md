# Netvue Bridge — shared instructions for agents

Single source of the instructions shared by Claude Code, GitHub Copilot and
Codex. Tool-specific files point here instead of repeating them.

## Project

Local Netvue Vigil LAN gateway → the bridge's RTSP server → any RTSP reader:
Home Assistant (go2rtc), Frigate, NVRs.

- Go: `cmd/netvue-bridge/` (commands), `internal/netvue/` (protocol and
  media, `netvuetest` simulator), `internal/manager/` (multi-camera
  sessions, API, talkback through the RTSP backchannel).
- Python: HA integration `custom_components/netvue_bridge/` (HA's native
  player and microphone). Detection, recording and playback: Frigate,
  installed separately; the integration offers it the cameras.
- Deployment: `deployment/` (Portainer stack, Docker Compose, Home Assistant
  OS app), `Dockerfile`.
- `docs/`: documentation.
- Removed code: Git history; `archive/` in tag `v0.22.0`. Removed on
  purpose, so do not rebuild it: the old Python gateway, the bridge's
  WebRTC, the home-made AI and recording (replaced by Frigate), Cloudflare
  TURN in the bridge and the integration (before 0.24.0; Home Assistant
  provides the relay) and the bridge's own Frigate link (before 0.25.0).

The software must stay simple and readable, reliable and fast, frugal, easy
to configure and to install (Portainer, Docker Compose, Home Assistant OS),
multi-camera, and easy to maintain and extend.
**Goal: the simplest solution that correctly meets the need; quality and
reliability first.**

## Development principles

Decision order: **REUSE → REPLACE → SIMPLIFY → IMPLEMENT**.

1. **Reuse**: reuse what exists (repository code, standard library, existing
   dependencies, native capabilities of Go, HA, go2rtc, Frigate, FFmpeg).
2. **Replace**: replace complex in-house logic with a reliable specialized
   library or a native capability when that is simpler.
3. **Simplify**: examine what can be removed, merged or simplified before
   adding anything.
4. **Implement**: only then write the necessary code, as simply as possible.

- Look for the root cause; do not work around a symptom, hide an error or
  make a critical error recoverable without justification.
- Minimize abstractions, constants, dependencies, duplication and state.
  Any new complexity must be justified by a demonstrated need.
- One implementation per responsibility: migrate the callers, then really
  delete the old code; no permanent internal compatibility layer.
  Experimental compatibilities are not mandatory.
- Do not refactor just to be different: every change brings a concrete
  benefit (simplicity, reliability, performance, readability,
  maintainability).
- Do not automatically reproduce the old architectures, budgets,
  supervisors and experimental mechanisms.
- Comment only non-obvious behavior.

## Tests and verification

- Check the existing behavior before changing it. A fix starts, if possible,
  with a test that reproduces the defect (`internal/netvue/netvuetest`
  simulator, the fake HA manager of `tests/ha/harness.py`, fuzzing).
- Test the relevant errors, edge cases and concurrent behaviors; check the
  integration when several components are involved.
- Strategy and commands: [docs/testing.md](docs/testing.md). Before
  concluding, run at least the CI checks of the modified areas: Go
  (`go vet`, `go test`, `go test -race`), HA (`ruff`, `pytest`), workflows
  (`actionlint`).
- Do not ignore an intermittent test because a rerun succeeds. A failing fuzz
  keeps its `testdata/fuzz/…` input as a regression test.
- A synthetic test proves neither real compatibility nor long-term
  stability.

## Autonomy

Without further confirmation, the agent may read and modify the repository,
develop, create or delete project files, install development tools, do
technical research, run local and synthetic tests, use subagents and fix the
problems identified.

- An implementation request authorizes the necessary local changes: do not
  stop at a diagnosis.
- Check the Git state before working; preserve the user's uncommitted
  changes.
- Do not multiply confirmations for ordinary technical choices; continue
  with the safe, authorized steps.

## Security and real operations

Protections proportionate to the real risks (camera authentication, secrets,
network, concurrent sessions, resources, processes, critical errors), with
no redundant protections.

An **explicit authorization** is required to:

- contact a real camera or a Netvue cloud account/service;
- modify a camera's firmware or permanent settings;
- modify, restart or deploy a production service (Portainer stack, Docker,
  installed Home Assistant);
- delete or replace real data;
- publish code or images (a push to `main` publishes the `edge` GHCR images;
  a `vX.Y.Z` tag publishes `latest` and the release that the HA Marketplace
  follows).

The authorization names the cameras, the operations and the limits; it may
cover a task or a phase. Real tests: bounded duration and attempts, one
session at a time, no unlimited reconnection, clean shutdown. Passive
server diagnostics through the configured SSH access: read-only.

Never bypass an access restriction, publish or log a secret (keys,
passwords, tokens), or expose a stream on the Internet without
authorization. Mask credentials and account identifiers (email, user name),
Device IDs, MAC addresses and keys in reports. Preserve experimental data
until its abandonment is authorized.

## Netvue protocol

References: `docs/netvue-protocol.md` (protocol, commands, packets,
audio/video formats), `docs/netvue-lan-client-spec.md` (LAN client
specification), `docs/netvue-connections-and-reconnection.md`.

Before any change touching discovery, authentication, TCP/UDP connections,
the protocol, audio or video reception, talkback, RTP/RTSP/WebRTC
publishing, synchronization, sessions or reconnections: read the relevant
sections of these documents, the tests and the existing reports.
Distinguish:

1. behaviors confirmed by the APK analysis;
2. behaviors confirmed on a real camera;
3. choices specific to the Go implementation;
4. unverified hypotheses.

Preserve the verified protocol behaviors. Never replace verified information
with a guess, and never invent a field, a constant or a structure. A string
found in a binary is a clue, not an observed communication. If a verified
finding contradicts the documentation, update the documents concerned.

## Home Assistant integration

`custom_components/netvue_bridge/` follows Home Assistant's own practices, in
what it does and in the form and structure of its code. They are the rule,
not an option:

- the [Integration Quality Scale rules](https://developers.home-assistant.io/docs/core/integration-quality-scale/rules),
  every tier, used as a checklist although no tier is declared;
- the [integration file structure](https://developers.home-assistant.io/docs/creating_integration_file_structure):
  coordinator in `coordinator.py`, base entities in `entity.py`, flows in
  `config_flow.py`, constants in `const.py`, one file per platform;
- entities: translated names and states (`strings.json`), icons
  (`icons.json`), device and state classes, categories, stable unique ids,
  unavailable when their data cannot be read, removed from the registry
  when they are no longer provided;
- flows and actions: translated errors and abort reasons, a help text under
  each field, a progress step for a long wait, reauthentication and
  reconfiguration through core's helpers;
- no deprecated API: what core logs as deprecated is fixed when it appears.

Before changing or reviewing the integration, read the rule that covers the
area and how core does it (its source is in the test image, see
[docs/testing.md](docs/testing.md)): a behavior of core is checked there, not
guessed. A deviation is allowed only with a reason tied to this project (the
thin client of a local bridge), written in the pull request with the rule it
departs from. The pull request names the rules it follows or leaves for
later.

## Documentation and roadmap

`docs/roadmap.md` is the main roadmap.

- Consult it before an important task; take into account existing and
  planned features and their dependencies.
- Update it when progress really changes, with the new needs or important
  problems.
- Distinguish implemented, tested offline and validated in real use; never
  declare a feature finished without proof.
- Keep it concise: real state, not a change log.

No phase reports in the repository: the lasting result of a phase goes into
the relevant `docs/` page and the roadmap, and the details (goal, decisions,
changes, tests, final state, limits) into its issue or pull request.
Documentation concise, faithful to the code, with no repetition between
files.

Documentation, the roadmap and issues are written in English only.
The user interfaces (integration translations, the bridge's web page, the
Home Assistant OS app) stay bilingual: keep their French and English strings
in sync.

## Commits and pull requests

Commit messages and pull request titles are English
[Conventional Commits](https://www.conventionalcommits.org/) (`feat:`,
`fix:`, `docs:`, `ci:`, `chore:`). Pull requests are squash-merged: one pull
request becomes one commit on `main`.

## Communication

Reply clearly, in the user's language. Distinguish verified facts from
hypotheses; never invent a result or present a test that was not run as
successful. Short, result-oriented summaries, with a separate verdict for
the offline code and for real validation or deployment.

## graphify

This project has a knowledge graph at graphify-out/ with god nodes, community structure, and cross-file relationships.

When the user types `/graphify`, use the installed graphify skill or instructions before doing anything else.

Rules:
- When graphify-out/graph.json exists, run `graphify query "<question>"` before your first grep, search or source-file read for a codebase question, and put this rule in every subagent prompt that explores code. Read raw files only for lines the graph or an earlier read already located. Use `graphify path "<A>" "<B>"` for relationships and `graphify explain "<concept>"` for focused concepts. When the answer is under a Markdown heading, `graphify section "<heading>"` prints that section's text, so the .md need not be opened. These return a scoped subgraph, usually much smaller than GRAPH_REPORT.md or raw grep output.
- Dirty graphify-out/ files are expected after hooks or incremental updates; dirty graph files are not a reason to skip graphify. Only skip graphify if the task is about stale or incorrect graph output, or the user explicitly says not to use it.
- If graphify-out/wiki/index.md exists, use it for broad navigation instead of raw source browsing.
- Read graphify-out/GRAPH_REPORT.md only for broad architecture review or when query/path/explain do not surface enough context.
- After modifying code, run `graphify update .` to keep the graph current (AST-only, no API cost, about 10 s). The graph is local (graphify-out/ is git-ignored).
