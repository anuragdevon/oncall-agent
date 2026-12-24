// Turns an untrusted replay file into something safe to render. Missing parts become empty,
// never exceptions; a file with no usable incident at all is rejected with a readable message.
import { prepare } from './metrics.js';

const arr = (x) => (Array.isArray(x) ? x : []);
const obj = (x) => (x && typeof x === 'object' && !Array.isArray(x) ? x : {});
const str = (x) => (x == null ? '' : typeof x === 'string' ? x : JSON.stringify(x));
const time = (x) => { const t = Date.parse(x); return Number.isFinite(t) && t > 0 ? t : null; };

export class BadRecording extends Error {}

const KINDS = new Set(['step', 'rejected', 'crash', 'resume', 'approval', 'fix', 'recheck']);

const cleanFix = (f) => { f = obj(f); return { kind: str(f.kind) || 'none', service: str(f.service), key: str(f.key), value: str(f.value), reason: str(f.reason) }; };

function cleanReport(r) {
  if (!r || typeof r !== 'object') return null;
  return {
    service: str(r.service), cause: str(r.cause), summary: str(r.summary),
    evidence: arr(r.evidence).map((c) => ({ id: str(obj(c).id), why: str(obj(c).why) })).filter((c) => c.id),
    fix: cleanFix(r.fix), confidence: Number.isFinite(r.confidence) ? Math.min(1, Math.max(0, r.confidence)) : null,
  };
}

function cleanEvent(e, i) {
  e = obj(e);
  const a = e.action && typeof e.action === 'object' ? e.action : null;
  const r = e.result && typeof e.result === 'object' ? e.result : null;
  return {
    seq: Number.isFinite(e.seq) ? e.seq : i + 1,
    kind: str(e.kind), at: time(e.at), note: str(e.note), millis: Number(e.millis) || 0,
    action: a && { thought: str(a.thought), tool: str(a.tool), args: a.args ?? null },
    result: r && { text: str(r.text), refs: arr(r.refs).map(str).filter(Boolean), isError: !!r.is_error },
  };
}

export function normalise(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) throw new BadRecording('This recording is not a replay file.');
  const meta = obj(raw.meta), alert = obj(meta.alert), truth = obj(raw.truth);
  if (!meta.id && !raw.events) throw new BadRecording('This recording has no incident in it.');
  const series = arr(raw.series).filter((s) => s && s.id).map((s) => prepare({ id: str(s.id), service: str(s.service), name: str(s.name), unit: str(s.unit), points: arr(s.points) }));
  const times = series.flatMap((s) => (s.pts.length ? [s.pts[0].t, s.pts[s.pts.length - 1].t] : []));
  const firedAt = time(alert.fired_at);
  const start = time(meta.start) ?? (times.length ? Math.min(...times) : firedAt ?? 0);
  const end = Math.max(time(meta.end) ?? (times.length ? Math.max(...times) : start + 1), start + 1);
  let services = arr(meta.services).filter((s) => s && s.name).map((s) => ({ name: str(s.name), dependsOn: arr(s.depends_on).map(str) }));
  if (!services.length) services = [...new Set([...series.map((s) => s.service), str(alert.service)])].filter(Boolean).map((name) => ({ name, dependsOn: [] }));
  const events = arr(raw.events).map(cleanEvent).filter((e) => KINDS.has(e.kind));
  const lastConclusion = [...events].reverse().find((e) => e.kind === 'step' && e.action?.tool === 'conclude');
  const report = cleanReport(raw.report) ?? cleanReport(lastConclusion?.action.args);
  const score = obj(raw.score), usage = obj(raw.usage);
  return {
    runId: str(raw.run_id), model: str(raw.model) || 'unknown model',
    id: str(meta.id) || 'incident', start, end, services,
    alert: { title: str(alert.title) || 'Untitled alert', service: str(alert.service), detail: str(alert.detail), firedAt: firedAt ?? end },
    truth: {
      name: str(truth.name), service: str(truth.service), cause: str(truth.cause), story: str(truth.story), heldOut: !!truth.held_out,
      evidence: arr(truth.evidence).map((g) => arr(g).map(str)), fix: cleanFix(truth.fix),
    },
    series, events, report,
    cited: arr(raw.cited).map((l) => ({ id: str(l?.id), time: time(l?.time), service: str(l?.service), level: str(l?.level), msg: str(l?.msg) })).filter((l) => l.id),
    deploys: arr(raw.deploys).map((d) => ({ id: str(d?.id), time: time(d?.time), service: str(d?.service), version: str(d?.version), prev: str(d?.prev), summary: str(d?.summary) })).filter((d) => d.id),
    changes: arr(obj(raw.config).changes).map((c) => ({ id: str(c?.id), time: time(c?.time), service: str(c?.service), key: str(c?.key), old: str(c?.old), new: str(c?.new) })).filter((c) => c.id),
    score: { service: !!score.service, cause: !!score.cause, evidence: !!score.evidence, fix: !!score.fix, solved: !!score.solved },
    usage: { input: Number(usage.input_tokens) || 0, cached: Number(usage.cached_tokens) || 0, output: Number(usage.output_tokens) || 0, cost: Number(usage.estimated_cost_usd) || 0 },
  };
}

/** Everything the page can say about one evidence ID. */
export function describe(rec, id) {
  const line = rec.cited.find((l) => l.id === id);
  if (line) return { type: 'log', service: line.service, text: line.msg, level: line.level };
  const s = rec.series.find((x) => x.id === id);
  if (s) return { type: 'metric', service: s.service, text: s.name.replace(/_/g, ' ') };
  const d = rec.deploys.find((x) => x.id === id);
  if (d) return { type: 'deploy', service: d.service, text: `${d.prev} to ${d.version}: ${d.summary}` };
  const c = rec.changes.find((x) => x.id === id);
  if (c) return { type: 'config', service: c.service, text: `${c.key}: ${c.old} to ${c.new}` };
  return { type: id.startsWith('M:') ? 'metric' : id.startsWith('D') ? 'deploy' : id.startsWith('C') ? 'config' : 'log', service: id.startsWith('M:') ? id.slice(2).split('.')[0] : '', text: '' };
}

/** The line a tool printed for this ID, used when the recording has no separate copy of it. */
export function printedLine(rec, id) {
  for (const e of rec.events) {
    if (!e.result?.refs.includes(id)) continue;
    const ln = e.result.text.split('\n').find((x) => x.trimStart().startsWith(`${id} `));
    if (ln) return ln.trim().slice(id.length).trim().replace(/^[\d:.TZ-]+\s+/, '').replace(/^(debug|info|warn|warning|error)\s+/i, '').replace(new RegExp(`^(${rec.services.map((s) => s.name.replace(/[^\w-]/g, '.')).join('|') || '-'}) +`), '');
  }
  return '';
}

/** Which service a step was looking at, or '' when it looked at everything. */
export function serviceOf(rec, ev) {
  const names = rec.services.map((s) => s.name);
  const args = ev.action?.args;
  if (args && typeof args === 'object') {
    for (const k of ['service', 'svc', 'name']) if (names.includes(args[k])) return args[k];
  }
  const hit = names.filter((n) => new RegExp(`(^|[^\\w-])${n.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}($|[^\\w-])`).test(str(args)));
  if (hit.length === 1) return hit[0];
  if (hit.length > 1) return '';
  const from = new Set((ev.result?.refs || []).map((id) => describe(rec, id).service).filter((s) => names.includes(s)));
  return from.size === 1 ? [...from][0] : '';
}
