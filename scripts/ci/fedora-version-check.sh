#!/usr/bin/env bash
# fedora-version-check: is a newer Fedora released, with a bootc image for
# it? (spec: CI workflows > fedora-version-check.yml, D14, D67)
#
#   scripts/ci/fedora-version-check.sh           report only
#   scripts/ci/fedora-version-check.sh --apply   also edit FEDORA_MAJOR
#
# The newest *released* major comes from Bodhi (state=current), never from
# the registry's highest tag: quay.io also publishes rawhide under its
# future number (D14). That major's fedora-bootc tag must exist too.
# In GitHub Actions it writes to $GITHUB_OUTPUT: changed, pinned, newest,
# behind (how many majors the pin trails) and urgent (true at 2 or more).
set -euo pipefail

apply=false
[ "${1:-}" = --apply ] && apply=true
cf=${CONTAINERFILE:-Containerfile}
image=quay.io/fedora/fedora-bootc

pinned=$(sed -nE 's/^ARG FEDORA_MAJOR=([0-9]+)$/\1/p' "$cf")
[ -n "$pinned" ] || { echo "FEDORA_MAJOR not found in $cf" >&2; exit 1; }

releases=$(curl -fsSL --retry 3 --max-time 60 'https://bodhi.fedoraproject.org/releases/?state=current&rows_per_page=100' \
  | jq -r '[.releases[] | select(.id_prefix == "FEDORA" and (.name | test("^F[0-9]+$"))) | .version | tonumber] | unique | .[]')
[ -n "$releases" ] || { echo "Bodhi listed no current Fedora releases" >&2; exit 1; }
newest_released=$(tail -1 <<< "$releases")

tags=$(skopeo list-tags "docker://$image" | jq -r '.Tags[]')
# The newest released major that also has a bootc image; a release whose
# image isn't published yet waits for a later run.
newest=$pinned
for v in $releases; do
  grep -qx "$v" <<< "$tags" && [ "$v" -gt "$newest" ] && newest=$v
done

behind=$((newest_released - pinned))
urgent=false
[ "$behind" -ge 2 ] && urgent=true
echo "pinned $pinned; Bodhi's current releases: $(echo $releases); newest with a bootc image: $newest"
[ "$newest" -lt "$newest_released" ] && echo "Fedora $newest_released is released but $image:$newest_released isn't published yet"

changed=false
if [ "$newest" -gt "$pinned" ]; then
  changed=true
  echo "Fedora $newest available ($behind behind$($urgent && echo ', urgent'))"
  $apply && sed -i.bak -E "s/^ARG FEDORA_MAJOR=.*/ARG FEDORA_MAJOR=$newest/" "$cf" && rm -f "$cf.bak"
else
  echo "up to date"
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  printf 'changed=%s\npinned=%s\nnewest=%s\nbehind=%s\nurgent=%s\n' \
    "$changed" "$pinned" "$newest" "$behind" "$urgent" >> "$GITHUB_OUTPUT"
fi
