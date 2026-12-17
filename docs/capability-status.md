# Hami Media capability status

**Reviewed:** 17 December 2026
**Reviewed code commit:** `52aef1c1fe985c05189a5b0036e6b2b7cd720996`.
**Exact-main CI:** [run #405](https://github.com/kn33r0s3/hami-media/actions/runs/50074807332) completed successfully on this exact commit; all four jobs succeeded.

The current run's four jobs establish the following repository-local evidence:

- **check:** Go formatting, vet, full normal Go tests, core-package race tests, fuzz smoke, leak scan, source-manifest and architecture-atlas checks; Hami Live backend integration and package-boundary tests; browser SDK tests; and a clean external npm consumer for ESM, CommonJS, and TypeScript.
- **loopback-integration:** FFmpeg WHIP test client, vet/leak checks, and the Go unit plus loopback integration suite.
- **browser-recovery:** headless Chromium exercised token expiry/refresh, Hami `serve` process restart, UDP interruption, and aggregate terminal-failure recovery through the production browser-serving handlers and HamiClient.
- **hami-live-android:** built and uploaded an explicitly **unconfigured developer shell (not connected)**. This is not the connected APK workflow and is not a customer-installable release.

Browser recovery is same-host loopback with synthetic media. The terminal-failure case observed aggregate `connectionState=failed`; native `iceConnectionState=failed` was not observed. CI does not establish public-network media, external TURN relay, physical Android installation, production identity storage, or customer-ready deployment.

The earlier Apple M5 / macOS arm64 measurements below are historical and were not repeated at this review. The 13 December 2026 review and its CI run #320 are also historical; they must not be confused with the exact-main run above. The historical M5 check measured 5,000 empty room identities with zero runtime creations and a 733,456-byte post-GC heap delta (~146.7 bytes/identity), plus 100 empty routers with 1/3 microsecond p50/p95 creation latency. These are empty-registry observations, not active-room or production-capacity guarantees.

This matrix separates code presence from evidence maturity. A component may be implemented and unit-tested without being a working, remotely reachable or production-ready service.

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
| Browser client | IMPLEMENTED (experimental) | TESTED_LOCAL / partial; remote gate BLOCKED | Exact-main CI run #405 passed four headless-Chrome production-path scenarios: publisher/viewer token expiry and refresh, `serve` restart, UDP interruption, and aggregate terminal-failure recovery. Same-host synthetic-media browser evidence only; native `iceConnectionState=failed` was not observed, and the browser-recovery cases do not prove public-network delivery, 720p/mobile hardware, or production readiness. The second-device/separate-network gate remains NOT TESTED/BLOCKED; owner approval 7.9 for real-phone/mobile-data field testing is absent. A full browser/device matrix is not established. |
| Hami Live application example | IMPLEMENTED | TESTED_LOCAL / partial | The Android/WebView sample imports the root `hami-media-client` package; app backend, account/room/token orchestration, owner/co-host policy, chat, and client-only media integration have local tests. Exact-main CI #405 passed the app integration and package-boundary checks. Its JSON store and single-process sessions remain demo-only; it configures one Hami Media server. The CI APK is an unconfigured developer shell, while a separate manual connected-APK workflow requires a deployed HTTPS origin and configuration health checks. Real 2/5/10 co-host browser decode, public media, phone installation, production identity/database, and production readiness are not established. |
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
| CI | IMPLEMENTED | TESTED_LOCAL | Exact-main GitHub Actions run #405 passed all four jobs on commit `52aef1c`: standard checks, loopback integration, browser recovery, and the unconfigured Android developer-shell build. CI is automated repository evidence, not remote media or production certification. |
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
