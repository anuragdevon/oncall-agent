// Pure helpers that read health out of metric series. No metric name is assumed to exist:
// anything unrecognised is still charted, it just doesn't colour the map.

const ms = (t) => (typeof t === 'number' ? t : Date.parse(t));

const RULES = [
  [/^(latency|query|response|request)_p9\d/i, 'up', 6, 60], // a service's own latency is its headline
  // [pattern, direction, priority as a headline, floor for "how far is far"]
  [/p99|p95|latency|duration|response_time/i, 'up', 5, 60],
  [/error|fail|5xx|timeout|reject|refused|denied/i, 'up', 4, 2],
  [/hit_?(rate|ratio)|success|availability|^up$/i, 'down', 4, 0.1],
  [/wait|queue|backlog|lag|pending|lock/i, 'up', 3, 5],
  [/pool|conn/i, 'up', 3, 5],
  [/mem|heap|rss/i, 'up', 2, 60],
  [/cpu|disk/i, 'up', 2, 20],
  [/retr/i, 'up', 3, 5],
  [/restart/i, 'up', 2, 1],
];

const NEUTRAL = /limit|max|size|capacity/i;

export function ruleFor(series) {
  const name = String(series.name || '');
  if (NEUTRAL.test(name)) return null;
  const r = RULES.find(([re]) => re.test(name));
  return r ? { dir: r[1], prio: r[2], floor: r[3] } : null;
}

export function prepare(series) {
  const pts = (series.points || [])
    .map((p) => ({ t: ms(p.t), v: Number(p.v) }))
    .filter((p) => Number.isFinite(p.t) && Number.isFinite(p.v))
    .sort((a, b) => a.t - b.t);
  const head = pts.slice(0, Math.max(3, Math.ceil(pts.length * 0.2))).map((p) => p.v).sort((a, b) => a - b);
  const base = head.length ? head[head.length >> 1] : 0;
  const spread = head.length ? head[head.length - 1] - head[0] : 0;
  return { ...series, pts, base, spread, rule: ruleFor(series) };
}

export function valueAt(s, t) {
  const p = s.pts;
  if (!p.length) return null;
  if (t <= p[0].t) return p[0].v;
  let lo = 0, hi = p.length - 1;
  if (t >= p[hi].t) return p[hi].v;
  while (hi - lo > 1) { const m = (lo + hi) >> 1; if (p[m].t <= t) lo = m; else hi = m; }
  return p[t - p[lo].t <= p[hi].t - t ? lo : hi].v;
}

/** 0 = at its own baseline, 1 = far from it. */
export function severity(s, v) {
  if (v == null || !s.rule) return 0;
  const isShare = /^ratio$/i.test(s.unit || '');
  const floor = isShare && s.rule.dir === 'up' && s.base <= 1 && Math.max(...s.pts.map((p) => p.v)) <= 1 ? 0.03 : s.rule.floor;
  const delta = s.rule.dir === 'up' ? v - s.base : s.base - v;
  const far = s.rule.dir === 'up' ? Math.max(Math.abs(s.base) * 2.2, s.spread * 5, floor) : Math.max(Math.abs(s.base) * 0.5, s.spread * 4, 1e-9);
  return Math.min(1, Math.max(0, delta / far));
}

export const levelOf = (sev) => (sev >= 0.62 ? 'bad' : sev >= 0.28 ? 'warn' : 'ok');

/** service -> { sev, level, series, value } at time t. */
export function healthAt(prepared, t) {
  const out = {};
  for (const s of prepared) {
    const v = valueAt(s, t);
    if (v == null) continue;
    const sev = severity(s, v);
    const cur = (out[s.service] ||= { sev: 0, level: 'ok', series: null, value: null, prio: -1 });
    cur.sev = Math.max(cur.sev, sev);
    // A service in trouble shows the number that says so; otherwise its usual headline.
    const prio = (s.rule ? s.rule.prio : 0) + (levelOf(sev) === 'ok' ? 0 : 10 + sev * 10);
    if (prio > cur.prio) { cur.prio = prio; cur.series = s; cur.value = v; }
  }
  for (const k of Object.keys(out)) out[k].level = levelOf(out[k].sev);
  return out;
}

const trim = (x) => String(x).replace(/(\.\d*?)0+$/, '$1').replace(/\.$/, '');

export function fmt(v, unit = '') {
  if (v == null || !Number.isFinite(v)) return 'n/a';
  const u = unit.toLowerCase();
  if (u === 'ms') return Math.abs(v) >= 1000 ? `${trim((v / 1000).toFixed(1))} s` : v > 0 && v < 1 ? '<1 ms' : `${Math.round(v)} ms`;
  if (u === 'ratio') return `${trim((v * 100).toFixed(1))}%`;
  if (u === '%' || u === 'percent') return `${trim(v.toFixed(1))}%`;
  if (u === 'bytes') return Math.abs(v) >= 1 << 20 ? `${Math.round(v / (1 << 20))} MB` : `${Math.round(v / 1024)} kB`;
  const n = Math.abs(v) >= 100 ? Math.round(v).toLocaleString('en-GB') : trim(v.toFixed(Math.abs(v) < 10 ? 2 : 1));
  return u && u !== 'count' ? `${n} ${unit}` : n;
}

/** The few characters under a service on the map. */
export function headline(s, v) {
  const p = /(?:^|_)(p9\d)(?:_|$)/.exec(s.name || '');
  const label = p && /^(latency|query|response|request|db_query)_p9/.test(s.name) ? p[1] : /error/i.test(s.name) ? 'errors' : /hit/i.test(s.name) ? 'hits' : niceName(s);
  return `${label} ${fmt(v, s.unit)}`;
}

/** "latency_p99_ms" -> "latency p99" */
export const niceName = (s) => String(s.name || s.id || 'metric').replace(/_(ms|pct|percent|ratio|bytes|mb|total|count)$/i, '').replace(/[_.]+/g, ' ');
