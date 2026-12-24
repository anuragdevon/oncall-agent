// The evidence board, and the flight of a chip from a tool result to its place on it.
import { h, icon } from './dom.js';
import { anim, calm } from './motion.js';
import { describe, printedLine } from './recording.js';

export function createBoard(host, tl, seek) {
  const { rec } = tl;
  const count = h('span', { class: 'panel-count mono' });
  const list = h('ul', { class: 'chips' });
  const empty = h('p', { class: 'panel-empty' }, 'Evidence lands here as the agent finds it.');
  host.append(h('header', { class: 'panel-head' }, h('h2', null, 'Evidence'), count), empty, list);
  const why = new Map((rec.report?.evidence || []).map((c) => [c.id, c.why]));
  const chips = new Map(tl.chipOrder.map((id) => {
    const d = describe(rec, id), from = tl.chipAt.get(id);
    const el = h('li', { class: 'chip-row', hidden: true }, h('button', { type: 'button', class: 'chip', onclick: () => seek(tl.stops[from]) },
      h('span', { class: 'chip-id mono' }, icon(d.type), id.replace(/^M:/, '')), h('span', { class: 'chip-tx' }, d.type === 'metric' ? '' : d.text || printedLine(rec, id) || (d.type === 'log' ? 'log line' : d.type)), h('span', { class: 'chip-why' }, why.get(id) || ''), h('span', { class: 'chip-from' }, `step ${from}`)));
    return [id, el];
  }));
  // Cited but never seen by a tool: shown, because hiding it would hide a mistake.
  const strays = tl.citedIds.filter((id) => !chips.has(id)).map((id) => h('li', { class: 'chip-row is-stray', hidden: true }, h('div', { class: 'chip' }, h('span', { class: 'chip-id mono' }, icon('cross'), id), h('span', { class: 'chip-tx' }, 'cited, but no tool returned it'))));
  list.append(...chips.values(), ...strays);
  let key = '';
  return {
    count,
    update(st, animate, sourceOf) {
      const k = `${st.chips.length}|${st.cited.length}|${st.seen}`; if (k === key) return; key = k;
      const before = animate && !calm() ? new Map([...chips].filter(([, e]) => !e.hidden).map(([id, e]) => [id, e.getBoundingClientRect().top])) : null;
      const on = new Set(st.chips), cited = new Set(st.cited), fresh = [];
      for (const [id, el] of chips) {
        if (on.has(id) && el.hidden) fresh.push([id, el]);
        el.hidden = !on.has(id);
        el.classList.toggle('is-cited', cited.has(id)); el.classList.toggle('is-unused', cited.size > 0 && !cited.has(id));
      }
      for (const el of strays) el.hidden = !cited.size;
      empty.hidden = st.chips.length > 0 || cited.size > 0;
      if (st.kind === 'verdict' && !tl.chipOrder.length) empty.textContent = 'This investigation collected no evidence.';
      count.textContent = cited.size ? `${cited.size} cited of ${st.seen} seen` : st.seen ? `${st.seen} seen` : '';
      list.hidden = !empty.hidden; list.scrollTop = cited.size ? 0 : list.scrollHeight;
      if (!before) return;
      fresh.slice(0, 6).forEach(([id, el], i) => fly(sourceOf(id), el, id, i * 150));
      // Cited evidence moves to the top.
      if (cited.size && !fresh.length) for (const [id, el] of chips) { const d = (before.get(id) ?? 0) - el.getBoundingClientRect().top; if (before.has(id) && d) anim(el, [{ transform: `translateY(${d}px)` }, { transform: 'none' }], { dur: 700 }); }
    },
  };
}

function fly(from, target, id, delay) {
  const b = target.getBoundingClientRect(), a = from?.getBoundingClientRect();
  if (!a || !b.width || a.width === 0) { anim(target, [{ opacity: 0, transform: 'scale(.92)' }, { opacity: 1, transform: 'none' }], { delay }); return; }
  const ghost = h('span', { class: 'fly mono', 'aria-hidden': 'true' }, id.replace(/^M:/, ''));
  document.body.append(ghost);
  const dx = b.left + 14 - a.left, dy = b.top + 12 - a.top, lift = -Math.min(90, 30 + Math.abs(dx) * 0.08);
  ghost.style.left = `${a.left}px`; ghost.style.top = `${a.top}px`;
  const steps = Array.from({ length: 13 }, (_, i) => { const t = i / 12, e = t * t * (3 - 2 * t); return { transform: `translate(${dx * e}px, ${dy * e + lift * 4 * t * (1 - t)}px) scale(${1 + 0.12 * Math.sin(Math.PI * t)})`, opacity: t > 0.94 ? 0.3 : 1 }; });
  const f = anim(ghost, steps, { dur: 820, delay, ease: 'linear', fill: 'both' });
  if (f) f.onfinish = f.oncancel = () => ghost.remove(); else ghost.remove();
  anim(target, [{ opacity: 0, transform: 'scale(.94)' }, { opacity: 0, transform: 'scale(.94)', offset: 0.62 }, { opacity: 1, transform: 'none' }], { dur: 1250, delay });
}
