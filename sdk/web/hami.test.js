'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const HamiClient = require('./hami.js');

function fakePeerConnection(calls, options = {}) {
  const listeners = new Map();
  const peer = {
    iceGatheringState: options.gathering ? 'gathering' : 'complete',
    iceConnectionState: 'new',
    connectionState: 'new',
    localDescription: null,
    transceivers: [],
    addTransceiver(track, init) {
      calls.push({ track, init });
      const transceiver = { mid: ['video-camera-A', 'audio-mic-B', 'section-C'][peer.transceivers.length] || 'section-extra-' + peer.transceivers.length };
      peer.transceivers.push(transceiver);
      return transceiver;
    },
    addEventListener(name, handler) {
      const handlers = listeners.get(name) || new Set();
      handlers.add(handler);
      listeners.set(name, handlers);
    },
    removeEventListener(name, handler) {
      const handlers = listeners.get(name);
      if (handlers) handlers.delete(handler);
    },
    emitStateChange(eventName) {
      const event = { type: eventName, target: peer };
      for (const handler of listeners.get(eventName) || []) handler(event);
      const propertyHandler = peer['on' + eventName];
      if (typeof propertyHandler === 'function') propertyHandler(event);
    },
    completeICEGathering() {
      peer.iceGatheringState = 'complete';
      for (const handler of listeners.get('icegatheringstatechange') || []) handler();
    },
    async createOffer() {
      return { type: 'offer', sdp: 'offer-sdp-without-candidates' };
    },
    async setLocalDescription(description) {
      peer.localDescription = {
        type: description.type,
        sdp: options.localSDP || 'offer-sdp-with-a=candidate:1 1 udp 1 127.0.0.1 40000 typ host'
      };
      if (options.gathering) setTimeout(() => peer.completeICEGathering(), 5);
    },
    async setRemoteDescription() {
      if (!options.blocked) peer.setConnectionState('connected');
    },
    setICEState(state) {
      peer.iceConnectionState = state;
      peer.emitStateChange('iceconnectionstatechange');
    },
    setConnectionState(state) {
      peer.connectionState = state;
      peer.emitStateChange('connectionstatechange');
    },
    close() {
      peer.closed = true;
      peer.setICEState('closed');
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
  const posts = [];
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { answer: 'answer-sdp' };
  };
  return { client, calls, peers, posts };
}

function signedToken(claims) {
  return Buffer.from(JSON.stringify(claims)).toString('base64url') + '.signature';
}

test('chat dedupe ignores repeated message IDs in a bounded seen set', async () => {
  const sources = [];
  const received = [];
  const factory = () => {
    const listeners = new Map();
    const source = {
      addEventListener(name, handler) {
        const handlers = listeners.get(name) || new Set();
        handlers.add(handler);
        listeners.set(name, handlers);
      },
      close() {},
      emit(name, data) {
        for (const handler of listeners.get(name) || []) {
          handler({ data: JSON.stringify(data) });
        }
      }
    };
    sources.push(source);
    return source;
  };
  const { client } = newClient({
    eventSourceFactory: factory,
    onChat(message) {
      received.push(message);
    }
  });
  client._ensureToken = async () => {};
  client.connectEvents();
  await new Promise(resolve => setTimeout(resolve, 50));
  sources[0].emit('chat', { id: 'chat-1', from: 'Host', text: 'exact text', at: '2026-12-15T00:00:00Z' });
  sources[0].emit('chat', { id: 'chat-1', from: 'Host', text: 'exact text', at: '2026-12-15T00:00:00Z' });
  sources[0].emit('chat', { id: 'chat-2', from: 'Viewer', text: 'second text', at: '2026-12-15T00:00:01Z' });
  assert.deepEqual(received.map(message => message.id), ['chat-1', 'chat-2']);
});

test('chat dedupe preserves 20+20 exact-once messages across replay and rejoin', async () => {
  const sources = [];
  const received = [];
  const factory = () => {
    const listeners = new Map();
    const source = {
      addEventListener(name, handler) {
        const handlers = listeners.get(name) || new Set();
        handlers.add(handler);
        listeners.set(name, handlers);
      },
      close() {},
      emit(name, data) {
        for (const handler of listeners.get(name) || []) handler({ data: JSON.stringify(data) });
      }
    };
    sources.push(source);
    return source;
  };
  const { client } = newClient({
    eventSourceFactory: factory,
    onChat(message) { received.push(message); }
  });
  client._ensureToken = async () => {};
  client.connectEvents();
  await new Promise(resolve => setTimeout(resolve, 50));

  for (let i = 0; i < 20; i++) {
    sources[0].emit('chat', { id: `host-epoch1-${i}`, from: 'Host', text: `host-${i}`, at: `2026-12-15T00:00:${i}` });
  }
  for (let i = 0; i < 20; i++) {
    sources[0].emit('chat', { id: `viewer-epoch1-${i}`, from: 'Viewer', text: `viewer-${i}`, at: `2026-12-15T00:01:${i}` });
  }
  for (let replay = 0; replay < 3; replay++) {
    for (let i = 0; i < 20; i++) sources[0].emit('chat', { id: `host-epoch1-${i}`, from: 'Host', text: `host-${i}` });
  }
  assert.equal(received.length, 40);
  assert.deepEqual(received.slice(0, 20).map(message => message.text), Array.from({ length: 20 }, (_, i) => `host-${i}`));
  assert.deepEqual(received.slice(20, 40).map(message => message.text), Array.from({ length: 20 }, (_, i) => `viewer-${i}`));
});

test('event stream reconnects and rehydrates room members after a server restart', async () => {
  const sources = [];
  const joined = [];
  const factory = url => {
    const listeners = new Map();
    const source = {
      url,
      closed: false,
      listeners,
      addEventListener(name, handler) {
        const handlers = listeners.get(name) || new Set();
        handlers.add(handler);
        listeners.set(name, handlers);
      },
      emit(name, data) {
        for (const handler of listeners.get(name) || []) {
          handler({ data: JSON.stringify(data) });
        }
        if (typeof source[name] === 'function') {
          source[name]({ data: JSON.stringify(data) });
        }
        if (typeof source['on' + name] === 'function') {
          source['on' + name]({ data: JSON.stringify(data) });
        }
      },
      close() {
        source.closed = true;
      }
    };
    sources.push(source);
    return source;
  };
  const { client } = newClient({
    autoReconnect: true,
    eventSourceFactory: factory,
    onMemberJoined(member) {
      joined.push(member.id);
    }
  });
  client._setTimer = (callback) => setTimeout(callback, 0);
  client._clearTimer = clearTimeout;
  client._ensureToken = async () => {};
  client.getMembers = async () => ({
    members: [{ id: 'publisher-1', tracks: [{ id: 'video-1', kind: 'video' }] }]
  });

  client.connectEvents('test-room');
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(sources.length, 1);
  sources[0].emit('error');
  await new Promise(resolve => setTimeout(resolve, 50));

  assert.equal(sources.length, 2);
  assert.equal(sources[0].closed, true);
  assert.equal(client._eventSource === sources[1], true);
  sources[1].emit('open');
  await new Promise(resolve => setTimeout(resolve, 50));
  assert.deepEqual(joined, ['publisher-1']);

  await client.leave();
  assert.equal(sources[1].closed, true);
});

test('explicit leave cancels a pending event stream reconnect', async () => {
  const sources = [];
  let pendingReconnect = null;
  const factory = () => {
    const source = {
      closed: false,
      addEventListener() {},
      close() {
        source.closed = true;
      }
    };
    sources.push(source);
    return source;
  };
  const { client } = newClient({
    autoReconnect: true,
    eventSourceFactory: factory
  });
  client._ensureToken = async () => {};
  client._setTimer = callback => {
    pendingReconnect = callback;
    return 1;
  };
  client._clearTimer = () => {};

  client.connectEvents('test-room');
  await new Promise(resolve => setTimeout(resolve, 0));
  sources[0].onerror();
  assert.equal(typeof pendingReconnect, 'function');

  await client.leave();
  pendingReconnect();
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(sources.length, 1);
});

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

test('publish names the common stream, so that browsers keep sound and picture together', async t => {
  class FakeMediaStream { getTracks() { return [{ kind: 'video', enabled: true }, { kind: 'audio', enabled: true }]; } }
  const before = globalThis.MediaStream;
  globalThis.MediaStream = FakeMediaStream;
  t.after(() => { globalThis.MediaStream = before; });
  const stream = new FakeMediaStream();
  const { client, calls } = newClient();
  await client.publish(stream);
  assert.deepEqual(calls.map(({ init }) => init.streams), [[stream], [stream]]);

  // Anything else with tracks is still accepted; a browser would refuse it here.
  const other = newClient();
  await other.client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  assert.equal(Object.hasOwn(other.calls[0].init, 'streams'), false);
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

test('subscribeTracks exposes exact publisher-scoped metadata when publishers reuse track IDs', async () => {
  const received = [];
  const { client, peers } = newClient({
    onTrack(track, streams, mid, selectedTrack) {
      received.push({
        trackID: track.id,
        mid,
        publisherID: selectedTrack && selectedTrack.publisherID,
        selectedTrackID: selectedTrack && selectedTrack.trackID,
        kind: selectedTrack && selectedTrack.kind
      });
    }
  });

  await client.subscribeTracks([
    { publisherID: 'host-1', trackID: 'video', kind: 'video' },
    { publisherID: 'host-2', trackID: 'video', kind: 'video' }
  ]);

  assert.equal(peers.length, 1);
  assert.equal(typeof peers[0].ontrack, 'function');
  assert.equal(peers[0].transceivers.length, 2);
  peers[0].ontrack({
    track: { id: 'video', kind: 'video' },
    streams: [],
    transceiver: peers[0].transceivers[1]
  });
  peers[0].ontrack({
    track: { id: 'video', kind: 'video' },
    streams: [],
    transceiver: peers[0].transceivers[0]
  });

  assert.deepEqual(received, [
    {
      trackID: 'video',
      mid: 'audio-mic-B',
      publisherID: 'host-2',
      selectedTrackID: 'video',
      kind: 'video'
    },
    {
      trackID: 'video',
      mid: 'video-camera-A',
      publisherID: 'host-1',
      selectedTrackID: 'video',
      kind: 'video'
    }
  ]);
});

test('subscribeTracks carries ten host camera/microphone pairs on one viewer connection', async () => {
  const posts = [];
  const { client, peers } = newClient();
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { answer: 'answer-sdp' };
  };
  const tracks = Array.from({ length: 10 }, (_, index) => {
    const publisherID = 'host-' + (index + 1);
    return [
      { publisherID, trackID: publisherID + '-video', kind: 'video' },
      { publisherID, trackID: publisherID + '-audio', kind: 'audio' }
    ];
  }).flat();
  await client.subscribeTracks(tracks);
  assert.equal(peers.length, 1);
  assert.equal(posts.length, 1);
  assert.equal(posts[0].path, '/viewer');
  assert.equal(posts[0].body.keys.length, 20);
  assert.deepEqual(posts[0].body.keys.slice(0, 2), [
    { publisher_id: 'host-1', track_id: 'host-1-video', layer: 'top' },
    { publisher_id: 'host-1', track_id: 'host-1-audio' }
  ]);
  assert.deepEqual(posts[0].body.keys.slice(-2), [
    { publisher_id: 'host-10', track_id: 'host-10-video', layer: 'top' },
    { publisher_id: 'host-10', track_id: 'host-10-audio' }
  ]);
  assert.equal(posts[0].body.key, undefined);
});

test('subscribeTracks rejects more than twenty selected tracks before creating a peer', async () => {
  const { client, peers } = newClient();
  const tracks = Array.from({ length: 21 }, (_, index) => ({
    publisherID: 'host-' + Math.floor(index / 2),
    trackID: 'track-' + index,
    kind: index % 2 === 0 ? 'video' : 'audio'
  }));
  await assert.rejects(
    client.subscribeTracks(tracks),
    error => error.code === 'INVALID_CONFIG' && /20/.test(error.message)
  );
  assert.equal(peers.length, 0);
});

test('subscribeTracks resolves media kinds from the existing member roster', async () => {
  const { client, calls } = newClient();
  client.getMembers = async () => ({
    members: [{
      id: 'host-1',
      tracks: [
        { id: 'arbitrary-video-id', kind: 'video' },
        { id: 'arbitrary-audio-id', kind: 'audio' }
      ]
    }]
  });

  await client.subscribeTracks([
    { publisherID: 'host-1', trackID: 'arbitrary-audio-id' },
    { publisherID: 'host-1', trackID: 'arbitrary-video-id' }
  ]);

  assert.deepEqual(calls.slice(0, 2).map(call => call.track), ['audio', 'video']);
});

test('subscribeTracks rejects tracks absent from the member roster', async () => {
  const { client, calls } = newClient();
  client.getMembers = async () => ({ members: [] });
  await assert.rejects(
    client.subscribeTracks([{ publisherID: 'host-1', trackID: 'unknown-track' }]),
    error => error.code === 'INVALID_TRACK'
  );
  assert.equal(calls.length, 0);
});

test('switchLayer preserves every selected track and applies rendition only to video', async () => {
  const { client, peers, posts } = newClient();
  client._post = async (path, body) => {
    posts.push({ path, body });
    const videoKey = body.keys?.find(key => key.track_id === 'video-track') || body.key;
    return { answer: 'answer-sdp', layer: path === '/viewer' ? videoKey?.layer : undefined };
  };

  const tracks = [
    { publisherID: 'host-1', trackID: 'audio-track', kind: 'audio' },
    { publisherID: 'host-1', trackID: 'video-track', kind: 'video' }
  ];
  await client.subscribeTracks(tracks);

  assert.deepEqual(posts[0].body.keys, [
    { publisher_id: 'host-1', track_id: 'audio-track' },
    { publisher_id: 'host-1', track_id: 'video-track', layer: 'top' }
  ]);

  const result = await client.switchLayer('middle');

  assert.equal(peers.length, 2);
  assert.equal(peers[0].closed, true);
  assert.equal(posts[1].path, '/viewer/leave');
  assert.equal(posts[2].path, '/viewer');
  assert.deepEqual(posts[2].body.keys, [
    { publisher_id: 'host-1', track_id: 'audio-track' },
    { publisher_id: 'host-1', track_id: 'video-track', layer: 'middle' }
  ]);
  assert.equal(posts[2].body.switching, true);
  assert.equal(result.layer, 'middle');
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

test('sendPeerSignal uses authenticated room-scoped rendezvous', async () => {
  const posts = [];
  const { client } = newClient();
  client.hasRole = () => true;
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { accepted: body.signal_id };
  };

  const result = await client.sendPeerSignal('viewer-1', 'signal-123', 'offer', 'v=0\\r\\n');

  assert.equal(result.accepted, 'signal-123');
  assert.equal(posts[0].path, '/rooms/test-room/peer-signal');
  assert.deepEqual(posts[0].body, {
    token: 'test-token',
    to: 'viewer-1',
    signal_id: 'signal-123',
    kind: 'offer',
    sdp: 'v=0\\r\\n'
  });
});

test('sendPeerSignal rejects invalid targets and oversized SDP', async () => {
  const client = newClient().client;
  client.hasRole = () => true;
  await assert.rejects(client.sendPeerSignal('', 'signal-1', 'offer', 'v=0'), error => error.code === 'INVALID_SIGNAL');
  await assert.rejects(client.sendPeerSignal('viewer-1', 'signal-1', 'candidate', 'candidate'), error => error.code === 'INVALID_SIGNAL');
  await assert.rejects(client.sendPeerSignal('viewer-1', 'signal-1', 'offer', 'x'.repeat(48 * 1024 + 1)), error => error.code === 'INVALID_SIGNAL');
});

test('Hami Media HTTP requests abort at the configured request deadline', async () => {
  const { client } = newClient({
    requestTimeoutMs: 5,
    fetchImpl: (_url, init) => new Promise((_resolve, reject) => {
      assert.ok(init.signal, 'the request must receive an abort signal');
      init.signal.addEventListener('abort', () => {
        const error = new Error('aborted');
        error.name = 'AbortError';
        reject(error);
      }, { once: true });
    })
  });

  await assert.rejects(
    client._fetchWithTimeout('http://127.0.0.1:8080/slow', { method: 'GET' }),
    error => error && error.code === 'REQUEST_TIMEOUT'
  );
});

test('getRTCConfiguration uses token-provided TURN credentials when present', () => {
  const tokenPayload = Buffer.from(JSON.stringify({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1', exp: 9999999999,
    turn_url: 'turn:turn.example:3478', turn_username: 'user', turn_credential: 'credential'
  })).toString('base64url');
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: tokenPayload + '.signature',
    room: 'test-room'
  });
  const config = client.getRTCConfiguration();
  assert.equal(config.iceTransportPolicy, 'all');
  assert.deepEqual(config.iceServers, [{
    urls: 'turn:turn.example:3478',
    username: 'user',
    credential: 'credential'
  }]);
});

test('hasRole reads token roles without trusting caller-supplied flags', () => {
  const payload = Buffer.from(JSON.stringify({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1', exp: 9999999999
  })).toString('base64url');
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: payload + '.signature',
    room: 'test-room'
  });
  assert.equal(client.hasRole('subscribe'), true);
  assert.equal(client.hasRole('publish'), false);
  assert.equal(client.hasRole('admin'), false);
});

test('sendPeerSignal requires publish for offers and subscribe for answers', async () => {
  const payload = Buffer.from(JSON.stringify({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1', exp: 9999999999
  })).toString('base64url');
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: payload + '.signature',
    room: 'test-room'
  });
  client._post = async (path, body) => ({ accepted: body.signal_id });
  await assert.rejects(
    client.sendPeerSignal('publisher-1', 'offer-1', 'offer', 'v=0'),
    error => error.code === 'AUTH_ERROR'
  );
  const accepted = await client.sendPeerSignal('publisher-1', 'answer-1', 'answer', 'v=0');
  assert.deepEqual(accepted, { accepted: 'answer-1' });
});

test('relay role can offer directly without granting SFU publishing', async () => {
  const payload = Buffer.from(JSON.stringify({
    room: 'test-room', roles: ['relay', 'subscribe'], sub: 'relay-1', exp: 9999999999
  })).toString('base64url');
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: payload + '.signature',
    room: 'test-room'
  });
  client._post = async (path, body) => ({ accepted: body.signal_id });
  assert.equal(client.hasRole('publish'), false);
  assert.equal(client.hasRole('relay'), true);
  assert.deepEqual(await client.sendPeerSignal('viewer-1', 'relay-offer', 'offer', 'v=0'), { accepted: 'relay-offer' });
});

test('getPeers returns authenticated live peers and relay flags', async () => {
  let requestedURL = '';
  const token = signedToken({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  const payload = {
    self: 'viewer-1',
    peers: [{ id: 'relay-1', can_relay: true }, { id: 'viewer-1', can_relay: false }]
  };
  const { client } = newClient({
    token,
    fetchImpl: async url => {
      requestedURL = url;
      return { ok: true, status: 200, json: async () => payload };
    }
  });
  assert.deepEqual(await client.getPeers(), payload);
  assert.equal(requestedURL, `http://127.0.0.1:8080/rooms/test-room/peers?token=${token}`);
});

test('getPeers rejects invalid subscribe token', async () => {
  const token = signedToken({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  const { client } = newClient({ token, fetchImpl: async () => ({ ok: false, status: 401 }) });
  await assert.rejects(client.getPeers(), error => error.code === 'AUTH_ERROR');
});


test('publish waits for ICE gathering and sends the gathered local SDP', async () => {
  const peer = fakePeerConnection([], { gathering: true });
  const posts = [];
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: 'test-token',
    room: 'test-room',
    publisherID: 'publisher-1',
    pcFactory: () => peer
  });
  client._post = async (path, body) => {
    assert.equal(peer.iceGatheringState, 'complete');
    posts.push({ path, body });
    return { answer: 'answer-sdp' };
  };

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });

  assert.equal(posts[0].path, '/publisher');
  assert.match(posts[0].body.offer, /a=candidate:/);
  assert.doesNotMatch(posts[0].body.offer, /without-candidates/);
});

test('subscribe waits for ICE gathering and sends the gathered local SDP', async () => {
  const peer = fakePeerConnection([], { gathering: true });
  const posts = [];
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: 'test-token',
    room: 'test-room',
    viewerID: 'viewer-1',
    pcFactory: () => peer
  });
  client._post = async (path, body) => {
    assert.equal(peer.iceGatheringState, 'complete');
    posts.push({ path, body });
    return { answer: 'answer-sdp' };
  };

  await client.subscribe('publisher-1', 'video-1');

  assert.equal(posts[0].path, '/viewer');
  assert.equal(posts[0].body.key.layer, 'top');
  assert.match(posts[0].body.offer, /a=candidate:/);
});

test('leave removes the server-side viewer subscription by default', async () => {
  const { client, peers, posts } = newClient();
  await client.subscribe('publisher-1', 'video-1');
  await client.leave();

  assert.deepEqual(posts.map(call => call.path), ['/viewer', '/viewer/leave']);
  assert.equal(posts[1].body.viewer_id, 'viewer-1');
  assert.equal(posts[1].body.subscriber_id, 'viewer-1');
  assert.equal(peers[0].closed, true);
  assert.equal(client.getState(), 'left');
});

test('publisher reconnect preserves identity and local tracks after terminal ICE failure', async () => {
  const stream = { getTracks: () => [{ kind: 'video', id: 'camera-track', enabled: true }] };
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    publisherID: 'stable-publisher',
    token: 'stable-token'
  });
  client._reconnectDelay = async () => {};

  await client.publish(stream);
  const firstPeer = client.publishPC;
  firstPeer.setICEState('failed');
  await client._publisherReconnectPromise;

  assert.equal(peers.length, 2);
  assert.notEqual(client.publishPC, firstPeer);
  assert.equal(client.publisherID, 'stable-publisher');
  assert.equal(client.token, 'stable-token');
  assert.equal(client._localStream, stream);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  assert.equal(client.getState(), 'live');
  await client.leave();
});

test('viewer reconnect preserves selected tracks and subscriber identity after terminal failure', async () => {
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    viewerID: 'stable-viewer',
    subscriberID: 'stable-subscription',
    token: 'stable-token'
  });
  client._reconnectDelay = async () => {};
  const tracks = [
    { publisherID: 'publisher-1', trackID: 'video-runtime-id', kind: 'video' },
    { publisherID: 'publisher-1', trackID: 'audio-runtime-id', kind: 'audio' }
  ];

  await client.subscribeTracks(tracks);
  const firstPeer = client.pc;
  firstPeer.setICEState('closed');
  await client._viewerReconnectPromise;

  assert.equal(peers.length, 2);
  assert.notEqual(client.pc, firstPeer);
  assert.equal(client.viewerID, 'stable-viewer');
  assert.equal(client.subscriberID, 'stable-subscription');
  assert.deepEqual(posts.filter(call => call.path === '/viewer').map(call => call.body.keys), [
    [
      { publisher_id: 'publisher-1', track_id: 'video-runtime-id', layer: 'top' },
      { publisher_id: 'publisher-1', track_id: 'audio-runtime-id' }
    ],
    [
      { publisher_id: 'publisher-1', track_id: 'video-runtime-id', layer: 'top' },
      { publisher_id: 'publisher-1', track_id: 'audio-runtime-id' }
    ]
  ]);
  const viewerRequests = posts
    .map((call, index) => ({ path: call.path, index }))
    .filter(call => call.path === '/viewer');
  const releaseRequest = posts
    .map((call, index) => ({ path: call.path, index }))
    .find(call => call.path === '/viewer/leave');
  assert.ok(releaseRequest);
  assert.ok(releaseRequest.index < viewerRequests[1].index);
  assert.deepEqual(posts[releaseRequest.index].body, {
    room_id: 'test-room',
    viewer_id: 'stable-viewer',
    subscriber_id: 'stable-subscription',
    token: 'stable-token'
  });
  await client.leave();
});

test('publisher reconnect releases the old server endpoint before replacing the PeerConnection', async () => {
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    publisherID: 'stable-publisher',
    token: 'stable-token'
  });
  client._reconnectDelay = async () => {};

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;
  firstPeer.setICEState('failed');
  await client._publisherReconnectPromise;

  const publisherRequests = posts
    .map((call, index) => ({ path: call.path, body: call.body, index }))
    .filter(call => call.path === '/publisher');
  const releaseRequest = posts
    .map((call, index) => ({ path: call.path, body: call.body, index }))
    .find(call => call.path === '/publisher/leave');
  assert.equal(peers.length, 2);
  assert.ok(releaseRequest);
  assert.ok(releaseRequest.index < publisherRequests[1].index);
  assert.ok(publisherRequests[0].body.session_id, 'initial publisher registration must have a session ID');
  assert.equal(releaseRequest.body.session_id, publisherRequests[0].body.session_id);
  assert.deepEqual(releaseRequest.body, {
    room_id: 'test-room',
    publisher_id: 'stable-publisher',
    session_id: publisherRequests[0].body.session_id,
    token: 'stable-token'
  });
  await client.leave();
});

test('temporary disconnection waits for grace and cancels recovery when ICE reconnects', async () => {
  const { client, peers } = newClient({ autoReconnect: true });
  const timers = new Map();
  let nextTimerID = 0;
  client._setTimer = (callback, delayMs) => {
    const id = ++nextTimerID;
    timers.set(id, { callback, delayMs });
    return id;
  };
  client._clearTimer = id => timers.delete(id);

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const peer = client.publishPC;
  peer.setICEState('disconnected');
  assert.equal(timers.size, 1);
  assert.equal(Array.from(timers.values())[0].delayMs, 16000);

  peer.setICEState('connected');
  assert.equal(timers.size, 0);
  assert.equal(peers.length, 1);
  await client.leave();
});

test('persistent disconnection triggers publisher recovery after the grace timer', async () => {
  const { client, peers } = newClient({ autoReconnect: true });
  const timers = new Map();
  let nextTimerID = 0;
  client._setTimer = (callback, delayMs) => {
    const id = ++nextTimerID;
    timers.set(id, { callback, delayMs });
    return id;
  };
  client._clearTimer = id => timers.delete(id);
  client._reconnectDelay = async () => {};
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;
  firstPeer.setICEState('disconnected');
  const disconnectTimer = Array.from(timers.values())[0];

  assert.equal(disconnectTimer.delayMs, 16000);
  disconnectTimer.callback();
  await client._publisherReconnectPromise;

  assert.equal(peers.length, 2);
  assert.notEqual(client.publishPC, firstPeer);
  assert.equal(client.publishPC.iceConnectionState, 'new');
  await client.leave();
});

test('aggregate disconnection waits for grace while ICE remains connected', async () => {
  const { client, peers } = newClient({ autoReconnect: true });
  const timers = new Map();
  let nextTimerID = 0;
  client._setTimer = (callback, delayMs) => {
    const id = ++nextTimerID;
    timers.set(id, { callback, delayMs });
    return id;
  };
  client._clearTimer = id => timers.delete(id);

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const peer = client.publishPC;
  peer.setICEState('connected');
  peer.setConnectionState('connected');
  peer.setConnectionState('disconnected');

  assert.equal(timers.size, 1, 'aggregate disconnection must start the grace timer');
  assert.equal(Array.from(timers.values())[0].delayMs, 16000);

  // ICE recovery alone must not cancel grace while the aggregate peer state
  // remains disconnected.
  peer.setICEState('connected');
  assert.equal(timers.size, 1);
  peer.setConnectionState('connected');
  assert.equal(timers.size, 0, 'both peer state machines must recover to cancel grace');
  assert.equal(peers.length, 1);
  await client.leave();
});

test('persistent aggregate disconnection reconnects publisher after grace with connected ICE', async () => {
  const { client, peers, posts } = newClient({ autoReconnect: true });
  const timers = new Map();
  let nextTimerID = 0;
  client._setTimer = (callback, delayMs) => {
    const id = ++nextTimerID;
    timers.set(id, { callback, delayMs });
    return id;
  };
  client._clearTimer = id => timers.delete(id);
  client._reconnectDelay = async () => {};

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;
  firstPeer.setICEState('connected');
  firstPeer.setConnectionState('connected');
  firstPeer.setConnectionState('disconnected');
  const disconnectTimer = Array.from(timers.values())[0];

  assert.ok(disconnectTimer, 'aggregate disconnection must schedule recovery');
  assert.equal(disconnectTimer.delayMs, 16000);
  disconnectTimer.callback();
  await client._publisherReconnectPromise;

  assert.equal(peers.length, 2);
  assert.notEqual(client.publishPC, firstPeer);
  assert.equal(client.publisherID, 'publisher-1');
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  await client.leave();
});
test('explicit leave suppresses automatic reconnect after peer closure', async () => {
  const { client, peers } = newClient({ autoReconnect: true });
  client._reconnectDelay = async () => {};
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });

  await client.leave();

  assert.equal(client.getState(), 'left');
  assert.equal(peers.length, 1);
  assert.equal(client.publishPC, null);
});

test('media recovery re-arms active state if lifecycle cleanup cleared it', async () => {
  const { client, peers, posts } = newClient({
    autoReconnect: true
  });
  client._reconnectDelay = async () => {};
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;

  client._publisherActive = false;
  await client._recoverMediaPeer('publisher', firstPeer, client._publisherReconnectGeneration);

  assert.equal(client._publisherActive, true);
  assert.equal(peers.length, 2);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  await client.leave();
});

test('legacy one-track subscription reconnect survives unavailable roster metadata', async () => {
  const errors = [];
  const { client, peers, calls, posts } = newClient({
    autoReconnect: true,
    viewerID: 'stable-viewer',
    subscriberID: 'stable-subscriber',
    onError: error => errors.push(error)
  });
  client._reconnectDelay = async () => {};
  let memberLookups = 0;
  client.getMembers = async () => {
    memberLookups++;
    throw new Error('membership metadata unavailable');
  };
  try {
    await client.subscribe('stable-publisher', 'video-track', { layer: 'middle' });
    const original = client.pc;
    original.setICEState('failed');
    await client._viewerReconnectPromise;

    assert.equal(memberLookups, 1, 'the best-effort roster refresh must not turn into repeated lookups');
    assert.deepEqual(errors, []);
    assert.equal(peers.length, 2);
    assert.equal(original.closed, true);
    assert.equal(client.pc, peers[1]);
    assert.deepEqual(calls.map(call => call.track), ['video', 'audio', 'video', 'audio']);
    assert.deepEqual(posts.map(call => call.path), ['/viewer', '/viewer/leave', '/viewer']);
    assert.equal(posts[2].body.room_id, posts[0].body.room_id);
    assert.equal(posts[2].body.viewer_id, 'stable-viewer');
    assert.equal(posts[2].body.subscriber_id, 'stable-subscriber');
    assert.deepEqual(posts[2].body.key, posts[0].body.key);
    assert.equal(posts[2].body.key.layer, 'middle');
  } finally {
    await client.leave();
  }
});

test('duplicate terminal callbacks do not start concurrent reconnect attempts', async () => {
  const { client, peers, posts } = newClient({ autoReconnect: true });
  client._reconnectDelay = async () => {};
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;

  firstPeer.setICEState('failed');
  firstPeer.setICEState('closed');
  await client._publisherReconnectPromise;

  assert.equal(peers.length, 2);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  await client.leave();
});

test('stale publisher and viewer callbacks are ignored after peer replacement', async () => {
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    publisherID: 'stable-publisher',
    viewerID: 'stable-viewer',
    subscriberID: 'stable-subscriber'
  });
  client._reconnectDelay = async () => {};

  await client.publish({ getTracks: () => [{ kind: 'video', id: 'camera-track', enabled: true }] });
  await client.subscribeTracks([
    { publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }
  ]);
  const stalePublisher = client.publishPC;
  const staleViewer = client.pc;

  stalePublisher.setICEState('failed');
  await client._publisherReconnectPromise;
  staleViewer.setICEState('failed');
  await client._viewerReconnectPromise;

  const activePublisher = client.publishPC;
  const activeViewer = client.pc;
  assert.equal(peers.length, 4);
  stalePublisher.setICEState('failed');
  staleViewer.setICEState('closed');

  assert.equal(client.publishPC, activePublisher);
  assert.equal(client.pc, activeViewer);
  assert.equal(client.publisherID, 'stable-publisher');
  assert.equal(client.viewerID, 'stable-viewer');
  assert.equal(client.subscriberID, 'stable-subscriber');
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  assert.equal(posts.filter(call => call.path === '/viewer').length, 2);
  assert.equal(peers.length, 4);
  await client.leave();
});

test('viewer track callbacks ignore replaced peers and explicit leave', async () => {
  for (const legacy of [false, true]) {
    const received = [];
    const { client, peers } = newClient({
      autoReconnect: true,
      onTrack(track) { received.push(track.id); }
    });
    client._reconnectDelay = async () => {};
    if (legacy) await client.join();
    else await client.subscribeTracks([{ publisherID: 'host-1', trackID: 'video-1', kind: 'video' }]);

    const oldPeer = client.pc;
    oldPeer.setICEState('failed');
    await client._viewerReconnectPromise;
    const currentPeer = client.pc;
    assert.notEqual(currentPeer, oldPeer);
    assert.equal(peers.length, 2);
    const event = (peer, id) => ({ track: { id }, streams: [], transceiver: peer.transceivers[0] });
    oldPeer.ontrack(event(oldPeer, 'stale'));
    currentPeer.ontrack(event(currentPeer, 'current'));
    assert.deepEqual(received, ['current']);
    await client.leave();
    currentPeer.ontrack(event(currentPeer, 'after-leave'));
    assert.deepEqual(received, ['current']);
  }
});

test('publisher reconnect retries beyond the old bound while the server releases its grace slot', async () => {
  let reportedError;
  let publisherAttempts = 0;
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    onError: error => { reportedError = error; }
  });
  client._reconnectDelay = async () => {};
  client._post = async (path, body) => {
    posts.push({ path, body });
    if (path === '/publisher') {
      publisherAttempts++;
      if (publisherAttempts > 1 && publisherAttempts < 12) {
        throw Object.assign(new Error('publisher registration still locked'), { code: 'SERVER_ERROR' });
      }
    }
    return { answer: 'answer-sdp' };
  };

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  client.publishPC.setICEState('failed');
  await client._publisherReconnectPromise;

  assert.equal(reportedError, undefined);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 12);
  assert.equal(peers.length, 12);
  assert.equal(client.getState(), 'live');
  await client.leave();
});

test('leave cancels a pending retry and prevents later signaling', async () => {
  const { client, posts } = newClient({ autoReconnect: true });
  const scheduledTimers = new Map();
  let nextTimerID = 0;
  let delayCancelled = false;
  client._setTimer = (callback, delayMs) => {
    const id = ++nextTimerID;
    scheduledTimers.set(id, { callback, delayMs });
    return id;
  };
  client._clearTimer = id => {
    if (scheduledTimers.has(id)) delayCancelled = true;
    scheduledTimers.delete(id);
  };
  let notifyDelayStarted;
  const delayStarted = new Promise(resolve => { notifyDelayStarted = resolve; });
  const reconnectDelay = client._reconnectDelay.bind(client);
  client._reconnectDelay = (kind, attempt) => {
    const delay = reconnectDelay(kind, attempt);
    notifyDelayStarted();
    return delay;
  };
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  client._post = async (path, body) => {
    posts.push({ path, body });
    if (path === '/publisher') throw Object.assign(new Error('temporarily unavailable'), { code: 'SERVER_ERROR' });
    return { answer: 'answer-sdp' };
  };
  client.publishPC.setICEState('failed');
  await delayStarted;

  await client.leave();
  await client._publisherReconnectPromise;

  assert.equal(client.getState(), 'left');
  assert.equal(delayCancelled, true);
  assert.equal(scheduledTimers.size, 0);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
});

test('bounded publisher retry exhaustion reports terminal error and stops', async () => {
  let reportedError;
  let publisherAttempts = 0;
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    onError: error => { reportedError = error; }
  });
  client._reconnectDelay = async () => {};
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  client._post = async (path, body) => {
    posts.push({ path, body });
    if (path === '/publisher') {
      publisherAttempts++;
      throw Object.assign(new Error('publisher unavailable'), { code: 'SERVER_ERROR' });
    }
    return { answer: 'answer-sdp' };
  };

  client.publishPC.setICEState('failed');
  await client._publisherReconnectPromise;

  assert.equal(publisherAttempts, 12);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 13);
  assert.equal(peers.length, 13);
  assert.equal(client._publisherActive, false);
  assert.equal(reportedError.code, 'SERVER_ERROR');

  await client.leave();
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(posts.filter(call => call.path === '/publisher').length, 13);
  assert.equal(peers.length, 13);
});

test('reconnect stops on authentication failure and reports the terminal error', async () => {
  let reportedError;
  const { client, posts } = newClient({
    autoReconnect: true,
    onError: error => { reportedError = error; }
  });
  client._reconnectDelay = async () => {};
  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  client._post = async (path, body) => {
    posts.push({ path, body });
    if (path === '/publisher') throw Object.assign(new Error('expired token'), { code: 'AUTH_ERROR' });
    return { answer: 'answer-sdp' };
  };
  client.publishPC.setICEState('failed');
  await client._publisherReconnectPromise;

  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  assert.equal(reportedError.code, 'AUTH_ERROR');
  assert.equal(client._publisherActive, false);
  await client.leave();
});

test('expired publisher token is refreshed before initial signaling', async () => {
  const expiredToken = signedToken({
    room: 'test-room', roles: ['publish', 'subscribe'], sub: 'publisher-1', exp: 1
  });
  const freshToken = signedToken({
    room: 'test-room', roles: ['publish', 'subscribe'], sub: 'publisher-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  const requests = [];
  let refreshCalls = 0;
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: expiredToken,
    room: 'test-room',
    publisherID: 'publisher-1',
    autoReconnect: true,
    tokenProvider: async context => {
      refreshCalls++;
      assert.deepEqual(context, {
        room: 'test-room',
        subject: 'publisher-1',
        role: 'publish',
        reason: 'expired'
      });
      return freshToken;
    },
    fetchImpl: async (url, options) => {
      const body = JSON.parse(options.body);
      requests.push({ url, body });
      return { ok: true, status: 200, json: async () => ({ answer: 'answer-sdp' }) };
    },
    pcFactory: () => fakePeerConnection([])
  });

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });

  assert.equal(refreshCalls, 1);
  assert.equal(client.token, freshToken);
  assert.equal(requests[0].body.token, freshToken);
  await client.leave();
});

test('publisher reconnect refreshes an expired token before rejoining', async () => {
  const initialToken = signedToken({
    room: 'test-room', roles: ['publish', 'subscribe'], sub: 'publisher-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  const freshToken = signedToken({
    room: 'test-room', roles: ['publish', 'subscribe'], sub: 'publisher-1',
    exp: Math.floor(Date.now() / 1000) + 7200
  });
  const requests = [];
  let refreshCalls = 0;
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: initialToken,
    room: 'test-room',
    publisherID: 'publisher-1',
    autoReconnect: true,
    tokenProvider: async context => {
      refreshCalls++;
      assert.equal(context.reason, 'unauthorized');
      return freshToken;
    },
    fetchImpl: async (url, options) => {
      const body = JSON.parse(options.body);
      requests.push({ url, body });
      if (body.token === initialToken && url.endsWith('/publisher')) {
        return { ok: false, status: 401, json: async () => ({ error: 'expired' }) };
      }
      return { ok: true, status: 200, json: async () => ({ answer: 'answer-sdp' }) };
    },
    pcFactory: () => fakePeerConnection([])
  });
  client._reconnectDelay = async () => {};

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;
  firstPeer.setICEState('failed');
  await client._publisherReconnectPromise;

  assert.equal(refreshCalls, 1);
  assert.equal(client.token, freshToken);
  assert.equal(requests.filter(request => request.url.endsWith('/publisher')).length, 3);
  assert.equal(requests.filter(request => request.url.endsWith('/publisher')).at(-1).body.token, freshToken);
  assert.notEqual(client.publishPC, firstPeer);
  await client.leave();
});

test('viewer reconnect refreshes an expired token before rejoining', async () => {
  const initialToken = signedToken({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  const freshToken = signedToken({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1',
    exp: Math.floor(Date.now() / 1000) + 7200
  });
  const requests = [];
  let refreshCalls = 0;
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: initialToken,
    room: 'test-room',
    viewerID: 'viewer-1',
    subscriberID: 'subscription-1',
    autoReconnect: true,
    tokenProvider: async context => {
      refreshCalls++;
      assert.deepEqual(context, {
        room: 'test-room',
        subject: 'viewer-1',
        role: 'subscribe',
        reason: 'unauthorized'
      });
      return freshToken;
    },
    fetchImpl: async (url, options) => {
      const body = JSON.parse(options.body);
      requests.push({ url, body });
      if (body.token === initialToken && url.endsWith('/viewer')) {
        return { ok: false, status: 401, json: async () => ({ error: 'expired' }) };
      }
      return { ok: true, status: 200, json: async () => ({ answer: 'answer-sdp' }) };
    },
    pcFactory: () => fakePeerConnection([])
  });
  client._reconnectDelay = async () => {};

  await client.subscribeTracks([
    { publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }
  ]);
  const firstPeer = client.pc;
  firstPeer.setICEState('failed');
  await client._viewerReconnectPromise;

  assert.equal(refreshCalls, 1);
  assert.equal(client.token, freshToken);
  assert.equal(requests.filter(request => request.url.endsWith('/viewer')).length, 3);
  assert.equal(requests.filter(request => request.url.endsWith('/viewer')).at(-1).body.token, freshToken);
  assert.notEqual(client.pc, firstPeer);
  await client.leave();
});

test('token provider rejects mismatched room, subject, role, or expiry', async () => {
  const invalidTokens = [
    signedToken({ room: 'other-room', roles: ['publish'], sub: 'publisher-1', exp: 9999999999 }),
    signedToken({ room: 'test-room', roles: ['publish'], sub: 'other-subject', exp: 9999999999 }),
    signedToken({ room: 'test-room', roles: ['subscribe'], sub: 'publisher-1', exp: 9999999999 }),
    signedToken({ room: 'test-room', roles: ['publish'], sub: 'publisher-1', exp: 1 })
  ];
  for (const token of invalidTokens) {
    const client = new HamiClient({
      serverUrl: 'http://127.0.0.1:8080',
      token: 'expired',
      room: 'test-room',
      publisherID: 'publisher-1',
      tokenProvider: async () => token,
      fetchImpl: async () => {
        throw new Error('network request should not be sent');
      },
      pcFactory: () => fakePeerConnection([])
    });
    await assert.rejects(
      client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] }),
      error => error.code === 'AUTH_ERROR'
    );
  }
});

test('concurrent token refreshes share one provider result', async () => {
  const expiredToken = signedToken({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1', exp: 1
  });
  const freshToken = signedToken({
    room: 'test-room', roles: ['subscribe'], sub: 'viewer-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  let resolveProvider;
  let refreshCalls = 0;
  const providerResult = new Promise(resolve => { resolveProvider = resolve; });
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: expiredToken,
    room: 'test-room',
    viewerID: 'viewer-1',
    tokenProvider: async () => {
      refreshCalls++;
      return providerResult;
    },
    fetchImpl: async (url, options) => {
      const body = JSON.parse(options.body);
      return { ok: true, status: 200, json: async () => ({ answer: 'answer-sdp', ...body }) };
    },
    pcFactory: () => fakePeerConnection([])
  });

  const publishPromise = client._ensureToken('subscribe', 'viewer-1', 'expired');
  const viewerPromise = client._ensureToken('subscribe', 'viewer-1', 'expired');
  resolveProvider(freshToken);
  const [publishToken, viewerToken] = await Promise.all([publishPromise, viewerPromise]);

  assert.equal(refreshCalls, 1);
  assert.equal(publishToken, freshToken);
  assert.equal(viewerToken, freshToken);
});

test('publish and subscribe reject missing signed-token identities before negotiation', async () => {
  const noPublisher = newClient({ publisherID: '' }).client;
  await assert.rejects(
    noPublisher.publish({ getTracks: () => [{ kind: 'video' }] }),
    error => error.code === 'INVALID_CONFIG'
  );

  const noViewer = newClient({ viewerID: '' }).client;
  await assert.rejects(
    noViewer.subscribe('publisher-1', 'video-1'),
    error => error.code === 'INVALID_CONFIG'
  );
});

test('package exposes the browser client through CommonJS and ESM imports', async () => {
  assert.equal(require('../..'), HamiClient);
  const esm = await import('./index.mjs');
  assert.equal(esm.default, HamiClient);
  assert.equal(esm.HamiClient, HamiClient);
  assert.equal(HamiClient.VERSION, '0.5.0');
});


test('switchLayer preserves active SSE event stream reconnection', async () => {
  const sources = [];
  const token = signedToken({
    room: 'test-room',
    roles: ['subscribe'],
    sub: 'viewer-1',
    exp: Math.floor(Date.now() / 1000) + 3600
  });
  const { client } = newClient({
    token,
    autoReconnect: true,
    eventSourceFactory: url => {
      const source = {
        url,
        listeners: {},
        closed: false,
        addEventListener(type, fn) {
          this.listeners[type] = fn;
        },
        close() {
          this.closed = true;
        }
      };
      sources.push(source);
      return source;
    }
  });
  client._setTimer = (fn) => {
    fn();
    return 1;
  };
  client._clearTimer = () => {};

  client.connectEvents();
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(sources.length, 1);

  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }], { layer: 'top' });
  await client.switchLayer('base');

  sources[0].onerror();
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(sources.length, 2, 'event stream must reconnect after switchLayer');
  await client.leave();
});

test('shareScreen and stopScreenShare stop screen tracks and guard onended after leave', async () => {
  const originalNavigatorDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  let screenStopCount = 0;
  let replacedTracks = [];
  const cameraTrack = { id: 'cam-1', kind: 'video', enabled: true, stop() {} };
  const screenTrack = {
    id: 'scr-1',
    kind: 'video',
    enabled: true,
    onended: null,
    stop() {
      screenStopCount++;
    }
  };
  const screenStream = {
    getTracks: () => [screenTrack],
    getVideoTracks: () => [screenTrack]
  };
  const sender = {
    track: cameraTrack,
    async replaceTrack(next) {
      replacedTracks.push(next);
      this.track = next;
    }
  };

  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    writable: true,
    value: {
      mediaDevices: {
        async getUserMedia() { return { getTracks: () => [] }; },
        async getDisplayMedia() {
          return screenStream;
        }
      }
    }
  });

  try {
    const client = new HamiClient({
      serverUrl: 'http://localhost:8080',
      token: 'tok',
      room: 'test-room',
      fetch: async () => ({ ok: true, json: async () => ({}) })
    });
    client._post = async () => ({});
    client._cameraTrack = cameraTrack;
    client._videoMuted = true;
    client.publishPC = {
      getSenders: () => [sender],
      close() {}
    };

    await client.shareScreen();
    assert.equal(screenTrack.enabled, false, 'screen track inherits muted state');
    assert.equal(replacedTracks[0], screenTrack);

    await client.stopScreenShare();
    assert.equal(screenStopCount, 1, 'stopScreenShare must stop screen track');
    assert.equal(replacedTracks[1], cameraTrack);
    assert.equal(cameraTrack.enabled, false, 'camera track preserves muted state');

    await client.shareScreen();
    const onEndedHandler = screenTrack.onended;
    assert.equal(typeof onEndedHandler, 'function');
    await client.leave();
    assert.equal(screenStopCount, 2, 'leave must stop active screen track');
    assert.equal(screenTrack.onended, null, 'leave must detach onended handler');

    // Firing a cached onended callback after leave must not call replaceTrack on closed/cleared publishPC.
    const countBeforeEnded = replacedTracks.length;
    onEndedHandler();
    assert.equal(replacedTracks.length, countBeforeEnded, 'onended after leave must not replaceTrack');
  } finally {
    if (originalNavigatorDesc) Object.defineProperty(globalThis, 'navigator', originalNavigatorDesc);
    else delete globalThis.navigator;
  }
});

test('stopPublishing stops active screen share tracks', async () => {
  const originalNavigatorDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  let screenStopCount = 0;
  const cameraTrack = { id: 'cam-2', kind: 'video', enabled: true, stop() {} };
  const screenTrack = {
    id: 'scr-2',
    kind: 'video',
    enabled: true,
    onended: null,
    stop() {
      screenStopCount++;
    }
  };
  const sender = {
    track: cameraTrack,
    async replaceTrack(next) {
      this.track = next;
    }
  };

  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    writable: true,
    value: {
      mediaDevices: {
        async getUserMedia() { return { getTracks: () => [] }; },
        async getDisplayMedia() {
          return {
            getTracks: () => [screenTrack],
            getVideoTracks: () => [screenTrack]
          };
        }
      }
    }
  });

  try {
    const client = new HamiClient({
      serverUrl: 'http://localhost:8080',
      token: 'tok',
      room: 'test-room',
      fetch: async () => ({ ok: true, json: async () => ({}) })
    });
    client._post = async () => ({});
    client._cameraTrack = cameraTrack;
    client._publisherActive = true;
    client.publisherID = 'pub-1';
    client.publishPC = {
      getSenders: () => [sender],
      close() {}
    };

    await client.shareScreen();
    await client.stopPublishing();
    assert.equal(screenStopCount, 1, 'stopPublishing must stop active screen track');
    await client.leave();
  } finally {
    if (originalNavigatorDesc) Object.defineProperty(globalThis, 'navigator', originalNavigatorDesc);
    else delete globalThis.navigator;
  }
});


test('terminal connectionState failure triggers reconnect even when iceConnectionState stays disconnected', async () => {
  const { client, peers, posts } = newClient({
    autoReconnect: true,
    publisherID: 'stable-publisher',
    token: 'stable-token'
  });
  client._reconnectDelay = async () => {};
  client._setTimer = () => 999; // keep disconnected grace timer pending
  client._clearTimer = () => {};

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const firstPeer = client.publishPC;
  firstPeer.iceConnectionState = 'disconnected';
  firstPeer.connectionState = 'disconnected';
  if (typeof firstPeer.oniceconnectionstatechange === 'function') firstPeer.oniceconnectionstatechange();
  assert.equal(peers.length, 1);

  // Simulate Chromium where aggregate connectionState transitions to 'failed'
  // while iceConnectionState remains 'disconnected'.
  firstPeer.connectionState = 'failed';
  if (typeof firstPeer.onconnectionstatechange === 'function') firstPeer.onconnectionstatechange();
  await client._publisherReconnectPromise;

  assert.equal(peers.length, 2, 'HamiClient must reconnect when connectionState becomes failed');
  assert.notEqual(client.publishPC, firstPeer);
  assert.equal(posts.filter(call => call.path === '/publisher').length, 2);
  await client.leave();
});

test('pcFactory observes ICE and aggregate state independently without starting recovery', async () => {
  const observations = [];
  const eventOrder = [];
  const calls = [];
  const peers = [];
  const posts = [];
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:8080',
    token: 'test-token',
    room: 'test-room',
    publisherID: 'publisher-1',
    autoReconnect: true,
    pcFactory(configuration) {
      assert.ok(configuration && typeof configuration === 'object');
      const peer = fakePeerConnection(calls, { blocked: true });
      peer.addEventListener('iceconnectionstatechange', () => {
        observations.push({ stateMachine: 'iceConnectionState', state: peer.iceConnectionState });
        eventOrder.push('observer:ice:' + peer.iceConnectionState);
      });
      peer.addEventListener('connectionstatechange', () => {
        observations.push({ stateMachine: 'connectionState', state: peer.connectionState });
        eventOrder.push('observer:aggregate:' + peer.connectionState);
      });
      peers.push(peer);
      return peer;
    }
  });
  client._post = async (path, body) => {
    posts.push({ path, body });
    return { answer: 'answer-sdp' };
  };
  const originalHandleState = client._handleMediaPeerState;
  client._handleMediaPeerState = function (kind, peer, state) {
    eventOrder.push('hami:' + state);
    return originalHandleState.call(this, kind, peer, state);
  };
  let recoveryStarts = 0;
  const originalBeginReconnect = client._beginMediaReconnect;
  client._beginMediaReconnect = function (...args) {
    recoveryStarts++;
    return originalBeginReconnect.apply(this, args);
  };

  await client.publish({ getTracks: () => [{ kind: 'video', enabled: true }] });
  const peer = peers[0];
  peer.setICEState('checking');
  peer.setConnectionState('connecting');
  peer.setICEState('connected');
  peer.setConnectionState('connected');

  assert.deepEqual(observations, [
    { stateMachine: 'iceConnectionState', state: 'checking' },
    { stateMachine: 'connectionState', state: 'connecting' },
    { stateMachine: 'iceConnectionState', state: 'connected' },
    { stateMachine: 'connectionState', state: 'connected' }
  ]);
  assert.deepEqual(eventOrder, [
    'observer:ice:checking',
    'hami:checking',
    'observer:aggregate:connecting',
    'observer:ice:connected',
    'hami:connected',
    'observer:aggregate:connected'
  ]);
  assert.equal(recoveryStarts, 0);
  assert.deepEqual(posts.map(call => call.path), ['/publisher']);

  await client.leave();
});

test('event stream keeps reconnecting after more drops than the consecutive-failure limit', async () => {
  const sources = [];
  const errors = [];
  const { client } = newClient({
    autoReconnect: true,
    onError: error => errors.push(error.code),
    eventSourceFactory: () => {
      const source = { addEventListener() {}, close() {} };
      sources.push(source);
      return source;
    }
  });
  client._setTimer = callback => { setImmediate(callback); return 1; };
  client._clearTimer = () => {};
  client._ensureToken = async () => {};
  client.getMembers = async () => ({ members: [] });
  const settle = () => new Promise(resolve => setTimeout(resolve, 5));

  client.connectEvents('test-room');
  await settle();
  for (let drop = 1; drop <= 15; drop++) {
    sources.at(-1).onopen();
    await settle();
    sources.at(-1).onerror();
    await settle();
    assert.equal(sources.length, drop + 1, `stream must reopen after healthy drop ${drop}`);
  }
  assert.equal(errors.includes('RECONNECT_FAILED'), false);
  await client.leave();
});

test('event stream still gives up when it opens but can never rehydrate members', async () => {
  let opened = 0;
  const { client } = newClient({
    autoReconnect: true,
    onError() {},
    eventSourceFactory: () => {
      opened++;
      const source = { addEventListener() {}, close() {} };
      setImmediate(() => source.onopen());
      return source;
    }
  });
  client._setTimer = callback => { setImmediate(callback); return 1; };
  client._clearTimer = () => {};
  client._ensureToken = async () => {};
  client.getMembers = async () => { throw new Error('members unavailable'); };

  client.connectEvents('test-room');
  await new Promise(resolve => setTimeout(resolve, 200));
  await client.leave();
  assert.equal(opened, 13, 'initial open plus twelve bounded retries');
});

test('legacy subscribe() resubscribes to the new track after its publisher rejoins', async () => {
  const { client } = newClient();
  const requests = [];
  client._post = async (path, body) => {
    requests.push({ path, body });
    return { answer: 'answer' };
  };
  client.getMembers = async () => ({
    members: [{ id: 'publisher-1', tracks: [
      { id: 'audio-new', kind: 'audio' }, { id: 'video-new', kind: 'video' }
    ] }]
  });

  await client.subscribe('publisher-1', 'video-old');
  await client._resubscribeAfterRejoin('publisher-1');

  const views = requests.filter(request => request.path === '/viewer');
  assert.equal(views.length, 2, 'viewer must renegotiate after the publisher rejoins');
  assert.equal(views[1].body.key.track_id, 'video-new');
  assert.equal(client._subscriptionUsesLegacyTransceivers, true);
});

test('rejoin keeps every watched track instead of collapsing same-kind tracks or losing late audio', async () => {
  const { client } = newClient();
  const requests = [];
  client._post = async (path, body) => {
    requests.push({ path, body });
    return { answer: 'answer' };
  };
  const video = [{ id: 'camera', kind: 'video' }, { id: 'screen', kind: 'video' }];
  let polls = 0;
  client.getMembers = async () => ({
    members: [{ id: 'publisher-1', tracks: ++polls === 1 ? video : [...video, { id: 'mic', kind: 'audio' }] }]
  });

  await client.subscribeTracks([
    { publisherID: 'publisher-1', trackID: 'screen', kind: 'video' },
    { publisherID: 'publisher-1', trackID: 'camera-old', kind: 'video' },
    { publisherID: 'publisher-1', trackID: 'mic', kind: 'audio' }
  ]);
  await client._resubscribeAfterRejoin('publisher-1');

  const views = requests.filter(request => request.path === '/viewer');
  assert.deepEqual(views.at(-1).body.keys.map(key => key.track_id), ['screen', 'camera', 'mic']);
});

test('publisher reconnect keeps sending the shared screen and returns to the replaced camera', async () => {
  const original = { id: 'camera', kind: 'video', enabled: true };
  const filtered = { id: 'filtered', kind: 'video', enabled: true };
  const screen = { id: 'screen', kind: 'video', enabled: true, stop() {} };
  const peers = [];
  const { client } = newClient({
    autoReconnect: true,
    pcFactory: () => {
      const senders = [];
      const peer = {
        iceGatheringState: 'complete',
        addTransceiver(track) {
          const sender = { track, async replaceTrack(next) { this.track = next; } };
          senders.push(sender);
          return { sender };
        },
        getSenders: () => senders,
        async createOffer() { return { type: 'offer', sdp: 'offer' }; },
        async setLocalDescription(description) { this.localDescription = description; },
        async setRemoteDescription() {},
        close() {}
      };
      peers.push(peer);
      return peer;
    }
  });
  client._post = async () => ({ answer: 'answer' });
  const navigatorDescriptor = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    value: { mediaDevices: { getDisplayMedia: async () => ({
      getTracks: () => [screen], getVideoTracks: () => [screen]
    }) } }
  });
  try {
    await client.publish({ getTracks: () => [original] });
    await client.replaceVideoTrack(filtered);
    await client.shareScreen();

    client._beginMediaReconnect('publisher', peers[0]);
    await client._publisherReconnectPromise;

    assert.equal(peers.length, 2);
    assert.equal(peers[1].getSenders()[0].track, screen, 'viewers must keep seeing the screen');
    await client.stopScreenShare();
    assert.equal(peers[1].getSenders()[0].track, filtered, 'the replaced camera must be restored');
  } finally {
    Object.defineProperty(globalThis, 'navigator', navigatorDescriptor);
  }
});

test('failed switchLayer leave keeps the live subscription eligible for reconnect', async () => {
  const { client } = newClient({ autoReconnect: true });
  client._post = async () => ({ answer: 'answer', layer: 'top' });
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  const peer = client.pc;
  client._post = async () => { throw new Error('network down'); };

  await assert.rejects(() => client.switchLayer('base'), /network down/);

  assert.equal(client.pc, peer);
  assert.equal(client._viewerActive, true);
});

// Lifecycle regressions. fakeServer answers like serve: /viewer is refused when
// any requested track is missing.
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

function memberToken(subject, roles, ttl = 3600) {
  return signedToken({ room: 'test-room', sub: subject, roles, exp: Math.floor(Date.now() / 1000) + ttl, nonce: Math.random() });
}

function fakeServer(live) {
  const requests = [];
  const answer = (status, body) => ({ ok: status < 400, status, json: async () => body });
  return {
    live,
    requests,
    count: path => requests.filter(request => request.path === path).length,
    async fetchImpl(url, init) {
      const path = new URL(url).pathname;
      const body = init && init.body ? JSON.parse(init.body) : null;
      requests.push({ path, body });
      if (path.endsWith('/members')) {
        return answer(200, { members: Object.keys(live).map(id => ({
          id, tracks: live[id].map(track => ({ id: track, kind: track.startsWith('audio') ? 'audio' : 'video' }))
        })) });
      }
      if (path === '/viewer') {
        const keys = body.keys || [body.key];
        const missing = keys.some(key => !(live[key.publisher_id] || []).includes(key.track_id));
        return missing ? answer(404, { error: 'track is not available' }) : answer(200, { answer: 'answer-sdp', layer: 'top' });
      }
      return answer(200, { answer: 'answer-sdp', left: true });
    }
  };
}

function lifecycleClient(server, options = {}) {
  const peers = [];
  const errors = [];
  const client = new HamiClient({
    serverUrl: 'http://127.0.0.1:1',
    token: memberToken('member', ['publish', 'subscribe']),
    room: 'test-room',
    publisherID: 'member',
    viewerID: 'member',
    autoReconnect: true,
    fetchImpl: server.fetchImpl,
    onError: error => errors.push(error.code),
    pcFactory() {
      const senders = [];
      const peer = fakePeerConnection([]);
      peer.addTransceiver = track => {
        const sender = { track: typeof track === 'string' ? null : track, async replaceTrack(next) { sender.track = next; } };
        senders.push(sender);
        return { mid: String(senders.length), sender };
      };
      peer.getSenders = () => senders;
      // Like Chromium: close() reports nothing, and an operation that it
      // interrupts never settles.
      for (const name of ['createOffer', 'setLocalDescription', 'setRemoteDescription']) {
        const operation = peer[name];
        peer[name] = async (...args) => {
          if (peer.closed) throw new Error('InvalidStateError');
          const result = await operation(...args);
          await sleep(options.operationMs || 0);
          return peer.closed ? new Promise(() => {}) : result;
        };
      }
      peer.close = () => { peer.closed = true; };
      peers.push(peer);
      return peer;
    },
    ...options
  });
  client._setTimer = (callback, ms) => setTimeout(callback, Math.min(ms, 1));
  return { client, peers, errors };
}

function fakeEventSources() {
  const sources = [];
  return {
    sources,
    factory() {
      const listeners = {};
      const source = {
        readyState: 0,
        addEventListener(name, handler) { listeners[name] = handler; },
        close() { source.readyState = 2; },
        open() { source.readyState = 1; source.onopen(); },
        emit(name, data) { listeners[name]({ data: JSON.stringify(data) }); }
      };
      sources.push(source);
      return source;
    }
  };
}

const twoHosts = [
  { publisherID: 'A', trackID: 'video-A', kind: 'video' },
  { publisherID: 'B', trackID: 'video-B', kind: 'video' }
];
const mediaTrack = (id, kind = 'video') => ({ id, kind, enabled: true, stopped: false, stop() { this.stopped = true; } });
const mediaStream = (...tracks) => ({ getTracks: () => tracks, getVideoTracks: () => tracks.filter(track => track.kind === 'video') });
const watched = client => client._subscriptionTracks.map(track => track.trackID);

test('viewer recovery keeps the live host when another host has left', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client, peers, errors } = lifecycleClient(server);
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  peers[0].setICEState('failed');
  await sleep(100);
  assert.equal(client.getState(), 'watching');
  assert.deepEqual(watched(client), ['video-A']);
  assert.deepEqual(errors, []);
  await client.leave();
});

test('viewer recovery uses the new track IDs of a host that rejoined', async () => {
  const server = fakeServer({ A: ['video-A'] });
  const { client, peers } = lifecycleClient(server);
  await client.subscribeTracks([twoHosts[0]]);
  server.live.A = ['video-A2'];
  peers[0].setICEState('failed');
  await sleep(100);
  assert.equal(client.getState(), 'watching');
  assert.deepEqual(watched(client), ['video-A2']);
});

test('hosts that return at different times after a server restart are all restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const events = fakeEventSources();
  const { client, peers, errors } = lifecycleClient(server, { eventSourceFactory: events.factory });
  client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  peers[0].setICEState('failed');
  await sleep(50);
  assert.deepEqual(watched(client), ['video-A']);
  server.live.B = ['video-B2'];
  events.sources[0].emit('publisher-joined', { id: 'B' });
  await sleep(50);
  assert.deepEqual(watched(client).sort(), ['video-A', 'video-B2']);
  assert.deepEqual(errors, []);
  await client.leave();
});

test('two hosts that rejoin together are both restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const events = fakeEventSources();
  const { client, errors } = lifecycleClient(server, { eventSourceFactory: events.factory });
  client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  server.live.A = ['video-A2'];
  events.sources[0].emit('publisher-joined', { id: 'A' });
  server.live.B = ['video-B2'];
  events.sources[0].emit('publisher-joined', { id: 'B' });
  await sleep(100);
  assert.deepEqual(watched(client).sort(), ['video-A2', 'video-B2']);
  assert.deepEqual(errors, []);
  await client.leave();
});

test('a host rejoining after another left does not end the viewer', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client } = lifecycleClient(server);
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  server.live.A = ['video-A2'];
  client._resubscribeAfterRejoin('A');
  await sleep(50);
  assert.equal(client.getState(), 'watching');
  assert.deepEqual(watched(client), ['video-A2']);
  await client.leave();
});

test('a host joining during viewer recovery does not start a second one', async () => {
  const server = fakeServer({ A: ['video-A'] });
  const events = fakeEventSources();
  const { client, peers, errors } = lifecycleClient(server, {
    eventSourceFactory: events.factory,
    fetchImpl: async (url, init) => {
      const response = await server.fetchImpl(url, init);
      if (url.endsWith('/viewer')) await sleep(10);
      return response;
    }
  });
  client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await client.subscribeTracks([twoHosts[0]]);
  peers[0].setICEState('failed');
  await sleep(5);
  events.sources[0].emit('publisher-joined', { id: 'A' });
  await sleep(100);
  assert.deepEqual(errors, []);
  assert.equal(client.getState(), 'watching');
  assert.equal(peers.filter(peer => !peer.closed).length, 1);
  await client.leave();
});

test('switchLayer still works after one watched host has left', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client, peers } = lifecycleClient(server);
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  await client.switchLayer('base');
  assert.deepEqual(watched(client), ['video-A']);
  delete server.live.A;
  client.layer = 'top';
  await assert.rejects(client.switchLayer('base'), { code: 'TRACK_UNAVAILABLE' });
  assert.equal(peers.at(-1).closed, false, 'the connection must stay when no track can replace it');
});

test('reconnection survives a token provider that fails once', async () => {
  const server = fakeServer({});
  let online = false;
  const { client, peers } = lifecycleClient(server, {
    tokenProvider: async () => {
      if (!online) throw new TypeError('Failed to fetch');
      return memberToken('member', ['publish', 'subscribe']);
    }
  });
  await client.publish(mediaStream(mediaTrack('camera')));
  client.token = memberToken('member', ['publish'], -5);
  peers[0].setICEState('failed');
  await sleep(3);
  online = true;
  await sleep(100);
  assert.equal(client.getState(), 'live');
});

test('a token provider that never answers cannot block forever', async () => {
  const { client } = lifecycleClient(fakeServer({}), { requestTimeoutMs: 20, tokenProvider: () => new Promise(() => {}) });
  client.token = memberToken('member', ['publish'], -5);
  await assert.rejects(client.publish(mediaStream(mediaTrack('camera'))), { code: 'AUTH_ERROR' });
});

test('concurrent refreshes for different roles each get a usable token', async () => {
  const { client } = lifecycleClient(fakeServer({}), {
    tokenProvider: async ({ role }) => { await sleep(3); return memberToken('member', [role]); }
  });
  client.token = memberToken('member', ['publish'], -5);
  const tokens = await Promise.all([client._ensureToken('publish', 'member'), client._ensureToken('subscribe', 'member')]);
  assert.equal(tokens.length, 2);
});

test('leave and stopPublishing stop media before the server answers', async () => {
  for (const method of ['leave', 'stopPublishing']) {
    const server = fakeServer({});
    let answering = true;
    const { client, peers } = lifecycleClient(server, {
      requestTimeoutMs: 40,
      fetchImpl: (url, init) => answering ? server.fetchImpl(url, init) : new Promise((_, reject) => {
        init.signal.addEventListener('abort', () => reject(new Error('aborted')));
      })
    });
    await client.publish(mediaStream(mediaTrack('camera')));
    answering = false;
    const finished = client[method]().catch(() => {});
    assert.equal(peers[0].closed, true, method + ' must close media at once');
    await finished;
    assert.equal(client.publishPC, null);
  }
});

test('leaving during ICE gathering sends no join request', async () => {
  const server = fakeServer({});
  const { client } = lifecycleClient(server, {
    pcFactory: () => {
      const peer = fakePeerConnection([], { gathering: true });
      return peer;
    }
  });
  const publishing = client.publish(mediaStream(mediaTrack('camera')));
  const left = client.leave();
  await assert.rejects(publishing, { code: 'CLIENT_LEFT' });
  await left;
  assert.equal(server.count('/publisher'), 0);
});

test('an ICE server that never answers does not block joining', async () => {
  const silent = localSDP => {
    const peer = fakePeerConnection([], { gathering: true, localSDP });
    peer.completeICEGathering = () => {};
    return peer;
  };
  const working = lifecycleClient(fakeServer({}), { iceGatheringTimeoutMs: 10, pcFactory: () => silent() });
  await working.client.publish(mediaStream(mediaTrack('camera')));
  assert.equal(working.client.getState(), 'live');
  const isolated = lifecycleClient(fakeServer({}), { iceGatheringTimeoutMs: 10, pcFactory: () => silent('no candidates') });
  await assert.rejects(isolated.client.publish(mediaStream(mediaTrack('camera'))), { code: 'ICE_GATHERING_TIMEOUT' });
});

test('members that leave while the event stream is down are reported', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const events = fakeEventSources();
  const left = [];
  const { client } = lifecycleClient(server, { eventSourceFactory: events.factory, onMemberLeft: member => left.push(member.id) });
  client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await sleep(5);
  delete server.live.B;
  events.sources[0].onerror();
  await sleep(20);
  events.sources[1].open();
  // C joins while the member list is on its way, so that list omits it.
  events.sources[1].emit('publisher-joined', { id: 'C' });
  await sleep(10);
  assert.deepEqual(left, ['B']);
  await client.leave();
});

test('an event stream that cannot start is reported without autoReconnect', async () => {
  const events = fakeEventSources();
  const { client, errors } = lifecycleClient(fakeServer({}), { autoReconnect: false, eventSourceFactory: events.factory });
  client.connectEvents();
  await sleep(5);
  events.sources[0].onerror(); // the browser retries this one itself
  assert.deepEqual(errors, []);
  events.sources[0].readyState = 2;
  events.sources[0].onerror();
  assert.deepEqual(errors, ['SSE_ERROR']);
  client.token = memberToken('member', ['subscribe'], -5);
  client.connectEvents();
  await sleep(5);
  assert.deepEqual(errors, ['SSE_ERROR', 'AUTH_ERROR']);
});

test('a screen chosen after publishing stopped is not captured', async t => {
  const saved = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  t.after(() => Object.defineProperty(globalThis, 'navigator', saved));
  for (const method of ['leave', 'stopPublishing']) {
    const screen = mediaTrack('screen');
    let choose;
    Object.defineProperty(globalThis, 'navigator', saved);
    const { client } = lifecycleClient(fakeServer({}));
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: { mediaDevices: { getDisplayMedia: () => new Promise(resolve => { choose = resolve; }) } }
    });
    await client.publish(mediaStream(mediaTrack('camera')));
    const sharing = client.shareScreen();
    await client[method]();
    choose(mediaStream(screen));
    await assert.rejects(sharing, { code: 'NOT_PUBLISHING' });
    assert.equal(screen.stopped, true);
  }
});

// The server answers this path slowly, so that a test can act meanwhile.
const slowly = (server, path, ms) => async (url, init) => {
  if (new URL(url).pathname.endsWith(path)) await sleep(ms);
  return server.fetchImpl(url, init);
};
const openPeers = peers => peers.filter(peer => !peer.closed).length;
const hosts = ids => ids.map(id => ({ publisherID: id, trackID: 'video-' + id, kind: 'video' }));

async function watchWithEvents(server, ids, options = {}) {
  const events = fakeEventSources();
  const viewer = lifecycleClient(server, { eventSourceFactory: events.factory, ...options });
  viewer.client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await viewer.client.subscribeTracks(hosts(ids));
  return { ...viewer, sources: events.sources };
}

test('leaving during switchLayer does not bring the viewer back', async () => {
  for (const path of ['/members', '/viewer/leave', '/viewer']) {
    const server = fakeServer({ A: ['video-A'] });
    let slow = false;
    const { client, peers } = lifecycleClient(server, {
      fetchImpl: (url, init) => (slow ? slowly(server, path, 20) : server.fetchImpl)(url, init)
    });
    await client.subscribeTracks(hosts(['A']));
    slow = true;
    const switching = client.switchLayer('base').catch(error => error);
    await sleep(8);
    await client.leave();
    assert.ok((await switching) instanceof Error, path);
    assert.equal(openPeers(peers), 0, path);
    assert.equal(client.getState(), 'left', path);
  }
});

test('without room events a host that returns late is restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client, peers, errors } = lifecycleClient(server);
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  peers[0].setICEState('failed');
  await sleep(100);
  assert.deepEqual(watched(client), ['video-A']);
  server.live.B = ['video-B2'];
  await sleep(700);
  assert.deepEqual(watched(client), ['video-A', 'video-B2']);
  assert.deepEqual(errors, []);
  await client.leave();
});

test('a host that stops one track for good causes one reconnect only', async () => {
  const server = fakeServer({ A: ['video-A', 'audio-A'] });
  const { client, peers } = lifecycleClient(server);
  await client.subscribeTracks([twoHosts[0], { publisherID: 'A', trackID: 'audio-A', kind: 'audio' }]);
  server.live.A = ['video-A'];
  peers[0].setICEState('failed');
  await sleep(3000);
  assert.equal(peers.length, 2);
  await client.leave();
});

test('hosts that rejoin while the event stream is down are restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  let joinedAt = 1;
  const { client, peers, sources, errors } = await watchWithEvents(server, ['A', 'B'], {
    async fetchImpl(url, init) {
      const response = await server.fetchImpl(url, init);
      const body = await response.json();
      for (const member of body.members || []) member.joined_at = member.id === 'A' ? 1 : joinedAt;
      return { ...response, json: async () => body };
    }
  });
  const reopen = async () => {
    sources.at(-1).readyState = 2;
    sources.at(-1).onerror();
    await sleep(20);
    sources.at(-1).open();
    await sleep(60);
  };
  await reopen();
  assert.equal(peers.length, 1, 'nothing changed, so the viewer must keep its connection');
  server.live.B = ['video-B2'];
  joinedAt = 2;
  await reopen();
  assert.deepEqual(watched(client), ['video-A', 'video-B2']);
  assert.equal(peers.length, 2);
  joinedAt = 3; // new server tracks with the same IDs
  await reopen();
  assert.equal(peers.length, 3);
  assert.deepEqual(errors, ['SSE_ERROR', 'SSE_ERROR', 'SSE_ERROR']);
  await client.leave();
});

test('three hosts that rejoin together are all restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'], C: ['video-C'] });
  const { client, sources } = await watchWithEvents(server, ['A', 'B', 'C']);
  server.live.A = server.live.B = server.live.C = [];
  for (const id of ['A', 'B', 'C']) sources[0].emit('publisher-joined', { id });
  await sleep(20);
  Object.assign(server.live, { A: ['video-A2'], C: ['video-C2'] });
  await sleep(700);
  server.live.B = ['video-B2'];
  await sleep(1500);
  assert.deepEqual(watched(client).sort(), ['video-A2', 'video-B2', 'video-C2']);
  await client.leave();
});

test('switchLayer and recovery take turns, and later rejoins still work', async () => {
  for (const wait of [0, 4, 8, 14, 20, 30]) {
    const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
    const { client, peers, sources, errors } = await watchWithEvents(server, ['A', 'B'], {
      operationMs: 5, fetchImpl: slowly(server, '/viewer/leave', 5)
    });
    server.live.B = ['video-B2'];
    sources[0].emit('publisher-joined', { id: 'B' });
    await sleep(wait);
    await client.switchLayer('base');
    client.layer = 'top';
    const switching = client.switchLayer('base');
    await sleep(wait);
    server.live.A = ['video-A2'];
    sources[0].emit('publisher-joined', { id: 'A' });
    await switching;
    await sleep(700);
    assert.deepEqual(watched(client).sort(), ['video-A2', 'video-B2'], wait + ' ms');
    assert.equal(openPeers(peers), 1);
    assert.deepEqual(errors, []);
    await client.leave();
  }
});

test('a connection that fails while switchLayer is refused still recovers', async () => {
  const server = fakeServer({ A: ['video-A'] });
  let refuse = false;
  const { client, peers } = lifecycleClient(server, {
    async fetchImpl(url, init) {
      if (refuse && url.endsWith('/viewer/leave')) { refuse = false; await sleep(20); throw new Error('offline'); }
      return server.fetchImpl(url, init);
    }
  });
  await client.subscribeTracks(hosts(['A']));
  refuse = true;
  const switching = client.switchLayer('base');
  await sleep(10);
  peers[0].setICEState('failed');
  await assert.rejects(switching, { code: 'NETWORK_ERROR' });
  await sleep(50);
  assert.equal(client.getState(), 'watching');
  assert.equal(peers.length, 2);
  await client.leave();
});

test('switchLayer keeps the viewer when the member list is not available', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  let offline = false;
  const { client, peers } = lifecycleClient(server, {
    fetchImpl: (url, init) => offline && url.includes('/members') ? Promise.reject(new Error('offline')) : server.fetchImpl(url, init)
  });
  await client.subscribeTracks(twoHosts);
  delete server.live.B;
  peers[0].setICEState('failed');
  await sleep(100);
  offline = true;
  await client.switchLayer('base');
  assert.deepEqual(watched(client), ['video-A']);
  assert.equal(openPeers(peers), 1);
  await client.leave();
});

test('publish() settles when it is cancelled, and publishing can start again', async () => {
  const server = fakeServer({});
  const { client, peers } = lifecycleClient(server, { operationMs: 10 });
  const cancelled = client.publish(mediaStream(mediaTrack('camera')));
  cancelled.catch(() => {});
  await client.stopPublishing();
  await assert.rejects(cancelled, { code: 'CLIENT_LEFT' });
  for (const wait of [0, 5, 12, 25, 35]) {
    await client.publish(mediaStream(mediaTrack('camera')));
    client.publishPC.setICEState('failed');
    await sleep(wait);
    await client.stopPublishing();
  }
  await client.publish(mediaStream(mediaTrack('camera')));
  const before = client.publishPC;
  before.setICEState('failed');
  await sleep(100);
  assert.notEqual(client.publishPC, before, 'automatic reconnect must still work');
  assert.equal(client.getState(), 'live');
  assert.equal(openPeers(peers), 1);
  await client.leave();
});

test('leaving during join() sends no join request', async () => {
  const server = fakeServer({});
  const { client } = lifecycleClient(server, { pcFactory: () => fakePeerConnection([], { gathering: true }) });
  const joining = client.join();
  const left = client.leave();
  await assert.rejects(joining, { code: 'CLIENT_LEFT' });
  await left;
  assert.equal(server.count('/viewer'), 0);
});

test('a member that leaves while the member list loads is not added again', async () => {
  const server = fakeServer({ A: ['video-A'] });
  const events = fakeEventSources();
  const seen = [];
  const { client } = lifecycleClient(server, {
    eventSourceFactory: events.factory,
    onMemberJoined: member => seen.push('+' + member.id),
    onMemberLeft: member => seen.push('-' + member.id),
    async fetchImpl(url, init) {
      const response = await server.fetchImpl(url, init);
      await sleep(20);
      return response;
    }
  });
  client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await sleep(5);
  events.sources[0].emit('publisher-left', { id: 'A' });
  await sleep(40);
  assert.deepEqual(seen, ['-A']);
  await client.leave();
});

test('a cancelled publish does not remove the next one', async () => {
  for (const reconnecting of [false, true]) {
    const server = fakeServer({});
    let slow = !reconnecting;
    const { client } = lifecycleClient(server, {
      async fetchImpl(url, init) {
        const response = await server.fetchImpl(url, init);
        if (slow && url.endsWith('/publisher')) { slow = false; await sleep(40); }
        return response;
      }
    });
    const first = client.publish(mediaStream(mediaTrack('camera')));
    first.catch(() => {});
    if (reconnecting) {
      await first;
      slow = true;
      client.publishPC.setICEState('failed');
    }
    await sleep(15);
    assert.equal(slow, false, 'the slow request must be in progress');
    await client.stopPublishing();
    await client.publish(mediaStream(mediaTrack('camera')));
    await sleep(60);
    assert.equal(server.requests.at(-1).path, '/publisher', 'reconnecting: ' + reconnecting);
    assert.equal(client.getState(), 'live');
    await client.leave();
  }
});

test('a host that rejoined before the event stream first opened is restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const events = fakeEventSources();
  const { client } = lifecycleClient(server, { eventSourceFactory: events.factory });
  await client.subscribeTracks(twoHosts);
  server.live.B = ['video-B2'];
  client.connectEvents();
  await sleep(5);
  events.sources[0].open();
  await sleep(50);
  assert.deepEqual(watched(client), ['video-A', 'video-B2']);
  await client.leave();
});

test('a host that returns while the event stream cannot open is restored', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client, peers, sources } = await watchWithEvents(server, ['A', 'B']);
  sources[0].readyState = 2;
  sources[0].onerror();
  delete server.live.B;
  peers[0].setICEState('failed');
  await sleep(100);
  server.live.B = ['video-B2'];
  await sleep(700);
  assert.deepEqual(watched(client), ['video-A', 'video-B2']);
  await client.leave();
});

test('without room events a host whose video returns after its audio is fully restored', async () => {
  for (const duringRecovery of [true, false]) {
    const server = fakeServer({ A: ['video-A'], B: ['audio-B', 'video-B'] });
    const { client, peers } = lifecycleClient(server);
    await client.subscribeTracks([twoHosts[0], { publisherID: 'B', trackID: 'audio-B', kind: 'audio' }, twoHosts[1]]);
    server.live.B = duringRecovery ? ['audio-B2'] : [];
    peers[0].setICEState('failed');
    await sleep(100);
    server.live.B = ['audio-B2'];
    await sleep(650);
    server.live.B = ['audio-B2', 'video-B2'];
    await sleep(700);
    assert.deepEqual(watched(client).sort(), ['audio-B2', 'video-A', 'video-B2']);
    assert.equal(peers.length, 3, 'one reconnect for the failure and one for the returned tracks');
    await client.leave();
  }
});

test('a host that leaves while its rejoin is checked is not looked for any longer', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client, sources } = await watchWithEvents(server, ['A', 'B'], { fetchImpl: slowly(server, '/members', 10) });
  delete server.live.B;
  sources[0].emit('publisher-joined', { id: 'B' });
  await sleep(3);
  sources[0].emit('publisher-left', { id: 'B' });
  await sleep(30);
  const before = server.count('/rooms/test-room/members');
  await sleep(700);
  assert.equal(server.count('/rooms/test-room/members'), before);
  await client.leave();
});

test('neither a rejoin event nor switchLayer() interrupts a subscribe in progress', async () => {
  const server = fakeServer({ A: ['video-A'], B: ['video-B'] });
  const { client, sources, peers } = await watchWithEvents(server, ['A', 'B'], { operationMs: 20 });
  client._viewerReconnectGeneration++; // as after recovery gave up
  client._viewerActive = false;
  peers[0].close();
  client.pc = null;
  const subscribing = client.subscribeTracks([twoHosts[1]]);
  await sleep(5);
  sources[0].emit('publisher-joined', { id: 'A' });
  await assert.rejects(client.switchLayer('base'), { code: 'NOT_JOINED' });
  await subscribing;
  await sleep(700);
  assert.deepEqual(watched(client), ['video-B'], 'the application chose this selection');
  assert.equal(openPeers(peers), 1);
  await client.leave();
});

test('switchLayer() does not wait without limit for a reconnect', async () => {
  const server = fakeServer({ A: ['video-A'] });
  let silent = false;
  const { client, peers } = lifecycleClient(server, {
    requestTimeoutMs: 50,
    fetchImpl: (url, init) => silent ? new Promise((_, reject) => {
      init.signal.addEventListener('abort', () => reject(new Error('aborted')));
    }) : server.fetchImpl(url, init)
  });
  await client.subscribeTracks(hosts(['A']));
  silent = true;
  peers[0].setICEState('failed');
  await assert.rejects(client.switchLayer('base'), { code: 'REQUEST_TIMEOUT' });
  await client.leave();
});

// A blocked UDP port or a wrong server address leaves signaling working but
// media dead. Without an error the application shows an empty player forever.
test('a media connection that fails is reported once', async () => {
  const errors = [];
  const { client } = newClient({
    onError: error => errors.push(error),
    pcFactory: () => fakePeerConnection([], { blocked: true })
  });
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  client.pc.setICEState('failed');
  client.pc.setConnectionState('failed');
  assert.deepEqual(errors.map(error => error.code), ['CONNECTION_FAILED']);
  assert.match(errors[0].message, /viewer/);
  assert.match(errors[0].message, /UDP/);
  await client.leave();
  assert.equal(errors.length, 1);
});

test('reconnection backs off and gives up when media never connects', async () => {
  const errors = [];
  const delays = [];
  const peers = [];
  const { client } = newClient({
    autoReconnect: true,
    onError: error => errors.push(error),
    pcFactory: () => {
      peers.push(fakePeerConnection([], { blocked: true }));
      return peers.at(-1);
    }
  });
  client.getMembers = async () => ({ members: [{ id: 'publisher-1', tracks: [{ id: 'video-1', kind: 'video' }] }] });
  client._reconnectDelay = async (kind, attempt) => { delays.push(attempt); };
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  for (let round = 0; round < 40 && client.pc; round++) {
    client.pc.setICEState('connected'); // ICE works, but DTLS does not
    client.pc.setConnectionState('failed');
    await client._viewerReconnectPromise;
  }
  assert.equal(peers.length, 13, 'one join and twelve retries');
  assert.deepEqual(delays, [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11]);
  assert.deepEqual(errors.map(error => error.code), ['CONNECTION_FAILED', 'RECONNECT_FAILED']);
  await client.leave();
});

test('a connection that worked starts the reconnect backoff again', async () => {
  const errors = [];
  const delays = [];
  const { client } = newClient({ autoReconnect: true, onError: error => errors.push(error) });
  client.getMembers = async () => ({ members: [{ id: 'publisher-1', tracks: [{ id: 'video-1', kind: 'video' }] }] });
  client._reconnectDelay = async (kind, attempt) => { delays.push(attempt); };
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  for (let round = 0; round < 30; round++) {
    client.pc.setConnectionState('connected');
    client.pc.setConnectionState('failed');
    await client._viewerReconnectPromise;
  }
  assert.deepEqual(delays, []);
  assert.deepEqual(errors, []);
  assert.equal(client.getState(), 'watching');
  await client.leave();
});

test('stopping from the error handler keeps the camera off the air', async () => {
  for (const slowStop of [5, 30]) { // which leave request is answered first
    const peers = [];
    let stopped = null;
    let posts = 0;
    const { client } = newClient({
      autoReconnect: true,
      onError: () => { stopped = stopped || client.stopPublishing(); },
      pcFactory: () => {
        peers.push(fakePeerConnection([], { blocked: true }));
        return peers.at(-1);
      }
    });
    client._post = async () => {
      posts++;
      await new Promise(resolve => setTimeout(resolve, posts === 2 ? slowStop : 15));
      return { answer: 'answer-sdp' };
    };
    await client.publish({ getTracks: () => [{ kind: 'video', id: 'camera', enabled: true }] });
    peers[0].setICEState('failed');
    await stopped;
    await new Promise(resolve => setTimeout(resolve, 50));
    assert.equal(client.getState(), 'idle');
    assert.ok(peers.every(peer => peer.closed), 'a publisher connection is still open');
    await client.leave();
  }
});

test('every new series of failed connections is reported', async () => {
  const errors = [];
  const { client } = newClient({
    autoReconnect: true,
    onError: error => errors.push(error.code),
    pcFactory: () => fakePeerConnection([], { blocked: true })
  });
  client.getMembers = async () => ({ members: [{ id: 'publisher-1', tracks: [{ id: 'video-1', kind: 'video' }] }] });
  client._reconnectDelay = async () => {};
  const camera = { getTracks: () => [{ kind: 'video', id: 'camera', enabled: true }] };
  // The application stops and tries again.
  for (let round = 1; round <= 2; round++) {
    await client.publish(camera);
    client.publishPC.setICEState('failed');
    await client._publisherReconnectPromise;
    await client.stopPublishing();
    assert.equal(errors.length, round);
  }
  // The media works for a while.
  errors.length = 0;
  const watch = () => client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  const fail = () => {
    client.pc.setICEState('failed');
    return client._viewerReconnectPromise;
  };
  await watch();
  await fail();
  client.pc.setConnectionState('connected');
  await fail();
  assert.equal(errors.length, 1, 'losing media that worked is not a failure to connect');
  await fail();
  assert.deepEqual(errors, ['CONNECTION_FAILED', 'CONNECTION_FAILED']);
  // The client gave up, and the application joins again.
  for (let round = 0; round < 20 && client.pc; round++) await fail();
  assert.equal(client.pc, null);
  errors.length = 0;
  await watch();
  await fail();
  assert.deepEqual(errors, ['CONNECTION_FAILED']);
  await client.leave();
});

test('a browser without connectionState counts a working ICE connection', async () => {
  const errors = [];
  const { client } = newClient({
    autoReconnect: true,
    onError: error => errors.push(error.code),
    pcFactory: () => {
      const peer = fakePeerConnection([], { blocked: true });
      delete peer.connectionState;
      return peer;
    }
  });
  client.getMembers = async () => ({ members: [{ id: 'publisher-1', tracks: [{ id: 'video-1', kind: 'video' }] }] });
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  client.pc.setICEState('connected');
  client.pc.setICEState('failed');
  await client._viewerReconnectPromise;
  assert.deepEqual(errors, []);
  await client.leave();
});

test('a connection that fails during a refused layer switch is reported', async () => {
  const errors = [];
  const { client, peers } = newClient({ onError: error => errors.push(error.code) });
  client.getMembers = async () => ({ members: [{ id: 'publisher-1', tracks: [{ id: 'video-1', kind: 'video' }] }] });
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  client._post = async () => {
    peers[0].setICEState('failed');
    peers[0].setConnectionState('failed');
    throw new Error('refused');
  };
  await assert.rejects(client.switchLayer('base'), /refused/);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(errors, ['CONNECTION_FAILED']);
  await client.leave();
});

test('opusDTX asks the encoder to pause in silence, and only when it is set', async () => {
  const answer = ['v=0', 'm=audio 9 UDP/TLS/RTP/SAVPF 111 9', 'a=rtpmap:111 opus/48000/2', 'a=fmtp:111 minptime=10;useinbandfec=1',
    'a=rtpmap:9 G722/8000', 'm=audio 9 UDP/TLS/RTP/SAVPF 96', 'a=rtpmap:96 opus/48000/2', 'm=video 9 UDP/TLS/RTP/SAVPF 102',
    'a=rtpmap:102 H264/90000', 'a=fmtp:102 packetization-mode=1', ''].join('\r\n');
  const publish = async options => {
    let applied;
    const { client } = newClient({
      ...options,
      pcFactory: () => {
        const peer = fakePeerConnection([]);
        peer.setRemoteDescription = async description => { applied = description.sdp; };
        return peer;
      }
    });
    client._post = async () => ({ answer });
    const track = { kind: 'audio', id: 'mic', enabled: true };
    await client.publish({ getTracks: () => [track] });
    return applied;
  };
  assert.equal(await publish({}), answer);
  assert.equal(await publish({ opusDTX: true }), answer
    .replace('useinbandfec=1', 'useinbandfec=1;usedtx=1')
    .replace('a=rtpmap:96 opus/48000/2', 'a=rtpmap:96 opus/48000/2\r\na=fmtp:96 usedtx=1'));
});

// repairViewer is a connected viewer whose statistics the test sets. Each
// pass() runs the next check of the repair buffer and returns its delay.
async function repairViewer(options = {}, support = true, silent = false) {
  const state = { rtt: 0.12, frames: 0, nacks: 0, audioNacks: 0 };
  const receiver = kind => Object.assign({ track: { id: kind + '-in', kind: kind.replace('silent-', '') } }, support ? { jitterBufferTarget: null } : {});
  const video = receiver('video');
  const audio = receiver('audio');
  let reads = 0;
  const { client, peers } = newClient({
    ...options,
    pcFactory: () => {
      const peer = fakePeerConnection([]);
      peer.getReceivers = () => silent ? [audio, video, receiver('silent-video')] : [audio, video];
      peer.getStats = async () => {
        reads++;
        return new Map([
          ['old', { type: 'candidate-pair', nominated: false, currentRoundTripTime: 3 }],
          ['pair', { type: 'candidate-pair', nominated: true, currentRoundTripTime: state.rtt }],
          ['a', { type: 'inbound-rtp', kind: 'audio', trackIdentifier: 'audio-in', nackCount: state.audioNacks }],
          ['v', { type: 'inbound-rtp', kind: 'video', trackIdentifier: 'video-in', framesDecoded: state.frames, nackCount: state.nacks }]
        ]);
      };
      peers.push(peer);
      return peer;
    }
  });
  const timers = [];
  client._setTimer = (run, delay) => timers.push({ run, delay });
  await client.subscribeTracks([{ publisherID: 'publisher-1', trackID: 'video-1', kind: 'video' }]);
  const pass = async () => {
    const timer = timers.shift();
    if (!timer) return null;
    timer.run();
    await new Promise(resolve => setImmediate(resolve));
    return timer.delay;
  };
  return { client, peer: peers[0], state, video, audio, timers, pass, reads: () => reads };
}

test('video waits for repairs after the first picture, in small steps', async () => {
  const { client, state, video, audio, pass } = await repairViewer();
  for (let i = 0; i < 5; i++) assert.equal(await pass(), 100);
  assert.equal(video.jitterBufferTarget, null, 'the first picture must not wait');
  state.frames = 1;
  const seen = [];
  for (let i = 0; i < 6; i++) { await pass(); seen.push(video.jitterBufferTarget); }
  assert.deepEqual(seen, [50, 100, 150, 150, 150, 150], 'one round trip and 30 ms, without a jump');
  assert.equal(await pass(), 1000, 'later checks are rare');
  assert.equal(audio.jitterBufferTarget, null);
  await client.leave();
});

test('the wait for repairs ends slowly on a connection without loss', async () => {
  const { client, state, video, pass } = await repairViewer();
  state.frames = 1;
  for (let i = 0; i < 6; i++) await pass();
  assert.equal(video.jitterBufferTarget, 150);
  for (let i = 0; i < 20; i++) await pass();
  assert.equal(video.jitterBufferTarget, 150, 'one loss may follow another');
  state.nacks++;
  for (let i = 0; i < 25; i++) await pass();
  assert.equal(video.jitterBufferTarget, 150, 'a loss starts the time again');
  const seen = [];
  for (let i = 0; i < 30; i++) { await pass(); seen.push(video.jitterBufferTarget); }
  assert.equal(seen.at(-1), null, 'the browser decides again');
  const steps = seen.map(value => value || 0);
  assert.ok(steps.every((value, i) => i === 0 || steps[i - 1] - value <= 20), 'no jump: ' + seen);
  state.nacks++;
  for (let i = 0; i < 4; i++) await pass();
  assert.equal(video.jitterBufferTarget, 150, 'a new loss brings it back');
  await client.leave();
});

test('the wait for repairs follows the round trip and has a limit', async () => {
  const { client, state, video, pass } = await repairViewer();
  state.frames = 1;
  for (let i = 0; i < 6; i++) await pass();
  state.rtt = 0.126;
  for (let i = 0; i < 6; i++) await pass();
  assert.equal(video.jitterBufferTarget, 150, 'small changes do not disturb playback');
  state.rtt = 2;
  for (let i = 0; i < 40; i++) { state.nacks++; await pass(); }
  assert.equal(video.jitterBufferTarget, 250);
  await client.leave();
});

test('a near server, an old browser or the choice of the application leaves the buffer alone', async () => {
  const near = await repairViewer();
  near.state.rtt = 0.015;
  near.state.frames = 1;
  for (let i = 0; i < 10; i++) { near.state.nacks++; await near.pass(); }
  assert.equal(near.video.jitterBufferTarget, null);
  await near.client.leave();

  const old = await repairViewer({}, false);
  old.state.frames = 1;
  for (let i = 0; i < 5; i++) await old.pass();
  assert.equal('jitterBufferTarget' in old.video, false);
  assert.equal(old.timers.length, 0);
  await old.client.leave();

  const off = await repairViewer({ maxRepairDelayMs: 0 });
  assert.equal(off.timers.length, 0);
  assert.equal(off.reads(), 0);
  await off.client.leave();

  const low = await repairViewer({ maxRepairDelayMs: 90 });
  low.state.frames = 1;
  for (let i = 0; i < 6; i++) await low.pass();
  assert.equal(low.video.jitterBufferTarget, 90);
  await low.client.leave();

  const own = await repairViewer();
  own.state.frames = 1;
  own.video.jitterBufferTarget = 40;
  for (let i = 0; i < 6; i++) await own.pass();
  assert.equal(own.video.jitterBufferTarget, 40, 'the application decides');
  await own.client.leave();
});

test('a camera that sends nothing does not disturb the wait for repairs', async () => {
  const { client, state, video, pass, reads } = await repairViewer({}, true, true);
  state.frames = 1;
  const run = async ms => { for (let time = 0; time < ms;) time += await pass(); };
  await run(20000);
  assert.equal(video.jitterBufferTarget, 150, 'the wait lasts 30 seconds, not 30 checks');
  const before = reads();
  await run(20000);
  assert.ok(reads() - before <= 21, `${reads() - before} checks in 20 seconds`);
  assert.equal(video.jitterBufferTarget, null);
  await client.leave();
});

test('checks for repairs end with the connection', async () => {
  const { client, state, timers, pass, reads } = await repairViewer();
  state.frames = 1;
  await pass();
  await client.leave();
  const before = reads();
  assert.ok(before > 0);
  for (let i = 0; i < 3; i++) await pass();
  assert.equal(reads(), before);
  assert.equal(timers.length, 0);
});

// demandPublisher publishes a camera with pauseUnwatched and returns what the
// server and the browser would do.
async function demandPublisher(options = {}) {
  const senders = [];
  const urls = [];
  const sources = [];
  const { client, peers, posts } = newClient({
    pauseUnwatched: true,
    viewerID: '',
    getUserMedia() {},
    pcFactory: () => {
      const peer = fakePeerConnection([]);
      const add = peer.addTransceiver;
      peer.addTransceiver = (track, init) => {
        const transceiver = add(track, init);
        const encodings = (init.sendEncodings || [{}]).map(encoding => ({ active: true, ...encoding }));
        transceiver.sender = {
          track, encodings, refuse: 0, changes: 0, attempts: 0, waiting: 0, overlaps: 0,
          getParameters: () => ({ encodings: transceiver.sender.encodings.map(encoding => ({ ...encoding })) }),
          async setParameters(parameters) {
            transceiver.sender.attempts++;
            if (transceiver.sender.waiting++ > 0) transceiver.sender.overlaps++;
            await new Promise(resolve => setImmediate(resolve));
            transceiver.sender.waiting--;
            if (transceiver.sender.refuse > 0) { transceiver.sender.refuse--; throw new Error('InvalidModificationError'); }
            transceiver.sender.changes++;
            transceiver.sender.encodings = parameters.encodings;
          },
          async replaceTrack(next) { transceiver.sender.track = next; }
        };
        if (track.kind === 'video') senders.push(transceiver.sender);
        return transceiver;
      };
      peers.push(peer);
      return peer;
    },
    eventSourceFactory: url => {
      const listeners = {};
      const source = { closed: false, addEventListener(name, run) { listeners[name] = run; }, close() { source.closed = true; } };
      source.emit = (name, data) => listeners[name]({ data: JSON.stringify(data) });
      urls.push(url);
      sources.push(source);
      return source;
    },
    ...options
  });
  client._ensureToken = async roles => { client.askedRoles = roles; };
  const timers = [];
  client._setTimer = (run, delay) => { const timer = { run, delay }; timers.push(timer); return timer; };
  client._clearTimer = timer => { const at = timers.indexOf(timer); if (at >= 0) timers.splice(at, 1); };
  const camera = { id: 'camera-1', kind: 'video', stop() {} };
  const microphone = { id: 'mic-1', kind: 'audio', stop() {} };
  await client.publish({ getTracks: () => [camera, microphone] });
  await new Promise(resolve => setImmediate(resolve));
  const demand = async (paused, publisher = 'publisher-1') => {
    sources.at(-1).emit('publisher-demand', { publisher_id: publisher, paused, expires_ms: 15000 });
    await new Promise(resolve => setTimeout(resolve, 5));
  };
  const active = (sender = senders.at(-1)) => sender.encodings.map(encoding => encoding.active);
  return { client, peers, posts, senders, urls, sources, timers, demand, active };
}

test('pauseUnwatched does not cost a viewer its room events', async () => {
  const urls = [];
  const { client } = newClient({ pauseUnwatched: true, viewerID: 'publisher-1', eventSourceFactory: url => { urls.push(url); return { addEventListener() {}, close() {} }; } });
  const roles = [];
  client._ensureToken = async asked => { roles.push(...asked); };
  client.connectEvents(); // its token cannot publish
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(roles, ['subscribe']);
  assert.equal(urls.length, 1);
  assert.doesNotMatch(urls[0], /demand/);
  await client.publish({ getTracks: () => [{ id: 'camera-1', kind: 'video', stop() {} }] });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(urls.length, 2, 'a publisher opens the stream again to ask for its demand');
  assert.match(urls[1], /demand=1$/);
  await client.stopPublishing();
  await client.publish({ getTracks: () => [{ id: 'camera-2', kind: 'video', stop() {} }] });
  assert.equal(urls.length, 2, 'once is enough');
  // The backend may no longer let this identity publish.
  client._ensureToken = async ([role]) => { if (role === 'publish') throw new Error('refused'); };
  client.connectEvents();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(urls.length, 3);
  assert.doesNotMatch(urls[2], /demand/);
  await client.leave();
});

test('pauseUnwatched asks only for the identity and room that publish', async () => {
  const open = async (options, room) => {
    const urls = [];
    const { client } = newClient({ pauseUnwatched: true, eventSourceFactory: url => { urls.push(url); return { addEventListener() {}, close() {} }; }, ...options });
    const asked = [];
    client._ensureToken = async (roles, subject) => { asked.push(roles[0], subject); };
    client.hasRole = () => true;
    client.connectEvents(room);
    await new Promise(resolve => setImmediate(resolve));
    await client.leave();
    return [...asked, /demand/.test(urls[0])];
  };
  assert.deepEqual(await open({ viewerID: '' }), ['publish', 'publisher-1', true]);
  assert.deepEqual(await open({ viewerID: '' }, 'lobby'), ['subscribe', 'publisher-1', false]);
  assert.deepEqual(await open({ viewerID: 'viewer-1' }), ['subscribe', 'viewer-1', false]);
});

test('publish() opens the event stream again after a failed or broken one', async () => {
  for (const failure of ['no token', 'closed']) {
    const { client, urls, sources } = await demandPublisher();
    await client.stopPublishing();
    const ensure = client._ensureToken;
    client.hasRole = () => true;
    if (failure === 'no token') client._ensureToken = async () => { throw new Error('refused'); };
    client.connectEvents();
    await new Promise(resolve => setImmediate(resolve));
    client._ensureToken = ensure;
    if (failure === 'closed') Object.assign(sources.at(-1), { readyState: 2 }).onerror();
    const before = urls.length;
    await client.publish({ getTracks: () => [{ id: 'camera-1', kind: 'video', stop() {} }] });
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(urls.length, before + 1, failure);
    assert.match(urls.at(-1), /demand=1$/);
    await client.leave();
  }
});

test('pauseUnwatched stops the video that nobody needs, and starts it again', async () => {
  const { client, senders, urls, demand, active, timers } = await demandPublisher();
  assert.match(urls[0], /[?&]demand=1$/, 'the publisher asks the server for its demand');
  assert.deepEqual(client.askedRoles, ['publish']);
  await demand([{ track_id: 'camera-1' }]);
  assert.deepEqual(active(), [false]);
  await demand([{ track_id: 'camera-1' }]);
  assert.equal(senders[0].changes, 1, 'a repeated message changes nothing');
  assert.equal(timers.filter(timer => timer.delay === 15000).length, 1, 'one lease at a time');
  await demand([]);
  assert.deepEqual(active(), [true]);
  assert.equal(timers.filter(timer => timer.delay === 15000).length, 0);
  await demand([{ track_id: 'camera-1' }], 'publisher-2');
  assert.deepEqual(active(), [true], 'a message for another publisher does nothing');
  await demand([{ track_id: 'screen-9' }]);
  assert.deepEqual(active(), [true], 'a message for another track does nothing');
  await client.leave();
});

test('pauseUnwatched pauses simulcast layers one by one', async () => {
  const { client, demand, active } = await demandPublisher({ simulcast: true });
  await demand([{ track_id: 'camera-1', layer: 'middle' }]);
  assert.deepEqual(active(), [true, false, true]);
  await demand([{ track_id: 'camera-1', layer: 'base' }, { track_id: 'camera-1', layer: 'top' }]);
  assert.deepEqual(active(), [false, true, false]);
  await client.leave();
});

test('paused video starts again when the server falls silent or the event stream breaks', async () => {
  const silent = await demandPublisher();
  await silent.demand([{ track_id: 'camera-1' }]);
  silent.timers.find(timer => timer.delay === 15000).run();
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.deepEqual(silent.active(), [true]);
  await silent.client.leave();

  const broken = await demandPublisher();
  await broken.demand([{ track_id: 'camera-1' }]);
  broken.sources[0].onerror();
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.deepEqual(broken.active(), [true]);
  await broken.client.leave();

  const moved = await demandPublisher();
  await moved.demand([{ track_id: 'camera-1' }]);
  moved.client.connectEvents();
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.deepEqual(moved.active(), [true]);
  moved.sources[0].emit('publisher-demand', { publisher_id: 'publisher-1', paused: [{ track_id: 'camera-1' }], expires_ms: 15000 });
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.deepEqual(moved.active(), [true], 'a late message of the closed stream does nothing');
  await moved.client.leave();
});

test('a resume is tried again until the browser accepts it', async () => {
  const { client, senders, demand, active } = await demandPublisher();
  await demand([{ track_id: 'camera-1' }]);
  senders[0].refuse = 2;
  await demand([]);
  await new Promise(resolve => setTimeout(resolve, 250));
  assert.deepEqual(active(), [true]);
  // Messages that arrive during a change take effect after it.
  demand([{ track_id: 'camera-1' }]);
  demand([]);
  await demand([{ track_id: 'camera-1' }]);
  await demand([]);
  await new Promise(resolve => setTimeout(resolve, 20));
  assert.deepEqual(active(), [true]);
  assert.equal(senders[0].overlaps, 0, 'the browser takes one change at a time');

  senders[0].refuse = 1;
  await demand([{ track_id: 'camera-1' }]);
  await new Promise(resolve => setTimeout(resolve, 80));
  assert.deepEqual(active(), [true], 'a refused pause waits for the next message');
  await demand([{ track_id: 'camera-1' }]);
  assert.deepEqual(active(), [false]);

  senders[0].refuse = Infinity;
  await demand([]);
  await client.leave();
  await new Promise(resolve => setTimeout(resolve, 60));
  const attempts = senders[0].attempts;
  await new Promise(resolve => setTimeout(resolve, 250));
  assert.equal(senders[0].attempts, attempts, 'the attempts end with the connection');
});

test('pausing keeps a layer off that the application turned off', async () => {
  const { client, senders, demand, active } = await demandPublisher({ simulcast: true });
  senders[0].encodings[2].active = false;
  await demand([{ track_id: 'camera-1', layer: 'middle' }, { track_id: 'camera-1', layer: 'top' }]);
  await demand([]);
  assert.deepEqual(active(), [true, true, false]);
  await client.leave();
});

test('video starts unpaused on a new publisher connection', async () => {
  const { client, senders, demand, active, timers } = await demandPublisher();
  await demand([{ track_id: 'camera-1' }]);
  await client.stopPublishing();
  assert.equal(timers.filter(timer => timer.delay === 15000).length, 0);
  await client.publish({ getTracks: () => [{ id: 'camera-1', kind: 'video', stop() {} }] });
  assert.equal(senders.length, 2);
  assert.deepEqual(active(), [true]);
  await demand([{ track_id: 'camera-1' }]);
  assert.deepEqual(active(), [false]);
  await client.leave();
  assert.equal(timers.filter(timer => timer.delay === 15000).length, 0, 'leave() ends the lease');
});

test('without pauseUnwatched nothing is requested and nothing pauses', async () => {
  const { client, urls, sources, active } = await demandPublisher({ pauseUnwatched: undefined });
  assert.equal(sources.length, 0, 'publish() opens no event stream');
  client.connectEvents();
  await new Promise(resolve => setImmediate(resolve));
  assert.doesNotMatch(urls[0], /demand/);
  assert.deepEqual(client.askedRoles, ['subscribe']);
  sources[0].emit('publisher-demand', { publisher_id: 'publisher-1', paused: [{ track_id: 'camera-1' }], expires_ms: 15000 });
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.deepEqual(active(), [true]);
  await client.leave();
});
