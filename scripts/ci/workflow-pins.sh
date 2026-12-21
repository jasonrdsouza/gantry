#!/usr/bin/env bash
# What CI runs from outside this repo is pinned so it can't be swapped
# under us: a tag or branch can be moved by its owner, or by whoever takes
# over their account, to code that then runs with this repo's tokens and
# over its whole tree. Pins can't be moved. Two kinds (D92, D96):
#
#  1. Actions: every `uses:` is owner/repo[/path]@<40-hex commit SHA>,
#     ./local/path (this repo's own), or docker://image@sha256:<64 hex>.
#     Dependabot moves the SHAs (D68).
#  2. Container images: a workflow value that is an image reference
#     (`GITLEAKS_IMAGE: ...`, `image: ...`), and a literal image in a
#     `docker`/`podman` `run` or `pull`, in a workflow or scripts/ci, carries
#     @sha256:<64 hex>. pins-check reminds when a newer one ships (D70).
#     Exempt: gantry's own image (ghcr.io/jasonrdsouza/), whose tags are the
#     point and whose signature the box verifies (D40). The Containerfile's
#     Fedora base isn't checked either: its tag is followed on purpose, so
#     the daily build picks up Fedora's updates.
#
# Usage: workflow-pins.sh [files...] (default: .github/workflows, scripts/ci)
set -euo pipefail
cd "$(dirname "$0")/../.."

shopt -s nullglob
if [ $# -eq 0 ]; then
  set -- .github/workflows/*.yml .github/workflows/*.yaml scripts/ci/*.sh
fi

own='ghcr.io/jasonrdsouza/'
# An image reference: a registry host with a dot, a path, then an optional
# :tag and @digest.
img='[a-z0-9][a-z0-9.-]*\.[a-z]{2,}(:[0-9]+)?/[a-z0-9._/-]+(:[A-Za-z0-9._-]+)?(@sha256:[0-9a-f]{64})?'

bad=0
flag() { echo "::error file=$1,line=$2::$3"; bad=1; }
nfiles=0
for f in "$@"; do
  nfiles=$((nfiles + 1))
  case "$f" in
    *.yml|*.yaml)
      # 1. Actions: a `uses:` key (as a list item or not), quoted or not; a
      # comment after it (the version) is fine. "uses:" inside other text
      # isn't a key.
      while IFS=: read -r line ref; do
        case "$ref" in
          ./*) continue ;;
          docker://*@sha256:*) [[ $ref =~ @sha256:[0-9a-f]{64}$ ]] && continue ;;
          *@*) [[ $ref =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$ ]] && continue ;;
        esac
        flag "$f" "$line" "action not pinned to a full commit SHA: $ref (use owner/repo@<sha> # vX.Y.Z, see D92)"
      done < <(grep -nE '^[[:space:]]*(-[[:space:]]+)?uses:' "$f" |
        sed -E 's/^([0-9]+):[[:space:]]*(-[[:space:]]+)?uses:[[:space:]]*["'\'']?([^"'\''[:space:]#]+).*/\1:\3/')

      # 2a. A YAML value that is, in full, an image reference.
      while IFS=: read -r line ref; do
        [[ $ref == "$own"* || $ref == *@sha256:* ]] && continue
        flag "$f" "$line" "container image not pinned by digest: $ref (use image:tag@sha256:<digest>, see D96)"
      done < <(grep -nE "^[[:space:]]*(-[[:space:]]+)?[A-Za-z_][A-Za-z0-9_-]*:[[:space:]]+[\"']?${img}[\"']?[[:space:]]*(#.*)?\$" "$f" |
        grep -vE '^[0-9]+:[[:space:]]*(-[[:space:]]+)?uses:' |
        sed -E "s/^([0-9]+):[^:]*:[[:space:]]+[\"']?([^\"'[:space:]#]+).*/\1:\2/")
      ;;
  esac
  # 2b. A literal image run or pulled by docker or podman (a $variable is
  # checked where it's set, by 2a).
  while IFS=: read -r line text; do
    for ref in $(grep -oE "(^|[[:space:]\"'])$img" <<< "$text" | tr -d " \t\"'"); do
      [[ $ref == "$own"* || $ref == *@sha256:* ]] && continue
      flag "$f" "$line" "container image not pinned by digest: $ref (use image:tag@sha256:<digest>, see D96)"
    done
  done < <(grep -nE '(docker|podman)[[:space:]]+(container[[:space:]]+)?(run|pull)[[:space:]]' "$f" | grep -vE '^[0-9]+:[[:space:]]*#')
done

if [ "$bad" = 0 ]; then
  echo "workflow-pins: every action and container image in $nfiles file(s) is pinned"
fi
exit "$bad"
