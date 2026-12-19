// The site's animations: the overview's track diagram (its pulses are SVG
// animations, paused here for reduced motion), the launch page's liftoff
// and lifecycle, the built-in page's day dial and backup cycle, and the
// security page's layers.
// Without this script, or with reduced motion, each one shows a still
// picture.
"use strict";
const still = matchMedia("(prefers-reduced-motion: reduce)").matches;

// Overview: the diagram's pulses.
for (const svg of document.querySelectorAll(".tracks-fig")) {
  if (still) { svg.pauseAnimations(); svg.querySelectorAll(".p").forEach(p => p.remove()); }
}

// launch: seen from straight above, the mark is a launch tower. Its ring
// is the tower's top, its bar is the arm, and the orange dot is the nose
// of a rocket. The view tilts and turns to show the tower and the rocket
// standing in it, the rocket lifts off, and the view returns to the mark. A small 3D scene, projected into SVG each frame.
const lift = document.querySelector(".liftoff");
if (lift) {
  const scene = lift.querySelector(".lo-scene"), replay = lift.querySelector(".lo-replay");
  const RAD = Math.PI / 180, H = 72, RI = 16, RO = 24, RX = -3, RR = 5, S = 3, ZC = 44;
  const clamp = v => Math.min(1, Math.max(0, v));
  const seg = (t, a, b) => clamp((t - a) / (b - a));
  const ease = u => u < .5 ? 4 * u * u * u : 1 - Math.pow(-2 * u + 2, 3) / 2;
  const f = n => n.toFixed(1);

  // The view at time t (ms).
  function at(t) {
    const tilt = ease(seg(t, 700, 2900)) * (1 - ease(seg(t, 7400, 9400)));
    const gone = t >= 6600 && t < 9400;
    return {
      th: 66 * RAD * tilt, ps: 112.5 * RAD * tilt, ground: tilt,
      flame: t < 6600 ? seg(t, 4000, 4250) : 0,
      rz: t < 9400 ? 430 * Math.pow(seg(t, 4700, 6600), 2.4) : 0,
      rocket: !gone, sc: t >= 9400 ? backOut(seg(t, 9400, 9900)) : 1,
      trail: t < 4700 ? 0 : t < 6600 ? 1 : 1 - seg(t, 6600, 7400),
      t,
    };
  }
  function backOut(u) { const c = 1.7; return 1 + (c + 1) * Math.pow(u - 1, 3) + c * Math.pow(u - 1, 2); }

  function draw(v) {
    const cs = Math.cos(v.ps), sn = Math.sin(v.ps), ct = Math.cos(v.th), st = Math.sin(v.th);
    const P = (x, y, z) => {
      const xr = x * cs - y * sn, yr = x * sn + y * cs, zz = z - ZC;
      const d = yr * st + zz * ct, k = 1 / (1 - d * st / 260);
      return [300 + S * k * xr, 185 + S * k * (yr * ct - zz * st), d, k];
    };
    const facing = (nx, ny, nz) => (nx * sn + ny * cs) * st + nz * ct > 1e-3;
    const items = [];
    const face = (pts, n, cls) => {
      if (!facing(...n)) return;
      const q = pts.map(p => P(...p));
      items.push([q.reduce((s, p) => s + p[2], 0) / q.length,
        `<path class="${cls}" d="M${q.map(p => f(p[0]) + " " + f(p[1])).join("L")}Z"/>`]);
    };
    const line = (a, b, w) => {
      const p = P(...a), q = P(...b);
      items.push([(p[2] + q[2]) / 2, `<line class="lo-ln" x1="${f(p[0])}" y1="${f(p[1])}" x2="${f(q[0])}" y2="${f(q[1])}" stroke-width="${w}"/>`]);
    };
    const pol = (r, a, z) => [r * Math.cos(a * RAD), r * Math.sin(a * RAD), z];

    // ground
    if (v.ground > 0) {
      const g = P(0, 0, 0);
      items.push([-1e9, `<ellipse class="lo-ground" cx="${f(g[0])}" cy="${f(g[1])}" rx="${f(42 * S * g[3])}" ry="${f(42 * S * g[3] * ct)}" opacity="${f(v.ground)}"/>`]);
    }
    // the tower: the ring's top slab, then struts, rings and braces below
    for (let a = 0; a < 315; a += 7.5) {
      const b = a + 7.5, m = (a + 3.75) * RAD;
      face([pol(RI, a, H), pol(RO, a, H), pol(RO, b, H), pol(RI, b, H)], [0, 0, 1], "lo-top");
      face([pol(RO, a, H), pol(RO, b, H), pol(RO, b, H - 4), pol(RO, a, H - 4)], [Math.cos(m), Math.sin(m), 0], "lo-side");
      face([pol(RI, a, H), pol(RI, b, H), pol(RI, b, H - 4), pol(RI, a, H - 4)], [-Math.cos(m), -Math.sin(m), 0], "lo-side");
      if (v.th > 0) for (const z of [0, (H - 4) / 2]) for (const r of [RI, RO]) line(pol(r, a, z), pol(r, b, z), 1.4);
    }
    face([pol(RI, 315, H), pol(RO, 315, H), pol(RO, 315, H - 4), pol(RI, 315, H - 4)], [Math.SQRT1_2, Math.SQRT1_2, 0], "lo-side");
    if (v.th > 0) {
      const lv = 6, dz = (H - 4) / lv;
      for (let a = 0; a <= 315; a += 45) {
        line(pol(RO, a, 0), pol(RO, a, H - 4), 1.8);
        line(pol(RI, a, 0), pol(RI, a, H - 4), 1.4);
        if (a < 315) for (let k = 0; k < lv; k++) line(pol(RO, k % 2 ? a + 45 : a, k * dz), pol(RO, k % 2 ? a : a + 45, (k + 1) * dz), 1);
      }
    }
    // the arm: the G's bar, from the ring at 0° in toward the rocket, as
    // thick as the ring and joined to it (only faces outside the ring)
    {
      const x0 = 8, x1 = 24, xi = Math.sqrt(RI * RI - 16), z0 = H - 4, z1 = H;
      face([[x0, -4, z1], [x1, -4, z1], [x1, 4, z1], [x0, 4, z1]], [0, 0, 1], "lo-top");
      face([[x0, 4, z1], [xi, 4, z1], [xi, 4, z0], [x0, 4, z0]], [0, 1, 0], "lo-side");
      face([[x0, -4, z1], [x1, -4, z1], [x1, -4, z0], [x0, -4, z0]], [0, -1, 0], "lo-side");
      face([[x0, -4, z1], [x0, 4, z1], [x0, 4, z0], [x0, -4, z0]], [-1, 0, 0], "lo-side");
      face([[x1, -4, z1], [x1, 0, z1], [x1, 0, z0], [x1, -4, z0]], [1, 0, 0], "lo-side");
    }
    // smoke, on the pad
    for (let i = 0; i < 7; i++) {
      const u = seg(v.t, 4000 + i * 110, 5900 + i * 110);
      if (u <= 0 || u >= 1) continue;
      const a = i * 51 + 20, dist = 8 + 26 * u, p = P(RX + Math.cos(a * RAD) * dist, Math.sin(a * RAD) * dist, 2);
      items.push([p[2], `<circle class="lo-smoke" cx="${f(p[0])}" cy="${f(p[1])}" r="${f((3 + 7 * u) * S * p[3])}" opacity="${f(.4 * (1 - u))}"/>`]);
    }
    // the trail
    if (v.trail > 0) {
      const p = P(RX, 0, 0), q = P(RX, 0, v.rz);
      items.push([1e8, `<line class="lo-trail" x1="${f(p[0])}" y1="${f(p[1])}" x2="${f(q[0])}" y2="${f(q[1])}" opacity="${f(.4 * v.trail)}"/>`]);
    }
    // the rocket: body, fins, nose; from above, only the nose shows
    if (v.rocket) {
      const B = P(RX, 0, v.rz), T = P(RX, 0, v.rz + H - 2), Ap = P(RX, 0, v.rz + H + 8);
      const r = RR * v.sc * S * T[3], ry = r * ct, rb = RR * v.sc * S * B[3], rby = rb * ct;
      const fin = clamp((v.th / RAD - 15) / 25), sh = (v.th / RAD > 1);
      let g = "";
      if (v.flame > 0) {
        const len = (16 + 5 * Math.sin(v.t / 37) + 3 * Math.sin(v.t / 13)) * S * v.flame;
        g += `<path class="lo-flame" d="M${f(B[0] - rb * .8)} ${f(B[1])}Q${f(B[0])} ${f(B[1] + len)} ${f(B[0] + rb * .8)} ${f(B[1])}Z"/>`;
      }
      if (fin > 0) for (const sd of [-1, 1]) {
        const x = B[0] + sd * rb;
        g += `<path class="lo-rkt" d="M${f(x)} ${f(B[1] - 16 * S * st)}L${f(x + sd * 7 * S * fin)} ${f(B[1] + 4 * fin)}L${f(x)} ${f(B[1])}Z"/>`;
      }
      if (sh) {
        g += `<path class="lo-rkt" d="M${f(T[0] - r)} ${f(T[1])}L${f(B[0] - rb)} ${f(B[1])}A${f(rb)} ${f(rby)} 0 0 0 ${f(B[0] + rb)} ${f(B[1])}L${f(T[0] + r)} ${f(T[1])}Z"/>`;
        g += `<path class="lo-shade" d="M${f(T[0] + r * .35)} ${f(T[1])}L${f(T[0] + r)} ${f(T[1])}L${f(B[0] + rb)} ${f(B[1])}L${f(B[0] + rb * .35)} ${f(B[1] + rby * .94)}Z"/>`;
        const W = P(RX, 0, v.rz + H - 24), wo = clamp((v.th / RAD - 25) / 20);
        if (wo > 0) g += `<circle class="lo-window" cx="${f(W[0])}" cy="${f(W[1] + RR * S * W[3] * ct)}" r="${f(2.4 * S * W[3])}" opacity="${f(wo)}"/>`;
      }
      g += `<ellipse class="lo-rkt" cx="${f(T[0])}" cy="${f(T[1])}" rx="${f(r)}" ry="${f(ry)}"/>`;
      if (sh) g += `<path class="lo-rkt" d="M${f(T[0] - r)} ${f(T[1])}L${f(Ap[0])} ${f(Ap[1])}L${f(T[0] + r)} ${f(T[1])}Z"/>`;
      items.push([P(RX, 0, v.rz + H - 10)[2], g]);
    }
    items.sort((a, b) => a[0] - b[0]);
    scene.innerHTML = items.map(i => i[1]).join("");
  }

  if (still) draw({ ...at(3600), th: 62 * RAD });
  else {
    draw(at(0));
    let t0 = null, running = false;
    const frame = now => {
      if (t0 === null) t0 = now;
      const t = now - t0;
      draw(at(Math.min(t, 9900)));
      if (t < 9900) requestAnimationFrame(frame);
      else { running = false; replay.hidden = false; }
    };
    const play = () => { if (running) return; running = true; replay.hidden = true; t0 = null; requestAnimationFrame(frame); };
    replay.addEventListener("click", play);
    const io = new IntersectionObserver(es => { if (es[0].isIntersecting) { io.disconnect(); play(); } }, { threshold: .5 });
    io.observe(lift);
  }
}

// Built in: a hand sweeps a day around the dial, and the schedule beside
// it lights up as it passes each entry.
const dial = document.querySelector(".dial");
if (dial && still) dial.classList.add("still");
if (dial && !still) {
  const hand = dial.querySelector(".hand"), clock = dial.querySelector(".clock"), what = dial.querySelector(".what");
  const items = [...document.querySelectorAll(".day-list li[data-at]")].map(li => ({
    li, at: li.dataset.at.split(" ").map(Number), len: Number(li.dataset.len || .7), name: li.dataset.name,
  }));
  const msPerHour = 900;
  let hours = 23, last = null, visible = false;
  new IntersectionObserver(es => { visible = es[0].isIntersecting; last = null; if (visible) requestAnimationFrame(tick); }).observe(dial);
  function tick(now) {
    if (!visible) return;
    if (last !== null) hours = (hours + (now - last) / msPerHour) % 24;
    last = now;
    hand.setAttribute("transform", `rotate(${hours * 15} 160 160)`);
    const m = Math.floor(hours * 60 / 5) * 5;
    clock.textContent = `${String(Math.floor(m / 60)).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;
    let label = "";
    for (const it of items) {
      const on = it.at.some(t => ((hours - t + 24) % 24) < it.len);
      it.li.classList.toggle("on", on);
      if (on && !label) label = it.name;
    }
    what.textContent = label;
    requestAnimationFrame(tick);
  }
}

// launch: the lifecycle's steps light up in turn. Step 1 happens once;
// then 2 to 5 repeat, round the loop, as every sync does.
const flow = document.querySelector(".flow");
if (flow && !still) {
  const steps = [...flow.querySelectorAll("li:not(.flow-loop)")], loop = flow.querySelector(".flow-loop");
  let i = -1, timer = null;
  const step = () => {
    i = i >= steps.length - 1 ? -2 : i + 1;   // -2: the loop back to step 2
    steps.forEach((s, j) => s.classList.toggle("on", j === i));
    loop.classList.toggle("on", i === -2);
    if (i === -2) i = 0;
  };
  new IntersectionObserver(es => {
    if (es[0].isIntersecting && !timer) { step(); timer = setInterval(step, 1100); }
    else if (!es[0].isIntersecting && timer) { clearInterval(timer); timer = null; }
  }).observe(flow);
}

// Built in: backups. Each night an archive is locked on the box and added
// to the bucket, newest on top, and the oldest expires. Then a restore:
// the newest goes to the laptop, is unlocked with the key there, and
// streams back to the box.
const bk = document.querySelector(".bk");
if (bk) {
  const dyn = bk.querySelector(".bk-dyn");
  const clamp = v => Math.min(1, Math.max(0, v));
  const seg = (t, a, b) => clamp((t - a) / (b - a));
  const ease = u => u < .5 ? 4 * u * u * u : 1 - Math.pow(-2 * u + 2, 3) / 2;
  const L = 15000, R = 8200, NIGHT = 2400, SLOT = 32, S0 = 174;
  const day = n => `Dec ${n}`;
  const tile = (x, y, label, open, op = 1) =>
    `<g class="bk-tile${open ? " open" : ""}" opacity="${op.toFixed(2)}" transform="translate(${x.toFixed(1)} ${y.toFixed(1)})">` +
    `<rect width="140" height="26" rx="5"/><text x="12" y="17">${label}</text>` +
    `<path class="lk" d="${open ? "M117 11V7a3.2 3.2 0 0 1 6.4 0" : "M117 11V8a3.2 3.2 0 0 1 6.4 0V11"}"/><rect class="lkb" x="115" y="11" width="10.4" height="8" rx="1.5"/></g>`;
  const chips = [["data", 16, 42], ["secrets", 64, 63], ["logs", 133, 42]];
  const bez = (p0, c, p1, u) => [(1 - u) * (1 - u) * p0[0] + 2 * (1 - u) * u * c[0] + u * u * p1[0], (1 - u) * (1 - u) * p0[1] + 2 * (1 - u) * u * c[1] + u * u * p1[1]];

  function draw(t) {
    let g = "";
    // chips on the box, lit as the restore streams in
    chips.forEach(([name, x, w], i) => {
      const on = t > R + 2600 + i * 400 && t < R + 5800;
      g += `<g class="bk-chip${on ? " on" : ""}"><rect x="${x}" y="58" width="${w}" height="22" rx="6"/><text x="${x + w / 2}" y="73">${name}</text></g>`;
    });
    // the stack: done nights, and the one in progress
    let done = 0, cur = -1;
    for (let n = 0; n < 3; n++) { const s = 600 + n * NIGHT; if (t >= s + 1700) done++; else if (t >= s) { cur = n; break; } }
    const shift = cur >= 0 ? ease(seg(t - (600 + cur * NIGHT), 1100, 1700)) : 0;
    const fadeStack = t > R + 5800 ? 1 - seg(t, R + 5800, R + 6300) : t < 400 ? seg(t, 0, 400) : 1;
    for (let i = 0; i < 6; i++) {
      const y = S0 + (i + shift) * SLOT, op = (i === 5 ? 1 - shift : 1) * fadeStack;
      g += tile(255, y, day(13 + done - i), false, op);
    }
    if (cur >= 0) {
      const r = t - (600 + cur * NIGHT), u = ease(seg(r, 350, 1500));
      const [x, y] = bez([25, 86], [230, 86], [255, S0], u);
      g += tile(x, y, day(14 + cur), false, seg(r, 0, 350));
    }
    // the restore
    if (t >= R && t < R + 2600) {
      const u = ease(seg(t, R, R + 1300)), [x, y] = bez([255, S0], [170, 250], [25, 364], u);
      g += tile(x, y, day(16), t > R + 1500, 1 - seg(t, R + 2000, R + 2600));
    }
    if (t >= R + 1900 && t < R + 4200) {
      for (let k = 0; k < 4; k++) {
        const u = ((t - R - 1900) / 900 + k / 4) % 1, op = Math.min(seg(t, R + 1900, R + 2200), 1 - seg(t, R + 3800, R + 4200));
        g += `<circle class="bk-flow" cx="30" cy="${(328 - u * 206).toFixed(1)}" r="4" opacity="${op.toFixed(2)}"/>`;
      }
    }
    if (t >= R + 4000 && t < R + 5800) g += `<text class="bk-done" x="95" y="104" opacity="${seg(t, R + 4000, R + 4300).toFixed(2)}">restored</text>`;
    dyn.innerHTML = g;
  }

  if (still) draw(R + 4600);
  else {
    draw(0);
    let start = null, visible = false, offset = 0;
    const frame = now => {
      if (!visible) return;
      if (start === null) start = now - offset;
      offset = (now - start) % L;
      draw(offset);
      requestAnimationFrame(frame);
    };
    new IntersectionObserver(es => { visible = es[0].isIntersecting; start = null; if (visible) requestAnimationFrame(frame); }).observe(bk);
  }
}

// Security: the mark three times over, as the firewall, the signed OS and
// the sandbox. Traffic from most directions stops at the outer ring, with
// a flash where it hits; every third arrival is a request, which rides the
// bar in (through Caddy) to the experiment at the centre.
const layers = document.querySelector(".layers");
if (layers) {
  const NS = "http://www.w3.org/2000/svg", fx = layers.querySelector(".fx"), core = layers.querySelector(".core");
  const cx = +layers.dataset.cx, cy = +layers.dataset.cy, dot = +layers.dataset.dot;
  const R0 = 215, STOP = 180, RING = 170, RAD = Math.PI / 180;
  const el = (tag, attrs) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); fx.appendChild(e); return e; };
  // An arc of the outer ring around angle a (degrees, y down), for the flash.
  const arc = (a, w) => {
    const p = d => [cx + RING * Math.cos(d * RAD), cy + RING * Math.sin(d * RAD)].map(n => n.toFixed(1)).join(" ");
    return `M${p(a - w)}A${RING} ${RING} 0 0 1 ${p(a + w)}`;
  };
  // Directions that miss the G's opening (-45 to 0 degrees) and its bar.
  const angle = () => 15 + Math.random() * 285;
  const packets = [];
  let n = 0;
  function spawn(t) {
    n++;
    if (n % 3 === 0) packets.push({ t0: t, req: true, e: el("circle", { r: 5, class: "rq" }) });
    else { const a = angle(); packets.push({ t0: t, a, e: el("circle", { r: 4, class: "pk" }) }); }
  }
  function step(p, t) {
    const u = (t - p.t0) / (p.req ? 1700 : 1100);
    if (p.req) {
      const x = cx + R0 - (cx + R0 - dot) * Math.min(1, u);
      p.e.setAttribute("cx", x.toFixed(1)); p.e.setAttribute("cy", cy);
      if (u >= 1) { core.animate?.([{ transform: "scale(1)" }, { transform: "scale(1.35)" }, { transform: "scale(1)" }], { duration: 500, easing: "ease-out" }); return false; }
      return true;
    }
    const r = R0 - (R0 - STOP) * Math.min(1, u);
    p.e.setAttribute("cx", (cx + r * Math.cos(p.a * RAD)).toFixed(1));
    p.e.setAttribute("cy", (cy + r * Math.sin(p.a * RAD)).toFixed(1));
    if (u >= 1 && !p.hit) {
      p.hit = el("path", { class: "hit", d: arc(p.a, 7) });
      p.e.animate?.([{ opacity: 1 }, { opacity: 0 }], { duration: 400, fill: "forwards" });
      p.hit.animate?.([{ opacity: .9 }, { opacity: 0 }], { duration: 700, fill: "forwards" });
    }
    if (u >= 1.7) { p.e.remove(); p.hit?.remove(); return false; }
    return true;
  }
  if (still) {
    // One request on its way in, two stopped at the ring.
    el("circle", { r: 5, class: "rq", cx: cx + 130, cy });
    for (const a of [150, 250]) {
      el("path", { class: "hit", d: arc(a, 7) });
      el("circle", { r: 4, class: "pk", cx: (cx + STOP * Math.cos(a * RAD)).toFixed(1), cy: (cy + STOP * Math.sin(a * RAD)).toFixed(1) });
    }
  } else {
    let visible = false, last = null, next = 0;
    new IntersectionObserver(es => { visible = es[0].isIntersecting; last = null; if (visible) requestAnimationFrame(frame); }).observe(layers);
    function frame(now) {
      if (!visible) return;
      if (last !== null && now - last > 500) { for (const p of packets) p.t0 += now - last; next += now - last; }
      last = now;
      if (now >= next) { spawn(now); next = now + 650 + Math.random() * 500; }
      for (let i = packets.length - 1; i >= 0; i--) if (!step(packets[i], now)) packets.splice(i, 1);
      requestAnimationFrame(frame);
    }
  }
}
