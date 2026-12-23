"use strict";
(() => {
  const PAGE = 2000;       // entries per fetch: ~2 MB of JSON, ~250 KB compressed
  const AROUND = 40;       // entries either side of a linked line
  const PRI = ["emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"];
  const GANTRY = /^(launch|gantry-|bootc-|caddy)/;
  const $ = id => document.getElementById(id);

  // ---- the view lives in the URL ----
  // unit=<unit>  m=FIELD=value (repeatable)  sev=3|4  when=1h|6h|24h|7d
  // since=/until=<unix s>  boot=<boot id>  q=<text>  at=<cursor>  follow=1
  const view = {};
  function readURL() {
    const p = new URLSearchParams(location.search);
    view.unit = p.get("unit") || "";
    view.matches = p.getAll("m").filter(m => /^[A-Z0-9_]+=/.test(m));
    view.sev = ["3", "4"].includes(p.get("sev")) ? p.get("sev") : "";
    view.since = +p.get("since") || 0;
    view.until = +p.get("until") || 0;
    view.when = view.since ? "range" : (["1h", "6h", "24h", "7d"].includes(p.get("when")) ? p.get("when") : "1h");
    view.boot = /^[0-9a-f]{32}$/.test(p.get("boot") || "") ? p.get("boot") : "";
    view.q = p.get("q") || "";
    view.at = p.get("at") || "";
    view.follow = p.get("follow") === "1";
  }
  function writeURL(replace) {
    const p = new URLSearchParams();
    if (view.unit) p.set("unit", view.unit);
    view.matches.forEach(m => p.append("m", m));
    if (view.sev) p.set("sev", view.sev);
    if (view.at) p.set("at", view.at);
    else if (view.when === "range") { if (view.since) p.set("since", view.since); if (view.until) p.set("until", view.until); }
    else if (view.when !== "1h") p.set("when", view.when);
    if (view.boot) p.set("boot", view.boot);
    if (view.q) p.set("q", view.q);
    if (view.follow) p.set("follow", "1");
    const url = location.pathname + (p.toString() ? "?" + p : "");
    replace ? history.replaceState(null, "", url) : history.pushState(null, "", url);
  }

  // ---- gatewayd ----
  function matchQuery() {
    const p = new URLSearchParams();
    if (view.unit === "kernel") p.append("_TRANSPORT", "kernel");
    else if (view.unit) p.append("_SYSTEMD_UNIT", view.unit);
    for (const m of view.matches) { const i = m.indexOf("="); p.append(m.slice(0, i), m.slice(i + 1)); }
    if (view.sev) for (let i = 0; i <= +view.sev; i++) p.append("PRIORITY", String(i));
    if (view.boot) p.append("_BOOT_ID", view.boot);
    return p;
  }
  function lines(text) {
    const out = [];
    for (const l of text.split("\n")) { if (l.trim()) { try { out.push(JSON.parse(l)); } catch { /* partial line */ } } }
    return out;
  }
  // JSON for /entries and /fields; /boots is already JSON lines, and asked
  // for application/json it returns nothing (gatewayd 262).
  async function get(path, range, signal) {
    const headers = path.startsWith("/boots") ? {} : { Accept: "application/json" };
    if (range) headers.Range = range;
    const r = await fetch(path, { headers, signal, credentials: "same-origin" });
    if (!r.ok) throw new Error(`${path.split("?")[0]}: ${r.status} ${(await r.text()).trim().slice(0, 200)}`);
    return r.text();
  }
  const windowStart = () => view.when === "range" ? view.since : Math.floor(Date.now() / 1000) - ({ "1h": 3600, "6h": 21600, "24h": 86400, "7d": 604800 }[view.when]);
  const windowEnd = () => view.when === "range" && view.until ? view.until : 0;

  // ---- entries ----
  let entries = [], hasOlder = false, open = new Set(), ctl = null, followCtl = null;
  const text = v => Array.isArray(v) ? new TextDecoder().decode(new Uint8Array(v)) : (v == null ? "" : String(v));
  const usec = e => +e.__REALTIME_TIMESTAMP;
  const unitOf = e => e._SYSTEMD_UNIT || e.SYSLOG_IDENTIFIER || e._TRANSPORT || "?";

  async function load() {
    if (ctl) ctl.abort();
    ctl = new AbortController();
    stopFollow();
    $("err").hidden = true;
    $("count").textContent = "Loading…";
    const q = matchQuery(), path = "/entries" + (q.toString() ? "?" + q : "");
    try {
      if (view.at) {
        entries = lines(await get(path, `entries=${view.at}:-${AROUND}:${2 * AROUND + 1}`, ctl.signal));
        // More before only if the window filled up ahead of the line.
        hasOlder = entries.findIndex(e => e.__CURSOR === view.at) >= AROUND;
      } else {
        // Read the window forward from its start: gatewayd stops at its
        // end, so this is bounded however few entries match. Stepping
        // back from the end instead has no lower bound, and a filter that
        // rarely matches (errors, a quiet unit) would walk the whole
        // journal. Only a busy window (more than PAGE entries) then asks
        // for its newest PAGE, stepping back where matches are dense.
        const start = windowStart(), end = windowEnd();
        const fwd = lines(await get(path, `realtime=${start}:${end || ""}:0:${PAGE + 1}`, ctl.signal));
        if (fwd.length <= PAGE) {
          entries = fwd;
          hasOlder = false;
        } else {
          const range = end ? `realtime=:${end}:-${PAGE}:${PAGE}` : `entries=:-${PAGE}:${PAGE}`;
          entries = lines(await get(path, range, ctl.signal)).filter(e => usec(e) >= start * 1e6);
          hasOlder = true;
        }
      }
      render(true);
      if (view.follow) startFollow();
    } catch (e) { if (e.name !== "AbortError") fail(e); }
  }

  async function loadOlder() {
    if (!entries.length) return;
    const q = matchQuery(), path = "/entries" + (q.toString() ? "?" + q : "");
    try {
      const got = lines(await get(path, `entries=${entries[0].__CURSOR}:-${PAGE}:${PAGE}`));
      const older = got.filter(e => e.__CURSOR !== entries[0].__CURSOR);
      hasOlder = older.length >= PAGE - 1;
      entries = older.concat(entries);
      render(false);
    } catch (e) { fail(e); }
  }

  function stopFollow() { if (followCtl) { followCtl.abort(); followCtl = null; } }
  async function startFollow() {
    stopFollow();
    followCtl = new AbortController();
    const q = matchQuery(); q.append("follow", "");
    const last = entries.length ? entries[entries.length - 1].__CURSOR : "";
    // From the last entry shown, or from now: never "the newest match",
    // which for a rare match would walk the whole journal.
    const range = last ? `entries=${last}:1:` : `realtime=${Math.floor(Date.now() / 1000)}:`;
    try {
      const r = await fetch("/entries?" + q, { headers: { Accept: "application/json", Range: range }, signal: followCtl.signal, credentials: "same-origin" });
      if (!r.ok) throw new Error("follow: " + r.status);
      const reader = r.body.getReader(), dec = new TextDecoder();
      let buf = "";
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        const cut = buf.lastIndexOf("\n");
        if (cut < 0) continue;
        const fresh = lines(buf.slice(0, cut)).filter(e => !entries.length || e.__CURSOR !== entries[entries.length - 1].__CURSOR);
        buf = buf.slice(cut + 1);
        if (fresh.length) {
          const atBottom = window.innerHeight + window.scrollY >= document.body.scrollHeight - 40;
          entries = entries.concat(fresh).slice(-4 * PAGE);
          render(false);
          if (atBottom) window.scrollTo({ top: document.body.scrollHeight });
        }
      }
    } catch (e) { if (e.name !== "AbortError") fail(e); }
  }

  // ---- drawing ----
  const esc = s => s.replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  function hi(s, q) {
    if (!q) return esc(s);
    const lower = s.toLowerCase(), ql = q.toLowerCase();
    let out = "", from = 0, i;
    while ((i = lower.indexOf(ql, from)) >= 0) { out += esc(s.slice(from, i)) + "<mark>" + esc(s.slice(i, i + q.length)) + "</mark>"; from = i + q.length; }
    return out + esc(s.slice(from));
  }
  const tfmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
  const dfmt = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", hour12: false });
  const full = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" });
  const PROMOTED = ["MESSAGE", "_SYSTEMD_UNIT", "PRIORITY", "_SYSTEMD_INVOCATION_ID", "_PID", "_COMM", "_EXE", "_CMDLINE", "SYSLOG_IDENTIFIER", "_BOOT_ID", "__CURSOR"];

  function render(scrollToAnchor) {
    const q = view.q.trim().toLowerCase();
    const shown = q ? entries.filter(e => text(e.MESSAGE).toLowerCase().includes(q) || unitOf(e).toLowerCase().includes(q)) : entries;
    const first = entries[0], last = entries[entries.length - 1];
    $("count").textContent = q
      ? `${shown.length} of ${entries.length} fetched entries match “${view.q}”`
      : `${entries.length} entries` + (hasOlder ? " (more before these)" : "") + (followCtl ? " · following" : "");
    $("window").textContent = first ? `${full.format(usec(first) / 1000)} – ${full.format(usec(last) / 1000)}` : "";
    if (!shown.length) {
      $("log").innerHTML = `<div class="empty">${entries.length ? "Nothing fetched matches the search." : "No entries. Widen the time window, pick another unit or severity, or remove a filter."}</div>`;
      return;
    }
    const parts = [];
    if (hasOlder && !q) parts.push(`<button class="more" type="button" data-act="older">Load ${PAGE} older entries</button>`);
    let boot = null;
    for (const e of shown) {
      if (e._BOOT_ID !== boot) {
        if (boot !== null || first === e) parts.push(`<div class="sep">Boot <b>${esc((e._BOOT_ID || "").slice(0, 8))}</b> · from ${esc(dfmt.format(usec(e) / 1000))}</div>`);
        boot = e._BOOT_ID;
      }
      const p = +e.PRIORITY, cls = p <= 3 ? "err" : p === 4 ? "warn" : "";
      const anchor = view.at && e.__CURSOR === view.at ? " anchor" : "";
      const c = esc(e.__CURSOR);
      parts.push(`<div class="row ${cls}${anchor}" role="listitem" tabindex="0" data-c="${c}"><span class="t" title="${esc(full.format(usec(e) / 1000))}">${tfmt.format(usec(e) / 1000)}</span><span class="u">${esc(unitOf(e))}</span><span class="m">${hi(text(e.MESSAGE), view.q.trim())}</span></div>`);
      if (open.has(e.__CURSOR)) parts.push(detail(e));
    }
    $("log").innerHTML = parts.join("");
    if (scrollToAnchor && view.at) { const a = $("log").querySelector(".anchor"); if (a) a.scrollIntoView({ block: "center" }); }
    else if (scrollToAnchor) window.scrollTo({ top: document.body.scrollHeight });
  }

  function detail(e) {
    const keys = Object.keys(e).filter(k => k !== "MESSAGE");
    keys.sort((a, b) => (PROMOTED.indexOf(a) + 1 || 99) - (PROMOTED.indexOf(b) + 1 || 99) || a.localeCompare(b));
    const rows = keys.map(k => {
      let v = text(e[k]);
      if (k === "PRIORITY") v += ` (${PRI[+e[k]] || "?"})`;
      if (k === "__REALTIME_TIMESTAMP") v += ` (${full.format(+e[k] / 1000)})`;
      const filterable = !k.startsWith("__") && v.length < 300;
      return `<dt>${esc(k)}</dt><dd>${filterable ? `<button type="button" data-act="match" data-m="${esc(k + "=" + text(e[k]))}" title="Show only entries with this value">${esc(v)}</button>` : esc(v)}</dd>`;
    }).join("");
    const inv = e._SYSTEMD_INVOCATION_ID ? `<button type="button" data-act="match" data-m="${esc("_SYSTEMD_INVOCATION_ID=" + e._SYSTEMD_INVOCATION_ID)}">Only this run</button>` : "";
    return `<div class="detail"><dl>${rows}</dl><div class="acts"><button type="button" data-act="link" data-c="${esc(e.__CURSOR)}">Copy link to this line</button><button type="button" data-act="around" data-c="${esc(e.__CURSOR)}">Show around this line, all units</button>${inv}</div></div>`;
  }

  function fail(e) { $("err").textContent = "Couldn't load the journal: " + e.message; $("err").hidden = false; $("count").textContent = ""; }

  // ---- controls ----
  function syncControls() {
    $("unit").value = view.unit;
    if ($("unit").value !== view.unit) { $("unit").add(new Option(view.unit, view.unit)); $("unit").value = view.unit; }
    $("when").value = view.when;
    $("rangeFields").hidden = view.when !== "range" || !!view.at;
    const local = s => s ? new Date(s * 1000 - new Date().getTimezoneOffset() * 60000).toISOString().slice(0, 16) : "";
    $("since").value = local(view.since); $("until").value = local(view.until);
    $("boot").value = view.boot;
    document.querySelectorAll(".seg button").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.sev === view.sev)));
    $("q").value = view.q;
    $("follow").setAttribute("aria-pressed", String(view.follow));
    $("matches").hidden = !view.matches.length;
    $("matches").innerHTML = view.matches.map((m, i) => `<span class="chip"><span>${esc(m)}</span><button type="button" data-i="${i}" aria-label="Remove ${esc(m)}">×</button></span>`).join("");
    $("anchorNote").hidden = !view.at;
  }
  // Any filter change leaves a linked line's view, except "around", which
  // sets a new one.
  function change(fn, keepAnchor) { if (!keepAnchor) view.at = ""; fn(); writeURL(false); syncControls(); load(); }

  $("unit").onchange = () => change(() => { view.unit = $("unit").value; });
  $("when").onchange = () => change(() => {
    view.when = $("when").value;
    if (view.when === "range" && !view.since) { view.since = Math.floor(Date.now() / 1000) - 3600; view.until = 0; }
  });
  const fromLocal = v => v ? Math.floor(new Date(v).getTime() / 1000) : 0;
  $("since").onchange = () => change(() => { view.since = fromLocal($("since").value); });
  $("until").onchange = () => change(() => { view.until = fromLocal($("until").value); });
  $("boot").onchange = () => change(() => { view.boot = $("boot").value; });
  document.querySelectorAll(".seg button").forEach(b => b.onclick = () => change(() => { view.sev = b.dataset.sev; }));
  let qTimer;
  $("q").oninput = () => { view.q = $("q").value; clearTimeout(qTimer); qTimer = setTimeout(() => writeURL(true), 400); render(false); };
  $("matches").onclick = ev => { const b = ev.target.closest("button[data-i]"); if (b) change(() => { view.matches.splice(+b.dataset.i, 1); }); };
  $("clearAnchor").onclick = () => change(() => { view.unit = ""; view.when = "1h"; });
  $("follow").onclick = () => {
    view.follow = !view.follow; writeURL(true); syncControls();
    if (view.follow) { if (view.at) change(() => { view.unit = view.unit; }); else { startFollow(); render(false); } } else { stopFollow(); render(false); }
  };
  window.onpopstate = () => { readURL(); syncControls(); load(); };

  $("log").addEventListener("click", ev => {
    const act = ev.target.closest("[data-act]");
    if (act) {
      const a = act.dataset.act;
      if (a === "older") return loadOlder();
      if (a === "match") return change(() => { if (!view.matches.includes(act.dataset.m)) view.matches.push(act.dataset.m); });
      if (a === "around") { $("anchorText").textContent = "Showing the chosen line, marked, with what came before and after in every unit."; return change(() => { view.at = act.dataset.c; view.unit = ""; view.matches = []; view.sev = ""; view.q = ""; view.follow = false; }, true); }
      if (a === "link") {
        const e = entries.find(x => x.__CURSOR === act.dataset.c);
        const p = new URLSearchParams({ at: act.dataset.c }); if (e && e._SYSTEMD_UNIT) p.set("unit", e._SYSTEMD_UNIT);
        const url = location.origin + "/?" + p;
        const done = () => { act.textContent = "Copied"; setTimeout(() => act.textContent = "Copy link to this line", 1500); };
        if (navigator.clipboard) navigator.clipboard.writeText(url).then(done, () => prompt("Link to this line", url)); else prompt("Link to this line", url);
        return;
      }
    }
    const row = ev.target.closest(".row"); if (!row) return;
    const c = row.dataset.c; open.has(c) ? open.delete(c) : open.add(c); render(false);
  });
  $("log").addEventListener("keydown", ev => { if (ev.key === "Enter" && ev.target.classList.contains("row")) ev.target.click(); });

  // ---- lists: units and boots (best effort; the log works without them) ----
  async function loadLists() {
    try {
      const units = [...new Set(lines(await get("/fields/_SYSTEMD_UNIT")).map(o => Object.values(o)[0]).filter(Boolean))].sort();
      const groups = { Experiments: [], gantry: [], System: ["kernel"] };
      for (const u of units) (/^launch@|^launch-build-/.test(u) ? groups.Experiments : GANTRY.test(u) ? groups.gantry : groups.System).push(u);
      for (const [g, us] of Object.entries(groups)) {
        if (!us.length) continue;
        const og = document.createElement("optgroup"); og.label = g;
        us.forEach(u => og.appendChild(new Option(u, u)));
        $("unit").appendChild(og);
      }
    } catch { /* keep "All units" */ }
    try {
      const boots = lines(await get("/boots")).sort((a, b) => (b.index ?? 0) - (a.index ?? 0));
      for (const b of boots) {
        const id = b.boot_id || b.BOOT_ID || "", t = +(b.first_entry || b.first || 0);
        const label = (b.index === 0 ? "This boot" : `Boot ${b.index}`) + (t ? ` · from ${dfmt.format(t / 1000)}` : "");
        if (id) $("boot").appendChild(new Option(label, id.replace(/-/g, "")));
      }
    } catch { /* keep "All boots" */ }
    syncControls();
  }

  readURL();
  if (view.at) $("anchorText").textContent = "Showing the line a link pointed to, marked, with what came before and after" + (view.unit ? ` in ${view.unit}` : "") + ".";
  syncControls();
  load();
  loadLists();
})();
