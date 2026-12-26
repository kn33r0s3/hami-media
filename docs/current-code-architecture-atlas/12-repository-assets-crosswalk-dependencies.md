## Appendix E — non-source repository inventory and how each group participates

### Root metadata and project contracts

| Paths | Purpose |
|---|---|
| `README.md`, `CHANGELOG.md`, `REPORT.md`, `CONTRIBUTING.md`, `SECURITY.md`, `LICENSE`, `NOTICE`, `.gitignore`, `.githooks/pre-commit`, `AGENTS.md`, `.github/copilot-instructions.md`, `.github/prompts/hami-session-1.prompt.md`, `llms.txt`, `package.json`, `openapi.yaml` | User-facing scope/quickstart, release history, experiment report, contributor/security/license policy, ignore and local hook behavior, standing Copilot charter and reusable first-session prompt. `REPORT.md` and archived evidence are historical/current evidence documents, not runtime source. |
| `go.mod`, `go.sum`, `profiles.json` | Go module/toolchain and dependency graph; checksummed dependencies; runtime profile configuration data. |
| `.devcontainer/devcontainer.json`, `Dockerfile`, `.github/workflows/ci.yml` | Development environment, container build specification, CI workflow. |

### Documentation inventory

`docs/MASTER-TRACK.md` is the one canonical execution roadmap; the numbered atlas chapters map the source snapshot. The roadmap and its links are the governance overlay for current work.

`docs/` currently contains the following top-level active documents. The active docs define operator, API, capacity, safety and evidence procedures; they do not replace source behavior at the pinned commit.

- `docs/current-code-architecture-atlas/13-repository-inventory-and-quality-audit.md` — full-tree counts, Go LOC accounting, file dispositions, fixed-track crosswalk and redundancy audit.
- `docs/session-log.md` — dated session summaries and verification records (added 9 December 2026).
- `docs/MASTER-TRACK.md`, `docs/agent-integration.md`, `docs/developer-integration.md`, `docs/api-auth.md`, `docs/api.md`, `docs/approval-register.md`, `docs/architecture.md`, `docs/auth-turn.md`, `docs/benchmark-preregistration.json`, `docs/canonical-repo.md`, `docs/capability-status.md`, `docs/capacity.md`, `docs/change-log.md`, `docs/ci.md`, `docs/configuration.md`, `docs/cost-comparison.md`, `docs/counts-table-rule.md`, `docs/delivery-economics.md`, `docs/direct-media-multicast.md`, `docs/environment.md`, `docs/fail-before-pass-after-register.md`, `docs/free-live-stream.md`, `docs/goroutines-per-viewer.md`, `docs/guidebook-progress.md`, `docs/hami-core-recovery-and-autonomy.md`, `docs/hami-core-v0.md`, `docs/hami-evolution-v1.md`, `docs/hami-evolution-v2.md`, `docs/hami-livekit-campaign-status.md`, `docs/heap-cap-18.5.md`, `docs/host-preflight-18.1.md`, `docs/integration.md`, `docs/known-limitations.md`, `docs/known-results-swap-zero-entry.md`, `docs/known-results.md`, `docs/launch.md`, `docs/livekit-comparison-19.1.md`, `docs/livekit-comparison-oss.md`, `docs/load-test.md`, `docs/nack-retransmission-test.md`, `docs/nightly-scale.md`, `docs/operator.md`, `docs/per-viewer-memory-budget.md`, `docs/preregistration-16.1-16.2.md`, `docs/receiver-isolation.md`, `docs/sdk.md`, `docs/setup.md`, `docs/share-demo.md`, `docs/soak-test-15.8.md`, `docs/source-manifest.json`, `docs/stop-rules.md`, `docs/swap-rule-18.2.md`, `docs/systemd-install-17.2.md`, `docs/tier-cost-20261203.md`, `docs/troubleshooting.md`, `docs/turn.md`.
- `docs/ci/loopback-job.yml` is the separately maintained loopback CI job specification/document fragment.
- `docs/wiki/Configuration-Reference.md`, `docs/wiki/Home.md`, `docs/wiki/Modes.md`, `docs/wiki/Quickstart-Pair-Mode.md` are wiki content.
- `docs/archive/` contains historical decision/research/proof records: `build-contribute-adopt-framework-19.2.md`, `cluster-e-evidence-15.2.md`, `cluster-e-report.md`, `comparison-16.6.md`, `decision-gate-a-16.7.md`, `docker-image-17.1.md`, `license-audit-17.5.md`, `livekit-install-16.3.md`, `log-evidence-status.md`, `name-trademark-check-17.6.md`, `release-checklist-17.8.md`, `upstream-proposal-outline-19.3.md`, `versioning-17.7.md`.
- `docs/archive/joblist/cluster-a/`: `README.md`, `baseline-vm-2026-11-25.md`, `build-reproducibility-2026-11-25.md`, `canonical-vs-mirror.diff`, `job-2.8-decision.md`, `literal-track-ids-2026-11-25.txt`, `source-manifest-2026-11-25.sha256`.
- `docs/archive/joblist/cluster-b/`: `allocs-5-3-5-4-001.md`, `cpu-profile-5-8-001.md`, `egress-shard-5-9-001.md`, `fault-injection-4-1-001.md`, `fix31-reverify-4-2-001.md`, `forced-drop-4-4-001.md`, `goroutines-stacks-5-7-001.md`, `isolation-5-11-001.md`, `job35-property-tests-001.md`, `mutex-profile-5-1-001.md`, `nack-profiles-4-5-001.md`, `per-packet-locks-5-2-001.md`, `per-viewer-memory-5-10-001.md`, `retransmit-window-4-3-001.md`, `slow-viewer-4-7-001.md`, `stallgate-5-6-001.md`, `timing-5fps-after-001.json`, `timing-5fps-before-001.json`.
- `docs/archive/joblist/cluster-c/`: `cluster-c-admin-api.md`, `cluster-c-cellular-profile.md`, `cluster-c-codecs.md`, `cluster-c-results.md`, `cluster-c-signaling-spec.md`, `cluster-c-threat-model.md`.
- `docs/archive/joblist/cluster-d/`: `10-clients.md`, `11-multi-region-decision.md`, `11-shared-state-decision.md`, `12-audio-rung-benchmark.md`, `12-mixing-decision.md`, `13-ingest.md`, `13-latency-method.md`, `13-packager.md`, `14-metrics.md`, `14-os-tuning.md`, `14-runbook.md`, `cluster-d-report.md`.

### Recorded results and evidence fixtures

- `results/baseline-linux/`: `nack.jsonl`, `table.md`, `tests.jsonl` — Linux baseline NACK/test/table data.
- `results/benchmarks/bench-20261125-081224-9b253faf.json` — dated benchmark artifact.
- `results/counts-table-20261125.txt` — dated count summary.
- `results/scans/trivy-fs-20261125.json` — vulnerability scan result.
- `results/soak-pilot/soak-20261125-083047.hardware.json`, `soak-20261125-083047.samples.tsv` — hardware and time-series sample records for a soak pilot.
- `results/test-all/` contains repeated test-run captures. Run IDs: `20261127T124955Z-X1TjjB`, `20261127T125709Z-be6Ls8`, `20261127T134122Z-wJtCLn`, `20261127T134525Z-rgbswD`, `20261127T145707Z-RblxKO`, and `20261127T150332Z-6niqBo`. Each of the first six run directories includes fuzz outputs for `FuzzParseRTCP`, `FuzzParseRTP`, `FuzzParseSDP`, and `FuzzSignalingJSON`, plus `leak.txt`, `nack.txt`, `race.txt`, `steps.tsv`, `summary.json`, `unit.txt`, and `vet.txt`. `20261128T141000Z-Rvqv8B/summary.json` is a later summary-only run capture.
- `results/vm-linux-baseline/image-digest.txt`, `tests.txt` — VM baseline image and test record.
- `test/` has browser/multi-room run evidence: `multiroom_browser_results-2026-12-01T21-46-45-922Z.json`, `multiroom_browser_results-2026-12-01T21-49-04-114Z.json`, `multiroom_browser_results.json`, `multiroom_browser_run_2.txt`, `multiroom_browser_run_3.txt`, `multiroom_scale_results.txt`, `s2_before_result.json`, and `s2_result.json`. These are recorded outcomes, not source code or new runtime code paths.

### Monitoring and product assets

- `observability/alerts.yaml`, `observability/dashboard.json`: dashboard and alert configuration data.
- `deepar/README.md`, `deepar/catalog.json`, `deepar/effects/README.md`, `deepar/previews/.gitkeep`: optional DeepAR effect catalog/docs/previews; assets are used by the streamer example when the external SDK/effects are available, not by the SFU packet router.
- `examples/browser-token.js`, `examples/direct-peer.html`, `examples/feed.html`, `examples/relay-tree.html`, `examples/streamer.html`, `examples/viewer.html`: browser examples.
- `sample-apps/web/README.md`, `sample-apps/web/index.html`: separate minimal web sample.

## Appendix F — Dependency and trust boundaries

```mermaid
flowchart LR
  APP[Hami root package] --> PION[github.com/pion/webrtc/v4 v4.2.26]
  PION --> ICE[ice/v4 v4.4.8]
  PION --> RTP[rtp v1.10.6]
  PION --> RTCP[rtcp v1.2.20]
  PION --> SRTP[srtp/v3 v3.1.3]
  PION --> DTLS[dtls/v3 v3.1.15]
  APP --> TURN[turn/v5 v5.1.3]
  APP --> STUN[stun/v4 v4.0.1]
  APP --> INTERCEPT[interceptor v0.1.51]
  APP --> CORE[internal/hamicore]
  PACKCLI[cmd/hami-packager] --> PACK[outputs]
  CORE -. independent internal package .-> OS[standard library + OS APIs]
```

Direct module requirements in `go.mod`: `github.com/pion/ice/v4 v4.4.8`, `github.com/pion/interceptor v0.1.51`, `github.com/pion/logging v0.2.4`, `github.com/pion/rtcp v1.2.20`, `github.com/pion/rtp v1.10.6`, `github.com/pion/srtp/v3 v3.1.3`, `github.com/pion/stun/v4 v4.0.1`, `github.com/pion/turn/v5 v5.1.3`, `github.com/pion/webrtc/v4 v4.2.26`. Indirect dependencies are pinned in `go.mod`/`go.sum`: `google/uuid`, Pion datachannel/DTLS/mDNS/randutil/SCTP/SDP/transport, `wlynxg/anet`, and `golang.org/x/crypto`, `x/net`, `x/sys`, `x/time`.

## Appendix G — File/function-to-responsibility crosswalk

This crosswalk is the quickest way to locate the owning source for a runtime behavior:

| Behavior to inspect | Primary source owner | Interacting source |
|---|---|---|
| Process entry, flags, mode validation | `main.go: main`, `validateMode` | `capacity.go`, `internal/hamicore/core.go` |
| Browser server setup/routes | `serve.go: runServeMode`, `newBrowserServeMux` | `peer_signal.go`, `auth.go`, `room_runtime.go` |
| Browser PeerConnection lifecycle cleanup | `serve.go: watchServePeerLifecycle`, `cleanupServePublisherPeer`, `cleanupServeViewerPeer` | `serve_media_tracks_test.go`; publisher/viewer endpoint locks and process admission |
| M7-H server/mux endpoints | `main.go: runM7HSFUServer`, `handle*`; `sfu_mux.go` | `room_runtime.go`, `auth.go` |
| Room creation/deletion/concurrency | `rooms.go: roomManager` methods | `room_runtime.go` lease/admission methods; `serve.go` state cleanup |
| Token identity/role/room | `auth.go` | `limits.go`, `serve.go`, `main.go` handlers |
| Publisher registration / track lifetime | `main.go: registerPublisher`, `registerTrack`, `unregisterTrack` | `room_runtime.go`, `serve.go` |
| Viewer registration / subscribe permissions | `main.go: registerViewer`, `authorizeSubscription`, `subscribe` | `auth.go`, `room_runtime.go`; `room_state_helpers_test.go` is a separate test-only model |
| Per-packet fan-out | `main.go: forwardTrack`, `enqueueRTPFromSourceWithCopy` | router snapshot and subscription queue methods |
| RTP cache / retransmit horizon | `main.go: rememberPacket`, `evictExpiredPackets`, `cachedPackets` | `retransmit_test.go`, queue-age configuration |
| Viewer output write | `main.go: forwardQueuedRTP`, `sfuSubscription.writeRTP` | Pion TrackLocalStaticRTP/TrackLocalWriter |
| Viewer RTCP/NACK path | `main.go: forwardFeedback`, `nackWorker`, `processQueuedNACK`, `handleNACK` | route/cache functions, `auth.go` for subscription authorization |
| Adaptive RID/layer switching | `main.go` adaptive source/sequence route methods | `adaptation.go`, `profiles.go` |
| STUN/TURN/ICE | `ice.go`, `turn.go` | root platform files, `auth.go` TURN claims |
| Browser member/chat/SSE | `serve.go` | `peer_signal.go`, `rooms.go` message-bus distinction |
| Admin room endpoints | `admin.go`: auth + room create/list/delete | `roomManager`; `admin_test_helpers_test.go` is test-only moderation/webhook simulation |
| Metrics and SFU stats | `main.go`, `room_runtime.go`, `serve.go` | `resources.go`, host platform files; test-only `observability_prototype_test.go` is not wired into the serving endpoint |
| Host preflight/watchdog/heap budget | `main.go` | `capacity.go`, root `platform_*.go`, `resources.go` |
| Benchmark scoring and stall attribution | `latency.go`, `stallgate.go`, `main.go` | `latency_measure_test.go`, proof tests |
| Fault injection and impairment | `faultinject.go`, `impairment.go` | `main.go` proof configuration |
| Hami Core learning/ledger | `internal/hamicore/core.go`, `discovery.go` | `architecture.go`, `delivery.go`, `operator.go`, platform readers |
| Hami Core delivery intelligence | `internal/hamicore/core.go` (`Run` dispatch), `delivery_intelligence.go` | hash-verified `core.go` ledger reader; `delivery.go` observation schema; `discovery.go` REAL/TEST/MOCK/HYPOTHESIS classes; `delivery_intelligence_test.go`; `docs/hami-core-v0.md` |
| Receiver-feedback evidence bridge | `main.go` (`sfuSubscription.observeReceiverReport`), `room_runtime.go` (`receiverFeedbackStats`), `serve.go` (authenticated stats redaction), `internal/hamicore/core.go` and `delivery.go` | RTCP-derived RTT/fraction-lost freshness; 30-second adaptive-subscription aggregate; hash-chained Core ledger and delivery-intelligence percentiles; no viewer identifiers |
| Hami Core managed SFU trials | `internal/hamicore/operator.go` | root executable HTTP/Pion endpoints; `core.go` ledger |
| Direct media experiment | `internal/hamicore/directmedia.go`, `directmedia_worker.go` | `core.go`, OS readers; intentionally separate from SFU |
| Direct browser-to-browser WebRTC | `peer_signal.go`, `sdk/web/hami-direct.js` | `serve.go`, `sdk/web/hami.js` |
| Replaceable state channel | `internal/livestate`, `sdk/web/livestate.js` | direct peer browser logic |
| Peer-tree fanout plan | `sdk/web/peertree.js` | peer list `serve.go` and direct peer client |
| Offline MP4/HLS output | `outputs/packager.go` | `cmd/hami-packager/main.go` |
| Exploratory Linux CPU test of Hami and LiveKit (test tool, not used by `serve`) | `scripts/linuxcpu/main.go`, `scripts/linuxcpu/signaling.go` | `scripts/linux-cpu-experiment.py`, `docs/load-test.md` |
| Recording prototype | `recording_prototype_test.go` | packager helper; no current live room integration |
| WHIP prototype | `whip_prototype_test.go` | Pion PeerConnection, but no current room-router ingress integration |
| Multi-node model | `multinode_prototype_test.go` | in-process room model; no cross-host data transport |

## Appendix H — Current source links at the pinned commit

- [Full source tree at `09dbce1`](https://github.com/kn33r0s3/hami-media/tree/09dbce11c64e37d5589286e61c6b3eff0b0736b5)
- [Master track — single canonical roadmap](../MASTER-TRACK.md)
- [Root SFU + proof implementation: `main.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/main.go)
- [Browser service: `serve.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/serve.go)
- [Room manager: `rooms.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/rooms.go)
- [Room runtime: `room_runtime.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/room_runtime.go)
- [Auth: `auth.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/auth.go)
- [Adaptive rendition: `adaptation.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/adaptation.go)
- [Hami Core discovery: `internal/hamicore/discovery.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/internal/hamicore/discovery.go)
- [Hami Core operator: `internal/hamicore/operator.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/internal/hamicore/operator.go)
- [LiveState Go protocol: `internal/livestate/frame.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/internal/livestate/frame.go)
- [Browser SDK: `sdk/web/hami.js`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/sdk/web/hami.js)
- [Offline packager: `outputs/packager.go`](https://github.com/kn33r0s3/hami-media/blob/09dbce11c64e37d5589286e61c6b3eff0b0736b5/outputs/packager.go)

## Final boundary statement

This atlas is the architecture of the **current repository snapshot**, including its current prototypes and current gaps. It accounts for the current Go declarations, test declarations, browser-side entry points, scripts, build/deployment files, documentation groups and evidence artifacts. It does not imply that every optional prototype is connected to production, that every test is a production test, or that the current SFU has passed a matched LiveKit performance gate. The source remains the authority for exact statement-level semantics; this document supplies the whole-system map and the connections between those statements.

