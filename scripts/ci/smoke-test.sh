#!/usr/bin/env bash
# Smoke test: run the image as a container and check its identity and key
# contents. Usage: smoke-test.sh <image>
set -euo pipefail
PODMAN=${PODMAN:-podman}   # CI sets PODMAN="sudo podman"
img=${1:?usage: smoke-test.sh <image>}

# The checks run inside the image; the script is fed on stdin.
$PODMAN run --rm -i --network=none --entrypoint /bin/bash "$img" -s <<'EOF'
set -uo pipefail
fail=0
check() { # check <description> <command...>
  local desc=$1; shift
  if "$@" >/dev/null 2>&1; then echo "ok   $desc"; else echo "FAIL $desc"; fail=1; fi
}
want() { sed -n "s/^$1 //p" /usr/share/gantry/toolchains.txt; }

. /usr/lib/os-release
check "IMAGE_ID=gantry"            test "$IMAGE_ID" = gantry
check "ID stays fedora"            test "$ID" = fedora
check "VERSION_ID kept"            test -n "${VERSION_ID:-}"
check "IMAGE_VERSION set"          test -n "${IMAGE_VERSION:-}"
check "packages"                   rpm -q caddy age git-core firewalld bootc
check "/usr/local is in the image" test ! -L /usr/local
check "go $(want go)"              test "$(go version 2>&1 | awk '{print $3}')" = "go$(want go)"
check "node $(want node)"          test "$(node --version 2>&1)" = "v$(want node)"
check "npm runs"                   npm --version
check "launch"                     launch version
check "host.toml shipped, valid"   launch validate /usr/share/gantry/host.toml
check "no experiments in image"    bash -c '! grep -q "^\[\[experiment\]\]" /usr/share/gantry/host.toml'
exit $fail
EOF
echo "smoke test: ok"
