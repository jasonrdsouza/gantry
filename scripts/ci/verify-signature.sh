#!/usr/bin/env bash
# Check an image against the box's own signature policy: the policy.json
# and registries.d the image ships, with keyPath pointed at the repo's copy
# of the public key. This is what bootc enforces on the box.
#
#   verify-signature.sh accept <ref>   must pass cosign and the box policy
#   verify-signature.sh reject <ref>   the box policy must refuse it
#
# Run from the repo root.
set -euo pipefail
mode=${1:?accept|reject}
ref=${2:?image ref}
pub=files/usr/share/gantry/cosign.pub
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

jq --arg k "$PWD/$pub" '(.transports.docker["ghcr.io/jasonrdsouza/gantry"][0].keyPath) = $k' \
  files/usr/share/containers/policy.json > "$tmp/policy.json"
mkdir "$tmp/registries.d"
cp files/usr/share/containers/registries.d/gantry.yaml "$tmp/registries.d/"
# Anonymous, like the box: the image is public and the box has no registry
# credentials (spec: GHCR setup). It also keeps skopeo away from the root-
# owned auth file that `sudo podman login` leaves in CI.
pull() { skopeo --policy "$tmp/policy.json" --registries.d "$tmp/registries.d" copy --quiet --src-no-creds "docker://$ref" "dir:$tmp/image"; }

case $mode in
  accept)
    cosign verify --key "$pub" --new-bundle-format=false "$ref" > /dev/null
    echo "ok   cosign: $ref is signed by $pub"
    pull
    echo "ok   box policy accepts $ref" ;;
  reject)
    if pull 2> "$tmp/err"; then
      echo "FAIL box policy accepted $ref, which isn't signed by the key"; exit 1
    fi
    echo "ok   box policy rejects $ref: $(tail -1 "$tmp/err" | cut -c1-200)" ;;
  *) echo "usage: verify-signature.sh accept|reject <ref>" >&2; exit 2 ;;
esac
