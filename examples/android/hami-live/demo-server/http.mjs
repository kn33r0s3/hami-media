// Request and answer helpers: bodies, cookies, the client's address, rate limits and text cleaning.
import { BlockList, isIP } from 'node:net';

const MAX_BODY_BYTES = 32 * 1024;

export class ApiError extends Error {
  constructor(status, code, message, extra = {}) {
    super(message);
    this.status = status;
    this.code = code;
    Object.assign(this, extra);
  }
}

// The rest of a body that is too large is thrown away, not left unread: the
// client would see a broken connection instead of the answer.
export function readBody(request, limit) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let bytes = 0;
    request.on('data', chunk => {
      bytes += chunk.length;
      if (bytes <= limit) chunks.push(chunk);
      else reject(new ApiError(413, 'BODY_TOO_LARGE', 'This request is too large.'));
    });
    request.on('end', () => resolve(Buffer.concat(chunks)));
    request.on('close', () => reject(new ApiError(400, 'INCOMPLETE', 'This request is not complete.')));
  });
}

export function parseJSON(body) {
  let value;
  try { value = JSON.parse(body.toString('utf8')); } catch { /* refused below */ }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new ApiError(400, 'INVALID_JSON', 'This request is not valid.');
  return value;
}

export async function readJSON(request) {
  const body = await readBody(request, MAX_BODY_BYTES);
  return body.length ? parseJSON(body) : {};
}

export function sendJSON(response, status, value, headers = {}) {
  const body = JSON.stringify(value);
  response.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(body),
    'Cache-Control': 'no-store',
    ...headers
  });
  response.end(body);
}

export function sendError(response, error) {
  const known = error instanceof ApiError;
  sendJSON(response, known ? error.status : 500, {
    error: known ? error.message : 'Something went wrong on our side. Please try again.',
    code: known ? error.code : 'INTERNAL_ERROR',
    ...(known && error.retryAfter ? { retryAfter: error.retryAfter } : {})
  }, known && error.retryAfter ? { 'Retry-After': String(error.retryAfter) } : {});
}

export function readCookie(request, name) {
  for (const part of String(request.headers.cookie || '').split(';')) {
    const at = part.indexOf('=');
    if (at > 0 && part.slice(0, at).trim() === name) return part.slice(at + 1).trim();
  }
  return '';
}

// A list of addresses and networks such as "127.0.0.1, ::1, 10.0.0.0/8".
export function addressList(text) {
  const list = { 4: new BlockList(), 6: new BlockList() }; // Node compares IPv4 addresses with IPv6 networks as well
  for (const entry of String(text || '').split(/[\s,]+/).filter(Boolean)) {
    const [address, prefix] = entry.split('/');
    const family = isIP(address);
    const bits = prefix === undefined ? (family === 4 ? 32 : 128) : Number(prefix);
    if (!family || !Number.isInteger(bits) || bits < 0 || bits > (family === 4 ? 32 : 128)) {
      throw new Error('not an IP address or network: ' + entry);
    }
    list[family].addSubnet(address, bits, 'ipv' + family);
  }
  return list;
}

const plainAddress = address => String(address || '').replace(/^::ffff:(?=\d+\.)/i, '');
const isListed = (list, address) => isIP(address) > 0 && list[isIP(address)].check(address, 'ipv' + isIP(address));

// X-Forwarded-For counts only as far as trusted proxies wrote it. Everything
// before that is the client's own claim.
export function clientAddress(request, trustedProxies) {
  let address = plainAddress(request.socket.remoteAddress);
  const chain = String(request.headers['x-forwarded-for'] || '').split(',').map(part => plainAddress(part.trim()));
  while (chain.length && isListed(trustedProxies, address)) {
    const next = chain.pop();
    if (!isIP(next)) break;
    address = next;
  }
  return address;
}

// One IPv6 customer usually has a whole /64 network.
export function addressGroup(address) {
  if (isIP(address) !== 6) return address;
  const [head, tail = ''] = address.split('::');
  const left = head ? head.split(':') : [];
  const right = tail ? tail.split(':') : [];
  const missing = address.includes('::') ? Array(Math.max(0, 8 - left.length - right.length)).fill('0') : [];
  return [...left, ...missing, ...right].slice(0, 4).map(part => parseInt(part, 16).toString(16)).join(':') + '::/64';
}

// Token buckets in memory: `burst` at once, then one more every `everyMs`.
export class RateLimits {
  #rules;
  #now;
  #buckets = new Map();

  constructor(rules, now = Date.now) {
    this.#rules = rules;
    this.#now = now;
  }

  #bucket(name, key) {
    const { burst, everyMs } = this.#rules[name];
    const id = name + ' ' + key;
    const now = this.#now();
    const bucket = this.#buckets.get(id) || { left: burst, at: now };
    bucket.left = Math.min(burst, bucket.left + (now - bucket.at) / everyMs);
    bucket.at = now;
    this.#buckets.delete(id); // the map stays in the order of the last use
    this.#buckets.set(id, bucket);
    if (this.#buckets.size > 50000) this.#buckets.delete(this.#buckets.keys().next().value);
    return bucket;
  }

  // Throws when nothing is left.
  take(name, key, message) {
    const bucket = this.#bucket(name, key);
    if (bucket.left < 1) {
      const retryAfter = Math.max(1, Math.ceil((1 - bucket.left) * this.#rules[name].everyMs / 1000));
      throw new ApiError(429, 'TOO_MANY_REQUESTS', message, { retryAfter });
    }
    bucket.left -= 1;
  }

  give(name, key) {
    this.#bucket(name, key).left += 1;
  }
}

// Control characters, direction overrides and blank letters can disguise text.
// Zero-width joiners stay: Nepali letters and many emoji need them.
const DISGUISE = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u00ad\u061c\u115f\u1160\u180e\u200b\u200e\u200f\u2028-\u202e\u2060-\u206f\u2800\u3164\ufeff\uffa0\ufff9-\ufffb]/gu;
const VISIBLE = /[\p{L}\p{N}\p{P}\p{S}]/u;

export const length = text => [...text].length;
// Anything but text counts as empty.
export const asText = value => typeof value === 'string' ? value : '';

// One line: names, titles, search words.
export function cleanLine(value) {
  const text = asText(value).normalize('NFKC').replace(DISGUISE, '').replace(/\s+/gu, ' ').trim();
  return VISIBLE.test(text) ? text : '';
}

// Several lines: messages, descriptions, notes. At most one empty line in a row.
export function cleanText(value) {
  const text = asText(value).normalize('NFC').replace(/\r\n?/g, '\n').replace(DISGUISE, '')
    .replace(/[^\S\n]+/gu, ' ').replace(/ ?\n ?/g, '\n').replace(/\n{3,}/g, '\n\n').trim();
  return VISIBLE.test(text) ? text : '';
}
