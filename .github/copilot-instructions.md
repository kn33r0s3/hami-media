# Hami Media Copilot Instructions

## Repository architecture

- This is a Go 1.26+ repository using Pion WebRTC. The root `main.go` contains
  the proof/CLI modes and the SFU router, publisher, viewer, and forwarding
  paths. `internal/hamicore/` contains the shared Core and H.264 logic;
  `cmd/hami-packager/` and `outputs/` contain the packager.
- `sfu_mux.go` owns `newM7HSFUMux`, the shared M7-H route table. Keep that
  registration common to the proof harness and standalone servers. `/health`
  and `/metrics` are compatibility-sensitive; preserve their behavior and
  `TestM7HSFUMuxRegistersSharedRoutes`.
- The proof harness modes are one-shot local or scale experiments. Browser
  standalone mode is `-mode=serve` (`serve.go`); M7-H's harness-managed SFU
  server is a separate route/runtime path. Consult `docs/api.md` and
  `docs/api-auth.md` before changing either contract.
- `capacity.go` and `platform_*.go` detect host capabilities and derive
  capacity recommendations. Existing heap, swap, and memory-pressure safety
  gates are intentional stop rules, not tuning suggestions.
- Subscriber RTP, NACK, and egress-shard queues are bounded. Forwarding,
  retransmission, packet lifetime, and per-subscriber isolation logic live in
  `main.go`; related regression coverage is in the root `*_test.go` files.
- `$HOME/hami-results/streamer/` is the requested external S0/S1 evidence
  convention. Check whether it exists before relying on it; do not invent
  results or silently replace existing evidence. The repository currently
  documents the API in `docs/api.md`; do not infer an S1 specification from
  the directory name when no S1 spec or saved run logs are available.

## Engineering rules

- Never add unbounded per-frame storage to the 30 fps media hot path. Prefer
  bounded queues/rings and carefully owned reusable buffers (`sync.Pool` only
  when the buffer's ownership and release point are explicit). Under
  backpressure, apply the existing bounded/drop policy rather than retaining
  an unbounded backlog. Preserve packet ordering and RTP correctness.
- Keep the existing 900 MB runtime safety limit and all host preflight and
  watchdog checks. Do not raise or remove a limit to make a run pass. Treat
  flat heap use well below the limit as a measured acceptance goal: prove it
  with a reproducible workload and heap profiles before making that claim.
- Do not weaken, delete, or skip a failing test to obtain a green build.
  Investigate the implementation and preserve regression coverage, including
  `TestLocalSFURoutesAuthorizedStreamsAndRTCP`,
  `TestDetectDeviceProfileReturnsPlausibleValues`,
  `TestRunCapacityCommandPrintsReport`, and
  `TestM7HSFUMuxRegistersSharedRoutes`.
- Preserve existing user changes. Do not commit, push, reset, clean, or
  overwrite unrelated work unless explicitly requested.
- Keep evidence labeled accurately (`TEST` for synthetic/local runs), record
  exact commands and exit codes, and distinguish unverified hypotheses from
  measured causes.

## Required verification

Run these from the repository root before finishing code changes:

```sh
go test -race -count=1 ./...
go build -trimpath ./...
go test -count=1 -run '^(TestM7HSFUMuxRegistersSharedRoutes|TestLocalSFURoutesAuthorizedStreamsAndRTCP|TestDetectDeviceProfileReturnsPlausibleValues|TestRunCapacityCommandPrintsReport)$' ./...
```

For SFU route/RTCP changes, also stress the integration test:

```sh
go test -race -count=3 -run '^TestLocalSFURoutesAuthorizedStreamsAndRTCP$' .
```

For memory or forwarding changes, first read the host gate and benchmark
contract in `memorybudget_test.go`, `main.go`, and `docs/heap-cap-18.5.md`.
When the existing host preflight permits the run, capture allocation and
retained-heap evidence with the applicable benchmark, for example:

```sh
go test -run '^$' -bench '^BenchmarkSFU9x10030FPSMemory$' -benchtime=1x -benchmem -memprofile=/tmp/hami-heap.prof .
go tool pprof -top -inuse_space /tmp/hami-heap.prof
go tool pprof -top -alloc_space /tmp/hami-heap.prof
```

If preflight refuses the workload, report the measured refusal and do not
bypass it. Do not describe a skipped benchmark as a successful memory test.
