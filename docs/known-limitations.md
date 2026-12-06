# Known limitations

Status: updated 6 Dec 2026 (source, upstream CI, and local validation review).
Every failing test and every disabled feature is listed here. If a
limitation is not in this file, it is either fixed or it was missed
— report the miss, do not assume it away.

## Local validation snapshot (6 Dec 2026)

On macOS arm64 with Go 1.27.4, `go vet ./...`, `go build -trimpath ./...`,
the required route/capacity regression selectors, and the complete
`go test -race -count=1 ./...` suite passed. The first full race run had one
scheduler-sensitive `TestIsolationStalledViewer` p99 result above its 1 ms
tolerance; the isolated test passed three consecutive times and a complete
race-suite rerun passed. This remains local `TEST` evidence. The 9x100 memory
benchmark was refused by its existing host gate: used swap was 1668.25 MiB,
above the 512 MiB limit. No memory benchmark result was recorded.

## Historical local validation snapshot (2 Dec 2026)

On macOS arm64 with Go 1.27.4, `go test ./...`, `go test -race ./...`,
and `go vet ./...` passed. The production browser E2E script also passed
its S4–S11 and S13–S14 scenarios in headless Chromium using browser-generated
audio/video sources, including two-room media, room isolation, and cleanup.
Both rooms reported audio and video reception and zero queue drops in this
short correctness run. This is local `TEST` evidence, not physical-device,
remote-network, sustained-load, or capacity evidence.

## Historical verification snapshot (VM, 25 Nov 2026)

The following failures describe that specific VM run, not the current test
status. That environment blocked unconnected UDP sends, so six loopback ICE
tests failed there with sent=0 and received=0. Use the current CI and local
validation results for present status.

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

- **SRTP replay protection:** Pion's default replay protection is enabled
  for viewer, publisher, and router peers. The replay-disabled build-tag
  escape hatch was removed; no replay-disable build-tag files remain.
  `TestSRTPReplayProtectionAllowsLateMissingPacketAndRejectsDuplicate`
  accepts an unseen late packet within the replay window and rejects a
  duplicate. The genuine-loss NACK integration test remains in the default
  suite.
- **H.264 picture frame counting:** the old job 2.9 limitation is resolved
  in `internal/hamicore/h264.go`, which groups slices by
  `first_mb_in_slice` for the supported common bitstream cases and rejects a
  malformed or truncated `first_mb_in_slice` prefix in the Annex-B source and
  packager paths.
  Tests cover IDR/delta multi-slice pictures, one-byte reader boundaries,
  timestamp/marker-delimited RTP frames, and malformed slice headers. This is
  not a full SPS/PPS-aware primary-coded-picture boundary parser; streams
  using FMO/ASO or other picture-boundary edge cases still need validation.
- **H.264 only** — VP8/VP9/AV1 neither tested nor listed as
  supported (job 6.9).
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
  11 viewers and one injected 80 ms write delay. Healthy direct-path p99 was
  0.551–0.863 ms with no queue drops; the two-shard path measured
  160.512–160.813 ms p99 and 5.93% healthy queue drops in all three runs.
  Egress sharding is disabled by default. This synthetic loopback result is not
  a WAN or browser measurement, but it does not support enabling shards as a
  slow-viewer performance improvement.
- **Multi-room verification is incomplete.** The server now has a room
  registry and distinct per-room media runtimes, room-scoped tokens, and
  process/per-room publisher and subscriber admission limits. An empty-room
  runtime smoke test created and cleaned up 1, 10, and 100 rooms in one
  process; it had zero participants and carried no media, so it is not a
  capacity result. In the recorded run, 100 room runtimes took 1 ms
  cumulatively to create, with 2 us p50 / 6 us p95 create latency and a
  174,416-byte post-GC Go heap delta; cleanup took under 1 ms. The raw output is
  `test/multiroom_scale_results.txt`, produced by
  `go test -run '^TestRoomRuntimeScaleThrough100Rooms$' -count=1 -v .`
  in an isolated copy with the current room sources overlaid.
  A two-room headless-browser test passed with synthetic audio/video sources:
  the default room carried two publishers and four media subscriptions, while
  the isolated room carried one publisher and two media subscriptions. Both
  viewers received audio and video; each room's member list contained only
  its own publisher(s). The room-local admission check also rejected a third
  publisher in the full room while audio/video continued in the other room.
  A bounded local Pion overload test was also run for 3 seconds: one room with
  four viewers and an injected 80 ms slow write accumulated 41 queue drops;
  the concurrent healthy room received 1,212 packets with zero drops and
  0.529 ms p99 forwarding latency (the two-viewer baseline was 0.358 ms).
  A new room created after the overload received 1,212 packets with zero drops.
  This verifies only a short, deterministic queue-pressure case. The test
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
  The browser tests use generated media, not physical devices. Sustained,
  production-signaling, and remote-network noisy-neighbor behavior remain
  unverified. The short queue-pressure test does not measure CPU utilization,
  process RSS, throughput, or matched old-vs-new performance. `-max-rooms`
  remains a software ceiling, not a measured safe capacity.
- **No independent track, subscription, or bandwidth admission limits.**
  Existing per-subscription queues are bounded, but ingress/egress
  bandwidth, socket/file-descriptor pressure, and per-room CPU/memory
  budgets are not yet separately controlled or measured. Browser SSE event
  connections are now bounded at 128 per room and 1,024 per process; these
  software limits are not capacity measurements.
- **No production cross-host multi-node service.** `multinode.go` contains
  an in-memory node registry, room-placement/heartbeat/recovery logic, and an
  in-process worker-cascade model. It has no cross-host media transport or
  durable shared state, and its recovery tests reassign logical room IDs; they
  do not restore live PeerConnections or media sessions on another machine.
- **WHIP is a prototype, not a functioning room-ingest service.** `whip.go`
  implements an SDP offer/answer handler and a track callback, but it is not
  wired into the room router. No end-to-end WHIP-to-room media forwarding is
  established. RTMP and SRT ingest are not implemented.
- **Live egress and production recording are not integrated.** The standalone
  `cmd/hami-packager` converts a local Annex-B H.264 file into fMP4/HLS
  artifacts. `recording.go` contains consent, segment bookkeeping, MP4 remux,
  retention, and deletion helpers, but neither is wired to the live room path
  or a running egress control API.
- **No supported SDK matrix, webhooks, or wired WebRTC data channel.** Initial
  Go and Node backend clients, a runnable Go quickstart, and an experimental
  browser package exist; they are not a supported SDK commitment.
- **No production-ready public browser deployment.** The `serve` mode now
  supports direct TLS 1.2+ with `-serve-tls-cert`/`-serve-tls-key`; plaintext
  listeners are restricted to loopback. Its automatic `/browser-token`
  endpoint is loopback-only; remote clients require operator-minted
  room/role tokens. Tokens for authenticated GET endpoints are accepted in
  the Authorization header, not URL query parameters. Public ICE address and
  UDP-range settings exist, but remote-network media and NAT/TURN behavior
  have not passed an end-to-end test. Public TLS scanning and external network
  review remain outstanding.
- **CMAF is finite-file only.** `outputs` and `cmd/hami-packager` can produce
  finite H.264/fMP4 media segments and an HLS playlist. There is no live
  packager, DASH output, audio muxing, authenticated HTTP media gateway, or
  browser CMAF playback path. A synthetic 3-second 640x360 H.264 stream was
  packaged and decoded from its HLS playlist with local FFprobe/FFmpeg; this
  does not verify browser playback or audio. No recording or production
  RTMP/WHIP ingest.
- The in-memory multi-node prototype is not a distributed deployment. A
  physical-device matrix remains blocked on physical devices (§10.5).
- **Swap-zero mechanism unidentified** (job 18.3, needs owner
  approval); the no-pool rule is unproven in the zero-total edge
  case. Swap thresholds 2,048/2,500 MiB are superseded (job 18.2);
  the owner's pick of one reachable rule is owed.
- **Stall gate proven vs CPU starvation only** (job 5.6); GC-pause
  and network-stall controls not run.
- **20x10,000 fails systematically** at the macOS kernel loopback
  limit (~98% ingress wait) — not a code limit, but the ceiling on
  the reference machine (REPORT.md §4.5).
- **No separate liveness endpoint.** `/health` is a readiness check: it now
  verifies token-auth configuration, the Pion API, the default room runtime,
  and registered dependencies. The M7-H handler returns 503 when a registered
  `sfuReadiness` dependency fails. Neither handler proves external TURN, NAT
  traversal, public-network reachability, or a production SLO.
- **Egress shards default off** (count 0); keep-or-delete decision
  owed under a matched benchmark (jobs 2.10, 5.9).
- **No power figures anywhere** — by rule (job 18.6, done): no
  result contains a power figure without a meter measurement.
- **No published OCI image.** The Go and Debian base-image indexes are now
  pinned by digest, and a local `hami-media:verify` image build passed. No
  registry push, vulnerability scan, SBOM, signature, or production runtime
  validation was performed.
- **No complete, stable SDK ecosystem.** Initial Go and Node backend clients,
  a runnable Go local quickstart, and an experimental browser package exist.
  The backend packages have local unit and actual-handler integration tests,
  but have not been validated in external consumer projects. Browser SDK and
  real-network media behavior remain unverified. See `docs/sdk.md`.
- **Token revocation is process-local.** Revocation blocks future requests
  using the token but does not close an established PeerConnection; entries
  are lost on restart. For immediate global invalidation, rotate the HMAC
  signing key and reconnect participants.
- **Upstream CI passed at commit `5c6282ec15f74003d35832cfc9bd0730e92116a1`.**
  Both `check` and `loopback-integration` passed in
  [run 47557097787](https://github.com/kn33r0s3/hami-media/actions/runs/47557097787),
  including source-manifest verification, browser SDK tests, gofmt, vet, full
  tests, race tests, fuzz smoke, and loopback integration. This does not cover
  the current sync commit until its own CI runs. A nightly run and a 24-hour
  soak are not established.
