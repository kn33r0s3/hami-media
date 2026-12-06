# SDK status

There is not yet a complete supported SDK ecosystem. The initial Go backend
client in [`sdk/go/`](../sdk/go/README.md) provides room lifecycle, token
issuance, health and aggregate stats APIs. `sdk/web/hami.js` remains an
experimental browser client for the standalone `-mode=serve` signaling API.
It uses separate publisher and viewer PeerConnections and browser HMAC tokens;
never pass the internal SFU process Bearer token to a browser. Its importable
ESM package and TypeScript declarations are in [`sdk/web/`](../sdk/web/README.md).
An initial Node.js backend package with TypeScript declarations is available
in [`sdk/node/`](../sdk/node/README.md) (pre-1.0). The Go package has not been
versioned separately from the repository module.
The local publisher/viewer example is documented in
[`examples/sdk-quickstart.md`](../examples/sdk-quickstart.md).
The runnable Go backend workflow is
[`examples/go-sdk-quickstart/`](../examples/go-sdk-quickstart/): it uses the
Go client to create a temporary room, issue short-lived publisher/viewer
tokens, link to the built-in browser examples, and delete the room on shutdown.
The dashboard and media server must be reachable on the same machine; this
quickstart intentionally accepts loopback media-server URLs only. It is not a
remote-network or TURN validation.
The Go and Node backend clients can include short-lived TURN REST credentials
in signed tokens when configured with a TURN URL and backend-only shared
secret; the shared secret is never included in the token.
Both backend clients now expose authenticated token revocation. Revocation is
process-local, retains only a token hash until expiry (up to 10,000 entries),
and denies future
requests; it does not disconnect already-established PeerConnections and is
cleared on restart. Short token lifetimes and HMAC-key rotation remain the
recovery mechanism for incident-wide invalidation.

Video publishing remains single-encoding by default. The streamer page offers
an opt-in three-encoding H.264 simulcast mode using `base`, `middle`, and
`top` RIDs. A viewer can request a rendition; the router binds that
subscription to one registered RID, and Hami Core reports an exact selection
or a bounded fallback when a requested RID is absent. Switching renegotiates
the viewer connection, requests a keyframe, and exposes the selected RID and
decision inputs to the client.

This path has request-level and selection-policy tests, but it has not yet been
verified in a real browser-to-server media session. Browser encoder support,
actual encoded dimensions/bitrates, keyframe recovery, sustained switching,
and per-viewer network adaptation remain unverified. The current Core decision
uses the viewer's requested RID and registered publisher RIDs only; it does not
yet use viewport dimensions or measured receive bandwidth, and its observations
are not persisted as ledger events. Do not treat this experimental path as a
production SDK or as measured information/CPU savings.

The experimental browser client can maintain multiple independent viewer
subscriptions. Each `subscribe()` result includes a `subscriptionID`; pass it to
`unsubscribe(subscriptionID)` or `switchLayer(layer, subscriptionID)` to affect
only that subscription. `leave()` attempts server cleanup, closes every local
subscription, and stops captured media tracks. `stopPublishing()` stops the
publisher's camera/screen captures as well as its PeerConnection. These
lifecycle paths are covered by Node tests, but still lack validation in a real
browser-to-server media session.

iOS/Android SDKs and physical-device testing are not implemented.
