# Hami Live product-ready gate — 2026-12-15

Status is PASS or FAIL. No claim is promoted by a sandbox/model-only row.

| Gate | Status | Raw evidence / blocker |
|---|---|---|
| Hami Live imports hami-media-client only | PASS | package.json file dependency and hami-live-entry.js import boundary. |
| Browser app suite | PASS | 32/32 Hami Live backend; 76/76 SDK suite. |
| Browser portrait host/viewer | PASS synthetic/loopback | 389 decoded frames, 29.9955 fps, 720x1280, p99 50.1 ms. |
| Chat exact-once live both ways | FAIL | Unit 20+20 pass; live host callback missed viewer exact text after rejoin. |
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
