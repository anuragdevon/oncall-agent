// Drives the real page in headless Chrome under the strict policy in tools/serve.mjs.
// One Chrome per check, all in parallel. CHROME_PATH overrides the macOS default.
import test, { after, before } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { serve } from '../tools/serve.mjs';

const { launch, sleep } = createRequire(import.meta.url)('./cdp.cjs');
const SCAN = readFileSync(new URL('./contrast-scan.js', import.meta.url), 'utf8');
const INDEX = JSON.parse(readFileSync(new URL('../data/index.json', import.meta.url)));
const FILES = INDEX.replays.map((r) => r.file);
const HALVES = [0, 1].map((k) => FILES.filter((_, i) => i % 2 === k)); // two pages per size, so the walk stays quick
const STORY = FILES.find((f) => /"kind": *"crash"/.test(readFileSync(new URL(`../data/${f}`, import.meta.url), 'utf8'))) || FILES[0];
const dir = mkdtempSync(join(tmpdir(), 'oncall-web-'));
let site, port = 9500 + Math.floor(Math.random() * 300);
const open = [];
before(async () => { site = await serve(); });
after(() => { open.forEach((b) => b.close()); site.server.close(); site.server.closeAllConnections(); setTimeout(() => rmSync(dir, { recursive: true, force: true }), 300); });

async function page(w, h, { theme = 'dark', reduced = false, hash = '', url = site.url } = {}) {
  const n = port++, b = await launch(n, join(dir, String(n)));
  open.push(b);
  const p = await b.newPage(`${w}-${theme}`, w, h, w < 700);
  await p.media([{ name: 'prefers-reduced-motion', value: reduced ? 'reduce' : 'no-preference' }]);
  await b.send('Page.addScriptToEvaluateOnNewDocument', { source: `localStorage.setItem('oncall_theme','${theme}'); window.__csp=[]; addEventListener('securitypolicyviolation', e => __csp.push(e.violatedDirective + ' ' + e.blockedURI));` }, p.sessionId);
  await p.goto(url + hash);
  p.key = async (key, code = key) => { const text = key.length === 1 ? key : key === 'Enter' ? '\r' : undefined; for (const type of ['keyDown', 'keyUp']) await b.send('Input.dispatchKeyEvent', { type, key, code, text: type === 'keyDown' ? text : undefined, windowsVirtualKeyCode: { Enter: 13, Tab: 9, ' ': 32, ArrowLeft: 37, ArrowRight: 39, End: 35, Home: 36, Escape: 27 }[key] || key.charCodeAt(0) }, p.sessionId); };
  p.theatre = () => p.waitFor("!!document.querySelector('.theatre')?.replay");
  p.shut = () => b.close();
  return p;
}
const overflow = (p) => p.eval('document.documentElement.scrollWidth - document.documentElement.clientWidth');
async function look(p, where) {
  assert.equal(await overflow(p), 0, `${where}: horizontal overflow`);
  // Colours fade for a moment after a change; only what stays unreadable counts.
  let low; for (let i = 0; i < 9; i++) { low = await p.eval(SCAN); if (!low.length) break; await sleep(100); }
  assert.deepEqual(low, [], `${where}: contrast under 4.5:1`);
}
async function clean(p) {
  assert.deepEqual(p.logs.filter((l) => /EXCEPTION|error|warn/i.test(l)), [], 'console');
  assert.deepEqual(await p.eval('window.__csp'), [], 'policy violations');
  p.shut();
}
// Reports the first difference instead of two whole screens.
function same(a, b, msg) { if (a === b) return; let i = 0; while (a[i] === b[i]) i++; assert.fail(`${msg}: "${a.slice(Math.max(0, i - 60), i + 60)}" but expected "${b.slice(Math.max(0, i - 60), i + 60)}"`); }
const seekAll = (f) => `(() => { const r = document.querySelector('.theatre').replay; r.seek(r.stops[${f}].rest); return r.state().kind; })()`;

test('the page, in every size and theme', { concurrency: 8 }, async (t) => {
  const sizes = [[375, 812], [768, 1024], [1280, 800], [1600, 1000]];
  await Promise.all(sizes.flatMap(([w, h]) => ['dark', 'light'].flatMap((theme) => (w === 1600 ? [[STORY]] : HALVES).map((files, k) => t.test(`${w} px, ${theme}, part ${k + 1}`, async () => {
    const p = await page(w, h, { theme });
    await p.waitFor("document.querySelector('.pick, .empty')");
    for (const sel of ['.hero', '#investigations', '#how-loop', '#how-journal', '#how-evidence', '#how-approval', '#how-scoring', '#results', '.res-grid', '.foot']) {
      if (!(await p.eval(`(() => { const e = document.querySelector('${sel}'); e?.scrollIntoView({ behavior: 'instant', block: 'center' }); return !!e; })()`))) continue;
      await sleep(120); await look(p, sel);
    }
    for (const f of files) {
      await p.eval(`location.hash = '#/replay/${f}?step=0'`); await p.waitFor(`location.hash.includes('${f}') && document.querySelector('.theatre')?.replay && !document.querySelector('.theatre').replay.playing()`);
      const n = await p.eval("document.querySelector('.theatre').replay.stops.length");
      for (let i = 0; i < n; i++) { const kind = await p.eval(seekAll(i)); await sleep(30); await look(p, `${f} stop ${i} (${kind})`); }
      assert.ok(await p.eval("document.querySelector('.transport').getBoundingClientRect().bottom <= innerHeight + 1"), 'the controls stay on screen');
      await p.eval("location.hash = '#/'"); await p.waitFor("!document.querySelector('#home').hidden");
    }
    await p.eval("location.hash = '#/tour'"); await p.waitFor("!!document.querySelector('.tour')?.tour");
    for (let i = 0; i < 7; i++) { await p.eval(`document.querySelector('.tour').tour.go(${i})`); await sleep(60); await look(p, `tour ${i}`); }
    await clean(p);
  })))));
});

// Everything that is on screen, minus the things that only carry motion.
const PRINT = `(() => { const pick = (s, f) => [...document.querySelectorAll(s)].map(f); return JSON.stringify({
  cards: pick('.step', e => e.hidden ? 0 : [e.dataset.when, e.innerText]), chips: pick('.chip-row', e => [e.hidden, e.className]), charts: pick('.chart', e => e.hidden), marks: pick('.chart:not([hidden]) .mark', e => e.getAttribute('class')),
  nodes: pick('.theatre .node', e => [e.dataset.level, e.innerText, e.querySelector('.node-badge').dataset.b || '']), tag: document.querySelector('.theatre .reticle').className.replace(/ ?(was-on|no-glide)/g, ''),
  dark: document.querySelector('.th-dark').hidden, journal: pick('.jl li', e => e.hidden), verdict: [document.querySelector('.verdict').hidden, document.querySelector('.verdict').querySelectorAll('.is-wait').length], text: document.querySelector('.tp-read').innerText }); })()`;

test('playing to a moment and jumping to it from anywhere give the same screen', async () => {
  const p = await page(1280, 800, { hash: `#/replay/${STORY}?step=0` }); await p.theatre();
  await p.eval(`window.seek = x => document.querySelector('.theatre').replay.seek(x)`);
  const total = await p.eval("document.querySelector('.theatre').replay.duration"), at = Array.from({ length: 45 }, (_, i) => Math.round((total * i) / 44)), shot = (x) => p.eval(`seek(${x}); new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r(${PRINT}))))`);
  const fwd = []; for (const x of at) fwd.push(await shot(x));
  for (let i = at.length - 1; i >= 0; i--) same(await shot(at[i]), fwd[i], `backwards to ${at[i]}`);
  let s = 5; for (let k = 0; k < 60; k++) { s = (s * 48271) % 2147483647; const i = s % at.length; same(await shot(at[i]), fwd[i], `jump to ${at[i]}`); }
  // Real playback, stopped at a moment, must match a jump to that moment.
  await p.eval("seek(6000); document.querySelector('.speed').click(); document.querySelector('.play-btn').click()"); await sleep(5200); await p.eval("document.querySelector('.play-btn').click()");
  const t = await p.eval("document.querySelector('.theatre').replay.state().t"), played = await p.eval(PRINT); assert.ok(t > 9000, `played to ${t}`);
  await shot(total); same(await shot(t), played, `playing to ${t}`);
  await clean(p);
});

test('keyboard only: open, play, step, help, verdict, deep link, back', async () => {
  const p = await page(1280, 800); await p.waitFor("document.querySelector('.pick')");
  for (let i = 0; i < 12 && !(await p.eval("document.activeElement.id === 'watch'")); i++) await p.key('Tab');
  assert.ok(await p.eval("document.activeElement.id === 'watch' && getComputedStyle(document.activeElement).outlineStyle === 'solid'"), 'visible focus on the main button');
  await p.key('Enter'); await p.theatre();
  const st = () => p.eval("(() => { const r = document.querySelector('.theatre').replay; return { i: r.state().index, on: r.playing() }; })()");
  assert.equal((await st()).on, true); await p.key(' ', 'Space'); assert.equal((await st()).on, false);
  const i = (await st()).i; await p.key('ArrowRight'); await p.key('ArrowRight'); assert.equal((await st()).i, i + 2); await p.key('ArrowLeft'); assert.equal((await st()).i, i + 1);
  assert.match(await p.eval('location.hash'), new RegExp(`step=${i + 1}$`));
  assert.match(await p.eval("document.querySelector('[aria-live]').textContent"), /\w{3}/);
  await p.key('?'); assert.ok(await p.eval("document.querySelector('dialog').open")); await p.key('Escape'); await sleep(80); assert.ok(!(await p.eval("document.querySelector('dialog').open")));
  await p.key('End'); assert.equal((await st()).i, await p.eval("document.querySelector('.theatre').replay.stops.length - 1"));
  assert.ok(!(await p.eval("document.querySelector('.verdict').hidden")));
  await p.eval(`location.hash = '#/replay/${STORY}?step=3'`); await p.waitFor("document.querySelector('.theatre').replay.state().index === 3"); assert.equal((await st()).on, false);
  await p.eval("location.hash = '#investigations'"); await p.waitFor("!document.querySelector('#home').hidden");
  await clean(p);
});

test('reduced motion shows the finished pictures and still plays', async () => {
  const p = await page(1280, 800, { reduced: true }); await p.waitFor("document.querySelector('.pick')");
  assert.ok(await p.eval("[...document.querySelectorAll('.lp-facts li, .jr-disk li, .ev-cl li, .sr-sum')].every(e => e.style.opacity === '1')"));
  await p.eval(`location.hash = '#/replay/${STORY}'`); await p.theatre(); await sleep(400);
  assert.ok(await p.eval("document.querySelector('.theatre').replay.playing()")); assert.equal(await p.eval("document.querySelectorAll('.fly').length"), 0);
  await clean(p);
});

test('hostile, damaged, missing and empty data', async () => {
  const evil = '<img src=x onerror="window.__pwned=1"><script>window.__pwned=1</script>', long = 'x'.repeat(4000);
  const rec = { run_id: evil, model: evil, meta: { id: evil, start: '2026-01-01T00:00:00Z', end: '2026-01-01T00:10:00Z', alert: { title: evil, service: 'a', detail: long, fired_at: '2026-01-01T00:05:00Z' }, services: [{ name: 'a', depends_on: null }] }, events: [{ seq: 1, kind: 'step', action: { thought: evil + long, tool: evil, args: { q: evil } }, result: { text: `${evil}\nL1 ${long}\n`.repeat(300), refs: ['L1'] } }], score: {} };
  const bad = await serve(0, { 'data/evil.json': JSON.stringify(rec), 'data/broken.json': '{"meta":', 'data/list.json': '[]', 'data/index.json': JSON.stringify({ replays: [{ file: 'evil.json', alert_title: evil, incident_id: evil }, { file: '../../x.json' }, null], evals: [] }), 'data/source.json': '{"sample":false}' });
  try {
    const p = await page(375, 812, { url: bad.url }); await p.waitFor("document.querySelector('.pick')");
    assert.equal(await p.eval("document.querySelectorAll('.pick').length"), 1);
    assert.match(await p.eval("document.querySelector('#results-body').textContent"), /No results yet/);
    assert.ok(await p.eval("document.querySelector('#sample-note').hidden"), 'real data is not called sample data');
    await p.eval("location.hash = '#/replay/evil.json?step=1'"); await p.theatre(); assert.equal(await overflow(p), 0);
    await p.key('End'); await sleep(100); assert.match(await p.eval("document.querySelector('.verdict').innerText"), /No answer/); assert.equal(await overflow(p), 0);
    assert.equal(await p.eval('window.__pwned'), undefined);
    for (const [f, say] of [['broken.json', /damaged/], ['list.json', /not a replay/], ['gone.json', /does not exist/], ['..%2F..%2Fx.json', /does not exist/]]) { await p.eval(`location.hash = '#/replay/${f}'`); await p.waitFor("document.querySelector('.broken h1')"); await sleep(150); assert.match(await p.eval("document.querySelector('#view').innerText"), say, f); }
    assert.deepEqual(p.logs.filter((l) => /EXCEPTION/.test(l)), []); p.shut();
  } finally { bad.server.close(); }
});
