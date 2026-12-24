import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { normalise, BadRecording, serviceOf } from '../js/recording.js';
import { compile, stateAt, stopAt } from '../js/timeline.js';
import { prepare, severity, valueAt, healthAt, fmt } from '../js/metrics.js';

const dir = new URL('../data/', import.meta.url);
const files = JSON.parse(readFileSync(new URL('index.json', dir))).replays.map((r) => r.file);
const raw = (f) => JSON.parse(readFileSync(new URL(f, dir)));
const load = (f) => compile(normalise(raw(f)));

function freeze(o) { if (o && typeof o === 'object' && !Object.isFrozen(o)) { Object.freeze(o); Object.values(o).forEach(freeze); } return o; }

test('there is at least one recording and every listed file exists', () => {
  assert.ok(files.length > 0);
  const present = readdirSync(dir);
  for (const f of files) assert.ok(present.includes(f), f);
});

for (const f of files) {
  test(`${f}: forward, backward and random scrubbing agree`, () => {
    const tl = freeze(load(f));
    const at = Array.from({ length: 400 }, (_, i) => (tl.duration * i) / 399);
    const forward = at.map((t) => JSON.stringify(stateAt(tl, t)));
    const backward = [...at].reverse().map((t) => JSON.stringify(stateAt(tl, t))).reverse();
    assert.deepEqual(backward, forward);
    let s = 11;
    for (let k = 0; k < 1500; k++) { s = (s * 48271) % 2147483647; const i = s % at.length; assert.equal(JSON.stringify(stateAt(tl, at[i])), forward[i]); }
  });

  test(`${f}: evidence only grows, except when the process dies`, () => {
    const tl = load(f);
    let prev = stateAt(tl, 0);
    for (let t = 0; t <= tl.duration; t += 50) {
      const s = stateAt(tl, t);
      if (!s.crashed && !s.rebuilding && !prev.crashed && !prev.rebuilding) assert.ok(s.chips.length >= prev.chips.length && s.seen >= prev.seen, `at ${t}`);
      prev = s;
    }
    const end = stateAt(tl, tl.duration);
    assert.equal(end.kind, 'verdict');
    assert.equal(end.chips.length, tl.chipOrder.length);
    assert.deepEqual(end.cited, tl.citedIds);
  });

  test(`${f}: every stop can be reached and rests on itself`, () => {
    const tl = load(f);
    for (const s of tl.stops) assert.equal(stopAt(tl, s.rest).i, s.i);
    assert.equal(tl.stops.length, normalise(raw(f)).events.length + 2);
  });
}

const story = files.find((f) => { const k = raw(f).events.map((e) => e.kind); return k.includes('crash') && k.includes('resume'); });

test('a crash empties what the agent knows and the journal brings it back in order', { skip: !story }, () => {
  const tl = load(story);
  const crash = tl.stops.find((s) => s.kind === 'crash'), resume = tl.stops.find((s) => s.kind === 'resume');
  const before = stateAt(tl, crash.start - 1), dead = stateAt(tl, crash.rest), back = stateAt(tl, resume.rest);
  assert.ok(before.chips.length > 0);
  assert.equal(dead.chips.length, 0);
  assert.equal(dead.knownUpTo, 0);
  assert.deepEqual(back.chips, before.chips);
  let last = -1;
  for (let t = resume.start; t < resume.end; t += 40) { const s = stateAt(tl, t); assert.ok(s.journal.lines >= last); last = s.journal.lines; }
  assert.equal(last, back.journal.total);
});

const base = () => ({ run_id: 'r', model: 'm', meta: { id: 'x', start: '2026-01-01T00:00:00Z', end: '2026-01-01T00:10:00Z', alert: { title: 'T', service: 'a', fired_at: '2026-01-01T00:05:00Z' }, services: [{ name: 'a', depends_on: null }, { name: 'a-db' }] }, events: [] });

test('approval, denial and recovery are read from the notes', () => {
  const run = (approval, recheck) => {
    const d = base();
    d.events = [{ seq: 1, kind: 'approval', note: approval }, { seq: 2, kind: 'recheck', note: recheck }];
    const tl = compile(normalise(d));
    return stateAt(tl, tl.duration);
  };
  assert.equal(run('approved', 'recovered').approval, 'approved');
  assert.equal(run('approved', 'recovered').recheck, 'recovered');
  assert.equal(run('denied by owner', 'not recovered').approval, 'denied');
  assert.equal(run('denied', 'not recovered').recheck, 'not_recovered');
  assert.equal(run('approved by anurag', 'recovered: p99 is still settling').recheck, 'recovered');
  assert.equal(run('approved', 'not recovered').heal, 0);
});

test('damaged recordings are contained', () => {
  for (const bad of [null, 3, 'x', [], {}]) assert.throws(() => normalise(bad), BadRecording);
  const d = base();
  d.series = null; d.cited = [null, {}]; d.deploys = 'no'; d.config = null; d.report = null; d.truth = null; d.score = null;
  d.events = [null, { kind: 'nonsense' }, { kind: 'step' }, { kind: 'step', action: { tool: 'x', args: 'not json' }, result: { text: 5, refs: null } }, { kind: 'crash' }];
  const rec = normalise(d), tl = compile(rec);
  assert.equal(rec.report, null);
  assert.equal(rec.events.length, 3);
  for (let t = 0; t <= tl.duration; t += 100) stateAt(tl, t);
  const empty = compile(normalise(base()));
  assert.equal(stateAt(empty, empty.duration).kind, 'verdict');
});

test('a step finds the service it is about', () => {
  const rec = normalise({ ...base(), series: [{ id: 'M:a.x', service: 'a', name: 'x', points: [] }] });
  const ev = (args, refs = []) => ({ action: { args }, result: { refs } });
  assert.equal(serviceOf(rec, ev({ service: 'a-db' })), 'a-db');
  assert.equal(serviceOf(rec, ev({ query: '{service="a-db"}' })), 'a-db');
  assert.equal(serviceOf(rec, ev({ since: 'x' }, ['M:a.x'])), 'a');
  assert.equal(serviceOf(rec, ev({ q: 'a and a-db' })), '');
});

test('metrics: severity, lookup and formatting', () => {
  const pts = (vs) => vs.map((v, i) => ({ t: 1000 * i, v }));
  const lat = prepare({ id: 'M:a.latency_p99_ms', service: 'a', name: 'latency_p99_ms', unit: 'ms', points: pts([100, 102, 98, 100, 101, 900, 2000]) });
  assert.equal(severity(lat, 100), 0);
  assert.equal(severity(lat, 2000), 1);
  assert.equal(valueAt(lat, 5100), 900);
  assert.equal(valueAt(prepare({ points: [] }), 1), null);
  const hit = prepare({ id: 'h', service: 'c', name: 'hit_ratio', unit: 'ratio', points: pts([0.95, 0.96, 0.95, 0.1]) });
  assert.equal(severity(hit, 0.1), 1);
  assert.equal(healthAt([lat, hit], 6000).a.level, 'bad');
  assert.equal(fmt(1840, 'ms'), '1.8 s');
  assert.equal(fmt(0.19, 'ratio'), '19%');
  assert.equal(fmt(NaN), 'n/a');
});
