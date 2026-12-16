# Low-end tier proof - 2026-12-15

This is Chrome/Mac emulation only. It does not prove a physical 1GB/3GB Android device.

| Tier | Run | Timed FPS | P99 frame interval | Resolution | CPU throttle | Network emulation | ICE candidates | Verdict |
|---|---:|---:|---:|---|---:|---|---|---|
| full | 1 | 29.9967 | 50.1 ms | 720x1280 | 1x | none | srflx/host/prflx | PASS emulated |
| full | 2 | 29.9913 | 50.1 ms | 720x1280 | 1x | none | host/srflx/prflx | PASS emulated |
| low-3g | 1 | 29.9943 | 50.1 ms | 720x1280 | 4x | 512 Kbps down / 256 Kbps up / 150 ms | srflx/host/prflx | PASS emulated |
| low-3g | 2 | 29.9949 | 50.1 ms | 720x1280 | 4x | 512 Kbps down / 256 Kbps up / 150 ms | host/prflx/srflx | PASS emulated |

Measured chat: exact viewer-to-host text is retained by raw host SSE and exact host-to-viewer text was received by the viewer browser.
Not measured: physical battery, thermal state, 1GB RAM, 2G/4G, crash resume, mobile decode hardware, audio/poster fallback, data NPR UI, and 300-stage egress.
