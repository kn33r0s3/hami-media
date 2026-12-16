# All-patterns proof matrix - 2026-12-15

Status is only PASS or FAIL. There are no NOT-RUN rows. Sandbox-model-only items are FAIL on the Mac proof bar until two Mac runs exist.

| Pattern | Mac status | Raw evidence / blocker |
|---|---|---|
| guest signup/login/duplicate join | PASS | 32/32 app suite and live negative-seats JSON. |
| room create/list/join/leave | PASS | app live room API and browser leave/drop run. |
| host portrait publish | PASS | 720x1280, 29.996 timed fps, 390 decoded frames. |
| co-host decode/mute/isolation | FAIL | seat approval live pass; both-cohost media not exercised. |
| seat 10 and 11th reject | PASS | live 10 joins, 9 approvals, 10th 409. |
| seat release | FAIL | no live leave-release browser proof. |
| late join TTFF | FAIL | no 10-trial p95 TTFF. |
| mute/unmute A/V | PASS | live host mute result both toggled. |
| host clean/abrupt drop | PASS/FAIL | clean drop pass; abrupt kill no co-host continuity. |
| viewer warm rejoin | FAIL | no LAN/srflx/TURN median rejoin twice. |
| chat exact-once 20+20/rejoin x3 | PASS unit / FAIL live | SDK exact-once test pass; raw host SSE plus viewer exact pass, live cross sender callback partial. |
| wrong room/token/expired/duplicate | PASS | live 401/401/401 and duplicate same user. |
| room full/empty eviction/session expiry | FAIL | no live 10 active-publisher/full/TTL probe twice. |
| refresh/old token reuse | FAIL | no live refresh rotation run twice. |
| slow viewer bounded queue | PASS unit / FAIL live | slow-viewer policy test twice; no 60s browser stall twice. |
| fast viewer unaffected | FAIL | no 10-trial fast/slow browser p95. |
| PLI coalesce/storm | FAIL | no 300-join PLI burst twice. |
| simulcast layer switch | FAIL | no real layer switch twice. |
| hidden-tab pause | FAIL | no visibilitychange decode pause twice. |
| chat DOM cap | FAIL | no 200-node live DOM soak twice. |
| Memory Gate sensor | PASS unit / shadow FAIL | parser 3/3; JSONL baseline captured, no induced-pressure/shadow prediction twice. |
| Memory Gate ladder | FAIL | no firing and recovery twice. |
| zero-swap gate | FAIL | no two-stage swapouts-delta0 pass. |
| admission control | FAIL | no live budget/admission two-run proof. |
| room byte budget | FAIL | no live net-clear/keyframe-bypass proof. |
| 300 staged ramp | FAIL | no exact-mix live stage 10/25/50/100/200/300 twice. |
| soak >=10 min | FAIL | no 10-minute live media JSONL twice. |
| LAN second tab | PASS | 192.168.254.32 LAN browser proof. |
| phone LAN/adb | FAIL | adb has no device attached. |
| srflx candidate | PASS | Chrome candidate type srflx plus host/prflx. |
| coturn relay candidate | FAIL | relay-only browser run did not discover a video track. |
| public tunnel | FAIL | Quick Tunnel DNS resolved 0 in 12+12 retries. |
| public UDP separate network | FAIL | no independent host/network viewer. |
| APK fresh sha | PASS | 926468 bytes, SHA-256 cd71545...c6bbb28. |
| APK install/emulator/device | FAIL | no adb device or emulator listed. |
| Android bg/fg | FAIL | no device/emulator run twice. |
| network switch/reconnect | FAIL | no independent network switch run twice. |
| backend restart | FAIL/partial | existing loopback server process recovery historical evidence, not two fresh Order-4 runs. |
| SFU restart | PASS unit/live browser | server-restart browser run 1/2 pass, 2/2 result needs separate evidence; run2 passed. |
| topology: cross-room RTP/RTCP isolation | PASS unit/loopback twice | `topology-owner-tests-order5.log` count=2 pass. |
| topology: concurrent five-room churn | PASS unit/loopback twice | `topology-owner-tests-order5.log` count=2 pass. |
| topology: production signaling scale | PASS unit/loopback twice | `topology-production-scale-order5.log` pass. |
| topology: rapid room create/join/leave/delete | PASS unit/loopback twice | `topology-churn-order5.log` pass. |
| topology: single publisher/multi-room browser decode | FAIL | cross-room unit pass; no timed two-room browser decoded-fps run twice. |
| topology: 2/5/10 publishers one room | FAIL | no live co-host 2/5/10 browser decode run twice. |
| topology: 5/10/30 concurrent rooms | FAIL | no real browser 5/10/30-room decode mix twice. |
| topology: duplicate publisher same identity | FAIL | no live duplicate-identity rejection run twice. |
| topology: publisher/viewer/empty-room unknowns | FAIL | no live negative matrix twice. |
| session expiry/refresh | FAIL | no live 401 refresh + old token reuse twice. |
| eviction/TTL | FAIL | no live room/session TTL run twice. |
| PLI/keyframe late join | FAIL | no TTFF ten-trial p95 run twice. |
