#!/usr/bin/env bash
# Every action a workflow uses is pinned to a full commit SHA (D92). A tag
# or branch (`@v4`, `@main`) can be moved by the action's owner, or by
# whoever takes over their account, to code that then runs with this
# repo's tokens; a 40-character commit SHA can't. Dependabot keeps the
# SHAs current (D68), with the version in a comment after each.
#
# Allowed: owner/repo[/path]@<40 hex> (actions and reusable workflows),
# ./local/path (this repo's own), docker://image@sha256:<64 hex>.
# Usage: actions-pinned.sh [workflow files...] (default: .github/workflows)
set -euo pipefail
cd "$(dirname "$0")/../.."

if [ $# -eq 0 ]; then
  shopt -s nullglob
  set -- .github/workflows/*.yml .github/workflows/*.yaml
fi

bad=0
for f in "$@"; do
  # A `uses:` key (as a list item or not), its value quoted or not; a
  # comment after it (the version) is fine. Anything else on the line
  # that happens to contain "uses:" (in a string) isn't a key.
  while IFS=: read -r line ref; do
    case "$ref" in
      ./*) continue ;;
      docker://*@sha256:*) [[ $ref =~ @sha256:[0-9a-f]{64}$ ]] && continue ;;
      *@*) [[ $ref =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$ ]] && continue ;;
    esac
    echo "::error file=$f,line=$line::not pinned to a full commit SHA: $ref (use owner/repo@<sha> # vX.Y.Z, see D92)"
    bad=1
  done < <(grep -nE '^[[:space:]]*(-[[:space:]]+)?uses:' "$f" |
    sed -E 's/^([0-9]+):[[:space:]]*(-[[:space:]]+)?uses:[[:space:]]*["'\'']?([^"'\''[:space:]#]+).*/\1:\3/')
done

if [ "$bad" = 0 ]; then
  echo "actions-pinned: every action in $# workflow file(s) is pinned to a commit SHA"
fi
exit "$bad"
