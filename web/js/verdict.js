// The agent's answer beside the truth. Rows appear one at a time; misses are as visible as hits.
import { h, icon, plural } from './dom.js';
import { causeName, causeNote, fixText } from './words.js';
import { describe } from './recording.js';

function headline(rec) {
  const s = rec.score, r = rec.report;
  if (!r) return ['No answer', 'The run ended without a report, so it counts as unsolved.'];
  if (s.solved) return ['Solved', r.cause === 'no_fault' ? 'It recognised a false alarm and left the system alone.' : 'Right service, right cause, and real, relevant evidence cited.'];
  const miss = [!s.service && 'the wrong service', !s.cause && 'the wrong cause', !s.evidence && 'evidence that does not cover what happened'].filter(Boolean);
  return ['Not solved', miss.length ? `The answer has ${miss.join(', ').replace(/, ([^,]*)$/, ' and $1')}.` : 'The scorer marked this run as unsolved.'];
}

export function createVerdict(host, tl, { sample, seek, next }) {
  const { rec } = tl, { report: r, truth, score } = rec;
  const [title, line] = headline(rec);
  const groups = truth.evidence.length, cited = new Set(tl.citedIds), covered = truth.evidence.filter((g) => g.some((id) => cited.has(id))).length;
  const row = (name, said, note, real, realNote, ok) => h('div', { class: 'vrow', role: 'row' },
    h('div', { class: 'vname', role: 'rowheader' }, name), h('div', { class: 'vcell', role: 'cell' }, h('span', { class: 'vlabel' }, 'Agent'), h('b', null, said), note && h('small', null, note)),
    h('div', { class: 'vcell', role: 'cell' }, h('span', { class: 'vlabel' }, 'Truth'), h('b', null, real), realNote && h('small', null, realNote)),
    h('div', { class: 'vmark', role: 'cell', 'data-ok': ok ? 'yes' : 'no' }, icon(ok ? 'check' : 'cross'), h('span', null, ok ? 'Right' : 'Wrong')));
  const rows = [
    h('header', { class: 'vhead', 'data-ok': score.solved ? 'yes' : 'no' }, h('span', { class: 'vseal' }, icon(score.solved ? 'check' : 'cross')), h('div', null, h('h2', { tabindex: -1 }, title), h('p', null, line))),
    row('Service', r?.service || 'No answer', '', truth.service || 'Not recorded', '', score.service),
    row('Cause', causeName(r?.cause), causeNote(r?.cause), causeName(truth.cause), causeNote(truth.cause), score.cause),
    row('Evidence', plural(tl.citedIds.length, 'piece') + ' cited', '', groups ? `${covered} of ${groups} key facts covered` : 'None required', '', score.evidence),
    row('Fix', fixText(r?.fix), '', fixText(truth.fix), '', score.fix),
    h('section', { class: 'vstory' }, h('h3', null, truth.name ? `What really happened: ${truth.name}` : 'What really happened'), h('p', null, truth.story || 'No account was recorded.')),
    h('section', { class: 'vproof' }, h('h3', null, 'What the agent cited'), tl.citedIds.length ? h('ul', null, r.evidence.map((c) => {
      const at = tl.chipAt.get(c.id) ?? tl.seenAt.get(c.id), d = describe(rec, c.id);
      return h('li', null, h(at ? 'button' : 'span', at ? { type: 'button', class: 'vchip mono', onclick: () => seek(tl.stops[at]), 'aria-label': `${c.id}, go to step ${at}` } : { class: 'vchip mono' }, icon(d.type), c.id.replace(/^M:/, '')), h('span', null, c.why || d.text || 'No reason given'));
    })) : h('p', null, 'Nothing was cited.')),
  ];
  const secs = Math.round(rec.events.reduce((a, e) => a + e.millis, 0) / 1000), tok = rec.usage.input + rec.usage.output;
  const facts = [plural(rec.events.filter((e) => e.kind === 'step').length, 'step'), secs && `${secs} s of work`, tok && `${tok.toLocaleString('en-GB')} tokens`, r?.confidence != null && `${Math.round(r.confidence * 100)}% sure of its answer`, rec.model].filter(Boolean);
  const foot = h('footer', { class: 'vfoot' }, h('p', { class: 'mono' }, facts.join('  /  '), sample && ' (invented sample numbers)'), h('div', { class: 'vactions' }, h('button', { class: 'btn btn-secondary btn-sm', type: 'button', onclick: () => seek(tl.stops[0], true) }, 'Watch again'), next && h('a', { class: 'btn btn-primary btn-sm', href: `#/replay/${next.file}` }, 'Next investigation', icon('arrow'))));
  const el = h('div', { class: 'verdict', hidden: true, role: 'region', 'aria-label': 'Verdict' }, h('div', { class: 'verdict-in' }, rows[0],
    h('div', { class: 'vtable', role: 'table', 'aria-label': 'Agent answer compared with the truth' }, rows.slice(1, 5)), h('div', { class: 'vmore' }, rows[5], rows[6]), foot));
  host.append(el);
  const order = [...rows.slice(1, 5), rows[0], h('i'), foot]; // answers first, then the mark
  return {
    el,
    update(st) {
      el.hidden = st.kind !== 'verdict';
      order.forEach((x, i) => x.classList.toggle('is-wait', st.verdictRows <= i));
      for (const x of rows.slice(5)) x.classList.toggle('is-wait', st.verdictRows < 6);
    },
  };
}
