# Hami Media capability status

**Reviewed:** 17 December 2026
**Reviewed code commit:** `fedb6da88e2a7bca7f509a430e64c24b7369b426`.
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
| Public ICE configuration | IMPLEMENTED | TESTED_LOCAL / NOT TESTED_REMOTE | Address and bounded UDP range are production-wired; a local Pion gather now verifies the advertised host candidate and port range. Remote reachability is unverified. |
| TLS termination / hardened public edge | NOT IMPLEMENTED in the media server | BLOCKED / external boundary required | Place signaling behind a separately configured HTTPS reverse proxy. Production deployment is not established. |
| Browser client | IMPLEMENTED (experimental) | TESTED_LOCAL / partial; remote gate BLOCKED | Exact-main CI #408 passed token expiry/refresh, `serve` restart, UDP interruption, and aggregate terminal-failure recovery in headless Chromium through the production handlers. In the aggregate case HamiClient recovered after aggregate `connectionState=failed` while ICE was `disconnected`. The separate non-gating authenticated `binding-reject` diagnostic rejected 166 STUN Binding requests but Chromium still never emitted native `iceConnectionState=failed`; no ICE-specific recovery pass is claimed. Same-host synthetic media only, not public-network, 720p/mobile hardware, or production certification. The second-device/separate-network gate remains NOT TESTED/BLOCKED; owner approval 7.9 for real-phone/mobile-data field testing is absent. |
| Hami Live application example | IMPLEMENTED | TESTED_LOCAL / partial | The Android/WebView sample imports the root `hami-media-client` package; app backend, account/room/token orchestration, owner/co-host policy, chat and client-only media integration have local tests. Two rebuilt-bundle local browser runs passed live bidirectional 20+20 chat exact-once (20 unique IDs sent/received each side; zero duplicate events). Exact-main CI #408 passed app integration and package-boundary checks. The JSON store and single-process sessions remain demo-only; one Hami Media server is configured. The CI APK is an unconfigured developer shell; the separate manual connected-APK workflow requires a deployed HTTPS origin and configuration health checks. Real 2/5/10 co-host browser decode, public media, phone installation, production identity/database and production readiness are not established. |
| Native iOS / Android / Flutter / React Native SDKs | NOT_IMPLEMENTED | NOT_IMPLEMENTED | No native platform SDKs are shipped. The Hami Live Android deliverable is a WebView app shell importing the browser `hami-media-client` package; it is not a Kotlin-native WebRTC SDK. |
| Simulcast / RID selection | IMPLEMENTED (experimental) | TESTED_LOCAL | REMB-based H.264 path has deterministic tests; browser decode continuity and TWCC adaptation are not verified. |
| WHIP handler | IMPLEMENTED (prototype) | TESTED_LOCAL handshake only | SDP handler exists, but it is not wired into the room router; no end-to-end WHIP media ingest. |
| RTMP / SRT ingest | NOT_IMPLEMENTED | NOT_IMPLEMENTED | No live ingest service. |
| Offline HLS/CMAF packager | IMPLEMENTED | TESTED_LOCAL | Standalone file-based Annex-B H.264 packager; not live room egress. |
| Recording helpers | IMPLEMENTED (prototype) | TESTED_LOCAL helper tests | Consent, segment bookkeeping, MP4 remux and retention/deletion helpers exist; not wired to a live media tap/control API. |
| Live Egress / recording service | NOT_IMPLEMENTED as an integrated service | NOT_IMPLEMENTED end-to-end | No live room-to-HLS/MP4/RTMP service. |
| Multi-node registry / placement | IMPLEMENTED (prototype) | TESTED_LOCAL | In-memory registry, heartbeat, logical room placement and recovery tests; no cross-host control/data plane or durable shared state. |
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
