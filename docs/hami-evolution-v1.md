# Hami Core Open-Ended Evolution V1

## Decision-path audit

The V0 proof remains preserved. It still contains a small compatibility menu:

- `coreExperimentCandidates` contains two queue-capacity candidates.
- `selectCoreExperiment` chooses q16 cold, then q64 from recovered evidence.
- The fixed completion condition stops after both legacy candidates pass.
- Hami's cold and matched hypotheses contain predefined wording.

These paths are V0 compatibility evidence, not the evolution engine.

The V1 discovery path is separate:

- `discoverCoreNextExperiment` reads experiment results and failures.
- It derives a research question and learning strategy from accumulated evidence.
- It constructs a candidate with its own parameter values.
- `authorizeEvolvedExperiment` enforces the executable safety envelope.
- `runCoreExperiment` executes only a bounded loopback matrix.
- `evaluateEvolvedEvidence` compares the actual new result to recovered evidence.

## Hardcoded domain boundaries

Still explicitly bounded:

- Loopback Pion Hami-media only.
- Queue capacity 16 through 128 for authorization, with actual harness support
  limited to the current 64-packet proof constant.
- 1 through 2 publishers.
- 4 through 22 viewers.
- 0 through 3 slow viewers.
- 0 through 80 ms slow-write delay.
- 5 through 20 ms video intervals.
- Three trials maximum.
- No production defaults, public exposure, firewall changes, destructive
  operations, or unbounded hardware control.

## Transfer proof

Hami independently:

1. Recovered the q64 result.
2. Constructed `evolved-q128-v22-r10ms`.
3. Persisted its hypothesis and evidence event.
4. Authorized it within the safety envelope.
5. Executed it and received a harness failure because q128 exceeds the current
   local proof queue limit.
6. Preserved that failure.
7. Restarted discovery and selected `evolved-q64-v22-r10ms`.
8. Executed it successfully.
9. Evaluated it against the recovered q64 result.

Key Hami-owned evidence:

- Failed q128 decision: ledger event `000033`.
- Failed result: ledger event `000036`.
- Fallback q64/fanout decision: ledger event `000043`.
- Passed q64/22-viewer result: ledger event `000046`.
- Transfer evaluation: ledger event `000047`.

The Hami-owned fallback result is synthetic loopback evidence. It is not a
real-world viewer or LiveKit comparison.

## Measured strategy

The V1 strategy is:
`evidence-transfer-parameter-escalation`.

It improves only through evidence:

- A trade-off establishes a transfer domain.
- One parameter is changed.
- The new action remains in the safety envelope.
- The result is preserved, including failures.
- The next action uses the failed or passed result.

It does not claim general intelligence or autonomous hardware control.

## Continuous operation

`hami-media core observe -count 0 -interval <1s..10m>` remains the continuous
read-only observer. Static inventory is collected once and lightweight dynamic
counters are sampled thereafter. The observer records duration, allocation
cost, process CPU status, and privacy-filtered measurements.
