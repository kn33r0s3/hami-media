# Developer and AI-agent integration guide

This is the implementation contract for applications that use Hami-media.
It is intentionally product-neutral: the same integration applies to social
video, live events, group calls, creator feeds, watch rooms, and other apps.

## 1. Responsibility split

| Concern | Owner |
|---|---|
| Camera/microphone capture and local media UI | Application |
| User login, account identity, entitlement, invitation and membership policy | Application backend |
| Persistent product rooms, audience lists, feed ranking and business metadata | Application backend |
| Signed media credentials and room/role verification | Hami-media, called by trusted backend |
| WebRTC publishing, subscriptions, tracks, RTP routing and media cleanup | Hami-media |
| Hami room creation/deletion | Hami admin API, called by trusted backend |
| Gifts, likes, comments, product chat policy, moderation workflow, billing | Application |

A Hami room is a media-isolation boundary. It is not a user account, tenant
database, or persistent membership list. The application must still check
whether the signed-in user is allowed to enter before issuing a Hami token.
The current production admin HTTP API supports room create/list/delete; it
does not expose participant kick/mute/permission controls or webhooks.

## 2. Recommended room model

Use a Hami room for one media audience space: for example, one active broadcast,
one group call, or one live event. Reuse that room ID for its publishers and
subscribers. Do not create a new Hami room for every viewer or every individual
track.

Your backend should:

1. Create or select the media room for the application event.
2. Authenticate the requesting user using the application's own session.
3. Check the user's application-level permission for that event.
4. Select the Hami role and issue a short-lived token for the chosen room and
   the stable application user ID.
5. Return only the token and media connection details to the authorized client.
6. Revoke access by stopping issuance, expiring credentials, and using the
   application/admin lifecycle controls as appropriate.

The Hami process creates its configured default room on startup. Additional
rooms are created through the admin API, not by an untrusted browser.

### Create a room from a trusted backend

Set HAMI_ADMIN_KEY to a separate secret of at least 32 bytes on the Hami server
and the trusted control-plane service. Then:

~~~http
POST /admin/rooms
Authorization: Bearer <admin-key>
Content-Type: application/json

{"name":"event-2026-001","codec":"H264"}
~~~

List rooms with GET /admin/rooms; delete a room with
DELETE /admin/rooms/{room}. Deleting a room closes its runtime and media
resources. Keep the admin key out of browser and mobile bundles.

## 3. Authentication and roles

Hami client tokens are HMAC-SHA256 signed. They bind:

- room: the one room the token can access;
- sub: the participant identity;
- roles: the allowed media capabilities;
- exp: expiry time (and optional iat mint time).

| Role passed to token issuer | Effective token permissions | Intended use |
|---|---|---|
| publish | publish + subscribe | Browser that publishes a stream and may use room events |
| subscribe | subscribe | Receive-only SFU viewer |
| relay | relay + subscribe | Experimental direct-peer participant allowed to initiate offers |

The application backend must choose the room, subject and role. Never accept
those values blindly from browser input. A publish token is not proof that
the application user is entitled to host a live event; that decision belongs
to your backend.

For applications with separate audiences per publisher, the trusted backend
can add the signed publisher scope (`publisher_scope: true` and a `publishers`
allowlist) when minting a browser token. Calculate the allowlist from current
application policy for each issue and subscription request. Hami-media applies
that signed scope to `/viewer`, member discovery, and publisher-presence events;
the application remains responsible for grant, revocation, and account policy.

Mint tokens from a trusted process using the Hami executable and a protected
HMAC key file:

~~~sh
HAMI_SFU_HMAC_KEY_FILE=/secure/path/hami-hmac.key \
  /usr/local/bin/hami-media -mode mint-browser-token \
  -browser-token-room event-2026-001 \
  -browser-token-subject user-123 \
  -browser-token-role subscribe \
  -browser-token-ttl 10m
~~~

Use publish for publishers and subscribe for receive-only viewers.
Use relay only when explicitly enabling the experimental direct-peer path.
The loopback-only POST /browser-token helper is for local development; it
is not a remote production token issuer.

The HMAC signing key and HAMI_ADMIN_KEY are separate secrets. Never return
either secret to the client. The members, peers, and events endpoints currently
carry the client token in the query string; redact query parameters from reverse
proxy, access, analytics, and tracing logs.

## 4. Browser SDK

Install from the repository:

~~~sh
npm install github:kn33r0s3/hami-media#main
~~~

ESM / TypeScript:

~~~ts
import HamiClient, {
  HamiDirectPeer,
  HamiLiveState,
  HamiPeerTree
} from 'hami-media-client';
~~~

CommonJS keeps the constructor as the default export:

~~~js
const HamiClient = require('hami-media-client');
const { HamiDirectPeer, HamiLiveState, HamiPeerTree } = HamiClient;
~~~

The official SDK surface is browser JavaScript/TypeScript. Native Flutter,
Swift, Kotlin, and React Native SDKs are not implemented. A WebView may load
the browser SDK only when its WebRTC, camera/microphone permission, TLS, and
lifecycle behavior have been independently verified on target devices.

Automatic media and room-event reconnection is opt-in
(`autoReconnect: true`). The client waits 16 seconds after ICE `disconnected`
before retrying, to outlast the server's 15-second cleanup grace, and
immediately retries terminal `failed` or `closed` peers with bounded
exponential backoff and jitter. Publisher and viewer identities, token, local
stream, and selected viewer tracks are reused; reconnected event streams
rehydrate room membership. Viewer recovery reads the member list first, so it
follows new track IDs and drops hosts that have left. Open `connectEvents()` so
that hosts are joined again whenever they return.
An authentication failure is reported through `onError`. Supply an explicit
`tokenProvider` when the application backend can mint a fresh scoped token;
the client refreshes before an expired request and once after a 401, validates
room/subject/role/expiry, and deduplicates concurrent refreshes. The provider
must not receive or store the HMAC key. `leave()` and `stopPublishing()` cancel
pending reconnects. Same-host Chromium/loopback process restart is verified;
remote-network recovery remains a separate verification gate.

## 5. Publish one media stream

~~~ts
const stream = await navigator.mediaDevices.getUserMedia({
  audio: true,
  video: { width: { ideal: 720 }, height: { ideal: 1280 }, frameRate: { ideal: 30 } }
});

const publisher = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: publishToken,
  room: 'event-2026-001',
  publisherID: currentUser.id,
  viewerID: currentUser.id
});

await publisher.publish(stream);

// On stop/unmount, release Hami and local device tracks.
await publisher.leave();
stream.getTracks().forEach(track => track.stop());
~~~

Keep one publisher client alive for the duration of the live session. Use
replaceVideoTrack() for a camera/processed-track replacement instead of
opening another publisher by accident.

## 6. Subscribe to an active publisher

The member list reports active publishers. It does not represent your full
application room roster. Track IDs are assigned by WebRTC at runtime; discover
the video track by its kind and never hard-code a track ID.

~~~ts
const directory = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken,
  room: 'event-2026-001',
  viewerID: currentUser.id
});
const { members } = await directory.getMembers();
const member = members.find(item => item.id === publisherID);
if (!member?.tracks.length) throw new Error('the publisher is not live yet');

const viewer = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken,
  room: 'event-2026-001',
  viewerID: currentUser.id,
  subscriberID: currentUser.id + ':' + publisherID,
  onTrack: (track, streams) => {
    video.srcObject = streams[0] ?? new MediaStream([track]);
    video.play().catch(() => showPlayButton());
  },
  // For example CONNECTION_FAILED, when a firewall blocks the server's UDP ports.
  onError: error => showMessage(error.code, error.message)
});
// Camera and microphone are separate tracks: without both there is no sound.
await viewer.subscribeTracks(member.tracks.map(track => (
  { publisherID: member.id, trackID: track.id, kind: track.kind }
)));

// Call on feed switch, unmount, disconnect, or when access is removed.
await viewer.leave();
~~~

Use one HamiClient per active subscription. For a scrolling feed, leave
the old subscription before subscribing to the next visible publisher. For
multi-view layouts, use a distinct subscriberID per active subscription
and enforce your own product-level concurrent-view policy in the backend.
When one layout needs several audio/video tracks, use `subscribeTracks()` to
request up to 20 selected tracks over one PeerConnection; `switchLayer()`
preserves that set and changes video renditions without dropping audio.

## 7. Events, chat and direct peers

- GET /rooms/{room}/members returns active media publishers and their tracks.
- GET /rooms/{room}/peers returns identities with a live Hami peer-signaling
  event stream and their relay capability. It is not a complete application
  membership directory.
- GET /rooms/{room}/events provides SSE publisher, chat and private
  recipient-only peer-signaling events. With `demand=1` and a publish token it
  also tells that publisher which of its video nobody needs (SDK option
  `pauseUnwatched`).
- POST /rooms/{room}/chat is an optional simple chat endpoint. Keep using
  the application's existing messaging service if it already owns product chat.

HamiDirectPeer provides a separate browser-to-browser WebRTC connection.
Use it only when the application explicitly decides to permit the connection
and the receiver authorizes each incoming offer. Direct media can bypass SFU
media forwarding when ICE establishes a direct route; TURN fallback still
carries media through TURN. The current relay-tree demo is experimental:
assignments are client-coordinated, not server-enforced, and disconnect repair
and upload admission are not production-ready. Keep the normal SFU path as
the supported baseline.
The direct helper uses `addTrack()` on a separate PeerConnection; this does not
prove encoded-frame passthrough across connections. Do not claim that a relay
avoids browser codec processing until a real cross-connection encoded-frame
test passes.

HamiLiveState is for small, complete application states such as avatar poses,
cursor positions, scene transforms and metadata. It is not a video codec and
cannot reconstruct arbitrary camera footage from text. HamiPeerTree plans
bounded fanout but does not create connections or enforce topology itself.

## 8. Room scale and deployment constraints

The serve defaults are 100 publishers, 500 subscribers, and 5,000 room
identities per process. Room media runtimes are created lazily when first
acquired; the room identity limit does not certify 5,000 active media rooms.
Publisher and subscriber limits are shared across all rooms in that process;
optional per-room ceilings can only make individual rooms more restrictive.
They are admission controls, not proof that all ceilings can be reached
simultaneously or safely.

There is no production cross-host media data plane. Do not deploy a multi-node
fleet expecting a live PeerConnection or room media session to migrate between
hosts. Do not claim a room count, viewer count, or bitrate as production-safe
without a matched test on the target host and network.

Remote browsers require HTTPS signaling, a routable ICE address, an allowed
UDP media port range, and working network routing. TURN is required for
clients whose networks cannot establish a direct ICE path. A successful
GET /health is not proof of media reachability.

## 9. Required integration checks

Before opening real users:

- verify backend user authorization and room/role token issuance;
- verify cross-room and wrong-subject token rejection;
- verify publisher and viewer leave paths clean up on page/app lifecycle;
- verify feed switching does not leak subscriber connections;
- test one publisher and one viewer on distinct physical networks;
- separately test TURN-restricted clients;
- test sustained load and slow-viewer isolation on the actual server class;
- redact HMAC tokens and admin credentials from logs and telemetry;
- document which platform/browser/device combinations were tested.

## 10. Guidance for AI coding agents

When an agent is asked to integrate Hami into an existing application:

1. Inspect that application's existing authentication, room model, feed,
   messaging, and lifecycle code before proposing changes.
2. Keep the application's business authorization and database as the source of
   truth; add only the token-issuer call and media connection code needed.
3. Read this guide, openapi.yaml, docs/api.md, and the installed SDK types.
4. Do not invent endpoints, roles, codecs, SDKs, or capacity guarantees.
5. Do not replace working messaging, user/session, room, storage, or moderation
   systems with duplicate Hami features.
6. Preserve current media behavior and add explicit cleanup for every created
   HamiClient, HamiDirectPeer, track, and event source.
7. Mark direct peer/tree mode experimental unless the application has
   independently validated policy enforcement, churn handling, network paths,
   and relay capacity.
8. Report what was implemented and what was actually tested separately.
