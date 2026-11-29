#!/usr/bin/env bash
# Image checks (spec: State and secrets). Fails if the image carries secrets
# or any /var content beyond empty directories. Usage: check-image.sh <image>
set -euo pipefail
PODMAN=${PODMAN:-podman}   # CI sets PODMAN="sudo podman"
img=${1:?usage: check-image.sh <image>}
run() { $PODMAN run --rm --network=none --entrypoint /bin/sh "$img" -c "$1"; }

fail=0
if run 'test -e /etc/gantry/secrets'; then
  echo "FAIL: /etc/gantry/secrets exists in the image (secrets must only be placed on the host)"
  fail=1
fi

# /var: only directories may ship; tmpfiles.d creates the rest on the host.
# The filesystem package's /var/run and /var/lock compatibility symlinks
# into /run are the only exceptions.
var_content=$(run 'find /var -mindepth 1 ! -type d ! -path /var/run ! -path /var/lock -print')
if [ -n "$var_content" ]; then
  echo "FAIL: /var holds content beyond empty directories:"
  echo "$var_content" | sed 's/^/  /' | head -50
  fail=1
fi

[ "$fail" -eq 0 ] && echo "image checks: ok (no secrets dir, /var holds only directories)"
exit "$fail"
