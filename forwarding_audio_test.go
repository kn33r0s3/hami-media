package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type forwardingAudioScenario struct {
	name          string
	viewers       int
	queueCapacity int
	packetRate    time.Duration
}

type forwardingAudioViewerResult struct {
	ViewerID           string        `json:"viewer_id"`
	ReceivedPackets    uint64        `json:"received_packets"`
	ReceivedBytes      uint64        `json:"received_bytes"`
	RTPWriteSucceeded  uint64        `json:"rtp_write_succeeded"`
	QueueDrops         uint64        `json:"queue_drops"`
	QueueCapacity      int           `json:"queue_capacity"`
	QueueDepthMax      uint64        `json:"queue_depth_max_sampled"`
	ForwardSamples     int           `json:"enqueue_to_write_sample_count"`
	ForwardP50         time.Duration `json:"enqueue_to_write_p50_ns"`
	ForwardP95         time.Duration `json:"enqueue_to_write_p95_ns"`
	ForwardP99         time.Duration `json:"enqueue_to_write_p99_ns"`
	ForwardSamplesFile string        `json:"enqueue_to_write_samples_file,omitempty"`
	Codec              string        `json:"codec"`
	FirstTimestamp     uint32        `json:"first_rtp_timestamp"`
	LastTimestamp      uint32        `json:"last_rtp_timestamp"`
	MediaPacketsPerS   float64       `json:"media_packets_per_second"`
	Duration           time.Duration `json:"duration_ns"`
}

type forwardingAudioTrial struct {
	Scenario               string                        `json:"scenario"`
	Iteration              int                           `json:"iteration"`
	Forwarding             string                        `json:"forwarding"`
	EgressShards           int                           `json:"egress_shards"`
	ViewerCount            int                           `json:"viewer_count"`
	QueueCapacity          int                           `json:"queue_capacity"`
	PacketInterval         time.Duration                 `json:"packet_interval_ns"`
	TargetPacketsPerSecond float64                       `json:"target_packets_per_second"`
	Duration               time.Duration                 `json:"duration_ns"`
	GoUserCPUSeconds       float64                       `json:"go_user_cpu_seconds"`
	AllocatedBytes         uint64                        `json:"allocated_bytes"`
	Allocations            uint64                        `json:"allocations"`
	HeapAllocDelta         int64                         `json:"heap_alloc_delta_bytes"`
	GCCycles               uint32                        `json:"gc_cycles"`
	GCPauseDelta           time.Duration                 `json:"gc_pause_delta_ns"`
	GoroutinesBefore       int                           `json:"goroutines_before"`
	GoroutinesAfterClose   int                           `json:"goroutines_after_close"`
	GoroutinesAfterSettle  int                           `json:"goroutines_after_settle"`
	PublisherSamplesSent   uint64                        `json:"publisher_samples_sent"`
	PublisherState         string                        `json:"publisher_state"`
	RouterQueueDrops       uint64                        `json:"router_queue_drops"`
	CleanupVerified        bool                          `json:"cleanup_verified"`
	Viewers                []forwardingAudioViewerResult `json:"viewers"`
}

type forwardingAudioDocument struct {
	EvidenceType string                 `json:"evidence_type"`
	LocalOnly    bool                   `json:"local_only"`
	StartedAt    time.Time              `json:"started_at_utc"`
	GitRevision  string                 `json:"git_revision"`
	GoVersion    string                 `json:"go_version"`
	GoOS         string                 `json:"goos"`
	GoArch       string                 `json:"goarch"`
	NumCPU       int                    `json:"num_cpu"`
	SourceSHA256 map[string]string      `json:"source_sha256"`
	Method       string                 `json:"method"`
	Limitations  []string               `json:"limitations"`
	Trials       []forwardingAudioTrial `json:"trials"`
}

type forwardingAudioCapture struct {
	received atomic.Uint64
	bytes    atomic.Uint64
	first    atomic.Uint32
	last     atomic.Uint32
	codec    atomic.Value
	firstSet atomic.Bool
}

func TestParameterizedLocalSFUAudioForwardingMatrix(t *testing.T) {
	if os.Getenv("HAMI_RUN_FORWARDING_MATRIX") != "1" {
		t.Skip("set HAMI_RUN_FORWARDING_MATRIX=1 to run the local PCMU SFU matrix")
	}

	startedAt := time.Now().UTC()
	document := forwardingAudioDocument{
		EvidenceType: "TEST",
		LocalOnly:    true,
		StartedAt:    startedAt,
		GitRevision:  matrixGitOutput(t, "rev-parse", "HEAD"),
		GoVersion:    runtime.Version(),
		GoOS:         runtime.GOOS,
		GoArch:       runtime.GOARCH,
		NumCPU:       runtime.NumCPU(),
		SourceSHA256: matrixSourceHashes(t),
		Method:       "Local loopback Pion PCMU audio publisher forwarded by the production SFU router to local viewers. Direct and two-shard arms, three repeats, with queue capacities and packet intervals varied. Latency percentiles are per-RTP enqueue-to-write completion.",
		Limitations: []string{
			"Loopback Pion only; no physical device, Wi-Fi, WAN, TURN, or audio decoding/playback.",
			"All viewers are healthy; this audio run does not inject slow writers.",
			"Latency percentiles cover router enqueue-to-write completion, not one-way audio network latency.",
			"No deliberate loss is injected; NACK retransmission is not applicable to this PCMU workload.",
		},
	}
	outputDir := os.Getenv("HAMI_FORWARDING_MATRIX_DIR")
	if outputDir == "" {
		outputDir = filepath.Join(
			"results",
			"forwarding-capacity-"+startedAt.Format("20060102")+"-"+document.GitRevision[:min(7, len(document.GitRevision))],
		)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatalf("create audio matrix output directory: %v", err)
	}
	outputPath := filepath.Join(outputDir, "forwarding-audio-matrix.json")
	persist := func() {
		t.Helper()
		raw, err := json.MarshalIndent(document, "", "  ")
		if err != nil {
			t.Fatalf("encode audio matrix results: %v", err)
		}
		raw = append(raw, '\n')
		if err := os.WriteFile(outputPath, raw, 0o644); err != nil {
			t.Fatalf("write audio matrix results: %v", err)
		}
	}
	persist()

	scenarios := []forwardingAudioScenario{
		{name: "pcmu-50pps-q16", viewers: 4, queueCapacity: 16, packetRate: 20 * time.Millisecond},
		{name: "pcmu-100pps-q64", viewers: 11, queueCapacity: 64, packetRate: 10 * time.Millisecond},
	}
	for scenarioIndex, scenario := range scenarios {
		for iteration := 1; iteration <= 3; iteration++ {
			arms := []int{0, 2}
			if (scenarioIndex+iteration)%2 == 0 {
				arms[0], arms[1] = arms[1], arms[0]
			}
			for _, shardCount := range arms {
				forwarding := "direct"
				if shardCount > 0 {
					forwarding = "sharded"
				}
				name := fmt.Sprintf("%s/%s/repeat-%d", scenario.name, forwarding, iteration)
				t.Run(name, func(t *testing.T) {
					trial := runForwardingAudioTrial(t, scenario, shardCount, iteration, outputDir)
					document.Trials = append(document.Trials, trial)
					persist()
					t.Logf(
						"audio matrix trial: scenario=%s forwarding=%s repeat=%d viewers=%d interval=%s queue=%d received=%d drops=%d cpu=%.3fs cleanup=%t",
						trial.Scenario,
						trial.Forwarding,
						trial.Iteration,
						trial.ViewerCount,
						trial.PacketInterval,
						trial.QueueCapacity,
						audioReceivedTotal(trial.Viewers),
						trial.RouterQueueDrops,
						trial.GoUserCPUSeconds,
						trial.CleanupVerified,
					)
				})
			}
		}
	}
	t.Logf("raw PCMU forwarding matrix: %s (%d trials)", outputPath, len(document.Trials))
}

func runForwardingAudioTrial(
	t *testing.T,
	scenario forwardingAudioScenario,
	shardCount int,
	iteration int,
	outputDir string,
) forwardingAudioTrial {
	t.Helper()
	shardsEnv := ""
	if shardCount > 0 {
		shardsEnv = fmt.Sprint(shardCount)
	}
	t.Setenv("HAMI_SFU_EGRESS_SHARDS", shardsEnv)

	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("configure loopback-only ICE: %v", err)
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	router, err := newSFURouter(api)
	if err != nil {
		t.Fatalf("create audio router: %v", err)
	}
	router.rtpQueueCapacity = scenario.queueCapacity
	router.egressQueueCapacity = scenario.queueCapacity
	routerClosed := false
	defer func() {
		if !routerClosed {
			if closeErr := router.close(); closeErr != nil {
				t.Errorf("close audio router: %v", closeErr)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	publisherID := "audio-matrix-publisher"
	trackID := "audio"
	key := sfuTrackKey{PublisherID: publisherID, TrackID: trackID}
	codec := webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypePCMU,
		ClockRate: audioSampleRate,
		Channels:  1,
	}
	audioTrack, err := webrtc.NewTrackLocalStaticSample(codec, trackID, trackID)
	if err != nil {
		t.Fatalf("create PCMU publisher track: %v", err)
	}
	publisher, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create audio publisher peer: %v", err)
	}
	publisherClosed := false
	defer func() {
		if !publisherClosed {
			_ = publisher.Close()
		}
	}()
	sender, err := publisher.AddTrack(audioTrack)
	if err != nil {
		t.Fatalf("add PCMU publisher track: %v", err)
	}
	drainRTCP(sender)
	routerPublisher, err := router.registerPublisher(api, publisherID)
	if err != nil {
		t.Fatalf("register audio publisher: %v", err)
	}
	if err := negotiateLoopbackPeers(ctx, "audio matrix publisher", publisher, routerPublisher, "m=audio"); err != nil {
		t.Fatalf("negotiate audio publisher: %v", err)
	}

	packetInterval := scenario.packetRate
	sample := pcmuSample(packetInterval)
	if err := audioTrack.WriteSample(sample); err != nil {
		t.Fatalf("write initial PCMU sample: %v", err)
	}
	source := sfuMediaSource{key: key, track: audioTrack}
	if err := router.waitForTracks(ctx, []sfuMediaSource{source}); err != nil {
		t.Fatalf("wait for audio track registration: %v", err)
	}

	viewerClients := make([]*webrtc.PeerConnection, 0, scenario.viewers)
	viewerClientsClosed := false
	defer func() {
		if !viewerClientsClosed {
			for _, viewerClient := range viewerClients {
				_ = viewerClient.Close()
			}
		}
	}()
	viewerIDs := make([]string, 0, scenario.viewers)
	captures := make(map[string]*forwardingAudioCapture, scenario.viewers)
	subscriptions := make(map[string]*sfuSubscription, scenario.viewers)
	gauges := make(map[string]*forwardingQueueGauge, scenario.viewers)
	forwardingSamples := make(map[string]*forwardingSampleCollector, scenario.viewers)
	router.forwardingSample = func(viewerID string, elapsed time.Duration) {
		if collector := forwardingSamples[viewerID]; collector != nil {
			collector.record(elapsed)
		}
	}
	var subscriptionsMu sync.Mutex
	var queueSamplerWG sync.WaitGroup
	queueSamplerDone := make(chan struct{})
	var queueSamplerStop sync.Once
	stopQueueSampler := func() {
		queueSamplerStop.Do(func() { close(queueSamplerDone) })
		queueSamplerWG.Wait()
	}
	defer stopQueueSampler()

	viewerPairs := make([]peerNegotiationPair, 0, scenario.viewers)
	for index := 0; index < scenario.viewers; index++ {
		viewerID := fmt.Sprintf("audio-matrix-viewer-%d", index+1)
		viewerIDs = append(viewerIDs, viewerID)
		capture := &forwardingAudioCapture{}
		captures[viewerID] = capture
		forwardingSamples[viewerID] = &forwardingSampleCollector{}

		client, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatalf("create audio viewer %s client: %v", viewerID, err)
		}
		viewerClients = append(viewerClients, client)
		client.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			if remote.Codec().MimeType != webrtc.MimeTypePCMU {
				return
			}
			capture.codec.Store(remote.Codec().MimeType)
			go func() {
				for {
					packet, _, readErr := remote.ReadRTP()
					if readErr != nil {
						return
					}
					if capture.firstSet.CompareAndSwap(false, true) {
						capture.first.Store(packet.Timestamp)
					}
					capture.last.Store(packet.Timestamp)
					capture.received.Add(1)
					capture.bytes.Add(uint64(len(packet.Payload)))
				}
			}()
		})
		if _, err := client.AddTransceiverFromKind(
			webrtc.RTPCodecTypeAudio,
			webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
		); err != nil {
			t.Fatalf("add audio transceiver for %s: %v", viewerID, err)
		}
		serverPeer, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatalf("create audio router peer for %s: %v", viewerID, err)
		}
		if err := router.registerViewer(viewerID, serverPeer); err != nil {
			_ = serverPeer.Close()
			t.Fatalf("register audio viewer %s: %v", viewerID, err)
		}
		if err := router.authorizeSubscription(viewerID, key); err != nil {
			t.Fatalf("authorize audio viewer %s: %v", viewerID, err)
		}
		if err := router.subscribe(viewerID, key); err != nil {
			t.Fatalf("subscribe audio viewer %s: %v", viewerID, err)
		}
		router.mu.RLock()
		subscription := router.viewers[viewerID].subscriptions[key]
		router.mu.RUnlock()
		subscriptionsMu.Lock()
		subscriptions[viewerID] = subscription
		gauge := &forwardingQueueGauge{}
		gauges[viewerID] = gauge
		subscriptionsMu.Unlock()

		queueSamplerWG.Add(1)
		go func(subscription *sfuSubscription, gauge *forwardingQueueGauge) {
			defer queueSamplerWG.Done()
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			for {
				if subscription.egressShard != nil {
					gauge.observe(len(subscription.egressShard.queue))
				} else {
					gauge.observe(len(subscription.rtpQueue))
				}
				select {
				case <-queueSamplerDone:
					return
				case <-ticker.C:
				}
			}
		}(subscription, gauge)

		viewerPairs = append(viewerPairs, peerNegotiationPair{
			name:          "audio viewer " + viewerID,
			offerer:       client,
			answerer:      serverPeer,
			mediaSections: []string{"m=audio"},
		})
	}
	if err := negotiateLoopbackPairsBounded(ctx, viewerPairs, peerNegotiationConcurrency); err != nil {
		t.Fatalf("negotiate audio viewers: %v", err)
	}

	var memBefore, memAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memBefore)
	cpuBefore, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read audio CPU before media: %v", err)
	}
	goroutinesBefore := runtime.NumGoroutine()
	sendStarted := time.Now()
	samplesSent, err := sendPCMUFor(ctx, audioTrack, packetInterval, 1500*time.Millisecond)
	if err != nil {
		t.Fatalf("send local PCMU media: %v", err)
	}
	mediaDuration := time.Since(sendStarted)
	for _, viewerID := range viewerIDs {
		capture := captures[viewerID]
		deadline := time.Now().Add(2 * time.Second)
		for capture.received.Load() < 5 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if capture.received.Load() == 0 {
			t.Fatalf("audio viewer %s received no RTP packets", viewerID)
		}
	}
	cpuAfter, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read audio CPU after media: %v", err)
	}
	runtime.ReadMemStats(&memAfter)

	trial := forwardingAudioTrial{
		Scenario:               scenario.name,
		Iteration:              iteration,
		Forwarding:             "direct",
		EgressShards:           shardCount,
		ViewerCount:            scenario.viewers,
		QueueCapacity:          scenario.queueCapacity,
		PacketInterval:         packetInterval,
		TargetPacketsPerSecond: float64(time.Second) / float64(packetInterval),
		Duration:               mediaDuration,
		GoUserCPUSeconds:       cpuAfter - cpuBefore,
		AllocatedBytes:         memAfter.TotalAlloc - memBefore.TotalAlloc,
		Allocations:            memAfter.Mallocs - memBefore.Mallocs,
		HeapAllocDelta:         int64(memAfter.HeapAlloc) - int64(memBefore.HeapAlloc),
		GCCycles:               memAfter.NumGC - memBefore.NumGC,
		GCPauseDelta:           time.Duration(memAfter.PauseTotalNs - memBefore.PauseTotalNs),
		GoroutinesBefore:       goroutinesBefore,
		PublisherSamplesSent:   samplesSent,
		PublisherState:         publisher.ConnectionState().String(),
		Viewers:                make([]forwardingAudioViewerResult, 0, scenario.viewers),
	}
	if shardCount > 0 {
		trial.Forwarding = "sharded"
	}
	for _, viewerID := range viewerIDs {
		capture := captures[viewerID]
		subscription := subscriptions[viewerID]
		queueCapacity := cap(subscription.rtpQueue)
		if subscription.egressShard != nil {
			queueCapacity = cap(subscription.egressShard.queue)
		}
		if queueCapacity != scenario.queueCapacity {
			t.Fatalf("audio viewer %s queue capacity = %d, want %d", viewerID, queueCapacity, scenario.queueCapacity)
		}
		codecName, _ := capture.codec.Load().(string)
		metric := forwardingAudioViewerResult{
			ViewerID:          viewerID,
			ReceivedPackets:   capture.received.Load(),
			ReceivedBytes:     capture.bytes.Load(),
			RTPWriteSucceeded: subscription.rtpWriteSucceeded.Load(),
			QueueDrops:        subscription.rtpQueueDropped.Load(),
			QueueCapacity:     queueCapacity,
			QueueDepthMax:     gauges[viewerID].max.Load(),
			Codec:             codecName,
			FirstTimestamp:    capture.first.Load(),
			LastTimestamp:     capture.last.Load(),
			Duration:          mediaDuration,
		}
		rawForwardingSamples := forwardingSamples[viewerID].snapshot()
		metric.ForwardSamples = len(rawForwardingSamples)
		metric.ForwardP50 = Percentile(rawForwardingSamples, 50)
		metric.ForwardP95 = Percentile(rawForwardingSamples, 95)
		metric.ForwardP99 = Percentile(rawForwardingSamples, 99)
		if len(rawForwardingSamples) > 0 {
			relative := filepath.Join(
				"rtp-latency",
				scenario.name,
				trial.Forwarding,
				fmt.Sprintf("repeat-%d-viewer-%02d.jsonl", iteration, len(trial.Viewers)+1),
			)
			destination := filepath.Join(
				outputDir,
				relative,
			)
			if err := writeForwardingSamples(destination, rawForwardingSamples); err != nil {
				t.Fatalf("preserve audio RTP latency samples for %s: %v", viewerID, err)
			}
			metric.ForwardSamplesFile = relative
		}
		if mediaDuration > 0 {
			metric.MediaPacketsPerS = float64(metric.ReceivedPackets) / mediaDuration.Seconds()
		}
		trial.RouterQueueDrops += metric.QueueDrops
		trial.Viewers = append(trial.Viewers, metric)
	}

	stopQueueSampler()
	for _, viewerID := range viewerIDs {
		if err := router.unsubscribe(viewerID, key); err != nil {
			t.Fatalf("unsubscribe audio viewer %s: %v", viewerID, err)
		}
	}
	if err := router.unregisterTrack(key); err != nil {
		t.Fatalf("unregister audio track: %v", err)
	}
	for _, viewerID := range viewerIDs {
		if err := router.removeViewer(viewerID); err != nil {
			t.Fatalf("remove audio viewer %s: %v", viewerID, err)
		}
	}
	if err := router.close(); err != nil {
		t.Fatalf("close audio router: %v", err)
	}
	routerClosed = true
	tracksRemaining, viewersRemaining, subscriptionsRemaining, authRemaining := router.counts()
	trial.CleanupVerified = tracksRemaining == 0 &&
		viewersRemaining == 0 &&
		subscriptionsRemaining == 0 &&
		authRemaining == 0
	if !trial.CleanupVerified {
		t.Fatalf("audio router cleanup left tracks=%d viewers=%d subscriptions=%d authorizations=%d",
			tracksRemaining, viewersRemaining, subscriptionsRemaining, authRemaining)
	}
	for _, viewerClient := range viewerClients {
		if closeErr := viewerClient.Close(); closeErr != nil {
			t.Errorf("close audio viewer client: %v", closeErr)
		}
	}
	viewerClientsClosed = true
	if closeErr := publisher.Close(); closeErr != nil {
		t.Errorf("close audio publisher client: %v", closeErr)
	}
	publisherClosed = true
	trial.GoroutinesAfterClose = runtime.NumGoroutine()
	time.Sleep(200 * time.Millisecond)
	trial.GoroutinesAfterSettle = runtime.NumGoroutine()
	return trial
}

func pcmuSample(interval time.Duration) media.Sample {
	payloadBytes := int(time.Duration(audioSampleRate) * interval / time.Second)
	if payloadBytes < 1 {
		payloadBytes = 1
	}
	payload := make([]byte, payloadBytes)
	for index := range payload {
		payload[index] = 0xff
	}
	return media.Sample{Data: payload, Duration: interval}
}

func sendPCMUFor(
	ctx context.Context,
	track *webrtc.TrackLocalStaticSample,
	interval time.Duration,
	duration time.Duration,
) (uint64, error) {
	if interval <= 0 || duration <= 0 {
		return 0, fmt.Errorf("audio interval and duration must be positive")
	}
	sample := pcmuSample(interval)
	deadline := time.NewTimer(duration)
	defer deadline.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var sent uint64
	if err := track.WriteSample(sample); err != nil {
		return sent, err
	}
	sent++
	for {
		select {
		case <-ctx.Done():
			return sent, ctx.Err()
		case <-deadline.C:
			return sent, nil
		case <-ticker.C:
			if err := track.WriteSample(sample); err != nil {
				return sent, err
			}
			sent++
		}
	}
}

func audioReceivedTotal(viewers []forwardingAudioViewerResult) uint64 {
	var total uint64
	for _, viewer := range viewers {
		total += viewer.ReceivedPackets
	}
	return total
}
