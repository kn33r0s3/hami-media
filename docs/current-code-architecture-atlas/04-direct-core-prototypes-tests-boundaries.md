## 13. Direct-peer, peer-tree and LiveState — separate transport path

```mermaid
flowchart TB
  A[Browser A: hami-direct.js] -->|POST offer| SERVER[peer_signal.go + serveState]
  SERVER -->|recipient-only SSE peer-signal| B[Browser B: hami-direct.js]
  B -->|POST answer| SERVER
  SERVER -->|recipient-only SSE answer| A
  A <-->|WebRTC direct PeerConnection / DataChannel / direct media| B
  A --> LS[sdk/web/livestate.js]
  B --> LS2[sdk/web/livestate.js]
  LS --> FRAME[internal/livestate: versioned snapshot/delta frame]
  LS2 --> FRAME2[receiver: epoch / sequence / snapshot validation]
  TREE[sdk/web/peertree.js: planFanout] -. topology helper .-> A
  TREE -. topology helper .-> B
```

This path is intentionally distinguished from the SFU forwarding route. The server is an authenticated rendezvous for SDP offers/answers and recipient presence; media and DataChannels remain peer-to-peer. The relay token role is distinct from publisher and subscriber roles. `livestate` defines a replaceable-state frame with validation, binary marshal/unmarshal, snapshot/epoch/sequence handling and a Pion DataChannel binding helper. `peertree.js` computes fanout planning; it is not an SFU route scheduler. Do not count media bypassing the server as lower Hami SFU CPU in a Hami-vs-LiveKit SFU comparison.

## 14. Hami Core — separate observer, discovery and bounded operator

```mermaid
flowchart TB
  CLI[main.go dispatch / cmd/hami-core] --> RUN[internal/hamicore.Run]
  RUN --> OBS[host + process + network observer]
  RUN --> INV[repository/source inventory and call graph]
  OBS --> MODEL[entity / relation / evidence / machine model]
  INV --> MODEL
  MODEL --> HYP[discovery hypotheses + candidate experiments]
  EVID[measured benchmark artifacts + hashes + provenance] --> HYP
  HYP --> AUTHZ[scoped authorization / capability checks]
  AUTHZ --> GATE[host resource gate + source validation]
  GATE --> EXEC[bounded experiment / managed media trial]
  EXEC --> COLLECT[process, network, delivery, latency, correctness evidence]
  COLLECT --> EVAL[claim assessment / compare / rollback decision]
  EVAL --> LEDGER[persist hash-linked ledger and decision]
  LEDGER --> MODEL
  RUN --> DIRECT[direct-media experiment worker]
  DIRECT --> UDP[experimental multicast/unicast media process]
```

### Hami Core package responsibilities

- `core.go`: CLI dispatch and core observation/investigation/cycle/evolve/benchmark/verify orchestration; host/process/resource evidence parsing; machine model; decisions, experiments and hash-linked event ledger.
- `discovery.go`: repository inventory and source-function inspection; evidence/artifact integrity and source snapshots; discovery search space, hypotheses, experiment ranking, bounded interpreter/execution, resource gates and outcome persistence.
- `architecture.go`: builds a source-level delivery architecture graph from observed/source inventory, function/type/call-edge records, paths and alternatives; persists the architecture representation.
- `delivery.go`: reads interface byte counters and room/server stats, computes counter deltas/rates/ratios and persists host+room delivery observations while withholding unavailable/invalid metrics.
- `delivery_intelligence.go`: read-only consumer of hash-verified delivery-observation ledger entries; reports robust median/MAD summaries for supported aggregate counters, preserves evidence provenance, and explicitly blocks per-viewer bandwidth, quality-per-bit, deadline-repair, and topology models until their inputs exist.
- `operator.go`: scoped authorization and capabilities, candidate selection, managed process identity, build/start/monitor/stop lifecycle, local Pion traffic, queue/latency/CPU comparison and promotion/rollback assessment.
- `directmedia.go` + `directmedia_worker.go`: separate experimental worker contract, publisher/receiver process management, local multicast/unicast packet writers, RTP/H.264 payload handling, counters, resource checks and evidence records. It is not the ordinary room SFU's per-viewer forwarding path.
- `platform_darwin.go`, `platform_linux.go`, `platform_other.go`: OS-specific machine/process/CPU/RSS/network/memory readers and GPU probe availability.
- `h264.go`: H.264 Annex-B frame parsing and first macroblock-in-slice helper used for codec-oriented inspection/experiments.
- `rendition.go`: choose an available video rendition from requested/best-available inputs.

Hami Core is invoked from the Hami-media executable and can operate a managed local Hami-media child process, but it is not called per packet by `sfuRouter`. Its ledger/experiments must label Hami Core-originated actions separately from Copilot/manual changes, and a decision or architecture graph is not benchmark evidence until backed by validated measurements.

## 15. Offline packager, recording and other adjacent prototypes

```mermaid
flowchart LR
  FILE[Local Annex-B H.264 file] --> CLI[cmd/hami-packager]
  CLI --> PKG[outputs/packager.go]
  PKG --> INIT[MP4 init segment: ftyp + moov]
  PKG --> SEG[Keyframe-aligned media segments: moof + mdat]
  SEG --> PLAY[HLS media playlist]
  INIT --> PLAY

  CONSENT[recording consent store] --> REC[recording_prototype_test.go recorder]
  LIVE[Live SFU room] -. no current integration .-> REC
  WHIP[whip_prototype_test.go: SDP offer + track callback] -. room-router wiring absent .-> LIVE
  CDN[cdn_sim_test.go synthetic edge simulator] -. simulated measurements only .-> FILE
```

- `outputs/packager.go` parses Annex-B NAL units, emits MP4 boxes, constructs AVC configuration, emits keyframe-aligned media segments and writes HLS playlists. `cmd/hami-packager` is the CLI wrapper.
- `outputs/live_hls.go` provides an in-memory RTP-to-CMAF/HLS sliding-window packager with bounded segments and isolated segment reads. It has focused STAP-A/FU-A, corruption, memory-bound, FFmpeg decode and isolation tests. It is a library/component test surface and is not connected to a live room HTTP egress route.
- `recording_prototype_test.go` has consent persistence, recording state, segment bookkeeping, MP4 finishing/remux and expiry/deletion helpers. It is not connected to live room output or a production egress HTTP API.
- `whip_prototype_test.go` implements an SDP offer handler and track callback prototype; it is not integrated with room router admission and forwarding.
- `cdn_sim_test.go` simulates edge/origin fetches and hit ratios; it is not a deployed CDN.
- `multinode_prototype_test.go` maintains in-memory node/room state, heartbeat, placement, drain/recovery and worker cascade. It has no cross-host media relay or durable shared state; current recovery tests do not recreate live PeerConnections on another host.

## 16. Admin, observability, readiness and shutdown

```mermaid
flowchart TB
  ADMINREQ[Admin HTTP request] --> AUTH[adminAuth / requireAdmin]
  AUTH --> ROOMOPS[production room create/list/delete]
  ROOMOPS --> REG[roomManager + runtime leases]
  AUTH -. test only .-> TESTOPS[admin_test_helpers_test.go: moderation + webhook simulation]

  SERVER[server components] --> METRICS[Prometheus / metrics snapshots]
  SERVER --> LOG[structured logger]
  SERVER --> READY[dependency readiness registry]
  SIGNAL[shutdown signal] --> SHUT[drain rooms / close resources]
  SHUT --> READY
  METRICS --> DASH[observability/dashboard.json]
  READY --> ALERT[observability/alerts.yaml]
```

`observability_prototype_test.go` defines test-only in-process metrics, Prometheus text formatting, structured logging, alert rule evaluation, dependency readiness and shutdown coordination. It is not wired into the serving path. `observability.go` contains the production startup validator and readiness helper used by the M7-H health path; `room_runtime.go` and `main.go` expose SFU stats, counters and `/metrics`. Browser `serve` protects `/metrics` with the existing admin bearer key. The M7-H inherited metrics route and separate proof/harness metrics listener are loopback-only; the inherited route is not Bearer-protected. Do not present the test-only prototype as a production operations subsystem. `admin.go` exposes authenticated room create/list/delete only; moderation and webhook behavior is test-only and not mounted by the live server.

## 17. Existing tests and what they validate

```mermaid
flowchart TB
  SRC[Go runtime + internal packages] --> UNIT[unit / parser / state tests]
  SRC --> INT[in-process Pion integration tests]
  SRC --> RACE[concurrency / race tests]
  SRC --> FUZZ[SDP / RTP / RTCP / signaling fuzz smoke]
  SDK[sdk/web] --> JS[node test suite]
  BROWSER[serve + embedded browser app] --> E2E[headless Chromium E2E]
  SCRIPTS[scripts/] --> POLICY[leak scan / source manifest / result validation]
  UNIT --> CI[GitHub Actions CI]
  INT --> CI
  RACE --> CI
  FUZZ --> CI
  JS --> CI
  E2E -. separate invocation / result artifact .-> CI
  POLICY --> CI
```

Test names are indexed in Appendix B. The broad test design includes auth scope, room concurrency/draining, track and subscription cleanup, NACK queue bounds/recovery, frame assembly, slow-viewer isolation, audio forwarding, ICE/TURN behavior, H.264 layers/adaptation, observability, browser client protocol, LiveState replay/epoch rules, Hami Core discovery/ledger/operator gates, packager output structure and platform parsers.

### CI at this snapshot

`.github/workflows/ci.yml` has three Ubuntu jobs: `check`, `loopback-integration`, and `browser-recovery`. The first two run the standard leak, source-manifest, atlas, SDK, Go, race, fuzz, and loopback checks. `browser-recovery` runs the production browser-serving path in headless Chrome with synthetic media and an isolated temporary CDP profile for `TestBrowserServeTokenRefreshReconnect`, `TestBrowserServeServerRestartRecovery`, `TestBrowserServeUDPImpairmentReconnect`, and `TestBrowserServeTerminalFailureReconnect`, then uploads scrubbed JSON results and telemetry for 14 days. The terminal-failure scenario treats aggregate `connectionState=failed` recovery separately from native `iceConnectionState=failed` evidence. The harness uses a non-default Chrome user-data directory, required by Chrome 136+ for remote debugging. These are same-host browser/loopback results, not separate-network or mobile proof. The other jobs install an FFmpeg WHIP client through Docker for a dedicated WHIP test helper; this CI setup detail is not part of the production media path.

## 18. Deployment, build and release support

```mermaid
flowchart LR
  DEV[Developer / Codespace] --> BUILD[Go toolchain + go.mod/go.sum]
  BUILD --> BIN[hami-media binary]
  BIN --> SYSTEMD[deploy/hami-media.service + .socket]
  SYSTEMD --> FD[systemd socket activation: listener fd 3 / private token fd 4]
  FD --> M7H[m7h-sfu server]
  BUILD --> LAUNCH[deploy/launch helper]
  BUILD --> DOCKER[Dockerfile: proof/capacity style image]
  CI[GitHub Actions] --> VALIDATE[format / vet / test / race / fuzz / leak / SDK]
  VALIDATE --> RELEASE[scripts/release-check.sh + reproducible build]
```

- `deploy/hami-media.service` and `.socket` configure systemd service/socket activation for the M7-H server contract.
- `deploy/launch/main.go` is a launch helper.
- `Dockerfile` is multi-stage and builds a non-root runtime image, but comments call out the listener contract gap: M7-H accepts inherited fd 3 and does not expose a normal `--listen` flag; it is not a ready-made general-purpose browser server image.
- `.devcontainer/devcontainer.json` configures the Codespaces/devcontainer environment.
- `.githooks/pre-commit` is a repository local hook; CI does not depend on the user enabling it.
- `scripts/build-reproducible.sh`, `release-check.sh`, `source-manifest.py` and validation scripts support build/provenance/release checks.

## 19. Current known boundaries that alter how the drawings must be interpreted

These are not optional footnotes. They determine which arrows are real and which are only planned/prototyped:

1. Browser `serve` is an experimental browser-facing HTTP service. It does not terminate TLS itself; the automatic browser-token mint endpoint is loopback/same-origin only. Remote clients need operator-minted room/role tokens and external trusted HTTPS/network controls.
2. Public-network ICE/TURN/NAT traversal has not passed the full real-browser remote-network end-to-end verification path.
3. Media codec support is H.264-focused; VP8/VP9/AV1 are not a verified supported matrix. Opus audio has separate forwarding/proof helpers.
4. Adaptive RID switching consumes REMB, not TWCC; browser negotiation/decoded-frame continuity and physical packet-loss behavior remain unverified.
5. Slow-viewer behavior is bounded queue pressure, layer step-down and eventual stop; it is not a complete WAN congestion-control implementation.
6. Multi-room routers and room-scoped tokens exist; sustained production noisy-neighbor capacity is not established. Short synthetic/browser/Pion tests are narrower claims.
7. No independent per-track/subscription bandwidth, file-descriptor or per-room CPU/memory budgets are established by the current admission layer.
8. `multinode_prototype_test.go` is in-memory and in-process; it is not a cross-host media data plane.
9. `whip_prototype_test.go` does not provide a complete room-integrated WHIP ingest path; RTMP/SRT ingest is absent.
10. Recording helpers and the file-based HLS packager are not live room egress/recording services.
11. The browser JavaScript/TypeScript SDK is now packaged with CommonJS, ESM, and TypeScript entrypoints (`package.json` v0.5.0). Native Flutter/Swift/Kotlin/React Native SDKs remain absent. Direct-peer, LiveState, and PeerTree helpers remain experimental; packaging does not certify remote devices/networks or automatic media reconnect.
12. `room_state_helpers_test.go` contains a test-only in-memory `messageBus` and fake session-resume store. Neither is wired to live Pion DataChannels or the browser SDK. `internal/livestate` has a separate Pion state-channel helper, but that is not equivalent to a product-wide media/data-channel service.
13. This atlas is pinned to `09dbce11c64e37d5589286e61c6b3eff0b0736b5`. It includes the room/admin production/test boundary split and the current live-HLS, 5,000-room identity, multitrack, TURN TCP/TLS, browser recovery, and browser payload inventories.
14. A 19,000 participant selective topology configuration is a logical test contract; its construction does not establish 19,000 live peer media delivery capacity.
15. Hami's router forwarding metric population does not yet match LiveKit's primary/retransmit telemetry population. Do not claim a matched CPU-per-packet win from incompatible counters.

## 20. What the current architecture does *not* contain

- No `internal/sfu` package or public importable SFU library.
- No single shared room/session database or durable cluster registry.
- No distributed room placement, cross-host media relay, or live PeerConnection migration.
- No integrated WHIP-to-room, RTMP or SRT ingest.
- No live recording/egress pipeline consuming room RTP.
- No media transcoding pipeline in the central forwarding path.
- No general-purpose CDN or edge delivery network.
- No standard browser-to-browser data channel messaging service wired from the room message bus.
- No proven P2P/direct media win in the SFU CPU benchmark.
- No proven ≥2× matched LiveKit OSS CPU-per-packet advantage established by architecture alone.



### Receiver-feedback evidence bridge (19 December 2026)

The T04 serving path stores the latest matching RTCP ReceiverReport
fraction-lost value and valid RTCP-derived RTT with freshness timestamps in
subscription atomics. `room_runtime.go` samples those atomics only on the
stats path, aggregates eligible adaptive subscriptions over a 30-second
window, and calculates nearest-rank percentiles across the combined room
sample set. `serve.go` removes the nested feedback object from unauthenticated
`/stats`; `internal/hamicore/core.go` validates the nested contract;
`delivery.go` records availability and first-sample gauges; and
`delivery_intelligence.go` summarizes those gauges.

No viewer identifiers, SSRCs, packet sequences, or raw per-viewer records
are exported. A sample is an adaptive subscription (usually a viewer-to-track
relation), not a unique viewer. These metrics do not yet represent unique
viewer goodput, decoded quality, or playout delay.
