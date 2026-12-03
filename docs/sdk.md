# SDK status

There is no supported client SDK. `sdk/web/hami.js` is an experimental browser
client for the standalone `-mode=serve` signaling API. It uses separate
publisher and viewer PeerConnections and browser HMAC tokens; never pass the
internal SFU process Bearer token to a browser.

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

iOS/Android SDKs and physical-device testing are not implemented.
