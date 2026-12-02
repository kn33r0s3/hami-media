# Known limitations

Status: written 25 Nov 2026 for job 17.4. Updated each release.
Every failing test and every disabled feature is listed here. If a
limitation is not in this file, it is either fixed or it was missed
— report the miss, do not assume it away.

## Failing tests (VM, 25 Nov 2026)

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

- **SRTP replay protection OFF** in three places (viewer clients,
  publisher clients, router) — job 2.1, confirmed bug, fix owed.
- **H.264 multi-slice pictures overcounted as frames**
  (`readH264Frames`) — job 2.9, confirmed bug, fix owed.
- **H.264 only** — VP8/VP9/AV1 neither tested nor listed as
  supported (job 6.9). Simulcast layers collide on track keys
  (job 2.6).
- **No slow-viewer policy** — no step-down, no throttle, no
  isolation test (jobs 4.7, 5.11).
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
  This verifies admission isolation, not sustained noisy-neighbor behavior
  under packet, CPU, or queue pressure. Reproduce with
  `go build -o /tmp/hami-media-multiroom-e2e .` followed by
  `HAMI_E2E_BINARY=/tmp/hami-media-multiroom-e2e node test/browser_e2e.mjs`.
  The raw run and structured result are
  `test/multiroom_browser_run_3.txt` and
  `test/multiroom_browser_results-2026-12-01T21-49-04-114Z.json`.
  The tests use browser-generated media, not physical devices. Sustained
  noisy-neighbor stress remains unverified. CPU utilization, process RSS,
  throughput, media latency distributions, packet drops, and matched old-vs-new
  performance were not measured. `-max-rooms` remains a software ceiling,
  not a measured safe capacity.
- **No independent track, subscription, or bandwidth admission limits.**
  Existing per-subscription queues are bounded, but ingress/egress
  bandwidth, socket/file-descriptor pressure, and per-room CPU/memory
  budgets are not yet separately controlled or measured.
- **No multi-node** (§11), packager (§13.1), supported SDKs (§10),
  webhooks, or wired data channel.
- **No public signaling service or wired rate limits.** The current
  `/publisher` and `/viewer` API is private to the loopback M7-H proof
  harness. `limits.go` contains tested helpers but no endpoint middleware;
  per-IP limits on this listener would group every simulated client as
  `127.0.0.1`. Do not expose these routes as a public service. The fuzz
  targets are tracked separately (job 8.6).
- **No packager** — no HLS/CMAF output (jobs 13.1/13.2). No
  recording, no RTMP/WHIP ingest.
- **No multi-node** (§11) and no device matrix (§10.5, blocked on
  physical devices).
- **Swap-zero mechanism unidentified** (job 18.3, needs owner
  approval); the no-pool rule is unproven in the zero-total edge
  case. Swap thresholds 2,048/2,500 MiB are superseded (job 18.2);
  the owner's pick of one reachable rule is owed.
- **Stall gate proven vs CPU starvation only** (job 5.6); GC-pause
  and network-stall controls not run.
- **20x10,000 fails systematically** at the macOS kernel loopback
  limit (~98% ingress wait) — not a code limit, but the ceiling on
  the reference machine (REPORT.md §4.5).
- **`/health` returns ready unconditionally** — no failing-
  dependency -> not-ready behavior (job 14.4 partial).
- **Egress shards default off** (count 0); keep-or-delete decision
  owed under a matched benchmark (jobs 2.10, 5.9).
- **No power figures anywhere** — by rule (job 18.6, done): no
  result contains a power figure without a meter measurement.
- **No Docker image built yet** (no daemon in the VM) and no
  digest pin on the base images (job 17.1, partial).
- **No supported SDKs.** `sdk/web/hami.js` is an experimental prototype
  that calls routes the server does not implement; see `docs/sdk.md`.
- **No CI run yet** (job 15.3, job content written, wiring owed to
  cluster A). No nightly run yet (15.4, staged). No 24 h soak yet
  (15.8, staged; pilot blocked by the VM UDP sandbox).
