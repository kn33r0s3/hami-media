# Architecture

Status: reconciled 6 Dec 2026 against local recovery commit `97ce5b7` and
upstream `origin/main` at `601e001`. Current `main.go` has 18,831 lines and
SHA-256 `722063f564326941af7c94a9f588bad6b9676bd9d06d397c803b13aef228b380`.
This is a source inventory, not a production-readiness assertion; a full
independent architecture review is still owed.

## What hami-media is

A WebRTC forwarding server that can host multiple isolated rooms in one
long-lived process. Each room has its own router, publisher/viewer maps,
tracks, and subscriptions; process-wide admission limits are shared. No
cloud service is needed. H.264 only; Opus audio on the audio rung.

## Components (all in this repo)

| Component | File | Role |
|---|---|---|
| Proof harness / CLI | `main.go` (18,831 lines) | All run modes (`pair`, `sfu`, `sfu-single`, `sfu-cascade`, `m7h`, `m9h`, `audio-rung1`, `m7h-sfu`, `turn-server`, `mint-token`, `capacity`); flag parsing; host preflight + watchdog; heap budget |
| Router | `main.go` (`sfuRouter`, track registry) | Holds publishers/tracks; fans publisher packets into bounded subscriber queues. Track keys include publisher, track, and RID/layer. |
| Publisher / viewer clients | `main.go` (Pion peer connections) | WebRTC peer connections to the router; Pion's default SRTP replay protection is enabled. The test accepts an unseen late in-window packet and rejects a duplicate; no replay-disable build-tag files remain. |
| Frame assembler | `main.go` (`videoFrameAssembler`) | Reassembles RTP packets into frames; completes late frames on retransmit arrival (FIX 31); requires a known start boundary |
| Retransmit / NACK | `main.go` (`rememberPacket`, packet cache, NACK workers) | Caches every layer incl. delta packets in the retransmit window (FIX 31); per-viewer NACK work is bounded and fairly scheduled, with upstream claims committed only after successful RTCP writes |
| Subscriber queues | `main.go` (`sfuSubscription`, `enqueueRTP`) | Each viewer has bounded RTP and NACK work queues and an independent writer worker. Queues share immutable headerless source packets; packets with mutable CSRC/extension state receive pooled header-isolated copies. |
| Adaptive simulcast | `main.go` + `adaptation.go` | For recognized H.264 RIDs, viewer REMB feedback selects among registered source layers. A per-viewer controller applies hysteresis, switches at an IDR boundary, and translates sequence/timestamp spaces and NACK routes. |
| Audio mixer | `main.go` (`startAudioRTPMixer`) | In-process Opus mixing for the audio rung |
| Auth | `auth.go`, `admin.go` | HMAC-SHA256 join tokens (room, identity, roles, expiry); key >= 32 bytes from file (0600) or env; bounded process-local hashed revocations for future requests. No revocation persistence or active-peer disconnect. |
| Room manager | `rooms.go`, `room_runtime.go` | Concurrent room registry, per-room media runtimes, lifecycle leases, and process-wide publisher/subscriber admission. |
| Browser signaling / events | `serve.go`, `sfu_mux.go` | Browser-facing signaling, authenticated room APIs, and per-room SSE events; SSE connections are capped at 128 per room and 1,024 per process. |
| TURN | `turn.go` | Built-in TURN server with time-limited credentials; password file 0600-checked |
| Capacity detector | `capacity.go` + `platform_*.go` | Reads the device (cores, RAM, swap, disk, NICs) and recommends max publishers/viewers from measured anchors, scaled down for weaker machines |
| Metrics | `main.go` (`/metrics`) | Prometheus `hami_sfu_rtp_*` metrics; loopback-only endpoint |
| Latency / scoring | `latency.go` | Per-viewer latency stats, strict vs dissolve scoring, stall gate (p99-median > 50 ms, proven vs CPU starvation only) |
| WHIP handler prototype | `whip.go` | SDP offer/answer handler with track callback; not wired to the live room router or production signaling path |
| Multi-node prototype | `multinode.go` | In-memory node registry, logical room placement/recovery, and in-process worker cascade; no cross-host transport or durable shared state |
| Recording helpers | `recording.go` | Consent, segment bookkeeping, MP4 remux, retention and deletion helpers; not connected to live room output |
| Offline HLS/CMAF packager | `cmd/hami-packager/main.go`, `outputs/` | Converts an Annex-B H.264 file to fMP4/HLS artifacts; not live Egress |

## Room isolation and lifecycle

The room manager owns room creation, lookup, and deletion. It reserves IDs
during concurrent creation and prevents an ID from being recreated until the
old runtime has drained and closed. Requests acquire a room lease before
touching its runtime; deletion rejects new operations, waits for active
operations, then closes the room router and clears room-scoped browser state.
The default room is created at startup for compatibility. Browser and M7-H
signaling select a room explicitly or, for older browser clients, use the
token's room claim.

Each room has a distinct SFU router and publisher/viewer state. A signed
token is checked for its room, role, and identity before a room runtime is
selected. Process-wide publisher and subscriber admission counters are
reserved on join and released on leave, failed setup, cleanup, and room
closure. The shared Pion API and configured ICE UDP muxes are transport
resources; media track registries and forwarding queues are not shared
between rooms. Packet forwarding does not take a process-wide room-manager
lock.

The configured room-count ceiling is an operational guard, not a measured
capacity claim. An empty-room runtime smoke test reached 100 rooms, and a
race-detector test exercised concurrent create/join/leave/delete across 64
rooms. A headless-browser check verified concurrent synthetic audio/video in
two isolated rooms. These results do not establish a safe production capacity
or sustained noisy-neighbor behavior; see `docs/known-limitations.md`.

## Data flow (video)

Publisher -> router (one copy per packet into the packet cache) ->
per-viewer bounded queue (shared payload, copied mutable header) ->
per-viewer writer -> viewer peer connection. RTCP feedback flows back
per viewer; NACKs use that viewer's bounded recovery queue and source
sequence routes. REMB can request a rendition change; the worker switches
only at a suitable keyframe and maintains downstream RTP continuity.

Adaptive switching currently uses REMB only; TWCC-based estimation is not
wired into this path. Its switching and continuity tests use synthetic RTP
packets and deterministic writers. They do not establish browser negotiation,
decoded-frame continuity, behavior under physical packet loss, or a capacity
advantage. Those experiments remain gated by the host admission rule.

## Run modes

- **Proof modes** (`pair`, `sfu`, `sfu-single`, `sfu-cascade`,
  `m7h`, `m9h`, `audio-rung1`): one-shot measurements that print a
  JSON result and exit. `sfu-single` is the scale proof; `-sfu-cells`
  shards it across worker subprocesses.
- **Serve mode** (`m7h-sfu`): the long-lived server. Adopts an
  inherited TCP listener on fd 3 (systemd socket activation) and
  reads its bearer token on fd 4. See `docs/systemd-install-17.2.md`.
- **Browser `serve` mode**: accepts SIGINT/SIGTERM, attempts a five-second
  HTTP drain, force-closes connections if the deadline expires, then closes
  room runtimes and ICE muxes. Shutdown and cleanup errors are returned.
- **Helpers**: `capacity` (print detected limits),
  `mint-token` (mint a join token), `turn-server` (standalone TURN).

## What is NOT in this architecture (open jobs)

- No production cross-host multi-node data plane or durable shared state; the
  registry/cascade code is an in-memory prototype.
- No live WHIP-to-room ingest; `whip.go` answers SDP but is not connected to
  the room router. RTMP/SRT ingest is absent.
- No live room egress/recording API; the packager is offline file-based and
  recording helpers are not wired to the live media path.
- No supported SDK matrix, webhooks, or wired WebRTC data channel. Initial
  Go/Node backend packages and an experimental browser package exist; they
  are not a supported SDK commitment. Browser signaling is available through
  `serve`, while M7-H harness routes remain internal.
- Per-endpoint request throttles exist, but there is no general request-rate
  middleware (8.5) or fuzz-target suite (8.6). Public TLS and external
  network behavior have not received independent verification. See
  `docs/known-limitations.md` and `docs/capability-status.md`.
