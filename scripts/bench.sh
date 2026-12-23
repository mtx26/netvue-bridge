#!/usr/bin/env bash
# Test bench (#177): the simulated home (fake Netvue cloud, relays and six
# cameras, tests/simulator/netvue-home) and the unmodified bridge image on an
# internal Docker network. The bridge has no way out of it: the cloud's names
# resolve to the fake, whose authority it trusts through SSL_CERT_FILE. Only
# its web page is published, through a forwarder. See docs/testing.md.
#
# Usage: scripts/bench.sh up [bridge image]   start afresh, earlier bench data deleted (builds the
#                                             image of this checkout by default)
#        scripts/bench.sh scenario [DIR]      run tests/bench/scenario.mjs on a bench just started with
#                                             BENCH_HA=1; screenshots and report.md in DIR (bench-out)
#        scripts/bench.sh versions DIR TAG... the scenario on several versions, each with the bridge image
#                                             and the integration of its tag (vX.Y.Z; "checkout" for this
#                                             checkout), then DIR/compare.html with their images side by side
#        scripts/bench.sh down                stop and delete everything, data included
#        scripts/bench.sh status              state of the cameras
#        scripts/bench.sh ctl PATH [BODY]     POST to the control API, e.g. ctl /cameras/garden/power/off
#        scripts/bench.sh logs                bridge and home logs
# Settings: BENCH_PUBLISH (127.0.0.1:18765), BENCH_SUBNET (172.31.251),
#   BENCH_HOME_IMAGE (an image with sh, ip, curl and an FFmpeg with libx264),
#   BENCH_SIZE (1920x1080), BENCH_VIDEO (a video file shown by the cameras),
#   BENCH_STATE (~/.local/state/netvue-bench), BENCH_ENV (a file of bridge settings),
#   TZ (UTC) for the bridge and the cameras' clock,
#   BENCH_HA=1 adds a Home Assistant with this checkout's integration, published on
#   BENCH_HA_PUBLISH (127.0.0.1:18123); BENCH_HA_IMAGE; BENCH_INTEGRATION (another custom_components
#   directory); BENCH_PLAYWRIGHT (the scenario's image); BENCH_REGISTRY (ghcr.io/mtx26/netvue-bridge-go).
# Needs Go and Docker. Run from the repository root.
set -euo pipefail
n=netvue-bench
p=${BENCH_SUBNET:-172.31.251}
publish=${BENCH_PUBLISH:-127.0.0.1:18765}
home_image=${BENCH_HOME_IMAGE:-ghcr.io/home-assistant/home-assistant:2026.12.2}
ha_image=${BENCH_HA_IMAGE:-ghcr.io/home-assistant/home-assistant:2026.12.2}
playwright=${BENCH_PLAYWRIGHT:-mcr.microsoft.com/playwright:v1.66.0-noble}
state=${BENCH_STATE:-${XDG_STATE_HOME:-$HOME/.local/state}/netvue-bench}

down() {
  docker rm -f "$n-scenario" "$n-ha-web" "$n-ha" "$n-web" "$n-bridge" "$n-home" >/dev/null 2>&1 || true
  docker volume rm "$n-data" "$n-certs" "$n-ha" >/dev/null 2>&1 || true
  docker network rm "$n" "$n-web" >/dev/null 2>&1 || true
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
  # Root with the one capability that gives the cameras their own addresses.
  docker run -d --name "$n-home" --network "$n" --ip "$p.2" \
    --network-alias api2.nvts.co --network-alias localweb.nvts.co \
    --user 0 --cap-drop ALL --cap-add NET_ADMIN -e TZ="${TZ:-UTC}" \
    -v "$state/netvue-home:/netvue-home:ro" -v "$n-certs:/certs" "${video[@]}" \
    --entrypoint sh "$home_image" -c "
      for i in 21 22 23 24 25; do ip addr add $p.\$i/24 dev eth0; done
      exec /netvue-home -lan $p.21,$p.22,$p.23,$p.24,$p.25 -relay-host $p.2 -broadcast $p.255:36868 \
        -certs /certs -ffmpeg \"\$(command -v ffmpeg)\" -size ${BENCH_SIZE:-1920x1080} ${BENCH_VIDEO:+-video /video}" >/dev/null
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
    -e NETVUE_LISTEN=0.0.0.0:8765 -e NETVUE_RTSP_LISTEN=0.0.0.0:8554 "${env_file[@]}" \
    "$image" serve --source "$p.10" >/dev/null
  docker run -d --name "$n-web" --network "$n-web" -p "$publish:8765" --cap-drop ALL --user 65534:65534 \
    -v "$state/netvue-home:/netvue-home:ro" busybox:1.37 /netvue-home forward 0.0.0.0:8765 "$p.10:8765" >/dev/null
  docker network connect "$n" "$n-web"
  ha_line=
  if [ -n "${BENCH_HA:-}" ]; then
    ha_publish=${BENCH_HA_PUBLISH:-127.0.0.1:18123}
    docker volume create "$n-ha" >/dev/null
    docker run -d --name "$n-ha" --network "$n" --ip "$p.30" --user 0 --cap-drop ALL -e TZ="${TZ:-UTC}" \
      -v "$n-ha:/config" -v "$(realpath "${BENCH_INTEGRATION:-custom_components}"):/config/custom_components:ro" \
      --entrypoint sh "$ha_image" -c '
        printf "frontend:\nconfig:\ngo2rtc:\nlogger:\n  default: warning\n" > /config/configuration.yaml
        exec python3 -m homeassistant -c /config' >/dev/null
    docker run -d --name "$n-ha-web" --network "$n-web" -p "$ha_publish:8123" --cap-drop ALL --user 65534:65534 \
      -v "$state/netvue-home:/netvue-home:ro" busybox:1.37 /netvue-home forward 0.0.0.0:8123 "$p.30:8123" >/dev/null
    docker network connect "$n" "$n-ha-web"
    ha_line="
  Home Assistant http://$ha_publish/   (new: create its user, then add Netvue Bridge with http://$p.10:8765 and the token)"
  fi
  cat <<TEXT
Bench ready.
  Web page       http://$publish/   (API token: $(cat "$state/token"))$ha_line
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
  # The Playwright package, fetched once: the scenario itself has no way out.
  docker volume inspect "$n-node" >/dev/null 2>&1 ||
    docker run --rm -v "$n-node:/node" -w /node "$playwright" npm install --no-audit --no-fund \
      "playwright@$(echo "$playwright" | sed 's/.*:v\([0-9.]*\).*/\1/')" >/dev/null
  docker rm -f "$n-scenario" >/dev/null 2>&1 || true
  docker run --rm --name "$n-scenario" --network "$n" --ipc host --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -e NODE_PATH=/node/node_modules -e BRIDGE="http://$p.10:8765" -e CONTROL="http://$p.2:5556" \
    -e HA="http://$p.30:8123" -e TOKEN="$(cat "$state/token")" -e TZ="${TZ:-UTC}" \
    -v "$n-node:/node:ro" -v "$PWD/tests/bench:/scenario:ro" -v "$out:/out" \
    "$playwright" node /scenario/scenario.mjs
  ;;
versions)
  out=$(realpath -m "${2:?versions needs a directory}")
  shift 2
  mkdir -p "$out"
  for tag in "$@"; do
    echo "== $tag"
    if [ "$tag" = checkout ]; then
      BENCH_HA=1 "$0" up >/dev/null
    else
      rm -rf "$state/integration/$tag"
      mkdir -p "$state/integration/$tag"
      git archive "$tag" custom_components | tar -x -C "$state/integration/$tag"
      BENCH_HA=1 BENCH_INTEGRATION="$state/integration/$tag/custom_components" \
        "$0" up "${BENCH_REGISTRY:-ghcr.io/mtx26/netvue-bridge-go}:${tag#v}" >/dev/null
    fi
    "$0" scenario "$out/$tag" > "$out/$tag.log" 2>&1 || echo "$tag: steps failed, see $out/$tag/report.md"
    "$0" down
  done
  docker run --rm --network none --user "$(id -u):$(id -g)" -v "$PWD/tests/bench:/scenario:ro" -v "$out:/out" \
    "$playwright" node /scenario/compare.mjs
  ;;
down) down ;;
status) docker exec "$n-home" curl -fsS http://127.0.0.1:5556/status ;;
ctl) docker exec "$n-home" curl -sS -X POST --data-binary "${3:-}" "http://127.0.0.1:5556$2" ;;
logs) docker logs --tail 100 "$n-home"; docker logs --tail 100 "$n-bridge" ;;
*) sed -n '2,27p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2 ;;
esac
