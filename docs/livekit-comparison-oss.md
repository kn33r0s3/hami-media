# LiveKit OSS vs hami-media — measured comparison (preregistration)

**Status:** draft, pre-benchmark
**Scope:** LiveKit OSS only. LiveKit Cloud is out of scope.
**Author's rule:** every hami-media figure below is tagged with its provenance. Figures not yet measured are marked `[TBD]`, not filled with estimates. A comparison that lists only wins is marketing, not measurement.

---

## 1. The claim being tested

> LiveKit OSS cannot scale a single room past one node. We claim hami-media serves more viewers in one room on one host than LiveKit OSS does on comparable hardware, with a smaller operational surface (no Redis, no Kubernetes, no cluster) — for the one-publisher, many-viewers workload shape.

This claim is **falsifiable**. §7 states exactly what result would disprove it.

---

## 2. Non-goals (what this doc is NOT claiming)

- Not a general SFU comparison. LiveKit OSS wins on client SDKs, multi-room scale, ecosystem, egress/SIP/agents. Those are product gaps, not benchmark results.
- Not a claim about LiveKit Cloud.
- Not a latency claim. This doc is about **viewer density on one host**.
- Not a recommendation to migrate from LiveKit. If you are already on LiveKit OSS and it works, Rule 1 applies: do not break it.

---

## 3. LiveKit OSS — published baseline

Source: LiveKit's own benchmark documentation, single-room, on a `c2-standard-16` (16 vCPU) GCE instance.

| Workload | Pubs | Subs | CPU | Outbound |
|---|---:|---:|---:|---:|
| Large audio room | 10 | 3,000 | 80% | 23 MB/s |
| Large meeting 720p | 150 | 150 | 85% | 93 MB/s |
| **Livestream 720p** | **1** | **3,000** | **92%** | **531 MB/s** |

**Architectural ceiling (LiveKit OSS, confirmed):**
- One room must fit on one node. Adding nodes increases the number of rooms, not the size of a room.
- One LiveKit instance per physical node due to port restrictions.
- Redis is mandatory for multi-node.

**Community-reported per-node ceilings (unsourced blog/GitHub reports, treated as anecdotal):**
- 4 vCPU / 8 GB ≈ 10–16 voice calls with egress off.
- ~300–400 viewers per node at ~2.5 Mbps each before NIC saturation.

These are not used as the primary baseline. They are context for §6.

---

## 4. hami-media — measured baseline

Source: project README §2.7, `REPORT.md`, and `docs/capacity.md`. Every figure below is **quoted from those documents, not re-verified in this session.**

| Workload | Pubs | Viewers | Hardware |
|---|---:|---:|---|
| Measured wall (six strict passes) | 20 | 8,000 | reference Mac |
| Coded maxima (derivation pending re-run) | 20 | 7,500 | any |
| Hard caps in code | 20 | 10,000 | any |

**Capacity detector rule** (README, quoted): machine limit = `min(cores/10, RAM_GiB/24)` × measured maximum. Stronger hardware never exceeds the measured maximum. `[verification: README, not re-run]`

**Architectural facts (from files, confirmed):**
- One room per process.
- No Redis, no cluster, no external state store.
- Standalone TURN server mode is included; public TURN relay operation is not verified end to end.
- Browser `serve` mode binds its configured HTTP listen address. Public ICE address and UDP range configuration, TURN REST browser-token claims, and SDK ICE configuration are present in the current working tree; they are not yet validated from a remote network.
- Built-in host preflight protects the scale-proof paths; it is not a substitute for a remote media-path test.

---

## 5. Where each wins — honest table

| Dimension | LiveKit OSS | hami-media |
|---|---|---|
| Max viewers, one room, one host | 3,000 (published) | 8,000 [README] |
| Multi-room horizontal scale | Yes (Redis) | No |
| Operational deps | Redis, K8s (opt.) | One binary |
| Client SDKs | Full matrix | Browser SDK present; no full platform matrix |
| Real socket serving | Yes | HTTP `serve` mode exists; public remote media remains **unverified (G2)** |
| TURN | Embedded | Standalone TURN server included; public relay path unverified |
| Built-in host preflight | No | Yes |
| Measurement harness in-repo | Partial | Extensive |

---

## 6. Benchmark protocol (what must be run to make the claim)

The claim in §1 is **not yet supported** by a side-by-side run. The following protocol is the minimum to support or refute it.

**Hardware anchor:** `[TBD — must be a single Linux host both projects can run on. Reference Mac is not usable for LiveKit OSS because LiveKit OSS is Linux-first.]`

**Workload:** 1 publisher, 720p/30fps, 2.5 Mbps target bitrate, viewers in a single room. Increase viewer count until either (a) CPU sustains >90% for 30s, (b) delivered-frame p99 latency exceeds the project's own 150 ms gate, or (c) either server drops a session.

**Per project, run three times, take the median.**

| Step | Command (to be confirmed before running) |
|---|---|
| 1 | LiveKit OSS: standard install, `lk load-test` at N viewers, record N_max |
| 2 | hami-media: `./hami-media -mode sfu-single -sfu-publishers 1 -sfu-viewers-per-publisher <N> -duration 65s`, record N_max |
| 3 | Repeat §1 and §2 at N = 1,000 / 2,000 / 3,000 / 4,000 to map the curve |
| 4 | Record hardware (`scripts/record-hardware.sh`), network, kernel |

**Acceptance:** the claim in §1 is supported only if hami-media's N_max exceeds LiveKit OSS's N_max on the same hardware by a margin larger than run-to-run variance across the three trials.

---

## 7. Falsification

The claim is **disproven** if any of the following occur on the anchor hardware:

- LiveKit OSS serves more viewers in one room than hami-media, or
- hami-media cannot reach its README-stated 8,000 viewers on hardware comparable to LiveKit's published `c2-standard-16` baseline, or
- hami-media's G2 gap prevents it from serving real viewers at all during the benchmark (in which case the comparison is void until G2 is resolved).

If falsified, this document is updated to say so, and Rule 1 applies: nothing in hami-media is changed to chase the claim.

---

## 8. Provenance

- LiveKit OSS figures: LiveKit public benchmark docs (quoted; not re-run in this session).
- hami-media figures: project README §2.7, `REPORT.md`, `docs/capacity.md` (quoted; not re-run in this session).
- Architectural facts: read from `Dockerfile`, `main.go`, `README.md`, `deploy/`, `observability.go`.
- Nothing in this document is an estimate. `[TBD]` means not measured.

---

## 9. Next gate

**G2 is open.** The current working tree contains public ICE address/UDP range configuration for `serve`, browser tokens carrying short-lived TURN REST credentials, and SDK code that applies those TURN settings. The TURN server REST-auth path is also present. Those implementation changes have passed the recorded local safe test suite, but the source changes are not yet synced, and no viewer on a different network has been shown to receive media through the advertised SFU/TURN addresses. Do not label G2 resolved until that remote media receipt and corresponding TURN relay allocation are observed. This draft does not support a claim about public serving until then.

Before any number in §4 is quoted publicly, G2 (real socket serving) must be resolved and a fresh `scripts/test-all.sh` run recorded under `results/test-all/`. Until then this doc is internal-only.

---

## 10. Amendment 2026-12-19 (V5 — Owner-selected Option A: 720p30 workload reconciliation)

**Status:** append-only amendment to the frozen `2026-11-25` preregistration ([benchmark-preregistration.json](./benchmark-preregistration.json)). The frozen JSON and original win bar (`2x` CPU/RSS per subscriber per Mbps or `2x` viewers at `p99 <= 150 ms`) remain **immutable**.

- **Owner decision (19 Dec 2026):** Selected **Option A** — align the matched LiveKit OSS `v1.13.11` comparison workload to **`720p30` (`1280×720`, `30 fps`, H.264 baseline, `bf=0`, keyframe interval `2s`, exact `1.2 Mbps` / `1,200 kbps` target bitrate)** instead of the `5 fps` (`302/302` frame) clip.
- **Matching frame-count gate:** The receiver frame gate is derived directly from the exact `60`-second, `30`-fps source (**`1,800` frames per viewer** for a `60s` steady-state window, zero unexplained frame loss, zero queue drops, `p95 <= 100 ms`, `p99 <= 150 ms`). Both Hami-media and LiveKit OSS must ingest the exact same `1.2 Mbps`, `30 fps` source clip and frame gate.
- **Optimization target:** Maximize `(successfully delivered media bits) / (server CPU cost)` subject to the latency, loss, and queue-drop constraints above, alongside raw CPU/RSS, delivered bitrate, `p95`/`p99`, recovery, and run-to-run variance across at least three stable trials (`V12`).
- **Remaining prerequisite before `T09` execution:** Dedicated Linux host + separate load-generator machine (`V6`) and upstream `T02–T08` gates remain `BLOCKED_EXTERNAL` / open. No matched LiveKit comparison result is claimed by this amendment.
