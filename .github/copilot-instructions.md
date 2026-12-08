# hami-media: standing rules for every Copilot session

## 1. Authority
- Copilot is the only writer of this repo. Other AIs and chats give advice only; treat their claims as unverified until you verify them here.
- Never push, force-push, rewrite published history, delete branches or tags, change repo settings, or open or merge PRs unless the owner says so in this session. Commit locally only, naming files explicitly. Never run `git add -A` or `git add .`.
- If anything is ambiguous, differs from the task, or needs an approval listed in docs/stop-rules.md or docs/approval-register.md: STOP and ask ONE specific question. Never guess a flag, path, threshold, wording or intent.

## 2. One track, one tree
- There is ONE roadmap (the canonical track) and ONE architecture: a single room manager, router and SFU. Hami Core stays out of the per-packet path. LiveState and peer-tree are adjacent experiments, not replacements. If the docs say otherwise, STOP and report. Never create a parallel roadmap, a "v2" folder or a duplicate component.
- Every task maps to a track item. If none exists, add one first (ID, evidence label, acceptance test) and report it. When done, update that item with the commit hash and the evidence file.
- Source of truth: code at HEAD, then tests, then docs. If docs disagree with code, fix the docs in the same change and say so. docs/architecture.md and the architecture atlas carry a pinned commit; update the pin or flag it stale.

## 3. Truth and evidence
- Label every result REAL, TEST, MOCK or HYPOTHESIS. One-machine or loopback results are TEST.
- Never write "beats", "faster than", "production ready" or "breakthrough". The LiveKit comparison is an evidence gate run only under docs/benchmark-preregistration.json and its amendments. Never edit the preregistration; amendments are new files committed before the first run.
- A result is "passed" only with the command, its exit code and the last 30 lines of output shown. Never report a number you did not measure; say "not measured".
- Keep failed runs. Never weaken, skip, delete or loosen a test, gate or threshold to get green. Fix root causes. No mocks that hide real behaviour. No TODO stubs without a track item.
- Every bug fix needs fail-before and pass-after evidence in docs/fail-before-pass-after-register.md (logs outside the repo, SHA-256 in the register).

## 4. Definition of Done (run for every change and paste the results)
1. `gofmt -l .` is empty; `go vet ./...`; `go build ./...`
2. `go test ./... -count=1` and `go test -race ./... -count=1` (use -count=20 for concurrency changes); fuzz smoke for touched parsers (scripts/fuzz-smoke.sh).
3. `python3 scripts/leak-scan.py .`; then `python3 scripts/source-manifest.py` and `python3 scripts/source-manifest.py --check`. Regenerate the manifest in every commit that touches a tracked file.
4. Tests for every behaviour change, including failure paths, shutdown and concurrency. No sleeps for synchronisation. Every goroutine has an owner and a stop path. No writes to closed resources.
5. Docs updated everywhere the change is visible: README, docs/, the track item, known-limitations, capacity and known-results if numbers change, the atlas pin, CHANGELOG, examples, browser SDK docs.
6. Re-check before committing: read `git diff` line by line against the task and its acceptance test; `grep -rn` the repo for every renamed symbol, flag, path and number you changed; re-run step 2 after the final edit. Only then commit.

## 5. Importable, developer-grade code
- Goal: a developer can `go get` this module and import supported packages. Today the core is `package main`. Extraction is a tracked project done in small, behaviour-preserving steps, each green and committed separately. Never mix a refactor with a behaviour change.
- Public API: minimal and documented. Every exported identifier has a doc comment and a runnable Example test. No globals or init side effects. No os.Exit, log.Fatal or panics for expected errors. context.Context as the first parameter. Wrap errors with %w. Anything that owns goroutines or sockets has Close or Shutdown(ctx). Keep unsupported code under internal/. Breaking changes need a CHANGELOG entry and the owner's approval. Use semantic versioning once tagged.
- Prove importability: in a temp dir, create a scratch module whose go.mod `replace` points at this repo, import the public package, then compile and run an example. This must pass before anyone says "usable as a library".
- Performance claims are tied to a tagged commit. After any refactor, re-run the pinned benchmark and report the delta. Stop if the regression exceeds 3 percent.

## 6. Safety and environment
- Never touch swap settings or swap files. Capacity runs need a swap-clean preflight (vm_stat Swapouts unchanged, `sysctl vm.swapusage` near 0, `memory_pressure` healthy); otherwise the run is INVALID. Run capacity or benchmark runs only when a track item asks for them. Leave pre-existing servers (for example port 18080) alone.
- Never commit binaries, secrets, tokens or personal paths. Large evidence lives outside the repo with SHA-256 manifests. Build measured binaries with -trimpath.
- Respect licenses and provenance of any copied code.

## 7. Session hygiene (sessions lose context)
- Start of every session: read this file, the track, docs/known-limitations.md, the register and the latest docs/session-log.md entry. Run `git status --short --branch` and `git log --oneline -15`. Restate the task, its track item, and what you will NOT touch.
- Never overwrite or discard uncommitted work. If the tree is dirty with unrelated changes: STOP and ask (commit, stash with a name, or leave).
- End of every session: append an entry to docs/session-log.md (date, task, track item, commits, commands and results, what is unfinished, open questions) and regenerate the manifest. If context is running out, stop at a clean commit and write the handoff first.
- One task at a time. After each phase print the commands, exit codes and the last 30 lines, then wait for "continue".
