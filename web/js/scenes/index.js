// Five small explanations. Each scene is draw(p) with p from 0 to 1, so scrolling, the guided
// tour and reduced motion (always p = 1) all share the same drawing.
import { h, s, icon } from '../dom.js';
import { ramp, show } from '../motion.js';

const on = (el, c, k) => el.classList.toggle(c, k);

function loop(host) {
  const names = ['Choose one step', 'Run a read-only tool', 'Read the result'];
  const pos = [[50, 10.5], [82, 75], [18, 75]];
  const stations = names.map((n, i) => { const e = h('div', { class: 'lp-st' }, h('span', { class: 'mono' }, String(i + 1)), n); e.style.left = `${pos[i][0]}%`; e.style.top = `${pos[i][1]}%`; return e; });
  const orb = s('g', null, s('circle', { cx: 0, cy: -118, r: 6, class: 'lp-dot' }), s('path', { d: 'M-46 -108.7A118 118 0 0 1 0 -118', class: 'lp-tail' }));
  const mid = h('b'), sub = h('span');
  const facts = ['Payments slowed down first', 'Its connections ran out', 'It began with a release'].map((x) => h('li', null, icon('check'), x));
  host.append(h('div', { class: 'lp' }, h('div', { class: 'lp-ring' }, s('svg', { viewBox: '-150 -150 300 300', 'aria-hidden': 'true' }, s('circle', { r: 118, class: 'lp-track' }), orb), stations, h('div', { class: 'lp-mid' }, mid, sub)), h('ul', { class: 'lp-facts' }, facts)));
  return (p) => {
    const turns = Math.min(3, (p / 0.86) * 3), end = p >= 0.88;
    orb.setAttribute('transform', `rotate(${turns * 360})`); orb.style.opacity = end ? 0 : 1;
    const which = end ? -1 : Math.floor(((turns % 1) + 1 / 6) * 3) % 3;
    stations.forEach((x, i) => on(x, 'is-lit', i === which));
    mid.textContent = end ? 'Answer' : `Round ${Math.min(3, Math.floor(turns) + 1)}`; sub.textContent = end ? 'when the facts are enough' : 'one step at a time';
    facts.forEach((f, i) => show(f, ramp(turns, i + 0.72, i + 1), 10));
  };
}

function journal(host) {
  const steps = ['Compare latency', 'Search the logs', 'Check the pool', 'List releases', 'Answer'];
  const mem = steps.map((x) => h('li', null, x)), log = steps.map((x, i) => h('li', { class: 'mono' }, h('span', null, `00${i + 1}`), h('b', null, x.toLowerCase()), h('i')));
  const state = h('span', { class: 'jr-state' }), box = h('div', { class: 'jr-box jr-mem' }, h('h4', null, 'Memory', state), h('ol', null, mem));
  host.append(h('div', { class: 'jr' }, box, h('div', { class: 'jr-box jr-disk' }, h('h4', null, 'Journal on disk'), h('ol', null, log))));
  return (p) => {
    const dead = p > 0.5 && p < 0.66, after = p >= 0.66;
    on(box, 'is-dead', dead); state.textContent = dead ? 'killed' : after ? 'restarted' : 'running'; state.dataset.s = state.textContent;
    steps.forEach((_, i) => {
      const w = i < 3 ? 0.03 + i * 0.15 : 0.82 + (i - 3) * 0.07, d = w + 0.07;
      show(log[i], ramp(p, w, w + 0.04), 8); log[i].lastChild.textContent = p >= d ? 'done' : 'starting'; on(log[i], 'is-done', p >= d);
      const back = 0.67 + i * 0.04;
      show(mem[i], i < 3 ? (p < 0.5 ? ramp(p, w + 0.03, d) : after ? ramp(p, back, back + 0.04) : 0) : ramp(p, w + 0.03, d), 8);
      on(mem[i], 'is-new', i >= 3); on(log[i], 'is-read', after && i < 3 && p < 0.82);
    });
  };
}

function evidence(host) {
  const src = [['log', 'L418', 'no free connection after 2000 ms'], ['metric', 'pool in use', '20 of 20'], ['deploy', 'D2', 'payments v2.8.0']].map(([ic, id, tx]) => h('li', null, h('b', { class: 'mono' }, icon(ic), id), h('span', null, tx)));
  const claims = ['Connections ran out', 'A release caused it'].map((x) => h('li', null, h('p', null, x), h('span', { class: 'ev-tag' }, 'backed by evidence')));
  const fake = h('li', { class: 'ev-fake' }, h('p', null, 'The disk was full'), h('span', { class: 'ev-tag mono' }, 'cites L999'), h('span', { class: 'ev-no' }, icon('cross'), 'Refused: no tool ever returned L999'));
  const wires = ['M0 40C50 40 50 44 100 44', 'M0 104C50 104 50 52 100 52', 'M0 168C50 168 50 128 100 128'].map((d) => s('path', { d, pathLength: 1, class: 'ev-wire' }));
  host.append(h('div', { class: 'ev' }, h('div', null, h('h4', null, 'What the tools returned'), h('ul', { class: 'ev-src' }, src)), s('svg', { viewBox: '0 0 100 210', preserveAspectRatio: 'none', 'aria-hidden': 'true' }, wires), h('div', null, h('h4', null, 'What the agent claims'), h('ul', { class: 'ev-cl' }, claims, fake))));
  return (p) => {
    src.forEach((x, i) => show(x, ramp(p, i * 0.07, 0.1 + i * 0.07)));
    claims.forEach((x, i) => show(x, ramp(p, 0.28 + i * 0.16, 0.38 + i * 0.16)));
    wires.forEach((w, i) => { const a = [0.34, 0.38, 0.52][i], k = ramp(p, a, a + 0.12); w.style.strokeDasharray = '1 1'; w.style.strokeDashoffset = 1 - k; w.style.opacity = k ? 1 : 0; });
    show(fake, ramp(p, 0.66, 0.74)); const no = ramp(p, 0.8, 0.86); show(fake.lastChild, no, 6); on(fake, 'is-refused', no > 0.5);
  };
}

function approval(host) {
  const tok = h('div', { class: 'ap-tok' }, icon('wrench'), 'Roll back payments'), gate = h('div', { class: 'ap-gate' }, h('i'), h('i')), say = h('p', { class: 'ap-say' });
  const who = h('div', { class: 'ap-who' }, icon('person'), h('span', null, 'A person')), shop = h('div', { class: 'ap-shop' }, icon('service'), h('span', null, 'Live shop'));
  const lane = h('div', { class: 'ap-lane' }, h('div', { class: 'ap-line' }), tok, gate, shop);
  host.append(h('div', { class: 'ap' }, who, lane, say));
  return (p) => {
    const open = ramp(p, 0.52, 0.62), w = tok.offsetWidth, stopAt = Math.max(0, gate.offsetLeft - w - 14), end = Math.max(stopAt, lane.clientWidth - shop.offsetWidth - w + 26);
    tok.style.transform = `translateX(${stopAt * ramp(p, 0.04, 0.3) + (end - stopAt) * ramp(p, 0.64, 0.84)}px)`; tok.style.opacity = 1 - ramp(p, 0.8, 0.86);
    gate.firstChild.style.transform = `translateY(${-open * 78}%)`; gate.lastChild.style.transform = `translateY(${open * 78}%)`;
    on(who, 'is-asked', p > 0.3 && p < 0.52); on(who, 'is-yes', p >= 0.52); on(shop, 'is-ok', p > 0.88);
    const t = p < 0.3 ? 'The agent suggests a fix.' : p < 0.52 ? 'It stops here and waits.' : p < 0.88 ? 'Approved. Now it may run, once.' : 'Then it measures the shop again to see if the fix worked.';
    if (say.textContent !== t) say.textContent = t;
  };
}

function scoring(host) {
  const rows = [['Service', 'payments', 'payments', 1], ['Cause', 'connection leak', 'connection leak', 1], ['Evidence', '3 pieces', 'covers every key fact', 1], ['Fix', 'restart', 'roll back', 0]];
  const els = rows.map(([n, a, t, ok]) => { const seal = h('span', { class: 'sr-seal' }, icon('lock'), 'sealed'), m = h('span', { class: `sr-mark ${ok ? 'yes' : 'no'}` }, icon(ok ? 'check' : 'cross')); const real = h('b', null, t); return { seal, m, real, el: h('li', null, h('span', null, n), h('b', null, a), h('span', { class: 'sr-truth' }, real, seal), m) }; });
  const sum = h('p', { class: 'sr-sum' }, 'Service, cause and evidence are right, so this run counts as ', h('b', null, 'solved'), '. The wrong fix is still shown.');
  host.append(h('div', { class: 'sr' }, h('div', { class: 'sr-head' }, h('span'), h('span', null, 'Agent'), h('span', null, 'Truth'), h('span')), h('ul', null, els.map((x) => x.el)), sum));
  return (p) => {
    els.forEach((x, i) => { show(x.el, ramp(p, i * 0.05, 0.1 + i * 0.05)); const k = ramp(p, 0.36 + i * 0.11, 0.42 + i * 0.11); x.seal.style.opacity = Math.max(0, 1 - k * 2); x.real.style.opacity = Math.max(0, k * 2 - 1); const m = ramp(p, 0.42 + i * 0.11, 0.48 + i * 0.11); x.m.style.opacity = m; x.m.style.transform = `scale(${0.5 + m * 0.5})`; });
    show(sum, ramp(p, 0.88, 0.96));
  };
}

export const SCENES = [
  { id: 'loop', title: 'It works one step at a time', draw: loop, body: 'The agent reads the alert and picks one thing to look at: a metric, a log search, recent releases or settings. It reads the result, then picks again. When the facts are enough, it answers.', caption: 'It looks at one thing, reads the result, then decides what to look at next.' },
  { id: 'journal', title: 'If it crashes, it carries on', draw: journal, body: 'Every step is written to a journal on disk before it starts and again when it finishes. If the process is killed, a new one reads the journal and continues from there. A fix that was cut off halfway is checked first and never blindly repeated.', caption: 'Every step goes into a journal. If the agent is killed, a new one reads it and carries on.' },
  { id: 'evidence', title: 'It has to show its evidence', draw: evidence, body: 'Each log line, metric, release and setting has an ID. The answer must cite IDs that a tool really returned in this investigation. Cite one that was never seen and the answer is refused.', caption: 'Every claim must point to something a tool really returned. Made-up evidence is refused.' },
  { id: 'approval', title: 'A person approves every fix', draw: approval, body: 'Its tools can only read. A fix is a suggestion from a short list: roll back, restart or change a setting. Nothing touches the live shop until a person says yes, and afterwards the agent measures again.', caption: 'It can suggest a fix, but nothing runs until a person says yes.' },
  { id: 'scoring', title: 'Then it gets marked', draw: scoring, body: 'Each outage was staged, so the true cause is known and kept where the agent cannot read it. Plain code compares the two. No AI marks another AI, and a simple one-prompt baseline sits the same test.', caption: 'We staged each outage, so we know the truth. Plain code marks the answer.' },
];
