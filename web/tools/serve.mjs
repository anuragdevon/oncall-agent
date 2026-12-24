// Tiny static server with the strict policy the page must work under, mounted at /oncall/.
// Usage: node web/tools/serve.mjs [port]
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, join, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const TYPES = { '.html': 'text/html; charset=utf-8', '.css': 'text/css', '.js': 'text/javascript', '.json': 'application/json', '.svg': 'image/svg+xml', '.woff2': 'font/woff2' };
export const CSP = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

export function serve(port = 0, overrides = {}) {
  const server = createServer(async (req, res) => {
    const path = decodeURIComponent(new URL(req.url, 'http://x').pathname);
    if (path === '/') { res.writeHead(302, { Location: '/oncall/' }); return res.end(); }
    const rel = path.replace(/^\/oncall\//, ''), name = rel === '' ? 'index.html' : normalize(rel);
    if (!path.startsWith('/oncall/') || name.startsWith('..')) { res.writeHead(404); return res.end(); }
    try {
      const body = overrides[name] ?? (await readFile(join(ROOT, name)));
      res.writeHead(200, { 'Content-Type': TYPES[extname(name)] || 'application/octet-stream', 'Content-Security-Policy': CSP, 'X-Content-Type-Options': 'nosniff', 'Cache-Control': 'no-store' }); res.end(body);
    } catch { res.writeHead(404, { 'Content-Type': 'text/plain' }); res.end('Not found'); }
  });
  return new Promise((ok) => server.listen(port, '127.0.0.1', () => ok({ server, url: `http://127.0.0.1:${server.address().port}/oncall/` })));
}
if (process.argv[1] === fileURLToPath(import.meta.url)) console.log(`Open ${(await serve(Number(process.argv[2]) || 8080)).url}`);
