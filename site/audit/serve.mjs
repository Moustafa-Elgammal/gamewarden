// Serves a snapshot of the built site (site/dist) for the checks in this folder.
import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const SRC_DIST = process.env.AUDIT_DIST || '/repo/site/dist';
export const OUT = process.env.AUDIT_OUT || '/out';
// Audit a snapshot: a rebuild of site/dist during the run (another build, a watcher) must not
// change what is being checked. Wait briefly for a build in progress to finish writing.
for (let i = 0; i < 30 && !fs.existsSync(path.join(SRC_DIST, 'index.html')); i++) await new Promise((r) => setTimeout(r, 2000));
if (!fs.existsSync(path.join(SRC_DIST, 'index.html'))) {
  console.error(`site audit: ${SRC_DIST}/index.html is missing. Build the site first (make site-build).`);
  process.exit(2);
}
export const DIST = fs.mkdtempSync(path.join(os.tmpdir(), 'site-dist-'));
fs.cpSync(SRC_DIST, DIST, { recursive: true });
export const BASE = '/gamewarden';

const types = { '.html': 'text/html', '.js': 'text/javascript', '.mjs': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png', '.webp': 'image/webp', '.gif': 'image/gif', '.mp4': 'video/mp4', '.json': 'application/json', '.txt': 'text/plain', '.woff2': 'font/woff2', '.xml': 'application/xml' };
export const server = http
  .createServer((req, res) => {
    let p = decodeURIComponent(req.url.split('?')[0]);
    if (p.startsWith(BASE)) p = p.slice(BASE.length) || '/';
    let f = path.join(DIST, p);
    if (p.endsWith('/')) f = path.join(f, 'index.html');
    fs.readFile(f, (e, d) => {
      if (e || !f.startsWith(DIST + path.sep)) { // nothing from outside the site
        res.writeHead(404);
        res.end();
        return;
      }
      res.writeHead(200, { 'content-type': types[path.extname(f)] || 'application/octet-stream' });
      res.end(d);
    });
  })
  .listen(0, '127.0.0.1');
await new Promise((r) => server.once('listening', r));
export const origin = `http://127.0.0.1:${server.address().port}`;
