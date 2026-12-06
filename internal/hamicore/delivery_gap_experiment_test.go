package hamicore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

const operatorDeliveryGapEvidenceEnv = "HAMI_RTP_EXPERIMENT_DIR"

type operatorRTPPacketRecord struct {
	Stage         string `json:"stage"`
	Room          string `json:"room"`
	Sequence      uint16 `json:"sequence"`
	Timestamp     uint32 `json:"timestamp"`
	Marker        bool   `json:"marker"`
	PayloadType   uint8  `json:"payload_type"`
	SSRC          uint32 `json:"ssrc"`
	PayloadHex    string `json:"payload_hex"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type operatorRTPPacketRecorder struct {
	mu      sync.Mutex
	encoder *json.Encoder
	count   uint64
}

func (recorder *operatorRTPPacketRecorder) observe(stage, room string, packet *rtp.Packet) error {
	if recorder == nil || packet == nil {
		return errors.New("RTP packet recorder and packet are required")
	}
	payloadHash := sha256.Sum256(packet.Payload)
	record := operatorRTPPacketRecord{
		Stage: stage, Room: room, Sequence: packet.SequenceNumber,
		Timestamp: packet.Timestamp, Marker: packet.Marker,
		PayloadType: packet.PayloadType, SSRC: packet.SSRC,
		PayloadHex:    hex.EncodeToString(packet.Payload),
		PayloadSHA256: hex.EncodeToString(payloadHash[:]),
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if err := recorder.encoder.Encode(record); err != nil {
		return err
	}
	recorder.count++
	return nil
}

func (recorder *operatorRTPPacketRecorder) records() uint64 {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	return recorder.count
}

type operatorDeliveryGapTrialArtifact struct {
	SchemaVersion               int                   `json:"schema_version"`
	Status                      string                `json:"status"`
	TrialID                     string                `json:"trial_id"`
	StartedAt                   time.Time             `json:"started_at_utc"`
	CompletedAt                 time.Time             `json:"completed_at_utc,omitempty"`
	QueueSetting                string                `json:"queue_setting"`
	QueueLimitRequested         int                   `json:"queue_limit_requested"`
	QueueCapacityExpected       int                   `json:"queue_capacity_expected"`
	SourceMode                  operatorRTPSourceMode `json:"source_mode"`
	Repetition                  int                   `json:"repetition"`
	PacketIntervalNS            int64                 `json:"packet_interval_ns"`
	ControlledDelayMS           int                   `json:"controlled_slow_viewer_delay_ms"`
	OriginalPacketsPerPublisher int                   `json:"original_packets_per_publisher"`
	RegistrationSeedsPerRoom    int                   `json:"registration_seeds_per_room"`
	DrainDeadlineNS             int64                 `json:"drain_deadline_ns"`
	SourceHashes                map[string]string     `json:"source_sha256"`
	BinarySHA256                string                `json:"binary_sha256"`
	InputPacketCount            uint64                `json:"input_packet_record_count"`
	InputPacketSHA256           string                `json:"input_packet_file_sha256,omitempty"`
	InputPacketFile             string                `json:"input_packet_file"`
	Trial                       operatorRTPTrial      `json:"trial"`
	Error                       string                `json:"error,omitempty"`
}

type operatorDeliveryGapCellSummary struct {
	QueueSetting        string                `json:"queue_setting"`
	QueueLimitRequested int                   `json:"queue_limit_requested"`
	SourceMode          operatorRTPSourceMode `json:"source_mode"`
	Repetitions         int                   `json:"repetitions"`
	SlowViewerReceived  []uint64              `json:"slow_viewer_received_packets"`
	SlowViewerUnique    []uint64              `json:"slow_viewer_unique_sequences"`
	SlowQueueRejected   []uint64              `json:"slow_viewer_queue_full_rejections"`
	SlowQueueEvicted    []uint64              `json:"slow_viewer_queue_evictions"`
	SlowRecoveryStarts  []uint64              `json:"slow_viewer_recovery_starts"`
	SlowRecoveryDone    []uint64              `json:"slow_viewer_recovery_completions"`
	SlowRecoveryMeanNS  []uint64              `json:"slow_viewer_recovery_mean_ns"`
	SlowRecoveredDeltas []uint64              `json:"slow_viewer_post_recovery_delta_packets"`
	SlowRetransmits     []uint64              `json:"slow_viewer_retransmit_write_successes"`
	SlowDuplicates      []uint64              `json:"slow_viewer_receiver_duplicates"`
}

type operatorDeliveryGapMatrixArtifact struct {
	SchemaVersion     int                                `json:"schema_version"`
	Status            string                             `json:"status"`
	CreatedAt         time.Time                          `json:"created_at_utc"`
	CompletedAt       time.Time                          `json:"completed_at_utc,omitempty"`
	RepositoryHEAD    string                             `json:"repository_head"`
	OperatingSystem   string                             `json:"goos"`
	Architecture      string                             `json:"goarch"`
	GoVersion         string                             `json:"go_version"`
	GOMAXPROCS        int                                `json:"gomaxprocs"`
	SourceHashes      map[string]string                  `json:"source_sha256"`
	BinarySHA256      string                             `json:"binary_sha256"`
	EvidenceDirectory string                             `json:"evidence_directory"`
	Conditions        []string                           `json:"conditions"`
	Trials            []operatorDeliveryGapTrialArtifact `json:"trials"`
	CellSummaries     []operatorDeliveryGapCellSummary   `json:"cell_summaries"`
	Failures          []string                           `json:"failures,omitempty"`
}

type operatorEncodedH264FixtureArtifact struct {
	SchemaVersion           int               `json:"schema_version"`
	Status                  string            `json:"status"`
	SourceFile              string            `json:"source_file"`
	SourceBytes             int               `json:"source_bytes"`
	SourceSHA256            string            `json:"source_sha256"`
	ParsedFrames            int               `json:"parsed_frames"`
	PacketCountPerPublisher int               `json:"packet_count_per_publisher"`
	FrameIntervalNS         int64             `json:"frame_interval_ns"`
	QueueCapacity           int               `json:"queue_capacity"`
	QueueLimit              int               `json:"queue_limit"`
	ControlledWriteDelayMS  int               `json:"controlled_write_delay_ms"`
	SourceHashes            map[string]string `json:"source_code_sha256"`
	BinarySHA256            string            `json:"binary_sha256"`
	InputPacketCount        uint64            `json:"input_packet_record_count"`
	InputPacketSHA256       string            `json:"input_packet_file_sha256,omitempty"`
	InputPacketFile         string            `json:"input_packet_file"`
	Trial                   operatorRTPTrial  `json:"trial"`
	Error                   string            `json:"error,omitempty"`
}

func TestOperatorSyntheticRTPSourceSchedule(t *testing.T) {
	now := time.Unix(1_800_000_000, 123_456_789)
	delta, err := operatorSyntheticRTPPacket(operatorRTPSourceDeltaOnly, now, 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantPayload := make([]byte, 17)
	wantPayload[0] = 0x61
	putUint64(wantPayload[1:9], uint64(now.UnixNano()))
	putUint64(wantPayload[9:17], 7)
	if delta.Marker || delta.Timestamp != uint32(now.UnixNano()/int64(time.Second)*90000) ||
		string(delta.Payload) != string(wantPayload) {
		t.Fatalf("historical delta source identity changed: packet=%+v payload=%x", delta.Header, delta.Payload)
	}

	var previousTimestamp uint32
	idrSequences := make([]uint16, 0)
	for sequence := uint16(1); sequence <= operatorPacketsPerRoom; sequence++ {
		packet, err := operatorSyntheticRTPPacket(operatorRTPSourcePeriodicIDR, now, sequence, 0)
		if err != nil {
			t.Fatal(err)
		}
		wantIDR := (sequence-1)%operatorPeriodicIDRInterval == 0
		if packet.Marker != true || (packet.Payload[0] == 0x65) != wantIDR {
			t.Fatalf("periodic source sequence %d has marker=%t NAL=%#x, want marker=true IDR=%t",
				sequence, packet.Marker, packet.Payload[0], wantIDR)
		}
		if sequence > 1 && packet.Timestamp-previousTimestamp != 1800 {
			t.Fatalf("periodic source RTP timestamp delta at sequence %d = %d, want 1800",
				sequence, packet.Timestamp-previousTimestamp)
		}
		previousTimestamp = packet.Timestamp
		if wantIDR {
			idrSequences = append(idrSequences, sequence)
		}
	}
	if fmt.Sprint(idrSequences) != "[1 31 61 91]" {
		t.Fatalf("periodic IDR schedule = %v, want [1 31 61 91]", idrSequences)
	}
	recoveredDeltas := operatorCountRecoveredDeltas(
		[]uint16{31, 32, 33, 60, 61, 62},
		[]operatorKeyframeRecoveryEvent{{Sequence: 31, DurationNS: 1}},
	)
	if recoveredDeltas != 3 {
		t.Fatalf("post-recovery deltas = %d, want 3 before next IDR", recoveredDeltas)
	}
}

func TestManagedRTPEncodedH264Fixture(t *testing.T) {
	evidenceRoot := os.Getenv(operatorDeliveryGapEvidenceEnv)
	if evidenceRoot == "" {
		t.Skipf("set %s to preserve the encoded H.264 forwarding artifacts", operatorDeliveryGapEvidenceEnv)
	}
	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	sourceFile := filepath.Join(repoRoot,
		"results", "hami-direct-media-20261203", "cycle-20261203T102832.161916000Z", "source.h264")
	sourceBytes, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	sourceHash := sha256.Sum256(sourceBytes)
	frames, err := ReadH264FramesWithFrameRate(bytes.NewReader(sourceBytes), 30)
	if err != nil {
		t.Fatalf("parse existing H.264 fixture: %v", err)
	}
	if len(frames) == 0 || frames[0].Duration <= 0 {
		t.Fatalf("H.264 fixture parser returned %d frames", len(frames))
	}
	packetFrames := make([][][]*rtp.Packet, operatorRooms)
	packetCount := -1
	for roomIndex := range packetFrames {
		packetizer := rtp.NewPacketizer(
			1200, 96, uint32(0x48414d00+roomIndex+1),
			&codecs.H264Payloader{}, rtp.NewFixedSequencer(1), 90000,
		)
		packetFrames[roomIndex] = make([][]*rtp.Packet, len(frames))
		count := 0
		for frameIndex, frame := range frames {
			samples := uint32(frame.Duration.Nanoseconds() * 90000 / int64(time.Second))
			packets := packetizer.Packetize(frame.Data, samples)
			if len(packets) == 0 || !packets[len(packets)-1].Marker {
				t.Fatalf("packetized H.264 frame %d has %d packets or no RTP marker",
					frameIndex, len(packets))
			}
			packetFrames[roomIndex][frameIndex] = packets
			count += len(packets)
		}
		if packetCount >= 0 && count != packetCount {
			t.Fatalf("fixture packet count differs by room: %d and %d", packetCount, count)
		}
		packetCount = count
	}

	evidenceDir, err := os.MkdirTemp(evidenceRoot, "encoded-h264-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	sourceHashes, err := operatorSourceHashes(repoRoot)
	if err != nil {
		t.Fatalf("hash operator source: %v", err)
	}
	binary, binaryHash, err := buildManagedMediaBinary(repoRoot)
	if err != nil {
		t.Fatalf("build managed Hami-media: %v", err)
	}
	defer func() {
		if err := os.RemoveAll(filepath.Dir(binary)); err != nil {
			t.Errorf("remove owned managed build directory: %v", err)
		}
	}()
	inputPath := filepath.Join(evidenceDir, "input-packets.jsonl")
	inputFile, err := os.OpenFile(inputPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &operatorRTPPacketRecorder{encoder: json.NewEncoder(inputFile)}
	artifact := operatorEncodedH264FixtureArtifact{
		SchemaVersion: 1, Status: "running",
		SourceFile: sourceFile, SourceBytes: len(sourceBytes),
		SourceSHA256: hex.EncodeToString(sourceHash[:]),
		ParsedFrames: len(frames), PacketCountPerPublisher: packetCount,
		FrameIntervalNS: int64(frames[0].Duration), QueueCapacity: 64,
		QueueLimit: 0, ControlledWriteDelayMS: 0, SourceHashes: sourceHashes,
		BinarySHA256: binaryHash, InputPacketFile: inputPath,
	}
	manifestPath := filepath.Join(evidenceDir, "fixture-trial.json")
	if err := writeOperatorExperimentJSON(manifestPath, artifact); err != nil {
		_ = inputFile.Close()
		t.Fatalf("persist running encoded fixture manifest: %v", err)
	}
	now := time.Now()
	authorization := operatorAuthorization{
		ID:       "encoded-h264-fixture-" + filepath.Base(evidenceDir),
		IssuedAt: now, ExpiresAt: now.Add(5 * time.Minute),
		Scope: "test-owned two-room Hami-media process bound to loopback",
		Actions: []string{
			"build-managed-binary", "start-managed-process", "create-two-local-rooms",
			"mint-short-lived-local-session-tokens", "send-bounded-Pion-RTP",
			"stop-owned-process", "remove-owned-temporary-runtime",
		},
		MaxServices: 1, Loopback: true,
	}
	frameSource := func(roomIndex, frameIndex int, _ time.Time) ([]*rtp.Packet, error) {
		if roomIndex < 0 || roomIndex >= len(packetFrames) ||
			frameIndex < 0 || frameIndex >= len(packetFrames[roomIndex]) {
			return nil, fmt.Errorf("H.264 fixture frame index out of range: room=%d frame=%d", roomIndex, frameIndex)
		}
		return packetFrames[roomIndex][frameIndex], nil
	}
	duration := time.Duration(len(frames))*frames[0].Duration + 100*time.Millisecond
	trial, trialErr := runManagedMediaTrialWithRTPSource(
		repoRoot, binary, binaryHash, sourceHashes["main.go"],
		runtime.GOMAXPROCS(0), 0, 0, 1, duration, authorization,
		operatorRTPSourceH264Fixture, len(frames), frames[0].Duration,
		frameSource, recorder.observe,
	)
	syncErr := inputFile.Sync()
	closeErr := inputFile.Close()
	artifact.InputPacketCount = recorder.records()
	artifact.Trial = trial
	artifact.InputPacketSHA256, err = operatorExperimentFileSHA256(inputPath)
	trialErr = errors.Join(trialErr, syncErr, closeErr)
	if err != nil {
		trialErr = errors.Join(trialErr, fmt.Errorf("hash captured RTP inputs: %w", err))
	}
	if trialErr == nil {
		if trial.RTPPacketsSent != uint64(operatorRooms*packetCount) {
			trialErr = fmt.Errorf("sent %d fixture packets, want %d", trial.RTPPacketsSent, operatorRooms*packetCount)
		}
		for _, subscriber := range trial.SubscriberResults {
			if !subscriber.Reconciliation.Complete ||
				subscriber.Reconciliation.Unresolved != 0 ||
				subscriber.Reconciliation.Overaccounted != 0 {
				trialErr = errors.Join(trialErr, fmt.Errorf("%s ledger incomplete: %+v",
					subscriber.RoomID, subscriber.Reconciliation))
			}
			if subscriber.ClientReceivedFrames != uint64(len(frames)) ||
				subscriber.ClientReceivedIDRFrames == 0 ||
				subscriber.ClientReceivedDeltaFrames == 0 {
				trialErr = errors.Join(trialErr, fmt.Errorf(
					"%s received frames=%d IDR=%d delta=%d; want %d frames and both frame types",
					subscriber.RoomID, subscriber.ClientReceivedFrames,
					subscriber.ClientReceivedIDRFrames, subscriber.ClientReceivedDeltaFrames, len(frames),
				))
			}
		}
		if !trial.CleanupVerified || !trial.Connected || !trial.TopologyVerified || !trial.RoomIsolationVerified {
			trialErr = errors.Join(trialErr, errors.New("managed process, topology, isolation, or cleanup verification failed"))
		}
	}
	if trialErr != nil {
		artifact.Status = "incomplete"
		artifact.Error = trialErr.Error()
	} else {
		artifact.Status = "completed"
	}
	if err := writeOperatorExperimentJSON(manifestPath, artifact); err != nil {
		t.Fatalf("persist final encoded fixture manifest: %v", err)
	}
	t.Logf("encoded H.264 fixture status=%s source_sha256=%s frames=%d packets_per_publisher=%d input_records=%d input_sha256=%s binary_sha256=%s error=%q evidence_dir=%s",
		artifact.Status, artifact.SourceSHA256, artifact.ParsedFrames,
		artifact.PacketCountPerPublisher, artifact.InputPacketCount,
		artifact.InputPacketSHA256, artifact.BinarySHA256, artifact.Error, evidenceDir)
	for _, subscriber := range trial.SubscriberResults {
		t.Logf("encoded fixture subscriber room=%s fanout=%d delivered_unique=%d received_frames=%d idr_frames=%d delta_frames=%d writes=%d reconciliation=%+v",
			subscriber.RoomID, subscriber.FanoutConsidered,
			subscriber.ClientUniqueReceivedPackets, subscriber.ClientReceivedFrames,
			subscriber.ClientReceivedIDRFrames, subscriber.ClientReceivedDeltaFrames,
			subscriber.OriginalWriteSucceeded, subscriber.Reconciliation)
	}
	if artifact.Status != "completed" {
		t.Fatalf("encoded H.264 fixture trial incomplete; evidence preserved at %s: %s", evidenceDir, artifact.Error)
	}
}

func TestManagedRTPDeliveryGapMatrix(t *testing.T) {
	evidenceRoot := os.Getenv(operatorDeliveryGapEvidenceEnv)
	if evidenceRoot == "" {
		t.Skipf("set %s to preserve the managed RTP experiment artifacts", operatorDeliveryGapEvidenceEnv)
	}
	if err := os.MkdirAll(evidenceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	evidenceDir, err := os.MkdirTemp(evidenceRoot, "delivery-gap-matrix-")
	if err != nil {
		t.Fatal(err)
	}
	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	sourceHashes, err := operatorSourceHashes(repoRoot)
	if err != nil {
		t.Fatalf("hash operator source: %v", err)
	}
	binary, binaryHash, err := buildManagedMediaBinary(repoRoot)
	if err != nil {
		t.Fatalf("build managed Hami-media: %v", err)
	}
	defer func() {
		if err := os.RemoveAll(filepath.Dir(binary)); err != nil {
			t.Errorf("remove owned managed build directory: %v", err)
		}
	}()
	headBytes, err := exec.Command("git", "-C", repoRoot, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("read repository HEAD: %v", err)
	}
	matrix := operatorDeliveryGapMatrixArtifact{
		SchemaVersion: 1, Status: "running", CreatedAt: time.Now().UTC(),
		RepositoryHEAD:  strings.TrimSpace(string(headBytes)),
		OperatingSystem: runtime.GOOS, Architecture: runtime.GOARCH,
		GoVersion: runtime.Version(), GOMAXPROCS: runtime.GOMAXPROCS(0),
		SourceHashes: sourceHashes, BinarySHA256: binaryHash, EvidenceDirectory: evidenceDir,
		Conditions: []string{
			"Two isolated rooms, one publisher and one viewer per room.",
			"120 original source packets per publisher at a 20 ms packet interval; two 1-packet registration seeds precede viewer subscription and are not subscriber obligations.",
			"One slow viewer in room operator-room-2 receives a controlled 40 ms write delay; the other room is an unchanged control.",
			"Baseline uses the default physical queue capacity of 64 (requested per-subscriber limit 0); candidate applies queue limit 18 without changing capacity.",
			"Each send window is at least 2.5 seconds; after send completion, the receiver drain waits up to 8 seconds before snapshots are collected.",
			"Historical source preserves its 0x61 NAL-type-1 payload, embedded send-time/sequence identity, marker=false behavior, and original timestamp calculation.",
			"Periodic synthetic source is one RTP packet per frame at 50 fps; marker=true and 1800 RTP timestamp ticks per frame; IDRs at sequences 1, 31, 61, and 91. It is not decodable video.",
		},
	}
	if err := writeOperatorExperimentJSON(filepath.Join(evidenceDir, "matrix.json"), matrix); err != nil {
		t.Fatalf("persist initial matrix manifest: %v", err)
	}
	t.Logf("delivery-gap matrix evidence_dir=%s source_sha256=%v binary_sha256=%s HEAD=%s",
		evidenceDir, sourceHashes, binaryHash, matrix.RepositoryHEAD)

	type queueCase struct {
		name  string
		limit int
	}
	queueCases := []queueCase{{name: "baseline-capacity-64", limit: 0}, {name: "candidate-limit-18", limit: 18}}
	sourceModes := []operatorRTPSourceMode{operatorRTPSourceDeltaOnly, operatorRTPSourcePeriodicIDR}
	const repetitions = 3
	for _, queue := range queueCases {
		for _, sourceMode := range sourceModes {
			cell := operatorDeliveryGapCellSummary{
				QueueSetting: queue.name, QueueLimitRequested: queue.limit,
				SourceMode: sourceMode, Repetitions: repetitions,
			}
			for repetition := 1; repetition <= repetitions; repetition++ {
				trialID := fmt.Sprintf("%s-%s-rep-%02d", queue.name, string(sourceMode), repetition)
				trialDir := filepath.Join(evidenceDir, trialID)
				if err := os.Mkdir(trialDir, 0o700); err != nil {
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: create trial evidence directory: %v", trialID, err))
					continue
				}
				startedAt := time.Now().UTC()
				inputPath := filepath.Join(trialDir, "input-packets.jsonl")
				inputFile, err := os.OpenFile(inputPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
				if err != nil {
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: create packet capture: %v", trialID, err))
					continue
				}
				recorder := &operatorRTPPacketRecorder{encoder: json.NewEncoder(inputFile)}
				artifact := operatorDeliveryGapTrialArtifact{
					SchemaVersion: 1, Status: "running", TrialID: trialID, StartedAt: startedAt,
					QueueSetting: queue.name, QueueLimitRequested: queue.limit,
					QueueCapacityExpected: 64, SourceMode: sourceMode, Repetition: repetition,
					PacketIntervalNS: int64(20 * time.Millisecond), ControlledDelayMS: 40,
					OriginalPacketsPerPublisher: operatorPacketsPerRoom, RegistrationSeedsPerRoom: 1,
					DrainDeadlineNS: int64(8 * time.Second), SourceHashes: sourceHashes,
					BinarySHA256: binaryHash, InputPacketFile: inputPath,
				}
				trialManifestPath := filepath.Join(trialDir, "trial.json")
				if err := writeOperatorExperimentJSON(trialManifestPath, artifact); err != nil {
					_ = inputFile.Close()
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: persist running trial manifest: %v", trialID, err))
					continue
				}
				now := time.Now().UTC()
				authorization := operatorAuthorization{
					ID: "delivery-gap-" + trialID, IssuedAt: now, ExpiresAt: now.Add(5 * time.Minute),
					Scope: "test-owned two-room Hami-media process bound to loopback",
					Actions: []string{
						"build-managed-binary", "start-managed-process", "create-two-local-rooms",
						"mint-short-lived-local-session-tokens", "set-managed-subscriber-queue-limit",
						"set-managed-subscriber-write-delay", "send-bounded-Pion-RTP",
						"stop-owned-process", "remove-owned-temporary-runtime",
					},
					MaxServices: 1, Loopback: true,
				}
				trial, trialErr := runManagedMediaTrialWithSource(
					repoRoot, binary, binaryHash, sourceHashes["main.go"],
					runtime.GOMAXPROCS(0), queue.limit, 40, repetition, time.Second,
					authorization, sourceMode, recorder.observe,
				)
				syncErr := inputFile.Sync()
				closeErr := inputFile.Close()
				artifact.InputPacketCount = recorder.records()
				artifact.CompletedAt = time.Now().UTC()
				artifact.Trial = trial
				artifact.InputPacketSHA256, err = operatorExperimentFileSHA256(inputPath)
				if err != nil {
					trialErr = errors.Join(trialErr, fmt.Errorf("hash captured RTP inputs: %w", err))
				}
				trialErr = errors.Join(trialErr, syncErr, closeErr)
				if trialErr != nil {
					artifact.Status = "incomplete"
					artifact.Error = trialErr.Error()
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: %v", trialID, trialErr))
				} else if trial.CleanupVerified && trial.Connected && trial.TopologyVerified && trial.RoomIsolationVerified {
					artifact.Status = "completed"
				} else {
					artifact.Status = "incomplete"
					artifact.Error = "managed process, topology, isolation, or cleanup verification failed"
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: %s", trialID, artifact.Error))
				}
				if err := writeOperatorExperimentJSON(trialManifestPath, artifact); err != nil {
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: persist final trial manifest: %v", trialID, err))
				}
				matrix.Trials = append(matrix.Trials, artifact)
				var slow operatorSubscriberControl
				if len(trial.SubscriberResults) > 1 {
					slow = trial.SubscriberResults[1]
				}
				t.Logf("delivery-gap trial id=%s status=%s input_records=%d input_sha256=%s source=%s queue=%s received=%d unique=%d drops=%d layer=%d recovery_filter=%d recoveries=%d/%d received_recovery_keyframes=%d recovered_deltas=%d reconciliation=%+v failure=%q",
					trialID, artifact.Status, artifact.InputPacketCount, artifact.InputPacketSHA256,
					sourceMode, queue.name, trial.RTPPacketsRead, trial.RTPUniquePacketsRead,
					trial.QueueDrops, slow.LayerFiltered, slow.KeyframeRecoveryFiltered,
					slow.KeyframeRecoveryStarts, slow.KeyframeRecoveryCompletions,
					slow.ClientRecoveryKeyframes, slow.ClientRecoveredDeltaPackets,
					slow.Reconciliation, artifact.Error)
				if artifact.InputPacketCount != uint64(operatorRooms*(operatorPacketsPerRoom+1)) {
					matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: recorded %d source packets, want 242 including registration seeds", trialID, artifact.InputPacketCount))
				}
				if trialErr == nil {
					if trial.RTPPacketsSent != uint64(operatorRooms*operatorPacketsPerRoom) {
						matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: sent %d original packets, want 240", trialID, trial.RTPPacketsSent))
					}
					if trial.QueueCapacity != 64 || trial.QueueLimit != queue.limit {
						matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: queue readback capacity=%d limit=%d", trialID, trial.QueueCapacity, trial.QueueLimit))
					}
					if len(trial.SubscriberResults) != operatorRooms {
						matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: subscriber reports=%d, want two", trialID, len(trial.SubscriberResults)))
					} else {
						for _, subscriber := range trial.SubscriberResults {
							if !subscriber.Reconciliation.Complete ||
								subscriber.Reconciliation.Unresolved != 0 ||
								subscriber.Reconciliation.Overaccounted != 0 {
								matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s/%s: incomplete ledger %+v", trialID, subscriber.RoomID, subscriber.Reconciliation))
							}
							eligible := operatorEligibleOriginalPackets(subscriber)
							terminalAfterSelection := subscriber.KeyframeRecoveryFiltered +
								subscriber.QueueFullRejected + subscriber.QueueEvicted +
								subscriber.StaleDisposed + subscriber.LifecycleCancelled +
								subscriber.OriginalWriteSucceeded + subscriber.OriginalWriteFailed +
								subscriber.OriginalFaultInjected
							if eligible != terminalAfterSelection {
								matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s/%s: eligible=%d terminal_after_selection=%d", trialID, subscriber.RoomID, eligible, terminalAfterSelection))
							}
							if subscriber.FanoutConsidered != operatorPacketsPerRoom {
								matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s/%s: fanout=%d, want 120", trialID, subscriber.RoomID, subscriber.FanoutConsidered))
							}
						}
						slow := trial.SubscriberResults[1]
						cell.SlowViewerReceived = append(cell.SlowViewerReceived, slow.ClientReceivedPackets)
						cell.SlowViewerUnique = append(cell.SlowViewerUnique, slow.ClientUniqueReceivedPackets)
						cell.SlowQueueRejected = append(cell.SlowQueueRejected, slow.QueueFullRejected)
						cell.SlowQueueEvicted = append(cell.SlowQueueEvicted, slow.QueueEvicted)
						cell.SlowRecoveryStarts = append(cell.SlowRecoveryStarts, slow.KeyframeRecoveryStarts)
						cell.SlowRecoveryDone = append(cell.SlowRecoveryDone, slow.KeyframeRecoveryCompletions)
						var meanRecovery uint64
						if slow.KeyframeRecoveryCompletions > 0 {
							meanRecovery = slow.KeyframeRecoveryDurationNS / slow.KeyframeRecoveryCompletions
						}
						cell.SlowRecoveryMeanNS = append(cell.SlowRecoveryMeanNS, meanRecovery)
						cell.SlowRecoveredDeltas = append(cell.SlowRecoveredDeltas, slow.ClientRecoveredDeltaPackets)
						cell.SlowRetransmits = append(cell.SlowRetransmits, slow.RetransmitWriteSucceeded)
						cell.SlowDuplicates = append(cell.SlowDuplicates, slow.ClientDuplicatePackets)
						if queue.limit == 18 && sourceMode == operatorRTPSourcePeriodicIDR &&
							(slow.KeyframeRecoveryStarts == 0 ||
								slow.KeyframeRecoveryCompletions == 0 ||
								slow.ClientRecoveryKeyframes != slow.KeyframeRecoveryCompletions ||
								slow.ClientRecoveredDeltaPackets == 0) {
							matrix.Failures = append(matrix.Failures, fmt.Sprintf("%s: periodic IDR recovery acceptance failed: starts=%d completions=%d received_recovery_keyframes=%d post_recovery_deltas=%d",
								trialID, slow.KeyframeRecoveryStarts, slow.KeyframeRecoveryCompletions,
								slow.ClientRecoveryKeyframes, slow.ClientRecoveredDeltaPackets))
						}
					}
				}
			}
			matrix.CellSummaries = append(matrix.CellSummaries, cell)
		}
	}
	matrix.CompletedAt = time.Now().UTC()
	matrix.Status = "completed"
	if len(matrix.Failures) != 0 || len(matrix.Trials) != 12 {
		matrix.Status = "incomplete"
	}
	if err := writeOperatorExperimentJSON(filepath.Join(evidenceDir, "matrix.json"), matrix); err != nil {
		t.Fatalf("persist final matrix manifest: %v", err)
	}
	t.Logf("delivery-gap matrix status=%s trials=%d failures=%v evidence_dir=%s",
		matrix.Status, len(matrix.Trials), matrix.Failures, evidenceDir)
	if matrix.Status != "completed" {
		t.Fatalf("delivery-gap experiment matrix incomplete; evidence preserved at %s", evidenceDir)
	}
}

func putUint64(destination []byte, value uint64) {
	for index := 7; index >= 0; index-- {
		destination[index] = byte(value)
		value >>= 8
	}
}

func writeOperatorExperimentJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}

func operatorExperimentFileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}
