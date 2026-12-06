'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const HamiLiveState = require('./livestate.js');
const HamiDirectPeer = require('./hami-direct.js');

class FakeDataChannel {
  constructor(label, options) {
    this.label = label;
    this.options = options;
    this.readyState = 'open';
    this.sent = [];
    this.binaryType = 'blob';
  }
  send(data) { this.sent.push(data); }
  close() { this.readyState = 'closed'; }
}

class FakePeerConnection {
  constructor(configuration) {
    this.configuration = configuration;
    this.iceGatheringState = 'complete';
    this.connectionState = 'new';
    this.iceConnectionState = 'new';
    this.localDescription = null;
    this.remoteDescription = null;
    this.tracks = [];
    this.closed = false;
  }
  addTrack(track, stream) { this.tracks.push({ track, stream }); }
  createDataChannel(label, options) {
    this.createdChannel = new FakeDataChannel(label, options);
    return this.createdChannel;
  }
  async createOffer() { return { type: 'offer', sdp: 'offer-sdp' }; }
  async createAnswer() { return { type: 'answer', sdp: 'answer-sdp' }; }
  async setLocalDescription(description) { this.localDescription = description; }
  async setRemoteDescription(description) { this.remoteDescription = description; }
  close() { this.closed = true; }
}

function fakeClient() {
  const client = {
    _eventSource: { readyState: 1 },
    onPeerSignal: null,
    signals: [],
    configurations: [],
    getRTCConfiguration() {
      return { iceTransportPolicy: 'relay', iceServers: [{ urls: 'turn:example' }] };
    },
    hasRole(role) { return role === 'publish' || role === 'subscribe' || role === 'relay'; },
    _pcFactory(configuration) {
      const pc = new FakePeerConnection(configuration);
      client.configurations.push(configuration);
      client.peers.push(pc);
      return pc;
    },
    peers: [],
    async sendPeerSignal(to, signalID, kind, sdp) {
      client.signals.push({ to, signalID, kind, sdp });
      return { accepted: signalID };
    }
  };
  return client;
}

test('direct offer uses a peer connection, full ICE gathering, and replaceable state channel', async () => {
  const client = fakeClient();
  const direct = new HamiDirectPeer(client);
  const stream = { getTracks: () => [{ kind: 'video' }, { kind: 'audio' }] };
  const session = await direct.offer('viewer-1', stream);

  assert.equal(client.peers.length, 1);
  assert.equal(client.peers[0].tracks.length, 2);
  assert.equal(client.peers[0].configuration.iceTransportPolicy, 'all');
  assert.equal(client.peers[0].configuration.iceServers[0].urls, 'turn:example');
  assert.deepEqual(client.signals[0], {
    to: 'viewer-1', signalID: session.id, kind: 'offer', sdp: 'offer-sdp'
  });
  assert.equal(session.dataChannel.label, 'hami-state');
  assert.deepEqual(session.dataChannel.options, { ordered: false, maxRetransmits: 0 });
  direct.closeAll();
});

test('remote offer creates an answer and sends it to the signed offerer identity', async () => {
  const client = fakeClient();
  const direct = new HamiDirectPeer(client, { authorizeIncomingOffer: async () => true });
  const session = await direct.handleSignal({
    from: 'publisher-1', to: 'viewer-1', signal_id: 'signal-1', kind: 'offer', sdp: 'offer-sdp'
  });

  assert.equal(session.peerID, 'publisher-1');
  assert.equal(session.pc.remoteDescription.type, 'offer');
  assert.deepEqual(client.signals[0], {
    to: 'publisher-1', signalID: 'signal-1', kind: 'answer', sdp: 'answer-sdp'
  });
  direct.closeAll();
});

test('answer is accepted only from the peer targeted by the offer', async () => {
  const client = fakeClient();
  const direct = new HamiDirectPeer(client);
  const stream = { getTracks: () => [] };
  const session = await direct.offer('viewer-1', stream);

  assert.equal(await direct.handleSignal({
    from: 'other-viewer', signal_id: session.id, kind: 'answer', sdp: 'spoofed'
  }), null);
  await direct.handleSignal({
    from: 'viewer-1', signal_id: session.id, kind: 'answer', sdp: 'answer-sdp'
  });
  assert.equal(session.pc.remoteDescription.sdp, 'answer-sdp');
  direct.closeAll();
});

test('complete replaceable state is sent over the direct data channel', async () => {
  const client = fakeClient();
  const direct = new HamiDirectPeer(client);
  const session = await direct.offer('viewer-1', { getTracks: () => [] });
  direct.sendState(session.id, {
    epoch: 1, sequence: 1, kind: HamiLiveState.KIND_SNAPSHOT, payload: new Uint8Array([7, 8])
  });
  const sent = new Uint8Array(session.dataChannel.sent[0]);
  assert.equal(sent[4], HamiLiveState.VERSION);
  assert.equal(sent[5], HamiLiveState.KIND_SNAPSHOT);
  assert.deepEqual(Array.from(sent.slice(HamiLiveState.HEADER_SIZE)), [7, 8]);
  direct.closeAll();
});

test('constructor subscribes to signaling even when this peer only receives', () => {
  const client = fakeClient();
  client._eventSource = null;
  let connectCount = 0;
  client.connectEvents = () => {
    connectCount++;
    client._eventSource = {};
  };
  const direct = new HamiDirectPeer(client);
  assert.equal(connectCount, 1);
  assert.equal(typeof client.onPeerSignal, 'function');
  direct.closeAll();
});

test('incoming offers are denied by default and before allocating a peer connection', async () => {
  const client = fakeClient();
  const direct = new HamiDirectPeer(client);
  const result = await direct.handleSignal({
    from: 'publisher-1', to: 'viewer-1', signal_id: 'signal-2', kind: 'offer', sdp: 'offer-sdp'
  });
  assert.equal(result, null);
  assert.equal(client.peers.length, 0);
  direct.closeAll();
});

test('incoming offers can be approved asynchronously by the application', async () => {
  const client = fakeClient();
  const approvals = [];
  const direct = new HamiDirectPeer(client, {
    async authorizeIncomingOffer(request) {
      approvals.push(request);
      return request.peerID === 'trusted-publisher';
    }
  });
  const denied = await direct.handleSignal({
    from: 'unknown', to: 'viewer-1', signal_id: 'signal-denied', kind: 'offer', sdp: 'offer-sdp'
  });
  const accepted = await direct.handleSignal({
    from: 'trusted-publisher', to: 'viewer-1', signal_id: 'signal-approved', kind: 'offer', sdp: 'offer-sdp'
  });
  assert.equal(denied, null);
  assert.equal(accepted.peerID, 'trusted-publisher');
  assert.equal(client.peers.length, 1);
  assert.deepEqual(approvals.map(item => item.peerID), ['unknown', 'trusted-publisher']);
  direct.closeAll();
});

test('offer waits for the sender signaling stream before sending SDP', async () => {
  const client = fakeClient();
  let ready = false;
  client._eventSource = null;
  client.connectEvents = () => { ready = true; client._eventSource = { readyState: 1 }; };
  const direct = new HamiDirectPeer(client, {
    async signalingWaiter() { ready = true; }
  });
  direct.waitForSignalingReady = async () => {
    assert.equal(ready, true);
  };
  const session = await direct.offer('viewer-1', { getTracks: () => [] });
  assert.equal(client.signals[0].kind, 'offer');
  direct.closeAll();
});

test('relay-capable participant can create a direct peer offer', async () => {
  const client = fakeClient();
  client.hasRole = role => role === 'relay' || role === 'subscribe';
  const direct = new HamiDirectPeer(client);
  const session = await direct.offer('viewer-1', { getTracks: () => [] });
  assert.equal(session.initiated, true);
  assert.equal(client.signals[0].kind, 'offer');
  direct.closeAll();
});
