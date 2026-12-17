# SDK status and reference

Status: **browser SDK package v0.5.0**. The package metadata, runtime
`HamiClient.VERSION`, and this document agree on v0.5.0. The root package
exports HamiClient, HamiDirectPeer, HamiLiveState, and HamiPeerTree through
CommonJS, ESM, and TypeScript declarations. This is package/version alignment,
not registry publication or a completed browser support matrix. The declaration
entrypoint is compile-checked with `npm run test:types`; a local packed-tarball
install has also passed CommonJS, ESM, and TypeScript import checks in a clean
consumer.

The supported client integration surface is the browser WebRTC SDK in
`sdk/web/hami.js`, exported as the `hami-media-client` package. It can be
installed directly from this GitHub repository:

```sh
npm install github:kn33r0s3/hami-media#main
```

The browser package exposes CommonJS, ESM, and TypeScript declarations. The direct-peer, replaceable-state, and topology helpers are experimental. The standalone server
is still a Go executable started with `-mode serve`; this is not an importable
Go SFU library.

### Package root imports

```ts
import HamiClient, {
  HamiDirectPeer,
  HamiLiveState,
  HamiPeerTree
} from 'hami-media-client';
```

## Platform scope

- **Supported SDK surface:** browser JavaScript WebRTC clients, including the HamiClient SFU path.
- **Experimental helpers:** HamiDirectPeer, HamiLiveState, and HamiPeerTree are exported but do not constitute a production-managed relay tree.
- **Not implemented:** React Native, iOS/Swift, Android/Kotlin, Flutter, or
  other native SDKs.
- **Not claimed:** a public-network, NAT/TURN, mobile-device or capacity
  certification. Those require separate real-device tests.

## Core API

`new HamiClient(options)`

Required constructor fields:

| Field | Meaning |
|---|---|
| `serverUrl` | HTTPS URL of the self-hosted Hami signaling API (HTTP is suitable only for local development). |
| `token` | Short-lived signed Hami token issued by a trusted backend. |
| `room` | Room claim in the token. |
| `publisherID` | Required when calling `publish()`; must match the token subject. |
| `viewerID` | Required when calling `subscribe()`; must match the token subject. |
| `subscriberID` | Unique subscription connection ID. Defaults to `viewerID`; set a distinct ID for multiple simultaneous subscriptions. |

Other options: `displayName`, `simulcast`, `autoReconnect`, `tokenProvider`,
`rtcConfiguration`,
`iceGatheringTimeoutMs`, `pcFactory`, `fetchImpl`,
`eventSourceFactory`, and media/event callbacks.

Automatic media and room-event reconnection is opt-in with
`autoReconnect: true`. The client waits 16 seconds after ICE `disconnected`
(the server cleanup grace is 15 seconds), then uses at most 12 rejoin attempts
with bounded exponential backoff and jitter after a terminal state or expired
disconnect grace. It releases the old publisher/viewer endpoint before
replacement and reuses the current room, identity, token, publisher stream, and
viewer track selection. A reconnected event stream rehydrates the current
member list.
Authentication failure is reported through `onError` and stops retrying;
the SDK does not automatically mint or refresh a token. To support expiry,
provide `tokenProvider`:

```ts
const publisher = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: initialPublishToken,
  room: 'live',
  publisherID: currentUser.id,
  autoReconnect: true,
  tokenProvider: async ({ room, subject, role, reason }) => {
    return appBackend.mintHamiToken({ room, subject, role, reason });
  }
});
```

The callback runs before the first request when the current token is expired,
and once after a 401. Concurrent refreshes share one provider result. The SDK
rejects a replacement token unless it is unexpired and matches the requested
room, subject, and role; the server still independently verifies its HMAC
signature. The application backend owns token minting and must keep the HMAC
key server-side. Explicit `leave()` and `stopPublishing()` cancel reconnect
retries. A same-host Chromium/loopback process-restart proof exists; remote
network and device recovery still require separate verification.

## Publishing

```ts
import HamiClient from 'hami-media-client';

const stream = await navigator.mediaDevices.getUserMedia({ audio: true, video: true });
const publisher = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: publishToken,
  room: 'live',
  publisherID: currentUser.id,
  viewerID: currentUser.id,
  autoReconnect: true
});

await publisher.publish(stream);
// stop:
await publisher.leave();
stream.getTracks().forEach(track => track.stop());
```

Publishing performs a non-trickle SDP exchange. The SDK waits for ICE gathering
to complete and sends the gathered `localDescription.sdp`; it fails with
`ICE_GATHERING_TIMEOUT` rather than silently sending an incomplete offer.

## Subscribing

```ts
const viewer = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken,
  room: 'live',
  viewerID: currentUser.id,
  subscriberID: currentUser.id + ':' + publisherID,
  onTrack: (track, streams, mid, selectedTrack) => {
    // selectedTrack identifies the publisher-scoped Hami track; mid is the
    // negotiated WebRTC media-section identifier for diagnostics.
    console.log('Received', selectedTrack?.publisherID, selectedTrack?.trackID, mid);
    video.srcObject = streams[0] ?? new MediaStream([track]);
    video.play().catch(() => showPlayButton());
  }
});

const { members } = await viewer.getMembers();
const member = members.find(item => item.id === publisherID);
if (!member) throw new Error('publisher is not active');
const selectedTracks = member.tracks
  .filter(track => track.kind === 'audio' || track.kind === 'video')
  .map(track => ({
    publisherID: member.id,
    trackID: track.id,
    kind: track.kind
  }));
if (!selectedTracks.some(track => track.kind === 'video')) {
  throw new Error('publisher has no registered video track');
}
await viewer.subscribeTracks(selectedTracks);

// Important: this posts /viewer/leave and closes the local PeerConnection.
await viewer.leave();
```

Each `HamiClient` owns one publishing or viewing PeerConnection. Use one
client per active viewer subscription; a subscription may include multiple
selected tracks from multiple publishers. `subscribeTracks()` is limited to
20 unique tracks per connection and resolves omitted media kinds from the
authenticated member list. Video tracks request the current rendition by
default; audio remains unlayered. `switchLayer()` preserves the selected track
set and changes video renditions without dropping its audio subscriptions.
Before changing feed items, call `leave()` on the prior client. `leave()`
releases the server-side viewer subscription by default; pass
`viewerLeavePath: false` only when a custom lifecycle owns server cleanup.

## Other methods

| Method | Purpose |
|---|---|
| `publish(stream)` | Publish the tracks in a MediaStream. |
| `subscribe(publisherID, trackID, options?)` | Subscribe to a published track. |
| `subscribeTracks(tracks, options?)` | Subscribe to up to 20 selected tracks over one PeerConnection. Track `kind` is optional when member metadata is available. |
| `getMembers(room?)` | List publishers and registered media tracks. |
| `getPeers(room?)` | List authenticated peer identities and relay capability. |
| `connectEvents(room?)` | Listen for publisher, chat and peer-signaling events via SSE. |
| `sendChat(text)` | Send a room chat message. |
| `switchLayer(layer)` | Re-create the selected track set at a video RID, preserving audio tracks. |
| `replaceVideoTrack(track)` | Replace the publisher's outgoing video track. |
| `muteAudio(muted)`, `muteVideo(muted)` | Toggle outgoing track enabled state. |
| `shareScreen()`, `stopScreenShare()` | Replace the outgoing video track with/from display capture. |
| `stopPublishing()` | Stop the outgoing publisher session but retain other client state. |
| `leave()` | Release server subscriptions, stop publishing and close local connections/events. |
| `getRTCConfiguration()` | Return the configured or token-derived WebRTC configuration. |

## Experimental direct peer and state helpers

HamiDirectPeer opens separate browser-to-browser WebRTC connections using the
room-scoped peer-signaling endpoint. Applications must provide an incoming
offer authorization callback. The application, not the peer, decides whether
to accept each request. Its `offer()` path adds `MediaStreamTrack`s to a new
PeerConnection with `addTrack()`. The browser controls the media pipeline;
this is not evidence of encoded-frame passthrough and may involve browser
codec processing. No `RTCRtpScriptTransform` path or cross-PeerConnection
encoded-payload test is implemented. Keep direct relay experimental and use
the SFU as the managed media path.

HamiLiveState transports bounded complete snapshots/replacements over an
unordered, zero-retransmit DataChannel. It is for compact application state
such as avatar poses or scene transforms, not arbitrary video pixels.

HamiPeerTree.planFanout computes a deterministic bounded-child topology from
a peer roster. It does not create peer connections, enforce assignments on
the server, repair disconnects, or certify relay capacity. The relay-tree
example is experimental; the SFU remains the managed media path.

## Token issuance and trust boundary

Tokens are HMAC-SHA256 signed and bound to room, identity, role and expiry.
The HMAC key must remain on a trusted host. Use the server-side
`-mode mint-browser-token` command to issue per-user credentials; never
embed `HAMI_SFU_HMAC_KEY`, `HAMI_SFU_HMAC_KEY_FILE`, or `HAMI_ADMIN_KEY`
in frontend code. See [API and auth](api-auth.md) and the
[developer integration guide](developer-integration.md).

## Verification boundary

The browser client is covered by the SDK unit tests in CI. The ICE-gathering
wait and default viewer cleanup path have explicit regression tests. That
does not establish external-device connectivity, public TURN relay success,
or production capacity. See [Known limitations](known-limitations.md).


The third `onTrack` argument is the negotiated transceiver MID (`string | null`).
The fourth argument is the exact `HamiSubscriptionTrack` selected for that
transceiver, or `null` when the SDK cannot associate it (for example, legacy
receive negotiation). Use the fourth argument to route multi-publisher media;
do not infer an MID from the selected-track array index and do not use
`MediaStreamTrack.id` alone as a global key. Hami track IDs are scoped by
publisher ID, so different publishers may reuse an ID such as `video`.
