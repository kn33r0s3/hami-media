import { createHmac } from 'node:crypto';

const DEFAULT_TIMEOUT_MS = 10_000;
const MAX_TOKEN_TTL_SECONDS = 24 * 60 * 60;
const MAX_RESPONSE_BYTES = 1 << 20;

export class HamiAPIError extends Error {
  constructor(status, message) {
    super(message ? `Hami API returned HTTP ${status}: ${message}` : `Hami API returned HTTP ${status}`);
    this.name = 'HamiAPIError';
    this.status = status;
    this.apiMessage = message;
  }
}

export class HamiRequestError extends Error {
  constructor(message, cause) {
    super(message, { cause });
    this.name = 'HamiRequestError';
  }
}

function validateRoomName(name) {
  if (typeof name !== 'string' || name.trim() === '') {
    throw new TypeError('room name is required');
  }
  if (name !== name.trim() || name === '.' || name === '..' || /[\\/]/.test(name) || Buffer.byteLength(name) > 128) {
    throw new TypeError('room name must be a single path segment of at most 128 bytes');
  }
}

function trimSecret(bytes) {
  let start = 0;
  let end = bytes.length;
  const whitespace = byte => byte === 0x20 || byte === 0x09 || byte === 0x0a ||
    byte === 0x0b || byte === 0x0c || byte === 0x0d;
  while (start < end && whitespace(bytes[start])) start += 1;
  while (end > start && whitespace(bytes[end - 1])) end -= 1;
  return Buffer.from(bytes.subarray(start, end));
}

async function readLimitedBody(response) {
  if (!response.body) return '';
  const reader = response.body.getReader();
  const chunks = [];
  let length = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      length += value.byteLength;
      if (length > MAX_RESPONSE_BYTES) {
        await reader.cancel();
        throw new HamiRequestError('Hami API response exceeded 1 MiB');
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }
  const body = new Uint8Array(length);
  let offset = 0;
  for (const chunk of chunks) {
    body.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return new TextDecoder().decode(body);
}

export function createClient(config) {
  if (!config || typeof config !== 'object') throw new TypeError('config is required');
  let base;
  try {
    base = new URL(config.baseURL);
  } catch {
    throw new TypeError('baseURL must be an absolute http(s) URL');
  }
  if (!['http:', 'https:'].includes(base.protocol) || base.username || base.password || base.search || base.hash) {
    throw new TypeError('baseURL must be an absolute http(s) URL without credentials, query, or fragment');
  }
  base.pathname = `${base.pathname.replace(/\/+$/, '')}/`;
  const timeoutMs = config.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  if (!Number.isSafeInteger(timeoutMs) || timeoutMs <= 0) {
    throw new TypeError('timeoutMs must be a positive safe integer');
  }
  const fetchImpl = config.fetchImpl ?? globalThis.fetch;
  if (typeof fetchImpl !== 'function') throw new TypeError('fetch is unavailable; provide config.fetchImpl');

  const adminKey = config.adminKey ?? '';
  if (typeof adminKey !== 'string') throw new TypeError('adminKey must be a string');
  const rawTURNURL = config.turnURL ?? '';
  const rawTURNSecret = config.turnRESTSecret ?? '';
  if (typeof rawTURNURL !== 'string' || typeof rawTURNSecret !== 'string') {
    throw new TypeError('turnURL and turnRESTSecret must be strings');
  }
  const turnURL = rawTURNURL.trim();
  const turnRESTSecret = rawTURNSecret.trim();
  if (Boolean(turnURL.trim()) !== Boolean(turnRESTSecret)) {
    throw new TypeError('turnURL and turnRESTSecret must be configured together');
  }
  if (turnRESTSecret && (!/^turns?:/.test(turnURL) || Buffer.byteLength(turnRESTSecret) < 32)) {
    throw new TypeError('TURN configuration needs a turn:/turns: URL and a secret of at least 32 bytes');
  }
  let hmacKey;
  if (typeof config.hmacKey === 'string') hmacKey = trimSecret(Buffer.from(config.hmacKey, 'utf8'));
  else if (config.hmacKey instanceof Uint8Array) hmacKey = trimSecret(Buffer.from(config.hmacKey));
  else if (config.hmacKey === undefined) hmacKey = null;
  else throw new TypeError('hmacKey must be a string or Uint8Array');

  async function request(method, path, body, { admin = false, signal } = {}) {
    if (admin && !adminKey.trim()) throw new Error('adminKey is required for room management');
    const url = new URL(path.replace(/^\/+/, ''), base);
    const headers = {};
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (admin) headers.Authorization = `Bearer ${adminKey}`;
    const timeoutSignal = AbortSignal.timeout(timeoutMs);
    const requestSignal = signal ? AbortSignal.any([signal, timeoutSignal]) : timeoutSignal;
    let response;
    try {
      response = await fetchImpl(url, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: requestSignal,
      });
    } catch (error) {
      throw new HamiRequestError('Hami API request failed', error);
    }
    const text = await readLimitedBody(response);
    let decoded;
    if (text) {
      try {
        decoded = JSON.parse(text);
      } catch (error) {
        if (response.ok) throw new HamiRequestError('Hami API returned invalid JSON', error);
      }
    }
    if (!response.ok) {
      throw new HamiAPIError(response.status, decoded?.error ?? '');
    }
    if (decoded === undefined) throw new HamiRequestError('Hami API returned an empty JSON response');
    return decoded;
  }

  return Object.freeze({
    issueToken(room, subject, role, ttlSeconds = 600) {
      if (!hmacKey || hmacKey.byteLength < 32) throw new Error('hmacKey must contain at least 32 bytes');
      validateRoomName(room);
      if (typeof subject !== 'string' || subject.trim() === '' || Buffer.byteLength(subject) > 128) {
        throw new TypeError('subject must contain 1 to 128 bytes');
      }
      if (!['publish', 'subscribe'].includes(role)) throw new TypeError('role must be publish or subscribe');
      if (!Number.isSafeInteger(ttlSeconds) || ttlSeconds < 1 || ttlSeconds > MAX_TOKEN_TTL_SECONDS) {
        throw new TypeError(`ttlSeconds must be between 1 and ${MAX_TOKEN_TTL_SECONDS}`);
      }
      if (turnRESTSecret && subject.includes(':')) {
        throw new TypeError("TURN REST subject cannot contain ':'");
      }
      const now = Math.floor(Date.now() / 1000);
      const effectiveTTL = turnRESTSecret ? Math.min(ttlSeconds, 600) : ttlSeconds;
      const roles = role === 'publish' ? ['publish', 'subscribe'] : ['subscribe'];
      const claims = { room, roles, sub: subject, exp: now + effectiveTTL, iat: now };
      if (turnRESTSecret) {
        const username = `${now + effectiveTTL}:${subject}`;
        claims.turn_url = turnURL;
        claims.turn_username = username;
        claims.turn_credential = createHmac('sha1', turnRESTSecret).update(username).digest('base64');
      }
      const payload = Buffer.from(JSON.stringify(claims)).toString('base64url');
      const signature = createHmac('sha256', hmacKey).update(payload).digest('base64url');
      return `${payload}.${signature}`;
    },
    async createRoom(name, codec, options) {
      validateRoomName(name);
      if (typeof codec !== 'string' || codec.trim() === '') throw new TypeError('codec is required');
      return request('POST', '/admin/rooms', { name, codec }, { ...options, admin: true });
    },
    async listRooms(options) {
      const result = await request('GET', '/admin/rooms', undefined, { ...options, admin: true });
      if (!Array.isArray(result.rooms)) throw new HamiRequestError('Hami API response is missing rooms');
      return result.rooms;
    },
    async deleteRoom(name, options) {
      validateRoomName(name);
      await request('DELETE', `/admin/rooms/${encodeURIComponent(name)}`, undefined, { ...options, admin: true });
    },
    async revokeToken(token, options) {
      if (typeof token !== 'string' || token.trim() === '' || Buffer.byteLength(token) > 8192) {
        throw new TypeError('token must contain 1 to 8192 bytes');
      }
      const result = await request('POST', '/admin/tokens/revoke', { token }, { ...options, admin: true });
      if (result.revoked !== true) throw new HamiRequestError('Hami server did not confirm token revocation');
    },
    async health(options) {
      const result = await request('GET', '/health', undefined, options);
      if (result.status !== 'ready') throw new HamiRequestError(`Hami server is not ready: status ${JSON.stringify(result.status)}`);
      return result;
    },
    async stats(options) {
      return request('GET', '/stats', undefined, { ...options, admin: Boolean(adminKey) });
    },
  });
}
