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
    async setRemoteDescription() {},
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

test('legacy one-track subscription reconnect preserves negotiated layout and selection', async () => {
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
  await client.subscribe('stable-publisher', 'video-track', { layer: 'middle' });
  const original = client.pc;
  original.setICEState('failed');
  await client._viewerReconnectPromise;

  assert.equal(memberLookups, 0, 'legacy reconnect must not require roster metadata');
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
  await client.leave();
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
      const peer = fakePeerConnection(calls);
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
