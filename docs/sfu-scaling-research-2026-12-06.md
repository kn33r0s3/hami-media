# SFU Scaling Research: Self-Hosted Rooms and Forwarding Cost

**Status:** Research only. No Hami feature, capacity, or competitor-comparison
experiment was run for this memo. All referenced Hami measurements are TEST
evidence or historical reports; none demonstrates a production advantage.

## Executive finding

The two research tracks are technically relevant, but neither establishes a
unique invention or a Hami advantage.

1. **Self-hosted large rooms:** LiveKit's self-hosted documentation describes a
   single-home SFU where each room must fit on one node. LiveKit Cloud already
   describes a global mesh, and its 2022 engineering article explains a
   dynamically layered relay topology for a livestream with 20,000 viewers.
   The plausible Hami product opportunity is a well-operated, self-hosted,
   multi-node room service—not inventing mesh forwarding.
2. **Forwarding efficiency:** Scallop is strong prior art for hardware-assisted
   packet replication and selective dropping. Its reported scale results are
   not a comparable Hami-vs-LiveKit software benchmark. Hami's local copy and
   queue microbenchmarks identify things worth profiling, but do not show that
   the full packet-processing cost is avoidable or that Hami has an end-to-end
   advantage.

## Verified competitor evidence

### LiveKit self-hosted and Cloud architectures

LiveKit's [self-hosting overview](https://docs.livekit.io/transport/self-hosting/)
labels self-hosted as a single-home SFU, says a room uses one server, and gives
an approximate per-room scale of 3,000 users. Its
[distributed deployment documentation](https://docs.livekit.io/transport/self-hosting/distributed.md)
describes Redis-based room placement across nodes, while explicitly retaining
the one-node-per-room limit.

LiveKit's [self-hosted benchmark guide](https://docs.livekit.io/transport/self-hosting/benchmark.md)
reports a 1-publisher / 3,000-subscriber video livestream benchmark on a
16-core Google Cloud `c2-standard-16` instance. The guide says video used
720p, simulcast enabled, and reports 233 kB/s ingress, 531 MB/s egress,
246 / 560,962 packets/s ingress/egress, and 92% CPU utilization. These are
LiveKit-published results, not a Hami comparison. Hami's existing 5 fps,
single-Mac loopback anchor has a different stream shape and test environment.

LiveKit's 2022
[distributed-mesh engineering article](https://livekit.com/blog/scaling-webrtc-with-distributed-mesh)
describes a multi-home Cloud room, track relays over a custom server-to-server
protocol, and independent source selection using load and path distance. It
specifically illustrates a layered relay topology when 20,000 viewers receive
one publisher's stream. The article also describes client retries and server
live migrations, reporting under one second of disruption for that Cloud
system. The 20,000-viewer passage is an architecture scenario, not a
reproducible benchmark specification in the article.

Therefore, a mesh, a relay tree, per-node source selection, topology
reconfiguration, and failure rerouting are established prior art. The
self-hosted OSS-vs-Cloud product distinction is real in LiveKit's current
docs, but is a market/product gap, not evidence that the underlying mesh idea
is novel.

### Scallop

The SIGCOMM 2025 paper is
[“Scalable Video Conferencing Using SDN Principles”](https://doi.org/10.1145/3718958.3750489)
([arXiv version](https://arxiv.org/abs/2503.11649);
[authors' repository](https://github.com/Princeton-Cabernet/Scallop)).
Scallop separates frequent media forwarding, replication, and dropping into a
hardware data plane, with software handling less frequent control tasks. The
paper's arXiv v1 describes a Tofino-based implementation and reports 7–210x
scale improvement over its 32-core software baseline, with a 26.8x lower
median SFU-induced latency in its stated experiment. The paper also says SRTP
encryption and authentication are not implemented in that prototype.

The authors' current repository README reports 7–422x, while arXiv v1 and its
evaluation text report 7–210x. The precise headline range is therefore
version/evaluation-dependent in the sources checked here; do not quote 7–422x
as the verified result of the paper without reconciling the published-version
details. Neither number is comparable to Hami's existing local tests.

## Hami evidence and limits

- [Hami Core V2's evolution report](./hami-evolution-v2.md) records synthetic
  Go benchmark medians of 410.7 ns/op and 172 B/op for an unpooled packet-copy
  benchmark, and 8,224 ns/op and 1,040 B/op for queue scheduling. The report
  explicitly says these do not establish production forwarding or
  browser/network behavior; ledger-chain verification does not reproduce the
  benchmark runs.
- The archived
  [allocation report](./archive/joblist/cluster-b/allocs-5-3-5-4-001.md)
  records a historical VM microbenchmark in which a pooled video-shape packet
  copy measured about 48 ns/op and zero allocations, versus about 230 ns/op
  and one allocation unpooled. It is an in-process microbenchmark, not an
  end-to-end SFU or competitor result.
- The [delivery-economics preflight](../results/delivery-economics/preflight-20261204T161855/report.json)
  is marked `blocked`: the existing memory-pressure/swap gate refused the
  media workload, so it contains no media performance result.
- The current [architecture inventory](./architecture.md) and
  [known limitations](./known-limitations.md) describe `multinode.go` as an
  in-memory prototype with logical placement/recovery tests, no cross-host
  media transport, and no durable shared state. It does not provide a
  production self-hosted mesh.
- In the current forwarding path, [`forwardTrack`](../main.go#L10544) fans
  incoming RTP into subscriber queues; [`forwardQueuedRTP`](../main.go#L12240)
  increments the forwarded counter after a successful write call. That
  counter is not receiver decode or delivery confirmation. The write-duration
  histogram is not process CPU time.

## Research tracks

### A. Self-hosted multi-node rooms

**Hypothesis:** Hami may provide an operable self-hosted room spanning multiple
nodes, with bounded placement, relay fanout, and failure recovery. The stated
1-publisher / 10,000-viewer target (then 19,000) is a future TEST target, not a
capacity claim.

Before implementation or load testing, define the room-state authority,
publisher ingress/origin, relay protocol and topology, subscription and
RTCP/NACK/PLI routing, node admission/capacity inputs, security boundary,
backpressure behavior, and what state can actually be recovered after node
failure. The current in-memory prototype does not answer these questions.
Evaluation must include receiver-side continuity and recovery behavior, not
only aggregate server counters. No new SLO thresholds are introduced here.

For competitive framing, distinguish:

- **Self-hosted open-source baseline:** compare against LiveKit OSS's
  documented single-home room architecture and the full relevant self-hosted
  product surface, not against LiveKit Cloud's proprietary infrastructure.
- **Prior art:** LiveKit Cloud already documents multi-home mesh, dynamic
  per-track relays, and live migration. A Hami mesh alone is not a novelty
  claim.
- **Potential differentiation:** make the multi-node capability deployable
  and verifiable by self-hosted operators, and prove its operational,
  reliability, or cost characteristics under comparable conditions.

### B. Forwarding cost

**Hypothesis:** profiling may identify avoidable work in Hami's forwarding
path. It is not established that the difference between packet-forwarding
cost and packet delivery is waste.

The prior Linux-only measurement gate requires a steady-state window of at
least 1,000,000 forwarded packets and records SFU process user+system CPU time,
forwarded-packet counter deltas, and peak RSS. It has not been run: the
available host in the recorded work was macOS, and no Linux host/VM was
available. Preserve the existing host safety gates.

The numerator must be labeled as SFU process CPU time and the denominator as
successful local forwarding writes; receiver-side packet/frame outcomes must
be recorded separately. A per-packet ratio is an observed system cost, not a
measurement of “wasted CPU.” Profile stage costs before changing code, keeping
ingress/SRTP, packet cache and retransmission, fanout/queue work, adaptation,
and egress/SRTP/socket processing inside the measurement boundary explicit.

The frozen
[benchmark preregistration](./benchmark-preregistration.json) has a stream
shape inconsistency: its frame gate references a 5 fps clip while its top
layer is 720p30 at 1.2 Mbps. The
[amendment draft](./benchmark-preregistration-amendment-1-DRAFT.md) offers
options A and B, but no owner decision is recorded. Do not run or describe a
matched LiveKit comparison as valid until that decision and the required
hardware/load-generator gates are resolved.

## References checked

- LiveKit: [self-hosting overview](https://docs.livekit.io/transport/self-hosting/),
  [distributed deployment](https://docs.livekit.io/transport/self-hosting/distributed.md),
  [benchmarks](https://docs.livekit.io/transport/self-hosting/benchmark.md),
  [Cloud overview](https://docs.livekit.io/intro/cloud.md), and
  [distributed mesh article](https://livekit.com/blog/scaling-webrtc-with-distributed-mesh).
- Scallop: [SIGCOMM 2025 DOI](https://doi.org/10.1145/3718958.3750489),
  [arXiv v1](https://arxiv.org/abs/2503.11649), and
  [authors' source repository](https://github.com/Princeton-Cabernet/Scallop).
