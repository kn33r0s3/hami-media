// Node DOM-stub tests for the current Hami browser SDK contract.
// This verifies client-side request shape and lifecycle only; it does not
// claim browser rendering or real WebRTC transport has been exercised.

import { createRequire } from 'node:module';
import assert from 'node:assert/strict';

const require = createRequire(import.meta.url);
const HamiClient = require('../sdk/web/hami.js');

class FakeTrack {
  constructor(kind) {
    this.kind = kind;
    this.id = `track-${kind}`;
    this.enabled = true;
    this.stopped = false;
  }
  stop() { this.stopped = true; }
}

class FakeStream {
  constructor() { this.tracks = [new FakeTrack('video'), new FakeTrack('audio')]; }
  getTracks() { return this.tracks; }
  getVideoTracks() { return this.tracks.filter((track) => track.kind === 'video'); }
  getAudioTracks() { return this.tracks.filter((track) => track.kind === 'audio'); }
}

class FakePeerConnection {
  constructor(config = {}) {
    this.config = config;
    this.transceivers = [];
    this.senders = [];
    this.ontrack = null;
    this.localDescription = null;
    this.remoteDescription = null;
    this.closed = false;
    this.iceGatheringState = 'complete';
  }
  addTransceiver(trackOrKind, options = {}) {
    const track = typeof trackOrKind === 'string' ? null : trackOrKind;
    const transceiver = { kind: typeof trackOrKind === 'string' ? trackOrKind : track.kind, direction: options.direction };
    this.transceivers.push(transceiver);
    if (track) this.senders.push({ track, replaceTrack: async (next) => { this.senders.find((sender) => sender.track === track).track = next; } });
    return transceiver;
  }
  getSenders() { return this.senders; }
  async createOffer() { return { type: 'offer', sdp: 'v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n' }; }
  async setLocalDescription(description) { this.localDescription = description; }
  async setRemoteDescription(description) { this.remoteDescription = description; }
  close() { this.closed = true; }
  deliverRemoteTrack() {
    if (this.ontrack) this.ontrack({ track: new FakeTrack('video'), streams: [new FakeStream()] });
  }
}

// Browser global referenced by the SDK's H.264 preference helper.
globalThis.RTCRtpSender = { getCapabilities: () => ({ codecs: [] }) };

const calls = [];
async function fakeFetch(url, options = {}) {
  const body = options.body ? JSON.parse(options.body) : {};
  calls.push({ url, method: options.method || 'GET', body, headers: options.headers || {} });
  if (options.method === 'POST') {
    assert.equal(options.headers['Content-Type'], 'application/json');
    if (url.endsWith('/publisher') || url.endsWith('/viewer')) {
      assert.ok(body.offer?.startsWith('v=0'), `${url} must carry SDP offer`);
      assert.ok(body.token, `${url} must carry a browser token`);
    }
    return { ok: true, status: 200, json: async () => ({ answer: 'v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=setup:active\r\n' }) };
  }
  return { ok: true, status: 200, json: async () => ({ members: [{ id: 'publisher-1' }] }) };
}

const makeToken = (room, subject, role) => `${Buffer.from(JSON.stringify({
  room, sub: subject, roles: role === 'publish' ? ['publish', 'subscribe'] : ['subscribe'],
  exp: Math.floor(Date.now() / 1000) + 300,
})).toString('base64url')}.signature`;

const peerConnections = [];
const peerConfigs = [];
const client = new HamiClient({
  serverUrl: 'http://127.0.0.1:9000',
  token: makeToken('room-sdk-test', 'viewer-1', 'subscribe'),
  // One client holds two identities here, so the token follows the subject.
  tokenProvider: async ({ room, subject, role }) =>
    makeToken(room, subject, subject === 'publisher-1' ? 'publish' : role),
  room: 'room-sdk-test',
  publisherID: 'publisher-1',
  viewerID: 'viewer-1',
  subscriberID: 'subscriber-1',
  pcFactory: (config) => {
    peerConfigs.push(config);
    const pc = new FakePeerConnection(config);
    peerConnections.push(pc);
    return pc;
  },
  fetchImpl: fakeFetch,
  getUserMedia: async () => new FakeStream(),
});

const receivedTracks = [];
client.onTrack = (track) => receivedTracks.push(track.kind);

// Subscriber request follows the current JSON-HMAC serve API.
const subscribed = await client.subscribe('publisher-1', 'video-0');
assert.equal(subscribed.room, 'room-sdk-test');
assert.equal(peerConnections[0].remoteDescription.type, 'answer');
assert.deepEqual(peerConfigs[0], { iceServers: [] });
assert.equal(calls[0].url, 'http://127.0.0.1:9000/viewer');
assert.equal(calls[0].body.room_id, 'room-sdk-test');
assert.equal(calls[0].body.viewer_id, 'viewer-1');
assert.equal(calls[0].body.subscriber_id, 'subscriber-1');
assert.deepEqual(calls[0].body.key, { publisher_id: 'publisher-1', track_id: 'video-0', layer: 'top' });
peerConnections[0].deliverRemoteTrack();
assert.deepEqual(receivedTracks, ['video']);

// Publish uses a separate PeerConnection and the current /publisher route.
const stream = new FakeStream();
const published = await client.publish(stream);
assert.equal(published.published, 2);
assert.equal(calls[1].url, 'http://127.0.0.1:9000/publisher');
assert.equal(calls[1].body.room_id, 'room-sdk-test');
assert.equal(calls[1].body.publisher_id, 'publisher-1');
assert.equal(peerConnections[1].remoteDescription.type, 'answer');
assert.deepEqual(peerConfigs[1], { iceServers: [] });

// Muting changes track.enabled without renegotiation; replacement uses replaceTrack.
client.muteVideo(true);
assert.equal(stream.getVideoTracks()[0].enabled, false);
client.muteVideo(false);
assert.equal(stream.getVideoTracks()[0].enabled, true);
client.muteAudio(true);
assert.equal(stream.getAudioTracks()[0].enabled, false);
const replacement = new FakeTrack('video');
assert.deepEqual(await client.replaceVideoTrack(replacement), { replaced: true });
assert.equal(peerConnections[1].getSenders().find((sender) => sender.track.kind === 'video').track, replacement);

// Current leave contract removes publication, closes both peer connections, and clears state.
await client.stopPublishing();
assert.equal(calls[2].url, 'http://127.0.0.1:9000/publisher/leave');
assert.equal(calls[2].body.room_id, 'room-sdk-test');
assert.equal(peerConnections[1].closed, true);
assert.equal(client.getState(), 'watching');
await client.leave();
assert.equal(peerConnections[0].closed, true);
assert.equal(client.getState(), 'left');

// Member listing and chat use current browser routes.
const beforeAux = calls.length;
const members = await client.getMembers('room-sdk-test');
assert.equal(members.members.length, 1);
assert.equal(calls[beforeAux].url, 'http://127.0.0.1:9000/rooms/room-sdk-test/members?token=' + encodeURIComponent(client.token));
await client.sendChat('hello');
assert.equal(calls.at(-1).url, 'http://127.0.0.1:9000/rooms/room-sdk-test/chat');
assert.equal(calls.at(-1).body.text, 'hello');

// Ephemeral TURN claims add TURN as a fallback; direct candidates stay allowed.
const turnClaims = {
  room: 'room-turn-test', roles: ['subscribe'], sub: 'viewer-turn',
  exp: Math.floor(Date.now() / 1000) + 300, iat: Math.floor(Date.now() / 1000),
  turn_url: 'turn:turn.example.invalid:3478',
  turn_username: '1760000000:viewer-turn', turn_credential: 'ephemeral-credential',
};
const turnToken = `${Buffer.from(JSON.stringify(turnClaims)).toString('base64url')}.signature`;
const turnPeerConfigs = [];
const turnClient = new HamiClient({
  serverUrl: 'https://sfu.example.invalid', token: turnToken, room: turnClaims.room,
  viewerID: turnClaims.sub,
  pcFactory: (config) => { turnPeerConfigs.push(config); return new FakePeerConnection(config); },
  fetchImpl: fakeFetch,
});
await turnClient.subscribe('publisher-1', 'video-0');
assert.equal(turnPeerConfigs[0].iceTransportPolicy, 'all');
assert.deepEqual(turnPeerConfigs[0].iceServers, [{
  urls: turnClaims.turn_url, username: turnClaims.turn_username, credential: turnClaims.turn_credential,
}]);
await turnClient.leave();

assert.equal(HamiClient.scrubDetail('failed for alice@example.invalid bearer abc123'), 'failed for [email] [token-redacted]');
console.log('WEB-SDK-TEST PASS: JSON auth, subscribe, publish, track delivery, mute, replaceTrack, leave, members, chat, error scrubbing');
console.log('calls:', calls.length, 'tracks received:', receivedTracks.join(','));
