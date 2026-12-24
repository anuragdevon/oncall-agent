// The replay's single source of truth: state = stateAt(timeline, position).
// Nothing here remembers a previous position, so scrubbing forwards, backwards or at random
// always lands on the same picture. The UI only animates between two of these states.
import { serviceOf } from './recording.js';

const clamp = (x, a = 0, b = 1) => Math.min(b, Math.max(a, x));
const words = (s) => (s ? s.trim().split(/\s+/).length : 0);
const MAX_CHIPS_PER_STEP = 6;
const TARGET_MS = 150_000;

/** The board can't hold 400 log lines. Keep what is cited later, then fill in reading order. */
function chipsFor(refs, cited) {
  const uniq = [...new Set(refs)];
  const keep = new Set(uniq.filter((id) => cited.has(id)).slice(0, MAX_CHIPS_PER_STEP));
  for (const id of uniq) { if (keep.size >= Math.min(3, uniq.length)) break; keep.add(id); }
  return uniq.filter((id) => keep.has(id));
}

function phasesFor(ev) {
  switch (ev.kind) {
    case 'crash': return [['cut', 1000], ['dark', 2400]];
    case 'resume': return [['rebuild', 3800], ['back', 1200]];
    case 'approval': return [['wait', 2600], ['decide', 1800]];
    case 'fix': return [['run', 2600], ['done', 900]];
    case 'recheck': return [['check', 2200], ['outcome', 2200]];
    case 'rejected': return [['think', 1600], ['refuse', 2400]];
    default: {
      const think = clamp(900 + words(ev.action?.thought) * 95, 1500, 4000);
      if (ev.action?.tool === 'conclude') return [['think', think], ['conclude', 4200]];
      const lines = (ev.result?.text || '').split('\n').length;
      return [['think', think], ['call', 900], ['result', clamp(1300 + lines * 110, 1700, 3000)], ['collect', ev.result?.refs.length ? 1500 : 500]];
    }
  }
}

// The recorder starts these notes with the outcome; anything else is read cautiously.
const denied = (n) => !/^\s*approved\b/i.test(n);
export const notRecovered = (n) => !/^\s*(recovered|healthy)\b/i.test(n);

export function compile(rec) {
  const cited = new Set((rec.report?.evidence || []).map((c) => c.id));
  const stops = [{ i: 0, kind: 'alert', phases: [['unfold', 5200], ['fired', 2200]], service: rec.alert.service }];
  const seenAt = new Map(), chipAt = new Map(), chartAt = new Map();
  let last = '';
  rec.events.forEach((ev, k) => {
    const i = k + 1;
    const looks = ev.kind === 'step' && ev.action?.tool !== 'conclude';
    let service = '';
    if (looks) service = serviceOf(rec, ev);
    else if (ev.kind === 'step') service = rec.report?.service || '';
    else if (['approval', 'fix', 'recheck'].includes(ev.kind)) service = rec.report?.fix.service || rec.report?.service || '';
    else service = last;
    last = service;
    const refs = ev.result?.refs || [];
    const fresh = refs.filter((id) => !seenAt.has(id));
    for (const id of fresh) seenAt.set(id, i);
    const chips = chipsFor(fresh, cited);
    for (const id of chips) chipAt.set(id, i);
    for (const id of refs) if (!chartAt.has(id) && rec.series.some((s) => s.id === id)) chartAt.set(id, i);
    stops.push({ i, kind: ev.kind, ev, phases: phasesFor(ev), service, chips, fresh: [...new Set(fresh)] });
  });
  stops.push({ i: stops.length, kind: 'verdict', phases: [['reveal', 5200], ['rest', 600]], service: '' });

  // Long recordings are quickened evenly rather than cut.
  const natural = stops.reduce((n, s) => n + s.phases.reduce((m, p) => m + p[1], 0), 0);
  const squeeze = Math.max(0.45, Math.min(1, TARGET_MS / natural));
  let t = 0;
  for (const s of stops) {
    s.start = t;
    s.phases = s.phases.map(([name, dur]) => { const p = { name, start: t, dur: Math.round(dur * squeeze) }; t += p.dur; return p; });
    s.end = t;
    // Where "step to this event" lands: everything about it is on screen.
    s.rest = s.kind === 'crash' ? s.end - 60 : s.end - 1;
  }
  const chartOrder = [...chartAt.keys()];
  return { rec, stops, duration: t, seenAt, chipAt, chartAt, chipOrder: [...chipAt.keys()], chartOrder, citedIds: [...cited] };
}

export function stopAt(tl, t) {
  let lo = 0, hi = tl.stops.length - 1;
  while (lo < hi) { const m = (lo + hi + 1) >> 1; if (tl.stops[m].start <= t) lo = m; else hi = m - 1; }
  return tl.stops[lo];
}

export function stateAt(tl, position) {
  const { rec, stops } = tl;
  const t = clamp(position, 0, tl.duration);
  const stop = stopAt(tl, t);
  const phase = [...stop.phases].reverse().find((p) => t >= p.start) || stop.phases[0];
  const p = phase.dur ? clamp((t - phase.start) / phase.dur) : 1;
  const i = stop.i;
  const past = (kind, name) => {
    const s = stops.find((x) => x.kind === kind && x.i <= i);
    if (!s) return 0;
    if (s.i < i || stops.some((x) => x.kind === kind && x.i < i)) return 2; // finished
    return stop.phases.findIndex((x) => x.name === name) <= stop.phases.indexOf(phase) ? 2 : 1;
  };

  // A dead process knows nothing. While it rebuilds, it knows what the journal has replayed so far.
  const crashed = stop.kind === 'crash';
  const rebuilding = stop.kind === 'resume' && phase.name === 'rebuild';
  const journalTotal = stop.kind === 'crash' || stop.kind === 'resume' ? stops.filter((s) => s.i > 0 && s.i < i && s.kind !== 'crash').length : 0;
  const journalLines = stop.kind === 'resume' ? (rebuilding ? Math.floor(clamp(p / 0.9) * journalTotal) : journalTotal) : 0;
  const journalled = stops.filter((s) => s.i > 0 && s.i < i && s.kind !== 'crash').slice(0, journalLines);
  const knownUpTo = crashed ? 0 : rebuilding ? (journalled.length ? journalled[journalled.length - 1].i : 0) : i;
  const landed = (at) => at < i ? at <= knownUpTo : at === i && !crashed && !rebuilding && (phase.name === 'collect' || !['think', 'call', 'result'].includes(phase.name));
  const drawn = (at) => at < i ? at <= knownUpTo : at === i && (phase.name === 'result' || phase.name === 'collect');

  const concluded = stops.some((s) => s.kind === 'step' && s.ev.action?.tool === 'conclude' && (s.i < i || (s.i === i && phase.name === 'conclude')));
  const approvalStop = stops.filter((s) => s.kind === 'approval' && s.i <= i).pop();
  const fixPart = past('fix', 'done'), checkPart = past('recheck', 'outcome');
  const recheckStop = stops.filter((s) => s.kind === 'recheck' && s.i <= i).pop();
  const isVerdict = stop.kind === 'verdict';
  const recovered = checkPart === 2 && !!recheckStop && !notRecovered(recheckStop.ev.note);

  return {
    t, index: i, kind: stop.kind, phase: phase.name, p,
    clock: stop.kind === 'alert' && phase.name === 'unfold' ? rec.start + (rec.end - rec.start) * p : rec.end,
    fired: stop.kind !== 'alert' || phase.name !== 'unfold' || rec.start + (rec.end - rec.start) * p >= rec.alert.firedAt,
    knownUpTo,
    crashed, rebuilding,
    journal: stop.kind === 'resume' || (crashed && phase.name === 'dark') ? { lines: journalLines, total: journalTotal } : null,
    focus: crashed || rebuilding || isVerdict || stop.kind === 'alert' ? '' : stop.service,
    scanning: stop.kind === 'step' && !stop.service && !concluded,
    seen: [...tl.seenAt.values()].filter(landed).length,
    chips: tl.chipOrder.filter((id) => landed(tl.chipAt.get(id))),
    charts: tl.chartOrder.filter((id) => drawn(tl.chartAt.get(id))),
    cited: concluded && !crashed && !rebuilding ? tl.citedIds : [],
    concluded,
    approval: !approvalStop ? '' : approvalStop.i === i && phase.name === 'wait' ? 'waiting' : denied(approvalStop.ev.note) ? 'denied' : 'approved',
    fix: ['', 'running', 'done'][fixPart],
    recheck: checkPart === 0 ? '' : checkPart === 1 ? 'checking' : recovered ? 'recovered' : 'not_recovered',
    heal: !recovered ? 0 : stop.kind === 'recheck' ? p : 1,
    verdictRows: isVerdict ? (phase.name === 'rest' ? 7 : Math.floor(p * 7.99)) : 0,
  };
}

/** The part of a state that decides which elements exist, for cheap change checks. */
export const signature = (s) => JSON.stringify([s.index, s.phase, s.knownUpTo, s.chips.length, s.charts.length, s.cited.length, s.journal?.lines, s.fired, s.verdictRows]);
