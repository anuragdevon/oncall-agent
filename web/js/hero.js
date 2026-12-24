// The illustration behind the headline. It shows the shape of an investigation, with no numbers.
import { createMap, SHOP } from './map.js';
import { calm, whileVisible } from './motion.js';

const lv = (o) => Object.fromEntries(Object.entries(o).map(([k, level]) => [k, { level, text: '' }]));
const BROKEN = lv({ gateway: 'warn', orders: 'warn', payments: 'bad' });
const STORY = [
  [3000, {}, '', '', 'Customer requests flow through the shop.'],
  [2200, lv({ payments: 'bad' }), '', '', 'One service starts to fail.'],
  [2000, BROKEN, '', '', 'The slowdown spreads to everything that depends on it.'],
  [1700, BROKEN, 'gateway', 'reads the alert', 'The agent starts where the alert fired.'],
  [1700, BROKEN, 'orders', 'compares metrics', 'It follows the evidence, one step at a time.'],
  [2600, BROKEN, 'payments', 'finds the cause', 'It names the cause and shows what proves it.'],
  [2600, {}, 'payments', 'fix approved', 'A person approves the fix, and the shop recovers.'],
];

export function heroStory(host, caption, opts = {}) {
  const map = createMap(host, SHOP, { metrics: false, ...opts });
  let i = -1, left = 0;
  const go = (k) => {
    i = k % STORY.length; const [dur, health, focus, tag, text] = STORY[i];
    left = dur; map.update({ health, focus, tag });
    caption.textContent = text;
    if (i === 6) for (const n of ['payments', 'orders', 'gateway']) map.ripple(n);
  };
  go(calm() ? 5 : 0);
  const stop = whileVisible(host, (dt) => { if (calm()) return; left -= dt; if (left <= 0) go(i + 1); });
  return () => { stop(); map.destroy(); };
}
