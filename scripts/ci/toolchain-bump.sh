#!/usr/bin/env bash
# toolchain-bump: find the newest Go 1.x and move the Containerfile's
# version block to it (spec: CI workflows > toolchain-bump.yml, D66).
#
#   scripts/ci/toolchain-bump.sh           report only (safe anywhere)
#   scripts/ci/toolchain-bump.sh --apply   also edit the Containerfile
#
# Only the ARG lines in the version block change. The checksum comes from
# go.dev's own release metadata, and the build verifies the tarball against
# it. In GitHub Actions it writes its results to $GITHUB_OUTPUT: changed,
# title, branch and body.
set -euo pipefail

apply=false
[ "${1:-}" = --apply ] && apply=true
cf=${CONTAINERFILE:-Containerfile}

arg() { sed -nE "s/^ARG $1=(.*)$/\1/p" "$cf"; }
set_arg() { sed -i.bak -E "s|^ARG $1=.*$|ARG $1=$2|" "$cf" && rm -f "$cf.bak"; }
# newer A B: A is a strictly higher version than B.
newer() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$1" ]; }
fetch() { curl -fsSL --retry 3 --max-time 60 "$@"; }

go_cur=$(arg GO_VERSION)
[ -n "$go_cur" ] || { echo "version block not found in $cf" >&2; exit 1; }

# Go: the newest stable release, and its linux-amd64 tarball's checksum.
go_json=$(fetch 'https://go.dev/dl/?mode=json')
go_new=$(jq -r '[.[] | select(.stable)][0].version | ltrimstr("go")' <<< "$go_json")
go_sha=$(jq -r --arg f "go$go_new.linux-amd64.tar.gz" '.[].files[] | select(.filename == $f) | .sha256' <<< "$go_json")

echo "go: pinned $go_cur, newest $go_new"

changed=false title="" branch="" body=""
if newer "$go_new" "$go_cur"; then
  [[ $go_sha =~ ^[0-9a-f]{64}$ ]] || { echo "no checksum for go$go_new" >&2; exit 1; }
  $apply && set_arg GO_VERSION "$go_new" && set_arg GO_SHA256 "$go_sha"
  changed=true
  title="toolchains: go $go_cur → $go_new"
  branch="bot/toolchains-go$go_new"
  body=$(printf '%s\n' \
    "Automated by toolchain-bump.yml (spec: CI workflows > toolchain-bump.yml)." "" \
    "- go $go_cur → $go_new" "" \
    "Only the Containerfile's version block changes. The build downloads the tarball and checks it against the checksum here, taken from go.dev's release metadata." "" \
    "This PR merges itself when the build passes. The box then updates on its normal timer, and launch-sync rebuilds every experiment, because the toolchains are part of each release's name. If the build fails, the PR stays open and the failure opens an issue.")
  echo "change: go $go_cur → $go_new"
else
  echo "up to date"
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  {
    echo "changed=$changed"
    echo "title=$title"
    echo "branch=$branch"
    echo "body<<EOF_BODY"; echo "$body"; echo "EOF_BODY"
  } >> "$GITHUB_OUTPUT"
fi
