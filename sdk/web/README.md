`hami-media-client`

Browser WebRTC client for the self-hosted Hami-media SFU.

## Install from this repository

```sh
npm install github:kn33r0s3/hami-media#main
```

The package exposes CommonJS, ECMAScript modules, and TypeScript declarations:

```ts
import HamiClient from 'hami-media-client';
```

Without a bundler, load the browser build from a Hami server or serve the
repository's SDK file as a static asset:

```html
<script src="/sdk/web/hami.js"></script>
<script>
  // window.HamiClient is now available.
</script>
```

## Publish a live stream

Your application backend must authenticate the user and issue a short-lived
Hami token. Never put the HMAC signing key or the admin key in browser code.

```ts
const stream = await navigator.mediaDevices.getUserMedia({
  audio: true,
  video: { width: { ideal: 720 }, height: { ideal: 1280 }, frameRate: { ideal: 30 } }
});

const publisher = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: publishToken,
  room: 'live',
  publisherID: currentUser.id,
  viewerID: currentUser.id,
  displayName: currentUser.displayName,
  onConnectionState: state => console.log('publisher ICE:', state)
});

await publisher.publish(stream);

// When the user ends the live session:
await publisher.leave();
stream.getTracks().forEach(track => track.stop());
```

## Watch a live stream

```ts
const viewer = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken,
  room: 'live',
  viewerID: currentUser.id,
  subscriberID: currentUser.id + ':' + publisher.id,
  onTrack: (track, streams) => {
    videoElement.srcObject = streams[0] ?? new MediaStream([track]);
    videoElement.play().catch(() => {
      // Show a play control when the browser requires a user gesture.
    });
  }
});

const { members } = await viewer.getMembers();
const publisher = members.find(member => member.id === publisherID);
const videoTrack = publisher?.tracks.find(track => track.kind === 'video');
if (!videoTrack) throw new Error('Publisher has no registered video track');

await viewer.subscribe(publisher.id, videoTrack.id);

// On scroll-off, swipe-away, or unmount: releases the server subscription.
await viewer.leave();
```

Use one `HamiClient` per active subscription. For a scrolling feed, keep the
currently visible publisher subscribed, call `leave()` before subscribing to
the next publisher, and use a distinct `subscriberID` for each simultaneous
subscription. The repository's `/examples/feed.html` demonstrates this
single-active-stream pattern.

## Token issuance

The SFU verifies a signed token's room, role, identity, and expiry. Mint
tokens only on a trusted backend or operator host using the same server-side
HMAC key as the SFU:

```sh
HAMI_SFU_HMAC_KEY_FILE=/etc/hami-media/hmac.key \
  /usr/local/bin/hami-media -mode mint-browser-token \
  -browser-token-room live \
  -browser-token-subject user-123 \
  -browser-token-role subscribe \
  -browser-token-ttl 10m
```

For publishers, set `-browser-token-role publish`; that token grants publish
and subscribe permissions. For viewers, use `subscribe`. The signing key
must never leave trusted server-side infrastructure. Your backend should
authenticate the user, choose the room and role itself, run the command
without a shell, and return only the resulting short-lived token to that user.

## Server requirements

The SDK is a client, not the SFU process. Self-host Hami-media separately with
`-mode serve`. Remote browser integration needs all of the following:

1. Serve your application and the HTTP signaling API over HTTPS.
2. Configure `HAMI_SFU_ICE_PUBLIC_IP`, `HAMI_SFU_ICE_PORT_MIN`, and
   `HAMI_SFU_ICE_PORT_MAX` with the server's publicly routable address and
   UDP media port range.
3. Allow and route that UDP range to the Hami host. An HTTPS reverse proxy
   forwards HTTP signaling only; it does not carry WebRTC media.
4. Keep HMAC and admin keys server-side. Use operator-minted tokens for
   remote clients; `/browser-token` is loopback-only.

See [the developer integration guide](../../docs/developer-integration.md)
for a complete server and backend setup.

## Platform support

This package is the **browser JavaScript SDK**. It requires browser WebRTC
APIs and H.264 support for the documented video path. It is suitable for web
apps and browser-based views. It is not an official React Native, Swift,
Android, Flutter, or native mobile SDK. Those clients are not yet supported.

The public-network media path still requires independent remote-device and
NAT/TURN verification. A passing local browser test is not proof of remote
production readiness or a capacity guarantee.
