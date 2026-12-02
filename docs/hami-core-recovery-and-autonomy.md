# Hami Core Recovery and Autonomy Report

## Status

Recovery evidence remains preserved outside the clone. This continuation adds a
tested autonomy/provenance foundation and runs an isolated demonstration. It
does **not** complete the broader Hami vision: there is no general HMR,
conversational intent interpreter, general experiment plugin system, or OS
sandbox yet.

No commits, pushes, deployments, or public services were created. The dirty
clone, alternate worktree, recovery directory, and original 74-event ledger
were not reset, cleaned, or overwritten.

## Recovery inventory

The exhaustive per-file inventories are preserved separately:

- [Recovery-copy manifest](../../hami-core-recovery-20261202/recovery-manifest.json)
- [Git-object recovery manifest](../../hami-core-recovery-20261202/git-object-manifest.json)
- [Preserved 74-event ledger](../../hami-core-recovery-20261202/results/hami-core-v0/knowledge.jsonl)

The recovery-copy manifest records **566 files / 218,752,630 bytes**, each
hash-checked against the surviving alternate worktree (its local path is
intentionally omitted). The copy is byte-identical to that worktree, but the manifest explicitly cannot prove it was the deleted original
worktree. The Git-object manifest records **1,422 files / 15,055,237 bytes**
from six unreachable Git-tree snapshots. Those are exact Git blobs, not
reconstructed source; Git objects do not preserve original filesystem
timestamps.

Inventory-file SHA-256 values:

- `recovery-manifest.json`: `e04b493b8871b12eb895f8141a377abae2dec8b9266653cc40e7ec6e615aff7a`
- `git-object-manifest.json`: `9deff232fc8197f1a9c2d435a7a4164d7fdf5e4390653aa68d48eda679ea2ad5`
- Preserved `knowledge.jsonl`: `1dedf8bd1d1923ed81f41a6c45652639d963563c30a5d1948b3eee035b55484d`

The recovered ledger snapshots are:

| Events | Git tree | Ledger SHA-256 | Verified chain last hash |
|---:|---|---|---|
| 27 | `df709d18d350f11dcd3ee13c0e8e7915b5ee2e38` | `8d965d76184d7e7dd77a9729bdc9b04190c1066ac8cbd6891225c2adaf984cbb` | `ac378e310e2b44dc2373a2e7c0d29e34b20b3232d7d0a5a4dbe628acd37a2775` |
| 54 | `0ef9dee1164d4e82aa9512b9a74d9efbe1648361` | `56578d1e113bd0d837ad6355b13e10b0ce9ce899fc56907407d79bd18bed987b` | `848f3e5ab26aa04487be3b6e38177ee40c068bd5e8742f576a3fe9af2a904fe7` |
| 74 | `e7f58f64ea7dc00362eee9c9029ebe60d7759877` | `1dedf8bd1d1923ed81f41a6c45652639d963563c30a5d1948b3eee035b55484d` | `528c21aee533c4ddcc2f36abd280b5a6b9d409cfbb78661677989ff66563d2ec` |

All three chains were verified with `hami-core verify`. The 74-event ledger is
234,785 bytes. The “event 000047” reference in the V1 report is the transfer
evaluation’s sequence number, **not** a 47-event ledger; the recovered V1
snapshot has 54 events.

The recovery directory also contains the V0/V1 loopback run outputs, including
the failed q128 attempt and successful q64/fanout follow-up, plus the two V2
benchmark logs. Historical V2 ledger results include:

- `BenchmarkCopyRTPPacketUnpooled`: 410.7 ns/op, 172 B/op, 2 allocs/op;
  raw-log SHA-256 `e109eba386c6a5881c912b71a894b900638051da1716dd8a33ee65b0b1c398b9`.
- `BenchmarkEnqueueRTP`: 8,224 ns/op, 1,040 B/op;
  raw-log SHA-256 `05a8ee4240e064d796d682f51826622ade9c41261a1200841e25331a5b4cd4ef`.

These are historical single-host Go benchmark records. The ledger chain and
raw-file hashes were verified; the historical benchmark runs were not
re-executed as part of this continuation.

### Provenance and remaining recovery uncertainty

- Files classified as **copied** are exact copies from the surviving alternate
  worktree; they are not proven bytes from the deleted path.
- Files classified as **Git-object recovery** are exact blobs from unreachable
  Git trees.
- Changes in this report and the current Core source are **newly modified
  work**, not recovered original code.
- The recovery copy is on the same internal APFS disk; the recovery manifest
  says no external volume was mounted. The original deleted path and its
  filesystem metadata are not recovered.
- The available manifests do not prove that VS Code local history, APFS local
  snapshots, Time Machine, iCloud recovery, or every backup location were
  exhaustively available or exhausted. Those remain uncertain, not declared
  permanently missing.
- The session inventory references
  `f301304f-1ce0-430f-a180-16f0ea35e252`. The current session checkpoint index
  lists checkpoints 001–005; none were modified by this work.

## Core changes in this continuation

Files edited:

- [core.go](../internal/hamicore/core.go)
- [core_test.go](../internal/hamicore/core_test.go)
- [hami-evolution-v2.md](./hami-evolution-v2.md)

The current modified Core source SHA-256 is
`b4ef2c9b668e09fb9dcacae50e2fc6aa1b82ba19985c64cf47c5a29d171d0b6f`; the
focused test file is
`39deb8bb75f0af417c16a425053b6c07cd8b2df0523a16a4171e80eaba5e3e1d`.
These identify the current modified files, not historical originals.

The implementation now:

1. Adds a backward-compatible optional ledger `producer` field. New events
   distinguish Hami observation/model/decision work, operator-plus-policy
   authorization, and local test-harness measurements. Existing schema-v1
   events without this field retain their original hash validity.
2. Replaces V2’s fixed four-benchmark menu with AST discovery of actual
   `Benchmark...(*testing.B)` functions in the root package. It scores
   unattempted candidates by least-attempted inferred domain, then name.
   Domain inference is deliberately documented as a heuristic, not semantic
   discovery. Any recorded attempt, including a failure, is not auto-retried.
3. Pins the discovered benchmark source path and SHA-256, rechecks both before
   execution, and requires an explicit one-candidate CLI authorization. The
   grant expires after ten minutes; the benchmark subprocess has a two-minute
   timeout. Authorized `agent` runs must have a finite cycle count.
4. Surfaces agent and capability-register errors instead of returning
   success-shaped results.
5. Fixes benchmark output parsing to handle Go’s `MB/s` field between `ns/op`
   and allocation metrics; incomplete `B/op` or `allocs/op` output now fails.
6. Labels static machine-model topology and built-in policy as preconfigured,
   not as facts inferred by Hami from current source inspection or user intent.

The authorization is **not an OS sandbox**. A Go benchmark still runs with the
repository user’s permissions. Do not authorize untrusted repository code.

## Executable demonstration

The preserved recovery ledger was copied—not moved—to a separate session
artifact directory. The demo used a `git archive HEAD` baseline with the
current Core source overlaid, so root tests and the experiment did not consume
the dirty live worktree. The original 74-event file still verifies with the
same SHA-256 and is an exact prefix of the demo ledger.

Evidence directory:

- [Demo directory](../../../.copilot/session-state/751160b4-eba9-4d28-a68e-a842b7fa2813/files/hami-core-autonomy-demo)
- [Authorized cycle output](../../../.copilot/session-state/751160b4-eba9-4d28-a68e-a842b7fa2813/files/hami-core-autonomy-demo/agent-complete.json)
- [Follow-up decision output](../../../.copilot/session-state/751160b4-eba9-4d28-a68e-a842b7fa2813/files/hami-core-autonomy-demo/follow-up-complete.json)
- [91-event demo ledger](../../../.copilot/session-state/751160b4-eba9-4d28-a68e-a842b7fa2813/files/hami-core-autonomy-demo/results/hami-core-v0/knowledge-complete.jsonl)
- [Raw `BenchmarkCachedPackets` log](../../../.copilot/session-state/751160b4-eba9-4d28-a68e-a842b7fa2813/files/hami-core-autonomy-demo/results/hami-core-v0/investigations/20261201T220953Z-cross-domain-BenchmarkCachedPackets-4389144a/BenchmarkCachedPackets.log)

Commands, run from that isolated copy:

```sh
go test ./...
go run ./cmd/hami-core agent \
  -store results/hami-core-v0/knowledge-complete.jsonl \
  -count 1 -authorize-local-benchmark
go run ./cmd/hami-core investigate \
  -store results/hami-core-v0/knowledge-complete.jsonl
go run ./cmd/hami-core verify \
  -store results/hami-core-v0/knowledge-complete.jsonl
```

The final ledger has 91 verified events and last hash
`fe4d659c5f234e3e651d16a40ffc7f3fded10fcadecbf2ee3d9a4c8039cfd82d`.
Its SHA-256 is
`f25cdc462acc4dab56baff112183866c254e5ea5293e47f37874da51e55b5f48`.

Hami Core’s new run selected `BenchmarkCachedPackets` in the
`packet-processing` domain. The operator supplied the one-run CLI grant. The
source hash (`main_test.go`,
`c951f93eb611c41a6b5d2d563d667d29467179a39590b4ebcb9800eee6dbec0a`) and raw
log hash (`6413fb1ec6599028c0631d91e0b9dc03e49d3fbd7b9bd7bb0a14652a0b17f721`)
both matched. The result was **passed**, median **102.2 ns/op**, **154 B/op**,
**3 allocs/op**; runner elapsed time was **4,444 ms**, including test/build and
three benchmark repetitions. This is a synthetic local benchmark, not a
production or network result.

After that result, a separate invocation recovered event `000082` and selected
`BenchmarkEgressShardVsDirect` in the `media-forwarding` domain. It cited the
prior result in its evidence IDs. Because that invocation omitted the
authorization flag, Hami recorded a denial and did not execute the follow-up.
This demonstrates a result-influenced decision and fail-closed authorization,
not a completed second experiment.

The observation in event `000075` recorded Darwin/arm64, Go 1.27.4,
GOMAXPROCS 10, heap allocation 2,134,448 bytes, process RSS 13,008,896 bytes,
and process CPU 0.022636 seconds. This is a point-in-time Core-process
observation, not a machine-wide capacity benchmark.

The runtime decision/evaluation events are attributed to Hami Core; the
operator grant is attributed jointly to `operator_cli_and_hami_policy`; the
measurement is attributed to `local_test_harness`. The implementation changes
in this continuation were made by Copilot and are not represented as Hami-authored
code.

## Verification

Passed:

- `go test ./internal/hamicore ./cmd/hami-core`
- `go vet ./internal/hamicore ./cmd/hami-core`
- `go test -race ./internal/hamicore ./cmd/hami-core`
- `go test ./...` in the isolated committed-baseline copy with the current Core
  source overlaid
- `hami-core verify` for the recovered 27-, 54-, and 74-event ledgers and the
  91-event demo ledger
- Source and raw benchmark SHA-256 verification

The live dirty clone’s `go test ./...` still fails before root-package tests
compile. Preserved `forwarding_matrix_test.go` and `forwarding_audio_test.go`
refer to missing symbols/fields including `forwardingQueueGauge`,
`rtpQueueCapacity`, `egressQueueCapacity`, `forwardingSample`, and
`pionABGoCPUSeconds`. These files were not edited or removed. The isolated
baseline result does not claim that the dirty live worktree passes.

## Remaining work

- Recovering the exact deleted original worktree bytes and proving filesystem
  provenance remains unresolved.
- A general, extensible HMR and genuine user-intent input are not implemented;
  the model still combines measured host facts with explicitly marked static
  references.
- V2 candidate discovery is source-based but uses name-token domain heuristics
  and a simple novelty score; it is not open-ended scientific reasoning.
- The experiment runner has timeouts and source pinning but no OS-level
  filesystem, network, CPU, or memory sandbox.
- The follow-up candidate was not run because no second authorization was
  granted.
- Historical results remain single-machine synthetic evidence; no new
  LiveKit, browser, production, multi-room, or cross-host comparison was made.
- The live full-suite blocker remains unresolved to avoid changing unrelated
  preserved forwarding evidence.
