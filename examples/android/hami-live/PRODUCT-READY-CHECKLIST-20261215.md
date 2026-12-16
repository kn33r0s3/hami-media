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
