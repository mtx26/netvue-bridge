#!/usr/bin/env bash
# Test bench (#177, #182): the simulated home (fake Netvue cloud, relays and six
# cameras, tests/simulator/netvue-home) and the unmodified bridge image on an
# internal Docker network. The bridge has no way out of it: the cloud's names
# resolve to the fake, whose authority it trusts through SSL_CERT_FILE. Only
# its web page is published, through a forwarder. See docs/testing.md.
#
# Usage: scripts/bench.sh up [bridge image]   start afresh, earlier bench data deleted (builds the
#                                             image of this checkout by default)
#        scripts/bench.sh scenario [DIR]      run tests/bench/scenario.mjs on a bench just started with
#                                             BENCH_HA=1; screenshots and report.md in DIR (bench-out)
#        scripts/bench.sh package             download what the scenario needs ahead of it
#        scripts/bench.sh versions DIR TAG... the scenario on several versions at once, each on its own
#                                             bench with the bridge image and the integration of its tag
#                                             (vX.Y.Z; "checkout" for this checkout), then
#                                             DIR/compare.html with their images side by side
#        scripts/bench.sh down                stop and delete everything, data included
#        scripts/bench.sh status              state of the cameras
#        scripts/bench.sh ctl PATH [BODY]     POST to the control API, e.g. ctl /cameras/garden/power/off
#        scripts/bench.sh logs                bridge and home logs
# Settings: BENCH_PUBLISH (127.0.0.1:18765; empty: nothing published), BENCH_SUBNET (172.31.251),
#   BENCH_NAME (netvue-bench) for a second bench next to the first, on another subnet,
#   BENCH_HOME_IMAGE (an image with sh, ip, curl and an FFmpeg with libx264),
#   BENCH_SIZE (1920x1080), BENCH_VIDEO (a video file shown by the cameras),
#   BENCH_STATE (~/.local/state/netvue-bench), BENCH_ENV (a file of bridge settings),
#   TZ (UTC) for the bridge and the cameras' clock,
#   BENCH_FAST=1: cameras reboot in 6 s instead of 24 s, the bridge notices a loss and retries sooner
#   and moves a camera to the relay after 30 s,
#   BENCH_HA=1 adds a Home Assistant with this checkout's integration, published on
#   BENCH_HA_PUBLISH (127.0.0.1:18123); BENCH_HA_IMAGE; BENCH_INTEGRATION (another custom_components
#   directory); BENCH_PLAYWRIGHT (the scenario's image); BENCH_REGISTRY (ghcr.io/mtx26/netvue-bridge-go);
#   QUICK=1, SHOTS=0 and ONLY (zones to play, such as ONLY=ha-flows,both) for the scenario
#   (tests/bench/scenario.mjs); BENCH_JOBS (2) versions at once.
# Needs Go and Docker. Run from the repository root.
set -euo pipefail
n=${BENCH_NAME:-netvue-bench}
p=${BENCH_SUBNET:-172.31.251}
publish=${BENCH_PUBLISH-127.0.0.1:18765}
home_image=${BENCH_HOME_IMAGE:-ghcr.io/home-assistant/home-assistant:2026.12.2}
ha_image=${BENCH_HA_IMAGE:-ghcr.io/home-assistant/home-assistant:2026.12.2}
playwright=${BENCH_PLAYWRIGHT:-mcr.microsoft.com/playwright:v1.66.0-noble}
state=${BENCH_STATE:-${XDG_STATE_HOME:-$HOME/.local/state}/netvue-bench}
reboot=24
[ -z "${BENCH_FAST:-}" ] || reboot=6

down() {
  docker rm -f "$n-scenario" "$n-ha-web" "$n-ha" "$n-web" "$n-bridge" "$n-home" >/dev/null 2>&1 || true
  docker volume rm "$n-data" "$n-certs" "$n-ha" >/dev/null 2>&1 || true
  docker network rm "$n" "$n-web" >/dev/null 2>&1 || true
}

# forward publishes one port of the internal network: forward NAME ADDRESS TARGET
forward() {
  docker run -d --name "$1" --network "$n-web" -p "$2:${3##*:}" --cap-drop ALL --user 65534:65534 \
    -v "$state/netvue-home:/netvue-home:ro" busybox:1.37 /netvue-home forward "0.0.0.0:${3##*:}" "$3" >/dev/null
  docker network connect "$n" "$1"
}

# The Playwright package, fetched once: the scenario itself has no way out.
# One volume per version of the image, whose browsers the package must match.
node=netvue-bench-node-$(echo "$playwright" | sed 's/.*:v\([0-9.]*\).*/\1/')
package() {
  docker run --rm --network none -v "$node:/node:ro" "$playwright" test -f /node/node_modules/playwright/package.json ||
    docker run --rm -v "$node:/node" -w /node "$playwright" npm install --no-audit --no-fund \
      "playwright@${node#netvue-bench-node-}" >/dev/null
}

case ${1:-} in
up)
  image=${2:-}
  if [ -z "$image" ]; then
    image=netvue-bridge:bench
    docker build -q -t "$image" . >/dev/null
  fi
  mkdir -p "$state"
  CGO_ENABLED=0 go build -trimpath -o "$state/netvue-home" ./tests/simulator/netvue-home
  [ -s "$state/token" ] || head -c 24 /dev/urandom | base64 | tr -d '/+=' > "$state/token"
  chmod 644 "$state/token"
  down
  docker network create --internal --subnet "$p.0/24" --ip-range "$p.0/28" "$n" >/dev/null
  docker network create "$n-web" >/dev/null
  docker volume create "$n-certs" >/dev/null
  docker volume create "$n-data" >/dev/null
  video=()
  [ -z "${BENCH_VIDEO:-}" ] || video=(-v "$(realpath "$BENCH_VIDEO"):/video:ro")
  fast_home=
  fast_bridge=()
  if [ -n "${BENCH_FAST:-}" ]; then
    fast_home="-reboot-time ${reboot}s -step-time 2s -schedule-tick 5s"
    fast_bridge=(-e NETVUE_RETRY_MAX_DELAY=5s -e NETVUE_FAILED_RETRY_DELAY=10s -e NETVUE_STALE_AFTER=4s
      -e NETVUE_VIDEO_SILENCE_TIMEOUT=15s -e NETVUE_RELAY_AFTER=30s)
  fi
  # Root with the one capability that gives the cameras their own addresses.
  docker run -d --name "$n-home" --network "$n" --ip "$p.2" \
    --network-alias api2.nvts.co --network-alias localweb.nvts.co \
    --user 0 --cap-drop ALL --cap-add NET_ADMIN -e TZ="${TZ:-UTC}" \
    -v "$state/netvue-home:/netvue-home:ro" -v "$n-certs:/certs" "${video[@]}" \
    --entrypoint sh "$home_image" -c "
      for i in 21 22 23 24 25; do ip addr add $p.\$i/24 dev eth0; done
      exec /netvue-home -lan $p.21,$p.22,$p.23,$p.24,$p.25 -relay-host $p.2 -broadcast $p.255:36868 \
        -certs /certs -ffmpeg \"\$(command -v ffmpeg)\" -size ${BENCH_SIZE:-1920x1080} \
        ${BENCH_VIDEO:+-video /video} $fast_home" >/dev/null
  for _ in $(seq 60); do
    docker exec "$n-home" curl -fsS -o /dev/null http://127.0.0.1:5556/status 2>/dev/null && break
    sleep 1
  done
  docker exec "$n-home" curl -fsS -o /dev/null http://127.0.0.1:5556/status ||
    { echo "the simulated home did not start:" >&2; docker logs "$n-home" >&2; exit 1; }
  env_file=()
  [ -z "${BENCH_ENV:-}" ] || env_file=(--env-file "$BENCH_ENV")
  docker run -d --name "$n-bridge" --network "$n" --ip "$p.10" --read-only --cap-drop ALL --user 10001:10001 \
    -v "$n-data:/data" -v "$n-certs:/certs:ro" -v "$state/token:/run/secrets/token:ro" \
    -e SSL_CERT_FILE=/certs/ca.pem -e TZ="${TZ:-UTC}" -e NETVUE_MDNS=0 -e NETVUE_CHECK_INTERVAL=1m \
    -e NETVUE_CAMERAS_FILE=/data/cameras.json -e NETVUE_API_TOKEN_FILE=/run/secrets/token \
    -e NETVUE_LISTEN=0.0.0.0:8765 -e NETVUE_RTSP_LISTEN=0.0.0.0:8554 "${fast_bridge[@]}" "${env_file[@]}" \
    "$image" serve --source "$p.10" >/dev/null
  web_line="  Web page       http://$p.10:8765/ from this machine only (BENCH_PUBLISH is empty)"
  if [ -n "$publish" ]; then
    forward "$n-web" "$publish" "$p.10:8765"
    web_line="  Web page       http://$publish/"
  fi
  ha_line=
  if [ -n "${BENCH_HA:-}" ]; then
    docker volume create "$n-ha" >/dev/null
    docker run -d --name "$n-ha" --network "$n" --ip "$p.30" --user 0 --cap-drop ALL -e TZ="${TZ:-UTC}" \
      -v "$n-ha:/config" -v "$(realpath "${BENCH_INTEGRATION:-custom_components}"):/config/custom_components:ro" \
      --entrypoint sh "$ha_image" -c '
        printf "frontend:\nconfig:\ngo2rtc:\nlogger:\n  default: warning\n" > /config/configuration.yaml
        exec python3 -m homeassistant -c /config' >/dev/null
    ha_line="
  Home Assistant http://$p.30:8123/ from this machine only"
    if [ -n "$publish" ]; then
      ha_publish=${BENCH_HA_PUBLISH:-127.0.0.1:18123}
      forward "$n-ha-web" "$ha_publish" "$p.30:8123"
      ha_line="
  Home Assistant http://$ha_publish/   (new: create its user, then add Netvue Bridge with http://$p.10:8765 and the token)"
    fi
  fi
  cat <<TEXT
Bench ready.
$web_line   (API token: $(cat "$state/token"))$ha_line
  Netvue account owner@example.com / owner-secret: garden, entry, chalet (relay only), garage (shared)
                 guest@example.com / guest-secret: garden (shared)
  Cameras        garden $p.21, entry $p.22, garage $p.23; reset cameras 1234567890123456 at $p.24 and 6543210987654321 at $p.25
  Wi-Fi          Home / home-password, Home-guests / guests-password
  Reset camera   show it the Wi-Fi QR code: scripts/bench.sh ctl /cameras/new/scan \$'Home\nhome-password\nfr\n'
  Faults         scripts/bench.sh ctl /cameras/garden/power/off   (docs/testing.md lists them)
TEXT
  ;;
scenario)
  out=$(realpath -m "${2:-bench-out}")
  mkdir -p "$out"
  package
  docker rm -f "$n-scenario" >/dev/null 2>&1 || true
  docker run --rm --name "$n-scenario" --network "$n" --shm-size 1g --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -e NODE_PATH=/node/node_modules -e SUBNET="$p" -e TOKEN="$(cat "$state/token")" -e TZ="${TZ:-UTC}" \
    -e REBOOT_SECONDS="$reboot" -e QUICK="${QUICK:-}" -e SHOTS="${SHOTS:-}" -e ONLY="${ONLY:-}" \
    -v "$node:/node:ro" -v "$PWD/tests/bench:/scenario:ro" -v "$out:/out" \
    "$playwright" node /scenario/scenario.mjs
  ;;
package) package ;;
versions)
  out=$(realpath -m "${2:?versions needs a directory}")
  shift 2
  mkdir -p "$out"
  rm -f "$out/.failed"
  package
  index=0
  running=0
  for tag in "$@"; do
    index=$((index + 1))
    (
      # Its own bench: name, subnet and state, nothing published.
      export BENCH_NAME="netvue-bench-$index" BENCH_SUBNET="172.31.$((230 + index))" BENCH_STATE="$state/versions/$tag"
      export BENCH_PUBLISH="" BENCH_HA=1 BENCH_FAST=1
      # Whatever fails, its bench does not stay behind.
      trap '"$0" down' EXIT
      if [ "$tag" = checkout ]; then
        "$0" up >/dev/null
      else
        rm -rf "$BENCH_STATE/integration"
        mkdir -p "$BENCH_STATE/integration"
        git archive "$tag" custom_components | tar -x -C "$BENCH_STATE/integration"
        BENCH_INTEGRATION="$BENCH_STATE/integration/custom_components" \
          "$0" up "${BENCH_REGISTRY:-ghcr.io/mtx26/netvue-bridge-go}:${tag#v}" >/dev/null
      fi
      "$0" scenario "$out/$tag" > "$out/$tag.log" 2>&1 || echo "$tag: steps failed, see $out/$tag/report.md"
      echo "== $tag done"
    ) || { echo "$tag: its bench did not start" >&2; touch "$out/.failed"; } &
    running=$((running + 1))
    if [ "$running" -ge "${BENCH_JOBS:-2}" ]; then
      wait -n || true
      running=$((running - 1))
    fi
  done
  wait
  docker run --rm --network none --user "$(id -u):$(id -g)" -v "$PWD/tests/bench:/scenario:ro" -v "$out:/out" \
    "$playwright" node /scenario/compare.mjs
  # A version whose bench did not start is missing from the comparison.
  if [ -e "$out/.failed" ]; then rm -f "$out/.failed"; exit 1; fi
  ;;
down) down ;;
status) docker exec "$n-home" curl -fsS http://127.0.0.1:5556/status ;;
ctl) docker exec "$n-home" curl -sS -X POST --data-binary "${3:-}" "http://127.0.0.1:5556$2" ;;
logs) docker logs --tail 100 "$n-home"; docker logs --tail 100 "$n-bridge" ;;
*) sed -n '2,33p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2 ;;
esac
