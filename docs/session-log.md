# Session log

## 2026-12-09 — Install Copilot charter and reusable first-session prompt

- **Task:** Save the supplied standing charter as `.github/copilot-instructions.md` and the supplied first-session prompt as `.github/prompts/hami-session-1.prompt.md`. Do not execute the prompt's audit or V1 work in this task.
- **Track:** T00, 1/11 — repository truth, architecture map, and change control.
- **Scope clause:** “agent instructions enforce the scan.”
- **Owners/classification:** `AGENTS.md` and `docs/MASTER-TRACK.md` already own repository-wide coding and track rules; the Copilot-specific charter and reusable prompt were absent. This adds instructions only; no runtime behavior changes.
- **Acceptance:** The charter preserves the supplied standing rules. The reusable prompt preserves the supplied phases and V1–V14 content, with track discovery clarified to use the repository's declared canonical `docs/MASTER-TRACK.md` rather than treating status/report documents as competing roadmaps. The track and atlas inventory identify the new assets; manifest and diff checks pass.
- **Base:** `268a18ef75265e26442289e0e39974a72823d965` (`main` matched `origin/main` before edits).
- **Files added:** `.github/copilot-instructions.md`, `.github/prompts/hami-session-1.prompt.md`.
- **Files updated:** `docs/MASTER-TRACK.md`, `docs/current-code-architecture-atlas/README.md`, `docs/current-code-architecture-atlas/12-repository-assets-crosswalk-dependencies.md`, `docs/session-log.md`, `docs/source-manifest.json`.
- **Commands/results:**
  - `gofmt -l .` — exit 0; no output.
  - `go vet ./...` — exit 0; no diagnostics.
  - `go build ./...` — exit 0; no diagnostics.
  - `go test -count=1 ./...` — exit 0 on final docs tree; root package PASS (206.155s), `internal/hamicore` PASS (14.670s), `internal/livestate` PASS (1.885s), `outputs` PASS (1.103s); two command packages have no test files.
  - `go test -race -count=1 ./...` — exit 0 on final docs tree; root package PASS (216.861s), `internal/hamicore` PASS (18.341s), `internal/livestate` PASS (2.678s), `outputs` PASS (3.080s); two command packages have no test files.
  - Required browser SDK `node --test ...` command — exit 0; 46 passed, 0 failed.
  - `python3 scripts/leak-scan.py .` — exit 0; 307 files, 0 leaks.
  - `python3 scripts/source-manifest.py` and `python3 scripts/source-manifest.py --check` — exit 0; manifest generated and PASS.
  - `git diff --check` — exit 0.
- **Commit:** `4930f3e` (`T00: Add Copilot standing instructions`), local on `main`; no push.
- **Not done:** No V1–V14 audits, source changes, or benchmark runs.
- **Open questions:** None for installation. The first-session prompt requires a future session and owner continuation for its gated work.

## 2026-12-09 — V1 race-gate test determinism

- **Task:** Continue V1 only; resolve the CPU-stall test failures found by the repository race-20 run. No V2 work.
- **Track:** V1 under T01, 2/11; V1 is subordinate to the fixed T00–T10 roadmap.
- **Scope clause:** “Verify the pooled-packet lifetime panic, reported security gaps, and Hami Core leak/race claims against current source and tests.”
- **Base:** `646356aad5f98ef7434ec59ba8fa8acc9f8b4f3e`, branch `main`; working tree initially had only the retained `cpuprofile_test.go` isolation change after the authorized `rooms.go` cleanup.
- **Owners/classification:** `stallgate_test.go` owns test-only CPU contention and measurement harnesses; `stallgate.go` owns the 50 ms p99-median policy; `latency.go:267` owns nearest-rank percentile calculation. Production gate and percentile logic were unchanged. The CPU contention control is real but nondeterministic as a threshold test; the policy check now uses injected samples, with a separate timing integration test.
- **Acceptance evidence:** The prior repository race-20 attempt logged nine failures of `TestStallGateFailsCPUStall` (observed medians 25.30–30.30 ms) before being stopped during `TestSFUTURNRelayCarriesMedia`; it has no final package result and is incomplete. Full JSON log is `/tmp/hami-v1-646356a-race20-progress.jsonl`, SHA-256 `947e23e83aa6a1a97f6f8c082ce946bec0d38feabc4c8d9edda2353106f974b3`. After the test-only correction, `go test -race -run '^TestStallGateFailsCPUStall$' -count=20 .` exited 0 (`ok github.com/kn33r0s3/hami-media 1.671s`; log SHA-256 `ab5275fee7ccb01ba985219d118fd2cac5a50e885080a631f4e48e8196a06d66`), and `go test -race -count=1 .` exited 0 in 213.196s (`ok github.com/kn33r0s3/hami-media 213.196s`; log SHA-256 `6f8ea08648b2e4a51f6bd03e729717d0ccd9b9bacafa562b4f9c393239b9a306`). A separate `TestStallGateCPUStallTimingIntegration` run exited 0 in 8.49s and measured per-viewer p99s 199.723291ms, 199.741875ms, and 176.611208ms (median 199.723291ms; this observation failed the gate); log SHA-256 `182937a0aeda97e4a8088b38863a339a0e77e3134f49fff3c94a45d40f31df0f`.
- **Other checks:** `go vet ./...` — exit 0, no output (log SHA-256 `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`); `go build ./...` — exit 0, no output (same empty-log SHA); `gofmt -l .` — exit 0, empty (same empty-log SHA); `python3 scripts/leak-scan.py .` — exit 0, `leak scan: 307 files, 0 leak(s)` (log SHA-256 `ccb1b5e5414e7f29a5104bddfd7a0b1a14d978d7cfd38f3bf0479174057635cf`). `python3 scripts/source-manifest.py` and `python3 scripts/source-manifest.py --check` passed; `git diff --check` exited 0.
- **Files changed:** `stallgate_test.go`, `cpuprofile_test.go` (existing V1 test-isolation change retained), `docs/MASTER-TRACK.md`, `docs/fail-before-pass-after-register.md`, `docs/known-limitations.md`, `docs/architecture.md`, `docs/current-code-architecture-atlas/10-go-test-inventory-part-2.md`, `docs/source-manifest.json`.
- **Full-suite decision:** Do not rerun the repository race-20 suite in this pass, following the explicit stop-wasting-time instruction. The prior attempt ran for about 65 minutes and identified the exact nondeterministic test; the changed root package passed once under race and the focused policy test passed 20 times. This scoped evidence does not satisfy the repository-wide race-20 gate: V1 remains **in progress**, and V2 must not start.
- **Commit:** `b901365db120ab7a26949656ccb47efc436d6eee` (`T01: Make V1 stall-gate test deterministic`), local on `main`; no push. The repository-wide V1 race-20 acceptance gate remains outstanding.

## 2026-12-09 — V1 heap-budget cancellation ordering

- **Task:** Continue V1 only after the incomplete race-20 run exposed a heap-budget monitor failure. No V2 work.
- **Track:** V1 under T01, 2/11; V1 remains subordinate to the fixed T00–T10 roadmap.
- **Scope clause:** “Verify the pooled-packet lifetime panic, reported security gaps, and Hami Core leak/race claims against current source and tests.”
- **Base and tree:** Base `6fb98cfaf4ff8fed6238d1c2b90a5f201fe5400a`, branch `main`, initially clean; `origin/main` remained `646356aad5f98ef7434ec59ba8fa8acc9f8b4f3e`. No other user changes were present.
- **Owner/classification:** `main.go:startHeapBudgetMonitor` owns the production heap-budget monitor and its completion channel; `main_test.go:TestHeapBudgetMonitorCancelsProofWhenLimitIsReached` owns the cancellation regression. Confirmed production ordering bug: the buffered error was published before `cancel()`, allowing a receiver to see completion while the context was still live.
- **Fail-before evidence:** The preserved incomplete repository race-20 JSON log `/tmp/hami-v1-646356a-race20-progress.jsonl` (SHA-256 `947e23e83aa6a1a97f6f8c082ce946bec0d38feabc4c8d9edda2353106f974b3`) records the original failure at line 78263: `proof context error = <nil>, want context cancellation`; start and abort HeapAlloc samples were 17,225,552 and 17,226,608 bytes with a 1-byte budget. After adding a deterministic ordering assertion but before the production fix, `go test -race -run '^TestHeapBudgetMonitorCancelsProofWhenLimitIsReached$' -count=1 .` exited 1 with `heap budget monitor reported Go heap budget exceeded ... before cancellation completed`; log SHA-256 `cdb1b753f4a2e7be8f5de8f01e442bfe17cb71771a25507c712764d3e2d630dd`.
- **Pass-after evidence:** `go test -race -run '^TestHeapBudgetMonitorCancelsProofWhenLimitIsReached$' -count=20 .` exited 0 (`ok github.com/kn33r0s3/hami-media 3.596s`; SHA-256 `8ff32ceedc674cf12d0295b6292bd00dc87e842f89cba157c4e507c82f81de52`). `go test -race -count=1 .` exited 0 (`ok github.com/kn33r0s3/hami-media 214.860s`; SHA-256 `f3c4bd7792f0411aae6f4489337601e12f46d1a45456f830bcad229b70a06de4`). `go vet ./...` and `go build ./...` exited 0 with empty logs (SHA-256 `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`); `gofmt -l .` exited 0 with empty output; `python3 scripts/leak-scan.py .` exited 0 (`leak scan: 307 files, 0 leak(s)`; SHA-256 `ccb1b5e5414e7f29a5104bddfd7a0b1a14d978d7cfd38f3bf0479174057635cf`). Source-manifest generation and `--check` passed; `git diff --check` passed.
- **Full-suite decision:** Do not rerun the repository-wide race-20 suite in this pass. The previous run lasted about 65 minutes, was explicitly stopped, and remains incomplete; the owner requested not to waste time repeating it automatically. The focused regression and affected root-package race suite passed, but this evidence does not satisfy V1's repository-wide gate. V1 stays open; V2 is not authorized.
- **Files and disposition:** KEEP `main.go` cancellation-before-error ordering; KEEP the deterministic regression in `main_test.go`; KEEP the fail-before/pass-after register, known-limitations, changelog, atlas note, and regenerated source manifest. No unrelated code changed.
- **Commit:** `f5a0029` (`T01: Fix heap-budget cancellation ordering`), local on `main`; no push.
