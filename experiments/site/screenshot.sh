#!/usr/bin/env bash
# Re-render the status page screenshots on the Built in page, from the
# status experiment's sample data (never the live box): a phone-width
# (390 px) capture at 2x, light and dark. Needs a Mac with Google Chrome
# (headless), Go and python3. Chrome's smallest window is 500 px, so the
# page sits in a 390 px iframe and sips crops the window to it.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'kill "${server:-}" 2>/dev/null || true; rm -rf "$work"' EXIT

mkdir -p "$work/www"
(cd experiments/status && PREVIEW_DIR="$work" go test -run TestWritePreview -count=1 . >/dev/null)
cp -R experiments/status/static/. "$work/www/"
cp "$work/ok.html" "$work/www/index.html"
# 55 px in: the iframe's 390 px then sit in the middle of the 500 px window,
# where sips's centred crop takes them.
printf '%s' '<!doctype html><style>html,body{margin:0}iframe{border:0;width:390px;height:2400px;display:block;margin-left:55px}</style><iframe src="index.html"></iframe>' > "$work/www/frame.html"

python3 -m http.server 18765 --bind 127.0.0.1 --directory "$work/www" >/dev/null 2>&1 &
server=$!
sleep 1

chrome="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
for mode in 1:light 0:dark; do
  "$chrome" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=2 \
    --window-size=500,2100 --blink-settings=preferredColorScheme="${mode%%:*}" \
    --screenshot="$work/${mode##*:}.png" http://127.0.0.1:18765/frame.html 2>/dev/null
  sips -c 4180 780 "$work/${mode##*:}.png" --out "experiments/site/public/img/status-${mode##*:}.png" >/dev/null
done
echo "wrote experiments/site/public/img/status-light.png and status-dark.png"
