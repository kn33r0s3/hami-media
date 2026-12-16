# Multi-room / multi-publisher topology proof - 2026-12-15

Mac status: PASS or FAIL only. Sandbox numbers are assumptions, not Mac measurements.

| Topology | Status | Evidence / blocker |
|---|---|---|
| 1 room x 1 publisher x 1 viewer | PASS | LAN browser 720x1280, ICE connected, 29.996 fps, p99 50.1 ms. |
| 1 room x 1 publisher x 300 viewers | FAIL | no 300 real/headless two-run decoded mix. |
| 1 room x 10 publishers x 300 viewers | FAIL | no 10-publisher/300-viewer live run. |
| 1 publisher across 2 rooms | FAIL | no timed browser proof in two rooms twice. |
| 5 concurrent rooms x 1 publisher/viewer | PASS unit/loopback twice | five-room churn test count=2. |
| 10 concurrent rooms | FAIL | no 10-room live browser media twice. |
| 30 concurrent rooms | FAIL | no 30-room live browser media twice. |
| 10 rooms x 10 publishers x 20 viewers | FAIL | no egress/queue/RSS live proof twice. |
| 2/5/9/10 featured publisher grid | FAIL | no live featured/thumb egress and fps twice. |
| Publisher join/leave mid-room | FAIL | no live join/leave while other publishers stay twice. |
| Host drop one room, others live | FAIL | no multi-room host-drop isolation twice. |
| Cross-room chat/media/token | PASS unit/FAIL live | RTP/RTCP isolation pass twice; cross-room live chat/media not proven. |
| Room publisher cap plus 11th | PASS app/FAIL SFU live | app 10/11th 409 pass; live SFU 11th browser publisher not measured. |
| Viewer cap/admission | FAIL | no live per-room viewer ceiling twice. |
| Simulcast layer policy | FAIL | no real featured/thumb layer switch twice. |
| Slow viewer in multi-pub room | FAIL | unit slow-viewer policy twice; no browser media proof. |
| Duplicate publisher identity | FAIL | no live duplicate-identity same-token run twice. |
| Publisher without viewer | FAIL | no Mac live ingress-only TTL run twice. |
| Viewer without publisher | FAIL | no Mac viewer idle-TTL run twice. |
| Empty room TTL | FAIL | no live reaper run twice. |
| Room name collision | FAIL | no live collision/recreate run twice. |
| Rapid create/delete churn | PASS unit/loopback twice | concurrent room churn and room-manager churn pass. |
| Token for deleted/recreated room | FAIL | no generation/fencing live proof twice. |
| Token replay cross-room | PASS live | wrong-room and wrong-token probes 401. |
| Room split-brain/clock/NTP | FAIL | no two-host or clock-step proof. |
| TURN expiry/NAT rebind | FAIL | coturn relay-only browser no track. |
| Soak leak slope | FAIL | no >=10-minute two-run live proof. |
