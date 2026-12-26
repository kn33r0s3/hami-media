# Developer integration: self-hosted real-time media

This guide connects an application to a self-hosted Hami-media SFU. Hami
handles WebRTC publish/subscribe forwarding. Your application still owns user
accounts, authorization policy, feed ranking, likes, comments, moderation,
recording policy, and product UI.

## 1. Build and run the SFU

Use a Linux host with a publicly routable address and UDP ingress. Build the
server from the repository:

```sh
git clone https://github.com/kn33r0s3/hami-media.git
cd hami-media
go build -trimpath -o hami-media .
```

Create a private HMAC key file and a dedicated room:

```sh
install -d -m 0700 "$HOME/.config/hami-media"
umask 077
openssl rand -hex 32 > "$HOME/.config/hami-media/hmac.key"
export HAMI_SFU_HMAC_KEY_FILE="$HOME/.config/hami-media/hmac.key"
```

Run the server with the actual public IPv4/IPv6 address and an assigned UDP
range. The values below are examples; replace the public address before use:

```sh
export HAMI_SFU_HMAC_KEY_FILE="$HOME/.config/hami-media/hmac.key"
export HAMI_SFU_ROOM=live
export HAMI_SFU_ICE_PUBLIC_IP=YOUR_PUBLIC_IP
export HAMI_SFU_ICE_PORT_MIN=40000
export HAMI_SFU_ICE_PORT_MAX=41000
./hami-media -mode serve -serve-listen 127.0.0.1:8080
```

The server's HTTP listener should remain private behind a trusted HTTPS
reverse proxy. The complete UDP range must be routed to the Hami host and
allowed by both the cloud firewall and the host firewall. An HTTPS reverse
proxy only carries HTTP signaling and SSE; it does not carry WebRTC media.

For a starter systemd unit and Caddy reverse-proxy example, see
[deploy/](../deploy/README.md).

## 2. Issue tokens from your backend

Your backend authenticates a user first, chooses their room and role, and then
mints a short-lived Hami token on a trusted host. The same HMAC key file must
be available to the token issuer and the SFU. The key and the optional admin
key are never returned to the client.

Example Node.js helper (use fixed binary path and argument arrays; do not use
a shell command string):

```js
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';

const execFileAsync = promisify(execFile);
const HAMI_BINARY = '/usr/local/bin/hami-media';
const HAMI_HMAC_KEY_FILE = process.env.HAMI_SFU_HMAC_KEY_FILE;
if (!HAMI_HMAC_KEY_FILE) throw new Error('HAMI_SFU_HMAC_KEY_FILE is required');

export async function mintHamiToken({ room, userId, role }) {
  if (!['publish', 'subscribe', 'relay'].includes(role)) throw new Error('invalid role');

  const { stdout } = await execFileAsync(HAMI_BINARY, [
    '-mode', 'mint-browser-token',
    '-browser-token-room', room,
    '-browser-token-subject', userId,
    '-browser-token-role', role,
    '-browser-token-ttl', '10m'
  ], {
    env: {
      ...process.env,
      HAMI_SFU_HMAC_KEY_FILE: HAMI_HMAC_KEY_FILE
    },
    timeout: 5000,
    maxBuffer: 16 * 1024
  });

  return stdout.trim();
}
```

The SFU process and the trusted token-issuer process must both be able to
read the same HMAC key. In production, grant that access only to those service
identities (for example, through a dedicated Unix group or separate protected
secret mounts); never make the key world-readable.

The `publish` token includes both `publish` and `subscribe` roles;
the `subscribe` token grants viewer access only. Do not accept `room`,
`role`, or `userId` blindly from the browser—derive them from the
authenticated server-side session and your own authorization rules.
A `relay` token includes `relay` and `subscribe`; issue it only when enabling the
experimental direct-peer path, after your backend has authorized that user to
relay media. It is not a substitute for a `publish` token on the SFU.

The `/rooms/{room}/members` and `/rooms/{room}/events` read APIs
currently carry the subscribe token in the query string. Configure the HTTPS
reverse proxy and application access logs to redact the `token` query
parameter (or omit query strings entirely); do not copy full request URLs
into analytics, traces, or error reports. Tokens are short-lived bearer
credentials even when scoped to one room and role.


## 3. Install the browser SDK in your app

```sh
npm install github:kn33r0s3/hami-media#main
```

```ts
import HamiClient from 'hami-media-client';
```

The package supports CommonJS, ESM and TypeScript declarations. External apps can install from the public Git repository (pin an immutable commit for release builds):

```sh
npm install github:kn33r0s3/hami-media#<commit-sha>
```

The repository's CI packs the actual npm artifact, installs it into a clean temporary consumer, and verifies ESM, CommonJS and TypeScript imports. Hami Live is the Android WebView sample that imports this package; it is not a native Kotlin SDK. Native iOS, native Android, React Native and Flutter clients are not part of this release.

## 4. Publish a live session

```ts
const token = await fetch('/api/live/token', { method: 'POST' })
  .then(response => {
    if (!response.ok) throw new Error('token request failed');
    return response.text();
  });

const stream = await navigator.mediaDevices.getUserMedia({
  audio: true,
  video: { width: { ideal: 720 }, height: { ideal: 1280 }, frameRate: { ideal: 30 } }
});

const publisher = new HamiClient({
  serverUrl: 'https://media.example.com',
  token,
  room: 'live',
  publisherID: currentUser.id,
  viewerID: currentUser.id,
  displayName: currentUser.displayName
});

await publisher.publish(stream);
```

Keep the publisher client and local tracks alive while the live session is
active. On stop or unmount, call `await publisher.leave()`, then stop the
camera/microphone tracks.

## 5. Render a scrolling live feed

The SDK returns a room member list with the tracks registered by each live
publisher. Select the track IDs dynamically; they are assigned by WebRTC and
must not be hard-coded. Camera and microphone are separate tracks: subscribe to
both, or there is no sound.

```ts
const viewerToken = await fetch('/api/live/viewer-token', { method: 'POST' })
  .then(response => response.text());

async function watchPublisher(publisherID: string, video: HTMLVideoElement) {
  const directory = new HamiClient({
    serverUrl: 'https://media.example.com',
    token: viewerToken,
    room: 'live',
    viewerID: currentUser.id
  });

  const { members } = await directory.getMembers();
  const member = members.find(item => item.id === publisherID);
  if (!member?.tracks.length) throw new Error('the publisher is not live yet');

  const client = new HamiClient({
    serverUrl: 'https://media.example.com',
    token: viewerToken,
    room: 'live',
    viewerID: currentUser.id,
    subscriberID: currentUser.id + ':' + publisherID,
    onTrack: (remoteTrack, streams) => {
      video.srcObject = streams[0] ?? new MediaStream([remoteTrack]);
      video.play().catch(() => showPlayButton());
    },
    // For example CONNECTION_FAILED, when a firewall blocks the server's UDP ports.
    onError: error => showMessage(error.code, error.message)
  });

  await client.subscribeTracks(member.tracks.map(track => (
    { publisherID: member.id, trackID: track.id, kind: track.kind }
  )));
  return () => client.leave();
}
```

For a TikTok-style one-at-a-time feed, keep only the visible item's client
active: call its cleanup function before subscribing to the next visible
publisher. For a grid or multi-view layout, use a distinct `subscriberID`
for every active publisher subscription and respect the server's subscriber
admission limit. The bundled [feed example](../examples/feed.html) implements
the one-active-stream pattern.

## 6. Room lifecycle

The configured `HAMI_SFU_ROOM` is created at startup. If
`HAMI_ADMIN_KEY` is set to a secret of at least 32 bytes, your backend can
create, list and delete rooms through the authenticated `/admin/rooms` API.
The admin key must remain server-side. Set process-wide and per-room
publisher/subscriber limits explicitly for the deployment. These are admission
ceilings, not measured safe-capacity guarantees.

## 7. Health and monitoring

- `GET /health`: process readiness response.
- `GET /stats`: aggregate room/publisher/subscriber and media counters.
- `GET /metrics` in browser `serve` mode requires the server-side
  `HAMI_ADMIN_KEY` bearer credential. Do not send this key to browsers or
  expose it in client configuration.
- The separate proof/harness `-metrics-listen` endpoint is loopback-only, as
  described in the configuration guide; do not expose it publicly.
- Keep server logs and deployment alerts. A successful HTTP health request
  does not prove that UDP media is reachable.

## 8. Release gate before public traffic

A developer can integrate the browser SDK and run a local or private-network
test from the procedures above. Do not call the public deployment production
certified until an independent remote device has published and another remote
network has received decoded media through the advertised public ICE address.
If using TURN, separately verify a real NAT-restricted client through relay.
Run the app's security, abuse, resource, and capacity testing before opening
public registration.

Hami-media's current test evidence and remaining gaps are listed in
[docs/known-limitations.md](known-limitations.md). This guide does not turn
unverified remote networking or unmeasured capacity into a pass.
