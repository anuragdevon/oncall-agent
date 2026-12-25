// Loads the index and recordings. Every failure becomes a sentence the page can show.
import { normalise, BadRecording } from './recording.js';

// The built site names an absolute folder, so the page also works at /oncall without the last slash.
const DATA = new URL(document.querySelector('meta[name="data-base"]')?.content || 'data/', document.baseURI);

async function json(path) {
  let res;
  try { res = await fetch(new URL(path, DATA)); } catch { throw new BadRecording('The recording could not be downloaded. Check the connection and try again.'); }
  if (!res.ok) throw new BadRecording(res.status === 404 ? 'This recording does not exist.' : `The recording could not be loaded (${res.status}).`);
  try { return await res.json(); } catch { throw new BadRecording('This recording is damaged and cannot be read.'); }
}
export const SAFE = /^[\w-][\w.-]*\.json$/;
const cache = new Map();

export async function loadReplay(file) {
  if (!SAFE.test(file)) throw new BadRecording('This recording does not exist.');
  if (!cache.has(file)) cache.set(file, normalise(await json(file)));
  return cache.get(file);
}

const n = (x) => (Number.isFinite(x) ? x : 0);

export async function loadIndex() {
  // Data counts as real only when source.json says so.
  const [index, source] = await Promise.allSettled([json('index.json'), json('source.json')]);
  const sample = !(source.status === 'fulfilled' && source.value?.sample === false);
  const raw = index.status === 'fulfilled' && index.value && typeof index.value === 'object' ? index.value : {};
  const replays = (Array.isArray(raw.replays) ? raw.replays : []).filter((r) => r && SAFE.test(String(r.file))).map((r) => ({
    file: r.file, id: String(r.incident_id ?? ''), title: String(r.alert_title || 'Untitled alert'), model: String(r.model ?? ''),
    solved: !!r.solved, heldOut: !!r.held_out, steps: n(r.steps), featured: String(r.featured ?? ''),
  }));
  const evals = (Array.isArray(raw.evals) ? raw.evals : []).filter((e) => e && n(e.runs) > 0).map((e) => ({
    system: String(e.system), model: String(e.model), split: String(e.split), runs: n(e.runs), solved: n(e.solved), service: n(e.service), cause: n(e.cause),
    evidence: n(e.evidence), fix: n(e.fix), errors: n(e.errors), steps: n(e.avg_steps), tokens: n(e.avg_tokens), cost: n(e.avg_cost), ms: n(e.avg_millis),
    by: e.by_incident && typeof e.by_incident === 'object' ? e.by_incident : {},
  }));
  const scale = (Array.isArray(raw.scale) ? raw.scale : []).filter((p) => p && n(p.runs) > 0 && n(p.services) > 0).map((p) => ({ system: String(p.system), services: n(p.services), runs: n(p.runs), solved: n(p.solved), tokens: n(p.avg_tokens), cost: n(p.avg_cost) }));
  return { sample, replays, evals, scale, failed: index.status === 'rejected', generated: Date.parse(raw.generated) || 0 };
}

/** The recording the main button opens: the one with a crash if there is one. */
export const pickFeatured = (ix) => ix.replays.find((r) => /crash/i.test(r.featured)) || ix.replays.find((r) => r.featured) || ix.replays.find((r) => r.solved) || ix.replays[0] || null;
