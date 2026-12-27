import assert from 'node:assert/strict';
import { test } from 'node:test';
import { clock, fakeHami } from './fakes.mjs';
import { Viewer } from '../js/viewer.js';

const member = (id, kinds = ['video', 'audio']) => ({ id, tracks: kinds.map(kind => ({ id: id + '-' + kind, kind })) });

function setup(t, options = {}) {
  const pass = clock(t);
  const { Client, clients } = fakeHami();
  Client.members = [member('host')];
  const states = [];
  const tokens = [];
  const viewer = new Viewer({
    HamiClient: Client, onChange: () => { if (states.at(-1) !== viewer.state) states.push(viewer.state); },
    getToken: async () => {
      if (options.refuse) throw options.refuse;
      tokens.push(1);
      return { token: 't' + tokens.length, room: 'media-room', participantId: 'me', serverUrl: 'http://localhost/media/primary' };
    }, ...options.viewer
  });
  t.after(() => viewer.stop());
  return { pass, Client, clients, states, viewer, options, tokens, current: () => clients.filter(client => !client.left).at(-1) };
}

test('says “playing” only after new pictures have come', async t => {
  const { pass, viewer, states, current } = setup(t);
  viewer.start();
  await pass(100);
  assert.equal(viewer.state, 'joining');
  assert.equal(current().subscribed.length, 2);
  current().flowing = { video: false, audio: false };
  await pass(2000);
  assert.equal(viewer.state, 'joining', 'a connection alone is not a picture');
  current().flowing = { video: true, audio: true };
  await pass(600);
  assert.equal(viewer.state, 'playing');
  assert.deepEqual(states, ['authenticating', 'joining', 'playing']);
});

test('a picture that stops is not called “playing”', async t => {
  const { pass, viewer, current } = setup(t);
  viewer.start();
  await pass(1500);
  assert.equal(viewer.state, 'playing');
  current().flowing.video = false;
  await pass(4000);
  assert.deepEqual([viewer.state, viewer.message], ['degraded', 'The picture has stopped. The sound goes on.']);
  current().flowing.audio = false;
  await pass(8000);
  assert.equal(viewer.state, 'reconnecting');
  current().flowing = { video: true, audio: true };
  await pass(600);
  assert.equal(viewer.state, 'playing');
});

test('starts again when nothing arrives for long although the host is on air', async t => {
  const { pass, viewer, clients, current } = setup(t);
  viewer.start();
  await pass(1500);
  current().flowing = { video: false, audio: false };
  await pass(24000);
  assert.ok(clients.length >= 2 && clients[0].left);
  await pass(2000);
  assert.equal(viewer.state, 'playing');
});

test('waits for a host who is away, and starts when the host is back', async t => {
  const { pass, viewer, Client, current } = setup(t);
  Client.members = [];
  viewer.start();
  await pass(3000);
  assert.equal(viewer.state, 'waiting');
  Client.members = [member('host')];
  current().options.onMemberJoined({ id: 'host' });
  await pass(1000);
  assert.equal(viewer.state, 'playing');
  viewer.setBroadcast('interrupted');
  current().flowing = { video: false, audio: false };
  await pass(9000);
  assert.equal(viewer.state, 'waiting', 'the server knows that the host is away');
});

test('one more host: the old picture stays until the new connection plays', async t => {
  const { pass, viewer, Client, clients } = setup(t);
  viewer.start();
  await pass(1500);
  const first = clients[0];
  Client.members = [member('host'), member('singer')];
  Client.flows = false;
  first.options.onMemberJoined({ id: 'singer' });
  await pass(1000);
  assert.equal(clients.length, 2);
  assert.equal(first.left, false);
  assert.deepEqual([...viewer.tiles.keys()], ['host']);
  assert.equal(viewer.state, 'playing');
  clients[1].flowing = { video: true, audio: true };
  await pass(500);
  assert.deepEqual([...viewer.tiles.keys()], ['host', 'singer']);
  assert.equal(first.left, true);
  // Somebody who leaves needs no new connection.
  clients[1].options.onMemberLeft({ id: 'singer' });
  assert.deepEqual([...viewer.tiles.keys()], ['host']);
  await pass(1000);
  assert.equal(clients.length, 2);
});

test('sound only asks for no picture, and the picture can come back', async t => {
  const { pass, viewer, current } = setup(t);
  viewer.start({ soundOnly: true });
  await pass(1500);
  assert.deepEqual(current().subscribed.map(track => track.kind), ['audio']);
  assert.equal(viewer.state, 'playing');
  viewer.setSoundOnly(false);
  await pass(1500);
  assert.deepEqual(current().subscribed.map(track => track.kind).sort(), ['audio', 'video']);
});

test('a co-host does not watch the own picture', async t => {
  const { pass, viewer, Client, current } = setup(t, { viewer: { exclude: 'me' } });
  Client.members = [member('me'), member('host')];
  viewer.start();
  await pass(1500);
  assert.deepEqual([...new Set(current().subscribed.map(track => track.publisherID))], ['host']);
});

test('the viewer subscribes only to publisher IDs allowed by its stream selection', async t => {
  const { pass, viewer, Client, current } = setup(t, { viewer: { publishers: ['host-b'] } });
  Client.members = [member('host-a'), member('host-b')];
  viewer.start();
  await pass(1500);
  assert.deepEqual([...new Set(current().subscribed.map(track => track.publisherID))], ['host-b']);
});

test('switching selected publishers reconnects with the new scope and closes the old viewer', async t => {
  const { pass, viewer, Client, clients, current } = setup(t, { viewer: { publishers: ['host-a'] } });
  Client.members = [member('host-a'), member('host-b')];
  viewer.start();
  await pass(1500);
  assert.deepEqual([...new Set(current().subscribed.map(track => track.publisherID))], ['host-a']);
  viewer.setPublishers(['host-b']);
  await pass(1500);
  assert.deepEqual([...new Set(current().subscribed.map(track => track.publisherID))], ['host-b']);
  assert.equal(clients[0].left, true, 'the prior subscription is left when publisher access changes');
});

test('waits for the previous scoped subscription to leave before opening the replacement', async t => {
  const { pass, viewer, Client, clients } = setup(t, { viewer: { publishers: ['host-a'] } });
  Client.members = [member('host-a'), member('host-b')];
  viewer.start();
  await pass(1500);
  let finishLeave;
  clients[0].leave = () => new Promise(resolve => { finishLeave = () => { clients[0].left = true; resolve(); }; });
  const switching = viewer.setPublishers(['host-b']);
  await pass(100);
  assert.equal(clients.length, 1, 'the replacement token must not race the old client reconnect');
  finishLeave();
  await pass(1500);
  await switching;
  assert.equal(clients.length, 2);
  assert.deepEqual([...new Set(clients[1].subscribed.map(track => track.publisherID))], ['host-b']);
});

test('tries again later and later, and says when the broadcast is full', async t => {
  const { pass, viewer, Client, tokens } = setup(t);
  Client.refuse = Object.assign(new Error('POST /viewer failed: 503 subscriber limit reached'), { code: 'SERVER_ERROR' });
  viewer.start();
  await pass(200);
  assert.deepEqual([viewer.state, viewer.message], ['failed', 'This broadcast is full right now. Trying again…']);
  await pass(60000);
  assert.ok(tokens.length >= 4 && tokens.length <= 7, String(tokens.length));
  Client.refuse = null;
  await pass(31000);
  assert.equal(viewer.state, 'playing');
});

test('a rule of the server is final', async t => {
  const { pass, viewer, options, tokens } = setup(t);
  options.refuse = Object.assign(new Error('The host has removed you from this room.'), { code: 'REMOVED_FROM_ROOM' });
  viewer.start();
  await pass(60000);
  assert.deepEqual([viewer.state, viewer.message, tokens.length], ['failed', 'The host has removed you from this room.', 0]);
});

test('says that a network blocks video, and only if it never worked', async t => {
  const { pass, viewer, current } = setup(t);
  viewer.start();
  await pass(50);
  current().flowing = { video: false, audio: false };
  current().options.onError(Object.assign(new Error('x'), { code: 'CONNECTION_FAILED' }));
  await pass(1000);
  assert.equal(viewer.state, 'failed');
  assert.match(viewer.message, /This network does not let live video through/);
});

test('stopping ends every connection, also one that is still opening', async t => {
  const { pass, viewer, Client, clients } = setup(t);
  viewer.start();
  await pass(1500);
  Client.members = [member('host'), member('singer')];
  clients[0].options.onMemberJoined({ id: 'singer' });
  await pass(50);
  await viewer.stop();
  await pass(5000);
  assert.ok(clients.every(client => client.left));
  assert.equal(viewer.state, 'ended');
  assert.equal(viewer.tiles.size, 0);
});

test('a broadcast that comes back while it connects makes no second connection', async t => {
  let answer;
  const slow = new Promise(resolve => { answer = resolve; });
  const { pass, viewer, clients } = setup(t, { viewer: { getToken: async () => { await slow; return { token: 't', room: 'r', participantId: 'me', serverUrl: 'http://localhost/media/primary' }; } } });
  viewer.start();
  await pass(100);
  viewer.setBroadcast('interrupted');
  viewer.setBroadcast('live');
  await pass(100);
  answer();
  await pass(2000);
  assert.equal(clients.filter(client => !client.left).length, 1);
  await viewer.stop();
  assert.ok(clients.every(client => client.left));
});

test('sound that the server knows late is still joined', async t => {
  const { pass, viewer, Client, current } = setup(t);
  Client.members = [member('host', ['video'])];
  viewer.start();
  await pass(8000);
  assert.deepEqual(current().subscribed.map(track => track.kind), ['video']);
  Client.members = [member('host')]; // no event tells about it
  await pass(20000);
  assert.deepEqual(current().subscribed.map(track => track.kind).sort(), ['audio', 'video']);
  assert.equal(viewer.state, 'playing');
});

test('for a host without a microphone it does not ask again and again', async t => {
  const { pass, viewer, Client } = setup(t);
  Client.members = [member('host', ['video'])];
  let asked = 0;
  const members = Client.prototype.getMembers;
  Client.prototype.getMembers = function () { asked++; return members.call(this); };
  viewer.start();
  await pass(10000);
  asked = 0;
  await pass(300000);
  assert.ok(asked <= 40, asked + ' questions in five minutes');
});

test('a late “host left” does not keep the viewer waiting for ever', async t => {
  const { pass, viewer, current } = setup(t);
  viewer.start();
  await pass(3000);
  assert.equal(viewer.state, 'playing');
  current().options.onMemberLeft({ id: 'host' }); // about the connection before
  await pass(100);
  assert.equal(viewer.state, 'waiting');
  await pass(10000);
  assert.equal(viewer.state, 'playing');
});

test('a missed “host joined” does not keep the viewer waiting for ever', async t => {
  const { pass, viewer, Client } = setup(t);
  Client.members = [];
  viewer.start();
  await pass(8000);
  assert.equal(viewer.state, 'waiting');
  Client.members = [member('host')];
  await pass(20000);
  assert.equal(viewer.state, 'playing');
});

// Joining takes half a second, and leaving ends it with an error, as in the SDK.
function slowJoin(Client) {
  const { subscribeTracks, leave } = Client.prototype;
  Client.prototype.subscribeTracks = async function (tracks) {
    this.joining = true;
    await new Promise((resolve, reject) => {
      this.cancel = () => reject(Object.assign(new Error('left'), { code: 'CLIENT_LEFT' }));
      setTimeout(resolve, 500);
    });
    return subscribeTracks.call(this, tracks);
  };
  Client.prototype.leave = async function () { this.cancel?.(); return leave.call(this); };
}

test('each viewer joins once, also on a page that has been open for long', async t => {
  const { pass, viewer, Client, clients } = setup(t);
  slowJoin(Client);
  await pass(10000);
  viewer.start();
  await pass(8000);
  assert.equal(viewer.state, 'playing');
  assert.equal(clients.filter(client => client.joining).length, 1);
});

test('a new try during a join is not disturbed by the old one', async t => {
  const { pass, viewer, Client, clients, states } = setup(t);
  slowJoin(Client);
  viewer.start();
  await pass(300);
  viewer.retry();
  await pass(9000);
  assert.equal(viewer.state, 'playing');
  assert.equal(clients.length, 2);
  assert.ok(!states.includes('failed'));
});
