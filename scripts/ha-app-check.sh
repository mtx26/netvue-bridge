#!/usr/bin/env bash
# Home Assistant OS app (#17) with a simulated Supervisor: the app built from a
# bridge image as the Supervisor builds it, a root-owned /data holding
# options.json, the environment of config.yaml and --init, on an internal
# Docker network with a simulated camera. Checks that the bridge runs as its
# own user, publishes the camera and finds it again after a restart.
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
docker run --rm -v "$n-data:/data" busybox sh -c \
  "chown 0:0 /data && chmod 755 /data && echo '{\"source\": \"$host\"}' > /data/options.json"
docker run -d --rm --name "$n-camera" --network "$n" --ip $camera \
  -v "$work/netvue-sim:/netvue-sim:ro" busybox /netvue-sim -host $camera >/dev/null
app() {
  docker run -d --rm --init --name "$n-app" --network "$n" --ip $host \
    -e NETVUE_CAMERAS_FILE=/data/cameras.json -v "$n-data:/data" "$n-app" >/dev/null
  sleep 3
}
api() { docker run --rm --network "container:$n-app" curlimages/curl:latest -s "$@"; }
connected() {
  for _ in $(seq 30); do
    api http://127.0.0.1:8765/api/v1/status | grep -q '"health":{"state":"connected"' && return 0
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
docker stop "$n-app" >/dev/null
app
connected
echo "ok: bridge as uid 10001, camera connected, kept across a restart"
