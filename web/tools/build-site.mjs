// Builds the page into the auragika.com repository, in the shape its rules need: one fingerprinted
// script and stylesheet with integrity hashes, and everything else under static/oncall/.
// Hugo, which that site already uses, does the bundling. Usage: node web/tools/build-site.mjs <site folder>
import { execFileSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const WEB = fileURLToPath(new URL('..', import.meta.url)), site = resolve(process.argv[2] || '');
if (!process.argv[2] || !existsSync(join(site, 'static/_headers'))) throw new Error('give the folder of the auragika.com repository');
if (JSON.parse(readFileSync(join(WEB, 'data/source.json'))).sample) throw new Error('web/data holds sample data; run oncall export first');

let html = readFileSync(join(WEB, 'index.html'), 'utf8');
const sheets = [...html.matchAll(/<link rel="stylesheet" href="css\/([\w-]+\.css)">\n/g)].map((m) => m[1]);
const tmp = mkdtempSync(join(tmpdir(), 'oncall-site-'));
try {
  mkdirSync(join(tmp, 'layouts')); cpSync(join(WEB, 'js'), join(tmp, 'assets/js'), { recursive: true }); mkdirSync(join(tmp, 'assets/css'));
  writeFileSync(join(tmp, 'assets/css/oncall.css'), sheets.map((f) => readFileSync(join(WEB, 'css', f), 'utf8')).join('\n').replaceAll('../fonts/', '/oncall/fonts/'));
  writeFileSync(join(tmp, 'hugo.toml'), 'baseURL = "https://auragika.com/"\ndisableKinds = ["page", "section", "taxonomy", "term", "rss", "sitemap", "404"]\n');
  writeFileSync(join(tmp, 'layouts/home.html'), `{{ $o := dict "minify" true "target" "es2022" }}
{{ $m := resources.Get "js/main.js" | js.Build (merge $o (dict "format" "esm" "targetPath" "js/oncall.js")) | fingerprint }}
{{ $t := resources.Get "js/theme-init.js" | js.Build (merge $o (dict "targetPath" "js/oncall-theme.js")) | fingerprint }}
{{ $c := resources.Get "css/oncall.css" | minify | fingerprint }}
{{ range slice $t $c $m }}{{ .RelPermalink }} {{ .Data.Integrity }}
{{ end }}`);
  execFileSync('hugo', ['--panicOnWarning', '--quiet', '-s', tmp], { stdio: 'inherit' });
  const [theme, css, main] = readFileSync(join(tmp, 'public/index.html'), 'utf8').trim().split('\n').map((l) => l.trim().split(' ')).map(([path, integrity]) => ({ path, integrity }));

  for (const dir of ['js', 'css']) if (existsSync(join(site, 'static', dir))) for (const f of readdirSync(join(site, 'static', dir))) if (/^oncall[.-]/.test(f)) rmSync(join(site, 'static', dir, f));
  rmSync(join(site, 'static/oncall'), { recursive: true, force: true });
  for (const x of [theme, css, main]) cpSync(join(tmp, 'public', x.path), join(site, 'static', x.path));
  for (const dir of ['data', 'fonts', 'img']) cpSync(join(WEB, dir), join(site, 'static/oncall', dir), { recursive: true });

  html = html.replace(/<link rel="stylesheet" href="css\/[\w-]+\.css">\n/g, '')
    .replace('<script src="js/theme-init.js"></script>', `<meta name="data-base" content="/oncall/data/">\n<link rel="canonical" href="https://auragika.com/oncall/">\n<script src="${theme.path}" integrity="${theme.integrity}"></script>\n<link rel="stylesheet" href="${css.path}" integrity="${css.integrity}">`)
    .replace('<script type="module" src="js/main.js"></script>', `<script type="module" src="${main.path}" integrity="${main.integrity}"></script>`)
    .replaceAll('href="img/', 'href="/oncall/img/').replaceAll('href="fonts/', 'href="/oncall/fonts/');
  if (/(src|href)="(js|css|img|fonts)\//.test(html)) throw new Error('index.html has a link this script does not know');
  writeFileSync(join(site, 'static/oncall/index.html'), html);
  console.log(`built ${main.path}, ${css.path} and static/oncall/`);
} finally { rmSync(tmp, { recursive: true, force: true }); }
