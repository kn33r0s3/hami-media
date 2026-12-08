SESSION 1: INSTALL THE CHARTER, SYNC THE TRACK, WORK THE VERIFIED TODOS IN ORDER
Follow .github/copilot-instructions.md exactly. After each phase: commands, exit codes, last 30 lines, then STOP and wait for "continue".

PHASE 0 (read-only)
  git rev-parse --show-toplevel; git rev-parse HEAD; git branch --show-current
  git status --short --branch; git log --oneline -15; go version; uname -a
  Read: the charter, `docs/MASTER-TRACK.md` as the canonical track, docs/architecture.md, docs/known-limitations.md, docs/fail-before-pass-after-register.md, docs/stop-rules.md, docs/approval-register.md, docs/benchmark-preregistration.json, docs/hami-livekit-campaign-status.md, and the architecture atlas if present. Treat guidebook-progress.md, REPORT.md, and archived joblists as evidence/status, not competing roadmaps. STOP and ask only if another active document explicitly claims to be the canonical track.
  Report: HEAD vs the atlas pin; dirty files; which of V1 to V14 already exist in the track; any conflict between docs and code.

PHASE 1  Confirm .github/copilot-instructions.md exists and matches what the owner saved. Regenerate the manifest, commit locally "Add Copilot standing instructions". If the tree has other changes, STOP and ask.

PHASE 2  Add these to the canonical track as V1 to V14. Do not alter existing items or create a new roadmap. Each gets an ID, evidence label (RAN, READ or REPORTED) and acceptance test. Show the diff, then commit.
  V1  Verify the audit's P0/P1 defects at HEAD (pooled-packet lifetime panic, security gaps, Core leaks and races) [REPORTED]. Done when `go test -race -count=20 ./...` and `go vet ./...` pass, or each defect has a failing test and then a fix.
  V2  Stop hashing build binaries into the source manifest [RAN]. Ignore /hami-core and *.test; skip ELF and Mach-O in scripts/source-manifest.py; add a test. Done when `--check` passes after a rebuild.
  V3  Record tests for jobs 2.1 to 2.10; fix the stale known-limitations and architecture lines [READ].
  V4  Tag one commit for measurement; keep LiveState and peer-tree out of that build; build with -trimpath; record the hash.
  V5  Preregistration amendment resolving the 5 fps clip vs 720p30 contradiction; the owner chooses A or B; commit before any run.
  V6  Linux host plus a separate load generator (owner infrastructure).
  V7  Matched metric: CPU microseconds per UDP datagram sent, from /proc/net/snmp OutDatagrams and /proc/<pid>/stat for both servers; steady-state window of at least 1M packets; 3 runs each at 500 and 1,000 viewers.
  V8  Real-browser decode proof via getStats framesDecoded and framesDropped; decoded within 1% of sent in 3 runs.
  V9  Real-network test: 3 phones, 2 carriers; ICE and TURN outcomes; join success of at least 95%; relay share recorded.
  V10 Memory per viewer in split-process mode (RSS at 500, 1,000 and 2,000 viewers); swap-clean runs only.
  V11 Operator gate: replace the startup-dominated CPU-per-packet metric with a steady-state window of at least 1M packets and a noise floor from baseline spread.
  V12 Matched head-to-head against LiveKit OSS v1.13.11 under the preregistration; publish all runs.
  V13 Make the atlas self-verifying: run scripts/atlas-coverage.py in CI; warn on a stale pin.
  V14 Extract importable packages, only after the V4 tag exists. Needs the owner's explicit "start extraction". Includes the import smoke test and the 3 percent regression gate.

PHASE 3  Work V1 only. Report the exact failures, if any. STOP.
THEN     V2, V3, V4, V5 in order, one per "continue". V6 to V12 need the owner's hardware: STOP and ask. V13 any time. V14 only on "start extraction".
FINISH   Append the session-log entry, regenerate the manifest, commit, and report the commit hashes.
