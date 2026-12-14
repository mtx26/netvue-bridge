#!/bin/sh
# Starts the bridge with the app's options (/data/options.json, written by the
# Supervisor and checked against config.yaml's schema), as its own user.
set -eu
source=$(sed -n 's/.*"source": *"\([0-9.]*\)".*/\1/p' /data/options.json)
chown -R 10001:10001 /data
exec setpriv --reuid=10001 --regid=10001 --clear-groups \
  /netvue-bridge serve --source "$source"
