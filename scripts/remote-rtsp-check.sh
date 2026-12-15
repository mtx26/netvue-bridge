#!/usr/bin/env bash
# Reader on another host (#13, #14, #18): a simulated camera, the bridge image
# and FFmpeg readers, each in its own container on an internal Docker network
# (no host port, no outside access). Checks the API token and the RTSP
# credentials, then reads the HD and SD streams, and the HD stream as the
# read-only user, with FFmpeg and with go2rtc, which asks for the backchannel.
#
# Usage: scripts/remote-rtsp-check.sh [bridge image] [reader image with ffmpeg] [go2rtc image]
# Needs Go (to build the simulator) and Docker. Run from the repository root.
set -euo pipefail
image=${1:-netvue-bridge:local}
reader=${2:-ghcr.io/home-assistant/home-assistant:2026.12.2}
go2rtc=${3:-alexxit/go2rtc:1.10.0}
n=netvue-remote-rtsp-$$
work=$(mktemp -d)
cleanup() {
  docker stop "$n-bridge" "$n-camera" "$n-go2rtc" >/dev/null 2>&1 || true
  docker network remove "$n" >/dev/null 2>&1 || true
  rm -f "$work/token" "$work/netvue-sim"
  rmdir "$work"
}
trap cleanup EXIT

CGO_ENABLED=0 go build -trimpath -o "$work/netvue-sim" ./tests/simulator/netvue-sim
head -c 24 /dev/urandom | base64 | tr -d '/+=' > "$work/token"
chmod 644 "$work/token"
derive() {
  printf '%s' "$1" | openssl dgst -sha256 -hmac "$(tr -d '[:space:]' < "$work/token")" | awk '{print substr($NF, 1, 32)}'
}
password=$(derive 'netvue-bridge rtsp')
view=$(derive 'netvue-bridge rtsp view')

docker network create --internal --subnet 172.31.214.0/24 "$n" >/dev/null
camera=172.31.214.10 bridge=172.31.214.20
docker run -d --rm --name "$n-camera" --network "$n" --ip $camera \
  -v "$work/netvue-sim:/netvue-sim:ro" busybox /netvue-sim -host $camera -audio >/dev/null
docker run -d --rm --name "$n-bridge" --network "$n" --ip $bridge \
  -v "$work/token:/run/secrets/api:ro" -e NETVUE_API_TOKEN_FILE=/run/secrets/api \
  --tmpfs /data:uid=10001 "$image" \
  serve --source $bridge --listen 0.0.0.0:8765 --rtsp-listen 0.0.0.0:8554 >/dev/null
sleep 3

api() { docker run --rm --network "$n" curlimages/curl:latest -s -o /dev/null -w '%{http_code}' "$@"; }
[ "$(api http://$bridge:8765/api/v1/status)" = 401 ] || { echo "API without token: not 401" >&2; exit 1; }
[ "$(api -H "Authorization: Bearer $(cat "$work/token")" -H 'Content-Type: application/json' \
  -d "{\"host\":\"$camera\",\"stream_name\":\"front\"}" http://$bridge:8765/api/v1/cameras)" = 202 ] ||
  { echo "camera not added" >&2; exit 1; }
sleep 12

probe() {
  docker run --rm --network "$n" --entrypoint ffprobe "$reader" -v error -rtsp_transport tcp \
    -show_entries stream=codec_name -of csv=p=0 "$1" 2>&1 | tr '\n' ' '
}
for url in "rtsp://$bridge:8554/front" "rtsp://netvue:wrong@$bridge:8554/front"; do
  case "$(probe "$url")" in *401*) ;; *) echo "read without valid credentials: $url" >&2; exit 1 ;; esac
done
hd=$(probe "rtsp://netvue:$password@$bridge:8554/front")
sd=$(probe "rtsp://netvue:$password@$bridge:8554/front_sd")
[ "$hd" = "h264 aac " ] || { echo "HD: $hd" >&2; exit 1; }
[ "$sd" = "h264 " ] || { echo "SD: $sd" >&2; exit 1; }
viewed=$(probe "rtsp://netvue-view:$view@$bridge:8554/front")
[ "$viewed" = "h264 aac " ] || { echo "HD as netvue-view: $viewed" >&2; exit 1; }
case "$(probe "rtsp://netvue-view:$password@$bridge:8554/front")" in *401*) ;; *) echo "netvue-view read with netvue's password" >&2; exit 1 ;; esac

# go2rtc asks for the backchannel: the read-only user still reads, without it.
docker run -d --rm --name "$n-go2rtc" --network "$n" "$go2rtc"   go2rtc -c "{streams: {front: 'rtsp://netvue-view:$view@$bridge:8554/front'}}" >/dev/null
sleep 3
bytes=$(docker run --rm --network "$n" curlimages/curl:latest -s --max-time 6 -o /dev/null -w '%{size_download}'   "http://$n-go2rtc:1984/api/stream.mp4?src=front" || true)
[ "${bytes:-0}" -gt 1000 ] || { echo "go2rtc as netvue-view: $bytes bytes" >&2; exit 1; }
echo "ok: 401 without or with wrong credentials; HD h264+aac and SD h264 read with them; HD read as netvue-view by FFmpeg and go2rtc"
