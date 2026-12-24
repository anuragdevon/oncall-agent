// One small metric chart. The line is neutral; only the part far from normal turns red.
import { h, s } from './dom.js';
import { fmt, niceName, severity, levelOf, valueAt } from './metrics.js';
import { clockText } from './dom.js';
import { anim, GLIDE } from './motion.js';

const TOP = 14;

export function createChart(rec, series, { onPeek } = {}) {
  const now = h('span', { class: 'chart-val mono' });
  const plot = h('div', { class: 'chart-plot' });
  const el = h('figure', { class: 'chart', 'data-id': series.id }, h('figcaption', null, h('span', { class: 'chart-name' }, h('b', null, series.service), ` ${niceName(series)}`), now), plot);
  const pts = series.pts, last = pts[pts.length - 1];
  const vals = pts.map((p) => p.v), hi = Math.max(...vals, 0), lo = Math.min(...vals, hi * 0.0);
  const top = hi === lo ? hi + 1 : Math.max(hi * 1.06, series.base * 1.9); // flat series stay calm in the middle
  let W = 0, H = 92, line = null, cross = null, markers = {};
  const X = (t) => ((t - rec.start) / (rec.end - rec.start)) * W;
  const Y = (v) => TOP + (1 - (v - lo) / (top - lo)) * (H - TOP - 4);
  const read = (t) => { const v = t == null ? last?.v : valueAt(series, t); now.textContent = fmt(v, series.unit); now.dataset.level = levelOf(severity(series, v)); };

  function draw() {
    W = plot.clientWidth; H = Math.max(80, plot.clientHeight);
    if (!W || !pts.length) { if (!pts.length) plot.textContent = 'No points recorded'; return; }
    const d = pts.map((p, i) => `${i ? 'L' : 'M'}${X(p.t).toFixed(1)} ${Y(p.v).toFixed(1)}`).join('');
    let bad = '', open = false;
    pts.forEach((p, i) => {
      const b = levelOf(severity(series, p.v)) === 'bad';
      if (b) { const from = open || !i ? p : pts[i - 1]; bad += open ? `L${X(p.t).toFixed(1)} ${Y(p.v).toFixed(1)}` : `M${X(from.t).toFixed(1)} ${Y(from.v).toFixed(1)}L${X(p.t).toFixed(1)} ${Y(p.v).toFixed(1)}`; }
      open = b;
    });
    line = s('g', null, s('path', { class: 'chart-area', d: `${d}L${X(last.t)} ${H}L${X(pts[0].t)} ${H}Z` }), s('path', { class: 'chart-line', d, pathLength: 1 }), bad && s('path', { class: 'chart-line is-bad', d: bad }));
    cross = s('line', { class: 'chart-cross is-off', y1: 0, y2: H, x1: -9, x2: -9 });
    markers = {};
    const mark = (id, t, cls, label) => {
      if (!t || t < rec.start || t > rec.end) return null;
      const x = X(t), right = cls === 'is-change' ? x > 50 : x > W - 40; // changes read leftwards, alerts rightwards, so close ones don't collide
      return (markers[id] = s('g', { class: `mark ${cls}` }, s('line', { x1: x, x2: x, y1: 0, y2: H }), s('text', { x: x + (right ? -5 : 5), y: 9, 'text-anchor': right ? 'end' : 'start' }, label)));
    };
    plot.replaceChildren(s('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': `${series.service} ${niceName(series)}: from ${fmt(pts[0].v, series.unit)} to ${fmt(last.v, series.unit)}` },
      s('line', { class: 'chart-base', x1: 0, x2: W, y1: H - 0.5, y2: H - 0.5 }), line,
      rec.deploys.filter((x) => x.service === series.service).map((x) => mark(x.id, x.time, 'is-change', 'deploy')),
      rec.changes.filter((x) => x.service === series.service).map((x) => mark(x.id, x.time, 'is-change', 'config')),
      mark('alert', rec.alert.firedAt, 'is-alert', 'alert'), cross));
    sync(shown);
    read(null);
  }
  let shown = new Set();
  function sync(seen) {
    shown = seen;
    for (const [id, m] of Object.entries(markers)) {
      const on = id === 'alert' || seen.has(id);
      if (on && m.classList.contains('is-off') && m.isConnected) anim(m, [{ opacity: 0, transform: 'translateY(-10px)' }, { opacity: 1, transform: 'none' }], { dur: 500 });
      m.classList.toggle('is-off', !on);
    }
  }
  plot.addEventListener('pointermove', (e) => {
    if (!W) return;
    const x = Math.min(W, Math.max(0, e.clientX - plot.getBoundingClientRect().left)), t = rec.start + (x / W) * (rec.end - rec.start);
    onPeek?.(t);
  });
  plot.addEventListener('pointerleave', () => onPeek?.(null));
  const ro = new ResizeObserver(() => { if (plot.clientWidth !== W || Math.abs(plot.clientHeight - H) > 1) draw(); });
  ro.observe(plot);
  return {
    el, sync,
    peek(t) { read(t); if (!cross) return; const x = t == null ? -9 : X(t); cross.classList.toggle('is-off', t == null); cross.setAttribute('x1', x); cross.setAttribute('x2', x); plot.title = t == null ? '' : clockText(t); },
    enter(delay) {
      anim(el, [{ opacity: 0, transform: 'translateY(10px)' }, { opacity: 1, transform: 'none' }], { delay });
      requestAnimationFrame(() => { const l = plot.querySelector('.chart-line'); if (!l) return;
        anim(l, [{ strokeDasharray: '1 1', strokeDashoffset: 1 }, { strokeDasharray: '1 1', strokeDashoffset: 0 }], { dur: 1000, delay, ease: GLIDE });
        for (const p of plot.querySelectorAll('.is-bad, .chart-area')) anim(p, [{ opacity: 0 }, { opacity: 0, offset: 0.7 }, { opacity: 1 }], { dur: 1300, delay }); });
    },
    destroy() { ro.disconnect(); },
  };
}
