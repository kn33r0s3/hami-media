# Proof-integrity evidence - 2026-12-15

## Screenshot

- Host screenshot: `evidence-20261215-night/live/demo-host-portrait-order10.png`
- Viewer screenshot: `evidence-20261215-night/live/demo-viewer-portrait-order10.png`
- Host SHA-256: `c006e65b77af12989762623d4202adbb8eed07fd2762f438e506e3767af4e500`
- Viewer SHA-256: `6846b29384a65dfd6fd2c1714b49012c4ec3739fb9abe954c1eca433c58631e6`
- Media kind: fake-canvas
- Network kind: LAN/loopback

## Guarded validator

The proof JSON passed twice with `decodedFrames=389`, `timedFPS=29.9955`, `p99FrameIntervalMs=50.1`, host/viewer ready true and chat receive flags true.
The mutation suite passed twice and rejected target URL, network/media, readiness, frame, fps and chat mutations.

## No false-PASS

- Live host browser callback did not receive viewer exact chat after rejoin: chat remains FAIL live.
- 300 ramp has no exact-mix two-run pass: ramp remains FAIL.
- Coturn relay-only has no track: relay remains FAIL.
- Quick Tunnel DNS/HTTP 000: public remains FAIL.
- No adb device/emulator: device remains FAIL.
