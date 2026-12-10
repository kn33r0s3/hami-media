# Known limitations

Status: reconciled 10 Dec 2026 against canonical `main`
`708855c16d1bbe6ba0e21bb06e0096ba5de5fac6`. The validation snapshots below
remain bound to their recorded source revisions and test runs; they are not new
CI or VM claims.
Every failing test and every disabled feature is listed here. If a
limitation is not in this file, it is either fixed or it was missed
— report the miss, do not assume it away.

## T02 reconnect check (9 Dec 2026)

**Status: PARTIAL — natural UDP recovery, token refresh, and server-process
restart PASS at same-host browser/loopback scope; remote recovery remains open.**

**Real-browser terminal-failure attempt (10 Dec 2026):** The implementation now
has a test-only UDP impairment gate that holds the selected browser UDP
candidate until Chromium reports `failed`, then restores traffic and exercises
the real HamiClient publisher/viewer recovery path. It also checks explicit
leave and bounded retry exhaustion. Unit coverage passed 66/66 SDK tests,
focused Go/race cleanup tests passed, vet/build passed, and the leak scan passed.
The real-browser gate was attempted with a built `/tmp/hami-media-t02-terminal`
binary and
`HAMI_RUN_BROWSER_TERMINAL_FAILURE=1 HAMI_E2E_CHROME=/nonexistent/Chromium.app/Contents/MacOS/Chromium`;
it exited because Chromium was absent. The gate is NOT PASS, and no
separate-device/network, NAT, TURN, or physical-browser claim is made.
`HamiClient` has an opt-in `autoReconnect` path. Focused SDK tests cover
publisher and viewer terminal rejoin, endpoint release before replacement,
stable identity/track selection, a 16-second disconnected grace, bounded
concurrent retries, authentication failure, and explicit-leave cancellation.

The test-only `udp_impairment_test.go` wraps the real Pion `ice.UDPMux` with a
per-peer datagram filter. It requires ordinary UDP sockets, not
`CAP_NET_ADMIN`, and drops only the selected Chromium ICE candidate in both
directions. The browser harness uses the real `HamiClient`, production
browser-serving handlers, synthetic camera/audio media, and Chromium. Three
consecutive runs observed actual `disconnected` ICE states, publisher
PeerConnection replacement, viewer reattachment, decoded-frame progress,
stable identities, one publisher/subscriber endpoint, and endpoint cleanup
after explicit leave. The pass-after log is
`/tmp/hami-t02-udp-impairment-repeat-fixed-20261209.log`, SHA-256
`93f8fa2bb5402ba24dbb23fb99713ddaa00b60d94ef14f281afdd1df40d37159`.

This is same-host Codespaces evidence; it does not establish remote-device,
remote-network, NAT/TURN, or production-capacity recovery.
The natural UDP-interruption recovery acceptance gate is PASS at this scope.

On this Linux host, the same proof passed once with Chromium
`156.0.8078.129` after the browser harness's CDP readiness window was
extended from five to 30 seconds. The run observed a publisher
`disconnected`/`connected`/`disconnected` sequence, publisher replacement,
viewer reattachment, decoded-frame progress, stable identities, one
publisher/subscriber endpoint, and clean endpoint release. The pass-after log
is `/tmp/hami-t02-linux-cdp-pass-after-20261209.log`, SHA-256
`ffa076eff8831aecbc720cebf26d66580acd933862754b1215de1d7bc9722c88`.

The HamiClient token-expiry/refresh gate also passed on this Linux host.
`tokenProvider` is application-supplied; the SDK refreshes before an expired
signaling request and once after 401, deduplicates concurrent refreshes, and
rejects replacement tokens that do not match room, subject, role, or expiry.
Focused SDK regressions cover publisher/viewer initial expiry, reconnect,
mismatched credentials, and concurrent provider calls. A real Chromium run
through the production browser-serving handlers and loopback `/browser-token`
endpoint confirmed publisher and viewer rejoin with fresh tokens, stable
identities, one endpoint each, and clean cleanup. The pass-after logs are
`/tmp/hami-t02-token-refresh-pass-after-20261209.log`, SHA-256
`6bafdd5d7bbf51c4bebcaa20b9cab2fb9a82c98b89348e733a3566f7fc0b7dcc`, and
`/tmp/hami-t02-token-refresh-browser-pass-after-20261209.log`, SHA-256
`e4d9c590caa8c166db1242f8e343fe8a47c449be2e7ffe993c8894a0f7ce2fb9`.
This proves same-host browser/loopback token refresh, not remote network or
production credential lifecycle.

The same Linux host also passed a real-process server restart proof.
`HamiClient` reconnects publisher and viewer PeerConnections, reconnects the
room-event stream, and rehydrates membership after the `serve` process exits
and restarts on the same loopback address with the same HMAC key. Chromium
observed preserved publisher/viewer identities and local track IDs, decoded
video-frame progress, one publisher/subscriber endpoint, no page reload, and
clean endpoint release. The pass-after log is
`/tmp/hami-t02-server-restart-pass-after-20261209.log`, SHA-256
`06a29cdeb10e0fdf1e874bbb3b2be0d33a7dc8fd8d64c90d77953c77ab54639d`.
This proves same-host process restart recovery only; it does not establish
remote-device/network, NAT/TURN, or production restart orchestration.

### macOS check at `708855c` (10 Dec 2026)

On Apple arm64 / macOS 26.6.2 with Go 1.27.4 and Node v26.8.1, the 63-test
browser SDK unit suite and focused Go tests for UDP-mux filtering, token
issuance/expiry, signaling, leave, and peer cleanup passed, including the
focused race run. `go vet ./...`, `go build ./...`, source-manifest tests and
check, and leak scan also passed. This Mac has Firefox and Safari, but no
Chromium executable at the browser harness's configured path. The current
`test/browser_e2e.mjs` runner requires Chromium/CDP, and the repository does
not define a browser support matrix; therefore no real-browser test ran on
this Mac and Firefox/Safari are not counted as tested. These local checks do
not replace or extend the recorded same-host Codespaces Chromium results.
Command output and SHA-256 values are in the 10 Dec T02 entry in
`docs/session-log.md`. The remote-device/separate-network, NAT/TURN, and full
browser-matrix gates remain open.

### Local-main T02 regression audit (10 Dec 2026)

The local SDK suite now passes 64 tests, including a focused fake-peer
regression that invokes stale terminal callbacks on replaced publisher and
viewer peers and confirms no extra peer or signaling request is created.
Focused production-serving lifecycle/token/cleanup Go tests and their race
run passed; the real-browser UDP impairment, token refresh, and server restart
tests skipped because this Mac has no Chromium executable and the current
GitHub CLI token cannot access Codespaces. The earlier same-host Chromium
results remain valid only at their recorded loopback scope. No browser matrix
or remote-device/network evidence is added by this local audit. See the
local-main T02 entry in `docs/session-log.md` for exact commands, skips, and
log hashes.

### Second-device / separate-network gate — BLOCKED (9 Dec 2026)

The T02 remote recovery gate cannot be run from the existing Codespaces
checkout. The available environment has one server host, no second browser
device, no independently routed client network, no public HTTPS signaling
endpoint with reachable ICE media ports, and no configured public TURN relay
for a restrictive-network control. The approval register also has no owner
approval for the required real-phone/mobile-data field test (`7.9`). No
remote pass is claimed from loopback, a synthetic network impairment, port
forwarding metadata, or a public-IP check.

Missing before this gate can run:

1. Two real browser devices on distinct public networks or NAT domains.
2. A public HTTPS signaling endpoint and reachable ICE UDP/TCP media route,
   with TURN available as the restrictive-network control.
3. Owner approval for the real-phone/mobile-data field test.
4. A reproducible harness run that captures both browser stats, ICE states,
   server logs, endpoint counts, environment, raw output, and exact commit.

## Local validation on 07e4cd7 plus restored T02 changes (9 Dec 2026)

On this Linux host, `gofmt -l .`, `go vet ./...`, `go build ./...`,
the 61 browser SDK tests, parser fuzz smoke, leak scan, source-manifest
generation/check, and the real Chromium UDP impairment proof passed. The
complete normal Go suite passed with
`TestClusterDWHIPFFmpegEncoderAttempt` excluded because the installed Debian
FFmpeg 7.1.6 has no `whip` muxer; the unmodified test failed before any offer
with `Requested output format 'whip' is not known`. The complete race suite
passed with the same explicit exclusion after a one-off
`TestDirectMediaPublisherCancellationEscalatesAndReaps` failure was rerun
ten times under `-race` and passed. These are local environment results, not
remote-network or production certification.

## Local validation for ead1aa9 (9 Dec 2026)

Commit `ead1aa9536abf7e0508b30c9c55704ec53a2ccea` is based on
`c0cb0b91160676894d4459c2f3c60a2b0f9f7bab`.
On Apple M5 / macOS 26.6.2 arm64 (10 cores, 24 GiB RAM; Go 1.27.4,
Node v26.8.1), `go vet ./...`, `go test -count=1 ./...`,
`go test -race -count=1 ./...`, the 46 required browser SDK tests, build, and
source-manifest generation/check passed.

Focused checks passed: 5,000 empty room identities created zero media runtimes
and measured 733,456 bytes post-GC heap delta (~146.7 bytes per identity).
The 100-room router test measured p50/p95 creation latency 1/3 microseconds,
159,456-byte post-GC heap delta, and 0 ms cleanup. Loopback H.264/Opus payload
equality and ordinary-path audio-mixer isolation tests passed.

The browser E2E binary built, but the harness stopped at preflight because its
configured Chrome executable was absent; no browser scenario ran. No fresh VM,
remote/TURN, external load-generator, 5,000-viewer, sustained capacity, or
matched LiveKit run was performed. The owner approved a one-time main-sync
exception to the fresh-VM prerequisite; see [stop rules](./stop-rules.md).
This exception is not VM evidence and does not promote any capability status.

## Local validation on 66b9b19 (9 Dec 2026)

These results were collected on `66b9b191b5197ab20a7ff6a23bce8121c120d1ec`,
before the latest upstream fast-forward. On an Apple M5 / macOS arm64 host
(10 cores, 24 GiB RAM; Go 1.27.4),
`go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`,
`go build -trimpath`, all 46 required browser SDK tests, and source-manifest
generation/check passed.

Focused room and media checks passed. The 5,000-identity test created no media
runtimes and measured a 743,344-byte post-GC heap delta (about 149 bytes per
identity). The 100-room runtime test initialized and closed 100 room routers;
it logged p50/p95 creation latency of 1/7 microseconds, a 159,392-byte
post-GC heap delta, and 0 ms cleanup. The loopback Pion H.264/Opus payload
equality test and the explicit audio-mixer-path isolation test passed.

The browser E2E binary built, but the harness stopped at preflight because its
configured Chrome executable was absent; no browser scenario ran. No VM,
remote/TURN, external load-generator, 5,000-viewer, sustained capacity, or
matched LiveKit run was performed. These results are local correctness and
small-scale measurements only; they do not establish remote delivery or
production capacity.

## Pre-pull multi-track validation (9 Dec 2026)

The browser SDK now preserves the complete selected audio/video track set
when switching video renditions, and requests the current rendition for video
tracks without assigning a video layer to audio. The SFU signaling handler
marks every selected H.264 video track for keyframe recovery during a
multi-track rendition switch. Focused SDK tests, server helper tests, the
multi-track Pion signaling test, and the complete Go and required browser SDK
test suites passed locally. This is not a browser E2E, remote-network,
capacity, or LiveKit comparison result.

## Historical local validation snapshot (8 Dec 2026)

On an Apple M5 / macOS arm64 host with Go 1.27.4, `go vet ./...`,
`go test -count=1 ./...`, and `go test -race -count=1 ./...` passed. All 45
required browser SDK tests passed, and `go build -trimpath` succeeded. The
current browser E2E attempt stopped at preflight because its configured Chrome
executable was absent; no browser scenarios ran in this validation.
`TestSFUPreservesEncodedH264AndOpusPayloads` passed over loopback Pion
PeerConnections, and the 5,000-identity test passed three repeated runs. This
is local `TESTED_LOCAL` evidence, not physical-device, remote-network,
sustained-load, or capacity evidence.

An earlier browser E2E run on 2 Dec passed its S4–S11 and S13–S14 scenarios in
headless Chromium using browser-generated audio/video sources, including
two-room media, room isolation, and cleanup. Both rooms reported audio and
video reception and zero queue drops in that short correctness run. It remains
local synthetic-browser evidence, not physical-device, remote-network,
sustained-load, or capacity evidence.

## Historical verification snapshot (VM, 25 Nov 2026)

The following failures describe that specific VM run, not the current test
status. That environment blocked unconnected UDP sends, so six loopback ICE
tests failed there with sent=0 and received=0. Use the current local validation
snapshot above for present status; no CI result for the current uncommitted
worktree is available.

Full suite: **150 pass, 6 fail** (`go test ./...`,
`main.go` sha `9b253faf…`). All six fail for one reason: the VM
sandbox blocks unconnected UDP sends, and Pion only ever sends
unconnected, so no ICE packet can leave either side (sent=0,
received=0). They pass on the reference machine and on real CI
runners. They are sandbox failures, not code failures.

1. `TestCountingUDPMuxCountsPeerWritesWithoutClosingSharedMux`
2. `TestLocalPairReceivesAudioAndVideoRTP`
3. `TestLocalSFUCascadeRoutesRTCPAcrossWorkers`
4. `TestLocalSFURoutesAuthorizedStreamsAndRTCP`
5. `TestPacketReadCountingConnCountsDatagrams`
6. `TestSFUTURNRelayCarriesMedia`

## Disabled / missing features

- **SRTP replay protection is ON by default.** `srtp_replay_default.go`
  returns `false` for the disable gate in ordinary builds. Only the explicit
  test-only build tag `hami_disable_srtp_replay` disables replay protection;
  never use that tag in production.
- **H.264 multi-slice picture counting is bounded to the existing parser regression.**
  `TestReadH264FramesGroupsMultiSlicePictures` passes on current `main` and
  confirms that the existing Annex-B parser emits one sample for a tested
  multi-slice picture rather than one sample per slice. This does not certify
  every H.264 stream, encoder, parameter-set combination, malformed bitstream,
  or browser hardware decoder. H.264 remains the only verified codec scope;
  VP8/VP9/AV1 are neither tested nor listed as supported (job 6.9).
- **H.264 only** — VP8/VP9/AV1 neither tested nor listed as
  supported (job 6.9).
- **Encoded media evidence is loopback-only.** A new Pion test sends actual
  FFmpeg-generated H.264 NAL and Opus frame payloads through publisher-to-SFU-
  to-viewer PeerConnections and verifies byte-for-byte payload equality.
  RTP headers are allowed to change. This does not certify browser hardware
  encoding, decoding quality, WAN behavior, or a zero-decode peer relay.
- **Peer relay encoded-frame passthrough is unproven.** `HamiDirectPeer.offer()`
  uses `RTCPeerConnection.addTrack()` on a separate connection. The repository
  has no encoded-frame transform implementation or real browser test proving
  receive-to-send passthrough across two PeerConnections. Peer-assisted media
  remains experimental; do not claim zero relay-side codec processing or
  silently substitute it for the SFU.
- **Adaptive RID switching is not end-to-end certified.** The current
  implementation consumes receiver REMB, applies per-subscription
  hysteresis, and switches recognized H.264 RID sources at IDR boundaries.
  Deterministic RTP tests cover source addition, sequence/timestamp
  continuity, and stale feedback. TWCC-based adaptation, real browser
  negotiation, decoded-frame continuity, physical packet loss, and a
  matched LiveKit comparison remain unverified. The fresh host reading for
  this change was 4,444 MiB used swap against the unchanged 512 MiB limit;
  no media, load, or LiveKit experiment was started.
- **Slow-viewer handling is bounded, not full congestion control.** The
  per-subscription queue policy steps down after eight consecutive queue-full
  drops and eventually stops a viewer that remains stalled. Its layer filter
  is unit-tested, and a local Pion comparison was repeated three times with
  11 viewers and one injected 80 ms write delay. An earlier note attributed
  160.512–160.813 ms p99 and 5.93% queue drops to healthy viewers on the
  two-shard path, but its raw output with per-viewer attribution was not found.
  In a current three-run TEST rerun, the intentionally delayed viewer itself
  measured 160.379–160.593 ms p99 and 24 queue drops per run. Healthy viewers
  had no queue drops; their maximum p99 ranged from 0.456–0.703 ms direct and
  0.415–0.965 ms with two shards. The older healthy-viewer attribution was not
  reproduced. Egress sharding remains disabled by default. This synthetic
  loopback result is not a WAN or browser measurement.
- **T04 current local tests remain TEST-only (10 Dec 2026).** On source
  revision `73b875b8e12d139dcbf672db9742deb6d3eed64f`, focused RTP, H.264
  assembly, NACK/retransmit, queue, layer, bitrate, timing, impairment, and
  SRTP replay tests passed; the opt-in PCMU Pion forwarding matrix passed 12
  local trials with zero queue drops. The matrix does not decode or play audio,
  and these tests do not establish WAN quality, browser decoded-frame
  continuity, A/V acceptance thresholds, long-session behavior, or full
  congestion control. Exact commands and evidence hashes are in
  `docs/session-log.md`.
- **Multi-room capacity and remote verification remain incomplete.** The server now has a room
  registry and distinct per-room media runtimes, allocated lazily on first
  acquisition, room-scoped tokens, and
  process/per-room publisher and subscriber admission limits. An empty-room
  runtime smoke test created and cleaned up 1, 10, and 100 rooms in one
  process; it had zero participants and carried no media, so it is not a
  capacity result. In the current local rerun, 100 empty Pion routers took 2 ms
  cumulatively to create, with 2 us p50 / 8 us p95 create latency and a
  190,936-byte post-GC Go heap delta; cleanup took 0 ms. The raw output in
  `test/multiroom_scale_results.txt` includes this rerun. Reproduce it with
  `go test -run '^TestRoomRuntimeScaleThrough100Rooms$' -count=1 -v .`.
  A two-room headless-browser test passed with synthetic audio/video sources:
  the default room carried two publishers and four media subscriptions, while
  the isolated room carried one publisher and two media subscriptions. Both
  viewers received audio and video; each room's member list contained only
  its own publisher(s). The room-local admission check also rejected a third
  publisher in the full room while audio/video continued in the other room.
  A prior bounded local Pion overload run recorded 41 drops in the overloaded
  room and 1,212 packets with zero drops in both the healthy and recovery
  rooms. A fresh 3-second TEST rerun recorded 32 drops in the overloaded room;
  the healthy room received 1,208 packets with zero drops and 0.288 ms p99,
  while the new recovery room received 1,212 packets with zero drops. This
  verifies only a short, deterministic queue-pressure case. The test
  connects peers directly to room-manager-created routers; it does not exercise
  HTTP signaling, browser clients, or production admission endpoints. Reproduce
  it with
  `HAMI_RUN_MULTIROOM_OVERLOAD=1 HAMI_MULTIROOM_OVERLOAD_DURATION=3s go test . -run '^TestMultiroomNoisyNeighborProof$' -count=1 -v`.
  Reproduce the slow-viewer comparison with
  `go test . -run '^TestLocalSFUSlowViewerIsolationDirectVsEgressShards$' -count=3 -v`.
  The direct/sharded comparison and full `go test ./... -count=1` passed
  after shard fan-out was changed to give each subscriber queue an owned RTP
  packet copy. This verifies the local integration case, not sustained or
  production-network isolation.
  The original browser test can be reproduced with
  `go build -o /tmp/hami-media-multiroom-e2e .` followed by
  `HAMI_E2E_BINARY=/tmp/hami-media-multiroom-e2e node test/browser_e2e.mjs`.
  The raw run and structured result are
  `test/multiroom_browser_run_3.txt` and
  `test/multiroom_browser_results-2026-12-01T21-49-04-114Z.json`.
  That historical two-room run used base commit
  `a3a49565e2f3881eec0859edbd15def3fc482d5c` with uncommitted source changes.
  The current T01 loopback evidence now includes
  `TestBrowserServeConcurrentFiveRoomChurn`,
  `TestBrowserServeCrossRoomRTPAndRTCPFeedbackIsolation`, and
  `TestBrowserServeShutdownDrainsActiveRooms`; results are recorded in
  `docs/session-log.md`. These browser-serving tests use generated local Pion
  media, not physical devices. Sustained, public-network, and remote
  noisy-neighbor behavior remain unverified. The short queue-pressure test
  does not measure CPU utilization, process RSS, throughput, or matched
  old-vs-new performance. The current
  local test also created 5,000 empty room identities concurrently, verified
  lookup, per-room participant isolation, stats snapshots, concurrent deletion,
  and identity reuse, and confirmed that neither creation nor stats snapshots
  initialize any Pion runtime. Across three repeated runs on macOS arm64 with
  Go 1.27.4, post-GC heap delta was 2,668,528–2,704,856 bytes
  (~534–541 bytes per room identity). This measures empty registry entries
  only: it is not 5,000 active
  rooms, a process RSS/CPU measurement, or an active-media capacity result. The
  100-room runtime smoke test now explicitly initializes one empty Pion runtime
  per room.
  `-max-rooms` remains a software ceiling, not a measured safe capacity.
- **Current M5 capacity rerun blocked by preflight (10 Dec 2026).** On the
  Apple M5 / macOS 26.6.2 host, the read-only preflight found 5,187.50 MiB of
  swap in use, above the documented 512 MiB maximum; `memory_pressure` reported
  81% system-wide free memory and `vm_stat` reported 4,044,329 swapouts.
  Because the swap gate failed, no 5,000-identity or 100-runtime capacity run
  was started. The M5 measurements above are historical; later Codespaces
  identity/runtime results are separate Linux evidence, not M5 or low-end-PC
  certification. See `docs/session-log.md` for the preflight output hash and
  unit-test commands.
- **No independent track, subscription, or bandwidth admission limits.**
  Existing per-subscription queues are bounded, but ingress/egress
  bandwidth, socket/file-descriptor pressure, and per-room CPU/memory
  budgets are not yet separately controlled or measured.
- **No production cross-host multi-node service.** `multinode_prototype_test.go` is test-only; it contains
  an in-memory node registry, room-placement/heartbeat/recovery logic, and an
  in-process worker-cascade model. It has no cross-host media transport or
  durable shared state, and its recovery tests reassign logical room IDs; they
  do not restore live PeerConnections or media sessions on another machine.
- **WHIP is a prototype, not a functioning room-ingest service.** `whip_prototype_test.go` is test-only;
  implements an SDP offer/answer handler and a track callback, but the source
  explicitly says the room-router integration is still pending. No end-to-end
  WHIP-to-room media forwarding is established. RTMP and SRT ingest are not
  implemented.
- **Live egress and production recording are not integrated.** The standalone
  `cmd/hami-packager` converts a local Annex-B H.264 file into fMP4/HLS
  artifacts. `recording_prototype_test.go` contains consent, segment bookkeeping, MP4 remux,
  retention, and deletion helpers, but neither is wired to the live room media
  path or a running egress control API. These are useful prototypes, not a
  live Egress/recording service.
- **No supported SDK matrix, webhooks, or wired WebRTC data channel.** The
  browser client remains experimental; native SDKs are not implemented.
- **No hardened public browser deployment.** The `serve` mode is a
  browser-facing HTTP service and can bind to a non-loopback address, but it
  does not terminate TLS. Its automatic `/browser-token` endpoint is
  loopback-only; remote clients require operator-minted room/role tokens.
  Browser-serve `/metrics` now requires `HAMI_ADMIN_KEY`, and publisher,
  viewer, and peer-signaling routes enforce per-IP/per-subject rate limits.
  IP identity uses the TCP `RemoteAddr`; forwarded headers are not trusted, so
  clients behind a reverse proxy share the proxy's IP quota. Public ICE
  address and UDP-range settings exist, but remote-network media and NAT/TURN
  behavior have not passed an end-to-end test. Put signaling behind trusted
  HTTPS, expose only required UDP ranges, and do not treat this mode as
  production-ready without independent security and network review.
- **T03 local network checks (TEST, macOS loopback):** A new production-owner
  Pion gather test verifies the configured advertised candidate address and
  bounded UDP range, using a reserved documentation IP and a local socket.
  `TestSFUTURNRelayCarriesMedia` observes relay candidates on both local peers
  and real RTP delivery through the in-process TURN server. STUN coverage is
  candidate classification/request construction only; TCP/TLS TURN coverage
  is listener handshake only, not TURN allocation or media. These results do
  not establish public NAT, firewall, DNS, certificate, or remote-device
  reachability. See the T03 entry in `docs/session-log.md`.
- **No live packager/egress service** — the file-based H.264 packager exists,
  but it does not consume live room output. See the prototype boundaries above.
- **No cross-host multi-node operation** and no physical-device matrix
  (§10.5, blocked on physical devices). The in-memory multi-node prototype
  is not a distributed deployment.
- **Swap-zero mechanism unidentified** (job 18.3, needs owner
  approval); the no-pool rule is unproven in the zero-total edge
  case. Swap thresholds 2,048/2,500 MiB are superseded (job 18.2);
  the owner's pick of one reachable rule is owed.
- **Stall-gate CPU-starvation timing is host-dependent** (job 5.6). The
  50 ms p99-median policy is tested with deterministic injected measurements.
  The in-process `GOMAXPROCS=1` plus eight-spinner control is retained as a
  timing integration test, but it does not reliably create a median above the
  threshold: an incomplete repository race-20 run recorded nine failures of
  its former assertion, with medians 25.30–30.30 ms despite occasional
  individual-viewer p99 spikes above 200 ms. A later one-machine timing run
  measured a 199.72 ms median and failed the gate. These are local TEST
  observations, not evidence that arbitrary CPU starvation is detected
  reliably. The repository race-20 run was stopped before the root package
  completed; it is not a pass. GC pressure remains tested only as a control
  that did not cross the gate; the fixed-delay network control is in-process,
  not a real network impairment test.
  The same incomplete run also exposed one failure in
  `TestHeapBudgetMonitorCancelsProofWhenLimitIsReached`: the monitor published
  its budget error before the context cancellation became observable. The
  ordering is now fixed and the focused regression plus root-package race test
  pass; the repository-wide race-20 gate remains incomplete.
- **20x10,000 fails systematically** at the macOS kernel loopback
  limit (~98% ingress wait) — not a code limit, but the ceiling on
  the reference machine (REPORT.md §4.5).
- **Readiness is dependency-aware but scoped.** The M7-H `/health` handler
  checks registered `sfuReadiness` dependencies and returns 503 when one fails.
  This does not prove public-network reachability or a production SLO; only
  registered dependencies are checked.
- **Egress shards default off** (count 0). The existing KEEP decision is
  recorded, but the available fan-out benchmark uses an unbound downtrack and
  measures shard machinery rather than real network writes. It does not
  establish a production networking benefit; keep the default off until a
  matched benchmark covers actual network delivery (jobs 2.10, 5.9). Remaining
  Mac-scale tuning and slow-viewer/head-of-line limitations are unchanged.
- **No power figures anywhere** — by rule (job 18.6, done): no
  result contains a power figure without a meter measurement.
- **No Docker image built yet** (no daemon in the VM) and no
  digest pin on the base images (job 17.1, partial).
- **T07 local Mac validation (10 Dec 2026).** A concurrent dirty-tree
  compile defect in `profiles.go` was found because `sync.Mutex` was used
  without importing `sync`; adding only the missing import restored build and
  test execution. The complete normal Go suite passed in 213.306 s, the
  complete browser SDK suite passed 65/65, focused T07 normal/race tests
  passed, vet/build passed, and the leak scan reported 310 files/0 leaks.
  The first full race run observed one timing-sensitive
  `TestIsolationStalledPublisher` p99 exceedance under race instrumentation;
  the same test passed 20/20 in isolated race and normal repetitions, and a
  retry of the complete race suite passed. This is local evidence, not
  independent security review or public deployment certification.
  `govulncheck` remains unavailable, and external penetration testing remains
  approval-gated. Deployment upgrade/rollback is now documented, but clean
  Linux host installation and remote SLO evidence remain unverified.
- **Browser SDK package is present but not support-matrix-certified.**
  `package.json`, `HamiClient.VERSION`, and `docs/sdk.md` now agree on v0.5.0,
  and 64 browser SDK tests, a clean local packed-tarball install with CJS/ESM
  imports, and pinned TypeScript 7.0.2 package-import checks against the repo
  and installed tarball pass. The package has not been published or installed
  from its remote GitHub source;
  the supported browser matrix remains incomplete. Native SDKs are not
  implemented; see
  `docs/sdk.md`.
- **CI is wired and exact-head green.** Commit
  `5c6282ec15f74003d35832cfc9bd0730e92116a1` passed both `check` and
  `loopback-integration` in [run 47557097787](https://github.com/kn33r0s3/hami-media/actions/runs/47557097787),
  including source-manifest verification, browser SDK tests, gofmt, vet, full
  tests, race tests, fuzz smoke, and loopback integration. A nightly run and a
  24-hour soak are still not established.


- **No production participant moderation, metadata store, resume service, or webhook delivery.** Participant/track/metadata state, fake resume logic and the in-memory message bus are test-only in `room_state_helpers_test.go`. Kick/mute/permissions and webhook HMAC/retry behavior are test-only in `admin_test_helpers_test.go`. The live `rooms.go` owns room registry/runtime lifecycle; live `admin.go` exposes room create/list/delete only.
