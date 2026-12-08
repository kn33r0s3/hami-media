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
