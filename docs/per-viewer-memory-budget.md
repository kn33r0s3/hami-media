# Per-viewer memory budget

Measured in the VM, 25 Nov 2026 (Job 5.10). Test:
`TestPerViewerMemoryBudgetMeasured` (`memorybudget_test.go`).
Raw log: `log (sha256 5aa3206a6cdc, 30 lines; kept outside repo)` (working notes).

## What was measured

HeapAlloc per viewer at object level: one idle viewer is a Pion
PeerConnection with a downtrack plus a `sfuSubscription` with
production queue sizes (64-packet RTP queue, 64-entry NACK queue)
and a nackWorker. No ICE/SDP/UDP — the VM sandbox blocks it — so
these are **unnegotiated** PeerConnections. HeapAlloc is read after
a full GC, median of 3 readings per step.

| Viewers | HeapAlloc (bytes) |
|--------:|------------------:|
| 0 | 339,224 |
| 10 | 810,488 |
| 20 | 1,277,096 |
| 40 | 2,213,672 |

Least-squares slope: **46,840 bytes/viewer** (run 1). Three
repeat runs: 46,840 / 43,994 / 43,567 — **≈ 44–47 KB per idle
viewer**. The steps are linear (per-step deltas 47,126 / 46,661 /
46,829), so the slope is a real per-viewer cost, not baseline
noise.

In-flight variant: the same 40 viewers with every 64-packet queue
filled with 1,200-byte video packets (shared payload, one copy per
slot) adds **4,425–7,108 bytes/viewer** (≈ 64 packets × ~100 B of
struct/header per copy; the payload bytes are shared, not copied).

## The budget formula

`defaultSFUHeapBudgetForViewers(viewers)` =
`max(viewers × 500,000 × 2, 256 MiB)`.

This is a viewer-count estimate, not a frame-size, bitrate, or frame-rate
model. It has not been validated as a safe budget for 720p30. A supplied
9×100 720p30 run summary reports the 900 MB cap stopping the run at 942 MB
after about 8 seconds, but the command, raw stderr, and source hash were
unavailable, so those values are not independently verified. Do not treat
the summary as a capacity verdict or tune the cap to pass it.

- The **500,000 B per-viewer estimate is retained**, not lowered to
  the measured 44–47 KB. The VM number is a floor: live Mac viewers
  carry negotiated transport state (ICE/DTLS/SRTP) that the VM
  harness has no way to build, and the live cost is unmeasured.
  The estimate has ~10× headroom over the VM floor; the ×2
  multiplier is genuine headroom on top of that, not cover for an
  underestimate. Tightening the estimate needs the Mac
  re-measurement (see below), not a guess from the VM floor.
- The **256 MiB floor** dominates below 269 viewers
  (256 MiB / 1,000,000 B per viewer). At 40 viewers the formula
  gives 268,435,456 B against a measured total of ~1.9 MB.
- The formula's budget exceeds the default 4 GB memory limit
  (`debug.SetMemoryLimit`) at **4,000 viewers** (4,000 × 1,000,000
  = 4 GB; at 5,000 viewers the budget is 5 GB). The budget is an
  abort threshold for the heap monitor, not an allocation target,
  and the memory limit binds first at that scale — the monitor
  will not see a 5 GB HeapAlloc in a process capped at 4 GB. This
  is a property of the formula, not a measured failure.

## Scope: what the budget does NOT cover

The budget covers HeapAlloc only. It does not cover:

- **Goroutine stacks** (StackInuse, not HeapAlloc): Job 5.7
  measured a 2,621 B floor per parked goroutine; at ~16 live
  goroutines per PeerConnection that is ~42 KB per viewer of
  stack at the floor, and live stacks are deeper — roughly the
  same order as the heap cost, outside this budget.
- **Transport buffers** (ICE/DTLS/SRTP state, socket buffers):
  unmeasured in the VM, Mac-only.
- **The publisher's packet cache**: at most 1,024 packets × ~1,200 B ≈
  1.2 MB per track (2 s of media), shared across that publisher's viewers —
  a per-publisher cost, not a per-viewer cost.

## Enforcement

`TestPerViewerMemoryBudgetMeasured` enforces two things:

1. The measured per-viewer slope stays ≤ 500,000 B (the
   estimate). A code change that adds a per-viewer heap cost
   above the estimate fails the test, and the estimate must be
   revisited then — not silently absorbed.
2. The measured total heap for the largest step stays ≤ the
   formula's budget for that viewer count.

## OPEN — Mac re-measurement

Re-measure with negotiated PeerConnections on the Mac: HeapAlloc
per viewer at 5,000 viewers in a scale run (read the
`runtime_resources_sample` series from the cell stderrs — the 5.7
sampler logs HeapAlloc per second — and divide the HeapAlloc rise
by the viewer count). If the live per-viewer cost is far below
500,000 B, the estimate may be tightened then; if it is near or
above it, the estimate stays and the multiplier is doing its job.

## Serve mode with live media — 25 Dec 2026

**Track and order:** T05 (`6/11`). **Scope clause:** "CPU/RAM/RSS/goroutines/FDs/socket/UDP
pressure/packet rates/egress/queue/drop/p95/p99/recovery stay within
preregistered gates." **Classification:** production-wired, LOCAL-LOOPBACK-TESTED.
This does not close T05 or T09, and the frozen preregistration is unchanged.

### Root cause

`runServeMode` built its Pion API with `webrtc.NewAPI(...)`. Pion's default NACK
responder copies the last 1,024 packets of every outgoing video stream, so each
viewer held about 1.8 MB of media that the router already kept once in
`sfuPublishedTrack.packetCache`. It was retained state, not a leak: live heap
returned to 2.6 MB after viewers left.

### Before and after

Same conditions for all three servers: `1161d8e` plus uncommitted changes, one
Apple M5 Mac, loopback, one 720p30 H.264 publisher (1.24 Mbps), 20 s window,
fresh server per run, 3 trials per point, rotated order. Median (range). RSS is
the median of per-second `ps` samples of the server PID only; the load
generator is a separate process and is excluded.

| Viewers | Server | RSS MB | RSS after leave MB | CPU % of a core | p99 ms | Lowest delivery |
|---:|---|---:|---:|---:|---:|---:|
| 10 | Hami before | 58 (56-59) | 65 | 10.6 | 2.4 | 100% |
| 10 | Hami after | 30 (30-30) | 31 | 10.3 | 2.1 | 100% |
| 10 | LiveKit 1.14.1 | 70 (69-71) | 71 | 10.1 | 3.7 | 100% |
| 50 | Hami before | 180 (179-182) | 216 | 40.8 | 7.6 | 100% |
| 50 | Hami after | 45 (45-45) | 46 | 37.6 | 7.1 | 100% |
| 50 | LiveKit 1.14.1 | 116 (114-117) | 119 | 36.2 | 8.0 | 100% |
| 150 | Hami before | 460 (430-492) | 493 | 100.6 | 12.3 | 99.87% |
| 150 | Hami after | 80 (79-82) | 85 | 100.8 | 12.1 | 99.95% |
| 150 | LiveKit 1.14.1 | 242 (231-247) | 243 | 87.2 | 13.4 | 99.99% |

Added RSS per viewer from 10 to 150: **2.87 MB before, 0.36 MB after, 1.23 MB
LiveKit**. Idle RSS: 14 MB Hami, 44 MB LiveKit. RSS stays near its peak after
viewers leave because the Go runtime returns freed pages lazily.

### Breakdown per added viewer

Heap profiles after a forced GC at 10 and 150 viewers, divided by 140. These
are separate single runs of an instrumented build.

| Group | Before | After |
|---|---:|---:|
| Pion NACK responder packet copies | 1,804 KB | 0 |
| Goroutine stacks (18 goroutines) | 73 KB | 71 KB |
| SRTP and DTLS state | 45 KB | 45 KB |
| ICE state | 22 KB | 21 KB |
| Subscription and its RTP/NACK queues | 15 KB | 22 KB |
| packetio receive buffers | 9 KB | 9 KB |

The groups are selected by call stack and overlap slightly; differences of a few
KB are sampling noise. Total live heap per viewer: 1.95 MB before, 0.14 MB
after. Kernel socket buffers are not part of RSS and were not measured.

### Changes

- `newServeSFUAPI` (`main.go`), used by `runServeMode` (`serve.go`): Pion
  defaults without the NACK responder. Negotiated codecs, feedback and header
  extensions are unchanged.
- `nackResendInterval`, `selectNACKSequences`, `handleNACK`: a repeated NACK
  after 50 ms, or the known round trip if longer, is resent.
- `packetHorizon`, `evictExpiredPackets`, `registerTrack`: shared history of
  2 s and at most 1,024 packets per track, for long round trips.
- `redundantNACKRepair` (`createRoomRuntime`, `runServeMode`): the first repair
  of a packet is sent twice, as the two responders together did before. Since
  [25 December](#pauses-on-slow-networks--25-dec-2026) a keyframe's parameter sets are
  sent twice as well.

### Recovery evidence

Removing the responder alone was rejected: at 5% loss about 0.25% of packets
were never repaired, repair failed at round trips of 500 ms and more, and
Chrome showed short freezes. With all changes:

| 5% loss, added round trip | Unrepaired before | Unrepaired after | Extra copies before | Extra copies after |
|---:|---:|---:|---:|---:|
| 0 ms | 0% | 0% | 1,200 | 1,204 |
| 100 ms | 0% | 0% | 2,392 | 2,358 |
| 200 ms | 0% | 0% | 3,631 | 3,744 |
| 500 ms | 0% | 0% | 5,920 | 6,932 |
| 800 ms | 0.008% | 0% | 8,622 | 9,554 |

Headless Chrome at 5% wire loss: 0 of 8 runs froze before, 0 of 18 after (6 of
16 with a single repair copy).

### Correction: simulcast viewers

The first version of this change hurt simulcast viewers on long round trips.
Their sequence numbers are rewritten, and the routes back to source packets
expired after 500 ms; the playout deadline also assumed a 500 ms history. The
responder had hidden both. Routes now live as long as the cached packet, and
the deadline follows the history the track really keeps
(`pruneNACKRoutesLocked`, `rememberNACKRouteLocked`, `retransmitDeadlineWithin`).

Headless Chrome, three-layer simulcast, top layer, 3% wire loss, delayed RTCP
feedback, frames decoded in 15 s (about 300 is complete):

| Added feedback delay | Before any change | First version | Now |
|---:|---:|---:|---:|
| 300 ms | 102, 46 | 50, 67 | 294, 297 |
| 600 ms | 187, 173, 238 | 95, 62, 85 | 222, 213, 228 |

Freezes remain at both delays (9 and 15 at 300 ms, 9 to 14 at 600 ms). The route
table is now allocated only for simulcast viewers, so `sfuSubscription` no
longer carries 8 KB that other viewers never use. RSS at 150 single-layer
viewers, three 10 s trials: 74-79 MB before this correction, 72-76 MB after.

### CPU at 150 viewers

A 12 s CPU profile attributes 93% of server CPU to the `sendto` system call.
Limiting runnable threads changes the cost of the same delivered traffic
(single 10 s runs, about 185 Mbps):

| `GOMAXPROCS` | Hami CPU | Hami p99 | LiveKit 1.14.1 CPU | LiveKit p99 |
|---:|---:|---:|---:|---:|
| 10 (default) | 95.4% | 11.7 ms | 83.0% | 13.0 ms |
| 4 | 69.6% | 11.9 ms | not run | not run |
| 2 | 47.4% | 14.4 ms | not run | not run |
| 1 | 30.6% | 18.0 ms | 30.2% | 20.4 ms |

On one thread the servers cost the same, so the default gap comes from how
sends spread over threads on this host, not from Hami's packet code. A
prototype limiting concurrent sends to four measured 80.4% against 97.0% with
similar latency. It was rejected: the effect is shown only on macOS loopback,
it could limit many-core Linux servers, and a blocked send would hold a slot
that healthy viewers need. Repeat on Linux before changing the send path.

### Limits and remaining opportunities

- One Mac, loopback, one published camera, at most 150 viewers. Real networks,
  Linux, audio, Safari and Firefox were not measured.
- Simulcast recovery has two or three runs per point, in Chrome only.
- `m7h-sfu` mode still uses Pion's defaults and keeps the per-viewer copies.

## Viewer start from shared history — 25 Dec 2026

Evidence: exploratory T05, one Apple M5 Mac, loopback, Go 1.27.4, Chromium 1248,
one H.264 publisher at 1.2 Mbps and 30 fps. Three runs of 24 joins for each build,
without a failed join or a freeze. "Before" is the working tree without the change.
"After" is the first version of the start, which sent the history at twice real time.
The two were run one after the other, not alternating.

| Real Chromium viewer | Before | After |
|---|---|---|
| Connected to first decoded frame, median per run | 121 / 121 / 116 ms | 34 / 36 / 43 ms |
| `subscribe()` to first decoded frame, median per run | 253 / 262 / 248 ms | 172 / 178 / 182 ms |
| Keyframes per second made by the publisher during the joins | 1.99 / 1.99 / 1.99 | 0.66 / 0.75 / 0.75 |
| Keyframe requests per join | 1 | 0 |

**That version made bad links worse.** On a simulated 3 Mbps link with 1 % loss, two
runs of 18 joins had 3 and 1 freezes before and 7 and 6 after. On a link only a little
faster than the video, twice real time filled the queue in front of the viewer. The
next section has the cause, the correction and the current numbers.

LiveKit 1.14.1 in its default configuration, same Mac and clip, Pion viewers, three
runs of 24 joins, time from joining to a complete keyframe:

| Publisher round trip | Hami before | Hami, first version of the start | LiveKit 1.14.1 |
|---|---|---|---|
| 0 ms | 61 / 67 / 65 ms | 25 / 31 / 31 ms | 369 / 367 / 368 ms |
| 80 ms | 172 / 173 / 172 ms | 38 / 38 / 39 ms | 504 / 309 / 502 ms |

This is loopback on one computer. It is not T09 evidence and not a claim about
real networks. The signaling protocols differ, and that is part of the difference.

## Pauses on slow networks — 25 Dec 2026

Exploratory T04 evidence on the same Mac: real Chromium viewers, an impairment proxy
on loopback, the same source, network and random seeds for both builds. "Original" is
the tree before viewers started from history.

Three causes, found in packet logs of the affected viewers:

1. **The burst at the start.** Sending the history at twice real time overfilled slow
   links. A viewer that starts far behind now watches in real time and jumps to live
   video at the next keyframe.
2. **No time for repairs.** Chromium sizes its video buffer by jitter only. A lost
   packet needs a round trip to be sent again, and the picture stood still meanwhile.
   The original build has this too. The SDK now asks the browser to wait one round
   trip plus 30 ms, at most 250 ms (`maxRepairDelayMs`).
3. **Lost parameter sets.** If the small first packet of a keyframe is lost, Chromium
   does not wait for it. It decodes the rest, fails, and stands still for about half a
   second. The original build has this too: 36 of 596 viewers. `serve` now sends that
   packet twice.

Three runs of 16 viewers per build and network, both builds side by side. Every
viewer got a picture, and no queue dropped a packet.

| Network (one way delay, jitter, rate, loss) | First picture after connecting, original → new, ms | Freezes, original → new | Pauses over 150 ms | Pauses over 100 ms | Keyframes |
|---|---|---|---|---|---|
| Mobile: 25 ms, 20 ms, 5 Mbps, 0.5 % | 245 / 243 / 247 → 139 / 143 / 143 | 0 → 0 | 0 → 2 | 23 → 3 | 47 → 36 |
| Tight: 30 ms, 20 ms, 1.6 Mbps, 0.5 % | 311 / 292 / 297 → 177 / 168 / 167 | 3 (3.4 s) → 0 | 3 → 0 | 61 → 9 | 47 → 36 |
| Bad: 30 ms, 60 ms, 3 Mbps, 1 % | 353 / 311 / 321 → 184 / 190 / 186 | 8 (3.5 s) → 2 (0.5 s) | 32 → 6 | 265 → 24 | 48 → 36 |
| Lossy: 30 ms, 30 ms, 3 Mbps, 3 % | 294 / 279 / 300 → 161 / 170 / 192 | 24 (9.4 s) → 3 (0.6 s) | 43 → 16 | 338 → 58 | 45 → 36 |
| Far: 90 ms, 20 ms, 5 Mbps, 1 % | 511 / 512 / 508 → 286 / 297 / 288 | 290 (62.6 s) → 8 (1.7 s) | 414 → 30 | 460 → 51 | 45 → 36 |

"Freezes" is Chromium's own counter. A pause is the time between two shown pictures.
Neither definition was changed. On the mobile network two viewers had one pause of 150
and 183 ms each; the original had none that long, but 23 over 100 ms.

An earlier build with the first two corrections ran in three more networks, three runs
each, only simulcast side by side: clean (48 viewers), jitter without loss (48) and
simulcast on the mobile network (36). The original had one freeze in total, the new
build none. The first picture came after 83 to 92 ms instead of 138 to 143 on the clean
network. With simulcast the new build caused more keyframes, 27 instead of 16.

**Simulcast on a link much slower than the top layer.** The queue in front of the
viewer hides the overload for up to a second. Then it is full, and more packets and
repairs of the old layer delay the lower layer's keyframe. The server now stops the
old layer as soon as the browser's bandwidth report or receiver reports show the
overload and a lower layer is chosen. If packets are being lost, it asks for the
keyframe of the lower layer 150 ms later, when the queue has room for it. An earlier
build asked at once: the keyframe lost packets in the full queue, and one viewer in six
at 420 kbps then stood still for three seconds, although the packets were repaired. The
server tries a higher layer again later, first after 20 seconds. Three runs of 6 viewers
per build and link:

| Link, longest queue | First picture after `subscribe()`, original → new, ms | Moving video for good, original → new, ms | Freezes in the first seconds | Without moving video, first picture included, s per viewer |
|---|---|---|---|---|
| 420 kbps, 0.2 s | 1512 / 1417 / 1476 → 1085 / 1075 / 1088 | the same as the first picture | 0 → 0 | 1.59 → 1.15 |
| 420 kbps, 0.8 s | 2895 / 3130 / 3196 → 814 / 824 / 819 | 3070 / 3385 / 3196 → 2274 / 2294 / 2283 | 1 (0.8 s) → 5 (5.4 s) | 3.26 → 2.15 |
| 900 kbps, 0.8 s | 783 / 727 / 746 → 575 / 556 / 557 | 4398 / 3698 / 4600 → 2602 / 2607 / 2633 | 42 (45.6 s) → 22 (13.5 s) | 3.53 → 1.43 |

"For good" means that no pause of 400 ms or more follows in the first six seconds. At
420 kbps with the long queue the new build has more freezes. The original shows nothing
for two to three seconds, and a freeze can only be counted after the first picture.
The new build shows a picture after 0.8 seconds, which then stands still for up to 1.12
seconds until the lower layer arrives.

**The same links for longer, and links that change.** Three runs of 6 viewers per
build, about 40 seconds each; five runs with a weak upload. "Top layer" is the share of
time at 1280 pixels.

| Case | First picture, original → new, ms | Freezes | Longest pause, ms | Top layer |
|---|---|---|---|---|
| 420 kbps | 3167 / 3271 / 2723 → 837 / 829 / 835 | 0 → 15 (9.5 s) | 1750 → 1167 | too slow for it |
| 900 kbps | 712 / 710 / 718 → 566 / 564 / 561 | 55 (51.3 s) → 40 (18.7 s) | 5617 → 1250 | too slow for it |
| 20 Mbps, 250 kbps for half a second every ten seconds | 468 / 463 / 458 → 389 / 382 / 385 | 82 (17.9 s) → 39 (8.7 s) | 333 → 383 | 95 % → 48 % |
| 20 Mbps, 250 kbps for two seconds once | 450 / 447 / 471 → 389 / 378 / 384 | 68 (16.1 s) → 65 (14.7 s) | 500 → 367 | 31 % → 53 % |
| The publisher's upload falls to 500 kbps | 458 to 466 → 371 to 390 | 24 (10.4 s) → 26 (9.7 s) | 483 → 567 | not sent; at the end 320 → 640 pixels |
| Joining while the upload is that weak | 6557 to 7283 → 1524 to 1606 | 0 → 0 | 150 → none | not sent; at the end 320 → 640 pixels |

- **A cost:** on the link that stalls every ten seconds, the new build steps down each
  time and tries the top layer less often. It pauses less but shows less detail.
- **At 420 kbps** most pauses are the wait at the start. After the first ten seconds, a
  try of a higher layer cost a viewer up to two pauses, the longest 0.75 seconds (0.97
  in an earlier build). The original had none then, because it never tried.
- **A weak upload:** the publisher's browser stops its top layer but keeps sending empty
  packets on it. The original waits for a picture there.
- **When the upload falls,** both builds are about equal. In two of seven runs of the
  build before the last correction, all viewers stood still for 0.7 to 0.87 seconds. In
  these runs the publisher's browser sent 6 and 20 kB of old packets again, for layers
  that nobody watched any more. The server asks for every lost packet, watched or not,
  in both builds. Not changed.

On better links with simulcast, three runs of 10 viewers per build, freezes were 18 → 2
with 3 % random loss, 4 → 2 with uneven delay and 1 → 0 on a mobile link. First
pictures came after 355 / 314 / 313 → 187 / 179 / 193, 348 / 354 / 349 → 206 / 202 / 201
and 259 / 250 / 254 → 147 / 136 / 143 ms.

One more run of each of the five networks above, one layer and 16 viewers per build,
had 100 freezes with the original and 7 with this build.

If an overloaded viewer's lower layer never sends a keyframe, the server asks for one
of the old layer after a second. In a test with a simulated clock the video was back
after 1.25 s.

**Cost.** Four seconds after the start, the video buffer was longer (original, then
new): 21 and 31 ms on a clean link, 44 and 81 ms on a mobile one, 63 and 211 ms on a
far one. It shrinks after 30 seconds without a loss. A viewer that starts from history
is up to about 1.5 s behind for about one second. Sound changed little: with 36
viewers per build, concealed sound was 1.26 and 1.21 % on a bad link and 0.92 and
1.06 % on a tight one.

## Pausing unwatched video — 25 Dec 2026

Exploratory T04 evidence for the SDK option `pauseUnwatched`: one Mac, loopback, real
Chromium, a generated 720p30 camera (H.264) and sound. Each pair ran with the option
off and on at the same time. Three pairs; every value is one run. The builds are
earlier ones of this work; the code for pausing did not change since. Two pairs with the
final build gave the same result for viewers of different layers (281 and 292 kbps for
the viewer on the slow link).

| Publisher with one video | Option off | Option on |
|---|---|---|
| **No viewer:** sent, kbps | 1968 / 2462 / 1967 | 0 / 0 / 0 |
| Video packets per second into the server | 223 / 275 / 223 | 0 / 0 / 0 |
| Encoded frames per second | 30 / 30 / 30 | 0 / 0 / 0 |
| Publisher browser CPU, % of one core | 30.1 / 30.1 / 27.3 | 18.5 / 17.0 / 16.6 |
| Server CPU, % of one core | 2.6 / 2.7 / 2.4 | 1.3 / 1.2 / 1.1 |
| Server memory, MB | 26 / 27 / 25 | 25 / 26 / 24 |
| **One viewer:** sent, kbps | 1966 / 2459 / 1975 | 2462 / 2464 / 1970 |
| Server CPU, % of one core | 2.9 / 3.4 / 2.9 | 3.4 / 3.6 / 3.0 |

| Publisher with three simulcast layers | Option off | Option on |
|---|---|---|
| **Two viewers, both on the top layer:** sent, kbps | 2124 / 2123 / 2133 | 1628 / 1624 / 1626 |
| Publisher browser CPU | 33.2 / 30.5 / 31.0 | 26.7 / 25.0 / 25.3 |
| Server CPU | 4.7 / 4.0 / 4.0 | 3.7 / 3.7 / 3.7 |
| **One viewer on the top layer, one on a 420 kbps link** that is just trying the middle layer: sent, kbps | 2102 / 2115 / 2107 | 2134 / 2115 / 2116 |
| **Only the viewer on the 420 kbps link**, over 40 s: sent, kbps | 2115 / 2115 / 2115 | 270 / 286 / 283 |
| Video packets per second into the server | 259 / 258 / 259 | 40 / 43 / 42 |
| Publisher browser CPU | 36.6 / 37.8 / 37.7 | 17.2 / 17.7 / 18.1 |
| Server CPU | 3.3 / 3.4 / 3.3 | 2.0 / 2.1 / 2.2 |
| **No viewer:** sent, kbps | 2136 / 2132 / 2131 | 0 / 0 / 0 |
| Publisher browser CPU | 42.9 / 46.4 / 39.7 | 19.9 / 21.1 / 17.8 |
| Server CPU | 3.3 / 3.3 / 2.7 | 1.3 / 1.0 / 1.0 |

- **What it saves:** the publisher's upload and encoding, and the server's receiving.
  With one unwatched publisher the server saves only about 1.4 % of one core.
  It saves no memory, and nothing when every layer is watched. The lowest layer always
  stays on while anyone watches. When a slow viewer tries the middle layer, that layer is
  sent for about 8 seconds; without a try the publisher sent 180 kbps for that viewer.
- **Correction:** an earlier version of this table called the first simulcast case
  "viewers of the top and lowest layers". Both viewers had been moved to the top layer, and
  the layer saved was the middle one.
- **Joining after a pause:** the time from `subscribe()` to the first picture was 245 ms
  in the middle of 9 joins, and 202 ms with the option off. The publisher resumed 130
  to 270 ms after `subscribe()` began, and its next packets were seen within 130 ms.
  A resume cost one or two keyframes. With 40 ms delay each way to the publisher, three
  pairs, the first picture came after 489 ms in the middle of 9 joins, and after 535 ms
  with the option off.
- **Pause:** 5.2 to 7.0 s after the last viewer left (5 s plus a check every second).
  A viewer whose process was killed still counted for 52.8, 52.7 and 52.8 s, until the
  server gave up its connection.
- **Rapid joining and leaving,** three runs: 15 short visits caused one resume and one
  pause each time. The first pictures came after 130 to 221 ms.
- **Four viewers joining together,** three groups in each of three runs: first pictures
  after 182 to 773 ms.
- **The publisher publishes again or loses its connection,** three runs: a viewer that
  joined afterwards had its first picture after 190 to 207 ms or 762 to 772 ms when the
  publisher had published again, and after 186 to 219 ms when it had reconnected.
- **The room is deleted:** the publisher sends for about 6 s more and ends with
  `RECONNECT_FAILED` after about 34 s.
- **After a resume** the bitrate was 75 to 83 % of its earlier level in the first second
  and 87 to 93 % over the first three.
- In all these cases no viewer stayed without a picture, and no freeze was counted, except
  one each for three of the six viewers on the 420 kbps link, at the start.

LiveKit was not measured here: no LiveKit binary is available on this Mac, and none
may be downloaded. The [ledger](./capability-status.md#the-five-most-important-opportunities)
compares the source code.

## Connection cost — 25 Dec 2026

Same Mac, one publisher and 40 viewers, 12-second windows, three runs with
alternating order. Media used the Mac's own private address; signaling was on
loopback. Every run delivered 49.0 to 49.5 Mbps. This is a cost check at a small
scale, not a capacity run.

| Per viewer | Before | Send-only viewer API | Also without mDNS lookup |
|---|---|---|---|
| Goroutines | 23.6 / 23.6 / 23.6 | 20.6 / 20.6 / 20.6 | 15.5 / 15.5 / 15.5 |
| UDP sockets | 4.10 | 4.10 | 1.02 |
| of which on a wildcard address | 3.08 | 3.08 | 0 |
| Server RSS added, MB | 0.718 / 0.738 / 0.738 | 0.686 / 0.698 / 0.689 | 0.623 / 0.654 / 0.638 |
| Server CPU, % of one core | 32.8 / 33.5 / 34.2 | 29.9 / 32.4 / 32.5 | 31.8 / 34.2 / 33.4 |

CPU differences are within the noise. RSS includes the server's fixed cost spread
over 40 viewers, so it is not comparable with the 0.36 MB per added viewer above.
The last column applies to a server that owns its public address. The third build
turned lookups off with a scratch patch, because this Mac has only a private
address. A Chromium viewer that sent only `.local` names still connected and
decoded video in that build (two runs).
