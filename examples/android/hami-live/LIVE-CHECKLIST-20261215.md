# Hami Live live-night checklist - 2026-12-15

## Task anchor

- **Track and order:** T06 — Developer SDK, integration, and importability (7/11).
- **Scope clause:** "browser SDK lifecycle/types/entrypoints; install/version discipline; publish/subscribe discovery; per-subscription cleanup; backend token issuer; error semantics; reconnect; vertical-feed/multi-participant examples; browser matrix; deployment contract."
- **Existing owners:** `package.json`, `sdk/web/hami.js`, `sdk/web/index.mjs`, `sdk/web/index.d.ts`, `examples/android/hami-live/app/src/main/js/hami-live-entry.js`, `examples/android/hami-live/demo-server/server.mjs`, `serve.go`, and the existing Hami admin/token/room endpoints.
- **Current classification:** partially implemented and production-wired only for the existing demo app control plane; real Android, external-network audio/video, public ICE and TURN remain not verified.
- **Acceptance evidence:** inventory raw logs; frontend/backend/package tests; env/Gradle wrapper repair; fresh APK or exact missing toolchain record; real Hami `serve` and Hami Live control planes; room provisioning; host/viewer decode stats; chat/mute/leave/rejoin; ICE candidate evidence; evidence index.

Status vocabulary: `PASS`, `FAIL`, `BLOCKED`. A row is not PASS without a command and raw log path.

## 23:17 NPT status checkpoint

| Pattern | Current status | Command/process | ETA |
|---|---|---|---|
| 300 ramp | RUNNING | shell 219 / PID 7884 Python / PID 8481 hami-media / run1 300 viewers | unknown; check in 10m |
| Chat live bidirectional | FAIL | clean run1 host chatReceivePass=false; run2 429 join limit | closed fail |
| Co-host live media | FAIL | 10-seat API 9/1 pass; no browser 2/5/10 decode twice | closed fail |
| Relay/TURN live | FAIL | relay clean run1 token mismatch; run2 track discovery fail | closed fail |
| Public tunnel/media | FAIL | Quick Tunnel HTTP/DNS staged probes failed twice | closed fail |
| Loopback/LAN demo | PASS | SFU PID 67135, app PID 70235, coturn 43409 | running |

| ID | Pattern | Status | Command | Raw log | Numbers | Timestamp |
|---|---|---|---|---|---|---|
| I-01 | Inventory, git HEAD, branch, status | PASS | `git status --short --branch; git log -5 --oneline --decorate; git fetch --prune origin; git rev-parse HEAD; git rev-parse origin/main` | `inventory/toolchain.txt` | HEAD d5a377683b423922e0563e21ba19d9c361e3ea84; clean; main aligned | 2026-12-15 |
| I-02 | Toolchain inventory | PASS | `node --version; npm --version; go version; $JAVA_HOME/bin/java -version; ./gradlew --version; adb devices -l; env SDK vars; ipconfig getifaddr en0` | `inventory/toolchain.txt`, `live/lan-final-order2.log` | LAN 192.168.254.32; JDK 27 at `/opt/homebrew/opt/openjdk`; SDK/adb at `/opt/homebrew/share/android-commandlinetools`; no adb device | 2026-12-15 |
| I-03 | Required docs read | PASS | repository read/view operations | `inventory/docs-read.txt` | order and guide whole; track/anchor/status/docs read | 2026-12-15 |
| T-01 | Hami Live backend tests | PASS | `npm run check` | `tests/hami-live-check.log` | frontend check PASS; 31 backend tests pass after env test | 2026-12-15 |
| T-02 | SDK/package checks | PASS | `node --test sdk/web/hami.test.js sdk/web/livestate.test.js sdk/web/hami-direct.test.js sdk/web/peertree.test.js sdk/web/index.test.js` | `tests/sdk-node.log` | 74/74 pass | 2026-12-15 |
| T-03 | Relevant Go tests | PASS | `go test ./... -count=1` | `tests/go-test.log` | all packages pass | 2026-12-15 |
| T-04 | Go vet/build | PASS | `go vet ./...; go build ./...` | `tests/go-vet.log`, `tests/go-build.log` | both exit 0 | 2026-12-15 |
| E-01 | demo-server `.env.example` | PASS | names vs `process.env` scan; server test | `tests/env-example.log` | 31/31 pass; secret placeholders absent | 2026-12-15 |
| E-02 | Gradle wrapper launcher/JAR | PASS | `gradle wrapper --gradle-version 9.9.4` | `build/gradle-wrapper.log` | launcher/JAR generated; wrapper properties 9.9.4 | 2026-12-15 |
| E-03 | Fresh Android APK | PASS build / FAIL install | `JAVA_HOME=/opt/homebrew/opt/openjdk ANDROID_HOME=/opt/homebrew/share/android-commandlinetools ./gradlew app:assembleDebug` | `live/apk-chat-fixed-order0046.txt`, `live/apk-chat-fixed-order0046.log` | `947145` bytes; SHA-256 `48e59c5e7b09373f9b616bed9a2f9e83715732988a87d443184ee42c9000c08d`; timestamp `2026-12-16T00:57:31+0545`; no adb device | 2026-12-16 |
| S-01 | Hami serve up | PASS | `/tmp/hami-media-live-night/hami-media -mode serve ...` | `live/hami-serve.log` | `/health` ready; loopback 8080 | 2026-12-15 |
| S-02 | Demo backend up | PASS | `HAMI_LIVE_PORT=18180 npm run start:demo` | `live/demo-backend.log` | mediaConfigured true; signaling_only; loopback 18180 | 2026-12-15 |
| S-03 | Admin room provision | PASS | Hami Live app/API room create | `live/room-admin.log` | room `live-night-evidence-room` created/listed | 2026-12-15 |
| S-04 | Host publish token | PASS | app backend mint/publish route | `live/room-admin.log` | publish token present; no secret logged | 2026-12-15 |
| S-05 | Viewer subscribe token | PASS | app backend mint/view route | `live/browser-live.log` | subscribe token mint succeeded | 2026-12-15 |
| S-06 | Co-host seats 1..10 | PASS | app owner/approval live API | `live/negative-seats-order2.json`, `live/negative-seats-order2.log` | 10 join statuses 200; 9 approved; owner seat plus 9 = 10 | 2026-12-15 |
| S-07 | 11th co-host rejected | PASS | app owner/approval live API | `live/negative-seats-order2.json`, `live/negative-seats-order2.log` | 10th candidate decision 409 | 2026-12-15 |
| S-08 | Room full/wrong room/wrong/expired token | PASS | live API/members proxy + direct expired mint | `live/negative-seats-order2.json`, `live/expired-token-order2.log` | wrong room 401; wrong token 401; 1s expired mint exit0 then 401 | 2026-12-15 |
| M-01 | Portrait host publish fake/real | PASS | Chrome fake getUserMedia 720x1280/30 | `live/media-host.json`, `live/browser-live.log` | TEST fake; 171 encoded frames; 122496 bytes | 2026-12-15 |
| M-02 | Separate viewer decode | PASS | second Chrome tab and HamiClient subscribe | `live/media-viewer.json`, `live/browser-live.log` | ICE/connection connected; 119 decoded frames; 360x640 viewer decoded | 2026-12-15 |
| M-03 | ICE host/srflx/relay selected-pair | PASS srflx / FAIL relay | STUN RTCStats plus coturn relay-only | `live/browser-live-order3-stun.log`, `live/browser-live-order3-relay.log` | host/prflx/srflx observed in STUN run; coturn relay-only no video track | 2026-12-15 |
| M-04 | RTP frames/bytes/fps | PASS | 10.0013-second RTCStats frame delta + requestVideoFrameCallback | `live/browser-live-order2.log`, `live/browser-live-result.json` | 720x1280; timed fps 29.9961; p99 frame interval 50.1 ms; 390 inbound/252 outbound | 2026-12-15 |
| M-05 | Chat both ways exact 20+20 live | PASS rebuilt bundle twice | HamiClient one ingress + server chat IDs | `live/chat-fixed-bundle-run1.log`, `live/chat-fixed-bundle-run2.log` | both runs: 20 sent/20 received each side, duplicate_events=0, max_copies=1 | 2026-12-16 |
| M-06 | Mute/unmute audio/video | PASS | host HamiClient mute methods | `live/media-host.json`, `live/browser-live.log` | audio/video mute then unmute recorded | 2026-12-15 |
| M-07 | Leave/rejoin | PASS | stop/republish then host leave; viewer leave | `live/browser-live.log` | rejoin published; host leave completed; post-run 0 publishers/subscribers | 2026-12-15 |
| M-08 | Host drop/viewer state | PASS | host leave while viewer still active | `live/browser-live-order2.log` | post-drop publisher count 0; viewer left explicitly | 2026-12-15 |
| M-09 | Late join | PASS | second Chrome tab/viewer after host publish | `live/browser-live-order2.log` | viewer subscribed live track; 720x1280 decode | 2026-12-15 |
| M-10 | Duplicate/expired/wrong token | PASS | duplicate guest and Hami/members negative probes | `live/negative-seats-order2.json`, `live/expired-token-order2.log` | duplicate same user 201/201; wrong/expired/wrong-room 401 | 2026-12-15 |
| M-11 | LAN second device/tab | PASS | LAN app URL plus separate Chrome tab | `live/lan-final-order2.log`, `live/browser-live-order2.log` | http://192.168.254.32:18180; host/prflx; no public-ICE claim | 2026-12-15 |
| M-14 | Physical phone/emulator | FAIL | adb/emulator exact inventory | `live/emulator-order9.log`, `live/lan-final-order2.log` | no adb device and emulator binary absent; exact phone step not executed | 2026-12-15 |
| L-01 | Full tier Mac/Chrome run 1 | PASS emulated | 10.0011s timed viewer stats | `live/lowend-full-run1.log` | 29.9967 fps; 720x1280; p99 50.1 ms | 2026-12-15 |
| L-02 | Full tier Mac/Chrome run 2 | PASS emulated | 10.0029s timed viewer stats | `live/lowend-full-run2.log` | 29.9913 fps; 720x1280; p99 50.1 ms | 2026-12-15 |
| L-03 | Low 3G-like CPU4 run 1 | PASS emulated | 10.0019s + 4x CPU + 512/256 Kbps | `live/lowend-low-run1.log` | 29.9943 fps; 720x1280; p99 50.1 ms | 2026-12-15 |
| L-04 | Low 3G-like CPU4 run 2 | PASS emulated | 10.0017s + 4x CPU + 512/256 Kbps | `live/lowend-low-run2.log` | 29.9949 fps; 720x1280; p99 50.1 ms | 2026-12-15 |
| L-05 | Physical 1GB Android/2G/4G tier | FAIL | adb/emulator exact inventory | `live/emulator-order9.log` | no adb device/emulator; no physical battery/thermal/crash proof | 2026-12-15 |
| MASS-01 | Random signup stages 10/50/100 | FAIL scale / PASS 10 partial | staged account API twice | `live/mass-signup-order0046-run1.log`, `live/mass-signup-order0046-run2.log` | run1 10 stage 7 signup/6 login/6 logout; run2 10 stage zero; 50/100 zero due 429/rate limits | 2026-12-16 |
| I-04 | Visible live portrait screenshot | PASS fake/FAIL real | host/viewer fake-canvas capture | `live/proof-integrity-order10.log`, `live/demo-host-portrait-order10.png`, `live/demo-viewer-portrait-order10.png` | host/viewer fake-canvas 720x1280 screenshots hashed; real camera/WAN not proven | 2026-12-15 |
| X-01 | Cross-room RTP/RTCP isolation | PASS | production topology tests count=2 | `live/topology-owner-tests-order5.log` | two repeated passes | 2026-12-15 |
| X-02 | Concurrent five-room churn | PASS | production five-room churn test count=2 | `live/topology-owner-tests-order5.log` | two repeated passes | 2026-12-15 |
| X-03 | Production signaling scale | PASS | scale test count=2 | `live/topology-production-scale-order5.log` | two repeated passes | 2026-12-15 |
| X-04 | Rapid room create/join/leave | PASS | room-manager concurrent churn count=2 | `live/topology-churn-order5.log` | two repeated passes | 2026-12-15 |
| X-05 | 2/5/10 co-host live decode | FAIL | existing browser harness no 2/5/10 co-host run | `live/topology-owner-tests-order5.log` | live 2/5/10 media not measured twice | 2026-12-15 |
| X-06 | Duplicate publisher identity | FAIL | no live duplicate identity POST/browser run | `live/topology-rooms-order5.log` | exact live blocker not measured twice | 2026-12-15 |
| M-12 | Public outside check | FAIL | 12+12 curl retries through Quick Tunnel | `live/public-tunnel-order3.log` | HTTP 000/DNS could not resolve; signaling off-loopback not proven | 2026-12-15 |
| M-13 | TURN need proven or not | FAIL | relay-only coturn browser policy | `live/browser-live-order3-relay.log`, `live/coturn-order3.log` | coturn listening 3478; relay-only browser no video track, no separate-network relay pass | 2026-12-15 |
| O-01 | 300-tab ramp (order #4 only) | FAIL timeout/stuck | 300 runner PID 7884/8481 stopped at 40m+; 10-viewer runs PIDs 11522/14280 hit 120s kill switch | `live/ramp300-run1.log`, `live/ramp10-bounded-run1.log`, `live/ramp10-bounded-run2.log`, `live/ramp-kill-switch-close.log` | no result JSON; exact mix/swap/fps gates not measured; stop/cleanup pass, ramp pass fail | 2026-12-15 |
| O-02 | Swap/RSS/CPU gates | PASS | swap/RSS/CPU snapshots | `live/resources.jsonl` | SFU RSS 27360 KiB; app 77248 KiB; post-live CPU low; no capacity claim | 2026-12-15 |
| O-03 | Cleanup/kill switch | PASS | stop only processes started this order | `live/cleanup.log` | 8080/18180 stopped; pre-existing 18080 left intact | 2026-12-15 |

## Evidence index

See [evidence index](evidence-20261215-night/index.md).
