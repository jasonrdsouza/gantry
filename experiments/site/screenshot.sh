#!/usr/bin/env bash
# Re-render the phone screenshots on the Built in page, from sample data,
# never the live box: the status page from the status experiment's
# testdata, and the log viewer from logs-sample.jsonl (a made-up journal,
# served by a stand-in for gatewayd's /entries, /boots and /fields). Each
# is a phone-width (390 px) capture at 2x, light and dark. Needs a Mac with
# Google Chrome (headless), Go and python3. Chrome's smallest window is
# 500 px, so the page sits in a 390 px iframe and sips crops the window to
# it.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'kill "${server:-}" 2>/dev/null; wait 2>/dev/null; rm -rf "$work"' EXIT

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

# The log viewer, opened by an alert's link (unit and line): the failed
# line marked among the unit's own lines. The page's script fetches its data, which headless
# Chrome's --screenshot doesn't wait for, so Chrome runs it to the end and
# dumps the DOM, and the capture is of that snapshot without its script.
# A dump keeps no menu's current choice, so the linked unit is marked
# selected in it.
kill "$server" 2>/dev/null; wait "$server" 2>/dev/null || true
python3 - experiments/site/logs-sample.jsonl files/usr/share/gantry/logs 18766 >/dev/null 2>&1 <<'PY' &
import json, sys, time, http.server, urllib.parse, os
sample, root, port = sys.argv[1], sys.argv[2], int(sys.argv[3])
now, boot = time.time(), "6d58491b4c0f4f9395c18e665feb7713"
entries = []
for i, r in enumerate(json.loads(l) for l in open(sample)):
    e = {"__CURSOR": f"s=sample;i={i:x};b={boot}", "__REALTIME_TIMESTAMP": str(int((now - r["ago"]) * 1e6)),
         "_BOOT_ID": boot, "PRIORITY": str(r["pri"]), "MESSAGE": r["msg"], "_PID": str(1000 + 37 * i % 9000),
         "SYSLOG_IDENTIFIER": r["unit"].split(".")[0].split("@")[0]}
    e["_SYSTEMD_UNIT"] = r["unit"]   # init.scope: systemd's own lines about a unit
    entries.append(e)
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def send(self, rows):
        body = "".join(json.dumps(x) + "\n" for x in rows).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers(); self.wfile.write(body)
    def do_GET(self):
        u = urllib.parse.urlparse(self.path); q = urllib.parse.parse_qs(u.query)
        if u.path == "/entries":
            rows = [e for e in entries if all(e.get(k) in v for k, v in q.items() if k.isupper() or k.startswith("_"))]
            return self.send(rows)
        if u.path == "/boots":
            return self.send([{"index": 0, "boot_id": boot, "first_entry": int((now - 3600 * 5) * 1e6), "last_entry": int(now * 1e6)}])
        if u.path.startswith("/fields/"):
            return self.send([{"_SYSTEMD_UNIT": x} for x in sorted({e["_SYSTEMD_UNIT"] for e in entries})])
        return super().do_GET()
http.server.ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
PY
server=$!
sleep 1
at=$(python3 -c 'import json,sys,urllib.parse; rows=[json.loads(l) for l in open(sys.argv[1])]; i=[n for n,r in enumerate(rows) if r.get("anchor")][0]; print(urllib.parse.quote(f"s=sample;i={i:x};b=6d58491b4c0f4f9395c18e665feb7713", safe=""))' experiments/site/logs-sample.jsonl)
for mode in 1:light 0:dark; do
  "$chrome" --headless=new --disable-gpu --virtual-time-budget=8000 --window-size=390,900 \
    --blink-settings=preferredColorScheme="${mode%%:*}" --dump-dom "http://127.0.0.1:18766/?unit=gantry-backup.service&at=$at" 2>/dev/null |
    python3 -c 'import re,sys; h=sys.stdin.read(); h=re.sub(r"<script>.*?</script>", "", h, flags=re.S); h=h.replace("<option value=\"gantry-backup.service\">", "<option value=\"gantry-backup.service\" selected>"); print(h.replace("url(\"/", "url(\"http://127.0.0.1:18766/").replace("href=\"/", "href=\"http://127.0.0.1:18766/"))' > "$work/logs-${mode##*:}.html"
  printf '%s' "<!doctype html><style>html,body{margin:0}iframe{border:0;width:390px;height:830px;display:block;margin-left:55px}</style><iframe src=\"logs-${mode##*:}.html\"></iframe>" > "$work/logs-frame-${mode##*:}.html"
  "$chrome" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=2 --window-size=500,830 \
    --blink-settings=preferredColorScheme="${mode%%:*}" --screenshot="$work/logs-${mode##*:}.png" "file://$work/logs-frame-${mode##*:}.html" 2>/dev/null
  sips -c 1660 780 "$work/logs-${mode##*:}.png" --out "experiments/site/public/img/logs-${mode##*:}.png" >/dev/null
done
echo "wrote experiments/site/public/img/logs-light.png and logs-dark.png"
