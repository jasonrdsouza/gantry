#!/usr/bin/env bash
# cleanup: prune old versions of the image package on GHCR (spec: CI
# workflows > cleanup.yml, D68).
#
#   scripts/ci/cleanup.sh [--delete] [versions.json]
#
# Without --delete it only prints the plan. versions.json is the GitHub
# Packages API's version list (fetched with `gh api` when not given).
# Rules, with "old" meaning created more than KEEP_DAYS (30) ago:
#   - the throwaway :sigtest image (D41) goes, always;
#   - old untagged versions go;
#   - old tagged images go too, except the newest KEEP_TAGGED (10) tagged
#     images and any tagged stable or with a bare Fedora major (45: the
#     escape hatch), so a rollback target always exists;
#   - a signature (sha256-<digest>.sig) goes exactly when the image it
#     signs is gone or going, and is kept otherwise.
set -euo pipefail

delete=false
[ "${1:-}" = --delete ] && { delete=true; shift; }
owner=${OWNER:-jasonrdsouza}
pkg=${PACKAGE:-gantry}
keep_days=${KEEP_DAYS:-30}
keep_tagged=${KEEP_TAGGED:-10}
now=${NOW:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}

if [ -n "${1:-}" ]; then versions=$(cat "$1")
else versions=$(gh api --paginate "/users/$owner/packages/container/$pkg/versions" | jq -s 'add'); fi

plan=$(jq -r --arg now "$now" --argjson days "$keep_days" --argjson keep "$keep_tagged" '
  def tags: .metadata.container.tags;
  def is_sig: any(tags[]; test("^sha256-[0-9a-f]{64}\\.sig$"));
  def old: (($now | fromdateiso8601) - (.created_at | fromdateiso8601)) > ($days * 86400);
  def pinned: any(tags[]; . == "stable" or test("^[0-9]+$"));
  (map(select(is_sig | not))) as $images
  | ($images | map(select((tags | length > 0) and (any(tags[]; . == "sigtest") | not)))
     | sort_by(.created_at) | reverse | .[:$keep] | map(.id)) as $newest
  | ($images | map(
      if any(tags[]; . == "sigtest") then . + {go: true, why: "sigtest (throwaway)"}
      elif (tags | length) == 0 then . + {go: old, why: "untagged"}
      elif pinned then . + {go: false, why: "pinned tag"}
      elif (.id as $id | $newest | any(.[]; . == $id)) then . + {go: false, why: "newest \($keep) tagged"}
      else . + {go: old, why: "tagged"} end)) as $judged
  | ($judged | map(select(.go | not) | .name)) as $kept
  | $judged + (map(select(is_sig)) | map(
      (tags[0] | sub("^sha256-"; "sha256:") | sub("\\.sig$"; "")) as $d
      | . + {go: ($kept | any(.[]; . == $d) | not), why: "signature of \($d[7:19])"}))
  | .[] | [(if .go then "delete" else "keep" end), (.id | tostring), .created_at[:10],
           (if (tags | length) > 0 then (tags | join(",")) else "-" end), .why] | @tsv
' <<< "$versions")

printf '%s\n' "$plan" | sort -k1,1 -k3,3 | column -t -s $'\t'
n=$(grep -c '^delete' <<< "$plan" || true)
echo "plan: delete $n of $(wc -l <<< "$plan" | tr -d ' ') versions ($($delete && echo deleting || echo 'dry run'))"
if $delete; then
  grep '^delete' <<< "$plan" | cut -f2 | while read -r id; do
    gh api -X DELETE "/users/$owner/packages/container/$pkg/versions/$id" >/dev/null
  done
  echo "deleted $n"
fi
