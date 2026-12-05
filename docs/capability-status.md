# Hami Media capability status

**Reviewed:** 6 December 2026  
**Reviewed main:** `5c6282ec15f74003d35832cfc9bd0730e92116a1`  
**Exact-head CI:** [run 47557097787](https://github.com/kn33r0s3/hami-media/actions/runs/47557097787) — both jobs passed.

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
| H.264 video / Opus audio | IMPLEMENTED | TESTED_LOCAL | This is the verified media profile. Do not imply broad VP8/VP9/AV1 support. |
| Room isolation and lifecycle | IMPLEMENTED | TESTED_LOCAL | Local browser and concurrency tests exist. Sustained remote noisy-neighbour capacity is unknown. |
| HMAC room/identity/role/expiry tokens | IMPLEMENTED | TESTED_LOCAL | Unit and local server tests exist. No pre-expiry revocation mechanism or external penetration test. |
| SRTP replay protection | IMPLEMENTED | TESTED_LOCAL | ON in ordinary builds. Only the explicit test-only build tag disables it. |
| NACK / packet recovery | IMPLEMENTED | TESTED_LOCAL | Local deterministic loss/recovery tests exist; real WAN loss and recovery quality remain unmeasured. |
| TURN relay | IMPLEMENTED | TESTED_LOCAL | In-process relay tests exist. Public NAT and TURN/TLS operation are not remotely verified. |
| Public ICE configuration | IMPLEMENTED | NOT TESTED_REMOTE | Advertised address and bounded UDP range are configurable; remote reachability is unverified. |
| TLS termination / hardened public edge | NOT IMPLEMENTED in the media server | BLOCKED / external boundary required | Place signaling behind a separately configured HTTPS reverse proxy. Production deployment is not established. |
| Browser client | IMPLEMENTED (experimental) | TESTED_LOCAL / partial | Not a supported, versioned SDK with a full browser matrix. |
| Native iOS / Android / Flutter / React Native SDKs | NOT_IMPLEMENTED | NOT_IMPLEMENTED | No platform SDKs. |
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
| CI | IMPLEMENTED | TESTED_LOCAL / CI | Exact reviewed main commit passed both CI jobs, including full Go tests, race tests, fuzz smoke, browser SDK tests and loopback integration. |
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
