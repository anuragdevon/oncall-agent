// The living system map. Nodes are HTML, pipes are SVG, traffic is a small canvas.
// Colour rule: cyan is always the agent; pale light is customer traffic; red means broken.
import { h, s, icon } from './dom.js';
import { calm, onCalm, whileVisible, anim } from './motion.js';

const kindOf = (svc) => (/db|database|postgres|sql/i.test(svc.name) ? 'db' : /cache|redis/i.test(svc.name) ? 'cache' : /gateway|proxy|edge/i.test(svc.name) ? 'gateway' : /cardnet|external|provider/i.test(svc.name) ? 'outside' : 'service');

function columns(services) {
  const by = new Map(services.map((x) => [x.name, x]));
  const depth = new Map(services.map((x) => [x.name, 0]));
  for (let round = 0; round < services.length; round++) for (const x of services) for (const d of x.dependsOn) if (by.has(d)) depth.set(d, Math.min(services.length, Math.max(depth.get(d), depth.get(x.name) + 1)));
  const cols = [];
  for (const x of services) (cols[depth.get(x.name)] ||= []).push(x);
  // The service that leads on to others sits in the middle of its column.
  return cols.filter(Boolean).map((c) => {
    const lead = c.filter((x) => x.dependsOn.length), rest = c.filter((x) => !x.dependsOn.length);
    const half = Math.floor(rest.length / 2);
    return [...rest.slice(0, half), ...lead, ...rest.slice(half)];
  });
}

export function createMap(host, services, { compact = false, metrics = true, inset = 0 } = {}) {
  const root = h('div', { class: 'map' });
  const svg = s('svg', { class: 'map-pipes', 'aria-hidden': 'true' });
  const canvas = h('canvas', { class: 'map-flow', 'aria-hidden': 'true' });
  const reticle = h('div', { class: 'reticle', 'aria-hidden': 'true' }, h('i'), h('i'), h('i'), h('i'), h('span', { class: 'reticle-tag mono' }));
  const cols = columns(services);
  const nodes = new Map();
  for (const x of services) {
    const val = h('span', { class: 'node-val mono' });
    const badge = h('span', { class: 'node-badge', 'aria-hidden': 'true' });
    const el = h('div', { class: 'node', 'data-level': 'ok', 'data-kind': kindOf(x) }, h('span', { class: 'node-ic' }, icon(kindOf(x))), h('span', { class: 'node-tx' }, h('b', null, x.name), val), badge);
    nodes.set(x.name, { el, val, badge, x: 0, y: 0, level: 'ok', out: [] });
  }
  const corner = h('span', { class: 'map-tag mono' }); // small maps: the tag would cover a neighbour
  root.append(svg, canvas, corner, ...[...nodes.values()].map((n) => n.el), reticle);
  host.append(root);

  const edges = [];
  const has = new Set(services.flatMap((x) => x.dependsOn));
  for (const x of services) {
    if (!has.has(x.name)) edges.push({ from: null, to: x.name });
    for (const d of x.dependsOn) if (nodes.has(d)) edges.push({ from: x.name, to: d });
  }
  for (const e of edges) {
    e.pipe = s('path', { class: 'pipe' }); e.core = s('path', { class: 'pipe-core' });
    svg.append(e.pipe, e.core);
    if (e.from) nodes.get(e.from).out.push(e);
  }

  let W = 0, H = 0, small = compact, nw = 0, nh = 0, focus = '', ready = false;
  function layout() {
    W = root.clientWidth; H = root.clientHeight;
    if (!W || !H) return;
    small = compact || W < 620;
    root.classList.toggle('is-small', small);
    nw = small ? 36 : W < 860 ? 146 : 156; nh = small ? 36 : 58;
    const padL = small ? 46 : nw / 2 + 54 + inset, padR = small ? 40 : nw / 2 + 28 + inset;
    const parentY = (x) => { const ps = services.filter((o) => o.dependsOn.includes(x.name)).map((o) => nodes.get(o.name).y); return ps.length ? ps.reduce((a, b) => a + b, 0) / ps.length : null; };
    cols.forEach((c, i) => c.forEach((x, k) => {
      const n = nodes.get(x.name);
      n.x = cols.length < 2 ? W / 2 : padL + ((W - padL - padR) * i) / (cols.length - 1);
      const room = H - (small ? 68 : nh + 76);
      n.y = H / 2 + (c.length < 2 ? 0 : (k / (c.length - 1) - 0.5) * room) - (small ? 14 : 0);
      if (i && c.length < 2) n.y = parentY(x) ?? n.y; // a lone service lines up with whoever calls it
      n.el.style.width = `${nw}px`; n.el.style.height = `${nh}px`;
      n.el.style.transform = `translate(${n.x - nw / 2}px, ${n.y - nh / 2}px)`;
    }));
    // When rows are too close for a label between them, the label moves to the corner.
    const ys = [...new Set([...nodes.values()].map((n) => Math.round(n.y)))].sort((a, b) => a - b);
    root.classList.toggle('is-tight', small || ys.some((y, i) => i && y - ys[i - 1] < nh + 46));
    svg.setAttribute('viewBox', `0 0 ${W} ${H}`);
    for (const e of edges) {
      const b = nodes.get(e.to), a = e.from ? nodes.get(e.from) : { x: -nw / 2 - 30, y: b.y };
      const x1 = a.x + nw / 2, x2 = b.x - nw / 2, y1 = a.y, y2 = b.y, m = (x2 - x1) * 0.5;
      const d = `M${x1} ${y1}C${x1 + m} ${y1} ${x2 - m} ${y2} ${x2} ${y2}`;
      e.pipe.setAttribute('d', d); e.core.setAttribute('d', d);
      e.pts = Array.from({ length: 41 }, (_, i) => { const t = i / 40, u = 1 - t; return [u * u * u * x1 + 3 * u * u * t * (x1 + m) + 3 * u * t * t * (x2 - m) + t * t * t * x2, (u * u * u + 3 * u * u * t) * y1 + (3 * u * t * t + t * t * t) * y2]; });
      e.len = Math.hypot(x2 - x1, y2 - y1) || 1;
    }
    const dpr = Math.min(2, devicePixelRatio || 1);
    canvas.width = W * dpr; canvas.height = H * dpr;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    aim(false);
    if (calm()) still();
  }

  // ---- traffic
  const ctx = canvas.getContext('2d');
  let ink = '238,240,246', red = '248,113,113';
  const readInk = () => { const c = getComputedStyle(document.documentElement); ink = c.getPropertyValue('--flow').trim() || ink; red = c.getPropertyValue('--flow-bad').trim() || red; };
  const themed = new MutationObserver(() => { readInk(); if (calm()) still(); });
  themed.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  readInk();
  let dots = [], spawn = 0;
  const speedOf = (e) => ({ ok: 0.17, warn: 0.085, bad: 0.036 })[nodes.get(e.to).level];
  function point(e, pos) {
    const i = Math.min(39, Math.floor(pos * 40)), f = pos * 40 - i, p = e.pts[i], q = e.pts[i + 1];
    return [p[0] + (q[0] - p[0]) * f, p[1] + (q[1] - p[1]) * f];
  }
  function dot(e, pos) {
    const bad = nodes.get(e.to).level === 'bad', c = bad ? red : ink;
    const tail = Math.min(0.42, 46 / e.len) * (bad ? 0.35 : 1);
    ctx.lineCap = 'butt';
    for (let k = 0; k < 7; k++) {
      const a = Math.max(0, pos - (tail * (k + 1)) / 7), b = Math.max(0, pos - (tail * k) / 7);
      if (a === b) continue;
      const p = point(e, a), q = point(e, b);
      ctx.strokeStyle = `rgba(${c},${0.75 * (1 - k / 7) ** 1.6})`; ctx.lineWidth = small ? 1.6 : 2.2;
      ctx.beginPath(); ctx.moveTo(p[0], p[1]); ctx.lineTo(q[0], q[1]); ctx.stroke();
    }
    const [x, y] = point(e, pos);
    ctx.fillStyle = `rgb(${c})`; ctx.beginPath(); ctx.arc(x, y, small ? 1.7 : 2.4, 0, 7); ctx.fill();
  }
  function still() { ctx.clearRect(0, 0, W, H); for (const e of edges) if (e.pts) for (const p of [0.35, 0.75]) dot(e, p); }
  const stop = whileVisible(root, (dt) => {
    if (calm() || !W) return;
    spawn -= dt;
    if (spawn <= 0 && dots.length < 90) { for (const e of edges) if (!e.from) dots.push({ e, p: 0 }); spawn = 260 + Math.random() * 380; }
    ctx.clearRect(0, 0, W, H);
    const next = [];
    for (const d of dots) {
      d.p += (speedOf(d.e) * dt) / d.e.len;
      if (d.p < 1) { dot(d.e, d.p); next.push(d); continue; }
      const out = nodes.get(d.e.to).out;
      if (out.length) next.push({ e: out[Math.floor(Math.random() * out.length)], p: 0 });
    }
    dots = next;
  });
  onCalm(() => { dots = []; if (calm()) still(); });

  // ---- the agent's focus
  function aim(moving = true) {
    const n = nodes.get(focus);
    reticle.classList.toggle('is-on', !!n);
    if (!n) return;
    const pad = small ? 7 : 9;
    if (!moving || !reticle.classList.contains('was-on')) reticle.classList.add('no-glide');
    reticle.style.width = `${nw + pad * 2}px`; reticle.style.height = `${nh + pad * 2}px`;
    reticle.style.transform = `translate(${n.x - nw / 2 - pad}px, ${n.y - nh / 2 - pad}px)`;
    if (reticle.classList.contains('no-glide')) { void reticle.offsetWidth; reticle.classList.remove('no-glide'); }
    reticle.classList.add('was-on');
  }

  const ro = new ResizeObserver(layout);
  ro.observe(root);
  const api = {
    root, nodes,
    /** health: name -> {level, text}; focus: name; tag: what the agent is doing; badges: name -> icon */
    update({ health = {}, focus: f = '', tag = '', badges = {}, scanning = false, animate = true }) {
      for (const [name, n] of nodes) {
        const x = health[name] || { level: 'ok', text: '' };
        if (n.level !== x.level || !ready) {
          n.level = x.level; n.el.dataset.level = x.level;
          for (const e of edges) if (e.to === name) { e.pipe.dataset.level = x.level; e.core.dataset.level = x.level; }
        }
        n.val.classList.toggle('is-healed', !!x.healed);
        if (metrics && n.val.textContent !== (x.text || '')) n.val.textContent = x.text || '';
        const b = badges[name] || '';
        if ((n.badge.dataset.b || '') !== b) {
          n.badge.dataset.b = b; n.badge.replaceChildren(...(b ? [icon(b)] : []));
          if (b && animate) anim(n.badge, [{ transform: 'scale(.3)', opacity: 0 }, { transform: 'scale(1)', opacity: 1 }], { dur: 360 });
        }
      }
      root.classList.toggle('is-scanning', scanning);
      if (reticle.lastChild.textContent !== tag) reticle.lastChild.textContent = corner.textContent = tag;
      reticle.classList.toggle('has-tag', !!tag);
      if (f !== focus) { focus = f; aim(animate); if (!f) reticle.classList.remove('was-on'); }
      if (!ready) { ready = true; }
      if (calm() && W) still();
    },
    ripple(name) {
      const n = nodes.get(name); if (!n || calm()) return;
      const r = h('span', { class: 'ripple' }); n.el.append(r);
      const a = anim(r, [{ transform: 'scale(1)', opacity: 0.8 }, { transform: 'scale(1.5, 1.9)', opacity: 0 }], { dur: 1100 });
      if (a) a.onfinish = () => r.remove(); else r.remove();
    },
    anchor(name) { const n = nodes.get(name); if (!n) return null; const r = root.getBoundingClientRect(); return {
        cx: r.left + n.x + nw * 0.28, top: r.top + n.y - nh / 2 - 9, right: r.left + n.x + nw / 2 + 9, y: r.top + n.y, edge: r.right,
        clear: ![...nodes.values()].some((o) => o.x > n.x + 10 && Math.abs(o.y - n.y) < nh),
      }; },
    destroy() { stop(); ro.disconnect(); themed.disconnect(); root.remove(); },
  };
  layout();
  return api;
}

export const SHOP = [
  { name: 'gateway', dependsOn: ['orders'] }, { name: 'orders', dependsOn: ['payments', 'orders-db', 'catalog-cache'] },
  { name: 'payments', dependsOn: ['cardnet'] }, { name: 'cardnet', dependsOn: [] }, { name: 'orders-db', dependsOn: [] }, { name: 'catalog-cache', dependsOn: [] },
];
