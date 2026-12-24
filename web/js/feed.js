// The column of steps. Every card is built once; state only decides what shows.
import { h, icon, clockText } from './dom.js';
import { anim, calm, EASE } from './motion.js';
import { notRecovered } from './timeline.js';
import { fixText, causeName } from './words.js';

const ID = /\b(?:L\d+|D\d+|C\d+)\b|M:[\w-]+\.[\w-]+/g;
const MAX_LINES = 160;

function resultLines(text, refs) {
  const known = new Set(refs), lines = text.split('\n');
  const out = lines.slice(0, MAX_LINES).map((ln) => {
    const el = h('span', { class: 'ln' }); let at = 0;
    for (const m of ln.matchAll(ID)) {
      if (!known.has(m[0])) continue;
      el.append(ln.slice(at, m.index), h('span', { class: 'ref', 'data-ref': m[0] }, m[0])); at = m.index + m[0].length;
    }
    el.append(ln.slice(at) || (at ? '' : '\u00a0'));
    return el;
  });
  if (lines.length > MAX_LINES) out.push(h('span', { class: 'ln' }, `${lines.length - MAX_LINES} more lines not shown`));
  return out;
}
const argText = (a) => (a == null ? '' : typeof a === 'string' ? a : Object.entries(a).map(([k, v]) => `${k}: ${typeof v === 'string' ? v : JSON.stringify(v)}`).join('   '));

const HEAD = {
  alert: ['bell', 'Alert'], crash: ['power', 'Agent process killed'], resume: ['journal', 'Picked up from the journal'],
  approval: ['person', 'A person decides'], fix: ['wrench', 'Running the fix'], recheck: ['pulse', 'Checking the shop again'],
};

function buildCard(tl, stop, seek) {
  const { rec } = tl, ev = stop.ev, parts = {};
  const concl = ev?.action?.tool === 'conclude' && stop.kind === 'step';
  const late = tl.stops.some((x) => x.kind === 'approval' && x.i < stop.i);
  const refused = stop.kind === 'rejected' && (late ? ['The fix did not run', 'The agent stops here and leaves it to a person.'] : ev.action?.tool === 'conclude' ? ['Answer refused', 'The loop checks every answer. The agent has to try again.'] : ['Step refused', 'The loop checks every choice. The agent has to try again.']);
  const [ic, label] = refused ? ['close', refused[0]] : HEAD[stop.kind] || (concl ? ['flag', 'The answer'] : ['', '']);
  const thought = ev?.action?.thought;
  if (thought) { const seen = h('span'), rest = h('span', { class: 'unsaid' }); parts.words = { seen, rest, all: thought.split(/(?<=\s)/) }; parts.thought = h('p', { class: thought.length > 150 ? 'thought is-long' : 'thought' }, seen, rest); }
  const body = [];
  if (stop.kind === 'alert') body.push(h('p', { class: 'thought' }, rec.alert.title), h('p', { class: 'sub' }, [rec.alert.service, rec.alert.detail].filter(Boolean).join(': ')), h('p', { class: 'sub mono' }, `fired ${clockText(rec.alert.firedAt)} UTC`));
  if (parts.thought) body.push(parts.thought);
  if (stop.kind === 'step' && !concl) {
    parts.call = h('div', { class: 'call mono' }, h('b', null, ev.action?.tool || 'unknown tool'), h('span', null, argText(ev.action?.args)));
    parts.result = h('div', { class: `result mono${ev.result?.isError ? ' is-error' : ''}`, tabindex: 0, role: 'region', 'aria-label': 'Tool result' }, ev.result ? resultLines(ev.result.text || 'Empty result', ev.result.refs) : h('span', { class: 'ln' }, 'No result was recorded'));
    body.push(parts.call, parts.result);
    if (stop.fresh.length > stop.chips.length) { parts.more = h('p', { class: 'sub more' }, `${stop.fresh.length} new evidence IDs seen here, ${stop.chips.length} shown on the board`); body.push(parts.more); }
  }
  if (concl) {
    const r = rec.report;
    parts.answer = h('div', { class: 'answer' }, r ? [h('p', { class: 'answer-top' }, h('b', null, causeName(r.cause)), ' in ', h('b', null, r.service || 'no service')), h('p', { class: 'sub' }, r.summary)] : h('p', { class: 'sub' }, 'The report is missing.'));
    body.push(parts.answer);
  }
  if (stop.kind === 'rejected') { parts.note = h('p', { class: 'refusal' }, ev.note || 'The loop refused this action.'); body.push(parts.note, h('p', { class: 'sub' }, refused[1])); }
  if (stop.kind === 'crash') body.push(h('p', { class: 'thought' }, 'Everything it held in memory is gone.'), h('p', { class: 'sub' }, ev.note));
  if (stop.kind === 'resume') body.push(h('p', { class: 'thought' }, 'It read its own journal and carried on.'), h('p', { class: 'sub' }, ev.note));
  if (stop.kind === 'approval') {
    parts.gate = h('p', { class: 'outcome' });
    body.push(h('p', { class: 'thought' }, `The agent asks: ${fixText(rec.report?.fix).replace(/^./, (c) => c.toLowerCase())}?`), h('p', { class: 'sub' }, 'It cannot change anything until a person says yes.'), parts.gate);
  }
  if (stop.kind === 'fix') { parts.bar = h('i'); parts.fixed = h('p', { class: 'outcome' }); body.push(h('p', { class: 'thought' }, fixText(rec.report?.fix)), h('div', { class: 'bar' }, parts.bar), parts.fixed); }
  if (stop.kind === 'recheck') { parts.check = h('p', { class: 'outcome' }); body.push(h('p', { class: 'thought' }, 'Did it work?'), parts.check); }
  const head = h('button', { class: 'card-head', type: 'button', onclick: () => seek(stop) }, h('span', { class: 'num mono' }, ic ? icon(ic) : String(stop.i)), h('span', { class: 'head-tx' }, label || `Step ${stop.i}`), h('span', { class: 'head-short' }, thought || ev?.note || rec.alert.title));
  const el = h('li', { class: 'step', 'data-kind': concl ? 'answer' : stop.kind }, head, h('div', { class: 'step-body' }, body));
  return { el, parts, stop };
}

export function createFeed(host, tl, seek) {
  const list = h('ol', { class: 'feed-list' });
  host.append(list);
  const cards = tl.stops.filter((x) => x.kind !== 'verdict').map((st) => buildCard(tl, st, seek));
  list.append(...cards.map((c) => c.el));
  let key = '';

  function phaseParts(c, st, isNow) {
    const { parts, stop } = c, order = stop.phases.map((x) => x.name), at = isNow ? order.indexOf(st.phase) : 99;
    const vis = (el, name) => el && el.classList.toggle('is-wait', at < order.indexOf(name));
    vis(parts.call, 'call'); vis(parts.result, 'result'); vis(parts.more, 'collect'); vis(parts.answer, 'conclude'); vis(parts.note, 'refuse');
    c.el.classList.toggle('is-collected', at >= order.indexOf('collect') && order.includes('collect'));
    if (parts.gate) { const w = isNow && st.phase === 'wait'; const ok = st.approval === 'approved'; parts.gate.dataset.tone = w ? '' : ok ? 'good' : 'bad'; parts.gate.replaceChildren(icon(w ? 'lock' : ok ? 'unlock' : 'lock'), w ? 'Waiting for a person' : stop.ev.note.replace(/^./, (x) => x.toUpperCase()) || 'Decided'); }
    if (parts.fixed) { const d = at >= 1; parts.fixed.replaceChildren(d ? icon('check') : '', d ? stop.ev.note || 'Done' : 'Running on the live shop'); }
    if (parts.check) {
      const d = at >= 1, ok = !isNow || st.recheck === 'recovered';
      const good = d && (isNow ? ok : !notRecovered(stop.ev.note));
      parts.check.dataset.tone = d ? (good ? 'good' : 'bad') : ''; parts.check.replaceChildren(d ? icon(good ? 'check' : 'cross') : icon('pulse'), d ? stop.ev.note || (good ? 'Recovered' : 'Not recovered') : 'Measuring');
    }
  }
  return {
    cards,
    current: () => cards.find((c) => c.el.dataset.when === 'now')?.el || null,
    refEl: (id) => cards.find((c) => c.el.dataset.when === 'now')?.el.querySelector(`[data-ref="${CSS.escape(id)}"]`) || null,
    /** Called every frame: the parts that move with progress inside a phase. */
    tick(st) {
      const c = cards[st.index]; if (!c) return;
      if (c.parts.words) {
        const w = c.parts.words, n = st.phase === 'think' ? Math.ceil(w.all.length * Math.min(1, st.p / 0.8)) : w.all.length;
        if (w.n !== n) { w.n = n; w.seen.textContent = w.all.slice(0, n).join(''); w.rest.textContent = w.all.slice(n).join(''); }
      }
      if (c.parts.bar) c.parts.bar.style.transform = `scaleX(${st.phase === 'run' ? st.p : 1})`;
      if (st.phase === 'result' && c.parts.result) { const ls = c.parts.result.children, n = Math.ceil(ls.length * Math.min(1, st.p / 0.6)); for (let i = 0; i < ls.length; i++) ls[i].classList.toggle('is-wait', i >= n); }
      else if (c.parts.result && st.phase === 'collect') for (const l of c.parts.result.children) l.classList.remove('is-wait');
    },
    update(st, animate) {
      const k = `${st.index}|${st.phase}|${st.knownUpTo}`; if (k === key) return; key = k;
      const flip = animate && !calm();
      const before = flip ? new Map(cards.filter((c) => !c.el.hidden && c.el.dataset.when).map((c) => [c, c.el.getBoundingClientRect().top])) : null;
      const quiet = st.crashed || st.rebuilding;
      for (const c of cards) {
        const i = c.stop.i, when = i === st.index ? 'now' : i < st.index && (i === 0 || i <= st.knownUpTo) ? 'past' : 'off';
        c.el.hidden = when === 'off' || (when === 'now' && quiet); c.el.dataset.when = when;
        if (when !== 'off') phaseParts(c, st, when === 'now');
        if (when === 'past') { if (c.parts.words) { const w = c.parts.words; w.n = w.all.length; w.seen.textContent = w.all.join(''); w.rest.textContent = ''; } }
        c.el.querySelector('.card-head').setAttribute('aria-current', when === 'now' ? 'step' : 'false');
      }
      const cur = cards[st.index]?.el;
      if (cur && !cur.hidden) {
        // Keep the current card near the top; when it is taller than the panel, follow its lower half.
        const lead = host.clientHeight < 480 ? 58 : 120, over = cur.offsetHeight + lead + 44 - host.clientHeight;
        host.scrollTop = Math.max(0, cur.offsetTop - lead + (over > 0 && ['result', 'collect', 'conclude', 'refuse'].includes(st.phase) ? over : 0));
      }
      else host.scrollTop = st.kind === 'verdict' || quiet ? host.scrollHeight : 0;
      if (flip) for (const c of cards) {
        if (c.el.hidden) continue;
        const was = before.get(c), now = c.el.getBoundingClientRect().top;
        if (was == null) anim(c.el, [{ opacity: 0, transform: 'translateY(28px)' }, { opacity: 1, transform: 'none' }], { dur: 480 });
        else if (Math.abs(was - now) > 1) anim(c.el, [{ transform: `translateY(${was - now}px)` }, { transform: 'none' }], { dur: 480, ease: EASE });
      }
    },
  };
}
