@AGENTS.md

# Claude Code

Only what is specific to Claude Code; the shared rules are in `AGENTS.md`,
imported above.

## Project tools

| Need | Tool |
|---|---|
| Locate code and its relations | `graphify query/path/explain`, then the gopls LSP for Go (`findReferences`, `goToDefinition`, `incomingCalls`) |
| Verify a change | `/verify` (CI checks chosen according to the modified files), `/verify full` before a risky change |
| Try a change against fake cameras and the fake cloud | `scripts/bench.sh up`, `scripts/bench.sh scenario` (about 9 minutes; `ONLY=<zones>` for the zones a change touches), `scripts/bench.sh versions` to compare screenshots (`AGENTS.md`, `docs/testing.md`) |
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

## Environment

- Rules tied to one machine go in the user-level `~/.claude/CLAUDE.md` and
  `~/.claude/settings.json`, not in this public repository.
- Nothing in `.claude/settings.json` asks for confirmation: the
  authorizations of `AGENTS.md` rest on the agent alone.
- Hooks: `gofmt -w` on every edited `.go` file; `pre-commit`, which bumps
  the bridge revision (`git config core.hooksPath .githooks`, once per
  clone).
