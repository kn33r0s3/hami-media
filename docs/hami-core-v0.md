# Hami Core v0

## Scope

Hami Core v0 is an independent Go package in `internal/hamicore` with a
standalone command in `cmd/hami-core`. It observes the host, constructs a local
machine representation, records hypotheses and outcomes, and deterministically
selects from two allowlisted Hami-media loopback experiments.

This report distinguishes Hami-owned evidence from the prior Copilot-assisted
forwarding benchmark. Prior results were not imported into Hami's knowledge
ledger.

## Host

- Platform: macOS, `arm64`
- Go: `go1.27.4`
- Kernel: `25.6.0`
- Logical CPUs: 10
- GOMAXPROCS: 10
- Physical memory: 24 GiB
- Storage: 926 GiB total, 667 GiB available
- GPU inventory: one GPU entry
- Display inventory: one display entry
- Metal-family support: reported

Missing system-wide CPU utilization and reclaimable macOS memory remain
explicitly unavailable.

## Reproduced lifecycle

1. A fresh knowledge ledger was created.
2. Hami Core observed the machine and constructed a machine model.
3. Hami Core cold-start selected `one-slow-q16`.
4. The local loopback Pion matrix executed and recorded its result.
5. Hami shut down and restarted as a separate process.
6. Hami recovered the hash-chained ledger.
7. Hami selected `one-slow-q64` and cited the recovered q16 event.
8. The matched local matrix executed and evaluated the q16/q64 contrast.
9. A later cycle recovered both results and stopped with no remaining action.

The ledger is `results/hami-core-v0/knowledge.jsonl`. Its current event count
and integrity status can be checked with:

```sh
./hami-core verify
```

## Hami-owned result

Both allowlisted scenarios passed in the local loopback matrix.

| Queue | Direct median queue drops | Direct worst p95 | Sharded median queue drops | Sharded worst p95 |
|---|---:|---:|---:|---:|
| q16 | 48 | 110.59 ms | 456 | 12.79 ms |
| q64 | 24 | 290.65 ms | 168 | 233.03 ms |

Across both forwarding modes, q64 reduced median queue drops and raised median
worst-viewer enqueue-to-write p95. Hami's evaluation marked this contrast
`supported` for the bounded synthetic workload.

Limitations:

- Loopback Pion transport, not Wi-Fi, WAN, TURN, or physical-device media.
- One machine, one 80 ms slow writer, fixed 11-viewer workload.
- Video matrix only; audio is not included in this action.
- Queue depths are sampled; short peaks can be missed.
- No production forwarding default was changed.
- The result does not establish a universal queue-capacity optimum.

## Gate register

The latest persistent gate register records:

| Gate | Status | Evidence |
|---|---|---|
| H1 | PARTIAL | Continuous and bounded machine observations; several unavailable measurements remain explicit |
| H2 | PASS_BOUNDED | Ledger verification, machine-model reconstruction, and restart recovery |
| H3 | PASS_BOUNDED | Executable cold q16 selection and restart q64 selection |
| H4 | PASS_BOUNDED | Two matched local Hami-media experiment outcomes and evaluation |
| H5 | BLOCKED | Kernel/driver trace unavailable with active Command Line Tools |
| H6 | PASS_BOUNDED | 32-item integer Metal dispatch passed through the OS Metal API |
| H7 | BLOCKED | No simulator or programmable hardware target |

H6 is OS-mediated compute, not bare-metal hardware control.

## Open-ended evolution V1

Hami also has a separate discovery path in `hami-media core evolve`. It derives
a research question and candidate from ledger evidence, enforces the same
local-loopback safety scope, executes the candidate, and persists its result.

A measured transfer selected q128/22-viewers from q64 evidence, but the local
proof rejected q128 above its 64-packet architecture limit. Hami preserved the
failure and then selected q64/22-viewers. The latter passed and showed
measurable queue/tail changes relative to the q64/11-viewer result.

See [Hami Evolution V1](hami-evolution-v1.md)
and [LiveKit Campaign Status](hami-livekit-campaign-status.md).

## Evolution V2

See [Hami Evolution V2](hami-evolution-v2.md). It adds persistent agent cycles,
source-discovered benchmark selection, measured cross-domain investigations,
and pinned LiveKit setup preparation. It does not establish general
intelligence or unrestricted hardware understanding.

## Safety

Executable Hami Core v0 uses exact allowlisted candidates, an isolated loopback
output directory, sanitized Go environment variables, two-minute test timeout,
append-only hash-chained memory, `0600` ledger permissions, and explicit denial
of production defaults, public exposure, firewall changes, destructive
operations, and unbounded hardware control.

No commit, push, deployment, firewall change, or public service exposure was
performed.


## Delivery Intelligence v1 (read-only)

Hami Core exposes a read-only summary command:

```sh
./hami-media core delivery-intelligence -store results/hami-core-v0/knowledge.jsonl -min-samples 3
```

The command reads the hash-verified append-only ledger and summarizes only
`delivery_observation` records. It does not open a network connection, write
to the ledger, or change Hami-media runtime behavior.

The first measurement set is intentionally narrow:

| Metric | Formula | Boundary |
|---|---|---|
| SFU CPU cost density | CPU seconds / GiB of forwarded RTP payload | SFU process CPU; payload bytes only |
| Queue-drop density | server queue drops / 1,000 forwarded RTP packets | Server queue pressure, not receiver packet loss |
| Average subscriber payload intensity | forwarded payload Mbps / active subscribers | Aggregate average, not an individual viewer |
| Fanout amplification | forwarded RTP payload / ingress RTP payload | SFU payload counters only |
| Host transmit comparison | host-wide interface transmit / forwarded RTP payload | Includes unrelated host processes |

The report uses the median and median absolute deviation (MAD) across available
intervals. These are descriptive summaries, not confidence intervals,
capacity guarantees, or forecasts. A repeat-count gate is reported separately
and does not turn the measurements into a statistical guarantee.

The serving path consumes RTCP ReceiverReport loss feedback and RTCP-derived
RTT in the T04 media-control path. The authenticated `/stats` response now
exports anonymized adaptive-subscription counts, freshness coverage, and
nearest-rank RTT/loss percentiles over a 30-second window. A subscription is
usually a viewer-to-track relation, not a unique viewer; multi-track viewers
can contribute multiple samples. These latest fresh feedback snapshots help
Core measure whether the controller is receiving network feedback. They do
not prove that an adaptation improved decoded quality, goodput, or playout
continuity.

Four research models remain explicitly blocked until their required signals
exist: per-viewer sustainable bandwidth, marginal media value per bit,
deadline-weighted packet repair, and topology break-even. The current
authenticated stats endpoint exposes room/server aggregates; it does not
expose the receiver-specific and packet-deadline signals needed to estimate
those models honestly.

This is a T10 research aid only. It does not close T02-T09, change an SFU
default, alter the RTP hot path, or establish a production recommendation.


### Receiver-feedback metrics

Delivery Intelligence v1 reports eligible adaptive-subscription count,
fresh ReceiverReport coverage, fresh RTT sample count, RTT p50/p95, and
RTCP fraction-lost p50/p95/max. Percentiles are calculated over the combined
subscription-level samples from active rooms, using nearest rank. The
freshness window is 30 seconds. Missing nested fields or percentiles remain
unavailable; a measured zero loss fraction or zero RTT remains a real zero.

This bridge is read-only. It does not change adaptation thresholds, selected
renditions, RTP forwarding, queues, retransmission, or topology.
