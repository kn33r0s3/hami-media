import { createHash, randomBytes, randomUUID, scrypt as scryptCallback, timingSafeEqual } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import { createServer as createHttpServer } from 'node:http';
import { BlockList, isIP } from 'node:net';
import { promises as fs } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const APP_ROOT = path.resolve(HERE, '..');
const SEED_PATH = path.join(HERE, 'demo-database.json');
const PAGE_PATH = path.join(APP_ROOT, 'app/src/main/assets/index.html');
const SDK_PATH = path.join(APP_ROOT, 'app/build/generated/hamiSdkAssets/hami-live-sdk.js');
const MAX_BODY_BYTES = 32 * 1024;
const SESSION_TTL_MS = 8 * 60 * 60 * 1000;
const TOKEN_TTL = '1m';
const PUBLISHER_LEAVE_TTL = '30s';
const scrypt = promisify(scryptCallback);
const DUMMY_PASSWORD_SALT = 'AAAAAAAAAAAAAAAAAAAAAA';

export class DemoApiError extends Error {
  constructor(status, code, message) {
    super(message);
    this.name = 'DemoApiError';
    this.status = status;
    this.code = code;
  }
}

function hash(value) {
  return createHash('sha256').update(String(value)).digest('hex');
}

function normalizeOrigin(value, label) {
  if (!value) return '';
  let url;
  try { url = new URL(value); }
  catch { throw new Error(label + ' must be an absolute HTTP(S) URL.'); }
  if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password ||
      url.search || url.hash) {
    throw new Error(label + ' must be an HTTP(S) origin or base path without credentials, query or fragment.');
  }
  return url.toString().replace(/\/$/, '');
}

function isLoopbackBindHost(host) {
  const value = String(host || '').trim().toLowerCase().replace(/^\[|\]$/g, '');
  if (value === 'localhost') return true;
  const family = isIP(value);
  if (family === 4) return value.startsWith('127.');
  if (family === 6) {
    if (value === '::1') return true;
    if (value.startsWith('::ffff:')) return isLoopbackBindHost(value.slice(7));
  }
  return false;
}

// Public listeners must have a configured canonical origin. Otherwise the
// app would derive its SDK media URL and same-origin policy from Host headers.
export function validatePublicOriginForBind(host, publicURL) {
  if (isLoopbackBindHost(host)) return '';
  const canonical = normalizeOrigin(publicURL, 'HAMI_LIVE_PUBLIC_URL');
  if (!canonical) {
    throw new Error('HAMI_LIVE_PUBLIC_URL is required when HAMI_LIVE_HOST is not loopback.');
  }
  const parsed = new URL(canonical);
  if (parsed.protocol !== 'https:' || parsed.pathname !== '/') {
    throw new Error('HAMI_LIVE_PUBLIC_URL must be a canonical HTTPS origin when binding beyond loopback.');
  }
  return canonical;
}

function validateDatabase(database) {
  if (!database || database.schemaVersion !== 1 ||
      !Array.isArray(database.users) ||
      !Array.isArray(database.rooms) ||
      !Array.isArray(database.memberships)) {
    throw new Error('Demo database must contain schemaVersion 1, users, rooms and memberships arrays.');
  }
  const ids = new Set();
  const accountEmails = new Set();
  const accountUsernames = new Set();
  const guestDeviceKeys = new Set();
  for (const user of database.users) {
    if (!user || typeof user.id !== 'string' || !/^[A-Za-z0-9_-]{3,64}$/.test(user.id) || ids.has(user.id)) {
      throw new Error('Demo database contains an invalid or duplicate user ID.');
    }
    ids.add(user.id);
    if (user.kind === 'guest') {
      const deviceKeyHash = String(user.deviceKeyHash || '');
      if (!/^[0-9a-f]{64}$/.test(deviceKeyHash) || guestDeviceKeys.has(deviceKeyHash)) {
        throw new Error('Demo database contains an invalid or duplicate guest device key.');
      }
      guestDeviceKeys.add(deviceKeyHash);
    }
    if (user.kind === 'account') {
      const username = String(user.username || '').trim().toLowerCase();
      const email = String(user.email || '').trim().toLowerCase();
      if (!/^[a-z0-9][a-z0-9_-]{2,31}$/.test(username) || accountUsernames.has(username) ||
          (email && accountEmails.has(email)) ||
          !/^[0-9a-f]{128}$/.test(String(user.passwordHash || '')) ||
          !/^[A-Za-z0-9_-]{20,64}$/.test(String(user.passwordSalt || ''))) {
        throw new Error('Demo database contains an invalid or duplicate app account credential.');
      }
      accountUsernames.add(username);
      if (email) accountEmails.add(email);
    }
  }
  const roomIds = new Set();
  for (const room of database.rooms) {
    if (!room || typeof room.id !== 'string' || !/^[a-z0-9][a-z0-9_-]{2,63}$/.test(room.id) || roomIds.has(room.id)) {
      throw new Error('Demo database contains an invalid or duplicate room ID.');
    }
    if (!ids.has(room.hostUserId)) throw new Error('Demo room references a missing host profile: ' + room.id);
    roomIds.add(room.id);
  }
  for (const membership of database.memberships) {
    if (!roomIds.has(membership.roomId) || !ids.has(membership.userId)) {
      throw new Error('Demo database contains a membership with a missing room or user.');
    }
  }
  if (!Array.isArray(database.sessions)) {
    throw new Error('Demo database sessions must be an array.');
  }
  const sessionHashes = new Set();
  for (const session of database.sessions) {
    if (!session || !/^[0-9a-f]{64}$/.test(String(session.tokenHash || '')) ||
        !ids.has(session.userId) || !Number.isSafeInteger(session.expiresAt) ||
        session.expiresAt <= 0 || sessionHashes.has(session.tokenHash)) {
      throw new Error('Demo database contains an invalid or duplicate app session.');
    }
    sessionHashes.add(session.tokenHash);
  }
}

async function writeJSONAtomically(filePath, value) {
  await fs.mkdir(path.dirname(filePath), { recursive: true });
  const temporary = filePath + '.' + process.pid + '.' + randomUUID() + '.tmp';
  const content = JSON.stringify(value, null, 2) + '\n';
  try {
    await fs.writeFile(temporary, content, { encoding: 'utf8', mode: 0o600, flag: 'wx' });
    await fs.rename(temporary, filePath);
  } catch (error) {
    await fs.rm(temporary, { force: true }).catch(() => {});
    throw error;
  }
}

async function openDatabase(databasePath) {
  await fs.mkdir(path.dirname(databasePath), { recursive: true });
  try {
    await fs.access(databasePath);
  } catch {
    await fs.copyFile(SEED_PATH, databasePath);
    await fs.chmod(databasePath, 0o600).catch(() => {});
  }
  let current = JSON.parse(await fs.readFile(databasePath, 'utf8'));
  // Additive migration: older schema-v1 databases did not persist sessions.
  // Store only SHA-256 hashes; raw bearer tokens are never written to disk.
  if (!Array.isArray(current.sessions)) {
    current.sessions = [];
    await writeJSONAtomically(databasePath, current);
  }
  validateDatabase(current);
  let pendingWrite = Promise.resolve();

  return {
    snapshot() {
      return structuredClone(current);
    },
    update(mutator) {
      const operation = pendingWrite.then(async () => {
        const next = structuredClone(current);
        const result = await mutator(next);
        validateDatabase(next);
        await writeJSONAtomically(databasePath, next);
        current = next;
        return result;
      });
      pendingWrite = operation.catch(() => {});
      return operation;
    }
  };
}

function publicUser(user) {
  if (!user) return null;
  return {
    id: user.id,
    displayName: user.displayName,
    handle: user.handle || '',
    username: user.username || '',
    avatarSeed: user.avatarSeed || user.displayName.slice(0, 2).toUpperCase(),
    bio: user.bio || '',
    kind: user.kind,
    sample: user.sample === true
  };
}

function safeDisplayName(value, fallback) {
  const name = String(value || '')
    .replace(/[\u0000-\u001f\u007f]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 32);
  return name || fallback;
}

function normalizeEmail(value) {
  const email = String(value || '').trim().toLowerCase();
  if (email.length > 254 || !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
    throw new DemoApiError(400, 'INVALID_EMAIL', 'Enter a valid email address.');
  }
  return email;
}

function normalizeUsername(value) {
  const username = String(value || '').trim().toLowerCase();
  if (!/^[a-z0-9][a-z0-9_-]{2,31}$/.test(username)) {
    throw new DemoApiError(400, 'INVALID_USERNAME', 'Username must be 3–32 characters using letters, numbers, underscores or hyphens.');
  }
  return username;
}

function normalizeLoginIdentifier(value) {
  const identifier = String(value || '').trim().toLowerCase();
  if (identifier.includes('@')) return normalizeEmail(identifier);
  return normalizeUsername(identifier);
}

function validatePassword(value) {
  if (typeof value !== 'string' || value.length < 10 || value.length > 128) {
    throw new DemoApiError(400, 'INVALID_PASSWORD', 'Password must be 10–128 characters long.');
  }
  return value;
}

async function derivePasswordHash(password, salt) {
  const derived = await scrypt(password, salt, 64, {
    N: 16384,
    r: 8,
    p: 1,
    maxmem: 64 * 1024 * 1024
  });
  return Buffer.from(derived).toString('hex');
}

function passwordMatches(actualHex, expectedHex) {
  const actual = Buffer.from(String(actualHex || ''), 'hex');
  const expected = Buffer.from(String(expectedHex || ''), 'hex');
  return actual.length === 64 && expected.length === 64 && timingSafeEqual(actual, expected);
}

async function readBody(request) {
  const chunks = [];
  let bytes = 0;
  for await (const chunk of request) {
    bytes += chunk.length;
    if (bytes > MAX_BODY_BYTES) throw new DemoApiError(413, 'BODY_TOO_LARGE', 'Request body is too large.');
    chunks.push(chunk);
  }
  if (!chunks.length) return {};
  try { return JSON.parse(Buffer.concat(chunks).toString('utf8')); }
  catch { throw new DemoApiError(400, 'INVALID_JSON', 'A valid JSON request is required.'); }
}

function sendJSON(response, status, value) {
  const body = JSON.stringify(value);
  response.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(body),
    'Cache-Control': 'no-store',
    'X-Content-Type-Options': 'nosniff',
    'Referrer-Policy': 'no-referrer',
    'Cross-Origin-Resource-Policy': 'same-origin'
  });
  response.end(body);
}

function requestOrigin(request, configuredPublicURL) {
  if (configuredPublicURL) return configuredPublicURL;
  const forwardedProto = String(request.headers['x-forwarded-proto'] || '').split(',')[0].trim();
  const protocol = forwardedProto === 'https' ? 'https' : (request.socket.encrypted ? 'https' : 'http');
  return protocol + '://' + request.headers.host;
}

function assertSameOrigin(request, configuredPublicURL) {
  const origin = request.headers.origin;
  if (!origin) return;
  let parsed;
  try { parsed = new URL(origin); }
  catch { throw new DemoApiError(403, 'ORIGIN_REJECTED', 'Request origin was rejected.'); }
  const expectedHost = configuredPublicURL ? new URL(configuredPublicURL).host : request.headers.host;
  if (parsed.host !== expectedHost || !['http:', 'https:'].includes(parsed.protocol) ||
      (configuredPublicURL && parsed.origin !== configuredPublicURL)) {
    throw new DemoApiError(403, 'ORIGIN_REJECTED', 'Request origin was rejected.');
  }
}

export function defaultTokenMinter({ room, subject, role, ttl = TOKEN_TTL }, configuration) {
  const binary = configuration.binary;
  const keyFile = configuration.keyFile;
  if (!binary || !keyFile) {
    throw new DemoApiError(503, 'MEDIA_SIGNER_UNAVAILABLE', 'Hami Media token signing is not configured.');
  }
  const roles = String(role || '').split(',').map(value => value.trim()).filter(Boolean);
  const supportedRoles = new Set(['publish', 'subscribe', 'relay']);
  if (!roles.length || roles.some(value => !supportedRoles.has(value))) {
    throw new DemoApiError(400, 'INVALID_MEDIA_ROLE', 'A valid Hami Media role is required.');
  }
  // Browser minting adds subscribe to publish/relay and includes TURN REST
  // credentials in the signed claims when the shared TURN secret is configured.
  const browserRole = roles.includes('publish') ? 'publish'
    : roles.includes('relay') ? 'relay' : 'subscribe';
  const result = spawnSync(binary, [
    '-mode=mint-browser-token',
    '-browser-token-room=' + room,
    '-browser-token-role=' + browserRole,
    '-browser-token-subject=' + subject,
    '-browser-token-ttl=' + ttl
  ], {
    encoding: 'utf8',
    timeout: 10000,
    env: {
      ...process.env,
      HAMI_SFU_HMAC_KEY_FILE: keyFile,
      HAMI_SFU_ROOM: room
    },
    maxBuffer: 1024 * 1024
  });
  if (result.error || result.status !== 0) {
    throw new DemoApiError(503, 'MEDIA_SIGNER_UNAVAILABLE', 'Hami Media could not issue a media token.');
  }
  const token = String(result.stdout || '').trim();
  if (!token || token.length > 8192) {
    throw new DemoApiError(503, 'MEDIA_SIGNER_UNAVAILABLE', 'Hami Media returned an invalid media token.');
  }
  return token;
}

function makeMediaConfiguration(overrides) {
  const publicUrl = normalizeOrigin(overrides?.publicUrl ?? process.env.HAMI_MEDIA_PUBLIC_URL, 'HAMI_MEDIA_PUBLIC_URL');
  const adminUrl = normalizeOrigin(overrides?.adminUrl ?? process.env.HAMI_MEDIA_ADMIN_URL ?? publicUrl, 'HAMI_MEDIA_ADMIN_URL');
  return {
    id: overrides?.id || process.env.HAMI_MEDIA_SERVER_ID || 'primary',
    publicUrl,
    adminUrl,
    adminKey: overrides?.adminKey ?? process.env.HAMI_ADMIN_KEY ?? '',
    binary: overrides?.binary ?? process.env.HAMI_MEDIA_BINARY ?? '',
    keyFile: overrides?.keyFile ?? process.env.HAMI_SFU_HMAC_KEY_FILE ?? ''
  };
}

async function adminJSON(media, fetchImpl, method, body) {
  if (!media.adminUrl || !media.adminKey) {
    throw new DemoApiError(503, 'MEDIA_ADMIN_UNAVAILABLE', 'Hami Media room administration is not configured.');
  }
  let response;
  try {
    response = await fetchImpl(new URL('/admin/rooms', media.adminUrl), {
      method,
      headers: {
        'Authorization': 'Bearer ' + media.adminKey,
        ...(body ? { 'Content-Type': 'application/json' } : {})
      },
      body: body ? JSON.stringify(body) : undefined,
      signal: AbortSignal.timeout(8000)
    });
  } catch {
    throw new DemoApiError(503, 'MEDIA_ADMIN_UNAVAILABLE', 'Hami Media room administration is unreachable.');
  }
  let payload = {};
  try { payload = await response.json(); } catch {}
  if (!response.ok) {
    const status = response.status === 401 ? 503 : 502;
    throw new DemoApiError(status, 'MEDIA_ADMIN_ERROR', 'Hami Media could not provision this room.');
  }
  return payload;
}

async function leaveMediaPublisher(room, userId, media, fetchImpl, tokenMinter) {
  if (!media.publicUrl || !media.binary || !media.keyFile) {
    throw new DemoApiError(503, 'MEDIA_LEAVE_UNAVAILABLE', 'Hami Media publisher cleanup is not configured.');
  }
  try {
    const token = tokenMinter({
      room: room.mediaRoomId,
      subject: userId,
      role: 'publish',
      ttl: PUBLISHER_LEAVE_TTL
    }, media);
    if (typeof token !== 'string' || !token.trim()) throw new Error('publisher leave token was not issued');
    const response = await fetchImpl(new URL('/publisher/leave', media.publicUrl), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ room_id: room.mediaRoomId, publisher_id: userId, token: token.trim() }),
      signal: AbortSignal.timeout(8000)
    });
    let payload = {};
    try { payload = await response.json(); } catch {}
    if (!response.ok || payload.left !== userId) throw new Error('Hami Media did not confirm publisher removal');
  } catch {
    throw new DemoApiError(503, 'MEDIA_LEAVE_UNAVAILABLE', 'Hami Media could not confirm that your publisher has left. Your host seat remains reserved.');
  }
}

async function ensureMediaRoom(room, media, fetchImpl, provisioned) {
  if (!media.publicUrl || !media.adminUrl || !media.adminKey) {
    throw new DemoApiError(503, 'MEDIA_NOT_CONFIGURED', 'The Hami Media service is not configured for this demo.');
  }
  const key = media.id + ':' + room.mediaRoomId;
  if (provisioned.has(key)) return;
  const existing = await adminJSON(media, fetchImpl, 'GET');
  const names = Array.isArray(existing.rooms) ? existing.rooms : [];
  if (names.includes(room.mediaRoomId)) {
    provisioned.add(key);
    return;
  }
  try {
    await adminJSON(media, fetchImpl, 'POST', { name: room.mediaRoomId, codec: 'H264' });
  } catch (error) {
    const refreshed = await adminJSON(media, fetchImpl, 'GET').catch(() => null);
    const nowExists = refreshed && Array.isArray(refreshed.rooms) && refreshed.rooms.includes(room.mediaRoomId);
    if (!nowExists) throw error;
  }
  provisioned.add(key);
}

async function fetchLivePresence(room, media, fetchImpl, tokenMinter, presenceCache, provisionedRooms) {
  if (!media.publicUrl || !media.binary || !media.keyFile) {
    return { live: false, publishers: 0, source: 'unavailable' };
  }
  const cached = presenceCache.get(room.id);
  if (cached && cached.expiresAt > Date.now()) return cached.value;
  try {
    await ensureMediaRoom(room, media, fetchImpl, provisionedRooms);
    const token = tokenMinter({
      room: room.mediaRoomId,
      subject: 'hami-live-directory',
      role: 'subscribe',
      ttl: '1m'
    }, media);
    const target = new URL(
      media.publicUrl.replace(/\/$/, '') +
      '/rooms/' + encodeURIComponent(room.mediaRoomId) + '/members?token=' + encodeURIComponent(token)
    );
    const response = await fetchImpl(target, { signal: AbortSignal.timeout(5000), cache: 'no-store' });
    if (!response.ok) throw new Error('presence unavailable');
    const payload = await response.json();
    const members = Array.isArray(payload.members) ? payload.members : [];
    const publishers = members.filter(member =>
      Array.isArray(member.tracks) && member.tracks.some(track =>
        track && (track.kind === 'audio' || track.kind === 'video') && track.id
      )
    ).length;
    const value = { live: publishers > 0, publishers, source: 'hami-media' };
    presenceCache.set(room.id, { value, expiresAt: Date.now() + 1500 });
    return value;
  } catch {
    return { live: false, publishers: 0, source: 'unavailable' };
  }
}

const MAX_ROOM_PUBLISHERS = 10;

function roomHostSeatCount(room, database) {
  const seats = new Set([room.hostUserId]);
  for (const membership of database.memberships) {
    if (membership.roomId === room.id && membership.role === 'host') {
      seats.add(membership.userId);
    }
  }
  return seats.size;
}

function makeRoomCard(room, database, presence, viewerId = '') {
  const host = database.users.find(user => user.id === room.hostUserId);
  const membership = database.memberships.find(item =>
    item.roomId === room.id && item.userId === viewerId
  );
  const isOwner = Boolean(viewerId && viewerId === room.hostUserId);
  return {
    id: room.id,
    title: room.title,
    category: room.category,
    description: room.description,
    host: publicUser(host),
    sample: room.isSeed === true,
    isOwner,
    canPublish: isOwner || membership?.role === 'host',
    hostCount: roomHostSeatCount(room, database),
    hostLimit: MAX_ROOM_PUBLISHERS,
    live: presence.live === true,
    publisherCount: presence.publishers,
    presenceSource: presence.source
  };
}

// ICE candidates advertised as public must use globally routable addresses.
// Treat private, shared, loopback, link-local, documentation, benchmarking,
// multicast and reserved ranges as misconfiguration rather than readiness.
const NON_PUBLIC_IPV4 = new BlockList();
for (const [subnet, prefix] of [
  ['0.0.0.0', 8], ['10.0.0.0', 8], ['100.64.0.0', 10],
  ['127.0.0.0', 8], ['169.254.0.0', 16], ['172.16.0.0', 12],
  ['192.0.0.0', 24], ['192.0.2.0', 24], ['192.88.99.0', 24],
  ['192.168.0.0', 16], ['198.18.0.0', 15], ['198.51.100.0', 24],
  ['203.0.113.0', 24], ['224.0.0.0', 4], ['240.0.0.0', 4]
]) {
  NON_PUBLIC_IPV4.addSubnet(subnet, prefix, 'ipv4');
}

const GLOBAL_UNICAST_IPV6 = new BlockList();
GLOBAL_UNICAST_IPV6.addSubnet('2000::', 3, 'ipv6');

const NON_PUBLIC_IPV6 = new BlockList();
for (const [subnet, prefix] of [
  ['::', 128], ['::1', 128], ['::ffff:0:0', 96],
  ['64:ff9b::', 96], ['64:ff9b:1::', 48], ['100::', 64],
  ['2001::', 23], ['2001:db8::', 32], ['2002::', 16], ['3fff::', 20], ['5f00::', 16],
  ['fc00::', 7], ['fe80::', 10], ['ff00::', 8]
]) {
  NON_PUBLIC_IPV6.addSubnet(subnet, prefix, 'ipv6');
}

function isPublicIPAddress(address) {
  const family = isIP(address);
  if (family === 4) return !NON_PUBLIC_IPV4.check(address, 'ipv4');
  if (family === 6) {
    return GLOBAL_UNICAST_IPV6.check(address, 'ipv6') &&
      !NON_PUBLIC_IPV6.check(address, 'ipv6');
  }
  return false;
}

function hasPublicICEConfiguration(env = process.env) {
  const address = String(env.HAMI_SFU_ICE_PUBLIC_IP || '').trim();
  const min = Number(env.HAMI_SFU_ICE_PORT_MIN);
  const max = Number(env.HAMI_SFU_ICE_PORT_MAX);
  return Boolean(isPublicIPAddress(address) && Number.isInteger(min) && min >= 1 &&
    Number.isInteger(max) && max >= min && max <= 65535);
}

function hasTURNConfiguration(env = process.env) {
  return Boolean(String(env.HAMI_SFU_TURN_URL || '').trim() &&
    (String(env.HAMI_SFU_TURN_REST_SECRET || '').trim() ||
     String(env.HAMI_SFU_TURN_REST_SECRET_FILE || '').trim()));
}

function isAllowedHamiClientRoute(method, pathname) {
  if (method === 'POST' &&
      ['/publisher', '/publisher/leave', '/viewer', '/viewer/leave'].includes(pathname)) {
    return true;
  }
  if (method === 'POST' &&
      /^\/rooms\/[A-Za-z0-9_-]{1,64}\/(?:peer-signal|chat)$/.test(pathname)) {
    return true;
  }
  return method === 'GET' &&
    /^\/rooms\/[A-Za-z0-9_-]{1,64}\/(?:members|peers|events)$/.test(pathname);
}

function proxyMedia(request, response, media, targetPath) {
  if (!media.publicUrl) {
    sendJSON(response, 503, { error: 'Hami Media is not configured.' });
    return;
  }
  const target = new URL(media.publicUrl.replace(/\/$/, '') + targetPath);
  if (!isAllowedHamiClientRoute(request.method || 'GET', target.pathname)) {
    sendJSON(response, 404, { error: 'Hami Media client route not found.' });
    return;
  }
  const transport = target.protocol === 'https:' ? https : http;
  const headers = {};
  if (request.headers.accept) headers.accept = request.headers.accept;
  if (request.headers['content-type']) headers['content-type'] = request.headers['content-type'];
  const eventStream = request.method === 'GET' && /\/rooms\/[^/]+\/events$/.test(target.pathname);
  const upstream = transport.request(target, {
    method: request.method,
    headers
  }, upstreamResponse => {
    const responseHeaders = { ...upstreamResponse.headers };
    delete responseHeaders.connection;
    delete responseHeaders['transfer-encoding'];
    response.writeHead(upstreamResponse.statusCode || 502, responseHeaders);
    upstreamResponse.pipe(response);
  });
  upstream.setTimeout(eventStream ? 0 : 30000);
  if (!eventStream) {
    upstream.on('timeout', () => upstream.destroy(new Error('upstream timeout')));
  }
  upstream.on('error', () => {
    if (!response.headersSent) sendJSON(response, 502, { error: 'Hami Media connection failed.' });
    else response.destroy();
  });
  request.on('aborted', () => upstream.destroy());
  response.on('close', () => {
    if (!response.writableEnded) upstream.destroy();
  });
  request.pipe(upstream);
}

export async function createDemoServer(options = {}) {
  const databasePath = options.databasePath || process.env.HAMI_LIVE_DATABASE_PATH ||
    path.join(HERE, 'data', 'demo-database.json');
  const store = await openDatabase(databasePath);
  const configuredPublicURL = normalizeOrigin(
    options.publicAppUrl ?? process.env.HAMI_LIVE_PUBLIC_URL,
    'HAMI_LIVE_PUBLIC_URL'
  );
  if (configuredPublicURL && new URL(configuredPublicURL).pathname !== '/') {
    throw new Error('HAMI_LIVE_PUBLIC_URL must be an HTTPS origin without a path.');
  }
  if (configuredPublicURL && new URL(configuredPublicURL).protocol !== 'https:') {
    throw new Error('HAMI_LIVE_PUBLIC_URL must use HTTPS.');
  }
  const media = makeMediaConfiguration(options.media);
  const environment = options.env || process.env;
  const publicIceConfigured = options.publicIceConfigured === undefined
    ? hasPublicICEConfiguration(environment) : options.publicIceConfigured === true;
  const turnConfigured = options.turnConfigured === undefined
    ? hasTURNConfiguration(environment) : options.turnConfigured === true;
  const mediaServers = new Map([[media.id, media]]);
  const fetchImpl = options.fetchImpl || fetch;
  const tokenMinter = options.tokenMinter || ((parameters, config) => defaultTokenMinter(parameters, config));

  async function probeMediaControlPlane() {
    if (!media.publicUrl || !media.adminUrl || !media.adminKey || !media.binary || !media.keyFile) return false;
    try {
      const healthResponse = await fetchImpl(new URL('/health', media.publicUrl), {
        method: 'GET',
        headers: { accept: 'application/json' },
        signal: AbortSignal.timeout(5000),
        cache: 'no-store'
      });
      if (!healthResponse.ok) return false;
      const health = await healthResponse.json();
      if (!health || health.status !== 'ready') return false;

      const admin = await adminJSON(media, fetchImpl, 'GET');
      if (!admin || !Array.isArray(admin.rooms)) return false;
      const room = admin.rooms.find(name =>
        typeof name === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(name)
      );
      if (!room) return false;

      // Validate the app signer against the running SFU on the exact
      // authenticated subscribe path used by the browser viewer.
      const probeToken = tokenMinter({
        room,
        subject: 'hami-live-readiness',
        role: 'subscribe',
        ttl: '30s'
      }, media);
      if (typeof probeToken !== 'string' || !probeToken.trim() || probeToken.length > 8192) return false;

      const membersURL = new URL('/rooms/' + encodeURIComponent(room) + '/members', media.publicUrl);
      membersURL.searchParams.set('token', probeToken);
      const membersResponse = await fetchImpl(membersURL, {
        method: 'GET',
        headers: { accept: 'application/json' },
        signal: AbortSignal.timeout(5000),
        cache: 'no-store'
      });
      if (!membersResponse.ok) return false;
      const members = await membersResponse.json();
      return Boolean(members && Array.isArray(members.members));
    } catch {
      return false;
    }
  }

  const now = Date.now();
  const initialDatabase = store.snapshot();
  const existingSessions = initialDatabase.sessions.filter(session => session.expiresAt > now);
  if (existingSessions.length !== initialDatabase.sessions.length) {
    const activeHashes = new Set(existingSessions.map(session => session.tokenHash));
    await store.update(database => {
      database.sessions = database.sessions.filter(session => activeHashes.has(session.tokenHash));
    });
  }
  const sessions = new Map(existingSessions.map(session => [
    session.tokenHash,
    { userId: session.userId, expiresAt: session.expiresAt }
  ]));
  const provisionedRooms = new Set();
  const presenceCache = new Map();
  const guestRate = new Map();

  // Per-kind buckets: a shared 30/min/IP bucket made legitimate mass
  // signup+login from one NAT/test host fail with 429 (launch evidence
  // MASS-01). Guest stays tight, signup is bounded but roomy for a demo
  // launch, and login counts failures only so successful sign-ins are
  // never throttled while credential guessing still is.
  const signInLimits = {
    guest: 120,
    signup: 600,
    loginFailure: 30,
    loginFailurePerIP: 120,
    ...(options.signInRateLimits || {})
  };
  function rateBucket(request, kind, consume, suffix = '') {
    const key = kind + ':' + String(request.socket.remoteAddress || 'unknown') + (suffix ? ':' + suffix : '');
    const limit = signInLimits[kind];
    const now = Date.now();
    if (guestRate.size >= 10000) {
      for (const [address, current] of guestRate) {
        if (current.until <= now) guestRate.delete(address);
      }
    }
    if (!guestRate.has(key) && guestRate.size >= 10000) {
      throw new DemoApiError(429, 'SIGN_IN_RATE_LIMIT', 'Sign-in capacity is temporarily full.');
    }
    const bucket = guestRate.get(key);
    if (bucket && bucket.until > now && bucket.count >= limit) {
      throw new DemoApiError(429, 'SIGN_IN_RATE_LIMIT', 'Sign-in limit reached. Try again shortly.');
    }
    if (consume) {
      if (!bucket || bucket.until <= now) guestRate.set(key, { count: 1, until: now + 60000 });
      else bucket.count++;
    }
  }
  function consumeSignInRateLimit(request, kind = 'guest') {
    rateBucket(request, kind, true);
  }

  async function createUserSession(user) {
    const sessionToken = randomBytes(32).toString('base64url');
    const tokenHash = hash(sessionToken);
    const expiresAt = Date.now() + SESSION_TTL_MS;
    await store.update(database => {
      const now = Date.now();
      database.sessions = database.sessions.filter(session => session.expiresAt > now);
      if (database.sessions.length >= 50000) {
        throw new DemoApiError(503, 'DEMO_SESSION_CAP', 'This demo has reached its temporary session limit.');
      }
      database.sessions.push({ tokenHash, userId: user.id, expiresAt });
    });
    for (const [key, current] of sessions) {
      if (current.expiresAt <= Date.now()) sessions.delete(key);
    }
    sessions.set(tokenHash, { userId: user.id, expiresAt });
    return {
      sessionToken,
      expiresInSeconds: SESSION_TTL_MS / 1000,
      user: publicUser(user)
    };
  }

  function selectMediaServer(room) {
    const serverId = room.mediaServerId || media.id;
    const selected = mediaServers.get(serverId);
    if (!selected) {
      throw new DemoApiError(503, 'MEDIA_SERVER_UNAVAILABLE', 'The room media server is not available.');
    }
    return selected;
  }

  function requireSession(request) {
    if (sessions.size >= 10000) {
      const now = Date.now();
      for (const [key, current] of sessions) {
        if (current.expiresAt <= now) sessions.delete(key);
      }
    }
    const header = String(request.headers.authorization || '');
    const match = /^Bearer ([A-Za-z0-9_-]{32,128})$/.exec(header);
    if (!match) throw new DemoApiError(401, 'SESSION_REQUIRED', 'Continue as guest to use Hami Live.');
    const key = hash(match[1]);
    const session = sessions.get(key);
    if (!session || session.expiresAt <= Date.now()) {
      sessions.delete(key);
      throw new DemoApiError(401, 'SESSION_EXPIRED', 'Your guest session expired. Please reconnect.');
    }
    const user = store.snapshot().users.find(item => item.id === session.userId);
    if (!user) {
      sessions.delete(key);
      throw new DemoApiError(401, 'SESSION_EXPIRED', 'Your guest profile is no longer available.');
    }
    return { token: match[1], key, user };
  }

  async function roomDirectory(viewerId = '') {
    const database = store.snapshot();
    const cards = await Promise.all(database.rooms
      .filter(room => room.visibility === 'public')
      .map(async room => {
        const selectedMedia = selectMediaServer(room);
        const presence = await fetchLivePresence(
          room, selectedMedia, fetchImpl, tokenMinter, presenceCache, provisionedRooms
        );
        return makeRoomCard(room, database, presence, viewerId);
      }));
    cards.sort((a, b) => Number(b.live) - Number(a.live) || a.title.localeCompare(b.title));
    return cards;
  }

  async function route(request, response) {
    const parsed = new URL(request.url || '/', requestOrigin(request, configuredPublicURL));
    const pathname = parsed.pathname;

    const mediaProxyMatch = pathname.match(/^\/media\/([A-Za-z0-9_-]{1,64})(\/.*)?$/);
    if (mediaProxyMatch) {
      const selectedMedia = mediaServers.get(mediaProxyMatch[1]);
      if (!selectedMedia) {
        throw new DemoApiError(404, 'MEDIA_SERVER_NOT_FOUND', 'The selected media route is not available.');
      }
      proxyMedia(request, response, selectedMedia, (mediaProxyMatch[2] || '/') + parsed.search);
      return;
    }

    if (pathname.startsWith('/api/')) {
      assertSameOrigin(request, configuredPublicURL);
    }

    if (pathname === '/api/health' && request.method === 'GET') {
      const mediaControlPlaneReady = await probeMediaControlPlane();
      sendJSON(response, 200, {
        ok: true,
        app: 'hami-live-demo',
        demoMode: true,
        mediaConfigured: mediaControlPlaneReady,
        mediaControlPlaneReady,
        publicIceConfigured,
        turnConfigured,
        mediaTransportStatus: mediaControlPlaneReady
          ? (publicIceConfigured ? 'configured_not_verified' : 'signaling_only')
          : 'media_unavailable'
      });
      return;
    }

    if (pathname === '/api/session/guest' && request.method === 'POST') {
      consumeSignInRateLimit(request);

      const input = await readBody(request);
      const deviceKey = String(input.deviceKey || '');
      if (!/^[A-Za-z0-9_-]{20,96}$/.test(deviceKey)) {
        throw new DemoApiError(400, 'INVALID_DEVICE_KEY', 'A valid demo device key is required.');
      }
      const deviceKeyHash = hash(deviceKey);
      let user = null;
      await store.update(database => {
        // Device-key lookup and insert/update share the database write queue.
        // Concurrent tabs on one device therefore resolve to one stable user.
        const existing = database.users.find(item =>
          item.kind === 'guest' && item.deviceKeyHash === deviceKeyHash
        );
        if (existing) {
          existing.displayName = safeDisplayName(input.displayName, existing.displayName);
          user = existing;
          return;
        }
        const suffix = randomBytes(2).toString('hex').toUpperCase();
        const userId = 'guest-' + randomUUID().replace(/-/g, '').slice(0, 24);
        const displayName = safeDisplayName(input.displayName, 'Guest ' + suffix);
        user = {
          id: userId,
          displayName,
          handle: '@' + userId.slice(-8).toLowerCase(),
          avatarSeed: displayName.split(/\s+/).map(part => part[0]).join('').slice(0, 2).toUpperCase(),
          kind: 'guest',
          sample: false,
          deviceKeyHash,
          createdAt: new Date().toISOString()
        };
        database.users.push(user);
      });

      sendJSON(response, 201, await createUserSession(user));
      return;
    }

    if (pathname === '/api/auth/signup' && request.method === 'POST') {
      consumeSignInRateLimit(request, 'signup');
      const input = await readBody(request);
      const email = input.email ? normalizeEmail(input.email) : '';
      const providedUsername = Boolean(String(input.username || '').trim());
      const suggestedUsername = email
        ? email.split('@')[0].toLowerCase().replace(/[^a-z0-9_-]/g, '').slice(0, 32)
        : '';
      const generatedUsername = suggestedUsername.length >= 3
        ? suggestedUsername
        : (email ? 'hami' + hash(email).slice(0, 8) : '');
      const username = normalizeUsername(providedUsername ? input.username : generatedUsername);
      const password = validatePassword(input.password);
      const displayName = safeDisplayName(input.displayName, username);
      const passwordSalt = randomBytes(16).toString('base64url');
      const passwordHash = await derivePasswordHash(password, passwordSalt);
      const user = {
        id: 'user-' + randomUUID().replace(/-/g, '').slice(0, 24),
        displayName,
        username,
        handle: '@' + username,
        avatarSeed: displayName.split(/\s+/).map(part => part[0]).join('').slice(0, 2).toUpperCase(),
        kind: 'account',
        sample: false,
        email,
        passwordSalt,
        passwordHash,
        createdAt: new Date().toISOString()
      };
      await store.update(database => {
        if (database.users.some(item => item.kind === 'account' && item.username === username)) {
          if (providedUsername) {
            throw new DemoApiError(409, 'USERNAME_TAKEN', 'That username is already in use.');
          }
          const base = username.slice(0, 24);
          let candidate = base + '_' + hash(email).slice(0, 4);
          let suffix = 2;
          while (database.users.some(item => item.kind === 'account' && item.username === candidate)) {
            candidate = base.slice(0, 27) + '_' + suffix++;
          }
          user.username = candidate;
          user.handle = '@' + candidate;
        }
        if (email && database.users.some(item => item.kind === 'account' && item.email === email)) {
          throw new DemoApiError(409, 'EMAIL_EXISTS', 'An account already uses this email. Sign in instead.');
        }
        database.users.push(user);
      });
      sendJSON(response, 201, await createUserSession(user));
      return;
    }

    if (pathname === '/api/auth/login' && request.method === 'POST') {
      const input = await readBody(request);
      const identifier = normalizeLoginIdentifier(input.username || input.email);
      rateBucket(request, 'loginFailure', false, identifier);
      const password = typeof input.password === 'string' && input.password.length <= 128
        ? input.password
        : '';
      const user = store.snapshot().users.find(item =>
        item.kind === 'account' && (item.username === identifier || item.email === identifier)
      );
      const salt = user && user.passwordSalt ? user.passwordSalt : DUMMY_PASSWORD_SALT;
      const actualHash = await derivePasswordHash(password, salt);
      if (!user || !passwordMatches(actualHash, user.passwordHash)) {
        // Bound identifier-cardinality attacks as well as repeated guesses for
        // one account. Successful authentication never consumes this IP budget.
        rateBucket(request, 'loginFailurePerIP', true);
        rateBucket(request, 'loginFailure', true, identifier);
        throw new DemoApiError(401, 'INVALID_CREDENTIALS', 'Username/email or password is incorrect.');
      }
      sendJSON(response, 200, await createUserSession(user));
      return;
    }

    if (pathname === '/api/session' && request.method === 'GET') {
      const session = requireSession(request);
      sendJSON(response, 200, { user: publicUser(session.user), expiresInSeconds: Math.floor((sessions.get(session.key).expiresAt - Date.now()) / 1000) });
      return;
    }

    if (pathname === '/api/session' && request.method === 'DELETE') {
      const session = requireSession(request);
      await store.update(database => {
        database.sessions = database.sessions.filter(item => item.tokenHash !== session.key);
      });
      sessions.delete(session.key);
      sendJSON(response, 200, { signedOut: true });
      return;
    }

    if (pathname === '/api/bootstrap' && request.method === 'GET') {
      const session = requireSession(request);
      const database = store.snapshot();
      sendJSON(response, 200, {
        user: publicUser(session.user),
        rooms: await roomDirectory(session.user.id),
        sampleProfiles: database.users.filter(user => user.sample === true).map(publicUser),
        demoMode: true
      });
      return;
    }

    if (pathname === '/api/rooms' && request.method === 'GET') {
      const session = requireSession(request);
      sendJSON(response, 200, { rooms: await roomDirectory(session.user.id) });
      return;
    }

    if (pathname === '/api/rooms' && request.method === 'POST') {
      const session = requireSession(request);
      const input = await readBody(request);
      const title = safeDisplayName(input.title, '');
      if (title.length < 3) throw new DemoApiError(400, 'INVALID_ROOM_TITLE', 'Room title must be at least 3 characters.');
      const database = store.snapshot();
      const base = title.toLowerCase().normalize('NFKD').replace(/[\u0300-\u036f]/g, '')
        .replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 36) || 'live-room';
      let id = base;
      while (database.rooms.some(room => room.id === id)) id = base.slice(0, 30) + '-' + randomBytes(2).toString('hex');
      const room = {
        id,
        mediaRoomId: id,
        title,
        category: 'Live now',
        description: 'A live room hosted by ' + session.user.displayName + '.',
        hostUserId: session.user.id,
        visibility: 'public',
        isSeed: false,
        mediaServerId: media.id,
        createdAt: new Date().toISOString()
      };
      await ensureMediaRoom(room, media, fetchImpl, provisionedRooms);
      await store.update(next => {
        next.rooms.push(room);
        next.memberships.push({
          roomId: room.id,
          userId: session.user.id,
          role: 'host',
          hostRequestStatus: 'approved',
          sample: false
        });
      });
      sendJSON(response, 201, { room: makeRoomCard(room, store.snapshot(), { live: false, publishers: 0, source: 'hami-media' }) });
      return;
    }

    const hostStatusMatch = pathname.match(/^\/api\/rooms\/([a-z0-9][a-z0-9_-]{2,63})\/host-status$/);
    if (hostStatusMatch && request.method === 'GET') {
      const session = requireSession(request);
      const database = store.snapshot();
      const room = database.rooms.find(item => item.id === hostStatusMatch[1] && item.visibility === 'public');
      if (!room) throw new DemoApiError(404, 'ROOM_NOT_FOUND', 'This room is no longer available.');
      const membership = database.memberships.find(item =>
        item.roomId === room.id && item.userId === session.user.id
      );
      const status = room.hostUserId === session.user.id
        ? 'owner'
        : membership?.role === 'host'
          ? 'host'
          : membership?.hostRequestStatus || 'viewer';
      sendJSON(response, 200, {
        status,
        hostCount: roomHostSeatCount(room, database),
        hostLimit: MAX_ROOM_PUBLISHERS,
        owner: publicUser(database.users.find(user => user.id === room.hostUserId))
      });
      return;
    }

    const releaseHostSeatMatch = pathname.match(/^\/api\/rooms\/([a-z0-9][a-z0-9_-]{2,63})\/host-seat$/);
    if (releaseHostSeatMatch && request.method === 'DELETE') {
      const session = requireSession(request);
      const roomId = releaseHostSeatMatch[1];
      let roomToRelease = null;
      await store.update(database => {
        const room = database.rooms.find(item => item.id === roomId && item.visibility === 'public');
        if (!room) throw new DemoApiError(404, 'ROOM_NOT_FOUND', 'This room is no longer available.');
        if (room.hostUserId === session.user.id) {
          throw new DemoApiError(409, 'ROOM_OWNER_CANNOT_RELEASE', 'The room owner keeps the first host seat while the room exists.');
        }
        const membership = database.memberships.find(item =>
          item.roomId === roomId && item.userId === session.user.id
        );
        if (!membership || membership.role !== 'host') {
          throw new DemoApiError(409, 'HOST_SEAT_NOT_HELD', 'You do not hold a co-host seat in this room.');
        }
        if (membership.hostRequestStatus === 'releasing') {
          throw new DemoApiError(409, 'HOST_SEAT_RELEASE_IN_PROGRESS', 'Your Hami Media publisher is already being removed.');
        }
        membership.hostRequestStatus = 'releasing';
        roomToRelease = { ...room };
      });

      try {
        await leaveMediaPublisher(roomToRelease, session.user.id, selectMediaServer(roomToRelease), fetchImpl, tokenMinter);
      } catch (error) {
        await store.update(database => {
          const membership = database.memberships.find(item =>
            item.roomId === roomId && item.userId === session.user.id
          );
          if (membership && membership.role === 'host' && membership.hostRequestStatus === 'releasing') {
            membership.hostRequestStatus = 'approved';
          }
        });
        if (error instanceof DemoApiError) throw error;
        throw new DemoApiError(503, 'MEDIA_LEAVE_UNAVAILABLE', 'Hami Media could not confirm publisher removal. Your host seat remains reserved.');
      }

      let hostCount = 0;
      await store.update(database => {
        const room = database.rooms.find(item => item.id === roomId && item.visibility === 'public');
        const membership = database.memberships.find(item =>
          item.roomId === roomId && item.userId === session.user.id
        );
        if (!room || !membership || membership.role !== 'host' || membership.hostRequestStatus !== 'releasing') {
          throw new DemoApiError(409, 'HOST_SEAT_STATE_CHANGED', 'The host seat changed while Hami Media cleanup was running.');
        }
        membership.role = 'viewer';
        membership.hostRequestStatus = 'released';
        membership.hostDecisionAt = new Date().toISOString();
        hostCount = roomHostSeatCount(room, database);
      });
      sendJSON(response, 200, { status: 'released', hostCount, hostLimit: MAX_ROOM_PUBLISHERS });
      return;
    }

    const hostRequestsMatch = pathname.match(/^\/api\/rooms\/([a-z0-9][a-z0-9_-]{2,63})\/host-requests$/);
    if (hostRequestsMatch && request.method === 'POST') {
      const session = requireSession(request);
      const roomId = hostRequestsMatch[1];
      const database = store.snapshot();
      const room = database.rooms.find(item => item.id === roomId && item.visibility === 'public');
      if (!room) throw new DemoApiError(404, 'ROOM_NOT_FOUND', 'This room is no longer available.');
      if (room.isSeed === true) {
        throw new DemoApiError(409, 'SAMPLE_ROOM_HOSTING_DISABLED', 'Sample rooms are for discovery. Create your own room to host.');
      }
      if (room.hostUserId === session.user.id) {
        throw new DemoApiError(409, 'ROOM_OWNER_ALREADY_HOST', 'You already own this room.');
      }
      const current = database.memberships.find(item =>
        item.roomId === room.id && item.userId === session.user.id
      );
      if (!current || current.role !== 'viewer' && current.role !== 'host') {
        throw new DemoApiError(403, 'ROOM_MEMBERSHIP_REQUIRED', 'Join this room as a viewer before requesting a host seat.');
      }
      if (current.role === 'host') {
        sendJSON(response, 200, { status: 'host', hostCount: roomHostSeatCount(room, database), hostLimit: MAX_ROOM_PUBLISHERS });
        return;
      }
      await store.update(next => {
        const membership = next.memberships.find(item =>
          item.roomId === room.id && item.userId === session.user.id
        );
        if (!membership || membership.role !== 'viewer') {
          throw new DemoApiError(409, 'ROOM_MEMBERSHIP_CHANGED', 'Rejoin the room before requesting a host seat.');
        }
        if (membership.hostRequestStatus !== 'pending') {
          membership.hostRequestStatus = 'pending';
          membership.hostRequestedAt = new Date().toISOString();
          delete membership.hostDecisionAt;
        }
      });
      sendJSON(response, 202, {
        status: 'pending',
        hostCount: roomHostSeatCount(room, store.snapshot()),
        hostLimit: MAX_ROOM_PUBLISHERS
      });
      return;
    }

    if (hostRequestsMatch && request.method === 'GET') {
      const session = requireSession(request);
      const database = store.snapshot();
      const room = database.rooms.find(item => item.id === hostRequestsMatch[1] && item.visibility === 'public');
      if (!room) throw new DemoApiError(404, 'ROOM_NOT_FOUND', 'This room is no longer available.');
      if (room.hostUserId !== session.user.id) {
        throw new DemoApiError(403, 'ROOM_OWNER_REQUIRED', 'Only the room owner can manage co-host requests.');
      }
      const pending = database.memberships
        .filter(item => item.roomId === room.id && item.role !== 'host' && item.hostRequestStatus === 'pending')
        .map(item => ({
          user: publicUser(database.users.find(user => user.id === item.userId)),
          requestedAt: item.hostRequestedAt || ''
        }))
        .filter(item => item.user);
      const hosts = database.memberships
        .filter(item => item.roomId === room.id && item.role === 'host' && item.userId !== room.hostUserId)
        .map(item => publicUser(database.users.find(user => user.id === item.userId)))
        .filter(Boolean);
      sendJSON(response, 200, {
        pending,
        hosts,
        hostCount: roomHostSeatCount(room, database),
        hostLimit: MAX_ROOM_PUBLISHERS
      });
      return;
    }

    const hostDecisionMatch = pathname.match(/^\/api\/rooms\/([a-z0-9][a-z0-9_-]{2,63})\/host-requests\/([A-Za-z0-9_-]{3,64})\/(approve|decline)$/);
    if (hostDecisionMatch && request.method === 'POST') {
      const session = requireSession(request);
      const [, roomId, requestedUserId, decision] = hostDecisionMatch;
      let result;
      await store.update(database => {
        const room = database.rooms.find(item => item.id === roomId && item.visibility === 'public');
        if (!room) throw new DemoApiError(404, 'ROOM_NOT_FOUND', 'This room is no longer available.');
        if (room.hostUserId !== session.user.id) {
          throw new DemoApiError(403, 'ROOM_OWNER_REQUIRED', 'Only the room owner can manage co-host requests.');
        }
        if (requestedUserId === room.hostUserId) {
          throw new DemoApiError(400, 'INVALID_HOST_REQUEST', 'The room owner is already a host.');
        }
        const membership = database.memberships.find(item =>
          item.roomId === roomId && item.userId === requestedUserId
        );
        if (!membership || membership.hostRequestStatus !== 'pending') {
          if (decision === 'approve' && membership?.role === 'host') {
            result = { status: 'host', hostCount: roomHostSeatCount(room, database) };
            return;
          }
          throw new DemoApiError(409, 'HOST_REQUEST_NOT_PENDING', 'This co-host request is no longer pending.');
        }
        if (decision === 'approve') {
          if (roomHostSeatCount(room, database) >= MAX_ROOM_PUBLISHERS) {
            throw new DemoApiError(409, 'ROOM_HOST_LIMIT_REACHED', 'This room already has 10 approved hosts, including its owner.');
          }
          membership.role = 'host';
          membership.hostRequestStatus = 'approved';
        } else {
          membership.role = 'viewer';
          membership.hostRequestStatus = 'declined';
        }
        membership.hostDecisionAt = new Date().toISOString();
        result = {
          status: membership.hostRequestStatus === 'approved' ? 'host' : 'declined',
          hostCount: roomHostSeatCount(room, database)
        };
      });
      sendJSON(response, 200, { ...result, hostLimit: MAX_ROOM_PUBLISHERS });
      return;
    }

    const tokenMatch = pathname.match(/^\/api\/rooms\/([a-z0-9][a-z0-9_-]{2,63})\/token$/);
    if (tokenMatch && request.method === 'POST') {
      const session = requireSession(request);
      const roomId = tokenMatch[1];
      const input = await readBody(request);
      const role = String(input.role || '');
      if (!['publish', 'subscribe'].includes(role)) {
        throw new DemoApiError(400, 'INVALID_MEDIA_ROLE', 'Choose publish or subscribe.');
      }
      const room = store.snapshot().rooms.find(item => item.id === roomId && item.visibility === 'public');
      if (!room) throw new DemoApiError(404, 'ROOM_NOT_FOUND', 'This room is no longer available.');
      const currentMembership = store.snapshot().memberships.find(item =>
        item.roomId === room.id && item.userId === session.user.id
      );
      if (role === 'publish' &&
          room.hostUserId !== session.user.id &&
          (currentMembership?.role !== 'host' || currentMembership.hostRequestStatus === 'releasing')) {
        throw new DemoApiError(403, 'PUBLISH_NOT_ALLOWED', 'The room owner must approve you as a co-host before you can publish.');
      }
      const selectedMedia = selectMediaServer(room);
      await ensureMediaRoom(room, selectedMedia, fetchImpl, provisionedRooms);
      // A publisher also opens HamiClient's room event stream, which requires
      // subscribe permission. Keep both capabilities in the same room/subject token.
      const tokenRoles = role === 'publish' ? 'publish,subscribe' : 'subscribe';
      const token = tokenMinter({
        room: room.mediaRoomId,
        subject: session.user.id,
        role: tokenRoles,
        ttl: TOKEN_TTL
      }, selectedMedia);
      if (typeof token !== 'string' || !token.trim()) {
        throw new DemoApiError(503, 'MEDIA_SIGNER_UNAVAILABLE', 'Hami Media could not issue a media token.');
      }
      await store.update(next => {
        const membership = next.memberships.find(item =>
          item.roomId === room.id && item.userId === session.user.id
        );
        if (role === 'publish' && room.hostUserId !== session.user.id &&
            (!membership || membership.role !== 'host' || membership.hostRequestStatus === 'releasing')) {
          throw new DemoApiError(403, 'PUBLISH_NOT_ALLOWED', 'The room owner must approve you as a co-host before you can publish.');
        }
        if (!membership) {
          next.memberships.push({
            roomId: room.id,
            userId: session.user.id,
            role: role === 'publish' ? 'host' : 'viewer',
            sample: false
          });
        }
      });
      sendJSON(response, 200, {
        token: token.trim(),
        expiresInSeconds: 60,
        room: room.mediaRoomId,
        participantId: session.user.id,
        displayName: session.user.displayName,
        serverUrl: new URL(
          '/media/' + encodeURIComponent(selectedMedia.id),
          requestOrigin(request, configuredPublicURL)
        ).toString()
      });
      return;
    }

    const membershipMatch = pathname.match(/^\/api\/rooms\/([a-z0-9][a-z0-9_-]{2,63})\/membership$/);
    if (membershipMatch && request.method === 'DELETE') {
      const session = requireSession(request);
      const roomId = membershipMatch[1];
      let hostRoomToLeave = null;
      await store.update(database => {
        const room = database.rooms.find(item => item.id === roomId && item.visibility === 'public');
        const membership = database.memberships.find(item =>
          item.roomId === roomId && item.userId === session.user.id
        );
        if (room?.hostUserId === session.user.id && membership?.role === 'host') {
          throw new DemoApiError(409, 'ROOM_OWNER_CANNOT_LEAVE', 'The room owner must close the room before leaving its host seat.');
        }
        if (membership?.role === 'host') {
          if (membership.hostRequestStatus === 'releasing') {
            throw new DemoApiError(409, 'HOST_SEAT_RELEASE_IN_PROGRESS', 'Your Hami Media publisher is already being removed.');
          }
          membership.hostRequestStatus = 'releasing';
          hostRoomToLeave = room ? { ...room } : null;
        }
      });

      if (hostRoomToLeave) {
        try {
          await leaveMediaPublisher(
            hostRoomToLeave, session.user.id, selectMediaServer(hostRoomToLeave), fetchImpl, tokenMinter
          );
        } catch (error) {
          await store.update(database => {
            const membership = database.memberships.find(item =>
              item.roomId === roomId && item.userId === session.user.id
            );
            if (membership && membership.role === 'host' && membership.hostRequestStatus === 'releasing') {
              membership.hostRequestStatus = 'approved';
            }
          });
          if (error instanceof DemoApiError) throw error;
          throw new DemoApiError(503, 'MEDIA_LEAVE_UNAVAILABLE', 'Hami Media could not confirm publisher removal. Your host membership remains active.');
        }
      }

      await store.update(database => {
        const membership = database.memberships.find(item =>
          item.roomId === roomId && item.userId === session.user.id
        );
        if (membership?.role === 'host' && membership.hostRequestStatus === 'releasing') {
          // A host may leave only after the authoritative media leave above.
          database.memberships = database.memberships.filter(item =>
            item.roomId !== roomId || item.userId !== session.user.id || item.sample === true
          );
          return;
        }
        database.memberships = database.memberships.filter(item =>
          item.roomId !== roomId || item.userId !== session.user.id || item.sample === true
        );
      });
      sendJSON(response, 200, { left: true });
      return;
    }

    if (pathname === '/' || pathname === '/index.html') {
      try {
        let html = await fs.readFile(PAGE_PATH, 'utf8');
        html = html.replace('<!-- HAMI_LIVE_BOOTSTRAP -->',
          '<script>window.__HAMI_LIVE_CONFIG__={apiBaseUrl:location.origin,mediaBasePath:"/media"};</script>');
        html = html.replace('<!-- HAMI_LIVE_SDK -->', '<script src="/hami-live-sdk.js"></script>');
        response.writeHead(200, {
          'Content-Type': 'text/html; charset=utf-8',
          'Cache-Control': 'no-store',
          'Content-Security-Policy': "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' blob:; connect-src 'self' https: http:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'",
          'X-Content-Type-Options': 'nosniff',
          'Referrer-Policy': 'no-referrer',
          'X-Frame-Options': 'DENY'
        });
        response.end(html);
      } catch {
        sendJSON(response, 503, { error: 'Hami Live frontend assets are not built. Run npm run build first.' });
      }
      return;
    }

    if (pathname === '/hami-live-sdk.js') {
      try {
        const bundle = await fs.readFile(SDK_PATH);
        response.writeHead(200, {
          'Content-Type': 'text/javascript; charset=utf-8',
          'Cache-Control': 'public, max-age=300',
          'X-Content-Type-Options': 'nosniff'
        });
        response.end(bundle);
      } catch {
        sendJSON(response, 503, { error: 'HamiClient package bundle is not built. Run npm run build first.' });
      }
      return;
    }

    if (pathname === '/manifest.webmanifest') {
      const manifest = {
        name: 'Hami Live',
        short_name: 'Hami Live',
        start_url: '/',
        scope: '/',
        display: 'standalone',
        background_color: '#080e1b',
        theme_color: '#080e1b'
      };
      const body = JSON.stringify(manifest);
      response.writeHead(200, {
        'Content-Type': 'application/manifest+json; charset=utf-8',
        'Content-Length': Buffer.byteLength(body),
        'Cache-Control': 'no-store'
      });
      response.end(body);
      return;
    }

    throw new DemoApiError(404, 'NOT_FOUND', 'Route not found.');
  }

  const server = createHttpServer((request, response) => {
    route(request, response).catch(error => {
      if (response.headersSent) {
        response.destroy();
        return;
      }
      const known = error instanceof DemoApiError;
      sendJSON(response, known ? error.status : 500, {
        error: known ? error.message : 'Hami Live could not complete this request.',
        code: known ? error.code : 'INTERNAL_ERROR'
      });
    });
  });

  return {
    server,
    databasePath,
    mediaConfigured: Boolean(media.publicUrl && media.adminUrl && media.adminKey && media.binary && media.keyFile),
    async close() {
      await new Promise((resolve, reject) => server.close(error => error ? reject(error) : resolve()));
    }
  };
}

export async function startDemoServer() {
  const port = Number(process.env.HAMI_LIVE_PORT || 18080);
  const host = process.env.HAMI_LIVE_HOST || '0.0.0.0';
  validatePublicOriginForBind(host, process.env.HAMI_LIVE_PUBLIC_URL);
  const application = await createDemoServer();
  application.server.listen(port, host, () => {
    process.stdout.write('Hami Live app backend listening on ' + host + ':' + port + '\n');
    process.stdout.write('Demo JSON database: ' + application.databasePath + '\n');
    process.stdout.write('Hami Media configured: ' + (application.mediaConfigured ? 'yes' : 'no') + '\n');
  });
  return application;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  startDemoServer().catch(error => {
    process.stderr.write('Hami Live could not start: ' + error.message + '\n');
    process.exitCode = 1;
  });
}
