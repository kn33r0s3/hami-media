import assert from 'node:assert/strict';
import { test } from 'node:test';
import { clock } from './fakes.mjs';
import { RoomFeed } from '../js/feed.js';

function setup(t) {
  const pass = clock(t);
  const sources = [];
  class Source {
    constructor(url) { Object.assign(this, { url, listeners: {}, closed: false }); sources.push(this); }
    addEventListener(name, listener) { this.listeners[name] = listener; }
    emit(name, data = {}) { this.listeners[name]?.({ data: JSON.stringify(data) }); }
    close() { this.closed = true; }
  }
  const answers = { room: { status: 200, body: { room: {} } }, presence: { status: 200, body: {} } };
  const requests = [];
  const before = globalThis.fetch;
  globalThis.fetch = async (url, { method }) => {
    requests.push(method + ' ' + url);
    const { status, body } = url.endsWith('/presence') ? answers.presence : answers.room;
    if (!status) throw new TypeError('offline');
    return { ok: status < 300, status, json: async () => body };
  };
  const seen = [];
  const on = new Proxy({}, { get: (_, name) => (...data) => seen.push([name, ...data]) });
  const feed = new RoomFeed('room-1', { on, EventSourceImpl: Source });
  t.after(() => { feed.close(); globalThis.fetch = before; });
  return { pass, sources, answers, requests, seen, feed, names: () => seen.map(([name]) => name) };
}

test('passes events on and says when it is open', async t => {
  const { sources, seen, feed } = setup(t);
  assert.equal(sources[0].url, '/api/rooms/room-1/events');
  sources[0].emit('hello', { stream: 's1', messages: [] });
  sources[0].emit('message', { seq: 1 });
  assert.equal(feed.state, 'open');
  assert.deepEqual(seen, [['connection', 'open'], ['hello', { stream: 's1', messages: [] }], ['message', { seq: 1 }]]);
});

test('passes publisher audience changes to the viewer policy owner', async t => {
  const { sources, seen } = setup(t);
  const change = { publisherId: 'host-a' };
  sources[0].emit('stream-access', change);
  assert.deepEqual(seen, [['stream-access', change]]);
});

test('comes back by itself, first soon and then less often', async t => {
  const { pass, sources, answers, feed } = setup(t);
  sources[0].emit('hello', { stream: 's1' });
  answers.room = { status: 0 };
  sources[0].onerror();
  assert.equal(feed.state, 'reconnecting');
  assert.ok(sources[0].closed);
  await pass(1300);
  assert.equal(sources.length, 2);
  for (let i = 0; i < 40; i++) { sources.at(-1).onerror?.(); await pass(1000); }
  assert.ok(sources.length > 4 && sources.length < 16, String(sources.length));
  await pass(20000);
  sources.at(-1).emit('hello', { stream: 's2' });
  assert.equal(feed.state, 'open');
});

test('events of an old stream do not count any more', async t => {
  const { pass, sources, names } = setup(t);
  sources[0].emit('hello', { stream: 's1' });
  sources[0].onerror();
  await pass(1300);
  sources[0].emit('message', { seq: 9 });
  assert.ok(!names().includes('message'));
});

test('tells why it ends: removed, closed, signed out, or the room is gone', async t => {
  for (const [event, data, code] of [['removed', {}, 'REMOVED_FROM_ROOM'], ['closed', { reason: 'private' }, 'ROOM_CLOSED'], ['signed-out', {}, 'SESSION_REQUIRED']]) {
    await t.test(event, async t => {
      const { pass, sources, seen } = setup(t);
      sources[0].emit('hello', { stream: 's1' });
      sources[0].emit(event, data);
      assert.deepEqual(seen.at(-1).slice(0, 2), ['gone', code]);
      await pass(60000);
      assert.equal(sources.length, 1, 'it does not come back');
    });
  }
  const { pass, sources, answers, seen } = setup(t);
  answers.room = { status: 404, body: { code: 'ROOM_NOT_FOUND', error: 'This room does not exist any more, or it is private.' } };
  sources[0].onerror();
  await pass(1300);
  sources[1].onerror();
  await pass(100);
  assert.deepEqual(seen.at(-1), ['gone', 'ROOM_NOT_FOUND', 'This room does not exist any more, or it is private.']);
});

test('says every 30 seconds that it is here, and replaces a stream that the server lost', async t => {
  const { pass, sources, answers, requests } = setup(t);
  sources[0].emit('hello', { stream: 's1' });
  await pass(65000);
  assert.equal(requests.filter(request => request === 'POST /api/rooms/room-1/presence').length, 2);
  answers.presence = { status: 410, body: { code: 'STREAM_CLOSED', error: 'Please connect again.' } };
  await pass(32000);
  assert.equal(sources.length, 2);
});
