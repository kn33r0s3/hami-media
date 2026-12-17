
test('public app binds require a canonical HTTPS origin while loopback remains local', () => {
  assert.equal(validatePublicOriginForBind('127.0.0.1', ''), '');
  assert.equal(validatePublicOriginForBind('localhost', ''), '');
  assert.equal(validatePublicOriginForBind('::1', ''), '');
  assert.equal(validatePublicOriginForBind('::ffff:127.0.0.1', ''), '');

  assert.throws(
    () => validatePublicOriginForBind('0.0.0.0', ''),
    /HAMI_LIVE_PUBLIC_URL is required/
  );
  assert.throws(
    () => validatePublicOriginForBind('192.0.2.10', 'http://live.example.test'),
    /canonical HTTPS origin/
  );
  assert.throws(
    () => validatePublicOriginForBind('0.0.0.0', 'https://live.example.test/app'),
    /canonical HTTPS origin/
  );
  assert.equal(
    validatePublicOriginForBind('0.0.0.0', 'https://live.example.test'),
    'https://live.example.test'
  );
});

import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { createServer } from 'node:http';
import { chmod, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { createDemoServer, defaultTokenMinter, validatePublicOriginForBind } from './server.mjs';

async function listen(server) {
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  return 'http://127.0.0.1:' + server.address().port;
}

async function jsonResponse(response) {
  const content = await response.text();
  return content ? JSON.parse(content) : {};
}

test('default media token minter uses browser-token mode for TURN-capable claims', async t => {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'hami-token-minter-'));
  const binary = path.join(directory, 'hami-media');
  const argsPath = path.join(directory, 'args.txt');
  const script = '#!/bin/sh\nprintf "%s\\n" "$@" > "$(dirname "$0")/args.txt"\nprintf "%s\\n" "fake-browser-token"\n';
  await writeFile(binary, script);
  await chmod(binary, 0o700);
  t.after(() => rm(directory, { recursive: true, force: true }));

  const token = defaultTokenMinter({
    room: 'live-room',
    subject: 'user-123',
    role: 'publish,subscribe',
    ttl: '10m'
  }, { binary, keyFile: '/private/hami-hmac.key' });
  assert.equal(token, 'fake-browser-token');

  const args = (await readFile(argsPath, 'utf8')).trim().split('\n');
  assert.ok(args.includes('-mode=mint-browser-token'));
  assert.ok(args.includes('-browser-token-room=live-room'));
  assert.ok(args.includes('-browser-token-role=publish'));
  assert.ok(args.includes('-browser-token-subject=user-123'));
  assert.ok(args.includes('-browser-token-ttl=10m'));
  assert.ok(!args.includes('-mode=mint-token'));
});

test('.env.example contains every server environment name without secret values', async () => {
  const serverSource = await readFile(new URL('./server.mjs', import.meta.url), 'utf8');
  const example = await readFile(new URL('./.env.example', import.meta.url), 'utf8');
  const serverNames = new Set([...serverSource.matchAll(/process\.env\.([A-Z][A-Z0-9_]*)/g)]
    .map(match => match[1]));
  const exampleNames = new Set(example.split(/\r?\n/)
    .map(line => line.match(/^([A-Z][A-Z0-9_]*)=/)?.[1])
    .filter(Boolean));
  const missing = [...serverNames].filter(name => !exampleNames.has(name)).sort();
  assert.deepEqual(missing, []);
  for (const line of example.split(/\r?\n/).filter(line => line.includes('KEY') || line.includes('SECRET'))) {
    if (!line) continue;
    assert.equal(line.includes('replace-with') || line.includes('replace-'), false, line);
  }
});

async function fixture(t, options = {}) {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'hami-live-demo-'));
  const databasePath = path.join(directory, 'database.json');
  const rooms = new Set();
  const requests = [];
  const media = createServer(async (request, response) => {
    const url = new URL(request.url || '/', 'http://localhost');
    requests.push({ method: request.method, path: url.pathname, authorization: request.headers.authorization });
    response.setHeader('Content-Type', 'application/json');
    if (url.pathname === '/health') {
      response.end(JSON.stringify({ status: 'ready' }));
      return;
    }
    if (url.pathname === '/admin/rooms') {
      if (request.headers.authorization !== 'Bearer demo-admin-secret') {
        response.writeHead(401).end(JSON.stringify({ error: 'admin authorization required' }));
        return;
      }
      if (request.method === 'GET') {
        response.end(JSON.stringify({ rooms: [...new Set(['live', ...rooms])] }));
        return;
      }
      if (request.method === 'POST') {
        const chunks = [];
        for await (const chunk of request) chunks.push(chunk);
        const body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        rooms.add(body.name);
        response.writeHead(201).end(JSON.stringify({ room: body.name, participants: 0 }));
        return;
      }
    }
    if (url.pathname === '/publisher/leave' && request.method === 'POST') {
      const chunks = [];
      for await (const chunk of request) chunks.push(chunk);
      const body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
      publisherLeaves.push(body);
      if (options.failPublisherLeave) {
        response.writeHead(502).end(JSON.stringify({ error: 'publisher leave unavailable' }));
        return;
      }
      if (!String(body.token || '').startsWith('signed-publish-')) {
        response.writeHead(401).end(JSON.stringify({ error: 'publish token required' }));
        return;
      }
      response.end(JSON.stringify({ left: body.publisher_id }));
      return;
    }
    if (url.pathname.startsWith('/rooms/') && url.pathname.endsWith('/members')) {
      if (!url.searchParams.get('token')?.startsWith('signed-subscribe-')) {
        response.writeHead(401).end(JSON.stringify({ error: 'token required' }));
        return;
      }
      response.end(JSON.stringify({ members: [] }));
      return;
    }
    if (url.pathname.startsWith('/rooms/') && url.pathname.endsWith('/chat') && request.method === 'POST') {
      const chunks = [];
      for await (const chunk of request) chunks.push(chunk);
      const body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
      response.writeHead(200).end(JSON.stringify({ delivered: true, text: body.text, from: body.from }));
      return;
    }
    if (url.pathname.startsWith('/rooms/') && url.pathname.endsWith('/events')) {
      response.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-cache'
      });
      response.write(': hami event stream ready\\n\\n');
      const finish = setTimeout(() => {
        response.end('event: heartbeat\\ndata: {}\\n\\n');
      }, 60);
      response.on('close', () => clearTimeout(finish));
      return;
    }
    if (url.pathname.startsWith('/media-smoke')) {
      response.end(JSON.stringify({ proxied: true }));
      return;
    }
    response.writeHead(404).end(JSON.stringify({ error: 'not found' }));
  });
  const mediaURL = await listen(media);
  const signed = [];
  const publisherLeaves = [];
  const serverOptions = {
    databasePath,
    publicIceConfigured: options.publicIceConfigured ?? (options.env ? undefined : false),
    turnConfigured: options.turnConfigured ?? (options.env ? undefined : false),
    env: options.env,
    media: {
      id: 'primary',
      publicUrl: mediaURL,
      adminUrl: mediaURL,
      adminKey: 'demo-admin-secret',
      binary: '/test/hami-media',
      keyFile: '/test/hami-hmac.key'
    },
    tokenMinter(parameters) {
      signed.push({ ...parameters });
      return 'signed-' + parameters.role + '-' + parameters.room + '-' + parameters.subject;
    },
    ...options
  };
  let application = await createDemoServer(serverOptions);
  let appURL = await listen(application.server);
  t.after(async () => {
    await application.close();
    await new Promise(resolve => media.close(resolve));
    await rm(directory, { recursive: true, force: true });
  });
  async function restart() {
    await application.close();
    application = await createDemoServer(serverOptions);
    appURL = await listen(application.server);
  }
  async function api(url, init = {}, sessionToken = '') {
    const headers = { ...(init.headers || {}) };
    if (sessionToken) headers.Authorization = 'Bearer ' + sessionToken;
    if (init.body && !headers['Content-Type']) headers['Content-Type'] = 'application/json';
    const response = await fetch(appURL + url, { ...init, headers });
    return { response, body: await jsonResponse(response) };
  }
  async function guest(deviceKey = 'device-key-1234567890123456', displayName = 'Demo Guest') {
    return api('/api/session/guest', {
      method: 'POST',
      body: JSON.stringify({ deviceKey, displayName })
    });
  }
  return { get appURL() { return appURL; }, api, guest, restart, rooms, requests, signed, publisherLeaves, databasePath };
}

test('guest sessions persist app identity in JSON without exposing device keys', async t => {
  const f = await fixture(t);
  const { response, body } = await f.guest();
  assert.equal(response.status, 201);
  assert.match(body.sessionToken, /^[A-Za-z0-9_-]{40,}$/);
  assert.equal(body.user.displayName, 'Demo Guest');
  assert.equal(body.user.kind, 'guest');
  assert.equal(body.user.sample, false);

  const current = await f.api('/api/session', {}, body.sessionToken);
  assert.equal(current.response.status, 200);
  assert.equal(current.body.user.id, body.user.id);

  const stored = await readFile(f.databasePath, 'utf8');
  assert.equal(stored.includes('device-key-1234567890123456'), false);
  assert.equal(stored.includes(body.sessionToken), false);

  const logout = await f.api('/api/session', { method: 'DELETE' }, body.sessionToken);
  assert.equal(logout.response.status, 200);
  assert.equal(logout.body.signedOut, true);
  const afterLogout = await f.api('/api/session', {}, body.sessionToken);
  assert.equal(afterLogout.response.status, 401);
});

test('concurrent guest bootstrap requests for one device converge on one app identity', async t => {
  const f = await fixture(t);
  const deviceKey = 'same-device-concurrent-bootstrap-123456';
  const [first, second] = await Promise.all([
    f.guest(deviceKey, 'First Tab'),
    f.guest(deviceKey, 'Second Tab')
  ]);
  assert.equal(first.response.status, 201);
  assert.equal(second.response.status, 201);
  assert.equal(first.body.user.id, second.body.user.id);

  const current = await f.api('/api/session', {}, first.body.sessionToken);
  const secondCurrent = await f.api('/api/session', {}, second.body.sessionToken);
  assert.equal(current.response.status, 200);
  assert.equal(secondCurrent.response.status, 200);
  assert.equal(current.body.user.id, secondCurrent.body.user.id);

  const database = JSON.parse(await readFile(f.databasePath, 'utf8'));
  const deviceKeyHash = createHash('sha256').update(deviceKey).digest('hex');
  const matchingUsers = database.users.filter(user => user.deviceKeyHash === deviceKeyHash);
  assert.equal(matchingUsers.length, 1);
  assert.equal(matchingUsers[0].id, first.body.user.id);
});

test('app sessions survive backend restart while only token hashes are stored', async t => {
  const f = await fixture(t);
  const guest = await f.guest('restart-device-key-1234567890', 'Restart Guest');
  assert.equal(guest.response.status, 201);
  const sessionToken = guest.body.sessionToken;
  const before = JSON.parse(await readFile(f.databasePath, 'utf8'));
  const persisted = before.sessions.find(item => item.userId === guest.body.user.id);
  assert.ok(persisted);
  assert.ok(persisted.expiresAt > Date.now());
  assert.match(persisted.tokenHash, /^[0-9a-f]{64}$/);
  assert.equal(JSON.stringify(before).includes(sessionToken), false);

  await f.restart();
  const restored = await f.api('/api/session', {}, sessionToken);
  assert.equal(restored.response.status, 200);
  assert.equal(restored.body.user.id, guest.body.user.id);
  assert.equal(restored.body.user.displayName, 'Restart Guest');

  const logout = await f.api('/api/session', { method: 'DELETE' }, sessionToken);
  assert.equal(logout.response.status, 200);
  const afterLogout = await f.api('/api/session', {}, sessionToken);
  assert.equal(afterLogout.response.status, 401);
  const after = JSON.parse(await readFile(f.databasePath, 'utf8'));
  assert.equal(after.sessions.some(item => item.tokenHash === persisted.tokenHash), false);
});

test('bootstrap returns sample profiles and real Hami room presence, not seeded live counts', async t => {
  const f = await fixture(t);
  const guest = await f.guest();
  const { response, body } = await f.api('/api/bootstrap', {}, guest.body.sessionToken);
  assert.equal(response.status, 200);
  assert.equal(body.demoMode, true);
  assert.equal(body.sampleProfiles.length, 5);
  assert.equal(body.rooms.length, 5);
  assert.ok(body.rooms.every(room => room.live === false));
  assert.ok(body.rooms.every(room => room.publisherCount === 0));
  assert.ok(body.rooms.every(room => room.presenceSource === 'hami-media'));
  assert.ok(body.rooms.every(room => room.sample === true));
  assert.equal(f.rooms.size, 5);
  assert.ok(f.signed.some(item => item.subject === 'hami-live-directory' && item.role === 'subscribe'));
});

test('creating a room provisions it through Hami admin and only host can publish', async t => {
  const f = await fixture(t);
  const guest = await f.guest();
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'My first live' })
  }, guest.body.sessionToken);
  assert.equal(created.response.status, 201);
  assert.equal(created.body.room.title, 'My first live');
  assert.equal(created.body.room.id, 'my-first-live');
  assert.equal(f.rooms.has('my-first-live'), true);
  assert.ok(f.requests.some(item => item.method === 'POST' && item.path === '/admin/rooms'));

  const publish = await f.api('/api/rooms/my-first-live/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, guest.body.sessionToken);
  assert.equal(publish.response.status, 200);
  assert.equal(publish.body.token, 'signed-publish,subscribe-my-first-live-' + guest.body.user.id);
  assert.equal(publish.body.room, 'my-first-live');
  assert.equal(publish.body.participantId, guest.body.user.id);
  assert.equal(publish.body.serverUrl, f.appURL + '/media/primary');
  assert.ok(f.signed.some(item => item.role === 'publish,subscribe' && item.subject === guest.body.user.id));
});

test('sample host is not impersonated and cannot be published by another guest', async t => {
  const f = await fixture(t);
  const guest = await f.guest();
  const result = await f.api('/api/rooms/hami-lounge/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, guest.body.sessionToken);
  assert.equal(result.response.status, 403);
  assert.equal(result.body.code, 'PUBLISH_NOT_ALLOWED');
  assert.equal(f.signed.length, 0);
});

test('viewer token is scoped to the selected application room and identity', async t => {
  const f = await fixture(t);
  const guest = await f.guest();
  const result = await f.api('/api/rooms/hami-lounge/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, guest.body.sessionToken);
  assert.equal(result.response.status, 200);
  assert.equal(result.body.token, 'signed-subscribe-hami-lounge-' + guest.body.user.id);
  assert.equal(f.signed.at(-1).room, 'hami-lounge');
  assert.equal(f.signed.at(-1).subject, guest.body.user.id);
  assert.equal(f.signed.at(-1).ttl, '1m');
  assert.equal(result.body.expiresInSeconds, 60);
  assert.equal(f.signed.at(-1).role, 'subscribe');
});

test('untrusted API requests cannot read the room catalogue or issue tokens', async t => {
  const f = await fixture(t);
  const rooms = await f.api('/api/rooms');
  assert.equal(rooms.response.status, 401);
  const token = await f.api('/api/rooms/hami-lounge/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  });
  assert.equal(token.response.status, 401);
});

test('server health reveals readiness booleans but never server endpoints or secrets', async t => {
  const f = await fixture(t);
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.ok, true);
  assert.equal(body.mediaConfigured, true);
  assert.equal(body.mediaControlPlaneReady, true);
  assert.equal(body.publicIceConfigured, false);
  assert.equal(body.turnConfigured, false);
  assert.equal(body.mediaTransportStatus, 'signaling_only');
  const serialized = JSON.stringify(body);
  assert.equal(serialized.includes('demo-admin-secret'), false);
  assert.equal(serialized.includes('signed-'), false);
  assert.equal(serialized.includes('127.0.0.1'), false);
});

test('server health distinguishes public ICE and TURN configuration from signaling readiness', async t => {
  const f = await fixture(t, { publicIceConfigured: true, turnConfigured: true });
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.mediaConfigured, true);
  assert.equal(body.mediaControlPlaneReady, true);
  assert.equal(body.publicIceConfigured, true);
  assert.equal(body.turnConfigured, true);
  assert.equal(body.mediaTransportStatus, 'configured_not_verified');
});

test('server health refuses connected readiness when the Hami SFU is not ready', async t => {
  const f = await fixture(t, {
    fetchImpl: async (input, init) => {
      if (new URL(String(input)).pathname === '/health') {
        return new Response(JSON.stringify({ status: 'starting' }), {
          status: 503,
          headers: { 'Content-Type': 'application/json' }
        });
      }
      return fetch(input, init);
    }
  });
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.ok, true);
  assert.equal(body.mediaConfigured, false);
  assert.equal(body.mediaControlPlaneReady, false);
  assert.equal(body.mediaTransportStatus, 'media_unavailable');
});

test('server health validates its signed subscribe token against a real SFU room', async t => {
  const f = await fixture(t);
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.mediaConfigured, true);
  assert.equal(body.mediaControlPlaneReady, true);
  assert.ok(f.signed.some(item => item.room === 'live' &&
    item.subject === 'hami-live-readiness' && item.role === 'subscribe' && item.ttl === '30s'));
  assert.ok(f.requests.some(item => item.method === 'GET' && item.path === '/rooms/live/members'));
});

test('server health refuses readiness when the running SFU rejects the signed probe token', async t => {
  const f = await fixture(t, {
    fetchImpl: async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.startsWith('/rooms/') && url.pathname.endsWith('/members')) {
        return new Response(JSON.stringify({ error: 'invalid or expired token' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' }
        });
      }
      return fetch(input, init);
    }
  });
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.ok, true);
  assert.equal(body.mediaConfigured, false);
  assert.equal(body.mediaControlPlaneReady, false);
  assert.equal(body.mediaTransportStatus, 'media_unavailable');
});

test('server health refuses connected readiness when Hami room-admin authentication fails', async t => {
  const f = await fixture(t, {
    fetchImpl: async (input, init) => {
      if (new URL(String(input)).pathname === '/admin/rooms') {
        return new Response(JSON.stringify({ error: 'admin authorization required' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' }
        });
      }
      return fetch(input, init);
    }
  });
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.mediaConfigured, false);
  assert.equal(body.mediaControlPlaneReady, false);
  assert.equal(body.mediaTransportStatus, 'media_unavailable');
});

test('server health refuses connected readiness when the media token signer fails', async t => {
  const f = await fixture(t, {
    tokenMinter() {
      throw new Error('signing key unavailable');
    }
  });
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.mediaConfigured, false);
  assert.equal(body.mediaControlPlaneReady, false);
  assert.equal(body.mediaTransportStatus, 'media_unavailable');
});

test('server health rejects an invalid public ICE address even when a UDP range is present', async t => {
  const f = await fixture(t, {
    env: {
      HAMI_SFU_ICE_PUBLIC_IP: 'not-an-ip-address',
      HAMI_SFU_ICE_PORT_MIN: '40000',
      HAMI_SFU_ICE_PORT_MAX: '49151'
    }
  });
  const { response, body } = await f.api('/api/health');
  assert.equal(response.status, 200);
  assert.equal(body.mediaConfigured, true);
  assert.equal(body.mediaControlPlaneReady, true);
  assert.equal(body.publicIceConfigured, false);
  assert.equal(body.mediaTransportStatus, 'signaling_only');
});

test('server health rejects non-public IPv4 and IPv6 ICE addresses', async t => {
  const addresses = [
    '0.0.0.0', '10.0.0.8', '100.64.0.8', '127.0.0.1',
    '169.254.1.2', '172.16.0.1', '192.168.1.2', '192.0.2.10',
    '198.18.0.1', '198.51.100.2', '203.0.113.2', '224.0.0.1',
    '::', '::1', '::ffff:192.0.2.1', '64:ff9b::192.0.2.1',
    '100::1', '2001:db8::1', '2002::1', '3fff::1', '5f00::1', 'fc00::1', 'fe80::1', 'fec0::1', 'ff02::1'
  ];
  for (const address of addresses) {
    const f = await fixture(t, {
      env: {
        HAMI_SFU_ICE_PUBLIC_IP: address,
        HAMI_SFU_ICE_PORT_MIN: '40000',
        HAMI_SFU_ICE_PORT_MAX: '49151'
      }
    });
    const { response, body } = await f.api('/api/health');
    assert.equal(response.status, 200, address);
    assert.equal(body.publicIceConfigured, false, address);
    assert.equal(body.mediaTransportStatus, 'signaling_only', address);
  }
});

test('server health accepts globally routable IPv4 and IPv6 ICE addresses', async t => {
  for (const address of ['8.8.8.8', '2606:4700:4700::1111']) {
    const f = await fixture(t, {
      env: {
        HAMI_SFU_ICE_PUBLIC_IP: address,
        HAMI_SFU_ICE_PORT_MIN: '40000',
        HAMI_SFU_ICE_PORT_MAX: '49151'
      }
    });
    const { response, body } = await f.api('/api/health');
    assert.equal(response.status, 200, address);
    assert.equal(body.publicIceConfigured, true, address);
    assert.equal(body.mediaTransportStatus, 'configured_not_verified', address);
  }
});

test('guest sign-in validates device IDs and request bodies', async t => {
  const f = await fixture(t);
  const invalidDevice = await f.api('/api/session/guest', {
    method: 'POST',
    body: JSON.stringify({ deviceKey: 'short' })
  });
  assert.equal(invalidDevice.response.status, 400);
  assert.equal(invalidDevice.body.code, 'INVALID_DEVICE_KEY');
  const invalidJSON = await f.api('/api/session/guest', { method: 'POST', body: '{' });
  assert.equal(invalidJSON.response.status, 400);
  assert.equal(invalidJSON.body.code, 'INVALID_JSON');
});


test('media HTTP API is proxied through the app origin, not exposed to customers', async t => {
  const f = await fixture(t);
  const response = await fetch(f.appURL + '/media/primary/rooms/hami-lounge/members?token=signed-subscribe-demo');
  assert.equal(response.status, 200);
  assert.deepEqual(await jsonResponse(response), { members: [] });
});

test('the backend rejects cross-origin browser writes', async t => {
  const f = await fixture(t);
  const response = await fetch(f.appURL + '/api/session/guest', {
    method: 'POST',
    headers: {
      Origin: 'https://attacker.example',
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ deviceKey: 'device-key-1234567890123456' })
  });
  const body = await jsonResponse(response);
  assert.equal(response.status, 403);
  assert.equal(body.code, 'ORIGIN_REJECTED');
});

test('configured public app origin is used for SDK media routing', async t => {
  const f = await fixture(t, {publicAppUrl: 'https://live.hami.test'});
  const guest = await f.guest();
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({title: 'Public app origin'})
  }, guest.body.sessionToken);
  assert.equal(created.response.status, 201);
  const token = await f.api('/api/rooms/public-app-origin/token', {
    method: 'POST', body: JSON.stringify({role: 'publish'})
  }, guest.body.sessionToken);
  assert.equal(token.response.status, 200);
  assert.equal(token.body.serverUrl, 'https://live.hami.test/media/primary');
});


test('Hami event streams remain streaming through the app media proxy', async t => {
  const f = await fixture(t);
  const response = await fetch(f.appURL + '/media/primary/rooms/hami-lounge/events?token=signed-subscribe-demo');
  assert.equal(response.status, 200);
  assert.equal(response.headers.get('content-type'), 'text/event-stream');
  const body = await response.text();
  assert.match(body, /hami event stream ready/);
});

test('chat POST preserves exact text through the app media proxy', async t => {
  const f = await fixture(t);
  const guest = await f.guest();
  const joined = await f.api('/api/rooms/hami-lounge/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, guest.body.sessionToken);
  assert.equal(joined.response.status, 200);
  const exactText = 'viewer-order2-exact-chat';
  const response = await fetch(f.appURL + '/media/primary/rooms/hami-lounge/chat', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token: joined.body.token, text: exactText, from: 'Live Viewer' })
  });
  assert.equal(response.status, 200);
  const body = await response.json();
  assert.equal(body.delivered, true);
  assert.equal(body.text, exactText);
  assert.equal(body.from, 'Live Viewer');
});

test('unknown app-selected media server routes do not fall through to the configured node', async t => {
  const f = await fixture(t);
  const response = await fetch(f.appURL + '/media/other/rooms/hami-lounge/events?token=invalid');
  const body = await jsonResponse(response);
  assert.equal(response.status, 404);
  assert.equal(body.code, 'MEDIA_SERVER_NOT_FOUND');
});


test('media proxy exposes only the HamiClient public API, not admin or stats routes', async t => {
  const f = await fixture(t);
  for (const route of [
    '/media/primary/stats',
    '/media/primary/admin/rooms',
    '/media/primary/metrics',
    '/media/primary/debug/pprof'
  ]) {
    const response = await fetch(f.appURL + route);
    const body = await jsonResponse(response);
    assert.equal(response.status, 404, route);
    assert.equal(body.error, 'Hami Media client route not found.');
  }
});


test('app sign-up stores scrypt credentials and accounts can sign in again', async t => {
  const f = await fixture(t);
  const password = 'x'.repeat(32);
  const signup = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({
      displayName: 'Account Host',
      username: 'account-host',
      email: 'Account.Host@Example.com',
      password
    })
  });
  assert.equal(signup.response.status, 201);
  assert.equal(signup.body.user.kind, 'account');
  assert.equal(signup.body.user.displayName, 'Account Host');
  assert.equal(signup.body.user.sample, false);

  const database = JSON.parse(await readFile(f.databasePath, 'utf8'));
  const stored = database.users.find(user => user.id === signup.body.user.id);
  assert.equal(stored.email, 'account.host@example.com');
  assert.equal(stored.passwordHash.length, 128);
  assert.equal(stored.passwordSalt.length, 22);
  assert.equal(JSON.stringify(stored).includes(password), false);
  assert.equal(JSON.stringify(signup.body).includes(password), false);

  const login = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({email: 'ACCOUNT.HOST@example.com', password})
  });
  assert.equal(login.response.status, 200);
  assert.equal(login.body.user.id, signup.body.user.id);
  assert.notEqual(login.body.sessionToken, signup.body.sessionToken);

  const current = await f.api('/api/session', {}, login.body.sessionToken);
  assert.equal(current.response.status, 200);
  assert.equal(current.body.user.id, signup.body.user.id);

  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({title: 'Account owned room'})
  }, login.body.sessionToken);
  assert.equal(created.response.status, 201);
  const token = await f.api('/api/rooms/account-owned-room/token', {
    method: 'POST', body: JSON.stringify({role: 'publish'})
  }, login.body.sessionToken);
  assert.equal(token.response.status, 200);
  assert.equal(f.signed.at(-1).subject, signup.body.user.id);
  assert.equal(f.signed.at(-1).role, 'publish,subscribe');
});

test('app sign-up enforces unique email and password policy', async t => {
  const f = await fixture(t);
  const password = 'y'.repeat(32);
  const first = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({displayName: 'First Account', username: 'first-account', email: 'same@example.com', password})
  });
  assert.equal(first.response.status, 201);

  const duplicate = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({displayName: 'Another Person', username: 'another-person', email: 'SAME@example.com', password})
  });
  assert.equal(duplicate.response.status, 409);
  assert.equal(duplicate.body.code, 'EMAIL_EXISTS');

  const weak = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({displayName: 'Weak Password', username: 'weak-password', email: 'weak@example.com', password: 'short'})
  });
  assert.equal(weak.response.status, 400);
  assert.equal(weak.body.code, 'INVALID_PASSWORD');

  const invalidEmail = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({displayName: 'Invalid Email', username: 'invalid-email', email: 'not-an-email', password})
  });
  assert.equal(invalidEmail.response.status, 400);
  assert.equal(invalidEmail.body.code, 'INVALID_EMAIL');
});

test('unknown accounts and incorrect passwords receive the same sign-in error', async t => {
  const f = await fixture(t);
  const password = 'z'.repeat(32);
  const signup = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({displayName: 'Login Test', username: 'login-test', email: 'login@example.com', password})
  });
  assert.equal(signup.response.status, 201);

  const wrongPassword = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({email: 'login@example.com', password: 'w'.repeat(32)})
  });
  assert.equal(wrongPassword.response.status, 401);
  assert.equal(wrongPassword.body.code, 'INVALID_CREDENTIALS');

  const unknownUser = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({email: 'unknown@example.com', password: 'w'.repeat(32)})
  });
  assert.equal(unknownUser.response.status, 401);
  assert.equal(unknownUser.body.code, 'INVALID_CREDENTIALS');
  assert.equal(unknownUser.body.error, wrongPassword.body.error);
});


test('the Hami Live customer email form can create an account without a developer username field', async t => {
  const f = await fixture(t);
  const created = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({
      displayName: 'Mobile Guest',
      email: 'mobile.guest@example.test',
      password: 'private-demo-password'
    })
  });
  assert.equal(created.response.status, 201);
  assert.equal(created.body.user.displayName, 'Mobile Guest');
  assert.equal(created.body.user.kind, 'account');
  assert.equal(created.body.user.handle, '@mobileguest');
  assert.equal(Object.hasOwn(created.body.user, 'email'), false);

  const secondDevice = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({
      email: 'MOBILE.GUEST@EXAMPLE.TEST',
      password: 'private-demo-password'
    })
  });
  assert.equal(secondDevice.response.status, 200);
  assert.equal(secondDevice.body.user.id, created.body.user.id);
});

test('username account API provides unique handles and accepts username or email on login', async t => {
  const f = await fixture(t);
  const password = 'account-password-that-is-long';
  const created = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({
      username: 'HamiBuilder',
      displayName: 'Hami Builder',
      email: 'hami.builder@example.test',
      password
    })
  });
  assert.equal(created.response.status, 201);
  assert.equal(created.body.user.username, 'hamibuilder');
  assert.equal(created.body.user.handle, '@hamibuilder');
  assert.equal(created.body.user.kind, 'account');
  assert.equal(Object.hasOwn(created.body.user, 'email'), false);

  const duplicate = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({
      username: 'HAMIBUILDER',
      displayName: 'Duplicate Name',
      email: 'second@example.test',
      password
    })
  });
  assert.equal(duplicate.response.status, 409);
  assert.equal(duplicate.body.code, 'USERNAME_TAKEN');

  const usernameLogin = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({username: 'HAMIBUILDER', password})
  });
  assert.equal(usernameLogin.response.status, 200);
  assert.equal(usernameLogin.body.user.id, created.body.user.id);

  const emailLogin = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({email: 'HAMI.BUILDER@EXAMPLE.TEST', password})
  });
  assert.equal(emailLogin.response.status, 200);
  assert.equal(emailLogin.body.user.id, created.body.user.id);
});

test('a room has one owner and approved co-hosts publish into the same Hami room', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-device-key-123456789012', 'Room Owner');
  const viewer = await f.guest('viewer-device-key-123456789', 'Co-host Candidate');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Community Stage' })
  }, owner.body.sessionToken);
  assert.equal(created.response.status, 201);
  const roomId = created.body.room.id;

  const viewerToken = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, viewer.body.sessionToken);
  assert.equal(viewerToken.response.status, 200);
  assert.equal(viewerToken.body.room, roomId);

  const deniedPublisher = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, viewer.body.sessionToken);
  assert.equal(deniedPublisher.response.status, 403);
  assert.equal(deniedPublisher.body.code, 'PUBLISH_NOT_ALLOWED');

  const requested = await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);
  assert.equal(requested.response.status, 202);
  assert.equal(requested.body.status, 'pending');
  assert.equal(requested.body.hostCount, 1);
  assert.equal(requested.body.hostLimit, 10);

  const ownerQueue = await f.api('/api/rooms/' + roomId + '/host-requests', {}, owner.body.sessionToken);
  assert.equal(ownerQueue.response.status, 200);
  assert.equal(ownerQueue.body.pending.length, 1);
  assert.equal(ownerQueue.body.pending[0].user.id, viewer.body.user.id);

  const approved = await f.api('/api/rooms/' + roomId + '/host-requests/' + viewer.body.user.id + '/approve', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);
  assert.equal(approved.response.status, 200);
  assert.equal(approved.body.status, 'host');
  assert.equal(approved.body.hostCount, 2);

  const hostStatus = await f.api('/api/rooms/' + roomId + '/host-status', {}, viewer.body.sessionToken);
  assert.equal(hostStatus.response.status, 200);
  assert.equal(hostStatus.body.status, 'host');

  const publisher = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, viewer.body.sessionToken);
  assert.equal(publisher.response.status, 200);
  assert.equal(publisher.body.room, roomId);
  assert.equal(publisher.body.participantId, viewer.body.user.id);
  assert.equal(f.signed.at(-1).room, roomId);
  assert.equal(f.signed.at(-1).subject, viewer.body.user.id);
  assert.equal(f.signed.at(-1).role, 'publish,subscribe');

  const ownerRoomList = await f.api('/api/rooms', {}, owner.body.sessionToken);
  const ownerCard = ownerRoomList.body.rooms.find(room => room.id === roomId);
  assert.equal(ownerCard.isOwner, true);
  assert.equal(ownerCard.canPublish, true);
  assert.equal(ownerCard.hostCount, 2);
  const hostRoomList = await f.api('/api/rooms', {}, viewer.body.sessionToken);
  const hostCard = hostRoomList.body.rooms.find(room => room.id === roomId);
  assert.equal(hostCard.isOwner, false);
  assert.equal(hostCard.canPublish, true);
});

test('only the room owner can inspect or decide co-host requests', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-device-key-123456789012', 'Room Owner');
  const viewer = await f.guest('viewer-device-key-123456789', 'Viewer One');
  const outsider = await f.guest('outsider-device-key-123456789', 'Outsider');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Owner Controlled Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, viewer.body.sessionToken);
  await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);

  const hiddenQueue = await f.api('/api/rooms/' + roomId + '/host-requests', {}, outsider.body.sessionToken);
  assert.equal(hiddenQueue.response.status, 403);
  assert.equal(hiddenQueue.body.code, 'ROOM_OWNER_REQUIRED');

  const forbiddenApproval = await f.api('/api/rooms/' + roomId + '/host-requests/' + viewer.body.user.id + '/approve', {
    method: 'POST', body: JSON.stringify({})
  }, outsider.body.sessionToken);
  assert.equal(forbiddenApproval.response.status, 403);
  assert.equal(forbiddenApproval.body.code, 'ROOM_OWNER_REQUIRED');

  const declined = await f.api('/api/rooms/' + roomId + '/host-requests/' + viewer.body.user.id + '/decline', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);
  assert.equal(declined.response.status, 200);
  assert.equal(declined.body.status, 'declined');

  const status = await f.api('/api/rooms/' + roomId + '/host-status', {}, viewer.body.sessionToken);
  assert.equal(status.body.status, 'declined');
  const publish = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, viewer.body.sessionToken);
  assert.equal(publish.response.status, 403);
});

test('a room enforces ten approved host seats including the owner under concurrent approvals', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-device-key-123456789012', 'Room Owner');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Ten Person Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  const candidates = [];
  for (let i = 0; i < 10; i++) {
    const guest = await f.guest('candidate-device-key-' + String(i).padStart(2, '0') + '-123456', 'Candidate ' + i);
    candidates.push(guest);
    const joined = await f.api('/api/rooms/' + roomId + '/token', {
      method: 'POST', body: JSON.stringify({ role: 'subscribe' })
    }, guest.body.sessionToken);
    assert.equal(joined.response.status, 200);
    const request = await f.api('/api/rooms/' + roomId + '/host-requests', {
      method: 'POST', body: JSON.stringify({})
    }, guest.body.sessionToken);
    assert.equal(request.response.status, 202);
  }

  const decisions = await Promise.all(candidates.map(candidate =>
    f.api('/api/rooms/' + roomId + '/host-requests/' + candidate.body.user.id + '/approve', {
      method: 'POST', body: JSON.stringify({})
    }, owner.body.sessionToken)
  ));
  assert.equal(decisions.filter(item => item.response.status === 200).length, 9);
  assert.equal(decisions.filter(item => item.response.status === 409 && item.body.code === 'ROOM_HOST_LIMIT_REACHED').length, 1);

  const queue = await f.api('/api/rooms/' + roomId + '/host-requests', {}, owner.body.sessionToken);
  assert.equal(queue.body.hostCount, 10);
  assert.equal(queue.body.hosts.length, 9);
  assert.equal(queue.body.pending.length, 1);
  const rejectedIndex = decisions.findIndex(item => item.response.status === 409);
  const deniedToken = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, candidates[rejectedIndex].body.sessionToken);
  assert.equal(deniedToken.response.status, 403);
});

test('host request submission is idempotent and the room owner already has a seat', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-device-key-123456789012', 'Room Owner');
  const viewer = await f.guest('viewer-device-key-123456789', 'Viewer One');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Friendly Room' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, viewer.body.sessionToken);

  const ownerStatus = await f.api('/api/rooms/' + roomId + '/host-status', {}, owner.body.sessionToken);
  assert.equal(ownerStatus.body.status, 'owner');
  const ownerRequest = await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);
  assert.equal(ownerRequest.response.status, 409);
  assert.equal(ownerRequest.body.code, 'ROOM_OWNER_ALREADY_HOST');

  const first = await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);
  const second = await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);
  assert.equal(first.body.status, 'pending');
  assert.equal(second.body.status, 'pending');
  const queue = await f.api('/api/rooms/' + roomId + '/host-requests', {}, owner.body.sessionToken);
  assert.equal(queue.body.pending.length, 1);
});

test('sample catalogue rooms do not offer an ownerless co-host request flow', async t => {
  const f = await fixture(t);
  const viewer = await f.guest('sample-viewer-device-key-123456', 'Sample Viewer');
  const result = await f.api('/api/rooms/hami-lounge/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);
  assert.equal(result.response.status, 409);
  assert.equal(result.body.code, 'SAMPLE_ROOM_HOSTING_DISABLED');
});

test('server confirms Hami Media publisher leave before releasing a co-host seat', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-release-device-key-123456', 'Room Owner');
  const host = await f.guest('host-release-device-key-123456', 'Co-host');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Shared Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  const joined = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, host.body.sessionToken);
  assert.equal(joined.response.status, 200);

  await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, host.body.sessionToken);
  const approved = await f.api('/api/rooms/' + roomId + '/host-requests/' + host.body.user.id + '/approve', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);
  assert.equal(approved.body.hostCount, 2);

  const released = await f.api('/api/rooms/' + roomId + '/host-seat', {
    method: 'DELETE'
  }, host.body.sessionToken);
  assert.equal(released.response.status, 200);
  assert.equal(released.body.status, 'released');
  assert.equal(released.body.hostCount, 1);
  assert.equal(f.publisherLeaves.length, 1);
  assert.equal(f.publisherLeaves[0].room_id, roomId);
  assert.equal(f.publisherLeaves[0].publisher_id, host.body.user.id);
  assert.ok(f.signed.some(item =>
    item.room === roomId && item.subject === host.body.user.id &&
    item.role === 'publish' && item.ttl === '30s'
  ));

  const hostStatus = await f.api('/api/rooms/' + roomId + '/host-status', {}, host.body.sessionToken);
  assert.equal(hostStatus.body.status, 'released');
  const deniedPublish = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, host.body.sessionToken);
  assert.equal(deniedPublish.response.status, 403);

  const ownerRelease = await f.api('/api/rooms/' + roomId + '/host-seat', {
    method: 'DELETE'
  }, owner.body.sessionToken);
  assert.equal(ownerRelease.response.status, 409);
  assert.equal(ownerRelease.body.code, 'ROOM_OWNER_CANNOT_RELEASE');
});

test('co-host seat is restored when Hami Media cannot confirm publisher leave', async t => {
  const f = await fixture(t, { failPublisherLeave: true });
  const owner = await f.guest('owner-release-failure-device-123456', 'Room Owner');
  const host = await f.guest('host-release-failure-device-123456', 'Co-host');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Leave Failure Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, host.body.sessionToken);
  await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, host.body.sessionToken);
  const approved = await f.api('/api/rooms/' + roomId + '/host-requests/' + host.body.user.id + '/approve', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);
  assert.equal(approved.body.hostCount, 2);

  const released = await f.api('/api/rooms/' + roomId + '/host-seat', {
    method: 'DELETE'
  }, host.body.sessionToken);
  assert.equal(released.response.status, 503);
  assert.equal(released.body.code, 'MEDIA_LEAVE_UNAVAILABLE');
  const hostStatus = await f.api('/api/rooms/' + roomId + '/host-status', {}, host.body.sessionToken);
  assert.equal(hostStatus.body.status, 'host');
  assert.equal(hostStatus.body.hostCount, 2);
  const stillAllowed = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, host.body.sessionToken);
  assert.equal(stillAllowed.response.status, 200);
});

test('co-host membership deletion requires confirmed Hami Media publisher leave', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-membership-leave-device-123456', 'Room Owner');
  const host = await f.guest('host-membership-leave-device-123456', 'Co-host');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Membership Leave Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, host.body.sessionToken);
  await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, host.body.sessionToken);
  await f.api('/api/rooms/' + roomId + '/host-requests/' + host.body.user.id + '/approve', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);

  const left = await f.api('/api/rooms/' + roomId + '/membership', {
    method: 'DELETE'
  }, host.body.sessionToken);
  assert.equal(left.response.status, 200);
  assert.equal(left.body.left, true);
  assert.equal(f.publisherLeaves.length, 1);
  assert.equal(f.publisherLeaves[0].publisher_id, host.body.user.id);
  const deniedPublish = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, host.body.sessionToken);
  assert.equal(deniedPublish.response.status, 403);

  const ownerLeave = await f.api('/api/rooms/' + roomId + '/membership', {
    method: 'DELETE'
  }, owner.body.sessionToken);
  assert.equal(ownerLeave.response.status, 409);
  assert.equal(ownerLeave.body.code, 'ROOM_OWNER_CANNOT_LEAVE');
});

test('co-host membership remains active if Hami Media cannot confirm publisher leave', async t => {
  const f = await fixture(t, { failPublisherLeave: true });
  const owner = await f.guest('owner-membership-failure-device-123456', 'Room Owner');
  const host = await f.guest('host-membership-failure-device-123456', 'Co-host');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Membership Leave Failure Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, host.body.sessionToken);
  await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, host.body.sessionToken);
  await f.api('/api/rooms/' + roomId + '/host-requests/' + host.body.user.id + '/approve', {
    method: 'POST', body: JSON.stringify({})
  }, owner.body.sessionToken);

  const left = await f.api('/api/rooms/' + roomId + '/membership', {
    method: 'DELETE'
  }, host.body.sessionToken);
  assert.equal(left.response.status, 503);
  assert.equal(left.body.code, 'MEDIA_LEAVE_UNAVAILABLE');
  const status = await f.api('/api/rooms/' + roomId + '/host-status', {}, host.body.sessionToken);
  assert.equal(status.body.status, 'host');
  const publish = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'publish' })
  }, host.body.sessionToken);
  assert.equal(publish.response.status, 200);
});

test('a viewer must join the room before requesting a host seat', async t => {
  const f = await fixture(t);
  const owner = await f.guest('owner-membership-device-key-123456', 'Room Owner');
  const viewer = await f.guest('viewer-membership-device-key-123456', 'Viewer One');
  const created = await f.api('/api/rooms', {
    method: 'POST', body: JSON.stringify({ title: 'Join Before Stage' })
  }, owner.body.sessionToken);
  const roomId = created.body.room.id;
  const request = await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);
  assert.equal(request.response.status, 403);
  assert.equal(request.body.code, 'ROOM_MEMBERSHIP_REQUIRED');
  const joined = await f.api('/api/rooms/' + roomId + '/token', {
    method: 'POST', body: JSON.stringify({ role: 'subscribe' })
  }, viewer.body.sessionToken);
  assert.equal(joined.response.status, 200);
  const allowed = await f.api('/api/rooms/' + roomId + '/host-requests', {
    method: 'POST', body: JSON.stringify({})
  }, viewer.body.sessionToken);
  assert.equal(allowed.response.status, 202);
  assert.equal(allowed.body.status, 'pending');
});

test('sign-in rate limits are per kind and login counts failures per identifier', async t => {
  const f = await fixture(t, { signInRateLimits: { guest: 2, signup: 3, loginFailure: 2 } });
  const password = 'correct-horse-battery-staple-42';
  for (let i = 0; i < 3; i++) {
    const created = await f.api('/api/auth/signup', {
      method: 'POST',
      body: JSON.stringify({ displayName: 'Rate ' + i, username: 'rate-user-' + i, email: 'rate' + i + '@example.test', password })
    });
    assert.equal(created.response.status, 201);
  }
  const signupLimited = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({ displayName: 'Rate 3', username: 'rate-user-3', email: 'rate3@example.test', password })
  });
  assert.equal(signupLimited.response.status, 429);
  // Successful logins are not throttled by the signup bucket.
  for (let i = 0; i < 3; i++) {
    const login = await f.api('/api/auth/login', {
      method: 'POST', body: JSON.stringify({ username: 'rate-user-0', password })
    });
    assert.equal(login.response.status, 200);
  }
  // Failures throttle per identifier: two 401s, then 429 for that user,
  // while a different identifier still gets its own failure budget.
  for (let i = 0; i < 2; i++) {
    const wrong = await f.api('/api/auth/login', {
      method: 'POST', body: JSON.stringify({ username: 'rate-user-0', password: 'wrong-password-123456' })
    });
    assert.equal(wrong.response.status, 401);
  }
  const loginLimited = await f.api('/api/auth/login', {
    method: 'POST', body: JSON.stringify({ username: 'rate-user-0', password })
  });
  assert.equal(loginLimited.response.status, 429);
  const otherWrong = await f.api('/api/auth/login', {
    method: 'POST', body: JSON.stringify({ username: 'rate-user-1', password: 'wrong-password-123456' })
  });
  assert.equal(otherWrong.response.status, 401);
});

test('login failures have a per-IP budget across unique identifiers without throttling success', async t => {
  const f = await fixture(t, {
    signInRateLimits: { loginFailure: 10, loginFailurePerIP: 2 }
  });
  const password = 'unique-ip-rate-password-42';
  const signup = await f.api('/api/auth/signup', {
    method: 'POST',
    body: JSON.stringify({
      displayName: 'IP Budget Account',
      username: 'ip-budget-account',
      email: 'ip-budget@example.test',
      password
    })
  });
  assert.equal(signup.response.status, 201);

  for (const username of ['unknown-login-one', 'unknown-login-two']) {
    const failed = await f.api('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password: 'wrong-password-123456' })
    });
    assert.equal(failed.response.status, 401);
    assert.equal(failed.body.code, 'INVALID_CREDENTIALS');
  }

  const thirdIdentifier = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username: 'unknown-login-three', password: 'wrong-password-123456' })
  });
  assert.equal(thirdIdentifier.response.status, 429);
  assert.equal(thirdIdentifier.body.code, 'SIGN_IN_RATE_LIMIT');

  // The IP failure budget counts failed credentials only. A legitimate
  // successful login from the same NAT is never throttled by that budget.
  const success = await f.api('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username: 'ip-budget-account', password })
  });
  assert.equal(success.response.status, 200);
  assert.equal(success.body.user.id, signup.body.user.id);
});

