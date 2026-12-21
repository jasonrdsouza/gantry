#!/usr/bin/env bash
# Run the tests of every Go experiment in this repo (experiments/*/go.mod)
# inside the image just built, so with exactly the Go the box builds them
# with (D94). An experiment's launch.toml build only compiles, and the
# image's own build tests only launch/, so without this the status page's
# tests never ran in CI, even on the Dependabot PRs that bump its modules.
# The repo is mounted read-only, with brand/ beside the experiments for
# their brand-copy tests; nothing here changes the image or its
# fingerprint.
# Usage: experiment-tests.sh <image>   (run from the repo root)
set -euo pipefail
PODMAN=${PODMAN:-podman}   # CI sets PODMAN="sudo podman"
img=${1:?usage: experiment-tests.sh <image>}

shopt -s nullglob
mods=(experiments/*/go.mod)
if [ ${#mods[@]} -eq 0 ]; then
  echo "experiment-tests: no Go experiments"
  exit 0
fi
fail=0
for mod in "${mods[@]}"; do
  dir=$(dirname "$mod")
  echo "== $dir"
  if ! $PODMAN run --rm -v "$PWD:/repo:ro,Z" -w "/repo/$dir" \
      -e GOCACHE=/tmp/gocache -e GOMODCACHE=/tmp/gomod -e GOFLAGS=-mod=readonly \
      -e GOTOOLCHAIN=local -e CGO_ENABLED=0 \
      --entrypoint /bin/sh "$img" -c 'go version && go vet ./... && go test ./...'; then
    echo "::error file=$mod::$dir: go vet or go test failed"
    fail=1
  fi
done
exit "$fail"
