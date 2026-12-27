# Architecture

Status: reconciled 8 Dec 2026 against Hami Media source snapshot `a8d94f5617a21d33fb2284a9f355cd721a1974ce`. This update incorporates the source/test split for room state and admin prototypes; it does not claim additional runtime capabilities. Current `main.go` SHA-256:
`e6d8ce84f60bdf49f0a8fbcfb6af4018fd26a6b0261c08d68708791ba1828d49`.
Independent architecture review remains useful; this is a source inventory,
not a production-readiness assertion.
Independent review (by someone who did not write it) is still owed.

The 9 Dec 2026 CPU-stall evidence below qualifies the test claim only; the
architecture snapshot above remains pinned to its recorded source revision.
The browser-serve metrics authorization and rate-limit integration are
incremental corrections against that snapshot.

The 9 Dec 2026 T02 update adds opt-in bounded publisher/viewer rejoin to the
existing `HamiClient` owner. Reconnect now releases the old server endpoint
before replacement and accepts an explicit application-supplied token
provider for expiry/401 refresh. A test-only Pion UDP-mux wrapper and real
Chromium exercise natural ICE interruption and recovery through the
browser-serving path. The natural UDP recovery, token-refresh, and
server-process restart gates pass at same-host loopback scope; remote recovery
remains unverified.
See `docs/session-log.md` and `docs/known-limitations.md` for evidence and
boundaries.

On 11 Dec 2026, Chrome for Testing 156.0.8078.4 on macOS also passed one
same-host browser run each for terminal/disconnected-grace recovery, server
process restart, and UDP interruption. Publisher/viewer identities, server RTP
flow, decoded video and audio resumption, and cleanup were observed. The
terminal-named run reached aggregate `connectionState=failed` with ICE still
`disconnected`, not ICE `failed`; recovered frames reported 320x180. This
revalidates only the local test path and does not certify remote networking or
720p media. The architecture snapshot above remains pinned and stale relative
to the current checkout.

The 10 Dec 2026 T03 local audit adds tests for public ICE configuration
validation and the generated candidate's advertised address/UDP range. This
does not change the production path: the candidate uses documentation-only
address space on a local socket, and public NAT/TURN delivery remains
unverified. The architecture snapshot above remains pinned to its recorded
source revision.

On 25 December 2026 `serve` gained an opt-in private network mode
(`HAMI_SFU_ICE_PRIVATE_NETWORK`). It changes only which address clients receive
and which local addresses carry media. The listen address, tokens, roles and room
checks are unchanged. Media has been tested through a private address on one
machine, not between two devices.

## What hami-media is

A WebRTC forwarding server that can host multiple isolated rooms in one
long-lived process. Each room has its own router, publisher/viewer maps,
tracks, and subscriptions; process-wide admission limits are shared. No
cloud service is needed. H.264 only; Opus audio on the audio rung.

## Components (all in this repo)

| Component | File | Role |
|---|---|---|
| Proof harness / CLI | `main.go` (18,423 lines) | All run modes (`pair`, `sfu`, `sfu-single`, `sfu-cascade`, `m7h`, `m9h`, `audio-rung1`, `m7h-sfu`, `turn-server`, `mint-token`, `capacity`); flag parsing; host preflight + watchdog; heap budget |
| Router | `main.go` (`sfuRouter`, track registry) | Holds publishers/tracks; fans publisher packets into bounded subscriber queues. Track keys include publisher, track, and RID/layer. |
| Publisher / viewer clients | `main.go` (Pion peer connections) | WebRTC peer connections to the router; SRTP replay protection is ON by default (only the explicit test-only build tag disables it) |
| Frame assembler | `main.go` (`videoFrameAssembler`) | Reassembles RTP packets into frames; completes late frames on retransmit arrival (FIX 31); requires a known start boundary |
| Retransmit / NACK | `main.go` (`rememberPacket`, packet cache, NACK workers) | Caches every layer incl. delta packets in the retransmit window (FIX 31); per-viewer NACK work is bounded and fairly scheduled, with upstream claims committed only after successful RTCP writes |
| Subscriber queues | `main.go` (`sfuSubscription`, `enqueueRTP`) | Each viewer has bounded RTP and NACK work queues and an independent writer worker. Queues share immutable headerless source packets; packets with mutable CSRC/extension state receive pooled header-isolated copies. |
| Adaptive simulcast | `main.go` + `adaptation.go` | For recognized H.264 RIDs, viewer REMB feedback selects among registered source layers. A per-viewer controller applies hysteresis, switches at an IDR boundary, and translates sequence/timestamp spaces and NACK routes. |
| Audio mixer | `main.go` (`startAudioRTPMixer`) | In-process Opus mixing for the audio rung |
| Auth | `auth.go` | HMAC-SHA256 join tokens (room, identity, roles, expiry), with an optional signed publisher allowlist for selective subscriptions; key >= 32 bytes from file (0600) or env; never logged. |
| Room manager | `rooms.go`, `room_runtime.go` | Concurrent room registry, per-room media runtimes, lifecycle leases, and process-wide publisher/subscriber admission. |
| TURN | `turn.go` | Built-in TURN server with time-limited credentials; password file 0600-checked |
| Capacity detector | `capacity.go` + `platform_*.go` | Reads the device (cores, RAM, swap, disk, NICs) and recommends max publishers/viewers from measured anchors, scaled down for weaker machines |
| Metrics | `room_runtime.go`, `serve.go`, `main.go` | Browser `serve` `/metrics` requires `HAMI_ADMIN_KEY`; M7-H inherited `/metrics` and the separate proof/harness `-metrics-listen` endpoint are loopback-only |
| Latency / scoring | `latency.go` | Per-viewer latency stats, strict vs dissolve scoring, 50 ms p99-median stall gate; deterministic policy tests plus host-dependent local CPU-contention timing evidence |
| WHIP handler prototype | `whip_prototype_test.go` | SDP offer/answer handler with track callback; not wired to the live room router or production signaling path |
| Multi-node prototype | `multinode_prototype_test.go` | In-memory node registry, logical room placement/recovery, and in-process worker cascade; no cross-host transport or durable shared state |
| Recording helpers | `recording_prototype_test.go` | Consent, segment bookkeeping, MP4 remux, retention and deletion helpers; not connected to live room output |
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

Adaptive switching compares each viewer's REMB with the rates the layers really
have (`noteBandwidth`); TWCC-based estimation is not wired into this path. A viewer
leaves its layer when the report falls far below that rate, or when packets get lost
while the round trip grows. Loss alone is not a reason below 25 %. If the link is
overloaded, the server stops sending the old layer and its repairs at once, and
continues at the lower layer's next keyframe. If packets are being lost, it asks for
that keyframe 150 ms later (`queueRoomTime`), so that the full queue on the way has room
for it: a keyframe that loses packets can cost three seconds. A low report alone does
not stop the old layer while that layer sends much less than usual and the round trip
stays short: then the publisher's upload is slow. Without trouble, the viewer tries the next
higher layer after 5 seconds, and after a failed try later and later. A layer that
sends nothing while others send is left as well (`leaveSilentLayer`): a browser with a
weak upload stops its higher layers. The switching
and continuity tests use synthetic RTP packets and deterministic writers. They do not
establish browser negotiation, decoded-frame continuity, behavior under physical
packet loss, or a capacity advantage. Those experiments remain gated by the host admission rule.

## Run modes

- **Proof modes** (`pair`, `sfu`, `sfu-single`, `sfu-cascade`,
  `m7h`, `m9h`, `audio-rung1`): one-shot measurements that print a
  JSON result and exit. `sfu-single` is the scale proof; `-sfu-cells`
  shards it across worker subprocesses.
- **Serve mode** (`m7h-sfu`): the long-lived server. Adopts an
  inherited TCP listener on fd 3 (systemd socket activation) and
  reads its bearer token on fd 4. See `docs/systemd-install-17.2.md`.
- **Helpers**: `capacity` (print detected limits),
  `mint-token` (mint a join token), `turn-server` (standalone TURN).

## What is NOT in this architecture (open jobs)

- No production cross-host multi-node data plane or durable shared state; the
  registry/cascade code is an in-memory prototype.
- No live WHIP-to-room ingest; `whip_prototype_test.go` answers SDP but is not connected to
  the room router. RTMP/SRT ingest is absent.
- No live room egress/recording API; the packager is offline file-based and
  recording helpers are not wired to the live media path.
- No supported SDK matrix, webhooks, or wired WebRTC data channel. The
  browser client remains experimental. Public deployment still requires a
  separate TLS boundary and remote-network verification. See
  `docs/known-limitations.md` and `docs/capability-status.md`.


The live room manager (`rooms.go`) owns only room identity, per-room runtime creation, operation leases and drain. Participant/track/metadata helpers, fake session resume and in-memory message bus are test-only in `room_state_helpers_test.go`. The production admin surface (`admin.go`) is limited to room create/list/delete; moderation and webhook simulations are test-only in `admin_test_helpers_test.go`.
