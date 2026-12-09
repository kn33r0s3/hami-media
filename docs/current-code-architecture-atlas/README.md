# Hami-media current-code architecture atlas

**Repository:** [kn33r0s3/hami-media](https://github.com/kn33r0s3/hami-media)  
**Branch:** `main`  
**Source snapshot:** `a8d94f5617a21d33fb2284a9f355cd721a1974ce`  
**Snapshot date:** 8 December 2026

This is the one whole-repository architecture atlas, divided into linked Markdown chapters for navigation. Read it with the [master track](../MASTER-TRACK.md), which is the only execution roadmap. The atlas describes the source/repository inventory at the pinned commit, including the SFU, room/control lifecycles, feedback/recovery, proof system, packaged browser SDK, direct-peer/LiveState path, Hami Core, prototypes, declarations, tests, scripts, deployment assets, documentation, and evidence. It maps actual repository contents; it does not claim every prototype is production-wired or paraphrase every source statement.

**Selected ownership corrections (9 December 2026):** Chapters 1, 2, 4 and 5
were reconciled against main commit
`c0cb0b91160676894d4459c2f3c60a2b0f9f7bab` and the restored local work.
Other chapters remain an inventory of the original pinned snapshot.

**Current instruction assets (9 December 2026):** `.github/copilot-instructions.md`
is the standing Copilot charter and `.github/prompts/hami-session-1.prompt.md`
is a reusable first-session prompt. They supplement `AGENTS.md`; the prompt is
for a future session and does not itself execute its audit or work phases.

**Incremental test-inventory note (9 December 2026):** Chapter 10's
`stallgate_test.go` row reflects the V1 CPU-stall test correction and its new
timing-integration test. This does not refresh the atlas-wide source pin above,
which remains stale relative to current `main`.

**Incremental test-inventory note (9 December 2026):** The
`TestHeapBudgetMonitorCancelsProofWhenLimitIsReached` row in Chapter 10 now
covers cancellation-before-result ordering for the heap-budget monitor. The
atlas-wide source pin above remains intentionally identified as stale relative
to current `main`.

## Chapters

1. [System context, repository topology, startup and room ownership](01-system-process-room.md)
2. [Control plane, live SFU forwarding, feedback, audio and transport](02-control-plane-live-sfu-transport.md)
3. [Proof system, measurement accounting and browser demo](03-proof-benchmark-browser.md)
4. [Direct-peer, Hami Core, adjacent prototypes, CI, deployment and known boundaries](04-direct-core-prototypes-tests-boundaries.md)
5. [Live data-path call map and root Go declaration index](05-live-path-callmap-and-root-go-index.md)
6. [All main.go function groups by responsibility](06-main-go-symbol-groups.md)
7. [Main.go proof/state symbols and Hami Core declarations — part 1](07-main-go-and-hamicore-symbols-part-1.md)
8. [Hami Core, LiveState and offline package declarations — part 2](08-hamicore-livestate-packager-symbols.md)
9. [Go test/benchmark/fuzz declaration inventory — part 1](09-go-test-inventory-part-1.md)
10. [Go test/benchmark/fuzz declaration inventory — part 2](10-go-test-inventory-part-2.md)
11. [Browser JavaScript, Python and shell tool inventory](11-browser-and-scripts-inventory.md)
12. [Repository assets, documentation, evidence, dependencies and source crosswalk](12-repository-assets-crosswalk-dependencies.md)
13. [Full repository inventory, line counts, file dispositions and redundancy audit](13-repository-inventory-and-quality-audit.md)

## Important reading boundary

The atlas is a source-pinned architecture and inventory, not a guarantee that every prototype is production-wired or that Hami has beaten LiveKit. The exact source at the pinned commit remains authoritative for statement-level behavior. No runtime code, tests, configuration, or benchmark protocol is modified by these documentation chapters.
