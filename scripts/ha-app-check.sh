#!/usr/bin/env bash
# Home Assistant OS app (#17) with a simulated Supervisor: the app built from a
# bridge image as the Supervisor builds it, a root-owned /data holding
# options.json, the environment of config.yaml and --init, on an internal
# Docker network with a simulated camera. Checks that the bridge runs as its
# own user, publishes the camera and finds it again after a restart, then with
# the other options: RTSP port, no substream, LAN and token.
#
# Usage: scripts/ha-app-check.sh [bridge image]
# Needs Go (to build the simulator) and Docker. Run from the repository root.
set -euo pipefail
image=${1:-netvue-bridge:local}
n=netvue-ha-app-$$
work=$(mktemp -d)
base=ghcr.io/mtx26/netvue-bridge-go:check-$$
cleanup() {
  docker stop "$n-app" "$n-camera" >/dev/null 2>&1 || true
  docker network remove "$n" >/dev/null 2>&1 || true
  docker volume rm "$n-data" >/dev/null 2>&1 || true
  docker image rm "$base" "$n-app" >/dev/null 2>&1 || true
  rm -f "$work/netvue-sim"
  rmdir "$work"
}
trap cleanup EXIT

CGO_ENABLED=0 go build -trimpath -o "$work/netvue-sim" ./tests/simulator/netvue-sim
docker tag "$image" "$base"
docker build -q --pull=false --build-arg "BUILD_VERSION=check-$$" -t "$n-app" \
  deployment/home-assistant-app/netvue_bridge >/dev/null
docker network create --internal --subnet 172.31.217.0/24 "$n" >/dev/null
camera=172.31.217.10 host=172.31.217.20
docker volume create "$n-data" >/dev/null
# The Supervisor writes every option, with the defaults of config.yaml.
options() {
  docker run --rm -v "$n-data:/data" busybox sh -c \
    "chown 0:0 /data && chmod 755 /data && echo '$1' > /data/options.json"
}
options "{\"source\": \"$host\", \"rtsp_port\": 8554, \"sub_stream\": true, \"listen_lan\": false}"
docker run -d --rm --name "$n-camera" --network "$n" --ip $camera \
  -v "$work/netvue-sim:/netvue-sim:ro" busybox /netvue-sim -host $camera >/dev/null
app() {
  docker run -d --rm --init --name "$n-app" --network "$n" --ip $host \
    -e NETVUE_CAMERAS_FILE=/data/cameras.json -v "$n-data:/data" "$n-app" >/dev/null
  sleep 3
}
# The image's health check, with the addresses and token of the options.
healthy() {
  for _ in $(seq 30); do
    [ "$(docker container inspect -f '{{.State.Health.Status}}' "$n-app")" = healthy ] && return 0
    sleep 1
  done
  echo "app unhealthy" >&2; return 1
}
# A container started with --rm is removed after `docker stop` returns.
stop() {
  docker stop "$n-app" >/dev/null
  for _ in $(seq 30); do
    docker container inspect "$n-app" >/dev/null 2>&1 || return 0
    sleep 1
  done
  echo "app not removed after its stop" >&2; return 1
}
api() { docker run --rm --network "container:$n-app" curlimages/curl:latest -s "$@"; }
status=http://127.0.0.1:8765/api/v1/status
connected() {
  for _ in $(seq 30); do
    [ "$(api "$@" $status | python3 -c 'import json, sys; print(sum(c["state"] == "live" for c in json.load(sys.stdin)["cameras"]))' 2>/dev/null)" = 1 ] && return 0
    sleep 1
  done
  echo "camera not connected" >&2; return 1
}

app
users=$(docker top "$n-app" -eo pid,uid,comm | awk 'NR > 1 && $3 == "netvue-bridge" {print $2}')
[ "$users" = 10001 ] || { echo "bridge user: $users" >&2; exit 1; }
[ "$(api -o /dev/null -w '%{http_code}' -d "{\"host\":\"$camera\",\"stream_name\":\"garden\"}" \
  http://127.0.0.1:8765/api/v1/cameras)" = 202 ] || { echo "camera not added" >&2; exit 1; }
connected
healthy
stop
app
connected

token=app-check-token-0123456789
stop
options "{\"source\": \"$host\", \"rtsp_port\": 9554, \"sub_stream\": false, \"listen_lan\": true, \"api_token\": \"$token\"}"
app
[ "$(api -o /dev/null -w '%{http_code}' $status)" = 401 ] || { echo "API without the token" >&2; exit 1; }
connected -H "Authorization: Bearer $token"
# From another machine of the network: the API and the RTSP port on the LAN.
lan=$(docker run --rm --network "$n" curlimages/curl:latest -s -H "Authorization: Bearer $token" \
  "http://$host:8765/api/v1/status")
case $lan in *'"rtsp_port":9554'*'"rtsp_url":"rtsp://127.0.0.1:9554/garden"'*) ;;
  *) echo "status from the LAN: $lan" >&2; exit 1 ;; esac
case $lan in *'"sub_stream"'*) echo "substream still on: $lan" >&2; exit 1 ;; esac
[ "$(docker run --rm --network "$n" curlimages/curl:latest -s -o /dev/null -w '%{http_code}' \
  -X OPTIONS "rtsp://$host:9554/garden")" = 200 ] || { echo "RTSP not on the LAN at 9554" >&2; exit 1; }
healthy
echo "ok: bridge as uid 10001, camera connected, kept across a restart; options: RTSP 9554, no substream, LAN, token, healthy"
