# Preregistration amendment 1 (DRAFT, owner decides before any comparison run)

Under rule R6 this may only clarify the stream shape. It must not change the
2x win bar, the ladder, the gate thresholds or the stop rule.

## The inconsistency

`benchmark-preregistration.json` gates frames at "302/302 per viewer at the
5 fps clip" but fixes `top_layer` at 720p30 and 1.2 Mbps. Both cannot describe
one stream: 302 frames in about 60 s is about 5 fps. The counts table has raw
JSON for three passing runs (FINAL, stall-capture, verify-s005), each with 302
frames per viewer. The records report six strict passes overall; T0, T1 and T4
are claimed passes without raw JSON. The table also lists T2 and T3 as
RAW-MISSING without identifying them as passing trials.

## Decide one of

A. Compare at the 5 fps clip: measure it with ffprobe, record its real
resolution and bitrate in the file, and run LiveKit with an equivalent
publisher.

B. Compare at 720p30 and 1.2 Mbps: replace the frame gate with the frame count
expected for 30 fps over the run, and do not cite the 5 fps anchors as
comparable.

Recommended: A first, then B (LiveKit's published numbers use 720p simulcast).

## Clarifications that do not move the win bar

- Pin GOGC and GOMEMLIMIT for both servers.
- Each subscriber subscribes to exactly one publisher, with subscribers split
  evenly across the 20 publishers.
- Optional owner decision: name one primary metric.

## Provisional decision record

Decision: A, 2026-12-06

Autopilot selected A as the pragmatic default because the owner was unavailable
to answer the choice prompt. This is not an owner-supplied approval. Keep the
comparison blocked until the owner confirms the stream shape and the required
hardware and load-generator gates are satisfied.
