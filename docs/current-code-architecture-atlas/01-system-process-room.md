# Hami-media — complete current-code architecture atlas

**Snapshot:** `kn33r0s3/hami-media`, `main` at `a8d94f5617a21d33fb2284a9f355cd721a1974ce`  
**Snapshot date:** 8 December 2026  
**Module:** `github.com/kn33r0s3/hami-media` · **Go:** 1.26.0 · **Pion WebRTC:** v4.2.26  
**Repository tree at this source pin:** 428 tracked files; 121 Go files (48 ordinary build files, 73 test files); 27 JavaScript/HTML/MJS files, plus the CommonJS and TypeScript package entrypoints.

> This atlas describes the code that exists at this exact commit. It does not silently substitute a proposed future architecture. A component marked *prototype*, *test-only*, *offline*, *proof-only*, or *not wired* is not part of the production SFU media path. Function indexes cover Go declarations, Go test/benchmark/fuzz declarations, browser JavaScript entry points, Python/shell tools, and repository assets identified at this snapshot. This is a system architecture and navigable declaration/file inventory, not commentary on every executable source line. For exact behavior inspect the full source function, callers/callees, and tests at the pinned commit. The master track governs future work.

## 0. Read this architecture correctly

Hami-media is not a sequential pipeline. Its running server is a concurrent system with independent lifecycles, data paths, control paths, feedback loops, background workers, bounded queues, room leases, and shutdown coordination. The diagrams below show these as interacting subsystems and state transitions.

There are four important boundaries:

1. **The live SFU data plane** carries publisher RTP to viewer PeerConnections through per-viewer subscriptions.
2. **The control plane** authenticates and establishes PeerConnections, owns room/session lifecycle, handles HTTP/SSE/admin operations, and configures transport.
3. **The proof/measurement plane** generates traffic, captures outcomes, performs preflight/watchdog checks, and scores experiments. It shares the executable and some router types, but is not itself the production request path.
4. **The adjacent experimental systems** (Hami Core, peer-direct/LiveState, multi-node model, WHIP, recording, offline packager, CDN simulation) are distinct paths or prototypes. They must not be counted as an SFU benchmark win unless the benchmark explicitly measures that path and the competing system is measured on equivalent service semantics.

## 1. System context — all major execution domains

```mermaid
flowchart TB
  subgraph OUTSIDE[External actors and networks]
    PUB[Publisher browser / Pion publisher]
    VIEW[Viewer browser / Pion viewer]
    ADMIN[Operator / admin client]
    NET[ICE / STUN / TURN / UDP network]
    GEN[Proof load generator / test peer]
    OS[Host OS: CPU, memory, swap, disk, NIC, process table]
  end

  subgraph BIN[Main executable: package main]
    CLI[main.go: command dispatch + flags]
    WEB[serve.go: browser HTTP service]
    M7H[main.go: M7-H remote SFU HTTP service]
    RM[rooms.go + room_runtime.go: room registry / runtime leases]
    AUTH[auth.go + limits.go + security.go]
    ROUTER[main.go: sfuRouter and subscriptions]
    FB[main.go: RTCP / NACK / PLI / FIR feedback]
    ICE[ice.go + turn.go + platform_*.go]
    PROOF[main.go: pair / SFU / M7-H / M9-H / audio proof modes]
    OPS[capacity.go + profiles.go + room_runtime.go + main.go + resources.go]
    AUX[admin.go + peer_signal.go + admin_test_helpers_test.go (test-only) + room_state_helpers_test.go (test-only) + recording_prototype_test.go + whip_prototype_test.go + multinode_prototype_test.go + observability_prototype_test.go]
  end

  subgraph ADJ[Separate packages and adjacent products]
    CORE[internal/hamicore + cmd/hami-core]
    LIVE[internal/livestate + sdk/web/livestate.js + peertree.js]
    DIRECT[sdk/web/hami-direct.js + peer_signal.go]
    PACK[cmd/hami-packager + outputs/packager.go]
  end

  PUB <--> WEB
  VIEW <--> WEB
  ADMIN <--> WEB
  WEB <--> AUTH
  WEB <--> RM
  M7H <--> AUTH
  M7H <--> RM
  RM <--> ROUTER
  ROUTER <--> FB
  ROUTER <--> ICE
  ICE <--> NET
  ROUTER --> VIEW
  PUB --> ROUTER
  GEN <--> PROOF
  PROOF <--> ROUTER
  OS --> OPS
  OPS --> PROOF
  CLI --> WEB
  CLI --> M7H
  CLI --> PROOF
  CLI --> CORE
  AUX <--> WEB
  AUX <--> RM
  DIRECT <--> WEB
  DIRECT <--> VIEW
  LIVE <--> DIRECT
  PACK -. offline file input/output .-> GEN
```

**Important:** this context diagram intentionally draws proof, direct-peer, Hami Core, and offline packaging adjacent to the SFU rather than inside its RTP forwarding path. Hami Core is invoked by the executable but is not a per-packet router dependency. The direct-peer signaling path carries SDP through the server but the direct media connection is peer-to-peer. The packager operates on a local H.264 file.

## 2. Repository topology — what actually exists

```mermaid
flowchart TD
  ROOT[Repository root]
  ROOT --> RUNTIME[Root package main: server + proof harness]
  ROOT --> CMD[cmd/]
  ROOT --> INTERNAL[internal/]
  ROOT --> OUTPUTS[outputs/]
  ROOT --> SDK[sdk/web/]
  ROOT --> EXAMPLES[examples/ + sample-apps/]
  ROOT --> TESTS[test/ + *_test.go]
  ROOT --> SCRIPTS[scripts/]
  ROOT --> DOCS[docs/]
  ROOT --> RESULTS[results/ + test result fixtures]
  ROOT --> DEPLOY[deploy/ + Dockerfile + .devcontainer/]
  ROOT --> OPS[observability/]
  ROOT --> DEEPAR[deepar/]

  CMD --> C1[cmd/hami-core: delegates to hamicore.Run]
  CMD --> C2[cmd/hami-packager: offline H.264-to-HLS CLI]
  INTERNAL --> I1[internal/hamicore: host observer / discovery / operator / experiments]
  INTERNAL --> I2[internal/livestate: replaceable state-frame protocol + Pion DataChannel helpers]
  OUTPUTS --> O1[outputs/packager.go: fMP4 boxes + HLS playlists]
```

### Current package fact

The live SFU, browser service, room manager, auth, TURN helpers, HTTP endpoints, media router, proof harness and most runtime code are still in the root `package main`. There is **no current `internal/sfu` package**, no importable public Go SFU library, and no separated `cmd/hami-media/main.go`. The one-package layout is an intentional fact of this snapshot, not an architectural target invented by this document.

### Root source ownership map

| Current files | Existing responsibility |
|---|---|
| `main.go` | Main CLI; all proof modes; M7-H remote server; Pion peer setup; central router, publisher tracks, viewer subscriptions, packet cache, queues, RTCP feedback, NACK recovery, frame assembly/diagnostics, audio-rung proof, scale/cascade/cell runners, remote management/metrics/profile handlers. This is the largest coupling point. |
| `serve.go`, `peer_signal.go`, `signaling.go`, `sfu_mux.go` | Browser HTTP service, embedded browser assets, browser join/leave, SSE, chat, presence, peer SDP rendezvous, M7-H endpoint mux and signaling message parsing. |
| `rooms.go`, `room_runtime.go` | Live room registry, per-room runtime factory, operation leases/drain, and process/room admission. Participant/track/metadata and fake resume/message models are test-only in `room_state_helpers_test.go`. |
| `auth.go`, `security.go`, `limits.go`, `admin.go`, `client_errors_test.go`, `admin_test_helpers_test.go` | HMAC token mint/verify; room/subject/role scopes; secret-file/TLS helpers; validation and rate limiting. Production `admin.go` exposes room create/list/delete only; moderation and webhook HMAC/retry models are test-only in `admin_test_helpers_test.go`; client-error validation/scrubbing is test-only. |
| `ice.go`, `turn.go`, `platform_darwin.go`, `platform_linux.go`, `platform_unix.go`, `platform_windows.go`, `srtp_replay*.go` | ICE/TURN configuration and listeners; candidate classification; ICE restart/late-candidate state; host-specific socket/process observations; SRTP replay-protection build behavior. |
| `adaptation.go`, `profiles.go`, `codecs.go`, `audio_ext_prototype_test.go`, `timing.go` | H.264 RID/layer adaptation; profile/bitrate selection; codec selection; test-only synthetic Opus forwarding/active speaker/DTX/AV-sync fixtures; RTP frame-rate/timestamp/jitter timing. |
| `latency.go`, `latency_measure_test.go`, `stallgate.go`, `resources.go`, `observability_prototype_test.go`, `capacity.go` | Latency sample clocks and scoring; test-only glass-to-glass/HLS latency report fixtures; stall scoring; runtime resource samples; runtime metrics and room stats supplied by `room_runtime.go`/`main.go`; test-only `observability_prototype_test.go` models metrics/logging/readiness/shutdown but is not wired into serve; device-derived admission recommendations. |
| `faultinject.go`, `impairment.go`, `cdn_sim_test.go`, `multinode_prototype_test.go`, `room_state_helpers_test.go`, `admin_test_helpers_test.go` | Controlled loss/delay/impairment; synthetic CDN and multi-node models; test-only participant/track/resume/message state and admin/webhook harness. These are not live service components or an independently deployed distributed SFU. |
| `recording_prototype_test.go`, `whip_prototype_test.go` | Recording consent/segment bookkeeping/remux/retention helpers; standalone WHIP offer handler prototype. Neither is wired as a complete live room egress/ingest service. |
| `outputs/packager.go`, `cmd/hami-packager/main.go` | Offline Annex-B H.264 parsing, MP4/fMP4 box generation, media segments and HLS playlist generation. |
| `internal/hamicore/*`, `cmd/hami-core/main.go` | Separate host observation, code/repository inspection, evidence classification, hypotheses, bounded experiments, operator runs, local direct-media worker, ledger. Not the SFU hot path. |
| `internal/livestate/*`, `sdk/web/livestate.js`, `sdk/web/peertree.js`, `sdk/web/hami-direct.js` | Replaceable state frame and peer-to-peer/direct media signalling helpers; separate experimental side channel/path. |

## 3. Executable startup and command dispatch

```mermaid
flowchart TD
  START([process starts]) --> SUB{first argument is Hami Core or direct-media worker command?}
  SUB -- yes --> CORE[hamicore.Run(args)]
  SUB -- no --> CAP{first argument = capacity?}
  CAP -- yes --> CAPRUN[runCapacityCommand: detect host + report]
  CAP -- no --> FLAGS[register flags / parse flags]
  FLAGS --> VALID[validate mode, score mode, bounds, explicit overrides]
  VALID --> SELECT{selected mode}
  SELECT -->|pair| PAIR[runLocalPair / loopback Pion pair]
  SELECT -->|sfu| SFU[local SFU proof]
  SELECT -->|sfu-single| SINGLE[scale proof; optional cell workers]
  SELECT -->|sfu-cascade| CASCADE[worker-cascade proof]
  SELECT -->|m7h| M7H[M7-H remote publisher/viewer proof]
  SELECT -->|m9h| M9H[19,000-participant selective-subscription topology proof]
  SELECT -->|audio-rung1| AUDIO[Opus audio rung proof / mixer]
  SELECT -->|m7h-sfu| REMOTE[long-lived M7-H SFU server]
  SELECT -->|serve| BROWSER[standalone browser HTTP/SFU server]
  SELECT -->|turn-server| TURN[standalone TURN listener]
  SELECT -->|mint-token| TOKEN[mint signed server token]
  SELECT -->|mint-browser-token| BTOKEN[mint short-lived browser token]
  CORE --> END([exit])
  CAPRUN --> END
  PAIR --> END
  SFU --> END
  SINGLE --> END
  CASCADE --> END
  M7H --> END
  M9H --> END
  AUDIO --> END
  REMOTE --> END
  BROWSER --> END
  TURN --> END
  TOKEN --> END
  BTOKEN --> END
```

### Startup guard behavior

`main.go` owns the flags and validation. The runtime supports proof-specific limits and server-specific admission limits; they are not interchangeable. It checks score mode, duration/windows, room caps, publisher/subscriber overrides, cell arguments, local-experiment permission and heap limits before executing a selected mode. Capacity detection supplies defaults only where configured; explicit operator settings are treated separately. Large proof runs use a host preflight and an in-run watchdog, plus optional heap-budget monitoring. Host checks are safety gates, not capacity evidence.

### Main mode families

| Family | Meaning | Evidence boundary |
|---|---|---|
| `pair`, `sfu`, `sfu-single`, `sfu-cascade` | Local Pion peers and synthetic/source-file media for forwarding and scale proof. | Local executable and test network; not proof of public-network browser capacity. |
| `m7h`, `m9h` | Proof/controller modes using remote publisher/viewer topology or the logical 9,000 publisher + 10,000 viewer selective-subscription event. | `m9h` topology construction is not a capacity result. |
| `audio-rung1` | Opus source/listener/mixer proof. | Separate audio behavior/measurement, not the H.264 video scale benchmark. |
| `m7h-sfu` | Long-lived HTTP-managed SFU server; parent-provided listener and private bearer token are part of the M7-H process contract. | Server/control endpoints and Pion peers. |
| `serve` | Browser-facing HTTP service; listener opened by this process. | Built-in browser demo and experimental browser client. |
| `turn-server`, token helpers, `capacity` | Standalone infrastructure helpers. | Not SFU forwarding modes. |

## 4. Runtime topology — process, room and PeerConnection ownership

```mermaid
flowchart TB
  subgraph PROCESS[One hami-media process]
    ROOT[Root m7hRemoteSFUServer / process owner]
    API[Shared Pion API, ICE setting, UDP mux / shared transport config]
    ADMISSION[Process-wide publisher + subscriber admission counters]
    ROOMS[roomManager: rooms / creating / deleting / closing]
    SERVESTATE[serveState: browser members, SSE brokers, chat, peer presence]
    ADMIN[adminServer]
    ROOT --> API
    ROOT --> ADMISSION
    ROOT --> ROOMS
    ROOT --> SERVESTATE
    ROOT --> ADMIN

    subgraph ROOM_A[Room A runtime]
      RA[room object + runtime lease]
      RTA[room-local m7hRemoteSFUServer]
      ROUTERA[room-local sfuRouter]
      PUBA[Publisher PeerConnections + published tracks]
      VIEWA[Viewer PeerConnections + sfuSubscriptions]
      RA --> RTA --> ROUTERA
      ROUTERA <--> PUBA
      ROUTERA <--> VIEWA
    end
    subgraph ROOM_B[Room B runtime]
      RB[room object + runtime lease]
      RTB[room-local m7hRemoteSFUServer]
      ROUTERB[room-local sfuRouter]
      PUBB[Publisher PeerConnections + published tracks]
      VIEWB[Viewer PeerConnections + sfuSubscriptions]
      RB --> RTB --> ROUTERB
      ROUTERB <--> PUBB
      ROUTERB <--> VIEWB
    end
    ROOMS --> RA
    ROOMS --> RB
    ADMISSION -. shared process ceiling .-> RTA
    ADMISSION -. shared process ceiling .-> RTB
    API -. shared Pion API / configured mux resources .-> RTA
    API -. shared Pion API / configured mux resources .-> RTB
  end
```

### Ownership and isolation rules in the current implementation

- `roomManager` is the process registry. Concurrent create/delete is reserved through `creating` and `deleting`; a room ID cannot be recreated while its old runtime is draining.
- Each room has a distinct `m7hRemoteSFUServer` child and distinct `sfuRouter` with its own publisher, viewer, track and subscription state.
- A room request must acquire a runtime lease. Deletion marks the room closing, rejects new leases, waits for active operations to release, then closes the router/runtime and room-scoped state.
- Process-wide publisher/subscriber admission counters are shared across room runtimes; optional room limits inherit the process limits unless explicitly configured.
- The root shares Pion API and configured ICE/UDP-mux resources with room children. That does **not** make room track maps, subscription queues or router state shared.
- `serveState` is a separate browser-presence/chat/SSE/peer-presence store. `rooms.go` now owns only the live room registry and per-room runtime/drain lifecycle; it does not embed a participant/track/metadata database. The participant/profile model, fake resume state, and in-memory message bus in `room_state_helpers_test.go` are test-only and are not part of server state. Do not assume browser presence and SFU router state form one transactional database.
- Per-endpoint operation locks serialize operations on a matching endpoint identity. They are not the per-packet forwarding lock.

### Room lifecycle state machine

```mermaid
stateDiagram-v2
  [*] --> Absent
  Absent --> Creating: reserve room name
  Creating --> Active: create room runtime + router + auth scope
  Creating --> Absent: factory/init failure
  Active --> Active: acquire lease / operation
  Active --> Closing: delete or process shutdown
  Closing --> Closing: reject new lease; wait activeOps
  Closing --> Draining: activeOps reaches zero
  Draining --> Closed: close router, peer connections, state, counters
  Closed --> Absent: remove registry entry
  note right of Active
    New room ID cannot reuse a name
    while its prior runtime is draining.
  end note
```

