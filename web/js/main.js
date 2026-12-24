// Start-up and routing: home, #/replay/<file>?step=N and #/tour.
import { $, h } from './dom.js';
import { initTheme } from './theme.js';
import { loadIndex, loadReplay, pickFeatured } from './data.js';
import { heroStory } from './hero.js';
import { createHow } from './how.js';
import { renderPicker } from './picker.js';
import { renderResults } from './results.js';
import { openTheatre } from './theatre.js';
import { openTour } from './tour.js';

const home = $('#home'), view = $('#view'), title = document.title;
initTheme($('#theme'));
heroStory($('#hero-map'), $('#hero-caption'));
const how = createHow($('#how-items'));
const ready = loadIndex().then((ix) => {
  const f = pickFeatured(ix), watch = $('#watch');
  if (f) watch.href = `#/replay/${f.file}`;
  renderPicker($('#picker'), ix); renderResults($('#results-body'), ix);
  document.body.classList.toggle('is-sample', ix.sample);
  $('#sample-note').hidden = !ix.sample || (!ix.replays.length && !ix.evals.length);
  return ix;
});

let close = null, turn = 0, homeY = 0;
async function route() {
  const mine = ++turn, hash = location.hash, m = hash.match(/^#\/replay\/([^?]+)(?:\?(.*))?$/);
  const wasHome = !home.hidden;
  if (wasHome) homeY = scrollY;
  close?.(); close = null;
  const ix = m || hash === '#/tour' ? await ready : null;
  if (mine !== turn) return;
  if (m) {
    const file = decodeURIComponent(m[1]), step = new URLSearchParams(m[2] || '').get('step');
    home.hidden = true; view.hidden = false; document.body.classList.add('in-view'); scrollTo(0, 0);
    try {
      const rec = await loadReplay(file); if (mine !== turn) return;
      const i = ix.replays.findIndex((r) => r.file === file), next = ix.replays.length > 1 ? ix.replays[(i + 1) % ix.replays.length] : null;
      document.title = `${rec.alert.title} | oncall-agent`;
      close = openTheatre(view, rec, { sample: ix.sample, next, file, step: step == null ? null : Number(step) });
    } catch (e) {
      if (mine !== turn) return;
      if (e.name !== 'Error' && !e.message) throw e;
      view.replaceChildren(h('div', { class: 'broken' }, h('h1', { tabindex: -1 }, 'This investigation can’t be played'), h('p', null, e.message), h('a', { class: 'btn btn-primary', href: '#investigations' }, 'See all investigations')));
    }
    return;
  }
  if (hash === '#/tour') { home.hidden = true; view.hidden = false; document.body.classList.add('in-view'); document.title = `In 60 seconds | ${title}`; close = openTour(view, ix, pickFeatured(ix)); return; }
  document.title = title; view.hidden = true; view.replaceChildren(); home.hidden = false; document.body.classList.remove('in-view');
  const target = /^#[\w-]+$/.test(hash) && document.getElementById(hash.slice(1));
  if (target) { if (!wasHome) target.scrollIntoView({ behavior: 'instant' }); } else if (!wasHome) scrollTo({ top: homeY, behavior: 'instant' });
  how.refresh();
}
addEventListener('hashchange', route);
route();
