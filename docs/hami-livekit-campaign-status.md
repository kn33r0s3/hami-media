# Hami-media vs LiveKit: Campaign Status

## Reconstructed baseline

Hami Core V1 and the Hami-media forwarding matrix are implemented on the
current macOS/arm64 checkout.

The Hami-owned evolved Hami-media result is available in
`results/hami-core-v0/`. It is loopback Pion evidence, not a real-world,
second-machine, browser/network result.

## Existing LiveKit evidence

The repository contains:

- LiveKit architecture and forwarder comparison documents.
- A preregistered comparison manifest pinning LiveKit v1.13.11.
- A LiveKit installation guide.
- A comparison script for matched machine-readable results.

These are reference artifacts, not matched local reruns.

## Availability check

No `livekit-server` or `lk` executable was initially found.

The pinned Linux/amd64 LiveKit v1.13.11 server tarball was now downloaded and
verified by Hami Core setup code at SHA-256
`1e9ee90ca301e1842b2887fc77cb122759756a9c8aeb4334ee91de3325ec43fb`.
It is stored under `results/hami-livekit-v1.13.11/` and was not started.
No pinned `lk` CLI setup is available in the existing preregistration.

## Exact campaign status

`BLOCKED` for a real Hami-media/LiveKit capacity comparison:

- LiveKit server is not installed locally.
- `lk perf load-test` is unavailable.
- A separate browser/load-generator host is not available.
- No non-loopback physical-device browser was verified.
- The machine is a macOS/arm64 host, while the preregistered LiveKit Linux
  baseline uses a separately matched host shape.

## Safe next step

Before escalation:

1. Install or authorize the pinned LiveKit v1.13.11 server and `lk` client.
2. Provision a separate load/browser host or explicitly declare why it is
   unavailable.
3. Verify a real Hami-media browser client on loopback or a private network.
4. Freeze the codec, bitrate, keyframe, duration, and measurement definitions.
5. Run identical workloads separately on both servers.
6. Only then create a matched capacity curve.

No superiority claim is made from source inspection or local loopback tests.
