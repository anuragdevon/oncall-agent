// "Explain it to me": sixty seconds, seven captions, nothing to touch.
import { h, icon } from './dom.js';
import { SCENES } from './scenes/index.js';
import { heroStory } from './hero.js';
import { createMap, SHOP } from './map.js';
import { calm, rise, anim } from './motion.js';

const opening = (host) => { const map = createMap(host, SHOP, { metrics: false }); let was = -1;
  const f = (p) => { const k = p < 0.3 ? 0 : p < 0.5 ? 1 : 2; if (k === was) return; was = k; const lv = (l) => ({ level: l, text: '' }); map.update({ health: k === 0 ? {} : k === 1 ? { payments: lv('bad') } : { payments: lv('bad'), orders: lv('warn'), gateway: lv('warn') } }); };
  f.destroy = () => map.destroy(); return f; };

function closing(ix, featured) {
  return (host) => {
    const held = ix.evals.filter((e) => e.split === 'held_out'), set = held.length ? held : ix.evals, a = set.find((e) => e.system === 'agent'), b = a && set.find((e) => e.system === 'baseline' && e.model === a.model);
    const row = (n, e) => e && h('p', { class: 'tr-score' }, h('span', null, n), h('b', { class: 'mono' }, `${e.solved} of ${e.runs}`));
    host.append(h('div', { class: 'tr-end' }, a ? [h('p', { class: 'tr-note' }, held.length ? 'Solved, on incidents nobody tuned against' : 'Solved'), row('Agent', a), row('One-prompt baseline', b), ix.sample && h('p', { class: 'pill pill-sample' }, 'Sample data, not real results')] : h('p', { class: 'tr-note' }, 'No results have been published yet.'), featured && h('a', { class: 'btn btn-primary', href: `#/replay/${featured.file}` }, 'Watch an investigation', icon('arrow'))));
    return () => {};
  };
}

export function openTour(host, ix, featured) {
  const scenes = [
    { ms: 8600, caption: 'When one part of a shop breaks, everything in front of it slows down. Someone has to find out why.', draw: opening, wide: true },
    ...SCENES.map((x) => ({ ms: x.id === 'journal' ? 9800 : 8800, caption: x.caption, draw: x.draw })),
    { ms: 6400, caption: ix.evals.length ? 'Every result is published, whichever side wins.' : 'Every investigation can be watched from start to finish.', draw: closing(ix, featured) },
  ];
  const cap = h('p', { class: 'tr-cap', 'aria-live': 'polite' }), stage = h('div', { class: 'tr-stage' });
  const bars = scenes.map((x) => h('i')), segs = h('div', { class: 'tr-bars', 'aria-hidden': 'true' }, bars.map((b) => h('span', null, b)));
  const toggle = h('button', { type: 'button', class: 'icon-btn', onclick: () => play(!playing) }), btn = (n, l, f) => h('button', { type: 'button', class: 'icon-btn', 'aria-label': l, onclick: f }, icon(n));
  const root = h('div', { class: 'tour' }, h('header', { class: 'tr-top' }, segs, h('a', { class: 'icon-btn', href: '#/', 'aria-label': 'Close the tour' }, icon('close'))), stage, cap, h('footer', { class: 'tr-ctl' }, btn('prev', 'Previous', () => go(at - 1)), toggle, btn('next', 'Next', () => go(at + 1))));
  host.replaceChildren(root);
  let at = -1, t = 0, playing = false, raf = 0, last = 0, draw = null;
  function go(i) {
    i = Math.min(scenes.length - 1, Math.max(0, i)); t = 0; if (i === at) { draw?.(0); return; }
    at = i; draw?.destroy?.();
    const box = h('div', { class: `scene${scenes[i].wide ? ' is-wide' : ''}`, 'aria-hidden': i < scenes.length - 1 ? 'true' : null }); stage.replaceChildren(box); draw = scenes[i].draw(box); draw(calm() ? 1 : 0);
    anim(box, [{ opacity: 0, transform: 'scale(.985)' }, { opacity: 1, transform: 'none' }], { dur: 700 }); cap.textContent = scenes[i].caption; rise(cap, { dur: 700, delay: 120 });
    bars.forEach((b, k) => { b.style.transform = `scaleX(${k < i ? 1 : 0})`; });
  }
  function frame(now) {
    raf = requestAnimationFrame(frame); t += Math.min(100, now - last); last = now;
    const s = scenes[at], p = Math.min(1, t / s.ms);
    if (!calm()) draw(Math.min(1, p / 0.86)); bars[at].style.transform = `scaleX(${p})`;
    if (p >= 1) { if (at < scenes.length - 1) go(at + 1); else play(false); }
  }
  function play(on) { if (on && at === scenes.length - 1 && t >= scenes[at].ms) { at = -1; go(0); } playing = on; toggle.replaceChildren(icon(on ? 'pause' : 'play')); toggle.setAttribute('aria-label', on ? 'Pause' : 'Play'); cancelAnimationFrame(raf); if (on) { last = performance.now(); raf = requestAnimationFrame(frame); } }
  const onKey = (e) => { if (e.metaKey || e.ctrlKey || e.altKey) return; if (e.key === 'Escape') location.hash = '#/'; else if (e.key === 'ArrowRight') go(at + 1); else if (e.key === 'ArrowLeft') go(at - 1); else if (e.key === ' ' && !e.target.closest?.('button, a')) { e.preventDefault(); play(!playing); } };
  addEventListener('keydown', onKey); go(0); play(true); toggle.focus({ preventScroll: true, focusVisible: false });
  root.tour = { go, total: scenes.reduce((n, x) => n + x.ms, 0), count: scenes.length };
  return () => { cancelAnimationFrame(raf); draw?.destroy?.(); removeEventListener('keydown', onKey); };
}
