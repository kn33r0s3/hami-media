# Hami-media current-code architecture atlas

**Repository:** [kn33r0s3/hami-media](https://github.com/kn33r0s3/hami-media)  
**Branch:** `main`  
**Source snapshot:** `a8d94f5617a21d33fb2284a9f355cd721a1974ce`  
**Snapshot date:** 8 December 2026

This is the one whole-repository architecture atlas, divided into linked Markdown chapters for navigation. Read it with the [master track](../MASTER-TRACK.md), which is the only execution roadmap. The atlas describes the source/repository inventory at the pinned commit, including the SFU, room/control lifecycles, feedback/recovery, proof system, packaged browser SDK, direct-peer/LiveState path, Hami Core, prototypes, declarations, tests, scripts, deployment assets, documentation, and evidence. It maps actual repository contents; it does not claim every prototype is production-wired or paraphrase every source statement.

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
timing-integration test. This does not refresh the atlas-wide source pin above,
which remains stale relative to current `main`.

**Incremental serving-path note (9 December 2026):** Browser `serve`
`/metrics` is admin-authenticated, and join/signaling rate policies are wired
before room acquisition; Chapter 10 lists the route-level regressions. The
atlas-wide source pin above remains stale relative to current `main`.

**Incremental T01 RTCP note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeCrossRoomRTPAndRTCPFeedbackIsolation`, a local Pion
browser-serving regression for two-room RTP/RTCP feedback isolation and room
deletion continuity. Its passing evidence is recorded in the session log. This
incremental inventory does not move the atlas-wide source pin above, which
remains stale relative to current `main`.

**Incremental T01 room-churn note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeConcurrentFiveRoomChurn`, a local Pion browser-serving
regression covering concurrent five-room creation, publisher/viewer joins and
leaves, deletion/recreation, room-local RTP, admission cleanup, and
post-recreation media delivery. Its passing normal and focused race evidence is
recorded in the session log. At that checkpoint, T01 remained open for
integrated shutdown drain; the atlas-wide source pin above remains stale
relative to current `main`.

**Incremental T01 shutdown note (9 December 2026):** Chapter 10 now lists
`TestBrowserServeShutdownDrainsActiveRooms`. It exercises two active rooms
through browser token/publisher/viewer handlers, sends PLI/FIR and NACK, then
performs HTTP shutdown followed by the production room-close owner. The test
checks peer/queue/admission/state cleanup and a non-increasing goroutine count;
normal, repeated, race, and full Go-suite results are recorded in the session
log. T01 is complete at local unit/loopback scope; the atlas-wide source pin
above remains stale relative to current `main`.

**Incremental T02 UDP recovery note (9 December 2026):** Chapter 10 now lists
`TestUDPImpairmentMuxDropsOnlySelectedPeerInBothDirections` and
`TestBrowserServeUDPImpairmentReconnect`. The test-only Pion mux wrapper drops
only the selected browser UDP candidate in both directions, while Chromium,
HamiClient, and the production browser-serving handlers exercise actual ICE
disconnection/recovery. Three consecutive runs passed on one Codespaces host;
the atlas-wide source pin above remains stale relative to current `main`.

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
unit evidence only; the atlas-wide source pin above remains stale relative to
current `main`.

**Incremental T03 ICE note (10 December 2026):** Chapter 10 now lists local
production-owner tests for public ICE environment validation and generated
candidate address/UDP-range mapping. The address is reserved documentation
space gathered on a local socket; it is not public-network proof. The
atlas-wide source pin remains stale relative to current `main`.

**Incremental T06 SDK note (10 December 2026):** Chapter 11 now records the
TypeScript declaration import regression and pinned compiler check. The local
package tarball and CJS/ESM smoke checks do not establish remote installation,
registry publication, or a supported-browser matrix. The atlas-wide source
pin remains explicitly stale relative to current `main`.

**Incremental T02 terminal-failure note (10 December 2026):** Chapter 10 now
lists `TestBrowserServeTerminalFailureReconnect` and the `T02TerminalFailure`
browser branch. It uses the existing test-only UDP impairment mux to hold the
selected Chromium candidate until real ICE `failed`, then restores traffic and
checks real HamiClient publisher/viewer recovery, identity, tracks, media,
cleanup, explicit leave, and bounded retry exhaustion. The gate was attempted
on macOS but Chromium was unavailable, so it does not certify the browser
result. The atlas-wide source pin remains stale relative to current `main`.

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
