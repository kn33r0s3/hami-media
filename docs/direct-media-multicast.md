# Direct-media multicast experiment

Hami Core has an opt-in, local-link H.264/RTP multicast experiment. The
publisher uses Hami's existing H.264 sample reader and Pion sample-track
packetizer, then sends each RTP datagram once to the explicitly selected
IPv4 multicast group and interface. The receiver joins that group, rebuilds
Annex-B H.264, and records packet sequencing, stream hashes, and receiver-side
FFmpeg decode evidence.

The mode is isolated from normal SFU routing. It requires the explicit
`--authorize-local-multicast` flag, an interface, an administratively scoped
239/8 group, and TTL 1. It does not configure production routing, use
unicast fallback, or claim to control Wi-Fi airtime. Use a disposable,
authorized source and preserve the generated results directory.

The standalone `direct-media-publish` and `direct-media-receive` workers also
support an explicit `--transport unicast` mode for the planned physical-AP
comparison. Both modes use the same encoded H.264 source, frame reader, Pion
sample-track packetizer, and duration-based RTP timestamp clock. Unicast
publishing accepts up to ten explicit private, loopback, or link-local IPv4
`--destination IP:port` values; it sends each serialized RTP datagram once to
each listed receiver. It rejects hostnames and public IPv4 destinations.
`packets` counts source RTP packets, `egress_packets` counts destination
copies accepted as complete UDP socket writes, and `datagram_bytes` counts the
bytes reported by all destination socket writes. `packet_records[].datagram_bytes`
remains the size of one source RTP datagram. A partial fan-out is retained in
the JSON result with `transmission_errors`; the command still exits nonzero.
These counters describe sender socket writes, not AP airtime or successful
over-the-air delivery.

This worker mode is only a comparison harness. The managed `core direct-media`
experiment remains the existing same-host multicast run; it does not yet
orchestrate a cross-host AP trial. No physical Wi-Fi test has been run or
authorized by this change.

When Pion calls the writer with an already serialized RTP datagram, the worker
parses it for packet-record metadata and sends those original bytes instead of
marshalling the parsed packet a second time. `WriteRTP` still serializes its
header and payload. The byte-preserving path has exact-datagram unit coverage;
no performance gain has been measured, and this experiment is not the
production WebRTC SFU forwarding path.

The root `hami-media` executable and standalone `hami-core` use the same
`internal/hamicore` worker-command registry and implementations. Before
admission, Core probes `direct-media-contract` and invokes
`direct-media-receive --self-test`; the latter returns readiness without
opening a socket. Core records the executable hash and contract, and the
actual trial waits for receiver readiness before launching the publisher.
`--media-executable` remains an optional override; the default is the running
executable.

A single retry may be selected only when the latest incomplete cycle's
preserved files prove the exact unsupported receiver-command failure and show
that no media or SFU work began. Core records the evidence hashes and still
requires fresh repeated admission; other incomplete cycles remain blocked.

Example:

```sh
hami-media core direct-media \
  --authorize-local-multicast \
  --authorize-bounded-local-experiment \
  --source ./source.h264 \
  --frame-rate 5 \
  --interface lo0 \
  --group 239.255.42.99 \
  --ttl 1 \
  --port 0
```

The command runs receiver counts 1, 2, 5, and 10; saves the source copy,
publisher packet records, per-receiver packet records and reconstructed
streams, decode comparisons, interface counters, process resource use, and
cycle summary under a unique `results/` directory; and appends trial, cycle,
and next-investigation events to the existing Core ledger. Every subprocess
is owned by the experiment and stopped before the cycle returns.

The separately authorized bounded-local policy is stricter: it runs exactly
one receiver with at most 180 source frames and does not change the protected
production admission gate.

## Physical Wi-Fi comparison protocol (prepared, not run)

Do not run this protocol until dated owner approval for job 7.10 is recorded in
[`approval-register.md`](approval-register.md) and the approved sender,
receivers, and access point are available. No external spending, mobile-data
use, or real-phone testing is authorized by the presence of these commands;
real-phone/mobile-data testing also requires approval for job 7.9.
The existing same-host multicast result is not physical-network evidence.

Before the test, choose one encoded H.264 input, preserve it unchanged on the
sender, and record its SHA-256, byte size, frame rate, duration, and average
encoded bitrate. Use the same source, frame rate, and receiver device set for
both transports at each receiver count; keep the AP/channel, receiver
positions, and playback/decode conditions fixed. Record AP model/firmware,
band/channel/channel width, multicast-to-unicast conversion and IGMP-snooping
settings, and the AP telemetry source. Do not infer radio measurements from
Hami or host interface byte counters.

Run both transports at each receiver count in a controlled order with at least
three repeats per arm:

| Receivers | Unicast arm | Multicast arm |
|---:|---|---|
| 1 | Unicast | Multicast |
| 2 | Unicast | Multicast |
| 5 | Unicast | Multicast |
| 10 | Unicast | Multicast |

Use the same receiver command shape for either arm, changing only the
transport-specific options:

```sh
# On each receiver; save stdout as a JSONL evidence file and stop with SIGINT
# after the sender finishes.
hami-media direct-media-receive \
  --transport unicast --interface en0 --port 50000 \
  --receiver-id receiver-01 --recovered ./receiver-01.h264 \
  > ./receiver-01-unicast.jsonl

# Unicast sender: provide one destination per receiver, all on the same port.
# Repeat --destination for each receiver in the arm (up to 10).
hami-media direct-media-publish \
  --transport unicast --source ./source.h264 --frame-rate 30 \
  --interface en0 \
  --destination 192.168.1.20:50000 --destination 192.168.1.21:50000

# Multicast receivers use the same worker with --transport multicast,
# --group 239.255.42.99, and --port 50000. The publisher uses the same flags
# plus --ttl 1; each receiver joins that group.
```

For each trial, preserve sender and receiver JSONL output, recovered streams,
source and reconstructed-stream hashes, and contemporaneous AP exports. Collect
actual AP airtime, multicast PHY rate, channel utilization, retries, and loss
where exposed. Record every receiver's signal conditions (RSSI/SNR if
available), decode completeness, host-side packet loss, startup/playback
latency, and sender/receiver CPU. Record repair traffic explicitly; this
baseline has no FEC or repair. Mark unavailable measurements `NOT AVAILABLE`
rather than substituting a host counter. Use FFmpeg or another pinned decoder
to verify reconstructed H.264; this is not browser playback validation.

Worker timestamps are local to each process and wall clocks across machines
are not synchronized by this harness. Do not calculate one-way latency from
sender/receiver timestamps unless clock synchronization and its error bound are
measured. Use synchronized clocks or an independent measurement method for
cross-host latency and startup timing.

The comparison is incomplete unless all arms have matching source hashes and
frame counts and the AP/receiver evidence is preserved. FEC, NACK suppression,
and selective HTTP repair are deliberately out of scope until this baseline
is measured. No test run or physical-airtime advantage is claimed here.

The current same-host result and raw evidence are in
[`results/hami-direct-media-20261203/cycle-20261203T102832.161916000Z/`](../results/hami-direct-media-20261203/cycle-20261203T102832.161916000Z/).
Ten local receivers recovered and decoded the same stream with no measured
packet loss, duplication, or reordering. The SFU comparison was blocked by
its existing host safety preflight; do not override that guard. The detailed
measurements, including the loopback-counter and physical-airtime limitations,
are recorded in that cycle's `report.md`.
