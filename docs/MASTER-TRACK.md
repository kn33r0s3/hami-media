# Hami-media master track

**One canonical execution roadmap for this repository.**
**Owner:** repository owner. **Branch:** main only. **Source/renamed-file baseline:** `a8d94f5617a21d33fb2284a9f355cd721a1974ce`. **Inventory review:** 8 December 2026.
**Mission status:** active; reliability and production proof are incomplete.

## 1. Fixed mission

Build Hami-media into the most dependable self-hosted real-time media engine developers choose instead of LiveKit OSS for the workloads Hami claims to support. It must be correct under failure, straightforward to import and self-host, safe under load, observable in production, and supported by repeatable evidence.

The objective is **developer dependence through reliability**—not a narrow benchmark win, feature-count contest, peer-to-peer experiment, or marketing claim. Hami earns adoption by performing better for a clearly stated workload. It does not promise that every LiveKit user will migrate.

### Fixed product boundary

- **Hami owns:** media transport, SFU forwarding, room/peer media isolation, media signaling, Hami media-token validation, connection lifecycle, resource admission, media feedback/recovery, and media-service operations.
- **The embedding application owns:** accounts, real identity proof, business authorization/entitlements, invites, persistent application rooms/membership, feed ranking, social graph, likes/gifts/comments, moderation policy, billing, and application UI.
- A Hami room is a media-isolation scope, not an application database or social network.
- Default managed live video uses the SFU. Forward compressed RTP; ordinary SFU forwarding must not require video decode, transcode, re-encode, or mixing.
- Hami Core is an adjacent observer/discovery/experiment system, not a per-packet media dependency.
- Direct peer, LiveState, and peer-tree delivery are optional experiments. They must never become a hidden dependency or silently replace the SFU reliability path.

### Fixed capacity goals

These are product requirements, not current certified capacities:

1. **MacBook room-identity target:** provision and maintain at least **5,000 managed room identities** on the reference Apple M5 MacBook (10 cores, 24 GiB RAM). This is a mandatory test target, not a claim of 5,000 active media rooms.
2. **Normal/low-end PC minimum:** provision and maintain at least **1,024 managed room identities** on a normal or low-end supported server. Before certification, name the actual reference PC and record CPU, RAM, OS/kernel, Go version, and storage/network context; do not substitute an invented machine profile.
3. **Per-room media target:** one room must support **10 concurrent publishers and 5,000 viewers** with the agreed media profile and receiver-visible quality gates.
4. **Aggregate active capacity:** support as many simultaneously active rooms as the actual machine and network safely sustain. Derive this from CPU, memory, sockets, file descriptors, UDP buffers, bandwidth/egress, packet rates, queue depth, and measured tail latency. Do not invent a permanent arbitrary product ceiling.
5. Room identity availability and active media capacity are different measurements. Empty identities do not prove active media capacity. One room at 10 publishers and 5,000 viewers does not prove all rooms can run at that load simultaneously.
6. Aggregate load is a measured capacity curve, not a guessed multiplication of per-room limits. Every test records hardware, provisioned rooms, active rooms, publishers, subscribers, traffic profile, and duration.

## 2. Fixed roadmap governance

The mission and ordered subtracks below are fixed. Work progresses in order because later claims depend on earlier foundations.

- Do not create a second roadmap, competing phase list, or parallel architecture plan.
- Do not reorder, delete, rename, or weaken a subtrack or acceptance gate because a test is difficult or a result is inconvenient.
- Status, evidence, blockers, outcomes, and task-level implementation notes may be appended without changing the track.
- A scope, order, or gate change requires the repository owner's explicit decision, a dated change-log entry, and preservation of the previous wording.
- Before each implementation task, name the exact active `Txx` item, its order (T00=1/11 through T10=11/11), the exact scope clause, existing source/test owner, current implementation classification, and acceptance evidence. Carry this anchor into the change record/commit.
- If an idea does not fit the active item, park it in the deferred-idea table under T10 below with its earliest eligible existing track and entry condition. Parking an idea does not authorize early implementation.
- Existing archive/job-list docs remain historical evidence; they do not create parallel current execution tracks.
- Source and tests at current main are authoritative for what exists. The architecture atlas is the navigable whole-repository map. This document is the one route from current repository to mission success.
- A passing test proves only the behavior and environment it exercised. Unit tests do not become remote-device, network, capacity, soak, security, or production certification.

## 3. Evidence vocabulary

| Label | Meaning |
|---|---|
| IMPLEMENTED | Code exists; no test claim implied. |
| PROTOTYPE | Partial/experimental path; not the supported production route. |
| UNIT-TESTED | Focused deterministic regression tests pass. |
| LOCAL-LOOPBACK-TESTED | Actual local processes/peers or local browser path pass; not public networking. |
| REMOTE-DEVICE-TESTED | A real supported browser/device passes a documented device test. |
| REMOTE-NETWORK-TESTED | Client on a separate network connects and delivers media through the documented ICE/TURN route. |
| SOAK-TESTED | Stated workload/duration passes with fault and health sampling and no unexplained failure. |
| CAPACITY-VERIFIED | Specific configuration passes preregistered media, latency, loss, and host-resource gates on identified hardware. |
| SECURITY-REVIEWED | Stated threat model and independent review/test completed; coverage listed. |
| CERTIFIED | All acceptance evidence for a specified product profile is reproducible, versioned, and reviewed. Never use generically. |
| NOT-IMPLEMENTED | Required implementation is absent. |
| UNKNOWN | Repository evidence does not establish the behavior/capacity. |

Every promoted status points to exact commit SHA, environment/hardware, test command, result ID, workload, duration, raw artifact, and reviewer where appropriate. Record failures as carefully as passes.

## 4. Ordered subtracks — the only execution path

### T00 — Repository truth, architecture map, and change control

**Purpose:** know the system before touching it; keep one accurate repository map and prevent duplicate implementations.

**Owners:** AGENTS.md, llms.txt, current-code architecture atlas, docs/source-manifest.json, scripts/source-manifest.py, CI, source, tests, and docs.

**Required scan before every code change:**
1. Confirm current main HEAD and inspect the working tree; preserve user changes and never force-push.
2. Read this master track and relevant atlas chapters.
3. Search the full repository for the behavior and related symbols, interfaces, handlers/routes, flags/env vars, config fields, resource owners, workers, queues, state fields, SDK methods, call sites, and tests.
4. Inspect full implementation, callers/callees, ownership, lifecycle, errors/cleanup, and tests. Search every runtime mode: implementation in a proof mode, test helper, internal prototype, or m7h-sfu does not prove it exists in browser-facing serve.
5. Classify as already implemented, partially implemented, present only in another mode, experimental/test-only, or absent. Record exact source/tests before adding anything.
6. Extend the existing owner subsystem where appropriate. A second room manager, router, signaling stack, lifecycle manager, queue, token system, or SDK API needs an explicit architecture decision.
7. For a bug, add/extend a failing regression test first. For a feature, prove tests reach the production owner path.
8. Update affected implementation, declarations, CommonJS/ESM exports, OpenAPI, examples, tests, docs, source manifest, and atlas. Do not update unrelated interfaces.
9. Run applicable test layers and record exactly what did and did not run. Promote status only as far as evidence supports.

**Exit:** atlas is pinned to current source; file/function/test maps cover repo; production paths and prototypes are distinguishable; source manifest is clean; agent instructions enforce the scan. T00 remains a maintenance gate checked before every later subtrack.

### T01 — SFU correctness, room isolation, and forwarding core

**Purpose:** make the default SFU path correct and isolated before optimizing or expanding capacity.

**Owners:** main.go, rooms.go, room_runtime.go, serve.go, sfu_mux.go, adaptation.go, and existing router, isolation, room-runtime, forwarding, slow-viewer, and media tests.

**Scope:** publisher/track registration and removal; room-local router/runtime; subscriptions; packet fan-out; independent bounded subscriber queues; immutable shared RTP payload fan-out with header/extension copies only where mutation requires isolation; RTP ownership/copying; peer/room admission; concurrent join/leave/delete; room draining; publisher/viewer lifecycle cleanup; no cross-room packet, presence, or feedback leakage. Preserve the compressed-RTP fast path and the existing per-subscriber bounded queue model while fixing correctness.

**Exit:** concurrent room churn is correct; every exit path cleans endpoints and releases admission; one slow viewer cannot stall a healthy viewer; no cross-room tracks/RTCP; shutdown leaves no orphan tracks, queues, peers, or goroutines; normal forwarding remains compressed RTP without mandatory decode/transcode/mix. Test proof-server and browser serve paths separately where both exist.

**Today:** T01's six exit requirements are supported by unit and local-loopback evidence: selected endpoint cleanup/admission paths, slow-viewer isolation, compressed H.264/Opus payload forwarding, two-room RTP/RTCP feedback isolation and deletion continuity, five-room concurrent churn/recreation, and integrated shutdown of two active browser-serving rooms. The shutdown regression verifies the HTTP shutdown/room-close sequence, closed peers and queues, released admission, empty room state, and an exact non-increasing goroutine count. Evidence is recorded in [session-log.md](./session-log.md) and checkpoint commit `ca238c34328843822c75ff83a91087d1541ecf3d`. T01 is COMPLETE at unit/local-loopback scope; this does not certify public-network behavior or production-safe capacity, which remain later-track work.

### T02 — Session lifecycle, signaling, reconnect, and recovery

**Purpose:** survive ordinary interruptions without ghost sessions, duplicate publishers, leaked admission, or manual repair.

**Owners:** serve.go, session_resume_helpers_test.go, signaling.go, peer_signal.go, sdk/web/hami.js, and current tests. The proof-only reconnect helper is not the browser SDK lifecycle.

**Scope:** explicit leave vs unexpected loss; PeerConnection state; idempotent server cleanup; grace policy; ICE restart/rejoin; bounded backoff/jitter; safe renegotiation; preserve local tracks and identity; stale-callback suppression; concurrent-retry suppression; token refresh/expiry; publisher/viewer recovery; server restart behavior. Publisher rejoin with the same identity must not leave stale registrations/tracks or duplicate admission, and every cleanup/retry path must be idempotent. The existing failed-registration retry regression is not a substitute for a real HamiClient/browser rejoin test.

**Exit:** actual HamiClient integration tests cover loss/recovery/terminal failure; no duplicate session/admission; client retry agrees with server grace/identity; explicit leave never reconnects; token expiry/refresh is safe; reconnect works against real server and second device/network. Fakes alone do not close this track.

**Today:** The server has production cleanup (15-second `Disconnected` grace; immediate `Failed`/`Closed` cleanup). `HamiClient` now has opt-in terminal rejoin and a 16-second disconnected grace followed by bounded exponential retries, reuses the existing room, identity, token, stream, and selected viewer tracks, and releases the old publisher/viewer endpoint before replacement. A new SDK regression invokes stale `failed`/`closed` callbacks on both replaced publisher and viewer peers and confirms no extra peer or signaling request; this is fake-peer unit evidence, not a browser result. A test-only Pion `ice.UDPMux` wrapper drops datagrams for one selected browser UDP candidate without requiring `CAP_NET_ADMIN`; three consecutive Chromium runs through the production browser-serving handlers observed real `disconnected` ICE states, publisher replacement, viewer reattachment, decoded-frame recovery, stable identities, one publisher/subscriber endpoint, and explicit cleanup. A separate Linux Chromium run passed after the harness's CDP readiness window was extended from five to 30 seconds. The natural UDP-interruption recovery acceptance gate is now PASS at same-host loopback scope. `HamiClient` also supports an explicit application-supplied `tokenProvider`; expired tokens and 401 responses refresh once, concurrent refreshes share one result, and replacement tokens are checked for room, subject, role, and expiry. A real Chromium run through the production browser-serving handlers and loopback token-mint endpoint passed for publisher and viewer expiry/rejoin with stable identities and endpoint cleanup. The token-expiry/refresh acceptance gate is now PASS at same-host browser/loopback scope. A real `serve` process termination/restart on one Linux host passed with Chromium: the publisher/viewer rejoined without page reload, room-event membership rehydrated, decoded frames resumed, identities/tracks remained stable, endpoint counts stayed at one each, and explicit leave drained both endpoints. The server-process restart gate is now PASS at same-host loopback scope. The second-device/separate-network gate is **BLOCKED**: cached Chrome for Testing 156.0.8078.4 is available on this Mac, but there is no verified independent client network, public HTTPS/ICE route, or public TURN relay available; the current GitHub CLI token lacks Codespaces access. Owner approval for real-phone/mobile-data field testing is also absent. Remote NAT/TURN remains unverified. T02 remains OPEN. Evidence is in [session-log.md](./session-log.md) and [known-limitations.md](./known-limitations.md).

**13 Dec 2026 exact-main CI and aggregate-disconnect correction (TEST):** At commit `4207559bdf27683a65ec5286beac52169e9799f0`, GitHub Actions run [49105699772](https://github.com/kn33r0s3/hami-media/actions/runs/49105699772) completed all three jobs successfully: standard check, loopback integration, and browser recovery. The SDK suite passed 73/73; full Go tests and full race tests passed; fuzz smoke passed all five repository fuzz targets for ten seconds each; `go vet ./...`, formatting, source-manifest validation, atlas coverage (13 chapters/16 local links), and leak scan (307 files/0 leaks) passed. The two aggregate-disconnect regression tests first failed on commit `3494df4e7bc87a0d1050749192a2ad97f3e54900` because aggregate-only `connectionState=disconnected` did not start grace or schedule recovery. The existing HamiClient lifecycle owner now keeps its 16-second grace active while either ICE or aggregate PeerConnection state is disconnected, cancels only after both recover, and preserves immediate aggregate `failed`/`closed` recovery. Four headless-Chrome tests passed through the production browser-serving path with synthetic media: token refresh, full serve restart, UDP interruption, and aggregate terminal-failure recovery. The retained artifact recorded 320x180 decoded video in restart/UDP/terminal scenarios. Terminal recovery was triggered by aggregate `connectionState=failed`; native `iceConnectionState=failed` was **not observed**. These are same-host loopback TEST results, not remote-device, Internet, mobile, 720p, capacity, or production certification. T02 remains OPEN for genuine native ICE-failed recovery and second-device/separate-network acceptance; approval 7.9 remains pending. Exact evidence and artifact digest are in [session-log.md](./session-log.md).

**11 Dec 2026 macOS same-host revalidation:** `TestBrowserServeTerminalFailureReconnect`, `TestBrowserServeServerRestartRecovery`, and `TestBrowserServeUDPImpairmentReconnect` passed once each in Chrome for Testing 156.0.8078.4 with the synthetic audio/video fixture and production HamiClient recovery path. Each baseline had one publisher, one subscriber, two tracks, two track subscriptions, increasing server RTP counters, and viewer audio/video progress. Publisher identity, viewer reattachment, server ingress/forwarding, decoded-frame and audio-packet resumption, and cleanup were observed. The terminal-failure-named case reached aggregate `connectionState=failed` while `iceConnectionState=disconnected`; recovery followed the existing disconnected grace, so no `iceConnectionState=failed` result is claimed. The viewer reported 320x180 decoded frames; this is not 720p or remote-network evidence. A stale test-harness viewer-client reference was corrected; production reconnect code was not changed. Exact commands, outputs, and hashes are in [session-log.md](./session-log.md). T02 remains OPEN on the second-device/separate-network gate.

**11 Dec 2026 current-main rerun:** At `5439f9ebe70f23698bd6c3869560553263d8c5fe`, the ordinary browser baseline, server-restart recovery, UDP-impairment recovery, and scoped-token expiry/refresh passed on macOS/arm64 with Chrome for Testing 156.0.8078.4. The recovery baselines had one publisher, one subscriber, two tracks, two subscriptions, and advancing RTP counters. Restart recovery restored 52 audio packets, 133 video packets, and 30 decoded frames; UDP recovery restored 100 audio packets, 61 video packets, and 60 decoded frames, preserving identities and endpoint counts and draining endpoints on leave. The token test refreshed both publisher and viewer tokens, preserved identities, and cleaned endpoints; its recovery trigger closes the peer and dispatches a synthetic event, so it is token-refresh evidence only, not a genuine ICE transition. The separate forced-close reconnect-only test exited 1: the viewer frame telemetry advanced, but its `videoEl.currentTime` predicate stayed at zero and a later CDP evaluation timed out. This synthetic-trigger test is inconclusive and is not classified as a production defect or recovery pass. UDP impairment observed genuine `iceConnectionState=disconnected` transitions; the longer interruption reached aggregate `connectionState=failed` while ICE remained disconnected. This rerun does not demonstrate `iceConnectionState=failed`. That earlier recovery rerun did not repeat the strict terminal-failure scenario. SDK and focused Go/race tests passed. No production code changed. Same-host TEST evidence only; separate-network and genuine ICE-failed gates remain open. Exact commands, outputs, and hashes are in [session-log.md](./session-log.md); T02 remains OPEN.

**11 Dec 2026 terminal-failure acceptance attempt:** The requested `TestBrowserServeTerminalFailureReconnect` ran once on the current main SHA with Chrome for Testing 156.0.8078.4 and exited 1. Its baseline passed with one publisher/subscriber, two tracks/subscriptions, increasing RTP, and 30 decoded viewer frames. During impairment the browser reached ICE `disconnected` and aggregate `connectionState=failed`, but never `iceConnectionState=failed`; HamiClient recorded the disconnected grace schedule (16-second default, 120-second test extension), with no failed-state handler event or recovery request. Publisher/viewer rejoin, post-recovery identity preservation, and recovered media therefore were not demonstrated. No duplicate endpoint counts were observed; explicit leave suppression and cleanup passed, with zero final endpoints. This is a failed terminal-ICE acceptance gate, not evidence of a production defect. The genuine failed-state and separate-network gates keep T02 OPEN. Full result, telemetry, and hashes are in [session-log.md](./session-log.md).

**11 Dec 2026 Chromium 1248 strict rerun:** At `5439f9ebe70f23698bd6c3869560553263d8c5fe`, the requested five-minute strict test ran once on macOS/arm64 with Chrome for Testing 156.0.8078.4 and exited 1. The baseline passed with one publisher/subscriber, two tracks/subscriptions, and 52 audio packets, 31 video packets, and 30 decoded frames at the viewer. The selected candidate pairs were host/host over UDP. The targeted publisher impairment counted 621 dropped reads and 120 dropped writes. Chromium transitioned to ICE `disconnected`; ten seconds later aggregate `connectionState=failed`, while `iceConnectionState` remained `disconnected` through the 90-second observation. HamiClient recorded the disconnected grace timer (16-second request, 120-second test extension), but received no ICE-failed event and started no reconnect. Publisher/viewer recovery, post-recovery identity/track stability, and resumed media were therefore not demonstrated. Endpoint counts never exceeded one publisher/subscriber and two tracks/subscriptions; explicit leave prevented further publisher requests, cleanup completed, and final counts were zero. No production code changed; this failed acceptance result does not establish a production defect. T02 remains OPEN. Exact command, result, telemetry, and hashes are in [session-log.md](./session-log.md).

**11 Dec 2026 genuine ICE-failed observation:** A stricter test-only run first passed the real publisher/viewer/media baseline, then dropped UDP for the publisher's selected candidate. The browser transitioned to `iceConnectionState=disconnected`; the HamiClient handler received that state and its test-only 16-second grace timer was extended to 120 seconds. About 10 seconds later aggregate `connectionState` became `failed`, while ICE remained `disconnected` through the 90-second observation window. No real ICE `failed` event or recovery was observed. Explicit leave drained the endpoints and stopped retries. The focused run therefore failed its genuine-ICE gate; it does not prove a production defect or recovery from ICE `failed`. No browser state was faked and no production reconnect code changed. Exact transition timeline, validation, and evidence hashes are in [session-log.md](./session-log.md). T02 remains OPEN.

**11 Dec 2026 real mobile-data preflight:** The user reports the phone is ready on mobile data with Wi-Fi off, but no phone or cross-network test was run. Both existing Hami `serve` processes bind only to `127.0.0.1` (`:18080` and `:18081`); neither has public ICE configuration, and the current session and server environments have no public ICE/TURN settings. There is no HTTPS listener on 443 or TURN listener on 3478/5349. The visible `cloudflared` URL-mode process targets a local Python model-gateway service on `:11435`, not a verified Hami-media route; no public hostname was verified. The router did not advertise UPnP IGD, its HTTP/HTTPS admin UI did not respond, and the router WAN/public IPv4 and CGNAT status remain unknown. No public IP echo service or external UDP probe was used. The existing tunnel options do not satisfy media ingress: this `cloudflared` is 2026.9.1 (Quick Tunnel email restriction requires 2026.9.2 and Quick Tunnels do not support SSE), while installed ngrok 3.39.11 documents HTTP/S, TCP, and TLS endpoints but no UDP endpoint. Browser `serve` defaults to loopback ICE and HTTP; `/browser-token` is loopback-only, and HTTPS alone does not carry SFU UDP media. Approval register item 7.9 still has no dated entry. T02 remains OPEN. Detailed local evidence and hashes are in [session-log.md](./session-log.md); exact private LAN values are kept only in the `/tmp` preflight report, not this tracked document.

**10 Dec 2026 terminal-failure harness:** `TestBrowserServeTerminalFailureReconnect` and `T02TerminalFailure` now extend the test-only UDP impairment mux with a real-browser `failed` ICE state and real HamiClient recovery path. The harness verifies replacement peers, stable room/participant identity and tracks, decoded-frame progress, endpoint/admission cleanup, explicit leave, and no signaling retry after leave. Unit/bounded-exhaustion coverage passed 66/66 browser SDK tests and focused Go/race checks. The Chromium gate was attempted with a built `/tmp` server binary but Chromium was absent at `/nonexistent/Chromium.app/Contents/MacOS/Chromium`; the harness exited before browser startup. This attempt does not pass real-browser terminal-failure or separate-device/network acceptance.

**10 Dec 2026 Mac recheck:** At `708855c16d1bbe6ba0e21bb06e0096ba5de5fac6`, the 63-test SDK suite, focused Go lifecycle/token/signaling tests and their race run, vet, build, manifest checks, and leak scan passed on macOS/arm64. No real-browser scenario ran on this Mac: the existing E2E harness requires Chromium/CDP, and its configured Chromium executable is absent. Firefox and Safari are installed, but the repository does not define a supported-browser matrix; neither is counted as tested. This does not extend the same-host Codespaces evidence or close any T02 gate. Exact commands and evidence hashes are in [session-log.md](./session-log.md). Evidence record: commit `4e562b8874915a1f965daf8731fb82148b39233f`.

**10 Dec 2026 cached-Chromium recheck:** Correction: the previous Mac note's
“no Chromium executable” wording referred only to the harness's configured
`chromium-1243` path. A separate cached Playwright `chromium-1248` executable
is available and reports Google Chrome for Testing
156.0.8078.4 (arm64). With that binary, two independent runs each of the
server-restart, terminal-ICE-failure, and UDP-impairment recovery tests failed
at a CDP `Runtime.evaluate` timeout; no target-detach, target-crash, or runtime
exception was recorded. The S4–S14 browser control, token-refresh browser test,
and 69-test SDK suite passed with the same browser. This confirms the browser
is available but does not establish recovery or a root cause for the CDP
timeouts. T02 remains OPEN and its local changes are not ready to commit.
Exact commands and log hashes are in [session-log.md](./session-log.md).

**11 Dec 2026 matched native-close fixture:** A test-only moving canvas source
and fresh media-readiness baseline made one HamiClient/direct-WebRTC failed
publisher pair pass the 10% RTP-delta, peer-state, codec/layout, transport, and
failure-to-close timing gates. Both native closes returned; page and browser
CDP probes responded. The previous opposite result was not reproduced, but the
single pair does not prove a root cause. It included no subscriber or forwarded
media, so it is not recovery evidence. No production reconnect code changed;
T02 remains OPEN. Details and hashes are in [session-log.md](./session-log.md).

**10 Dec 2026 failed-peer close diagnostic:** Follow-up instrumentation wrapped
`RTCPeerConnection.close()` before application code and issued one bounded
synchronous `1 + 1` Runtime probe after each recovery window. All three
macOS/Chrome 156 recovery runs observed the failed publisher send
`/publisher/leave` successfully and enter native `close()` without a matching
completion event; no replacement peer or `/publisher` request followed.
Publisher heartbeat and page Runtime responsiveness stopped at that boundary,
while browser-level CDP and the viewer page remained responsive. The healthy
token-refresh control closed its connected peers normally. This classifies the
observed failure as a publisher renderer/event-loop stall at native
`RTCPeerConnection.close()`, not a CDP-only evaluation problem; Chrome/WebRTC
versus SDK-lifecycle attribution remains unisolated. None of the three recovery
scenarios passed. Production reconnect code was not changed. T02 remains OPEN;
exact commands, exit codes, hashes, and control results are recorded in
[session-log.md](./session-log.md).

**11 Dec 2026 per-agent UDP strict rerun (TEST):** The test-only Pion mux
impairment was scoped to the publisher ICE ufrag and counted both packet
directions: 621 dropped reads and 40 dropped writes; the viewer agent counted
zero drops. The real publisher/viewer baseline passed with stable identities,
advancing server media counters, and decoded viewer media. Chromium reached
publisher ICE `disconnected` at `16:36:27.118Z`; at `16:36:37.119Z` aggregate
`connectionState` became `failed` while ICE remained `disconnected`. HamiClient
observed aggregate failure with `peerICEState=disconnected` and emitted its
real reconnect-begin event. The strict gate stopped before recovery because no
genuine `iceConnectionState=failed` occurred. Rejoin, replacement identity,
and recovered media were not demonstrated. Both explicit leaves completed;
all impairment-agent and endpoint/track/subscription counts returned to zero.
The targeted test exited 1; this is a failed genuine-ICE gate, not evidence of
a production defect. No production ICE or reconnect behavior changed. The
separate-device/mobile-network gate remains untested and T02 remains OPEN.
Exact commands and artifact hashes are in [session-log.md](./session-log.md).

**11 Dec 2026 aggregate-failure recovery follow-up (TEST):** The targeted real-Chromium test now continues after the browser's aggregate `connectionState=failed` event without treating it as ICE-specific failure. Publisher ICE became `disconnected` at `17:00:33.121Z`; aggregate state became `failed` at `17:00:43.120Z` while ICE remained `disconnected`. HamiClient's aggregate-failure handler and reconnect-begin event ran, followed by `/publisher/leave` and `/publisher` requests. The publisher-only filter counted 619 dropped reads and 40 dropped writes; the viewer counted zero and remained connected. The replacement publisher used a new, unimpeded ICE agent; the old publisher and viewer agent states were removed. Publisher and viewer identities and two-track selections were preserved, viewer audio/video packet counters increased, decoded frames advanced from 30 to 60 at 320x180, and server ingress/forwarding resumed. Explicit leave suppressed further signaling; automatic cleanup returned impairment agents and publisher/subscriber/track/subscription counts to zero. `aggregateFailureRecoveryPass=true`; Chromium never emitted `iceConnectionState=failed`, so `genuineICEFailed=false` and genuine-ICE recovery remains NOT PASS. T02 remains OPEN for genuine ICE-failed and second-device/separate-network gates. Exact command, result, telemetry, and artifact hashes are in [session-log.md](./session-log.md).

**11 Dec 2026 selective STUN-Binding experiment (TEST):** A test-only Pion mux mode scoped to one local ICE ufrag dropped Binding requests while forwarding non-Binding traffic; the viewer's separate agent recorded zero drops. Chromium reached ICE `disconnected` and then aggregate `connectionState=failed` with ICE still `disconnected`. The real HamiClient aggregate-failure handler and reconnect-begin path ran, publisher and viewer recovered, media resumed, identities/tracks remained stable, and explicit/automatic cleanup returned endpoint and impairment counts to zero. `aggregateFailureRecoveryPass=true`; `genuineICEFailed=false` and `genuineICEFailureRecoveryPass=false`. The selected Binding filter therefore demonstrated aggregate-failure recovery, not ICE-specific failed-state recovery. T02 remains OPEN for genuine ICE-failed recovery and the separate-device/separate-network gate. Exact command, counters, result, and hashes are in [session-log.md](./session-log.md).

**11 Dec 2026 isolated genuine-ICE observation (TEST):** An opt-in test-page interception deferred only the original publisher's aggregate-failure call to `_beginMediaReconnect`, while still invoking HamiClient's state handler and leaving the browser's native ICE listener unchanged. On Chrome for Testing 156.0.8078.4, both baseline candidate pairs were succeeded and nominated host/host UDP. The publisher reached ICE `disconnected` at `18:10:58.216Z` and aggregate `connectionState=failed` at `18:11:08.092Z`; the aggregate handler ran and the test recorded its reconnect deferral. No `iceConnectionState=failed` occurred within the 90-second observation, so no HamiClient ICE-failure reconnect, peer replacement, or recovery-media assertion was reached. The normal aggregate-recovery path was intentionally deferred in this isolated run and is not counted as a pass. Binding requests dropped: publisher 151 reads / 26 writes, zero responses; forwarded non-Binding packets: 444 reads / 164 writes; viewer drops: zero. Explicit leave and automatic cleanup passed with zero active impairment agents and zero publisher/subscriber/track/subscription counts. `aggregateFailureRecoveryPass=false`; `genuineICEFailed=false`; `genuineICEFailureRecoveryPass=false`. This is a bounded negative observation, not a production failure finding. T02 remains OPEN for genuine ICE-failed recovery and separate-network acceptance. Exact command, artifacts, and hashes are in [session-log.md](./session-log.md).

**12 Dec 2026 current-main browser recovery rerun (TEST):** At `5439f9ebe70f23698bd6c3869560553263d8c5fe`, the three existing Chromium scenarios—server restart, terminal failure, and UDP impairment—passed individually on macOS/arm64 with Chrome for Testing 156.0.8078.4 and production HamiClient, using the synthetic audio/video fixture. Baselines had one publisher/subscriber, two tracks/subscriptions, and advancing media; recovery preserved identities, replaced/rejoined peers where needed, resumed server RTP and viewer audio/video/decoded-frame counters, and cleanup drained endpoints. During server restart, the old peers reached ICE `disconnected` at `08:57:06.565Z` and aggregate `failed` at `08:57:16.563Z/.564Z`; replacements connected. In terminal failure, publisher ICE became `disconnected` at `08:58:14.267Z`, aggregate state `failed` at `08:58:24.267Z`, and the instrumented HamiClient aggregate-failure recovery path began at `.268Z`; `aggregateFailureRecoveryPass=true`. In UDP impairment, the first 8-second interruption recovered on the same publisher peer; the longer interruption reached aggregate `failed` at `08:59:54.206Z` while ICE remained `disconnected`, then publisher/viewer replacement recovered media. None of the three runs observed native `iceConnectionState=failed`; `genuineICEFailed=false` and `genuineICEFailureRecoveryPass=false` remain the terminal scenario's results. These are same-host loopback TEST results with synthetic tracks, not genuine ICE-failed or remote-network evidence. T02 remains OPEN. Exact commands, states, counters, outputs, and hashes are in [session-log.md](./session-log.md).

**17 Dec 2026 exact-main CI #408 and authenticated STUN-rejection diagnostic (TEST):** At commit `fedb6da88e2a7bca7f509a430e64c24b7369b426`, GitHub Actions run [#408](https://github.com/kn33r0s3/hami-media/actions/runs/50124581920) completed all four jobs successfully. Required headless-Chromium scenarios passed token expiry/refresh, `serve` process restart, UDP interruption, and aggregate terminal-failure recovery through the production browser-serving handlers and HamiClient. In the required aggregate case, the browser reached aggregate `connectionState=failed` while `iceConnectionState=disconnected`; the real HamiClient aggregate-failure recovery path began after 139 ms, publisher and viewer rejoined with identities/tracks preserved, audio/video packet progress resumed, decoded media recovered, explicit leave stayed closed, and automatic cleanup removed all old agents/endpoints. `aggregateFailureRecoveryPass=true`; this is same-host synthetic-media loopback evidence, not native ICE-failed or remote-network proof.

A separate **non-gating** diagnostic used the test-only authenticated `binding-reject` mode. The artifact confirms the publisher agent was enabled and rejected 166 authenticated STUN Binding requests. Chromium still transitioned to aggregate `connectionState=failed` while native `iceConnectionState` remained `disconnected`; no native ICE-failed event, HamiClient `ice-failed` recovery trigger, peer replacement, or post-fault media recovery was observed in that isolated case. The result records `genuineICEFailed=false`, `genuineICEFailureRecoveryPass=false`, and `automaticCleanupPassed=true`. Its Go test exited 1; the workflow step is marked non-gating with `continue-on-error`, so the browser job remains green without relabeling the diagnostic. This is a bounded negative browser/runtime observation, not evidence of a production reconnect defect. **T02 remains OPEN** for native ICE-failed acceptance and second-device/separate-network testing; owner approval 7.9 remains pending. The retained artifact is `hami-t02-browser-recovery-fedb6da88e2a7bca7f509a430e64c24b7369b426` (SHA-256 `fdf13f932cced13004489a4503857b6f718aec61cbe59ca115b4427d284c2f24`).

**26 Dec 2026 legacy subscription rejoin regression (UNIT-TESTED in isolated working tree):** On base `1161d8ea1e4be89f4fcc71d00000f67473b41059`, the public SDK `subscribe()` path failed viewer recovery because `_recoverMediaPeer` dropped the stored legacy-transceiver mode. The regression observed 12 unnecessary roster lookups when metadata was unavailable. Recovery now reuses the existing mode alongside the selected track and requested layer, preserving the original two-transceiver negotiation, room and viewer/subscriber identity, and releasing the old endpoint before rejoin. The focused regression failed before the fix and passed afterward; all 79 browser SDK unit tests passed. This is fake-peer SDK unit evidence, not a native ICE-failed or separate-network acceptance pass. T02 remains OPEN. See [session-log.md](./session-log.md).

### T03 — Public Internet connectivity, ICE, STUN, TURN, and network deployment

**Purpose:** remote clients connect through home, office, mobile, and restrictive networks.

**Owners:** ice.go, turn.go, platform files, security.go, auth.go, serve.go, deployment examples, SDK RTC config, ICE/TURN tests.

**Scope:** public ICE address and UDP range; STUN; TURN allocation and short-lived REST credentials; direct UDP; TURN UDP relay; fallback where UDP is blocked (TCP/TLS only where implemented and proven); reverse-proxy HTTPS for signaling/SSE; firewall, NAT, mapping, IPv4/IPv6, DNS, certificates.

**Exit:** remote publisher/viewer on separate networks exchange real A/V; relay candidate/allocation observed when forced; blocked-direct-UDP cases use a supported relay or fail with explicit reason; expiry, credential, network-change, and relay shutdown tests; multiple NAT profiles and at least one real mobile network. Owner-approval field tests remain blocked until approved.

**Today:** Public ICE address/UDP-range configuration is production-wired in `serve.go`; TURN UDP and REST credentials are production-wired through the separate `turn-server` mode, browser-token claims in `auth.go`, and token-derived SDK RTC config. The SDK also accepts caller-supplied `rtcConfiguration`. Local TEST evidence on macOS/arm64 includes configuration parsing/failure cases and an actual Pion candidate gather proving that the configured host address and UDP range reach the generated candidate; the address is RFC 5737 documentation space and the socket remains on the local host. A prior local run recorded UDP and TCP relay-media tests passing; the later focused T03 audit reran UDP media and TCP/TLS listener-handshake tests, but not the TCP media test. TLS evidence is handshake-only. These are unit/loopback tests, not public connectivity; TURN/TLS media and public/external reachability have not been verified. An opt-in private network mode (`HAMI_SFU_ICE_PRIVATE_NETWORK`) serves trusted LANs; it is tested on one machine and proves nothing about public connectivity. On 25 December 2026 real Chromium pages published and played video and audio through this Mac's private address, and both sides left and rejoined. The two-device LAN run was attempted once that day and is INCOMPLETE: the server listened on the Mac's private address and the Mac published its real camera and microphone, but no viewer joined within seven minutes, so the session stopped itself. A passing run would add second-device evidence for T02, but it cannot close T03, which requires separate networks.

**Production boundaries:** `stunICEConfiguration` has no production call site; applications can supply their own STUN servers through `rtcConfiguration`, but Hami does not manage or advertise a STUN service. The standalone `turn-server` mode wires optional TCP and TLS listeners through `HAMI_SFU_TURN_TCP_LISTEN` and `HAMI_SFU_TURN_TLS_LISTEN`; TLS requires configured certificate and key files. TCP relay media has a local test and prior recorded pass. TLS is verified only through listener-handshake coverage, not TURN allocation or media. Do not claim public reachability or tested blocked-UDP/TLS fallback. `security.go` TLS helpers are tested locally, while browser `serve` remains plain HTTP behind the documented external HTTPS proxy. No public certificate scan, firewall/NAT mapping test, or remote media run was performed.

T03 remains **OPEN** until a publisher and viewer on separate networks exchange real audio/video, a forced remote TURN allocation/relay pair is observed, multiple NAT profiles and a blocked-direct-UDP case are exercised, and at least one real mobile network passes. The real-phone/mobile-data field test is blocked pending approval `7.9`. Local T03 regression and documentation changes are in commit `1a0be26b3da2b0ac7fb1e6f0febc06545dce1024`; exact commands and evidence hashes are in [session-log.md](./session-log.md). Local evidence does not close the remote gates.

### T04 — Media correctness, loss recovery, quality, and adaptation

**Purpose:** maintain timely, intelligible media under loss, reordering, jitter, rate/publisher changes, and slow viewers.

**Owners:** main.go, adaptation.go, profiles.go, codecs.go, timing.go, latency.go, stallgate.go, faultinject.go, impairment.go, plus test-only fixtures `audio_ext_prototype_test.go` and `latency_measure_test.go`; forwarding/assembler/retransmit/NACK/slow-viewer/layer/audio/timing tests.

**Scope:** RTP order/sequence/timestamp/frame boundaries; packet cache/horizon; NACK/PLI/FIR and upstream write correctness; keyframe recovery; late/reordered packets; RID/layer switching at safe frame boundaries; bitrate adaptation; queue deadlines; slow-viewer containment; H.264 profiles/parameter sets; H.264 multi-slice picture grouping (count one picture/access unit, not one frame per slice/NAL); Opus continuity; A/V sync; equivalent original/retransmitted packet accounting. SRTP replay protection stays enabled in ordinary production builds.

**Exit:** repeatable loss/delay/jitter/reorder/bandwidth matrices; missing frames recovered or explicitly shed with bounded impact; stale frame never blocks later frames; healthy viewers remain healthy when one slows; measured layer-switch continuity; A/V and audio meet preregistered limits; decoded-frame/playout browser evidence supplements packet tests.

**Today:** broad local packet/frame/NACK/queue/adaptation coverage exists. On source revision `73b875b8e12d139dcbf672db9742deb6d3eed64f`, focused deterministic Go tests passed on macOS, including selected race runs, and the bounded local PCMU forwarding matrix passed all 12 trials; exact commands and evidence hashes are in [session-log.md](./session-log.md). These are unit/loopback TEST results, not WAN quality or decoded browser playout. WAN impairment/bandwidth matrices, real decoded-frame continuity under loss, preregistered A/V and audio thresholds, long-session evidence, and complete congestion control are not certified. Verified codec scope remains documented H.264/Opus; do not infer VP8/VP9/AV1.

### T05 — Resource model, 5,000 MacBook rooms, 1,024 low-end PC rooms, active multi-room capacity

**Purpose:** make room availability and active media capacity measurable, predictable, and safely admitted.

**Owners:** rooms.go, room_runtime.go, limits.go, capacity.go, resources.go, platform_*.go, main.go, host preflight, capacity/room tests, load/soak scripts. The test-only `observability_prototype_test.go` is not part of live capacity/metrics wiring.

**Measurement ladder:**
1. Registry/runtime create/list/stats/use/delete/recreate with zero participants: at least 5,000 identities on the reference M5 MacBook and at least 1,024 on the named normal/low-end PC. Record heap, RSS, goroutines, file descriptors, create/list/delete latency, concurrency, and cleanup.
2. Active idle signaling/presence/SSE connections measured separately from empty room records on both hardware classes.
3. One room at target: 10 publishers + 5,000 viewers, with real media and receiver-visible frame/audio quality.
4. Multiple media-active rooms at increasing aggregate load, recording per-room and process totals.
5. Noisy-neighbour/failure runs: high-rate next to low-rate room, slow subscribers, mass join/leave, publisher restart/rejoin, room deletion, network impairment, and soak.
6. Repeat on both hardware classes and a remote network before making general capacity claims.

**Exit:** at least 5,000 room identities create/list/use/delete on the named M5 MacBook and at least 1,024 on the named normal/low-end PC without leaks or cross-room contamination; clear per-room policy; the 10-publisher/5,000-viewer per-room media target passes on named hardware; aggregate capacity curve has safe headroom and abort limits; CPU/RAM/RSS/goroutines/FDs/socket/UDP pressure/packet rates/egress/queue/drop/p95/p99/recovery stay within preregistered gates. Empty-room success and active-media success are separate evidence rows.

**Today:** code sets a 5,000 room-identity ceiling and creates Pion room runtimes lazily. Existing evidence includes a Codespaces run on source revision `a00e4d6d7d32384472083b6ba8d70a4b395d792b` for 5,000 empty identities and 100 initialized empty runtimes, plus an older M5 run on `ead1aa9536abf7e0508b30c9c55704ec53a2ccea`. The M5 result predates changes to `room_runtime.go` and `limits.go`; the Codespaces host is not a named low-end PC or the reference M5. A current M5 repeat was not started on 10 Dec 2026 because preflight found 5,187.50 MiB used swap, above the documented 512 MiB limit, despite 81% system-wide free memory. No capacity/load test ran; details and safe unit-test results are in [session-log.md](./session-log.md). The 1,024-identity low-end PC run remains unverified. Current serve process defaults remain 100 publishers and 500 subscribers, with per-room limits inheriting those caps when unset; they do not yet satisfy the 10+5,000 per-room target. Single-room high-viewer proof is not browser serve or multi-room capacity proof.

**Owner's stage order (25 December 2026):** one room at 150, 300, 500, 1,000 and then 5,000 viewers, on Linux with a separate load generator. These are targets, not results; none has been run on Linux. Do not skip a stage or the swap preflight. By arithmetic from the 720p30 test clip, video needs about 1.4 Mbps per viewer with packet overhead. A gigabit link therefore covers 500 viewers (about 690 Mbps) but not 1,000 (about 1.4 Gbps), and 5,000 need about 6.9 Gbps. Stages above 500 also need the process subscriber limit raised from its default.

### T06 — Developer SDK, integration, and importability

**Purpose:** make Hami straightforward to adopt and embed as the media service behind real applications.

**Owners:** package.json, sdk/web, examples, docs/sdk.md, docs/developer-integration.md, docs/agent-integration.md, docs/api.md, openapi.yaml, AGENTS.md.

**Scope:** browser SDK lifecycle/types/entrypoints; install/version discipline; publish/subscribe discovery; per-subscription cleanup; backend token issuer; error semantics; reconnect; vertical-feed/multi-participant examples; browser matrix; deployment contract. Native Flutter/Swift/Kotlin/React Native SDKs are future subprojects after browser stability. An embeddable Go SFU library is a separate architecture decision; current server is a standalone executable.

**Exit:** clean external sample installs; ESM/CJS/TS imports work; backend issues scoped tokens; supported browsers publish/subscribe; recover and cleanup correctly; server deploys using docs; implementation/types/OpenAPI/examples/docs have no drift.

**Today:** package metadata, `HamiClient.VERSION`, and SDK docs agree on v0.5.0. On this Mac, the 64-test browser SDK suite passed; a 19-file `npm pack` tarball installed in a clean temporary consumer with working CJS/ESM imports; and TypeScript 7.0.2 package-import checks passed for both the repository and installed tarball after fixing duplicate declaration exports. The real supported-browser matrix, remote GitHub/registry installation, and registry publication remain open. Native SDKs and a Go SFU library are absent. DirectPeer/LiveState/PeerTree exports are experimental.

### T07 — Security, operations, deployment, and supportability

**Purpose:** operators can deploy, monitor, upgrade, drain, debug, and secure Hami.

**Owners:** auth.go, security.go, admin.go (production room create/list/delete only), limits.go, turn.go, room_runtime.go, serve.go, resources.go, deploy/, observability/ configs, release scripts, operational docs. `admin_test_helpers_test.go`, `room_state_helpers_test.go`, and `observability_prototype_test.go` are test-only scaffolding, not serving moderation, participant state, webhook, or metrics/readiness/shutdown implementations.

**Scope:** trust/role claims; secret loading/rotation; request size/rate; admin exposure; token leakage; TURN credential lifetime; TLS and UDP runbooks; metrics/readiness/alerts; logs; startup/shutdown; resource preflight; upgrade/rollback; vulnerability scans and release provenance.

**Exit:** threat model covers signaling, identity, isolation, admin, TURN; independent review/pen test where approved; readiness fails for critical dependencies; shutdown drains rooms/peers; metrics explain capacity/failure; clean Linux deployment from docs; backup/restore/rollback documented.

**Today:** scoped tokens, admin, limits, metrics/readiness/shutdown helpers, systemd/Caddy examples, deployment upgrade/rollback steps, and secret-file guidance exist. Browser `serve` now requires `HAMI_ADMIN_KEY` for `/metrics` and applies the existing per-IP/per-subject join and signaling limits before room acquisition; route-level tests cover those paths. Deploy docs now require the HMAC key file to be owned and mode `0600`, and operator docs distinguish browser `/health` from the bearer-protected M7-H readiness route. Normal and race suites, focused T07 normal/race tests, vet/build, browser SDK tests, and leak scan pass on the local Mac after the concurrent-worktree compile fix. The M7-H inherited metrics route and separate proof/harness metrics listener are loopback-only; the inherited route is not Bearer-protected. This does not prove independent security review, a clean Linux deployment, SLOs, or every environment. External pen test and certain field tests need explicit approval in docs/approval-register.md.

### T08 — Multi-node placement and high availability

**Purpose:** extend proven single-node service to multiple hosts without losing room correctness/recovery.

**Owners:** multinode_prototype_test.go + multinode_test.go, room_runtime.go, rooms.go, signaling, auth, observability. Current multinode code is an in-process model.

**Scope:** durable placement; shared/control state; node health/drain; cross-host signaling/media relay; ownership/fencing; failure detection; recovery/rejoin; capacity placement; rolling upgrade; regional routing.

**Exit:** separate server processes on separate hosts exchange/relay media; placement/failover preserve isolation/auth; killed-node recovery works for remote clients; durable state reconciles; no claim based on in-memory simulation. Do not start before T01–T07 establish reliable single-node service and operations.

### T09 — Matched LiveKit OSS verification, release decision, adoption proof

**Purpose:** decide with evidence where Hami is better than LiveKit OSS and whether developers can safely choose Hami.

**Owners:** docs/benchmark-preregistration.json, docs/livekit-comparison-oss.md, campaign status, scripts/compare-livekit.py, benchmark runner, validated result artifacts, release docs.

**Scope:** preserve preregistered claims/win bars; preregister expanded comparison before testing. Pin LiveKit release and Hami commit; same Linux host/OS/kernel/NIC/network/load-generator, codec and profile, resolution, actual encoded FPS, bitrate, keyframe interval, packet profile, publishers/viewers/rooms, ramp, duration, warm-up, and instrumentation. The media file's actual FPS/frame count/bitrate must match the declared profile and delivery gate; a mismatch blocks the experiment. Repeat with raw logs and run-to-run uncertainty. Compare CPU and RSS normalized by successfully receiver-delivered Mbps, plus raw CPU/RSS, delivered bitrate, p95/p99, frames, drops, recovery, isolation, reconnect, soak, deployment, SDK/API, and operations.

**Benchmark integrity blocker:** the frozen `docs/benchmark-preregistration.json` currently describes a 302/302 frame gate for a 5-fps clip while labeling the top layer 720p30 at 1.2 Mbps; `docs/livekit-comparison-oss.md` contains a separate 720p30 / 2.5 Mbps draft workload. These specifications must not be blended or run as if they match. Keep the frozen JSON and win bar unchanged. Before any comparison, add a dated, append-only amendment in the existing T09 comparison record that reconciles the source clip metadata, FPS/frame-count gate, bitrate, resolution, and trial settings. Freeze that amendment before collecting results.

**Exit:** matched/reproducible; counters and delivery denominators semantically equivalent; at least three stable trials or the exact preregistered design; no changing win bar after results; publish wins and losses; test developer product requirements, not only single-room density. Claim only a specific advantage against a specific version/workload. Never call lower CPU/RSS a win when delivered media quality or successful receiver throughput is lower.

**Today:** LiveKit OSS v1.13.11 is pinned in reference material, but comparison remains pre-benchmark and campaign records a Linux/amd64 hardware blocker. Existing Hami high-viewer results are not matched runs. The protocol mismatch above is an additional stop condition. No overall win is established.

### T10 — Optional differentiators and research (downstream only)

**Purpose:** pursue Hami-originated advantages after default SFU reliability, only where measurements show meaningful benefit.

**Owners:** internal/hamicore, sdk/web/hami-direct.js, sdk/web/livestate.js, sdk/web/peertree.js, direct-media tests and experimental proof modes.

**Scope:** Hami Core discovery/ledger; direct peer; bounded state replication; peer-tree/relay scheduling; alternate packet-copy/forwarding; codec-specific improvements. Candidates for investigation, not promises.

**Exit:** prior-art/architecture review; falsifiable hypothesis; bounded experiment; explicit authorization; independent control/baseline; resource/failure analysis; measured benefit after network/CPU costs; default SFU fallback; production safeguards/rollback. Research cannot weaken T01–T09.

**Deferred idea backlog (parked candidates, not implementation authorization):**

| Candidate | Earliest eligible existing track | Status / entry condition |
|---|---|---|
| Signed over-the-air update and staged rollout mechanism | T07 — security, operations, deployment | PARKED. Do not start before T07. Reuse the existing release/deploy owners; require signed artifacts, health gates, staged rollout, rollback, and operator control. |
| IP multicast transport or multicast-assisted delivery | T10 — optional differentiators and research | PARKED. Do not start before T10. First prove supported network reachability, group membership, encryption/isolation, receiver compatibility, failure behavior, and an explicit SFU fallback. It must not silently replace the default SFU. |
| Native Android WebRTC client and minimal integration example | T06 — Developer SDK, integration, and importability | PARKED. Hypothesis: a native Android client can interoperate with the existing `serve` SDP/HMAC/member/leave contract in both Android-publisher → browser-viewer and browser-publisher → Android-viewer directions. Existing owners are `serve.go` (`/publisher`, `/viewer`, member discovery and leave), `auth.go` (scoped token verifier), and the `main.go` SFU router; no Android implementation exists. Entry: only after T02–T05 exit gates and browser stability in T06 are satisfied, with an owner-selected pinned Android WebRTC SDK and its license recorded. Acceptance: both directions deliver real camera/microphone media with receiver audio and decoded-frame counters advancing, then leave with zero publishers, subscribers, tracks, and subscriptions. Real-phone/mobile-data evidence requires approval 7.9; no public infrastructure is authorized here. |
| Zero-Media-Transfer (A: Wi-Fi/radio signal-assisted reconstruction) | T10 — optional differentiators and research | PARKED. Hypothesis: radio/PHY-layer channel telemetry or local AP signals can assist receiver-side packet/media reconstruction without central SFU re-transmission. Existing owners: `internal/hamicore` (`directmedia.go`), `main.go` SFU fallback. Entry: only after T01–T09 close and prior-art/information-theoretic review; physical-layer entropy limits apply (arbitrary camera video cannot be reconstructed from zero information). Acceptance: controlled experiment vs SFU baseline with receiver quality and explicit SFU fallback. |
| Zero-Media-Transfer (B: Device compute + cached assets/models + compact state updates) | T10 — optional differentiators and research | PARKED. Hypothesis: for deterministic/scene/avatar/UI workloads, bounded state snapshots (`internal/livestate`, `sdk/web/livestate.js`) plus pre-cached device assets/models can reduce central SFU egress below continuous video streaming. Note: `HamiLiveState` is not a video codec and cannot reproduce arbitrary camera footage from text alone. Entry: only after T01–T09 close. Acceptance: measured egress savings, receiver fidelity, failure/resync recovery, and default SFU fallback. |
| Zero-Media-Transfer (C: Router/edge-network infrastructure-generated or relayed media) | T10 — optional differentiators and research | PARKED. Hypothesis: router/local-edge nodes (`T08` cascade / `sdk/web/peertree.js` / `internal/hamicore`) can offload or synthesize/relay edge media closer to viewers without breaking room isolation or auth. Entry: only after T01–T09 close (`T08` multi-node foundation required). Acceptance: measured CPU/egress/p99 improvement over central SFU with fencing, NAT/firewall safety, and SFU fallback. |
| Hami Distributed Media Synthesis (HDMS: E01–E07 hardware endpoints + edge gateway + shared scene reconstruction) | T10 — optional differentiators and research | PARKED (unproven hypothesis). Hypothesis: real-time media can minimize normalized dimensionless cost $J = \alpha \frac{B}{B_0} + \beta \frac{C_p}{C_{p,0}} + \gamma \frac{C_v}{C_{v,0}} + \delta \frac{C_e}{C_{e,0}} + \lambda \frac{L}{L_0}$ subject to hard minimum fidelity, audio intelligibility, A/V sync, and reliability constraints by keeping endpoints on hardware capture/decode (`E01`), shifting adaptation/synthesis/caching to a Hami Edge Gateway (`E02`), sharing scene state $M(t) = G(S_0, \Delta S(t), A(t))$ (`E03`, evaluated on two separate tracks: faithful reconstruction vs perceptual reconstruction, never conflated without evidence), using adaptive local multicast (`E04`, RFC 9119-aware with unicast fallback), edge neural compression (`E05`), adaptive representations (`E06`), and Pion vs alternate transport baselines (`E07`). Existing owners: `main.go` (Pion SFU fallback), `internal/hamicore`, `internal/livestate`, `sdk/web/livestate.js`, `sdk/web/peertree.js`. Entry: only after T01–T09 close (and `T08` for edge/multi-node). Acceptance: 1-publisher / 1-edge / 2-viewer milestone then stepped load measuring publisher/viewer/edge CPU+RAM+energy, per-segment bytes, end-to-end latency, FPS/fidelity, audio sync, and loss recovery without replacing the default SFU fallback. |
| Media of all connections on one UDP port | T03 — public network | PARKED. Hypothesis: one open port removes the most common deployment failure. Owner: `serveICEPeerSettings`. Entry: the Linux send path is measured, because all connections would share one socket. |
| UDP GSO for the packets of one frame | T05 — capacity | BLOCKED on a Linux host. Hypothesis, method and limits: `docs/load-test.md`, "Linux send path experiment". Owner: `nackWorker`. |
| Pause video that no viewer shows | T04 — media quality | PARTLY DONE at the owner's request (25 December 2026): the SDK option `pauseUnwatched`, off by default, stops video without subscribers; the protocol and security review of the message is done. Still PARKED: pausing video that is subscribed but hidden, so that a hidden tile costs no viewer bandwidth and returns within 500 ms. Owners: `sdk/web/hami.js`, `serve.go`. Entry: a phone and a real network have tested the option. |
| One packet stream between an origin and an edge server | T08 — multi-node | PARKED. Hypothesis: traffic between servers grows with servers, not viewers. Owner: the cascade prototype. Entry: one-server capacity is measured on Linux. |

Add other out-of-track ideas to this table only, with a falsifiable hypothesis, earliest eligible track, existing owner, and entry condition. Do not create a separate backlog or roadmap.

**Today:** prototypes/local experiments exist. No peer-tree or direct-media result is production reliability or matched LiveKit SFU proof.

## 5. Current baseline — 10 December 2026

| Subtrack | Current classification | Already present | Gap before exit |
|---|---|---|---|
| T00 Repository truth | COMPLETE — reconciled inventory, source manifest, atlas coverage and CI verified | V2 complete; V3 verified at `a00e4d6d7d32384472083b6ba8d70a4b395d792b`; atlas pinned to source snapshot `09dbce11c64e37d5589286e61c6b3eff0b0736b5`; GitHub Actions `ci` run `48798781707` passed on that commit | Refresh the atlas inventory and pin whenever tracked source ownership or tree contents change |
| T01 SFU correctness | COMPLETE — UNIT-TESTED / LOCAL-LOOPBACK-TESTED | Checkpoint `ca238c34328843822c75ff83a91087d1541ecf3d`; Pion router, room runtimes, isolation, bounded queues, NACK/retransmit, slow-viewer handling, compressed H.264/Opus forwarding, two-room browser-serving RTP/RTCP feedback isolation, five-room concurrent churn/recreation, and active-room browser-serving shutdown drain | No remaining T01 gate. Remote media and production-safe capacity are not certified; see T03/T05 |
| T02 Session lifecycle | PARTIAL — same-host Chromium proofs pass; remote gate BLOCKED | Current-head UDP impairment, token refresh, server restart, and aggregate-connection-failure recovery proofs; decoded-frame recovery, stable identity/tracks, endpoint cleanup, and one endpoint of each kind | Genuine ICE-`failed` recovery, second-device/separate-network recovery, remote/NAT/TURN recovery, full browser matrix |
| T03 Public network | PARTIAL — local ICE/TURN tests pass; public gate BLOCKED | ICE configuration, credentials, UDP/TCP relay-media tests, TLS listener handshake, invalid credentials, relay allocation/shutdown, restart helpers; relayed media outlives its short credential (26 December 2026) | Two-device LAN run with a private address (attempted, INCOMPLETE: no viewer joined); public HTTPS/ICE route, reachable UDP/TCP media, TURN/TLS media, real remote publisher/viewer receipt, restrictive-network TURN and owner-approved mobile field test |
| T04 Media quality | PARTIAL — deterministic local tests pass; remote/browser gates OPEN | Source revision `73b875b8e12d139dcbf672db9742deb6d3eed64f`; focused frame/RTP/NACK/retransmit/queue/layer/bitrate/timing/impairment tests, selected race runs, and a 12-trial local PCMU forwarding matrix; frozen-video and slow-viewer recovery regressions, and viewer start from shared history, fewer pauses on simulated slow networks and opt-in pausing of unwatched video (25 December 2026); evidence in `docs/session-log.md` | WAN impairment/bandwidth matrix, decoded browser playout under loss, preregistered A/V/audio thresholds, long-session evidence, and complete congestion-control proof |
| T05 Capacity | PARTIAL — prior identity/runtime evidence; current M5 repeat BLOCKED by swap preflight; active capacity UNKNOWN | Codespaces run at `a00e4d6d7d32384472083b6ba8d70a4b395d792b`: 5,000 empty identities, 100 initialized empty runtimes, and five-room churn; older M5 run at `ead1aa9536abf7e0508b30c9c55704ec53a2ccea`; 10 Dec 2026 capacity-policy unit tests passed | Repeat current-source registry/runtime tests on the M5 after swap-clean preflight; 1,024 on a named low-end PC; 10+5,000 real serve profile; aggregate active-room curve and receiver-visible resource gates; Linux CPU confirmation BLOCKED until the owner provides a Linux host and a separate load generator (`docs/load-test.md`) |
| T06 SDK/integration | PARTIAL — local package and type-import validation pass; browser/remote-install gates OPEN | Commit `9d17e0e3dcd8619736922c997ea59991bedc633b`; evidence in `docs/session-log.md`; v0.5.0 package/runtime/docs aligned; 64 SDK tests; 19-file npm pack; clean temporary tarball install; CJS/ESM and TypeScript imports. 25 December 2026 working tree: SDK recovery regressions and TypeScript `nodenext` imports. 26 December 2026 working tree: Hami Live rebuilt as a complete reference application, with real-browser journeys ([state per feature](../examples/android/hami-live/CAPABILITIES.md)) | Real supported-browser matrix, remote GitHub/registry install path, registry publication; no native/Go library |
| T07 Security/ops | PARTIAL — local controls pass; independent review BLOCKED | HMAC roles, admin, limits, metrics/readiness, shutdown, secret and TLS tests, and zero-leak scan; bounded requests and event streams, viewer identity and TURN peer rules, forwarding counters and working alert rules (25 December 2026); server program without foreign files, relay limited to the SFU, backup and rollback steps for Hami Live rehearsed on a Mac (26 December 2026) | Approved external penetration test, remote deployment, SLO/runbook evidence, and a Go toolchain with the fixes for the four standard-library vulnerabilities that `govulncheck` reports |
| T08 Multi-node | PROTOTYPE — in-process tests pass | Registry drain, placement spread, cascade delivery, failure/recovery tests | Separate processes/hosts, durable state, cross-host media, fencing, and killed-node remote recovery |
| T09 LiveKit | BLOCKED — preregistration conflict | Pinned v1.13.11, frozen JSON, comparison script and exact missing-input record | Owner profile choice, second hardware class, separate load generator, real network, matched trials/counters |
| T10 Research | PROTOTYPE | Hami Core, DirectPeer, LiveState, PeerTree, alternate media experiments | Measured benefit, prior-art/control experiment, authorization, fallback and safeguards |

### Repository and code inventory (source baseline `a8d94f5617a21d33fb2284a9f355cd721a1974ce`)

The complete tracked-file and line inventory is maintained in the [architecture atlas, Appendix I](current-code-architecture-atlas/13-repository-inventory-and-quality-audit.md). Its counts were taken from the live `main` Git tree and fetched file contents, not estimated from directory names.

| Inventory measure | Audited value | Interpretation |
|---|---:|---|
| Tracked files | 428 | Includes source, tests, docs, scripts, deployment assets and retained evidence |
| Tracked bytes | 4,381,974 | Git tree byte total; not runtime memory use |
| Tracked directories | 48 | Git tree directories |
| Go files | 121 | All Go packages, test files and test-only prototypes |
| Go lines (all files) | 70,684 | Counted as source lines with the final newline excluded by convention |
| Non-`_test.go` Go files | 48 / 45,107 lines | Code included in ordinary package builds; not all of it is in the serve path |
| `_test.go` files | 73 / 25,577 lines | Unit, integration, benchmark, fuzz and test-only prototype code |
| Source-manifest entries | 350 | Excludes the manifest itself and `results/` |
| Retained result files | 77 | Dated evidence under `results/`; not runtime inputs |
| Browser end-to-end harness | 1,300 lines | `test/browser_e2e.mjs`; not a native-device/WAN certification |
| Main executable source | 18,422 lines | `main.go`; CLI, proof harness and SFU implementation are still concentrated here |
| Hami Core | 23,268 Go lines | 18,297 implementation + 4,971 tests; separate experimental command/package, not the serving media path |
| LiveState | 682 Go lines | 307 implementation + 375 tests; adjacent state-channel helper, not video transport |
| Main research report | 1,904 lines | `REPORT.md`; evidence/history, not runtime code |

Ten files totaling **1,739 lines** were reclassified from ordinary Go source files into `_test.go` files because repository-wide symbol/reference checks found them only in tests: audio extension helpers (273), client-error validation helpers (75), latency measurement helpers (94), CDN simulator (117), FFmpeg test helpers (31), in-process multi-node prototype (389), recording prototype (227), reconnect-loop fixture (63), standalone WHIP prototype (112), and observability/readiness/logging prototype (358). Their contents and tests were preserved; this prevents test-only types from being included in the ordinary production package build. The rename does **not** make these features production capabilities.

A second boundary cleanup removed the remaining participant/track/session/message test model from the live room object. `rooms.go` (255 LOC) now owns only the room registry and room-runtime/drain lifecycle; `room_state_helpers_test.go` (349 LOC) holds the participant/track/metadata model, fake resume store, and in-memory message bus for tests. `admin.go` (134 LOC) now exposes admin authentication and room create/list/delete only; `admin_test_helpers_test.go` (245 LOC) holds the unmounted moderation/webhook test harness. These are two test-only support files, not new production features. The test inventory therefore contains 12 support/helper files in total: the ten reclassified files above plus these two `_test.go` files.

The source manifest contains 350 non-result file hashes. The remaining tree accounting is 77 retained `results/` evidence files plus the manifest itself: 350 + 77 + 1 = 428. The manifest intentionally excludes `results/` and itself.

Exact-blob comparison found no duplicated production-source blobs. Identical blobs were limited to zero-byte vet outputs and identical short leak-scan outputs repeated under different historical test-run IDs. Those run records remain separate for provenance. This proves byte identity only; it does not claim that semantically similar functions or overlapping abstractions are absent. Any further deduplication must be driven by call-graph and behavior review.

### Measured evidence — do not overgeneralize

- Capacity docs record a separate single-logical-room H.264 proof path, including strict passes at 20 publishers × 8,000 viewers and a failure at 20 × 10,000 on the reference Mac loopback wall. This is not browser serve, multi-room, remote-device capacity, or a LiveKit match.
- A local test covers 100 empty room runtimes; it does not prove 5,000 room availability or media capacity.
- Synthetic browser tests cover small numbers of rooms/participants; they do not prove public NAT/TURN or sustained production noisy-neighbour behavior.
- Local Pion disconnect tests cover server cleanup; they do not prove client reconnection.
- Every old result artifact remains bound to recorded code SHA, machine, parameters, and test method. Do not silently apply it to a new commit.

## 6. Dependency order and immediate execution

**T00 → T01 → T02 → T03 → T04 → T05 → T06 → T07 → T08 → T09**

T10 is downstream and cannot bypass any prior gate. Documentation maintenance and independent test work may run in parallel only when they do not change implementation order or collide in the same subsystem.

**Immediate work:** the source/file baseline is `a8d94f5617a21d33fb2284a9f355cd721a1974ce`; the full inventory, test-file index and track ownership crosswalk are recorded in [the repository audit](current-code-architecture-atlas/13-repository-inventory-and-quality-audit.md). Ten files were moved out of the ordinary Go build (1,739 LOC), and two additional `_test.go` files now hold the isolated room/admin models. Continue through T01 in the fixed order; do not advance on code presence alone. When T02 is reached, extend the existing HamiClient publish/subscribe lifecycle. Do not create a second SDK or treat `session_resume_helpers_test.go` or `room_state_helpers_test.go` as browser reconnect.

## 7. Definition of success

A developer installs the supported SDK, authenticates through their own trusted backend, deploys Hami, provisions rooms, publishes and views real media from different networks, recovers from ordinary transport faults, isolates rooms/slow participants, monitors and drains safely, and operates within measured resource limits. Room availability and per-room capacity are verified separately from aggregate active capacity.

The supported profile, limits, browser/device/network matrix, operational procedures, and evidence are published. A matched comparison demonstrates where Hami is better and where it is not. The default SFU path works reliably without optional peer-assisted delivery.

**The destination is fixed. Only implementation and evidence status move forward.**

## 8. Prompt-installed verification queue (subordinate to T00–T10)

This queue records the V1–V14 tasks supplied for this session; it is not a
second roadmap and does not change the ordered T00–T10 execution path. Each
task must be carried out under its existing owner track, and a queue entry
never authorizes bypassing a track gate, owner decision, hardware requirement,
or approval. Evidence labels preserve the provenance in the supplied task
prompt; they do not mean the acceptance gate has passed. Record actual
commands, exit codes, and evidence artifacts when work is performed.

1. **V1 — Verify reported P0/P1 defects** — parent tracks: T01 (SFU
   correctness) and the existing owner track for any confirmed security
   defect. **Evidence: REPORTED.** Verify the pooled-packet lifetime panic,
   reported security gaps, and Hami Core leak/race claims against current
   source and tests. Add a failing regression before fixing each confirmed
   bug; preserve existing room manager, router, SFU, and Core boundaries.
   **Acceptance:** `go vet ./...` and `go test -race -count=20 ./...` pass,
   or every confirmed defect has a reproduced failing regression, a narrowly
   scoped fix, and passing after-evidence; unconfirmed claims are reported as
   such, not fixed speculatively.
   **Status (updated 9 Dec 2026): COMPLETE via the alternative evidence
   route.** The initial source review did not have an audit artifact that
   substantiated the reported security gaps. Subsequent owner-reviewed route
   inspection confirmed that browser `serve` exposed `/metrics` without
   admin authentication and that the existing `joinRateLimits` policy was
   not connected to publisher/viewer joins or peer signaling. Route-level
   regressions failed before the fix: unauthenticated metrics returned 200,
   over-limit joins reached SDP handling, and peer signaling accepted
   requests beyond the per-IP policy while its separate subject limiter
   rejected earlier than the documented account policy. Browser `serve` now
   requires `HAMI_ADMIN_KEY` for `/metrics`, enforces join/signaling limits
   using the signed token subject and TCP peer IP before room acquisition,
   and fails closed if auth identity or the client address is unavailable.
   The existing rate limiter also evicts expired keys. See the V1
   fail-before/pass-after records.

   The interrupted repository race-20 attempt is still **INCOMPLETE**, not a
   pass. Its preserved JSON log is
   `/tmp/hami-v1-646356a-race20-progress.jsonl` (24,215,991 bytes; SHA-256
   `947e23e83aa6a1a97f6f8c082ce946bec0d38feabc4c8d9edda2353106f974b3`).
   It contains nine timing-dependent CPU-stall test failures and the
   heap-budget cancellation-ordering regression, and stops during
   `TestSFUTURNRelayCarriesMedia` without a final package result. The
   CPU-stall policy test now uses injected measurements; the separate real
   timing test remains observational and does not prove reliable
   CPU-starvation detection. The heap monitor now cancels before publishing
   its error. A later one-repeat repository race command was also stopped
   before output and has no recorded exit code; the previous session note
   incorrectly identified the preserved progress JSON as its empty log, so
   its exact empty-log path is not asserted here.

   The documented alternative route is satisfied: each confirmed V1 defect
   has fail-before, narrow-fix, and pass-after evidence, while the pooled
   packet panic, Hami Core leak/race claims, and reliable CPU-starvation
   detection remain unconfirmed or unproven and are explicitly recorded as
   such. The bounded package race checks, focused regressions, normal full
   suite, vet, and build passed in their recorded runs; those results do not
   certify all concurrency behavior or production security. This closes V1
   only. At the 9 Dec 2026 checkpoint, T01 room-isolation, forwarding,
   shutdown, and network-evidence requirements remained open and V2 was not
   authorized. See `docs/fail-before-pass-after-register.md` and the 9 Dec
   2026 session log.
   **Local evidence commit:** `a81f593d26113079d267ec82df62b5c46db3f43e`
   (not pushed).

   **Dated clarification (10 Dec 2026):** the preceding paragraph preserves
   the historical 9 Dec 2026 status. The canonical T01 section and status
   table now record T01 COMPLETE at unit and same-host loopback scope, while
   remote media and production-safe capacity remain gated under T03/T05.
   T02 is OPEN with same-host browser evidence and a blocked remote-network
   gate. V2 is therefore authorized under T00; its execution does not change
   the fixed T00-to-T10 order or close any later track.
2. **V2 — Exclude build binaries from the source manifest** — parent track:
   T00. **Status: COMPLETE at the source-manifest build-artifact boundary.**
   The exact canonical source revision `b2af5d69b87b971b92f76e207f654db208733a77`
   was verified independently on macOS and Linux. On macOS/arm64, Go 1.27.4
   built the Hami Core and test binaries as Mach-O 64-bit ARM64, both output
   paths were ignored by Git, and the three focused manifest tests plus
   manifest checks passed before and after the builds. On Linux/amd64, Go
   1.27.4 built both artifacts as ELF, both paths were ignored by Git, and
   the same focused tests and manifest checks passed. The Linux validation
   also passed `go vet ./...`, `go build ./...`, 63 browser SDK tests, fuzz
   smoke, and leak scan; normal and race Go suites passed with only
   `TestClusterDWHIPFFmpegEncoderAttempt` excluded because that host's
   FFmpeg lacks the `whip` muxer. This closes only build-artifact handling
   and manifest verification. It does not close T02, production capacity,
   remote recovery, or full system reliability.
3. **V3 — Reconcile jobs 2.1–2.10 evidence and stale documentation** — parent
   track: T00, then the existing implementation owner track for each finding.
   **Evidence: CURRENT-HEAD VERIFIED; Linux/Codespaces.** The exact source
   revision `a00e4d6d7d32384472083b6ba8d70a4b395d792b` was tested on
   Go 1.27.4 linux/amd64. The focused normal and race regressions below are
   current-head evidence; historical raw logs remain classified as reported
   where their files are unavailable.

   | Job | Existing owner | Current-head test / command | Evidence | Remaining limitation | Status |
   |---|---|---|---|---|---|
   | 2.1 | `srtp_replay.go`, `srtp_replay_default.go`, `srtp_replay_disable.go` | `TestSRTPReplayProtectionDropsDuplicate` normal; tagged negative control with `hami_disable_srtp_replay` | UNIT-TESTED; normal pass, tagged control exit 1 specifically on “replay packet delivered” | No production replay-disable path | COMPLETE |
   | 2.2 | `main.go` `upstreamQueue` ownership/close | `TestUpstreamQueueClosesOnUnregister`; `TestUpstreamQueueSendAfterCloseDoesNotPanic` | UNIT-TESTED; focused normal and race pass | None for these close/send paths | COMPLETE |
   | 2.3 | `main.go` `pcLifetimes`, router close/churn | `TestPCLifetimesDeletedOnRouterClose`; `TestPCLifetimesBoundedThroughChurn` | UNIT-TESTED; focused normal and race pass | Required 30-minute churn run not performed | PARTIAL |
   | 2.4 | `sfuRouter.trackKeysForPublisher`, cleanup | `TestRouterTrackKeysForPublisher`; `TestCleanupUsesStoredTrackKeysForNonPatternPublisher` | UNIT-TESTED; focused normal pass | None for stored-key lookup/cleanup | COMPLETE |
   | 2.5 | publisher registration/cleanup | `TestFailedPublisherRegistrationRetrySucceeds` | UNIT-TESTED; focused normal/race pass | Not a full browser rejoin | COMPLETE for the stated retry gate |
   | 2.6 | track-key and rendition helpers | `TestSimulcastTrackKeysDistinctByLayer`; `TestResolveTrackKey`; `TestResolvePreferredRendition` | UNIT-TESTED; focused normal pass | Browser negotiated continuity remains T02/T04 | COMPLETE for helper ownership |
   | 2.7 | feedback debug output | `TestNoHardcodedTrackIDInFeedbackDebug`; literal-ID inventory | UNIT-TESTED; focused normal pass | No additional hardcoded-ID claim | COMPLETE |
   | 2.8 | `platform_linux.go` swap reader | `TestAudioSwapCheckRunsOnLinux` | UNIT-TESTED; Linux check pass | Original Done-line wording remains unresolved; swap guard stays enabled | PARTIAL |
   | 2.9 | `internal/hamicore/h264.go`, `readH264Frames` | `TestReadH264FramesGroupsMultiSlicePictures` | UNIT-TESTED; focused normal pass | One parser regression, not universal H.264 certification | COMPLETE for the stated picture-counting gate |
   | 2.10 | `sfuEgressShard` lifecycle/fan-out | `TestEgressShardStopsWhenStopped`; `TestEgressShardFanoutCopiesPacketBeforeReleasingJob`; `TestRegisterTrackErrorStartsNoShardGoroutines`; `TestShardEnqueueFullQueueCountsDropAndRequestsKeyframe` | UNIT-TESTED; focused normal/race pass | Valid-remote error paths are inspection-only; benchmark uses an unbound downtrack, not real network writes | PARTIAL |

   The V3 documentation corrections keep the Linux swap safety check enabled,
   preserve the KEEP decision and default-off egress shards, and limit the
   H.264 result to the tested multi-slice picture grouping. Historical archive
   records remain unchanged.
4. **V4 — Freeze a measurement build** — parent track: T09. **Evidence:
   REPORTED.** Select and record one commit for measurement, tag it, exclude
   LiveState and PeerTree from that build, build with `-trimpath`, and record
   the source and binary hashes. **Acceptance:** the tagged build is
   reproducible from the recorded commit and configuration, with hashes
   recorded before any comparison run.
5. **V5 — Amend the preregistration for the clip/profile mismatch** — parent
   track: T09. **Status: COMPLETE (amendment committed 19 Dec 2026).**
   Resolved the 5-fps clip versus 720p30 contradiction per the owner's explicit
   selection of **Option A** (`720p30` at exact `1.2 Mbps` target bitrate with
   the `60`-second, `30`-fps derived **`1,800`-frame** per-viewer gate). The
   frozen `docs/benchmark-preregistration.json` and
   original win bar remain immutable; the dated, append-only amendment is
   recorded in `docs/livekit-comparison-oss.md` §10 before any matched run.
   `T09` execution remains blocked on `V6` (dedicated Linux host and separate
   load generator) and upstream `T02–T08` gates.
6. **V6 — Prepare Linux host and separate load generator** — parent track:
   T09. **Evidence: REPORTED.** Use owner-provided infrastructure and record
   its hardware/software baseline. **Acceptance:** both systems and network
   path are identified and ready under the preregistered setup; no local
   machine substitutes for this requirement.
7. **V7 — Measure steady-state UDP CPU cost** — parent track: T09. **Evidence:
   REPORTED.** Measure CPU microseconds per UDP datagram sent, using
   `/proc/net/snmp` `OutDatagrams` and `/proc/<pid>/stat`, with at least a
   1-million-packet steady-state window and three runs each at 500 and 1,000
   viewers. **Acceptance:** retain raw counters/logs, parameters, hashes, and
   trial IDs for both servers; report failures and run-to-run spread.
8. **V8 — Prove real-browser decode delivery** — parent tracks: T04 and T09.
   **Evidence: REPORTED.** Capture browser `getStats` `framesDecoded` and
   `framesDropped` against sent-frame counts. **Acceptance:** decoded frames
   are within 1% of sent in each of three recorded runs; browser, source
   metadata, and run evidence are retained.
9. **V9 — Validate real-network ICE/TURN behavior** — parent tracks: T03 and
   T09. **Evidence: REPORTED.** Test with three phones across two carriers;
   record ICE/TURN outcomes and relay share. **Acceptance:** join success is
   at least 95% with raw trial outcomes retained. Real-phone field testing
   remains subject to the applicable approval in `docs/approval-register.md`.
10. **V10 — Measure split-process memory per viewer** — parent tracks: T05
    and T09. **Evidence: REPORTED.** Record RSS at 500, 1,000, and 2,000
    viewers in split-process mode. **Acceptance:** all points have reproducible
    run parameters and raw evidence; capacity runs pass the required swap
    preflight or are marked invalid, never reported as passes.
11. **V11 — Establish the steady-state operator gate** — parent track: T09.
    **Evidence: REPORTED.** Replace the startup-dominated CPU-per-packet
    measure with a steady-state window of at least 1 million packets and a
    noise floor derived from baseline spread. **Acceptance:** the metric,
    window, and noise-floor calculation are frozen before comparison results
    are collected and documented with raw baseline evidence.
12. **V12 — Run the preregistered LiveKit OSS v1.13.11 comparison** — parent
    track: T09. **Evidence: REPORTED.** Run only after T09 blockers, including
    V4–V7 and V11, are cleared. **Acceptance:** matched runs follow the
    preregistration and approved amendments; publish all runs, including
    failures, without changing the win bar.
13. **V13 — Make the architecture atlas self-verifying** — parent track: T00.
    **Evidence: LOCAL IMPLEMENTATION AND TESTS PASS; CI WIRING COMPLETE; CI RUN UNOBSERVED.**
    `scripts/atlas-coverage.py` checks the 13-chapter index and local Markdown
    links, and warns without failing when the pinned source differs from HEAD.
    `.github/workflows/ci.yml` runs the checker and its focused tests. The
    local checker passes (13 chapters, 16 local links), and its four focused
    tests pass. The source pin records the reconciled snapshot and later
    commits produce the intended non-fatal stale-pin warning. GitHub CI has
    not yet been observed; its run is the remaining external evidence.
14. **V14 — Extract importable packages** — parent track: T06, after V4.
    **Evidence: REPORTED.** This remains gated on the V4 measurement tag and
    the owner's explicit “start extraction” approval. **Acceptance:** a
    scratch module imports the supported public package, compiles and runs
    its example, and the pinned benchmark stays within the 3% regression
    limit. No extraction starts before both gates are satisfied.
