
```mermaid
flowchart TB
  CMD[main.go: proof command selection] --> PREFLIGHT[host preflight: OS / CPU / memory / swap / disk / NIC]
  PREFLIGHT -->|pass| PREP[build Pion peers + media source + viewers]
  PREFLIGHT -->|fail| ABORT[not admitted / aborted]
  PREP --> WARM[negotiate / warm up / settle]
  WARM --> RUN[send RTP / receive RTP / feedback / queue work]
  RUN --> SAMPLE[frame assembler, packet counters, latency clocks, CPU/RSS/runtime samples]
  SAMPLE --> SCORE[strict or dissolve scorer + stall gate + delivery gate]
  SCORE --> RESULT[JSON result / report / optional JSONL frame diagnostics]
  RUN --> WATCH[heap budget + host watchdog + receive-stall detection]
  WATCH -->|unsafe| CANCEL[cancel run and collect failure evidence]
  CANCEL --> RESULT
  RESULT --> STORE[results/ or caller-specified local output]
```

### Proof subsystems and their boundaries

| Subsystem | Files | Responsibility |
|---|---|---|
| Frame/packet correctness | `main.go`, `assembler_test.go`, `layers_test.go`, `retransmit_test.go` | Frame completeness, marker/sequence tracking, duplicates, late retransmission completion, layer classification and NACK gap observation. |
| RTP timing | `timing.go`, `timing_test.go` | RTP timestamp clock, rational frame-rate intervals, timestamp wrap, jitter estimator, H.264 source frame pacing. |
| Latency | `latency.go`, `latency_measure_test.go (test-only)`, `stallgate.go` | Capture clock, expected receiver fan-out, sample recording, percentile summary, glass-to-glass/HLS report and p99-median stall scoring. |
| Fault/impairment | `faultinject.go`, `impairment.go`, related tests | Drop by sequence/ordinal/frame/retransmit, write delay, and deterministic impairment matrix. |
| Host safety | `capacity.go`, `platform_*.go`, `resources.go`, `main.go` | Device profile, measured anchor scaling, host preflight, process CPU/RSS/swap/disk readings, watchdog, heap budget. |
| SFU scale modes | `main.go` | Single publisher/viewer scale, multiple publishers, cells, cascade, M7-H, M9-H event topology and audio rung. |
| Runtime diagnostics | `main.go`, `observability.go`, `cpuprofile_test.go`, `mutexprofile_test.go`, `nackprofile_test.go` | CPU/heap/goroutine/mutex/NACK profile capture, counters, runtime metrics, stall diagnosis. |
| Deterministic/fuzz validation | `determinism_test.go`, `cluster_c_fuzz_test.go` | Seeded packet/impairment reproducibility and fuzzing of SDP/RTP/RTCP/signaling JSON. |

### Capacity detector is not a capacity proof

`capacity.go` reads the host profile and maps it to already measured anchors, deriving conservative publisher/viewer limits. It may scale down for weaker CPU/RAM/NIC/device evidence; it does not infer an unmeasured maximum from first principles. In server mode, the actual process/room admission limits are separately configured by flags/environment. A passing anchor is a statement about that exact test setup, not a guarantee for a different media workload or public network.

### Strict versus dissolve score

`latency.go` records delivered-frame latency; `main.go` gathers completion/delivery/drop/write errors; `stallgate.go` assesses p99-minus-median and stall attribution. Strict scoring requires complete delivery; dissolve scoring tolerates a bounded dissolved fraction and p99 cap. A benchmark must report the scoring mode and delivery gate alongside CPU, otherwise the number can hide missing media.

## 11. Metrics and benchmark accounting — current gap that matters for LiveKit comparison

```mermaid
flowchart LR
  IN[Publisher RTP ingress] --> ROUTE[router / per-viewer queues]
  ROUTE --> WR[successful Pion TrackLocalWriter write]
  WR --> HCOUNT[Hami rtpForwarded counter path]
  WR --> UDP[SRTP UDP network]
  FB[RTCP NACK / RTX retransmits] --> WR
  HCOUNT --> METRICS[/metrics: hami_sfu_rtp_forwarded_packets_total]
  OSCPU[/proc or platform process CPU counters] --> CPU[external process CPU delta]
  METRICS --> REPORT[proof result / benchmark report]
  CPU --> REPORT
```

Current router forwarding counter semantics primarily record successfully written original forwarded RTP packets; retransmitted packets are not included in the same `rtpForwarded` counter path. LiveKit telemetry uses different aggregation semantics (including primary and retransmit packet accounting at separate stats layers). Socket UDP packet counts are also unsuitable as RTP-only counts because a UDP socket can carry SRTP media, RTCP, STUN/ICE and other transport packets.

**Therefore the current Hami counter and LiveKit's published telemetry must not be divided into CPU and directly compared as if they measured identical packet populations.** A fair comparison needs an explicitly matched instrumentation boundary (e.g., successful media-RTP writer calls on both implementations), same inclusion/exclusion for RTX/padding, and external server-process CPU deltas from the same OS source. This is a measurement requirement, not evidence that Hami already beats LiveKit.

### Current benchmark evidence contract in the repository

`docs/benchmark-preregistration.json` pins LiveKit OSS v1.13.11 and preregisters the earlier comparison ladder: 100/500/1000/2000/5000 subscribers, 3 runs per step, 720p30 about 1.2 Mbps, separate load-generator machine, native processes, delivery frame and p99 gates. The file states the experiment is `NOT RUN` if the required setup cannot be met. The repository's newer intended question in our conversation is more specific: matched Linux CPU microseconds per successfully forwarded media RTP packet. Keep the two contracts distinguishable; do not silently rewrite historical preregistration after seeing outcomes.

## 12. Browser client and demo topology

```mermaid
flowchart TB
  HTML[examples/streamer.html or viewer.html] --> SDK[sdk/web/hami.js: HamiClient]
  SDK --> MINT[POST /browser-token on loopback same-origin]
  MINT --> TOKEN[short-lived publish or subscribe token]
  SDK --> JOIN[POST /publisher or /viewer; viewer keys checked against signed publisher scope]
  JOIN --> SERVER[serve.go + room runtime + Pion PeerConnection]
  SERVER --> MEDIA[sfuRouter media path]
  MEDIA --> REMOTE[Remote browser PeerConnection]
  SERVER --> EVENTS[GET /rooms/{room}/events SSE]
  EVENTS --> MEMBERS[member list / publisher joined-left / chat events]
  SDK --> CHAT[POST /rooms/{room}/chat]
  CHAT --> EVENTS
```

- `sdk/web/hami.js` is the experimental browser WebRTC client; it is not a supported, versioned SDK contract.
- `examples/streamer.html` and `examples/viewer.html` use camera/microphone/browser APIs and display status, track/member tiles, and chat.
- `examples/browser-token.js` is a token helper for the example.
- `test/browser_e2e.mjs` is the browser end-to-end harness. It launches the server, controls headless Chromium via CDP, mints tokens, creates publishers/viewers, samples host/network evidence and writes phase/result artifacts.
- `test/web-sdk-test.mjs`, `test/web-sdk-replace-video-test.mjs`, `test/run_chrome_codec_test.mjs` and SDK tests exercise selected client behavior. Their existence does not create a supported cross-language SDK guarantee.
- `sample-apps/web/index.html` is a small sample page, separate from the embedded `examples/` pages.

