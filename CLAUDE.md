@AGENTS.md

# Claude Code

Shared rules: `AGENTS.md`, imported above. This file contains only what is
specific to Claude Code.

## Project tools

| Need | Tool |
|---|---|
| Locate code and its relations | `graphify query/path/explain`, then the gopls LSP for Go (`findReferences`, `goToDefinition`, `incomingCalls`) |
| Verify a change | `/verify` (CI checks chosen according to the modified files), `/verify full` before a risky change |
| Try a change against fake cameras and the fake cloud | `scripts/bench.sh up` (simulated home and the bridge image on an isolated Docker network; `docs/testing.md`) |
| Protocol/media question or change | `netvue-protocol` agent (read-only, graded evidence) |
| Independent review | `netvue-reviewer` agent; `/code-review` for an additional bug hunt |
| Home Assistant integration change or review | `ha-integration-knowledge` skill (Home Assistant's own guidance and quality scale rules, adapted) |
| Documentation of a library (gortsplib, pion, HA…) | `find-docs` skill |

## Workflows

- **Debugging**: `superpowers:systematic-debugging`. Reproduce first with a
  test (`netvuetest` simulator, the bench of `scripts/bench.sh`, fault
  injection, fuzz, `-race`), locate the
  first step where the behavior diverges, hand protocol/video hypotheses to
  `netvue-protocol`. Fix the cause, keep the regression test, `/verify`.
- **Implementation**: look for what exists (graphify, LSP, dependencies,
  `find-docs`) before writing; REUSE → REPLACE → SIMPLIFY → IMPLEMENT;
  `superpowers:test-driven-development` when the behavior is testable.
  `superpowers:brainstorming` and `superpowers:writing-plans` only if the
  design is open or the task is multi-step, not for a localized fix. Then
  `/verify`, `netvue-reviewer`, docs and roadmap, and the [test bench](#test-bench).
- **Home Assistant integration**: load `ha-integration-knowledge` before
  the first read or edit of `custom_components/netvue_bridge/`, in a
  subagent's prompt too; Home Assistant's practices are the rule
  (`AGENTS.md`, "Home Assistant integration"). Read the quality scale rule
  of the area and core's source in the test image before deciding;
  `netvue-reviewer` checks the diff against them.
- **Refactoring**: characterize the behavior with tests before changing it;
  find all callers with LSP `findReferences`; small verified steps; delete
  the old code; `/simplify` on the diff; `/verify full`.
- **Review**: `netvue-reviewer` on the diff, in a fresh context. Handle its
  feedback with `superpowers:receiving-code-review`: verify each finding
  before applying it.

## Test bench

`scripts/bench.sh up` is where things are tried: fake cameras, a fake Netvue
cloud and the bridge image on an isolated Docker network, with no real
camera, account or production service behind it (`docs/testing.md`).

- **Everything is allowed there, without asking**: start, stop and reset it,
  add and delete cameras and accounts, change any setting, send any command
  (reboot, firmware update, SD formatting, Wi-Fi change), unplug cameras,
  break the cloud. The authorizations of `AGENTS.md` protect the real
  cameras, the real cloud and production, not the bench.
- **Use it**: that is what it is for. A change to sessions, the Netvue
  account, settings, commands, setup or the web page is tried on the bench,
  and a bug is reproduced there, before any real-camera test is asked for.
- It is a stand-in: it proves nothing about the real cameras or the real
  cloud, and what it lacks is added to it (`tests/simulator/home`).
- **Keep the scenario up to date**: `tests/bench/scenario.mjs` plays every
  case in the web page, in Home Assistant, then some at the same time in
  both, with screenshots (`scripts/bench.sh scenario`). A change to an
  interface (web page, integration), to the logic behind it or a new
  feature adds or updates its steps and screenshots in the same pull
  request, and the whole scenario is run before the merge (about 9 minutes;
  CI plays its quick form, without screenshots). Screenshots keep their
  names, so that versions can be compared
  (`scripts/bench.sh versions`).

## Environment

- Rules tied to one machine (production services next to the checkout, tool
  paths, hooks such as graphify's) go in the user-level `~/.claude/CLAUDE.md`
  and `~/.claude/settings.json`, not in this public repository.
- No rule in `.claude/settings.json` asks for confirmation: the
  authorizations of `AGENTS.md` (production, real cameras, publishing) rest
  on the agent alone.
- Repository hooks: `gofmt -w` on every edited `.go` file, and `pre-commit`
  (`git config core.hooksPath .githooks`, once per clone) which bumps the
  bridge revision.
