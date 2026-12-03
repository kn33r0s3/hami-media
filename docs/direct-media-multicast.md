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

The current same-host result and raw evidence are in
[`results/hami-direct-media-20261203/cycle-20261203T102832.161916000Z/`](../results/hami-direct-media-20261203/cycle-20261203T102832.161916000Z/).
Ten local receivers recovered and decoded the same stream with no measured
packet loss, duplication, or reordering. The SFU comparison was blocked by
its existing host safety preflight; do not override that guard. The detailed
measurements, including the loopback-counter and physical-airtime limitations,
are recorded in that cycle's `report.md`.
