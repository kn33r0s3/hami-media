'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const HamiClient = require('./hami.js');

function fakePeerConnection(calls) {
  const peer = {
    addTransceiver(track, init) {
      calls.push({ track, init });
      return {};
    },
    async createOffer() {
      return { type: 'offer', sdp: 'offer-sdp' };
    },
    async setLocalDescription() {},
    async setRemoteDescription() {},
    close() {
      peer.closed = true;
    },
    closed: false
  };
  return peer;
}

function newClient(options = {}) {
  const calls = [];
  const peers = [];
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: 'test-token',
    room: 'test-room',
    publisherID: 'publisher-1',
    viewerID: 'viewer-1',
    getUserMedia() {},
    pcFactory() {
      const peer = fakePeerConnection(calls);
      peers.push(peer);
      return peer;
    },
    ...options
  });
  client._post = async () => ({ answer: 'answer-sdp' });
  return { client, calls, peers };
}

test('publish negotiates three distinct RIDs only when simulcast is enabled', async () => {
  const stream = { getTracks: () => [{ kind: 'video', enabled: true }] };
  const { client, calls } = newClient({ simulcast: true });

  const result = await client.publish(stream);

  assert.deepEqual(result.renditions, ['base', 'middle', 'top']);
  assert.equal(result.simulcast, true);
  assert.deepEqual(calls[0].init.sendEncodings, [
    { rid: 'base', scaleResolutionDownBy: 4, maxBitrate: 180000, maxFramerate: 15 },
    { rid: 'middle', scaleResolutionDownBy: 2, maxBitrate: 500000, maxFramerate: 30 },
    { rid: 'top', scaleResolutionDownBy: 1, maxBitrate: 1500000, maxFramerate: 30 }
  ]);
});

test('publish preserves single-encoding behavior by default', async () => {
  const stream = { getTracks: () => [{ kind: 'video', enabled: true }] };
  const { client, calls } = newClient();

  const result = await client.publish(stream);

  assert.equal(result.simulcast, false);
  assert.deepEqual(result.renditions, []);
  assert.equal(Object.hasOwn(calls[0].init, 'sendEncodings'), false);
});

test('subscribe requests one exact rendition and rejects unknown layers', async () => {
  const posts = [];
  const { client, calls } = newClient();
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { answer: 'answer-sdp' };
  };

  await client.subscribe('publisher-1', 'video-1', { layer: 'middle' });
  assert.equal(posts[0].path, '/viewer');
  assert.deepEqual(posts[0].body.key, {
    publisher_id: 'publisher-1',
    track_id: 'video-1',
    layer: 'middle'
  });
  assert.equal(calls.length, 2);

  const invalid = newClient().client;
  await assert.rejects(
    invalid.subscribe('publisher-1', 'video-1', { layer: 'ultra' }),
    error => error.code === 'INVALID_LAYER'
  );
});

test('switchLayer leaves the old subscription and renegotiates the selected RID', async () => {
  const posts = [];
  const { client, peers } = newClient();
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { answer: 'answer-sdp', layer: path === '/viewer' ? body.key.layer : undefined };
  };

  await client.subscribe('publisher-1', 'video-1');
  const result = await client.switchLayer('middle');

  assert.equal(peers.length, 2);
  assert.equal(peers[0].closed, true);
  assert.equal(posts[1].path, '/viewer/leave');
  assert.equal(posts[2].path, '/viewer');
  assert.equal(posts[2].body.key.layer, 'middle');
  assert.equal(posts[2].body.switching, true);
  assert.equal(result.layer, 'middle');
});
