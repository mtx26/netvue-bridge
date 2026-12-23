#!/usr/bin/env bash
# Backup and isolated restore of the bridge (#22), from the public Compose
# example only: the bridge runs with the example's user, read-only root,
# dropped capabilities and /data volume, on an internal Docker network with two
# simulated cameras (the example's host network is replaced by that network).
# Its data (cameras.json, admin.json) is archived as docs/installation.md says,
# the container and volume are removed, the archive restored into a new volume,
# and a new bridge must find the same cameras, names and administrator, with no
# duplicate, and save its changes again.
#
# Usage: scripts/restore-check.sh [bridge image]
# Needs Go (to build the simulator) and Docker. Run from the repository root.
set -euo pipefail
image=${1:-netvue-bridge:local}
n=netvue-restore-$$
work=$(mktemp -d)
cleanup() {
  docker stop "$n-bridge" "$n-front" "$n-garden" >/dev/null 2>&1 || true
  docker network remove "$n" >/dev/null 2>&1 || true
  docker volume rm "$n-data" "$n-restored" >/dev/null 2>&1 || true
  rm -f "$work/netvue-sim" "$work/backup.tar" "$work/before.json" "$work/after.json"
  rmdir "$work"
}
trap cleanup EXIT
fail() { echo "$*" >&2; exit 1; }

# The public example must render with only the documented variables.
NETVUE_SOURCE=192.0.2.10 NETVUE_BRIDGE_IMAGE="$image" \
  docker compose -f deployment/compose.yaml config --format json > "$work/before.json"
python3 - "$work/before.json" <<'EOF'
import json, sys
service = json.load(open(sys.argv[1]))["services"]["netvue-bridge"]
assert service["user"] == "10001:10001" and service["read_only"] and service["cap_drop"] == ["ALL"]
assert service["environment"]["NETVUE_CAMERAS_FILE"] == "/data/cameras.json"
assert any(v["target"] == "/data" and v["source"] == "netvue-bridge-data" for v in service["volumes"])
EOF

CGO_ENABLED=0 go build -trimpath -o "$work/netvue-sim" ./tests/simulator/netvue-sim
docker network create --internal --subnet 172.31.218.0/24 "$n" >/dev/null
front=172.31.218.10 garden=172.31.218.11 host=172.31.218.20
for camera in front:$front garden:$garden; do
  docker run -d --rm --name "$n-${camera%%:*}" --network "$n" --ip "${camera#*:}" \
    -v "$work/netvue-sim:/netvue-sim:ro" busybox /netvue-sim -host "${camera#*:}" >/dev/null
done
bridge() {
  docker run -d --rm --name "$n-bridge" --network "$n" --ip $host \
    --user 10001:10001 --read-only --cap-drop ALL \
    -e NETVUE_CAMERAS_FILE=/data/cameras.json -v "$1:/data" \
    "$image" serve --source $host >/dev/null
  for _ in $(seq 30); do api -o /dev/null http://127.0.0.1:8765/api/v1/status && return 0; sleep 1; done
  fail "bridge not up"
}
api() { docker run --rm --network "container:$n-bridge" curlimages/curl:latest -sf "$@"; }
connected() {
  for _ in $(seq 30); do
    [ "$(api http://127.0.0.1:8765/api/v1/status | python3 -c 'import json, sys; print(sum(c["state"] == "live" for c in json.load(sys.stdin)["cameras"]))' 2>/dev/null)" = 2 ] && return 0
    sleep 1
  done
  fail "cameras not connected"
}
cameras() {
  api http://127.0.0.1:8765/api/v1/status | python3 -c '
import json, sys
status = json.load(sys.stdin)
# The identity too: Home Assistant follows a restored bridge without sending it its cameras.
print(json.dumps([status["instance_id"], sorted((c["host"], c["stream_name"], c["quality"], c.get("name", ""))
                                                for c in status["cameras"])]))'
}

docker volume create "$n-data" >/dev/null
docker run --rm -v "$n-data:/data" busybox chown 10001:10001 /data
bridge "$n-data"
api -o /dev/null -H 'Content-Type: application/json' \
  -d "{\"host\":\"$front\",\"stream_name\":\"front\",\"name\":\"Front door\"}" http://127.0.0.1:8765/api/v1/cameras
api -o /dev/null -H 'Content-Type: application/json' \
  -d "{\"host\":\"$garden\",\"stream_name\":\"garden\",\"quality\":\"sd\"}" http://127.0.0.1:8765/api/v1/cameras
api -o /dev/null -H 'Content-Type: application/json' -d '{"password":"restore check pass"}' \
  http://127.0.0.1:8765/ui/setup
connected
cameras > "$work/before.json"

# Backup as documented: stop the bridge, archive the volume, then lose it all.
docker stop "$n-bridge" >/dev/null
docker run --rm -v "$n-data:/data:ro" -v "$work:/backup" busybox tar -C /data -cf /backup/backup.tar .
tar -tf "$work/backup.tar" | grep -q cameras.json || fail "empty backup"
docker volume rm "$n-data" >/dev/null
docker volume create "$n-restored" >/dev/null
docker run --rm -v "$n-restored:/data" -v "$work:/backup:ro" busybox tar -C /data -xpf /backup/backup.tar

bridge "$n-restored"
connected
cameras > "$work/after.json"
cmp -s "$work/before.json" "$work/after.json" || fail "cameras differ: $(cat "$work/before.json") / $(cat "$work/after.json")"
api -o /dev/null -H 'Content-Type: application/json' -d '{"password":"restore check pass"}' \
  http://127.0.0.1:8765/ui/login || fail "administrator not restored"
[ "$(api -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -d '{"password":"restore check pass"}' \
  http://127.0.0.1:8765/ui/setup || true)" = 409 ] || fail "setup offered again after the restore"
# The restored volume takes changes again: a camera removed then read back.
api -o /dev/null -X DELETE "http://127.0.0.1:8765/api/v1/cameras/$garden"
saved=$(docker run --rm -v "$n-restored:/data:ro" busybox cat /data/cameras.json)
case $saved in *"$front"*) ;; *) fail "cameras.json lost after the restore" ;; esac
case $saved in *"$garden"*) fail "change not saved after the restore" ;; esac
echo "ok: public example, backup, isolated restore: $(cat "$work/after.json"), administrator kept"
