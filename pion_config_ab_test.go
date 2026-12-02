package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/interceptor/pkg/report"
	"github.com/pion/interceptor/pkg/stats"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/logging"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	pionABDefault = "pion-default"
	pionABHami    = "hami-router"
)

type pionABRun struct {
	Variant                  string   `json:"variant"`
	ViewerCount              int      `json:"viewer_count"`
	Iteration                int      `json:"iteration"`
	PeerConnections          int      `json:"peer_connections"`
	SetupMS                  float64  `json:"setup_ms"`
	MediaMS                  int64    `json:"media_ms"`
	CleanupMS                float64  `json:"cleanup_ms"`
	GoUserCPUSeconds         float64  `json:"go_user_cpu_seconds"`
	GoUserCPUCoreEquivalents float64  `json:"go_user_cpu_core_equivalents"`
	AllocatedBytesPerPeer    uint64   `json:"allocated_bytes_per_peer"`
	AllocationsPerPeer       uint64   `json:"allocations_per_peer"`
	HeapDeltaBytesPerPeer    int64    `json:"heap_delta_bytes_per_peer_at_ready"`
	GoroutinesBefore         int      `json:"goroutines_before"`
	GoroutinesReady          int      `json:"goroutines_ready"`
	GoroutinesPerPeer        float64  `json:"goroutines_delta_per_peer"`
	GoroutinesAfterClose     int      `json:"goroutines_after_close"`
	GoroutinesAfterSettle    int      `json:"goroutines_after_settle"`
	ForwardP50MaxMS          float64  `json:"forward_p50_max_ms"`
	ForwardP95MaxMS          float64  `json:"forward_p95_max_ms"`
	ForwardP99MaxMS          float64  `json:"forward_p99_max_ms"`
	NACKSequencesSent        uint64   `json:"nack_sequences_sent"`
	NACKPacketsSent          uint64   `json:"nack_packets_sent"`
	HamiNACKsReceived        uint64   `json:"hami_nacks_received"`
	HamiCacheRetransmits     uint64   `json:"hami_cache_retransmits"`
	RetransmittedPacketsSeen uint64   `json:"retransmitted_packets_seen"`
	InjectedDrops            uint64   `json:"injected_drops"`
	RTPQueueDrops            uint64   `json:"rtp_queue_drops"`
	CleanupVerified          bool     `json:"cleanup_verified"`
	ViewerPeersConnected     int      `json:"viewer_peers_connected"`
	ForwardingErrors         []string `json:"forwarding_errors"`
	ReportsEnabled           bool     `json:"rtcp_reports_enabled"`
	TWCCEnabled              bool     `json:"twcc_enabled"`
	SRTPReplayProtection     string   `json:"srtp_replay_protection"`
	totalAllocAtStart        uint64
	totalMallocsAtStart      uint64
	cpuAtStart               float64
	startedAt                time.Time
}

type pionABResults struct {
	GitSHA             string            `json:"git_sha"`
	WorktreeStatus     string            `json:"worktree_status"`
	GoVersion          string            `json:"go_version"`
	PionWebRTCVersion  string            `json:"pion_webrtc_version"`
	Workload           string            `json:"workload"`
	VariantDescription map[string]string `json:"variant_description"`
	Runs               []pionABRun       `json:"runs"`
}

func TestPionMediaConfigABExperiment(t *testing.T) {
	if os.Getenv("HAMI_RUN_PION_AB") != "1" {
		t.Skip("set HAMI_RUN_PION_AB=1 to run the local Pion configuration experiment")
	}

	gitSHA := pionABGitCommand(t, "rev-parse", "HEAD")
	worktreeStatus := pionABGitCommand(t, "status", "--short")
	results := pionABResults{
		GitSHA:            gitSHA,
		WorktreeStatus:    worktreeStatus,
		GoVersion:         runtime.Version(),
		PionWebRTCVersion: "github.com/pion/webrtc/v4 v4.2.26",
		Workload:          "one local H.264 publisher; direct SFU forwarding; 1 and 5 local viewers; 2 s media; 50 fps; viewer 1 drops RTP frame ordinal 1 once; 3 paired iterations per viewer count",
		VariantDescription: map[string]string{
			pionABDefault: "Router PeerConnections use webrtc.NewAPI(WithSettingEngine), hence Pion's default codecs and full default interceptors.",
			pionABHami:    "Router MediaEngine registers H.264 packetization-mode 1 plus RTX only; preserves RTCP reports, stats, simulcast extensions, TWCC, SRTP replay protection and the inbound NACK generator. Omits Pion's redundant NACK responder on router senders because Hami retransmits from its shared source cache.",
		},
	}

	for _, viewerCount := range []int{1, 5} {
		for iteration := 0; iteration < 3; iteration++ {
			order := []string{pionABDefault, pionABHami}
			if iteration%2 == 1 {
				order[0], order[1] = order[1], order[0]
			}
			for _, variant := range order {
				t.Run(fmt.Sprintf("%s/viewers-%d/iteration-%d", variant, viewerCount, iteration+1), func(t *testing.T) {
					results.Runs = append(results.Runs, runPionABSubprocess(t, variant, viewerCount, iteration+1))
				})
			}
		}
	}

	raw, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		t.Fatalf("marshal raw Pion A/B results: %v", err)
	}
	raw = append(raw, '\n')
	outputPath := os.Getenv("HAMI_PION_AB_OUTPUT")
	if outputPath == "" {
		outputPath = filepath.Join("results", "pion-config-ab.json")
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		t.Fatalf("create Pion A/B results directory: %v", err)
	}
	if err := os.WriteFile(outputPath, raw, 0o644); err != nil {
		t.Fatalf("write raw Pion A/B results to %s: %v", outputPath, err)
	}
	t.Logf("raw Pion A/B results: %s", outputPath)
}

func TestPionABWorker(t *testing.T) {
	if os.Getenv("HAMI_PION_AB_WORKER") != "1" {
		t.Skip("worker is launched by TestPionMediaConfigABExperiment")
	}
	variant := os.Getenv("HAMI_PION_AB_VARIANT")
	viewerCount, err := strconv.Atoi(os.Getenv("HAMI_PION_AB_VIEWERS"))
	if err != nil {
		t.Fatalf("parse worker viewer count: %v", err)
	}
	iteration, err := strconv.Atoi(os.Getenv("HAMI_PION_AB_ITERATION"))
	if err != nil {
		t.Fatalf("parse worker iteration: %v", err)
	}
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 sample: %v", err)
	}
	run := runPionABCase(t, frames, variant, viewerCount, iteration)
	fmt.Printf("PION_AB_WORKER_JSON %s\n", pionABJSON(t, run))
}

func runPionABSubprocess(t *testing.T, variant string, viewerCount, iteration int) pionABRun {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestPionABWorker$")
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "HAMI_RUN_PION_AB=") || strings.HasPrefix(entry, "HAMI_PION_AB_") {
			continue
		}
		env = append(env, entry)
	}
	command.Env = append(env,
		"HAMI_PION_AB_WORKER=1",
		"HAMI_PION_AB_VARIANT="+variant,
		"HAMI_PION_AB_VIEWERS="+strconv.Itoa(viewerCount),
		"HAMI_PION_AB_ITERATION="+strconv.Itoa(iteration),
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("run isolated Pion worker %s/%d/%d: %v\n%s", variant, viewerCount, iteration, err, output)
	}
	const marker = "PION_AB_WORKER_JSON "
	for _, line := range strings.Split(string(output), "\n") {
		if !strings.HasPrefix(line, marker) {
			continue
		}
		var run pionABRun
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, marker)), &run); err != nil {
			t.Fatalf("decode isolated Pion worker result: %v\n%s", err, output)
		}
		return run
	}
	t.Fatalf("isolated Pion worker returned no result\n%s", output)
	return pionABRun{}
}

func runPionABCase(t *testing.T, frames []media.Sample, variant string, viewerCount, iteration int) pionABRun {
	t.Helper()
	runtime.GC()
	time.Sleep(50 * time.Millisecond)

	var startMem, readyMem runtime.MemStats
	runtime.ReadMemStats(&startMem)
	startedAt := time.Now()
	cpuAtStart, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatal(err)
	}
	measurement := pionABRun{
		Variant:              variant,
		ViewerCount:          viewerCount,
		Iteration:            iteration,
		PeerConnections:      2 + viewerCount*2,
		GoroutinesBefore:     runtime.NumGoroutine(),
		totalAllocAtStart:    startMem.TotalAlloc,
		totalMallocsAtStart:  startMem.Mallocs,
		cpuAtStart:           cpuAtStart,
		startedAt:            startedAt,
		ReportsEnabled:       true,
		TWCCEnabled:          true,
		SRTPReplayProtection: "Pion default; no replay-protection override",
	}
	var mediaReadyAt, cleanupStartedAt, cleanupCompletedAt time.Time
	var goroutinesReady int
	var heapAtReady uint64
	injector := newFaultInjector().DropFrame(1)
	subscriptions := make(map[string]*sfuSubscription, viewerCount)
	viewerIndexes := make([]int, viewerCount)
	for i := range viewerIndexes {
		viewerIndexes[i] = 0
	}
	apiFactory := newPionABAPIFactory(variant)
	config := sfuProofConfig{
		proofID:            fmt.Sprintf("pion-ab-%s-%d-%d", variant, viewerCount, iteration),
		tracks:             []sfuTrackSpec{{publisherID: "pion-ab-publisher", trackID: "video"}},
		viewerTrackIndexes: viewerIndexes,
		measureLatency:     true,
		videoInterval:      20 * time.Millisecond,
		faultInjection:     map[string]*faultInjector{"hami-sfu-viewer-1": injector},
		routerAPIFactory:   apiFactory,
		onMediaReady: func() {
			mediaReadyAt = time.Now()
			runtime.GC()
			runtime.ReadMemStats(&readyMem)
			heapAtReady = readyMem.HeapAlloc
			goroutinesReady = runtime.NumGoroutine()
		},
		onCleanupStart: func() {
			cleanupStartedAt = time.Now()
		},
		onCleanupComplete: func() {
			cleanupCompletedAt = time.Now()
		},
		observeSubscription: func(subscription *sfuSubscription) {
			subscriptions[subscription.viewerID] = subscription
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	result, err := runLocalSFUProofWithConfig(ctx, frames, 2*time.Second, config)
	cancel()
	if err != nil {
		t.Fatalf("run %s with %d viewers: %v", variant, viewerCount, err)
	}
	if mediaReadyAt.IsZero() || cleanupStartedAt.IsZero() || cleanupCompletedAt.IsZero() {
		t.Fatalf("measurement callbacks missing: ready=%v cleanupStart=%v cleanupComplete=%v",
			mediaReadyAt, cleanupStartedAt, cleanupCompletedAt)
	}
	if !result.CleanupVerified {
		t.Fatal("router cleanup was not verified")
	}
	if result.LatencyEvidenceDirectory != "" {
		if err := os.RemoveAll(result.LatencyEvidenceDirectory); err != nil {
			t.Fatalf("remove latency evidence %s: %v", result.LatencyEvidenceDirectory, err)
		}
	}

	var totalNACKSequences, totalNACKPackets, totalRetransmitted uint64
	var p50Max, p95Max, p99Max float64
	connectedViewers := 0
	for _, viewer := range result.Viewers {
		if viewer.PeerConnection == peerConnectionConnected {
			connectedViewers++
		}
		totalNACKSequences += viewer.NACKSequencesSent
		totalNACKPackets += viewer.NACKPacketsSent
		totalRetransmitted += viewer.RetransmittedPackets
		if viewer.Latency != nil {
			p50Max = max(p50Max, float64(viewer.Latency.P50)/float64(time.Millisecond))
			p95Max = max(p95Max, float64(viewer.Latency.P95)/float64(time.Millisecond))
			p99Max = max(p99Max, float64(viewer.Latency.P99)/float64(time.Millisecond))
		}
	}
	var hamiNACKs, hamiCacheRetransmits uint64
	for _, subscription := range subscriptions {
		feedback := subscription.feedbackSnapshot()
		hamiNACKs += feedback.NACKReceived
		hamiCacheRetransmits += feedback.NACKRetransmitted
	}
	if totalNACKSequences == 0 || totalNACKPackets == 0 || hamiNACKs == 0 ||
		hamiCacheRetransmits == 0 || totalRetransmitted == 0 || injector.Stats().DroppedTotal == 0 {
		t.Fatalf("real NACK recovery was not observed: sent=%d/%d received=%d cacheRetransmits=%d viewerRetransmits=%d drops=%d",
			totalNACKSequences, totalNACKPackets, hamiNACKs, hamiCacheRetransmits,
			totalRetransmitted, injector.Stats().DroppedTotal)
	}

	var endMem runtime.MemStats
	runtime.ReadMemStats(&endMem)
	cpuAtEnd, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatal(err)
	}
	cpuSeconds := cpuAtEnd - measurement.cpuAtStart
	wall := time.Since(startedAt)
	goroutinesAfterClose := runtime.NumGoroutine()
	time.Sleep(200 * time.Millisecond)
	goroutinesAfterSettle := runtime.NumGoroutine()
	peerCount := uint64(measurement.PeerConnections)
	allocatedBytes := endMem.TotalAlloc - measurement.totalAllocAtStart
	allocatedAllocs := endMem.Mallocs - measurement.totalMallocsAtStart
	heapDelta := int64(heapAtReady) - int64(startMem.HeapAlloc)

	measurement.SetupMS = float64(mediaReadyAt.Sub(startedAt)) / float64(time.Millisecond)
	measurement.MediaMS = result.MediaDurationMS
	measurement.CleanupMS = float64(cleanupCompletedAt.Sub(cleanupStartedAt)) / float64(time.Millisecond)
	measurement.GoUserCPUSeconds = cpuSeconds
	if wall > 0 {
		measurement.GoUserCPUCoreEquivalents = cpuSeconds / wall.Seconds()
	}
	measurement.AllocatedBytesPerPeer = allocatedBytes / peerCount
	measurement.AllocationsPerPeer = allocatedAllocs / peerCount
	measurement.HeapDeltaBytesPerPeer = heapDelta / int64(peerCount)
	measurement.GoroutinesReady = goroutinesReady
	measurement.GoroutinesPerPeer = float64(goroutinesReady-measurement.GoroutinesBefore) / float64(peerCount)
	measurement.GoroutinesAfterClose = goroutinesAfterClose
	measurement.GoroutinesAfterSettle = goroutinesAfterSettle
	measurement.ForwardP50MaxMS = p50Max
	measurement.ForwardP95MaxMS = p95Max
	measurement.ForwardP99MaxMS = p99Max
	measurement.NACKSequencesSent = totalNACKSequences
	measurement.NACKPacketsSent = totalNACKPackets
	measurement.HamiNACKsReceived = hamiNACKs
	measurement.HamiCacheRetransmits = hamiCacheRetransmits
	measurement.RetransmittedPacketsSeen = totalRetransmitted
	measurement.InjectedDrops = injector.Stats().DroppedTotal
	measurement.RTPQueueDrops = result.RTPQueueDrops
	measurement.CleanupVerified = result.CleanupVerified
	measurement.ViewerPeersConnected = connectedViewers
	measurement.ForwardingErrors = result.ForwardingErrors
	return measurement
}

func newPionABAPIFactory(variant string) func(webrtc.SettingEngine, sfuRouterPeerRole) (*webrtc.API, error) {
	return func(settings webrtc.SettingEngine, role sfuRouterPeerRole) (*webrtc.API, error) {
		if variant == pionABDefault {
			return webrtc.NewAPI(webrtc.WithSettingEngine(settings)), nil
		}
		return newHamiRouterExperimentAPI(settings, role)
	}
}

func newHamiRouterExperimentAPI(settings webrtc.SettingEngine, role sfuRouterPeerRole) (*webrtc.API, error) {
	mediaEngine := &webrtc.MediaEngine{}
	feedback := []webrtc.RTCPFeedback{
		{Type: "goog-remb"},
		{Type: "ccm", Parameter: "fir"},
		{Type: "nack"},
		{Type: "nack", Parameter: "pli"},
	}
	if err := mediaEngine.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:     webrtc.MimeTypeH264,
			ClockRate:    90000,
			SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
			RTCPFeedback: feedback,
		},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, fmt.Errorf("register H.264 experiment codec: %w", err)
	}
	if err := mediaEngine.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeRTX,
			ClockRate:   90000,
			SDPFmtpLine: "apt=102",
		},
		PayloadType: 103,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, fmt.Errorf("register H.264 RTX experiment codec: %w", err)
	}

	registry := &interceptor.Registry{}
	loggerFactory := logging.NewDefaultLoggerFactory()
	if err := webrtc.ConfigureRTCPReportsWithOptions(
		registry,
		[]report.ReceiverOption{report.WithReceiverLoggerFactory(loggerFactory)},
		report.WithSenderLoggerFactory(loggerFactory),
	); err != nil {
		return nil, fmt.Errorf("configure experiment RTCP reports: %w", err)
	}
	if err := webrtc.ConfigureSimulcastExtensionHeaders(mediaEngine); err != nil {
		return nil, fmt.Errorf("configure experiment simulcast extensions: %w", err)
	}
	if err := webrtc.ConfigureStatsInterceptorWithOptions(registry, stats.WithLoggerFactory(loggerFactory)); err != nil {
		return nil, fmt.Errorf("configure experiment stats interceptor: %w", err)
	}
	if err := webrtc.ConfigureTWCCSenderWithOptions(mediaEngine, registry, twcc.WithLoggerFactory(loggerFactory)); err != nil {
		return nil, fmt.Errorf("configure experiment TWCC: %w", err)
	}

	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeVideo)
	mediaEngine.RegisterFeedback(
		webrtc.RTCPFeedback{Type: "nack", Parameter: "pli"},
		webrtc.RTPCodecTypeVideo,
	)
	if role == sfuRouterPublisherPeerRole {
		generator, err := nack.NewGeneratorInterceptor(nack.WithGeneratorLoggerFactory(loggerFactory))
		if err != nil {
			return nil, fmt.Errorf("configure inbound NACK generation: %w", err)
		}
		registry.Add(generator)
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings),
	), nil
}

func pionABGoCPUSeconds() (float64, error) {
	samples := []metrics.Sample{{Name: "/cpu/classes/user:cpu-seconds"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindFloat64 {
		return 0, fmt.Errorf("Go runtime CPU metric has unexpected kind %v", samples[0].Value.Kind())
	}
	return samples[0].Value.Float64(), nil
}

func pionABGitCommand(t *testing.T, args ...string) string {
	t.Helper()
	output, err := exec.Command("git", args...).Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(output))
}

func pionABJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal Pion experiment measurement: %v", err)
	}
	return string(raw)
}
