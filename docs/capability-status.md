# Hami Media capability status

**Reviewed:** 17 December 2026
**Reviewed code commit:** `fedb6da88e2a7bca7f509a430e64c24b7369b426`.
**Later corrections:** on 25 December 2026 the WHIP, recording and multi-node rows were lowered to test-only prototypes, and the LiveKit capability comparison was added.
**Exact-main CI:** [run #408](https://github.com/kn33r0s3/hami-media/actions/runs/50124581920) completed successfully on this exact commit; all four jobs succeeded.

The exact-head run established these repository-local results:

- **check:** Go formatting, vet, full normal Go tests, full Go race tests, five fuzz-smoke targets, leak scan, source-manifest and architecture-atlas checks; Hami Live backend integration and package-boundary checks; browser SDK tests; and a clean external npm consumer for ESM, CommonJS, and TypeScript.
- **loopback-integration:** FFmpeg WHIP test client, vet/leak checks, and the Go unit plus loopback integration suite.
- **browser-recovery:** required headless-Chromium scenarios passed token expiry/refresh, Hami `serve` process restart, UDP interruption, and aggregate terminal-failure recovery through the production browser-serving handlers and HamiClient. A separate non-gating authenticated STUN Binding-rejection diagnostic was executed and **did not observe native `iceConnectionState=failed`**; see the browser row and T02 evidence in the master track/session log.
- **hami-live-android:** built and uploaded an explicitly **unconfigured developer shell (not connected)**. This is not the connected APK workflow and is not a customer-installable release.

All browser recovery evidence is same-host loopback with synthetic media. The aggregate-failure recovery case passed, but the native ICE-failed diagnostic did not; neither result proves public-network media, external TURN relay, physical Android installation, production identity storage, or customer-ready deployment. Do not treat CI's green browser job as a pass for the non-gating native ICE diagnostic.

The earlier Apple M5 / macOS arm64 measurements remain historical and were not repeated by run #408. The 5,000-room result is an empty-identity registry observation, not active-room or production-capacity proof.

## Status definitions

- **IMPLEMENTED** — code exists in the repository.
- **TESTED_LOCAL** — exercised by local unit/integration tests or synthetic/loopback runs.
- **TESTED_REMOTE** — verified across distinct physical hosts/networks with receiver-side evidence.
- **PRODUCTION_READY** — security, deployment, operational, lifecycle and support requirements have been independently exercised.
- **BLOCKED** — needs an explicit approval, external resource, physical device, or other prerequisite not currently available.
- **NOT_IMPLEMENTED** — no relevant implementation found.

## Version 1 scope

**Set:** 25 December 2026. Version 1 is one `serve` process on one host. This
table says what is in scope, not what is finished; open gates are in
[MASTER-TRACK.md](./MASTER-TRACK.md). The capacity targets there are unchanged:
1,000 and then 5,000 viewers with 10 publishers in one room.

| Class | What it covers |
|---|---|
| **Required** | H.264 and Opus forwarding without transcoding; signed room tokens; room create, list and delete; publish, subscribe, mute and leave from the browser SDK; loss repair and keyframe recovery; reconnection; media over UDP on a public or private address; TURN over UDP; limits, `/health` and `/metrics`; install, stop and rollback |
| **Supported but limited** | Screen share (replaces the camera, no screen audio); room chat and presence (HTTP events, last 50 messages, in memory); TURN over TCP (local tests only) and TLS (handshake test only); token refresh (the application must provide it); slow viewers (fewer frames, then disconnected; not full congestion control) |
| **Experimental, off by default** | Simulcast (`base`, `middle`, `top`); `HamiDirectPeer`, `HamiPeerTree`, `HamiLiveState`; egress shards; Hami Core |
| **Future** | Rooms across several servers; recording and egress; RTMP, SRT and WHIP ingest; mobile SDKs; send-side bandwidth estimation; ICE over TCP and ICE restart; webhooks; participant moderation from the server; token revocation |
| **Unsupported** | VP8, VP9, AV1 and SVC; SIP; end-to-end encryption; RED and FEC; audio-level events |

The server negotiates Pion's default codecs, so a connection answer can list
VP8, VP9 or AV1. That is not support: the SDK asks for H.264, and keyframe
recovery works for H.264 only. The Android 15 emulator's WebView has no H.264 encoder
that the SDK can use and publishes VP8. Hami Live plays it on one computer, but a late
viewer waits for a new keyframe, and other VP8 cases are untested.

## Capability matrix

| Area | Code status | Evidence status | Remaining truth |
|---|---|---|---|
| WebRTC SFU forwarding | IMPLEMENTED | TESTED_LOCAL | Local Pion and loopback tests exist. Remote browser delivery and matched WAN performance are not established. |
| H.264 video / Opus audio | IMPLEMENTED | TESTED_LOCAL | A loopback Pion test forwarded FFmpeg-generated H.264 NAL and Opus frame payloads byte-for-byte; it does not certify browser encoding/decoding or WAN behavior. Do not imply broad VP8/VP9/AV1 support. |
| Room isolation and lifecycle | IMPLEMENTED | TESTED_LOCAL | Local browser and concurrency tests exist. Sustained remote noisy-neighbour capacity is unknown. |
| 5,000 empty room identities | IMPLEMENTED | TESTED_LOCAL | Concurrent local create/list/lookup/stats/delete/reuse test passes with lazy Pion runtime allocation; the latest focused run observed 733,456 bytes post-GC heap delta and zero runtime creations. This does not establish 5,000 active media rooms. |
| Encoded browser peer relay | NOT_IMPLEMENTED | BLOCKED | HamiDirectPeer uses `addTrack()` on a separate PeerConnection; no encoded-frame transform or cross-connection passthrough proof exists. Keep peer relay experimental and the SFU as the default media path. |
| HMAC room/identity/role/expiry tokens | IMPLEMENTED | TESTED_LOCAL | Unit and local server tests exist. No pre-expiry revocation mechanism or external penetration test. |
| SRTP replay protection | IMPLEMENTED | TESTED_LOCAL | ON in ordinary builds. Only the explicit test-only build tag disables it. |
| NACK / packet recovery | IMPLEMENTED | TESTED_LOCAL | Local deterministic loss/recovery tests exist; real WAN loss and recovery quality remain unmeasured. |
| TURN relay | IMPLEMENTED | TESTED_LOCAL | In-process UDP relay carries real RTP with nominated relay pairs; TURN-over-TCP media has a local relay-media test. The standalone `turn-server` mode exposes optional TCP and TLS listeners via `HAMI_SFU_TURN_TCP_LISTEN` and `HAMI_SFU_TURN_TLS_LISTEN`; TLS requires certificate/key files and currently has listener-handshake evidence only, not relay-media proof. Public NAT and external relay reachability remain unverified. |
| STUN configuration | PARTIAL | TESTED_LOCAL / NOT TESTED_REMOTE | Browser applications may supply STUN URLs through `HamiClient.rtcConfiguration`; no Hami-managed STUN service or production STUN URL is wired. Candidate classification/request construction is tested, but no public srflx candidate or remote STUN path is verified. |
| Public ICE configuration | IMPLEMENTED | TESTED_LOCAL / NOT TESTED_REMOTE | Address and bounded UDP range are production-wired; a local Pion gather now verifies the advertised host candidate and port range. Remote reachability is unverified. Private LAN addresses are rejected unless `HAMI_SFU_ICE_PRIVATE_NETWORK` is on; that mode has delivered media on one machine, not between two devices. |
| TLS termination / hardened public edge | NOT IMPLEMENTED in the media server | BLOCKED / external boundary required | Place signaling behind a separately configured HTTPS reverse proxy. Production deployment is not established. |
| Browser client | IMPLEMENTED (experimental) | TESTED_LOCAL / partial; remote gate BLOCKED | Exact-main CI #408 passed token expiry/refresh, `serve` restart, UDP interruption, and aggregate terminal-failure recovery in headless Chromium through the production handlers. In the aggregate case HamiClient recovered after aggregate `connectionState=failed` while ICE was `disconnected`. The separate non-gating authenticated `binding-reject` diagnostic rejected 166 STUN Binding requests but Chromium still never emitted native `iceConnectionState=failed`; no ICE-specific recovery pass is claimed. Same-host synthetic media only, not public-network, 720p/mobile hardware, or production certification. The second-device/separate-network gate remains NOT TESTED/BLOCKED; owner approval 7.9 for real-phone/mobile-data field testing is absent. |
| Hami Live application example | IMPLEMENTED | TESTED_LOCAL | Version 1.0.0-rc.1: accounts, guests, rooms, broadcasts with up to ten hosts, chat, moderation, recovery and an Android app around the same page. Server, page and real-browser journeys pass on one Mac with a simulated camera; the Android app was checked in an emulator. The state of each feature is in its [CAPABILITIES.md](../examples/android/hami-live/CAPABILITIES.md) and is not repeated here. Not established: a real phone, Safari, Firefox, a public server, TURN on a real network, many video viewers. |
| Independent per-stream audiences in a shared room | NOT IMPLEMENTED | NOT VERIFIED | Hami Live currently enforces room-level access and exposes a shared co-host stage; no per-publisher viewer entitlement is enforced. Selective track subscription alone is not authorization. |
| Native iOS / Android / Flutter / React Native SDKs | NOT_IMPLEMENTED | NOT_IMPLEMENTED | No native platform SDKs are shipped. The Hami Live Android deliverable is a WebView app shell importing the browser `hami-media-client` package; it is not a Kotlin-native WebRTC SDK. |
| Simulcast / RID selection | IMPLEMENTED (experimental) | TESTED_LOCAL | REMB-based H.264 path has deterministic tests and was measured with real Chromium on simulated slow links; other browsers and TWCC adaptation are not verified. |
| WHIP handler | NOT_IMPLEMENTED (test-only prototype) | TESTED_LOCAL handshake only | The SDP handler exists only in `whip_prototype_test.go`; no production route and no end-to-end WHIP media ingest. |
| RTMP / SRT ingest | NOT_IMPLEMENTED | NOT_IMPLEMENTED | No live ingest service. |
| Offline HLS/CMAF packager | IMPLEMENTED | TESTED_LOCAL | Standalone file-based Annex-B H.264 packager; not live room egress. |
| Recording helpers | NOT_IMPLEMENTED (test-only prototype) | TESTED_LOCAL helper tests | Consent, segment bookkeeping, MP4 remux and retention/deletion helpers exist only in `recording_prototype_test.go`; no live media tap/control API. |
| Live Egress / recording service | NOT_IMPLEMENTED as an integrated service | NOT_IMPLEMENTED end-to-end | No live room-to-HLS/MP4/RTMP service. |
| Multi-node registry / placement | NOT_IMPLEMENTED (test-only prototype) | TESTED_LOCAL | In-memory registry, heartbeat, logical room placement and recovery exist only in `multinode_prototype_test.go`; no cross-host control/data plane or durable shared state. |
| Multi-worker cascade | IMPLEMENTED (prototype) | TESTED_LOCAL | In-process worker cascade only; not cross-machine packet forwarding. |
| WebRTC data channel | NOT_IMPLEMENTED as a wired feature | NOT_IMPLEMENTED | In-process/SSE chat is not a WebRTC data channel. |
| Webhooks | NOT_IMPLEMENTED | NOT_IMPLEMENTED | No signed webhook delivery/retry lifecycle. |
| Prometheus metrics / health | IMPLEMENTED | TESTED_LOCAL | Metrics and registered-dependency readiness code exist. This does not prove public reachability or SLOs. |
| Systemd socket activation | IMPLEMENTED | TESTED_LOCAL | Deployment units exist; clean-machine deployment/upgrade/rollback evidence remains incomplete. |
| Docker image / release pipeline | PARTIAL | NOT TESTED_PRODUCTION | Dockerfile exists; reproducible image build, digest pinning and production rollout are not proven by the current evidence. |
| CI | IMPLEMENTED | TESTED_LOCAL | Exact-main GitHub Actions run #408 passed all four jobs on commit `fedb6da`: standard checks (including Go race tests and fuzz smoke), loopback integration, browser recovery, and the unconfigured Android developer-shell build. The native ICE-failed diagnostic ran but is explicitly non-gating and did not pass; CI automation does not establish remote media or production certification. |
| 20 publishers × 8,000 simulated viewers | IMPLEMENTED benchmark harness | TESTED_LOCAL | Six strict passes recorded on one Apple M5 loopback host; not remote viewers or an Internet capacity result. |
| Physical Wi-Fi multicast/unicast comparison | IMPLEMENTED harness | BLOCKED | Requires dated owner approval and actual AP/receiver telemetry. No airtime advantage is claimed. |
| Hami Core observer/discovery | IMPLEMENTED (experimental) | TESTED_LOCAL | Bounded source/host observation and experiments; not general autonomous scientific reasoning. |

## Capability comparison with LiveKit

**Compared:** 25 December 2026. Hami is commit `1161d8e` plus the uncommitted
changes of that day, in `serve` mode. LiveKit is what its self-hosting
documentation and its v1.14.1 sample configuration say. LiveKit was not tested
for this table, so the right column is documentation, not a measurement.

The status describes Hami only:

- **implemented:** works in `serve` mode, with local tests or code named here.
- **partial:** works in `serve` mode, with the gap named here.
- **missing:** no production code. Test-only prototypes count as missing.
- **unverified:** the code may allow it, but nothing here proves it.

Of 46 capabilities, 13 are implemented, 11 partial, 19 missing and 3 unverified.
None is proven across a public network. This table supports no claim that Hami
is better than LiveKit, and "not found" does not mean that LiveKit lacks
something.

### Media forwarding

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| H.264 and Opus SFU forwarding without transcoding | implemented | `forwardTrack`, `forwardQueuedRTP` (`main.go`); `TestSFUPreservesEncodedH264AndOpusPayloads` | [SFU](https://docs.livekit.io/reference/internals/livekit-sfu/) |
| VP8, VP9 and AV1 | unverified | `newServeSFUAPI` registers Pion's default codecs, but `codecForRoom` accepts only H.264, the SDK prefers H.264 (`setH264CodecPreference`), and no serve test sends another codec | [H.264, VP8, VP9, AV1](https://docs.livekit.io/transport/media/advanced/) |
| Scalable video (SVC) | missing | No `scalabilityMode` or layer-dropping code in production files | [VP9 and AV1 SVC](https://docs.livekit.io/transport/media/advanced/) |
| RTP retransmission | implemented | `handleNACK`, shared per-track packet cache; `TestNACKRepairsLostRetransmission`, `TestFaultInjectionLostPFramePacketRetransmitted` | Not found in the pages read |
| Keyframe recovery (PLI and FIR) | implemented | `TestClusterCKeyframeRequestHonoured`, `TestWithheldVideoRequestsKeyframeAgain`, `TestRecoveryKeyframeRequestsAreLimitedPerTrack` | Not found in the pages read |
| Viewer start without a new keyframe | implemented | `startFromHistory`; `TestRoomRuntimeStartsViewersFromHistory`. H.264 only | Not found in the pages read; no replay found in the v1.14.1 forwarding source |
| Slow-viewer isolation | implemented | Bounded queue per viewer; `TestIsolationStalledViewer`, `TestSlowViewerRegainsFullVideo`, `TestServeSlowViewerDropReleasesViewerAndAdmission` | Not found in the pages read |
| Selective subscription | implemented | `subscribeTracks` (`sdk/web/hami.js`), `keys` on `/viewer` (`serve.go`) | [Subscribe](https://docs.livekit.io/transport/media/subscribe.md) |

### Congestion control and layers

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| Per-viewer bandwidth adaptation | partial | `bandwidthEstimator` uses REMB, receiver-report loss and RTT; no send-side transport-wide estimate and no pacer. `TestAdaptiveREMBTargetUsesAvailableLayersAndExpires` | [SFU](https://docs.livekit.io/reference/internals/livekit-sfu/); [`congestion_control`](https://raw.githubusercontent.com/livekit/livekit/v1.14.1/config-sample.yaml) |
| Simulcast with server layer switching | partial | Three H.264 layers, opt-in and experimental; `adaptiveRenditionController`, `TestClusterCKeyframeAlignedSwitching`, `TestOverloadedViewerLeavesTheHighLayerAtOnce`. Measured with real Chromium on simulated slow links; other browsers are untested | [On by default](https://docs.livekit.io/transport/media/advanced/) |
| Pausing layers that nobody watches (dynacast) | partial | SDK option `pauseUnwatched`, off by default; `TestUnwatchedVideoPausesUntilAViewerJoins`. Browser SDK only; not tested on a real network | [Dynacast, opt-in](https://docs.livekit.io/transport/media/advanced/) |
| Quality chosen from video element size and visibility | missing | The application must call `switchLayer` | [Adaptive stream](https://docs.livekit.io/transport/media/subscribe.md) |

### Audio

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| Opus forwarding | implemented | `TestClusterDOpusOneSpeakerHundredListeners`, `TestParameterizedLocalSFUAudioForwardingMatrix` | [Advanced media](https://docs.livekit.io/transport/media/advanced/) |
| Redundant audio (RED) and DTX controls | partial | DTX is an SDK option (`opusDTX`), off by default; no RED | [RED and DTX](https://docs.livekit.io/transport/media/advanced/) |
| Echo and noise suppression | missing | The SDK takes tracks from the application; browser defaults apply and Hami adds nothing | [Built in; enhanced models need Cloud](https://docs.livekit.io/transport/media/noise-cancellation.md) |
| Active speaker and connection-quality events | missing | No audio-level code; client callbacks cover tracks, members, chat, errors and connection state | [Subscribe](https://docs.livekit.io/transport/media/subscribe.md); [events](https://docs.livekit.io/intro/basics/rooms-participants-tracks/webhooks-events.md) |

### Client and server SDKs

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| Browser SDK | implemented | `HamiClient` with ESM, CommonJS and TypeScript entry points (`sdk/web/`); experimental, local Chromium only | [SDK list](https://docs.livekit.io/transport/llms.txt) |
| Screen share | partial | `shareScreen` replaces the camera video; no second track and no screen audio | [Screen share](https://docs.livekit.io/transport/media/screenshare.md) |
| Android, iOS, Flutter, React Native and other clients | missing | `examples/android` is a WebView shell around the browser SDK | [SDK list](https://docs.livekit.io/transport/llms.txt) |
| Server SDKs | missing | Only the HTTP API, `mint-token` and `mint-browser-token` modes, and `examples/browser-token.js` | [SDK list](https://docs.livekit.io/reference/llms.txt) |

### Tokens and rooms

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| Signed tokens with room, identity, role and expiry | implemented | `auth.go`; roles publish, subscribe and relay; `TestBrowserTokenMintHandlerIssuesRoleScopedShortLivedToken`, `TestRoomRuntimesAndTokensAreIsolated` | [Grants](https://docs.livekit.io/frontends/reference/tokens-grants.md) |
| Fine-grained grants (track source, data, hidden, metadata, admin) | missing | Three roles only (`auth.go`) | [Grants](https://docs.livekit.io/frontends/reference/tokens-grants.md) |
| Token refresh during a session | partial | The application supplies `tokenProvider`; `TestBrowserServeTokenRefreshReconnect`. The server never issues a new token | [Server refreshes tokens](https://docs.livekit.io/frontends/reference/tokens-grants.md) |
| Token revocation before expiry | missing | Stated limit in `auth.go` | [Cloud only](https://docs.livekit.io/transport/self-hosting/) |
| Create, list and delete rooms | implemented | `/admin/rooms` (`admin.go`); `TestRoomManagerConcurrentCreateIsUnique`, `TestRoomManagerBlocksRecreationUntilDeletionDrains` | [RoomService](https://docs.livekit.io/reference/other/roomservice-api.md) |
| Remove, mute or change a participant from the server | missing | `admin_test_helpers_test.go` is test-only and not mounted by `serve` | [RoomService](https://docs.livekit.io/reference/other/roomservice-api.md) |
| Automatic room creation and empty-room timeout | missing | Rooms come from the admin API or the configured default | [`room` settings](https://raw.githubusercontent.com/livekit/livekit/v1.14.1/config-sample.yaml) |
| Realtime data | partial | Room chat and presence over HTTP events (`serveSSE`); no server data channel, streams, RPC or participant attributes | [Data](https://docs.livekit.io/transport/data/) |
| End-to-end encryption | missing | No encoded-frame transform in the SDK | [Encryption](https://docs.livekit.io/transport/encryption.md) |

### Connectivity

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| Reconnection | partial | `HamiClient` rejoins with a new PeerConnection; no ICE restart. Local Chromium only: `TestBrowserServeTokenRefreshReconnect`; the native ICE-failed case is unverified | [ICE restart, then full reconnect](https://docs.livekit.io/intro/basics/connect.md) |
| TURN | partial | Separate `turn-server` mode. UDP and TCP relay media tested locally; TLS has handshake evidence only (`TestClusterCTURNTCPAndTLSListeners`); no public-network test | [Embedded UDP and TLS](https://docs.livekit.io/transport/self-hosting/deployment/) |
| ICE over TCP | missing | `serveICEPeerSettings` enables one UDP network type | [Port 7881](https://docs.livekit.io/transport/self-hosting/ports-firewall/) |
| Media on a private network address | implemented | Opt-in `HAMI_SFU_ICE_PRIVATE_NETWORK` (`validateServeICEConfig`, `privateICEInterfaceFilter`); `TestServePrivateNetworkDeliversMedia` on one machine, not between two devices. IPv6 has configuration tests only | [`rtc` address settings](https://raw.githubusercontent.com/livekit/livekit/v1.14.1/config-sample.yaml) |

### Scale and operations

| Capability | Hami | Repository evidence | LiveKit documentation |
|---|---|---|---|
| Rooms spread over several servers | missing | `multinode_prototype_test.go` is test-only; `sfu-cascade` runs inside one process | [Distributed, one node per room](https://docs.livekit.io/transport/self-hosting/distributed/) |
| Room capacity on a server host | unverified | Admission limits in `limits.go` are not measured capacity; T05 is PARTIAL | [Published benchmark, 16-vCPU VM](https://docs.livekit.io/transport/self-hosting/benchmark/) |
| CPU per viewer on Linux | unverified | BLOCKED: no Linux host. Procedure in [load-test.md](./load-test.md#linux-server-cpu-hami-and-livekit) | [Published benchmark, 16-vCPU VM](https://docs.livekit.io/transport/self-hosting/benchmark/) |
| Ingress (RTMP, WHIP) | missing | `whip_prototype_test.go` is test-only | [Ingress service](https://docs.livekit.io/ingress/) |
| Egress (HLS, RTMP, file) | missing | `cmd/hami-packager` converts finished files only | [Egress service](https://docs.livekit.io/egress/) |
| Recording | missing | `recording_prototype_test.go` is test-only | [Egress service](https://docs.livekit.io/egress/) |
| Webhooks | missing | Only a simulation in `admin_test_helpers_test.go` | [Webhooks](https://docs.livekit.io/intro/basics/rooms-participants-tracks/webhooks-events.md) |
| SIP | missing | No SIP code | [SIP service](https://docs.livekit.io/transport/self-hosting/sip-server/) |
| Metrics | implemented | Prometheus `/metrics` and `/stats`; `TestPrometheusMetricsExposeForwardingAndResourceSignals`, `TestBrowserMetricsRouteRequiresAdminAuthentication` | [`prometheus` port](https://raw.githubusercontent.com/livekit/livekit/v1.14.1/config-sample.yaml) |
| Health check | implemented | `/health`; `TestClusterDHealthReportsNotReadyOnFailingDependency` | Not found in the pages read |
| Shutdown without dropping calls | missing | Requests in progress are answered (`TestServeAnswersRequestsInProgressWhenStopped`), then `shutdownServeHTTP` closes all rooms at once | [Active rooms finish first](https://docs.livekit.io/transport/self-hosting/distributed/) |
| Deployment packages | partial | `Dockerfile`, systemd units and a Caddy example in `deploy/`; no Helm chart or generated VM setup, and no production rollout evidence | [VM](https://docs.livekit.io/transport/self-hosting/vm/); [Kubernetes](https://docs.livekit.io/transport/self-hosting/kubernetes/) |
| Developer documentation | partial | `docs/api.md`, `openapi.yaml`, `docs/sdk.md`, `llms.txt`; covers the browser and HTTP only | [Documentation](https://docs.livekit.io/) |

`HamiDirectPeer`, `HamiPeerTree` and `HamiLiveState` are experimental helpers
outside this comparison. LiveKit's Agents framework is outside Hami's mission.

## Engineering advantage ledger

**Updated:** 25 December 2026. This is the only list of ideas that could make
Hami cheaper, faster or simpler than LiveKit. Add new ideas here, not in a new
file. Ideas outside the active track also need a row in the T10 table of
[MASTER-TRACK.md](./MASTER-TRACK.md).

| Class | Meaning |
|---|---|
| **PROVEN** | Measured on the target platform against the named baseline, at least three runs, reviewed |
| **STRONG EVIDENCE** | Implemented and measured, but only on one Mac over loopback |
| **PROMISING** | Source code and prior art support it; no controlled measurement of the benefit |
| **UNTESTED** | An idea with a stated experiment |
| **REJECTED** | Measured or analysed, and not worth doing now |
| **UNSAFE** | Would weaken security, isolation or media quality |

Nothing here is PROVEN: there is no Linux server, separate load generator or
second network yet. None of these results may be quoted as "faster than
LiveKit" outside this page.

### The five most important opportunities

#### 1. Start viewers from the shared packet history — STRONG EVIDENCE, implemented

- **Problem:** a video viewer needs a keyframe. An SFU normally asks the
  publisher for one and waits. In a mass join, every extra keyframe also costs
  every other viewer bandwidth and quality.
- **LiveKit:** a new subscriber asks for a keyframe every 200 to 1,000 ms until
  one arrives (`keyFrameRequester`, `pkg/sfu/downtrack.go`), and a layer passes
  on one request per 500 ms to 1 s (`pli_throttle`). No replay of cached
  packets was found in `downtrack.go`, `receiver_base.go` or `buffer_base.go`
  at v1.14.1.
- **Hami:** each video track already keeps its last 2 seconds of packets, once,
  for loss repair. A viewer now gets the newest keyframe and everything after it
  from there. If that is more than a short way behind, the viewer watches in real
  time and jumps to live video at the next keyframe, so a join never needs more
  than the video's own bitrate for long. Keyframe requests are merged per track.
  Owners: `startFromHistory`, `skipTo`, `keyframeCursor`,
  `requestWantedKeyframe` (`main.go`).
- **Prior art:** Janus Streaming (`bufferkf`) and ZLMediaKit keep keyframes or
  GOPs. The difference here is pacing, loss repair during the catch-up, and
  timestamps that follow the sending time.
- **Results:** see [viewer start](./per-viewer-memory-budget.md#viewer-start-from-shared-history--25-dec-2026)
  and [pauses on slow networks](./per-viewer-memory-budget.md#pauses-on-slow-networks--25-dec-2026).
- **Costs and risks:** no extra memory; one more state per viewer. A viewer can be
  up to about 1.5 s behind for its first second. If no keyframe comes, it asks for
  one after a second. H.264 only. The first version sent the history at twice real
  time, which overfilled slow links; that is corrected.
- **Still needed:** a Linux host, a real network and a phone. A mass join at the
  1,000-viewer stage would test the main claim.

#### 2. Fewer goroutines and sockets per viewer — STRONG EVIDENCE, implemented

- **Problem:** a viewer's server-side connection only sends, but it ran the
  workers for received media. On an advertised address it also opened three
  wildcard mDNS sockets.
- **LiveKit:** mDNS is off by default. Its sample configuration gives the same
  reason: every connection processes every mDNS message.
- **Hami:** viewer connections use `newServeAPI(settings, false)`; the negotiated
  session is the same. Lookups stay on where they help and are off on a host
  that owns its public address (`serveMDNSMode`).
- **Results:** 23.6 to 15.5 goroutines and 4.1 to 1.0 UDP sockets per viewer, and
  about 0.1 MB less memory. CPU did not change measurably. See
  [connection cost](./per-viewer-memory-budget.md#connection-cost--25-dec-2026).
- **Limit:** behind a one-to-one NAT, as on many cloud hosts, the server cannot
  know whether clients share its network. Lookups stay on there, and the gain is
  only 23.6 to 20.6 goroutines.
- **Still needed:** the effect at 1,000 viewers on Linux.

#### 3. One UDP port and visible connection failures — PROMISING, half implemented

- **Problem:** a blocked UDP port or a wrong address is an easy mistake when
  someone first installs an SFU, and in Hami it used to be silent. Each connection
  also needs its own port, so an operator must open thousands.
- **LiveKit:** the same port range by default, with an optional single UDP port
  (`udp_port`), TCP fallback on 7881 and embedded TURN/TLS. It is ahead here.
- **Hami now:** the SDK reports `CONNECTION_FAILED` and backs off; a join without
  a free port gets HTTP 503; `serve` warns when the port range is smaller than
  its limits.
- **Not done:** all media on one UDP port. Pion has a UDP mux, but every
  connection then shares one socket with one lock and one kernel buffer, which
  opportunity 4 would have to solve first.
- **Decision:** defer the single port until the Linux send path is measured.

#### 4. Send one viewer's frame with one system call on Linux — UNTESTED, prepared

- **Hypothesis:** with UDP GSO, the packets of one frame for one viewer go to
  the kernel in one call. On this Mac, 93 % of the server's CPU time in a loopback
  profile was in the send call.
- **LiveKit:** batches writes only as an option that is off by default
  (`batch_io`), and it delays packets by up to 2 ms.
- **Prior art:** Janus authors report large gains from GSO; mediasoup tried
  `io_uring` and removed it. libwebrtc sends at most 64 equal segments to one
  destination and falls back when the kernel answers `EIO`.
- **Unknown:** whether the send call dominates on Linux too. A profile must come
  first. At 1.2 Mbps and 30 fps a frame has about five packets, so the gain is
  bounded; keyframes gain most.
- **Experiment:** [Linux send path](./load-test.md#linux-send-path-experiment-prepared-not-run).
- **Decision:** defer. No benchmark code before a Linux host exists. The earlier
  send limiter stays unshipped.

#### 5. Do not send what nobody hears or sees — PROMISING, two parts implemented, both opt-in

- **Problem:** cost follows packets. Ten microphones in a room send 500 audio
  packets per second to every viewer, even when one person speaks.
- **LiveKit:** ahead: Opus DTX is on by default (`dtx: true` in the client
  defaults), and it can pause layers nobody watches (dynacast) and follow the
  size and visibility of the video element.
- **Hami now:** the `opusDTX` option of the SDK, off by default. In Chromium, a
  silent microphone went from 50 to 4.7 packets per second, and speech for half
  of the time from 50 to 32 (three runs, equal to 0.1). With `pauseUnwatched`, also
  off by default, a publisher stops sending video layers that no viewer needs. An
  unwatched camera went from about 2 Mbps to 0. With three simulcast layers the
  publisher sent 23 % less when nobody watched the middle one, and 87 % less when the
  only viewer had a slow link.
  See [the measurements](./per-viewer-memory-budget.md#pausing-unwatched-video--25-dec-2026).
- **Compared with LiveKit (source of v1.13.11 and client v2.26.3, not measured):**
  the same idea, the same 5 s delay, and the lowest layers stay on in both. Hami
  asks the publisher to resume before the viewer has its answer and repeats a pause
  every 5 s; a pause that is not repeated ends after 15 s. LiveKit's message is not
  repeated on a timer; it is sent again after a publisher's new answer. LiveKit also
  pauses for hidden video elements and covers backup codecs and Firefox. This is
  **parity work, not an advantage**.
- **Not done:** pausing video that is subscribed but hidden, native SDKs, and
  lowering the rate for a viewer with one rendition and a bad connection.
- **Decision:** keep it opt-in until a phone and a real network have been tested.

### Impact, effort and acceptance

| | 1. Viewer start | 2. Connection cost | 3. One port, visible failures | 4. Linux send path | 5. Send less |
|---|---|---|---|---|---|
| Baseline | Same tree without it; LiveKit 1.14.1 | Same tree without it | Silent failure | One call per packet | Every packet to everyone |
| Target workload | Mass join, bad links | Many viewers per host | First deployment | Large rooms at steady state | Many microphones; hidden tiles |
| CPU | Fewer keyframes to encode and send | Not measurable at 40 viewers | None | Expected lower | Lower, with packets |
| Memory | None | About 0.1 MB less per viewer | None | Unknown | None |
| Network | Fewer keyframes; no burst on slow links | None | None | None | Lower |
| Quality | Faster start; fewer pauses on bad links with the repair wait | None | None | Must not add delay | Voice only for DTX; the first viewer after a pause waits for one keyframe |
| Security | None found | Fewer open sockets | Errors name no address | Review needed | Only the server decides; the message needs a publish token |
| Effort | Done | Done | Medium for one port | High | Medium |
| Regression risk | Medium | Low | Low; high for one port | High | Medium |
| Accepted when | 500 joins on Linux: median first frame lower than LiveKit's in 3 runs, no added freezes on a clean link | Lower goroutines, sockets and RSS at 1,000 viewers, same delivery | A blocked port is reported within 30 s on a real network | [Limits here](./load-test.md#linux-send-path-experiment-prepared-not-run) | Hidden video costs no viewer bandwidth and returns within 500 ms |

### Other ideas

| Idea | Class | Reason |
|---|---|---|
| One copy of the packet history per track instead of per viewer | STRONG EVIDENCE | Implemented earlier; loopback memory per viewer 0.36 MB, against 1.23 MB for LiveKit 1.14.1. See [per-viewer memory](./per-viewer-memory-budget.md#serve-mode-with-live-media--25-dec-2026) |
| Limit concurrent sends to a few goroutines | REJECTED for now | Helped only on macOS loopback; a blocked send could delay healthy viewers |
| Pion's `BatchConn` per viewer | REJECTED | Hides send errors, has one flushing goroutine and adds delay |
| `io_uring` for sends | UNTESTED | No benefit shown for this workload elsewhere; kernel and security limits |
| Several sending sockets with `SO_REUSEPORT` | UNTESTED | Needs a single-port design and Linux |
| Origin and edge servers with one packet stream between them | UNTESTED, parked for T08 | The best route past one server's limit. Traffic between servers would grow with servers, not with viewers |
| Relaying through viewers (`HamiPeerTree`) | REJECTED as default | Quality depends on strangers' uplinks and exposes their addresses |
| Turning off SRTP replay protection or encryption | UNSAFE | Forbidden by `AGENTS.md` |
| Lower bitrate, frame rate or history to look cheaper | UNSAFE | Hides cost as quality loss |

### Research questions

| Question | Evidence in Hami today | Is something better realistic? |
|---|---|---|
| More packets per CPU second | About 320 ns and no allocation per packet before encryption; the send call dominates on macOS | Yes, on Linux (opportunity 4) |
| More viewers per GB | 0.36 MB per loopback viewer; opportunity 2 lowers the fixed part | A little; the kernel's socket buffers and DTLS state remain |
| Fewer allocations and copies | One shared payload, one pooled header per viewer | No large gain left |
| Fewer kernel operations | One send call per packet per viewer | Yes (opportunity 4) |
| Use of all cores | One worker per viewer, scheduled by Go | Unknown without Linux |
| Cost per PeerConnection | 15.5 to 20.6 goroutines, 1 to 4 sockets | Only by changing Pion |
| Very large rooms | Not measured above 150 viewers | Mass joins: yes (opportunity 1). Steady state: opportunity 4 |
| Retransmission | Shared history, redundant repair, bounded queues | Forward error correction for bad links: untested |
| Recovery | Keyframe requests merged per track | Done; a real lossy network is still missing |
| Bandwidth and CPU against quality | REMB and loss for simulcast only | Yes (opportunity 5); a send-side estimate is a T04 gap |
| Traffic between servers | None: one process | T08 |
| Hierarchical delivery | In-process cascade prototype | T08 |
| Infrastructure | One binary, no database or Redis | Already simple; LiveKit needs Redis only for several nodes |
| Low-cost hardware | Not measured | Needs the named low-end PC |
| Deployment | Binary, systemd units, port checks | Yes (opportunity 3) |
| Cost per viewer-minute | Only bandwidth can be calculated; see [cost comparison](./cost-comparison.md) | Needs Linux CPU numbers |
| One-room broadcast | 10 publishers and 5,000 viewers is the target, not a result | Opportunities 1, 4 and T08 together |
| Simpler integration | Token, publish and subscribe in the browser SDK | Yes: LiveKit has far more SDKs |

### References

Read on 25 December 2026. The T09 baseline stays frozen at LiveKit v1.13.11.

| Source | Version | Used for |
|---|---|---|
| [LiveKit server](https://github.com/livekit/livekit) | v1.13.11 and v1.14.1 | `pkg/sfu/downtrack.go`, `receiver_base.go`, `buffer/buffer_base.go`, `config-sample.yaml` |
| [LiveKit browser client](https://github.com/livekit/client-sdk-js) | `main` on that day | `src/room/defaults.ts` |
| [Pion](https://github.com/pion/webrtc) | webrtc 4.2.26, ice 4.4.8, interceptor 0.1.51 | Binding order, interceptors, mDNS |
| [Linux UDP GSO](https://www.kernel.org/doc/html/latest/networking/segmentation-offloads.html) | current documentation | Opportunity 4 |
| [RFC 4585](https://www.rfc-editor.org/rfc/rfc4585), [RFC 5104](https://www.rfc-editor.org/rfc/rfc5104), [RFC 6285](https://www.rfc-editor.org/rfc/rfc6285) | final | Feedback and fast joins |
| Janus, mediasoup, SRS, ZLMediaKit | source and documentation of that day | Prior art for keyframe caches and sending. Read in summary only; check the source before quoting |

## Whole-platform score against self-hosted LiveKit

**Current engineering maturity estimate: 3.4/10.**

This is not a matched benchmark and not an objective quality measurement. It reflects the whole self-hosted platform surface, including remote connectivity, supported SDKs, ingress/egress, multi-node service, RTC breadth, operations, security and ecosystem.

The local SFU and test harness are meaningful foundations. The major deductions are for missing or unintegrated remote product paths, not for lack of code files. LiveKit's official self-hosting matrix includes realtime media/data, deployed Ingress and Egress services, SIP, Agents framework, webhooks, distributed deployment and a broad SDK set. See https://docs.livekit.io/transport/self-hosting/.

**6/10 is not claimed.** The minimum acceptance gates are in the scorecard and change order in the Hami Systems foundation package; in this repository, the immediate missing proof is a real remote WebRTC/TURN path.

## Non-negotiable evidence rules

1. Loopback and synthetic tests remain `TESTED_LOCAL`; they never become `TESTED_REMOTE`.
2. A source file or helper is not an integrated product capability.
3. A handler handshake is not proof that media reaches the room router.
4. Logical room reassignment is not live-session recovery.
5. File-based packaging is not live egress.
6. A successful CI run proves the tested commit passed CI, not production readiness.
7. Never award 6/10 until the exact gates and matched product comparison pass.
