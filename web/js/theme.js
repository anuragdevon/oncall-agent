import { icon } from './dom.js';
const KEY = 'oncall_theme';
export function initTheme(btn) {
  const root = document.documentElement;
  const paint = () => {
    const light = root.dataset.theme === 'light';
    btn.replaceChildren(icon(light ? 'moon' : 'sun'));
    btn.setAttribute('aria-label', light ? 'Use the dark theme' : 'Use the light theme');
  };
  btn.addEventListener('click', () => {
    root.dataset.theme = root.dataset.theme === 'light' ? 'dark' : 'light';
    try { localStorage.setItem(KEY, root.dataset.theme); } catch { /* private mode */ }
    paint();
  });
  paint();
}
