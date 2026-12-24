// Contrast scan for glass screens. Evaluate the whole file in the page (e.g. headless-chrome-verify:
// `await p.eval(fs.readFileSync('contrast-scan.js', 'utf8'))`); it returns up to 40 strings
// "<element> "<text>" <ratio>" for visible text under 4.5:1 (3:1 for 24 px+, or 18.66 px+ bold).
// Each text is measured against its translucent ancestors composited over the page --bg and over
// each --glow-* at full strength: the worst case, as the glows' falloff and blur are ignored.
(() => {
  const parse = c => { const m = c.match(/rgba?\(([^)]+)\)/); if (!m) return null; const v = m[1].split(/[ ,/]+/).filter(Boolean).map(Number); return { r: v[0], g: v[1], b: v[2], a: v.length > 3 ? v[3] : 1 }; };
  const over = (top, base) => ({ r: top.r * top.a + base.r * (1 - top.a), g: top.g * top.a + base.g * (1 - top.a), b: top.b * top.a + base.b * (1 - top.a), a: 1 });
  const lum = c => { const f = x => { x /= 255; return x <= .03928 ? x / 12.92 : ((x + .055) / 1.055) ** 2.4; }; return .2126 * f(c.r) + .7152 * f(c.g) + .0722 * f(c.b); };
  const ratio = (a, b) => { const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p); return (x + .05) / (y + .05); };
  const cs = getComputedStyle(document.documentElement);
  const bg = parse(getComputedStyle(document.body).backgroundColor) || { r: 10, g: 11, b: 16, a: 1 };
  const bases = [bg, ...['--glow-1', '--glow-2', '--glow-3'].map(v => parse(cs.getPropertyValue(v).trim())).filter(Boolean).map(g => over(g, bg))];
  const bad = [];
  for (const el of document.querySelectorAll('body *')) {
    if (!el.getClientRects().length || getComputedStyle(el).visibility === 'hidden') continue;
    if (![...el.childNodes].some(n => n.nodeType === 3 && n.textContent.trim())) continue;
    const st = getComputedStyle(el);
    if (parseFloat(st.opacity) === 0) continue;
    const r = el.getBoundingClientRect(); if (r.bottom < 0 || r.top > innerHeight) continue;
    const layers = [];
    for (let e = el; e && e !== document.body; e = e.parentElement) { const c = parse(getComputedStyle(e).backgroundColor); if (c && c.a > 0) { layers.push(c); if (c.a === 1) break; } }
    const fg = parse(st.color); if (!fg) continue;
    const size = parseFloat(st.fontSize), bold = parseInt(st.fontWeight, 10) >= 700;
    const need = size >= 24 || (bold && size >= 18.66) ? 3 : 4.5;
    for (const base of bases) {
      let back = base; for (const l of layers.slice().reverse()) back = over(l, back);
      const rr = ratio(over(fg, back), back);
      if (rr < need) { bad.push((el.id ? '#' + el.id : String(el.className || el.tagName)) + ' "' + el.textContent.trim().slice(0, 24) + '" ' + rr.toFixed(2)); break; }
    }
  }
  return [...new Set(bad)].slice(0, 40);
})()
