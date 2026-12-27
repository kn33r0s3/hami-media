import assert from 'node:assert/strict';
import { test } from 'node:test';
import { FakeStream, FakeTrack, clock, fakeHami } from './fakes.mjs';
import { Publisher } from '../js/publisher.js';

function setup(t, { allowed = [], refuse = {}, camera = {} } = {}) {
  const pass = clock(t);
  const { Client, clients } = fakeHami();
  const opened = [];
  const asked = [];
  const devices = {
    async getUserMedia(wish) {
      if (state.opening) await new Promise(resolve => setTimeout(resolve, state.opening));
      asked.push(Object.keys(wish).sort().join('+'));
      for (const kind of ['audio', 'video']) if (wish[kind] && refuse[kind]) throw Object.assign(new Error('no'), { name: refuse[kind] });
      const tracks = [];
      if (wish.audio) tracks.push(new FakeTrack('audio'));
      if (wish.video) tracks.push(Object.assign(new FakeTrack('video', { width: wish.video.width.ideal, height: wish.video.height.ideal, facingMode: wish.video.facingMode, ...camera.settings }), { turn: camera.turn }));
      opened.push(...tracks);
      return new FakeStream(tracks);
    },
    enumerateDevices: async () => []
  };
  const cards = [];
  const state = { refuse: null };
  const publisher = new Publisher({
    HamiClient: Client, devices, allowed: async kind => allowed.includes(kind), onChange: () => {},
    makeCard: text => { const card = { text, track: new FakeTrack('video'), stopped: false, stop() { this.stopped = true; } }; cards.push(card); return card; },
    getToken: async () => { await state.slow; if (state.refuse) throw state.refuse; return { token: 't', room: 'r', participantId: 'me', serverUrl: 'http://localhost/media/primary' }; }
  });
  t.after(() => publisher.stop());
  return { pass, Client, clients, publisher, opened, asked, cards, state, live: () => opened.filter(track => track.readyState === 'live').map(track => track.kind).sort(), client: () => clients.at(-1) };
}

test('says “live” only while something is really sent', async t => {
  const { pass, publisher, client, live } = setup(t);
  await publisher.open();
  assert.equal(publisher.state, 'preview');
  await publisher.start();
  await pass(100);
  client().flowing = { video: false, audio: false };
  await pass(4000);
  assert.notEqual(publisher.state, 'starting-again');
  client().flowing = { video: true, audio: true };
  await pass(2500);
  assert.equal(publisher.state, 'live');
  client().flowing = { video: false, audio: false };
  await pass(8500);
  assert.equal(publisher.state, 'reconnecting');
  assert.deepEqual(live(), ['audio', 'video']);
});

test('ending releases camera and microphone, even if the server never answers', async t => {
  const { publisher, live, client, pass } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(100);
  client().leave = () => new Promise(() => {});
  publisher.stop();
  assert.deepEqual(live(), []);
  assert.equal(publisher.state, 'ended');
});

test('what the browser opens after the person has left is closed again', async t => {
  const { publisher, live } = setup(t);
  const opening = publisher.open();
  publisher.closeDevices();
  await opening;
  assert.deepEqual(live(), []);
  assert.equal(publisher.camera.on, false);
});

test('leaving while the picture is still turned upright closes the camera', async t => {
  const { publisher, live, pass } = setup(t, { camera: { turn: (width, height) => ({ width: Math.max(width, height), height: Math.min(width, height) }), settings: { width: 1280, height: 720 } } });
  const opening = publisher.open({ upright: true });
  await pass(100);
  assert.ok(live().includes('video'), 'the camera is open and waits for the turn');
  publisher.closeDevices();
  await pass(3000);
  await opening;
  assert.deepEqual(live(), []);
});

test('leaving while it connects leaves nothing behind', async t => {
  const { publisher, live, clients, pass } = setup(t);
  await publisher.open();
  const starting = publisher.start();
  await publisher.stop();
  await starting;
  await pass(60000);
  assert.deepEqual(live(), []);
  assert.ok(clients.every(client => client.left));
  assert.equal(publisher.state, 'ended');
});

test('a refused camera does not refuse an allowed microphone', async t => {
  const { publisher, live, asked } = setup(t, { refuse: { video: 'NotAllowedError' }, allowed: ['microphone'] });
  await publisher.open();
  assert.deepEqual(live(), ['audio']);
  assert.equal(publisher.camera.problem.code, 'DENIED');
  assert.equal(publisher.microphone.problem, null);
  assert.deepEqual(asked, ['audio+video', 'audio'], 'the person is not asked for the camera again');
});

test('without a camera the microphone works, and viewers get a card', async t => {
  const { publisher, cards, client, pass } = setup(t, { refuse: { video: 'NotFoundError' } });
  await publisher.open();
  assert.equal(publisher.camera.problem.code, 'MISSING');
  await publisher.start();
  await pass(100);
  assert.deepEqual(client().published.getTracks().map(track => track.kind).sort(), ['audio', 'video']);
  assert.equal(cards.length, 1);
});

test('an upright phone gets an upright picture, although its settings follow late', async t => {
  let track;
  const camera = {
    settings: { width: 1280, height: 720 },
    turn(width, height) { const now = track.settings; setTimeout(() => { track.settings = { ...now, width: height, height: width }; }, 70); return now; }
  };
  const { publisher, opened, pass } = setup(t, { camera });
  Object.defineProperty(camera, 'track', { get: () => track });
  const opening = publisher.open({ upright: true });
  await Promise.resolve();
  track = opened.find(entry => entry.kind === 'video');
  await pass(500);
  await opening;
  assert.deepEqual([track.settings.width, track.settings.height], [720, 1280]);
});

test('with many hosts on stage each picture gets smaller, and large again afterwards', async t => {
  const { publisher } = setup(t);
  await publisher.open({ upright: true });
  const size = () => { const { width, height } = publisher.stream.getVideoTracks()[0].getSettings(); return width + 'x' + height; };
  assert.equal(size(), '720x1280');
  for (const [hosts, expected] of [[2, '720x1280'], [3, '540x960'], [5, '360x640'], [10, '360x640'], [1, '720x1280']]) {
    await publisher.shareStage(hosts);
    assert.equal(size(), expected, hosts + ' hosts');
  }
  await publisher.setPicture({ quality: 'low' });
  await publisher.shareStage(3);
  assert.equal(size(), '360x640', 'never larger than the person chose');
});

test('camera off means that the device is released', async t => {
  const { publisher, live, cards, client, pass } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(100);
  await publisher.setCamera(false);
  assert.deepEqual(live(), ['audio']);
  assert.equal(client().sent, cards[0].track);
  await publisher.setCamera(true);
  assert.deepEqual(live(), ['audio', 'video']);
  assert.equal(client().sent, publisher.stream.getVideoTracks()[0]);
  assert.ok(cards[0].stopped);
});

test('in the background nothing is recorded, and viewers see a card', async t => {
  const { publisher, live, cards, client, pass } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(2500);
  publisher.setMicrophone(false);
  await publisher.suspend();
  assert.equal(publisher.state, 'paused');
  assert.deepEqual(live(), []);
  assert.equal(cards.at(-1).text, 'Back in a moment');
  await publisher.resume();
  await pass(2500);
  assert.equal(publisher.state, 'live');
  assert.deepEqual(live(), ['audio', 'video']);
  assert.equal(client().muted, true, 'the microphone stays muted as before');
  assert.equal(publisher.stream.getAudioTracks()[0].enabled, false);
});

test('connects again by itself, but not against a rule', async t => {
  const { publisher, clients, state, live, pass } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(2500);
  clients[0].flowing = { video: false, audio: false };
  await pass(14500);
  assert.ok(clients.length >= 2, 'a dead connection is replaced');
  await pass(2500);
  assert.equal(publisher.state, 'live');
  state.refuse = Object.assign(new Error('You need a seat on stage to send your picture.'), { code: 'NOT_ON_STAGE' });
  await assert.rejects(clients.at(-1).options.tokenProvider());
  assert.deepEqual([publisher.state, publisher.message, publisher.isTrying], ['failed', 'You need a seat on stage to send your picture.', false]);
  assert.deepEqual(live(), []);
});

// Between two attempts of the SDK there is no connection whose picture could be
// replaced. The next one must not bring the camera back.
test('camera off also holds while there is no connection', async t => {
  const { pass, publisher, clients, cards, client, live } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(3000);
  clients[0].publishPC = null;
  await publisher.setCamera(false);
  await pass(3000);
  assert.deepEqual(live(), ['audio']);
  assert.ok(clients[0].left);
  assert.deepEqual(client().published.getVideoTracks(), [cards.at(-1).track]);
  assert.equal(publisher.state, 'live');
  client().publishPC = null;
  await publisher.setCamera(true);
  await pass(3000);
  assert.deepEqual(live(), ['audio', 'video']);
  assert.equal(client().published.getVideoTracks()[0], publisher.stream.getVideoTracks()[0]);
});

test('in the background everything is off, also without a connection', async t => {
  const { pass, publisher, clients, cards, client, live } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(3000);
  clients[0].publishPC = null;
  await publisher.suspend();
  await pass(5000);
  assert.deepEqual(live(), []);
  assert.equal(publisher.state, 'paused');
  assert.deepEqual(client().published.getTracks(), [cards.at(-1).track]);
  assert.equal(cards.at(-1).text, 'Back in a moment');
  client().publishPC = null;
  await publisher.resume();
  await pass(5000);
  assert.equal(publisher.state, 'live');
  assert.deepEqual(live(), ['audio', 'video']);
  assert.equal(clients.filter(entry => !entry.left).length, 1);
});

test('of several starts at once only one goes on', async t => {
  const { pass, publisher, clients, Client, state } = setup(t);
  await publisher.open();
  Client.refuse = new Error('boom');
  await publisher.start();
  Client.refuse = null;
  let answer;
  state.slow = new Promise(resolve => { answer = resolve; });
  await pass(3000);
  publisher.retry();
  await pass(100);
  answer();
  await pass(1000);
  assert.equal(clients.filter(entry => !entry.left).length, 1);
  await publisher.stop();
  assert.ok(clients.every(entry => entry.left));
});

test('ending while the server is slow stays the end', async t => {
  const { pass, publisher, clients, state } = setup(t);
  await publisher.open();
  let answer;
  state.slow = new Promise(resolve => { answer = resolve; });
  publisher.start();
  await pass(100);
  await publisher.stop('failed', 'The seat is gone.');
  answer();
  await pass(5000);
  assert.deepEqual([publisher.state, clients.length], ['failed', 0]);
});

test('after the end nothing opens the camera again, whatever was still waiting', async t => {
  const { pass, publisher, state, live } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(3000);
  await publisher.setCamera(false);
  state.opening = 1000;
  publisher.setCamera(true);
  await pass(200);
  publisher.setCamera(true); // a second tap, because nothing seemed to happen
  await pass(200);
  await publisher.stop();
  await pass(5000);
  assert.deepEqual(live(), []);
});

test('the end while the app comes back leaves nothing open', async t => {
  const { pass, publisher, state, live } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(3000);
  await publisher.suspend();
  state.opening = 1000;
  publisher.resume();
  await pass(300);
  await publisher.stop();
  await pass(5000);
  assert.deepEqual(live(), []);
});

test('HamiError reasons are shown clearly and auth/config errors stop retrying', async t => {
  const { pass, Client, clients, publisher } = setup(t);
  await publisher.open();
  Client.refuse = Object.assign(new Error('network down'), { name: 'HamiError', code: 'NETWORK_ERROR' });
  await publisher.start();
  await pass(100);
  assert.equal(publisher.state, 'failed');
  assert.match(publisher.message, /Cannot reach the media server/);

  Client.refuse = Object.assign(new Error('token rejected'), { name: 'HamiError', code: 'AUTH_ERROR' });
  await pass(3000);
  assert.equal(publisher.state, 'failed');
  assert.equal(publisher.message, 'token rejected');
  assert.equal(publisher.isTrying, false);
  const countAtStop = clients.length;
  await pass(10000);
  assert.equal(clients.length, countAtStop);
});

test('initial publish retries are bounded when the server stays unreachable', async t => {
  const { pass, Client, clients, publisher } = setup(t);
  await publisher.open();
  Client.refuse = Object.assign(new Error('dial failed'), { name: 'HamiError', code: 'NETWORK_ERROR' });
  await publisher.start();
  await pass(120000);
  assert.equal(publisher.state, 'failed');
  assert.equal(clients.length, 6); // 1 initial attempt + 5 bounded retries
});

test('setProcessedVideoTrack swaps live video without disturbing microphone audio', async t => {
  const { pass, publisher, client } = setup(t);
  await publisher.open();
  await publisher.start();
  await pass(3000);
  assert.equal(publisher.state, 'live');
  const rawVideo = publisher.stream.getVideoTracks()[0];
  const processed = new FakeTrack('video');
  await publisher.setProcessedVideoTrack(processed);
  assert.equal(client().sent, processed);
  assert.equal(publisher.stream.getAudioTracks()[0].readyState, 'live');
  await publisher.setProcessedVideoTrack(null);
  assert.equal(client().sent, rawVideo);
});
