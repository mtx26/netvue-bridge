---
name: verify
description: Locally verifies changes to the Netvue repository with the CI's fast checks (gofmt, go vet/test/-race, ruff, HA pytest, card tests, actionlint, Portainer config), chosen according to the modified files. Use before claiming that a change works, before a commit and during a review. `full` adds the complete -race and short fuzzing.
argument-hint: "[quick|full] [--base <ref>]"
---

# Local verification

Run from the repository root, with a Bash timeout of 600000 ms:

```bash
bash .claude/skills/verify/check.sh $ARGUMENTS
```

- With no argument (`quick`): areas touched by uncommitted changes
  (untracked files included), or all areas if nothing changed.
- `--base origin/main`: areas touched by the branch since `origin/main`.
- `full`: all areas, `go test -race ./...` and fuzz `10000x` per target.
  About 25 minutes: run it in the background (`run_in_background`).
- `tests/e2e` (RTSP port 8554) never runs on the host: only in CI, and in
  the offline `-race` container where it skips without FFmpeg. The other
  FFmpeg tests run when FFmpeg is on `PATH`; Go tests run with `-v`, so the
  summary lists every skipped test.
- Without a local Python with Home Assistant, ruff and pytest run in the
  `netvue-ha-test` image (to build per `docs/testing.md`, `NETVUE_HA_IMAGE`
  for another); without a C compiler, `-race` runs in the `Dockerfile`'s Go
  image (already downloaded, offline).

The script prints only the failures, then an `ok` / `FAIL` / `skip` summary.

## Interpreting

- `FAIL`: read the output, fix the cause, rerun the same command.
- `skip` or ignored tests: the step did not prove the behavior; say so.
- `note`: Go E2E, Docker image and HA OS app start, Portainer stack
  rendering and HA↔Go E2E run only in CI; do not declare them verified
  locally.
- Never claim "verified" with a `FAIL`, a relevant `skip` step or a
  modified area that is not covered. A pre-existing failure remains a
  failure: report it with the command that reproduces it, without hiding it.
