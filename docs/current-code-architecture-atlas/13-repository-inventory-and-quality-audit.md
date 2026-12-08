# Repository inventory, line accounting and quality audit

**Repository:** `kn33r0s3/hami-media`  
**Branch:** `main`  
**Source snapshot:** `a8d94f5617a21d33fb2284a9f355cd721a1974ce`  
**Audit date:** 8 December 2026  
**Role:** Inventory appendix to the one fixed [master track](../MASTER-TRACK.md). This is not a second roadmap.

## 1. Counting method and limits

The inventory was taken from GitHub's recursive Git tree at the source snapshot. File sizes are the Git tree's byte sizes. Line counts are from fetched UTF-8 file contents using the same newline-counting convention as `wc -l` (a trailing newline does not add a phantom line). Counts include comments, tests, fixtures and generated text unless explicitly separated; they are not statements about executable instruction count, memory use or binary size.

The function/declaration inventories in chapters 05–08 and 11, Go test inventory in chapters 09–10, and file/evidence crosswalk in chapter 12 remain the per-file indexes. This appendix adds their full-tree accounting, ownership and disposition rules.

## 2. Whole-repository inventory

| Measure | Value |
|---|---:|
| Tracked files | 428 |
| Tracked bytes | 4,381,974 | Git tree byte total at the pinned source snapshot; not runtime memory use |
| Tracked directories | 48 |
| Go files | 119 |
| Total Go lines | 70,684 |
| Ordinary (non-`_test.go`) Go files | 48 |
| Ordinary Go lines | 45,107 |
| Go test files (`*_test.go`) | 73 |
| Go test/fixture lines | 25,577 |
| Source-manifest entries | 350 |
| Retained files under `results/` | 77 |

The repository tree balances exactly: **350 manifest-covered files + 77 `results/` files + 1 source-manifest file = 428 tracked files**. `scripts/source-manifest.py` deliberately excludes the manifest itself and all `results/` artifacts. The manifest is not missing those 78 entries.


### Top-level file distribution

| Top-level area | Files | Classification |
|---|---:|---|
| Repository root | 106 | Go runtime and tests, package/module files, project policy and entry-point documents |
| `docs/` | 131 | Canonical track, architecture atlas, developer/operator docs, decisions and archives |
| `results/` | 77 | Dated measurements and test-run evidence; not runtime inputs |
| `internal/` | 26 | Hami Core and LiveState separate packages |
| `scripts/` | 29 | Build, test, measurement, verification, deployment and evidence tooling |
| `test/` | 18 | Browser test harnesses and captured browser-run outputs |
| `sdk/` | 13 | Browser JavaScript/TypeScript SDK, exports and tests |
| `examples/` | 6 | Browser examples |
| `deploy/` | 7 | Service, socket, launch, proxy and environment examples |
| `deepar/` | 4 | Optional DeepAR catalog/documentation placeholders used by the streamer example |
| `cmd/` | 2 | Hami Core and offline packager command entry points |
| `outputs/` | 2 | Offline packager implementation and tests |
| `sample-apps/` | 2 | Minimal web integration sample |
| `observability/` | 2 | Dashboard and alert configuration |
| `.devcontainer/`, `.githooks/`, `.github/` | 3 | Development environment, local hook and CI configuration |

## 3. Go source accounting

| Go area | Lines | Meaning |
|---|---:|---|
| All Go files | 70,684 | Ordinary source plus tests and fixtures |
| Ordinary build files | 45,107 | 48 non-`_test.go` files; includes separate commands and experimental packages, not just `-mode serve` |
| Test/fixture files | 25,577 | 73 `*_test.go` files |
| `main.go` | 18,422 | Central CLI, proof harness and SFU implementation |
| `main_test.go` | 3,553 | Tests associated with the central package |
| `internal/hamicore` | 23,268 | 18,297 implementation + 4,971 test lines; separate experimental observer/discovery/operator package |
| `internal/livestate` | 682 | 307 implementation + 375 test lines; bounded state-channel helper, not a video codec |

These areas overlap the all-Go totals and must not be added to them again. `main.go` is the largest single maintainability concentration. `internal/hamicore` is a substantial but separate experimental subsystem; it is not imported into the default SFU server path. The two figures are not evidence that either package is unused or should be deleted.

Other material source surfaces include:
- `sdk/web/`: 2,193 lines of JavaScript, TypeScript declarations, exports and tests (2,353 including its README); `hami.js` is 626 lines and `hami.test.js` is 338.
- `test/browser_e2e.mjs`: 1,300 lines of browser end-to-end harness.
- `scripts/`: 2,666 lines across 29 build, test, benchmark, evidence and operational scripts.
- `examples/`: 1,906 lines across six browser examples/token helper.
- `REPORT.md`: 1,904 lines of research/evidence narrative, not executable code.

## 4. Ten test-only files reclassified out of the ordinary Go build

Repository-wide reference searches found each of the following files used only by tests, not by the production `serve` call path or another production caller. They have been renamed as `*_test.go`, preserving content and test coverage while excluding these prototypes/fixtures from ordinary builds.

| Former path | Current path | Lines | Current role | Track |
|---|---|---:|---|---|
| `audio_ext.go` | `audio_ext_prototype_test.go` | 273 | Synthetic Opus forwarding, active-speaker, DTX and AV-sync helpers | Test fixture only; not a live room audio service |
| `client_errors.go` | `client_errors_test.go` | 75 | Client error validation/scrubbing helpers | Test fixture only; no live client-error endpoint |
| `latency_measure.go` | `latency_measure_test.go` | 94 | Glass-to-glass/HLS measurement helpers | Test/report fixture only; not a live runtime API |
| `cdn_sim.go` | `cdn_sim_test.go` | 117 | Synthetic edge-cache/CDN simulator | Test fixture only; not deployed CDN |
| `clusterd_test_helpers.go` | `clusterd_test_helpers_test.go` | 31 | FFmpeg/ffprobe test-file helper | Test support |
| `multinode.go` | `multinode_prototype_test.go` | 389 | In-memory node/room placement and in-process worker-cascade model | Test prototype; no cross-host data plane |
| `observability.go` | `observability_prototype_test.go` | 358 | Metrics/logging/readiness/shutdown helper prototype | Test fixture only; not wired into live serve metrics/readiness |
| `recording.go` | `recording_prototype_test.go` | 227 | Recording-consent, segment, remux and retention prototype | Test prototype; not live room egress |
| `session_resume.go` | `session_resume_helpers_test.go` | 63 | Bounded in-process reconnect-loop fixture | T02 test only; not browser reconnect |
| `whip.go` | `whip_prototype_test.go` | 112 | Standalone WHIP SDP handler prototype | Test prototype; not room-integrated ingest |

**Total reclassified: 1,739 lines.** No function behavior or test assertion was deleted in this rename. The move narrows the normal package build; it does not certify these features. In particular, the reconnect fixture is not the SDK's reconnect implementation, the WHIP prototype is not connected to room admission/forwarding, the recording helper is not attached to live room RTP, and the multi-node model has no cross-host media transport or durable shared state.

### Additional production/test boundary cleanup

Two more test-only files now hold functionality that is not wired into the live service. They are additions to the test build, not part of the ten-file rename total above.

| Test-only file | Lines | Contents | Production boundary |
|---|---:|---|---|
| `room_state_helpers_test.go` | 349 | Participant/track/metadata model, layer-switch authorization fixture, fake resume store, in-memory message bus | `rooms.go` no longer stores participant/track/profile/metadata maps; it contains only room runtime/drain lifecycle and `roomManager`. This helper is not live room state, reconnect service, or Pion DataChannel. |
| `admin_test_helpers_test.go` | 245 | Test HTTP dispatcher for kick/mute/permissions and webhook HMAC/retry model | `admin.go` production surface is auth plus room create/list/delete through `roomManagementOnly()`. The test harness is not mounted by the server; moderation and webhooks are not production capabilities. |

This leaves 12 root-package test-only support files in the Go test build: the ten reclassified helpers/prototypes in section 4 plus these two isolated model/harness files. Their presence supports regression tests and preserves research, but must not be used as a production capability claim.


## 5. Fixed-track file ownership crosswalk

These are primary ownership anchors, not mutually exclusive file silos. Shared source such as `main.go`, `serve.go`, `auth.go`, `room_runtime.go` and their tests may participate in more than one track. Always inspect actual call sites and the production mode before editing.

| Fixed track | Main source and evidence owners | What the track must prove |
|---|---|---|
| **T00 — Repository truth** | `AGENTS.md`, `docs/MASTER-TRACK.md`, `docs/current-code-architecture-atlas/`, `scripts/source-manifest.py`, `docs/source-manifest.json` | Exact file/line inventory, source manifest, change provenance and pre-change scan |
| **T01 — SFU correctness** | `main.go`, `rooms.go`, `room_runtime.go`, `serve.go`, `sfu_mux.go`, root forwarding/router code; `forwarding_matrix_test.go`, `forwarding_audio_test.go`, `isolation_forwarding_test.go`, `room_runtime_test.go`, `serve_media_tracks_test.go` | Correct media forwarding, room/peer isolation, independent slow-viewer behavior, clean lifecycle and no forbidden decode/transcode on the SFU path |
| **T02 — Session lifecycle** | `serve.go`, `signaling.go`, `peer_signal.go`, existing `sdk/web/hami.js`, `sdk/web/hami.test.js`, `production_signaling_test.go`, `serve_media_tracks_test.go`; `session_resume_helpers_test.go` and the fake store in `room_state_helpers_test.go` are test fixtures only | Real browser publisher/viewer reconnect, ICE restart or safe renegotiation, token refresh, cleanup and recovery under churn |
| **T03 — Public network** | `ice.go`, `turn.go`, `security.go`, `platform_*.go`, `deploy/Caddyfile.example`, `docs/turn.md`, `docs/auth-turn.md`, `turn_test.go` | Remote browser/device ICE, NAT traversal, UDP and restricted-network relay paths, secure signaling edge and repeatable external-network proof |
| **T04 — Media quality** | `adaptation.go`, `profiles.go`, `codecs.go`, `timing.go`, `faultinject.go`, `impairment.go`, `stallgate.go`, `latency.go`; test-only `audio_ext_prototype_test.go` and `latency_measure_test.go`; retransmission, NACK, layer, slow-viewer and impairment tests | Receiver-visible frame continuity, loss recovery, correct layer changes, tail latency and behavior under impaired links |
| **T05 — Capacity** | `capacity.go`, `limits.go`, `resources.go`, `room_runtime.go`, `main.go`, `scripts/load-test.py`, `scripts/soak.sh`, `scripts/nightly-scale.sh`, capacity/resource tests and `docs/capacity.md` | 5,000 available rooms separately from 10-publisher/5,000-viewer room target and aggregate active-room safe capacity |
| **T06 — Developer integration** | `sdk/web/`, `package.json`, `openapi.yaml`, `docs/api.md`, `docs/sdk.md`, `docs/developer-integration.md`, `examples/`, `sample-apps/` | Install, authenticate, publish, subscribe, recover, leave and upgrade with a complete supported developer contract |
| **T07 — Operations/security** | `auth.go`, `security.go`, `admin.go` (live room create/list/delete only), `room_runtime.go`, `serve.go`, test-only `admin_test_helpers_test.go`, `client_errors_test.go` and `observability_prototype_test.go`, `deploy/`, `Dockerfile`, `.github/workflows/ci.yml`, `scripts/release-check.sh`, `scripts/vuln-scan.sh`, `docs/operator.md` | Secure configuration, readiness, metrics, shutdown/draining, deployment, upgrade/rollback and supportable operations |
| **T08 — Multi-node** | `multinode_prototype_test.go`, `multinode_test.go`, room runtime/placement design documents | Promote only after separate processes, durable shared state and real cross-host media/control/failover are implemented and tested |
| **T09 — LiveKit comparison** | test-only `cdn_sim_test.go`, `clusterd_test_helpers_test.go`; `scripts/compare-livekit.py`, `scripts/benchmark-runner.sh`, `docs/benchmark-preregistration.json`, `docs/livekit-comparison-oss.md`, `docs/livekit-comparison-19.1.md`, retained benchmark results | Preregistered matched hardware/network/media/load comparison with repeatable receiver-visible quality and resource measurements |
| **T10 — Optional research** | `internal/hamicore/`, `internal/livestate/`, `cmd/hami-core/`, `sdk/web/hami-direct.js`, `sdk/web/livestate.js`, `sdk/web/peertree.js`, direct-peer/relay-tree examples; offline packager files | Separate, permission-bounded research or optional product capabilities; never a dependency of default SFU reliability |

## 6. File disposition policy

Every repository file belongs to one of these practical classes:

- **Runtime:** required by the default server or supported service path. Must have production callers and matching tests.
- **Build/deploy/operations support:** required to build, package, deploy, configure, inspect or operate the service. Not packet-path code, but not waste.
- **Test/verification:** required to exercise behavior, catch regressions, reproduce measurements or validate releases. Test files stay in test-only paths.
- **Experimental/prototype:** deliberately isolated from the default runtime and clearly marked as incomplete. It must not be described as production capability.
- **Historical evidence/archive:** retained to preserve the provenance of measurements, decisions and past failures. It is not a current source of runtime truth.

A file being outside the default serving path is not by itself grounds for deletion. It may be needed by a documented command, example, test, build, operator, API contract or reproducibility workflow.

## 7. Redundancy and cleanup findings

### Exact duplicate scan

All 428 Git blobs were compared by blob identity. No exact duplicate production-source file was found. Exact duplicate blobs were confined to:
- zero-byte `vet.txt` run outputs (also identical to the empty `.gitkeep` placeholder);
- identical short `leak.txt` outputs under separate historical test-run IDs.

The repeated files remain in `results/test-all/` because each belongs to a separately identified run. A repeated empty output does not prove its enclosing run record is redundant. The 77 evidence files remain individually attributable.

### Semantic overlap

The audit did **not** find proof that all semantically overlapping code is absent. Exact hashes cannot find functions that implement similar behavior. Future deduplication requires a symbol/call graph plus ownership, state and lifecycle review. Do not merge or delete based only on similar names or repeated documentation terms.

The following pairs are intentionally different, not automatically duplicates:
- `docs/architecture.md` is the short conceptual map; the numbered architecture atlas is the source-level inventory.
- `docs/api.md` is the human API contract; `openapi.yaml` is its machine-readable schema.
- `docs/known-limitations.md` records limitations; `docs/capability-status.md` classifies implementation and evidence.
- `results/` files are captured runs; `docs/archive/` files preserve dated design decisions and research.

### Confirmed build-surface cleanup

The ten test-only files in section 4 were the first proven, safe scope reduction: their callers were test-only, so they were moved to `*_test.go` instead of being deleted. The ordinary Go build excludes those 1,739 lines of renamed prototype/fixture code. The two additional isolated test-only helpers in the additional boundary-cleanup subsection above keep participant/track/admin simulation out of the ordinary package too.

### Remaining review candidates — not deletion decisions

1. **`main.go` (18,422 lines):** large mixed CLI/proof/SFU concentration. Future decomposition may help maintainability, but only with a symbol/call graph, narrow package ownership and behavior-preserving regression tests. Do not rewrite the live media path as a cleanup exercise.
2. **`internal/hamicore` (23,268 Go lines including tests):** substantial separate experimental surface. Keep it outside the default SFU path; pause feature expansion while T01–T07 reliability work is active. Do not delete its research history or conflate it with the media server.
3. **Historical reports and `results/`:** do not delete captured evidence merely because newer runs exist. Any compaction must preserve run IDs, dates, hardware, commands, raw results and the reason a run is superseded.
4. **Optional examples/assets:** DeepAR, direct-peer and relay-tree examples are not required for SFU forwarding. Keep them labelled optional and verify package inclusion/runtime references before any removal.
5. **Documentation overlap:** keep one canonical mission/roadmap and one source-level atlas. Update concise user/operator docs where facts are useful; do not create another status matrix or another roadmap.

## 8. Rules for every future addition or removal

1. Search the complete repository for imports, symbols, routes, flags, environment variables, config, package exports, test callers, scripts, docs and CI references before adding or deleting.
2. Establish whether the code is reachable from `-mode serve`, another supported command, a test, an example or only a prototype.
3. Prefer extending the existing owner component. A second manager/router/queue/token system requires an explicit architecture decision.
4. Put test-only code in `*_test.go` or a clearly separate test package. Do not compile fixtures into the ordinary SFU build.
5. Every file add/move/rename/removal updates the relevant track ownership, atlas file/function/test index and source manifest.
6. Preserve historical archive paths and dated result provenance. The live source tree and exact-head tests are authoritative for current behavior.
7. Delete only after no supported runtime, command, test, sample, documentation or reproducibility consumer remains and CI proves the change safe.

**Audit conclusion:** the repository is not a flat pile of interchangeable code. It contains one serving SFU, a large central proof/CLI source file, a browser SDK, test and measurement infrastructure, deployment support, separate experimental packages, and retained evidence/history. The ten reclassified files and two additional test-only helper files above are the proven build-surface cleanup from this pass. Other removals remain evidence-gated; no unsupported claim that the remaining repository is duplicate-free at the semantic level is made.
