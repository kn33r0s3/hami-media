import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { test } from 'node:test';

import { createClient, HamiAPIError } from './index.js';

const signingKey = Buffer.from('0123456789abcdef0123456789abcdef');

async function listen(handler) {
  const server = createServer(handler);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();
  return { server, baseURL: `http://127.0.0.1:${port}` };
}

test('issueToken matches the Hami HMAC format and role grants', () => {
  const client = createClient({
    baseURL: 'https://media.example.test',
    hmacKey: signingKey,
  });
  const token = client.issueToken('room-a', 'publisher-1', 'publish', 600);
  const [payload, signature, extra] = token.split('.');
  assert.ok(payload);
  assert.ok(signature);
  assert.equal(extra, undefined);
  assert.equal(
    createHmac('sha256', signingKey).update(payload).digest('base64url'),
    signature,
  );
  const claims = JSON.parse(Buffer.from(payload, 'base64url').toString('utf8'));
  assert.deepEqual(claims.roles, ['publish', 'subscribe']);
  assert.equal(claims.room, 'room-a');
  assert.equal(claims.sub, 'publisher-1');
  assert.ok(claims.exp > claims.iat);
  assert.throws(() => client.issueToken('room-a', 'viewer-1', 'admin', 60), /role/);
  assert.throws(() => client.issueToken('room-a', 'viewer-1', 'subscribe', 86401), /ttlSeconds/);
});

test('issueToken trims HMAC key file whitespace like the server', () => {
  const client = createClient({
    baseURL: 'https://media.example.test',
    hmacKey: Buffer.concat([signingKey, Buffer.from('\n')]),
  });
  const [payload, signature] = client.issueToken('room-a', 'viewer-1', 'subscribe', 60).split('.');
  assert.equal(
    createHmac('sha256', signingKey).update(payload).digest('base64url'),
    signature,
  );
});

test('issueToken adds compatible short-lived TURN REST credentials when configured', () => {
  const turnRESTSecret = 'turn-rest-secret-with-at-least-32-bytes';
  const client = createClient({
    baseURL: 'https://media.example.test',
    hmacKey: signingKey,
    turnURL: 'turn:relay.example.test:3478',
    turnRESTSecret,
  });
  const [payload] = client.issueToken('room-a', 'viewer-1', 'subscribe', 3600).split('.');
  const claims = JSON.parse(Buffer.from(payload, 'base64url').toString('utf8'));
  assert.equal(claims.turn_url, 'turn:relay.example.test:3478');
  assert.equal(claims.turn_username, `${claims.exp}:viewer-1`);
  assert.ok(claims.exp - claims.iat <= 600);
  assert.equal(
    createHmac('sha1', turnRESTSecret).update(claims.turn_username).digest('base64'),
    claims.turn_credential,
  );
  assert.throws(() => client.issueToken('room-a', 'viewer:1', 'subscribe', 60), /cannot contain/);
  assert.throws(() => createClient({ baseURL: 'https://media.example.test', turnURL: 'turn:relay:3478' }), /configured together/);
});

test('client uses the authenticated room API and health/stat routes', async () => {
  const calls = [];
  const { server, baseURL } = await listen(async (request, response) => {
    calls.push({ method: request.method, url: request.url, authorization: request.headers.authorization });
    let body = '';
    for await (const chunk of request) body += chunk;
    response.setHeader('content-type', 'application/json');
    if (request.method === 'POST' && request.url === '/admin/rooms') {
      assert.deepEqual(JSON.parse(body), { name: 'room-a', codec: 'H264' });
      response.writeHead(201);
      response.end(JSON.stringify({ room: 'room-a', participants: 0 }));
    } else if (request.method === 'GET' && request.url === '/admin/rooms') {
      response.end(JSON.stringify({ rooms: ['room-a'] }));
    } else if (request.method === 'DELETE' && request.url === '/admin/rooms/room-a') {
      response.end(JSON.stringify({ deleted: 'room-a' }));
    } else if (request.method === 'GET' && request.url === '/health') {
      response.end(JSON.stringify({ status: 'ready' }));
    } else if (request.method === 'GET' && request.url === '/stats') {
      response.end(JSON.stringify({ active_rooms: 1, publishers: 2, rooms: [{ room_id: 'room-a' }] }));
    } else {
      response.writeHead(404);
      response.end(JSON.stringify({ error: 'unknown route' }));
    }
  });
  try {
    const client = createClient({ baseURL, adminKey: 'admin-secret', hmacKey: signingKey });
    assert.deepEqual(await client.createRoom('room-a', 'H264'), { room: 'room-a', participants: 0 });
    assert.deepEqual(await client.listRooms(), ['room-a']);
    await client.deleteRoom('room-a');
    assert.deepEqual(await client.health(), { status: 'ready' });
    assert.deepEqual(await client.stats(), { active_rooms: 1, publishers: 2, rooms: [{ room_id: 'room-a' }] });
    assert.deepEqual(calls.map(call => `${call.method} ${call.url}`), [
      'POST /admin/rooms',
      'GET /admin/rooms',
      'DELETE /admin/rooms/room-a',
      'GET /health',
      'GET /stats',
    ]);
    assert.ok(calls.slice(0, 3).every(call => call.authorization === 'Bearer admin-secret'));
    assert.equal(calls[3].authorization, undefined);
    assert.equal(calls[4].authorization, 'Bearer admin-secret');
  } finally {
    server.close();
  }
});

test('API errors are typed and room names are validated before requests', async () => {
  const { server, baseURL } = await listen((_request, response) => {
    response.writeHead(401, { 'content-type': 'application/json' });
    response.end(JSON.stringify({ error: 'admin authorization required' }));
  });
  try {
    const client = createClient({ baseURL, adminKey: 'bad' });
    await assert.rejects(client.listRooms(), error =>
      error instanceof HamiAPIError &&
      error.status === 401 &&
      error.apiMessage === 'admin authorization required',
    );
    await assert.rejects(client.deleteRoom('../escape'), /single path segment/);
  } finally {
    server.close();
  }
});

test('client enforces the configured timeout', async () => {
  const { server, baseURL } = await listen((_request, response) => {
    setTimeout(() => {
      response.setHeader('content-type', 'application/json');
      response.end(JSON.stringify({ status: 'ready' }));
    }, 100);
  });
  try {
    const client = createClient({ baseURL, timeoutMs: 15 });
    await assert.rejects(client.health(), /Hami API request failed/);
  } finally {
    server.close();
  }
});
