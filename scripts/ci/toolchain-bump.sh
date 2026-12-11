#!/usr/bin/env bash
# toolchain-bump: find the newest Go 1.x and the newest Node release in the
# pinned NODE_MAJOR line, and move the Containerfile's version block to
# them (spec: CI workflows > toolchain-bump.yml, D66).
#
#   scripts/ci/toolchain-bump.sh           report only (safe anywhere)
#   scripts/ci/toolchain-bump.sh --apply   also edit the Containerfile
#
# Only the ARG lines in the version block change. Checksums come from the
# publishers' own release metadata (go.dev's JSON, nodejs.org's
# SHASUMS256.txt); the build verifies each tarball against them.
# In GitHub Actions it writes its results to $GITHUB_OUTPUT: changed, title,
# branch, body, and node_eol (a reminder line, empty unless the Node line
# ends within 90 days).
set -euo pipefail

apply=false
[ "${1:-}" = --apply ] && apply=true
cf=${CONTAINERFILE:-Containerfile}
today=${TODAY:-$(date -u +%F)}

arg() { sed -nE "s/^ARG $1=(.*)$/\1/p" "$cf"; }
set_arg() { sed -i.bak -E "s|^ARG $1=.*$|ARG $1=$2|" "$cf" && rm -f "$cf.bak"; }
# newer A B: A is a strictly higher version than B.
newer() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$1" ]; }
fetch() { curl -fsSL --retry 3 --max-time 60 "$@"; }

go_cur=$(arg GO_VERSION)
node_major=$(arg NODE_MAJOR)
node_cur=$(arg NODE_VERSION)
[ -n "$go_cur" ] && [ -n "$node_major" ] && [ -n "$node_cur" ] || { echo "version block not found in $cf" >&2; exit 1; }

# Go: the newest stable release, and its linux-amd64 tarball's checksum.
go_json=$(fetch 'https://go.dev/dl/?mode=json')
go_new=$(jq -r '[.[] | select(.stable)][0].version | ltrimstr("go")' <<< "$go_json")
go_sha=$(jq -r --arg f "go$go_new.linux-amd64.tar.gz" '.[].files[] | select(.filename == $f) | .sha256' <<< "$go_json")

# Node: the newest release within the pinned major.
node_new=$(fetch https://nodejs.org/dist/index.json \
  | jq -r --arg p "v$node_major." '[.[] | select(.version | startswith($p))][0].version | ltrimstr("v")')
node_sha=""
if newer "$node_new" "$node_cur"; then
  node_sha=$(fetch "https://nodejs.org/dist/v$node_new/SHASUMS256.txt" \
    | awk -v f="node-v$node_new-linux-x64.tar.xz" '$2 == f { print $1 }')
fi

changes=()
if newer "$go_new" "$go_cur"; then
  [[ $go_sha =~ ^[0-9a-f]{64}$ ]] || { echo "no checksum for go$go_new" >&2; exit 1; }
  changes+=("go $go_cur → $go_new")
  $apply && set_arg GO_VERSION "$go_new" && set_arg GO_SHA256 "$go_sha"
fi
if newer "$node_new" "$node_cur"; then
  [[ $node_sha =~ ^[0-9a-f]{64}$ ]] || { echo "no checksum for node $node_new" >&2; exit 1; }
  changes+=("node $node_cur → $node_new")
  $apply && set_arg NODE_VERSION "$node_new" && set_arg NODE_SHA256 "$node_sha"
fi

# The pinned Node line's end of life, and the LTS line to move to.
sched=$(fetch https://raw.githubusercontent.com/nodejs/Release/main/schedule.json)
eol=$(jq -r --arg v "v$node_major" '.[$v].end // empty' <<< "$sched")
node_eol=""
if [ -n "$eol" ] && [ "$(date -u -d "$eol -90 days" +%F 2>/dev/null || date -u -j -v-90d -f %F "$eol" +%F)" \< "$today" ]; then
  next=$(jq -r --arg t "$today" --argjson m "$node_major" 'to_entries
    | map(select((.key | ltrimstr("v") | tonumber? // 0) > $m and .value.lts != null and .value.lts <= $t))
    | sort_by(.key | ltrimstr("v") | tonumber) | last | .key // "none yet"' <<< "$sched")
  node_eol="Node $node_major reaches end of life on $eol; the next LTS line is $next."
fi

echo "go:   pinned $go_cur, newest $go_new"
echo "node: pinned $node_cur (line $node_major, end of life $eol), newest in line $node_new"
[ -n "$node_eol" ] && echo "reminder: $node_eol"

changed=false title="" branch="" body=""
if [ ${#changes[@]} -gt 0 ]; then
  changed=true
  title="toolchains: $(IFS=,; echo "${changes[*]}" | sed 's/,/, /g')"
  branch="bot/toolchains-go$(arg GO_VERSION)-node$(arg NODE_VERSION)"
  $apply || branch="bot/toolchains-go${go_new}-node${node_new}"
  body=$(printf '%s\n' \
    "Automated by toolchain-bump.yml (spec: CI workflows > toolchain-bump.yml)." "" \
    "$(printf -- '- %s\n' "${changes[@]}")" "" \
    "Only the Containerfile's version block changes. The build downloads each tarball and checks it against the checksum here, taken from the publisher's release metadata (go.dev, nodejs.org SHASUMS256.txt)." "" \
    "This PR merges itself when the build passes. The box then updates on its normal timer, and launch-sync rebuilds every experiment, because the toolchains are part of each release's name. If the build fails, the PR stays open and the failure opens an issue.")
  echo "changes: ${changes[*]}"
else
  echo "up to date"
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  {
    echo "changed=$changed"
    echo "title=$title"
    echo "branch=$branch"
    echo "node_eol=$node_eol"
    echo "body<<EOF_BODY"; echo "$body"; echo "EOF_BODY"
  } >> "$GITHUB_OUTPUT"
fi
