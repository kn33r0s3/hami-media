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

test('stopPublishing closes the peer and stops all captured media tracks', async () => {
  const tracks = [
    { kind: 'video', enabled: true, stopped: false, stop() { this.stopped = true; } },
    { kind: 'audio', enabled: true, stopped: false, stop() { this.stopped = true; } }
  ];
  const stream = { getTracks: () => tracks };
  const { client, peers } = newClient();

  await client.publish(stream);
  await client.stopPublishing();

  assert.equal(peers[0].closed, true);
  assert.equal(client.publishPC, null);
  assert.equal(client.getState(), 'idle');
  assert.equal(tracks.every(track => track.stopped), true);
});

test('failed publish negotiation closes the peer and stops captured tracks', async () => {
  const track = { kind: 'video', enabled: true, stopped: false, stop() { this.stopped = true; } };
  const { client, peers } = newClient();
  const posts = [];
  client._post = async path => {
    posts.push(path);
    if (path === '/publisher') throw new Error('negotiation rejected');
    return { left: 'publisher-1' };
  };

  await assert.rejects(client.publish({ getTracks: () => [track] }), /negotiation rejected/);

  assert.deepEqual(posts, ['/publisher', '/publisher/leave']);
  assert.equal(peers[0].closed, true);
  assert.equal(client.publishPC, null);
  assert.equal(track.stopped, true);
  assert.equal(client.getState(), 'idle');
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

test('subscriptions have independent IDs and unsubscribe closes only the selected peer', async () => {
  const posts = [];
  const { client, peers } = newClient();
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { answer: 'answer-sdp', layer: 'top' };
  };

  const first = await client.subscribe('publisher-1', 'video-1');
  const second = await client.subscribe('publisher-2', 'video-2');

  assert.notEqual(first.subscriptionID, second.subscriptionID);
  assert.equal(peers.length, 2);
  assert.equal(await client.unsubscribe(first.subscriptionID), true);
  assert.equal(peers[0].closed, true);
  assert.equal(peers[1].closed, false);
  assert.equal(client.pc, peers[1]);
  assert.equal(posts[2].path, '/viewer/leave');
  assert.equal(posts[2].body.subscriber_id, first.subscriptionID);

  await client.leave();
  assert.equal(peers[1].closed, true);
  assert.equal(posts[3].path, '/viewer/leave');
  assert.equal(posts[3].body.subscriber_id, second.subscriptionID);
});

test('switchLayer requires an ID for multiple subscriptions and preserves the other peer', async () => {
  const { client, peers } = newClient();
  client._post = async (path, body) => ({
    answer: 'answer-sdp',
    layer: path === '/viewer' ? body.key.layer : undefined
  });

  const first = await client.subscribe('publisher-1', 'video-1');
  const second = await client.subscribe('publisher-2', 'video-2');
  const unaffectedPeer = client._subscriptions.get(second.subscriptionID).pc;

  await assert.rejects(
    client.switchLayer('middle'),
    error => error.code === 'SUBSCRIPTION_ID_REQUIRED'
  );
  const result = await client.switchLayer('middle', first.subscriptionID);

  assert.equal(result.subscriptionID, first.subscriptionID);
  assert.equal(peers[0].closed, true);
  assert.equal(unaffectedPeer.closed, false);
  assert.equal(client._subscriptions.has(second.subscriptionID), true);
  assert.equal(client._subscriptions.get(first.subscriptionID).layer, 'middle');
  assert.equal(client._subscriptions.size, 2);
});

test('leave closes every peer even when one server unsubscribe fails', async () => {
  const leaveRequests = [];
  const { client, peers } = newClient();
  client._post = async (path, body) => {
    if (path === '/viewer/leave') {
      leaveRequests.push(body.subscriber_id);
      if (leaveRequests.length === 1) throw new Error('temporary leave failure');
    }
    return { answer: 'answer-sdp', layer: 'top' };
  };
  await client.subscribe('publisher-1', 'video-1');
  await client.subscribe('publisher-2', 'video-2');

  const originalWarn = console.warn;
  console.warn = () => {};
  try {
    await client.leave();
  } finally {
    console.warn = originalWarn;
  }

  assert.equal(leaveRequests.length, 2);
  assert.equal(peers.every(peer => peer.closed), true);
  assert.equal(client._subscriptions.size, 0);
  assert.equal(client.getState(), 'left');
});

test('getMembers sends the token in Authorization rather than the URL', async () => {
  let request;
  const { client } = newClient({
    fetchImpl: async (url, options) => {
      request = { url, options };
      return { ok: true, status: 200, json: async () => ({ members: [] }) };
    }
  });

  await client.getMembers();

  assert.equal(request.url, 'http://127.0.0.1:8080/rooms/test-room/members');
  assert.equal(request.options.headers.Authorization, 'Bearer test-token');
});

test('connectEvents authenticates the stream without putting the token in its URL', async () => {
  let streamUrl;
  let streamHeaders;
  let finishEvent;
  const eventReceived = new Promise(resolve => { finishEvent = resolve; });
  const encoder = new TextEncoder();
  const { client } = newClient({
    fetchImpl: async (url, options) => {
      streamUrl = url;
      streamHeaders = options.headers;
      let delivered = false;
      return {
        ok: true,
        status: 200,
        body: {
          getReader: () => ({
            async read() {
              if (delivered) return { done: true };
              delivered = true;
              return {
                done: false,
                value: encoder.encode('event: chat\ndata: {"text":"hello"}\n\n')
              };
            }
          })
        }
      };
    }
  });
  client.onChat = data => {
    assert.equal(data.text, 'hello');
    client._eventSource.close();
    finishEvent();
  };

  client.connectEvents();
  await eventReceived;

  assert.equal(streamUrl, 'http://127.0.0.1:8080/rooms/test-room/events');
  assert.equal(streamHeaders.Authorization, 'Bearer test-token');
});
