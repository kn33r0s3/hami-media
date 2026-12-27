// For the tests only: a stand-in for the media server, and people who use the app.
import { createServer } from 'node:http';
import { createHamiLive } from './server.mjs';

export const PASSWORD = 'a quiet mountain road';

const sign = ({ room, subject, role, publishers }) => {
  const claims = { room, sub: subject, roles: role === 'publish' ? ['publish', 'subscribe'] : ['subscribe'], exp: Math.floor(Date.now() / 1000) + 120 };
  if (publishers !== undefined) Object.assign(claims, { publisher_scope: true, publishers });
  return Buffer.from(JSON.stringify(claims)).toString('base64url') + '.genuine';
};

async function listen(server) {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  return 'http://127.0.0.1:' + server.address().port;
}

export async function fakeMedia() {
  const media = { rooms: new Map([['live', newRoom()]]), requests: [], down: false, sign };
  function newRoom() { return { publishers: new Set(), viewers: new Map(), streams: new Set() }; }
  media.restart = () => { for (const room of media.rooms.values()) for (const stream of room.streams) stream.destroy(); media.rooms = new Map([['live', newRoom()]]); };
  media.appRooms = () => [...media.rooms.keys()].filter(name => name !== 'live');
  const server = createServer(async (request, response) => {
    const url = new URL(request.url, 'http://media');
    const answer = (status, body) => response.writeHead(status, { 'Content-Type': 'application/json', 'Access-Control-Allow-Origin': '*' }).end(JSON.stringify(body));
    let text = '';
    for await (const chunk of request) text += chunk;
    const body = text ? JSON.parse(text) : {};
    media.requests.push({ method: request.method, path: url.pathname, body, headers: request.headers });
    if (media.down) return request.socket.destroy();
    if (media.slow === url.pathname) await new Promise(resolve => setTimeout(resolve, 300));
    if (url.pathname.startsWith('/admin/') || url.pathname === '/stats') {
      if (request.headers.authorization !== 'Bearer the-admin-key') return answer(401, { error: 'admin key required' });
      if (url.pathname === '/stats') {
        return answer(200, { rooms: [...media.rooms].map(([room_id, room]) => ({ room_id, publishers: room.publishers.size, tracks: room.publishers.size * 2, subscribers: room.viewers.size })) });
      }
      if (request.method === 'GET') return answer(200, { rooms: [...media.rooms.keys()] });
      if (request.method === 'POST') {
        if (media.rooms.has(body.name)) return answer(409, { error: 'exists' });
        media.rooms.set(body.name, newRoom());
        return answer(201, { room: body.name });
      }
      const name = decodeURIComponent(url.pathname.split('/').pop());
      for (const stream of media.rooms.get(name)?.streams || []) stream.destroy();
      return answer(media.rooms.delete(name) ? 200 : 404, {});
    }
    const token = body.token || url.searchParams.get('token') || '';
    const claims = token.endsWith('.genuine') ? JSON.parse(Buffer.from(token.split('.')[0], 'base64url')) : null;
    if (!claims) return answer(401, { error: 'token' });
    const room = media.rooms.get(claims.room);
    if (!room) return answer(404, { error: 'room' });
    if (url.pathname.startsWith('/publisher') && (!claims.roles.includes('publish') || body.publisher_id !== claims.sub)) return answer(401, { error: 'role' });
    if (url.pathname.startsWith('/viewer') && body.viewer_id !== claims.sub) return answer(401, { error: 'subject' });
    if (url.pathname === '/publisher') { room.publishers.add(claims.sub); return answer(200, { answer: 'sdp' }); }
    if (url.pathname === '/publisher/leave') { room.publishers.delete(claims.sub); return answer(200, { left: claims.sub }); }
    if (url.pathname === '/viewer') {
      const keys = Array.isArray(body.keys) ? body.keys : body.key ? [body.key] : [];
      if (keys.some(key => claims.publisher_scope && !claims.publishers.includes(key.publisher_id))) return answer(403, { error: 'publisher scope' });
      room.viewers.set(body.subscriber_id, claims.sub);
      return answer(200, { answer: 'sdp' });
    }
    if (url.pathname === '/viewer/leave') { return answer(200, { left: room.viewers.delete(body.subscriber_id) }); }
    if (url.pathname.endsWith('/members')) return answer(200, { members: [...room.publishers]
      .filter(id => !claims.publisher_scope || claims.publishers.includes(id))
      .map(id => ({ id, tracks: [{ id: 'v', kind: 'video' }] })) });
    if (url.pathname.endsWith('/events')) {
      response.writeHead(200, { 'Content-Type': 'text/event-stream' }).write(': open\n\n');
      room.streams.add(response);
      response.on('close', () => room.streams.delete(response));
      return;
    }
    answer(404, { error: 'route' });
  });
  media.url = await listen(server);
  media.close = () => { server.closeAllConnections(); return new Promise(resolve => server.close(resolve)); };
  return media;
}

// options: env, rates, away, silence, passwordCost, media (a stand-in), database.
export async function start(t, options = {}) {
  const clock = { offset: 0 };
  const media = options.media || await fakeMedia();
  if (!options.media) t.after(() => media.close());
  const { Media, mediaConfig } = await import('./media.mjs');
  const env = {
    HAMI_MEDIA_PUBLIC_URL: media.url, HAMI_ADMIN_KEY: 'the-admin-key', HAMI_MEDIA_BINARY: '/not/used', HAMI_SFU_HMAC_KEY_FILE: '/not/used', ...options.env
  };
  const logged = [];
  const app = createHamiLive({
    env, database: options.database || ':memory:', now: () => Date.now() + clock.offset, away: options.away, countDelay: 50,
    rates: { signup: { burst: 1000, everyMs: 1 }, ...options.rates }, passwordCost: options.passwordCost || { N: 1024, r: 8, p: 1 },
    pages: new Map([['/index.html', { body: Buffer.from('<!doctype html>'), type: 'text/html; charset=utf-8', packed: null, tag: '"t"' }]]),
    media: new Media(mediaConfig(env), { sign: request => media.sign(request), silence: options.silence }), log: (text, details) => logged.push([text, details])
  });
  const url = await listen(app.server);
  let closed = false;
  const close = async () => { if (!closed) { closed = true; await app.close(); } };
  t.after(close);
  let people = 0;
  const world = {
    ...app, url, media, logged, close,
    later: ms => { clock.offset += ms; },
    look: () => app.broadcasts.look(),
    person: headers => new Person(world, headers),
    async guest(name) {
      const person = new Person(world);
      person.me = (await person.ok('POST', '/session/guest', { displayName: name })).user;
      return person;
    },
    async member(name = 'person' + ++people) {
      const person = new Person(world);
      person.me = (await person.ok('POST', '/auth/signup', { username: name, password: PASSWORD, displayName: name })).user;
      return person;
    },
    async admin(name = 'keeper') {
      const person = await world.member(name);
      app.store.run('UPDATE users SET is_admin = 1 WHERE id = ?', person.me.id);
      return person;
    },
    // An owner whose room is live, with a camera that the media server sees.
    async broadcast(settings = {}) {
      const owner = await world.member();
      const { room } = await owner.ok('POST', '/rooms', { title: 'Evening songs', ...settings });
      await owner.ok('POST', '/rooms/' + room.id + '/broadcast');
      await owner.publish(room.id);
      await world.look();
      return { owner, id: room.id, mediaRoom: app.broadcasts.running(room.id).media_room };
    }
  };
  return world;
}

export class Person {
  constructor(world, headers = {}) {
    this.world = world;
    this.headers = headers;
    this.cookie = '';
    this.studio = 'studio-' + Math.random().toString(36).slice(2, 12);
  }

  async raw(method, path, body, headers = {}) {
    const response = await fetch(this.world.url + path, {
      method, redirect: 'manual', body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body),
      headers: { ...(method === 'GET' ? {} : { 'X-Hami-Live': '1', 'Content-Type': 'application/json' }), ...(this.cookie ? { Cookie: this.cookie } : {}), ...this.headers, ...headers }
    });
    const set = response.headers.get('set-cookie');
    if (set) this.cookie = set.split(';')[0].endsWith('=') ? '' : set.split(';')[0];
    return response;
  }

  // The status and the body; the status alone tells little when a test fails.
  async try(method, path, body, headers) {
    const response = await this.raw(method, '/api' + path, body, headers);
    const value = await response.json().catch(() => null);
    return { status: response.status, code: value?.code, body: value };
  }

  async ok(method, path, body) {
    const { status, body: value } = await this.try(method, path, body);
    if (status >= 300) throw new Error(method + ' ' + path + ' answered ' + status + ' ' + JSON.stringify(value));
    return value;
  }

  async token(id, role = 'subscribe', studio = this.studio, publishers) {
    return this.ok('POST', '/rooms/' + id + '/token', {
      role, ...(role === 'publish' ? { studio } : {}), ...(publishers === undefined ? {} : { publishers })
    });
  }

  // What hami-media-client sends through the signaling proxy.
  async signal(path, body) {
    const response = await this.raw('POST', '/media/primary' + path, body);
    return { status: response.status, body: await response.json().catch(() => null) };
  }

  async publish(id) {
    const { token, room } = await this.token(id, 'publish');
    this.publishToken = token;
    return this.signal('/publisher', { room_id: room, publisher_id: this.me.id, offer: 'sdp', token });
  }

  async watch(id, subscriber = this.me.id + '.1', publishers) {
    const { token, room } = await this.token(id, 'subscribe', undefined, publishers);
    this.viewToken = token;
    const claims = JSON.parse(Buffer.from(token.split('.')[0], 'base64url'));
    const selected = publishers === undefined ? claims.publishers || [] : publishers;
    const keys = selected.map(publisher_id => ({ publisher_id, track_id: 'v' }));
    return this.signal('/viewer', { room_id: room, viewer_id: this.me.id, subscriber_id: subscriber, keys, offer: 'sdp', token });
  }

  // An open event stream. next(name) waits for the next event of that name.
  async listen(id, query = '') {
    const controller = new AbortController();
    const response = await fetch(this.world.url + '/api/rooms/' + id + '/events' + query, { headers: { Cookie: this.cookie, ...this.headers }, signal: controller.signal });
    if (!response.ok) throw new Error('events answered ' + response.status + ' ' + await response.text());
    const events = [];
    let wake = () => {};
    const stream = {
      events, closed: false,
      close: () => controller.abort(),
      count: name => events.filter(event => event.name === name).length,
      last: name => events.filter(event => event.name === name).at(-1)?.data,
      async next(name, matches = () => true, timeout = 3000) {
        const until = Date.now() + timeout;
        for (;;) {
          const at = events.findIndex(event => !event.taken && event.name === name && matches(event.data));
          if (at >= 0) { events[at].taken = true; return events[at].data; }
          const left = until - Date.now();
          if (left <= 0 || (stream.closed && name !== 'end')) throw new Error('no event ' + name + '; got ' + JSON.stringify(events.map(event => event.name)));
          await Promise.race([new Promise(resolve => { wake = resolve; }), new Promise(resolve => setTimeout(resolve, left))]);
        }
      },
      async ended(timeout = 3000) {
        const until = Date.now() + timeout;
        while (!stream.closed && Date.now() < until) await new Promise(resolve => setTimeout(resolve, 10));
        return stream.closed;
      }
    };
    (async () => {
      let text = '';
      const decoder = new TextDecoder();
      for await (const chunk of response.body) {
        text += decoder.decode(chunk, { stream: true });
        for (let at; (at = text.indexOf('\n\n')) >= 0; text = text.slice(at + 2)) {
          const lines = Object.fromEntries(text.slice(0, at).split('\n').map(line => [line.split(': ')[0], line.slice(line.indexOf(': ') + 2)]));
          if (lines.event) events.push({ name: lines.event, id: lines.id, data: JSON.parse(lines.data) });
        }
        wake();
      }
    })().catch(() => {}).finally(() => { stream.closed = true; wake(); });
    stream.hello = await stream.next('hello');
    return stream;
  }
}
