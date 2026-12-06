package main

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestPionSubscriberStatsUseMatchingSenderAndSelectedPair(t *testing.T) {
	report := webrtc.StatsReport{
		"outbound-matching": webrtc.OutboundRTPStreamStats{
			SSRC:                     41,
			PacketsSent:              120,
			BytesSent:                48000,
			RetransmittedPacketsSent: 7,
			RetransmittedBytesSent:   2800,
			NACKCount:                3,
			PLICount:                 2,
		},
		"outbound-unrelated": webrtc.OutboundRTPStreamStats{
			SSRC:        42,
			PacketsSent: 999,
			BytesSent:   999999,
		},
		"transport": webrtc.TransportStats{
			SelectedCandidatePairID: "selected-pair",
		},
		"selected-pair": webrtc.ICECandidatePairStats{
			CurrentRoundTripTime:     0.025,
			AvailableOutgoingBitrate: 5_000_000,
		},
	}

	got := pionSubscriberStatsFromReport(report, 41)
	if !got.OutboundRTPAvailable ||
		got.OutboundRTPPacketsSent != 120 ||
		got.OutboundRTPBytesSent != 48000 ||
		got.OutboundRTPRetransmittedPackets != 7 ||
		got.OutboundRTPRetransmittedBytes != 2800 ||
		got.OutboundRTPNACKCount != 3 ||
		got.OutboundRTPPLICount != 2 {
		t.Fatalf("sender statistics = %+v, want the selected sender only", got)
	}
	if !got.SelectedCandidatePairAvailable ||
		!got.CurrentRTTAvailable ||
		got.CurrentRTTSeconds != 0.025 ||
		!got.AvailableOutgoingBitrateAvailable ||
		got.AvailableOutgoingBitrateBPS != 5_000_000 {
		t.Fatalf("selected candidate pair statistics = %+v", got)
	}

	empty := pionSubscriberStatsFromReport(report, 43)
	if empty.OutboundRTPAvailable {
		t.Fatalf("unrelated SSRC was treated as this subscriber's sender: %+v", empty)
	}
}

func newRTPOutcomeLedgerFixture(queueCapacity int) (*sfuRouter, *sfuSubscription, *sfuPublishedTrack) {
	key := sfuTrackKey{PublisherID: "ledger-publisher", TrackID: "ledger-video"}
	source := &sfuPublishedTrack{key: key}
	subscription := &sfuSubscription{
		viewerID:         "ledger-viewer",
		key:              key,
		source:           source,
		active:           true,
		h264Video:        true,
		rtpQueue:         make(chan queuedRTP, queueCapacity),
		writeRTPOverride: func(*rtp.Packet) error { return nil },
	}
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{key: source},
		viewers: map[string]*sfuViewer{
			subscription.viewerID: {subscriptions: map[sfuTrackKey]*sfuSubscription{key: subscription}},
		},
	}
	subscription.router = router
	return router, subscription, source
}

func TestSubscriberSnapshotIncludesObservedQueueWaitAndPerSubscriberRow(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(2)
	subscription.recordRTPFanoutConsidered()
	router.forwardQueuedRTP(subscription, queuedRTP{
		packet:     &rtp.Packet{Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41}},
		enqueuedAt: time.Now().Add(-10 * time.Millisecond),
		source:     source,
	})

	snapshot := rtpOutcomeSnapshot(t, router, subscription)
	if snapshot.QueueWaitSamples != 1 || snapshot.QueueWaitMeanNS == 0 {
		t.Fatalf("per-subscriber observed queue wait = %d samples / %f ns",
			snapshot.QueueWaitSamples, snapshot.QueueWaitMeanNS)
	}
	if !snapshot.Reconciliation.Complete {
		t.Fatalf("write outcome failed to reconcile: %+v", snapshot.Reconciliation)
	}
	rows := router.forwardingSnapshots("room-a")
	if len(rows) != 1 || rows[0].SubscriberID != subscription.viewerID ||
		rows[0].RoomID != "room-a" || rows[0].PublisherID != source.key.PublisherID {
		t.Fatalf("per-subscriber forwarding rows = %+v", rows)
	}
}

func rtpOutcomeSnapshot(t *testing.T, router *sfuRouter, subscription *sfuSubscription) sfuRTPForwardingSnapshot {
	t.Helper()
	snapshot, ok := router.subscriptionRTPForwarding(subscription.viewerID, subscription.key)
	if !ok {
		t.Fatal("subscriber forwarding snapshot is unavailable")
	}
	t.Logf("RTP disposition report viewer=%s snapshot=%+v", subscription.viewerID, snapshot)
	return snapshot
}

func TestRTPOutcomeLedgerCountsDeltaOnlyLayerFiltering(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(4)
	subscription.setMaxLayer(layerKey)

	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41},
	}, layerDelta, time.Now())

	snapshot := rtpOutcomeSnapshot(t, router, subscription)
	if snapshot.FanoutConsidered != 1 || snapshot.LayerFiltered != 1 {
		t.Fatalf("delta-only disposition = %+v, want one fanout and one layer filter", snapshot)
	}
	if !snapshot.Reconciliation.Complete || snapshot.Reconciliation.TerminalDispositions != 1 {
		t.Fatalf("delta-only reconciliation incomplete: %+v", snapshot.Reconciliation)
	}
	if got := router.rtpIntentionalShed.Load(); got != 1 {
		t.Fatalf("router intentional-shed aggregate = %d, want layer-filtered packet count 1", got)
	}
	metrics := router.forwardingStats()
	if metrics.RTPFanoutConsidered != 1 || metrics.RTPLayerFiltered != 1 || metrics.RTPIntentionalShed != 1 {
		t.Fatalf("protected forwarding aggregate omitted layer-filtered shed: %+v", metrics)
	}
}

func TestRTPOutcomeLedgerQueueEvictionAndKeyframesAfterStepdown(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(1)
	subscription.setMaxLayer(layerDelta)
	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41},
	}, layerDelta, time.Now())

	for sequence := uint16(2); sequence < 10; sequence++ {
		router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
			Header: rtp.Header{SequenceNumber: sequence}, Payload: []byte{0x41},
		}, layerDelta, time.Now())
	}
	if got := subscription.maxLayerValue(); got != layerKey {
		t.Fatalf("slow-viewer maximum layer after eight full rejections = %v, want key", got)
	}

	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 10}, Payload: []byte{0x41},
	}, layerDelta, time.Now())
	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 11, Marker: true}, Payload: []byte{0x65},
	}, layerKey, time.Now())

	done := make(chan struct{})
	go func() {
		defer close(done)
		router.nackWorker(subscription)
	}()
	waitForRTPOutcome(t, func() bool {
		return subscription.rtpOriginalWriteSucceeded.Load() == 1
	})

	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 12}, Payload: []byte{0x41},
	}, layerDelta, time.Now())
	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 30, Marker: true}, Payload: []byte{0x65},
	}, layerKey, time.Now())
	waitForRTPOutcome(t, func() bool {
		return subscription.rtpOriginalWriteSucceeded.Load() == 2
	})

	snapshot := rtpOutcomeSnapshot(t, router, subscription)
	if snapshot.LayerStepdowns != 1 || snapshot.LayerFiltered != 2 {
		t.Fatalf("stepdown/filter counts = %d/%d, want one stepdown and two delta filters", snapshot.LayerStepdowns, snapshot.LayerFiltered)
	}
	if snapshot.QueueFullRejected != 8 || snapshot.QueueEvicted != 1 || snapshot.QueueEnqueued != 3 {
		t.Fatalf("full-queue accounting = rejected:%d evicted:%d accepted:%d, want 8/1/3",
			snapshot.QueueFullRejected, snapshot.QueueEvicted, snapshot.QueueEnqueued)
	}
	if snapshot.OriginalWriteSucceeded != 2 || snapshot.QueueDepth != 0 {
		t.Fatalf("keyframe forwarding = writes:%d pending:%d, want 2/0", snapshot.OriginalWriteSucceeded, snapshot.QueueDepth)
	}
	if snapshot.KeyframeRecoveryStarts != 1 || snapshot.KeyframeRecoveryComplete != 1 ||
		snapshot.LastRecoveredSequence != 11 || snapshot.KeyframeRecoveryDuration == 0 {
		t.Fatalf("keyframe recovery evidence = starts:%d completes:%d seq:%d duration:%d, want 1/1/11/nonzero",
			snapshot.KeyframeRecoveryStarts, snapshot.KeyframeRecoveryComplete,
			snapshot.LastRecoveredSequence, snapshot.KeyframeRecoveryDuration)
	}
	if !snapshot.Reconciliation.Complete || snapshot.Reconciliation.Considered != 13 {
		t.Fatalf("periodic keyframe reconciliation incomplete: %+v", snapshot.Reconciliation)
	}
	subscription.stop()
	<-done
}

func TestRTPOutcomeLedgerSubscriptionStopCountsPendingPackets(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(4)
	for sequence := uint16(1); sequence <= 3; sequence++ {
		router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
			Header: rtp.Header{SequenceNumber: sequence}, Payload: []byte{0x41},
		}, layerDelta, time.Now())
	}

	subscription.stop()
	snapshot := rtpOutcomeSnapshot(t, router, subscription)
	if snapshot.QueueEnqueued != 3 || snapshot.QueueDepth != 0 || snapshot.LifecycleCancelled != 3 {
		t.Fatalf("shutdown queue accounting = accepted:%d pending:%d cancelled:%d, want 3/0/3",
			snapshot.QueueEnqueued, snapshot.QueueDepth, snapshot.LifecycleCancelled)
	}
	if !snapshot.Reconciliation.Complete || snapshot.Reconciliation.TerminalDispositions != 3 {
		t.Fatalf("shutdown reconciliation incomplete: %+v", snapshot.Reconciliation)
	}
}

func TestRTPOutcomeLedgerReportsIncompleteStageWithoutForcingIdentity(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(2)
	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41},
	}, layerDelta, time.Now())

	pending := rtpOutcomeSnapshot(t, router, subscription)
	if pending.Reconciliation.Complete || pending.Reconciliation.Unresolved != 1 ||
		!reflect.DeepEqual(pending.Reconciliation.MissingStages, []string{"queued_or_in_flight_disposition"}) {
		t.Fatalf("pending packet accounting was forced complete: %+v", pending.Reconciliation)
	}
	subscription.stop()
	closed := rtpOutcomeSnapshot(t, router, subscription)
	if !closed.Reconciliation.Complete || closed.LifecycleCancelled != 1 {
		t.Fatalf("pending packet did not reconcile as lifecycle cancellation: %+v", closed)
	}
}

func TestRTPOutcomeLedgerNamesInactiveSourceAndRecoveryFilters(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(4)
	subscription.active = false
	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41},
	}, layerDelta, time.Now())
	subscription.active = true
	subscription.adaptiveSourceMode.Store(true)
	subscription.activeSource.Store(source)
	otherSource := &sfuPublishedTrack{
		key: sfuTrackKey{PublisherID: "ledger-publisher", TrackID: "alternate", Layer: "high"},
	}
	router.enqueueRTPFromSource(subscription, otherSource, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 2}, Payload: []byte{0x41},
	}, layerDelta, time.Now())

	subscription.markNeedsKeyframe()
	router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 3}, Payload: []byte{0x41},
	}, layerDelta, time.Now())
	queued := <-subscription.rtpQueue
	router.forwardQueuedRTP(subscription, queued)
	releaseQueuedRTP(queued)

	snapshot := rtpOutcomeSnapshot(t, router, subscription)
	if snapshot.InactiveFiltered != 1 || snapshot.SourceSelectionFiltered != 1 || snapshot.KeyframeRecoveryFiltered != 1 {
		t.Fatalf("filter disposition counts = inactive:%d source:%d recovery:%d, want 1/1/1",
			snapshot.InactiveFiltered, snapshot.SourceSelectionFiltered, snapshot.KeyframeRecoveryFiltered)
	}
	if !snapshot.Reconciliation.Complete || snapshot.Reconciliation.Considered != 3 {
		t.Fatalf("filter reconciliation incomplete: %+v", snapshot.Reconciliation)
	}
}

func TestRTPOutcomeLedgerSeparatesOriginalFaultFromRetransmission(t *testing.T) {
	router, subscription, source := newRTPOutcomeLedgerFixture(2)
	subscription.faultInjector = newFaultInjector().DropSequence(7)
	packet := &rtp.Packet{Header: rtp.Header{SequenceNumber: 7}, Payload: []byte{0x41}}
	router.enqueueRTPFromSource(subscription, source, packet, layerDelta, time.Now())
	queued := <-subscription.rtpQueue
	router.forwardQueuedRTP(subscription, queued)
	releaseQueuedRTP(queued)

	sent, err := subscription.writeRTP(packet)
	if err != nil || !sent {
		t.Fatalf("drop-once retransmission = sent:%t err:%v, want success", sent, err)
	}
	snapshot := rtpOutcomeSnapshot(t, router, subscription)
	if snapshot.FanoutConsidered != 1 || snapshot.OriginalWriteAttempts != 1 ||
		snapshot.OriginalFaultInjected != 1 || snapshot.OriginalWriteSucceeded != 0 {
		t.Fatalf("original packet disposition = %+v", snapshot)
	}
	if snapshot.RetransmitWriteAttempts != 1 || snapshot.RetransmitWriteSucceeded != 1 {
		t.Fatalf("retransmission was not separately measured: %+v", snapshot)
	}
	if !snapshot.Reconciliation.Complete || snapshot.Reconciliation.Considered != 1 {
		t.Fatalf("retransmission changed original obligation accounting: %+v", snapshot.Reconciliation)
	}
}

func TestRTPOutcomeLedgerCountsStaleDisposalAndWriteFailure(t *testing.T) {
	t.Run("stale", func(t *testing.T) {
		router, subscription, source := newRTPOutcomeLedgerFixture(2)
		router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
			Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41},
		}, layerDelta, time.Now().Add(-sfuRetransmitWindow-time.Millisecond))
		queued := <-subscription.rtpQueue
		router.forwardQueuedRTP(subscription, queued)
		releaseQueuedRTP(queued)
		snapshot := rtpOutcomeSnapshot(t, router, subscription)
		if snapshot.StaleDisposed != 1 || snapshot.OriginalWriteAttempts != 0 || !snapshot.Reconciliation.Complete {
			t.Fatalf("stale packet disposition = %+v", snapshot)
		}
	})

	t.Run("write failure", func(t *testing.T) {
		router, subscription, source := newRTPOutcomeLedgerFixture(2)
		subscription.writeRTPOverride = func(*rtp.Packet) error {
			return errors.New("injected test write failure")
		}
		router.enqueueRTPFromSource(subscription, source, &rtp.Packet{
			Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41},
		}, layerDelta, time.Now())
		queued := <-subscription.rtpQueue
		router.forwardQueuedRTP(subscription, queued)
		releaseQueuedRTP(queued)
		snapshot := rtpOutcomeSnapshot(t, router, subscription)
		if snapshot.OriginalWriteAttempts != 1 || snapshot.OriginalWriteFailed != 1 || !snapshot.Reconciliation.Complete {
			t.Fatalf("failed write disposition = %+v", snapshot)
		}
	})
}

func TestRTPOutcomeLedgerDirectAndShardedForwardingMatch(t *testing.T) {
	run := func(t *testing.T, sharded bool) sfuRTPForwardingSnapshot {
		t.Helper()
		router, subscription, source := newRTPOutcomeLedgerFixture(4)
		source.rtpPacketsRead.Add(2)
		subscription.setMaxLayer(layerKey)
		nackDone := make(chan struct{})
		go func() {
			defer close(nackDone)
			router.nackWorker(subscription)
		}()
		var shard *sfuEgressShard
		var shardDone chan struct{}
		if sharded {
			shard = &sfuEgressShard{
				subscriptions: map[string]*sfuSubscription{subscription.viewerID: subscription},
				queue:         make(chan sfuEgressJob, 4),
				router:        router,
				source:        source,
				closed:        make(chan struct{}),
			}
			subscription.egressShard = shard
			shardDone = make(chan struct{})
			go func() {
				defer close(shardDone)
				shard.run()
			}()
		}
		packets := []struct {
			sequence uint16
			layer    packetLayer
			payload  byte
		}{
			{sequence: 1, layer: layerDelta, payload: 0x41},
			{sequence: 2, layer: layerKey, payload: 0x65},
		}
		for _, item := range packets {
			packet := &rtp.Packet{
				Header:  rtp.Header{SequenceNumber: item.sequence, Marker: true},
				Payload: []byte{item.payload},
			}
			if sharded {
				shard.enqueue(packet, item.layer, time.Now())
			} else {
				router.enqueueRTPFromSource(subscription, source, packet, item.layer, time.Now())
			}
		}
		waitForRTPOutcome(t, func() bool {
			return subscription.layerFiltered.Load() == 1 && subscription.rtpOriginalWriteSucceeded.Load() == 1
		})
		snapshot := rtpOutcomeSnapshot(t, router, subscription)
		if !snapshot.Reconciliation.Complete {
			t.Fatalf("mode sharded=%t reconciliation incomplete: %+v", sharded, snapshot.Reconciliation)
		}
		if shard != nil {
			shard.stop()
			<-shardDone
		}
		subscription.stop()
		<-nackDone
		return snapshot
	}

	direct := run(t, false)
	sharded := run(t, true)
	if direct.SharedFanoutQueueWaitSamples != 0 ||
		sharded.SharedFanoutQueueWaitSamples != 2 ||
		sharded.SharedFanoutQueueWaitMeanNS == 0 {
		t.Fatalf("shared queue wait direct=%+v sharded=%+v",
			direct.SharedFanoutQueueWaitSamples, sharded.SharedFanoutQueueWaitSamples)
	}
	direct.QueueWaitSamples, sharded.QueueWaitSamples = 0, 0
	direct.QueueWaitMeanNS, sharded.QueueWaitMeanNS = 0, 0
	direct.SharedFanoutQueueWaitSamples, sharded.SharedFanoutQueueWaitSamples = 0, 0
	direct.SharedFanoutQueueWaitMeanNS, sharded.SharedFanoutQueueWaitMeanNS = 0, 0
	if !reflect.DeepEqual(direct, sharded) {
		t.Fatalf("direct and sharded subscriber accounting differ:\ndirect:  %+v\nsharded: %+v", direct, sharded)
	}
}

func TestRTPOutcomeLedgerDirectAndShardedEvictionMatch(t *testing.T) {
	run := func(t *testing.T, sharded bool) sfuRTPForwardingSnapshot {
		t.Helper()
		router, subscription, source := newRTPOutcomeLedgerFixture(1)
		var shard *sfuEgressShard
		if sharded {
			shard = &sfuEgressShard{
				subscriptions: map[string]*sfuSubscription{subscription.viewerID: subscription},
				queue:         make(chan sfuEgressJob, 1),
				router:        router,
				source:        source,
				closed:        make(chan struct{}),
			}
			subscription.egressShard = shard
		}
		delta := &rtp.Packet{Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{0x41}}
		keyframe := &rtp.Packet{Header: rtp.Header{SequenceNumber: 2, Marker: true}, Payload: []byte{0x65}}
		if sharded {
			shard.enqueue(delta, layerDelta, time.Now())
			shard.enqueue(keyframe, layerKey, time.Now())
		} else {
			router.enqueueRTPFromSource(subscription, source, delta, layerDelta, time.Now())
			router.enqueueRTPFromSource(subscription, source, keyframe, layerKey, time.Now())
		}
		nackDone := make(chan struct{})
		go func() {
			defer close(nackDone)
			router.nackWorker(subscription)
		}()
		var shardDone chan struct{}
		if shard != nil {
			shardDone = make(chan struct{})
			go func() {
				defer close(shardDone)
				shard.run()
			}()
		}
		waitForRTPOutcome(t, func() bool {
			return subscription.rtpOriginalWriteSucceeded.Load() == 1
		})
		snapshot := rtpOutcomeSnapshot(t, router, subscription)
		wantEnqueued := uint64(2)
		if sharded {
			// The shared fanout queue evicts this packet before it reaches
			// the subscriber's own queue.
			wantEnqueued = 1
		}
		if !snapshot.Reconciliation.Complete || snapshot.QueueEvicted != 1 ||
			snapshot.QueueEnqueued != wantEnqueued || snapshot.OriginalWriteSucceeded != 1 {
			t.Fatalf("sharded=%t eviction disposition invalid: %+v", sharded, snapshot)
		}
		if shard != nil {
			shard.stop()
			<-shardDone
		}
		subscription.stop()
		<-nackDone
		return snapshot
	}

	direct := run(t, false)
	sharded := run(t, true)
	if direct.FanoutConsidered != sharded.FanoutConsidered ||
		direct.QueueDropped != sharded.QueueDropped ||
		direct.QueueEvicted != sharded.QueueEvicted ||
		direct.OriginalWriteSucceeded != sharded.OriginalWriteSucceeded ||
		!reflect.DeepEqual(direct.Reconciliation, sharded.Reconciliation) {
		t.Fatalf("direct and sharded terminal outcomes differ:\ndirect:  %+v\nsharded: %+v", direct, sharded)
	}
}

func waitForRTPOutcome(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for RTP disposition")
}
