// npm run dev: the media server and Hami Live on this computer, for trying it
// out. Keys and data are kept in .data, which Git ignores.
import { spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const app = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const data = path.join(app, '.data');
const binary = process.env.HAMI_MEDIA_BINARY || path.join(app, '../../../hami-media');
const [mediaPort, port] = [process.env.HAMI_MEDIA_PORT || '8090', process.env.HAMI_LIVE_PORT || '18090'];

const missing = [[binary, 'the media server. In the main folder of the repository, run: go build -o hami-media .'],
  [path.join(app, 'app/build/generated/hamiLiveAssets/index.html'), 'the page. Run: npm ci && npm run build']].find(([file]) => !fs.existsSync(file));
if (missing) {
  console.error('Missing: ' + missing[1]);
  process.exit(1);
}

fs.mkdirSync(data, { recursive: true, mode: 0o700 });
function key(name) {
  const file = path.join(data, name);
  if (!fs.existsSync(file)) fs.writeFileSync(file, randomBytes(32).toString('hex') + '\n', { mode: 0o600 });
  return file;
}

const env = {
  ...process.env, HAMI_LIVE_HOST: '127.0.0.1', HAMI_LIVE_PORT: port, HAMI_MEDIA_BINARY: binary,
  HAMI_SFU_HMAC_KEY_FILE: key('hmac.key'), HAMI_ADMIN_KEY: fs.readFileSync(key('admin.key'), 'utf8').trim(), HAMI_MEDIA_PUBLIC_URL: 'http://127.0.0.1:' + mediaPort
};
const children = [
  spawn(binary, ['-mode', 'serve', '-serve-listen', '127.0.0.1:' + mediaPort, '-max-room-publishers=10'], { env, stdio: 'inherit' }),
  spawn(process.execPath, ['demo-server/server.mjs'], { env, cwd: app, stdio: 'inherit' })
];
// One without the other is of no use.
const stop = () => { for (const child of children) child.kill('SIGTERM'); };
for (const child of children) child.on('exit', code => { process.exitCode ||= code || 0; stop(); });
for (const signal of ['SIGINT', 'SIGTERM']) process.on(signal, stop);
console.log('Open http://localhost:' + port + ' (Ctrl+C stops both servers)');
