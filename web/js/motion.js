// One easing family and one switch for reduced motion.
export const EASE = 'cubic-bezier(.2,.8,.2,1)';
export const GLIDE = 'cubic-bezier(.65,0,.35,1)';
const query = matchMedia('(prefers-reduced-motion: reduce)');
export const calm = () => query.matches;
export const onCalm = (fn) => query.addEventListener('change', fn);
let rate = 1;
export const setRate = (r) => { rate = r; };

export function anim(el, frames, { dur = 420, delay = 0, ease = EASE, fill = 'backwards' } = {}) {
  if (calm() || !el?.animate) return null;
  return el.animate(frames, { duration: dur / rate, delay: delay / rate, easing: ease, fill });
}
export const rise = (el, opt) => anim(el, [{ opacity: 0, transform: 'translateY(12px)' }, { opacity: 1, transform: 'none' }], opt);

/** 0..1 inside [a,b] of p, eased. Scenes are drawn from these, so they run in both directions. */
export function ramp(p, a, b) {
  const x = Math.min(1, Math.max(0, (p - a) / (b - a)));
  return x * x * (3 - 2 * x);
}
export const show = (el, k, y = 14) => { el.style.opacity = k; el.style.transform = `translateY(${(1 - k) * y}px)`; };

/** Runs fn(dt, now) each frame only while el is on screen and the tab is visible. */
export function whileVisible(el, fn) {
  let on = false, raf = 0, last = 0;
  const tick = (now) => { raf = requestAnimationFrame(tick); const dt = Math.min(50, now - last || 16); last = now; fn(dt, now); };
  const set = (v) => { if (v === on) return; on = v; if (on) { last = 0; raf = requestAnimationFrame(tick); } else cancelAnimationFrame(raf); };
  const io = new IntersectionObserver((e) => set(e[e.length - 1].isIntersecting));
  io.observe(el);
  return () => { io.disconnect(); set(false); };
}
