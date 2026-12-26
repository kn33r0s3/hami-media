## 5. Control plane — HTTP, authentication, signaling, browser state

```mermaid
flowchart LR
  BROWSER[Browser: sdk/web/hami.js] --> HTTP[serve.go: runServeMode + browser mux]
  HTTP --> CORS[CORS / method / request-size / input checks]
  CORS --> TOKEN[auth.go: verify room + subject + role + expiry]
  TOKEN --> RATE[limits.go: join/signaling policy]
  RATE --> LEASE[room_runtime.go: acquire room lease]
  LEASE --> ROUTES{route}
  ROUTES --> PUB[serveHandlePublisher]
  ROUTES --> VIEW[serveHandleViewer]
  ROUTES --> PLEAVE[serveHandlePublisherLeave / viewerLeave]
  ROUTES --> MEMBERS[room members / SSE / chat]
  ROUTES --> MINT[loopback + same-origin browser-token mint]
  ROUTES --> PEER[peer_signal.go: offer/answer rendezvous]
  PUB --> PC[Pion PeerConnection + publisher registration]
  VIEW --> VPC[Pion PeerConnection + viewer registration/subscription]
  PEER --> SSE[SSE broker queues: recipient-only signal delivery]
  MEMBERS --> SSE
  PC --> ROUTER[sfuRouter]
  VPC --> ROUTER
  ADMINCLIENT[Admin client] --> ADMIN[admin.go: admin authentication + room handlers]
  ADMIN --> ROOMMGR[roomManager + room state]
  ADMIN --> ADMINROUTES[room create / list / delete]
  ADMINTEST[admin_test_helpers_test.go: test-only moderation + webhook model]
```

### HTTP/service subdomains

- **Browser service (`serve.go`):** owns the standalone listener, embedded static assets (the files directly in `examples/` and `sdk/web/`, by extension; no subfolders), browser token minting (loopback/same-origin restriction), publisher/viewer endpoints, leave endpoints, room member lists, SSE events, chat and browser stats/control endpoints. Publisher and viewer paths also register `watchServePeerLifecycle` so terminal peer states release the exact server-side endpoint.
- **M7-H server (`main.go`, `sfu_mux.go`):** separate internal proof/server contract. It handles publisher/viewer peer setup, readiness/health, stats/receive-stats, test fault injection (when explicitly allowed), profiles, cleanup/shutdown and Prometheus metrics; its listener/token lifecycle is distinct from the browser service contract.
- **Admin (`admin.go`):** authenticated room create/list/delete only through `roomManagementOnly()`. Participant controls and webhooks are test-only and are not mounted by the live server.
- **Peer rendezvous (`peer_signal.go`):** validates bounded offer/answer payloads, verifies sender claims, applies rate limits before room acquisition, enforces target room presence, then delivers an SSE event to the target participant. Offers require publish or relay permission; answers require subscribe permission. The sender identity is derived from the signed token, not trusted from the JSON body. It does not relay the subsequent media packets.
- **Browser join/signaling limits (`limits.go`, `serve.go`, `peer_signal.go`):** browser publisher/viewer joins are limited to 10/minute per TCP peer IP and 5/minute per signed token subject; peer signaling is limited to 60/minute per TCP peer IP and 30/minute per signed token subject. The verified token and client IP are checked before acquiring a room runtime. `X-Forwarded-For` is not trusted.
- **Metrics auth (`serve.go`, `admin.go`):** browser `serve` `/metrics` requires the existing `HAMI_ADMIN_KEY` bearer guard and fails closed when admin auth is unavailable. The M7-H inherited `/metrics` route is loopback-only and not Bearer-protected; the separate proof/harness `-metrics-listen` endpoint is also loopback-only.
- **SSE broker (`serve.go`):** bounded per-client channels; broadcast drops when a client queue is full; peer signalling targets one currently subscribed recipient. Unsubscribe/room close must be synchronized with channel sends to avoid sends on closed channels.
- **Browser PeerConnection lifecycle (`serve.go`):** `watchServePeerLifecycle` treats New/Connecting/Connected as live; starts a 15-second grace timer for Disconnected; cancels it if connectivity returns; and cleans immediately for Failed/Closed. `cleanupServePublisherPeer` and `cleanupServeViewerPeer` verify exact peer identity before removing registrations, room presence, subscriptions, and process-wide admission. `sync.Once` prevents duplicate cleanup. `TestServePublisherPeerCloseReleasesPublisherAndRoomPresence` and `TestServeViewerPeerCloseReleasesSubscriptionAndAdmission` exercise local Pion peer closure; they do not establish remote-network failure detection or browser-client reconnection.
- **Room registry (`rooms.go`):** process-wide room IDs, lazy per-room runtime creation, operation leases and room draining. It no longer carries participant, track, subscriber, metadata or profile maps. `room_state_helpers_test.go` contains a separate test-only domain model, fake resume store and in-memory message bus; those are not live room state, reconnect, or Pion DataChannel.

### Auth and request gates

```mermaid
flowchart TD
  REQ[HTTP / signaling / admin request] --> PARSE[bounded parse + shape validation]
  PARSE --> TOKEN{signed credential?}
  TOKEN -->|browser / SFU HMAC token| VERIFY[HMAC-SHA256 + expiry + room + identity + role]
  TOKEN -->|admin| ADMINKEY[admin key verification]
  TOKEN -->|not needed for local helper| LOCAL[loopback / local-only gate]
  VERIFY --> RATE[route-specific rate / count / size limits]
  RATE --> SCOPE{role and room allow operation?}
  ADMINKEY --> SCOPE
  LOCAL --> SCOPE
  SCOPE -->|yes| LEASE[acquire room/runtime lease]
  SCOPE -->|no| DENY[fail closed]
  LEASE --> HANDLER[endpoint / room operation]
```

`auth.go` contains separate token claims/minting/verifying paths for browser and SFU tokens, with roles including `publish`, `subscribe`, and `relay`. A token's room, subject, expiry and allowed role are checked before a protected room operation. Browser tokens can carry short-lived TURN REST credentials; secrets are sourced from protected files/environment and must not be logged. `limits.go` bounds SDP, candidates, tracks, rooms and join/signaling rates; browser `serve` wires these rate policies before room acquisition. `security.go` contains secret-file and signaling-TLS helpers; its presence does not mean the browser `serve` listener itself terminates TLS.

## 6. Live media plane — current RTP forwarding graph

This is the central SFU architecture in the current code. It is concurrent: each publisher track has an ingress read loop; each subscription has independently bounded RTP and feedback work; each viewer's writer/recovery work can proceed without using another viewer's queue as its queue.

```mermaid
flowchart TB
  subgraph PUBSIDE[Publisher side]
    PCIN[Publisher Pion PeerConnection]
    RTPIN[TrackRemote.ReadRTP loop]
    PCIN --> RTPIN
  end

  subgraph ROUTE[Room-local sfuRouter]
    TRACK[registered sfuPublishedTrack / track key]
    CLASS[packet/frame layer classification]
    CACHE[per-track retransmission packet cache]
    SNAP[versioned subscriber snapshot]
    FANOUT[enqueue to each eligible subscription]
    TRACK --> RTPIN
    RTPIN --> CLASS
    CLASS --> CACHE
    CLASS --> SNAP
    SNAP --> FANOUT
  end

  subgraph SUBS[Independent viewer subscriptions]
    Q1[viewer A bounded RTP queue]
    Q2[viewer B bounded RTP queue]
    QN[viewer N bounded RTP queue]
    W1[viewer A writer worker]
    W2[viewer B writer worker]
    WN[viewer N writer worker]
    Q1 --> W1
    Q2 --> W2
    QN --> WN
  end
  FANOUT --> Q1
  FANOUT --> Q2
  FANOUT --> QN
  W1 --> OUTA[Pion TrackLocal writer / SRTP / UDP to viewer A]
  W2 --> OUTB[Pion TrackLocal writer / SRTP / UDP to viewer B]
  WN --> OUTN[Pion TrackLocal writer / SRTP / UDP to viewer N]
```

### Current ingress/fan-out details

1. The publisher PeerConnection yields a Pion `TrackRemote`; the forwarding loop reads RTP packets.
2. The router identifies the publisher/track/RID key and classifies packet layers/frame significance where configured.
3. Source packets enter the per-track retransmission cache. The cache has a bounded ring plus receipt-time ordering/expiry; registered tracks keep `sfuPacketHistoryWindow` (2 s, never less than the retransmit window) and the ring (`sfuPacketCachePackets`, 1,024) is a hard packet-count ceiling. This shared cache is the only retransmission history in serve mode: `newServeSFUAPI` omits Pion's NACK responder, which copied 1,024 packets per viewer. Viewer connections use a second API without the interceptors for received media (`newServeAPI(settings, false)`, set by `setServeAPIs`).
4. `forwardTrack` uses a versioned subscriber snapshot. It rebuilds the snapshot when subscription membership version changes rather than walking a mutable router membership map on every RTP packet.
5. It enqueues packet references/copies to independent subscriptions. Headerless immutable source packet data can share payload storage; mutable RTP header state receives an isolated copy before a writer mutates it.
6. Per-subscription queues are bounded (current default RTP queue size 64). Queue-pressure policy prefers dropping delta RTP before protected keyframe material/older fallback. A slow viewer can be stepped down and eventually removed/stopped rather than making all healthy viewers wait behind one shared FIFO.
7. A subscription worker dequeues packets, checks age/keyframe-recovery state and writes through its Pion local-track writer. Each viewer has its own queue/writer lifecycle.
8. In `serve`, a new H.264 viewer does not wait for live packets. Its `nackWorker` waits for the connection (`waitForConnection`), then `startFromHistory` finds the newest complete keyframe in the shared history (`keyframeCursor`), and sends everything after it (`packetAfter`, `startTimestamp`). A viewer that is less than 150 ms behind catches up at 1.25 times real time. A viewer that is further behind gets the video in real time, because its connection may have no room for more, and jumps to the next keyframe (`skipTo` keeps its sequence numbers continuous). It asks for that keyframe after one second. Then the queue takes over. If there is no keyframe within 2 seconds, or the viewer is too slow, it continues with live packets and asks for a keyframe. `requestWantedKeyframe` merges the keyframe requests of all viewers of a track.
9. A publisher may ask which of its video nobody needs (`/rooms/{room}/events?demand=1`, SDK option `pauseUnwatched`). `sfuRouter.neededVideo` derives the answer from the live subscriptions, `demandGate` waits 5 seconds before a pause, and `demandFeed.next` writes `publisher-demand` events into that publisher's own event stream. `subscribe` and a change of a viewer's target layer call `noteDemand`, which ends a pause at once. A pause expires after 15 seconds unless the server repeats it.
10. Successful original media writes update the router's forwarding metric path. The current counter semantics are not yet identical to LiveKit's primary+RTX telemetry; see §11.

### Lock/atomic ownership visible in the current source

| Resource | Current owner / synchronization | Implication |
|---|---|---|
| Router tracks, publisher/viewer membership, snapshot version | `sfuRouter` mutexes and track/route state | Membership changes are synchronized; hot-path packet traversal should use the cached snapshot. |
| Subscription active/writer state | subscription mutex; `sfuSubscription.writeRTP` takes an `RLock` before writing | There is a per-write lifecycle/active-state lock on the current path. |
| Subscription RTP queue | per-subscription queue lock/state | The queue is bounded and private to a viewer; drops are counted and keyframe recovery can be triggered. |
| Packet cache and receipt-time index | per-track `packetMu` and bounded ring/map state | Every cache insert/eviction coordinates the track retransmit cache. |
| NACK queue/budget | per-subscription feedback queue + process-wide bounded NACK budget | NACK work is bounded across both local and process levels. |
| Room lifecycle | room-manager registry lock + per-room lifecycle lock/lease counter | Room delete cannot free the router while a leased operation is using it. |
| Endpoint lifecycle | reference-counted endpoint operation lock | Concurrent control operations on one endpoint identity serialize. |
| Browser state / SSE broker | `serveState` mutex and broker RW lock | Room membership and SSE channel lifecycle are separate from per-packet RTP forwarding. |

**Current source correction:** `enqueueRTPFromSourceWithCopy` takes an exclusive subscription mutex in the current code path described in the source inspection; do not infer that all enqueue operations are read-lock-only from old notes. The current `sfuSubscription.writeRTP` also takes a read lock. The immutable snapshot avoids a hot-path router membership walk; it does not mean the full data path is lock-free.

### Track identity and subscription registry

The router's track identity is not merely a user-supplied track string. It accounts for publisher identity, track identity and (where present) RID/layer. The router provides registration/unregistration for publishers, source tracks, viewers and subscriptions; adaptive source registration allows multiple renditions to be associated with a logical track. Unregister and publisher cleanup remove the stored keys/routes and stop affected subscription workers. Track replacement is guarded so stale teardown cannot unregister a newer current track.

### Current Pion boundary

Hami uses Pion WebRTC v4.2.26 for PeerConnection, ICE, DTLS, SRTP and UDP transport. On the ordinary video forwarding route it uses Pion's `TrackLocalStaticRTP`/`TrackLocalWriter` semantics. Pion's generic TrackLocal implementation copies a packet/header and iterates its bindings under its own lock before calling the bound writer. The current Hami source adds its own per-subscription active/writer check before that writer boundary. Any replacement/custom track design would be a future implementation change; it is **not** present in this snapshot.

## 7. RTCP feedback, retransmission, adaptive layer switching and recovery

```mermaid
flowchart TB
  V[Viewer PeerConnection] --> RTCP[viewer RTCP reader]
  RTCP --> CLASSIFY{feedback type}
  CLASSIFY -->|NACK| NACK[parse missing RTP sequences]
  CLASSIFY -->|PLI / FIR| KEY[keyframe request gate]
  CLASSIFY -->|REMB| REMB[bandwidth observation]
  NACK --> DEDUP[per-viewer dedup / max batch / freshness check]
  DEDUP --> BUDGET[per-subscription queue + process NACK budget]
  BUDGET --> ROUTESEQ[viewer->source sequence route lookup]
  ROUTESEQ --> CACHELOOK[per-track cached packet lookup]
  CACHELOOK --> RETX[enqueue RTX/original cached packet for that viewer]
  RETX --> Q[that viewer's RTP writer queue]
  KEY --> UPSTREAM[rate-limited upstream PLI/FIR writer]
  REMB --> ADAPT[per-viewer adaptive rendition controller]
  ADAPT --> LAYER[select source RID/layer]
  LAYER --> IDR[switch only at suitable H.264 IDR/keyframe boundary]
  IDR --> TRANSLATE[maintain downstream seq/timestamp continuity + NACK route]
  TRANSLATE --> Q
  Q --> OUT[viewer Pion writer]
  CACHELOOK -. cache miss / too old .-> UNRECOVERED[loss cannot be recovered from cache]
```

### NACK/recovery controls present in `main.go`

- Per-track packet cache with a fixed ring cap and time-based eviction.
- One configured retransmit window (default 500 ms) drives stale queued-RTP age, upstream NACK dedup and the minimum packet-cache horizon. A viewer sequence is resent again after `nackResendInterval` (a tenth of the window, or the known round trip if longer), so a lost retransmission is repaired. Serve rooms send the first repair of a packet twice (`redundantNACKRepair`). Simulcast viewers look up rewritten sequences in `nackRoutes`, which live as long as the source track's cached packets; `retransmitDeadlineWithin` sets the oldest useful resend from that same history and the measured round trip.
- Viewer-side sequence-gap detection through `nackGapTracker`; the light proof viewer does not rely on a Pion NACK generator.
- Bounded NACK gap jump, batch, queue, max sequences per report and per-process NACK budget.
- NACK deduplication and a one-attempt policy (`nackGapMaxAttempts = 1`); retry settings in old reports must not be read as the current behavior.
- NACK sequence translation routes for adaptive layers; upstream NACK claims are committed only after successful RTCP writes to avoid losing a retry claim on write failure.
- PLI/FIR de-duplication/rate limiting and keyframe recovery states; inter frames can be intentionally shed while waiting for recovery configuration/IDR. While they are, `forwardQueuedRTP` keeps asking for a keyframe, at most once a second per track (`allowRecoveryKeyframe`).
- `noteRecoveryPacket` records where the recovery keyframe starts, and `handleNACK` ignores requests for the withheld packets before it (`beforeRepairFloor`).
- `recordQueueFullDrop` steps a slow viewer down to keyframes; `restoreLayers` ends that after a period without drops.
- `forwardTrack` removes the publisher's header extensions on arrival and skips up to `maxUnreadableRTPPackets` malformed packets in a row.
- Late-frame assembler support in the proof/measurement viewer so a late retransmitted RTP packet can complete a previously incomplete frame span.

### Adaptation and simulcast

`adaptation.go` maintains registered H.264 simulcast/RID layer state, estimates bandwidth from REMB observations, tracks desired/available layers, uses hysteresis and switches at a keyframe boundary. Once a viewer sends REMB, `noteBandwidth` chooses its layer from that report and the rates of the layers (`layerRates`). If the reports show an overloaded link (`noteBandwidth`, `noteLoss`, `escapeLayer`), the router withholds the old layer and its repairs until the lower layer's keyframe (`leavesLayer`). If packets are being lost, it asks for that keyframe only after `queueRoomTime`, when the queue on the way has room. `leaveSilentLayer` moves a viewer away from a layer that sends nothing while others send. The router associates adaptive source tracks with a logical stream and preserves downstream sequence/timestamp continuity when changing source layers. `profiles.go` is a related but distinct profile/bitrate-control helper: it loads/validates profile configuration, parses/negotiates H.264 profile-level-id, chooses a layer for estimated bandwidth and applies switches at keyframes. Do not collapse these two implementations into one concept without inspecting the caller paths.

**Known boundary:** TWCC-based estimation is not wired into this adaptive path. The existing adaptive switch tests use synthetic RTP/deterministic writers and do not prove browser-negotiated decoded-frame continuity, physical network loss behavior or matched LiveKit advantage.

### Slow-viewer behavior

The default egress shard count is zero. The experiments in the repository show why shared sharded FIFO fan-out must not be described as the default path: delayed writes on one shard caused severe healthy-viewer tail latency and queue drops. Current default behavior preserves individual subscriber queues. The existing KEEP decision is recorded, but the fan-out benchmark uses an unbound downtrack and measures shard machinery rather than real network writes; it does not establish a production networking benefit. The slow-viewer layer filter has its own test coverage; its behavior is bounded queue shedding/step-down and eventual stopping, not a complete congestion-control system.

## 8. Audio media and auxiliary media functions

```mermaid
flowchart LR
  AP[Publisher audio TrackRemote / Opus RTP] --> AREG[router track registration]
  AREG --> AFAN[per-viewer subscription fan-out]
  AFAN --> AOUT[Pion viewer audio track]

  subgraph AUDIOPROOF[audio-rung1 proof / optional mixer]
    GEN[generated Opus / RTP input] --> SRC[audioRTPInput / publisher]
    SRC --> MIX[audioRTPMixer]
    MIX --> SINK[audioRTPPacketSink / listener]
    MIX --> CNT[audio counters / heap sample / latency]
  end

  subgraph HELPERS[audio helpers]
    FORWARD[Opus listener/forwarder] --> SPEAKER[active-speaker detector]
    SPEAKER --> DTX[DTX gate / keepalive]
    AVSYNC[AV-sync offset + tolerance check]
  end
```

The general SFU forwarding route can forward registered audio tracks. The `audio-rung1` measurement mode separately exercises Opus RTP sources/listeners and a mixer using the audio helper structures. `audio_ext_prototype_test.go` contains test-only Opus listener forwarding, active-speaker event detection, DTX handling and AV-sync fixtures. These helpers are excluded from the ordinary SFU build and do not establish a live audio-extension service. Do not assume the experimental mixer is automatically inserted into every room's ordinary SFU media path.

## 9. Network transport, ICE, STUN, TURN, SRTP and platform-specific behavior

```mermaid
flowchart TB
  PC[Pion PeerConnection]
  CFG[ICE server / candidate config]
  STUN[STUN binding / server-reflexive candidate helpers]
  ICE[ICE candidate pair + restart tracking]
  TURN[TURN UDP / TCP / TLS listener + time-limited credentials]
  DTLS[DTLS key agreement]
  SRTP[SRTP packet protection + replay protection]
  UDP[UDP sockets / configured mux]
  HOST[platform_*.go host and socket probes]

  CFG --> PC
  STUN --> CFG
  PC <--> ICE
  TURN <--> ICE
  ICE --> DTLS --> SRTP --> UDP
  HOST --> CFG
  HOST --> UDP
```

- `ice.go` builds STUN/ICE settings, classifies candidate types, provides STUN/TURN server listeners, mints time-limited TURN usernames and handles ICE restart and late-candidate buffering helpers.
- `serve.go` owns the address that `serve` clients receive. `loadServeICEConfigForListenAddress` reads it from the operator's environment only, never from a client. `validateServeICEConfig` accepts public addresses by default, and only RFC 1918 or IPv6 unique local addresses when `HAMI_SFU_ICE_PRIVATE_NETWORK` is on. `serveICEPeerSettings` replaces every host candidate with that one address, so other interface addresses are not sent to clients. In private mode `privateICEInterfaceFilter` also keeps media sockets off public addresses. Media sockets always bind to exact addresses, but Pion's mDNS resolver opens wildcard sockets for each peer behind a mapped address and in private mode (`serveMDNSMode`; `TestServeLooksUpLocalNamesOnlyWhereItHelps`). `portRangeWarning` tells the operator when the range is smaller than the limits, and a join without a free port gets HTTP 503 (`answerErrorStatus`). The server offers UDP only; `TestServePrivateNetworkIgnoresClientCandidates` shows that a client cannot make it reveal another address.
- `turn.go` loads TURN configuration and REST secret/password, starts TURN and REST credential services, records allocation events and exposes URL/address/close operations. `sfuTURNRESTAuthHandler` limits only Allocate by the credential's expiry; `sfuTURNPeerFilter` decides which peers the relay reaches (`HAMI_SFU_TURN_SFU_ONLY`).
- `srtp_replay_default.go` leaves replay protection enabled in ordinary builds; the test-only disable build tag is the explicit opt-out. Never treat the disable-tag build as production.
- `security.go` contains owner-only secret-file checks and signaling TLS listener helpers. The browser `serve` server itself does not automatically terminate TLS.
- `platform_darwin.go`, `platform_linux.go`, `platform_unix.go`, `platform_windows.go` provide OS-specific host/socket/process observations. `platform_linux.go` has Linux-specific CPU/memory/swap/NIC readings; the Darwin counterpart uses the appropriate sysctl/process/VM interfaces.
- Actual ICE/TURN on a public NAT path remains a distinct verification gate; having listeners and config code is not the same as passing a remote browser path.

## 10. Proof, benchmark, diagnostics and safety plane
