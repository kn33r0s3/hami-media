package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type forwardingQueueGauge struct {
	max atomic.Uint64
}

func (g *forwardingQueueGauge) observe(depth int) {
	value := uint64(depth)
	for current := g.max.Load(); value > current; current = g.max.Load() {
		if g.max.CompareAndSwap(current, value) {
			return
		}
	}
}

type forwardingIsolationSummary struct {
	shards                   int
	healthyP95Max            time.Duration
	healthyP99Max            time.Duration
	healthyQueueDropPctMax   float64
	sharedShardHealthyP99Max time.Duration
	otherShardHealthyP99Max  time.Duration
	slowQueueMax             uint64
	slowQueueDrops           uint64
	slowWriteDelays          uint64
	recovery                 time.Duration
}

type localSFUProofOutcome struct {
	result sfuProofResult
	err    error
}

func TestLocalSFUSlowViewerIsolationDirectVsEgressShards(t *testing.T) {
	t.Setenv("HAMI_SFU_EGRESS_SHARDS", "")
	defaultRouter, err := newSFURouter(webrtc.NewAPI())
	if err != nil {
		t.Fatalf("create default router: %v", err)
	}
	if defaultRouter.egressShardCount != 0 {
		t.Fatalf("default egress shard count = %d, want disabled (0)", defaultRouter.egressShardCount)
	}
	if err := defaultRouter.close(); err != nil {
		t.Fatalf("close default router: %v", err)
	}

	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	summaries := make([]forwardingIsolationSummary, 0, 2)
	allCasesPassed := true
	for _, shards := range []int{0, 2} {
		name := "direct"
		if shards > 0 {
			name = "sharded"
		}
		if !t.Run(name, func(t *testing.T) {
			t.Setenv("HAMI_SFU_EGRESS_SHARDS", fmt.Sprint(shards))
			summary := runLocalSlowViewerIsolationCase(t, frames, shards)
			summaries = append(summaries, summary)
		}) {
			allCasesPassed = false
		}
	}
	if !allCasesPassed {
		return
	}
	if len(summaries) != 2 {
		return
	}
	t.Logf(
		"direct vs sharded: direct healthy p95/p99 max=%s/%s queueDropMax=%.2f%%; sharded healthy p95/p99 max=%s/%s queueDropMax=%.2f%%; sharded queueMax=%d",
		summaries[0].healthyP95Max,
		summaries[0].healthyP99Max,
		summaries[0].healthyQueueDropPctMax,
		summaries[1].healthyP95Max,
		summaries[1].healthyP99Max,
		summaries[1].healthyQueueDropPctMax,
		summaries[1].slowQueueMax,
	)
}

func runLocalSlowViewerIsolationCase(
	t *testing.T,
	frames []media.Sample,
	shards int,
) forwardingIsolationSummary {
	t.Helper()

	const viewerCount = 11
	const slowViewerID = "hami-sfu-viewer-1"
	injector := newFaultInjector()
	injector.SetWriteDelay(80 * time.Millisecond)

	samplingDone := make(chan struct{})
	var samplerWG sync.WaitGroup
	var subscriptionsMu sync.Mutex
	subscriptions := make(map[string]*sfuSubscription, viewerCount)
	gauges := make(map[string]*forwardingQueueGauge, viewerCount)
	config := sfuProofConfig{
		proofID:            fmt.Sprintf("slow-viewer-%d-shards", shards),
		tracks:             []sfuTrackSpec{{publisherID: "slow-viewer-publisher", trackID: "video"}},
		viewerTrackIndexes: make([]int, viewerCount),
		measureLatency:     true,
		videoInterval:      10 * time.Millisecond,
		faultInjection:     map[string]*faultInjector{slowViewerID: injector},
		observeSubscription: func(subscription *sfuSubscription) {
			gauge := &forwardingQueueGauge{}
			subscriptionsMu.Lock()
			subscriptions[subscription.viewerID] = subscription
			gauges[subscription.viewerID] = gauge
			subscriptionsMu.Unlock()

			samplerWG.Add(1)
			go func() {
				defer samplerWG.Done()
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				observe := func() {
					gauge.observe(len(subscription.rtpQueue))
				}
				for {
					observe()
					select {
					case <-samplingDone:
						observe()
						return
					case <-ticker.C:
					}
				}
			}()
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	runDone := make(chan localSFUProofOutcome, 1)
	go func() {
		result, err := runLocalSFUProofWithConfig(ctx, frames, 2200*time.Millisecond, config)
		close(samplingDone)
		samplerWG.Wait()
		runDone <- localSFUProofOutcome{result: result, err: err}
	}()

	deadline := time.Now().Add(15 * time.Second)
	for injector.Stats().DelayedWrites == 0 {
		if time.Now().After(deadline) {
			t.Fatal("slow viewer did not reach the injected writer delay")
		}
		select {
		case outcome := <-runDone:
			t.Fatalf("proof ended before slow viewer was delayed: err=%v", outcome.err)
		case <-time.After(5 * time.Millisecond):
		}
	}

	slowSubscription := waitForIsolationSubscription(t, &subscriptionsMu, subscriptions, slowViewerID)
	time.Sleep(350 * time.Millisecond)
	writesAtRelease := slowSubscription.rtpWriteSucceeded.Load()
	injector.SetWriteDelay(0)
	recovery := waitForSlowViewerRecovery(t, runDone, slowSubscription, writesAtRelease)

	outcome := <-runDone
	if outcome.err != nil {
		t.Fatalf("run real SFU forwarding proof: %v", outcome.err)
	}
	result := outcome.result
	if result.PublisherState != webrtcConnected || !result.CleanupVerified {
		t.Fatalf("proof did not connect and clean up its real peers: %+v", result)
	}
	if len(result.Viewers) != viewerCount {
		t.Fatalf("proof returned %d viewers, want %d", len(result.Viewers), viewerCount)
	}
	if result.LatencyEvidenceDirectory != "" {
		t.Cleanup(func() {
			if err := os.RemoveAll(result.LatencyEvidenceDirectory); err != nil {
				t.Errorf("remove latency evidence directory: %v", err)
			}
		})
	}

	injectorStats := injector.Stats()
	if injectorStats.DelayedWrites == 0 || time.Duration(injectorStats.WriteDelayNanos) < 80*time.Millisecond {
		t.Fatalf("slow viewer was not measurably blocked: %+v", injectorStats)
	}
	summary := forwardingIsolationSummary{
		shards:          shards,
		slowQueueMax:    gauges[slowViewerID].max.Load(),
		slowQueueDrops:  slowSubscription.rtpQueueDropped.Load(),
		slowWriteDelays: injectorStats.DelayedWrites,
		recovery:        recovery,
	}
	if summary.slowQueueMax == 0 {
		t.Fatal("slow-viewer forwarding queue never accumulated work")
	}
	if shards > 0 {
		slowShard := slowSubscription.egressShard
		sharedViewers := 0
		for viewerID, subscription := range subscriptions {
			if subscription.egressShard == slowShard {
				sharedViewers++
				t.Logf("shard assignment: viewer=%s shard=%d", viewerID, egressShardIndex(viewerID, shards))
			}
		}
		if sharedViewers < 2 {
			t.Fatalf("slow viewer shares its shard with only %d viewer(s), want a healthy viewer on the same shard", sharedViewers)
		}
	}

	for _, viewer := range result.Viewers {
		subscriptionsMu.Lock()
		subscription := subscriptions[viewer.ViewerID]
		gauge := gauges[viewer.ViewerID]
		subscriptionsMu.Unlock()
		if subscription == nil || gauge == nil {
			t.Fatalf("missing forwarding measurements for %s", viewer.ViewerID)
		}
		if viewer.Latency == nil || viewer.Latency.Frames == 0 || viewer.Received.PacketsReceived == 0 {
			t.Fatalf("viewer %s received no measurable media: %+v", viewer.ViewerID, viewer)
		}
		writes := subscription.rtpWriteSucceeded.Load()
		writeReceiveGap := 0.0
		if writes > viewer.Received.PacketsReceived {
			writeReceiveGap = 100 * float64(writes-viewer.Received.PacketsReceived) / float64(writes)
		}
		queueDrops := subscription.rtpQueueDropped.Load()
		queueDropPct := 0.0
		if denominator := queueDrops + viewer.Received.PacketsReceived; denominator > 0 {
			queueDropPct = 100 * float64(queueDrops) / float64(denominator)
		}
		if viewer.ViewerID != slowViewerID {
			if viewer.Latency.P95 > summary.healthyP95Max {
				summary.healthyP95Max = viewer.Latency.P95
			}
			if viewer.Latency.P99 > summary.healthyP99Max {
				summary.healthyP99Max = viewer.Latency.P99
			}
			if queueDropPct > summary.healthyQueueDropPctMax {
				summary.healthyQueueDropPctMax = queueDropPct
			}
			if shards > 0 && subscription.egressShard == slowSubscription.egressShard &&
				viewer.Latency.P99 > summary.sharedShardHealthyP99Max {
				summary.sharedShardHealthyP99Max = viewer.Latency.P99
			}
			if shards > 0 && subscription.egressShard != slowSubscription.egressShard &&
				viewer.Latency.P99 > summary.otherShardHealthyP99Max {
				summary.otherShardHealthyP99Max = viewer.Latency.P99
			}
		}
		scope := "per-viewer"
		if subscription.egressShard != nil {
			scope = "shared-shard"
		}
		t.Logf(
			"forwarding measurement: shards=%d viewer=%s p50=%s p95=%s p99=%s routerQueueDropPct=%.2f%% writeToReceiveGap=%.2f%% writes=%d received=%d queueScope=%s queueDepthMax=%d queueDrops=%d",
			shards,
			viewer.ViewerID,
			viewer.Latency.P50,
			viewer.Latency.P95,
			viewer.Latency.P99,
			queueDropPct,
			writeReceiveGap,
			writes,
			viewer.Received.PacketsReceived,
			scope,
			gauge.max.Load(),
			subscription.rtpQueueDropped.Load(),
		)
	}
	if shards == 0 && summary.healthyP99Max > 50*time.Millisecond {
		t.Fatalf("direct healthy-viewer p99 max = %s, exceeds the 50 ms isolation gate", summary.healthyP99Max)
	}
	if shards > 0 && summary.sharedShardHealthyP99Max > 50*time.Millisecond {
		t.Fatalf("healthy viewers sharing the slow viewer's shard had p99 max %s, exceeds the 50 ms isolation gate", summary.sharedShardHealthyP99Max)
	}
	if shards > 0 && summary.otherShardHealthyP99Max > 50*time.Millisecond {
		t.Fatalf("healthy viewers on other shards had p99 max %s, exceeds the 50 ms isolation gate", summary.otherShardHealthyP99Max)
	}
	if recovery > 500*time.Millisecond {
		t.Fatalf("slow viewer recovery = %s after releasing writer, want <= 500 ms", recovery)
	}
	t.Logf(
		"slow-viewer result: shards=%d injectedWrites=%d injectedBlock=%s queueDepthMax=%d queueDrops=%d recovery=%s",
		shards,
		summary.slowWriteDelays,
		time.Duration(injectorStats.WriteDelayNanos),
		summary.slowQueueMax,
		summary.slowQueueDrops,
		recovery,
	)
	return summary
}

func waitForIsolationSubscription(
	t *testing.T,
	mu *sync.Mutex,
	subscriptions map[string]*sfuSubscription,
	viewerID string,
) *sfuSubscription {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		subscription := subscriptions[viewerID]
		mu.Unlock()
		if subscription != nil {
			return subscription
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("subscription for %s was not observed", viewerID)
	return nil
}

func waitForSlowViewerRecovery(
	t *testing.T,
	runDone <-chan localSFUProofOutcome,
	subscription *sfuSubscription,
	writesAtRelease uint64,
) time.Duration {
	t.Helper()
	startedAt := time.Now()
	deadline := startedAt.Add(time.Second)
	for time.Now().Before(deadline) {
		if subscription.rtpWriteSucceeded.Load() > writesAtRelease {
			return time.Since(startedAt)
		}
		select {
		case outcome := <-runDone:
			t.Fatalf("proof ended before slow viewer recovered: err=%v", outcome.err)
		case <-time.After(time.Millisecond):
		}
	}
	t.Fatal("slow viewer did not resume writes within 1 s")
	return 0
}
