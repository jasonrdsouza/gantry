#!/usr/bin/env bash
# Checks for the gantry site (experiments/site, D76): its brand files are
# still copies of the originals (a launch build sees only that folder, so
# it can't use them in place), and every local link and asset on its pages
# exists.
set -euo pipefail
cd "$(dirname "$0")/../.."
site=experiments/site/public
fail=0

while read -r copy orig; do
  if ! cmp -s "$site/$copy" "$orig"; then
    echo "FAIL $site/$copy differs from $orig: cp $orig $site/$copy"
    fail=1
  fi
done <<'LIST'
favicon.svg brand/favicon.svg
favicon.ico brand/favicon.ico
apple-touch-icon.png brand/png/apple-touch-icon.png
fonts/SpaceGrotesk.woff2 experiments/status/static/fonts/SpaceGrotesk.woff2
fonts/OFL.txt experiments/status/static/fonts/OFL.txt
LIST

# Local references: href="/..." and src/srcset="/...". A path ending in /
# is a page (its index.html).
for page in "$site"/index.html "$site"/*/index.html; do
  grep -oE '(href|src|srcset)="/[^"]*"' "$page" | sed -E 's/^[a-z]+="//; s/"$//; s/#.*//' | sort -u |
    while read -r ref; do
      target="$site$ref"
      [[ $ref == */ ]] && target="${target}index.html"
      if [ ! -f "$target" ]; then
        echo "FAIL $page links to $ref, which doesn't exist"
        exit 1
      fi
    done || fail=1
done

[ "$fail" = 0 ] && echo "site-check: all good"
exit "$fail"
