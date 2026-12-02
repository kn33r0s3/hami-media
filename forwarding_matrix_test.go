package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type forwardingMatrixScenario struct {
	name          string
	publishers    int
	viewers       int
	queueCapacity int
	videoInterval time.Duration
	slowViewers   int
	slowDelay     time.Duration
}

type forwardingMatrixMetadata struct {
	EvidenceType      string            `json:"evidence_type"`
	LocalOnly         bool              `json:"local_only"`
	StartedAt         time.Time         `json:"started_at_utc"`
	GitRevision       string            `json:"git_revision"`
	GitBranch         string            `json:"git_branch"`
	WorktreeStatus    string            `json:"worktree_status_at_start"`
	GoVersion         string            `json:"go_version"`
	GoOS              string            `json:"goos"`
	GoArch            string            `json:"goarch"`
	NumCPU            int               `json:"num_cpu"`
	GOMAXPROCS        int               `json:"gomaxprocs"`
	PionWebRTCVersion string            `json:"pion_webrtc_version"`
	SourceSHA256      map[string]string `json:"source_sha256"`
	Method            string            `json:"method"`
	Limitations       []string          `json:"limitations"`
}

type forwardingMatrixViewer struct {
	ViewerID                 string        `json:"viewer_id"`
	PublisherID              string        `json:"publisher_id"`
	Slow                     bool          `json:"slow"`
	InjectedWriteDelayCount  uint64        `json:"injected_write_delay_count"`
	InjectedWriteDelayTotal  time.Duration `json:"injected_write_delay_total_ns"`
	RecoveredAfterRelease    bool          `json:"recovered_after_release"`
	RecoveryAfterRelease     time.Duration `json:"recovery_after_release_ns"`
	LatencyFrames            int           `json:"frame_latency_frames"`
	ForwardP50               time.Duration `json:"frame_latency_p50_ns"`
	ForwardP95               time.Duration `json:"frame_latency_p95_ns"`
	ForwardP99               time.Duration `json:"frame_latency_p99_ns"`
	RTPForwardSamples        int           `json:"enqueue_to_write_sample_count"`
	RTPForwardP50            time.Duration `json:"enqueue_to_write_p50_ns"`
	RTPForwardP95            time.Duration `json:"enqueue_to_write_p95_ns"`
	RTPForwardP99            time.Duration `json:"enqueue_to_write_p99_ns"`
	ReceivedPackets          uint64        `json:"received_packets"`
	ReceivedBytes            uint64        `json:"received_bytes"`
	RTPWriteSucceeded        uint64        `json:"rtp_write_succeeded"`
	RTPQueueEnqueued         uint64        `json:"rtp_queue_enqueued"`
	RTPQueueDrops            uint64        `json:"rtp_queue_drops"`
	RTPIntentionalShed       uint64        `json:"rtp_intentional_shed"`
	QueueCapacity            int           `json:"queue_capacity"`
	QueueDepthMax            uint64        `json:"queue_depth_max_sampled"`
	NACKSequencesSent        uint64        `json:"nack_sequences_sent"`
	NACKPacketsSent          uint64        `json:"nack_packets_sent"`
	RetransmittedPacketsSeen uint64        `json:"retransmitted_packets_seen"`
	LatencySamplesFile       string        `json:"frame_latency_samples_file,omitempty"`
	RTPForwardSamplesFile    string        `json:"enqueue_to_write_samples_file,omitempty"`
}

type forwardingSampleCollector struct {
	mu      sync.Mutex
	samples []time.Duration
}

func (c *forwardingSampleCollector) record(sample time.Duration) {
	c.mu.Lock()
	c.samples = append(c.samples, sample)
	c.mu.Unlock()
}

func (c *forwardingSampleCollector) snapshot() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.samples...)
}

type forwardingMatrixTrial struct {
	Scenario                 string                   `json:"scenario"`
	Iteration                int                      `json:"iteration"`
	Forwarding               string                   `json:"forwarding"`
	EgressShards             int                      `json:"egress_shards"`
	PublisherCount           int                      `json:"publisher_count"`
	ViewerCount              int                      `json:"viewer_count"`
	QueueCapacity            int                      `json:"queue_capacity"`
	VideoInterval            time.Duration            `json:"video_interval_ns"`
	TargetVideoFPS           float64                  `json:"target_video_fps"`
	SlowViewerCount          int                      `json:"slow_viewer_count"`
	SlowWriteDelay           time.Duration            `json:"slow_write_delay_ns"`
	WallDuration             time.Duration            `json:"wall_duration_ns"`
	MediaDurationMS          int64                    `json:"media_duration_ms"`
	GoUserCPUSeconds         float64                  `json:"go_user_cpu_seconds"`
	GoUserCPUCoreEquivalents float64                  `json:"go_user_cpu_core_equivalents"`
	AllocatedBytes           uint64                   `json:"allocated_bytes"`
	Allocations              uint64                   `json:"allocations"`
	HeapAllocBefore          uint64                   `json:"heap_alloc_before_bytes"`
	HeapAllocAfter           uint64                   `json:"heap_alloc_after_bytes"`
	HeapAllocDelta           int64                    `json:"heap_alloc_delta_bytes"`
	GCCycles                 uint32                   `json:"gc_cycles"`
	GCPauseDelta             time.Duration            `json:"gc_pause_delta_ns"`
	GoroutinesBefore         int                      `json:"goroutines_before"`
	GoroutinesPeakSampled    int64                    `json:"goroutines_peak_sampled"`
	GoroutinesAfterClose     int                      `json:"goroutines_after_close"`
	GoroutinesAfterSettle    int                      `json:"goroutines_after_settle"`
	RouterQueueDrops         uint64                   `json:"router_queue_drops"`
	RouterWriteErrors        uint64                   `json:"router_write_errors"`
	InjectedPacketDrops      uint64                   `json:"injected_packet_drops"`
	InjectedDropRecovered    bool                     `json:"injected_drop_recovered"`
	CleanupVerified          bool                     `json:"cleanup_verified"`
	PublisherStates          map[string]string        `json:"publisher_states"`
	ForwardingErrors         []string                 `json:"forwarding_errors"`
	Viewers                  []forwardingMatrixViewer `json:"viewers"`
}

type forwardingMatrixDocument struct {
	Metadata forwardingMatrixMetadata `json:"metadata"`
	Trials   []forwardingMatrixTrial  `json:"trials"`
}

type multiroomLoadSummary struct {
	Room                 string        `json:"room"`
	Publishers           int           `json:"publishers"`
	Viewers              int           `json:"viewers"`
	MediaDurationMS      int64         `json:"media_duration_ms"`
	ReceivedPackets      uint64        `json:"received_packets"`
	ReceivedPayloadBytes uint64        `json:"received_payload_bytes"`
	RTPQueueDrops        uint64        `json:"rtp_queue_drops"`
	ForwardSamples       int           `json:"forward_samples"`
	ForwardP50           time.Duration `json:"forward_p50_ns"`
	ForwardP95           time.Duration `json:"forward_p95_ns"`
	ForwardP99           time.Duration `json:"forward_p99_ns"`
	MaxSampledQueueDepth int           `json:"max_sampled_queue_depth"`
	CleanupVerified      bool          `json:"cleanup_verified"`
}

func TestMultiroomNoisyNeighborProof(t *testing.T) {
	if os.Getenv("HAMI_RUN_MULTIROOM_OVERLOAD") != "1" {
		t.Skip("set HAMI_RUN_MULTIROOM_OVERLOAD=1 to run the room-manager overload experiment")
	}
	mediaDuration := 2200 * time.Millisecond
	if configured := os.Getenv("HAMI_MULTIROOM_OVERLOAD_DURATION"); configured != "" {
		parsed, err := time.ParseDuration(configured)
		if err != nil || parsed < 2200*time.Millisecond || parsed > 5*time.Minute {
			t.Fatalf("HAMI_MULTIROOM_OVERLOAD_DURATION must be between 2.2s and 5m: %q", configured)
		}
		mediaDuration = parsed
	}
	t.Setenv("HAMI_SFU_EGRESS_SHARDS", "")
	t.Setenv("HAMI_ADMIN_KEY", "multiroom-overload-admin-key-with-at-least-32-bytes")
	verifier, err := newSFUAuthVerifier([]byte(testSFUAuthKey), "baseline")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	server := &m7hRemoteSFUServer{
		auth:               verifier,
		apis:               []*webrtc.API{webrtc.NewAPI()},
		publishers:         make(map[string]m7hRemotePublisherState),
		viewers:            make(map[string]viewerEndpoint),
		maxPublishers:      16,
		maxSubscribers:     32,
		maxRoomPublishers:  8,
		maxRoomSubscribers: 16,
	}
	if err := server.initializeRooms("baseline", 4, profile); err != nil {
		t.Fatalf("initialize production room manager: %v", err)
	}
	defer func() {
		if err := server.closeRooms(); err != nil {
			t.Errorf("close room runtimes: %v", err)
		}
	}()
	acquireRoomRouter := func(roomID string) (*sfuRouter, func()) {
		room, ok := server.rooms.getRoom(roomID)
		if !ok {
			t.Fatalf("room %q does not exist", roomID)
		}
		runtime, release, err := room.acquireRuntime()
		if err != nil {
			t.Fatalf("acquire room %q runtime: %v", roomID, err)
		}
		return runtime.router, release
	}
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 sample: %v", err)
	}

	newConfig := func(proofID string, viewers int, slow *faultInjector, samples *forwardingSampleCollector, router *sfuRouter) sfuProofConfig {
		injectors := map[string]*faultInjector{}
		if slow != nil {
			injectors["hami-sfu-viewer-1"] = slow
		}
		return sfuProofConfig{
			proofID:            proofID,
			tracks:             []sfuTrackSpec{{publisherID: proofID + "-publisher", trackID: proofID + "-video"}},
			viewerTrackIndexes: make([]int, viewers),
			queueCapacity:      16,
			videoInterval:      10 * time.Millisecond,
			faultInjection:     injectors,
			localRouter:        router,
			forwardingSample: func(viewerID string, elapsed time.Duration) {
				if viewerID == "hami-sfu-viewer-1" {
					samples.record(elapsed)
				}
			},
		}
	}
	run := func(proofID string, viewers int, slow *faultInjector, samples *forwardingSampleCollector, router *sfuRouter) (sfuProofResult, error) {
		ctx, cancel := context.WithTimeout(context.Background(), mediaDuration+20*time.Second)
		defer cancel()
		return runLocalSFUProofWithConfig(ctx, frames, mediaDuration, newConfig(proofID, viewers, slow, samples, router))
	}
	summarize := func(room string, publishers, viewers int, result sfuProofResult, samples *forwardingSampleCollector) multiroomLoadSummary {
		values := samples.snapshot()
		sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
		percentile := func(percent int) time.Duration {
			if len(values) == 0 {
				return 0
			}
			index := (len(values)*percent+99)/100 - 1
			return values[index]
		}
		summary := multiroomLoadSummary{
			Room:            room,
			Publishers:      publishers,
			Viewers:         viewers,
			MediaDurationMS: result.MediaDurationMS,
			RTPQueueDrops:   result.RTPQueueDrops,
			ForwardSamples:  len(values),
			ForwardP50:      percentile(50),
			ForwardP95:      percentile(95),
			ForwardP99:      percentile(99),
			CleanupVerified: result.CleanupVerified,
		}
		for _, viewer := range result.Viewers {
			summary.ReceivedPackets += viewer.Received.PacketsReceived
			summary.ReceivedPayloadBytes += viewer.Received.BytesReceived
		}
		return summary
	}
	var sampledMu sync.Mutex
	sampledQueueDepth := make(map[string]int)
	sampledQueueDrops := make(map[string]uint64)
	samplingDone := make(chan struct{})
	samplingStopped := make(chan struct{})
	var samplingStopOnce sync.Once
	recordRoomSamples := func(snapshot sfuServerStats) {
		sampledMu.Lock()
		for _, room := range snapshot.Rooms {
			if room.RTPQueueDepth > sampledQueueDepth[room.RoomID] {
				sampledQueueDepth[room.RoomID] = room.RTPQueueDepth
			}
			if room.RTPQueueDrops > sampledQueueDrops[room.RoomID] {
				sampledQueueDrops[room.RoomID] = room.RTPQueueDrops
			}
		}
		sampledMu.Unlock()
	}
	go func() {
		defer close(samplingStopped)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-samplingDone:
				return
			case <-ticker.C:
				recordRoomSamples(server.statsSnapshot())
			}
		}
	}()
	stopSampling := func() {
		samplingStopOnce.Do(func() {
			close(samplingDone)
			<-samplingStopped
		})
	}
	defer stopSampling()
	baselineSamples := &forwardingSampleCollector{}
	baselineRouter, releaseBaseline := acquireRoomRouter("baseline")
	defer releaseBaseline()
	baselineCPUBefore, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU before baseline: %v", err)
	}
	var baselineMemoryBefore, baselineMemoryAfter runtime.MemStats
	runtime.ReadMemStats(&baselineMemoryBefore)
	baseline, err := run("multiroom-baseline", 2, nil, baselineSamples, baselineRouter)
	if err != nil {
		t.Fatalf("run healthy baseline router: %v", err)
	}
	baselineCPUAfter, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU after baseline: %v", err)
	}
	runtime.ReadMemStats(&baselineMemoryAfter)

	if _, err := server.rooms.createRoom("overloaded", "H264", profile); err != nil {
		t.Fatalf("create overloaded room: %v", err)
	}
	if _, err := server.rooms.createRoom("healthy", "H264", profile); err != nil {
		t.Fatalf("create healthy room: %v", err)
	}
	overloadedRouter, releaseOverloaded := acquireRoomRouter("overloaded")
	defer releaseOverloaded()
	healthyRouter, releaseHealthy := acquireRoomRouter("healthy")
	defer releaseHealthy()
	slowInjector := newFaultInjector()
	slowInjector.SetWriteDelay(80 * time.Millisecond)
	overloadedSamples := &forwardingSampleCollector{}
	healthySamples := &forwardingSampleCollector{}
	var overloadMemoryBefore, overloadMemoryAfter runtime.MemStats
	runtime.ReadMemStats(&overloadMemoryBefore)
	overloadCPUBefore, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU before concurrent run: %v", err)
	}
	type proofOutcome struct {
		room   string
		result sfuProofResult
		err    error
	}
	outcomes := make(chan proofOutcome, 2)
	go func() {
		result, runErr := run("multiroom-overloaded", 4, slowInjector, overloadedSamples, overloadedRouter)
		outcomes <- proofOutcome{room: "overloaded", result: result, err: runErr}
	}()
	go func() {
		result, runErr := run("multiroom-healthy", 2, nil, healthySamples, healthyRouter)
		outcomes <- proofOutcome{room: "healthy", result: result, err: runErr}
	}()
	firstOutcome, secondOutcome := <-outcomes, <-outcomes
	overloadedOutcome, healthyOutcome := firstOutcome, secondOutcome
	if firstOutcome.room == "healthy" {
		overloadedOutcome, healthyOutcome = secondOutcome, firstOutcome
	}
	if overloadedOutcome.err != nil {
		t.Fatalf("run overloaded room: %v", overloadedOutcome.err)
	}
	if healthyOutcome.err != nil {
		t.Fatalf("run healthy room beside overload: %v", healthyOutcome.err)
	}
	overloadCPUAfter, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU after concurrent run: %v", err)
	}
	runtime.ReadMemStats(&overloadMemoryAfter)

	if _, err := server.rooms.createRoom("recovery", "H264", profile); err != nil {
		t.Fatalf("create recovery room after overload: %v", err)
	}
	recoveryRouter, releaseRecovery := acquireRoomRouter("recovery")
	defer releaseRecovery()
	recoverySamples := &forwardingSampleCollector{}
	var recoveryMemoryBefore, recoveryMemoryAfter runtime.MemStats
	runtime.ReadMemStats(&recoveryMemoryBefore)
	recoveryCPUBefore, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU before recovery run: %v", err)
	}
	recovery, err := run("multiroom-recovery", 2, nil, recoverySamples, recoveryRouter)
	if err != nil {
		t.Fatalf("run healthy room after overload: %v", err)
	}
	recoveryCPUAfter, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU after recovery run: %v", err)
	}
	runtime.ReadMemStats(&recoveryMemoryAfter)
	recordRoomSamples(server.statsSnapshot())
	stopSampling()

	baselineSummary := summarize("baseline", 1, 2, baseline, baselineSamples)
	overloadedSummary := summarize("overloaded", 1, 4, overloadedOutcome.result, overloadedSamples)
	healthySummary := summarize("healthy-under-load", 1, 2, healthyOutcome.result, healthySamples)
	recoverySummary := summarize("new-room-after-overload", 1, 2, recovery, recoverySamples)
	sampledMu.Lock()
	overloadedSummary.MaxSampledQueueDepth = sampledQueueDepth["overloaded"]
	healthySummary.MaxSampledQueueDepth = sampledQueueDepth["healthy"]
	overloadedSampledDrops := sampledQueueDrops["overloaded"]
	healthySampledDrops := sampledQueueDrops["healthy"]
	sampledMu.Unlock()
	if baselineSummary.ReceivedPackets == 0 || !baselineSummary.CleanupVerified {
		t.Fatalf("baseline did not deliver media and clean up: %+v", baselineSummary)
	}
	if overloadedSummary.RTPQueueDrops == 0 || !overloadedSummary.CleanupVerified {
		t.Fatalf("overloaded room did not sustain queue pressure and clean up: %+v", overloadedSummary)
	}
	if healthySummary.ReceivedPackets == 0 || healthySummary.RTPQueueDrops != 0 ||
		!healthySummary.CleanupVerified || healthySummary.ForwardSamples == 0 {
		t.Fatalf("healthy room degraded during isolated overload: %+v", healthySummary)
	}
	if recoverySummary.ReceivedPackets == 0 || recoverySummary.RTPQueueDrops != 0 ||
		!recoverySummary.CleanupVerified || recoverySummary.ForwardSamples == 0 {
		t.Fatalf("new room did not forward cleanly after overload: %+v", recoverySummary)
	}
	evidence := struct {
		EvidenceType string               `json:"evidence_type"`
		LocalOnly    bool                 `json:"local_only"`
		Method       string               `json:"method"`
		Baseline     multiroomLoadSummary `json:"baseline"`
		Recovery     multiroomLoadSummary `json:"recovery"`
		Concurrent   struct {
			Overloaded multiroomLoadSummary `json:"overloaded_room"`
			Healthy    multiroomLoadSummary `json:"healthy_room"`
		} `json:"concurrent_rooms"`
		Process struct {
			BaselineCPUSeconds   float64 `json:"baseline_cpu_seconds"`
			ConcurrentCPUSeconds float64 `json:"concurrent_cpu_seconds"`
			BaselineHeapBefore   uint64  `json:"baseline_heap_before_bytes"`
			BaselineHeapAfter    uint64  `json:"baseline_heap_after_bytes"`
			OverloadHeapBefore   uint64  `json:"concurrent_heap_before_bytes"`
			OverloadHeapAfter    uint64  `json:"concurrent_heap_after_bytes"`
			RecoveryCPUSeconds   float64 `json:"recovery_cpu_seconds"`
			RecoveryHeapBefore   uint64  `json:"recovery_heap_before_bytes"`
			RecoveryHeapAfter    uint64  `json:"recovery_heap_after_bytes"`
		} `json:"process"`
		Limitations []string `json:"limitations"`
	}{
		EvidenceType: "TEST",
		LocalOnly:    true,
		Method:       fmt.Sprintf("Concurrent local Pion peers use routers owned by the production room manager; H.264 loopback media; each interval is %s; one room has an 80ms injected viewer write delay and 16-packet queues; room stats sampled every 20ms; healthy-room forwarding compared with a baseline, followed by creating and forwarding through a new room after overload.", mediaDuration),
		Baseline:     baselineSummary,
		Recovery:     recoverySummary,
		Limitations: []string{
			"Media peers are wired directly to room-manager-owned routers; this does not exercise HTTP signaling, browser clients, or production admission endpoints.",
			"Loopback Pion media and deterministic writer delay do not model WAN, Wi-Fi, TURN, or physical devices.",
			"CPU and heap are process-wide; network wire bytes, RSS, and file descriptors were not measured.",
			"The configured media interval is not a production-scale or high-room-count capacity claim.",
		},
	}
	evidence.Concurrent.Overloaded = overloadedSummary
	evidence.Concurrent.Healthy = healthySummary
	if overloadedSampledDrops != overloadedSummary.RTPQueueDrops || healthySampledDrops != healthySummary.RTPQueueDrops {
		t.Fatalf("room-manager stats sampling missed drops: overload=%d/%d healthy=%d/%d",
			overloadedSampledDrops, overloadedSummary.RTPQueueDrops,
			healthySampledDrops, healthySummary.RTPQueueDrops)
	}
	evidence.Process.BaselineCPUSeconds = baselineCPUAfter - baselineCPUBefore
	evidence.Process.ConcurrentCPUSeconds = overloadCPUAfter - overloadCPUBefore
	evidence.Process.BaselineHeapBefore = baselineMemoryBefore.HeapAlloc
	evidence.Process.BaselineHeapAfter = baselineMemoryAfter.HeapAlloc
	evidence.Process.OverloadHeapBefore = overloadMemoryBefore.HeapAlloc
	evidence.Process.OverloadHeapAfter = overloadMemoryAfter.HeapAlloc
	evidence.Process.RecoveryCPUSeconds = recoveryCPUAfter - recoveryCPUBefore
	evidence.Process.RecoveryHeapBefore = recoveryMemoryBefore.HeapAlloc
	evidence.Process.RecoveryHeapAfter = recoveryMemoryAfter.HeapAlloc
	encoded, err := json.Marshal(evidence)
	if err != nil {
		t.Fatalf("encode multi-room overload evidence: %v", err)
	}
	t.Logf("multi-room overload evidence: %s", encoded)
}

func TestParameterizedLocalSFUForwardingMatrix(t *testing.T) {
	if os.Getenv("HAMI_RUN_FORWARDING_MATRIX") != "1" {
		t.Skip("set HAMI_RUN_FORWARDING_MATRIX=1 to run the repeated local forwarding matrix")
	}

	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 sample: %v", err)
	}

	startedAt := time.Now().UTC()
	metadata := forwardingMatrixMetadata{
		EvidenceType:      "TEST",
		LocalOnly:         true,
		StartedAt:         startedAt,
		GitRevision:       matrixGitOutput(t, "rev-parse", "HEAD"),
		GitBranch:         matrixGitOutput(t, "branch", "--show-current"),
		WorktreeStatus:    matrixGitOutput(t, "status", "--short"),
		GoVersion:         runtime.Version(),
		GoOS:              runtime.GOOS,
		GoArch:            runtime.GOARCH,
		NumCPU:            runtime.NumCPU(),
		GOMAXPROCS:        runtime.GOMAXPROCS(0),
		PionWebRTCVersion: matrixGoModuleVersion(t, "github.com/pion/webrtc/v4"),
		SourceSHA256:      matrixSourceHashes(t),
		Method:            "Local loopback Pion peers through the production SFU router. Direct mode uses per-viewer queues; sharded mode uses two egress shards. Paired arms alternate order across repeats. Each trial runs 2.2s of H.264 media and is measured in one process. Primary p50/p95/p99 are per-RTP enqueue-to-write completion samples; the frame clock is retained separately.",
		Limitations: []string{
			"Loopback Pion transport with deterministic local writer stalls; not Wi-Fi, WAN, TURN, or a physical-device test.",
			"Video is the embedded H.264 sample; this matrix does not exercise audio forwarding.",
			"Queue depths are sampled every 1ms and can miss brief peaks.",
			"CPU, heap, allocation, GC, and goroutine measures include peer setup and teardown; they are process-level measurements.",
			"RTP write/receive differences are not equivalent to network packet loss. Queue drops and injected drops are reported separately.",
		},
	}
	document := forwardingMatrixDocument{Metadata: metadata}
	outputDir := os.Getenv("HAMI_FORWARDING_MATRIX_DIR")
	if outputDir == "" {
		outputDir = filepath.Join(
			"results",
			"forwarding-capacity-"+startedAt.Format("20060102")+"-"+metadata.GitRevision[:min(7, len(metadata.GitRevision))],
		)
	}
	if err := os.MkdirAll(filepath.Join(outputDir, "latency"), 0o755); err != nil {
		t.Fatalf("create forwarding matrix output directory: %v", err)
	}
	outputPath := filepath.Join(outputDir, "forwarding-matrix.json")
	persist := func() {
		t.Helper()
		raw, err := json.MarshalIndent(document, "", "  ")
		if err != nil {
			t.Fatalf("encode forwarding matrix results: %v", err)
		}
		raw = append(raw, '\n')
		if err := os.WriteFile(outputPath, raw, 0o644); err != nil {
			t.Fatalf("write forwarding matrix results: %v", err)
		}
	}
	persist()

	scenarios := []forwardingMatrixScenario{
		{name: "healthy-small-q16", publishers: 1, viewers: 4, queueCapacity: 16, videoInterval: 20 * time.Millisecond},
		{name: "healthy-large-q64", publishers: 2, viewers: 11, queueCapacity: 64, videoInterval: 10 * time.Millisecond},
		{name: "one-slow-q16", publishers: 1, viewers: 11, queueCapacity: 16, videoInterval: 10 * time.Millisecond, slowViewers: 1, slowDelay: 80 * time.Millisecond},
		{name: "one-slow-q64", publishers: 1, viewers: 11, queueCapacity: 64, videoInterval: 10 * time.Millisecond, slowViewers: 1, slowDelay: 80 * time.Millisecond},
		{name: "several-slow-high-rate-q16", publishers: 2, viewers: 11, queueCapacity: 16, videoInterval: 5 * time.Millisecond, slowViewers: 3, slowDelay: 40 * time.Millisecond},
		{name: "several-slow-high-rate-q64", publishers: 2, viewers: 11, queueCapacity: 64, videoInterval: 5 * time.Millisecond, slowViewers: 3, slowDelay: 40 * time.Millisecond},
	}
	if selectedScenario := os.Getenv("HAMI_FORWARDING_MATRIX_SCENARIO"); selectedScenario != "" {
		filtered := make([]forwardingMatrixScenario, 0, 1)
		for _, scenario := range scenarios {
			if scenario.name == selectedScenario {
				filtered = append(filtered, scenario)
			}
		}
		if len(filtered) == 0 && strings.HasPrefix(selectedScenario, "evolved-") {
			queueCapacity, queueErr := strconv.Atoi(os.Getenv("HAMI_FORWARDING_QUEUE_CAPACITY"))
			publishers, publishersErr := strconv.Atoi(os.Getenv("HAMI_FORWARDING_PUBLISHERS"))
			viewers, viewersErr := strconv.Atoi(os.Getenv("HAMI_FORWARDING_VIEWERS"))
			slowViewers, slowErr := strconv.Atoi(os.Getenv("HAMI_FORWARDING_SLOW_VIEWERS"))
			slowDelayMS, delayErr := strconv.Atoi(os.Getenv("HAMI_FORWARDING_SLOW_DELAY_MS"))
			packetIntervalUS, intervalErr := strconv.Atoi(os.Getenv("HAMI_FORWARDING_VIDEO_INTERVAL_US"))
			if queueErr != nil || publishersErr != nil || viewersErr != nil || slowErr != nil ||
				delayErr != nil || intervalErr != nil {
				t.Fatal("evolved scenario requires valid parameter environment variables")
			}
			filtered = append(filtered, forwardingMatrixScenario{
				name:          selectedScenario,
				publishers:    publishers,
				viewers:       viewers,
				queueCapacity: queueCapacity,
				videoInterval: time.Duration(packetIntervalUS) * time.Microsecond,
				slowViewers:   slowViewers,
				slowDelay:     time.Duration(slowDelayMS) * time.Millisecond,
			})
		}
		if len(filtered) != 1 {
			t.Fatalf("unknown HAMI_FORWARDING_MATRIX_SCENARIO %q", selectedScenario)
		}
		scenarios = filtered
	}
	for scenarioIndex, scenario := range scenarios {
		for iteration := 1; iteration <= 3; iteration++ {
			forwardingArms := []int{0, 2}
			if (scenarioIndex+iteration)%2 == 0 {
				forwardingArms[0], forwardingArms[1] = forwardingArms[1], forwardingArms[0]
			}
			for _, shardCount := range forwardingArms {
				forwarding := "direct"
				if shardCount > 0 {
					forwarding = "sharded"
				}
				name := fmt.Sprintf("%s/%s/repeat-%d", scenario.name, forwarding, iteration)
				t.Run(name, func(t *testing.T) {
					trial := runForwardingMatrixTrial(t, frames, scenario, shardCount, iteration, outputDir)
					document.Trials = append(document.Trials, trial)
					persist()
					t.Logf(
						"matrix trial: scenario=%s forwarding=%s repeat=%d publishers=%d viewers=%d queue=%d slow=%d/%s p99Max=%s queueDrops=%d cpu=%.3fs alloc=%d cleanup=%t",
						trial.Scenario,
						trial.Forwarding,
						trial.Iteration,
						trial.PublisherCount,
						trial.ViewerCount,
						trial.QueueCapacity,
						trial.SlowViewerCount,
						trial.SlowWriteDelay,
						matrixMaxP99(trial.Viewers),
						trial.RouterQueueDrops,
						trial.GoUserCPUSeconds,
						trial.AllocatedBytes,
						trial.CleanupVerified,
					)
				})
			}
		}
	}
	samplePaths := make(map[string]string)
	for _, trial := range document.Trials {
		trialName := fmt.Sprintf("%s/%s/repeat-%d", trial.Scenario, trial.Forwarding, trial.Iteration)
		for _, viewer := range trial.Viewers {
			for _, samplePath := range []string{viewer.LatencySamplesFile, viewer.RTPForwardSamplesFile} {
				if samplePath == "" {
					continue
				}
				if previousTrial, exists := samplePaths[samplePath]; exists {
					t.Fatalf("sample file %q is shared by trials %s and %s", samplePath, previousTrial, trialName)
				}
				samplePaths[samplePath] = trialName
			}
		}
	}
	persist()
	t.Logf("raw forwarding matrix: %s (%d trials)", outputPath, len(document.Trials))
}

func runForwardingMatrixTrial(
	t *testing.T,
	frames []media.Sample,
	scenario forwardingMatrixScenario,
	shardCount int,
	iteration int,
	outputDir string,
) forwardingMatrixTrial {
	t.Helper()
	shardsEnv := ""
	if shardCount > 0 {
		shardsEnv = fmt.Sprint(shardCount)
	}
	t.Setenv("HAMI_SFU_EGRESS_SHARDS", shardsEnv)

	tracks := make([]sfuTrackSpec, scenario.publishers)
	viewerIndexes := make([]int, scenario.viewers)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("matrix-publisher-%d", publisherIndex+1),
			trackID:     fmt.Sprintf("video-%d", publisherIndex+1),
		}
	}
	for viewerIndex := range viewerIndexes {
		viewerIndexes[viewerIndex] = viewerIndex % scenario.publishers
	}

	subscriptions := make(map[string]*sfuSubscription, scenario.viewers)
	gauges := make(map[string]*forwardingQueueGauge, scenario.viewers)
	forwardingSamples := make(map[string]*forwardingSampleCollector, scenario.viewers)
	injectors := make(map[string]*faultInjector, scenario.viewers)
	faultInjection := make(map[string]*faultInjector, scenario.viewers)
	for viewerIndex := 0; viewerIndex < scenario.slowViewers; viewerIndex++ {
		viewerID := fmt.Sprintf("hami-sfu-viewer-%d", viewerIndex+1)
		injector := newFaultInjector()
		injector.SetWriteDelay(scenario.slowDelay)
		injectors[viewerID] = injector
		faultInjection[viewerID] = injector
	}
	for viewerIndex := 0; viewerIndex < scenario.viewers; viewerIndex++ {
		viewerID := fmt.Sprintf("hami-sfu-viewer-%d", viewerIndex+1)
		forwardingSamples[viewerID] = &forwardingSampleCollector{}
	}
	var packetLossInjector *faultInjector
	if scenario.slowViewers == 0 {
		viewerID := fmt.Sprintf("hami-sfu-viewer-%d", scenario.viewers)
		packetLossInjector = newFaultInjector().DropFrame(1)
		injectors[viewerID] = packetLossInjector
		faultInjection[viewerID] = packetLossInjector
	}

	var subscriptionsMu sync.Mutex
	samplingDone := make(chan struct{})
	var samplerWG sync.WaitGroup
	var samplingStopOnce sync.Once
	stopQueueSampling := func() {
		samplingStopOnce.Do(func() { close(samplingDone) })
		samplerWG.Wait()
	}
	defer stopQueueSampling()
	var peakGoroutines atomic.Int64
	updatePeakGoroutines(&peakGoroutines, runtime.NumGoroutine())
	resourceSamplingDone := make(chan struct{})
	var resourceSamplerWG sync.WaitGroup
	var resourceSamplingStopOnce sync.Once
	stopResourceSampling := func() {
		resourceSamplingStopOnce.Do(func() { close(resourceSamplingDone) })
		resourceSamplerWG.Wait()
	}
	defer stopResourceSampling()
	resourceSamplerWG.Add(1)
	go func() {
		defer resourceSamplerWG.Done()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			updatePeakGoroutines(&peakGoroutines, runtime.NumGoroutine())
			select {
			case <-resourceSamplingDone:
				return
			case <-ticker.C:
			}
		}
	}()

	config := sfuProofConfig{
		proofID:            fmt.Sprintf("matrix-%s-%s-%d", scenario.name, map[bool]string{true: "sharded", false: "direct"}[shardCount > 0], iteration),
		tracks:             tracks,
		viewerTrackIndexes: viewerIndexes,
		queueCapacity:      scenario.queueCapacity,
		measureLatency:     true,
		videoInterval:      scenario.videoInterval,
		faultInjection:     faultInjection,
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
					if subscription.egressShard != nil {
						gauge.observe(len(subscription.egressShard.queue))
					} else {
						gauge.observe(len(subscription.rtpQueue))
					}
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
		forwardingSample: func(viewerID string, elapsed time.Duration) {
			if collector := forwardingSamples[viewerID]; collector != nil {
				collector.record(elapsed)
			}
		},
	}

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	cpuBefore, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU before trial: %v", err)
	}
	goroutinesBefore := runtime.NumGoroutine()
	startedAt := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer func() {
		cancel()
		stopQueueSampling()
		stopResourceSampling()
	}()
	runDone := make(chan localSFUProofOutcome, 1)
	go func() {
		result, runErr := runLocalSFUProofWithConfig(ctx, frames, 2200*time.Millisecond, config)
		stopQueueSampling()
		runDone <- localSFUProofOutcome{result: result, err: runErr}
	}()

	var outcome localSFUProofOutcome
	runCompleted := false
	recoveryByViewer := make(map[string]time.Duration, scenario.slowViewers)
	recoveredByViewer := make(map[string]bool, scenario.slowViewers)
	if scenario.slowViewers > 0 {
		deadline := time.Now().Add(10 * time.Second)
		for delayed := 0; delayed < scenario.slowViewers; {
			delayed = 0
			for viewerID, injector := range injectors {
				if injector.Stats().DelayedWrites > 0 {
					delayed++
				} else if time.Now().After(deadline) {
					t.Fatalf("slow viewer %s never reached its injected delay", viewerID)
				}
			}
			if delayed == scenario.slowViewers {
				break
			}
			select {
			case outcome = <-runDone:
				runCompleted = true
				t.Fatalf("proof ended before slow viewers were delayed: err=%v", outcome.err)
			case <-time.After(5 * time.Millisecond):
			}
		}
		time.Sleep(350 * time.Millisecond)
		writesAtRelease := make(map[string]uint64, scenario.slowViewers)
		for viewerID := range injectors {
			subscription := matrixSubscription(t, &subscriptionsMu, subscriptions, viewerID)
			writesAtRelease[viewerID] = subscription.rtpWriteSucceeded.Load()
		}
		releasedAt := time.Now()
		for _, injector := range injectors {
			injector.SetWriteDelay(0)
		}
		recoveryDeadline := time.Now().Add(time.Second)
		for viewerID, writesBefore := range writesAtRelease {
			subscription := matrixSubscription(t, &subscriptionsMu, subscriptions, viewerID)
			for time.Now().Before(recoveryDeadline) {
				if subscription.rtpWriteSucceeded.Load() > writesBefore {
					recoveryByViewer[viewerID] = time.Since(releasedAt)
					recoveredByViewer[viewerID] = true
					break
				}
				select {
				case outcome = <-runDone:
					runCompleted = true
					if outcome.err != nil {
						t.Fatalf("proof failed before slow viewer recovery: %v", outcome.err)
					}
					if subscription.rtpWriteSucceeded.Load() > writesBefore {
						recoveryByViewer[viewerID] = time.Since(releasedAt)
						recoveredByViewer[viewerID] = true
					}
					break
				case <-time.After(time.Millisecond):
				}
				if recoveredByViewer[viewerID] {
					break
				}
			}
		}
	}

	if !runCompleted {
		select {
		case outcome = <-runDone:
		case <-ctx.Done():
			t.Fatalf("forwarding proof timed out: %v", ctx.Err())
		}
	}
	stopResourceSampling()
	if outcome.err != nil {
		t.Fatalf("run local SFU proof: %v", outcome.err)
	}
	if outcome.result.EvidenceType != "TEST" || !outcome.result.LocalOnly {
		t.Fatalf("proof did not identify local TEST evidence: %+v", outcome.result)
	}
	if !outcome.result.CleanupVerified {
		t.Fatalf("SFU cleanup was not verified: %+v", outcome.result)
	}
	if len(outcome.result.Viewers) != scenario.viewers {
		t.Fatalf("proof returned %d viewers, want %d", len(outcome.result.Viewers), scenario.viewers)
	}
	if outcome.result.LatencyEvidenceDirectory != "" {
		defer func() {
			if err := os.RemoveAll(outcome.result.LatencyEvidenceDirectory); err != nil {
				t.Errorf("remove temporary latency directory: %v", err)
			}
		}()
	}

	cpuAfter, err := pionABGoCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU after trial: %v", err)
	}
	runtime.ReadMemStats(&memAfter)
	goroutinesAfterClose := runtime.NumGoroutine()
	time.Sleep(200 * time.Millisecond)
	goroutinesAfterSettle := runtime.NumGoroutine()
	wallDuration := time.Since(startedAt)
	cpuSeconds := cpuAfter - cpuBefore
	if cpuSeconds < 0 {
		t.Fatalf("process CPU counter moved backwards: before=%f after=%f", cpuBefore, cpuAfter)
	}
	cpuCoreEquivalents := 0.0
	if wallDuration > 0 {
		cpuCoreEquivalents = cpuSeconds / wallDuration.Seconds()
	}

	forwarding := "direct"
	if shardCount > 0 {
		forwarding = "sharded"
	}
	trial := forwardingMatrixTrial{
		Scenario:                 scenario.name,
		Iteration:                iteration,
		Forwarding:               forwarding,
		EgressShards:             shardCount,
		PublisherCount:           scenario.publishers,
		ViewerCount:              scenario.viewers,
		QueueCapacity:            scenario.queueCapacity,
		VideoInterval:            scenario.videoInterval,
		TargetVideoFPS:           float64(time.Second) / float64(scenario.videoInterval),
		SlowViewerCount:          scenario.slowViewers,
		SlowWriteDelay:           scenario.slowDelay,
		WallDuration:             wallDuration,
		MediaDurationMS:          outcome.result.MediaDurationMS,
		GoUserCPUSeconds:         cpuSeconds,
		GoUserCPUCoreEquivalents: cpuCoreEquivalents,
		AllocatedBytes:           memAfter.TotalAlloc - memBefore.TotalAlloc,
		Allocations:              memAfter.Mallocs - memBefore.Mallocs,
		HeapAllocBefore:          memBefore.HeapAlloc,
		HeapAllocAfter:           memAfter.HeapAlloc,
		HeapAllocDelta:           int64(memAfter.HeapAlloc) - int64(memBefore.HeapAlloc),
		GCCycles:                 memAfter.NumGC - memBefore.NumGC,
		GCPauseDelta:             time.Duration(memAfter.PauseTotalNs - memBefore.PauseTotalNs),
		GoroutinesBefore:         goroutinesBefore,
		GoroutinesPeakSampled:    peakGoroutines.Load(),
		GoroutinesAfterClose:     goroutinesAfterClose,
		GoroutinesAfterSettle:    goroutinesAfterSettle,
		RouterQueueDrops:         outcome.result.RTPQueueDrops,
		RouterWriteErrors:        outcome.result.RTPWriteErrors,
		CleanupVerified:          outcome.result.CleanupVerified,
		PublisherStates:          outcome.result.PublisherStates,
		ForwardingErrors:         outcome.result.ForwardingErrors,
		Viewers:                  make([]forwardingMatrixViewer, 0, len(outcome.result.Viewers)),
	}
	if packetLossInjector != nil {
		trial.InjectedPacketDrops = packetLossInjector.Stats().DroppedTotal
	}

	for viewerIndex, viewer := range outcome.result.Viewers {
		viewerID := viewer.ViewerID
		subscription := matrixSubscription(t, &subscriptionsMu, subscriptions, viewerID)
		gauge := matrixGauge(t, &subscriptionsMu, gauges, viewerID)
		publisherID := tracks[viewerIndexes[viewerIndex]].publisherID
		slow := viewerIndex < scenario.slowViewers
		queueCapacity := cap(subscription.rtpQueue)
		if subscription.egressShard != nil {
			queueCapacity = cap(subscription.egressShard.queue)
		}
		if queueCapacity != scenario.queueCapacity {
			t.Fatalf("viewer %s queue capacity = %d, want %d", viewerID, queueCapacity, scenario.queueCapacity)
		}
		metric := forwardingMatrixViewer{
			ViewerID:                 viewerID,
			PublisherID:              publisherID,
			Slow:                     slow,
			ReceivedPackets:          viewer.Received.PacketsReceived,
			ReceivedBytes:            viewer.Received.BytesReceived,
			RTPWriteSucceeded:        subscription.rtpWriteSucceeded.Load(),
			RTPQueueEnqueued:         subscription.rtpQueueEnqueued.Load(),
			RTPQueueDrops:            subscription.rtpQueueDropped.Load(),
			RTPIntentionalShed:       subscription.rtpIntentionalShed.Load(),
			QueueCapacity:            queueCapacity,
			QueueDepthMax:            gauge.max.Load(),
			NACKSequencesSent:        viewer.NACKSequencesSent,
			NACKPacketsSent:          viewer.NACKPacketsSent,
			RetransmittedPacketsSeen: viewer.RetransmittedPackets,
		}
		rawForwardingSamples := forwardingSamples[viewerID].snapshot()
		metric.RTPForwardSamples = len(rawForwardingSamples)
		metric.RTPForwardP50 = Percentile(rawForwardingSamples, 50)
		metric.RTPForwardP95 = Percentile(rawForwardingSamples, 95)
		metric.RTPForwardP99 = Percentile(rawForwardingSamples, 99)
		if len(rawForwardingSamples) > 0 {
			relative := filepath.Join(
				"rtp-latency",
				scenario.name,
				trial.Forwarding,
				fmt.Sprintf("repeat-%d-viewer-%02d.jsonl", iteration, viewerIndex+1),
			)
			destination := filepath.Join(outputDir, relative)
			if err := writeForwardingSamples(destination, rawForwardingSamples); err != nil {
				t.Fatalf("preserve RTP latency samples for %s: %v", viewerID, err)
			}
			metric.RTPForwardSamplesFile = relative
		}
		if viewer.Latency != nil {
			metric.LatencyFrames = viewer.Latency.Frames
			metric.ForwardP50 = viewer.Latency.P50
			metric.ForwardP95 = viewer.Latency.P95
			metric.ForwardP99 = viewer.Latency.P99
			if viewer.LatencyJSONLPath != "" {
				relative := filepath.Join(
					"latency",
					scenario.name,
					trial.Forwarding,
					fmt.Sprintf("repeat-%d-viewer-%02d.jsonl", iteration, viewerIndex+1),
				)
				destination := filepath.Join(outputDir, relative)
				if err := copyForwardingMatrixFile(viewer.LatencyJSONLPath, destination); err != nil {
					t.Fatalf("preserve latency samples for %s: %v", viewerID, err)
				}
				metric.LatencySamplesFile = relative
			}
		}
		if injector := injectors[viewerID]; injector != nil {
			stats := injector.Stats()
			metric.InjectedWriteDelayCount = stats.DelayedWrites
			metric.InjectedWriteDelayTotal = time.Duration(stats.WriteDelayNanos)
		}
		metric.RecoveredAfterRelease = recoveredByViewer[viewerID]
		metric.RecoveryAfterRelease = recoveryByViewer[viewerID]
		trial.Viewers = append(trial.Viewers, metric)
		if viewer.NACKSequencesSent > 0 {
			trial.InjectedDropRecovered = trial.InjectedPacketDrops > 0 && viewer.RetransmittedPackets > 0
		}
	}
	return trial
}

func matrixSubscription(
	t *testing.T,
	mu *sync.Mutex,
	subscriptions map[string]*sfuSubscription,
	viewerID string,
) *sfuSubscription {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	subscription := subscriptions[viewerID]
	if subscription == nil {
		t.Fatalf("missing subscription for %s", viewerID)
	}
	return subscription
}

func matrixGauge(
	t *testing.T,
	mu *sync.Mutex,
	gauges map[string]*forwardingQueueGauge,
	viewerID string,
) *forwardingQueueGauge {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	gauge := gauges[viewerID]
	if gauge == nil {
		t.Fatalf("missing queue gauge for %s", viewerID)
	}
	return gauge
}

func updatePeakGoroutines(peak *atomic.Int64, observed int) {
	for current := peak.Load(); int64(observed) > current; current = peak.Load() {
		if peak.CompareAndSwap(current, int64(observed)) {
			return
		}
	}
}

func matrixMaxP99(viewers []forwardingMatrixViewer) time.Duration {
	var maximum time.Duration
	for _, viewer := range viewers {
		if viewer.RTPForwardP99 > maximum {
			maximum = viewer.RTPForwardP99
		}
	}
	return maximum
}

func writeForwardingSamples(path string, samples []time.Duration) error {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	for _, sample := range samples {
		if err := encoder.Encode(struct {
			EnqueueToWriteNS int64 `json:"enqueue_to_write_ns"`
		}{EnqueueToWriteNS: int64(sample)}); err != nil {
			return fmt.Errorf("encode sample: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, raw.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func copyForwardingMatrixFile(source, destination string) error {
	raw, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read %s: %w", source, err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(destination), err)
	}
	if err := os.WriteFile(destination, raw, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", destination, err)
	}
	return nil
}

func matrixSourceHashes(t *testing.T) map[string]string {
	t.Helper()
	paths := []string{
		"main.go",
		"faultinject.go",
		"latency.go",
		"forwarding_matrix_test.go",
		"forwarding_audio_test.go",
	}
	hashes := make(map[string]string, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read source for hash %s: %v", path, err)
		}
		sum := sha256.Sum256(raw)
		hashes[path] = hex.EncodeToString(sum[:])
	}
	return hashes
}

func matrixGitOutput(t *testing.T, args ...string) string {
	t.Helper()
	output, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func matrixGoModuleVersion(t *testing.T, module string) string {
	t.Helper()
	output, err := exec.Command("go", "list", "-m", module).CombinedOutput()
	if err != nil {
		t.Fatalf("go list module %s: %v: %s", module, err, output)
	}
	return strings.TrimSpace(string(output))
}
