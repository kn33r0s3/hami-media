# Hami Live product-ready gate — 2026-12-15

Status is PASS or FAIL. No claim is promoted by a sandbox/model-only row.

| Gate | Status | Raw evidence / blocker |
|---|---|---|
| Hami Live imports hami-media-client only | PASS | package.json file dependency and hami-live-entry.js import boundary. |
| Browser app suite | PASS | 32/32 Hami Live backend; 76/76 SDK suite. |
| Browser portrait host/viewer | PASS synthetic/loopback | 389 decoded frames, 29.9955 fps, 720x1280, p99 50.1 ms. |
| Chat exact-once live both ways | PASS (local browser, twice) | 16 Dec rebuilt-bundle test: both host and viewer sent 20 and received 20 unique IDs in each of two runs; `duplicate_events=0`, `max_copies=1`. The 16 Dec launch pack and LIVE-CHECKLIST M-05 record the result; raw `chat-fixed-bundle-run1.log` / `chat-fixed-bundle-run2.log` are referenced there but are local/untracked, not archived in this repository. This closes the documented local 20+20 check only; it is not public-network chat proof. |
| Co-host live 2/5/10 decode | FAIL | Seat 10/11th live pass; no 2/5/10 browser media run twice. |
| Public off-LAN signaling/media | FAIL | Quick Tunnel DNS/HTTP 000; public UDP/TURN separate-network not proven. |
| TURN relay selected-pair | FAIL | Coturn relay-only browser did not discover a video track. |
| Low-end device 8 metrics | FAIL | Chrome 3G emulation pass twice; no 1/2GB Android battery/thermal/crash proof. |
| 300 exact-mix ramp | FAIL | No two-run decoded-only stages and swapout-zero evidence. |
| SFU/server restart | PASS loopback twice | Separate browser server-restart run2 pass plus first run evidence. |
| Fresh APK build | PASS | 926468 bytes, SHA-256 cd71545b737cd8297b4db07eb2cfb7faa1869a0a086d3121a10de519ec6bbb28. |
| APK install/emulator/device | FAIL | No adb device and emulator binary absent. |
| Secret/placeholder scan | PASS | .env names and server-only key fields; no secret values in evidence. |
| README/morning portrait docs | PASS | canonical README, proof table and morning steps present. |
| Source manifest/leak | PASS | source manifest PASS; leak 330/0. |


## Build artifact classification update — 2026-12-17

- The normal CI Android artifact is an **unconfigured developer shell**. It compiles the WebView app and package bundle but embeds no `HAMI_LIVE_API_ORIGIN`; it is not a connected customer-installable Hami Live build.
- The connected test APK workflow is manual-only and requires an explicit HTTPS app-backend origin. It fails before build unless `/api/health` reports app, Hami Media, public ICE and TURN configuration as enabled.
- No connected test APK or Android-device media acceptance is claimed by this workflow change. Public UDP/TURN reachability and real cross-network audio/video remain separate acceptance gates.


## Durable app-session slice — 2026-12-17

- Hami Live persists SHA-256 hashes of app-session bearer tokens with user ID and expiry in its existing JSON app store. Raw bearer values are not written to disk.
- Older schema-v1 stores migrate additively by receiving an empty `sessions` array; existing accounts, rooms and memberships are retained.
- Session issuance enforces the existing 50,000 active-session cap against persisted rows; logout removes the persisted hash.
- Integration coverage restarts the app backend and verifies the previous session still resolves, then verifies logout revokes it.
- Scope remains a single-process JSON demo store. This does not provide multi-instance consistency, transactional SQL durability, account recovery, email verification, MFA, or production identity certification.

## Simultaneous multi-host viewer-stage implementation — 2026-12-17

- Hami Live's viewer screen renders up to ten active publishers in a responsive stage grid.
- The stage uses one receive-only `HamiClient` subscription and one viewer PeerConnection, carrying up to twenty selected tracks across ten publishers (one video and one audio track per host). The room-directory client remains separate for room events and chat.
- Each remote track is mapped using HamiClient's exact transceiver-to-selected-track metadata, so two publishers may reuse the same track ID without their feeds being mixed or relying on sequential MID numbering. Stage audio remains muted by default and the viewer can enable all feed audio together.
- The SDK, serve-mode request validator and OpenAPI schema share a 20-track ceiling. Focused SDK and Go tests cover exactly 20 accepted tracks and reject 21; the loopback SFU integration test exercises ten publishing PeerConnections and one viewer receiving all twenty tracks.
- This consolidated topology removes the former ten-viewer-PeerConnection multiplier. It does not reduce media bitrate or forwarded track fanout: 5,000 viewers watching ten camera/microphone pairs still imply up to 100,000 viewer-side track subscriptions. The 5,000-viewer target remains unproven.
- **Evidence remains FAIL for real multi-host app acceptance:** CI/loopback coverage is not the same as a browser 2/5/10-host live decode run. Separate-device, public-network and TURN media acceptance remain required.


## Consolidated ten-host media subscription — 2026-12-17

- Replaced ten separate stage receive PeerConnections with one HamiClient subscription per viewer-stage session.
- The one connection negotiates up to twenty tracks (ten publisher video + ten publisher audio). The existing directory client still owns room membership/events/chat.
- Added a ten-publisher/twenty-track Go SFU signaling-and-forwarding integration test and exact-boundary Go/SDK validation. Read the exact commit's Actions run before treating these tests as passed.
- This change reduces connection count and SDP/ICE overhead; it does not reduce encoded bitrate, egress or track fanout. No 5,000-viewer capacity claim is made.


## Connected APK control-plane readiness hardening — 2026-12-17

- The backend mints Hami browser tokens rather than legacy tokens, so HamiClient receives TURN REST URL/username/credential claims when the shared TURN secret is configured.
- `/api/health` signs a short-lived token for a real room returned by the authenticated admin API, then calls that room's protected `/members` endpoint. A signer/SFU key mismatch, missing room, wrong token format or rejected subscribe role sets `mediaConfigured=false`.
- Added tests for browser-token CLI arguments, authenticated room membership readiness, and fail-closed behavior when the SFU rejects the probe token.
- This is control-plane/HMAC validation only. UDP reachability, TURN listener reachability, relay allocations and real remote media remain separate acceptance gates.

## Evidence reconciliation update — 2026-12-17

- The 15 Dec chat failure is retained as historical evidence from the first bundle/callback attempt. It was superseded for the specific live 20+20 exact-once gate by two rebuilt-bundle runs on 16 Dec.
- Both runs recorded 20 messages sent and 20 unique messages received on each side, `duplicate_events=0`, and `max_copies=1`. The result is recorded in `LAUNCH-0600-20261216.md` and M-05 of `LIVE-CHECKLIST-20261215.md`; the two raw run-log paths are named there but are not tracked in GitHub.
- This does not close the independent 2/5/10 co-host media, public-network, TURN relay, physical Android, 300-viewer ramp, or capacity gates. Those rows remain FAIL/BLOCKED.