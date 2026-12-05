# Receiver-isolated forwarding and adaptive RID

## Status

Implementation changes are present in the working tree, but this milestone is
not fully verified. Deterministic unit tests for RTP cache order, NACK retry
and fairness, blocked-writer isolation, REMB target selection, and keyframe
RID switching passed. Full tests, race tests, vet, platform builds, media
experiments, and the LiveKit comparison were not run.

The fresh macOS reading was 4,444 MiB used swap, above the existing 512 MiB
admission limit. The limit was not changed. Media, load, browser, and LiveKit
experiments therefore remain blocked. No comparative performance or capacity
claim is made.

## Forwarding and recovery behavior

- Each subscription owns bounded RTP and NACK queues and a forwarding worker.
  Direct and sharded ingress dispatch to these per-viewer queues; a slow
  writer can block its own worker, not a shared shard writer.
- NACK recovery is serviced after a bounded RTP burst. Queue depth includes
  pending and in-flight work, and shutdown drains queued work and releases
  reservations.
- Upstream retransmission claims are held until the publisher RTCP write
  succeeds. A failed write releases the claim for retry.
- Keyframe recovery feedback is queued to the publisher track's bounded
  worker rather than synchronously written from the publisher packet reader.
- Recognized H.264 RID sources are registered with matching subscriptions,
  including layers that appear after a subscription is created. Viewer REMB
  selects among the layers that are actually available. A switch is accepted
  on an IDR start after hysteresis and only becomes active in the subscriber
  worker, preserving queue ordering.
- The worker maps each source's RTP sequence and timestamp spaces to the
  downstream stream and retains bounded per-packet source routes for NACK
  retransmission. TWCC is not connected to the estimator; REMB does not
  provide packet-loss or RTT measurements.

## Deterministic verification

The focused checks run during this change were:

```sh
go test -count=1 -run '^(TestAdaptiveSubscriptionSwitchesLayersWithContinuousRTP|TestAdaptiveREMBTargetUsesAvailableLayersAndExpires|TestPacketCacheRefreshMaintainsReceiptOrderAcrossSequenceWrap|TestPacketCacheRefreshMovesEntryToEvictionTail|TestUpstreamNACKFailedWriteCanBeRetried|TestUpstreamNACKClaimsDeduplicateConcurrentViewers|TestNACKWorkerServicesRecoveryDuringContinuousRTP|TestSubscriptionNACKDepthAndShutdownAccounting|TestBlockedViewerWriterDoesNotBlockOtherShardViewers)$' .
go test -count=10 -run '^(TestAdaptiveSubscriptionSwitchesLayersWithContinuousRTP|TestAdaptiveREMBTargetUsesAvailableLayersAndExpires|TestNACKWorkerServicesRecoveryDuringContinuousRTP|TestBlockedViewerWriterDoesNotBlockOtherShardViewers)$' .
```

Both passed. The fairness test's teardown was also corrected so its producer
exits before the RTP queue is closed. These tests are in-process TEST evidence,
not receiver or network experiments.

## Required follow-up evidence

After a fresh pass of the unchanged host admission gate:

1. Run the complete test, race, vet, build, and macOS/Linux compile checks.
2. Verify negotiated REMB reaches the subscription and verify RID switching,
   decoded-frame continuity, retransmissions, and reconnect behavior with real
   WebRTC endpoints.
3. Run adversarial scenarios A–G from the mission with the same publisher and
   compare healthy versus degraded receivers using p50/p95/p99, drops, NACK
   delay/recovery, keyframe delay, freezes, selected RID, CPU, allocations,
   memory, and publisher read blocking.
4. Run the same scenarios against the preregistered LiveKit OSS version on
   matched hardware and media. Until then, all competitive measurements and
   maximum-subscriber results remain UNKNOWN.
