// Writes invented recordings in the replay format so the page can be built and tested before real
// ones exist. source.json marks them as samples, and the page labels them everywhere.
// Usage: node web/tools/make-fixtures.mjs [output dir]
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const out = process.argv[2] || join(dirname(fileURLToPath(import.meta.url)), '..', 'data');
mkdirSync(out, { recursive: true });

// Small seeded generator: the files are identical on every run.
let seed = 7;
const rnd = () => { seed = (seed * 1664525 + 1013904223) % 4294967296; return seed / 4294967296; };
const wobble = (v, share) => v * (1 + (rnd() - 0.5) * 2 * share);

const MODEL = 'sample-model';
const SERVICES = [
  { name: 'gateway', depends_on: ['orders'] },
  { name: 'orders', depends_on: ['payments', 'orders-db', 'catalog-cache'] },
  { name: 'payments', depends_on: ['cardnet'] },
  { name: 'cardnet', depends_on: [] },
  { name: 'orders-db', depends_on: [] },
  { name: 'catalog-cache', depends_on: [] },
];
const UNITS = { latency_p99_ms: 'ms', error_ratio: 'ratio', requests_per_s: 'req/s', pool_in_use: 'conns', hit_ratio: 'ratio', query_p99_ms: 'ms', memory_mb: 'MB' };
const NORMAL = {
  gateway: { latency_p99_ms: 180, error_ratio: 0.002, requests_per_s: 118 },
  orders: { latency_p99_ms: 140, error_ratio: 0.002 },
  payments: { latency_p99_ms: 95, error_ratio: 0.001, pool_in_use: 6 },
  cardnet: { latency_p99_ms: 60, error_ratio: 0.001 },
  'orders-db': { query_p99_ms: 9 },
  'catalog-cache': { hit_ratio: 0.96 },
};

const round = (v) => (Math.abs(v) < 2 ? Math.round(v * 10000) / 10000 : Math.round(v * 10) / 10);

function clock(day) {
  const zero = Date.parse(`${day}Z`);
  return (min) => new Date(zero + min * 60000).toISOString();
}

/** shape: { 'service.metric': (minute) => multiplier or absolute via {abs} } over 30 minutes. */
function metrics(at, shape) {
  const list = [];
  for (const [service, set] of Object.entries(NORMAL)) {
    for (const [name, normal] of Object.entries(set)) {
      const f = shape[`${service}.${name}`];
      const points = [];
      for (let m = 0; m <= 30; m += 0.5) points.push({ t: at(m), v: round(Math.min(UNITS[name] === 'ratio' ? 1 : Infinity, f ? f(m, normal) : wobble(normal, name === 'hit_ratio' ? 0.02 : 0.08))) });
      list.push({ id: `M:${service}.${name}`, service, name, unit: UNITS[name], points });
    }
  }
  return list;
}
const ramp = (from, over, peak) => (m, n) => wobble(m < from ? n : n + (peak - n) * Math.min(1, (m - from) / over) ** 1.4, 0.06);

let runMs = 0;
function events(at, startMin, list) {
  runMs = Date.parse(at(startMin));
  return list.map((e, i) => {
    const millis = e.millis ?? 2400 + Math.round(rnd() * 3800);
    runMs += millis;
    return { seq: i + 1, at: new Date(runMs).toISOString(), millis, ...e };
  });
}
const usage = () => ({ input_tokens: 5200 + Math.round(rnd() * 5000), cached_tokens: 4100, output_tokens: 140 + Math.round(rnd() * 160), estimated_cost_usd: 0.004 });
const step = (thought, tool, args, text, refs) => ({ kind: 'step', action: { thought, tool, args }, result: { text, refs }, usage: usage() });
const total = (evs) => evs.reduce((u, e) => { if (e.usage) for (const k in u) u[k] = Math.round((u[k] + e.usage[k]) * 1e4) / 1e4; return u; }, { input_tokens: 0, cached_tokens: 0, output_tokens: 0, estimated_cost_usd: 0 });
const config = (changes = []) => ({
  current: { payments: { pool_size: '20', cardnet_timeout_ms: '2000' }, orders: { payment_timeout_ms: '3000' }, gateway: { rate_limit_rps: '400' } },
  changes,
});

// ---------------------------------------------------------------- 1: crash, resume, fix, recheck
function leak() {
  const at = clock('2026-12-20T14:00:00');
  const series = metrics(at, {
    'gateway.latency_p99_ms': ramp(13, 8, 3150), 'gateway.error_ratio': ramp(16, 8, 0.19),
    'orders.latency_p99_ms': ramp(12, 8, 3040), 'orders.error_ratio': ramp(15, 8, 0.21),
    'payments.latency_p99_ms': ramp(11, 7, 2900), 'payments.error_ratio': ramp(14, 7, 0.27),
    'payments.pool_in_use': (m, n) => (m < 9 ? wobble(n, 0.15) : Math.min(20, n + (m - 9) * 2.1)),
  });
  const deploys = [
    { id: 'D1', time: at(2), service: 'catalog-cache', version: 'v0.9.4', prev: 'v0.9.3', summary: 'Longer expiry for product pages' },
    { id: 'D2', time: at(9), service: 'payments', version: 'v2.8.0', prev: 'v2.7.3', summary: 'Refund lookups go through the shared pool', diff: '+ conn := pool.Get(ctx)\n+ if order.Refunded { return nil }\n  defer conn.Release()' },
  ];
  const cited = [
    { id: 'L418', time: at(17.2), service: 'payments', level: 'error', msg: 'could not get a connection from the pool within 2000 ms', fields: { in_use: 20, size: 20 } },
    { id: 'L377', time: at(15.1), service: 'payments', level: 'warn', msg: 'refund lookup returned early', fields: { conn_released: false } },
  ];
  const report = {
    service: 'payments', cause: 'connection_leak',
    summary: 'Payments v2.8.0 returns early on refunded orders without giving its connection back. The pool fills to 20 of 20, new requests wait for a connection and checkout times out.',
    evidence: [
      { id: 'M:payments.pool_in_use', why: 'Connections in use climb from 6 to the limit of 20 and never fall.' },
      { id: 'D2', why: 'The climb starts when v2.8.0 goes out.' },
      { id: 'L377', why: 'The early return keeps its connection.' },
      { id: 'L418', why: 'Requests fail because no connection is free.' },
    ],
    fix: { kind: 'rollback', service: 'payments', value: 'v2.7.3', reason: 'The leak arrived with v2.8.0.' }, confidence: 0.92,
  };
  const evs = events(at, 24, [
    step('The gateway raised the alert, but it only passes requests on. I will compare latency along the whole path first.', 'query_metrics', { metric: 'latency_p99_ms' },
      'latency_p99_ms, last 30 min\nM:gateway.latency_p99_ms   180 -> 3,150 ms   up from 14:13\nM:orders.latency_p99_ms    140 -> 3,040 ms   up from 14:12\nM:payments.latency_p99_ms   95 -> 2,900 ms   up from 14:11\nM:cardnet.latency_p99_ms    60 -> 62 ms      flat',
      ['M:gateway.latency_p99_ms', 'M:orders.latency_p99_ms', 'M:payments.latency_p99_ms', 'M:cardnet.latency_p99_ms']),
    step('Payments slowed first, and the card network behind it is fine. The trouble starts inside payments.', 'search_logs', { query: '{service="payments"} level>=warn', limit: 5 },
      '5 of 212 lines\nL377 14:15:06 WARN  refund lookup returned early conn_released=false\nL391 14:15:48 WARN  waiting for a connection wait_ms=840\nL402 14:16:20 WARN  waiting for a connection wait_ms=1610\nL418 14:17:12 ERROR could not get a connection from the pool within 2000 ms in_use=20 size=20\nL423 14:17:15 ERROR charge failed: no connection order=88213',
      ['L377', 'L391', 'L402', 'L418', 'L423']),
    step('Requests are waiting for a connection. If the pool fills and never drains, something is holding on to them.', 'query_metrics', { service: 'payments', metric: 'pool_in_use' },
      'M:payments.pool_in_use\n14:00  6\n14:09  6\n14:12  12\n14:15  19\n14:16  20  (limit 20)\n14:30  20', ['M:payments.pool_in_use']),
    { kind: 'crash', note: 'kill -9 during the test run', millis: 0 },
    { kind: 'resume', note: 'Resumed from the journal at step 4. No step was repeated.', millis: 900 },
    step('The climb starts at 14:09. I will check what changed at that moment.', 'list_deploys', { since: '14:00' },
      'D1 14:02 catalog-cache v0.9.3 -> v0.9.4  Longer expiry for product pages\nD2 14:09 payments      v2.7.3 -> v2.8.0  Refund lookups go through the shared pool\n   + conn := pool.Get(ctx)\n   + if order.Refunded { return nil }\n     defer conn.Release()', ['D1', 'D2']),
    { kind: 'rejected', action: { thought: 'I have enough to answer.', tool: 'conclude', args: { service: 'payments', cause: 'connection_leak', evidence: [{ id: 'L999', why: 'pool exhausted' }] } }, note: 'The report cites L999, which no tool ever returned.', usage: usage() },
    { kind: 'step', action: { thought: 'The new code returns before it gives the connection back. That explains the steady climb, and every piece of evidence is one I have seen.', tool: 'conclude', args: report }, usage: usage() },
    { kind: 'approval', note: 'approved', millis: 6200 },
    { kind: 'fix', note: 'payments rolled back to v2.7.3', millis: 1800 },
    { kind: 'recheck', note: 'recovered: checkout p99 is back to 190 ms', millis: 15000 },
  ]);
  return {
    run_id: 'sample-run-1', model: MODEL,
    meta: { id: 'inc-03', start: at(0), end: at(24), services: SERVICES, alert: { title: 'Checkout is slow', service: 'gateway', detail: 'p99 latency above 2 s for 5 minutes', fired_at: at(20) } },
    truth: { id: 'inc-03', name: 'The refund that kept its connection', service: 'payments', cause: 'connection_leak', evidence: [['M:payments.pool_in_use'], ['D2'], ['L377', 'L418']], fix: { kind: 'rollback', service: 'payments', value: 'v2.7.3' }, held_out: false,
      story: 'Payments v2.8.0 added a shortcut for refunded orders. It returned before releasing its database connection, so each refund lost one. After seven minutes all 20 were gone and every checkout waited in line.' },
    series: series.map((s) => ({ ...s, points: s.points.filter((p) => p.t <= at(24)) })), cited, deploys, config: config(), events: evs, report,
    score: { service: true, cause: true, evidence: true, fix: true, solved: true }, usage: total(evs),
  };
}

// ---------------------------------------------------------------- 2: false alarm
function falseAlarm() {
  const at = clock('2026-12-21T02:00:00');
  const series = metrics(at, {
    'gateway.requests_per_s': (m, n) => wobble(n * 0.05, 0.3),
    'gateway.error_ratio': (m, n) => (m > 17.4 && m < 18.6 ? 0.02 : 0.002),
  });
  const cited = [{ id: 'L88', time: at(18), service: 'gateway', level: 'warn', msg: 'client closed the connection before the reply', fields: { client: 'uptime-check' } }];
  const report = {
    service: 'gateway', cause: 'no_fault',
    summary: 'Nothing is broken. At 02:18 traffic was about six requests a second, so one monitoring client hanging up was enough to cross the error threshold.',
    evidence: [
      { id: 'M:gateway.requests_per_s', why: 'Traffic is so low that a single error looks like a spike.' },
      { id: 'L88', why: 'The only error is a monitoring client that hung up.' },
      { id: 'M:gateway.latency_p99_ms', why: 'Latency never moved.' },
    ],
    fix: { kind: 'none', reason: 'The system is healthy.' }, confidence: 0.88,
  };
  const evs = events(at, 20, [
    step('An error spike with no other alert. I will check how much traffic there was, because small numbers make big percentages.', 'query_metrics', { service: 'gateway' },
      'M:gateway.requests_per_s   ~6 req/s   low, steady\nM:gateway.error_ratio      0.2% -> 2.0% at 02:18, back to 0.2% by 02:19\nM:gateway.latency_p99_ms   180 ms     flat', ['M:gateway.requests_per_s', 'M:gateway.error_ratio', 'M:gateway.latency_p99_ms']),
    step('Six requests a second means one or two failures cause this. Which requests failed?', 'search_logs', { query: '{service="gateway"} level>=warn' },
      '1 of 640 lines\nL88 02:18:02 WARN client closed the connection before the reply client=uptime-check', ['L88']),
    step('One monitoring client hung up. I will rule out a recent change before I call it a false alarm.', 'list_deploys', { since: '01:00' }, 'No deploys in this window.', []),
    { kind: 'step', action: { thought: 'Traffic was tiny, one client hung up, latency never moved and nothing changed. This is a false alarm.', tool: 'conclude', args: report }, usage: usage() },
  ]);
  return {
    run_id: 'sample-run-2', model: MODEL,
    meta: { id: 'inc-07', start: at(0), end: at(24), services: SERVICES, alert: { title: 'Error rate spike at the gateway', service: 'gateway', detail: 'error ratio above 1% for 30 seconds', fired_at: at(18.5) } },
    truth: { id: 'inc-07', name: 'The night-time false alarm', service: 'gateway', cause: 'no_fault', evidence: [['M:gateway.requests_per_s'], ['L88']], fix: { kind: 'none' }, held_out: false,
      story: 'Nothing was wrong. A monitoring client gave up early once, at an hour with almost no traffic, and the alert only looks at percentages.' },
    series: series.map((s) => ({ ...s, points: s.points.filter((p) => p.t <= at(24)) })), cited, deploys: [], config: config(), events: evs, report,
    score: { service: true, cause: true, evidence: true, fix: true, solved: true }, usage: total(evs),
  };
}

// ---------------------------------------------------------------- 3: wrong answer on a held-out incident
function missed() {
  const at = clock('2026-12-22T18:00:00');
  const series = metrics(at, {
    'gateway.latency_p99_ms': ramp(12, 5, 2300), 'orders.latency_p99_ms': ramp(11, 5, 2240), 'orders.error_ratio': ramp(13, 6, 0.09),
    'payments.latency_p99_ms': ramp(10, 5, 2080), 'cardnet.latency_p99_ms': ramp(10, 4, 1960),
    'orders-db.query_p99_ms': ramp(14, 6, 31),
  });
  const cited = [{ id: 'L240', time: at(15), service: 'orders-db', level: 'warn', msg: 'slow query: select * from order_items where order_id = $1', fields: { ms: 31 } }];
  const changes = [{ id: 'C1', time: at(4), service: 'gateway', key: 'rate_limit_rps', old: '350', new: '400', author: 'platform' }];
  const report = {
    service: 'orders-db', cause: 'slow_query',
    summary: 'Database queries became three times slower, which holds up orders and everything in front of it.',
    evidence: [
      { id: 'M:orders-db.query_p99_ms', why: 'Query time rises from 9 to 31 ms.' },
      { id: 'L240', why: 'The database logged a slow query.' },
    ],
    fix: { kind: 'restart', service: 'orders-db', reason: 'Clear the slow connections.' }, confidence: 0.61,
  };
  const evs = events(at, 24, [
    step('Orders is slow. I will start with its own errors.', 'search_logs', { query: '{service="orders"} level=error' },
      '3 of 97 lines\nL261 18:15:40 ERROR request timed out after 3000 ms\nL266 18:15:58 ERROR request timed out after 3000 ms\nL270 18:16:09 ERROR request timed out after 3000 ms', ['L261', 'L266', 'L270']),
    step('Timeouts, with no hint of where the time goes. The database is the usual suspect.', 'query_metrics', { service: 'orders-db' }, 'M:orders-db.query_p99_ms   9 -> 31 ms   up from 18:14', ['M:orders-db.query_p99_ms']),
    step('Queries are slower than before. I will look for a slow query in the log.', 'search_logs', { query: '{service="orders-db"}' }, '1 of 12 lines\nL240 18:15:00 WARN slow query: select * from order_items where order_id = $1 ms=31', ['L240']),
    step('Did a setting change around that time?', 'config_changes', { since: '18:00' }, 'C1 18:04 gateway rate_limit_rps 350 -> 400', ['C1']),
    { kind: 'step', action: { thought: 'The rate limit is unrelated. Slow queries line up with the timeouts, so I will answer with the database.', tool: 'conclude', args: report }, usage: usage() },
    { kind: 'approval', note: 'approved', millis: 4800 },
    { kind: 'fix', note: 'orders-db restarted', millis: 2600 },
    { kind: 'recheck', note: 'not recovered: checkout p99 is still 2.3 s', millis: 15000 },
  ]);
  return {
    run_id: 'sample-run-3', model: MODEL,
    meta: { id: 'inc-11', start: at(0), end: at(24), services: SERVICES, alert: { title: 'Orders are timing out', service: 'orders', detail: 'more than 5% of requests failed', fired_at: at(19) } },
    truth: { id: 'inc-11', name: 'The card network had a bad evening', service: 'cardnet', cause: 'external_dependency', evidence: [['M:cardnet.latency_p99_ms'], ['M:payments.latency_p99_ms']], fix: { kind: 'none' }, held_out: true,
      story: 'The outside card network took two seconds to answer. Payments waited for it and orders waited for payments. The database was a little slower because open orders piled up, which was a symptom.' },
    series: series.map((s) => ({ ...s, points: s.points.filter((p) => p.t <= at(24)) })), cited, deploys: [], config: config(changes), events: evs, report,
    score: { service: false, cause: false, evidence: false, fix: false, solved: false }, usage: total(evs),
  };
}

const files = [
  ['sample-inc-03.json', leak(), 'crash and resume'],
  ['sample-inc-07.json', falseAlarm(), 'a false alarm'],
  ['sample-inc-11.json', missed(), 'a wrong answer'],
];

// ---------------------------------------------------------------- invented eval counts
const DEV = ['inc-01', 'inc-02', 'inc-03', 'inc-04', 'inc-05', 'inc-06', 'inc-07', 'inc-08'];
const HELD = ['inc-09', 'inc-10', 'inc-11', 'inc-12'];
const row = (system, model, split, solved, extra) => {
  const ids = split === 'dev' ? DEV : HELD;
  const runs = ids.length * 3, n = solved.reduce((a, b) => a + b, 0);
  return { system, model, split, runs, solved: n, service: Math.min(runs, n + 2), cause: Math.min(runs, n + 1), evidence: n + (extra.ev ?? 1), fix: n - 1, errors: extra.errors ?? 0,
    avg_steps: extra.steps, avg_tokens: extra.tokens, avg_millis: extra.ms, by_incident: Object.fromEntries(ids.map((id, i) => [id, solved[i]])) };
};
const evals = [
  row('agent', MODEL, 'dev', [3, 2, 3, 3, 1, 3, 3, 2], { steps: 6.4, tokens: 48200, ms: 31500 }),
  row('baseline', MODEL, 'dev', [2, 1, 2, 3, 0, 2, 3, 1], { steps: 1, tokens: 21900, ms: 9400, ev: 0 }),
  row('agent', MODEL, 'held_out', [2, 3, 0, 2], { steps: 7.1, tokens: 53100, ms: 35200, errors: 1 }),
  row('baseline', MODEL, 'held_out', [2, 3, 1, 2], { steps: 1, tokens: 22800, ms: 9900, ev: 0 }),
];

const write = (name, data) => writeFileSync(join(out, name), JSON.stringify(data, null, 1) + '\n');
for (const [name, data] of files) write(name, data);
write('index.json', {
  generated: '2026-12-24T12:00:00Z',
  replays: files.map(([file, d, featured]) => ({ file, incident_id: d.meta.id, alert_title: d.meta.alert.title, name: d.truth.name, model: d.model, solved: d.score.solved, held_out: d.truth.held_out, steps: d.events.filter((e) => e.kind === 'step').length, featured })),
  evals,
});
write('source.json', { sample: true });
console.log(`Wrote ${files.length} sample recordings, index.json and source.json to ${out}`);
