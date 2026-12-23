#!/bin/sh
# Starts the bridge with the app's options (/data/options.json, written by the
# Supervisor with every option of config.yaml, checked against its schema), as
# its own user. /tmp/netvue.env keeps them for the health check.
set -eu
options=/data/options.json
# A number or true/false, and a string without quote nor backslash, on one
# line or several.
value() { sed -n "s/.*\"$1\": *\([0-9a-z]*\).*/\1/p" $options; }
text() { sed -n "s/.*\"$1\": *\"\([^\"\\\\]*\)\".*/\1/p" $options; }
host=127.0.0.1
if [ "$(value listen_lan)" = true ]; then host=0.0.0.0; fi
{
  echo "export NETVUE_LISTEN=$host:8765 NETVUE_RTSP_LISTEN=$host:$(value rtsp_port)"
  if [ "$(value sub_stream)" = false ]; then echo "export NETVUE_SUB_STREAM=0"; fi
} > /tmp/netvue.env
if grep -q '"api_token": *"[^"]' $options; then
  token=$(text api_token)
  case $token in
    '' | *[!A-Za-z0-9._~+/=-]*) echo "api_token: letters, digits and ._~+/=- only" >&2; exit 1 ;;
  esac
  (umask 077 && printf '%s\n' "$token" > /tmp/api_token)
  chown 10001:10001 /tmp/api_token
  echo "export NETVUE_API_TOKEN_FILE=/tmp/api_token" >> /tmp/netvue.env
fi
# shellcheck source=/dev/null
. /tmp/netvue.env
chown -R 10001:10001 /data
# Once the bridge answers, Home Assistant offers it by itself; a failure is
# only logged, the bridge can still be added by hand.
# In a subshell: the container's init reaps it, not the bridge.
(/netvue-bridge announce &)
exec setpriv --reuid=10001 --regid=10001 --clear-groups \
  /netvue-bridge serve --source "$(text source)"
