# Instructions for coding agents

Hami-media is a general-purpose, self-hosted real-time media engine. It is not
an application backend, marketplace, social network, or product-specific
service. Keep the core platform-neutral.

## Read before changing code

1. docs/MASTER-TRACK.md — the one fixed mission, ordered subtracks, status labels, and acceptance gates.
2. llms.txt — concise repository map and authoritative entry points.
3. docs/current-code-architecture-atlas/README.md — the whole-repository source map; read relevant chapters before changes.
4. docs/agent-integration.md — how applications and coding agents should integrate Hami safely.
5. docs/architecture.md — current component boundaries.
4. docs/api.md and openapi.yaml — HTTP contract.
5. docs/capability-status.md and docs/known-limitations.md — evidence
   boundaries; do not turn a prototype into a production claim.
6. sdk/web/README.md and sdk/web/index.d.ts — package API and types.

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
- Publisher and subscriber admission limits are process-wide across rooms;
  optional per-room limits can be lower. The default serve ceilings are
  100 publishers, 500 subscribers, and 5,000 room identities per process.
- Empty room identities are cheap registry entries; each room's Pion runtime
  is created lazily when first acquired. The 5,000 identity ceiling is not a
  claim that 5,000 active media rooms are supported.
- These are admission ceilings, not measured safe capacity. Never multiply
  per-room ceilings into a claimed process capacity. There is no production
  cross-host media data plane yet.
- Do not promise unlimited rooms, participants, or zero-cost bandwidth. A
  self-hosted deployment still pays for compute, network egress, and optional
  TURN relaying.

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

## Mandatory pre-change repository scan

Before proposing or writing an implementation:

1. Check current main HEAD and working tree; preserve existing user changes.
2. Read docs/MASTER-TRACK.md and relevant architecture-atlas chapters.
3. Search the full repository for the exact behavior and related symbols, interfaces, handlers/routes, flags/env vars, config fields, resource owners, workers, queues, state fields, SDK methods, call sites, and tests.
4. Inspect full implementation, callers/callees, ownership, lifecycle, cleanup/error paths, and tests. Compare relevant runtime modes (serve, proof modes, m7h-sfu, internal prototypes); code in one mode does not prove it is wired into another.
5. Classify as already implemented, partially implemented, present only in another mode, experimental/test-only, or absent. Record exact source/tests before deciding to add anything.
6. Extend the existing owner subsystem where appropriate. Do not create a parallel manager, router, signaling stack, lifecycle handler, queue, token system, or SDK API without an explicit architecture decision.
7. For a bug, add/extend a failing regression test first. For a feature, prove tests reach the production owner path.
8. Update only affected implementation, tests, declarations, exports, OpenAPI, examples, docs, atlas, and source manifest. Keep roadmap order and acceptance gates fixed.
9. Run applicable test layers and record exactly what did and did not run. Promote status only as far as evidence supports.
10. Keep code used exclusively by tests, fixtures, or unintegrated prototypes in `_test.go` files or an explicitly separate package; do not compile it into the normal SFU package.
11. For every add, move, rename, or deletion, update the file/function atlas, the relevant fixed-track owner/crosswalk, and the source manifest. Historical archive records retain their original path names and must not be mass-rewritten.
12. Before deleting anything, prove that production call sites, tests, scripts, examples, package exports, documentation, and evidence workflows no longer depend on it. Byte-identical blobs are not sufficient grounds for deleting separate historical evidence.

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
