// "When is an agent worth it?": tokens per run as the system grows, one line per system.
import { h, s } from './dom.js';

const NAMES = { agent: 'Agent', baseline: 'One prompt' };
const k = (v) => (v >= 1000 ? `${Math.round(v / 1000)}k` : String(Math.round(v)));

export function renderScale(points) {
  const sys = ['agent', 'baseline'].map((name) => ({ name, pts: points.filter((p) => p.system === name).sort((a, b) => a.services - b.services) })).filter((x) => x.pts.length > 1);
  if (sys.length < 2) return null;
  const sizes = [...new Set(points.map((p) => p.services))].sort((a, b) => a - b);
  const plot = h('div', { class: 'scale-plot' }), tip = h('p', { class: 'scale-tip mono', hidden: true });
  const top = Math.max(...points.map((p) => p.tokens)) * 1.12;

  function draw() {
    const W = plot.clientWidth, H = 260, L = 44, R = 96, T = 14, B = 34;
    if (!W) return;
    const X = (n) => L + ((n - sizes[0]) / (sizes.at(-1) - sizes[0])) * (W - L - R), Y = (v) => T + (1 - v / top) * (H - T - B);
    const step = [10, 20, 25, 50, 100, 200, 500].map((x) => x * 1000).find((x) => top / x <= 5) || top;
    const grid = []; for (let v = 0; v <= top; v += step) grid.push(s('line', { class: 'scale-grid', x1: L, x2: W - R, y1: Y(v), y2: Y(v) }), s('text', { class: 'scale-axis', x: L - 8, y: Y(v) + 4, 'text-anchor': 'end' }, k(v)));
    // Two labels at the right-hand end must not sit on each other.
    const ends = sys.map((x) => ({ x, y: Y(x.pts.at(-1).tokens) })).sort((a, b) => a.y - b.y);
    if (ends[1].y - ends[0].y < 18) { const mid = (ends[0].y + ends[1].y) / 2; ends[0].y = mid - 9; ends[1].y = mid + 9; }
    const cross = s('line', { class: 'scale-cross', y1: T, y2: H - B, x1: -9, x2: -9 });
    plot.replaceChildren(s('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': 'Tokens per run by number of services. The table below has the same numbers.' }, grid,
      sizes.map((n) => s('text', { class: 'scale-axis', x: X(n), y: H - 10, 'text-anchor': 'middle' }, `${n} services`)), cross,
      sys.map((x) => s('g', { class: `scale-sys is-${x.name}` }, s('path', { d: x.pts.map((p, i) => `${i ? 'L' : 'M'}${X(p.services)} ${Y(p.tokens)}`).join(''), pathLength: 1 }), x.pts.map((p) => s('circle', { cx: X(p.services), cy: Y(p.tokens), r: 5 })))),
      ends.map((e) => s('text', { class: 'scale-name', x: W - R + 12, y: e.y + 4 }, NAMES[e.x.name]))));
    plot.onpointermove = (e) => {
      const x = e.clientX - plot.getBoundingClientRect().left, n = sizes.reduce((a, b) => (Math.abs(X(b) - x) < Math.abs(X(a) - x) ? b : a));
      cross.setAttribute('x1', X(n)); cross.setAttribute('x2', X(n)); tip.hidden = false;
      tip.textContent = `${n} services: ${sys.map((q) => { const p = q.pts.find((y) => y.services === n); return p ? `${NAMES[q.name]} ${k(p.tokens)} tokens, ${p.solved} of ${p.runs} solved` : ''; }).filter(Boolean).join(' / ')}`;
    };
    plot.onpointerleave = () => { cross.setAttribute('x1', -9); cross.setAttribute('x2', -9); tip.hidden = true; };
  }
  new ResizeObserver(draw).observe(plot);
  const cell = (x, n, f) => { const p = x.pts.find((y) => y.services === n); return h('td', { class: 'mono' }, p ? f(p) : 'n/a'); };
  return h('section', { class: 'res-scale' }, h('h3', null, 'When is an agent worth it?'),
    h('p', { class: 'res-sub' }, 'The same incidents, hidden inside larger systems. The extra services are generated, healthy and a little noisy. Tokens per run:'), plot, tip,
    h('div', { class: 'res-scroll', tabindex: 0, role: 'region', 'aria-label': 'Scale experiment results' }, h('table', { class: 'res-table' }, h('thead', null, h('tr', null, h('th', { scope: 'col' }, 'Services'), sys.flatMap((x) => [h('th', { scope: 'col' }, `${NAMES[x.name]}: solved`), h('th', { scope: 'col' }, 'Tokens')]))),
      h('tbody', null, sizes.map((n) => h('tr', null, h('th', { scope: 'row', class: 'mono' }, String(n)), sys.flatMap((x) => [cell(x, n, (p) => `${p.solved} of ${p.runs}`), cell(x, n, (p) => Math.round(p.tokens).toLocaleString('en-GB'))])))))));
}
