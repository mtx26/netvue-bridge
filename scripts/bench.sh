#!/usr/bin/env bash
# Test bench (#177): the simulated home (fake Netvue cloud, relays and five
# cameras, tests/simulator/netvue-home) and the unmodified bridge image on an
# internal Docker network. The bridge has no way out of it: the cloud's names
# resolve to the fake, whose authority it trusts through SSL_CERT_FILE. Only
# its web page is published, through a forwarder. See docs/testing.md.
#
# Usage: scripts/bench.sh up [bridge image]   start afresh, earlier bench data deleted (builds the
#                                             image of this checkout by default)
#        scripts/bench.sh down                stop and delete everything, data included
#        scripts/bench.sh status              state of the cameras
#        scripts/bench.sh ctl PATH [BODY]     POST to the control API, e.g. ctl /cameras/garden/power/off
#        scripts/bench.sh logs                bridge and home logs
# Settings: BENCH_PUBLISH (127.0.0.1:18765), BENCH_SUBNET (172.31.251),
#   BENCH_HOME_IMAGE (an image with sh, ip, curl and an FFmpeg with libx264),
#   BENCH_SIZE (1920x1080), BENCH_VIDEO (a video file shown by the cameras),
#   BENCH_STATE (~/.local/state/netvue-bench), BENCH_ENV (a file of bridge settings),
#   TZ (UTC) for the bridge and the cameras' clock.
# Needs Go and Docker. Run from the repository root.
set -euo pipefail
n=netvue-bench
p=${BENCH_SUBNET:-172.31.251}
publish=${BENCH_PUBLISH:-127.0.0.1:18765}
home_image=${BENCH_HOME_IMAGE:-ghcr.io/home-assistant/home-assistant:2026.12.2}
state=${BENCH_STATE:-${XDG_STATE_HOME:-$HOME/.local/state}/netvue-bench}

down() {
  docker rm -f "$n-web" "$n-bridge" "$n-home" >/dev/null 2>&1 || true
  docker volume rm "$n-data" "$n-certs" >/dev/null 2>&1 || true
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
      for i in 21 22 23 24; do ip addr add $p.\$i/24 dev eth0; done
      exec /netvue-home -lan $p.21,$p.22,$p.23,$p.24 -relay-host $p.2 -broadcast $p.255:36868 \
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
  cat <<TEXT
Bench ready.
  Web page       http://$publish/   (API token: $(cat "$state/token"))
  Netvue account owner@example.com / owner-secret: garden, entry, chalet (relay only), garage (shared)
                 guest@example.com / guest-secret: garden (shared)
  Cameras        garden $p.21, entry $p.22, garage $p.23; reset camera 1234567890123456 at $p.24
  Wi-Fi          Home / home-password, Home-guests / guests-password
  Reset camera   show it the Wi-Fi QR code: scripts/bench.sh ctl /cameras/new/scan \$'Home\nhome-password\nfr\n'
  Faults         scripts/bench.sh ctl /cameras/garden/power/off   (docs/testing.md lists them)
TEXT
  ;;
down) down ;;
status) docker exec "$n-home" curl -fsS http://127.0.0.1:5556/status ;;
ctl) docker exec "$n-home" curl -sS -X POST --data-binary "${3:-}" "http://127.0.0.1:5556$2" ;;
logs) docker logs --tail 100 "$n-home"; docker logs --tail 100 "$n-bridge" ;;
*) sed -n '2,19p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2 ;;
esac
