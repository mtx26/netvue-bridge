@AGENTS.md

# Claude Code

Only what is specific to Claude Code; the shared rules are in `AGENTS.md`,
imported above.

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

- **Debugging**: `superpowers:systematic-debugging`. Reproduce with a test
  (simulator, bench, fault injection, fuzz, `-race`), find the first step
  that diverges, hand protocol and video hypotheses to `netvue-protocol`.
- **Implementation**: look for what exists before writing;
  `superpowers:test-driven-development` when the behavior is testable;
  brainstorming and plans only for an open design or a multi-step task.
  Then `/verify`, `netvue-reviewer`, docs and roadmap, and the bench.
- **Home Assistant integration**: load `ha-integration-knowledge` first, in
  a subagent's prompt too.
- **Refactoring**: tests characterize the behavior first; all callers found
  with LSP `findReferences`; small verified steps; `/simplify`, then
  `/verify full`.
- **Review**: `netvue-reviewer` in a fresh context; verify each finding
  before applying it (`superpowers:receiving-code-review`).

## Test bench

`scripts/bench.sh up`: fake cameras, a fake Netvue cloud and the bridge image
on an isolated Docker network (`docs/testing.md`).

- **Everything is allowed there, without asking**: the authorizations of
  `AGENTS.md` protect the real cameras, the real cloud and production, not
  the bench.
- **Use it**: a change to sessions, the Netvue account, settings, commands,
  setup or the web page is tried there, and a bug reproduced there, before
  any real-camera test is asked for. It proves nothing about real cameras;
  what it lacks is added to it (`tests/simulator/home`).
- **Keep its scenario up to date** (`tests/bench/scenario.mjs`,
  `scripts/bench.sh scenario`, about 9 minutes): a change to an interface,
  to the logic behind it, or a new feature updates its steps and screenshots
  in the same pull request, and the scenario is run before the merge.
  Screenshots keep their names (`scripts/bench.sh versions` compares them).

## Environment

- Rules tied to one machine go in the user-level `~/.claude/CLAUDE.md` and
  `~/.claude/settings.json`, not in this public repository.
- Nothing in `.claude/settings.json` asks for confirmation: the
  authorizations of `AGENTS.md` rest on the agent alone.
- Hooks: `gofmt -w` on every edited `.go` file; `pre-commit`, which bumps
  the bridge revision (`git config core.hooksPath .githooks`, once per
  clone).
