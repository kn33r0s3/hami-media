# Hami Live discoveries - 2026-12-15

The entries below are measured or UNTESTED evidence labels, not world-new claims.

| ID | Status | Claim | Evidence | Next gate |
|---|---|---|---|---|
| D-101 | UNTESTED | Room byte budget and over-budget rejection keep RSS flat. | Sandbox model only. | Mac measured per-viewer bytes, then admission/budget ramp twice. |
| D-102 | UNTESTED | Shared frame ring reduces per-viewer memory. | Prototype not implemented. | Only after bounded-queue RSS proof. |
| D-103 | MEASURED | Hami Live 720x1280 portrait host/viewer and fresh APK build are real local artifacts. | `evidence-20261215-night/live/browser-live-order2.log`, `build/apk-order2.txt`. | Real camera/phone install and cross-network viewer. |
| D-104 | MEASURED | Slow-viewer policy has bounded stepped/drop behavior in unit tests. | `evidence-20261215-night/live/slow-viewer-order4-run.log`. | Real stall 60s on browser viewer twice. |
| D-105 | UNTESTED | Admission rejects/degrades before swap pressure. | No Mac ramp pass. | Stage ramp 10/25/50/100/200/300 twice. |
| D-106 | UNTESTED | Cross-tab decode sharing can lower renderer RSS. | No implementation or proof. | Per-tab RSS plus FPS slope twice. |
| D-107 | UNTESTED | Audio/poster overflow mode holds live quality at 300 clients. | Model only. | Exact-mix headless ramp twice. |
| D-108 | UNTESTED | Shared WebRTC infrastructure lowers per-peer RSS. | No Mac slope proof. | Inventory and per-peer RSS measurement twice. |
| D-201 | UNTESTED | Memory Gate derivative sensor predicts pressure before swap. | Parser tests and 10-second JSONL only. | Shadow prediction vs swapout outcome twice. |
| D-202 | UNTESTED | TTE horizons fire before swap. | Sandbox model only. | Induced-pressure test twice. |
| D-203 | UNTESTED | Shedding ladder protects live room while pressure returns. | No live rung proof. | Induced-pressure and 300 mix twice. |
| D-204 | UNTESTED | Cold room/chat state spill reduces hot RSS. | No implementation. | Spill/reload test twice. |
| D-205 | UNTESTED | Working-set sculpting keeps cold pages out of RSS. | No implementation. | Footprint before/after twice. |
| D-206 | UNTESTED | Hidden-tab video shedding lowers tab RSS. | No browser proof. | Visibilitychange run twice. |
| D-207 | UNTESTED | Learned thresholds retire hand thresholds. | No learned dataset. | Two shadow/swapout runs plus external-hog guard. |
| D-208 | MEASURED PROCESS | Swapout-delta >0 is a failed stage. | Checklist and sensor design. | Apply to every future ramp stage. |
