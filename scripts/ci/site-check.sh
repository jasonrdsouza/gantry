#!/usr/bin/env bash
# Checks for gantry's web pages: the site (experiments/site, D76) and the
# log viewer (files/usr/share/gantry/logs, D79). Their brand files are
# still copies of the originals (a launch build sees only the site's
# folder, and Caddy serves the viewer from its own directory), and every
# local link and asset on the site's pages exists.
set -euo pipefail
cd "$(dirname "$0")/../.."
site=experiments/site/public
fail=0

while read -r copy orig; do
  if ! cmp -s "$copy" "$orig"; then
    echo "FAIL $copy differs from $orig: cp $orig $copy"
    fail=1
  fi
done <<'LIST'
experiments/site/public/favicon.svg brand/favicon.svg
experiments/site/public/favicon.ico brand/favicon.ico
experiments/site/public/apple-touch-icon.png brand/png/apple-touch-icon.png
experiments/site/public/fonts/SpaceGrotesk.woff2 experiments/status/static/fonts/SpaceGrotesk.woff2
experiments/site/public/fonts/OFL.txt experiments/status/static/fonts/OFL.txt
files/usr/share/gantry/logs/favicon.svg brand/favicon.svg
files/usr/share/gantry/logs/favicon.ico brand/favicon.ico
files/usr/share/gantry/logs/apple-touch-icon.png brand/png/apple-touch-icon.png
files/usr/share/gantry/logs/fonts/SpaceGrotesk.woff2 experiments/status/static/fonts/SpaceGrotesk.woff2
files/usr/share/gantry/logs/fonts/OFL.txt experiments/status/static/fonts/OFL.txt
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

# The log viewer's content security policy blocks anything inline (D107),
# so an inline script, style or on...= attribute would silently not work.
logs=files/usr/share/gantry/logs
if grep -nE '<script>|<style|[ "]style=|[ "]on[a-z]+="' "$logs/index.html" "$logs/app.js"; then
  echo "FAIL the log viewer has inline script or style (above), which its content security policy blocks"
  fail=1
fi

[ "$fail" = 0 ] && echo "site-check: all good"
exit "$fail"
