# Hami-media current-code architecture atlas

**Repository:** [kn33r0s3/hami-media](https://github.com/kn33r0s3/hami-media)  
**Branch:** `main`  
**Source snapshot:** `1fac5e3eafd43e00296c9699d91a899a9735f41c`
**Snapshot date:** 11 December 2026

This snapshot reconciles the complete tracked-file and Go test inventories
against `main` at the source SHA above. Incremental notes below remain
historical evidence labels; they do not replace the per-chapter current map.

This is the one whole-repository architecture atlas, divided into linked Markdown chapters for navigation. Read it with the [master track](../MASTER-TRACK.md), which is the only execution roadmap. The atlas describes the source/repository inventory at the pinned commit, including the SFU, room/control lifecycles, feedback/recovery, proof system, packaged browser SDK, direct-peer/LiveState path, Hami Core, prototypes, declarations, tests, scripts, deployment assets, documentation, and evidence. It maps actual repository contents; it does not claim every prototype is production-wired or paraphrase every source statement.

**Incremental T02 working-tree note:** `HamiClient.subscribeTracks` and the
legacy `join` path now discard `ontrack` callbacks from a replaced viewer peer
or after explicit leave. `sdk/web/hami.test.js` exercises both paths using
fake peers; this is not a new remote-network recovery result. The source pin
above remains historical and has not been re-audited.

**Selected ownership corrections (9 December 2026):** Chapters 1, 2, 4 and 5
were reconciled against main commit
`c0cb0b91160676894d4459c2f3c60a2b0f9f7bab` and the restored local work.
Other chapters remain an inventory of the original pinned snapshot.

**Current instruction assets (9 December 2026):** `.github/copilot-instructions.md`
is the standing Copilot charter and `.github/prompts/hami-session-1.prompt.md`
is a reusable first-session prompt. They supplement `AGENTS.md`; the prompt is
for a future session and does not itself execute its audit or work phases.

**Incremental test-inventory note (9 December 2026):** Chapter 10's
`stallgate_test.go` row reflects the V1 CPU-stall test correction and its new
timing-integration test. This incremental fact predates the full current-source
atlas reconciliation.

**Incremental serving-path note (9 December 2026):** Browser `serve`
`/metrics` is admin-authenticated, and join/signaling rate policies are wired
before room acquisition; Chapter 10 lists the route-level regressions.

**Incremental T01 RTCP note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeCrossRoomRTPAndRTCPFeedbackIsolation`, a local Pion
browser-serving regression for two-room RTP/RTCP feedback isolation and room
deletion continuity. Its passing evidence is recorded in the session log.

**Incremental T01 room-churn note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeConcurrentFiveRoomChurn`, a local Pion browser-serving
regression covering concurrent five-room creation, publisher/viewer joins and
leaves, deletion/recreation, room-local RTP, admission cleanup, and
post-recreation media delivery. Its passing normal and focused race evidence is
recorded in the session log. At that checkpoint, T01 remained open for
integrated shutdown drain.

**Incremental T01 shutdown note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeShutdownDrainsActiveRooms`. It exercises two active rooms
through browser token/publisher/viewer handlers, sends PLI/FIR and NACK, then
performs HTTP shutdown followed by the production room-close owner. The test
checks peer/queue/admission/state cleanup and a non-increasing goroutine count;
normal, repeated, race, and full Go-suite results are recorded in the session
log. T01 is complete at local unit/loopback scope.

**Incremental T02 UDP recovery note (9 December 2026):** Chapter 10 now lists
`TestUDPImpairmentMuxDropsOnlySelectedPeerInBothDirections` and
`TestBrowserServeUDPImpairmentReconnect`. The test-only Pion mux wrapper drops
only the selected browser UDP candidate in both directions, while Chromium,
HamiClient, and the production browser-serving handlers exercise actual ICE
disconnection/recovery. Three consecutive runs passed on one Codespaces host.

**Incremental T02 token-refresh note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeTokenRefreshReconnect`. The real Chromium proof uses short-lived
publisher/viewer tokens, the production browser-serving handlers, and the
loopback `/browser-token` endpoint. It verifies fresh-token publisher/viewer
rejoin, stable identities, endpoint counts, and cleanup. The SDK also has
focused expiry, 401, mismatch, and concurrent-refresh tests. This does not
close server-restart or remote-network recovery.

**Incremental T02 server-restart note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeServerRestartRecovery`. The real Chromium proof stops and
restarts the production `serve` process on the same loopback address, verifies
publisher/viewer and event-stream recovery, decoded-frame progress, stable
identity/tracks, one endpoint each, no page reload, and clean cleanup. This
passes only at same-host loopback scope; remote-network recovery remains open.

**Incremental T02 stale-callback note (10 December 2026):** Chapter 11 now lists
the SDK regression that invokes terminal callbacks on replaced publisher and
viewer peers and confirms they cannot start extra reconnects. This is fake-peer
unit evidence only.

**Incremental T03 ICE note (10 December 2026):** Chapter 10 now lists local
production-owner tests for public ICE environment validation and generated
candidate address/UDP-range mapping. The address is reserved documentation
space gathered on a local socket; it is not public-network proof.

**Incremental T06 SDK note (10 December 2026):** Chapter 11 now records the
TypeScript declaration import regression and pinned compiler check. The local
package tarball and CJS/ESM smoke checks do not establish remote installation,
registry publication, or a supported-browser matrix.

**Incremental T02 terminal-failure note (10 December 2026):** Chapter 10 now
lists `TestBrowserServeTerminalFailureReconnect` and the `T02TerminalFailure`
browser branch. It uses the existing test-only UDP impairment mux to hold the
selected Chromium candidate until real ICE `failed`, then restores traffic and
checks real HamiClient publisher/viewer recovery, identity, tracks, media,
cleanup, explicit leave, and bounded retry exhaustion. The gate was attempted
on macOS but Chromium was unavailable, so it does not certify the browser
result.

**Incremental T02 cached-Chromium recheck (10 December 2026):** A later Mac
check found cached Google Chrome for Testing 156.0.8078.4 under Playwright's
`chromium-1248` cache. Two runs each of the server-restart, terminal-failure,
and UDP-impairment recovery tests timed out on CDP `Runtime.evaluate`; S4–S14,
token refresh, and the 69-test SDK control suite passed. This does not certify
the recovery gates or identify the CDP timeout's cause. Details are in
`docs/session-log.md`.

**Incremental T02 failed-peer close diagnostic (10 December 2026):** The
follow-up pre-app wrapper observed `RTCPeerConnection.close()` start but not
complete for the failed publisher in all three macOS/Chrome 156 recovery
scenarios. Publisher heartbeat and a one-shot Runtime probe stopped at that
boundary; browser-level CDP and the viewer remained responsive, and the page
target remained listed. The healthy token-refresh close completed normally.
This identifies a publisher renderer/event-loop stall during native close, not
a CDP-only evaluation issue; Chrome/WebRTC versus SDK-lifecycle attribution is
still unisolated. No recovery scenario passed and production reconnect code was
not changed. Exact evidence is in `docs/session-log.md`.

**Incremental T02 equalized native-close follow-up (11 December 2026):** A
shared test-only synthetic audio/video source and a fresh readiness baseline
produced one pair that passed the comparison gate: matched codec/transceiver
layout, live tracks, host/UDP candidates, failed/disconnected/stable peer state,
baseline-relative RTP deltas within 10%, and failure-to-close timing within
100 ms. Native close returned for both peers; Runtime, Page.getFrameTree,
browser-level CDP, and a post-close heartbeat event were observed. This does
not reproduce the earlier opposite outcomes or prove their cause, and it does
not demonstrate subscriber delivery or decoded-frame recovery. No production
reconnect code changed; T02 remains OPEN.

**Incremental T02 end-to-end recovery revalidation (11 December 2026):**
Real Chromium runs on macOS passed the terminal/disconnected-grace, serve
process-restart, and UDP-interruption browser tests with one publisher and one
viewer. Server RTP counters, viewer audio packets, decoded video frames, stable
identities, viewer reattachment, and endpoint cleanup were verified. The
terminal-named case observed aggregate `connectionState=failed` but ICE
`disconnected`, not ICE `failed`; decoded frames were 320x180. A stale
test-harness subscription reference was corrected; no production reconnect
code changed. This is same-host loopback evidence only and does not close T02
or the remote-network gate. Details are in `docs/session-log.md`.

**Incremental T02 initial-ICE diagnostic note (18 December 2026):** Chapter 10
lists `TestBrowserServeInitialICEFailureReconnect`, a test-only real-Chromium
scenario that holds the initial publisher answer until authenticated STUN
Binding rejection is enabled for its exact ICE agent. Its result artifact now
records fault ordering, rejection counters, and cleanup. The experiment remains
opt-in and unverified; it is not a production recovery PASS or a release gate.

**Incremental SSE chat replay ordering note (18 December 2026):** The
serving path now snapshots recent chat and registers the live SSE queue under
one state lock; chat publication uses the same lock. Chapter 10 lists a
concurrent regression that proves each message is present exactly once across
the replay/live boundary. This is local handler-level evidence, not a public
network or capacity result.

## Chapters

1. [System context, repository topology, startup and room ownership](01-system-process-room.md)
2. [Control plane, live SFU forwarding, feedback, audio and transport](02-control-plane-live-sfu-transport.md)
3. [Proof system, measurement accounting and browser demo](03-proof-benchmark-browser.md)
4. [Direct-peer, Hami Core, adjacent prototypes, CI, deployment and known boundaries](04-direct-core-prototypes-tests-boundaries.md)
5. [Live data-path call map and root Go declaration index](05-live-path-callmap-and-root-go-index.md)
6. [All main.go function groups by responsibility](06-main-go-symbol-groups.md)
7. [Main.go proof/state symbols and Hami Core declarations — part 1](07-main-go-and-hamicore-symbols-part-1.md)
8. [Hami Core, LiveState and offline package declarations — part 2](08-hamicore-livestate-packager-symbols.md)
9. [Go test/benchmark/fuzz declaration inventory — part 1](09-go-test-inventory-part-1.md)
10. [Go test/benchmark/fuzz declaration inventory — part 2](10-go-test-inventory-part-2.md)
11. [Browser JavaScript, Python and shell tool inventory](11-browser-and-scripts-inventory.md)
12. [Repository assets, documentation, evidence, dependencies and source crosswalk](12-repository-assets-crosswalk-dependencies.md)
13. [Full repository inventory, line counts, file dispositions and redundancy audit](13-repository-inventory-and-quality-audit.md)

## Important reading boundary

The atlas is a source-pinned architecture and inventory, not a guarantee that every prototype is production-wired or that Hami has beaten LiveKit. The exact source at the pinned commit remains authoritative for statement-level behavior. No runtime code, tests, configuration, or benchmark protocol is modified by these documentation chapters.

**Incremental Hami Live app note (13 December 2026):** Chapter 11 now inventories `examples/android/hami-live` as an Android WebView consumer of the root `hami-media-client` npm package. The generated SDK bundle is an APK build output; the app does not copy the SDK, embed the Hami Go server, or implement a second WebRTC stack. The Android debug APK build passed on main commit `8181e7b61a0e9e14988df078b86e6cd5d9c466a3`; a physical-device/second-network media run is still required before calling the app streaming-validated.

**Hami Live identity update (14 December 2026):** The Hami Live example now includes its own username/email account sign-up and sign-in plus guest entry, salted scrypt password storage and separate app sessions. These are app-owned demo credentials; Hami Media still sees only the app participant ID and a room-scoped media token. The sample JSON identity backend is single-process and does not supply production recovery, email verification, MFA or durable session storage. The account, room, token and proxy boundaries are covered by 19 local Node tests; Android assembly and external-network media acceptance remain separate.


**Incremental Hami Live application integration (14 December 2026):** Chapter 11 now records the independent app-owned account and room-directory backend under examples/android/hami-live/demo-server. Hami Live owns email/username account records, demo JSON storage, guest/account session issuance and app-room membership/placement. It continues to import the root hami-media-client package as its only media client. The backend provisions rooms and requests scoped tokens through existing Hami Media admin/token interfaces, then exposes only the SDK client routes behind a same-origin proxy. The customer screen supports email/password account creation and sign-in plus guest entry. The JSON database and process-memory sessions are demo-only; external-network audio/video and physical-device acceptance remain open.


**Hami Live rebuilt (26 December 2026):** The notes of 13 and 14 December above describe the earlier app. It now has an SQLite store, permanent rooms with separate broadcasts, and its own list of proven features, `examples/android/hami-live/CAPABILITIES.md`. Chapter 11 has the inventory.

**Incremental Hami Core delivery-intelligence note (19 December 2026):** The
read-only `hami-media core delivery-intelligence` command is wired through
`internal/hamicore/core.go` into
`internal/hamicore/delivery_intelligence.go`. It reads only hash-verified
`delivery_observation` events from the existing Core ledger, reports median
and median absolute deviation for five supported aggregate delivery metrics,
and retains event IDs and source evidence classes. It explicitly blocks
per-viewer sustainable bandwidth, marginal media value per bit,
deadline-weighted packet repair, and topology break-even until the current
telemetry can support those models. Chapter 7 maps the new declarations;
Appendix B maps its five tests. This is a T10 research aid: no RTP hot-path,
SFU forwarding, queue, adaptation, or serving default is modified.


**Receiver-feedback bridge (19 December 2026):** T04's matching
ReceiverReport loss and RTCP-derived RTT samples now flow to an authenticated
nested stats object with a 30-second freshness window. Hami Core's existing
delivery observer records eligible adaptive-subscription counts, fresh
feedback counts, RTT p50/p95 and RTCP fraction-lost p50/p95/max. Multi-room
percentiles use combined raw samples rather than averages of room percentiles.
The sample unit is an adaptive viewer-to-track subscription, not a unique
viewer. This does not establish received goodput or playout quality, and no
live adaptation policy was changed.
