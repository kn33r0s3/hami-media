package hamicore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const (
	operatorAlgorithmVersion    = "hami-core-machine-operator/v1"
	operatorMaxScope            = 15 * time.Minute
	operatorHardLatencyP99      = 150 * time.Millisecond
	operatorRooms               = 2
	operatorPacketsPerRoom      = 120
	operatorPeriodicIDRInterval = 30
)

type operatorRTPSourceMode string

const (
	operatorRTPSourceDeltaOnly   operatorRTPSourceMode = "historical-delta-only"
	operatorRTPSourcePeriodicIDR operatorRTPSourceMode = "periodic-idr-every-30-frames"
	operatorRTPSourceH264Fixture operatorRTPSourceMode = "encoded-h264-fixture"
)

type operatorRTPPacketObserver func(stage, room string, packet *rtp.Packet) error
type operatorRTPFrameSource func(roomIndex, frameIndex int, now time.Time) ([]*rtp.Packet, error)

type operatorKeyframeRecoveryEvent struct {
	Sequence   uint16 `json:"sequence"`
	DurationNS uint64 `json:"duration_ns"`
}

type operatorCapability struct {
	ID            string   `json:"id"`
	Status        string   `json:"status"`
	Scope         string   `json:"scope"`
	Preconditions []string `json:"preconditions"`
	Effects       []string `json:"expected_effects"`
	Reversible    bool     `json:"reversible"`
	FailureModes  []string `json:"failure_conditions"`
	Verification  []string `json:"verification"`
	Recovery      string   `json:"recovery"`
}

func operatorMachineIdentity(observation coreObservation, logicalCPUs int) string {
	identity := fmt.Sprintf("%s|%s|%s|%d|%d", observation.OS, observation.Architecture,
		observation.Kernel, logicalCPUs, operatorMachineMemoryBytes(observation))
	hash := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(hash[:])
}

func operatorMachineMemoryBytes(observation coreObservation) uint64 {
	for _, reading := range observation.Measurements {
		if reading.Name == "physical_memory_bytes" && reading.Status == "available" && reading.Value > 0 {
			return uint64(reading.Value)
		}
	}
	return 0
}

type operatorAuthorization struct {
	ID          string    `json:"id"`
	IssuedAt    time.Time `json:"issued_at_utc"`
	ExpiresAt   time.Time `json:"expires_at_utc"`
	Scope       string    `json:"scope"`
	Actions     []string  `json:"actions"`
	MaxServices int       `json:"max_managed_services"`
	Loopback    bool      `json:"loopback_only"`
}

type operatorRTPTrial struct {
	Trial                          int                         `json:"trial"`
	GOMAXPROCS                     int                         `json:"gomaxprocs"`
	QueueLimit                     int                         `json:"managed_queue_limit"`
	QueueCapacity                  int                         `json:"managed_queue_capacity"`
	RTPSourceMode                  operatorRTPSourceMode       `json:"rtp_source_mode"`
	SlowConsumerDelayMS            int                         `json:"slow_consumer_delay_ms"`
	StartedAt                      time.Time                   `json:"started_at_utc"`
	Elapsed                        int64                       `json:"elapsed_ns"`
	SourceSHA256                   string                      `json:"source_sha256"`
	BinarySHA256                   string                      `json:"binary_sha256"`
	ServicePID                     int                         `json:"managed_service_pid"`
	ServiceStartedAt               time.Time                   `json:"managed_service_started_at_utc"`
	ServiceExecutable              string                      `json:"managed_service_executable"`
	ServiceListener                string                      `json:"managed_service_listener"`
	ServiceRSSBytes                uint64                      `json:"managed_service_rss_bytes"`
	ServiceRSSStatus               string                      `json:"managed_service_rss_status"`
	ServicePhysicalFootprintBytes  uint64                      `json:"managed_service_physical_footprint_bytes"`
	ServicePhysicalFootprintStatus string                      `json:"managed_service_physical_footprint_status"`
	ServicePhysicalFootprintSource string                      `json:"managed_service_physical_footprint_source,omitempty"`
	ServiceNice                    int                         `json:"managed_service_nice"`
	ServiceNiceStatus              string                      `json:"managed_service_nice_status"`
	Rooms                          int                         `json:"rooms"`
	Publishers                     int                         `json:"publishers"`
	Viewers                        int                         `json:"viewers"`
	RTPPacketsSent                 uint64                      `json:"rtp_packets_sent"`
	RTPIngressPackets              uint64                      `json:"sfu_rtp_ingress_packets"`
	RTPPacketsRead                 uint64                      `json:"rtp_packets_received_by_viewers"`
	RTPUniquePacketsRead           uint64                      `json:"rtp_unique_packets_received_by_viewers"`
	ForwardedPackets               uint64                      `json:"sfu_rtp_forwarded_packets"`
	IntentionalShedPackets         uint64                      `json:"sfu_rtp_intentional_shed_packets"`
	QueueDrops                     uint64                      `json:"sfu_queue_drops"`
	QueueDepth                     int                         `json:"sfu_queue_depth"`
	SlowConsumerQueueDrops         uint64                      `json:"slow_consumer_queue_drops"`
	SlowConsumerEnqueued           uint64                      `json:"slow_consumer_queue_enqueued"`
	SlowConsumerDequeued           uint64                      `json:"slow_consumer_queue_dequeued"`
	SlowConsumerTrackSourceRead    uint64                      `json:"slow_consumer_track_source_packets_read"`
	SlowConsumerWrites             uint64                      `json:"slow_consumer_write_succeeded"`
	SlowConsumerWriteErrors        uint64                      `json:"slow_consumer_write_errors"`
	SlowConsumerActive             bool                        `json:"slow_consumer_subscription_active"`
	SubscriberResults              []operatorSubscriberControl `json:"subscriber_results"`
	TopologyVerified               bool                        `json:"two_room_topology_verified"`
	RoomIsolationVerified          bool                        `json:"room_token_isolation_verified"`
	ForwardWriteMean               int64                       `json:"sfu_forward_write_mean_ns"`
	QueueWaitMean                  int64                       `json:"sfu_queue_wait_mean_ns"`
	ProcessCPUPerPacket            float64                     `json:"managed_process_cpu_seconds_per_delivered_packet"`
	MediaP50                       int64                       `json:"publisher_to_viewer_rtp_p50_ns"`
	MediaP95                       int64                       `json:"publisher_to_viewer_rtp_p95_ns"`
	MediaP99                       int64                       `json:"publisher_to_viewer_rtp_p99_ns"`
	FrameDecode                    string                      `json:"frame_decode"`
	ProcessCPU                     float64                     `json:"managed_process_cpu_seconds"`
	HeapAllocBytes                 uint64                      `json:"managed_process_heap_alloc_bytes"`
	Goroutines                     int                         `json:"managed_process_goroutines"`
	Connected                      bool                        `json:"all_pion_peers_connected"`
	CleanupVerified                bool                        `json:"cleanup_verified"`
	Failure                        string                      `json:"failure,omitempty"`
}

type operatorDecision struct {
	Status                   string                       `json:"status"`
	Objective                string                       `json:"objective"`
	NextInvestigation        string                       `json:"next_investigation,omitempty"`
	ObservedGOMAXPROCS       int                          `json:"observed_gomaxprocs"`
	LogicalCPUs              int                          `json:"logical_cpus"`
	CandidateGOMAXPROCS      int                          `json:"derived_gomaxprocs"`
	CandidateQueueLimit      int                          `json:"derived_queue_limit"`
	Hypotheses               []string                     `json:"hypotheses"`
	Rationale                string                       `json:"rationale"`
	Baseline                 []operatorRTPTrial           `json:"baseline_trials,omitempty"`
	Candidate                []operatorRTPTrial           `json:"candidate_trials,omitempty"`
	SelectedTrial            *operatorRTPTrial            `json:"selected_trial,omitempty"`
	RollbackTrial            *operatorRTPTrial            `json:"rollback_verification,omitempty"`
	Capabilities             []operatorCapability         `json:"capabilities"`
	Authorization            operatorAuthorization        `json:"authorization"`
	SourceSHA256             map[string]string            `json:"source_sha256"`
	BinarySHA256             string                       `json:"binary_sha256"`
	MachineIdentity          string                       `json:"machine_identity_sha256"`
	OperatingSystem          string                       `json:"operating_system"`
	Architecture             string                       `json:"architecture"`
	Kernel                   string                       `json:"kernel,omitempty"`
	PhysicalMemoryBytes      uint64                       `json:"physical_memory_bytes,omitempty"`
	PriorCycleCount          int                          `json:"prior_cycle_count"`
	PriorCycleStatus         string                       `json:"prior_cycle_status,omitempty"`
	PriorConfigurationReused bool                         `json:"prior_configuration_reused"`
	ArtifactPath             string                       `json:"artifact_path,omitempty"`
	StartedAt                time.Time                    `json:"started_at_utc"`
	FinishedAt               time.Time                    `json:"finished_at_utc"`
	Improved                 bool                         `json:"improved"`
	RollbackVerified         bool                         `json:"rollback_verified"`
	RollbackStatus           string                       `json:"rollback_status"`
	Claims                   coreDiscoveryClaimAssessment `json:"claims"`
	ResourceAssessment       *coreResourceAssessment      `json:"resource_assessment,omitempty"`
}

type managedMediaService struct {
	command         *exec.Cmd
	baseURL         string
	adminKey        string
	hmacKey         string
	binary          string
	binaryHash      string
	identity        managedProcessIdentity
	log             *os.File
	done            chan struct{}
	waitMu          sync.Mutex
	waitErr         error
	startedAt       time.Time
	operationActive atomic.Bool
	stopOnce        sync.Once
	stopErr         error
}

type managedProcessIdentity struct {
	PID        int       `json:"pid"`
	ParentPID  int       `json:"parent_pid"`
	StartedAt  time.Time `json:"started_at_utc"`
	Executable string    `json:"executable"`
}

type operatorPionPeer struct {
	peer                *webrtc.PeerConnection
	packets             atomic.Uint64
	uniquePackets       atomic.Uint64
	sequenceMu          sync.Mutex
	sequences           map[uint16]struct{}
	frameHasIDR         bool
	frameHasDelta       bool
	receivedFrames      atomic.Uint64
	receivedIDRFrames   atomic.Uint64
	receivedDeltaFrames atomic.Uint64
	latencyMu           sync.Mutex
	latencyNS           []int64
}

type operatorRoomPeers struct {
	room        string
	publisher   *operatorPionPeer
	track       *webrtc.TrackLocalStaticRTP
	viewer      *operatorPionPeer
	pubToken    string
	viewToken   string
	publisherID string
	viewerID    string
}

type operatorMediaStats struct {
	RTPIngressPackets           uint64                      `json:"rtp_ingress_packets"`
	RTPUniquePacketsRead        uint64                      `json:"rtp_unique_packets_received_by_viewers"`
	RTPForwardedPackets         uint64                      `json:"rtp_forwarded_packets"`
	RTPIntentionalShed          uint64                      `json:"rtp_intentional_shed"`
	RTPQueueDrops               uint64                      `json:"rtp_queue_drops"`
	RTPQueueDepth               int                         `json:"rtp_queue_depth"`
	RTPForwardWriteMean         float64                     `json:"rtp_forward_write_mean_ns"`
	RTPQueueWaitMean            float64                     `json:"rtp_queue_wait_mean_ns"`
	ProcessHeapAlloc            uint64                      `json:"process_heap_alloc_bytes"`
	ProcessGoroutines           int                         `json:"process_goroutines"`
	ActiveRooms                 int                         `json:"active_rooms"`
	Publishers                  int                         `json:"publishers"`
	Subscribers                 int                         `json:"subscribers"`
	Tracks                      int                         `json:"tracks"`
	Subscriptions               int                         `json:"subscriptions"`
	QueueLimit                  int                         `json:"managed_queue_limit"`
	QueueCapacity               int                         `json:"managed_queue_capacity"`
	SlowConsumerDrops           uint64                      `json:"slow_consumer_queue_drops"`
	SlowConsumerWrites          uint64                      `json:"slow_consumer_write_succeeded"`
	SlowConsumerErrors          uint64                      `json:"slow_consumer_write_errors"`
	SlowConsumerEnqueued        uint64                      `json:"slow_consumer_queue_enqueued"`
	SlowConsumerDequeued        uint64                      `json:"slow_consumer_queue_dequeued"`
	SlowConsumerTrackSourceRead uint64                      `json:"slow_consumer_track_source_packets_read"`
	SlowConsumerActive          bool                        `json:"slow_consumer_subscription_active"`
	SubscriberResults           []operatorSubscriberControl `json:"subscriber_results"`
	Rooms                       []struct {
		RoomID string `json:"room_id"`
	} `json:"rooms"`
}

type operatorSubscriberControl struct {
	RoomID                      string                          `json:"room_id"`
	SubscriberID                string                          `json:"subscriber_id"`
	ClientReceivedPackets       uint64                          `json:"client_received_packets"`
	ClientUniqueReceivedPackets uint64                          `json:"client_unique_received_packets"`
	ClientLatencySamples        uint64                          `json:"client_latency_samples"`
	Active                      bool                            `json:"active"`
	TrackSourcePacketsRead      uint64                          `json:"track_source_packets_read"`
	FanoutConsidered            uint64                          `json:"fanout_considered"`
	EligibleOriginalPackets     uint64                          `json:"eligible_original_packets"`
	LayerFiltered               uint64                          `json:"layer_filtered"`
	InactiveFiltered            uint64                          `json:"inactive_filtered"`
	SourceSelectionFiltered     uint64                          `json:"source_selection_filtered"`
	KeyframeRecoveryFiltered    uint64                          `json:"keyframe_recovery_filtered"`
	KeyframeRecoveryStarts      uint64                          `json:"keyframe_recovery_starts"`
	KeyframeRecoveryCompletions uint64                          `json:"keyframe_recovery_completions"`
	KeyframeRecoveryDurationNS  uint64                          `json:"keyframe_recovery_duration_ns"`
	KeyframeRecoveryMaxNS       uint64                          `json:"keyframe_recovery_max_duration_ns"`
	LastRecoveredKeyframeSeq    uint16                          `json:"last_recovered_keyframe_sequence"`
	KeyframeRecoveryEvents      []operatorKeyframeRecoveryEvent `json:"keyframe_recovery_events"`
	AdaptiveSourceFiltered      uint64                          `json:"adaptive_source_filtered"`
	ClientDuplicatePackets      uint64                          `json:"client_duplicate_packets"`
	ClientReceivedFrames        uint64                          `json:"client_received_frames"`
	ClientReceivedIDRFrames     uint64                          `json:"client_received_idr_frames"`
	ClientReceivedDeltaFrames   uint64                          `json:"client_received_delta_frames"`
	ClientReceivedSequences     []uint16                        `json:"client_received_sequences"`
	ClientRecoveryKeyframes     uint64                          `json:"client_received_recovery_keyframes"`
	ClientRecoveredDeltaPackets uint64                          `json:"client_recovered_delta_packets"`
	QueueEnqueued               uint64                          `json:"queue_enqueued"`
	QueueDequeued               uint64                          `json:"queue_dequeued"`
	QueueDropped                uint64                          `json:"queue_dropped"`
	QueueFullRejected           uint64                          `json:"queue_full_rejected"`
	QueueEvicted                uint64                          `json:"queue_evicted"`
	StaleDisposed               uint64                          `json:"stale_disposed"`
	LifecycleCancelled          uint64                          `json:"lifecycle_cancelled"`
	QueueDepth                  int                             `json:"queue_depth"`
	SharedFanoutQueueDepth      int                             `json:"shared_fanout_queue_depth"`
	QueueCapacity               int                             `json:"queue_capacity"`
	QueueLimit                  int                             `json:"queue_limit"`
	OriginalWriteAttempts       uint64                          `json:"original_write_attempts"`
	OriginalWriteSucceeded      uint64                          `json:"original_write_succeeded"`
	OriginalWriteFailed         uint64                          `json:"original_write_failed"`
	OriginalFaultInjected       uint64                          `json:"original_fault_injected_drops"`
	RetransmitWriteAttempts     uint64                          `json:"retransmit_write_attempts"`
	RetransmitWriteSucceeded    uint64                          `json:"retransmit_write_succeeded"`
	RetransmitWriteFailed       uint64                          `json:"retransmit_write_failed"`
	RetransmitFaultInjected     uint64                          `json:"retransmit_fault_injected_drops"`
	LayerStepdowns              uint64                          `json:"layer_stepdowns"`
	SlowViewerTerminations      uint64                          `json:"slow_viewer_terminations"`
	WriteSucceeded              uint64                          `json:"write_succeeded"`
	WriteErrors                 uint64                          `json:"write_errors"`
	WriteDelayNS                uint64                          `json:"write_delay_ns"`
	Reconciliation              operatorRTPReconciliation       `json:"reconciliation"`
}

type operatorRTPReconciliation struct {
	Considered           uint64   `json:"considered"`
	TerminalDispositions uint64   `json:"terminal_dispositions"`
	Unresolved           uint64   `json:"unresolved"`
	Overaccounted        uint64   `json:"overaccounted"`
	Complete             bool     `json:"complete"`
	MissingStages        []string `json:"missing_stages,omitempty"`
}

func runCoreOperatorCommand(args []string) (returnErr error) {
	fs := flag.NewFlagSet("core operate", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-operator-v1", "knowledge.jsonl"), "hash-linked operator knowledge ledger")
	outputDir := fs.String("output", filepath.Join("results", "hami-core-operator-v1"), "operator evidence directory")
	authorize := fs.Bool("authorize-managed-loopback", false, "authorize one isolated loopback Hami-media service and reversible runtime configuration trials")
	scopeTTL := fs.Duration("scope-ttl", 10*time.Minute, "authorization lifetime, at most 15m")
	duration := fs.Duration("media-duration", 3*time.Second, "media measurement interval for each trial, 1s through 20s")
	repeats := fs.Int("repeats", 3, "matched repetitions per runtime configuration, 2 through 5")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("core operate does not accept positional arguments")
	}
	if !*authorize {
		return errors.New("managed actions require -authorize-managed-loopback")
	}
	if *scopeTTL < time.Minute || *scopeTTL > operatorMaxScope {
		return fmt.Errorf("-scope-ttl must be between 1m and %s", operatorMaxScope)
	}
	if *duration < time.Second || *duration > 20*time.Second {
		return errors.New("-media-duration must be between 1s and 20s")
	}
	if *repeats < 3 || *repeats > 5 {
		return errors.New("-repeats must be between 3 and 5")
	}
	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*outputDir, 0o700); err != nil {
		return fmt.Errorf("create operator evidence directory: %w", err)
	}
	events, err := readCoreLedger(*store)
	if err != nil {
		return fmt.Errorf("load operator knowledge ledger: %w", err)
	}
	priorCycleCount, priorDecision := operatorHistory(events)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	observation, err := observeCoreMachine(ctx, true)
	cancel()
	if err != nil {
		return fmt.Errorf("observe machine before operation: %w", err)
	}
	if observation.GOMAXPROCS < 1 || runtime.NumCPU() < 1 {
		return errors.New("machine did not report usable Go scheduler capacity")
	}
	now := time.Now().UTC()
	preflight := assessCoreResourceObservation(observation, coreObservation{}, false)
	if !operatorResourceGateAllows(preflight) {
		machineEvent, err := appendCoreEvent(*store, "machine_observation", operatorAlgorithmVersion, observation)
		if err != nil {
			return fmt.Errorf("persist blocked-operation machine observation: %w", err)
		}
		preflight.ObservationEventID = machineEvent.EventID
		preflight.CandidateAction = "start an isolated managed Hami-media trial"
		preflight.Result = "blocked_before_build_or_process_start"
		preflight.Rationale = "The existing Hami-media host preflight did not pass; no binary build, managed child process, or media workload was started."
		if _, err := appendCoreEvent(*store, "resource_assessment", coreResourceAlgorithmVersion, preflight); err != nil {
			return fmt.Errorf("persist blocked-operation resource assessment: %w", err)
		}
		decision := operatorDecision{
			Status:             "blocked_by_resource_gate",
			Objective:          "Run an authorized, isolated Hami-media resource trial only when the protected host preflight passes.",
			ObservedGOMAXPROCS: observation.GOMAXPROCS, LogicalCPUs: runtime.NumCPU(),
			OperatingSystem: observation.OS, Architecture: observation.Architecture,
			Kernel: observation.Kernel, PhysicalMemoryBytes: operatorMachineMemoryBytes(observation),
			StartedAt: now, FinishedAt: time.Now().UTC(),
			Rationale:          preflight.ExistingMediaGate,
			ResourceAssessment: &preflight,
		}
		if err := persistOperatorDecision(*store, *outputDir, decision, ""); err != nil {
			return err
		}
		return fmt.Errorf("existing Hami-media resource gate prevents operator trial: %s", preflight.ExistingMediaGate)
	}
	scopeID, err := operatorRandomID()
	if err != nil {
		return err
	}
	authorization := operatorAuthorization{
		ID: scopeID, IssuedAt: now, ExpiresAt: now.Add(*scopeTTL),
		Scope: "one Hami-media process bound to an ephemeral 127.0.0.1 TCP port; no external interfaces",
		Actions: []string{"build-managed-binary", "start-managed-process", "create-two-local-rooms",
			"mint-short-lived-local-session-tokens", "set-managed-subscriber-queue-limit",
			"set-managed-subscriber-write-delay", "configure-runtime-scheduler", "send-bounded-Pion-RTP",
			"stop-owned-process", "remove-owned-temporary-runtime"},
		MaxServices: 1, Loopback: true,
	}
	if err := validateOperatorAuthorization(authorization, now); err != nil {
		return err
	}
	sourceHashes, err := operatorSourceHashes(repoRoot)
	if err != nil {
		return err
	}
	sourceHash := sourceHashes["main.go"]
	binary, binaryHash, err := buildManagedMediaBinary(repoRoot)
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(filepath.Dir(binary)); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("remove managed temporary runtime: %w", err))
		}
	}()

	candidateProcs := observation.GOMAXPROCS
	machineIdentity := operatorMachineIdentity(observation, runtime.NumCPU())
	const slowConsumerDelayMS = 40
	decision := operatorDecision{
		Status: "running", Objective: "Serve authorized RTP reliably with the lowest resource cost that preserves delivery and latency constraints.",
		RollbackStatus:     "not_required",
		ObservedGOMAXPROCS: observation.GOMAXPROCS, LogicalCPUs: runtime.NumCPU(),
		CandidateGOMAXPROCS: candidateProcs, MachineIdentity: machineIdentity,
		OperatingSystem: observation.OS, Architecture: observation.Architecture, Kernel: observation.Kernel,
		PhysicalMemoryBytes: operatorMachineMemoryBytes(observation),
		Hypotheses: []string{
			"A lower GOMAXPROCS may reduce managed-child CPU consumption without reducing delivered RTP; the candidate must be derived from measured baseline CPU demand and verified against matched trials.",
			"Observed queue residence latency under a controlled slow consumer may exceed the p99 constraint; a queue bound derived from measured latency and physical queue capacity may reduce tail delay.",
			"A tighter queue bound may instead cause receiver-visible RTP loss; if delivery or correctness regresses, the operator must reject it and restore the default queue policy.",
		},
		Rationale:     "Any GOMAXPROCS reduction is derived from the median measured managed-process CPU demand over repeated baseline trials; the subscriber queue limit is separately derived from receiver latency, the 150 ms p99 ceiling, and the active queue's physical capacity. No fixed scheduler or queue preset is selected.",
		Capabilities:  operatorCapabilityInventory(),
		Authorization: authorization, SourceSHA256: sourceHashes, BinarySHA256: binaryHash, StartedAt: now,
		PriorCycleCount: priorCycleCount,
	}
	if priorDecision != nil {
		decision.PriorCycleStatus = priorDecision.Status
	}
	machineEvent, err := appendCoreEvent(*store, "machine_observation", operatorAlgorithmVersion, observation)
	if err != nil {
		return fmt.Errorf("persist machine observation: %w", err)
	}
	authEvent, err := appendCoreEvent(*store, "operator_authorization", operatorAlgorithmVersion, authorization)
	if err != nil {
		return fmt.Errorf("persist operator authorization: %w", err)
	}
	if _, err := appendCoreEvent(*store, "operator_discovery", operatorAlgorithmVersion, map[string]any{
		"machine_observation_event_id": machineEvent.EventID,
		"hypotheses":                   decision.Hypotheses, "rationale": decision.Rationale,
		"baseline_gomaxprocs":               observation.GOMAXPROCS,
		"controlled_slow_consumer_delay_ms": slowConsumerDelayMS,
	}); err != nil {
		return fmt.Errorf("persist operator discovery: %w", err)
	}

	for trialIndex := 1; trialIndex <= *repeats; trialIndex++ {
		trial, err := runManagedMediaTrial(repoRoot, binary, binaryHash, sourceHash, observation.GOMAXPROCS, 0, slowConsumerDelayMS, trialIndex, *duration, authorization)
		decision.Baseline = append(decision.Baseline, trial)
		if err != nil {
			decision.Status = "baseline_failed"
			decision.FinishedAt = time.Now().UTC()
			_ = appendOperatorTrial(*store, "operator_trial", trial)
			return errors.Join(err, persistOperatorDecision(*store, *outputDir, decision, authEvent.EventID))
		}
		if err := appendOperatorTrial(*store, "operator_trial", trial); err != nil {
			return err
		}
	}
	candidateProcs = deriveOperatorGOMAXPROCS(observation.GOMAXPROCS, runtime.NumCPU(), decision.Baseline)
	decision.CandidateGOMAXPROCS = candidateProcs
	if candidateProcs < observation.GOMAXPROCS {
		baselineCPU := operatorMedianCPU(decision.Baseline)
		if _, err := appendCoreEvent(*store, "operator_discovery", operatorAlgorithmVersion, map[string]any{
			"basis":                        "median managed-process CPU seconds divided by measured trial wall time",
			"baseline_gomaxprocs":          observation.GOMAXPROCS,
			"baseline_process_cpu_seconds": baselineCPU,
			"candidate_gomaxprocs":         candidateProcs,
			"candidate_source":             "measured managed-process workload, not a fixed preset",
		}); err != nil {
			return fmt.Errorf("persist derived scheduler action: %w", err)
		}
		if operatorShouldSkipRejectedSchedulerAction(
			priorDecision, machineIdentity, sourceHashes, binaryHash,
			observation.GOMAXPROCS, candidateProcs, decision.Baseline,
		) {
			decision.Status = "rejected_action_not_repeated"
			decision.NextInvestigation = "Collect a materially different CPU-demand workload or source/build identity before reconsidering the rejected scheduler limit."
			decision.Rationale = "The same measured GOMAXPROCS reduction was rejected under matching machine, source, binary, and CPU-demand conditions; no managed process was reconfigured this cycle."
			if _, err := appendCoreEvent(*store, "operator_discovery", operatorAlgorithmVersion, map[string]any{
				"prior_status":         priorDecision.Status,
				"candidate_gomaxprocs": candidateProcs,
				"action_skipped":       true,
				"next_investigation":   decision.NextInvestigation,
			}); err != nil {
				return fmt.Errorf("persist scheduler non-repeat decision: %w", err)
			}
			decision.FinishedAt = time.Now().UTC()
			return persistOperatorDecision(*store, *outputDir, decision, authEvent.EventID)
		}
		if _, err := appendCoreEvent(*store, "operator_action", operatorAlgorithmVersion, map[string]any{
			"action":                 "configure-runtime-scheduler",
			"authorization_event_id": authEvent.EventID,
			"scope":                  "GOMAXPROCS for invocation-owned loopback Hami-media child only",
			"before": map[string]any{
				"gomaxprocs":                         observation.GOMAXPROCS,
				"managed_process_cpu_seconds_median": baselineCPU,
			},
			"applied":       map[string]int{"gomaxprocs": candidateProcs},
			"source_sha256": sourceHashes,
			"binary_sha256": binaryHash,
		}); err != nil {
			return fmt.Errorf("persist managed scheduler action: %w", err)
		}
		for trialIndex := 1; trialIndex <= *repeats; trialIndex++ {
			trial, trialErr := runManagedMediaTrial(
				repoRoot, binary, binaryHash, sourceHash, candidateProcs, 0,
				slowConsumerDelayMS, trialIndex, *duration, authorization,
			)
			decision.Candidate = append(decision.Candidate, trial)
			if err := appendOperatorTrial(*store, "operator_trial", trial); err != nil {
				return err
			}
			if trialErr != nil {
				break
			}
		}
		decision.Improved = operatorCandidateImproves(decision.Baseline, decision.Candidate)
		if decision.Improved {
			decision.Status = "candidate_verified"
			ordered := append([]operatorRTPTrial(nil), decision.Candidate...)
			sort.Slice(ordered, func(i, j int) bool { return ordered[i].RTPPacketsRead > ordered[j].RTPPacketsRead })
			decision.SelectedTrial = &ordered[len(ordered)/2]
			if _, err := appendCoreEvent(*store, "verified_operating_knowledge", operatorAlgorithmVersion, map[string]any{
				"conditions": map[string]any{
					"machine_identity":                   machineIdentity,
					"source_sha256":                      sourceHashes,
					"binary_sha256":                      binaryHash,
					"baseline_gomaxprocs":                observation.GOMAXPROCS,
					"median_managed_process_cpu_seconds": baselineCPU,
					"slow_consumer_delay_ms":             slowConsumerDelayMS,
				},
				"configuration": map[string]int{"gomaxprocs": candidateProcs},
				"basis":         "matched loopback RTP trials passed delivery and p99 gates and improved delivered RTP per process CPU",
			}); err != nil {
				return fmt.Errorf("persist verified scheduler knowledge: %w", err)
			}
		} else {
			decision.Status = "rejected_and_rolled_back"
			rollback, rollbackErr := runManagedMediaTrial(
				repoRoot, binary, binaryHash, sourceHash, observation.GOMAXPROCS, 0,
				slowConsumerDelayMS, *repeats+1, *duration, authorization,
			)
			decision.RollbackTrial = &rollback
			decision.RollbackVerified = rollbackErr == nil && operatorTrialHealthy(rollback) &&
				rollback.RTPPacketsRead >= operatorMedianPackets(decision.Baseline)*95/100 &&
				rollback.MediaP99 <= operatorHardLatencyP99.Nanoseconds() &&
				rollback.GOMAXPROCS == observation.GOMAXPROCS
			if decision.RollbackVerified {
				decision.RollbackStatus = "verified"
			} else {
				decision.RollbackStatus = "failed"
			}
			if err := appendOperatorTrial(*store, "operator_recovery", rollback); err != nil {
				return err
			}
			if _, err := appendCoreEvent(*store, "operator_rejection", operatorAlgorithmVersion, map[string]any{
				"candidate_gomaxprocs": candidateProcs,
				"rollback_verified":    decision.RollbackVerified,
				"reason":               "scheduler candidate did not improve delivered RTP per process CPU without delivery or p99 regression; the baseline GOMAXPROCS was restored and remeasured",
			}); err != nil {
				return fmt.Errorf("persist rejected scheduler action: %w", err)
			}
			if rollbackErr != nil {
				decision.Status = "rollback_failed"
			}
		}
		resourceCtx, resourceCancel := context.WithTimeout(context.Background(), 20*time.Second)
		resourceErr := recordOperatorResourceOutcome(
			resourceCtx, *store, observation, &decision, authEvent.EventID,
		)
		resourceCancel()
		decision.FinishedAt = time.Now().UTC()
		persistErr := persistOperatorDecision(*store, *outputDir, decision, authEvent.EventID)
		return errors.Join(resourceErr, persistErr)
	}
	queueCapacity := operatorMedianQueueCapacity(decision.Baseline)
	decision.CandidateQueueLimit = deriveOperatorQueueLimit(
		queueCapacity, operatorMedianLatency(decision.Baseline), operatorHardLatencyP99.Nanoseconds(),
	)
	if decision.CandidateQueueLimit == 0 {
		decision.Status = "no_safe_action"
		decision.Rationale = "Measured baseline p99 latency did not justify reducing the active subscriber queue limit."
		decision.FinishedAt = time.Now().UTC()
		return persistOperatorDecision(*store, *outputDir, decision, authEvent.EventID)
	}
	if _, err := appendCoreEvent(*store, "operator_discovery", operatorAlgorithmVersion, map[string]any{
		"baseline_queue_capacity": queueCapacity,
		"baseline_p99_ns":         operatorMedianLatency(decision.Baseline),
		"latency_limit_ns":        operatorHardLatencyP99.Nanoseconds(),
		"derived_queue_limit":     decision.CandidateQueueLimit,
	}); err != nil {
		return fmt.Errorf("persist derived queue action: %w", err)
	}
	if operatorShouldSkipRejectedQueueAction(
		priorDecision, machineIdentity, sourceHashes, binaryHash, decision.CandidateQueueLimit,
		slowConsumerDelayMS, queueCapacity, operatorMedianLatency(decision.Baseline),
	) {
		decision.Status = "rejected_action_not_repeated"
		decision.NextInvestigation = "Trace the gap between publisher writes, SFU ingress, per-subscriber queue dequeue, successful writes, and receiver delivery under slow-consumer conditions; do not reapply the rejected queue limit."
		decision.Rationale = "The same queue action was rejected under matching machine, source, binary, queue capacity, and latency conditions. The cycle recovered that evidence and declined to repeat it."
		if _, err := appendCoreEvent(*store, "operator_discovery", operatorAlgorithmVersion, map[string]any{
			"prior_status":       priorDecision.Status,
			"prior_queue_limit":  priorDecision.CandidateQueueLimit,
			"action_skipped":     true,
			"next_investigation": decision.NextInvestigation,
		}); err != nil {
			return fmt.Errorf("persist non-repeat investigation: %w", err)
		}
		decision.FinishedAt = time.Now().UTC()
		return persistOperatorDecision(*store, *outputDir, decision, authEvent.EventID)
	}
	if _, err := appendCoreEvent(*store, "operator_action", operatorAlgorithmVersion, map[string]any{
		"action":                 "set-managed-subscriber-queue-limit",
		"authorization_event_id": authEvent.EventID,
		"target": map[string]string{
			"managed_service": "ephemeral loopback Hami-media child",
			"room_id":         "operator-room-2",
			"subscriber_id":   "operator-viewer-2-video-0",
		},
		"before": map[string]any{
			"queue_limit": 0, "queue_capacity": queueCapacity,
			"slow_consumer_delay_ms": slowConsumerDelayMS,
			"receiver_p99_ns":        operatorMedianLatency(decision.Baseline),
		},
		"applied": map[string]int{
			"queue_limit":            decision.CandidateQueueLimit,
			"slow_consumer_delay_ms": slowConsumerDelayMS,
		},
		"source_sha256": sourceHashes,
		"binary_sha256": binaryHash,
	}); err != nil {
		return fmt.Errorf("persist managed queue action: %w", err)
	}
	for trialIndex := 1; trialIndex <= *repeats; trialIndex++ {
		trial, err := runManagedMediaTrial(repoRoot, binary, binaryHash, sourceHash, candidateProcs, decision.CandidateQueueLimit, slowConsumerDelayMS, trialIndex, *duration, authorization)
		decision.Candidate = append(decision.Candidate, trial)
		if persistErr := appendOperatorTrial(*store, "operator_trial", trial); persistErr != nil {
			return persistErr
		}
		if err != nil {
			decision.Status = "candidate_failed"
			break
		}
	}
	decision.Improved = operatorCandidateImproves(decision.Baseline, decision.Candidate)
	if decision.Improved {
		decision.Status = "candidate_verified"
		ordered := append([]operatorRTPTrial(nil), decision.Candidate...)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i].RTPPacketsRead > ordered[j].RTPPacketsRead })
		decision.SelectedTrial = &ordered[len(ordered)/2]
		_, err := appendCoreEvent(*store, "verified_operating_knowledge", operatorAlgorithmVersion, map[string]any{
			"conditions":    map[string]any{"logical_cpus": runtime.NumCPU(), "baseline_gomaxprocs": observation.GOMAXPROCS, "slow_consumer_delay_ms": slowConsumerDelayMS},
			"configuration": map[string]int{"subscriber_queue_limit": decision.CandidateQueueLimit},
			"basis":         "matched managed-process trials passed receiver-delivery and latency gates and improved delivered RTP per process CPU",
		})
		if err != nil {
			return fmt.Errorf("persist verified operating knowledge: %w", err)
		}
	} else {
		decision.Status = "rejected_and_rolled_back"
		rollback, rollbackErr := runManagedMediaTrial(repoRoot, binary, binaryHash, sourceHash, observation.GOMAXPROCS, 0, 0, *repeats+1, *duration, authorization)
		decision.RollbackTrial = &rollback
		decision.RollbackVerified = rollbackErr == nil && operatorTrialHealthy(rollback) &&
			rollback.RTPPacketsRead >= operatorMedianPackets(decision.Baseline)*95/100 &&
			rollback.MediaP99 <= operatorHardLatencyP99.Nanoseconds() &&
			rollback.QueueLimit == 0 && rollback.SlowConsumerDelayMS == 0
		if decision.RollbackVerified {
			decision.RollbackStatus = "verified"
		} else {
			decision.RollbackStatus = "failed"
		}
		if err := appendOperatorTrial(*store, "operator_recovery", rollback); err != nil {
			return err
		}
		_, persistErr := appendCoreEvent(*store, "operator_rejection", operatorAlgorithmVersion, map[string]any{
			"candidate_queue_limit": decision.CandidateQueueLimit, "rollback_verified": decision.RollbackVerified,
			"reason": "candidate failed the no-regression receiver-delivery or latency gate; default queue policy was restored and remeasured",
		})
		if persistErr != nil {
			return fmt.Errorf("persist rejected action: %w", persistErr)
		}
		if rollbackErr != nil {
			decision.Status = "rollback_failed"
		}
	}
	decision.FinishedAt = time.Now().UTC()
	return persistOperatorDecision(*store, *outputDir, decision, authEvent.EventID)
}

func recordOperatorResourceOutcome(
	ctx context.Context,
	store string,
	before coreObservation,
	decision *operatorDecision,
	authorizationEventID string,
) error {
	trialCount, cleanupCount := len(decision.Baseline)+len(decision.Candidate), 0
	for _, trial := range append(append([]operatorRTPTrial(nil), decision.Baseline...), decision.Candidate...) {
		if trial.CleanupVerified {
			cleanupCount++
		}
	}
	if decision.RollbackTrial != nil {
		trialCount++
		if decision.RollbackTrial.CleanupVerified {
			cleanupCount++
		}
	}
	actionEvidence := fmt.Sprintf(
		"candidate GOMAXPROCS=%d; baseline GOMAXPROCS=%d; managed child shutdown verified for %d/%d trials",
		decision.CandidateGOMAXPROCS, decision.ObservedGOMAXPROCS, cleanupCount, trialCount,
	)
	assessment := coreResourceAssessment{
		ObservedAt:             time.Now().UTC(),
		State:                  "post_action_observation_unavailable",
		MemoryPressureState:    "unavailable",
		SwapActivityState:      "rate_unavailable",
		ReclaimableMemoryState: "unavailable",
		CPUState:               "unavailable",
		DiskState:              "unavailable",
		DiskIOPressureState:    "unavailable_normalized_pressure_metric",
		ExistingMediaGate:      "unknown",
		MetricsBefore:          coreResourceMetricValues(before),
		Hypothesis:             "A measured GOMAXPROCS candidate may reduce CPU demand while preserving RTP delivery and latency.",
		CandidateAction:        "configure GOMAXPROCS for an invocation-owned managed child",
		SelectedAction:         "configure-runtime-scheduler",
		Authorization:          authorizationEventID,
		ActualAction:           actionEvidence,
		Result:                 "post_action_observation_failed",
		CoreOverhead:           before.Observer,
		MediaPerformance:       "bounded loopback RTP only; browser decode and LiveKit capacity not measured",
		Rollback:               decision.RollbackStatus,
		Rationale:              "System-wide before/after attribution is observational; managed process footprint and exit verification do not prove an equal increase in available system memory.",
	}
	after, observeErr := observeCoreMachine(ctx, false)
	if observeErr == nil {
		addCoreResourceDeltas(&after, before)
		machineEvent, appendErr := appendCoreEvent(store, "machine_observation", operatorAlgorithmVersion, after)
		if appendErr != nil {
			observeErr = fmt.Errorf("persist post-action machine observation: %w", appendErr)
		} else {
			assessment = assessCoreResourceObservation(after, before, true)
			assessment.ObservationEventID = machineEvent.EventID
			assessment.Hypothesis = "A measured GOMAXPROCS candidate may reduce CPU demand while preserving RTP delivery and latency."
			assessment.CandidateAction = "configure GOMAXPROCS for an invocation-owned managed child"
			assessment.SelectedAction = "configure-runtime-scheduler"
			assessment.Authorization = authorizationEventID
			assessment.ActualAction = actionEvidence
			assessment.Result = decision.Status
			assessment.CoreOverhead = after.Observer
			assessment.MediaPerformance = "bounded loopback RTP only; browser decode and LiveKit capacity not measured"
			assessment.Rollback = decision.RollbackStatus
			assessment.Rationale = "System-wide before/after changes are observational and may be affected by concurrent workloads; managed process footprint and exit verification do not prove an equal increase in available system memory."
		}
	} else {
		assessment.Rationale = fmt.Sprintf(
			"post-action observation failed: %v; no system-wide resource improvement is claimed",
			observeErr,
		)
	}
	if _, err := appendCoreEvent(store, "resource_assessment", coreResourceAlgorithmVersion, assessment); err != nil {
		return errors.Join(observeErr, fmt.Errorf("persist operator resource outcome: %w", err))
	}
	decision.ResourceAssessment = &assessment
	if observeErr != nil {
		return fmt.Errorf("record post-action machine resources: %w", observeErr)
	}
	return nil
}

func operatorResourceGateAllows(assessment coreResourceAssessment) bool {
	return assessment.ExistingMediaGate == "meets_observed_existing_gates"
}

func operatorHistory(events []coreLedgerEvent) (int, *operatorDecision) {
	count := 0
	var latest *operatorDecision
	for _, event := range events {
		if event.EventType != "operator_cycle_result" {
			continue
		}
		count++
		var previous operatorDecision
		if json.Unmarshal(event.Payload, &previous) == nil {
			latest = &previous
		}
	}
	return count, latest
}

func reuseVerifiedOperatorConfiguration(
	prior *operatorDecision,
	currentGOMAXPROCS, logicalCPUs int,
	machineIdentity string,
	sourceHashes map[string]string,
	binaryHash string,
	derived int,
) (int, bool) {
	if prior == nil || prior.Status != "candidate_verified" ||
		prior.LogicalCPUs != logicalCPUs ||
		prior.MachineIdentity != machineIdentity ||
		prior.SourceSHA256["main.go"] != sourceHashes["main.go"] ||
		prior.SourceSHA256["internal/hamicore/core.go"] != sourceHashes["internal/hamicore/core.go"] ||
		prior.BinarySHA256 != binaryHash ||
		prior.CandidateGOMAXPROCS < 1 ||
		prior.CandidateGOMAXPROCS >= currentGOMAXPROCS {
		return derived, false
	}
	return prior.CandidateGOMAXPROCS, true
}

func appendOperatorTrial(store, eventType string, trial operatorRTPTrial) error {
	if _, err := appendCoreEvent(store, eventType, operatorAlgorithmVersion, trial); err != nil {
		return fmt.Errorf("persist %s: %w", eventType, err)
	}
	return nil
}

func persistOperatorDecision(store, outputDir string, decision operatorDecision, authorizationEventID string) error {
	decision.Claims = assessOperatorDecisionClaims(decision)
	name, err := operatorRandomID()
	if err != nil {
		return err
	}
	path := filepath.Join(outputDir, "cycle-"+time.Now().UTC().Format("20060102T150405Z")+"-"+name+".json")
	decision.ArtifactPath = filepath.ToSlash(path)
	event, err := appendCoreEvent(store, "operator_cycle_result", operatorAlgorithmVersion, decision)
	if err != nil {
		return fmt.Errorf("persist operator cycle result: %w", err)
	}
	artifact := struct {
		Decision             operatorDecision `json:"decision"`
		AuthorizationEventID string           `json:"authorization_event_id"`
		ResultEventID        string           `json:"result_event_id"`
		ArtifactPath         string           `json:"artifact_path"`
	}{
		Decision: decision, AuthorizationEventID: authorizationEventID,
		ResultEventID: event.EventID, ArtifactPath: decision.ArtifactPath,
	}
	data, err := json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return fmt.Errorf("encode operator result: %w", err)
	}
	data = append(data, '\n')
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write operator result: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write operator result: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close operator result: %w", err)
	}
	return writeCoreJSON(os.Stdout, artifact)
}

func operatorCapabilityInventory() []operatorCapability {
	return []operatorCapability{
		{ID: "inspect-machine", Status: "available", Scope: "read-only local OS and Go runtime interfaces", Preconditions: []string{"current process has OS access"}, Effects: []string{"records supported memory/paging, CPU/load, process RSS and interval CPU, Hami Core physical footprint, process ownership/ancestry, runtime, network, and storage readings"}, Reversible: true, FailureModes: []string{"platform-specific reading unavailable"}, Verification: []string{"reading provenance and status are persisted"}, Recovery: "No mutation; unavailable readings remain explicitly unavailable."},
		{ID: "build-managed-binary", Status: "available", Scope: "temporary directory created by this invocation", Preconditions: []string{"Go toolchain available", "repository source readable"}, Effects: []string{"creates an isolated executable"}, Reversible: true, FailureModes: []string{"build failure", "timeout"}, Verification: []string{"SHA-256 binary identity"}, Recovery: "Remove only the exact temporary directory owned by this invocation."},
		{ID: "start-stop-managed-media", Status: "available", Scope: "one owned process bound to 127.0.0.1 ephemeral TCP port", Preconditions: []string{"valid unexpired loopback authorization"}, Effects: []string{"starts or stops one isolated Hami-media process"}, Reversible: true, FailureModes: []string{"bind error", "readiness failure", "unexpected process exit"}, Verification: []string{"health endpoint, PID, exit status, and shutdown"}, Recovery: "Signal and wait for the exact child process; kill only that child after timeout."},
		{ID: "configure-runtime-scheduler", Status: "available", Scope: "GOMAXPROCS for the managed child only", Preconditions: []string{"candidate within observed logical CPU range"}, Effects: []string{"changes Go scheduler parallelism in the child process"}, Reversible: true, FailureModes: []string{"candidate harms delivery or latency"}, Verification: []string{"matched real RTP delivery, latency, CPU, queue and cleanup measurements"}, Recovery: "Restart the managed child with its recorded baseline GOMAXPROCS and verify packet delivery."},
		{ID: "allocate-release-resources", Status: "bounded", Scope: "temporary build/runtime directory owned by this invocation", Preconditions: []string{"available local storage"}, Effects: []string{"allocates one temporary binary and isolated runtime state"}, Reversible: true, FailureModes: []string{"disk or permission error"}, Verification: []string{"directory identity and successful service start"}, Recovery: "Remove only the exact invocation-owned temporary directory."},
		{ID: "adjust-media-queues", Status: "available", Scope: "one active subscriber on the explicitly authorized loopback managed process; limit cannot exceed its physical queue capacity", Preconditions: []string{"managed-control opt-in enabled", "admin bearer authorization", "active subscriber", "derived limit within the observed capacity"}, Effects: []string{"changes the active subscriber's soft RTP queue limit without reallocating its queue"}, Reversible: true, FailureModes: []string{"receiver-visible loss or p99 regression"}, Verification: []string{"receiver-side Pion packet counts, latency, per-subscriber queue counters, and read-back of the applied limit"}, Recovery: "Restore queue limit zero (the service default), clear the controlled writer delay, and remeasure the active managed service."},
		{ID: "configure-network-interfaces", Status: "not_available", Scope: "none", Preconditions: []string{"future platform adapter and separate explicit authorization"}, Effects: []string{"none"}, Reversible: false, FailureModes: []string{"routes, interfaces, firewall, and radio are not controlled"}, Verification: []string{"not supported by this operator"}, Recovery: "No action is attempted."},
		{ID: "store-retrieve-knowledge", Status: "available", Scope: "append-only hash-linked local ledger and unique evidence files", Preconditions: []string{"writable selected results directory"}, Effects: []string{"retains machine identity, decisions, measurements, and outcomes"}, Reversible: false, FailureModes: []string{"ledger integrity or storage error"}, Verification: []string{"core verify checks sequence and hash chain"}, Recovery: "Stop actions on ledger failure; preserve existing evidence."},
		{ID: "monitor-recover-managed-service", Status: "available", Scope: "owned child process only", Preconditions: []string{"active unexpired managed-process authorization"}, Effects: []string{"checks health and restarts the baseline configuration after a rejected candidate"}, Reversible: true, FailureModes: []string{"service fails readiness or exits unexpectedly"}, Verification: []string{"health, RTP, and exact child exit state"}, Recovery: "Stop the owned child; never signal unrelated processes."},
		{ID: "loopback-network-control", Status: "bounded", Scope: "ephemeral loopback TCP listener only", Preconditions: []string{"loopback authorization"}, Effects: []string{"local signaling and ICE media traffic"}, Reversible: true, FailureModes: []string{"local port unavailable"}, Verification: []string{"listener address is loopback and health responds"}, Recovery: "Stop the owned process; do not modify firewall, interfaces, routes, or radio settings."},
		{ID: "external-network-radio-gpu-firmware-control", Status: "not_available", Scope: "none", Preconditions: []string{"future explicit hardware adapter and authorization"}, Effects: []string{"none"}, Reversible: false, FailureModes: []string{"capability not implemented or hardware unavailable"}, Verification: []string{"not supported by this operator"}, Recovery: "No action is attempted."},
	}
}

func validateOperatorAuthorization(scope operatorAuthorization, now time.Time) error {
	if !scope.Loopback || scope.MaxServices != 1 || scope.Scope == "" {
		return errors.New("operator authorization must be restricted to one loopback service")
	}
	if scope.IssuedAt.IsZero() || scope.ExpiresAt.Before(scope.IssuedAt) ||
		now.Before(scope.IssuedAt.Add(-time.Second)) || !scope.ExpiresAt.After(now) ||
		scope.ExpiresAt.Sub(scope.IssuedAt) > operatorMaxScope {
		return errors.New("operator authorization is expired or exceeds the maximum scope lifetime")
	}
	allowed := map[string]bool{
		"build-managed-binary": true, "start-managed-process": true, "create-two-local-rooms": true,
		"mint-short-lived-local-session-tokens": true,
		"set-managed-subscriber-queue-limit":    true, "set-managed-subscriber-write-delay": true,
		"configure-runtime-scheduler": true, "send-bounded-Pion-RTP": true,
		"stop-owned-process": true, "remove-owned-temporary-runtime": true,
	}
	if len(scope.Actions) == 0 {
		return errors.New("operator authorization has no actions")
	}
	for _, action := range scope.Actions {
		if !allowed[action] {
			return fmt.Errorf("operator authorization includes unsupported action %q", action)
		}
	}
	return nil
}

func assessOperatorDecisionClaims(decision operatorDecision) coreDiscoveryClaimAssessment {
	rollbackStatus := decision.RollbackStatus
	if rollbackStatus == "" {
		rollbackStatus = "not_run"
	}
	assessment := coreDiscoveryClaimAssessment{
		Status: "insufficient_evidence", EffectContract: "Deliver every authorized loopback RTP packet with zero queue drops, verified room isolation, and p99 latency within the configured hard limit.",
		EffectGuarantees: []string{
			"all sent RTP packets are received",
			"zero queue drops",
			"two-room isolation verified",
			"p99 latency remains within the configured hard limit",
			"managed process cleanup verified",
		},
		BestMeasuredStatus: "not_assessed", ParetoStatus: "not_assessed",
		SearchSpaceStatus: "not_exhausted", GlobalMinimumStatus: "not_claimable",
		RollbackStatus: rollbackStatus,
		MeasurementBoundary: &coreMeasurementBoundary{
			Included: []string{
				"managed Hami-media child process CPU and heap-allocation counters",
				"RTP delivery, queue-drop, and publisher-to-viewer latency outcomes in the loopback trial",
			},
			Excluded: []string{
				"client-side computation and memory",
				"network bytes, airtime, and external network-path costs",
				"device energy, decoded media quality, kernel, and hardware costs",
			},
		},
		MeasurementMethods: map[string]string{
			"process_cpu_seconds": "median across repeated managed-process trials; uncertainty is median absolute deviation",
			"heap_alloc_bytes":    "median across repeated managed-process trials; uncertainty is median absolute deviation",
			"media_p99_ns":        "median of per-trial publisher-to-viewer p99; uncertainty is median absolute deviation",
		},
		Limitations: []string{
			"Claims are limited to the listed loopback process boundary; excluded work prevents total-system efficiency claims.",
			"The operator derives and tests a bounded candidate; it does not enumerate the relevant mechanism space.",
			"Global minimum is not inferred from observed trials and is blocked without a verified proof over the mechanism space.",
		},
	}
	if len(decision.Baseline) < 2 || len(decision.Candidate) < 2 ||
		!operatorTrialGroupMeasured(decision.Baseline) ||
		!operatorTrialGroupMeasured(decision.Candidate) {
		assessment.Limitations = append(assessment.Limitations,
			"At least two healthy matched baseline and candidate trials are required before comparative claims are assessed.")
		return assessment
	}
	assessment.Status = "assessed_within_declared_boundary"
	assessment.BestMeasuredStatus = "assessed_by_metric_within_declared_boundary"
	assessment.ParetoStatus = "assessed_with_uncertainty_within_declared_boundary"
	assessment.Profiles = []coreProfileClaimAssessment{
		operatorProfileClaimAssessment(decision.Baseline, decision.Candidate),
	}
	return assessment
}

func operatorTrialGroupHealthy(trials []operatorRTPTrial) bool {
	for _, trial := range trials {
		if !operatorTrialHealthy(trial) {
			return false
		}
	}
	return true
}

func operatorTrialGroupMeasured(trials []operatorRTPTrial) bool {
	if !operatorTrialGroupHealthy(trials) {
		return false
	}
	for _, trial := range trials {
		if trial.Elapsed <= 0 || trial.ProcessCPU <= 0 ||
			math.IsNaN(trial.ProcessCPU) || math.IsInf(trial.ProcessCPU, 0) {
			return false
		}
	}
	return true
}

func operatorProfileClaimAssessment(
	baseline, candidate []operatorRTPTrial,
) coreProfileClaimAssessment {
	metricSamples := func(trials []operatorRTPTrial) map[string][]float64 {
		values := map[string][]float64{
			"process_cpu_seconds": {}, "heap_alloc_bytes": {}, "media_p99_ns": {},
		}
		for _, trial := range trials {
			values["process_cpu_seconds"] = append(values["process_cpu_seconds"], trial.ProcessCPU)
			values["heap_alloc_bytes"] = append(values["heap_alloc_bytes"], float64(trial.HeapAllocBytes))
			values["media_p99_ns"] = append(values["media_p99_ns"], float64(trial.MediaP99))
		}
		return values
	}
	baseSamples, candidateSamples := metricSamples(baseline), metricSamples(candidate)
	methods := map[string]string{
		"process_cpu_seconds": "median managed-process CPU seconds over repeated trials",
		"heap_alloc_bytes":    "median managed-process heap allocations over repeated trials",
		"media_p99_ns":        "median per-trial publisher-to-viewer p99 over repeated trials",
	}
	units := map[string]string{
		"process_cpu_seconds": "s", "heap_alloc_bytes": "bytes", "media_p99_ns": "ns",
	}
	result := coreProfileClaimAssessment{
		Profile:              "managed-loopback-trial",
		BestMeasuredByMetric: make(map[string][]string),
		CostVectors: map[string][]coreClaimCostMeasurement{
			"baseline": {}, "candidate": {},
		},
	}
	for _, metric := range []string{"process_cpu_seconds", "heap_alloc_bytes", "media_p99_ns"} {
		baseMedian := coreMedianFloat(baseSamples[metric])
		candidateMedian := coreMedianFloat(candidateSamples[metric])
		dimension := "memory"
		if metric == "process_cpu_seconds" {
			dimension = "computation"
		} else if metric == "media_p99_ns" {
			dimension = "outcome"
		}
		result.BestMeasuredByMetric[metric] = []string{"baseline"}
		if candidateMedian < baseMedian {
			result.BestMeasuredByMetric[metric] = []string{"candidate"}
		} else if candidateMedian == baseMedian {
			result.BestMeasuredByMetric[metric] = []string{"baseline", "candidate"}
		}
		result.CostVectors["baseline"] = append(result.CostVectors["baseline"], coreClaimCostMeasurement{
			Dimension: dimension, Metric: metric, Unit: units[metric],
			Direction: "minimize", Value: baseMedian,
			Uncertainty: coreMedianAbsoluteDeviation(baseSamples[metric], baseMedian),
			Method:      methods[metric],
		})
		result.CostVectors["candidate"] = append(result.CostVectors["candidate"], coreClaimCostMeasurement{
			Dimension: dimension, Metric: metric, Unit: units[metric],
			Direction: "minimize", Value: candidateMedian,
			Uncertainty: coreMedianAbsoluteDeviation(candidateSamples[metric], candidateMedian),
			Method:      methods[metric],
		})
	}
	if !coreCostVectorRobustlyDominates(result.CostVectors["candidate"], result.CostVectors["baseline"]) {
		result.ParetoEfficientCandidates = append(result.ParetoEfficientCandidates, "baseline")
	}
	if !coreCostVectorRobustlyDominates(result.CostVectors["baseline"], result.CostVectors["candidate"]) {
		result.ParetoEfficientCandidates = append(result.ParetoEfficientCandidates, "candidate")
	}
	return result
}

func deriveOperatorGOMAXPROCS(current, logicalCPUs int, baseline []operatorRTPTrial) int {
	if current < 1 || logicalCPUs < 1 {
		return 0
	}
	if len(baseline) < 2 {
		return current
	}
	coreDemand := make([]float64, 0, len(baseline))
	for _, trial := range baseline {
		if !operatorTrialHealthy(trial) || trial.Elapsed <= 0 || trial.ProcessCPU <= 0 {
			return current
		}
		demand := trial.ProcessCPU / (float64(trial.Elapsed) / float64(time.Second))
		if demand <= 0 || demand > float64(logicalCPUs) {
			return current
		}
		coreDemand = append(coreDemand, demand)
	}
	sort.Float64s(coreDemand)
	medianDemand := coreDemand[len(coreDemand)/2]
	candidate := int(medianDemand)
	if float64(candidate) < medianDemand {
		candidate++
	}
	if candidate < 1 {
		candidate = 1
	}
	if candidate >= current {
		return current
	}
	return candidate
}

func operatorShouldSkipRejectedSchedulerAction(
	prior *operatorDecision,
	machineIdentity string,
	sourceHashes map[string]string,
	binaryHash string,
	currentGOMAXPROCS, candidateGOMAXPROCS int,
	baseline []operatorRTPTrial,
) bool {
	if prior == nil || prior.Status != "rejected_and_rolled_back" ||
		prior.MachineIdentity != machineIdentity ||
		prior.BinarySHA256 != binaryHash ||
		prior.ObservedGOMAXPROCS != currentGOMAXPROCS ||
		prior.CandidateGOMAXPROCS != candidateGOMAXPROCS ||
		len(prior.Baseline) == 0 || len(baseline) == 0 ||
		prior.SourceSHA256["main.go"] != sourceHashes["main.go"] ||
		prior.SourceSHA256["internal/hamicore/core.go"] != sourceHashes["internal/hamicore/core.go"] ||
		prior.Baseline[0].SlowConsumerDelayMS != baseline[0].SlowConsumerDelayMS {
		return false
	}
	priorCPU, currentCPU := operatorMedianCPU(prior.Baseline), operatorMedianCPU(baseline)
	if priorCPU <= 0 || currentCPU <= 0 {
		return false
	}
	delta := priorCPU - currentCPU
	if delta < 0 {
		delta = -delta
	}
	return delta/priorCPU <= 0.1
}

func deriveOperatorQueueLimit(capacity int, observedP99, latencyLimit int64) int {
	if capacity < 2 || observedP99 <= latencyLimit || latencyLimit <= 0 {
		return 0
	}
	limit := int(int64(capacity) * latencyLimit / observedP99)
	if limit < 1 {
		limit = 1
	}
	if limit >= capacity {
		limit = capacity - 1
	}
	return limit
}

func operatorShouldSkipRejectedQueueAction(
	prior *operatorDecision,
	machineIdentity string,
	sourceHashes map[string]string,
	binaryHash string,
	queueLimit, slowConsumerDelayMS, queueCapacity int,
	observedP99 int64,
) bool {
	if prior == nil || prior.Status != "rejected_and_rolled_back" ||
		prior.MachineIdentity != machineIdentity ||
		prior.BinarySHA256 != binaryHash ||
		prior.CandidateQueueLimit != queueLimit ||
		len(prior.Baseline) == 0 ||
		operatorMedianQueueCapacity(prior.Baseline) != queueCapacity ||
		prior.Baseline[0].SlowConsumerDelayMS != slowConsumerDelayMS {
		return false
	}
	for path, hash := range sourceHashes {
		if prior.SourceSHA256[path] != hash {
			return false
		}
	}
	previousP99 := operatorMedianLatency(prior.Baseline)
	if previousP99 <= 0 || observedP99 <= 0 {
		return false
	}
	difference := observedP99 - previousP99
	if difference < 0 {
		difference = -difference
	}
	return difference <= previousP99/10
}

func operatorMedianQueueCapacity(trials []operatorRTPTrial) int {
	values := make([]int, 0, len(trials))
	for _, trial := range trials {
		if trial.QueueCapacity > 0 {
			values = append(values, trial.QueueCapacity)
		}
	}
	sort.Ints(values)
	if len(values) == 0 {
		return 0
	}
	return values[len(values)/2]
}

func operatorSourceHashes(repoRoot string) (map[string]string, error) {
	hashes := make(map[string]string)
	for _, path := range []string{"main.go", "go.mod", "go.sum", "serve.go", "room_runtime.go", "internal/hamicore/core.go", "internal/hamicore/operator.go"} {
		hash, err := coreFileSHA256(filepath.Join(repoRoot, path))
		if err != nil {
			return nil, fmt.Errorf("hash managed source %s: %w", path, err)
		}
		hashes[path] = hash
	}
	return hashes, nil
}

func buildManagedMediaBinary(repoRoot string) (string, string, error) {
	buildDir, err := os.MkdirTemp("", "hami-core-managed-build-*")
	if err != nil {
		return "", "", fmt.Errorf("create managed build directory: %w", err)
	}
	binary := filepath.Join(buildDir, "hami-media")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	goPath, err := exec.LookPath("go")
	if err != nil {
		_ = os.RemoveAll(buildDir)
		return "", "", fmt.Errorf("find Go toolchain: %w", err)
	}
	command := exec.CommandContext(ctx, goPath, "build", "-mod=readonly", "-o", binary, ".")
	command.Dir = repoRoot
	command.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	if output, err := command.CombinedOutput(); err != nil {
		_ = os.RemoveAll(buildDir)
		return "", "", fmt.Errorf("build managed Hami-media binary: %w: %s", err, strings.TrimSpace(string(output)))
	}
	hash, err := coreFileSHA256(binary)
	if err != nil {
		_ = os.RemoveAll(buildDir)
		return "", "", fmt.Errorf("hash managed Hami-media binary: %w", err)
	}
	return binary, hash, nil
}

func runManagedMediaTrial(repoRoot, binary, binaryHash, sourceHash string, gomaxprocs, queueLimit, slowConsumerDelayMS, trial int, duration time.Duration, authorization operatorAuthorization) (operatorRTPTrial, error) {
	return runManagedMediaTrialWithSource(
		repoRoot, binary, binaryHash, sourceHash, gomaxprocs, queueLimit,
		slowConsumerDelayMS, trial, duration, authorization,
		operatorRTPSourceDeltaOnly, nil,
	)
}

func runManagedMediaTrialWithSource(
	repoRoot, binary, binaryHash, sourceHash string,
	gomaxprocs, queueLimit, slowConsumerDelayMS, trial int,
	duration time.Duration,
	authorization operatorAuthorization,
	sourceMode operatorRTPSourceMode,
	observer operatorRTPPacketObserver,
) (operatorRTPTrial, error) {
	frameSource := func(roomIndex, frameIndex int, now time.Time) ([]*rtp.Packet, error) {
		packet, err := operatorSyntheticRTPPacket(sourceMode, now, uint16(frameIndex+1), roomIndex)
		if err != nil {
			return nil, err
		}
		return []*rtp.Packet{packet}, nil
	}
	return runManagedMediaTrialWithRTPSource(
		repoRoot, binary, binaryHash, sourceHash,
		gomaxprocs, queueLimit, slowConsumerDelayMS, trial,
		duration, authorization, sourceMode, operatorPacketsPerRoom,
		20*time.Millisecond, frameSource, observer,
	)
}

func runManagedMediaTrialWithRTPSource(
	repoRoot, binary, binaryHash, sourceHash string,
	gomaxprocs, queueLimit, slowConsumerDelayMS, trial int,
	duration time.Duration,
	authorization operatorAuthorization,
	sourceMode operatorRTPSourceMode,
	frameCount int,
	frameInterval time.Duration,
	frameSource operatorRTPFrameSource,
	observer operatorRTPPacketObserver,
) (operatorRTPTrial, error) {
	result := operatorRTPTrial{
		Trial: trial, GOMAXPROCS: gomaxprocs, StartedAt: time.Now().UTC(),
		SourceSHA256: sourceHash, BinarySHA256: binaryHash, Rooms: operatorRooms,
		QueueLimit: queueLimit, SlowConsumerDelayMS: slowConsumerDelayMS,
		RTPSourceMode: sourceMode,
		Publishers:    operatorRooms, Viewers: operatorRooms, FrameDecode: "not_measured: RTP forwarding path does not decode video",
	}
	if err := validateOperatorAuthorization(authorization, time.Now()); err != nil {
		result.Failure = err.Error()
		return result, err
	}
	service, err := startManagedMedia(binary, binaryHash, gomaxprocs, authorization)
	if err != nil {
		result.Failure = err.Error()
		return result, err
	}
	result.ServicePID = service.command.Process.Pid
	result.ServiceStartedAt = service.startedAt
	result.ServiceExecutable = service.binary
	result.ServiceListener = strings.TrimPrefix(service.baseURL, "http://")
	started := time.Now()
	defer func() {
		if !service.exited() {
			_ = service.stop()
		}
		result.Elapsed = time.Since(started).Nanoseconds()
	}()
	stats, packets, latencies, sent, connected, cleanupErr := runManagedPionTrafficWithRTPSource(
		service, duration, queueLimit, slowConsumerDelayMS, sourceMode, frameCount,
		frameInterval, frameSource, observer,
	)
	result.RTPPacketsSent = sent
	result.RTPIngressPackets = stats.RTPIngressPackets
	result.RTPPacketsRead = packets
	result.RTPUniquePacketsRead = stats.RTPUniquePacketsRead
	result.ForwardedPackets = stats.RTPForwardedPackets
	result.IntentionalShedPackets = stats.RTPIntentionalShed
	result.QueueDrops = stats.RTPQueueDrops
	result.QueueDepth = stats.RTPQueueDepth
	result.QueueLimit = stats.QueueLimit
	result.QueueCapacity = stats.QueueCapacity
	result.SlowConsumerQueueDrops = stats.SlowConsumerDrops
	result.SlowConsumerEnqueued = stats.SlowConsumerEnqueued
	result.SlowConsumerDequeued = stats.SlowConsumerDequeued
	result.SlowConsumerTrackSourceRead = stats.SlowConsumerTrackSourceRead
	result.SlowConsumerWrites = stats.SlowConsumerWrites
	result.SlowConsumerWriteErrors = stats.SlowConsumerErrors
	result.SlowConsumerActive = stats.SlowConsumerActive
	result.SubscriberResults = stats.SubscriberResults
	result.HeapAllocBytes = stats.ProcessHeapAlloc
	result.Goroutines = stats.ProcessGoroutines
	result.TopologyVerified = stats.ActiveRooms == operatorRooms && stats.Publishers == operatorRooms &&
		stats.Subscribers == operatorRooms && stats.Tracks == operatorRooms && stats.Subscriptions == operatorRooms
	result.RoomIsolationVerified = operatorRoomsExist(stats)
	result.ForwardWriteMean = int64(stats.RTPForwardWriteMean)
	result.QueueWaitMean = int64(stats.RTPQueueWaitMean)
	result.Connected = connected
	result.MediaP50 = operatorPercentile(latencies, 0.50)
	result.MediaP95 = operatorPercentile(latencies, 0.95)
	result.MediaP99 = operatorPercentile(latencies, 0.99)
	if rssKB, readErr := readManagedProcessPS(service.command.Process.Pid, "rss"); readErr != nil {
		result.ServiceRSSStatus = "unavailable: " + readErr.Error()
	} else {
		result.ServiceRSSBytes = uint64(rssKB) * 1024
		result.ServiceRSSStatus = "available"
	}
	footprintCtx, footprintCancel := context.WithTimeout(context.Background(), 2*time.Second)
	footprint, footprintErr := readCoreProcessPhysicalFootprint(footprintCtx, service.command.Process.Pid)
	footprintCancel()
	if footprintErr != nil {
		result.ServicePhysicalFootprintStatus = "unavailable: " + footprintErr.Error()
	} else {
		result.ServicePhysicalFootprintBytes = footprint
		result.ServicePhysicalFootprintStatus = "available"
		switch runtime.GOOS {
		case "darwin":
			result.ServicePhysicalFootprintSource = "macOS phys_footprint"
		case "linux":
			result.ServicePhysicalFootprintSource = "procfs PSS"
		default:
			result.ServicePhysicalFootprintSource = "platform process footprint adapter"
		}
	}
	if nice, readErr := readManagedProcessPS(service.command.Process.Pid, "ni"); readErr != nil {
		result.ServiceNiceStatus = "unavailable: " + readErr.Error()
	} else {
		result.ServiceNice = int(nice)
		result.ServiceNiceStatus = "available"
	}
	stopErr := service.stop()
	if service.exited() && service.command.ProcessState != nil {
		result.ProcessCPU = service.command.ProcessState.UserTime().Seconds() + service.command.ProcessState.SystemTime().Seconds()
	}
	if result.RTPPacketsRead > 0 {
		result.ProcessCPUPerPacket = result.ProcessCPU / float64(result.RTPPacketsRead)
	}
	result.CleanupVerified = cleanupErr == nil && stopErr == nil &&
		service.exited() && service.command.ProcessState != nil && service.command.ProcessState.Exited()
	result.Elapsed = time.Since(started).Nanoseconds()
	if cleanupErr != nil {
		result.Failure = cleanupErr.Error()
		return result, cleanupErr
	}
	if stopErr != nil {
		result.Failure = stopErr.Error()
		return result, stopErr
	}
	if !operatorTrialHealthy(result) {
		result.Failure = "managed RTP trial failed delivery, queue, latency, or cleanup safety gates"
	}
	_ = repoRoot
	return result, nil
}

func startManagedMedia(binary, binaryHash string, gomaxprocs int, authorization operatorAuthorization) (*managedMediaService, error) {
	if err := validateOperatorAuthorization(authorization, time.Now()); err != nil {
		return nil, err
	}
	binaryPath, err := filepath.Abs(binary)
	if err != nil {
		return nil, fmt.Errorf("resolve managed Hami-media executable: %w", err)
	}
	binaryPath, err = filepath.EvalSymlinks(binaryPath)
	if err != nil {
		return nil, fmt.Errorf("resolve managed Hami-media executable identity: %w", err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("reserve loopback port: %w", err)
	}
	address := probe.Addr().String()
	if err := probe.Close(); err != nil {
		return nil, fmt.Errorf("release ephemeral loopback port: %w", err)
	}
	credential, err := operatorRandomID()
	if err != nil {
		return nil, err
	}
	adminKey := "hami-operator-admin-" + credential
	hmacKey := "hami-operator-hmac-" + credential
	logFile, err := os.CreateTemp("", "hami-core-managed-service-*.log")
	if err != nil {
		return nil, fmt.Errorf("create managed service log: %w", err)
	}
	command := exec.Command(binaryPath, "-mode", "serve", "-serve-listen", address,
		"-max-rooms", "4", "-max-publishers", "4", "-max-subscribers", "8",
		"-max-room-publishers", "2", "-max-room-subscribers", "4")
	command.Env = append(os.Environ(),
		"HAMI_ADMIN_KEY="+adminKey,
		"HAMI_ENABLE_MANAGED_OPERATOR_CONTROLS=1",
		"HAMI_SFU_HMAC_KEY="+hmacKey,
		"HAMI_SFU_HMAC_KEY_FILE=",
		"HAMI_SFU_ROOM=operator-main",
		"HAMI_SFU_TURN_REST_SECRET=",
		"HAMI_SFU_TURN_REST_SECRET_FILE=",
		"GOMAXPROCS="+strconv.Itoa(gomaxprocs))
	command.Stdout = logFile
	command.Stderr = logFile
	if err := command.Start(); err != nil {
		_ = logFile.Close()
		_ = os.Remove(logFile.Name())
		return nil, fmt.Errorf("start managed Hami-media child: %w", err)
	}
	service := &managedMediaService{
		command: command, baseURL: "http://" + address, adminKey: adminKey,
		hmacKey: hmacKey, binary: binaryPath, binaryHash: binaryHash, log: logFile,
		done: make(chan struct{}),
	}
	go func() {
		err := command.Wait()
		service.waitMu.Lock()
		service.waitErr = err
		service.waitMu.Unlock()
		close(service.done)
	}()
	identityCtx, identityCancel := context.WithTimeout(context.Background(), 2*time.Second)
	identity, identityErr := readManagedProcessIdentity(identityCtx, command.Process.Pid)
	identityCancel()
	if identityErr != nil {
		return nil, errors.Join(
			fmt.Errorf("capture managed Hami-media launch identity: %w", identityErr),
			service.stopNewlyLaunchedChild(),
		)
	}
	service.identity = identity
	service.startedAt = identity.StartedAt
	if identity.ParentPID != os.Getpid() || !managedProcessExecutableMatches(identity.Executable, service.binary) {
		return nil, errors.Join(
			errors.New("managed Hami-media launch identity does not match the direct child and executable"),
			service.stopNewlyLaunchedChild(),
		)
	}
	actualHash, hashErr := hashManagedExecutable(identity.Executable)
	if hashErr != nil || actualHash != binaryHash {
		if hashErr == nil {
			hashErr = errors.New("managed Hami-media executable hash changed after launch")
		}
		return nil, errors.Join(
			fmt.Errorf("verify managed Hami-media executable identity: %w", hashErr),
			service.stopNewlyLaunchedChild(),
		)
	}
	if err := service.waitReady(20 * time.Second); err != nil {
		return nil, errors.Join(err, service.stop())
	}
	return service, nil
}

func readManagedProcessIdentity(ctx context.Context, pid int) (managedProcessIdentity, error) {
	if pid <= 0 {
		return managedProcessIdentity{}, errors.New("managed process PID is invalid")
	}
	psPath, err := exec.LookPath("ps")
	if err != nil {
		return managedProcessIdentity{}, fmt.Errorf("find ps for managed-process identity: %w", err)
	}
	command := exec.CommandContext(
		ctx, psPath, "-p", strconv.Itoa(pid), "-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "comm=",
	)
	output, err := command.Output()
	if err != nil {
		return managedProcessIdentity{}, fmt.Errorf("read process identity for PID %d: %w", pid, err)
	}
	fields := strings.Fields(string(output))
	if len(fields) < 8 {
		return managedProcessIdentity{}, fmt.Errorf("process identity for PID %d has %d fields", pid, len(fields))
	}
	actualPID, err := strconv.Atoi(fields[0])
	if err != nil {
		return managedProcessIdentity{}, fmt.Errorf("parse managed process PID %q: %w", fields[0], err)
	}
	parentPID, err := strconv.Atoi(fields[1])
	if err != nil {
		return managedProcessIdentity{}, fmt.Errorf("parse managed process parent PID %q: %w", fields[1], err)
	}
	startedAt, err := parseCoreDarwinProcessStartTime(strings.Join(fields[2:7], " "))
	if err != nil {
		return managedProcessIdentity{}, fmt.Errorf("parse managed process start time: %w", err)
	}
	executable, err := readManagedProcessExecutable(pid, strings.Join(fields[7:], " "))
	if err != nil {
		return managedProcessIdentity{}, fmt.Errorf("read executable for managed process PID %d: %w", pid, err)
	}
	if executable == "" {
		return managedProcessIdentity{}, errors.New("process identity omitted its executable")
	}
	return managedProcessIdentity{
		PID: actualPID, ParentPID: parentPID, StartedAt: startedAt.UTC(), Executable: executable,
	}, nil
}

func managedProcessExecutableMatches(actual, expected string) bool {
	resolve := func(path string) (string, bool) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", false
		}
		resolved, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return "", false
		}
		return filepath.Clean(resolved), true
	}
	actualPath, actualOK := resolve(actual)
	expectedPath, expectedOK := resolve(expected)
	return actualOK && expectedOK && actualPath == expectedPath
}

func managedProcessIdentityMatches(expected, actual managedProcessIdentity) bool {
	return expected.PID == actual.PID &&
		expected.ParentPID == actual.ParentPID &&
		expected.StartedAt.Equal(actual.StartedAt) &&
		managedProcessExecutableMatches(actual.Executable, expected.Executable)
}

func hashManagedExecutable(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read managed executable %s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (service *managedMediaService) verifyOwnedChild() error {
	if service.command == nil || service.command.Process == nil || service.exited() {
		return errors.New("managed Hami-media child is no longer running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	actual, err := readManagedProcessIdentity(ctx, service.command.Process.Pid)
	if err != nil {
		return err
	}
	if !managedProcessIdentityMatches(service.identity, actual) ||
		actual.ParentPID != os.Getpid() ||
		!managedProcessExecutableMatches(actual.Executable, service.binary) {
		return errors.New("managed Hami-media process identity no longer matches its launch metadata")
	}
	hash, err := hashManagedExecutable(actual.Executable)
	if err != nil {
		return err
	}
	if hash != service.binaryHash {
		return errors.New("managed Hami-media executable hash no longer matches its launch metadata")
	}
	return nil
}

func (service *managedMediaService) exited() bool {
	if service == nil || service.done == nil {
		return false
	}
	select {
	case <-service.done:
		return true
	default:
		return false
	}
}

func readManagedProcessPS(pid int, field string) (int64, error) {
	if pid <= 0 {
		return 0, errors.New("managed process PID is invalid")
	}
	if field != "rss" && field != "ni" {
		return 0, fmt.Errorf("unsupported ps field %q", field)
	}
	psPath, err := exec.LookPath("ps")
	if err != nil {
		return 0, fmt.Errorf("find ps: %w", err)
	}
	command := exec.Command(psPath, "-o", field+"=", "-p", strconv.Itoa(pid))
	output, err := command.Output()
	if err != nil {
		return 0, fmt.Errorf("read managed process %s: %w", field, err)
	}
	value := strings.TrimSpace(string(output))
	if value == "" {
		return 0, fmt.Errorf("ps returned no managed process %s value", field)
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse managed process %s %q: %w", field, value, err)
	}
	if parsed < 0 {
		return 0, fmt.Errorf("managed process %s cannot be negative", field)
	}
	return parsed, nil
}

func (service *managedMediaService) waitReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: time.Second}
	for time.Now().Before(deadline) {
		select {
		case <-service.done:
			service.waitMu.Lock()
			err := service.waitErr
			service.waitMu.Unlock()
			return fmt.Errorf("managed Hami-media exited before readiness: %w: %s", err, service.readLog())
		default:
		}
		response, err := client.Get(service.baseURL + "/health")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("managed Hami-media did not become ready at %s: %s", service.baseURL, service.readLog())
}

func (service *managedMediaService) readLog() string {
	if service.log == nil {
		return ""
	}
	data, err := os.ReadFile(service.log.Name())
	if err != nil {
		return fmt.Sprintf("read service log: %v", err)
	}
	const maxLogBytes = 16 << 10
	if len(data) > maxLogBytes {
		data = data[len(data)-maxLogBytes:]
	}
	return strings.TrimSpace(string(data))
}

func (service *managedMediaService) stop() error {
	if service == nil {
		return nil
	}
	service.stopOnce.Do(func() {
		service.stopErr = service.stopOwnedChild()
	})
	return service.stopErr
}

func (service *managedMediaService) stopNewlyLaunchedChild() error {
	if service.command == nil || service.command.Process == nil {
		return nil
	}
	var resultErr error
	if !service.exited() {
		if err := service.command.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
			resultErr = errors.Join(resultErr, fmt.Errorf("signal newly launched managed child: %w", err))
		}
		select {
		case <-service.done:
		case <-time.After(5 * time.Second):
			if err := service.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				resultErr = errors.Join(resultErr, fmt.Errorf("terminate newly launched managed child: %w", err))
			} else {
				select {
				case <-service.done:
				case <-time.After(5 * time.Second):
					resultErr = errors.Join(resultErr, errors.New("newly launched managed child did not exit after termination"))
				}
			}
		}
	}
	return errors.Join(resultErr, service.finalize())
}

func (service *managedMediaService) stopOwnedChild() error {
	if service.command == nil || service.command.Process == nil {
		return nil
	}
	if service.operationActive.Load() {
		return errors.New("refusing to stop managed Hami-media while its operation is active")
	}
	select {
	case <-service.done:
		return service.finalize()
	default:
	}
	if err := service.verifyOwnedChild(); err != nil {
		select {
		case <-service.done:
			return service.finalize()
		default:
			return fmt.Errorf("refusing to signal unverified managed Hami-media child: %w", err)
		}
	}
	signalErr := service.command.Process.Signal(os.Interrupt)
	if signalErr != nil && !errors.Is(signalErr, os.ErrProcessDone) {
		return fmt.Errorf("signal verified managed Hami-media child: %w", signalErr)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-service.done:
		return errors.Join(service.finalize(), signalErr)
	case <-timer.C:
		if service.operationActive.Load() {
			return errors.New("refusing to escalate while managed Hami-media operation is active")
		}
		select {
		case <-service.done:
			return errors.Join(service.finalize(), signalErr)
		default:
		}
		if err := service.verifyOwnedChild(); err != nil {
			return fmt.Errorf("refusing termination escalation for unverified managed Hami-media child: %w", err)
		}
		if err := service.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("kill owned managed service after graceful timeout: %w", err)
		}
		select {
		case <-service.done:
			return errors.Join(service.finalize(), signalErr)
		case <-time.After(5 * time.Second):
			return errors.New("managed Hami-media did not exit after verified termination escalation")
		}
	}
}

func (service *managedMediaService) finalize() error {
	service.waitMu.Lock()
	waitErr := service.waitErr
	service.waitMu.Unlock()
	var exitErr *exec.ExitError
	if waitErr != nil && (!errors.As(waitErr, &exitErr) || exitErr.ExitCode() != 0 && exitErr.ExitCode() != -1) {
		waitErr = fmt.Errorf("managed service exited unexpectedly: %w", waitErr)
	} else {
		waitErr = nil
	}
	var closeErr, removeErr error
	if service.log != nil {
		closeErr = service.log.Close()
		removeErr = os.Remove(service.log.Name())
	}
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(waitErr, closeErr, removeErr)
}

func runManagedPionTraffic(
	service *managedMediaService,
	duration time.Duration,
	queueLimit, slowConsumerDelayMS int,
) (stats operatorMediaStats, received uint64, latencies []int64, sentPackets uint64, connected bool, returnErr error) {
	return runManagedPionTrafficWithSource(
		service, duration, queueLimit, slowConsumerDelayMS,
		operatorRTPSourceDeltaOnly, nil,
	)
}

func runManagedPionTrafficWithSource(
	service *managedMediaService,
	duration time.Duration,
	queueLimit, slowConsumerDelayMS int,
	sourceMode operatorRTPSourceMode,
	observer operatorRTPPacketObserver,
) (stats operatorMediaStats, received uint64, latencies []int64, sentPackets uint64, connected bool, returnErr error) {
	frameSource := func(roomIndex, frameIndex int, now time.Time) ([]*rtp.Packet, error) {
		packet, err := operatorSyntheticRTPPacket(sourceMode, now, uint16(frameIndex+1), roomIndex)
		if err != nil {
			return nil, err
		}
		return []*rtp.Packet{packet}, nil
	}
	return runManagedPionTrafficWithRTPSource(
		service, duration, queueLimit, slowConsumerDelayMS, sourceMode,
		operatorPacketsPerRoom, 20*time.Millisecond, frameSource, observer,
	)
}

func runManagedPionTrafficWithRTPSource(
	service *managedMediaService,
	duration time.Duration,
	queueLimit, slowConsumerDelayMS int,
	sourceMode operatorRTPSourceMode,
	frameCount int,
	frameInterval time.Duration,
	frameSource operatorRTPFrameSource,
	observer operatorRTPPacketObserver,
) (stats operatorMediaStats, received uint64, latencies []int64, sentPackets uint64, connected bool, returnErr error) {
	if service == nil {
		return stats, 0, nil, 0, false, errors.New("managed Hami-media service is unavailable")
	}
	if frameCount <= 0 || frameInterval <= 0 || frameSource == nil {
		return stats, 0, nil, 0, false, errors.New("managed RTP source requires a positive frame count and interval")
	}
	if !service.operationActive.CompareAndSwap(false, true) {
		return stats, 0, nil, 0, false, errors.New("managed Hami-media already has an active operation")
	}
	defer service.operationActive.Store(false)
	client := &http.Client{Timeout: 8 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), duration+30*time.Second)
	defer cancel()
	rooms := make([]operatorRoomPeers, 0, operatorRooms)
	var cleanupOnce sync.Once
	var cleanupErr error
	cleanup := func() error {
		cleanupOnce.Do(func() {
			var failures []error
			for _, room := range rooms {
				if room.viewer != nil && room.viewer.peer != nil {
					_ = room.viewer.peer.Close()
				}
				if room.publisher != nil && room.publisher.peer != nil {
					_ = room.publisher.peer.Close()
				}
				if room.viewToken != "" {
					_, _, err := operatorPost(ctx, client, service.baseURL+"/viewer/leave", "", map[string]string{
						"room_id": room.room, "viewer_id": room.viewerID, "subscriber_id": room.viewerID + "-video-0", "token": room.viewToken,
					}, "")
					if err != nil {
						failures = append(failures, err)
					}
				}
				if room.pubToken != "" {
					_, _, err := operatorPost(ctx, client, service.baseURL+"/publisher/leave", "", map[string]string{
						"room_id": room.room, "publisher_id": room.publisherID, "token": room.pubToken,
					}, "")
					if err != nil {
						failures = append(failures, err)
					}
				}
			}
			cleanupErr = errors.Join(failures...)
		})
		return cleanupErr
	}
	defer func() {
		if err := cleanup(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("clean up managed Pion room peers: %w", err))
		}
	}()

	roomNames := []string{"operator-main", "operator-room-2"}
	for index, roomName := range roomNames {
		if index > 0 {
			status, body, err := operatorPost(ctx, client, service.baseURL+"/admin/rooms", service.adminKey,
				map[string]string{"name": roomName, "codec": "H264"}, "")
			if err != nil || status != http.StatusCreated {
				return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("create managed room %s: status=%d err=%v body=%s", roomName, status, err, body)
			}
		}
		publisherID := "operator-publisher-" + strconv.Itoa(index+1)
		viewerID := "operator-viewer-" + strconv.Itoa(index+1)
		pubToken, err := service.mintToken(ctx, client, roomName, "publish", publisherID)
		if err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, err
		}
		viewToken, err := service.mintToken(ctx, client, roomName, "subscribe", viewerID)
		if err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, err
		}
		room := operatorRoomPeers{room: roomName, pubToken: pubToken, viewToken: viewToken, publisherID: publisherID, viewerID: viewerID}
		rooms = append(rooms, room)
		publisher, track, err := operatorStartPublisher(ctx, client, service, roomName, publisherID, pubToken)
		if err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, err
		}
		rooms[index].publisher, rooms[index].track = publisher, track
		if err := operatorWaitPeerConnected(ctx, publisher.peer); err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("publisher connection %s: %w", publisherID, err)
		}
		seed := &rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: 0, Timestamp: 1, SSRC: uint32(0x48414d00 + index + 1)},
			Payload: []byte{0x61, 0, 0, 0, 0},
		}
		if observer != nil {
			if err := observer("registration-seed", roomName, seed); err != nil {
				return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("record registration packet for %s: %w", publisherID, err)
			}
		}
		if err := track.WriteRTP(seed); err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("register source RTP for %s: %w", publisherID, err)
		}
		if err := operatorWaitForTrack(ctx, service, client, index+1); err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("wait for registered source track %s: %w", publisherID, err)
		}
		viewer, err := operatorStartViewer(ctx, client, service, roomName, viewerID, publisherID, viewToken)
		if err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, err
		}
		rooms[index].viewer = viewer
	}
	for _, room := range rooms {
		if err := operatorWaitPeerConnected(ctx, room.publisher.peer); err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("publisher connection %s: %w", room.publisherID, err)
		}
		if err := operatorWaitPeerConnected(ctx, room.viewer.peer); err != nil {
			return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("viewer connection %s: %w", room.viewerID, err)
		}
	}
	queueLimitSetting := queueLimit
	delaySetting := slowConsumerDelayMS
	subscriberID := rooms[1].viewerID + "-video-0"
	appliedControl, err := service.subscriberControl(ctx, client, http.MethodPost, rooms[1].room, subscriberID, &queueLimitSetting, &delaySetting)
	if err != nil {
		return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf("configure managed slow-consumer subscription: %w", err)
	}
	if appliedControl.QueueLimit != queueLimit || appliedControl.WriteDelayNS != uint64(slowConsumerDelayMS)*uint64(time.Millisecond) {
		return operatorMediaStats{}, 0, nil, 0, false, fmt.Errorf(
			"managed subscriber control read-back mismatch: queue_limit=%d write_delay_ns=%d",
			appliedControl.QueueLimit, appliedControl.WriteDelayNS,
		)
	}

	var sent atomic.Uint64
	writerErr := make(chan error, operatorRooms)
	stop := make(chan struct{})
	var senders sync.WaitGroup
	for roomIndex := range rooms {
		room := &rooms[roomIndex]
		senders.Add(1)
		go func() {
			defer senders.Done()
			ticker := time.NewTicker(frameInterval)
			defer ticker.Stop()
			for frameIndex := 0; frameIndex < frameCount; frameIndex++ {
				select {
				case <-ctx.Done():
					return
				case <-stop:
					return
				case <-ticker.C:
				}
				packets, packetErr := frameSource(roomIndex, frameIndex, time.Now())
				if packetErr != nil {
					writerErr <- packetErr
					return
				}
				for packetIndex, packet := range packets {
					if packet == nil {
						writerErr <- fmt.Errorf("RTP source returned nil packet for %s frame %d packet %d",
							room.room, frameIndex, packetIndex)
						return
					}
					packet = packet.Clone()
					if observer != nil {
						if err := observer("original", room.room, packet); err != nil {
							writerErr <- fmt.Errorf("record input packet %s/%d: %w",
								room.room, packet.SequenceNumber, err)
							return
						}
					}
					if err := room.track.WriteRTP(packet); err != nil {
						writerErr <- err
						return
					}
					sent.Add(1)
				}
			}
		}()
	}
	waitDuration := duration
	if minimum := time.Duration(frameCount)*frameInterval + 100*time.Millisecond; waitDuration < minimum {
		waitDuration = minimum
	}
	timer := time.NewTimer(waitDuration)
	select {
	case <-ctx.Done():
		timer.Stop()
		close(stop)
	case <-timer.C:
		close(stop)
	}
	senders.Wait()
	select {
	case err := <-writerErr:
		return operatorMediaStats{}, 0, nil, sent.Load(), false, fmt.Errorf("publisher RTP write: %w", err)
	default:
	}
	expectedPackets := sent.Load()
	drainDeadline := time.Now().Add(8 * time.Second)
	for expectedPackets > 0 && operatorReceivedPackets(rooms) < expectedPackets && time.Now().Before(drainDeadline) {
		time.Sleep(20 * time.Millisecond)
	}
	stats, err = service.stats(ctx, client)
	if err != nil {
		return stats, 0, nil, sent.Load(), false, err
	}
	stats.SubscriberResults = make([]operatorSubscriberControl, 0, len(rooms))
	var control operatorSubscriberControl
	for index, room := range rooms {
		subscriberID := room.viewerID + "-video-0"
		roomControl, controlErr := service.subscriberControl(ctx, client, http.MethodGet, room.room, subscriberID, nil, nil)
		if controlErr != nil {
			return stats, 0, nil, sent.Load(), false, fmt.Errorf("read managed subscriber %s in %s: %w", subscriberID, room.room, controlErr)
		}
		roomControl.RoomID = room.room
		roomControl.SubscriberID = subscriberID
		roomControl.EligibleOriginalPackets = operatorEligibleOriginalPackets(roomControl)
		roomControl.ClientReceivedPackets = room.viewer.packets.Load()
		roomControl.ClientUniqueReceivedPackets = room.viewer.uniquePackets.Load()
		if roomControl.ClientReceivedPackets >= roomControl.ClientUniqueReceivedPackets {
			roomControl.ClientDuplicatePackets = roomControl.ClientReceivedPackets - roomControl.ClientUniqueReceivedPackets
		}
		roomControl.ClientReceivedFrames = room.viewer.receivedFrames.Load()
		roomControl.ClientReceivedIDRFrames = room.viewer.receivedIDRFrames.Load()
		roomControl.ClientReceivedDeltaFrames = room.viewer.receivedDeltaFrames.Load()
		roomControl.ClientReceivedSequences = room.viewer.receivedSequenceSnapshot()
		roomControl.ClientLatencySamples = uint64(len(room.viewer.latencies()))
		roomControl.ClientRecoveryKeyframes = operatorCountReceivedRecoveryKeyframes(
			roomControl.ClientReceivedSequences, roomControl.KeyframeRecoveryEvents,
		)
		if sourceMode == operatorRTPSourcePeriodicIDR {
			roomControl.ClientRecoveredDeltaPackets = operatorCountRecoveredDeltas(
				roomControl.ClientReceivedSequences, roomControl.KeyframeRecoveryEvents,
			)
		}
		stats.SubscriberResults = append(stats.SubscriberResults, roomControl)
		if index == 1 {
			control = roomControl
		}
	}
	stats.QueueLimit = control.QueueLimit
	stats.QueueCapacity = control.QueueCapacity
	stats.SlowConsumerDrops = control.QueueDropped
	stats.SlowConsumerEnqueued = control.QueueEnqueued
	stats.SlowConsumerDequeued = control.QueueDequeued
	stats.SlowConsumerTrackSourceRead = control.TrackSourcePacketsRead
	stats.SlowConsumerWrites = control.WriteSucceeded
	stats.SlowConsumerErrors = control.WriteErrors
	stats.SlowConsumerActive = control.Active
	for _, room := range rooms {
		received += room.viewer.packets.Load()
		stats.RTPUniquePacketsRead += room.viewer.uniquePackets.Load()
		latencies = append(latencies, room.viewer.latencies()...)
	}
	if err := cleanup(); err != nil {
		return stats, received, latencies, sent.Load(), true, fmt.Errorf("clean up managed Pion room peers: %w", err)
	}
	if err := operatorVerifyRoomIsolation(ctx, client, service, rooms); err != nil {
		return stats, received, latencies, sent.Load(), false, err
	}
	return stats, received, latencies, sent.Load(), true, nil
}

func operatorSyntheticRTPPacket(
	sourceMode operatorRTPSourceMode,
	now time.Time,
	sequence uint16,
	roomIndex int,
) (*rtp.Packet, error) {
	payload := make([]byte, 17)
	header := rtp.Header{
		Version:        2,
		PayloadType:    96,
		SequenceNumber: sequence,
		SSRC:           uint32(0x48414d00 + roomIndex + 1),
	}
	switch sourceMode {
	case operatorRTPSourceDeltaOnly:
		payload[0] = 0x61
		binary.BigEndian.PutUint64(payload[1:9], uint64(now.UnixNano()))
		binary.BigEndian.PutUint64(payload[9:17], uint64(sequence))
		header.Timestamp = uint32(now.UnixNano() / int64(time.Second) * 90000)
	case operatorRTPSourcePeriodicIDR:
		payload[0] = 0x61
		if sequence > 0 && (sequence-1)%operatorPeriodicIDRInterval == 0 {
			payload[0] = 0x65
		}
		binary.BigEndian.PutUint64(payload[1:9], uint64(now.UnixNano()))
		binary.BigEndian.PutUint64(payload[9:17], uint64(sequence))
		header.Timestamp = 1 + uint32(sequence)*1800
		header.Marker = true
	default:
		return nil, fmt.Errorf("unsupported managed RTP source mode %q", sourceMode)
	}
	return &rtp.Packet{Header: header, Payload: payload}, nil
}

func operatorCountRecoveredDeltas(
	sequences []uint16,
	recoveryEvents []operatorKeyframeRecoveryEvent,
) uint64 {
	if len(recoveryEvents) == 0 {
		return 0
	}
	recoveredDeltas := make(map[uint16]struct{})
	for _, event := range recoveryEvents {
		if event.Sequence == 0 {
			continue
		}
		nextIDR := uint32(event.Sequence) + operatorPeriodicIDRInterval
		for _, sequence := range sequences {
			if sequence > event.Sequence &&
				uint32(sequence) < nextIDR &&
				(sequence-1)%operatorPeriodicIDRInterval != 0 {
				recoveredDeltas[sequence] = struct{}{}
			}
		}
	}
	var count uint64
	count = uint64(len(recoveredDeltas))
	return count
}

func operatorCountReceivedRecoveryKeyframes(
	sequences []uint16,
	recoveryEvents []operatorKeyframeRecoveryEvent,
) uint64 {
	received := make(map[uint16]struct{}, len(sequences))
	for _, sequence := range sequences {
		received[sequence] = struct{}{}
	}
	var count uint64
	for _, event := range recoveryEvents {
		if _, ok := received[event.Sequence]; ok {
			count++
		}
	}
	return count
}

func operatorEligibleOriginalPackets(subscriber operatorSubscriberControl) uint64 {
	filteredBeforeQueue := subscriber.LayerFiltered +
		subscriber.InactiveFiltered +
		subscriber.SourceSelectionFiltered +
		subscriber.AdaptiveSourceFiltered
	if filteredBeforeQueue > subscriber.FanoutConsidered {
		return 0
	}
	return subscriber.FanoutConsidered - filteredBeforeQueue
}

func operatorReceivedPackets(rooms []operatorRoomPeers) uint64 {
	var total uint64
	for _, room := range rooms {
		if room.viewer != nil {
			total += room.viewer.packets.Load()
		}
	}
	return total
}

func operatorWaitForTrack(ctx context.Context, service *managedMediaService, client *http.Client, minimum int) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		stats, err := service.stats(ctx, client)
		if err == nil && stats.Tracks >= minimum {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("track count did not reach %d", minimum)
		case <-ticker.C:
		}
	}
}

func (service *managedMediaService) mintToken(ctx context.Context, client *http.Client, room, role, subject string) (string, error) {
	status, body, err := operatorPost(ctx, client, service.baseURL+"/browser-token", "", map[string]string{
		"room_id": room, "role": role, "subject": subject,
	}, service.baseURL)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("mint %s token: HTTP %d: %s", role, status, body)
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("decode minted token: %w", err)
	}
	if response.Token == "" {
		return "", errors.New("token mint returned an empty token")
	}
	return response.Token, nil
}

func (service *managedMediaService) stats(ctx context.Context, client *http.Client) (operatorMediaStats, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, service.baseURL+"/stats", nil)
	if err != nil {
		return operatorMediaStats{}, err
	}
	request.Header.Set("Authorization", "Bearer "+service.adminKey)
	response, err := client.Do(request)
	if err != nil {
		return operatorMediaStats{}, fmt.Errorf("read managed SFU stats: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		return operatorMediaStats{}, fmt.Errorf("managed SFU stats returned HTTP %d: %s", response.StatusCode, body)
	}
	var stats operatorMediaStats
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&stats); err != nil {
		return stats, fmt.Errorf("decode managed SFU stats: %w", err)
	}
	return stats, nil
}

func (service *managedMediaService) subscriberControl(
	ctx context.Context,
	client *http.Client,
	method, room, subscriberID string,
	queueLimit, writeDelayMS *int,
) (operatorSubscriberControl, error) {
	endpoint := service.baseURL + "/admin/operator/subscriber-control"
	var body io.Reader
	if method == http.MethodGet {
		query := url.Values{"room_id": []string{room}, "subscriber_id": []string{subscriberID}}
		endpoint += "?" + query.Encode()
	} else {
		payload := struct {
			RoomID       string `json:"room_id"`
			SubscriberID string `json:"subscriber_id"`
			QueueLimit   *int   `json:"queue_limit,omitempty"`
			WriteDelayMS *int   `json:"write_delay_ms,omitempty"`
		}{RoomID: room, SubscriberID: subscriberID, QueueLimit: queueLimit, WriteDelayMS: writeDelayMS}
		raw, err := json.Marshal(payload)
		if err != nil {
			return operatorSubscriberControl{}, err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return operatorSubscriberControl{}, err
	}
	request.Header.Set("Authorization", "Bearer "+service.adminKey)
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return operatorSubscriberControl{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		return operatorSubscriberControl{}, fmt.Errorf("managed subscriber control returned HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(raw)))
	}
	var result operatorSubscriberControl
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return operatorSubscriberControl{}, err
	}
	return result, nil
}

func operatorPost(ctx context.Context, client *http.Client, endpoint, bearer string, payload any, origin string) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, body, err
}

func operatorStartPublisher(ctx context.Context, client *http.Client, service *managedMediaService, room, publisherID, token string) (*operatorPionPeer, *webrtc.TrackLocalStaticRTP, error) {
	peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, nil, err
	}
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000, Channels: 1,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}, "video-0", publisherID)
	if err != nil {
		_ = peer.Close()
		return nil, nil, err
	}
	if _, err := peer.AddTrack(track); err != nil {
		_ = peer.Close()
		return nil, nil, err
	}
	offer, err := operatorGatherOffer(peer)
	if err != nil {
		_ = peer.Close()
		return nil, nil, err
	}
	status, body, err := operatorPost(ctx, client, service.baseURL+"/publisher", "", map[string]string{
		"room_id": room, "publisher_id": publisherID, "offer": offer.SDP, "token": token,
	}, "")
	if err != nil || status != http.StatusOK {
		_ = peer.Close()
		return nil, nil, fmt.Errorf("publish signaling: HTTP %d: %s (%v)", status, body, err)
	}
	var answer struct {
		Answer string `json:"answer"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		_ = peer.Close()
		return nil, nil, err
	}
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.Answer}); err != nil {
		_ = peer.Close()
		return nil, nil, err
	}
	return &operatorPionPeer{peer: peer}, track, nil
}

func operatorStartViewer(ctx context.Context, client *http.Client, service *managedMediaService, room, viewerID, publisherID, token string) (*operatorPionPeer, error) {
	peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	result := &operatorPionPeer{peer: peer}
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if packet == nil {
				continue
			}
			result.recordReceivedPacket(packet)
			if len(packet.Payload) >= 9 && (packet.Payload[0] == 0x61 || packet.Payload[0] == 0x65) {
				sentAt := int64(binary.BigEndian.Uint64(packet.Payload[1:9]))
				latency := time.Since(time.Unix(0, sentAt)).Nanoseconds()
				if latency >= 0 {
					result.recordLatency(latency)
				}
			}
		}
	})
	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		_ = peer.Close()
		return nil, err
	}
	offer, err := operatorGatherOffer(peer)
	if err != nil {
		_ = peer.Close()
		return nil, err
	}
	status, body, err := operatorPost(ctx, client, service.baseURL+"/viewer", "", map[string]any{
		"room_id": room, "viewer_id": viewerID, "subscriber_id": viewerID + "-video-0",
		"key":   map[string]string{"publisher_id": publisherID, "track_id": "video-0"},
		"offer": offer.SDP, "token": token,
	}, "")
	if err != nil || status != http.StatusOK {
		_ = peer.Close()
		return nil, fmt.Errorf("subscribe signaling: HTTP %d: %s (%v)", status, body, err)
	}
	var answer struct {
		Answer string `json:"answer"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		_ = peer.Close()
		return nil, err
	}
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.Answer}); err != nil {
		_ = peer.Close()
		return nil, err
	}
	return result, nil
}

func operatorGatherOffer(peer *webrtc.PeerConnection) (webrtc.SessionDescription, error) {
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		return webrtc.SessionDescription{}, err
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		return webrtc.SessionDescription{}, err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return webrtc.SessionDescription{}, errors.New("Pion ICE gathering timed out")
	}
	local := peer.LocalDescription()
	if local == nil {
		return webrtc.SessionDescription{}, errors.New("Pion did not produce a local description")
	}
	return *local, nil
}

func operatorWaitPeerConnected(ctx context.Context, peer *webrtc.PeerConnection) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		switch peer.ConnectionState() {
		case webrtc.PeerConnectionStateConnected:
			return nil
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			return fmt.Errorf("Pion connection entered %s", peer.ConnectionState())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("Pion connection timed out")
		case <-ticker.C:
		}
	}
}

func (peer *operatorPionPeer) recordLatency(value int64) {
	peer.latencyMu.Lock()
	peer.latencyNS = append(peer.latencyNS, value)
	peer.latencyMu.Unlock()
}

func (peer *operatorPionPeer) recordReceivedPacket(packet *rtp.Packet) {
	if packet == nil {
		return
	}
	peer.packets.Add(1)
	peer.sequenceMu.Lock()
	if peer.sequences == nil {
		peer.sequences = make(map[uint16]struct{})
	}
	if _, exists := peer.sequences[packet.SequenceNumber]; !exists {
		peer.sequences[packet.SequenceNumber] = struct{}{}
		peer.uniquePackets.Add(1)
	}
	idr, delta := operatorH264NALFlags(packet.Payload)
	peer.frameHasIDR = peer.frameHasIDR || idr
	peer.frameHasDelta = peer.frameHasDelta || delta
	if packet.Marker {
		peer.receivedFrames.Add(1)
		if peer.frameHasIDR {
			peer.receivedIDRFrames.Add(1)
		} else if peer.frameHasDelta {
			peer.receivedDeltaFrames.Add(1)
		}
		peer.frameHasIDR = false
		peer.frameHasDelta = false
	}
	peer.sequenceMu.Unlock()
}

func (peer *operatorPionPeer) receivedSequenceSnapshot() []uint16 {
	peer.sequenceMu.Lock()
	defer peer.sequenceMu.Unlock()
	sequences := make([]uint16, 0, len(peer.sequences))
	for sequence := range peer.sequences {
		sequences = append(sequences, sequence)
	}
	sort.Slice(sequences, func(left, right int) bool {
		return sequences[left] < sequences[right]
	})
	return sequences
}

func operatorH264NALFlags(payload []byte) (idr, delta bool) {
	if len(payload) == 0 {
		return false, false
	}
	switch payload[0] & 0x1f {
	case 1:
		return false, true
	case 5:
		return true, false
	case 24:
		for offset := 1; offset+2 <= len(payload); {
			nalSize := int(binary.BigEndian.Uint16(payload[offset : offset+2]))
			offset += 2
			if nalSize == 0 || offset+nalSize > len(payload) {
				break
			}
			nalType := payload[offset] & 0x1f
			idr = idr || nalType == 5
			delta = delta || nalType == 1
			offset += nalSize
		}
	case 28, 29:
		if len(payload) < 2 {
			return false, false
		}
		nalType := payload[1] & 0x1f
		return nalType == 5, nalType == 1
	}
	return idr, delta
}

func (peer *operatorPionPeer) latencies() []int64 {
	peer.latencyMu.Lock()
	defer peer.latencyMu.Unlock()
	return append([]int64(nil), peer.latencyNS...)
}

func operatorTrialHealthy(trial operatorRTPTrial) bool {
	if !trial.Connected || !trial.CleanupVerified || trial.RTPPacketsSent == 0 ||
		trial.RTPPacketsRead != trial.RTPPacketsSent || trial.QueueDrops != 0 ||
		!trial.TopologyVerified || !trial.RoomIsolationVerified {
		return false
	}
	return trial.MediaP99 > 0 && trial.MediaP99 <= operatorHardLatencyP99.Nanoseconds()
}

func operatorRoomsExist(stats operatorMediaStats) bool {
	if len(stats.Rooms) != operatorRooms {
		return false
	}
	seen := map[string]bool{}
	for _, room := range stats.Rooms {
		seen[room.RoomID] = true
	}
	return seen["operator-main"] && seen["operator-room-2"]
}

func operatorVerifyRoomIsolation(ctx context.Context, client *http.Client, service *managedMediaService, rooms []operatorRoomPeers) error {
	if len(rooms) != operatorRooms {
		return errors.New("room-isolation check requires exactly two rooms")
	}
	status, _, err := operatorPost(ctx, client, service.baseURL+"/viewer", "", map[string]any{
		"room_id": rooms[1].room, "viewer_id": "operator-cross-room-viewer",
		"subscriber_id": "operator-cross-room-viewer-video-0",
		"key":           map[string]string{"publisher_id": rooms[0].publisherID, "track_id": "video-0"},
		"offer":         "invalid", "token": rooms[0].viewToken,
	}, "")
	if err != nil {
		return fmt.Errorf("room-isolation request: %w", err)
	}
	if status != http.StatusUnauthorized {
		return fmt.Errorf("cross-room token got HTTP %d, want 401", status)
	}
	return nil
}

func operatorCandidateImproves(baseline, candidate []operatorRTPTrial) bool {
	if len(baseline) < 2 || len(candidate) < 2 {
		return false
	}
	for _, trial := range baseline {
		if !operatorTrialHealthy(trial) {
			return false
		}
	}
	for _, trial := range candidate {
		if !operatorTrialHealthy(trial) {
			return false
		}
	}
	basePackets, candidatePackets := operatorMedianPackets(baseline), operatorMedianPackets(candidate)
	baseCPU, candidateCPU := operatorMedianCPU(baseline), operatorMedianCPU(candidate)
	baseP99, candidateP99 := operatorMedianLatency(baseline), operatorMedianLatency(candidate)
	if baseCPU <= 0 || candidateCPU <= 0 || candidatePackets < basePackets || candidateP99 > baseP99 {
		return false
	}
	return float64(candidatePackets)/candidateCPU > float64(basePackets)/baseCPU*1.05
}

func operatorMedianPackets(trials []operatorRTPTrial) uint64 {
	values := make([]uint64, 0, len(trials))
	for _, trial := range trials {
		values = append(values, trial.RTPPacketsRead)
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	if len(values) == 0 {
		return 0
	}
	return values[len(values)/2]
}

func operatorMedianCPU(trials []operatorRTPTrial) float64 {
	values := make([]float64, 0, len(trials))
	for _, trial := range trials {
		values = append(values, trial.ProcessCPU)
	}
	sort.Float64s(values)
	if len(values) == 0 {
		return 0
	}
	return values[len(values)/2]
}

func operatorMedianLatency(trials []operatorRTPTrial) int64 {
	values := make([]int64, 0, len(trials))
	for _, trial := range trials {
		values = append(values, trial.MediaP99)
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	if len(values) == 0 {
		return 0
	}
	return values[len(values)/2]
}

func operatorPercentile(values []int64, percentile float64) int64 {
	if len(values) == 0 {
		return 0
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	index := int(float64(len(values))*percentile+0.999999) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(values) {
		index = len(values) - 1
	}
	return values[index]
}

func operatorRandomID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate operator identifier: %w", err)
	}
	return hex.EncodeToString(value[:]), nil
}
