#!/usr/bin/env bash
# Smoke test: run the image as a container and check its identity and key
# contents. Usage: smoke-test.sh <image>
set -euo pipefail
PODMAN=${PODMAN:-podman}   # CI sets PODMAN="sudo podman"
img=${1:?usage: smoke-test.sh <image>}
$PODMAN run --rm --network=none --entrypoint /bin/bash "$img" -euo pipefail -c '
  . /usr/lib/os-release
  check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; exit 1; fi; }
  check "IMAGE_ID=gantry"            "[ \"$IMAGE_ID\" = gantry ]"
  check "ID stays fedora"            "[ \"$ID\" = fedora ] && [ -n \"$VERSION_ID\" ]"
  check "IMAGE_VERSION set"          "[ -n \"${IMAGE_VERSION:-}\" ]"
  check "packages"                   "rpm -q caddy age git-core firewalld bootc >/dev/null"
  check "/usr/local is in the image" "[ ! -L /usr/local ] && [ -x /usr/local/go/bin/go ]"
  check "go"                         "go version | grep -q \"go$(sed -n \"s/^go //p\" /usr/share/gantry/toolchains.txt) \""
  check "node"                       "[ \"$(node --version)\" = \"v$(sed -n \"s/^node //p\" /usr/share/gantry/toolchains.txt)\" ]"
  check "launch"                     "launch version >/dev/null"
  check "host.toml shipped, valid"   "launch validate /usr/share/gantry/host.toml >/dev/null"
  check "no experiments in image"    "! grep -q \"^\[\[experiment\]\]\" /usr/share/gantry/host.toml"
'
echo "smoke test: ok"
