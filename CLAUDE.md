@AGENTS.md

# Claude Code

Shared rules: `AGENTS.md`, imported above. This file contains only what is
specific to Claude Code.

## Project tools

| Need | Tool |
|---|---|
| Locate code and its relations | `graphify query/path/explain`, then the gopls LSP for Go (`findReferences`, `goToDefinition`, `incomingCalls`) |
| Verify a change | `/verify` (CI checks chosen according to the modified files), `/verify full` before a risky change |
| Protocol/media question or change | `netvue-protocol` agent (read-only, graded evidence) |
| Independent review | `netvue-reviewer` agent; `/code-review` for an additional bug hunt |
| Documentation of a library (gortsplib, pion, HA…) | `find-docs` skill |

## Workflows

- **Debugging**: `superpowers:systematic-debugging`. Reproduce first with a
  test (`netvuetest` simulator, fault injection, fuzz, `-race`), locate the
  first step where the behavior diverges, hand protocol/video hypotheses to
  `netvue-protocol`. Fix the cause, keep the regression test, `/verify`.
- **Implementation**: look for what exists (graphify, LSP, dependencies,
  `find-docs`) before writing; REUSE → REPLACE → SIMPLIFY → IMPLEMENT;
  `superpowers:test-driven-development` when the behavior is testable.
  `superpowers:brainstorming` and `superpowers:writing-plans` only if the
  design is open or the task is multi-step, not for a localized fix. Then
  `/verify`, `netvue-reviewer`, docs and roadmap.
- **Refactoring**: characterize the behavior with tests before changing it;
  find all callers with LSP `findReferences`; small verified steps; delete
  the old code; `/simplify` on the diff; `/verify full`.
- **Review**: `netvue-reviewer` on the diff, in a fresh context. Handle its
  feedback with `superpowers:receiving-code-review`: verify each finding
  before applying it.

## Environment: the server

The repository is developed on the Linux server that also runs production:
Portainer stack `netvue` (bridge, Frigate) and Home Assistant (container
`homeassistant`).

- No rule in `.claude/settings.json` asks for confirmation: the
  authorizations of `AGENTS.md` (production, real cameras, publishing) rest
  on the agent alone.
- Never run `netvue-bridge serve` or `netvue-sim` on the host: the
  production bridge holds RTSP port 8554 and the simulator would take
  discovery port 36868. Network tests in `--network none` containers or on
  an internal Docker network.
- Go, `gofmt` and `gopls` in `~/.local/bin`. Neither a C compiler nor Python
  with Home Assistant on the host: `/verify` runs `-race` in the Go image of
  the `Dockerfile`, `ruff` and `pytest` in the `netvue-ha-test` image
  ([docs/testing.md](docs/testing.md#home-assistant-tests)), offline. The
  host's FFmpeg is not reliable for integration tests: they are authoritative
  in CI.
- Hooks: `graphify update .` at session start, `gofmt -w` on every edited
  `.go` file, and `pre-commit` (`core.hooksPath=.githooks`, already set) which
  bumps the bridge revision.
- Passive read-only production access: bridge status
  `127.0.0.1:8765/api/v1/status`, Frigate's internal API `127.0.0.1:5005`,
  `docker service logs`. HA installs Netvue Bridge through its Marketplace,
  which follows the versions published on GitHub: shipping a version means
  bumping the manifest (and the HA OS app) on `main` then pushing the tag
  `vX.Y.Z` (the CI publishes the stable image and the release), not copying
  the files.
