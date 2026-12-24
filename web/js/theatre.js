// The replay theatre: owns the position, asks timeline.js for the state, hands it to each part.
import { h, s, icon, clockText } from './dom.js';
import { compile, stateAt, stopAt } from './timeline.js';
import { healthAt, headline } from './metrics.js';
import { createMap } from './map.js';
import { createFeed } from './feed.js';
import { createBoard } from './board.js';
import { createChart } from './chart.js';
import { createVerdict } from './verdict.js';
import { createTransport, stopName } from './transport.js';
import { setRate, anim, calm } from './motion.js';

const TAG = (st, ev) => {
  if (st.kind === 'approval') return st.approval === 'waiting' ? 'waiting for approval' : st.approval;
  if (st.kind === 'fix') return st.fix === 'done' ? 'fix applied' : 'applying fix';
  if (st.kind === 'recheck') return st.recheck === 'checking' ? 'checking again' : st.recheck.replace('_', ' ');
  if (st.kind === 'step') return st.concluded ? 'the answer' : ev.action?.tool || '';
  return '';
};

export function openTheatre(host, rec, { sample, next, file, step }) {
  const tl = compile(rec);
  const el = {
    map: h('div', { class: 'th-map', role: 'img' }), charts: h('section', { class: 'th-charts panel' }), board: h('section', { class: 'th-board panel' }),
    feed: h('section', { class: 'th-feed', 'aria-label': 'Investigation steps', tabindex: 0 }), bar: h('footer', { class: 'transport', 'aria-label': 'Playback' }),
    clock: h('p', { class: 'th-clock' }), beam: s('svg', { class: 'beam', 'aria-hidden': 'true' }, s('path', { class: 'beam-line' })), gate: h('span', { class: 'beam-gate', 'aria-hidden': 'true' }),
    dark: h('div', { class: 'th-dark', hidden: true }, h('p', { class: 'mono dark-cmd' }, 'agent: killed'), h('p', { class: 'dark-big' }, 'The agent just died.'), h('p', { class: 'dark-sub' }, 'Its memory is gone. The outage is still running. All that survives is the journal it kept on disk.')),
    live: h('p', { class: 'sr-only', 'aria-live': 'polite' }),
  };
  const jl = h('ol', { class: 'jl mono' });
  el.journal = h('section', { class: 'th-journal', hidden: true, 'aria-label': 'Journal' }, h('header', { class: 'panel-head' }, h('h2', null, 'Reading the journal'), h('span', { class: 'panel-count mono' })), jl);
  const tabs = [['steps', 'Steps'], ['charts', 'Metrics'], ['board', 'Evidence']].map(([id, name]) => h('button', { type: 'button', class: 'th-tab', 'aria-pressed': id === 'steps', 'data-tab': id, onclick: () => setTab(id) }, name, h('span', { class: 'tab-n mono' })));
  const stage = h('div', { class: 'th-stage' }, h('div', { class: 'th-mapcell' }, el.map, el.clock, el.journal), h('div', { class: 'th-tabs', role: 'group', 'aria-label': 'Panel' }, tabs), el.charts, el.board, el.feed, el.beam, el.gate);
  const root = h('div', { class: 'theatre', 'data-tab': 'steps' },
    h('header', { class: 'th-head' }, h('a', { class: 'icon-btn', href: '#investigations', 'aria-label': 'All investigations' }, icon('back')), h('div', { class: 'th-title' }, h('h1', { tabindex: -1 }, rec.alert.title), h('p', null, [rec.id, rec.model].join('  /  '))), rec.truth.heldOut && h('span', { class: 'pill pill-muted held' }, 'Held out'), sample && h('span', { class: 'pill pill-sample' }, 'Sample data')),
    stage, el.bar, el.dark, el.live);
  host.replaceChildren(root);
  function setTab(id) { root.dataset.tab = id; for (const t of tabs) t.setAttribute('aria-pressed', t.dataset.tab === id); }

  let t = 0, playing = false, rate = 1, raf = 0, prev = null, peekAt = null, dragging = false, resumeAfter = false;
  const seekStop = (stop, thenPlay) => { t = thenPlay ? stop.start : stop.rest; if (thenPlay) play(true); else play(false); render(true); };
  const map = createMap(el.map, rec.services);
  const feed = createFeed(el.feed, tl, (x) => seekStop(x));
  const board = createBoard(el.board, tl, (x) => seekStop(x));
  const verdict = createVerdict(stage, tl, { sample, seek: seekStop, next });
  const row = h('div', { class: 'chart-row', tabindex: 0, role: 'region', 'aria-label': 'Metric charts' }), noCharts = h('p', { class: 'panel-empty' }, 'No metrics were recorded.');
  const chartCount = h('span', { class: 'panel-count' });
  el.charts.append(h('header', { class: 'panel-head' }, h('h2', null, 'Metrics'), chartCount), noCharts, row);
  // Until the agent asks for a metric, show the one that raised the alert (or the alerting service's worst).
  const own = rec.series.filter((x) => x.service === rec.alert.service);
  const alarm = own.find((x) => rec.alert.detail.includes(x.name)) || own.find((x) => x.rule) || rec.series[0];
  const opening = alarm ? createChart(rec, alarm, { onPeek: peek }) : null;
  if (opening) row.append(opening.el);
  const charts = new Map(tl.chartOrder.map((id) => { const c = createChart(rec, rec.series.find((x) => x.id === id), { onPeek: peek }); c.el.hidden = true; row.append(c.el); return [id, c]; }));
  const jstops = tl.stops.filter((x) => x.i > 0 && x.kind !== 'crash' && x.kind !== 'verdict');
  const jrows = jstops.map((x) => { const li = h('li', { hidden: true }, h('span', null, String(x.i).padStart(3, '0')), h('b', null, x.ev.action?.tool || x.kind), h('span', null, x.service || 'all services'), h('i', null, 'done')); jl.append(li); return li; });
  const tp = createTransport(el.bar, tl, {
    toggle: () => { if (!playing && t >= tl.duration) { t = 0; prev = null; } play(!playing); render(false); }, step: stepBy,
    speed: (r) => { rate = r; setRate(r); render(false); }, getSpeed: () => rate, help: showHelp,
    scrub: (x, active) => { if (active && !dragging) { dragging = true; resumeAfter = playing; play(false); } if (x != null) { t = x; render(false); } if (!active && dragging) { dragging = false; if (resumeAfter && t < tl.duration) play(true); saveUrl(); } },
  });

  function peek(x) { peekAt = x; opening?.peek(x); for (const c of charts.values()) c.peek(x); paintMap(stateAt(tl, t), false); }
  const levels = { bad: 'failing', warn: 'struggling', ok: 'healthy' };
  let mapKey = '';
  function paintMap(st, animate) {
    const at = peekAt ?? st.clock, raw = healthAt(rec.series, at), health = {};
    for (const x of rec.services) {
      const q = raw[x.name]; if (!q) continue;
      const healed = peekAt == null && st.heal > 0.25 && q.level !== 'ok';
      health[x.name] = { healed, level: healed ? 'ok' : q.level, text: healed ? 'recovered' : q.series ? headline(q.series, q.value) : '' };
    }
    const b = st.focus && st.kind === 'approval' ? (st.approval === 'approved' ? 'unlock' : 'lock') : st.focus && st.kind === 'fix' ? 'wrench' : st.kind === 'recheck' && st.recheck === 'recovered' ? 'check' : '';
    const badges = {}; if (b) badges[st.focus] = b; if (st.fired && st.index === 0) badges[rec.alert.service] = 'bell';
    map.update({ health, focus: st.focus, tag: TAG(st, tl.stops[st.index].ev), badges, scanning: st.scanning, animate });
    const txt = peekAt != null ? `The shop at ${clockText(at)}` : st.heal ? 'After the fix' : st.index === 0 && st.phase === 'unfold' ? `${clockText(at)} UTC` : `The shop at ${clockText(at)} UTC`;
    if (el.clock.textContent !== txt) el.clock.textContent = txt;
    const k = JSON.stringify(Object.entries(health).map(([n, x]) => [n, x.level])); if (k !== mapKey) { mapKey = k; el.map.setAttribute('aria-label', `Service map: ${Object.entries(health).map(([n, x]) => `${n} ${levels[x.level]}`).join(', ')}`); }
  }

  function paintBeam(st) {
    const cur = feed.current(), a = st.focus && cur && !cur.hidden && innerWidth >= 1000 ? map.anchor(st.focus) : null, on = !!a && st.kind !== 'rejected';
    el.beam.classList.toggle('is-on', on); el.gate.classList.toggle('is-on', on && st.kind === 'approval');
    if (!on) return;
    const r = stage.getBoundingClientRect(), f = el.feed.getBoundingClientRect(), c = cur.getBoundingClientRect();
    // Routed like a wire: down the gutter, along a clear lane, then into the node. It never crosses another node.
    const x1 = f.left + 12 - r.left, y1 = Math.min(f.bottom - 20, Math.max(f.top + 26, c.top + 26)) - r.top, gut = x1 - 20;
    const lane = (a.clear ? a.y : a.top - 20) - r.top, x2 = (a.clear ? a.right : a.cx) - r.left, k = Math.min(14, Math.abs(lane - y1) / 2), up = Math.sign(lane - y1) || 1;
    const entry = a.clear ? `H${x2}` : `H${x2 + 12}Q${x2} ${lane} ${x2} ${lane + 12}V${a.top - r.top}`;
    el.beam.firstChild.setAttribute('d', `M${x1} ${y1}H${gut + k}Q${gut} ${y1} ${gut} ${y1 + up * k}V${lane - up * k}Q${gut} ${lane} ${gut - k} ${lane}${entry}`);
    el.beam.dataset.mode = st.kind === 'approval' && st.approval !== 'approved' ? 'blocked' : st.kind === 'fix' || st.approval === 'approved' && st.kind === 'approval' ? 'act' : 'look';
    el.gate.style.transform = `translate(${(gut + x2) / 2 - 20}px, ${lane - 20}px)`;
    const g = st.approval === 'approved' ? 'unlock' : 'lock'; if (el.gate.dataset.g !== g) { el.gate.dataset.g = g; el.gate.replaceChildren(icon(g)); }
  }

  let said = -1, sig = '', beamKey = '', settle = 0;
  function render(animate) {
    const st = stateAt(tl, t), first = !prev, go = animate && !first && !calm();
    feed.tick(st);
    const k = `${st.index}|${st.phase}|${st.knownUpTo}|${st.approval}|${st.charts.length}|${st.verdictRows}|${st.journal?.lines}`;
    if (k !== sig || first) {
      sig = k;
      el.dark.hidden = !st.crashed; el.dark.dataset.phase = st.phase;
      if (st.crashed && !prev?.crashed && go) { anim(stage, [{ transform: 'scale(1.004)', opacity: 0.2 }, { transform: 'none', opacity: 1 }], { dur: 160 }); }
      el.journal.hidden = st.kind !== 'resume' || st.phase === 'back'; root.classList.toggle('is-reading', !el.journal.hidden);
      if (!st.journal) jrows.forEach((x) => { x.hidden = true; });
      else { const upTo = jstops.filter((x) => x.i < st.index); jrows.forEach((x, i) => { x.hidden = i >= st.journal.lines || i >= upTo.length; }); el.journal.querySelector('.panel-count').textContent = `${st.journal.lines} of ${st.journal.total}`; jl.scrollTop = jl.scrollHeight; }
      feed.update(st, go);
      const on = new Set(st.charts), seen = new Set(rec.deploys.concat(rec.changes).map((x) => x.id).filter((id) => tl.seenAt.has(id) && (tl.seenAt.get(id) < st.index || (tl.seenAt.get(id) === st.index && ['result', 'collect'].includes(st.phase))) && tl.seenAt.get(id) <= st.knownUpTo));
      let nth = 0; for (const [id, c] of charts) { const fresh = on.has(id) && c.el.hidden; c.el.hidden = !on.has(id); c.sync(seen); if (fresh && go) c.enter(nth++ * 120); }
      if (opening) opening.el.hidden = on.size > 0;
      row.hidden = !on.size && !opening; row.scrollLeft = row.scrollWidth; row.scrollTop = row.scrollHeight;
      noCharts.hidden = !row.hidden; chartCount.textContent = !row.hidden ? 'Move over a chart to rewind the map' : '';
      board.update(st, go, (id) => feed.refEl(id) || feed.current());
      verdict.update(st);
      if (go && st.recheck === 'recovered' && prev.recheck !== 'recovered' && st.kind === 'recheck') rec.services.forEach((x, i) => setTimeout(() => map.ripple(x.name), i * 140));
      tabs[1].lastChild.textContent = on.size || ''; tabs[2].lastChild.textContent = st.chips.length || '';
      if (said !== st.index) { said = st.index; const x = tl.stops[st.index]; el.live.textContent = `${stopName(x)}. ${x.ev?.action?.thought || x.ev?.note || (x.kind === 'alert' ? rec.alert.title : verdict.el.querySelector('h2').textContent)}`; if (!playing) saveUrl(); }
    }
    paintMap(st, go);
    if (k !== beamKey) { beamKey = k; settle = performance.now() + 700; }
    if (!playing || performance.now() < settle) paintBeam(st); // cards glide for a moment after each change
    tp.update(st, playing, rate);
    prev = st;
  }
  function saveUrl() { history.replaceState(null, '', `#/replay/${file}?step=${stateAt(tl, t).index}`); }
  let last = 0;
  function frame(now) {
    raf = requestAnimationFrame(frame);
    t = Math.min(tl.duration, t + Math.min(100, now - last) * rate); last = now;
    render(true);
    if (t >= tl.duration) { play(false); render(false); }
  }
  function play(on) { if (on === playing) return; playing = on; cancelAnimationFrame(raf); if (on) { last = performance.now(); raf = requestAnimationFrame(frame); } else saveUrl(); }
  function stepBy(d) {
    const cur = stopAt(tl, t).i, n = Math.min(tl.stops.length - 1, Math.max(0, cur + d)), was = playing;
    if (was) { t = tl.stops[n].start; render(true); } else { t = tl.stops[n].rest; render(true); }
    saveUrl();
  }

  const help = h('dialog', { class: 'help', 'aria-label': 'Keyboard shortcuts' }, h('h2', null, 'Keyboard'), h('dl', null, [['Space', 'Play or pause'], ['Left, Right', 'Previous or next step'], ['Home, End', 'Start or verdict'], ['S', 'Change speed'], ['?', 'This list']].map(([k, v]) => [h('dt', null, h('kbd', null, k)), h('dd', null, v)])), h('form', { method: 'dialog' }, h('button', { class: 'btn btn-secondary btn-sm' }, 'Close')));
  root.append(help);
  function showHelp() { if (!help.open) help.showModal(); }
  function onKey(e) {
    if (help.open || e.metaKey || e.ctrlKey || e.altKey) return;
    const onButton = e.target.closest?.('button, a');
    if (e.key === ' ' && !onButton) { e.preventDefault(); if (!playing && t >= tl.duration) { t = 0; } play(!playing); render(false); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); stepBy(1); } else if (e.key === 'ArrowLeft') { e.preventDefault(); stepBy(-1); }
    else if (e.key === 'Home') { e.preventDefault(); seekStop(tl.stops[0]); } else if (e.key === 'End') { e.preventDefault(); seekStop(tl.stops[tl.stops.length - 1]); }
    else if (e.key === '?') { e.preventDefault(); showHelp(); }
    else if (e.key === 's' || e.key === 'S') el.bar.querySelector('.speed').click();
  }
  addEventListener('keydown', onKey);
  const onMove = () => paintBeam(stateAt(tl, t));
  el.feed.addEventListener('scroll', onMove, { passive: true }); addEventListener('resize', onMove);

  if (Number.isInteger(step) && step >= 0) { t = tl.stops[Math.min(step, tl.stops.length - 1)].rest; render(false); }
  else { render(false); play(true); }
  requestAnimationFrame(onMove);
  root.querySelector('h1').focus({ preventScroll: true });
  // A handle for tests: the DOM after any jump must match the DOM after playing there.
  root.replay = { duration: tl.duration, seek: (x) => { play(false); t = x; render(false); }, stops: tl.stops.map((x) => ({ kind: x.kind, start: x.start, rest: x.rest })), state: () => stateAt(tl, t), playing: () => playing };
  return () => { playing = false; cancelAnimationFrame(raf); setRate(1); removeEventListener('keydown', onKey); removeEventListener('resize', onMove); map.destroy(); tp.destroy(); opening?.destroy(); for (const c of charts.values()) c.destroy(); document.querySelectorAll('.fly').forEach((x) => x.remove()); };
}
