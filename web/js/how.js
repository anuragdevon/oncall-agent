// Scroll-driven explainer: text on the left, one sticky stage on the right. On phones each
// scene sits under its own text.
import { h } from './dom.js';
import { SCENES } from './scenes/index.js';
import { calm, onCalm } from './motion.js';

export function createHow(host) {
  const items = SCENES.map((sc) => {
    const stage = h('div', { class: 'scene', 'aria-hidden': 'true' }), el = h('article', { class: 'how-item', id: `how-${sc.id}` }, h('div', { class: 'how-text' }, h('h3', null, sc.title), h('p', null, sc.body)), h('div', { class: 'how-stage' }, stage));
    return { el, stage, draw: sc.draw(stage), p: -1 };
  });
  host.append(...items.map((x) => x.el));
  let queued = false;
  function paint() {
    queued = false;
    for (const x of items) {
      const r = x.stage.getBoundingClientRect();
      if (!calm() && (r.bottom < -80 || r.top > innerHeight + 80)) continue;
      // Side by side, the stage is sticky, so progress comes from its row. Stacked, it comes from the stage itself.
      const wide = innerWidth >= 900, top = wide ? x.el.getBoundingClientRect().top : r.top, vh = innerHeight;
      const p = calm() ? 1 : Math.min(1, Math.max(0, wide ? (vh * 0.42 - top) / (vh * 0.72) : (vh * 0.8 - top) / (vh * 0.62)));
      if (p !== x.p) { x.p = p; x.draw(p); }
    }
  }
  const ask = () => { if (!queued) { queued = true; requestAnimationFrame(paint); } };
  addEventListener('scroll', ask, { passive: true }); addEventListener('resize', ask); onCalm(ask);
  items.forEach((x) => x.draw(calm() ? 1 : 0)); ask();
  return { refresh: ask };
}
