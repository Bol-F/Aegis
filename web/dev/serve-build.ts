// Serves the production build with the page policy of the real server and the
// mock API. The browser tests use it, so a policy violation fails a test.
import { readFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { extname, join, normalize, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createMock } from './server.ts';

const root = fileURLToPath(new URL('../../cmd/aegis/assets/dist', import.meta.url));
const port = Number(process.env['PORT'] ?? 4173);

const policy =
  "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'";

const types: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2',
};

const handle = createMock({ live: false });

async function serveFile(pathname: string) {
  const path = normalize(join(root, pathname));
  const inside = path.startsWith(root + sep);
  const known = extname(path) in types;
  // Any other path is a page of the single-page app.
  const file = inside && known ? path : join(root, 'index.html');
  return { body: await readFile(file), type: types[extname(file)] ?? 'application/octet-stream' };
}

const server = createServer((req, res) => {
  void (async () => {
    res.setHeader('Content-Security-Policy', policy);
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.setHeader('Referrer-Policy', 'no-referrer');
    try {
      if (await handle(req, res)) return;
      const { pathname } = new URL(req.url ?? '/', 'http://mock.invalid');
      const { body, type } = await serveFile(decodeURIComponent(pathname));
      res.setHeader('Content-Type', type);
      res.end(body);
    } catch {
      res.statusCode = 404;
      res.end();
    }
  })();
});

server.listen(port, '127.0.0.1', () => {
  console.log(`Serving the build with mock data on http://127.0.0.1:${String(port)}`);
});
