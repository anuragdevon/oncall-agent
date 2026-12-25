// Results are drawn from index.json and nothing else. Sentences are computed, whoever wins.
import { h, icon, plural } from './dom.js';
import { splitName } from './words.js';
import { renderScale } from './scale.js';

const groupBy = (xs, f) => xs.reduce((m, x) => m.set(f(x), [...(m.get(f(x)) || []), x]), new Map());
const sysName = (s) => (s === 'agent' ? 'Agent' : s === 'baseline' ? 'One-prompt baseline' : s);
const secs = (ms) => (ms ? `${(ms / 1000).toFixed(ms < 10000 ? 1 : 0)} s` : 'n/a');

const MEASURES = [
  ['Right service', (e) => `${e.service} of ${e.runs}`], ['Right cause', (e) => `${e.cause} of ${e.runs}`], ['Relevant evidence cited', (e) => `${e.evidence} of ${e.runs}`], ['Right fix', (e) => `${e.fix} of ${e.runs}`],
  ['Gave no answer', (e) => String(e.errors)], ['Steps per run', (e) => e.steps.toFixed(1)], ['Tokens per run, cached included', (e) => Math.round(e.tokens).toLocaleString('en-GB')], ['Estimated cost, first run', (e) => (e.cost ? `$${e.cost.toFixed(4)}` : 'n/a')], ['Time per run', (e) => secs(e.ms)],
];

// The sets hold a handful of incidents, and repeated runs of one incident are not independent. So a
// gap in runs is described, never declared a win.
export function compare(a, b) {
  if (!a || !b) return 'Only one system has been measured on this set so far.';
  const ra = a.solved / a.runs, rb = b.solved / b.runs, n = Math.max(Object.keys(a.by).length, Object.keys(b.by).length);
  if (Math.abs(ra - rb) < 1e-9) return 'The agent and the baseline did equally well here.';
  return `The ${ra > rb ? 'agent' : 'baseline'} is ahead, but ${n ? `${plural(n, 'incident')} ${n === 1 ? 'is' : 'are'}` : 'this is'} too few to say which is better.`;
}

const dots = (e) => h('span', { class: 'dots', 'aria-hidden': 'true' }, Array.from({ length: Math.min(e.runs, 120) }, (_, i) => h('i', { class: i < e.solved ? 'on' : '', vars: { '--d': `${i * 12}ms` } })));

function card(split, model, rows) {
  const a = rows.find((x) => x.system === 'agent'), b = rows.find((x) => x.system === 'baseline'), list = [a, b, ...rows.filter((x) => x !== a && x !== b)].filter(Boolean);
  return h('article', { class: 'res-card' }, h('header', null, h('h3', null, splitName(split)), h('span', { class: 'mono' }, model)), split === 'held_out' && h('p', { class: 'res-sub' }, 'Nobody tuned the agent against these.'),
    h('div', { class: 'res-pair' }, list.map((e) => h('div', { class: 'res-sys', 'data-system': e.system }, h('h4', null, sysName(e.system)), h('p', { class: 'res-big mono' }, h('b', null, String(e.solved)), ` of ${e.runs}`), h('p', { class: 'res-lab' }, Object.keys(e.by).length ? `runs solved, on ${plural(Object.keys(e.by).length, 'incident')}` : 'runs solved'), dots(e)))),
    h('p', { class: 'res-say' }, compare(a, b)),
    h('table', { class: 'res-table' }, h('thead', null, h('tr', null, h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, 'Measure')), list.map((e) => h('th', { scope: 'col' }, e.system === 'baseline' ? 'Baseline' : sysName(e.system))))),
      h('tbody', null, MEASURES.map(([name, f]) => h('tr', null, h('th', { scope: 'row' }, name), list.map((e) => h('td', { class: 'mono' }, f(e))))))));
}

function grid(ix) {
  const rows = ix.evals.filter((e) => Object.keys(e.by).length); if (!rows.length) return null;
  const heldIds = new Set([...rows.filter((e) => e.split === 'held_out').flatMap((e) => Object.keys(e.by)), ...ix.replays.filter((r) => r.heldOut).map((r) => r.id)]);
  const ids = [...new Set(rows.flatMap((e) => Object.keys(e.by)))].sort((a, b) => heldIds.has(a) - heldIds.has(b) || a.localeCompare(b, 'en', { numeric: true }));
  const systems = [...groupBy(rows, (e) => `${e.system}\u0000${e.model}`).values()];
  const cell = (set, id) => { const e = set.find((x) => id in x.by); if (!e) return h('td', null, h('span', { class: 'cell is-none' }, 'n/a')); const per = Math.round(e.runs / Object.keys(e.by).length), got = Number(e.by[id]) || 0; return h('td', null, h('span', { class: 'cell mono', 'data-share': got >= per ? 'all' : got ? 'some' : 'none' }, `${got}/${per}`)); };
  const multi = new Set(rows.map((e) => e.model)).size > 1;
  return h('div', { class: 'res-grid' }, h('h3', null, 'Incident by incident'), h('p', { class: 'res-sub' }, 'Runs solved for each incident. Rows with an arrow have a recording to watch.'),
    h('div', { class: 'res-scroll', tabindex: 0, role: 'region', 'aria-label': 'Results by incident' }, h('table', { class: 'by' }, h('thead', null, h('tr', null, h('th', { scope: 'col' }, 'Incident'), systems.map((x) => h('th', { scope: 'col' }, x[0].system === 'baseline' ? 'Baseline' : sysName(x[0].system), multi && h('small', null, x[0].model))))), h('tbody', null, ids.map((id) => { const r = ix.replays.find((x) => x.id === id); const name = [h('span', { class: 'mono' }, id), r && h('span', { class: 'by-title' }, r.title), heldIds.has(id) && h('span', { class: 'pill pill-muted' }, 'Held out')]; return h('tr', null, h('th', { scope: 'row' }, r ? h('a', { href: `#/replay/${r.file}` }, name, icon('arrow')) : h('span', null, name)), systems.map((x) => cell(x, id))); })))));
}

export function renderResults(host, ix) {
  if (!ix.evals.length) { host.replaceChildren(h('div', { class: 'empty' }, h('h3', null, ix.failed ? 'The results could not be loaded' : 'No results yet'), h('p', null, ix.failed ? 'Reload the page to try again.' : 'The scored runs have not been published. This section fills in by itself when they are.'))); return; }
  const cards = [...groupBy(ix.evals, (e) => `${e.split}\u0000${e.model}`).values()].map((rows) => card(rows[0].split, rows[0].model, rows));
  const runs = ix.evals.reduce((n, e) => n + e.runs, 0);
  host.replaceChildren(ix.sample ? h('p', { class: 'sample-strip' }, h('b', null, 'Sample data. '), 'These numbers are invented to show how the page works. They are not real results.') : '', h('div', { class: 'res-cards' }, cards), renderScale(ix.scale) || '', grid(ix) || '', h('p', { class: 'res-foot' }, `${plural(runs, 'scored run')}. A run counts as solved when the service, the cause and the evidence are all right. Runs with no answer count as unsolved. The incidents are staged and fairly clear-cut, so these scores say little about real outages. Times were measured with several runs at once.`));
  const io = new IntersectionObserver((es) => es.forEach((e) => { if (e.isIntersecting) { e.target.classList.add('is-in'); io.unobserve(e.target); } }), { threshold: 0.25 });
  cards.forEach((c) => io.observe(c));
}
