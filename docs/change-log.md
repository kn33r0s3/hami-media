# VM-first change log (job 0.2)

Rule: every runtime/code sync lists the VM run IDs that passed before
the sync; a runtime change without a passing VM run is not synced unless
the repository owner records an explicit exception. Documentation-only
governance changes may sync without a VM run only when no runtime behavior,
performance, security, or capacity claim changes; they must update the source
manifest, pass the repository CI/documentation checks, and explicitly state
that no VM/media test was run. Run IDs resolve through the external J7 log
manifest; raw logs are kept outside the repository and are not part of a clone.
or the working notes they cite. No host names appear in this log.
Historical log references that could not be recovered are listed in
[the archive evidence register](archive/log-evidence-status.md).

## 2026-11-25 — Cluster A: job-list sections 0, 1, 2

Working copy: `joblist-tree-a`, `main.go` sha256
`9b253fafc2a73a251101fd4435c98ec2c6e17b0f07d94594b6d918b2294fd19a`
at start. Go 1.27.4 (linux/amd64), module Go 1.24, Pion v4.2.26.

| Change | VM runs that passed before sync |
|---|---|
| Baseline suite (pre-change): full `go test ./...`, 150 pass / 6 fail — the 6 are the known sandbox UDP blocks, not code | `docs/archive/joblist/cluster-a/baseline-vm-2026-11-25.md` (raw: `/tmp/clusterA-baseline-verbose.log`, package time 122.267 s) |
| Section-2 fixes 2.1–2.10 (SRTP replay restored, upstreamQueue close, pcLifetimes delete, stored track keys, stale-publisher discard, layer keys, debug track-ID removal, Linux swap-reader decision, H.264 picture grouping, egress-shard start-after-validation) | Fail-before: `log (sha256 46de68e8d2a8, 62 lines; kept outside repo)`, `log (sha256 eb85e7f06364, 8 lines; kept outside repo)`, `log (sha256 7667c9b09ebd, 31 lines; kept outside repo)`. Pass-after: `log (sha256 f4f87c68b338, 52 lines; kept outside repo)` (17/17 new tests pass) |
| Post-fix full suite + race | `log (sha256 7b19b53445e9, 82 lines; kept outside repo)`, `log (sha256 04292a7ccc3b, 85 lines; kept outside repo)` (see 1.5/1.6 entries below) |
| Governance docs 0.1–0.7, repo docs 1.1–1.8 | Leak scan + `gofmt` + `go vet` clean; see `log (sha256 6b7ebb042dea, 1 lines; kept outside repo)` |
| Follow-up fixes found by the `test-all.sh` smoke run (same day) | `TestEgressShardStopsWhenStopped` hardened (poll instead of fixed 100 ms sleep — it failed once under full-suite load); `docs/canonical-repo.md` reworded so the leak scan passes (it quoted the old names); re-verified by `log (sha256 0e26522b1759, 31 lines; kept outside repo)` and a refreshed `log (sha256 f4f87c68b338, 52 lines; kept outside repo)` (17/17 PASS) |

Sync status: **not synced**. This tree is a VM working copy; the
coordinator merges it and the owner syncs it. Nothing in this log
claims a Mac run.

## 2026-11-28 — TURN REST and public ICE preparation (local working tree)

Working copy: Mac `main`, based on the updated `origin/main`. Go 1.27.4 (darwin/arm64), module Go 1.24, Pion version as recorded by `go.mod`.

| Change | Local verification evidence |
|---|---|
| TURN REST credential generation, browser-token TURN claims, and REST server configuration | Focused Go tests and `go build ./...` passed. |
| Public ICE address and UDP range configuration for browser `serve`; SDK ICE configuration | `node test/web-sdk-test.mjs` passed. |
| Safe verification suite on the rebased working tree | `results/test-all/20261128T141000Z-Rvqv8B/summary.json` reports PASS for leak scan, gofmt, vet, unit/integration, NACK carve-out, race, and four fuzz smoke tests. This is local Mac evidence, not a VM run. |

G2 remains open: no different-network viewer media receipt or TURN relay allocation has been verified. Capacity/load testing was not run; the reference Mac swap preflight remains above its unchanged gate. No deployment or service restart was performed.

Sync status: **not deployed**. This entry records local verification only and does not claim remote deployment or VM validation.

## 2026-12-08 — Lazy room identities and forwarding checks (local working tree)

Working copy: `main`, based on `f22459558af59cba1700884420c2b5679a28389a`.
Go 1.27.4 (`darwin/arm64`), Apple M5, 10 cores, 24 GiB RAM. The local
swap snapshot during validation showed 1,031.69 MiB used.

| Change | Local verification evidence |
|---|---|
| Lazy per-room Pion runtime allocation; default room-identity ceiling raised to 5,000; stats no longer instantiate idle rooms | `TestRoomManagerStores5000LazyRoomIdentities` passed three repeated runs: 5,000 identities, zero runtime creations, concurrent create/delete, lookup/isolation/stats/reuse, with post-GC heap deltas of 2,704,856, 2,669,056, and 2,668,528 bytes (~534–541 bytes per identity). `TestRoomRuntimeScaleThrough100Rooms` passed with 100 empty Pion routers initialized and cleaned up in 2 ms; p50 2 us, p95 8 us, post-GC heap delta 190,936 bytes, cleanup 0 ms. Raw output is in `test/room_identity_scale_results.txt` and `test/multiroom_scale_results.txt`. |
| Ordinary SFU compressed-payload and audio-mixer isolation regressions | `TestSFUPreservesEncodedH264AndOpusPayloads` passed over loopback Pion PeerConnections; received H.264 NAL and Opus frame payloads matched the publisher payload bytes. `TestAudioRTPMixerIsReachableOnlyFromExplicitProofMode` passed. |
| Full local validation | `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, all 45 required browser SDK tests, and source-manifest generation/check passed. |
| Not run / blocked | Browser E2E was attempted: the Hami binary built, but the harness stopped at preflight because its configured Chrome executable was missing; no browser scenarios ran. Multi-room overload, slow-viewer/load, remote/TURN, 5,000-viewer, and LiveKit comparisons were not run; used swap exceeded the unchanged 512 MiB host-safety threshold, and no separate load-generator host was available. |

This is local evidence only. The payload test does not certify browser
hardware encoding/decoding, WAN behavior, or peer-relay passthrough. The
5,000-room result covers empty identities only, not active media rooms. No
VM run was available, so the change is not synced or production-certified.
No commit, push, deployment, or service restart was performed.

## 2026-12-09 — Multi-track subscription lifecycle (local working tree)

Working copy: `main`, based on `f22459558af59cba1700884420c2b5679a28389a`.
Go 1.27.4 (`darwin/arm64`). Changes remain uncommitted and include pre-existing
staged work; no staged changes were altered or committed by this task.

| Change | Local verification evidence |
|---|---|
| Preserve all selected tracks across video rendition switches; select the current video rendition by default; keep audio unlayered; request keyframe recovery for each selected video track; align OpenAPI, SDK declarations, and integration docs | Regression-first SDK test failed before the fix and passed afterward. Focused server tests and `TestSFUHTTPViewerReceivesAudioAndVideoOnOnePeerConnection` passed. `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, the required browser SDK suite (46 tests), `go build -trimpath`, and source-manifest generation/check passed. `openapi.yaml` parsed as valid YAML. |
| Not run / blocked | Browser E2E was attempted, but preflight found no executable at the configured Playwright Chrome path, so no browser scenarios ran. Remote/TURN, capacity/load, and matched LiveKit comparisons were not run. No VM run was available. |

This is local correctness evidence only; it does not change the whole-platform
score or establish remote browser delivery, production readiness, or a
performance advantage. No commit, push, deployment, or service restart was
performed.

## 2026-12-09 — Main fast-forward reconciliation (local working tree)

Working copy: `main`, base HEAD
`66b9b191b5197ab20a7ff6a23bce8121c120d1ec`. Go 1.27.4 (`darwin/arm64`),
Apple M5, 10 cores, 24 GiB RAM.

| Change | Local verification evidence |
|---|---|
| Fast-forwarded `main` to upstream; restored local work with lazy room runtimes and manager lifecycle callbacks while keeping simulated room models test-only. Restored only the production startup validator/readiness helpers needed by `main.go`; aligned admin and architecture docs with room create/list/delete-only production routes. | `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go build -trimpath`, 46 browser SDK tests, and source-manifest checks passed. |
| Room/media evidence on the reconciled tree | 5,000 empty room identities: 0 runtime creations, 743,344-byte post-GC heap delta (~149 bytes/identity). 100 initialized room routers: creation p50/p95 1/7 µs, 159,392-byte post-GC heap delta, 0 ms cleanup. Loopback H.264/Opus payload equality and audio mixer path isolation tests passed. |
| Not run / blocked | Browser E2E binary built, but preflight stopped because configured Chrome was missing; no browser scenarios ran. No VM, remote/TURN, external load-generator, 5,000-viewer, sustained capacity, or LiveKit run was performed. |

This is local evidence only. `main` is aligned with `origin/main`, but the
restored worktree is uncommitted and was not pushed because no VM run was
available. Both recovery stashes are retained; no deployment or service
restart was performed.

## 2026-12-09 — Owner-directed main synchronization

Working copy: `main`, source commit
`ead1aa9536abf7e0508b30c9c55704ec53a2ccea`, based on upstream
`c0cb0b91160676894d4459c2f3c60a2b0f9f7bab`. Go 1.27.4, Node v26.8.1,
macOS 26.6.2 arm64, Apple M5, 10 cores, 24 GiB RAM.

| Change | Local / remote verification evidence |
|---|---|
| Reconciled and synced lazy room runtimes, room lifecycle tests, media payload checks, HLS framing, multi-track SDK changes, and related docs | `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, required browser SDK tests (46), production build, source-manifest generation/check, and `python3 scripts/leak-scan.py` passed. |
| Focused room and media evidence | 5,000 empty room identities, zero runtime creations, 733,456-byte post-GC heap delta (~146.7 bytes/identity). 100 empty room routers: p50/p95 creation 1/3 us, 159,456-byte post-GC heap delta, cleanup 0 ms. H.264/Opus payload equality and audio-mixer isolation tests passed. |
| VM-first gate | No fresh VM run ID exists. The owner explicitly authorized this one-time sync exception; it is recorded in [stop rules](./stop-rules.md). No VM pass or production/capacity claim is made. |
| Not run / blocked | Browser E2E built but stopped at preflight because the configured Chrome binary was missing. No remote/TURN, external load-generator, 5,000-viewer, sustained capacity, or matched LiveKit run was performed. |

Sync status: pushed to `origin/main` as `ead1aa9`; a subsequent fetch and
fast-forward pull confirmed local `main` and `origin/main` matched. The GitHub
CI workflow [run 48158911440](https://github.com/kn33r0s3/hami-media/actions/runs/48158911440)
completed successfully. Only `main` remains a branch. The unmerged sync branch
history was preserved under tag `archive/sync-hami-engineering-2026-12-06`;
the merged shared-state branch and the archived sync branch were deleted.

## 2026-12-12 — T02 browser recovery and transport evidence sync

Working copy: `main`, starting HEAD
`5439f9ebe70f23698bd6c3869560553263d8c5fe`, rebased onto fetched
`origin/main` `d0a2b51708ec15805aa1fd81f6ea135fc7a57dfd`. The reviewed code
commit is `7e53adaa78e57fe4388f5b18e9c41296f72e3b0f`.

| Change | VM runs that passed before sync / validation |
|---|---|
| T02 production HamiClient recovery tests and test-only browser transport observability | No fresh J7 VM run. The owner authorized this one-time exception in [stop rules](./stop-rules.md); no VM pass is claimed. |
| Local validation | Full Go vet/build/test/race checks and the browser SDK suite (71/71) passed for the same non-manifest source tree, as detailed in the current [session log](./session-log.md). After rebasing, the browser SDK suite passed 71/71, source-manifest tests passed 5/5, manifest check passed, and leak scan reported 315 files / 0 leaks. |
| Browser experiment | The STUN-only control passed. The all-UDP deferral scenario exited 1 because native ICE never reached `failed`; it is a bounded negative result, not a recovery pass. T02 remains OPEN. |
| Additional scope | TURN/configuration documentation was reconciled without changing runtime behavior. The incoming Android Hami Live example is a WebView vessel, not a native Kotlin SDK; no APK/device test is claimed. T03 remains OPEN. |

Sync was authorized under the dated exception above. Final push and fast-forward
pull results will be recorded in the session log after verification.


```
## YYYY-MM-DD — <short title>
Working copy / code sha / Go + Pion versions.
| Change | VM runs that passed before sync |
| ... | <evidence file + run ID> |
Sync status: not synced / synced <where, when>.
```


## 2026-12-09 — Owner-directed track discipline and hardware-qualified capacity targets (documentation-only)

Base source: `main` at `3c7487b10606828f4ac57a160487c3d3ebf3e5fe`.
This change codifies execution rules in the existing `AGENTS.md` and
`docs/MASTER-TRACK.md`; it does not change runtime code, dependencies,
public APIs, or benchmark behavior.

| Change | Verification / limitation |
|---|---|
| Required T00–T10 task anchor, full pre-edit inspection, main-only safe writes, explicit diff/tree review, existing-owner reuse, test/prototype boundaries, and end-of-milestone tree-delta audit | Documentation-only governance. No Go/SDK/runtime tests were run by this change. |
| Preserve shared immutable RTP payloads, bounded independent queues, default SRTP replay protection, H.264 picture-level frame counting, and idempotent publisher retry/rejoin as regression invariants | Existing tests and owners were referenced; no implementation was modified and no new test result is claimed. |
| Clarify capacity profile: at least 5,000 managed room identities on the reference Apple M5 MacBook and at least 1,024 on a named normal/low-end PC; retain 10 publishers + 5,000 viewers as the separate per-room media target | Existing M5 empty-identity evidence is not upgraded to active-media capacity. The low-end PC gate and real media gates remain open. |
| Matched LiveKit benchmark discipline and preregistration mismatch | Frozen preregistration remains unchanged. The 5-fps frame gate / 720p30 1.2 Mbps top-layer conflict and separate 2.5 Mbps draft must be amended before any comparison run. |
| Source manifest | Updated the existing generated hashes for the three edited Markdown files; the manifest itself remains excluded by its generator. GitHub CI on this new commit is the post-change check. |

GitHub reported `main` as unprotected at the base commit. This documentation
change does not alter repository settings; an owner/admin must enable and
verify force-push/deletion protection and restricted write access. No local
Mac working tree was available to inspect from this session; no claim is made
that local uncommitted or untracked changes were checked.

No VM, browser, network, capacity, or LiveKit benchmark was run for this
documentation-only change. No runtime or production capability is claimed.

## 2026-12-23 — T05 max-scale proof configuration regression

**Task anchor**
- Track/order: T05 capacity; T00 remains the recurring repository-truth gate.
- Exact scope clause: T05 purpose, “make room availability and active media capacity measurable, predictable, and safely admitted.”
- Existing owner: `main.go:buildSFUScaleProofConfig`, `sfuScaleMaxViewersPerPublisher`, `sfuScaleMaxViewers`, and the existing scale-config tests in `main_test.go`.
- Classification: the scale builder and 500-per-publisher / 10,000-total code limits already exist; exact 20 × 400 configuration coverage was absent.
- Acceptance: assert 20 publisher tracks, 8,000 selected viewer mappings, 400 mappings per track, a distinct fault injector per viewer, 5-fps interval, RTCP exercise, and the existing strict latency-scoring settings.

**Change:** add `TestBuildSFUScaleProofConfigSupportsTwentyByFourHundred` beside the existing 20 × 500 configuration test. This verifies configuration construction only; it does not create PeerConnections, send RTP, or measure capacity.

**Execution status:** not run in this environment. The available Go toolchain is 1.23.2 while `go.mod` requires Go 1.26.0, and this environment cannot resolve GitHub for a checkout. The owner directed a push so the exact test can be run on the Mac. This is the one-time handoff exception recorded in `docs/stop-rules.md`, not a VM test pass.

**Evidence boundary:** `capacity.go` automatic anchors remain unchanged at 20 publishers / 7,500 viewers. The six historical 20 × 8,000 strict passes recorded in `REPORT.md` and `docs/capacity.md` are not upgraded to a current-HEAD result. No runtime, capacity, security, or release claim is made.

**Atlas inventory correction (23 Dec 2026):** the first exact-head CI run
reported that the new `main_test.go` declaration was missing from the
architecture atlas test inventory. Add the declaration to
`docs/current-code-architecture-atlas/10-go-test-inventory-part-2.md`.
This corrects the documentation inventory; it adds no capacity evidence.

**Gofmt correction (23 Dec 2026):** exact-head CI included `main_test.go`
in its formatting failure. The new test's constant alignment was corrected
after running `gofmt -d` on the extracted function with the available local
Go 1.23.2 formatter. This is formatting evidence only; the repository's
remaining pre-existing unformatted Go files are listed in the exact-head CI
log, and the Go package tests have not yet run on this change.
