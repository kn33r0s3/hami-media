// Everything that talks to Hami Media: its rooms, tokens and statistics, and
// the signaling proxy through which the browser SDK reaches it.
import { execFile } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import dgram from 'node:dgram';
import http from 'node:http';
import https from 'node:https';
import { ApiError, parseJSON, readBody, sendError, sendJSON } from './http.mjs';

const MAX_SIGNALING_BYTES = 128 * 1024;
const MAX_SIGNERS = 8;
const ROOM = /^[A-Za-z0-9_-]{1,64}$/;

// What the proxy passes on, and nothing else. Hami Media reads JSON and queries
// more loosely than this server: "TOKEN" counts as "token" there. So it must
// never see a text that was not built from the values checked here.
const POSTS = new Map([
  ['/publisher', ['room_id', 'publisher_id', 'offer', 'renditions', 'token', 'display_name', 'session_id']],
  ['/publisher/leave', ['room_id', 'publisher_id', 'token', 'session_id']],
  ['/viewer', ['room_id', 'viewer_id', 'subscriber_id', 'key', 'keys', 'offer', 'token', 'switching']],
  ['/viewer/leave', ['room_id', 'viewer_id', 'subscriber_id', 'token']]
]);
const SUBSCRIBER = /^[A-Za-z0-9_.:-]{1,128}$/;
const GETS = /^\/rooms\/([A-Za-z0-9_-]{1,64})\/(members|events)$/;

export function unavailable() {
  return new ApiError(503, 'MEDIA_UNAVAILABLE', 'Live video is not available right now. Please try again in a minute.');
}

export function httpOrigin(value, label) {
  if (!value) return '';
  let url;
  try { url = new URL(value); } catch { /* refused below */ }
  if (!url || !['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) {
    throw new Error(label + ' must be an http(s) address without a user name, query or fragment.');
  }
  return url.toString().replace(/\/$/, '');
}

export function mediaConfig(env) {
  const publicUrl = httpOrigin(env.HAMI_MEDIA_PUBLIC_URL, 'HAMI_MEDIA_PUBLIC_URL');
  const id = env.HAMI_MEDIA_SERVER_ID || 'primary';
  if (!ROOM.test(id)) throw new Error('HAMI_MEDIA_SERVER_ID may contain letters, digits, hyphens and underscores.');
  return {
    id,
    publicUrl,
    adminUrl: httpOrigin(env.HAMI_MEDIA_ADMIN_URL, 'HAMI_MEDIA_ADMIN_URL') || publicUrl,
    adminKey: env.HAMI_ADMIN_KEY || '',
    binary: env.HAMI_MEDIA_BINARY || '',
    // The signer needs the same key and TURN settings as the media server.
    signerEnv: Object.fromEntries(Object.entries(env).filter(([name]) => name === 'PATH' || name === 'HOME' || name.startsWith('HAMI_SFU_')))
  };
}

// Reads what a media token says. Only the media server can tell whether it is
// genuine, so this may refuse a request but never allow one.
function claimsOf(token) {
  try {
    const claims = JSON.parse(Buffer.from(String(token).split('.')[0], 'base64url').toString('utf8'));
    return claims && typeof claims.sub === 'string' && typeof claims.room === 'string' ? claims : null;
  } catch {
    return null;
  }
}

function requestedPublishers(body) {
  const keys = Array.isArray(body?.keys) ? body.keys : body?.key ? [body.key] : [];
  return [...new Set(keys.map(key => key?.publisher_id).filter(id => typeof id === 'string' && id))];
}

export class Media {
  #config;
  #fetch;
  #sign;
  #signing = 0;
  #checking = null;
  #waiting = [];
  // What the proxy let through, also kept in the database: video goes on while
  // this server restarts. Media room and person -> { sender: session,
  // viewers: Map(subscriber ID -> session), streams: Map(response -> session) }
  #links = new Map();
  #store = null;

  #silence;

  constructor(config, { fetchImpl = fetch, sign, silence = 60000 } = {}) {
    this.#silence = silence;
    this.#config = config;
    this.#fetch = fetchImpl;
    this.#sign = sign || (request => this.#runSigner(request));
    this.id = config.id;
    this.changed = () => {}; // somebody began or stopped publishing
    this.log = () => {};
  }

  remember(store) {
    this.#store = store;
    store.dropOldConnections();
    for (const { media_room: room, user_id: userId, subscriber_id: id, session } of store.all('SELECT * FROM connections')) {
      const link = this.#link(room + ' ' + userId);
      if (id) link.viewers.set(id, session);
      else link.sender = session;
    }
  }

  // Everybody who may be connected to this media room.
  people(room) {
    return [...this.#links.keys()].filter(key => key.startsWith(room + ' ')).map(key => key.slice(room.length + 1));
  }

  get configured() {
    const { publicUrl, adminUrl, adminKey, binary, signerEnv } = this.#config;
    return Boolean(publicUrl && adminUrl && adminKey && binary && (signerEnv.HAMI_SFU_HMAC_KEY_FILE || signerEnv.HAMI_SFU_HMAC_KEY));
  }

  async #admin(method, path, body) {
    if (!this.configured) throw unavailable();
    let response;
    try {
      response = await this.#fetch(this.#config.adminUrl + path, {
        method,
        headers: { Authorization: 'Bearer ' + this.#config.adminKey, ...(body ? { 'Content-Type': 'application/json' } : {}) },
        body: body && JSON.stringify(body),
        signal: AbortSignal.timeout(8000)
      });
    } catch {
      throw unavailable();
    }
    return { status: response.status, ok: response.ok, body: await response.json().catch(() => ({})) };
  }

  async roomNames() {
    const { ok, body } = await this.#admin('GET', '/admin/rooms');
    if (!ok || !Array.isArray(body.rooms)) throw unavailable();
    return body.rooms;
  }

  async createRoom(name) {
    const { ok } = await this.#admin('POST', '/admin/rooms', { name, codec: 'H264' });
    if (!ok && !(await this.roomNames()).includes(name)) throw unavailable();
  }

  // Closes every connection of the room. A room that is gone already is fine.
  async deleteRoom(name) {
    const { ok, status } = await this.#admin('DELETE', '/admin/rooms/' + encodeURIComponent(name));
    if (!ok && status !== 404) throw unavailable();
    for (const userId of this.people(name)) this.#links.delete(name + ' ' + userId);
    this.#save('DELETE FROM connections WHERE media_room = ?', name);
  }

  // Publishers, viewers and tracks of every media room, in one request.
  async rooms() {
    const { ok, body } = await this.#admin('GET', '/stats');
    if (!ok || !Array.isArray(body.rooms)) throw unavailable();
    return new Map(body.rooms.map(room => [room.room_id, room]));
  }

  // Hami Media's own program signs, so there is one implementation of tokens.
  // A relay (TURN) accepts the person only as long as the token lives, and 10
  // minutes is the longest that Hami Media allows. The proxy asks the rules
  // again for each request, so a long life does not keep a door open.
  async token({ room, subject, role, publishers, ttl = '10m' }) {
    if (!this.configured) throw unavailable();
    while (this.#signing >= MAX_SIGNERS) await new Promise(resolve => this.#waiting.push(resolve));
    this.#signing++;
    try {
      const token = String(await this.#sign({ room, subject, role, publishers, ttl })).trim();
      if (!claimsOf(token)) throw new Error('no token');
      return token;
    } catch (error) {
      // The program says why, for example that a setting is missing.
      this.log('media token could not be signed', { reason: String(error.stderr || error.message).trim().split('\n').at(-1).slice(0, 300) });
      throw unavailable();
    } finally {
      this.#signing--;
      this.#waiting.shift()?.();
    }
  }

  #runSigner({ room, subject, role, publishers, ttl }) {
    return new Promise((resolve, reject) => {
      const args = [
        '-mode=mint-browser-token', '-browser-token-room=' + room, '-browser-token-role=' + role,
        '-browser-token-subject=' + subject, '-browser-token-ttl=' + ttl
      ];
      if (publishers !== undefined) args.push('-browser-token-publisher-scope=true', '-browser-token-publishers=' + publishers.join(','));
      execFile(this.#config.binary, args, { env: this.#config.signerEnv, timeout: 10000, maxBuffer: 64 * 1024 },
      (error, stdout, stderr) => error ? reject(Object.assign(error, { stderr })) : resolve(stdout));
    });
  }

  // Is the media server up, does it accept the admin key, and does it accept
  // the tokens that this backend signs?
  check() {
    this.#checking ||= this.#check().finally(() => { this.#checking = null; });
    return this.#checking;
  }

  async #check() {
    try {
      const [room] = (await this.roomNames()).filter(name => ROOM.test(name));
      if (!room) return false;
      const token = await this.token({ room, subject: 'hami-live-check', role: 'subscribe', ttl: '30s' });
      const response = await this.#fetch(this.#config.publicUrl + '/rooms/' + room + '/members?token=' + encodeURIComponent(token),
        { signal: AbortSignal.timeout(5000) });
      return response.ok && Array.isArray((await response.json()).members);
    } catch {
      return false;
    }
  }

  // Does the relay (TURN) server answer? Asks what every client asks first.
  // Only for relays over UDP; true if there is none.
  relayAnswers() {
    const [, host, port = '3478', query = ''] = /^turn:\[?([^\]?]+?)\]?(?::(\d+))?(\?.*)?$/.exec(this.#config.signerEnv.HAMI_SFU_TURN_URL || '') || [];
    if (!host || /transport=tcp/i.test(query)) return Promise.resolve(true);
    const request = Buffer.concat([Buffer.from('000100002112a442', 'hex'), randomBytes(12)]);
    return new Promise(resolve => {
      const socket = dgram.createSocket(host.includes(':') ? 'udp6' : 'udp4');
      const timer = setTimeout(() => finish(false), 2000);
      const finish = answer => {
        clearTimeout(timer);
        socket.removeAllListeners().on('error', () => {}).close();
        resolve(answer);
      };
      socket.on('error', () => finish(false));
      socket.on('message', message => { if (message.subarray(4, 20).equals(request.subarray(4))) finish(true); });
      socket.send(request, Number(port), host, error => { if (error) finish(false); });
    });
  }

  async #post(path, body) {
    const response = await this.#fetch(this.#config.publicUrl + path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: AbortSignal.timeout(8000)
    });
    if (!response.ok && response.status !== 404) throw new Error('refused: ' + response.status);
  }

  knows(room, userId, session) {
    const link = this.#links.get(room + ' ' + userId);
    return Boolean(link && (link.sender === session || [...link.viewers.values(), ...link.streams.values()].includes(session)));
  }

  // Ends what this person sends and receives in a media room. With `session`,
  // only what this session does; who sends is unknown after a restart, and then
  // it is ended too.
  async cutOff(room, userId, { viewing = true, sending = true, session, publishers } = {}) {
    const key = room + ' ' + userId;
    const link = this.#links.get(key) || { viewers: new Map(), streams: new Map() };
    const meant = owner => !session || owner === session;
    let selected = null;
    if (viewing && publishers !== undefined && this.#store) {
      selected = new Set(this.#store.all('SELECT subscriber_id, publishers FROM connections WHERE media_room = ? AND user_id = ? AND subscriber_id <> \'\'', room, userId)
        .filter(row => !row.publishers || publishers.some(publisher => {
          try { return JSON.parse(row.publishers).includes(publisher); } catch { return true; }
        }))
        .map(row => row.subscriber_id));
    }
    const viewers = viewing ? [...link.viewers].filter(([id, owner]) => meant(owner) && (!selected || selected.has(id))).map(([id]) => id) : [];
    if (viewing && publishers === undefined) for (const [stream, owner] of link.streams) if (meant(owner)) stream.destroy();
    try {
      const token = await this.token({ room, subject: userId, role: 'publish', ttl: '30s' });
      if (sending && (meant(link.sender) || !link.sender)) {
        await this.#post('/publisher/leave', { room_id: room, publisher_id: userId, token });
        this.#forget(key, '');
      }
      for (const id of viewers) {
        await this.#post('/viewer/leave', { room_id: room, viewer_id: userId, subscriber_id: id, token });
        this.#forget(key, id);
      }
    } catch {
      throw unavailable();
    }
  }

  // allow(claims) throws if this person may not use this media room now. It is
  // asked again after a join, because that can take seconds.
  // session: whose requests these are.
  async proxy(request, response, { path, search, address, session, allow }) {
    if (!this.#config.publicUrl) throw unavailable();
    const read = request.method === 'GET' && GETS.exec(path);
    if (!read && !(request.method === 'POST' && POSTS.has(path))) throw new ApiError(404, 'NOT_FOUND', 'Route not found.');
    const query = read && new URLSearchParams(search);
    const sent = read ? null : parseJSON(await readBody(request, MAX_SIGNALING_BYTES));
    const body = sent && Object.fromEntries(POSTS.get(path).filter(name => Object.hasOwn(sent, name)).map(name => [name, sent[name]]));
    const raw = body && Buffer.from(JSON.stringify(body));
    const token = read ? query.get('token') : body.token;
    const claims = claimsOf(token);
    if (!claims || (read && read[1] !== claims.room)) return sendJSON(response, 401, { error: 'invalid or expired token' });
    allow(claims, { path, body });
    const viewer = path.startsWith('/viewer') && body.subscriber_id;
    if (path.startsWith('/viewer') && (typeof viewer !== 'string' || !SUBSCRIBER.test(viewer))) return sendJSON(response, 400, { error: 'invalid subscriber_id' });

    const key = claims.room + ' ' + claims.sub;
    const stream = read && read[2] === 'events';
    const target = new URL(this.#config.publicUrl + path);
    if (read) target.search = new URLSearchParams({ token, ...(query.get('demand') === '1' ? { demand: '1' } : {}) });
    // Noted before it is made, so that nobody is connected without being known.
    const publishers = path === '/viewer' ? requestedPublishers(body) : [];
    const added = path === '/viewer' && !this.#links.get(key)?.viewers.has(viewer);
    if (added) this.#keep(key, viewer, session, publishers);
    const upstream = (target.protocol === 'https:' ? https : http).request(target, {
      method: request.method,
      headers: {
        accept: request.headers.accept || '*/*',
        'x-forwarded-for': address,
        ...(raw ? { 'content-type': 'application/json', 'content-length': raw.length } : {})
      }
    }, answer => {
      if (answer.statusCode === 200) {
        this.#note(path, key, viewer, session, publishers);
        try {
          if (!path.endsWith('/leave')) allow(claims, { path, body });
        } catch (error) {
          answer.destroy();
          // Only this session ended? Then another device of this person goes on.
          const what = error.code === 'SESSION_REQUIRED' ? { session, sending: path === '/publisher' }
            : error.code === 'STREAM_NOT_ALLOWED' ? { sending: false, publishers: requestedPublishers(body) } : {};
          this.cutOff(claims.room, claims.sub, what).catch(() => this.log('could not cut off somebody who was refused while joining'))
            .then(() => sendError(response, error));
          return;
        }
      } else if (added) this.#forget(key, viewer);
      const headers = { 'Cache-Control': 'no-store' };
      for (const name of ['content-type', 'content-length', 'retry-after']) if (answer.headers[name]) headers[name] = answer.headers[name];
      response.writeHead(answer.statusCode || 502, headers);
      if (stream) {
        response.flushHeaders();
        const { streams } = this.#link(key);
        streams.set(response, session);
        response.on('close', () => streams.delete(response));
      }
      answer.pipe(response);
      answer.on('error', () => response.destroy());
    });
    // An open event stream says something every 15 seconds. If it is silent, it
    // is dead, and the client must notice to connect again.
    upstream.setTimeout(stream ? this.#silence : 30000, () => upstream.destroy(new Error('no answer')));
    upstream.on('error', () => {
      if (response.headersSent) response.destroy();
      else sendJSON(response, 502, { error: 'the media server does not answer' });
    });
    response.on('close', () => { if (!response.writableFinished) upstream.destroy(); });
    upstream.end(raw);
  }

  #link(key) {
    if (!this.#links.has(key)) this.#links.set(key, { viewers: new Map(), streams: new Map() });
    return this.#links.get(key);
  }

  // The memory is right in any case. Without the copy, only a restart forgets.
  #save(sql, ...values) {
    try {
      this.#store?.run(sql, ...values);
    } catch (error) {
      this.log('the database cannot be written', { error: error.message });
    }
  }

  // id: the subscriber, or nothing for what the person sends.
  #keep(key, id, session, publishers = []) {
    const link = this.#link(key);
    if (id) link.viewers.set(id, session);
    else link.sender = session;
    this.#save('INSERT OR REPLACE INTO connections (media_room, user_id, subscriber_id, session, publishers) VALUES (?, ?, ?, ?, ?)', ...key.split(' '), id, session, JSON.stringify(publishers));
  }

  #forget(key, id) {
    const link = this.#links.get(key);
    if (id) link?.viewers.delete(id);
    else delete link?.sender;
    this.#save('DELETE FROM connections WHERE media_room = ? AND user_id = ? AND subscriber_id = ?', ...key.split(' '), id);
  }

  #note(path, key, viewer, session, publishers) {
    if (path === '/viewer') this.#keep(key, viewer, session, publishers);
    if (path === '/viewer/leave') this.#forget(key, viewer);
    if (path === '/publisher') this.#keep(key, '', session);
    if (path === '/publisher/leave') this.#forget(key, '');
    if (path.startsWith('/publisher')) this.changed();
  }
}
