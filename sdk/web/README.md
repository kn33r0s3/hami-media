# hami-media-client

Browser WebRTC SDK for the self-hosted Hami-media server. The package also
exports the repository's direct-peer, replaceable-state, and peer-tree helper
primitives. The direct-peer and peer-tree features remain experimental.

## Install

```sh
npm install github:kn33r0s3/hami-media#main
```

## Import

ESM / TypeScript:

```ts
import HamiClient, {
  HamiDirectPeer,
  HamiLiveState,
  HamiPeerTree
} from 'hami-media-client';
```

CommonJS preserves the historical constructor default. Named helpers are
attached to that constructor:

```js
const HamiClient = require('hami-media-client');
const { HamiDirectPeer, HamiLiveState, HamiPeerTree } = HamiClient;
```

## Publish

Your backend authenticates the application user and issues a short-lived,
room-scoped publish token. Never put the HMAC signing key or admin key in
browser code.

```ts
const stream = await navigator.mediaDevices.getUserMedia({
  audio: true,
  video: { width: { ideal: 720 }, height: { ideal: 1280 }, frameRate: { ideal: 30 } }
});

const publisher = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: publishToken,
  room: 'live-event-123',
  publisherID: currentUser.id,
  viewerID: currentUser.id,
  displayName: currentUser.displayName,
  // Optional: recover media after terminal PeerConnection failure.
  autoReconnect: true,
  // Optional: send almost no audio while nobody speaks. Leave it off for music.
  opusDTX: true,
  // Optional: send no video while nobody watches. Audio continues.
  pauseUnwatched: true,
  // Optional: obtain a fresh scoped token from the application backend.
  tokenProvider: async ({ room, subject, role, reason }) =>
    appBackend.mintHamiToken({ room, subject, role, reason })
});

await publisher.publish(stream);

// On stop/unmount:
await publisher.leave();
stream.getTracks().forEach(track => track.stop());
```

## Subscribe

Track IDs are assigned by WebRTC at runtime. Discover the publisher's tracks
through `getMembers()`; do not hard-code track IDs. Camera and microphone are
separate tracks: subscribe to both, or there is no sound.

```ts
const viewer = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken,
  room: 'live-event-123',
  viewerID: currentUser.id,
  subscriberID: currentUser.id + ':' + publisherID,
  onTrack: (track, streams, mid, selectedTrack) => {
    // selectedTrack identifies the exact publisher-scoped Hami track.
    console.log(selectedTrack?.publisherID, selectedTrack?.trackID, mid);
    videoElement.srcObject = streams[0] ?? new MediaStream([track]);
    videoElement.play().catch(() => showPlayButton());
  }
});

const { members } = await viewer.getMembers();
const publisher = members.find(item => item.id === publisherID);
if (!publisher?.tracks.length) throw new Error('The publisher is not live yet');

await viewer.subscribeTracks(publisher.tracks.map(track => (
  { publisherID: publisher.id, trackID: track.id, kind: track.kind }
)));

// Always leave when the subscription is no longer needed.
await viewer.leave();
```

Use one `HamiClient` per active SFU subscription and a unique
`subscriberID` for each viewer session. A single subscription can carry up to
20 tracks from multiple publishers; close the session when leaving the room.

Automatic media and room-event reconnection is opt-in with `autoReconnect: true`.
The client waits 16 seconds after an ICE `disconnected` state before retrying
(the server uses a 15-second cleanup grace), and immediately starts bounded
retries after `failed` or `closed`. Before replacement, it releases the old
publisher or viewer endpoint through the existing leave route. Retries preserve
the same room, participant/subscriber IDs, token, local stream, and selected
viewer tracks. A publisher that was sharing its screen, or had replaced its
camera track, keeps sending that video after a reconnect. The client ignores
track callbacks from a replaced viewer connection or after explicit `leave()`.
A reconnected event stream rehydrates the current room member list; its limit of 12 attempts counts
consecutive failures, so a recovered stream starts again from zero. Before each
viewer attempt the SDK reads the member list: it follows new track IDs, and a
host that has left does not stop the viewer from watching the others. If the
roster lookup is unavailable, legacy single-track `subscribe()` can still
retry with its original track selection and video/audio transceiver layout. Open
`connectEvents()` if hosts can leave and return: without it, the SDK looks for a
missing host for about one minute only, then calls `onError` with
`TRACK_UNAVAILABLE`.

`subscribeTracks()` and `publish()` resolve when the server has accepted the
session, before media connects. If media then cannot connect, `onError` gets
`CONNECTION_FAILED`: usually a firewall blocks the server's UDP ports, or its
advertised address is wrong. With `autoReconnect`, the client keeps trying, at
growing intervals, and reports `RECONNECT_FAILED` after 12 connections in a row
that never worked.
Authentication failures are reported through `onError` and stop retrying unless `tokenProvider`
returns a valid replacement token. The provider is called for an expired
current token or once after a 401; concurrent calls share one result. The SDK
rejects replacement tokens whose room, subject, role, or expiry does not
match the request. The application backend owns minting and keeps the HMAC key
server-side. A provider that throws or does not answer within
`requestTimeoutMs` is tried again. Explicit `leave()` and `stopPublishing()`
cancel retries and stop sending media before they contact the server. A
same-host Chromium/loopback server-process restart proof is available; remote
network paths and devices still require separate validation.

For a layout that needs multiple audio/video tracks, use
`subscribeTracks([{ publisherID, trackID, kind }, ...])` on one client. It
supports up to 20 unique tracks; omit `kind` only when the SDK can resolve it
from `getMembers()`. Video tracks use the current rendition preference, audio
tracks remain unlayered, and `switchLayer()` preserves the selected track set.

## Direct peer and relay helpers (experimental)

`HamiDirectPeer` sets up a separate browser-to-browser WebRTC connection.
The Hami server handles authenticated SDP rendezvous and recipient presence;
media and DataChannels travel peer-to-peer when ICE selects a direct route.

```ts
const direct = new HamiDirectPeer(client, {
  authorizeIncomingOffer: async ({ peerID }) => appMayAcceptPeer(peerID),
  onTrack: (session, track, streams) => {
    remoteVideo.srcObject = streams[0] ?? new MediaStream([track]);
  }
});

await direct.waitForSignalingReady();
const session = await direct.offer(targetIdentity, localMediaStream);

// Close all direct peer connections on leave/unmount.
direct.closeAll();
```

Incoming offers are denied unless the application supplies an authorization
callback. The publisher or relay role can initiate offers; a subscribe-capable
participant can answer after application approval. Use short-lived tokens and
never approve arbitrary incoming offers.

The direct offer path adds `MediaStreamTrack`s to a separate PeerConnection
with `addTrack()`. The browser controls its media pipeline; this does not prove
encoded-frame passthrough and may involve codec processing. No
`RTCRtpScriptTransform` implementation or cross-PeerConnection passthrough
test is provided. Do not treat this helper as a zero-processing relay.

`HamiPeerTree.planFanout(peers, rootID, maxChildren)` is a deterministic
topology-planning helper. It does not establish peer connections, authenticate
assignments, enforce a relay policy on the server, repair churn, or guarantee
that each peer has sufficient upload capacity. The bundled
`/examples/relay-tree.html` is an experiment, not a production broadcast
scheduler. The SFU remains the normal managed media path.

## Replaceable state channel

`HamiLiveState` encodes complete state snapshots/replacements in a bounded
binary frame. It is for compact application state (for example poses, avatar
transforms, or scene metadata), not a general video codec or arbitrary camera
pixels. State payloads are capped at 60 KiB. The WebRTC DataChannel is
unordered and configured with zero retransmits; applications must be able to
request/resend a fresh snapshot when required.

## Server and security requirements

The SDK is a browser client, not the media server. Self-host Hami-media
separately with `-mode serve`.

1. Serve application and signaling over HTTPS for remote browsers.
2. Configure a globally routable ICE address and UDP media port range; allow
   and route that range to Hami.
3. Configure TURN for networks where direct ICE cannot connect.
4. Have the application backend authenticate the user and decide room/role
   before minting a Hami token.
5. Keep HMAC/admin keys server-side. Redact token query parameters from
   proxy/access logs for the members and events endpoints.

## Platform boundary

This is a browser JavaScript/TypeScript SDK. It can run in a browser view when
the host WebView properly exposes WebRTC, but this repository does not ship
supported native Flutter, Swift, Kotlin, or React Native SDKs. Verify each
WebView/device combination independently.

A successful local browser test does not certify public NAT/TURN connectivity,
mobile support, relay scalability, or production capacity. See the main
[developer integration guide](../../docs/developer-integration.md) and
[known limitations](../../docs/known-limitations.md).


The third `onTrack` argument is the negotiated transceiver MID; the fourth is
the selected `HamiSubscriptionTrack`. Use that exact metadata for multi-host
tile routing. Do not derive MID from array position or key publishers by
`MediaStreamTrack.id`, because publisher-scoped track IDs may be reused.
