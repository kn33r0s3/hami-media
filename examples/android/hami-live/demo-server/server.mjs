// Hami Live's application server: settings, pages, start and stop, and the
// operator's commands. The rules are in app.mjs.
import { createServer } from 'node:http';
import { createHash, randomBytes } from 'node:crypto';
import fs from 'node:fs';
import { BlockList, isIP } from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';
import { CATEGORIES, Passwords, RATES, VERSION, checkPassword, createApp } from './app.mjs';
import { Broadcasts } from './broadcasts.mjs';
import { Feed } from './feed.mjs';
import { ApiError, RateLimits, addressList, sendError } from './http.mjs';
import { Media, httpOrigin, mediaConfig } from './media.mjs';
import { Store, importJSON } from './store.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
// "npm run build" puts the page here, for this server and for the Android app.
const PAGES = path.join(HERE, '../app/build/generated/hamiLiveAssets');
// Not in a visible folder: hami-media's build embeds everything below examples/.
const DEFAULT_DATABASE = path.join(HERE, '../.data/hami-live.sqlite');

const TYPES = {
  '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml', '.webmanifest': 'application/manifest+json; charset=utf-8'
};

// Addresses that the page itself understands.
const SCREEN = /^\/(?:(?:r|studio)\/[A-Za-z0-9_-]{1,64}\/?|(?:studio|you|admin)\/?)?$/;

const PAGE_HEADERS = {
  'Content-Security-Policy': "default-src 'none'; script-src 'self' 'wasm-unsafe-eval' https://cdn.jsdelivr.net/npm/deepar@5.6.22/js/deepar.js; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self' https://cdn.jsdelivr.net/npm/deepar@5.6.22/; worker-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
  'Permissions-Policy': 'camera=(self), microphone=(self), display-capture=(), geolocation=(), payment=(), usb=()',
  'Cross-Origin-Opener-Policy': 'same-origin'
};

function isLoopback(host) {
  const value = String(host || '').trim().toLowerCase().replace(/^\[|\]$/g, '').replace(/^::ffff:(?=\d)/, '');
  return value === 'localhost' || value === '::1' || (isIP(value) === 4 && value.startsWith('127.'));
}

// Everybody else reaches this server through its public HTTPS address, so the
// Host header must not decide what the own origin is.
export function publicOrigin(env) {
  const address = httpOrigin(env.HAMI_LIVE_PUBLIC_URL, 'HAMI_LIVE_PUBLIC_URL');
  if (address && (!address.startsWith('https://') || new URL(address).pathname !== '/')) {
    throw new Error('HAMI_LIVE_PUBLIC_URL must be an https:// address without a path.');
  }
  if (!address && !isLoopback(env.HAMI_LIVE_HOST || '127.0.0.1')) {
    throw new Error('HAMI_LIVE_PUBLIC_URL is required when HAMI_LIVE_HOST is not this computer only.');
  }
  return address;
}

// Two lists, because Node compares IPv4 addresses with IPv6 networks as well.
const NOT_PUBLIC = { 4: new BlockList(), 6: new BlockList() };
for (const [network, bits] of [
  ['0.0.0.0', 8], ['10.0.0.0', 8], ['100.64.0.0', 10], ['127.0.0.0', 8], ['169.254.0.0', 16], ['172.16.0.0', 12], ['192.0.0.0', 24],
  ['192.0.2.0', 24], ['192.88.99.0', 24], ['192.168.0.0', 16], ['198.18.0.0', 15], ['198.51.100.0', 24], ['203.0.113.0', 24], ['224.0.0.0', 3]
]) NOT_PUBLIC[4].addSubnet(network, bits, 'ipv4');
for (const [network, bits] of [['::', 3], ['2001::', 23], ['2001:db8::', 32], ['2002::', 16], ['3fff::', 20], ['4000::', 2], ['8000::', 1]]) {
  NOT_PUBLIC[6].addSubnet(network, bits, 'ipv6');
}

// What the settings say about the media path. The health answer repeats it.
export function transport(env) {
  const address = String(env.HAMI_SFU_ICE_PUBLIC_IP || '').trim();
  const [low, high] = [Number(env.HAMI_SFU_ICE_PORT_MIN), Number(env.HAMI_SFU_ICE_PORT_MAX)];
  const ports = Number.isInteger(low) && Number.isInteger(high) && low >= 1 && high >= low && high <= 65535;
  const family = isIP(address);
  return {
    publicAddress: ports && family > 0 && !NOT_PUBLIC[family].check(address, 'ipv' + family),
    privateNetwork: ports && family > 0 && env.HAMI_SFU_ICE_PRIVATE_NETWORK === 'true',
    turn: Boolean(env.HAMI_SFU_TURN_URL && (
      env.HAMI_SFU_TURN_REST_SECRET ||
      env.HAMI_SFU_TURN_REST_SECRET_FILE ||
      (env.HAMI_SFU_TURN_USERNAME && (env.HAMI_SFU_TURN_PASSWORD || env.HAMI_SFU_TURN_PASSWORD_FILE))
    ))
  };
}

// Pages of the people who run this service, shown on the account page.
function serviceLinks(env) {
  const links = {};
  for (const [name, value] of [['privacy', env.HAMI_LIVE_PRIVACY_URL], ['terms', env.HAMI_LIVE_TERMS_URL], ['contact', env.HAMI_LIVE_CONTACT_URL]]) {
    if (!value) continue;
    if (!/^(https:\/\/|mailto:)\S+$/.test(value)) throw new Error('The address for ' + name + ' must start with https:// or mailto:');
    links[name] = value;
  }
  return links;
}

// The JSON file of the first versions keeps its place and its content.
export function databaseFiles(env) {
  const file = env.HAMI_LIVE_DATABASE_PATH || DEFAULT_DATABASE;
  if (file.endsWith('.json')) return { file: file.slice(0, -5) + '.sqlite', old: file };
  return { file, old: env.HAMI_LIVE_DATABASE_PATH ? path.join(path.dirname(file), 'demo-database.json') : path.join(HERE, 'data/demo-database.json') };
}

// Pages are read once, so that a file changed later cannot mix with this version.
function loadPages() {
  const pages = new Map();
  const add = (url, file) => {
    const body = fs.readFileSync(file);
    const type = TYPES[path.extname(file)];
    pages.set(url, {
      body, type,
      packed: /^(text|image\/svg|application\/manifest)/.test(type) ? gzipSync(body, { level: 9 }) : null,
      tag: '"' + createHash('sha256').update(body).digest('base64url').slice(0, 22) + '"'
    });
  };
  try {
    for (const name of ['index.html', 'app.js', 'app.css', 'app.webmanifest', 'icon.svg']) add('/' + name, path.join(PAGES, name));
  } catch (error) {
    throw new Error('The pages of Hami Live are not built. Run "npm run build" first. (' + error.message + ')');
  }
  return pages;
}

// Tells Android that the app with this signing certificate may open links here.
function appLinks(env) {
  const prints = String(env.HAMI_LIVE_ANDROID_CERT_SHA256 || '').split(/[\s,]+/).filter(Boolean);
  if (!prints.length) return [];
  if (prints.some(print => !/^(?:[0-9A-F]{2}:){31}[0-9A-F]{2}$/i.test(print))) throw new Error('HAMI_LIVE_ANDROID_CERT_SHA256 must look like AB:CD:… with 32 parts.');
  const body = Buffer.from(JSON.stringify([{
    relation: ['delegate_permission/common.handle_all_urls'],
    target: { namespace: 'android_app', package_name: 'org.hamisystems.hamilive', sha256_cert_fingerprints: prints.map(print => print.toUpperCase()) }
  }]));
  return [['/.well-known/assetlinks.json', { body, type: 'application/json; charset=utf-8', packed: null, tag: '"' + prints.join('').slice(0, 20) + '"' }]];
}

function sendPage(request, response, page, publicUrl) {
  const headers = {
    ETag: page.tag, 'Cache-Control': 'no-cache', Vary: 'Accept-Encoding', ...PAGE_HEADERS,
    ...(publicUrl ? { 'Strict-Transport-Security': 'max-age=31536000' } : {})
  };
  if (request.headers['if-none-match'] === page.tag) {
    response.writeHead(304, headers).end();
    return;
  }
  const packed = page.packed && /\bgzip\b/.test(request.headers['accept-encoding'] || '');
  const body = packed ? page.packed : page.body;
  response.writeHead(200, { ...headers, 'Content-Type': page.type, 'Content-Length': body.length, ...(packed ? { 'Content-Encoding': 'gzip' } : {}) });
  response.end(request.method === 'HEAD' ? undefined : body);
}

// env: the settings. The other options replace parts of it in tests.
export function createHamiLive({ env = process.env, database, pages, media, now = Date.now, rates = {}, away, countDelay, passwordCost, claimEvery = 5000, log = () => {} } = {}) {
  // All settings first: a wrong one must not leave a half-started server.
  const publicUrl = publicOrigin(env);
  const links = serviceLinks(env);
  const mediaSettings = mediaConfig(env);
  // With a public address there is a reverse proxy, usually on this computer.
  const trustedProxies = addressList(env.HAMI_LIVE_TRUSTED_PROXIES ?? (publicUrl ? '127.0.0.1 ::1' : ''));
  const { file, old } = databaseFiles(env);
  // A wrong path or a disk that is not there must not look like a new, empty service.
  if (!database && env.HAMI_LIVE_DATABASE_PATH && !fs.existsSync(file) && !fs.existsSync(old)) {
    throw new Error('There is no database at ' + file + '. Please check HAMI_LIVE_DATABASE_PATH. For a new service, create it with the command: init');
  }
  const files = new Map([...pages || loadPages(), ...appLinks(env)]);
  const store = new Store(database || file);
  if (!database) {
    store.claim();
    const imported = importJSON(store, old, CATEGORIES);
    if (imported) log('imported the old database', { from: old, ...imported });
  }
  media ||= new Media(mediaSettings);
  media.log = log;
  media.remember(store);
  const feed = new Feed({ now, countDelay });
  const broadcasts = new Broadcasts({ store, media, feed, now, away, log });
  const handle = createApp({
    store, media, feed, broadcasts, now, log, publicUrl,
    limits: new RateLimits({ ...RATES, ...rates }, now),
    passwords: new Passwords(passwordCost),
    cookie: publicUrl ? '__Host-hami_live' : 'hami_live',
    trustedProxies,
    transport: transport(env),
    links
  });

  const server = createServer(async (request, response) => {
    response.setHeader('X-Content-Type-Options', 'nosniff');
    response.setHeader('Referrer-Policy', 'no-referrer');
    try {
      const url = new URL(request.url, 'http://hami-live.invalid');
      // Without a public address, another web page must not reach this server
      // through a host name that it points to this computer.
      if (!publicUrl && !isLoopback(URL.parse('http://' + request.headers.host)?.hostname)) {
        throw new ApiError(403, 'FOREIGN_REQUEST', 'Open Hami Live as localhost, or set HAMI_LIVE_PUBLIC_URL.');
      }
      if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/media/')) return await handle(request, response, url);
      const page = files.get(SCREEN.test(url.pathname) ? '/index.html' : url.pathname);
      if (!page || !['GET', 'HEAD'].includes(request.method)) {
        response.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' }).end('Not found');
        return;
      }
      sendPage(request, response, page, publicUrl);
    } catch (error) {
      if (!error.status) log('error', { path: String(request.url).split('?')[0], message: error.message });
      if (response.headersSent) response.destroy();
      else sendError(response, error);
      if (!request.complete) request.resume();
    }
  });
  server.requestTimeout = 20000;
  server.headersTimeout = 10000;
  server.keepAliveTimeout = 65000;

  // A full disk or a busy file may pass. Until then, /api/ready says so.
  const patiently = work => () => {
    try {
      work();
    } catch (error) {
      if (error.inUse) throw error;
      log('the database cannot be written', { error: error.message });
    }
  };
  const timers = [
    setInterval(patiently(() => store.cleanUp(now())), 10 * 60 * 1000),
    ...(database ? [] : [setInterval(patiently(() => store.claim()), claimEvery)])
  ];
  for (const timer of timers) timer.unref();
  store.cleanUp(now());
  broadcasts.begin();

  return {
    server, store, feed, broadcasts, media,
    async close() {
      for (const timer of timers) clearInterval(timer);
      feed.stop();
      await broadcasts.stop();
      await new Promise(resolve => setTimeout(resolve, 100)); // for the last events
      server.closeAllConnections();
      await new Promise(resolve => server.close(resolve));
      if (!database) store.release();
      store.close();
    }
  };
}

function print(text, details) {
  const extra = details ? ' ' + Object.entries(details).map(([name, value]) => name + '=' + JSON.stringify(value)).join(' ') : '';
  process.stdout.write(new Date().toISOString() + ' ' + text + extra + '\n');
}

function serve(env) {
  const host = env.HAMI_LIVE_HOST || '127.0.0.1';
  const port = Number(env.HAMI_LIVE_PORT || 18080);
  const app = createHamiLive({ env, log: print });
  app.server.on('error', error => {
    process.stderr.write('Hami Live cannot listen on ' + host + ':' + port + ': ' + error.message + '\n');
    process.exit(1);
  });
  app.server.listen(port, host, () => {
    print('Hami Live ' + VERSION + ' is ready', { address: publicOrigin(env) || 'http://' + host + ':' + port, database: app.store.file, media: app.media.configured });
  });
  let stopping = false;
  for (const signal of ['SIGINT', 'SIGTERM']) {
    process.on(signal, () => {
      if (stopping) process.exit(1);
      stopping = true;
      print('stopping');
      app.close().then(() => process.exit(0), () => process.exit(1));
    });
  }
}

// All but init work while the server runs.
async function command(env, [name, value]) {
  const { file } = databaseFiles(env);
  if (name === 'init' && fs.existsSync(file)) throw new Error('This database exists already: ' + file);
  if (name !== 'init' && !fs.existsSync(file)) throw new Error('There is no database at ' + file);
  const store = new Store(file);
  try {
    const user = () => {
      const found = store.one("SELECT * FROM users WHERE kind = 'account' AND username = ?", String(value || '').toLowerCase());
      if (!found) throw new Error('There is no account with this user name: ' + value);
      return found;
    };
    if (name === 'init') {
      print('database created', { file });
    } else if (name === 'backup') {
      if (!value) throw new Error('Name the new file: backup <file>');
      store.backup(path.resolve(value));
      print('backup written', { file: path.resolve(value) });
    } else if (name === 'reset-password') {
      const { id, username } = user();
      const password = checkPassword(randomBytes(12).toString('base64url'), username);
      const hash = await new Passwords().hash(password);
      store.tx(() => {
        store.run('UPDATE users SET password = ? WHERE id = ?', hash, id);
        store.run('DELETE FROM sessions WHERE user_id = ?', id);
      });
      process.stdout.write('New password for ' + username + ' (please change it after signing in): ' + password + '\n');
    } else if (name === 'delete-account') {
      const { id, username } = user();
      store.run('DELETE FROM users WHERE id = ?', id);
      store.run('INSERT INTO moderation (at, action, target) VALUES (?, ?, ?)', Date.now(), name, id);
      print('account deleted, with its rooms and messages', { username });
    } else if (name === 'grant-admin' || name === 'revoke-admin') {
      const { id, username } = user();
      store.run('UPDATE users SET is_admin = ? WHERE id = ?', name === 'grant-admin' ? 1 : 0, id);
      store.run('INSERT INTO moderation (at, action, target) VALUES (?, ?, ?)', Date.now(), name, id);
      print(name + ' done', { username });
    } else {
      throw new Error('Commands: init, backup <file>, reset-password <user name>, delete-account <user name>, grant-admin <user name>, revoke-admin <user name>');
    }
  } finally {
    store.close();
  }
}

if (process.argv[1] && fs.realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const fail = error => {
    process.stderr.write('Hami Live: ' + error.message + '\n');
    process.exitCode = 1;
  };
  try {
    if (process.argv.length > 2) command(process.env, process.argv.slice(2)).catch(fail);
    else serve(process.env);
  } catch (error) {
    fail(error);
  }
}
