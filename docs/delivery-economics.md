# Delivery economics and network evidence

## What is measured

`hami-media core observe-delivery` samples the existing Hami `/stats` API and
the host's read-only network/resource counters. It runs outside the RTP packet
path and appends `delivery_observation` evidence plus a linked
`delivery_observation_model` event to Core's hash-chained knowledge ledger.
Both events retain `REAL` evidence classification; unit fixtures are not
persisted by the command.

The command accepts only an HTTP `/stats` URL whose host is a loopback IP,
disallows redirects and URL credentials, and requires `HAMI_ADMIN_KEY` with at
least 32 bytes. The secret is sent in an Authorization bearer header and is
not written to output or the ledger. The aggregate stats endpoint currently
exposes some totals without authentication; Core still authenticates so the
per-room data is present and the observation is consistently authorized.

```sh
HAMI_ADMIN_KEY="$HAMI_ADMIN_KEY" hami-media core observe-delivery \
  -url http://127.0.0.1:8095/stats \
  -interval 5s \
  -count 12 \
  -store results/hami-core-v0/knowledge.jsonl
```

`-interval` accepts 1 second through 10 minutes. `-count 0` observes until an
interrupt; the first sample is a cumulative-counter baseline, so interval
rates and deltas are unavailable until the next sample. The report uses actual
counter timestamps, not the requested delay, as each rate denominator.

## Definitions and limitations

| Output | Meaning |
|---|---|
| `rtp_ingress_payload_bytes` | Bytes counted from incoming RTP payloads by Hami's router. |
| `rtp_forwarded_payload_bytes` | Bytes counted from RTP payloads successfully forwarded by Hami's router. This can exceed ingress when one source is delivered to multiple subscribers. |
| `ingress_payload_bytes_per_second` | Ingress-payload counter delta divided by the actual SFU sample interval. |
| `forwarded_payload_bytes_per_second` | Forwarded-payload counter delta divided by the actual SFU sample interval. |
| `forwarded_to_ingress_amplification` | Forwarded-payload delta divided by ingress-payload delta; unavailable for a zero or invalid denominator. |
| `forwarded_payload_bytes_per_second_per_active_subscriber` | Aggregate forwarded rate divided by the observed positive subscriber count. It is an equal-share average, not a per-viewer measurement. |
| `forwarded_payload_bytes_per_second_per_active_publisher` | Aggregate forwarded rate divided by the observed positive publisher count. |
| `network_*_bytes` and per-interface rates | OS link/interface byte counters. These are host-wide, not Hami-only. Interface names and hardware addresses are omitted; short-lived ordinal IDs can change when interfaces are added, removed, or recreated. |
| `host_transmit_to_forwarded_payload_ratio` | Numerically compares host TX rate with SFU forwarded payload rate only when sample intervals align. It is not a Hami-only traffic ratio and must not be interpreted as protocol overhead or physical replication. |

RTP payload counters exclude the RTP header, extensions, UDP/IP, DTLS/SRTP,
Ethernet/Wi-Fi framing, and retransmission traffic. The authenticated
`/stats` contract additionally exposes a nested `receiver_feedback` object:
the count of adaptive subscriptions eligible for feedback, fresh matching
ReceiverReport count, fresh valid RTT count, a 30-second freshness window,
nearest-rank RTT p50/p95, and RTCP fraction-lost p50/p95/max. It contains no
viewer IDs, SSRCs, or packet sequence numbers. One subscription is usually a
viewer-to-track relation; a multi-track viewer can contribute multiple
samples. These are latest fresh control-feedback snapshots, not unique-viewer
goodput or playout-quality measurements. The unauthenticated `/stats`
response omits this nested object. Packet-loss counts, retransmission counts,
per-track counters, and server RSS remain unavailable and are reported as
unavailable rather than zero. Host link counters include unrelated
applications. They cannot establish AP airtime, multicast replication, WAN
bytes, or per-stream costs.

Counter decreases, missing metrics, invalid intervals, interface-set changes,
and arithmetic overflow make affected deltas unavailable. Host and SFU rates
use their own observation timestamps; the cross-scope comparison is marked
unaligned when interval durations differ by more than the stated tolerance.
The host/SFU difference is not labelled “overhead,” because the two sources
have different scopes and byte layers.

## Repeatable local viewer sweep

The new orchestration entry point reuses `scripts/load-test.py` and the existing
SFU safety checks. It builds once, collects a fresh Core host preflight, stops
before media if the existing admission gate does not pass, then runs the
configured increasing viewer tiers and a final one-viewer recheck. Every run
gets a new directory; existing evidence is never overwritten.

```sh
python3 scripts/delivery-economics.py \
  --video ./test.h264 \
  --frame-rate 30 \
  --publishers 1 \
  --viewers 1,2,4,8 \
  --duration 10s \
  --interval 5s \
  --out results/delivery-economics/run-example-01
```

For an evidence-only admission check that requires no video input and never
starts a media process:

```sh
python3 scripts/delivery-economics.py \
  --preflight-only \
  --out results/delivery-economics/preflight-example-01
```

This writes `report.json`, the raw Core host observation, and its ledger. A
blocked admission exits with status 3; a passing preflight is reported as
`preflight_passed_no_load`, not as a completed media experiment.

Use the raw H.264 file's actual frame rate. The generated `report.json`
records commit/build/input hashes, host OS and architecture, preflight
observations, phase commands and references to each raw `run.json` and
`result.json`. The result includes router ingress/forwarded packets and
payload bytes when local counters are available, per-viewer received packet
and byte counters, NACK/retransmission feedback, queue/drop counters, measured
latency where enabled, process CPU/RSS, host preflight data, and cleanup
status. It does not directly measure physical packet loss. These are `TEST`
evidence from local simulated peers, not physical-device or Internet
measurements.

Each viewer tier is a separate process, not a single server with viewers
incrementally attached. The post-load one-viewer trial is a fresh-process
recheck after cleanup, not same-process recovery while viewers disconnect.
Host preflight samples are host-wide; loopback trials do not measure Wi-Fi or
WAN egress. The sweep does not install or launch LiveKit. Large steps still
require `--yes` and remain subject to the runner's hard caps and the SFU's
existing safety gate.

## Distribution assessment

This ranks evidence-backed next measurements, not new architectures. No
speculative transport is implemented here.

| Rank / path | Bytes or work avoided; where work moves | Ordinary Internet, latency and reliability | Security/access control | Physical proof needed |
|---|---|---|---|---|
| 1. Existing selective subscription and simulcast/layer selection | Can avoid forwarding unrequested tracks/layers to a viewer; RTP selection and per-viewer packet delivery remain at Hami. | Works over ordinary WebRTC paths. Layer changes can wait for a keyframe; loss/recovery still matter. | Existing room authorization and subscription identity remain the boundary. | Capture negotiated encodings, incoming RID streams, router selections, per-viewer received bytes/frames, and a matched all-high baseline on real devices. |
| 2. Regional/edge SFU relay | Can replace many origin-to-viewer copies with one origin-to-edge stream per rendition; replication and per-viewer queues move to the edge. | Internet-compatible. Adds an edge hop; improves viewer distance only if the edge is closer. Edge failure or congestion needs failover and repair. | Requires authenticated inter-node transport, room isolation, and token propagation/expiry. | Matched origin/edge/viewer test with bytes at every interface, per-process CPU/RSS, p95/p99 latency, loss, repair, and failover. |
| 3. LAN multicast / AP replication | A sender can emit one multicast datagram rather than one application send per receiver. Replication may move to the AP/switch; some APs convert multicast to per-station unicast, so radio transmissions may not fall. | Not routable across ordinary public Internet by default. Local latency can be low, but multicast loss and lack of per-viewer repair can harm continuity. | Group membership is not user authorization; media needs encryption, key distribution, receiver admission, and revocation. | Multiple authorized physical stations on a known AP; AP airtime and multicast/unicast counters, receiver decode/loss, and server interface/process metrics. Loopback is insufficient. |
| 4. Application-layer peer distribution tree | Can move duplicate sends and some queues from the server to parent peers; each peer becomes an upstream sender. | Possible through ordinary Internet with NAT traversal/relay fallbacks, but adds hops, variable upload capacity, churn, and tail latency. | End-to-end encryption, authenticated membership, abuse controls, and key revocation are required; peer IP exposure is a privacy risk. | Real devices on distinct networks; measure server/peer bytes, relay use, topology churn, p99 latency, loss repair, and playback continuity against SFU. |
| 5. Cache-assisted media distribution | Can reduce repeated origin reads for immutable or segmented content; it does not eliminate per-viewer delivery of unique live RTP. Cache/CDN carries the bytes. | Strong fit for VOD/DVR or chunked low-latency protocols; ordinary WebRTC SRTP is opaque and not safely shared as cacheable media. Chunking adds latency and buffering. | Cache keys must not cross authorization boundaries; encrypted content and expiry/revocation need design. | Same encoded segments and clients through origin/CDN, measuring origin egress, CDN egress, cache hit ratio, startup/segment latency, and decode continuity. |
| 6. Network IP multicast | Moves replication from the application server to multicast-capable routers. | Usually unavailable across consumer Internet paths and administrative domains; routing/operator provisioning is required. Loss and membership behavior are network-dependent. | Network membership is not content authorization; encryption and key management remain necessary. | Operator-confirmed multicast path with router counters and multiple receivers, measuring end-to-end repair and the same workload over unicast. |
| 7. 5G Multicast/Broadcast Services | Potentially sends one stream from the operator network to many subscribers; replication moves into the mobile operator network. | Only on supported operator, spectrum, handset, and service footprints; handover and coverage are material. | Subscriber entitlements, operator integration, encryption/key rotation, and revocation are required. | An operator-provisioned service and supported handsets, with RAN/operator transmission counters, device decode, mobility, loss, and unicast baseline. |
| 8. Satellite/broadcast-assisted delivery | Can broadcast common content once over a wide footprint; receivers or local gateways distribute onward. | Useful for one-to-many scheduled or regional content, not arbitrary interactive WebRTC. Propagation and return-path asymmetry constrain latency and repair. | Broadcast encryption and entitlement revocation are mandatory; the return channel remains separate. | A real provider/transponder or service with receiver hardware, measured broadcast bytes, return-path repair, decode continuity, and a matched unicast baseline. |

The strongest supported near-term opportunity is to instrument and prove the
existing selective forwarding path, then test edge replication if origin
egress is the measured bottleneck. Prior same-host multicast evidence
demonstrates local socket fanout and receiver decode only; the captured
interface was loopback, and the matched SFU trial was blocked by the safety
gate. It does not establish Wi-Fi airtime or network-level savings.

## LiveKit OSS comparison

| Measure | Hami-media in this milestone | LiveKit OSS |
|---|---|---|
| Matched hardware, media, viewers, and duration | Not run; current host fails the existing used-swap gate. | Not run. |
| Server CPU/RSS per successful viewer | No comparable new result. Existing local harness reports process usage, but this milestone did not execute it. | Unknown for this matched workload. |
| Ingress/egress and payload bytes | Capability now reports Hami router payload counters and host-wide interface counters with explicit scope. No live measurement was taken. | Unknown; no equivalent telemetry was captured. |
| Per-viewer quality, latency, loss, recovery | No new experiment; local harness evidence remains distinct from production/network evidence. | Unknown under matched conditions. |
| Maximum stable viewer count | Not measured here; no capacity claim. | Not measured here. |
| Cost per successfully delivered viewer | Unknown; requires a defined deployment, egress price, and successful-delivery denominator. | Unknown for the same deployment basis. |

The existing LiveKit preregistration pins v1.13.11 and specifies a separate
load generator, 720p30 media, repeated viewer tiers, and receiver latency/frame
gates. Published upstream numbers and older Hami results are not substitutes
for a matched run. No claim that Hami beats LiveKit is supported.

## Remaining physical experiments

1. Re-run only after fresh host admission passes; start with 1 publisher and 1
   viewer, then increase tiers while keeping the same server process and
   recording `observe-delivery` samples.
2. Verify browser negotiation, actual incoming simulcast RIDs, per-viewer
   layer selection, successful forwarded bytes, receiver decoded frames, NACK
   recovery, and switching continuity.
3. Repeat with an authorized second device on a distinct physical network;
   preserve real interface/receiver counters and measure latency and loss.
4. On an authorized managed AP, obtain AP multicast-to-unicast and airtime
   telemetry before claiming radio savings.
5. Run the preregistered matched Hami/LiveKit OSS test on the same Linux host
   and separate load generator; report failed and incomplete runs as such.


## Receiver feedback and adaptive-subscription coverage

The nested `receiver_feedback` object is computed only in the stats/control
plane. It iterates active router subscriptions and counts only subscriptions
with an adaptive rendition controller as eligible. A matching ReceiverReport
is fresh for at most 30 seconds. RTCP fraction-lost is stored as the latest
8-bit report value divided by 255; this is an interval fraction, not a count
of packets lost. RTT samples are included only after a valid Sender-Report /
ReceiverReport RTT calculation and only while their timestamp is fresh.

Percentiles use nearest rank: `rank = ceil(p * n)`, with p50 and p95
calculated over the combined raw sample set across all active rooms. Room
percentiles are never averaged together. A zero loss fraction or zero RTT is
a real measurement. Missing fields, no eligible adaptive subscriptions, or
no fresh samples remain unavailable rather than being coerced to zero.

The added Core metrics are:
- `receiver_feedback_eligible_subscription_count`
- `receiver_report_fresh_subscription_count`
- `receiver_rtt_fresh_subscription_count`
- `receiver_report_coverage_fraction`
- `receiver_rtt_p50_ms` and `receiver_rtt_p95_ms`
- `receiver_loss_p50_fraction`, `receiver_loss_p95_fraction`, and `receiver_loss_max_fraction`

These summaries improve feedback visibility but do not yet provide the unique
viewer goodput, baseline queue-delay trend, cross-track attribution, decoded
frame quality, or playout deadlines needed to estimate sustainable per-viewer
bandwidth or optimise quality per bit.
