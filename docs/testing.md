# Testing and development

This page explains how to build, test and contribute. No Netvue account or
real camera is needed: everything relies on the synthetic simulator below,
ephemeral ports and isolated networks. These tests prove neither hardware
compatibility nor long-term stability; redact logs before sharing them.

## Getting started

Go 1.26+ and, for the HA integration, Python ≥ 3.14.2 (or Docker). From the
root:

```sh
git config core.hooksPath .githooks   # once per clone
go build ./cmd/netvue-bridge
go test ./...
```

The `pre-commit` hook raises the bridge revision by one (`revision` in
`internal/manager/http.go` and `BRIDGE_REVISION` in the integration) at the
first commit that changes its code since `origin/main`: once per version, with
no other action. Without the hook, CI rejects the change and says what to raise.

Code organization: [How it works](./how-it-works.md). Contribution rules
(REUSE → REPLACE → SIMPLIFY → IMPLEMENT order, tests, protocol, security):
[AGENTS.md](../AGENTS.md).

| Category | Location | Required tools |
|---|---|---|
| Go (unit, concurrency, fuzzing) | `internal/`, `cmd/` | Go 1.26+ |
| Home Assistant | `tests/ha/`, `tests/test_home_assistant_*.py` | Python ≥ 3.14.2 |
| End to end | `tests/e2e/`, `internal/netvue/*_integration_test.go`, `tests/ha_go_e2e_synthetic.py` | FFmpeg (+ Docker for HA↔Go) |
| Endurance and performance | `internal/manager/endurance_test.go`, workflow `endurance.yml` | Go |

## Go tests

```sh
go test ./...
go test -race ./...
go vet ./...
```

Tests that require FFmpeg are skipped (`SKIP`) if it is absent. Variables:
`NETVUE_TEST_FFMPEG`, `NETVUE_TEST_FFPROBE`. With `NETVUE_REQUIRE_INTEGRATION=1`, a missing tool
becomes a failure: this is the CI mode.

The `tests/e2e` tests build the bridge only once locally.
`NETVUE_TEST_GO_BRIDGE` lets you provide an already built executable:
CI uses `/ci/netvue-bridge`, without installing Go in the HA container.
A path that is explicitly configured but invalid makes the test fail.

Native fuzzing (all `Fuzz*` targets, duration per target):

```sh
bash scripts/ci/fuzz.sh 10s
go test ./internal/netvue -run='^$' -fuzz='^FuzzParseDatagram$' -fuzztime=30s
```

## Home Assistant tests

```sh
python -m pip install -r tests/requirements-homeassistant-2026.11.txt   # Python ≥ 3.14.2
python -m pytest tests/ha tests/test_home_assistant_integration.py tests/test_ha_go_e2e_synthetic.py tests/test_portainer_config.py tests/test_image_tags.py -q
```

`requirements-homeassistant-2026.11.txt` pins the minimum supported version
(`hacs.json`), `requirements-homeassistant-2026.12.txt` the latest tested
version; each file reuses the dependency versions of its HA version
(`package_constraints.txt`).

Without a local Python environment, use the CI's HA image (Home Assistant
and its dependencies already installed):

```sh
cat > /tmp/Dockerfile.netvue-ha <<'DOCKERFILE'
FROM ghcr.io/home-assistant/home-assistant:2026.11.2
COPY requirements-lint.txt /tmp/
RUN pip install --no-cache-dir pytest==9.2.0 -r /tmp/requirements-lint.txt
DOCKERFILE
docker build -t netvue-ha-test -f /tmp/Dockerfile.netvue-ha tests
docker run --rm --network none -v "$PWD:/repo" -w /repo \
  -e PYTHONDONTWRITEBYTECODE=1 --entrypoint python netvue-ha-test \
  -m pytest -q -p no:cacheprovider tests/ha tests/test_home_assistant_integration.py \
  tests/test_ha_go_e2e_synthetic.py tests/test_portainer_config.py tests/test_image_tags.py
```

`--network none` guarantees that no test leaves the machine; the tests
listen only on the container's loopback interface.

The image also holds Home Assistant core's source
(`/usr/src/homeassistant/homeassistant`): how core treats a flow, an entity
or a deprecated call is read there (`docker run --rm --network none
--entrypoint sh netvue-ha-test -c 'grep -n … /usr/src/homeassistant/homeassistant/…'`),
not guessed.

`tests/ha/harness.py` starts a real `HomeAssistant` per test (temporary
folder, no listener, no access to a production HA) with a fake local HTTP
manager. It is the only fixture system.
`pytest-homeassistant-custom-component` is not used: its latest version
requires `homeassistant==2026.2.3` and fails on import with 2026.11.2. To be
re-evaluated at each HA version bump.

Coverage: Netvue Bridge entry, camera add
(LAN discovery, manual entry), reconfiguration, validation, entities,
camera image, availability, manager outage, reload,
removal, following the bridge's list in both directions (add, removal,
modification, rename, cameras of 0.23, emptied or too old bridge), live view and
microphone left to HA's go2rtc with its own ICE servers, Frigate, diagnostics.

## Netvue simulator

Go package [`internal/netvue/netvuetest`](../internal/netvue/netvuetest):
UDP discovery, key authentication, TCP, LIVE selection, H.264 video
(HD and SD sequences), AAC audio, talkback, malformed packets, outages
(`Drop`, `SetOffline`), resolution changes, several independent instances. Deterministic fixtures. In a
Go test, import it directly; outside Go (HA E2E), use the binary:

```sh
go build -o netvue-sim ./tests/simulator/netvue-sim
```

## Fake Netvue cloud

Go package [`internal/cloud/cloudtest`](../internal/cloud/cloudtest): the
REST API, the shadow and MQTT on one TLS server, with accounts, owned and
shared cameras and fault switches (down, slow, refused logins, next request
failed). It checks the nvs1 signature, SigV4 and the MQTT presign, and
applies the owner rules seen in real use: a synthetic stand-in, not proof of
what the real cloud accepts.

## Simulated home and test bench

Go package [`tests/simulator/home`](../tests/simulator/home) ties the
simulator, the fake relay and the fake cloud together
([#177](https://github.com/mtx26/netvue-bridge/issues/177)): each camera
follows what the cloud is told, as a real one follows AWS IoT.

| Sent through the cloud | What the simulated camera does | Evidence for the real behaviour |
|---|---|---|
| `sleep` (command or sleep schedule, read in the camera's cloud time zone) | Answers neither a session, discovery nor the relay; stays `connected`; wakes the same way | Real; closing the sessions and connections at once, where a real camera goes silent, is a choice |
| `reboot` | Leaves the network after 1/12 of the reboot time, back after it (24 s); `connected` follows | Real (2 s, 24 s) |
| `sysupgrade` | `upgradeState` 1, 3, then 6 and a reboot; announces the offered version, `upgradeState` 0 | APK for the states; the order, the timings and the final 0 are choices |
| `extformat` | `extStorage.status` 3, then 1 | APK; timings are choices |
| `control` `wifi` | Away while it joins, then announces the new SSID; stays on its network for an unknown network or a wrong password | The wrong-password case is a choice (unknown) |
| `flip`, `nightVisionMode` 1 | Image turned 180°, image in grey | Real for the flip; grey is only a visible mark |
| Wi-Fi QR code text given to a reset camera | Joins that network, then answers discovery with its offline token and can be bound | APK + Real for the flow; a wrong password leaves it waiting (choice) |

The image is FFmpeg's test pattern with its running timer, or a video file,
encoded once as a 10 s loop: 1080p at 15 images per second for the main
stream (HD quality), 640×360 for a LIVE request of another quality, as the
real cameras. Without FFmpeg, one solid
colour. One relay per camera answers the cloud's tickets.

**Bench**: `scripts/bench.sh up [bridge image]` starts
[`netvue-home`](../tests/simulator/netvue-home) and the unmodified bridge
image on an internal Docker network, and publishes the bridge's web page on
`BENCH_PUBLISH` (`127.0.0.1:18765`). The bridge cannot leave that network:
`api2.nvts.co` and `localweb.nvts.co` resolve to the fake cloud, whose
authority it trusts through `SSL_CERT_FILE`. It prints the API token, the
accounts and the Wi-Fi networks. Six cameras: `garden` and `entry` (owned),
`garage` (shared by a neighbour), `chalet` (owned, reached through the relay
only), and `new` and `new2`, reset, to set up. With `BENCH_HA=1`, a Home
Assistant with this checkout's integration (`BENCH_INTEGRATION` for another
`custom_components`) joins the same network, published on `BENCH_HA_PUBLISH`
(`127.0.0.1:18123`). `up` starts afresh each time, and
`scripts/bench.sh down` deletes everything.

`scripts/bench.sh status` gives the cameras' state, and
`scripts/bench.sh ctl PATH [BODY]` posts to the control API:

| Path | Effect |
|---|---|
| `/cameras/{name}/power/off`, `…/on` | Unplugs the camera, plugs it back |
| `/cameras/{name}/scan` | Shows a reset camera a Wi-Fi QR code, the body being its text `SSID\nPASSWORD\nLANGUAGE\n` |
| `/cameras/{name}/drop` | Cuts its sessions, like a pulled cable |
| `/cameras/{name}/lan/off`, `…/on` | Cuts the camera from the local network only: its relay still reaches it |
| `/cameras/{name}/relay/rejoin`, `…/stop` | The relay tells the camera's sessions that another client joined (type 246), or ends them (type 247); for a relay camera: a session on the local network would get them too |
| `/cameras/{name}/degrade/keyframes`, `…/no-video`, `…/normal` | Video after a Wi-Fi congestion: key frames only, heartbeats only, back to normal |
| `/cameras/{name}/fault/{login\|live\|media}/{fault}` | Next session fails at that stage (the simulator's faults, `sessions-limit` among them) |
| `/cameras/{name}/signal/{dBm}` | Wi-Fi signal the camera reports |
| `/cameras/{name}/firmware/{version}` | Version the cloud offers the camera |
| `/cameras/{name}/card/{status}` | SD card state (`extStorage.status`: 0 absent, 1 normal) |
| `/cloud/down`, `/cloud/up`, `/cloud/delay/{duration}`, `/cloud/expire-tokens` | Cloud outage, slow cloud (`3s`), expired logins |

A synthetic stand-in: it proves nothing about a real camera or the real cloud.

### Scenario

[`tests/bench/scenario.mjs`](../tests/bench/scenario.mjs)
([#182](https://github.com/mtx26/netvue-bridge/issues/182)) plays the whole
bench, on one just started with `BENCH_HA=1`:

```sh
BENCH_HA=1 BENCH_FAST=1 scripts/bench.sh up && BENCH_FAST=1 scripts/bench.sh scenario bench-out
```

It runs in Playwright's image, on the bench's network, in three parts:

1. **Web page**: administrator, login and password, Netvue account (refused,
   accepted, second account, sign-up), cameras added by themselves, every
   kind of setting from the settings panel, sleep and its schedule, reboot,
   firmware, SD card, Wi-Fi, faults (unplugged camera, dropped session,
   refused session, video lost, Wi-Fi signal, local network lost then the
   relay, the relay's messages), cloud outage, slow cloud and
   expired logins, sharing, setup of a reset camera, rename, quality, stop
   and start, removal.
2. **Home Assistant**: first start, the bridge added (wrong token refused),
   entities, a dashboard, camera image, switches, number, list, text,
   buttons, firmware update, sensors of an unplugged camera, a Netvue
   account, setup of the second reset camera, removal in both directions.
3. **Both at the same time**: the same switch from each side, two settings of
   one camera, a sleep during a reboot, two renames, a removal during a
   change, a cloud outage seen from both.

Cases on different cameras play at the same time, and Home Assistant is
asked to read the bridge at once instead of at its next poll: a whole run
takes about 9 minutes on a bench started with `BENCH_FAST=1` (cameras that
reboot in 6 s instead of 24 s, a bridge that notices a loss and retries
sooner, and moves a camera to the relay after 30 s). What stays is the bridge's read of its Netvue accounts, once a
minute at least.

Every step runs even after a failure. `bench-out` gets `report.md`,
`report.json`, `ha-entities.txt`, and screenshots and camera images under
fixed names (`web-…`, `ha-…`, `both-…`, `still-…`; `failure-…` for a failed
step). A step of a feature the bridge's version does not have is `absent`.
The exit code is 1 when a step failed.

`ONLY` plays some zones only, with the zones they build on; the other steps
are `skipped`:

```sh
BENCH_HA=1 BENCH_FAST=1 scripts/bench.sh up && BENCH_FAST=1 ONLY=ha-flows,both scripts/bench.sh scenario bench-out
```

| Zone | Steps | Builds on |
|---|---|---|
| `base` | The administrator, the Netvue account, the cameras added; the final check | — |
| `web-login` | Log in and out, the password, the API token | `base` |
| `web-cameras` | The list and its dialogs, search, setup of a reset camera, rename, quality, stop and start, removal | `base` |
| `web-settings` | The settings panel, detection, sleep and its schedule, Wi-Fi, firmware, SD card, Wi-Fi signal | `base` |
| `web-faults` | Dropped, refused and frozen sessions, reboot, unplugged camera, local network lost then the relay, cloud outage | `base` |
| `web-accounts` | Sharing, a second account, sign-up | `base` |
| `ha-base` | Home Assistant's first start, the bridge entry, its entities, the dashboard | `base` |
| `ha-entities` | Camera image, switches, number, list, text, buttons, firmware update, sensors of an unplugged camera | `base`, `ha-base` |
| `ha-flows` | A Netvue account and a reset camera added from Home Assistant, removal in both directions | `base`, `ha-base` |
| `both` | The web page and Home Assistant at the same time | `base`, `ha-base` |

A bench without Home Assistant (`up` without `BENCH_HA=1`) plays the `web-…`
zones only. The scenario still needs a bench just started.

CI runs it in the Bench scenario jobs, with `QUICK=1` (the seven slowest
steps are `skipped`) and `SHOTS=0` (a screenshot only of a step that fails).
Five benches run at the same time, each with its zones (`web cameras`,
`web settings`, `faults`, `entities`, `forms and both`): together they play every
step. `bench-out` is
kept as a `bench-scenario-<number>` artifact when a job fails.

**A change to the web page, to the integration, to the logic behind them or
a new feature adds or updates its steps and screenshots in the same pull
request.**

To compare versions, each with the bridge image and the integration of its
tag (`checkout` for this checkout):

```sh
scripts/bench.sh versions bench-versions v1.12.0 v1.13.0 v1.14.1 checkout
```

The versions run two at a time (`BENCH_JOBS`), each on its own bench
(`BENCH_NAME`, `BENCH_SUBNET`), fast and with nothing published.
`bench-versions/compare.html` then shows the steps' results and each image
side by side, one column per version
([`compare.mjs`](../tests/bench/compare.mjs)). The Playwright package is
fetched once into a `netvue-bench-node-<version>` Docker volume; the scenario itself
has no way out of the bench's network.

## Web page preview

`TestWebPreview` serves the web page with three simulated cameras (two
streaming, one asleep once the account is entered) and the fake cloud, whose account `owner@example.com` /
`owner-secret` owns two of them, and whose account `guest@example.com` /
`guest-secret` has the third shared. The owner's garden camera is shared with two
accounts, one of them paused. A reset camera,
serial `1234567890123456`, waits on its fake LAN to be set up as a new one. Built only with
the `webpreview` tag, it serves at `NETVUE_TEST_WEB_PREVIEW` until stopped, with
the API token `0123456789abcdef-token`. On a host that runs a bridge, keep it in a
container on an internal network:

```sh
CGO_ENABLED=0 go test -tags webpreview -c -o manager.test ./internal/manager
docker network create --internal preview
docker run --rm --network preview -e NETVUE_TEST_WEB_PREVIEW=0.0.0.0:8765 \
  -v "$PWD/manager.test:/manager.test:ro" busybox \
  /manager.test -test.run '^TestWebPreview$' -test.timeout 0
```

A browser on the same network (Playwright's image, for screenshots) opens
`http://<container>:8765/`.

## End to end

```sh
export NETVUE_REQUIRE_INTEGRATION=1 NETVUE_TEST_FFMPEG=$(which ffmpeg)
go test -race -count=1 ./tests/e2e/ ./internal/netvue/
```

`tests/e2e` verifies bridge → RTSP player (decodable video and audio,
synchronization, reconnection, resolution change, cleanup), the isolation
of an outage between two cameras and the microphone through RTSP backchannel → Go → AAC → camera (directions
`1 → 3 → 1`) without a new authentication or LIVE selection. These tests
serve on local port 8554, which must be free.

The scenario HA → Go → simulated cameras → RTSP → HA
(`tests/ha_go_e2e_synthetic.py`) runs in containers on an `--internal`
Docker network; the reference command sequence is the `e2e` job
(Integration (end-to-end)) of [ci.yml](../.github/workflows/ci.yml).
HTTP fault injection (`/fault-next/{stage}/{fault}`) always cuts the
current session: a new authentication is expected before the fault,
including for a media fault. An extra reconnection after a fatal
error remains a failure.

Player on another machine (authenticated API and RTSP, HD and SD streams):
`scripts/remote-rtsp-check.sh <bridge image>` places a simulated camera, the
bridge and FFmpeg players in separate containers, on an internal
Docker network, then removes everything.

Home Assistant OS app ([#17](https://github.com/mtx26/netvue-bridge/issues/17)): `scripts/ha-app-check.sh <bridge image>` builds
the app like the Supervisor, with a root-owned `/data` containing
`options.json` and a simulated camera on an internal network. It checks that the
bridge runs under its own user and that the camera is found again after
a restart, then, with the options `rtsp_port` 9554, `sub_stream` off,
`listen_lan` and `api_token`: the API refused without the token, the status
and RTSP on 9554 from another container, and the app healthy.

Backup and restore ([#22](https://github.com/mtx26/netvue-bridge/issues/22)): `scripts/restore-check.sh <bridge image>`
checks that the public example `deployment/compose.yaml` renders, starts the bridge
with its settings (user, read-only root, `/data` volume) and two simulated
cameras on an internal network, archives the volume, deletes it,
restores it into a new volume, finds the same cameras and the administrator,
then checks that a camera deleted after the restore is recorded.

## Endurance

Workflow [endurance.yml](../.github/workflows/endurance.yml) (night or
`workflow_dispatch`, never on a PR): repeated race on the general suite, long
fuzzing (`fuzztime`) and repeated multi-camera endurance tests. The race job
installs Ubuntu's FFmpeg like the Go job, so the RTSP, FFmpeg and E2E tests
are repeated too; no `SKIP` is tolerated. The
`TestManagerEndurance` tests are excluded from the general race job and are still run by
the multi-camera job, without removing any scenario. Locally:

```sh
go test -race -run '^TestManagerEndurance' -count=10 ./internal/manager
```

## Interpreting errors

- `SKIP` locally: missing tool, rerun with the variables above.
- `SKIP` or "required" failure in CI: an integration tool has disappeared, the test
  did not actually run.
- `-race` failure: data race; the report gives the two stacks.
- A failing fuzz writes its input to `testdata/fuzz/…`: rerun it with
  `go test`, fix, keep the file as a regression test.
- Fast CI uses `10000x` rather than a duration to avoid the intermittent
  failure of the Go launcher when fuzzing expires
  ([golang/go#76901](https://github.com/golang/go/issues/76901)).
  Errors remain blocking and long fuzzing keeps its duration.
- E2E tests: the simulator and bridge output is included in the log.

## Docker and deployment

`Dockerfile` builds the bridge image; `.dockerignore` limits the context
to the required Go sources. `tests/test_portainer_config.py` protects the
main security settings of the stack and of the Compose example. Rendering the
stack without deploying is described in
[Versions and verification](#versions-and-verification).

## What CI checks

[ci.yml](../.github/workflows/ci.yml) runs these jobs. Changes, Diagrams and
Validate start at once, both Integration jobs wait for Test binaries, the
benches for Bench image, and the others wait for Changes.

| Job | Checks |
|---|---|
| Changes | Whether the PR changes more than documentation (below), and the bridge revision: bridge code changed → `revision` raised, integration's `BRIDGE_REVISION` equal ([script](../scripts/ci/bridge_revision.sh), also run by `.claude/skills/verify/check.sh` and, to raise the revision, by the `pre-commit` hook) |
| Diagrams | Every Mermaid diagram of `docs/` renders |
| Go | actionlint, gofmt, race with Ubuntu's FFmpeg (the RTSP, FFmpeg and E2E tests run under the race detector too), vet, build, fuzz 10,000 executions per target, `govulncheck` |
| Home Assistant (2026.11), (2026.12) | ruff ([ruff.toml](../ruff.toml)) and pytest |
| Validate / hacs, Validate / hassfest | The HACS and hassfest checks of [validate.yml](../.github/workflows/validate.yml), which also runs once a day |
| Test binaries | The bridge, the simulator and the Go test binaries, built once for both Integration jobs |
| Integration (Go tests) | The Go test binaries in the pinned HA image, with its FFmpeg: RTSP, FFmpeg, backchannel and audio, simulator, Go E2E; no `SKIP` tolerated |
| Integration (end-to-end) | HA → Go → simulated cameras → RTSP → HA ([above](#end-to-end)) |
| Bench image | This checkout's image, built once for the benches; its FFmpeg comes from the Actions cache, unlike that of the published images |
| Bench scenario | The [scenario](#scenario) on five benches at once, each with its zones, in its quick form: this checkout's image and integration, the simulated home and a Home Assistant; report in the job summary, the screenshots of the failed steps as an artifact |
| Image, one per architecture | On a native amd64 and arm64 runner: image built and started, AAC encode, `/api/v1/status`; Home Assistant OS app built from it and started as the Supervisor does (root-owned `/data`, every option with non-default values: healthy with the token, bridge under its own user, RTSP on `0.0.0.0:9554`). Executable archive packed from the image, its bridge and FFmpeg started outside it. On amd64 only: rendering of the Portainer stack without deploying |

On `main` and a `vX.Y.Z` tag, Image pushes each architecture's image by
digest, untagged, then pulls and starts that exact image. Publish runs only
after every job above succeeds and rebuilds nothing. It tags the two tested
digests: `edge` on `main`, `X.Y.Z` and `latest` on a `vX.Y.Z` tag. Its
summary gives the published digest. On a tag, Release then creates the
GitHub release that HA's Marketplace follows, marked latest, with the tag's
notes and the archives that Image packed from the published images (see
[Versions and verification](#versions-and-verification)). No tag on a PR, no
automatic deployment.

CI result waits for every other job, Publish and Release included. It is
the one check to require before a merge to `main`. It passes only if every
job succeeded, with two exceptions:

- Publish and Release may be skipped: they run on `main` and tags only.
- Go, Home Assistant, Test binaries, Integration, Bench image, Bench scenario and Image may be skipped
  only when Changes found a documentation-only PR (below).

On a PR where every changed file is Markdown or under `docs/`, only
Changes, Diagrams, Validate and CI result run: no test reads these files. Any other
change, as well as every push to `main` and manual run, keeps the full
validation before publishing. If Changes cannot tell, for example when
`grep` fails, the full validation runs. When Changes fails (bridge revision
not raised), Go and Home Assistant still run, the other jobs that need it
are skipped, and CI result fails.

`govulncheck` fails if called code is affected by a known
vulnerability, including in the standard library of the Go version installed
from `go.mod`: a new publication can therefore make CI fail without any
change in the repository. [Dependabot](../.github/dependabot.yml) proposes each
week one PR grouped by ecosystem (actions, Go modules, `Dockerfile`
images, pytest and ruff). Updated by hand: Home Assistant and its pinned
dependencies, the buildkit image of the Image job,
actionlint, `govulncheck` and the Go version in `go.mod` (for the `golang`
image, Dependabot proposes only fixes).

## Versions and verification

The [CI workflow](../.github/workflows/ci.yml) tests Go and the HA integration
before any publication of `ghcr.io/mtx26/netvue-bridge-go` (amd64 and arm64).
The stable and development channels are described in
[Installation](./installation.md#channels-and-rollback). A stable version is a
`vX.Y.Z` tag on a commit of `main`, equal to the manifest version; a push to
`main` is the development channel.

A PR or a test failure publishes no tag: at most, on `main` or a version
tag, untagged images that nothing references. An invalid tag publishes
nothing, and its CI run fails.

To **ship** a version:

1. Raise the manifest version on `main`, and that of the HA OS app
   (`deployment/home-assistant-app/netvue_bridge/config.yaml`, checked by
   a test).
2. Write the release notes in a file, `notes.md`. Its first line is the
   tag's subject, `Netvue Bridge X.Y.Z`; the rest, after a blank line,
   becomes the release notes:

   ```markdown
   Netvue Bridge X.Y.Z

   One sentence on what the version brings.

   **Home Assistant integration**
   - What changes for HA users.

   **Bridge**
   - What changes in the bridge.

   **Update**
   - Only a step beyond the usual update.

   **Not yet checked in real use**
   - What only the tests have shown.
   ```

   Leave out a section that has nothing to say.
3. Tag the commit of `main` and push the tag right after:

   ```sh
   git tag -a vX.Y.Z --cleanup=verbatim -F notes.md
   git push origin vX.Y.Z
   ```

   `--cleanup=verbatim` keeps the lines that start with `#`, which Git
   otherwise drops as comments. The tag is protected: notes forgotten in it,
   or a tag made without `-a`, cannot be fixed later. Release then only
   warns, and the notes are written on the release page.

CI then publishes the image and the release, with the notes and the
executables. A release that already exists, made by hand for instance,
keeps its notes and gets the executables. A draft makes Release fail:
delete it, then re-run the job. On the HA OS app side, the Supervisor builds the app on the
device from the published `X.Y.Z` image of its version; it reads the app
files on `main` every three hours. The new version therefore appears there
as soon as the manifest is raised: as long as the `X.Y.Z` image is not
published, installation and update fail, but the old version keeps running.
The first version of the app is `0.22.0`.

Users: update, channels and rollback in
[Installation](./installation.md#update). To go back to a build of `main`
between two versions: `…@sha256:<digest>`, given by the Publish summary of
its CI run.

Check the version of a downloaded image (`docker pull`) before
deploying it; the label is set by CI since the first stable release:

```sh
docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' <image>
```

Check the stack rendering without deploying anything, from the repository root:

```sh
NETVUE_NODE=validation-node \
NETVUE_SOURCE=192.168.1.10 \
docker stack config -c deployment/go-stack.yaml
```

This command checks interpolation, not registry access or service
startup.

## See also

- [Go bridge: commands and API](./bridge.md)
- [How it works](./how-it-works.md)
- [Documentation home](./README.md)
