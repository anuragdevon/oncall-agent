// The list of recordings.
import { h, icon, plural } from './dom.js';

export function renderPicker(host, ix) {
  if (!ix.replays.length) { host.replaceChildren(h('div', { class: 'empty' }, h('h3', null, ix.failed ? 'The recordings could not be loaded' : 'No recordings yet'), h('p', null, ix.failed ? 'Reload the page to try again.' : 'Recorded investigations will appear here.'))); return; }
  const filters = [['All', () => true], ['Solved', (r) => r.solved], ['Not solved', (r) => !r.solved], ['Held out', (r) => r.heldOut]].filter(([, f]) => ix.replays.some(f));
  const many = new Set(ix.replays.map((r) => r.model)).size > 1;
  const list = h('ul', { class: 'pick-list' });
  const sorted = [...ix.replays].sort((a, b) => !!b.featured - !!a.featured);
  const draw = (f) => list.replaceChildren(...sorted.filter(f).map((r) => h('li', null, h('a', { class: 'pick', href: `#/replay/${r.file}` },
    h('span', { class: 'pick-go' }, icon('play')), h('span', { class: 'pick-main' }, h('b', null, r.title), h('small', null, r.featured ? `Watch for ${r.featured}` : r.id)),
    h('span', { class: 'pick-meta mono' }, plural(r.steps, 'step'), many && h('small', null, r.model)), h('span', { class: 'pick-tags' }, r.heldOut && h('span', { class: 'pill pill-muted' }, 'Held out'), h('span', { class: `pill ${r.solved ? 'pill-good' : 'pill-bad'}` }, icon(r.solved ? 'check' : 'cross'), r.solved ? 'Solved' : 'Not solved'))))));
  const btns = filters.map(([name, f], i) => h('button', { type: 'button', class: 'filter', 'aria-pressed': i === 0, onclick: (e) => { btns.forEach((b) => b.setAttribute('aria-pressed', b === e.currentTarget)); draw(f); } }, name));
  draw(() => true);
  host.replaceChildren(filters.length > 1 ? h('div', { class: 'filters', role: 'group', 'aria-label': 'Filter recordings' }, btns) : '', list);
}
