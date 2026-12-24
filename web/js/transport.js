// Play, pause, step, speed and the scrubber with its event markers.
import { h, icon } from './dom.js';

const SPEEDS = [0.5, 1, 2, 4];
const NAMES = { alert: 'Alert', step: 'Step', rejected: 'Refused', crash: 'Crash', resume: 'Resume', approval: 'Approval', fix: 'Fix', recheck: 'Recheck', verdict: 'Verdict' };
const MARKS = { alert: 'bell', crash: 'power', resume: 'journal', rejected: 'cross', approval: 'person', fix: 'wrench', recheck: 'pulse', verdict: 'flag' };
export const stopName = (st) => (st.kind === 'step' ? (st.ev.action?.tool === 'conclude' ? 'Answer' : `Step ${st.i}`) : NAMES[st.kind] || st.kind);
const mmss = (t) => `${Math.floor(t / 60000)}:${String(Math.floor(t / 1000) % 60).padStart(2, '0')}`;

export function createTransport(host, tl, act) {
  const btn = (name, label, fn, cls = 'icon-btn') => h('button', { type: 'button', class: cls, 'aria-label': label, onclick: fn }, icon(name));
  const play = btn('play', 'Play', act.toggle, 'play-btn');
  const speed = h('button', { type: 'button', class: 'speed mono', onclick: () => act.speed(SPEEDS[(SPEEDS.indexOf(act.getSpeed()) + 1) % SPEEDS.length]) });
  const time = h('span', { class: 'time mono' }), name = h('span', { class: 'stop-name' });
  const fillBar = h('i', { class: 'scrub-fill' }), knob = h('i', { class: 'scrub-knob' });
  const segs = tl.stops.map((st) => h('span', { class: 'seg', 'data-kind': st.kind, vars: { '--w': st.end - st.start } }, h('i', { class: 'seg-bar' }), MARKS[st.kind] ? h('span', { class: 'seg-mark' }, icon(MARKS[st.kind])) : h('span', { class: 'seg-tick' })));
  const scrub = h('div', { class: 'scrub', role: 'slider', tabindex: 0, 'aria-label': 'Position in the recording', 'aria-valuemin': 0, 'aria-valuemax': tl.stops.length - 1 }, h('div', { class: 'segs' }, segs), h('div', { class: 'scrub-track' }, fillBar), knob);
  host.append(h('div', { class: 'tp-btns' }, btn('prev', 'Previous step', () => act.step(-1)), play, btn('next', 'Next step', () => act.step(1))), h('div', { class: 'tp-mid' }, scrub, h('div', { class: 'tp-read' }, name, time)), h('div', { class: 'tp-end' }, speed, btn('help', 'Keyboard shortcuts', act.help, 'icon-btn help-btn')));

  const at = (e) => { const r = scrub.getBoundingClientRect(); return Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)) * tl.duration; };
  scrub.addEventListener('pointerdown', (e) => { scrub.setPointerCapture(e.pointerId); act.scrub(at(e), true); });
  scrub.addEventListener('pointermove', (e) => { if (scrub.hasPointerCapture(e.pointerId)) act.scrub(at(e), true); });
  scrub.addEventListener('pointerup', () => act.scrub(null, false));
  scrub.addEventListener('pointercancel', () => act.scrub(null, false));

  let width = 0, share = 0, playing = null, idx = -1, sec = '';
  const ro = new ResizeObserver(() => { width = scrub.clientWidth; knob.style.transform = `translateX(${share * width}px)`; }); ro.observe(scrub);
  return {
    update(st, isPlaying, rate) {
      const k = share = st.t / tl.duration;
      fillBar.style.transform = `scaleX(${k})`; knob.style.transform = `translateX(${k * width}px)`;
      if (isPlaying !== playing) { playing = isPlaying; play.replaceChildren(icon(playing ? 'pause' : 'play')); play.setAttribute('aria-label', playing ? 'Pause' : 'Play'); }
      if (idx !== st.index) { idx = st.index; const s = stopName(tl.stops[idx]); name.textContent = s; segs.forEach((x, i) => { x.classList.toggle('is-done', i < idx); x.classList.toggle('is-now', i === idx); }); scrub.setAttribute('aria-valuenow', idx); scrub.setAttribute('aria-valuetext', `${s}, ${idx + 1} of ${tl.stops.length}`); }
      const tx = `${mmss(st.t)} / ${mmss(tl.duration)}`; if (tx !== sec) time.textContent = sec = tx;
      const sp = `${rate}x`; if (speed.textContent !== sp) { speed.textContent = sp; speed.setAttribute('aria-label', `Speed ${sp}, change`); }
    },
    destroy() { ro.disconnect(); },
  };
}
