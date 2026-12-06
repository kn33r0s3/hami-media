# Hami Core Evolution V2

## Persistent and cross-domain implementation

Evolution V2 adds three executable capabilities:

- `hami-media core agent` runs bounded observe/discover cycles. Benchmark
  execution is opt-in with `-authorize-local-benchmark`; an authorized agent
  must have a finite cycle count.
- `hami-media core investigate` parses root-package Go test source to discover
  benchmark functions and ranks unattempted candidates by the least-attempted
  domain, using a deterministic name tie-break. Domain labels are inferred
  from broad benchmark-name tokens; unknown names are placed in
  `general-benchmark`. This is a bounded discovery heuristic, not open-ended
  semantic understanding.
- `hami-media core prepare-livekit` prepares the pinned LiveKit server artifact
  without starting or exposing it.

New ledger events include a `producer` label distinguishing Core observations,
model construction, Hami decisions, joint operator/Hami authorization, and
local test-harness measurements. Decision events carry an algorithm version
and evidence event IDs. Benchmark candidates record the source file and SHA-256
observed during discovery; execution checks that hash again to detect source
changes.

The machine model distinguishes locally measured host facts from static
application topology and built-in operator policy. The latter are explicitly
marked preconfigured references, not Hami-discovered facts. This is not yet a
general Hami Machine Representation or a conversational intent interpreter.

## Quantitative experiment learning

Evolution V2.1 keeps the original matched-baseline evaluation and adds
per-mode metric deltas to each evolved-experiment evaluation. For the latest
successful matched baseline, Core records direct and sharded changes in median
queue drops, worst/healthy/slow-viewer p95, Go user CPU time, allocated bytes,
and peak goroutines. Each delta retains its baseline value, current value,
absolute change, direction, and percentage change when the baseline is
non-zero. The baseline event ID is persisted for traceability.

A metric changing is not automatically an improvement: fewer queue drops can
coexist with higher tail latency or resource cost. Core records those trade-offs
rather than collapsing them into a single success score. These measurements
remain local loopback evidence and do not establish causation or production
capacity.

## Benchmark authorization

Discovery is read-only unless the caller passes
`-authorize-local-benchmark`. That one explicit CLI grant is bound to the
selected candidate and source hash, expires after ten minutes, and allows one
benchmark invocation with a two-minute subprocess timeout. Example:

```sh
hami-media core investigate \
  -store /tmp/hami-core-demo/knowledge.jsonl \
  -authorize-local-benchmark
```

For `agent`, use a bounded count (maximum 24):

```sh
hami-media core agent \
  -store /tmp/hami-core-demo/knowledge.jsonl \
  -count 2 \
  -authorize-local-benchmark
```

This is an auditable application-level capability, not an OS sandbox. The Go
test process runs with the repository user's permissions; only benchmark
source located in the repository root package is discoverable, and its source
hash is checked immediately before execution. Do not authorize untrusted
repository code. Any attempted benchmark, including a failed attempt, is
recorded and is not automatically retried.

## Measured benchmark evidence

`hami-media core discover -evidence PATH` accepts a
`hami-benchmark-evidence/v2` JSON artifact. Core verifies the artifact digest,
TEST classification, required environment and repeated measurements, and each
repository-relative source SHA-256 before appending it to the existing
hash-chained ledger. Re-ingesting the identical artifact is idempotent.

The next discovery cycle retrieves the persisted measurement, compares input
profiles using medians and a robust repeat-spread floor, and can propose a
source-pinned follow-up hypothesis with explicit alternatives, prediction,
measurement criteria, risk, resource budget, and authorization scope. The
hypothesis remains HYPOTHESIS; the source evidence remains TEST. Native
benchmark execution is not implicit. This ingestion path currently has no
scoped native-benchmark authorization input, so it records the decision and
blocked action and does not launch the benchmark. Changed source hashes make
the evidence stale and suppress derived candidates.

Every benchmark-evidence ledger record now carries an explicit claim assessment.
Legacy artifacts without an effect contract, included/excluded measurement
boundary, explicit verification for each guarantee, and method for each
measured cost remain ingestible as TEST evidence, but cannot support a
best-measured or Pareto claim. Guarantee verification is reported by the
artifact harness, not independently proven by Core. With those declarations,
Core reports the best observed candidate per measured metric and the
uncertainty-aware Pareto set separately; it does not collapse the vector into
one score. Search exhaustion is reported only when the declared baseline and
optimized candidates are both evaluated and the artifact declares that space
exhaustive. That label is scoped to the declared space, not all mechanisms.
Global minimum remains `not_claimable`; there is no proof checker for the
relevant mechanism space. Evidence ingestion is read-only and records rollback
as not applicable; managed changes continue through the existing operator
accept/reject and rollback verification path.

## Cross-domain proof

Hami's first V2 investigation discovered
`BenchmarkCopyRTPPacketUnpooled` from real source capabilities:

- Domain: memory copy
- Median: 410.7 ns/op
- Median: 172 B/op
- Median: 2 allocs/op

The one-cycle persistent agent then recovered the first benchmark result and
selected `BenchmarkEnqueueRTP` for the next unmeasured domain:

- Domain: queue scheduling
- Median: 8224 ns/op
- Median: 1040 B/op

These are synthetic Go benchmark results. They do not establish a production
packet-forwarding advantage or real-world browser/network behavior.
They are historical ledger values; verifying the ledger chain does not
reproduce the benchmark runs.

## Multi-room SFU observation

`hami-media core observe-sfu` reads authenticated per-room counts from the
browser server's `/stats` endpoint. It accepts only an HTTP URL on a loopback
IP address, reads `HAMI_ADMIN_KEY` from the process environment, and persists
no credential. The event records the capture time, room IDs and occupancy,
per-room RTP ingress/forward payload counters, queue drops/depth, cumulative
mean write and queue-wait times, plus process-wide CPU seconds, heap allocation,
and goroutines:

```sh
HAMI_ADMIN_KEY="$HAMI_ADMIN_KEY" hami-media core observe-sfu \
  -url http://127.0.0.1:8095/stats \
  -store /tmp/hami-core-multiroom/knowledge.jsonl
```

When an SFU observation exists, `core investigate` prioritizes discovered
multi-room runtime benchmarks. Multiple active rooms or observed queue pressure
prefer the stats snapshot benchmark; otherwise the lifecycle benchmark is
preferred. The discovered question includes the observed forwarding/queue
signals. Subsequent questions cite the previous measured `ns/op`, `B/op`, and
`allocs/op` together with the live SFU counters, and use both events as evidence.
Execution remains opt-in and one candidate at a time:

```sh
hami-media core investigate \
  -store /tmp/hami-core-multiroom/knowledge.jsonl \
  -results-dir /tmp/hami-core-multiroom/raw \
  -authorize-local-benchmark
```

These are local room-runtime control-plane microbenchmarks, not active-media
capacity tests. The headless Chrome E2E uses generated camera/microphone sources
but exercises actual WebRTC audio/video transport in two rooms and verifies
that Hami Core observes forwarded traffic in both. The observer's
payload counters exclude network headers; CPU and heap are process-wide; write
and queue-wait values are cumulative means, not latency distributions. It does
not collect RSS, per-room CPU, network throughput, p50/p95/p99 latency, or
sustained-overload/recovery evidence. Therefore it cannot establish a media
capacity or noisy-neighbor bound.

### Initial independent-router noisy-neighbor experiment (historical)

An earlier version of the opt-in `TestMultiroomNoisyNeighborProof` used
independent local Pion routers rather than routers acquired from the production
room manager. It was run three times with:

```sh
HAMI_RUN_MULTIROOM_OVERLOAD=1 go test . \
  -run '^TestMultiroomNoisyNeighborProof$' -count=3 -v
```

Each run compares a two-viewer baseline with concurrent local Pion routers:
the stressed router has one publisher, four viewers, an 80 ms injected delay
for one viewer, and 16-packet queues; the healthy router has one publisher and
two viewers. Each media interval lasts about 2.2 seconds. The stressed router
recorded 139, 125, and 33 queue drops; the healthy router recorded zero drops
in all three runs, received 888–892 packets, and verified cleanup. Healthy-room
write p95 was 121–129 μs at baseline and 103–128 μs during concurrent stress.
No stable p95 increase was observed in this small local sample.

This is not a production room-manager/HTTP signaling test, sustained load test,
or WAN/device measurement. CPU and heap are process-wide; RSS, file descriptors,
network wire throughput, and long-duration recovery were not measured. It does
not establish a capacity limit or prove noisy-neighbor isolation under arbitrary
production loads.

### Room-manager-owned noisy-neighbor follow-up

The harness was changed to acquire both routers from the production room
manager. Its first race-detector run exposed a publication race: stats could
read a track after it was inserted into the router map but before its egress
shard slice was initialized. `registerTrack` now initializes that immutable
slice before publishing the track and starts shard goroutines only after
registration succeeds. The original failing log was preserved separately.

The focused race run and three ordinary repetitions passed:

```sh
HAMI_RUN_MULTIROOM_OVERLOAD=1 go test -race . \
  -run '^TestMultiroomNoisyNeighborProof$' -count=1 -v
HAMI_RUN_MULTIROOM_OVERLOAD=1 go test . \
  -run '^TestMultiroomNoisyNeighborProof$' -count=3 -v
```

In the three room-manager-owned repetitions, the stressed room reached its
16-packet queue limit and dropped 34, 125, and 143 packets. The healthy room
received 888 packets in each run, had zero queue drops, and completed cleanup.
Its forwarding-write p95 values were 131875, 135375, and 132875 ns, versus
baseline values of 123791, 124917, and 111833 ns. These short local runs show
the healthy room remained active while this specific room-local queue
overloaded; they do not establish that unrelated rooms are unaffected under
arbitrary production workloads.

For a longer interval, the opt-in harness accepts
`HAMI_MULTIROOM_OVERLOAD_DURATION` from 2.2 seconds to 5 minutes. A 15-second
setting ran a 15.12-second baseline, 15.12 seconds of concurrent overload, and
then created a new room and forwarded media for another 15.12 seconds:

```sh
HAMI_RUN_MULTIROOM_OVERLOAD=1 HAMI_MULTIROOM_OVERLOAD_DURATION=15s \
  go test . -run '^TestMultiroomNoisyNeighborProof$' -count=1 -v
```

In that trial, the stressed room reached queue depth 16 and dropped 150 packets.
The concurrent healthy room received 6008 packets with zero drops; its write
p95 was 122792 ns. The newly created post-overload room received 6012 packets
with zero drops and a 131458 ns write p95. Process CPU time was 1.31 seconds
for baseline, 1.94 seconds during concurrent load, and 1.48 seconds during
post-overload forwarding. This post-overload phase proves the manager could
create a new room and forward media after this short overload; it does not
measure recovery of the original closed router or establish sustained capacity.

After the shard fix, a fresh headless-Chrome E2E again exchanged real WebRTC
audio and video across two rooms. Hami Core observed 2 rooms, 3 publishers,
6 subscribers, 6 tracks, 6 subscriptions, 1658 ingress packets, 1153 forwarded
packets, and zero queue drops at its observation. Both rooms received audio
and video, including the same publisher ID in each room. This run appended one
observation to a separate ledger copy; the prior 95-event prefix and recovered
74-event source were preserved and the resulting 96-event ledger verified.

The room-manager load tests still wire local Pion peers directly to the
room-owned routers; they do not exercise HTTP signaling or production admission
endpoints. Their media interval is about 2.32 seconds. CPU and heap are
process-wide; RSS, file descriptors, network wire throughput, sustained load,
and recovery after long-duration overload were not measured.

## Safety

The legacy benchmark loop is available only as `core agent -mode benchmark`.
It retains its explicit benchmark authorization, sanitized environment, and
two-minute subprocess timeout. It is not an OS sandbox.

The default `core agent` mode is now source discovery. It is bounded to at most
24 cycles, a configured runtime limit, and a per-experiment AST-interpreter
budget. It does not execute repository functions natively. Neither mode changes
production defaults, exposes a public listener, modifies source, communicates
publicly, spends money, changes firewall configuration, or changes firmware.

Both modes report investigation and persistence errors explicitly. A failed
experiment is retained and is not automatically repeated.

## LiveKit pinned setup

LiveKit v1.13.11 was downloaded at the preregistered URL and verified with
SHA-256 `1e9ee90ca301e1842b2887fc77cb122759756a9c8aeb4334ee91de3325ec43fb`.

The setup is stored under `results/hami-livekit-v1.13.11/`. Execution remains
blocked on this macOS/arm64 host because the pinned preregistered server is
Linux/amd64. No LiveKit server or CLI was started.

## Autonomous Discovery Engine V1

`core discover` adds a source-derived discovery path to the existing Hami Core
ledger. It scans at most 4,096 Go files, 1 MiB per file, and 64 MiB total,
outside hidden, `vendor`, `node_modules`, and `results` directories. It records
hash-pinned package, file, import, type,
interface, function, and direct-call facts. Syntax-derived capability labels
include nested iteration, allocation calls, map types, channel/goroutine use,
and explicit lock operations. Every fact includes provenance, confidence,
capture time, source hash where applicable, and a `REAL`, `TEST`, or `MOCK`
class. The persisted graph is capped at 3,000 entities and 4,000 relations;
truncation is reported in the inventory. Graph records are persisted as small
ledger chunks followed by a hash-linked inventory summary, rather than one
large JSONL event. Each cycle also records the existing host observer's
measurements separately. Competing inferences use
`HYPOTHESIS`; they are not stored as discoveries.

The experiment generator currently recognizes pure functions with one `[]int`
parameter and one `int` result that use a supported, bounded statement subset.
It derives a scaling hypothesis from loop depth and branches, proposes input
sizes and controls, records acceptance/rejection criteria and a resource
budget, and compares interpreter step-count ratios. A supported baseline leads
to a larger confirmation; a rejected or mixed result leads to a different
deterministic input pattern. The follow-up cites the prior result event and
updates hypothesis confidence.

Execution requires `-authorize-safe-experiment`. The runner interprets a
strictly allowlisted Go AST subset in process; it never compiles or invokes the
inspected source. It limits each source file to 1 MiB, input length to 64,
interpreter work to 100,000 steps per input, execution time to 250 ms, and the
agent to 24 cycles. Unsupported functions are reported as source facts but are
not executed. Failed attempts remain in the hash-chained ledger. `core agent`
uses discovery mode by default; pass `-mode benchmark` to select the legacy
benchmark flow.

Example:

```sh
go run ./cmd/hami-core discover \
  -root /path/to/source-tree \
  -store /tmp/hami-discovery/knowledge.jsonl

go run ./cmd/hami-core agent \
  -mode discovery \
  -root /path/to/source-tree \
  -store /tmp/hami-discovery/knowledge.jsonl \
  -count 2 -interval 1s \
  -authorize-safe-experiment
```

The unfamiliar-capability integration test generates a random function
identifier at runtime, discovers its source relationships, forms competing
hypotheses, runs the restricted interpreter only after authorization, measures
its step counts, records a discovery, selects a result-dependent confirmation,
and verifies ledger recovery. An adversarial fixture with an `init` side effect
and filesystem calls is rejected and never executed.

On the current repository, a read-only scan covered 96 Go files and recorded
2,901 entities, 4,000 relations (the configured cap), and 1,360 capabilities.
It reported relation truncation and found no repository function eligible for
the restricted interpreter, so it proposed and ran no repository experiment.
A separate fresh-process run recovered the hash-linked ledger, resolved all
85 referenced graph chunks, and reused the single inventory record.

The random-fixture integration test was run with
`go test ./internal/hamicore -run '^TestCoreAutonomousDiscoveryFindsAndLearnsUnfamiliarCapability$' -count=1 -v`.
Its baseline interpreter steps for input lengths 8/16/32 were 439/1,639/6,343;
the confirmation for 16/32/64 was 1,639/6,343/24,967. The observed adjacent
ratios exceeded 3.7 in both runs, and the second experiment was selected from
the first result after ledger recovery. These are interpreter work counts, not
native execution timings. Raw test output and machine-scan ledgers from this
verification were retained outside the source tree.

Limitations are material: inventory is Go-AST based rather than type-resolved,
dynamic or multi-language analysis; interface, external, and dynamic dispatch
are not resolved to runtime implementations; the experiment subset is
deliberately narrow; and step counts are measurements of Hami's interpreter,
not native runtime performance, memory use, or production behavior. The
mechanism is evidence-grounded discovery within this declared domain, not
general intelligence.

## Blind structural discovery substrate

Each ordinary `core discover` cycle now also persists an `architecture_model`
event. It attempts to connect packet-read and packet-write source operations
through locally resolved method calls and matching channel-field use. Every
node and edge is source-hash-pinned and carries evidence IDs. If a prior
`sfu_observation` exists, the model links its aggregate subscriber and RTP
payload counters without attributing them to individual functions.

For source graphs containing receiver fan-out or queue handoffs, Core emits
structurally different alternatives rather than parameter tweaks. Each is
`HYPOTHESIS`, includes a preserved-media contract and a discriminating
experiment outline, and carries prior-art search queries. The current model
does **not** perform those searches: `prior_art_status` is `not_searched`,
`novelty_status` is `unknown`, and execution is explicitly blocked until
prior-art and experiment review. No alternative is called a discovery.

This is only the first blind-discovery substrate, not the requested
breakthrough. The source graph is syntax/type-declaration based, not compiler
SSA or a runtime trace. Queue-field matching is an inference; aggregate SFU
metrics do not prove a specific path ran or identify its cost. External and
interface dispatch can be missed. Candidate generation is intentionally
hypothesis-only until those gaps, prior art, matched experiments, and
receiver-equivalence criteria are addressed.

## Managed machine operation

`core operate -authorize-managed-loopback` builds and launches one isolated
Hami-media child on an ephemeral `127.0.0.1` port. It drives two local Pion
publishers and viewers across two rooms, checks room-token isolation, measures
receiver-delivered RTP, queue counters, process CPU/RSS/heap/goroutines, process
nice value, and RTP publisher-to-viewer timing, then stops only the child it
owns. The authorization expires within 15 minutes. Managed subscriber controls
are opt-in, bearer-authenticated, loopback-only, and bounded to the active
subscriber's physical queue capacity and a maximum 100 ms controlled writer
delay. The operator does not modify the shared service, firewall, interfaces,
or firmware.

Each operator trial stores a protected forwarding snapshot for every viewer
subscription in both rooms. Track-source reads are labeled separately from
subscriber fanout; queue rejection, eviction, stale disposal, lifecycle
cancellation, original writes, retransmissions, and policy filters have
separate counters. Per-subscriber reconciliation leaves unresolved work visible
until a terminal disposition is recorded. These measurements do not by
themselves establish why any historical sender/receiver discrepancy occurred.

The earlier scheduler intervention remains historical evidence: on the
10-logical-CPU machine, three matched trials at GOMAXPROCS 10 versus 7 delivered
all 720/720 RTP packets in each configuration, with zero queue drops, verified
two-room isolation, and p99 below 1.1 ms. The first cycle measured median
managed-process CPU of 0.111689 s at baseline and 0.102512 s at the candidate
(8.2% lower); median RTP p99 was 0.981 ms and 0.915 ms respectively. A fresh
process later failed to reproduce the 5% CPU threshold, rejected that setting,
and verified its scheduler rollback.

The current action path derives a live per-subscriber queue limit from baseline
receiver p99, the 150 ms ceiling, and the measured physical queue capacity; it
does not select from a fixed candidate list. Three baseline trials used a
controlled 40 ms slow-consumer delay. With a 64-packet physical queue, baseline
receiver p99 was about 514–518 ms and receiver delivery was 144–145 of 240 RTP
packets. Core derived a limit of 18, applied it to the active subscriber, and
read the setting back. Candidate p99 fell to about 365–370 ms, but delivery
fell to 138/240 and remained above the 150 ms limit. Core rejected the action
and verified recovery with the default queue/delay settings: 240/240 packets,
zero queue drops, and p99 below 4 ms.

The trials also exposed an unresolved accounting gap: the SFU reported 242
ingress packets (240 sent plus two track-registration packets), while only
144–145 were forwarded/received in baseline trials; the reported queue-drop
count was one, intentional shedding and write errors were zero, and the slow
subscription remained active. Candidate trials likewise had a much larger
ingress-to-delivery gap than their recorded drop counters explain. This result
is therefore a rejection, not an optimization or proof that the queue limit
alone caused every missing packet. Hami will not repeat the rejected limit
under matching machine/build/load conditions; the next investigation is to
trace this mismatch across ingress, dequeue, writes, and receiver delivery.
Frames are not decoded, and network socket queues and OS scheduling delay are
not measured by this cycle.

The queue-action cycle and subsequent fresh-process non-repeat decision are
stored in the existing `results/hami-core-operator-v1/` artifact set and
hash-linked `knowledge.jsonl` ledger. Verify the ledger with:

```sh
go run ./cmd/hami-core verify \
  -store results/hami-core-operator-v1/knowledge.jsonl
```

This demonstrates a bounded live intervention, automatic rejection, verified
rollback, persistence, and suppression of a repeated harmful action. It does
not meet the breakthrough standard: no repeatable improvement in useful media
delivery was demonstrated, and the unexplained packet-accounting gap must be
resolved first. The workload is local synthetic RTP and does not decode video
frames or operate the shared service. OS scheduling changes, network-interface
control, wireless, GPU, and other physical hardware remain unavailable.

Operator result artifacts now include the same claim distinctions, calculated
from matched healthy baseline/candidate trials. The cost vector reports managed
process CPU, heap allocations, and receiver p99 with median absolute deviation;
the effect gate requires complete RTP delivery, zero queue drops, verified room
isolation, cleanup, and the configured p99 limit. Its boundary explicitly
excludes client-side work, network bytes/airtime, device energy, decoded
quality, kernel, and hardware costs. A rejected candidate remains linked to
the recorded rollback status. The operator tests one bounded derived candidate,
so its search is not exhausted and it cannot claim a global minimum.
