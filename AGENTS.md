# Instructions for coding agents

Hami-media is a general-purpose, self-hosted real-time media engine. It is not
an application backend, marketplace, social network, or product-specific
service. Keep the core platform-neutral.

## Read before changing code

1. `docs/MASTER-TRACK.md` — the one fixed mission, ordered subtracks, and acceptance gates.
2. `llms.txt` — concise repository map and authoritative entry points.
3. `docs/current-code-architecture-atlas/README.md` — whole-repository source map; read relevant chapters before changes.
4. `docs/agent-integration.md` — application and coding-agent integration contract.
5. `docs/architecture.md` — current component boundaries.
6. `docs/api.md` and `openapi.yaml` — HTTP contract.
7. `docs/capability-status.md` and `docs/known-limitations.md` — evidence boundaries; never turn a prototype into a production claim.
8. `sdk/web/README.md` and `sdk/web/index.d.ts` — browser SDK contract.

## Architecture boundaries

- The Go/Pion SFU, room runtimes, signaling, packet routing, authentication,
  and resource admission belong to Hami-media.
- The embedding application owns accounts, identity proof, room/business
  policy, invitations, entitlement checks, social graphs, feed ranking,
  product chat policy, gifts, moderation policy, billing, and UI.
- A room is a media-isolation boundary, not a replacement for the application's
  persistent room/member database.
- Do not add product names, user models, or application business rules to the
  media core. Use room IDs, participant IDs, signed roles, and events as the
  integration boundary.
- Reuse the existing room manager, auth verifier, HamiClient, and Pion router.
  Do not introduce a second room manager, signaling system, or media stack.

## Authorization rules

- The application's trusted backend authenticates the real user and decides
  which room and media role they are entitled to receive.
- Hami client tokens are HMAC-signed and scoped to room, subject, roles, and
  expiry. The subject in a publish/view request must match the signed subject.
- The publish role also carries subscribe; subscribe is receive-only; relay
  carries subscribe and permits the experimental direct-peer offer path.
  A declared role is not proof of the application's business entitlement.
- Keep HAMI_SFU_HMAC_KEY, HAMI_SFU_HMAC_KEY_FILE, and HAMI_ADMIN_KEY on
  trusted server-side infrastructure. Never put them in browser code, app
  bundles, logs, prompts, or agent-generated frontend config.
- Room create/list/delete and participant administration require the separate
  admin bearer key. Never expose those endpoints to an untrusted client.
- Treat members/peers/events query tokens as secrets. Redact query strings from
  logs and telemetry.

## Room and capacity model

- One serve process hosts multiple isolated room runtimes.
- Room IDs are created/managed by the authenticated admin API. The configured
  default room is created at startup.
- Current serve defaults are process-wide admission ceilings: 100 publishers,
  500 subscribers, and 5,000 room identities. Per-room publisher/subscriber
  limits inherit the process caps when left unset. These defaults are not the
  product target of 10 publishers and 5,000 viewers in each room; they must
  not be represented as satisfying that target.
- Empty room identities are cheap registry entries; each room's Pion runtime
  is created lazily when first acquired. The 5,000 identity ceiling is not a
  claim that 5,000 active media rooms are supported.
- Capacity is hardware-qualified: at least 5,000 managed room identities on
  the Apple M5 reference MacBook and at least 1,024 on a named normal/low-end
  PC server. The PC's exact CPU, RAM, OS, and Go version must be recorded
  before calling the profile verified. These are identity targets, not a
  promise that every room can carry active media simultaneously.
- These are admission ceilings, not measured safe capacity. Never multiply
  per-room ceilings into a claimed process capacity. There is no production
  cross-host media data plane yet.
- Do not promise unlimited rooms, participants, or zero-cost bandwidth. A
  self-hosted deployment still pays for compute, network egress, and optional
  TURN relaying.

## Required task anchor

Before the first code edit for every task, record all of the following in the
working notes and carry the anchor into the commit message or change record:

- **Track and order:** the exact `T00`–`T10` item and its position (T00 is
  1/11; T10 is 11/11).
- **Scope item:** quote the exact scope clause or numbered measurement/gate
  being advanced. Do not use a broad label such as "performance work".
- **Existing owner:** name the existing source file(s), function(s), config
  fields, tests, and runtime mode that own the behavior.
- **Current classification:** already implemented, partially implemented,
  production-wired, test-only/prototype, or absent.
- **Acceptance evidence:** name the failing regression to add (for a bug),
  or the production-path test and measurements required (for a feature).

If the idea does not belong to the active item, do not implement it early.
Park it in the deferred-idea table under T10 in the existing
`docs/MASTER-TRACK.md`, with its earliest eligible existing track and
entry condition. Do not create another roadmap or a separate backlog file.
This applies to OTA update ideas, multicast, alternate transports, and other
attractive detours. A backlog entry is not implementation authorization.

## Forwarding and media-quality invariants

- Preserve compressed RTP forwarding; do not add decode/transcode/re-encode
  to the ordinary SFU path as an unmeasured shortcut.
- Preserve immutable shared RTP payload fan-out and per-subscriber bounded,
  independent queues. Copy header/extension state only when mutation requires
  isolation. Never trade queue isolation for unbounded queues or a shared
  blocking fan-out.
- Normal production builds keep SRTP replay protection enabled. The
  `hami_disable_srtp_replay` build tag is a test-only fault/proof variant,
  never a production option.
- H.264 frame counts are picture/access-unit counts, not NAL or slice counts.
  A multi-slice picture must remain one frame; retain
  `TestReadH264FramesGroupsMultiSlicePictures`.
- Publisher retry/rejoin must not leave a stale publisher, track, PeerConnection,
  presence entry, or admission slot, and cleanup must be idempotent. The
  existing `TestFailedPublisherRegistrationRetrySucceeds` covers failed
  registration retry, not full browser reconnect. T02 still requires actual
  HamiClient/server rejoin evidence; test-only resume fakes do not close it.
- Keep regression tests that prove these invariants when optimizing. A faster
  benchmark that loses frames, weakens SRTP replay checks, leaks admission, or
  lets one slow viewer stall another is a failed change.

## Benchmark integrity

- Matched Hami/LiveKit runs use the same hardware, OS/kernel, NIC/network,
  load generator, codec and profile, resolution, actual encoded frame rate,
  target bitrate, keyframe interval, packet profile, publisher/subscriber/room
  counts, ramp, duration, warm-up, and measurement method.
- The media file's real metadata must match the declared profile and frame
  gate. A 5-fps source cannot satisfy a claimed 720p30 gate by relabelling it;
  the frame-count threshold must be derived from the actual source FPS and
  measurement duration. Any mismatch blocks the run.
- Compare CPU and RSS normalized by successfully receiver-delivered Mbps,
  alongside raw CPU/RSS, delivered bitrate, frame counts, drops, p95/p99,
  recovery, and run-to-run variation. Do not use configured or offered
  bitrate as the delivered-throughput denominator.
- Keep frozen preregistration immutable. A discovered mismatch requires a
  dated, append-only amendment in the existing T09 comparison record before
  a new run; never silently rewrite the original win bar or historical spec.
- Never lower resolution, frame rate, bitrate, duration, or delivery gates on
  one side to make its resource numbers look better.

## SDK and experimental paths

- The published npm package is browser JavaScript/TypeScript. Native Flutter,
  Swift, Kotlin, and React Native SDKs are not shipped.
- The default managed live-video path is the SFU through HamiClient.
- HamiDirectPeer, HamiLiveState, and HamiPeerTree are exported helper
  primitives. Direct peer media and peer-tree scheduling remain experimental;
  the planner is not a server-enforced production relay service.
- HamiLiveState transports bounded complete application-state snapshots or
  replacements. It is not a video codec and cannot reproduce arbitrary camera
  footage from text alone.
- Do not silently switch users from SFU to peer-to-peer media. The application
  must explicitly authorize direct offers and relay participation.

## Mandatory pre-edit repository scan

Before proposing or writing an implementation, complete this checklist on the
local checkout. Do not infer a clean tree from the GitHub remote:

1. Run `git status --short --branch`; confirm the current branch is `main`.
   Record staged, unstaged, and untracked paths separately. Preserve every
   pre-existing user change. If an overlap cannot be isolated safely, stop
   rather than overwrite, stash blindly, or reset it.
2. Run `git log -5 --oneline --decorate`. Fetch the current `origin/main`
   without changing the worktree, then compare `git rev-parse HEAD` with
   `git rev-parse origin/main`. Reconcile a behind/ahead/diverged checkout
   before editing; never guess which copy is authoritative.
3. Inspect `git diff --check`, `git diff --stat`, the full relevant
   `git diff`, `git diff --cached --stat`, and `git status --short`.
   Untracked files are visible in status but not ordinary diff output; inspect
   them explicitly. Do not stage anything during reconnaissance.
4. Inspect the relevant directory tree and current file inventory with
   `git ls-files` (and the untracked paths from `git status`). Read the
   relevant architecture-atlas chapters.
5. Search the full repository for the behavior and related symbols, interfaces,
   handlers/routes, flags/env vars, config fields, resource owners, workers,
   queues, state fields, SDK methods, call sites, tests, scripts, examples,
   exports, and docs.
6. Inspect the complete implementation and its callers/callees, ownership,
   lifecycle, concurrency, errors, cleanup, and tests. Compare runtime modes
   (`serve`, proof modes, `m7h-sfu`, internal prototypes); code in one mode
   does not prove it is wired into another.
7. Classify the behavior as already implemented, partially implemented,
   production-wired, present only in another mode, experimental/test-only, or
   absent. Record exact owners and tests before deciding to add anything.
8. Extend the existing owner subsystem. A second room manager, router,
   signaling stack, lifecycle manager, queue, token system, SDK API, or
   alternate forwarding path is prohibited unless the master track explicitly
   retires/replaces the first one.
9. For a bug, add or extend a failing regression test first. For a feature,
   prove tests reach the production owner path. Keep production code out of
   test helpers and keep test-only prototypes in `_test.go` or a separate
   experimental package.
10. Scope every edit to the active track anchor. Do not add speculative
    abstractions, unused flags/configuration, speculative dependencies, or
    unrelated drive-by refactors.
11. Update the affected implementation, tests, declarations/exports, OpenAPI,
    examples, docs, architecture atlas, source manifest, and evidence records
    in the same change where applicable. Historical archive paths and raw
    results retain their provenance; do not mass-rewrite them.
12. Before deleting code, prove zero active references across production,
    tests, scripts, examples, exports, docs, and evidence workflows. Search
    symbol names and call sites, not only byte-identical files.
13. Run relevant test layers and record exact commands, commit SHA, environment,
    result paths, failures, and what did not run. Promote status only as far as
    the evidence supports.

## Main-only write and protection discipline

- Work on `main` only. Do not create feature branches, PR branches, worktrees,
  or alternate roadmaps to bypass the ordered track.
- Before staging, inspect the full diff and `git diff --check`; stage explicit
  reviewed paths only. Do not use `git add .` or broad staging to sweep up
  unrelated files. Inspect the staged diff again before commit.
- Never use destructive recovery commands such as `git reset --hard`,
  `git clean -fdx`, `git checkout -- <path>`, blind `git restore`, or
  force-push. Never overwrite an untracked or dirty path.
- Remote updates must be fast-forward only and guarded by the exact expected
  current `main` SHA. If the head changes, refresh and reconcile; never retry
  with force or silently discard the intervening commit.
- GitHub reported `main` as unprotected at the repository check on
  9 December 2026 (base `3c7487b`). Do not claim it is protected until an
  owner/admin enables and verifies repository rules that prevent force-push
  and deletion and restrict write access. The available coding connection
  cannot change those repository settings. Do not work around missing rules
  by creating another branch.
- Every milestone ends with a tree-delta review: enumerate files/symbols
  added, modified, moved, and removed; justify every new file by showing why
  no existing owner can hold it; justify every deletion with repository-wide
  reference evidence; check for duplicate responsibilities and unused
  wrappers/config; and inspect `git diff --stat`, the full diff, and status.
  "Leaner" means fewer duplicate/unowned paths and clearer ownership, not
  deleting useful code merely to reduce line count.

## Change discipline

- Preserve the existing architecture and public behavior. Prefer additive
  changes and existing dependencies.
- Do not make product-specific modifications in the core.
- For public API changes, update implementation, TypeScript declarations,
  CommonJS and ESM entry points, tests, docs/api.md, openapi.yaml,
  examples, and the developer/agent guides together.
- After tracked source changes, run python3 scripts/source-manifest.py and
  python3 scripts/source-manifest.py --check. Never hand-format or hand-sort
  the manifest; its generator is the canonical byte-for-byte format.
- Run browser SDK tests:
  node --test sdk/web/hami.test.js sdk/web/livestate.test.js sdk/web/hami-direct.test.js sdk/web/peertree.test.js sdk/web/index.test.js.
- Run Go validation for Go changes: gofmt only on changed Go files,
  go vet ./..., go test -count=1 ./..., and
  go test -race -count=1 ./....
- Never claim tests ran unless they actually ran. Distinguish unit tests,
  loopback/browser tests, remote-device tests, load tests, and production
  certification.
- Work on main unless the repository owner explicitly directs otherwise.
  Preserve unrelated work and never overwrite a dirty tree.
