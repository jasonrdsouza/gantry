#!/usr/bin/env bash
# Build fingerprint (spec: build.yml, "Don't reboot the box for nothing").
# Rebuilds aren't byte-reproducible, so compare what matters instead: the
# installed package set plus the image's inputs from the repo. host.toml
# enters as the image's own copy, which has [[experiment]] entries removed,
# so adding an experiment never changes the fingerprint.
# Usage: fingerprint.sh <image>   (run from the repo root)
set -euo pipefail
PODMAN=${PODMAN:-podman}   # CI sets PODMAN="sudo podman"
img=${1:?usage: fingerprint.sh <image>}
{
  echo "## packages"
  $PODMAN run --rm --network=none --entrypoint /bin/sh "$img" -c 'rpm -qa | sort'
  # Read from the built image, not the repo: the image's copy was written by
  # `launch host-config` in the Containerfile's builder stage, which drops
  # every [[experiment]] entry. The repo's host.toml (with experiments) is
  # deliberately not an input below.
  echo "## host config"
  $PODMAN run --rm --network=none --entrypoint /bin/cat "$img" /usr/share/gantry/host.toml
  echo "## inputs"
  git ls-files -z -- Containerfile .dockerignore files launch brand/gantry-mark.svg | sort -z | xargs -0 sha256sum
} | sha256sum | cut -d' ' -f1
