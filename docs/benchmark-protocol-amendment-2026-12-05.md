# Competitive benchmark protocol amendment — 5 Dec 2026

This amendment supplements, and does not rewrite, the frozen
`docs/benchmark-preregistration.json` and
`docs/preregistration-16.1-16.2.md`. The original preregistration and its 2x
win criteria remain unchanged. No head-to-head run is claimed by this
amendment.

## Pin audit

- Frozen Hami pin: `main.go` SHA-256
  `9b253fafc2a73a251101fd4435c98ec2c6e17b0f07d94594b6d918b2294fd19a`.
  This does not match the current checkout. HEAD is
  `e50a2b608e29f810d8e3ecd1d379974c713ea673` with local, uncommitted changes;
  the current candidate `main.go` SHA-256 is
  `7c0aaf14c9dc3293426f3223fe7fcf2bf4cb4bb69d7f9edc6f6684315b54d860`.
  This hash describes only `main.go`, not a clean/frozen source tree. The
  source-manifest check is required before a future run. The original pin
  remains frozen as historical preregistration evidence.
- Pion WebRTC dependency: `github.com/pion/webrtc/v4 v4.2.26`, verified from
  the current module graph.
- LiveKit: v1.13.11 Linux amd64 release archive SHA-256
  `1e9ee90ca301e1842b2887fc77cb122759756a9c8aeb4334ee91de3325ec43fb`.
  The published checksums file reports the same hash. The LiveKit binary is
  not installed on this host.

## Media-profile correction

The frozen record combines a 720p30 top-layer description with a gate of
302 frames at 5 fps. These cannot describe the same 30 fps comparison.
Decision: use the preregistered 720p30 profile and a 60-second media interval.
The expected gate is 1,800 source frames per viewer at the configured 30 fps,
with zero missing frames. This does not reinterpret the existing 302-frame
5-fps capacity runs as 720p30 evidence. Keep the 150 ms p99 limit, all other
matched conditions, three runs per step, and the original 2x win bar unchanged.
If a duration or expected-frame measurement cannot be established on both
servers, record the run as invalid/NOT RUN rather than substituting 302/5 fps.

## Runtime, topology and verdict pins

- Set `GOGC=100` and `GOMEMLIMIT=10GiB` for both Go servers and record the
  effective environment in every run manifest. If either server cannot honor
  these settings, record the comparison as invalid/NOT RUN rather than silently
  changing the runtime policy.
- Keep 20 publishers in one room at every ladder step. Divide subscribers
  evenly across publishers (100/500/1,000/2,000/5,000 total means
  5/25/50/100/250 subscribers per publisher); each subscriber receives one
  publisher's video stream. Use the same topology on both servers.
- Decision: retain the preregistered `win_if_either` rule as a literal OR and
  add no primary metric. Report both the CPU/RSS-efficiency and viewer-capacity
  criteria separately; the existing 2x thresholds are unchanged.

The candidate raw Annex-B input is
`$HOME/hami-results/streamer/competitive-readiness-20261205/clip-720p30-1200k-302f.h264`:

- SHA-256: `e763744d88d3102ca520a62fb78828b838bf3f3571d5e160bf89fc08f85c8761`
- Size: 1,563,740 bytes
- Decoded frames: 302
- Dimensions: 1280x720
- Generation log declares `testsrc2` at 30 fps and libx264 at 1,200 kbps,
  yielding 1,242.71 kb/s in the encoder summary.
- Raw H.264 carries no reliable presentation timestamps; `ffprobe`'s inferred
  frame-rate fields are not evidence of its generation rate. Use the load
  runner's explicit `--frame-rate 30` setting.
- The exact encoder command was not preserved in the generation log. This is
  a synthetic candidate input, not a fully reproducible benchmark artifact.
  Do not use it as final preregistered evidence until the encoder invocation
  and complete input-generation manifest have been retained.

## Execution and evidence status

No large media benchmark was run for this amendment. Existing host-safety
limits remain in force. `scripts/load-test.py` allocates a unique evidence
directory before validation/build/run, writes a `run.json`, and retains
`result.json`, `stderr.log`, and `build.log` for setup failures, run failures,
safety stops, and interruptions. `scripts/compare-livekit.py` surfaces
missing/invalid sides and failed trials; it does not omit them from a verdict.
Keep all per-run evidence, including failures, and use the exact source and
media hashes in each future run manifest.

## Prerequisites before comparison

1. Finalize and freeze the candidate source commit and source manifest; do not
   benchmark the current dirty tree as if it were the frozen preregistered
   version.
2. Preserve the exact encoder command, tool versions, generation log, and
   input hash in a reproducibility manifest.
3. Install/verify the pinned LiveKit archive and binary hash on the comparison
   host.
4. Provide a healthy separate load-generator machine, a second hardware class
   where required, and a real network; record blocked runs as NOT RUN.
5. Execute the amended 720p30/60-second frame gate identically on both
   implementations while retaining all failures.
