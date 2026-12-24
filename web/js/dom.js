// Element helpers. Text always goes through textContent: logs and model output are untrusted.
const SVG = 'http://www.w3.org/2000/svg';

function fill(el, props, kids) {
  for (const [k, v] of Object.entries(props || {})) {
    if (typeof v === 'boolean' && k.startsWith('aria-')) { el.setAttribute(k, String(v)); continue; }
    if (v == null || v === false) continue;
    if (k === 'class') el.setAttribute('class', v);
    else if (k === 'vars') for (const [n, x] of Object.entries(v)) el.style.setProperty(n, x);
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat(3)) if (kid != null && kid !== false) el.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
  return el;
}
export const h = (tag, props, ...kids) => fill(document.createElement(tag), props, kids);
export const s = (tag, props, ...kids) => fill(document.createElementNS(SVG, tag), props, kids);
export const $ = (sel, root = document) => root.querySelector(sel);

const PATHS = {
  play: 'M7 4.5v15l12-7.5z', pause: 'M8 5v14M16 5v14', prev: 'M18 5.5v13L8.5 12zM6 5.5v13', next: 'M6 5.5v13l9.5-6.5zM18 5.5v13',
  back: 'M15 5l-7 7 7 7', arrow: 'M5 12h14M13 6l6 6-6 6', close: 'M6 6l12 12M18 6L6 18', help: 'M9 9.5a3 3 0 1 1 4.2 2.7c-.8.4-1.2 1-1.2 1.8M12 17.5v.01',
  sun: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M5.3 18.7l1.4-1.4M17.3 6.7l1.4-1.4', moon: 'M20 14.5A8.5 8.5 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5z',
  check: 'M5 12.5l4.5 4.5L19 7.5', cross: 'M7 7l10 10M17 7L7 17', dash: 'M6 12h12',
  service: 'M4 7l8-4 8 4v10l-8 4-8-4zM4 7l8 4 8-4M12 11v10', gateway: 'M4 12h11M11 7l5 5-5 5M20 4v16', db: 'M4 6c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3zM4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3', cache: 'M12 3l9 5-9 5-9-5zM3 12.5l9 5 9-5M3 16.5l9 5 9-5', outside: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18M3 12h18M12 3c5 5 5 13 0 18M12 3c-5 5-5 13 0 18',
  log: 'M5 6h14M5 10h14M5 14h9M5 18h6', metric: 'M3 17l5-6 4 3 8-9', deploy: 'M12 20V5M6 11l6-6 6 6', config: 'M4 8h9M17 8h3M4 16h3M11 16h9M15 5.5v5M9 13.5v5',
  bell: 'M6 16V11a6 6 0 0 1 12 0v5l1.5 2h-15zM10 21h4', lock: 'M6 11h12v9H6zM8.5 11V8a3.5 3.5 0 0 1 7 0v3', unlock: 'M6 11h12v9H6zM8.5 11V8a3.5 3.5 0 0 1 6.7-1.4', wrench: 'M14.5 6.5a4 4 0 0 0-5 5L4 17l3 3 5.5-5.5a4 4 0 0 0 5-5L15 12l-3-3z', pulse: 'M3 12h4l3-7 4 14 3-7h4', power: 'M12 4v8M7 6.5a7.5 7.5 0 1 0 10 0', journal: 'M6 3h12v18H6zM10 8h5M10 12h5M3.5 7.5H7M3.5 12H7M3.5 16.5H7', person: 'M12 4a4 4 0 1 0 0 8 4 4 0 0 0 0-8M4.5 20.5c.8-4 3.8-6 7.5-6s6.7 2 7.5 6', flag: 'M6 21V4h11l-2 4 2 4H6',
};
export const icon = (name, cls = '') => s('svg', { viewBox: '0 0 24 24', class: `ic ${cls}`, 'aria-hidden': 'true' }, s('path', { d: PATHS[name] || PATHS.service }));

export const clockText = (t) => (t ? new Date(t).toISOString().slice(11, 16) : '');
export const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
