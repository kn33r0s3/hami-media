# Hami browser client

The package keeps the legacy global/CommonJS client and adds an ESM entry.
ES module consumers can import it from the package root:

```js
import HamiClient, { LAYERS } from 'hami-media-browser-sdk';

const viewer = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken,
  room: 'team-a',
  viewerID: 'viewer-1',
  onTrack(track, streams, subscription) {
    console.log('received', track.kind, subscription.subscriptionID);
  },
});
const first = await viewer.subscribe('publisher-1', 'video-track-id');
const second = await viewer.subscribe('publisher-2', 'video-track-id');
await viewer.unsubscribe(first.subscriptionID);
console.log(LAYERS, second.subscriptionID);
```

In plain browser script-tag deployments, include `hami.js`; it continues to
publish `window.HamiClient`. The ESM entry wraps that same implementation rather
than maintaining a second client. Each subscription owns one PeerConnection and
one subscription ID. Pass the ID when switching layers if multiple
subscriptions are active. `leave()` attempts server cleanup and closes every
local PeerConnection and captured local media track. `stopPublishing()` also
stops the current camera and screen tracks; publishing again requires a fresh
media stream.

The browser client remains experimental: see [`docs/sdk.md`](../../docs/sdk.md)
for the real-browser and media-validation limitations.
