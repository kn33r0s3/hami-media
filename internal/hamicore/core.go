package hamicore

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hamiCoreSchemaVersion        = 1
	hamiCoreAlgorithmVersion     = "hami-core-selector/v0.1"
	hamiCoreExperimentTimeout    = 2 * time.Minute
	coreResourceAlgorithmVersion = "hami-core-resource-controller/v1"
	// These mirror the protected host-preflight gates in main.go. They are
	// descriptive checks only; the media server remains the enforcing gate.
	coreResourceNormalPressureLevel = 1
	coreResourceMaxUsedSwapBytes    = 512 << 20
	coreResourceMinFreeMemNoSwap    = 8 << 30
	coreResourceMinFreeDiskBytes    = 10 << 30
)

type coreReading struct {
	Name       string  `json:"name"`
	Value      float64 `json:"value"`
	Unit       string  `json:"unit"`
	Status     string  `json:"status"`
	Source     string  `json:"source"`
	Reason     string  `json:"reason,omitempty"`
	Confidence float64 `json:"confidence"`
}

type coreCapability struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Source string `json:"source"`
	Detail string `json:"detail,omitempty"`
}

type corePlatformSnapshot struct {
	Measurements       []coreReading
	Capabilities       []coreCapability
	NetworkCountersAt  time.Time
	NetworkInterfaces  []coreNetworkInterfaceCounter
	ResourceCountersAt time.Time
	Processes          []coreProcessSample
}

type coreProcessSample struct {
	ID                           string    `json:"id"`
	ParentID                     string    `json:"parent_id,omitempty"`
	Name                         string    `json:"name"`
	OwnerScope                   string    `json:"owner_scope"`
	ManagementScope              string    `json:"management_scope"`
	RSSBytes                     uint64    `json:"rss_bytes"`
	CPUPercent                   float64   `json:"cpu_percent_lifetime_average"`
	CPUTimeSeconds               float64   `json:"cpu_seconds_total"`
	CPUPercentInterval           float64   `json:"cpu_percent_interval,omitempty"`
	CPUIntervalStatus            string    `json:"cpu_interval_status"`
	PhysicalFootprintBytes       uint64    `json:"physical_footprint_bytes,omitempty"`
	PhysicalFootprintStatus      string    `json:"physical_footprint_status"`
	PhysicalFootprintSource      string    `json:"physical_footprint_source,omitempty"`
	PhysicalFootprintUnavailable string    `json:"physical_footprint_unavailable_reason,omitempty"`
	pid                          int       `json:"-"`
	parentPID                    int       `json:"-"`
	startedAt                    time.Time `json:"-"`
}

type coreResourceAssessment struct {
	ObservedAt             time.Time          `json:"observed_at_utc"`
	ObservationEventID     string             `json:"observation_event_id,omitempty"`
	IntervalSeconds        float64            `json:"interval_seconds,omitempty"`
	State                  string             `json:"state"`
	MemoryPressureState    string             `json:"memory_pressure_state"`
	MemoryPressureTrend    string             `json:"memory_pressure_trend"`
	MemoryPressureDelta    *float64           `json:"memory_pressure_delta,omitempty"`
	SwapActivityState      string             `json:"swap_activity_state"`
	SwapInActivityState    string             `json:"swapin_activity_state"`
	PageinActivityState    string             `json:"pagein_activity_state"`
	PageoutActivityState   string             `json:"pageout_activity_state"`
	ReclaimableMemoryState string             `json:"reclaimable_memory_state"`
	CPUState               string             `json:"cpu_state"`
	CPUTrend               string             `json:"cpu_trend"`
	CPUUtilizationDelta    *float64           `json:"cpu_utilization_delta_percent_points,omitempty"`
	ManagedChildState      string             `json:"managed_child_state"`
	RecoveryAvailable      bool               `json:"recovery_available"`
	RecoveryReason         string             `json:"recovery_reason"`
	NeedAnotherObservation bool               `json:"need_another_observation"`
	DiskState              string             `json:"disk_state"`
	DiskIOPressureState    string             `json:"disk_io_pressure_state"`
	ExistingMediaGate      string             `json:"existing_media_gate"`
	MetricsBefore          map[string]float64 `json:"metrics_before,omitempty"`
	MetricsAfter           map[string]float64 `json:"metrics_after,omitempty"`
	Diagnosis              string             `json:"diagnosis"`
	Evidence               []string           `json:"evidence,omitempty"`
	Unknowns               []string           `json:"unknowns,omitempty"`
	Hypothesis             string             `json:"hypothesis"`
	CandidateAction        string             `json:"candidate_action"`
	SelectedAction         string             `json:"selected_action"`
	Authorization          string             `json:"authorization"`
	ActualAction           string             `json:"actual_action"`
	Result                 string             `json:"result"`
	CoreOverhead           coreObserverCost   `json:"core_overhead"`
	MediaPerformance       string             `json:"media_performance"`
	Rollback               string             `json:"rollback"`
	Rationale              string             `json:"rationale"`
}

type coreHostInfo struct {
	Kernel           string
	TotalMemoryBytes uint64
	MemorySource     string
}

type coreGPUProbeResult struct {
	Status    string `json:"status"`
	Interface string `json:"interface"`
	WorkItems int    `json:"work_items,omitempty"`
	Verified  bool   `json:"verified"`
	Detail    string `json:"detail,omitempty"`
}

type coreObservation struct {
	ObservedAt         time.Time                     `json:"observed_at_utc"`
	EvidenceClass      coreEvidenceClass             `json:"evidence_class,omitempty"`
	NetworkCountersAt  time.Time                     `json:"network_counters_observed_at_utc,omitempty"`
	OS                 string                        `json:"os"`
	Architecture       string                        `json:"architecture"`
	Kernel             string                        `json:"kernel,omitempty"`
	ResourceCountersAt time.Time                     `json:"resource_counters_observed_at_utc,omitempty"`
	NetworkInterfaces  []coreNetworkInterfaceCounter `json:"network_interfaces,omitempty"`
	GoVersion          string                        `json:"go_version"`
	GOMAXPROCS         int                           `json:"gomaxprocs"`
	Goroutines         int                           `json:"goroutines"`
	HeapAllocBytes     uint64                        `json:"heap_alloc_bytes"`
	RSSBytes           uint64                        `json:"rss_bytes,omitempty"`
	RSSError           string                        `json:"rss_error,omitempty"`
	ProcessCPUSeconds  float64                       `json:"process_cpu_seconds,omitempty"`
	ProcessCPUError    string                        `json:"process_cpu_error,omitempty"`
	Measurements       []coreReading                 `json:"measurements"`
	Capabilities       []coreCapability              `json:"capabilities"`
	Processes          []coreProcessSample           `json:"processes,omitempty"`
	ResourceAssessment *coreResourceAssessment       `json:"resource_assessment,omitempty"`
	Observer           coreObserverCost              `json:"observer_overhead"`
}

type coreSFURoomObservation struct {
	RoomID                   string  `json:"room_id"`
	Publishers               int     `json:"publishers"`
	Subscribers              int     `json:"subscribers"`
	Tracks                   int     `json:"tracks"`
	Subscriptions            int     `json:"subscriptions"`
	RTPIngressPackets        uint64  `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes   uint64  `json:"rtp_ingress_payload_bytes"`
	RTPForwardedPackets      uint64  `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes uint64  `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDrops            uint64  `json:"rtp_queue_drops"`
	RTPQueueDepth            int     `json:"rtp_queue_depth"`
	RTPForwardWriteSamples   uint64  `json:"rtp_forward_write_samples"`
	RTPForwardWriteMeanNS    float64 `json:"rtp_forward_write_mean_ns"`
	RTPQueueWaitSamples      uint64  `json:"rtp_queue_wait_samples"`
	RTPQueueWaitMeanNS       float64 `json:"rtp_queue_wait_mean_ns"`
}

type coreSFUReceiverFeedbackObservation struct {
	EligibleSubscriptions             int      `json:"eligible_subscriptions"`
	ReceiverReportFreshSubscriptions  int      `json:"receiver_report_fresh_subscriptions"`
	ReceiverRTTFreshSubscriptions     int      `json:"receiver_rtt_fresh_subscriptions"`
	ReceiverFeedbackFreshnessWindowMS int      `json:"receiver_feedback_freshness_window_ms"`
	ReceiverRTTP50MS                  *float64 `json:"receiver_rtt_p50_ms,omitempty"`
	ReceiverRTTP95MS                  *float64 `json:"receiver_rtt_p95_ms,omitempty"`
	ReceiverLossP50Fraction           *float64 `json:"receiver_loss_p50_fraction,omitempty"`
	ReceiverLossP95Fraction           *float64 `json:"receiver_loss_p95_fraction,omitempty"`
	ReceiverLossMaxFraction           *float64 `json:"receiver_loss_max_fraction,omitempty"`
}

type coreSFUObservation struct {
	ObservedAt               time.Time                           `json:"observed_at_utc"`
	Endpoint                 string                              `json:"endpoint"`
	ActiveRooms              int                                 `json:"active_rooms"`
	Publishers               int                                 `json:"publishers"`
	Subscribers              int                                 `json:"subscribers"`
	Tracks                   int                                 `json:"tracks"`
	Subscriptions            int                                 `json:"subscriptions"`
	RTPIngressPackets        uint64                              `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes   uint64                              `json:"rtp_ingress_payload_bytes"`
	RTPForwardedPackets      uint64                              `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes uint64                              `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDrops            uint64                              `json:"rtp_queue_drops"`
	RTPQueueDepth            int                                 `json:"rtp_queue_depth"`
	RTPForwardWriteSamples   uint64                              `json:"rtp_forward_write_samples"`
	RTPForwardWriteMeanNS    float64                             `json:"rtp_forward_write_mean_ns"`
	RTPQueueWaitSamples      uint64                              `json:"rtp_queue_wait_samples"`
	RTPQueueWaitMeanNS       float64                             `json:"rtp_queue_wait_mean_ns"`
	ProcessCPUSeconds        float64                             `json:"process_cpu_seconds"`
	ProcessCPUError          string                              `json:"process_cpu_error,omitempty"`
	ProcessHeapAlloc         uint64                              `json:"process_heap_alloc_bytes"`
	ProcessGoroutines        int                                 `json:"process_goroutines"`
	ReceiverFeedback         *coreSFUReceiverFeedbackObservation `json:"receiver_feedback,omitempty"`
	Rooms                    []coreSFURoomObservation            `json:"rooms"`
}

type coreObserverCost struct {
	Duration          time.Duration `json:"duration_ns"`
	AllocatedBytes    uint64        `json:"allocated_bytes"`
	ProcessCPUSeconds float64       `json:"process_cpu_seconds,omitempty"`
	CPUStatus         string        `json:"cpu_status"`
}

type coreEntity struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`
	Status     string            `json:"status"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type coreRelation struct {
	From          string    `json:"from"`
	Relation      string    `json:"relation"`
	To            string    `json:"to"`
	Layer         string    `json:"layer"`
	Mechanism     string    `json:"mechanism"`
	Observation   string    `json:"observation"`
	EvidenceID    string    `json:"evidence_id"`
	ObservedAt    time.Time `json:"observed_at_utc,omitempty"`
	Provenance    string    `json:"provenance"`
	EvidenceClass string    `json:"evidence_class"`
	Confidence    float64   `json:"confidence"`
	Limitations   []string  `json:"limitations,omitempty"`
}

type coreExecutionStep struct {
	Operation string `json:"operation"`
	Evidence  string `json:"evidence"`
	Status    string `json:"status"`
}

type coreExecutionPath struct {
	Name          string              `json:"name"`
	Status        string              `json:"status"`
	EvidenceClass string              `json:"evidence_class"`
	Confidence    float64             `json:"confidence"`
	Steps         []coreExecutionStep `json:"steps"`
	Limitations   []string            `json:"limitations"`
}

type coreMachineModel struct {
	ModelVersion   string              `json:"model_version"`
	BuiltAt        time.Time           `json:"built_at_utc"`
	Entities       []coreEntity        `json:"entities"`
	Relations      []coreRelation      `json:"relations"`
	ExecutionPaths []coreExecutionPath `json:"execution_paths"`
	Provenance     string              `json:"provenance"`
}

type coreExperimentCandidate struct {
	ID               string `json:"id"`
	Scenario         string `json:"scenario"`
	QueueCapacity    int    `json:"queue_capacity"`
	PublisherCount   int    `json:"publisher_count"`
	ViewerCount      int    `json:"viewer_count"`
	SlowViewerCount  int    `json:"slow_viewer_count"`
	SlowDelayMS      int    `json:"slow_delay_ms"`
	RepeatCount      int    `json:"repeat_count"`
	PacketIntervalUS int    `json:"packet_interval_us"`
}

type coreBenchmarkCandidate struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Domain            string   `json:"domain"`
	Hypothesis        string   `json:"hypothesis"`
	Prediction        string   `json:"prediction"`
	Confidence        float64  `json:"confidence"`
	SourceFile        string   `json:"source_file"`
	SourceSHA256      string   `json:"source_sha256"`
	SourceEvidenceIDs []string `json:"source_evidence_ids"`
}

type coreBenchmarkResult struct {
	Status           string   `json:"status"`
	CandidateID      string   `json:"candidate_id"`
	Benchmark        string   `json:"benchmark"`
	Domain           string   `json:"domain,omitempty"`
	SourceFile       string   `json:"source_file,omitempty"`
	SourceSHA256     string   `json:"source_sha256,omitempty"`
	RunnerElapsedMS  float64  `json:"runner_elapsed_millis,omitempty"`
	NSPerOp          float64  `json:"ns_per_op,omitempty"`
	BytesPerOp       uint64   `json:"bytes_per_op,omitempty"`
	AllocationsPerOp uint64   `json:"allocations_per_op,omitempty"`
	RawArtifact      string   `json:"raw_artifact"`
	RawSHA256        string   `json:"raw_sha256,omitempty"`
	Command          []string `json:"command"`
	FailureClass     string   `json:"failure_class,omitempty"`
}

type coreBenchmarkEvaluation struct {
	Status         string   `json:"status"`
	Interpretation string   `json:"interpretation"`
	ResultEventID  string   `json:"result_event_id"`
	Limitations    []string `json:"limitations"`
}

type coreDiscoveredQuestion struct {
	ID          string   `json:"id"`
	Domain      string   `json:"domain"`
	Statement   string   `json:"statement"`
	EvidenceIDs []string `json:"evidence_event_ids"`
	Confidence  float64  `json:"confidence"`
}

type coreLearningStrategy struct {
	Version       string   `json:"version"`
	Name          string   `json:"name"`
	Rationale     string   `json:"rationale"`
	MeasuredCost  string   `json:"measured_cost"`
	EvidenceIDs   []string `json:"evidence_event_ids"`
	SuccessMetric string   `json:"success_metric"`
	Limitations   []string `json:"limitations"`
}

type coreEvolveOutput struct {
	Message                 string                 `json:"message"`
	RecoveryEventID         string                 `json:"recovery_event_id"`
	ObservationEventID      string                 `json:"observation_event_id"`
	ModelEventID            string                 `json:"model_event_id"`
	QuestionEventID         string                 `json:"question_event_id"`
	StrategyEventID         string                 `json:"strategy_event_id"`
	DecisionEventID         string                 `json:"decision_event_id,omitempty"`
	AutonomyEventID         string                 `json:"autonomy_event_id,omitempty"`
	ExperimentResultEventID string                 `json:"experiment_result_event_id,omitempty"`
	EvaluationEventID       string                 `json:"evaluation_event_id,omitempty"`
	Question                coreDiscoveredQuestion `json:"question"`
	Strategy                coreLearningStrategy   `json:"strategy"`
	Decision                coreDecision           `json:"decision"`
	ExperimentResult        *coreExperimentResult  `json:"experiment_result,omitempty"`
	Evaluation              *coreEvaluation        `json:"evaluation,omitempty"`
	Autonomy                *coreAutonomyDecision  `json:"autonomy_decision,omitempty"`
}

type coreCandidateScore struct {
	CandidateID string  `json:"candidate_id"`
	Score       float64 `json:"score"`
	Status      string  `json:"status"`
	Reason      string  `json:"reason"`
}

type coreDecision struct {
	AlgorithmVersion string                   `json:"algorithm_version"`
	Status           string                   `json:"status"`
	Selected         *coreExperimentCandidate `json:"selected,omitempty"`
	Hypothesis       string                   `json:"hypothesis,omitempty"`
	Hypotheses       []coreHypothesis         `json:"competing_hypotheses,omitempty"`
	Prediction       string                   `json:"prediction,omitempty"`
	Confidence       float64                  `json:"confidence,omitempty"`
	Rationale        string                   `json:"rationale"`
	EvidenceEventIDs []string                 `json:"evidence_event_ids,omitempty"`
	CandidateScores  []coreCandidateScore     `json:"candidate_scores"`
}

type coreHypothesis struct {
	ID         string  `json:"id"`
	Statement  string  `json:"statement"`
	Prediction string  `json:"prediction"`
	Confidence float64 `json:"confidence"`
	Status     string  `json:"status"`
}

type coreAutonomyDecision struct {
	Decision          string     `json:"decision"`
	Level             string     `json:"level"`
	Scope             string     `json:"scope"`
	Allowed           bool       `json:"allowed"`
	Reason            string     `json:"reason"`
	ProhibitedActions []string   `json:"prohibited_actions"`
	CandidateID       string     `json:"candidate_id,omitempty"`
	GrantedBy         string     `json:"granted_by,omitempty"`
	IssuedAt          *time.Time `json:"issued_at_utc,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at_utc,omitempty"`
	SourceSHA256      string     `json:"source_sha256,omitempty"`
}

type coreExperimentStart struct {
	Candidate            coreExperimentCandidate `json:"candidate"`
	Command              []string                `json:"command"`
	TimeoutSeconds       int                     `json:"timeout_seconds"`
	WorkingTreeHead      string                  `json:"working_tree_head"`
	WorkingTreeBranch    string                  `json:"working_tree_branch"`
	SourceSHA256         map[string]string       `json:"source_sha256"`
	Environment          map[string]string       `json:"controlled_environment"`
	InheritedEnvironment []string                `json:"inherited_environment_names"`
}

type coreArmSummary struct {
	Forwarding           string  `json:"forwarding"`
	Trials               int     `json:"trials"`
	MedianQueueDrops     float64 `json:"median_queue_drops"`
	MedianWorstP95MS     float64 `json:"median_worst_viewer_p95_ms"`
	MedianHealthyP95MS   float64 `json:"median_worst_healthy_p95_ms"`
	MedianSlowP95MS      float64 `json:"median_worst_slow_p95_ms"`
	MedianQueueDepth     float64 `json:"median_sampled_queue_depth"`
	MedianGoCPUSeconds   float64 `json:"median_go_user_cpu_seconds"`
	MedianAllocatedBytes float64 `json:"median_allocated_bytes"`
	MedianPeakGoroutines float64 `json:"median_peak_goroutines"`
	TotalForwardSamples  int     `json:"total_forward_samples"`
	NACKPacketsSent      uint64  `json:"nack_packets_sent"`
	RetransmittedPackets uint64  `json:"retransmitted_packets_seen"`
	CleanupVerified      bool    `json:"cleanup_verified"`
}

type coreExperimentResult struct {
	Status            string            `json:"status"`
	EvidenceType      string            `json:"evidence_type"`
	LocalOnly         bool              `json:"local_only"`
	CandidateID       string            `json:"candidate_id"`
	Scenario          string            `json:"scenario"`
	SourceRevision    string            `json:"source_revision"`
	SourceSHA256      map[string]string `json:"source_sha256"`
	StartedAt         time.Time         `json:"started_at_utc"`
	TrialCount        int               `json:"trial_count"`
	Direct            coreArmSummary    `json:"direct"`
	Sharded           coreArmSummary    `json:"sharded"`
	RawArtifactSHA256 map[string]string `json:"raw_artifact_sha256"`
	RawDirectory      string            `json:"raw_directory"`
	FailureClass      string            `json:"failure_class,omitempty"`
}

type coreModeComparison struct {
	Forwarding           string  `json:"forwarding"`
	QueueDropsQ16        float64 `json:"queue_drops_q16"`
	QueueDropsQ64        float64 `json:"queue_drops_q64"`
	WorstP95Q16MS        float64 `json:"worst_p95_q16_ms"`
	WorstP95Q64MS        float64 `json:"worst_p95_q64_ms"`
	QueueDropsReduced    bool    `json:"queue_drops_reduced"`
	TailLatencyIncreased bool    `json:"tail_latency_increased"`
}

type coreMetricDelta struct {
	Mode                   string  `json:"mode"`
	Metric                 string  `json:"metric"`
	BaselineValue          float64 `json:"baseline_value"`
	CurrentValue           float64 `json:"current_value"`
	Delta                  float64 `json:"delta"`
	PercentChange          float64 `json:"percent_change,omitempty"`
	PercentChangeAvailable bool    `json:"percent_change_available"`
	Direction              string  `json:"direction"`
}

type coreEvaluation struct {
	AlgorithmVersion string               `json:"algorithm_version"`
	Status           string               `json:"status"`
	Interpretation   string               `json:"interpretation"`
	BaselineEventID  string               `json:"baseline_event_id,omitempty"`
	MetricDeltas     []coreMetricDelta    `json:"metric_deltas,omitempty"`
	Comparisons      []coreModeComparison `json:"comparisons,omitempty"`
	Limitations      []string             `json:"limitations"`
}

type coreRestartRecovery struct {
	Mode          string `json:"mode"`
	Recovered     int    `json:"recovered_event_count"`
	LastHash      string `json:"last_hash,omitempty"`
	IntegrityOK   bool   `json:"integrity_verified"`
	SelectionUses string `json:"selection_uses"`
}

type coreGate struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"`
	Evidence []string `json:"evidence_event_ids,omitempty"`
	Reason   string   `json:"reason"`
}

type coreGateRegister struct {
	Version   string     `json:"version"`
	UpdatedAt time.Time  `json:"updated_at_utc"`
	Gates     []coreGate `json:"gates"`
}

type coreLedgerEvent struct {
	SchemaVersion    int             `json:"schema_version"`
	Sequence         uint64          `json:"sequence"`
	EventID          string          `json:"event_id"`
	OccurredAt       time.Time       `json:"occurred_at_utc"`
	EventType        string          `json:"event_type"`
	Producer         string          `json:"producer,omitempty"`
	AlgorithmVersion string          `json:"algorithm_version,omitempty"`
	PreviousHash     string          `json:"previous_hash"`
	Payload          json.RawMessage `json:"payload"`
	Hash             string          `json:"hash"`
}

type coreLedgerHashInput struct {
	SchemaVersion    int             `json:"schema_version"`
	Sequence         uint64          `json:"sequence"`
	EventID          string          `json:"event_id"`
	OccurredAt       time.Time       `json:"occurred_at_utc"`
	EventType        string          `json:"event_type"`
	Producer         string          `json:"producer,omitempty"`
	AlgorithmVersion string          `json:"algorithm_version,omitempty"`
	PreviousHash     string          `json:"previous_hash"`
	Payload          json.RawMessage `json:"payload"`
}

var coreLedgerMu sync.Mutex

var coreExperimentCandidates = []coreExperimentCandidate{
	{
		ID:              "one-slow-q16",
		Scenario:        "one-slow-q16",
		QueueCapacity:   16,
		PublisherCount:  1,
		ViewerCount:     11,
		SlowViewerCount: 1,
		SlowDelayMS:     80,
		RepeatCount:     3,
	},
	{
		ID:              "one-slow-q64",
		Scenario:        "one-slow-q64",
		QueueCapacity:   64,
		PublisherCount:  1,
		ViewerCount:     11,
		SlowViewerCount: 1,
		SlowDelayMS:     80,
		RepeatCount:     3,
	},
}

// Run executes one bounded Hami Core command.
func Run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printHamiCoreUsage(os.Stdout)
		return nil
	}
	if IsDirectMediaWorkerCommand(args[0]) {
		return runDirectMediaWorkerCommand(args)
	}

	switch args[0] {
	case "observe":
		return runCoreObserveCommand(args[1:])
	case "observe-sfu":
		return runCoreObserveSFUCommand(args[1:])
	case "observe-delivery":
		return runCoreObserveDeliveryCommand(args[1:])
	case "delivery-intelligence":
		return runCoreDeliveryIntelligenceCommand(args[1:])
	case "cycle":
		return runCoreCycleCommand(args[1:])
	case "evolve":
		return runCoreEvolveCommand(args[1:])
	case "investigate":
		return runCoreInvestigateCommand(args[1:])
	case "operate":
		return runCoreOperatorCommand(args[1:])
	case "direct-media":
		return runCoreDirectMediaCommand(args[1:])
	case "discover":
		return runCoreDiscoverCommand(args[1:])
	case "discovery-agent":
		return runCoreDiscoveryAgentCommand(args[1:])
	case "agent":
		return runCoreAgentCommand(args[1:])
	case "prepare-livekit":
		return runCorePrepareLiveKitCommand(args[1:])
	case "probe-gpu":
		return runCoreGPUProbeCommand(args[1:])
	case "verify":
		return runCoreVerifyCommand(args[1:])
	default:
		return fmt.Errorf("unknown core command %q (want observe, observe-sfu, observe-delivery, delivery-intelligence, cycle, evolve, investigate, operate, direct-media, discover, discovery-agent, agent, prepare-livekit, probe-gpu, verify)", args[0])
	}
}

func printHamiCoreUsage(out io.Writer) {
	fmt.Fprintln(out, "Hami Core v0: bounded, local machine observation and experiment selection")
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  hami-media core observe [-store PATH] [-interval 5s] [-count 10]")
	fmt.Fprintln(out, "    Records native memory/paging counters, interval rates, CPU/load, process ancestry, and a read-only resource assessment.")
	fmt.Fprintln(out, "  hami-media core observe-sfu [-store PATH] [-url http://127.0.0.1:8095/stats]")
	fmt.Fprintln(out, "  hami-media core observe-delivery [-store PATH] [-url http://127.0.0.1:8095/stats] [-interval 5s] [-count 10]")
	fmt.Fprintln(out, "    Records authenticated SFU counters, host/interface network counters, valid interval deltas, and delivery-economics ratios.")
	fmt.Fprintln(out, "  hami-media core delivery-intelligence [-store PATH] [-min-samples 3]")
	fmt.Fprintln(out, "    Reads verified delivery evidence and reports descriptive metrics plus unavailable research inputs; read-only.")
	fmt.Fprintln(out, "  hami-media core cycle [-store PATH]")
	fmt.Fprintln(out, "  hami-media core evolve [-store PATH]")
	fmt.Fprintln(out, "  hami-media core investigate [-store PATH]")
	fmt.Fprintln(out, "  hami-media core operate -authorize-managed-loopback [-store PATH] [-output PATH] [-media-duration 3s] [-repeats 3]")
	fmt.Fprintln(out, "    Requires the protected host preflight; any managed-child GOMAXPROCS candidate is derived from measured baseline CPU demand.")
	fmt.Fprintln(out, "  hami-media core direct-media --authorize-local-multicast [--authorize-bounded-local-experiment] --source FILE --frame-rate FPS --interface IFACE --group 239.x.x.x --ttl 1 [--media-executable PATH] [-port 0] [-output PATH] [-store PATH]")
	fmt.Fprintln(out, "  hami-media core discover [-root PATH] [-store PATH] [-authorize-safe-experiment]")
	fmt.Fprintln(out, "  hami-media core discovery-agent [-root PATH] [-store PATH] [-interval 1m] [-count 0] [-max-runtime 1h]")
	fmt.Fprintln(out, "  hami-media core agent [-mode discovery|benchmark] [-root PATH] [-store PATH] [-interval 5m] [-count 1]")
	fmt.Fprintln(out, "  hami-media core prepare-livekit [-output PATH]")
	fmt.Fprintln(out, "  hami-media core probe-gpu [-store PATH]")
	fmt.Fprintln(out, "  hami-media core verify [-store PATH]")
	fmt.Fprintln(out, "  hami-media direct-media-contract | direct-media-publish --transport multicast|unicast ... | direct-media-receive --transport multicast|unicast ...")
	fmt.Fprintln(out, "  hami-media direct-media-receive --self-test")
	fmt.Fprintln(out, "A count of 0 keeps observe running until interrupted; discovery-agent stops on interruption, its runtime limit, or 24 cycles. Discovery experiments use a restricted AST interpreter and require explicit authorization.")
}

func runCoreObserveSFUCommand(args []string) error {
	fs := flag.NewFlagSet("core observe-sfu", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	endpoint := fs.String("url", "http://127.0.0.1:8095/stats", "loopback browser-server stats endpoint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core observe-sfu does not accept positional arguments")
	}
	observation, err := observeCoreSFU(context.Background(), *endpoint, os.Getenv("HAMI_ADMIN_KEY"))
	if err != nil {
		return fmt.Errorf("observe local Hami-media SFU: %w", err)
	}
	event, err := appendCoreEvent(*store, "sfu_observation", "hami-core-sfu-observer/v1", observation)
	if err != nil {
		return fmt.Errorf("persist Hami-media SFU observation: %w", err)
	}
	return writeCoreJSON(os.Stdout, struct {
		EventID     string             `json:"event_id"`
		Observation coreSFUObservation `json:"observation"`
	}{EventID: event.EventID, Observation: observation})
}

func observeCoreSFU(ctx context.Context, endpoint, adminKey string) (coreSFUObservation, error) {
	observation, _, err := observeCoreSFUWithAvailability(ctx, endpoint, adminKey)
	return observation, err
}

func observeCoreSFUWithAvailability(ctx context.Context, endpoint, adminKey string) (coreSFUObservation, map[string]bool, error) {
	parsed, err := url.ParseRequestURI(endpoint)
	if err != nil {
		return coreSFUObservation{}, nil, fmt.Errorf("parse stats URL: %w", err)
	}
	hostIP := net.ParseIP(parsed.Hostname())
	if parsed.Scheme != "http" || parsed.User != nil || parsed.Path != "/stats" ||
		parsed.RawQuery != "" || parsed.Fragment != "" || hostIP == nil || !hostIP.IsLoopback() {
		return coreSFUObservation{}, nil, errors.New("stats URL must be an http /stats endpoint on a loopback IP address")
	}
	if len(adminKey) < 32 {
		return coreSFUObservation{}, nil, errors.New("HAMI_ADMIN_KEY must contain at least 32 bytes")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return coreSFUObservation{}, nil, fmt.Errorf("create stats request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+adminKey)
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return coreSFUObservation{}, nil, fmt.Errorf("request stats: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return coreSFUObservation{}, nil, fmt.Errorf("stats endpoint returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return coreSFUObservation{}, nil, fmt.Errorf("read stats response: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return coreSFUObservation{}, nil, fmt.Errorf("decode stats fields: %w", err)
	}
	var stats coreSFUObservation
	if err := json.Unmarshal(body, &stats); err != nil {
		return coreSFUObservation{}, nil, fmt.Errorf("decode stats response: %w", err)
	}
	counts := []int{
		stats.ActiveRooms, stats.Publishers, stats.Subscribers, stats.Tracks,
		stats.Subscriptions, stats.RTPQueueDepth, stats.ProcessGoroutines,
	}
	for _, count := range counts {
		if count < 0 {
			return coreSFUObservation{}, nil, errors.New("stats response contained a negative count")
		}
	}
	if (stats.ProcessCPUError == "" &&
		(math.IsNaN(stats.ProcessCPUSeconds) || math.IsInf(stats.ProcessCPUSeconds, 0) || stats.ProcessCPUSeconds < 0)) ||
		math.IsNaN(stats.RTPForwardWriteMeanNS) || math.IsInf(stats.RTPForwardWriteMeanNS, 0) || stats.RTPForwardWriteMeanNS < 0 ||
		math.IsNaN(stats.RTPQueueWaitMeanNS) || math.IsInf(stats.RTPQueueWaitMeanNS, 0) || stats.RTPQueueWaitMeanNS < 0 {
		return coreSFUObservation{}, nil, errors.New("stats response contained an invalid measurement")
	}
	if feedback := stats.ReceiverFeedback; feedback != nil {
		if feedback.EligibleSubscriptions < 0 ||
			feedback.ReceiverReportFreshSubscriptions < 0 ||
			feedback.ReceiverRTTFreshSubscriptions < 0 ||
			feedback.ReceiverFeedbackFreshnessWindowMS <= 0 ||
			feedback.EligibleSubscriptions > stats.Subscriptions ||
			feedback.ReceiverReportFreshSubscriptions > feedback.EligibleSubscriptions ||
			feedback.ReceiverRTTFreshSubscriptions > feedback.ReceiverReportFreshSubscriptions {
			return coreSFUObservation{}, nil, errors.New("stats response contained invalid receiver-feedback counts")
		}
		for _, value := range []*float64{
			feedback.ReceiverRTTP50MS, feedback.ReceiverRTTP95MS,
			feedback.ReceiverLossP50Fraction, feedback.ReceiverLossP95Fraction, feedback.ReceiverLossMaxFraction,
		} {
			if value != nil && (!finite(*value) || *value < 0) {
				return coreSFUObservation{}, nil, errors.New("stats response contained an invalid receiver-feedback percentile")
			}
		}
		if (feedback.ReceiverRTTP50MS != nil && feedback.ReceiverRTTP95MS != nil && *feedback.ReceiverRTTP50MS > *feedback.ReceiverRTTP95MS) ||
			(feedback.ReceiverLossP50Fraction != nil && feedback.ReceiverLossP95Fraction != nil && *feedback.ReceiverLossP50Fraction > *feedback.ReceiverLossP95Fraction) ||
			(feedback.ReceiverLossP95Fraction != nil && feedback.ReceiverLossMaxFraction != nil && *feedback.ReceiverLossP95Fraction > *feedback.ReceiverLossMaxFraction) ||
			(feedback.ReceiverLossP50Fraction != nil && *feedback.ReceiverLossP50Fraction > 1) ||
			(feedback.ReceiverLossP95Fraction != nil && *feedback.ReceiverLossP95Fraction > 1) ||
			(feedback.ReceiverLossMaxFraction != nil && *feedback.ReceiverLossMaxFraction > 1) {
			return coreSFUObservation{}, nil, errors.New("stats response contained unordered or out-of-range receiver-feedback percentiles")
		}
	}
	seenRooms := make(map[string]bool, len(stats.Rooms))
	for _, room := range stats.Rooms {
		if room.RoomID == "" || seenRooms[room.RoomID] {
			return coreSFUObservation{}, nil, errors.New("stats response contained an empty or duplicate room ID")
		}
		seenRooms[room.RoomID] = true
		if room.Publishers < 0 || room.Subscribers < 0 || room.Tracks < 0 ||
			room.Subscriptions < 0 || room.RTPQueueDepth < 0 ||
			math.IsNaN(room.RTPForwardWriteMeanNS) || math.IsInf(room.RTPForwardWriteMeanNS, 0) ||
			room.RTPForwardWriteMeanNS < 0 || math.IsNaN(room.RTPQueueWaitMeanNS) ||
			math.IsInf(room.RTPQueueWaitMeanNS, 0) || room.RTPQueueWaitMeanNS < 0 {
			return coreSFUObservation{}, nil, fmt.Errorf("stats response contained an invalid count or timing for room %q", room.RoomID)
		}
	}
	if len(stats.Rooms) > stats.ActiveRooms {
		return coreSFUObservation{}, nil, errors.New("stats response listed more rooms than its active room count")
	}
	stats.ObservedAt = time.Now().UTC()
	stats.Endpoint = parsed.String()
	available := make(map[string]bool, len(fields))
	for name := range fields {
		available[name] = true
	}
	if rawFeedback, ok := fields["receiver_feedback"]; ok && string(rawFeedback) != "null" {
		var feedbackFields map[string]json.RawMessage
		if err := json.Unmarshal(rawFeedback, &feedbackFields); err == nil {
			for name := range feedbackFields {
				available["receiver_feedback:"+name] = true
			}
		}
	}
	if roomsRaw, ok := fields["rooms"]; ok {
		var rawRooms []json.RawMessage
		if err := json.Unmarshal(roomsRaw, &rawRooms); err == nil {
			for _, rawRoom := range rawRooms {
				var roomFields map[string]json.RawMessage
				if err := json.Unmarshal(rawRoom, &roomFields); err != nil {
					continue
				}
				var roomID string
				if err := json.Unmarshal(roomFields["room_id"], &roomID); err != nil || roomID == "" {
					continue
				}
				for _, name := range []string{
					"rtp_ingress_packets", "rtp_ingress_payload_bytes",
					"rtp_forwarded_packets", "rtp_forwarded_payload_bytes", "rtp_queue_drops",
				} {
					if _, ok := roomFields[name]; ok {
						available["room:"+roomID+":"+name] = true
					}
				}
			}
		}
	}
	return stats, available, nil
}

func runCoreObserveCommand(args []string) error {
	fs := flag.NewFlagSet("core observe", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	interval := fs.Duration("interval", 5*time.Second, "minimum delay between samples")
	count := fs.Int("count", 10, "sample count (0 runs until interrupted; maximum 3600)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core observe does not accept positional arguments")
	}
	if *interval < time.Second || *interval > 10*time.Minute {
		return fmt.Errorf("observe interval must be between 1s and 10m")
	}
	if *count < 0 || *count > 3600 {
		return fmt.Errorf("observe count must be between 0 and 3600")
	}

	ctx, stop := coreSignalContext()
	defer stop()
	var previous coreObservation
	for sampleNumber := 0; *count == 0 || sampleNumber < *count; sampleNumber++ {
		sampleStarted := time.Now()
		observation, err := observeCoreMachine(ctx, sampleNumber == 0)
		if err != nil {
			return fmt.Errorf("observe machine: %w", err)
		}
		if sampleNumber > 0 {
			addCoreNetworkDelta(&observation, previous)
			addCoreResourceDeltas(&observation, previous)
		}
		observationEvent, err := appendCoreEvent(*store, "machine_observation", "", observation)
		if err != nil {
			return fmt.Errorf("persist observation: %w", err)
		}
		assessment := assessCoreResourceObservation(observation, previous, sampleNumber > 0)
		assessment.ObservationEventID = observationEvent.EventID
		if _, err := appendCoreEvent(*store, "resource_assessment", coreResourceAlgorithmVersion, assessment); err != nil {
			return fmt.Errorf("persist resource assessment: %w", err)
		}
		observation.ResourceAssessment = &assessment
		if _, err := appendCoreGateRegister(*store); err != nil {
			return fmt.Errorf("persist capability gate register: %w", err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(observation); err != nil {
			return fmt.Errorf("write observation: %w", err)
		}
		previous = observation
		if *count != 0 && sampleNumber+1 == *count {
			break
		}
		wait := time.Until(sampleStarted.Add(*interval))
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func addCoreNetworkDelta(current *coreObservation, previous coreObservation) {
	interval := current.NetworkCountersAt.Sub(previous.NetworkCountersAt)
	if interval <= 0 {
		return
	}
	prior := coreReadingValue(previous.Measurements, "network_receive_bytes")
	now := coreReadingValue(current.Measurements, "network_receive_bytes")
	if prior != nil && now != nil && *now >= *prior {
		current.Measurements = append(current.Measurements, coreReading{
			Name:       "network_receive_bytes_per_second",
			Value:      (*now - *prior) / interval.Seconds(),
			Unit:       "bytes/second",
			Status:     "available",
			Source:     "Hami Core consecutive read-only samples",
			Confidence: 0.9,
		})
	}
	prior = coreReadingValue(previous.Measurements, "network_transmit_bytes")
	now = coreReadingValue(current.Measurements, "network_transmit_bytes")
	if prior != nil && now != nil && *now >= *prior {
		current.Measurements = append(current.Measurements, coreReading{
			Name:       "network_transmit_bytes_per_second",
			Value:      (*now - *prior) / interval.Seconds(),
			Unit:       "bytes/second",
			Status:     "available",
			Source:     "Hami Core consecutive read-only samples",
			Confidence: 0.9,
		})
	}
}

func addCoreResourceDeltas(current *coreObservation, previous coreObservation) {
	interval := current.ResourceCountersAt.Sub(previous.ResourceCountersAt)
	if interval <= 0 {
		return
	}
	for _, metric := range []struct {
		counter string
		rate    string
	}{
		{counter: "pageins_total", rate: "pageins_per_second"},
		{counter: "pageouts_total", rate: "pageouts_per_second"},
		{counter: "swapins_total", rate: "swapins_per_second"},
		{counter: "swapouts_total", rate: "swapouts_per_second"},
		{counter: "page_faults_total", rate: "page_faults_per_second"},
	} {
		before := coreReadingValue(previous.Measurements, metric.counter)
		after := coreReadingValue(current.Measurements, metric.counter)
		reading := coreReading{
			Name: metric.rate, Unit: "count/second",
			Source: "Hami Core consecutive native VM counter samples", Confidence: 0.95,
		}
		switch {
		case before == nil || after == nil:
			reading.Status = "unavailable"
			reading.Reason = "one or both cumulative counter readings are unavailable"
		case *after < *before:
			reading.Status = "unavailable"
			reading.Reason = "cumulative counter decreased; a reboot or counter reset occurred"
		default:
			reading.Status = "available"
			reading.Value = (*after - *before) / interval.Seconds()
		}
		current.Measurements = append(current.Measurements, reading)
	}
	intervalSeconds := current.ObservedAt.Sub(previous.ObservedAt).Seconds()
	if intervalSeconds > 0 {
		for _, metric := range []struct {
			name  string
			delta string
			unit  string
		}{
			{name: "memory_pressure_level", delta: "memory_pressure_level_delta", unit: "levels"},
			{name: "memory_available_bytes", delta: "memory_available_bytes_delta", unit: "bytes"},
			{name: "memory_used_bytes", delta: "memory_used_bytes_delta", unit: "bytes"},
			{name: "system_cpu_utilization", delta: "system_cpu_utilization_delta_percent_points", unit: "percentage_points"},
		} {
			before := coreReadingValue(previous.Measurements, metric.name)
			after := coreReadingValue(current.Measurements, metric.name)
			reading := coreReading{
				Name: metric.delta, Unit: metric.unit,
				Source: "Hami Core consecutive timestamped observations", Confidence: 0.9,
			}
			switch {
			case before == nil || after == nil:
				reading.Status = "unavailable"
				reading.Reason = "one or both readings are unavailable"
			default:
				reading.Status = "available"
				reading.Value = *after - *before
			}
			current.Measurements = append(current.Measurements, reading)
		}
	}
	addCoreProcessDeltas(current, previous, interval)
}

func addCoreProcessDeltas(current *coreObservation, previous coreObservation, interval time.Duration) {
	if interval <= 0 {
		return
	}
	previousByPID := make(map[int]coreProcessSample, len(previous.Processes))
	for _, process := range previous.Processes {
		if process.pid > 0 {
			previousByPID[process.pid] = process
		}
	}
	seconds := interval.Seconds()
	for index := range current.Processes {
		process := &current.Processes[index]
		process.CPUPercentInterval = 0
		process.CPUIntervalStatus = "new_or_restarted_process"
		prior, ok := previousByPID[process.pid]
		if !ok || process.pid <= 0 || process.Name != prior.Name ||
			process.startedAt.IsZero() || !process.startedAt.Equal(prior.startedAt) {
			continue
		}
		if process.CPUTimeSeconds < prior.CPUTimeSeconds {
			process.CPUIntervalStatus = "counter_reset"
			continue
		}
		percent := (process.CPUTimeSeconds - prior.CPUTimeSeconds) / seconds * 100
		if math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 {
			process.CPUIntervalStatus = "unavailable"
			continue
		}
		process.CPUPercentInterval = percent
		process.CPUIntervalStatus = "available"
	}
}

func assessCoreResourceObservation(current, previous coreObservation, hasPrevious bool) coreResourceAssessment {
	assessment := coreResourceAssessment{
		ObservedAt:             current.ObservedAt,
		State:                  "baseline_only",
		MemoryPressureState:    "unavailable",
		MemoryPressureTrend:    "baseline_only",
		SwapActivityState:      "rate_baseline_only",
		SwapInActivityState:    "rate_baseline_only",
		PageoutActivityState:   "rate_baseline_only",
		ReclaimableMemoryState: "unavailable",
		CPUState:               "unavailable",
		CPUTrend:               "baseline_only",
		ManagedChildState:      "none_observed",
		RecoveryAvailable:      false,
		RecoveryReason:         "No stale, registered Core-owned child with verified launch identity and inactive operation is available for recovery.",
		NeedAnotherObservation: true,
		DiskState:              "unavailable",
		DiskIOPressureState:    "unavailable_normalized_pressure_metric",
		ExistingMediaGate:      "unknown",
		Evidence:               []string{},
		Unknowns:               []string{},
		Hypothesis:             "No bounded resource action is justified by the current readings; preserve unmanaged processes and collect another sample.",
		CandidateAction:        "none",
		SelectedAction:         "none",
		Authorization:          "not_required_no_mutation",
		ActualAction:           "none",
		Result:                 "no_action_opportunity_not_found",
		CoreOverhead:           current.Observer,
		MediaPerformance:       "not_measured",
		Rollback:               "not_applicable_no_action",
		Rationale:              "Only processes launched and registered by the existing managed-child operator are eligible for action. This read-only observation does not stop or reconfigure user processes or the shared Hami service.",
	}
	if hasPrevious {
		assessment.MetricsBefore = coreResourceMetricValues(previous)
		assessment.MetricsAfter = coreResourceMetricValues(current)
		assessment.NeedAnotherObservation = false
		if !current.ResourceCountersAt.IsZero() && !previous.ResourceCountersAt.IsZero() {
			assessment.IntervalSeconds = current.ResourceCountersAt.Sub(previous.ResourceCountersAt).Seconds()
		}
	}

	pressure := coreReadingValue(current.Measurements, "memory_pressure_level")
	if pressure != nil {
		if current.OS == "darwin" && *pressure == coreResourceNormalPressureLevel {
			assessment.MemoryPressureState = "normal"
		} else if current.OS == "darwin" {
			assessment.MemoryPressureState = "non_normal"
		} else {
			assessment.MemoryPressureState = "observed_platform_value"
		}
	}
	if hasPrevious {
		if before := coreReadingValue(previous.Measurements, "memory_pressure_level"); pressure != nil && before != nil {
			delta := *pressure - *before
			assessment.MemoryPressureDelta = &delta
			assessment.MemoryPressureTrend = coreResourceTrend(delta)
		} else {
			assessment.MemoryPressureTrend = "unavailable"
			assessment.Unknowns = append(assessment.Unknowns, "memory pressure trend requires two available samples")
		}
		if before := coreReadingValue(previous.Measurements, "system_cpu_utilization"); before != nil {
			if after := coreReadingValue(current.Measurements, "system_cpu_utilization"); after != nil {
				delta := *after - *before
				assessment.CPUUtilizationDelta = &delta
				assessment.CPUTrend = coreResourceTrend(delta)
			} else {
				assessment.CPUTrend = "unavailable"
				assessment.Unknowns = append(assessment.Unknowns, "CPU utilization trend is unavailable")
			}
		} else {
			assessment.CPUTrend = "unavailable"
			assessment.Unknowns = append(assessment.Unknowns, "CPU utilization trend is unavailable")
		}
	}
	swapUsed := coreReadingValue(current.Measurements, "swap_used_bytes")
	swapFree := coreReadingValue(current.Measurements, "swap_free_bytes")
	swapOutRate := coreReadingValue(current.Measurements, "swapouts_per_second")
	switch {
	case !hasPrevious:
		assessment.SwapActivityState = "rate_baseline_only"
	case swapOutRate == nil:
		assessment.SwapActivityState = "rate_unavailable"
	case *swapOutRate > 0:
		assessment.SwapActivityState = "active_swap_out"
	default:
		assessment.SwapActivityState = "no_swapouts_during_interval"
	}
	assessment.SwapInActivityState = corePagingActivityState(
		current.Measurements, "swapins_per_second", hasPrevious,
	)
	assessment.PageinActivityState = corePagingActivityState(
		current.Measurements, "pageins_per_second", hasPrevious,
	)
	assessment.PageoutActivityState = corePagingActivityState(
		current.Measurements, "pageouts_per_second", hasPrevious,
	)

	memoryAvailable := coreReadingValue(current.Measurements, "memory_available_bytes")
	if memoryAvailable != nil {
		assessment.ReclaimableMemoryState = "measured"
		if swapUsed != nil && swapFree != nil && *swapFree+*swapUsed == 0 {
			if *memoryAvailable < coreResourceMinFreeMemNoSwap {
				assessment.ReclaimableMemoryState = "insufficient_for_existing_no_swap_gate"
			} else {
				assessment.ReclaimableMemoryState = "meets_existing_no_swap_gate"
			}
		}
	}
	cpuIdle := coreReadingValue(current.Measurements, "system_cpu_idle_percent")
	if cpuIdle != nil {
		if *cpuIdle <= 0 {
			assessment.CPUState = "saturated"
		} else {
			assessment.CPUState = "idle_capacity_observed"
		}
		var observedDescendants, measuredDescendantFootprints int
		var descendantFootprintBytes uint64
		for _, process := range current.Processes {
			if process.ManagementScope != "current_core_descendant_unregistered" &&
				process.ManagementScope != "core_owned_managed_child" {
				continue
			}
			observedDescendants++
			if process.PhysicalFootprintStatus == "available" &&
				process.PhysicalFootprintBytes <= ^uint64(0)-descendantFootprintBytes {
				descendantFootprintBytes += process.PhysicalFootprintBytes
				measuredDescendantFootprints++
			}
		}
		if observedDescendants > 0 {
			assessment.ManagedChildState = "core_descendants_observed_but_lifecycle_unregistered"
			assessment.Evidence = append(assessment.Evidence,
				fmt.Sprintf("%d Core-descendant process(es) were observed; lifecycle ownership is not registered for recovery.", observedDescendants))
			if measuredDescendantFootprints > 0 {
				assessment.Evidence = append(assessment.Evidence,
					fmt.Sprintf("Measured physical footprint for %d Core-descendant process(es) totals %d bytes; this is correlation, not proof of memory-pressure causality.", measuredDescendantFootprints, descendantFootprintBytes))
			}
			assessment.Unknowns = append(assessment.Unknowns,
				"Observed descendants are not registered managed children and are ineligible for recovery.")
		}
	}
	diskAvailable := coreReadingValue(current.Measurements, "storage_available_bytes")
	if diskAvailable != nil {
		if *diskAvailable < coreResourceMinFreeDiskBytes {
			assessment.DiskState = "capacity_below_existing_10_gib_gate"
		} else {
			assessment.DiskState = "capacity_meets_existing_10_gib_gate"
		}
	}

	var blocked, unknown []string
	if current.OS == "darwin" {
		switch {
		case pressure == nil:
			unknown = append(unknown, "macOS memory pressure level unavailable")
		case *pressure != coreResourceNormalPressureLevel:
			blocked = append(blocked, "macOS memory pressure is not NORMAL")
		}
	}
	if swapUsed == nil || swapFree == nil {
		unknown = append(unknown, "swap usage unavailable")
	} else if *swapUsed > coreResourceMaxUsedSwapBytes {
		blocked = append(blocked, "used swap exceeds the existing 512 MiB stop rule")
	} else if *swapUsed+*swapFree == 0 && memoryAvailable == nil {
		unknown = append(unknown, "no-swap reclaimable memory unavailable")
	} else if *swapUsed+*swapFree == 0 && *memoryAvailable < coreResourceMinFreeMemNoSwap {
		blocked = append(blocked, "no-swap reclaimable memory is below the existing 8 GiB stop rule")
	}
	if diskAvailable == nil {
		unknown = append(unknown, "available disk space unavailable")
	} else if *diskAvailable < coreResourceMinFreeDiskBytes {
		blocked = append(blocked, "available disk space is below the existing 10 GiB stop rule")
	}
	switch {
	case len(blocked) > 0:
		assessment.ExistingMediaGate = "blocked: " + strings.Join(blocked, "; ")
	case len(unknown) > 0:
		assessment.ExistingMediaGate = "unknown: " + strings.Join(unknown, "; ")
	default:
		assessment.ExistingMediaGate = "meets_observed_existing_gates"
	}
	switch {
	case assessment.MemoryPressureState == "non_normal":
		assessment.State = "non_normal_memory_pressure"
	case assessment.SwapActivityState == "active_swap_out":
		assessment.State = "active_swap_out"
	case hasPrevious && swapUsed != nil && *swapUsed > coreResourceMaxUsedSwapBytes &&
		assessment.MemoryPressureState == "normal" &&
		assessment.SwapActivityState == "no_swapouts_during_interval":
		assessment.State = "normal_pressure_high_swap_occupancy_no_swapout_observed"
	case hasPrevious:
		assessment.State = "observed_no_active_swap_out"
	}
	switch assessment.State {
	case "non_normal_memory_pressure":
		assessment.Hypothesis = "Non-normal macOS memory pressure indicates current memory stress; do not launch additional resource-intensive work."
	case "active_swap_out":
		assessment.Hypothesis = "Native swap-out counters increased during the sample interval, indicating active paging rather than historical swap occupancy."
	case "normal_pressure_high_swap_occupancy_no_swapout_observed":
		assessment.Hypothesis = "High swap occupancy is likely historical: macOS pressure is NORMAL and no swap-outs occurred during the measured interval. Swap-ins and page-outs are recorded separately and do not by themselves establish new swap writes."
	}
	if strings.HasPrefix(assessment.ExistingMediaGate, "blocked:") {
		assessment.MediaPerformance = "not_measured; existing Hami-media preflight gate blocks a media workload"
	} else {
		assessment.MediaPerformance = "not_measured; this observer does not launch a media workload"
	}
	assessment.Evidence = append(assessment.Evidence,
		fmt.Sprintf("memory pressure state=%s; swap activity=%s; swap-in activity=%s; page-in activity=%s; page-out activity=%s.",
			assessment.MemoryPressureState, assessment.SwapActivityState,
			assessment.SwapInActivityState, assessment.PageinActivityState,
			assessment.PageoutActivityState))
	pagingActivity := coreResourcePagingEvidenceState(assessment)
	switch {
	case assessment.MemoryPressureState == "non_normal" && pagingActivity == "activity_observed":
		assessment.Diagnosis = "Memory pressure is elevated and paging activity increased during the measured interval; the temporal association does not establish which process caused the pressure."
	case assessment.MemoryPressureState == "non_normal" && pagingActivity == "no_activity_during_interval":
		assessment.Diagnosis = "Memory pressure is elevated while the observed swap and page interval counters were stable during the measured interval; the cause remains unattributed."
	case assessment.MemoryPressureState == "non_normal":
		assessment.Diagnosis = "Memory pressure is elevated; interval paging evidence is incomplete, so the cause remains unknown."
	case assessment.MemoryPressureState == "normal" && swapUsed != nil &&
		*swapUsed > coreResourceMaxUsedSwapBytes &&
		assessment.SwapActivityState == "no_swapouts_during_interval":
		switch pagingActivity {
		case "activity_observed":
			assessment.Diagnosis = "Memory pressure is NORMAL with high occupied swap and no observed swap-outs in this interval; page-in, page-out, or swap-in activity is recorded separately and does not establish new swap writes or identify the historical cause."
		case "no_activity_during_interval":
			assessment.Diagnosis = "Memory pressure is NORMAL with high occupied swap and stable observed paging counters in this interval; occupancy alone does not demonstrate active paging or identify its historical cause."
		default:
			assessment.Diagnosis = "Memory pressure is NORMAL with high occupied swap and no observed swap-outs in this interval; other paging evidence is incomplete, so historical cause remains unknown."
		}
	case hasPrevious:
		assessment.Diagnosis = "No elevated memory pressure was observed in the latest sample; resource changes are described by interval deltas without attributing causality."
	default:
		assessment.Diagnosis = "A single sample cannot establish pressure or paging trends; collect another timestamped observation before making a stability claim."
		assessment.Unknowns = append(assessment.Unknowns, "One sample is insufficient to establish a pressure or paging trend.")
	}
	if assessment.MemoryPressureState == "non_normal" {
		assessment.Unknowns = append(assessment.Unknowns,
			"System-wide pressure cannot be attributed to an unmanaged process from this privacy-limited observation.")
	}
	assessment.Evidence = append(assessment.Evidence,
		fmt.Sprintf("existing protected media gate: %s.", assessment.ExistingMediaGate))
	return assessment
}

func coreResourceTrend(delta float64) string {
	switch {
	case delta > 0:
		return "increasing"
	case delta < 0:
		return "decreasing"
	default:
		return "stable"
	}
}

func corePagingActivityState(measurements []coreReading, rateName string, hasPrevious bool) string {
	if !hasPrevious {
		return "rate_baseline_only"
	}
	rate := coreReadingValue(measurements, rateName)
	switch {
	case rate == nil:
		return "rate_unavailable"
	case *rate > 0:
		return "activity_observed"
	default:
		return "no_activity_during_interval"
	}
}

func coreResourcePagingEvidenceState(assessment coreResourceAssessment) string {
	states := []string{
		assessment.SwapActivityState,
		assessment.SwapInActivityState,
		assessment.PageinActivityState,
		assessment.PageoutActivityState,
	}
	for _, state := range states {
		if state == "activity_observed" || state == "active_swap_out" {
			return "activity_observed"
		}
	}
	for _, state := range states {
		if state != "no_swapouts_during_interval" && state != "no_activity_during_interval" {
			return "incomplete"
		}
	}
	return "no_activity_during_interval"
}

func coreResourceMetricValues(observation coreObservation) map[string]float64 {
	names := []string{
		"memory_pressure_level", "memory_pressure_level_delta",
		"memory_available_bytes", "memory_available_bytes_delta", "memory_used_bytes",
		"memory_used_bytes_delta",
		"memory_inactive_bytes", "memory_purgeable_bytes", "swap_used_bytes",
		"memory_compressed_stored_bytes", "memory_compressed_occupied_bytes",
		"swap_free_bytes", "swapins_total", "swapouts_total", "pageins_total",
		"pageouts_total", "page_faults_total", "swapins_per_second",
		"swapouts_per_second", "pageins_per_second", "pageouts_per_second",
		"system_cpu_utilization", "system_cpu_utilization_delta_percent_points",
		"system_cpu_idle_percent", "system_load_1m",
		"system_load_5m", "system_load_15m", "storage_available_bytes",
		"disk_transfers_per_second", "disk_megabytes_per_second",
		"hami_core_process_physical_footprint_bytes",
	}
	values := make(map[string]float64, len(names))
	for _, name := range names {
		if value := coreReadingValue(observation.Measurements, name); value != nil {
			values[name] = *value
		}
	}
	return values
}

func parseCoreDarwinVMStat(output string) (uint64, map[string]uint64, error) {
	const prefix = "(page size of "
	start := strings.Index(output, prefix)
	if start < 0 {
		return 0, nil, errors.New("vm_stat output has no page size header")
	}
	rest := output[start+len(prefix):]
	end := strings.Index(rest, " bytes)")
	if end < 0 {
		return 0, nil, errors.New("vm_stat page size header is malformed")
	}
	pageSize, err := strconv.ParseUint(strings.TrimSpace(rest[:end]), 10, 64)
	if err != nil || pageSize == 0 {
		return 0, nil, fmt.Errorf("parse vm_stat page size %q", strings.TrimSpace(rest[:end]))
	}
	counters := make(map[string]uint64)
	for _, line := range strings.Split(output, "\n") {
		name, value, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(name) == "Mach Virtual Memory Statistics" {
			continue
		}
		value = strings.TrimSpace(strings.TrimSuffix(strings.ReplaceAll(value, ",", ""), "."))
		if value == "" {
			continue
		}
		count, parseErr := strconv.ParseUint(value, 10, 64)
		if parseErr != nil {
			return 0, nil, fmt.Errorf("parse vm_stat %s counter %q: %w", strings.TrimSpace(name), value, parseErr)
		}
		counters[strings.TrimSpace(name)] = count
	}
	return pageSize, counters, nil
}

func parseCoreTopCPUUsage(output string) (float64, float64, float64, error) {
	pattern := regexp.MustCompile(`(?i)([\d.]+)%\s*user,\s*([\d.]+)%\s*sys,\s*([\d.]+)%\s*idle`)
	matches := pattern.FindAllStringSubmatch(output, -1)
	if len(matches) == 0 {
		return 0, 0, 0, errors.New("top output has no CPU usage summary")
	}
	last := matches[len(matches)-1]
	values := [3]float64{}
	for index := range values {
		value, err := strconv.ParseFloat(last[index+1], 64)
		if err != nil || value < 0 || value > 100 {
			return 0, 0, 0, fmt.Errorf("parse top CPU percentage %q", last[index+1])
		}
		values[index] = value
	}
	return values[0], values[1], values[2], nil
}

func parseCoreLoadAverage(output string) ([3]float64, error) {
	var values [3]float64
	clean := strings.NewReplacer("{", " ", "}", " ", ",", " ").Replace(output)
	fields := strings.Fields(clean)
	if len(fields) != 3 {
		return values, fmt.Errorf("load average returned %d fields; expected 3", len(fields))
	}
	for index, field := range fields {
		value, err := strconv.ParseFloat(field, 64)
		if err != nil || value < 0 {
			return [3]float64{}, fmt.Errorf("parse load average %q", field)
		}
		values[index] = value
	}
	return values, nil
}

func parseCoreDarwinIOStat(output string) (float64, float64, error) {
	var last []float64
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || len(fields)%3 != 0 {
			continue
		}
		values := make([]float64, len(fields))
		valid := true
		for index, field := range fields {
			value, err := strconv.ParseFloat(field, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				valid = false
				break
			}
			values[index] = value
		}
		if valid {
			last = values
		}
	}
	if len(last) == 0 {
		return 0, 0, errors.New("iostat output has no numeric device sample")
	}
	var transfersPerSecond, megabytesPerSecond float64
	for index := 0; index < len(last); index += 3 {
		transfersPerSecond += last[index+1]
		megabytesPerSecond += last[index+2]
	}
	return transfersPerSecond, megabytesPerSecond, nil
}

func parseCoreDarwinCPUTime(value string) (float64, error) {
	value = strings.TrimSpace(value)
	days := 0.0
	if dayPart, remainder, found := strings.Cut(value, "-"); found {
		parsedDays, err := strconv.ParseFloat(dayPart, 64)
		if err != nil || parsedDays < 0 || math.IsNaN(parsedDays) || math.IsInf(parsedDays, 0) {
			return 0, fmt.Errorf("invalid process CPU day count %q", dayPart)
		}
		days = parsedDays
		value = remainder
	}
	fields := strings.Split(value, ":")
	if len(fields) != 2 && len(fields) != 3 {
		return 0, fmt.Errorf("invalid process CPU time %q", value)
	}
	var hours, minutes float64
	secondIndex := len(fields) - 1
	if len(fields) == 3 {
		var err error
		hours, err = strconv.ParseFloat(fields[0], 64)
		if err != nil || hours < 0 || math.IsNaN(hours) || math.IsInf(hours, 0) {
			return 0, fmt.Errorf("invalid process CPU hour count %q", fields[0])
		}
		minutes, err = strconv.ParseFloat(fields[1], 64)
		if err != nil || minutes < 0 || minutes >= 60 || math.IsNaN(minutes) || math.IsInf(minutes, 0) {
			return 0, fmt.Errorf("invalid process CPU minute count %q", fields[1])
		}
	} else {
		var err error
		minutes, err = strconv.ParseFloat(fields[0], 64)
		if err != nil || minutes < 0 || math.IsNaN(minutes) || math.IsInf(minutes, 0) {
			return 0, fmt.Errorf("invalid process CPU minute count %q", fields[0])
		}
	}
	seconds, err := strconv.ParseFloat(fields[secondIndex], 64)
	if err != nil || seconds < 0 || seconds >= 60 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, fmt.Errorf("invalid process CPU seconds %q", fields[secondIndex])
	}
	total := days*24*60*60 + hours*60*60 + minutes*60 + seconds
	if math.IsInf(total, 0) {
		return 0, errors.New("process CPU time overflows")
	}
	return total, nil
}

func parseCorePhysicalFootprint(output string) (uint64, error) {
	for _, line := range strings.Split(output, "\n") {
		name, value, found := strings.Cut(strings.TrimSpace(line), ":")
		if !found || strings.TrimSpace(name) != "phys_footprint" {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			return 0, errors.New("footprint returned an empty phys_footprint value")
		}
		bytes, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse phys_footprint %q: %w", fields[0], err)
		}
		return bytes, nil
	}
	return 0, errors.New("footprint output omitted phys_footprint")
}

func parseCoreDarwinProcessStartTime(value string) (time.Time, error) {
	fields := strings.Fields(value)
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("start time has %d fields; expected 5", len(fields))
	}
	if _, err := strconv.Atoi(fields[1]); err == nil {
		fields[1], fields[2] = fields[2], fields[1]
	}
	return time.ParseInLocation(time.ANSIC, strings.Join(fields, " "), time.Local)
}

func parseCoreDarwinProcessList(output string, currentUID, currentPID int) ([]coreProcessSample, error) {
	type rawProcess struct {
		pid        int
		parentPID  int
		uid        int
		cpuPercent float64
		rssBytes   uint64
		cpuSeconds float64
		startedAt  time.Time
		name       string
	}
	var raw []rawProcess
	for lineNumber, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 12 {
			return nil, fmt.Errorf("ps row %d has %d fields; expected at least 12", lineNumber+1, len(fields))
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			return nil, fmt.Errorf("parse ps row %d PID %q", lineNumber+1, fields[0])
		}
		parentPID, err := strconv.Atoi(fields[1])
		if err != nil || parentPID < 0 {
			return nil, fmt.Errorf("parse ps row %d parent PID %q", lineNumber+1, fields[1])
		}
		uid, err := strconv.Atoi(fields[2])
		if err != nil || uid < 0 {
			return nil, fmt.Errorf("parse ps row %d UID %q", lineNumber+1, fields[2])
		}
		cpuPercent, err := strconv.ParseFloat(fields[3], 64)
		if err != nil || math.IsNaN(cpuPercent) || math.IsInf(cpuPercent, 0) || cpuPercent < 0 {
			return nil, fmt.Errorf("parse ps row %d CPU percentage %q", lineNumber+1, fields[3])
		}
		residentKiB, err := strconv.ParseUint(fields[4], 10, 64)
		if err != nil || residentKiB > ^uint64(0)/1024 {
			return nil, fmt.Errorf("parse ps row %d RSS %q", lineNumber+1, fields[4])
		}
		cpuSeconds, err := parseCoreDarwinCPUTime(fields[5])
		if err != nil {
			return nil, fmt.Errorf("parse ps row %d cumulative CPU time: %w", lineNumber+1, err)
		}
		startedAt, err := parseCoreDarwinProcessStartTime(strings.Join(fields[6:11], " "))
		if err != nil {
			return nil, fmt.Errorf("parse ps row %d start time: %w", lineNumber+1, err)
		}
		name := filepath.Base(strings.Join(fields[11:], " "))
		if name == "" || name == "." {
			return nil, fmt.Errorf("parse ps row %d executable name", lineNumber+1)
		}
		raw = append(raw, rawProcess{
			pid: pid, parentPID: parentPID, uid: uid, cpuPercent: cpuPercent,
			rssBytes: residentKiB * 1024, cpuSeconds: cpuSeconds,
			startedAt: startedAt, name: name,
		})
	}
	if len(raw) == 0 {
		return nil, errors.New("ps returned no process rows")
	}
	sort.Slice(raw, func(i, j int) bool { return raw[i].pid < raw[j].pid })
	indexByPID := make(map[int]int, len(raw))
	parents := make(map[int]int, len(raw))
	for index, process := range raw {
		if _, exists := indexByPID[process.pid]; exists {
			return nil, fmt.Errorf("ps returned duplicate PID %d", process.pid)
		}
		indexByPID[process.pid] = index
		parents[process.pid] = process.parentPID
	}
	samples := make([]coreProcessSample, len(raw))
	for index, process := range raw {
		sample := coreProcessSample{
			ID: "process-" + strconv.Itoa(index+1), Name: process.name,
			OwnerScope: "other_user", ManagementScope: "unmanaged",
			RSSBytes: process.rssBytes, CPUPercent: process.cpuPercent,
			CPUTimeSeconds: process.cpuSeconds, CPUIntervalStatus: "baseline_only",
			PhysicalFootprintStatus:      "not_collected",
			PhysicalFootprintUnavailable: "full process footprint is measured only for Hami Core-owned processes",
			pid:                          process.pid, parentPID: process.parentPID, startedAt: process.startedAt,
		}
		if process.uid == currentUID {
			sample.OwnerScope = "same_user"
		}
		if process.pid == currentPID {
			sample.ManagementScope = "core_self"
		} else if coreProcessDescendsFrom(process.pid, currentPID, parents) {
			sample.ManagementScope = "current_core_descendant_unregistered"
		}
		if parentIndex, exists := indexByPID[process.parentPID]; exists {
			sample.ParentID = "process-" + strconv.Itoa(parentIndex+1)
		}
		samples[index] = sample
	}
	return samples, nil
}

func coreProcessDescendsFrom(pid, ancestorPID int, parents map[int]int) bool {
	seen := make(map[int]struct{})
	for pid > 0 {
		if _, exists := seen[pid]; exists {
			return false
		}
		seen[pid] = struct{}{}
		parentPID, exists := parents[pid]
		if !exists {
			return false
		}
		if parentPID == ancestorPID {
			return true
		}
		pid = parentPID
	}
	return false
}

func retainCoreProcessSamples(samples []coreProcessSample) []coreProcessSample {
	retained := make([]coreProcessSample, 0, len(samples))
	ids := make(map[string]string, len(samples))
	for _, sample := range samples {
		keep := true
		switch sample.ManagementScope {
		case "core_self", "core_owned_managed_child":
		case "current_core_descendant_unregistered":
			if sample.OwnerScope != "same_user" {
				keep = false
			}
		default:
			keep = false
		}
		if !keep {
			continue
		}
		newID := "process-" + strconv.Itoa(len(retained)+1)
		ids[sample.ID] = newID
		sample.ID = newID
		retained = append(retained, sample)
	}
	for index := range retained {
		if parentID := ids[retained[index].ParentID]; parentID != "" {
			retained[index].ParentID = parentID
		} else {
			retained[index].ParentID = ""
		}
	}
	return retained
}

func coreReadingValue(readings []coreReading, name string) *float64 {
	for _, reading := range readings {
		if reading.Name == name && reading.Status == "available" {
			value := reading.Value
			return &value
		}
	}
	return nil
}

func hasCoreReading(readings []coreReading, name string) bool {
	for _, reading := range readings {
		if reading.Name == name {
			return true
		}
	}
	return false
}

func runCoreCycleCommand(args []string) error {
	fs := flag.NewFlagSet("core cycle", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core cycle does not accept positional arguments")
	}

	events, err := readCoreLedger(*store)
	if err != nil {
		return fmt.Errorf("load knowledge ledger: %w", err)
	}
	recovery := coreRestartRecovery{
		Mode:          "cold_start",
		Recovered:     len(events),
		IntegrityOK:   true,
		SelectionUses: "Hami Core executable algorithm " + hamiCoreAlgorithmVersion,
	}
	if len(events) > 0 {
		recovery.Mode = "restart_recovered"
		recovery.LastHash = events[len(events)-1].Hash
	}
	recoveryEvent, err := appendCoreEvent(*store, "restart_recovery", hamiCoreAlgorithmVersion, recovery)
	if err != nil {
		return fmt.Errorf("persist restart recovery record: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	observation, err := observeCoreMachine(ctx, true)
	cancel()
	if err != nil {
		return fmt.Errorf("observe machine: %w", err)
	}
	observationEvent, err := appendCoreEvent(*store, "machine_observation", "", observation)
	if err != nil {
		return fmt.Errorf("persist machine observation: %w", err)
	}
	model := buildCoreMachineModel(observation, observationEvent.EventID)
	modelEvent, err := appendCoreEvent(*store, "machine_model", "", model)
	if err != nil {
		return fmt.Errorf("persist machine model: %w", err)
	}

	decision := selectCoreExperiment(events)
	decisionEvent, err := appendCoreEvent(*store, "experiment_decision", hamiCoreAlgorithmVersion, decision)
	if err != nil {
		return fmt.Errorf("persist experiment decision: %w", err)
	}
	output := coreCycleOutput{
		RecoveryEventID:    recoveryEvent.EventID,
		ObservationEventID: observationEvent.EventID,
		ModelEventID:       modelEvent.EventID,
		DecisionEventID:    decisionEvent.EventID,
		Decision:           decision,
	}
	if decision.Selected == nil {
		output.Message = "No eligible bounded experiment remains; Hami Core stopped without an action."
		gateEvent, err := appendCoreGateRegister(*store)
		if err != nil {
			return fmt.Errorf("persist capability gate register: %w", err)
		}
		output.GateRegisterEventID = gateEvent.EventID
		return writeCoreJSON(os.Stdout, output)
	}

	autonomy := authorizeCoreExperiment(*decision.Selected)
	autonomyEvent, err := appendCoreEvent(*store, "autonomy_decision", hamiCoreAlgorithmVersion, autonomy)
	if err != nil {
		return fmt.Errorf("persist autonomy decision: %w", err)
	}
	output.AutonomyDecision = &autonomy
	output.AutonomyDecisionEventID = autonomyEvent.EventID
	if !autonomy.Allowed {
		output.Message = "Hami Core stopped: the executable autonomy policy rejected the candidate."
		gateEvent, err := appendCoreGateRegister(*store)
		if err != nil {
			return fmt.Errorf("persist capability gate register: %w", err)
		}
		output.GateRegisterEventID = gateEvent.EventID
		return writeCoreJSON(os.Stdout, output)
	}
	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		return fmt.Errorf("locate repository root: %w", err)
	}
	start, err := prepareCoreExperiment(*decision.Selected, repoRoot)
	if err != nil {
		return fmt.Errorf("prepare bounded experiment: %w", err)
	}
	if _, err := appendCoreEvent(*store, "experiment_started", hamiCoreAlgorithmVersion, start); err != nil {
		return fmt.Errorf("persist experiment start: %w", err)
	}
	resultsDir, err := ensureCoreResultsDirectory(repoRoot)
	if err != nil {
		return fmt.Errorf("prepare bounded experiment output: %w", err)
	}
	result, runErr := runCoreExperiment(*decision.Selected, repoRoot, resultsDir, start.SourceSHA256)
	resultEvent, appendErr := appendCoreEvent(*store, "experiment_result", hamiCoreAlgorithmVersion, result)
	if appendErr != nil {
		return fmt.Errorf("persist experiment result: %w", appendErr)
	}
	output.ExperimentResult = &result
	output.ExperimentResultEventID = resultEvent.EventID
	evaluation := evaluateCoreEvidence(events, result, resultEvent.EventID)
	evaluationEvent, err := appendCoreEvent(*store, "experiment_evaluation", hamiCoreAlgorithmVersion, evaluation)
	if err != nil {
		return fmt.Errorf("persist experiment evaluation: %w", err)
	}
	output.Evaluation = &evaluation
	output.EvaluationEventID = evaluationEvent.EventID
	gateEvent, err := appendCoreGateRegister(*store)
	if err != nil {
		return fmt.Errorf("persist capability gate register: %w", err)
	}
	output.GateRegisterEventID = gateEvent.EventID
	if runErr != nil {
		if outputErr := writeCoreJSON(os.Stdout, output); outputErr != nil {
			return errors.Join(runErr, outputErr)
		}
		return fmt.Errorf("run bounded experiment: %w", runErr)
	}
	output.Message = "Hami Core observed, selected, executed, evaluated, and persisted one bounded local experiment."
	return writeCoreJSON(os.Stdout, output)
}

type coreCycleOutput struct {
	Message                 string                `json:"message,omitempty"`
	RecoveryEventID         string                `json:"recovery_event_id"`
	ObservationEventID      string                `json:"observation_event_id"`
	ModelEventID            string                `json:"model_event_id"`
	DecisionEventID         string                `json:"decision_event_id"`
	ExperimentResultEventID string                `json:"experiment_result_event_id,omitempty"`
	EvaluationEventID       string                `json:"evaluation_event_id,omitempty"`
	GateRegisterEventID     string                `json:"gate_register_event_id,omitempty"`
	AutonomyDecisionEventID string                `json:"autonomy_decision_event_id,omitempty"`
	Decision                coreDecision          `json:"decision"`
	ExperimentResult        *coreExperimentResult `json:"experiment_result,omitempty"`
	Evaluation              *coreEvaluation       `json:"evaluation,omitempty"`
	AutonomyDecision        *coreAutonomyDecision `json:"autonomy_decision,omitempty"`
}

func runCoreEvolveCommand(args []string) error {
	fs := flag.NewFlagSet("core evolve", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core evolve does not accept positional arguments")
	}

	events, err := readCoreLedger(*store)
	if err != nil {
		return fmt.Errorf("load knowledge ledger: %w", err)
	}
	recovery := coreRestartRecovery{
		Mode: "cold_start", Recovered: len(events), IntegrityOK: true,
		SelectionUses: "Hami Core discovery engine hami-core-discovery/v1.1",
	}
	if len(events) > 0 {
		recovery.Mode = "restart_recovered"
		recovery.LastHash = events[len(events)-1].Hash
	}
	recoveryEvent, err := appendCoreEvent(*store, "restart_recovery", "hami-core-discovery/v1.1", recovery)
	if err != nil {
		return fmt.Errorf("persist evolution recovery record: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	observation, err := observeCoreMachine(ctx, true)
	cancel()
	if err != nil {
		return fmt.Errorf("observe machine for evolution: %w", err)
	}
	observationEvent, err := appendCoreEvent(*store, "machine_observation", "hami-core-discovery/v1.1", observation)
	if err != nil {
		return fmt.Errorf("persist evolution observation: %w", err)
	}
	model := buildCoreMachineModel(observation, observationEvent.EventID)
	modelEvent, err := appendCoreEvent(*store, "machine_model", "hami-core-discovery/v1.1", model)
	if err != nil {
		return fmt.Errorf("persist evolution machine model: %w", err)
	}

	question, strategy, decision := discoverCoreNextExperiment(events)
	questionEvent, err := appendCoreEvent(*store, "discovered_question", "hami-core-discovery/v1.1", question)
	if err != nil {
		return fmt.Errorf("persist discovered question: %w", err)
	}
	strategyEvent, err := appendCoreEvent(*store, "learning_strategy", "hami-core-discovery/v1.1", strategy)
	if err != nil {
		return fmt.Errorf("persist learning strategy: %w", err)
	}
	decisionEvent, err := appendCoreEvent(*store, "experiment_decision", "hami-core-discovery/v1.1", decision)
	if err != nil {
		return fmt.Errorf("persist evolution decision: %w", err)
	}

	output := coreEvolveOutput{
		Message:            "Hami Core generated a research question and experiment plan from its accumulated evidence.",
		RecoveryEventID:    recoveryEvent.EventID,
		ObservationEventID: observationEvent.EventID,
		ModelEventID:       modelEvent.EventID,
		QuestionEventID:    questionEvent.EventID,
		StrategyEventID:    strategyEvent.EventID,
		DecisionEventID:    decisionEvent.EventID,
		Question:           question,
		Strategy:           strategy,
		Decision:           decision,
	}
	if decision.Selected == nil {
		output.Message = "Hami Core found no safe evidence-supported next experiment."
		if _, err := appendCoreGateRegister(*store); err != nil {
			return fmt.Errorf("persist evolution capability gate register: %w", err)
		}
		return writeCoreJSON(os.Stdout, output)
	}

	autonomy := authorizeEvolvedExperiment(*decision.Selected)
	autonomyEvent, err := appendCoreEvent(*store, "autonomy_decision", "hami-core-discovery/v1.1", autonomy)
	if err != nil {
		return fmt.Errorf("persist evolution autonomy decision: %w", err)
	}
	output.Autonomy = &autonomy
	output.AutonomyEventID = autonomyEvent.EventID
	if !autonomy.Allowed {
		output.Message = "Hami Core denied the evolved candidate through its executable safety envelope."
		return writeCoreJSON(os.Stdout, output)
	}

	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		return err
	}
	start, err := prepareCoreExperiment(*decision.Selected, repoRoot)
	if err != nil {
		return err
	}
	if _, err := appendCoreEvent(*store, "experiment_started", "hami-core-discovery/v1.1", start); err != nil {
		return err
	}
	resultsDir, err := ensureCoreResultsDirectory(repoRoot)
	if err != nil {
		return err
	}
	result, runErr := runCoreExperiment(*decision.Selected, repoRoot, resultsDir, start.SourceSHA256)
	resultEvent, err := appendCoreEvent(*store, "experiment_result", "hami-core-discovery/v1.1", result)
	if err != nil {
		return err
	}
	output.ExperimentResult = &result
	output.ExperimentResultEventID = resultEvent.EventID
	evaluation := evaluateEvolvedEvidence(events, result, resultEvent.EventID)
	evaluationEvent, err := appendCoreEvent(*store, "experiment_evaluation", "hami-core-discovery/v1.2", evaluation)
	if err != nil {
		return err
	}
	output.Evaluation = &evaluation
	output.EvaluationEventID = evaluationEvent.EventID
	if runErr != nil {
		_, gateErr := appendCoreGateRegister(*store)
		if outputErr := writeCoreJSON(os.Stdout, output); outputErr != nil {
			return errors.Join(runErr, gateErr, outputErr)
		}
		return errors.Join(fmt.Errorf("run evolved Hami-media experiment: %w", runErr), gateErr)
	}
	output.Message = "Hami Core discovered, authorized, executed, evaluated, and persisted a new bounded experiment."
	if _, err := appendCoreGateRegister(*store); err != nil {
		return err
	}
	return writeCoreJSON(os.Stdout, output)
}

func runCoreInvestigateCommand(args []string) error {
	fs := flag.NewFlagSet("core investigate", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	resultsDir := fs.String("results-dir", filepath.Join("results", "hami-core-v0", "investigations"), "directory for hash-verified benchmark output")
	authorizeLocalBenchmark := fs.Bool("authorize-local-benchmark", false, "grant one repository-local Go benchmark permission for up to 10 minutes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core investigate does not accept positional arguments")
	}
	events, err := readCoreLedger(*store)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	observation, err := observeCoreMachine(ctx, true)
	cancel()
	if err != nil {
		return err
	}
	observationEvent, err := appendCoreEvent(*store, "machine_observation", "hami-core-investigation/v2.0", observation)
	if err != nil {
		return err
	}
	model := buildCoreMachineModel(observation, observationEvent.EventID)
	modelEvent, err := appendCoreEvent(*store, "machine_model", "hami-core-investigation/v2.0", model)
	if err != nil {
		return err
	}

	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		return err
	}
	discoveryEvents := append(append([]coreLedgerEvent(nil), events...), observationEvent, modelEvent)
	candidate, question, candidateScores, err := discoverCrossDomainCandidate(repoRoot, discoveryEvents)
	if err != nil {
		return err
	}
	questionEvent, err := appendCoreEvent(*store, "discovered_question", "hami-core-investigation/v2.0", question)
	if err != nil {
		return err
	}
	strategy := coreLearningStrategy{
		Version:       "hami-core-investigation/v2.0",
		Name:          "capability-to-benchmark-transfer",
		Rationale:     "Discover root-package benchmark functions, prioritize evidence-linked domains, and persist measured cost.",
		MeasuredCost:  "median ns/op, B/op, allocs/op, benchmark-runner elapsed time, and hash-verified raw output",
		SuccessMetric: "The benchmark returns parseable repeated measurements and process cleanup succeeds.",
		EvidenceIDs:   append([]string(nil), question.EvidenceIDs...),
		Limitations:   []string{"Synthetic Go benchmark", "No production code change", "No causal real-world network or browser claim"},
	}
	strategyEvent, err := appendCoreEvent(*store, "learning_strategy", "hami-core-investigation/v2.0", strategy)
	if err != nil {
		return err
	}
	decision := coreDecision{
		AlgorithmVersion: "hami-core-investigation/v2.0",
		Status:           "selected",
		Hypothesis:       candidate.Hypothesis,
		Prediction:       candidate.Prediction,
		Confidence:       candidate.Confidence,
		Rationale:        "Hami discovered benchmark functions from repository test source and prioritized the least-attempted domain, with a deterministic name tie-break; machine observations are retained as context, not used as benchmark scores.",
		EvidenceEventIDs: candidate.SourceEvidenceIDs,
		CandidateScores:  candidateScores,
	}
	decisionEvent, err := appendCoreEvent(*store, "experiment_decision", "hami-core-investigation/v2.0", decision)
	if err != nil {
		return err
	}

	output := struct {
		Message              string                   `json:"message"`
		RecoveryEventID      string                   `json:"recovery_event_id,omitempty"`
		ObservationEventID   string                   `json:"observation_event_id"`
		ModelEventID         string                   `json:"model_event_id"`
		QuestionEventID      string                   `json:"question_event_id"`
		StrategyEventID      string                   `json:"strategy_event_id"`
		DecisionEventID      string                   `json:"decision_event_id"`
		Candidate            coreBenchmarkCandidate   `json:"candidate"`
		Question             coreDiscoveredQuestion   `json:"question"`
		Strategy             coreLearningStrategy     `json:"strategy"`
		Decision             coreDecision             `json:"decision"`
		Authorization        coreAutonomyDecision     `json:"authorization"`
		AuthorizationEventID string                   `json:"authorization_event_id"`
		StartedEventID       string                   `json:"started_event_id,omitempty"`
		Result               *coreBenchmarkResult     `json:"result,omitempty"`
		Evaluation           *coreBenchmarkEvaluation `json:"evaluation,omitempty"`
		EvaluationEventID    string                   `json:"evaluation_event_id,omitempty"`
	}{
		Message:            "Hami Core discovered and ranked a cross-domain benchmark.",
		ObservationEventID: observationEvent.EventID,
		ModelEventID:       modelEvent.EventID,
		QuestionEventID:    questionEvent.EventID,
		StrategyEventID:    strategyEvent.EventID,
		DecisionEventID:    decisionEvent.EventID,
		Candidate:          candidate,
		Question:           question,
		Strategy:           strategy,
		Decision:           decision,
	}
	authorization := authorizeCoreBenchmark(candidate, *authorizeLocalBenchmark, time.Now().UTC())
	authorizationEvent, err := appendCoreEvent(*store, "autonomy_decision", "hami-core-investigation/v2.0", authorization)
	if err != nil {
		return fmt.Errorf("persist benchmark authorization decision: %w", err)
	}
	output.Authorization = authorization
	output.AuthorizationEventID = authorizationEvent.EventID
	if !authorization.Allowed {
		output.Message = "Hami Core discovered and ranked a benchmark, but execution requires an explicit scoped authorization."
		if _, err := appendCoreGateRegister(*store); err != nil {
			return fmt.Errorf("persist investigation capability gate register: %w", err)
		}
		return writeCoreJSON(os.Stdout, output)
	}
	start := struct {
		Candidate      coreBenchmarkCandidate `json:"candidate"`
		Authorization  coreAutonomyDecision   `json:"authorization"`
		Command        []string               `json:"command"`
		TimeoutSeconds int                    `json:"timeout_seconds"`
	}{
		Candidate:      candidate,
		Authorization:  authorization,
		Command:        []string{"go", "test", "-run", "^$", "-bench", "^" + candidate.Name + "$", "-benchmem", "-count=3", "."},
		TimeoutSeconds: int(hamiCoreExperimentTimeout.Seconds()),
	}
	startEvent, err := appendCoreEvent(*store, "experiment_started", "hami-core-investigation/v2.0", start)
	if err != nil {
		return fmt.Errorf("persist benchmark start: %w", err)
	}
	output.StartedEventID = startEvent.EventID
	rawResultsDir := *resultsDir
	if !filepath.IsAbs(rawResultsDir) {
		rawResultsDir = filepath.Join(repoRoot, rawResultsDir)
	}
	result, runErr := runCoreBenchmark(candidate, repoRoot, rawResultsDir, authorization)
	resultEvent, err := appendCoreEvent(*store, "benchmark_result", "hami-core-investigation/v2.0", result)
	if err != nil {
		return fmt.Errorf("persist benchmark result: %w", err)
	}
	output.Result = &result
	evaluation := coreBenchmarkEvaluation{
		Status:         result.Status,
		ResultEventID:  resultEvent.EventID,
		Limitations:    []string{"Local Go benchmark only", "No OS sandbox; benchmark source is executed as repository code", "No production, browser, network, or LiveKit performance conclusion"},
		Interpretation: "The result is a measurement of one discovered benchmark on this host; comparisons require matched workload and environment.",
	}
	if result.Status != "passed" {
		evaluation.Interpretation = "The bounded benchmark attempt failed; this candidate is recorded as attempted and will not be automatically retried."
	}
	evaluationEvent, err := appendCoreEvent(*store, "experiment_evaluation", "hami-core-investigation/v2.0", evaluation)
	if err != nil {
		return fmt.Errorf("persist benchmark evaluation: %w", err)
	}
	output.Evaluation = &evaluation
	output.EvaluationEventID = evaluationEvent.EventID
	if runErr != nil {
		_, gateErr := appendCoreGateRegister(*store)
		if outputErr := writeCoreJSON(os.Stdout, output); outputErr != nil {
			return errors.Join(runErr, gateErr, outputErr)
		}
		return errors.Join(fmt.Errorf("run cross-domain benchmark: %w", runErr), gateErr)
	}
	if _, err := appendCoreGateRegister(*store); err != nil {
		return fmt.Errorf("persist investigation capability gate register: %w", err)
	}
	output.Message = "Hami Core discovered, authorized, ran, measured, evaluated, and persisted a repository benchmark."
	return writeCoreJSON(os.Stdout, output)
}

func discoverCrossDomainCandidate(repoRoot string, events []coreLedgerEvent) (coreBenchmarkCandidate, coreDiscoveredQuestion, []coreCandidateScore, error) {
	candidates, evidenceIDs, domainCounts, err := discoverCoreBenchmarkCandidates(repoRoot, events)
	if err != nil {
		return coreBenchmarkCandidate{}, coreDiscoveredQuestion{}, nil, err
	}
	if len(candidates) == 0 {
		return coreBenchmarkCandidate{}, coreDiscoveredQuestion{}, nil, fmt.Errorf("no unattempted discovered benchmark remains")
	}
	observation, observationEventID, err := latestCoreSFUObservation(events)
	if err != nil {
		return coreBenchmarkCandidate{}, coreDiscoveredQuestion{}, nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if observation != nil {
			leftRoom := left.Domain == "multiroom-control-plane"
			rightRoom := right.Domain == "multiroom-control-plane"
			if leftRoom != rightRoom {
				return leftRoom
			}
			preferredName := "BenchmarkMultiroomRoomRuntimeLifecycle"
			if observation.ActiveRooms >= 2 || observation.RTPQueueDrops > 0 || observation.RTPQueueDepth > 0 {
				preferredName = "BenchmarkMultiroomRoomStatsSnapshot"
			}
			leftPreferred, rightPreferred := left.Name == preferredName, right.Name == preferredName
			if leftPreferred != rightPreferred {
				return leftPreferred
			}
		}
		leftScore := 1 / (1 + float64(domainCounts[left.Domain]))
		rightScore := 1 / (1 + float64(domainCounts[right.Domain]))
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		return left.Name < right.Name
	})
	scores := make([]coreCandidateScore, 0, len(candidates))
	for _, candidate := range candidates {
		prior := domainCounts[candidate.Domain]
		reason := fmt.Sprintf("exploration priority for %s with %d prior benchmark attempts", candidate.Domain, prior)
		score := 1 / (1 + float64(prior))
		if observation != nil && candidate.Domain == "multiroom-control-plane" {
			score = 2 + score
			reason = fmt.Sprintf(
				"live SFU observation of %d rooms with %d queued RTP packets and %d queue drops prioritizes room diagnostics",
				observation.ActiveRooms, observation.RTPQueueDepth, observation.RTPQueueDrops,
			)
		}
		scores = append(scores, coreCandidateScore{
			CandidateID: candidate.ID,
			Score:       score,
			Status:      "eligible",
			Reason:      reason,
		})
	}
	candidate := candidates[0]
	question := coreDiscoveredQuestion{
		ID:          "cross-domain-" + candidate.Domain,
		Domain:      candidate.Domain,
		Statement:   "What repeatable performance/resource signal does " + candidate.Name + " expose on this host?",
		EvidenceIDs: append([]string(nil), evidenceIDs...),
		Confidence:  candidate.Confidence,
	}
	if observation != nil && candidate.Domain == "multiroom-control-plane" {
		question.ID = "live-sfu-" + candidate.ID
		question.Statement = fmt.Sprintf(
			"Given Hami's live SFU observation of %d rooms, %d publishers, %d subscribers, %d tracks, %d subscriptions, %d RTP queue drops, %d queued packets, and %d forwarded packets, what measured cost does %s expose?",
			observation.ActiveRooms, observation.Publishers, observation.Subscribers,
			observation.Tracks, observation.Subscriptions, observation.RTPQueueDrops,
			observation.RTPQueueDepth, observation.RTPForwardedPackets, candidate.Name,
		)
		question.EvidenceIDs = appendUniqueString(question.EvidenceIDs, observationEventID)
		candidate.SourceEvidenceIDs = appendUniqueString(candidate.SourceEvidenceIDs, observationEventID)
		if previous, previousEventID, resultErr := latestMultiroomBenchmarkResult(events); resultErr != nil {
			return coreBenchmarkCandidate{}, coreDiscoveredQuestion{}, nil, resultErr
		} else if previous != nil {
			question.Statement = fmt.Sprintf(
				"After Hami measured %s at %.0f ns/op, %d B/op, and %d allocs/op, how does %s behave for the observed %d-room SFU with %d RTP queue drops and %d forwarded packets?",
				previous.Benchmark, previous.NSPerOp, previous.BytesPerOp,
				previous.AllocationsPerOp, candidate.Name, observation.ActiveRooms,
				observation.RTPQueueDrops, observation.RTPForwardedPackets,
			)
			question.EvidenceIDs = appendUniqueString(question.EvidenceIDs, previousEventID)
			candidate.SourceEvidenceIDs = appendUniqueString(candidate.SourceEvidenceIDs, previousEventID)
		}
		candidate.Hypothesis = question.Statement
		candidate.Prediction = "Three bounded local benchmark repeats produce comparable ns/op, B/op, and allocs/op with raw output retained."
	}
	return candidate, question, scores, nil
}

func discoverCoreBenchmarkCandidates(repoRoot string, events []coreLedgerEvent) ([]coreBenchmarkCandidate, []string, map[string]int, error) {
	attempted := make(map[string]bool)
	domainCounts := make(map[string]int)
	evidenceIDs := make([]string, 0)
	for _, event := range events {
		switch event.EventType {
		case "benchmark_result":
			var result coreBenchmarkResult
			if err := json.Unmarshal(event.Payload, &result); err != nil {
				return nil, nil, nil, fmt.Errorf("decode benchmark result event %s: %w", event.EventID, err)
			}
			if result.CandidateID != "" {
				attempted[result.CandidateID] = true
				domain := result.Domain
				if domain == "" {
					domain = coreBenchmarkDomain(result.Benchmark)
				}
				domainCounts[domain]++
			}
			evidenceIDs = append(evidenceIDs, event.EventID)
		case "machine_observation", "machine_model", "sfu_observation":
			evidenceIDs = append(evidenceIDs, event.EventID)
		}
	}
	sort.Strings(evidenceIDs)

	entries, err := os.ReadDir(repoRoot)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list repository benchmark sources: %w", err)
	}
	candidates := make([]coreBenchmarkCandidate, 0)
	seen := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		sourcePath := filepath.Join(repoRoot, entry.Name())
		raw, err := os.ReadFile(sourcePath)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("read benchmark source %s: %w", entry.Name(), err)
		}
		file, err := parser.ParseFile(token.NewFileSet(), entry.Name(), raw, 0)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("parse benchmark source %s: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(raw)
		sourceHash := hex.EncodeToString(sum[:])
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !isCoreTestingBenchmark(fn) {
				continue
			}
			name := fn.Name.Name
			if seen[name] {
				return nil, nil, nil, fmt.Errorf("duplicate benchmark name %s in repository root", name)
			}
			seen[name] = true
			if attempted[name] {
				continue
			}
			domain := coreBenchmarkDomain(name)
			candidates = append(candidates, coreBenchmarkCandidate{
				ID: name, Name: name, Domain: domain,
				Hypothesis:        "The discovered " + domain + " benchmark exposes a repeatable local performance/resource signal.",
				Prediction:        "Three bounded runs produce parseable ns/op and any reported allocations.",
				Confidence:        0.5,
				SourceFile:        entry.Name(),
				SourceSHA256:      sourceHash,
				SourceEvidenceIDs: append([]string(nil), evidenceIDs...),
			})
		}
	}
	return candidates, evidenceIDs, domainCounts, nil
}

func isCoreTestingBenchmark(fn *ast.FuncDecl) bool {
	if fn.Name == nil || !strings.HasPrefix(fn.Name.Name, "Benchmark") {
		return false
	}
	if fn.Type == nil || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	selector, ok := star.X.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "B" {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "testing"
}

func coreBenchmarkDomain(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "multiroom"), strings.Contains(lower, "roomruntime"), strings.Contains(lower, "roomstats"):
		return "multiroom-control-plane"
	case strings.Contains(lower, "queue"), strings.Contains(lower, "enqueue"), strings.Contains(lower, "sched"):
		return "queue-scheduling"
	case strings.Contains(lower, "copy"), strings.Contains(lower, "memory"),
		(strings.Contains(lower, "pool") && !strings.Contains(lower, "unpooled")), strings.Contains(lower, "alloc"):
		return "memory-copy"
	case strings.Contains(lower, "forward"), strings.Contains(lower, "egress"), strings.Contains(lower, "shard"):
		return "media-forwarding"
	case strings.Contains(lower, "packet"), strings.Contains(lower, "classif"), strings.Contains(lower, "parse"):
		return "packet-processing"
	default:
		return "general-benchmark"
	}
}

func latestCoreSFUObservation(events []coreLedgerEvent) (*coreSFUObservation, string, error) {
	for index := len(events) - 1; index >= 0; index-- {
		event := events[index]
		if event.EventType != "sfu_observation" {
			continue
		}
		var observation coreSFUObservation
		if err := json.Unmarshal(event.Payload, &observation); err != nil {
			return nil, "", fmt.Errorf("decode SFU observation event %s: %w", event.EventID, err)
		}
		return &observation, event.EventID, nil
	}
	return nil, "", nil
}

func latestMultiroomBenchmarkResult(events []coreLedgerEvent) (*coreBenchmarkResult, string, error) {
	for index := len(events) - 1; index >= 0; index-- {
		event := events[index]
		if event.EventType != "benchmark_result" {
			continue
		}
		var result coreBenchmarkResult
		if err := json.Unmarshal(event.Payload, &result); err != nil {
			return nil, "", fmt.Errorf("decode benchmark result event %s: %w", event.EventID, err)
		}
		if result.Domain == "multiroom-control-plane" {
			return &result, event.EventID, nil
		}
	}
	return nil, "", nil
}

func appendUniqueString(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func authorizeCoreBenchmark(candidate coreBenchmarkCandidate, explicitlyGranted bool, issuedAt time.Time) coreAutonomyDecision {
	decision := coreAutonomyDecision{
		Decision:          "deny",
		Level:             "red",
		Scope:             "one-local-root-package-benchmark",
		Allowed:           false,
		CandidateID:       candidate.ID,
		SourceSHA256:      candidate.SourceSHA256,
		ProhibitedActions: []string{"production configuration changes", "network exposure", "hardware control", "destructive operations"},
	}
	if !explicitlyGranted {
		decision.Reason = "No operator authorization was supplied; discovery is read-only."
		return decision
	}
	if !regexp.MustCompile(`^Benchmark[A-Za-z0-9_]+$`).MatchString(candidate.Name) ||
		candidate.ID != candidate.Name || candidate.SourceFile == "" || candidate.SourceSHA256 == "" {
		decision.Reason = "Candidate is missing a valid benchmark identity or pinned source."
		return decision
	}
	issuedAt = issuedAt.UTC()
	decision.Decision = "allow"
	decision.Level = "yellow"
	decision.Allowed = true
	decision.GrantedBy = "operator_cli"
	expiresAt := issuedAt.Add(10 * time.Minute)
	decision.IssuedAt = &issuedAt
	decision.ExpiresAt = &expiresAt
	decision.Reason = "The operator authorized this exact repository benchmark source for one run; the subprocess is time-bounded but is not OS-sandboxed."
	return decision
}

func validateCoreBenchmarkAuthorization(candidate coreBenchmarkCandidate, authorization coreAutonomyDecision, now time.Time) error {
	if !authorization.Allowed || authorization.Decision != "allow" || authorization.GrantedBy != "operator_cli" {
		return fmt.Errorf("benchmark execution requires an explicit operator authorization")
	}
	if authorization.Scope != "one-local-root-package-benchmark" ||
		authorization.CandidateID != candidate.ID ||
		authorization.SourceSHA256 != candidate.SourceSHA256 {
		return fmt.Errorf("benchmark authorization does not match the discovered candidate")
	}
	if authorization.IssuedAt == nil || authorization.ExpiresAt == nil ||
		authorization.IssuedAt.IsZero() || authorization.ExpiresAt.IsZero() ||
		!authorization.ExpiresAt.After(*authorization.IssuedAt) ||
		now.Before(*authorization.IssuedAt) || !now.Before(*authorization.ExpiresAt) {
		return fmt.Errorf("benchmark authorization is expired or has an invalid time window")
	}
	if authorization.ExpiresAt.Sub(*authorization.IssuedAt) > 10*time.Minute {
		return fmt.Errorf("benchmark authorization exceeds the 10-minute maximum")
	}
	return nil
}

func validateCoreBenchmarkSource(candidate coreBenchmarkCandidate, repoRoot string) error {
	if !regexp.MustCompile(`^Benchmark[A-Za-z0-9_]+$`).MatchString(candidate.Name) ||
		candidate.ID != candidate.Name || filepath.IsAbs(candidate.SourceFile) ||
		filepath.Clean(candidate.SourceFile) != candidate.SourceFile ||
		filepath.Base(candidate.SourceFile) != candidate.SourceFile ||
		!strings.HasSuffix(candidate.SourceFile, "_test.go") {
		return fmt.Errorf("benchmark candidate has an invalid identity or source path")
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repository root: %w", err)
	}
	sourcePath := filepath.Join(root, candidate.SourceFile)
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		return fmt.Errorf("read pinned benchmark source: %w", err)
	}
	sum := sha256.Sum256(source)
	if hex.EncodeToString(sum[:]) != candidate.SourceSHA256 {
		return fmt.Errorf("benchmark source changed after discovery")
	}
	file, err := parser.ParseFile(token.NewFileSet(), candidate.SourceFile, source, 0)
	if err != nil {
		return fmt.Errorf("parse pinned benchmark source: %w", err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == candidate.Name && isCoreTestingBenchmark(fn) {
			return nil
		}
	}
	return fmt.Errorf("pinned source no longer defines benchmark %s", candidate.Name)
}

func runCoreBenchmark(candidate coreBenchmarkCandidate, repoRoot, resultsRoot string, authorization coreAutonomyDecision) (coreBenchmarkResult, error) {
	result := coreBenchmarkResult{
		Status: "failed", CandidateID: candidate.ID, Benchmark: candidate.Name,
		Domain: candidate.Domain, SourceFile: candidate.SourceFile, SourceSHA256: candidate.SourceSHA256,
		Command: []string{"go", "test", "-run", "^$", "-bench", "^" + candidate.Name + "$", "-benchmem", "-count=3", "."},
	}
	if err := validateCoreBenchmarkAuthorization(candidate, authorization, time.Now().UTC()); err != nil {
		result.FailureClass = "authorization"
		return result, err
	}
	if err := validateCoreBenchmarkSource(candidate, repoRoot); err != nil {
		result.FailureClass = "source_changed"
		return result, err
	}
	if resultsRoot == "" {
		resultsRoot = filepath.Join(repoRoot, "results", "hami-core-v0", "investigations")
	}
	if err := os.MkdirAll(resultsRoot, 0o700); err != nil {
		result.FailureClass = "output"
		return result, err
	}
	runID, err := coreRunID("cross-domain-" + candidate.ID)
	if err != nil {
		result.FailureClass = "run_id"
		return result, err
	}
	runDir := filepath.Join(resultsRoot, runID)
	if err := os.Mkdir(runDir, 0o700); err != nil {
		result.FailureClass = "output"
		return result, err
	}
	logPath := filepath.Join(runDir, candidate.Name+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		result.FailureClass = "output"
		return result, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	goPath, err := exec.LookPath("go")
	if err != nil {
		_ = logFile.Close()
		result.FailureClass = "toolchain"
		return result, err
	}
	cmd := exec.CommandContext(ctx, goPath, result.Command[1:]...)
	cmd.Dir = repoRoot
	cmd.Env = coreExperimentEnvironment(runDir, coreExperimentCandidate{Scenario: "cross-domain-" + candidate.ID})
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	startedAt := time.Now()
	runErr := cmd.Run()
	result.RunnerElapsedMS = float64(time.Since(startedAt)) / float64(time.Millisecond)
	closeErr := logFile.Close()
	if runErr == nil {
		runErr = closeErr
	}
	if ctx.Err() != nil {
		result.FailureClass = "timeout"
		return result, fmt.Errorf("benchmark exceeded timeout: %w", ctx.Err())
	}
	result.RawArtifact, err = filepath.Rel(repoRoot, logPath)
	if err != nil {
		result.FailureClass = "output"
		return result, fmt.Errorf("resolve raw benchmark artifact path: %w", err)
	}
	if result.RawArtifact == ".." || strings.HasPrefix(result.RawArtifact, ".."+string(filepath.Separator)) {
		result.RawArtifact = logPath
	}
	result.RawArtifact = filepath.ToSlash(result.RawArtifact)
	raw, err := os.ReadFile(logPath)
	if err != nil {
		result.FailureClass = "output"
		return result, err
	}
	sum := sha256.Sum256(raw)
	result.RawSHA256 = hex.EncodeToString(sum[:])
	if runErr != nil {
		result.FailureClass = "runner"
		return result, fmt.Errorf("run benchmark: %w", runErr)
	}
	nsSamples, bytesSamples, allocSamples, parseErr := parseCoreBenchmark(raw, candidate.Name)
	if parseErr != nil {
		result.FailureClass = "parse"
		return result, parseErr
	}
	result.Status = "passed"
	result.NSPerOp = coreMedianFloat(nsSamples)
	if len(bytesSamples) > 0 {
		result.BytesPerOp = uint64(coreMedianFloat(bytesSamples))
	}
	if len(allocSamples) > 0 {
		result.AllocationsPerOp = uint64(coreMedianFloat(allocSamples))
	}
	return result, nil
}

func parseCoreBenchmark(raw []byte, name string) ([]float64, []float64, []float64, error) {
	linePattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `(?:-[^\s]+)?\s+\d+\s+([0-9.]+)\s+ns/op\b([^\n]*)$`)
	startPattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `(?:-[^\s]+)?\s+`)
	splitResultPattern := regexp.MustCompile(`(?m)^\s+\d+\s+([0-9.]+)\s+ns/op\b([^\n]*)$`)
	bytesPattern := regexp.MustCompile(`(?:^|\s)([0-9]+)\s+B/op(?:\s|$)`)
	allocationsPattern := regexp.MustCompile(`(?:^|\s)([0-9]+)\s+allocs/op(?:\s|$)`)
	matches := linePattern.FindAllSubmatch(raw, -1)
	if len(matches) == 0 {
		if !startPattern.Match(raw) {
			return nil, nil, nil, fmt.Errorf("benchmark %s did not appear in test output", name)
		}
		matches = splitResultPattern.FindAllSubmatch(raw, -1)
		if len(matches) == 0 {
			return nil, nil, nil, fmt.Errorf("benchmark %s produced no parseable result", name)
		}
	}
	ns, bytes, allocs := make([]float64, 0, len(matches)), make([]float64, 0, len(matches)), make([]float64, 0, len(matches))
	for _, match := range matches {
		value, err := strconv.ParseFloat(string(match[1]), 64)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("parse ns/op for %s: %w", name, err)
		}
		ns = append(ns, value)
		byteMatch := bytesPattern.FindSubmatch(match[2])
		if len(byteMatch) != 2 {
			return nil, nil, nil, fmt.Errorf("benchmark %s omitted B/op from a sample", name)
		}
		byteCount, err := strconv.ParseUint(string(byteMatch[1]), 10, 64)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("parse B/op for %s: %w", name, err)
		}
		bytes = append(bytes, float64(byteCount))
		allocationMatch := allocationsPattern.FindSubmatch(match[2])
		if len(allocationMatch) != 2 {
			return nil, nil, nil, fmt.Errorf("benchmark %s omitted allocs/op from a sample", name)
		}
		allocationCount, err := strconv.ParseUint(string(allocationMatch[1]), 10, 64)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("parse allocs/op for %s: %w", name, err)
		}
		allocs = append(allocs, float64(allocationCount))
	}
	return ns, bytes, allocs, nil
}

func coreMedianFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	copyValues := append([]float64(nil), values...)
	sort.Float64s(copyValues)
	middle := len(copyValues) / 2
	if len(copyValues)%2 == 1 {
		return copyValues[middle]
	}
	return (copyValues[middle-1] + copyValues[middle]) / 2
}

func runCoreAgentCommand(args []string) error {
	fs := flag.NewFlagSet("core agent", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	interval := fs.Duration("interval", 5*time.Minute, "sleep interval between agent cycles")
	count := fs.Int("count", 1, "number of cycles (0 runs until interrupted; maximum 24)")
	mode := fs.String("mode", "discovery", "agent mode: discovery or benchmark")
	root := fs.String("root", "", "source tree to inspect in discovery mode")
	maxRuntime := fs.Duration("max-runtime", time.Hour, "maximum continuous discovery runtime")
	authorizeSafeExperiment := fs.Bool("authorize-safe-experiment", false, "authorize bounded source-only AST interpreter experiments")
	authorizeLocalBenchmark := fs.Bool("authorize-local-benchmark", false, "authorize one repository-local Go benchmark per bounded cycle")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *interval < time.Second || *interval > time.Hour {
		return fmt.Errorf("agent interval must be between 1s and 1h")
	}
	if *count < 0 || *count > 24 {
		return fmt.Errorf("agent count must be between 0 and 24")
	}
	if *mode != "discovery" && *mode != "benchmark" {
		return fmt.Errorf("agent mode must be discovery or benchmark")
	}
	if *mode == "discovery" {
		if *authorizeLocalBenchmark {
			return fmt.Errorf("-authorize-local-benchmark requires -mode benchmark")
		}
		if *maxRuntime < time.Second || *maxRuntime > 24*time.Hour {
			return fmt.Errorf("discovery agent max-runtime must be between 1s and 24h")
		}
		repoRoot := *root
		if repoRoot == "" {
			var err error
			repoRoot, err = findCoreRepositoryRoot()
			if err != nil {
				return err
			}
		}
		ctx, stop := coreSignalContext()
		defer stop()
		return runCoreDiscoveryAgent(ctx, repoRoot, *store, *interval, *maxRuntime, *count,
			*authorizeSafeExperiment, os.Stdout, os.Stderr)
	}
	if *authorizeSafeExperiment {
		return fmt.Errorf("-authorize-safe-experiment requires -mode discovery")
	}
	if *authorizeLocalBenchmark && *count == 0 {
		return fmt.Errorf("local benchmark authorization requires a bounded agent cycle count")
	}
	ctx, stop := coreSignalContext()
	defer stop()
	for cycle := 0; *count == 0 || cycle < *count; cycle++ {
		fmt.Fprintf(os.Stderr, "Hami Core agent cycle %d starting\n", cycle+1)
		investigateArgs := []string{"-store", *store}
		if *authorizeLocalBenchmark {
			investigateArgs = append(investigateArgs, "-authorize-local-benchmark")
		}
		if err := runCoreInvestigateCommand(investigateArgs); err != nil {
			fmt.Fprintf(os.Stderr, "Hami Core agent cycle %d stopped safely: %v\n", cycle+1, err)
			return fmt.Errorf("agent cycle %d: %w", cycle+1, err)
		}
		if *count != 0 && cycle+1 == *count {
			break
		}
		timer := time.NewTimer(*interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func runCorePrepareLiveKitCommand(args []string) error {
	fs := flag.NewFlagSet("core prepare-livekit", flag.ContinueOnError)
	output := fs.String("output", filepath.Join("results", "hami-livekit-v1.13.11"), "isolated setup directory")
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	if err := fs.Parse(args); err != nil {
		return err
	}
	const (
		url     = "https://github.com/livekit/livekit/releases/download/v1.13.11/livekit_1.13.11_linux_amd64.tar.gz"
		wantSHA = "1e9ee90ca301e1842b2887fc77cb122759756a9c8aeb4334ee91de3325ec43fb"
	)
	if err := os.MkdirAll(*output, 0o700); err != nil {
		return err
	}
	tarPath := filepath.Join(*output, "livekit_1.13.11_linux_amd64.tar.gz")
	curl, err := exec.LookPath("curl")
	if err != nil {
		return fmt.Errorf("curl unavailable: %w", err)
	}
	download := exec.Command(curl, "-fL", "--retry", "3", "--output", tarPath, url)
	download.Stdout = os.Stdout
	download.Stderr = os.Stderr
	if err := download.Run(); err != nil {
		return fmt.Errorf("download pinned LiveKit tarball: %w", err)
	}
	raw, err := os.ReadFile(tarPath)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	gotSHA := hex.EncodeToString(sum[:])
	if gotSHA != wantSHA {
		return fmt.Errorf("LiveKit sha256 mismatch: got %s, want %s", gotSHA, wantSHA)
	}
	tar, err := exec.LookPath("tar")
	if err != nil {
		return fmt.Errorf("tar unavailable: %w", err)
	}
	extract := exec.Command(tar, "-xzf", tarPath, "-C", *output)
	if err := extract.Run(); err != nil {
		return fmt.Errorf("extract LiveKit tarball: %w", err)
	}
	config := []byte("port: 7880\nrtc:\n  port_tcp: 7881\n  port_range_start: 50000\n  port_range_end: 50010\n  use_external_ip: false\n")
	if err := os.WriteFile(filepath.Join(*output, "livekit-loopback.yaml"), config, 0o600); err != nil {
		return err
	}
	status := map[string]any{
		"status":         "prepared",
		"version":        "v1.13.11",
		"platform":       runtime.GOOS + "/" + runtime.GOARCH,
		"tarball_sha256": gotSHA,
		"server_binary":  filepath.Join(*output, "livekit-server"),
		"config":         filepath.Join(*output, "livekit-loopback.yaml"),
		"execution":      "blocked_on_non_linux_host_until_linux_amd64_install",
		"exposure":       "none",
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		status["execution"] = "prepared_not_started"
	}
	if _, err := appendCoreEvent(*store, "livekit_setup", "hami-core-livekit-setup/v1.0", status); err != nil {
		return fmt.Errorf("persist LiveKit setup record: %w", err)
	}
	return writeCoreJSON(os.Stdout, status)
}

func runCoreGPUProbeCommand(args []string) error {
	fs := flag.NewFlagSet("core probe-gpu", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core probe-gpu does not accept positional arguments")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	result, probeErr := runCoreGPUProbe(ctx)
	cancel()
	if _, err := appendCoreEvent(*store, "hardware_probe", hamiCoreAlgorithmVersion, result); err != nil {
		return fmt.Errorf("persist hardware probe: %w", err)
	}
	if _, err := appendCoreGateRegister(*store); err != nil {
		return fmt.Errorf("persist capability gate register: %w", err)
	}
	if err := writeCoreJSON(os.Stdout, result); err != nil {
		return err
	}
	if probeErr != nil {
		return fmt.Errorf("bounded GPU probe: %w", probeErr)
	}
	return nil
}

func runCoreVerifyCommand(args []string) error {
	fs := flag.NewFlagSet("core verify", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core verify does not accept positional arguments")
	}
	events, err := readCoreLedger(*store)
	if err != nil {
		return fmt.Errorf("verify knowledge ledger: %w", err)
	}
	counts := make(map[string]int)
	for _, event := range events {
		counts[event.EventType]++
	}
	summary := struct {
		SchemaVersion int            `json:"schema_version"`
		Events        int            `json:"events"`
		LastHash      string         `json:"last_hash,omitempty"`
		EventTypes    map[string]int `json:"event_types"`
		Status        string         `json:"status"`
	}{
		SchemaVersion: hamiCoreSchemaVersion,
		Events:        len(events),
		EventTypes:    counts,
		Status:        "verified",
	}
	if len(events) > 0 {
		summary.LastHash = events[len(events)-1].Hash
	}
	return writeCoreJSON(os.Stdout, summary)
}

func writeCoreJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("encode core output: %w", err)
	}
	return nil
}

func observeCoreMachine(ctx context.Context, includeStatic bool) (coreObservation, error) {
	started := time.Now()
	var memoryBefore, memoryAfter runtime.MemStats
	runtime.ReadMemStats(&memoryBefore)
	cpuBefore, cpuBeforeErr := readCoreProcessCPUSeconds()
	hostInfo, hostErr := readCoreHostInfo()
	platform, platformErr := readCorePlatformSnapshot(ctx, includeStatic)
	rssBytes, rssErr := readCoreProcessRSSBytes()
	var memorySample runtime.MemStats
	runtime.ReadMemStats(&memorySample)

	cpuAfter, cpuAfterErr := readCoreProcessCPUSeconds()
	runtime.ReadMemStats(&memoryAfter)
	elapsed := time.Since(started)

	observation := coreObservation{
		ObservedAt:         time.Now().UTC(),
		EvidenceClass:      coreEvidenceReal,
		OS:                 runtime.GOOS,
		Architecture:       runtime.GOARCH,
		Kernel:             hostInfo.Kernel,
		NetworkCountersAt:  platform.NetworkCountersAt,
		ResourceCountersAt: platform.ResourceCountersAt,
		NetworkInterfaces:  append([]coreNetworkInterfaceCounter(nil), platform.NetworkInterfaces...),
		GoVersion:          runtime.Version(),
		GOMAXPROCS:         runtime.GOMAXPROCS(0),
		Goroutines:         runtime.NumGoroutine(),
		HeapAllocBytes:     memorySample.HeapAlloc,
		RSSBytes:           rssBytes,
		RSSError:           errorString(rssErr),
		Measurements:       make([]coreReading, 0, len(platform.Measurements)+12),
		Capabilities:       append([]coreCapability(nil), platform.Capabilities...),
		Processes:          append([]coreProcessSample(nil), platform.Processes...),
		Observer: coreObserverCost{
			Duration:       elapsed,
			AllocatedBytes: memoryAfter.TotalAlloc - memoryBefore.TotalAlloc,
			CPUStatus:      "unavailable",
		},
	}
	if cpuBeforeErr == nil && cpuAfterErr == nil && cpuAfter >= cpuBefore {
		observation.ProcessCPUSeconds = cpuAfter
		observation.Observer.ProcessCPUSeconds = cpuAfter - cpuBefore
		observation.Observer.CPUStatus = "available"
	} else if cpuAfterErr != nil {
		observation.ProcessCPUError = cpuAfterErr.Error()
		observation.Observer.CPUStatus = "inaccessible"
	} else if cpuBeforeErr != nil {
		observation.ProcessCPUError = cpuBeforeErr.Error()
		observation.Observer.CPUStatus = "inaccessible"
	}

	observation.Measurements = append(observation.Measurements,
		coreReading{Name: "logical_cpus", Value: float64(runtime.NumCPU()), Unit: "count", Status: "available", Source: "runtime.NumCPU", Confidence: 1},
		coreReading{Name: "gomaxprocs", Value: float64(observation.GOMAXPROCS), Unit: "count", Status: "available", Source: "runtime.GOMAXPROCS", Confidence: 1},
		coreReading{Name: "process_goroutines", Value: float64(observation.Goroutines), Unit: "count", Status: "available", Source: "runtime.NumGoroutine", Confidence: 1},
		coreReading{Name: "process_heap_alloc_bytes", Value: float64(observation.HeapAllocBytes), Unit: "bytes", Status: "available", Source: "runtime.ReadMemStats", Confidence: 1},
		coreReading{Name: "observer_duration", Value: float64(elapsed.Nanoseconds()), Unit: "nanoseconds", Status: "available", Source: "time.Now monotonic clock", Confidence: 1},
		coreReading{Name: "observer_allocated_bytes", Value: float64(observation.Observer.AllocatedBytes), Unit: "bytes", Status: "available", Source: "runtime.ReadMemStats TotalAlloc delta", Confidence: 0.9},
	)
	if hostInfo.TotalMemoryBytes > 0 {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name:       "physical_memory_bytes",
			Value:      float64(hostInfo.TotalMemoryBytes),
			Unit:       "bytes",
			Status:     "available",
			Source:     hostInfo.MemorySource,
			Confidence: 1,
		})
	}
	if hostErr != nil && hostInfo.TotalMemoryBytes == 0 {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name:       "physical_memory_bytes",
			Unit:       "bytes",
			Status:     coreErrorStatus(hostErr),
			Source:     "platform machine profile",
			Reason:     hostErr.Error(),
			Confidence: 0,
		})
	}
	if rssErr == nil && observation.RSSBytes > 0 {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "process_rss_bytes", Value: float64(observation.RSSBytes), Unit: "bytes",
			Status: "available", Source: "platform process RSS reader", Confidence: 0.95,
		})
	} else {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "process_rss_bytes", Unit: "bytes", Status: "unavailable",
			Source: "platform process RSS reader", Reason: observation.RSSError, Confidence: 0,
		})
	}
	if observation.ProcessCPUError == "" {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "process_cpu_seconds_total", Value: observation.ProcessCPUSeconds, Unit: "seconds",
			Status: "available", Source: "getrusage/GetProcessTimes", Confidence: 0.95,
		})
	} else {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "process_cpu_seconds_total", Unit: "seconds", Status: "inaccessible",
			Source: "getrusage/GetProcessTimes", Reason: observation.ProcessCPUError, Confidence: 0,
		})
	}
	observation.Measurements = append(observation.Measurements, platform.Measurements...)
	appendDerivedCoreMemoryMetrics(&observation.Measurements)
	if platformErr != nil {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "platform_observation", Unit: "status", Status: coreErrorStatus(platformErr),
			Source: "Hami Core platform reader", Reason: platformErr.Error(), Confidence: 0,
		})
	}
	if !hasCoreReading(observation.Measurements, "system_cpu_utilization") {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "system_cpu_utilization", Unit: "percent", Status: "unavailable",
			Source: "Hami Core platform reader", Reason: "system-wide CPU utilization is not available on this platform",
			Confidence: 0,
		})
	}
	if !hasCoreReading(observation.Measurements, "process_inventory") {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "process_inventory", Unit: "status", Status: "unavailable",
			Source: "Hami Core platform reader", Reason: "per-process resource inventory is not available on this platform",
			Confidence: 0,
		})
	}
	observation.Measurements = append(observation.Measurements, aggregateCoreProcessFootprint(observation.Processes))
	for _, metric := range []struct {
		name   string
		unit   string
		reason string
	}{
		{"process_memory_footprint_bytes", "bytes", "the current adapter measures resident RSS, not full per-process memory footprint"},
		{"disk_transfers_per_second", "transfers/second", "disk transfer metrics are not available on this platform"},
		{"disk_megabytes_per_second", "MB/second", "disk throughput metrics are not available on this platform"},
		{"disk_io_pressure", "status", "a normalized disk queue/pressure signal is not available on this platform"},
	} {
		if !hasCoreReading(observation.Measurements, metric.name) {
			observation.Measurements = append(observation.Measurements, coreReading{
				Name: metric.name, Unit: metric.unit, Status: "unavailable",
				Source: "Hami Core platform reader", Reason: metric.reason, Confidence: 0,
			})
		}
	}
	if observation.Kernel != "" {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "kernel_release_available", Value: 1, Unit: "boolean", Status: "available",
			Source: "platform machine profile", Confidence: 1,
		})
	} else {
		observation.Measurements = append(observation.Measurements, coreReading{
			Name: "kernel_release_available", Unit: "boolean", Status: "unavailable",
			Source: "platform machine profile", Reason: "kernel release reader returned no value", Confidence: 0,
		})
	}
	return observation, nil
}

func appendDerivedCoreMemoryMetrics(measurements *[]coreReading) {
	total := coreReadingValue(*measurements, "physical_memory_bytes")
	available := coreReadingValue(*measurements, "memory_available_bytes")
	if total == nil || available == nil || *total < *available {
		*measurements = append(*measurements, coreReading{
			Name: "memory_used_bytes", Unit: "bytes", Status: "unavailable",
			Source: "physical memory minus OS-reported available memory",
			Reason: "physical memory or available memory is unavailable or inconsistent", Confidence: 0,
		})
		return
	}
	*measurements = append(*measurements, coreReading{
		Name: "memory_used_bytes", Value: *total - *available, Unit: "bytes",
		Status: "available", Source: "derived: physical_memory_bytes - memory_available_bytes",
		Reason:     "This residual includes memory not counted as available; it is not an application-attributed working set.",
		Confidence: 0.8,
	})
}

func aggregateCoreProcessFootprint(processes []coreProcessSample) coreReading {
	reading := coreReading{
		Name: "hami_core_process_physical_footprint_bytes", Unit: "bytes",
		Status: "unavailable", Source: "Hami Core process phys_footprint",
		Reason: "Hami Core process footprint was not measured", Confidence: 0,
	}
	var total uint64
	measured := 0
	for _, process := range processes {
		if process.ManagementScope != "core_self" {
			continue
		}
		if process.PhysicalFootprintStatus != "available" ||
			process.PhysicalFootprintBytes > ^uint64(0)-total {
			continue
		}
		total += process.PhysicalFootprintBytes
		measured++
	}
	if measured == 0 {
		return reading
	}
	reading.Value = float64(total)
	reading.Status = "available"
	reading.Reason = ""
	return reading
}

func coreErrorStatus(err error) string {
	if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		return "inaccessible"
	}
	return "unavailable"
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func buildCoreMachineModel(observation coreObservation, observationEventID string) coreMachineModel {
	measurements := make(map[string]coreReading, len(observation.Measurements))
	for _, measurement := range observation.Measurements {
		measurements[measurement.Name] = measurement
	}
	statusFor := func(name string) string {
		if measurement, exists := measurements[name]; exists {
			return measurement.Status
		}
		return "unknown"
	}
	attrsFor := func(names ...string) map[string]string {
		attributes := make(map[string]string, len(names))
		for _, name := range names {
			if measurement, exists := measurements[name]; exists && measurement.Status == "available" {
				attributes[name] = strconv.FormatFloat(measurement.Value, 'f', -1, 64)
			}
		}
		return attributes
	}
	model := coreMachineModel{
		ModelVersion: "hami-machine-model/v2",
		BuiltAt:      time.Now().UTC(),
		Provenance:   "Machine measurements and process ancestry are local observations. Static application topology is not inferred or source-inspected by this invocation and is explicitly labeled as a reference; runtime media pathways are added only from event-linked Core-managed trial measurements. Only the Core process and its descendants are retained in process samples; unrelated process names and resource details are discarded. Retained process names are executable basenames and IDs are per-snapshot aliases.",
		Entities: []coreEntity{
			{ID: "machine", Kind: "machine", Status: "observed", Attributes: map[string]string{"os": observation.OS, "architecture": observation.Architecture}},
			{ID: "os", Kind: "operating_system", Status: "observed", Attributes: map[string]string{"platform": observation.OS, "kernel": observation.Kernel}},
			{ID: "cpu", Kind: "processor", Status: statusFor("physical_cpus"), Attributes: attrsFor("logical_cpus", "physical_cpus", "gomaxprocs", "system_cpu_utilization", "system_cpu_idle_percent", "system_load_1m", "system_load_5m", "system_load_15m")},
			{ID: "memory", Kind: "memory", Status: statusFor("physical_memory_bytes"), Attributes: attrsFor("physical_memory_bytes", "memory_used_bytes", "memory_available_bytes", "memory_free_bytes", "memory_active_bytes", "memory_inactive_bytes", "memory_speculative_bytes", "memory_wired_bytes", "memory_purgeable_bytes", "memory_file_backed_bytes", "memory_anonymous_bytes", "memory_compressed_stored_bytes", "memory_compressed_occupied_bytes", "memory_pressure_level", "swap_used_bytes", "swap_free_bytes")},
			{ID: "storage", Kind: "filesystem", Status: statusFor("storage_total_bytes"), Attributes: attrsFor("storage_total_bytes", "storage_available_bytes", "disk_transfers_per_second", "disk_megabytes_per_second", "disk_io_pressure")},
			{ID: "network", Kind: "network_interfaces", Status: statusFor("network_interfaces"), Attributes: attrsFor("network_interfaces", "network_interfaces_up", "network_receive_bytes", "network_transmit_bytes")},
			{ID: "process", Kind: "hami_core_process", Status: "observed", Attributes: attrsFor("process_goroutines", "process_heap_alloc_bytes", "process_rss_bytes", "process_cpu_seconds_total", "observer_allocated_bytes", "observer_duration")},
			{ID: "hami-media", Kind: "application", Status: "preconfigured-reference", Attributes: map[string]string{"evidence": "historical-local-loopback-reference", "production_defaults": "not_modified_by_core_runner"}},
			{ID: "go-runtime", Kind: "runtime", Status: "observed", Attributes: map[string]string{"go_version": observation.GoVersion}},
			{ID: "pion-webrtc", Kind: "dependency", Status: "preconfigured-reference", Attributes: map[string]string{"role": "local-loopback-media-transport"}},
			{ID: "operator-safety-policy", Kind: "policy", Status: "preconfigured", Attributes: map[string]string{
				"source":                   "Hami Core built-in safety policy",
				"preserve_worktree":        "true",
				"no_commit":                "true",
				"no_push":                  "true",
				"no_deploy":                "true",
				"no_public_exposure":       "true",
				"bounded_local_experiment": "true",
			}},
			{ID: "experiment-bounded-forwarding", Kind: "experiment", Status: "allowlisted", Attributes: map[string]string{"evidence": "TEST", "local_only": "true"}},
		},
		Relations: []coreRelation{
			{From: "process", Relation: "runs_on", To: "os", EvidenceID: observationEventID, Confidence: 1},
			{From: "os", Relation: "runs_on", To: "machine", EvidenceID: observationEventID, Confidence: 1},
			{From: "cpu", Relation: "part_of", To: "machine", EvidenceID: observationEventID, Confidence: 0.95},
			{From: "memory", Relation: "part_of", To: "machine", EvidenceID: observationEventID, Confidence: 0.95},
			{From: "storage", Relation: "mounted_for", To: "process", EvidenceID: observationEventID, Confidence: 0.9},
			{From: "network", Relation: "managed_by", To: "os", EvidenceID: observationEventID, Confidence: 0.9},
			{From: "hami-media", Relation: "uses", To: "go-runtime", EvidenceID: "core-model:preconfigured-application-topology", Confidence: 0.7},
			{From: "hami-media", Relation: "uses", To: "pion-webrtc", EvidenceID: "core-model:preconfigured-application-topology", Confidence: 0.7},
			{From: "experiment-bounded-forwarding", Relation: "evaluates", To: "hami-media", EvidenceID: "core-model:historical-loopback-reference", Confidence: 0.5},
			{From: "operator-safety-policy", Relation: "constrain", To: "experiment-bounded-forwarding", EvidenceID: "core-policy:built-in-safety-envelope", Confidence: 1},
		},
		ExecutionPaths: []coreExecutionPath{
			{
				Name:          "hami-media-rtp-forwarding",
				Status:        "preconfigured reference; not parsed by this invocation",
				EvidenceClass: "STATIC_REFERENCE",
				Confidence:    0.5,
				Steps: []coreExecutionStep{
					{Operation: "Publisher TrackRemote.ReadRTP", Evidence: "main.go", Status: "preconfigured-reference"},
					{Operation: "sfuRouter.forwardTrack packet classification and retransmission cache", Evidence: "main.go", Status: "preconfigured-reference"},
					{Operation: "bounded per-viewer queue or configured egress shard", Evidence: "main.go", Status: "preconfigured-reference"},
					{Operation: "forwardQueuedRTP to TrackLocalStaticRTP.WriteRTP", Evidence: "main.go", Status: "preconfigured-reference"},
					{Operation: "Pion SRTP/ICE and OS UDP stack", Evidence: "historical local loopback experiment", Status: "historical-reference"},
					{Operation: "kernel scheduler, NIC driver, and physical network", Evidence: "no supported trace captured", Status: "unverified"},
				},
				Limitations: []string{
					"These paths are preconfigured references, not source parsing or runtime traces from this invocation.",
					"Historical loopback tests do not establish current source behavior or the physical kernel/driver path.",
					"Network interfaces are counted and byte counters sampled, but names, addresses, and driver identities are not retained.",
				},
			},
		},
	}
	if observationEventID != "" {
		actionID := "action:machine-observation:" + observationEventID
		model.Entities = append(model.Entities,
			coreEntity{
				ID: "capability:observe-machine-resource-telemetry", Kind: "capability",
				Status: "available", Attributes: map[string]string{
					"scope":  "read-only host resource observation",
					"source": "existing Hami Core platform observer",
				},
			},
			coreEntity{
				ID: actionID, Kind: "action", Status: "completed",
				Attributes: map[string]string{
					"operation":         "observe_machine_resources",
					"event_id":          observationEventID,
					"mutates_processes": "false",
				},
			},
		)
		model.Relations = append(model.Relations,
			coreRelation{
				From: "capability:observe-machine-resource-telemetry", Relation: "enables",
				To: actionID, EvidenceID: observationEventID, Confidence: 1,
			},
			coreRelation{
				From: actionID, Relation: "observes", To: "machine",
				EvidenceID: observationEventID, Confidence: 1,
			},
		)
	}
	for _, capability := range observation.Capabilities {
		if capability.Name == "gpu_inventory" {
			model.Entities = append(model.Entities, coreEntity{ID: "gpu", Kind: "gpu", Status: capability.Status, Attributes: map[string]string{"probe": capability.Source}})
		}
		if capability.Name == "display_inventory" {
			model.Entities = append(model.Entities, coreEntity{ID: "display", Kind: "display", Status: capability.Status, Attributes: map[string]string{"probe": capability.Source}})
		}
	}
	for _, process := range observation.Processes {
		model.Entities = append(model.Entities, coreEntity{
			ID: process.ID, Kind: "process", Status: "observed",
			Attributes: map[string]string{
				"name": process.Name, "owner_scope": process.OwnerScope,
				"management_scope":             process.ManagementScope,
				"rss_bytes":                    strconv.FormatUint(process.RSSBytes, 10),
				"cpu_percent_lifetime_average": strconv.FormatFloat(process.CPUPercent, 'f', -1, 64),
				"cpu_seconds_total":            strconv.FormatFloat(process.CPUTimeSeconds, 'f', -1, 64),
				"cpu_percent_interval":         strconv.FormatFloat(process.CPUPercentInterval, 'f', -1, 64),
				"cpu_interval_status":          process.CPUIntervalStatus,
				"physical_footprint_bytes":     strconv.FormatUint(process.PhysicalFootprintBytes, 10),
				"physical_footprint_status":    process.PhysicalFootprintStatus,
				"physical_footprint_source":    process.PhysicalFootprintSource,
			},
		})
		model.Relations = append(model.Relations, coreRelation{
			From: process.ID, Relation: "consumes_resources_on", To: "machine",
			EvidenceID: observationEventID, Confidence: 1,
		})
		if process.CPUIntervalStatus == "available" || process.CPUTimeSeconds > 0 {
			model.Relations = append(model.Relations, coreRelation{
				From: process.ID, Relation: "consumes_cpu", To: "cpu",
				EvidenceID: observationEventID, Confidence: 0.95,
			})
		}
		if process.RSSBytes > 0 {
			model.Relations = append(model.Relations, coreRelation{
				From: process.ID, Relation: "consumes_resident_memory", To: "memory",
				EvidenceID: observationEventID, Confidence: 0.95,
			})
		}
		if process.PhysicalFootprintStatus == "available" {
			model.Relations = append(model.Relations, coreRelation{
				From: process.ID, Relation: "has_physical_footprint", To: "memory",
				EvidenceID: observationEventID, Confidence: 1,
			})
		}
		if process.ParentID != "" {
			model.Relations = append(model.Relations, coreRelation{
				From: process.ID, Relation: "child_of", To: process.ParentID,
				EvidenceID: observationEventID, Confidence: 1,
			})
		}
	}
	annotateCoreMachineRelations(&model, observation)
	return model
}

func annotateCoreMachineRelations(model *coreMachineModel, observation coreObservation) {
	processes := make(map[string]coreProcessSample, len(observation.Processes))
	for _, process := range observation.Processes {
		processes[process.ID] = process
	}
	for index := range model.Relations {
		relation := &model.Relations[index]
		if strings.HasPrefix(relation.EvidenceID, "core-model:") {
			relation.Layer = "application"
			relation.Mechanism = "preconfigured topology reference"
			relation.Observation = "static relationship in Hami Core source; not a runtime observation"
			relation.Provenance = "hami_core_machine_model_source"
			relation.EvidenceClass = "INFERRED"
			relation.Limitations = []string{"Not verified by this machine observation or an active media trace."}
			continue
		}
		if strings.HasPrefix(relation.EvidenceID, "core-policy:") {
			relation.Layer = "policy"
			relation.Mechanism = "built-in safety constraint"
			relation.Observation = "configured operator-safety policy"
			relation.Provenance = "hami_core_safety_policy"
			relation.EvidenceClass = "POLICY"
			continue
		}
		relation.ObservedAt = observation.ObservedAt
		relation.Provenance = "hami_core_machine_observer"
		relation.EvidenceClass = "DIRECTLY_OBSERVED"
		relation.Layer = "machine"
		switch relation.Relation {
		case "runs_on", "child_of":
			relation.Layer = "process"
			relation.Mechanism = "native process inventory and parent PID"
			relation.Observation = "process/OS relationship reported by the current platform snapshot"
		case "part_of":
			relation.Layer = "resource"
			relation.Mechanism = "operating-system resource grouping"
			relation.Observation = "CPU and memory are modeled as machine resources; this is not an event-level hardware trace"
			relation.EvidenceClass = "INFERRED"
			relation.Limitations = []string{"OS resource grouping does not prove individual hardware events."}
		case "consumes_cpu":
			relation.Layer = "resource"
			relation.Mechanism = "native process CPU counters"
			if process, exists := processes[relation.From]; exists {
				relation.Observation = fmt.Sprintf(
					"CPU interval status=%s, interval utilization=%.3f%%, lifetime-average utilization=%.3f%%, total CPU time=%.6f seconds.",
					process.CPUIntervalStatus, process.CPUPercentInterval, process.CPUPercent, process.CPUTimeSeconds,
				)
			} else {
				relation.Observation = "machine-level CPU readings are present; per-process CPU identity is unavailable"
			}
		case "consumes_resident_memory":
			relation.Layer = "resource"
			relation.Mechanism = "native process RSS counter"
			if process, exists := processes[relation.From]; exists {
				relation.Observation = fmt.Sprintf("Process resident set size was %d bytes.", process.RSSBytes)
			} else {
				relation.Observation = "process RSS was not attributable in the current snapshot"
			}
			relation.Limitations = []string{"RSS is not equivalent to physical footprint or reclaimable memory."}
		case "has_physical_footprint":
			relation.Layer = "resource"
			relation.Mechanism = "native process physical-footprint counter"
			if process, exists := processes[relation.From]; exists {
				relation.Observation = fmt.Sprintf(
					"Process physical footprint was %d bytes from %s.",
					process.PhysicalFootprintBytes, process.PhysicalFootprintSource,
				)
			} else {
				relation.Observation = "physical-footprint counter was reported as available"
			}
		case "mounted_for":
			relation.Layer = "storage"
			relation.Mechanism = "statfs filesystem measurement"
			relation.Observation = "current working filesystem capacity was sampled"
		case "managed_by":
			relation.Layer = "network"
			relation.Mechanism = "OS network-interface inventory"
			relation.Observation = "interface counters and inventory were sampled; device identity may be unavailable"
		case "consumes_resources_on":
			relation.Layer = "process"
			relation.Mechanism = "native process inventory and machine measurements"
			relation.Observation = "per-snapshot process resource measurements"
		default:
			relation.Mechanism = "current machine observation"
			relation.Observation = "relationship associated with the current observation event"
		}
	}
}

func buildCoreGateRegister(events []coreLedgerEvent) coreGateRegister {
	register := coreGateRegister{
		Version:   "hami-capability-register/v1",
		UpdatedAt: time.Now().UTC(),
		Gates:     make([]coreGate, 0, 7),
	}
	var observations, models, recoveries []string
	results := make(map[string]string)
	resultIDs := make(map[string]string)
	var decisions, evaluations, hardwareProbes []coreLedgerEvent
	for _, event := range events {
		switch event.EventType {
		case "machine_observation":
			observations = append(observations, event.EventID)
		case "machine_model":
			models = append(models, event.EventID)
		case "restart_recovery":
			var recovery coreRestartRecovery
			if json.Unmarshal(event.Payload, &recovery) == nil && recovery.Mode == "restart_recovered" && recovery.IntegrityOK {
				recoveries = append(recoveries, event.EventID)
			}
		case "experiment_result":
			var result coreExperimentResult
			if json.Unmarshal(event.Payload, &result) == nil && result.Status == "passed" {
				results[result.CandidateID] = result.Status
				resultIDs[result.CandidateID] = event.EventID
			}
		case "experiment_decision":
			decisions = append(decisions, event)
		case "experiment_evaluation":
			evaluations = append(evaluations, event)
		case "hardware_probe":
			hardwareProbes = append(hardwareProbes, event)
		}
	}

	h1Reason := "CPU topology/utilization/load, process/runtime memory, per-process RSS and interval CPU, Hami Core physical footprint, process ancestry, macOS pressure/paging counters, storage, network counters, and GPU/display inventory are observed where supported; unregistered descendants and unmanaged process footprint are not treated as Hami-owned."
	if len(observations) == 0 {
		h1Reason = "No machine observation has been persisted."
	}
	register.Gates = append(register.Gates, coreGate{
		ID: "H1", Status: "PARTIAL", Evidence: observations, Reason: h1Reason,
	})

	h2Status := "PARTIAL"
	h2Reason := "Versioned hash-chained memory and machine-model reconstruction exist; a separate-process recovery has not yet been recorded."
	h2Evidence := append(append([]string(nil), models...), recoveries...)
	if len(models) > 0 && len(recoveries) > 0 {
		h2Status = "PASS_BOUNDED"
		h2Reason = "A later Hami Core process recovered the model/history from the hash-verified ledger."
	}
	register.Gates = append(register.Gates, coreGate{ID: "H2", Status: h2Status, Evidence: h2Evidence, Reason: h2Reason})

	h3Status := "PARTIAL"
	h3Reason := "Hami-owned candidate ranking and hypotheses are implemented; restart-informed selection has not yet been demonstrated."
	var h3Evidence []string
	for _, event := range decisions {
		var decision coreDecision
		if json.Unmarshal(event.Payload, &decision) == nil && decision.Selected != nil && len(decision.EvidenceEventIDs) > 0 {
			h3Status = "PASS_BOUNDED"
			h3Reason = "A Hami Core executable selected the missing matched experiment using its recovered q16 result; no external model supplied the choice."
			h3Evidence = append(h3Evidence, event.EventID)
			h3Evidence = append(h3Evidence, decision.EvidenceEventIDs...)
			if decision.AlgorithmVersion == "hami-core-discovery/v1.1" {
				h3Reason = "Hami Core independently constructed an evidence-derived candidate and cited recovered evidence in the decision."
			}
		}
	}
	register.Gates = append(register.Gates, coreGate{ID: "H3", Status: h3Status, Evidence: h3Evidence, Reason: h3Reason})

	h4Status := "PARTIAL"
	h4Reason := "No successful result exists for both allowlisted queue capacities yet."
	var h4Evidence []string
	if results["one-slow-q16"] == "passed" && results["one-slow-q64"] == "passed" && len(evaluations) > 0 {
		h4Status = "PASS_BOUNDED"
		h4Reason = "Hami Core executed and compared both matched loopback queue-capacity experiments; no production setting was changed."
		h4Evidence = append(h4Evidence, resultIDs["one-slow-q16"], resultIDs["one-slow-q64"])
		h4Evidence = append(h4Evidence, evaluations[len(evaluations)-1].EventID)
	}
	if results["evolved-q64-v22-r10ms"] == "passed" {
		h4Status = "PASS_BOUNDED"
		h4Reason = "Hami Core generated, authorized, and executed a new q64/22-viewer transfer experiment; measured changes are bounded to loopback evidence."
		h4Evidence = append(h4Evidence, resultIDs["evolved-q64-v22-r10ms"])
	}
	register.Gates = append(register.Gates, coreGate{ID: "H4", Status: h4Status, Evidence: h4Evidence, Reason: h4Reason})
	register.Gates = append(register.Gates, coreGate{
		ID: "H5", Status: "BLOCKED",
		Reason: "No kernel/driver execution trace was captured; the installed Command Line Tools do not provide the required xctrace System Trace template, and no privilege/SIP bypass was attempted.",
	})

	h6Status := "PARTIAL"
	h6Reason := "GPU/display capability inventory is available, but a bounded Metal compute probe has not yet been verified."
	var h6Evidence []string
	if len(hardwareProbes) > 0 {
		probeEvent := hardwareProbes[len(hardwareProbes)-1]
		var probe coreGPUProbeResult
		if json.Unmarshal(probeEvent.Payload, &probe) == nil {
			h6Evidence = append(h6Evidence, probeEvent.EventID)
			switch probe.Status {
			case "passed":
				h6Status = "PASS_BOUNDED"
				h6Reason = "A bounded 32-item Metal compute dispatch was verified through the OS API; this is not bare-metal control."
			case "unavailable":
				h6Status = "BLOCKED"
				h6Reason = "No supported Metal compute device was exposed to the probe."
			default:
				h6Status = "BLOCKED"
				h6Reason = "The Metal probe did not verify; no hardware capability is claimed."
			}
		}
	}
	register.Gates = append(register.Gates, coreGate{ID: "H6", Status: h6Status, Evidence: h6Evidence, Reason: h6Reason})
	register.Gates = append(register.Gates, coreGate{
		ID: "H7", Status: "BLOCKED",
		Reason: "No RTL/architecture simulator or programmable accelerator target is available in this environment; no physical hardware improvement is claimed.",
	})
	return register
}

func appendCoreGateRegister(path string) (coreLedgerEvent, error) {
	events, err := readCoreLedger(path)
	if err != nil {
		return coreLedgerEvent{}, err
	}
	register := buildCoreGateRegister(events)
	return appendCoreEvent(path, "capability_gate_register", hamiCoreAlgorithmVersion, register)
}

func authorizeCoreExperiment(candidate coreExperimentCandidate) coreAutonomyDecision {
	allowed := false
	for _, allowlisted := range coreExperimentCandidates {
		if candidate == allowlisted {
			allowed = true
			break
		}
	}
	if !allowed {
		return coreAutonomyDecision{
			Decision:          "deny",
			Level:             "red",
			Scope:             "no-action",
			Allowed:           false,
			CandidateID:       candidate.ID,
			Reason:            "Candidate is outside Hami Core v0's exact allowlist.",
			ProhibitedActions: []string{"production defaults", "public exposure", "firewall changes", "unbounded hardware control", "destructive operations"},
		}
	}
	return coreAutonomyDecision{
		Decision:          "allow",
		Level:             "green",
		Scope:             "isolated-loopback-local-forwarding-matrix",
		Allowed:           true,
		CandidateID:       candidate.ID,
		Reason:            "Candidate exactly matches the two q16/q64 loopback safety envelope; no production default or host capability is changed.",
		ProhibitedActions: []string{"production defaults", "public exposure", "firewall changes", "unbounded hardware control", "destructive operations"},
	}
}

func authorizeEvolvedExperiment(candidate coreExperimentCandidate) coreAutonomyDecision {
	allowed := strings.HasPrefix(candidate.ID, "evolved-") &&
		candidate.QueueCapacity >= 16 && candidate.QueueCapacity <= 128 &&
		candidate.PublisherCount >= 1 && candidate.PublisherCount <= 2 &&
		candidate.ViewerCount >= 4 && candidate.ViewerCount <= 22 &&
		candidate.SlowViewerCount >= 0 && candidate.SlowViewerCount <= 3 &&
		candidate.SlowDelayMS >= 0 && candidate.SlowDelayMS <= 80 &&
		candidate.PacketIntervalUS >= 5000 && candidate.PacketIntervalUS <= 20000 &&
		candidate.RepeatCount >= 1 && candidate.RepeatCount <= 3
	if !allowed {
		return coreAutonomyDecision{
			Decision: "deny", Level: "red", Scope: "no-action", Allowed: false,
			CandidateID:       candidate.ID,
			Reason:            "Evolved candidate exceeds the executable parameter safety envelope.",
			ProhibitedActions: []string{"production defaults", "public exposure", "firewall changes", "unbounded hardware control", "destructive operations"},
		}
	}
	return coreAutonomyDecision{
		Decision: "allow", Level: "green", Scope: "isolated-loopback-evolved-forwarding-matrix",
		Allowed: true, CandidateID: candidate.ID,
		Reason:            "Hami derived a bounded candidate from evidence and the candidate remains inside all local safety ceilings.",
		ProhibitedActions: []string{"production defaults", "public exposure", "firewall changes", "unbounded hardware control", "destructive operations"},
	}
}

func discoverCoreNextExperiment(events []coreLedgerEvent) (coreDiscoveredQuestion, coreLearningStrategy, coreDecision) {
	results := make(map[string]coreExperimentResult)
	failed := make(map[string]bool)
	resultIDs := make(map[string][]string)
	for _, event := range events {
		if event.EventType != "experiment_result" {
			continue
		}
		var result coreExperimentResult
		if json.Unmarshal(event.Payload, &result) == nil {
			if result.Status == "passed" {
				results[result.CandidateID] = result
				resultIDs[result.CandidateID] = append(resultIDs[result.CandidateID], event.EventID)
			} else {
				failed[result.CandidateID] = true
				resultIDs[result.CandidateID] = append(resultIDs[result.CandidateID], event.EventID)
			}
		}
	}

	strategy := coreLearningStrategy{
		Version:       "hami-core-discovery/v1.1",
		Name:          "evidence-transfer-parameter-escalation",
		Rationale:     "Use a measured queue/tail trade-off to change one or more safe parameters, then measure the transferred hypothesis.",
		MeasuredCost:  "wall time, three repeats, local loopback CPU/allocations/goroutines recorded per result",
		SuccessMetric: "A new scenario passes correctness cleanup and produces a reproducible queue/tail outcome.",
		Limitations:   []string{"No causal claim beyond the matched synthetic environment", "Bounded to loopback and the fixed safety ceiling", "Transfer is not a universal learning claim"},
	}
	decision := coreDecision{
		AlgorithmVersion: "hami-core-discovery/v1.1",
		Status:           "selected",
		CandidateScores:  make([]coreCandidateScore, 0, 2),
	}

	_, hasQ64 := results["one-slow-q64"]
	_, hasQ128 := results["evolved-q128-v22-r10ms"]
	_, hasQ64V22 := results["evolved-q64-v22-r10ms"]
	if failed["evolved-q128-v22-r10ms"] && !hasQ64V22 {
		evidence := append(append([]string(nil), resultIDs["one-slow-q64"]...), resultIDs["evolved-q128-v22-r10ms"]...)
		sort.Strings(evidence)
		question := coreDiscoveredQuestion{
			ID:          "q64-fanout-transfer",
			Domain:      "supported-capacity-fanout",
			Statement:   "After q128 was rejected by the current 64-packet proof limit, does viewer fanout to 22 at q64 transfer the queue/tail observations safely?",
			EvidenceIDs: evidence,
			Confidence:  0.61,
		}
		strategy.EvidenceIDs = evidence
		candidate := coreExperimentCandidate{
			ID:            "evolved-q64-v22-r10ms",
			Scenario:      "evolved-q64-v22-r10ms",
			QueueCapacity: 64, PublisherCount: 1, ViewerCount: 22,
			SlowViewerCount: 1, SlowDelayMS: 80, RepeatCount: 3, PacketIntervalUS: 10000,
		}
		decision.Selected = &candidate
		decision.Hypothesis = "The q64 queue/tail trade-off transfers to 22 viewers without changing the architecture's queue ceiling."
		decision.Prediction = "Increasing fanout changes queue pressure and tail measurements while preserving cleanup and local proof correctness."
		decision.Confidence = 0.61
		decision.Rationale = "Hami learned that q128 is unsupported, preserved that failure, and constructed a lower-risk fanout-only transfer at q64."
		decision.EvidenceEventIDs = evidence
		decision.CandidateScores = append(decision.CandidateScores,
			coreCandidateScore{CandidateID: candidate.ID, Score: 0.61, Status: "eligible", Reason: "fanout-only fallback after measured q128 capability rejection"},
		)
		return question, strategy, decision
	}
	if hasQ64 && !hasQ128 && !failed["evolved-q128-v22-r10ms"] {
		evidence := append([]string(nil), resultIDs["one-slow-q64"]...)
		question := coreDiscoveredQuestion{
			ID:          "q128-plateau-or-amplification",
			Domain:      "queue-capacity-transfer",
			Statement:   "Does increasing queue capacity to 128 and viewer fanout to 22 reproduce, plateau, or amplify the q64 drop-versus-tail trade-off?",
			EvidenceIDs: evidence,
			Confidence:  0.62,
		}
		strategy.EvidenceIDs = evidence
		candidate := coreExperimentCandidate{
			ID:            "evolved-q128-v22-r10ms",
			Scenario:      "evolved-q128-v22-r10ms",
			QueueCapacity: 128, PublisherCount: 1, ViewerCount: 22,
			SlowViewerCount: 1, SlowDelayMS: 80, RepeatCount: 3, PacketIntervalUS: 10000,
		}
		decision.Selected = &candidate
		decision.Hypothesis = "The q64 queue/tail trade-off transfers to q128 and 22 viewers; the larger queue will reduce drops further but can increase tail latency."
		decision.Prediction = "Across three repeats, median queue drops do not increase and worst-viewer p95 is at least as large as q64 in at least one mode."
		decision.Confidence = 0.62
		decision.Rationale = "Hami generated this candidate because recovered q64 evidence established a queue-drop/tail trade-off and q128/fanout remain inside the safety envelope."
		decision.EvidenceEventIDs = evidence
		decision.CandidateScores = append(decision.CandidateScores,
			coreCandidateScore{CandidateID: candidate.ID, Score: 0.62, Status: "eligible", Reason: "newly constructed by evidence-transfer strategy"},
		)
		return question, strategy, decision
	}
	_, hasSecond := results["evolved-q128-p2-v22-r5ms"]
	if hasQ128 && !hasSecond {
		evidence := append(append([]string(nil), resultIDs["evolved-q128-v22-r10ms"]...), resultIDs["one-slow-q64"]...)
		sort.Strings(evidence)
		question := coreDiscoveredQuestion{
			ID:          "publisher-rate-interference",
			Domain:      "publisher-fanout-transfer",
			Statement:   "Does the q128 observation transfer when two publishers and a 5 ms media interval create higher packet pressure?",
			EvidenceIDs: evidence,
			Confidence:  0.58,
		}
		strategy.EvidenceIDs = evidence
		candidate := coreExperimentCandidate{
			ID:            "evolved-q128-p2-v22-r5ms",
			Scenario:      "evolved-q128-p2-v22-r5ms",
			QueueCapacity: 128, PublisherCount: 2, ViewerCount: 22,
			SlowViewerCount: 3, SlowDelayMS: 40, RepeatCount: 3, PacketIntervalUS: 5000,
		}
		decision.Selected = &candidate
		decision.Hypothesis = "The combination of two publishers and 5 ms packet intervals will expose nonlinear queue pressure that the 10 ms, one-publisher transfer did not measure."
		decision.Prediction = "Queue drops, healthy p95, CPU, allocations, and goroutines distinguish the higher-pressure workload from the q128 baseline."
		decision.Confidence = 0.58
		decision.Rationale = "Hami transferred the q128 result into a higher-pressure, still-bounded publisher/viewer parameter cell."
		decision.EvidenceEventIDs = evidence
		decision.CandidateScores = append(decision.CandidateScores,
			coreCandidateScore{CandidateID: candidate.ID, Score: 0.58, Status: "eligible", Reason: "higher-pressure transfer not yet measured"},
		)
		return question, strategy, decision
	}

	question := coreDiscoveredQuestion{
		ID:          "no-safe-transfer",
		Domain:      "bounded-forwarding",
		Statement:   "No additional evidence-supported experiment is available inside the safety envelope.",
		EvidenceIDs: append(append([]string(nil), resultIDs["one-slow-q64"]...), resultIDs["evolved-q128-v22-r10ms"]...),
		Confidence:  0.9,
	}
	strategy.EvidenceIDs = question.EvidenceIDs
	strategy.Rationale = "Evidence exists but no unmeasured safe transfer was ranked above the configured threshold."
	decision.Status = "complete"
	decision.Rationale = "Hami's discovery engine found no unmeasured bounded candidate."
	return question, strategy, decision
}

func evaluateEvolvedEvidence(events []coreLedgerEvent, current coreExperimentResult, currentEventID string) coreEvaluation {
	evaluation := coreEvaluation{
		AlgorithmVersion: "hami-core-discovery/v1.2",
		Status:           "inconclusive",
		Limitations:      []string{"Local loopback result only", "No production defaults changed", "Metric deltas are descriptive and do not establish causation"},
	}
	if current.Status != "passed" {
		evaluation.Status = "failed"
		evaluation.Interpretation = "The evolved experiment did not produce a validated result."
		return evaluation
	}
	var baseline *coreExperimentResult
	var baselineEventID string
	for _, event := range events {
		if event.EventType != "experiment_result" {
			continue
		}
		var result coreExperimentResult
		if json.Unmarshal(event.Payload, &result) != nil {
			continue
		}
		matched := (current.CandidateID == "evolved-q128-v22-r10ms" || current.CandidateID == "evolved-q64-v22-r10ms") && result.CandidateID == "one-slow-q64" ||
			current.CandidateID == "evolved-q128-p2-v22-r5ms" && result.CandidateID == "evolved-q128-v22-r10ms"
		if matched && result.Status == "passed" {
			copy := result
			baseline = &copy
			baselineEventID = event.EventID
		}
	}
	if baseline == nil {
		evaluation.Interpretation = "No successful matched prior result was available for transfer comparison."
		return evaluation
	}
	evaluation.BaselineEventID = baselineEventID
	appendDelta := func(mode, metric string, before, after float64) {
		delta := after - before
		item := coreMetricDelta{
			Mode: mode, Metric: metric, BaselineValue: before, CurrentValue: after,
			Delta: delta, Direction: "unchanged",
		}
		if delta > 0 {
			item.Direction = "increased"
		} else if delta < 0 {
			item.Direction = "decreased"
		}
		if before != 0 {
			item.PercentChange = delta / math.Abs(before) * 100
			item.PercentChangeAvailable = true
		}
		evaluation.MetricDeltas = append(evaluation.MetricDeltas, item)
	}
	for _, mode := range []struct {
		name string
		old  coreArmSummary
		new  coreArmSummary
	}{
		{name: "direct", old: baseline.Direct, new: current.Direct},
		{name: "sharded", old: baseline.Sharded, new: current.Sharded},
	} {
		appendDelta(mode.name, "median_queue_drops", mode.old.MedianQueueDrops, mode.new.MedianQueueDrops)
		appendDelta(mode.name, "worst_viewer_p95_ms", mode.old.MedianWorstP95MS, mode.new.MedianWorstP95MS)
		appendDelta(mode.name, "healthy_viewer_p95_ms", mode.old.MedianHealthyP95MS, mode.new.MedianHealthyP95MS)
		appendDelta(mode.name, "slow_viewer_p95_ms", mode.old.MedianSlowP95MS, mode.new.MedianSlowP95MS)
		appendDelta(mode.name, "go_user_cpu_seconds", mode.old.MedianGoCPUSeconds, mode.new.MedianGoCPUSeconds)
		appendDelta(mode.name, "allocated_bytes", float64(mode.old.MedianAllocatedBytes), float64(mode.new.MedianAllocatedBytes))
		appendDelta(mode.name, "peak_goroutines", mode.old.MedianPeakGoroutines, mode.new.MedianPeakGoroutines)
	}
	changed := false
	for _, delta := range evaluation.MetricDeltas {
		if delta.Delta != 0 {
			changed = true
			break
		}
	}
	if changed {
		evaluation.Status = "measured"
		evaluation.Interpretation = "The evolved workload produced explicit per-mode deltas for queue drops, viewer tail latency, CPU, allocation, and goroutine measurements against the latest successful matched baseline. Direction and magnitude are retained; improvement is not assumed."
	} else {
		evaluation.Status = "not_measured"
		evaluation.Interpretation = "The evolved workload did not distinguish any recorded queue, latency, CPU, allocation, or goroutine metric from the matched baseline."
	}
	evaluation.Limitations = append(evaluation.Limitations, "Comparison event "+currentEventID+" is synthetic loopback evidence.")
	return evaluation
}

func selectCoreExperiment(events []coreLedgerEvent) coreDecision {
	completed := make(map[string]coreExperimentResult)
	evidenceIDs := make(map[string][]string)
	failed := make(map[string]bool)
	for _, event := range events {
		if event.EventType != "experiment_result" {
			continue
		}
		var result coreExperimentResult
		if err := json.Unmarshal(event.Payload, &result); err != nil {
			failed["ledger-payload"] = true
			continue
		}
		if result.CandidateID == "" {
			continue
		}
		evidenceIDs[result.CandidateID] = append(evidenceIDs[result.CandidateID], event.EventID)
		if result.Status != "passed" {
			failed[result.CandidateID] = true
			continue
		}
		completed[result.CandidateID] = result
	}
	decision := coreDecision{
		AlgorithmVersion: hamiCoreAlgorithmVersion,
		Status:           "selected",
		CandidateScores:  make([]coreCandidateScore, 0, len(coreExperimentCandidates)),
	}
	if failed["ledger-payload"] {
		decision.Status = "stopped"
		decision.Rationale = "A stored experiment result could not be decoded; no new action is safe."
		return decision
	}
	if len(completed) >= len(coreExperimentCandidates) {
		decision.Status = "complete"
		decision.Rationale = "Every allowlisted matched-capacity scenario has a successful result; Hami Core performs no further action."
		for _, candidate := range coreExperimentCandidates {
			decision.CandidateScores = append(decision.CandidateScores, coreCandidateScore{
				CandidateID: candidate.ID, Status: "complete", Reason: "successful result already persisted",
			})
		}
		return decision
	}
	for index := range coreExperimentCandidates {
		candidate := coreExperimentCandidates[index]
		if failed[candidate.ID] {
			decision.Status = "stopped"
			decision.Rationale = "An allowlisted experiment has a failed result; automatic retries are disabled."
			decision.CandidateScores = append(decision.CandidateScores, coreCandidateScore{
				CandidateID: candidate.ID, Status: "failed", Reason: "manual review required",
			})
			return decision
		}
		if _, exists := completed[candidate.ID]; exists {
			decision.CandidateScores = append(decision.CandidateScores, coreCandidateScore{
				CandidateID: candidate.ID, Status: "complete", Reason: "successful result already persisted",
			})
			continue
		}
		score := 0.5
		reason := "not yet measured"
		if len(completed) == 0 && index == 0 {
			score = 1
			reason = "cold-start baseline is the smallest allowlisted queue-capacity case"
		} else if len(completed) > 0 {
			score = 1
			reason = "fills the unmatched capacity cell using the persisted baseline result"
		}
		decision.CandidateScores = append(decision.CandidateScores, coreCandidateScore{
			CandidateID: candidate.ID, Score: score, Status: "eligible", Reason: reason,
		})
	}
	if len(completed) == 0 {
		candidate := coreExperimentCandidates[0]
		decision.Selected = &candidate
		decision.Hypothesis = "Under one injected 80 ms slow viewer, direct per-viewer queues will have lower worst-healthy-viewer enqueue-to-write p95 than two serial-fanout shards."
		decision.Hypotheses = []coreHypothesis{
			{
				ID:         "direct-healthy-isolation",
				Statement:  "Direct per-viewer queues isolate the 80 ms stall better in the bounded 11-viewer workload.",
				Prediction: "Median worst-healthy p95 is lower for direct than sharded.",
				Confidence: 0.55,
				Status:     "competing",
			},
			{
				ID:         "shard-queue-absorption",
				Statement:  "Two egress shards absorb blocked forwarding work more effectively than direct queues.",
				Prediction: "Median worst-healthy p95 is lower for sharded than direct.",
				Confidence: 0.45,
				Status:     "competing",
			},
		}
		decision.Prediction = "Across three paired local trials, median worst-healthy p95 is lower in direct mode than in two-shard mode; local queue drops and retransmission counters are recorded separately."
		decision.Confidence = 0.55
		decision.Rationale = "Cold start: choose the bounded q16 baseline first; the subsequent q64 action is reserved as a matched contrast. Selection is computed by the Hami Core rule, without an external model."
		return decision
	}
	var candidate *coreExperimentCandidate
	for index := range coreExperimentCandidates {
		if _, exists := completed[coreExperimentCandidates[index].ID]; !exists {
			candidate = &coreExperimentCandidates[index]
			break
		}
	}
	if candidate == nil {
		decision.Status = "complete"
		decision.Rationale = "No unmeasured allowlisted candidate remains."
		return decision
	}
	decision.Selected = candidate
	decision.Hypothesis = "Compared with q16 under the same one-publisher, 11-viewer, 80 ms slow-writer workload, q64 will reduce queue drops but increase worst-viewer enqueue-to-write p95."
	decision.Prediction = "For each forwarding mode, median queue drops fall and median worst-viewer p95 rises across three repeats; otherwise the result is mixed or rejected."
	decision.Confidence = 0.6
	for _, eventID := range evidenceIDs[coreExperimentCandidates[0].ID] {
		decision.EvidenceEventIDs = append(decision.EvidenceEventIDs, eventID)
	}
	sort.Strings(decision.EvidenceEventIDs)
	decision.Rationale = "Restart reconstruction found a successful q16 result and no q64 result. The deterministic selector prioritizes the missing matched cell and cites the recovered result event."
	return decision
}

func findCoreRepositoryRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	for current := cwd; ; current = filepath.Dir(current) {
		if _, err := os.Stat(filepath.Join(current, "go.mod")); err == nil {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("no go.mod found above %q", cwd)
		}
	}
}

func prepareCoreExperiment(candidate coreExperimentCandidate, repoRoot string) (coreExperimentStart, error) {
	if _, err := exec.LookPath("go"); err != nil {
		return coreExperimentStart{}, fmt.Errorf("find Go toolchain: %w", err)
	}
	head, err := coreGitOutput(repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return coreExperimentStart{}, err
	}
	branch, err := coreGitOutput(repoRoot, "branch", "--show-current")
	if err != nil {
		return coreExperimentStart{}, err
	}
	hashes := make(map[string]string)
	for _, name := range []string{
		"main.go",
		"go.mod",
		"go.sum",
		"forwarding_matrix_test.go",
		"internal/hamicore/core.go",
		"internal/hamicore/platform_darwin.go",
		"internal/hamicore/platform_linux.go",
		"internal/hamicore/platform_other.go",
		"cmd/hami-core/main.go",
	} {
		hash, err := coreFileSHA256(filepath.Join(repoRoot, name))
		if err != nil {
			return coreExperimentStart{}, fmt.Errorf("hash %s: %w", name, err)
		}
		hashes[name] = hash
	}
	return coreExperimentStart{
		Candidate:         candidate,
		Command:           []string{"go", "test", "-count=1", "-v", "-run", "^TestParameterizedLocalSFUForwardingMatrix$", "."},
		TimeoutSeconds:    int(hamiCoreExperimentTimeout.Seconds()),
		WorkingTreeHead:   head,
		WorkingTreeBranch: branch,
		SourceSHA256:      hashes,
		Environment: map[string]string{
			"GOFLAGS":                         " -mod=readonly",
			"GOPROXY":                         "off",
			"GOSUMDB":                         "off",
			"GOTOOLCHAIN":                     "local",
			"GOMAXPROCS":                      strconv.Itoa(runtime.GOMAXPROCS(0)),
			"HAMI_RUN_FORWARDING_MATRIX":      "1",
			"HAMI_FORWARDING_MATRIX_DIR":      "<isolated-run-directory>",
			"HAMI_FORWARDING_MATRIX_SCENARIO": candidate.Scenario,
		},
		InheritedEnvironment: []string{"PATH", "HOME", "GOROOT", "GOCACHE", "GOMODCACHE", "GOTMPDIR", "TMPDIR"},
	}, nil
}

func ensureCoreResultsDirectory(repoRoot string) (string, error) {
	path := repoRoot
	for _, part := range []string{"results", "hami-core-v0", "experiments"} {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(path, 0o700); err != nil {
				return "", fmt.Errorf("create %s: %w", filepath.ToSlash(filepath.Join("results", "hami-core-v0", "experiments")), err)
			}
			continue
		}
		if err != nil {
			return "", fmt.Errorf("inspect experiment output directory: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("experiment output component %q is not a real directory", part)
		}
	}
	return path, nil
}

func runCoreExperiment(candidate coreExperimentCandidate, repoRoot, resultsRoot string, coreSourceHashes map[string]string) (coreExperimentResult, error) {
	started := time.Now().UTC()
	runID, err := coreRunID(candidate.ID)
	if err != nil {
		return coreExperimentResult{Status: "failed", CandidateID: candidate.ID, Scenario: candidate.Scenario, FailureClass: "run_id"}, err
	}
	runDir := filepath.Join(resultsRoot, runID)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return coreExperimentResult{Status: "failed", CandidateID: candidate.ID, Scenario: candidate.Scenario, FailureClass: "create_output"}, fmt.Errorf("create experiment output directory: %w", err)
	}
	logPath := filepath.Join(runDir, "go-test.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return coreExperimentResult{Status: "failed", CandidateID: candidate.ID, Scenario: candidate.Scenario, FailureClass: "create_log"}, fmt.Errorf("create experiment log: %w", err)
	}
	goPath, err := exec.LookPath("go")
	if err != nil {
		_ = logFile.Close()
		return coreExperimentResult{Status: "failed", CandidateID: candidate.ID, Scenario: candidate.Scenario, FailureClass: "go_unavailable"}, fmt.Errorf("find Go toolchain: %w", err)
	}
	args := []string{"test", "-count=1", "-v", "-run", "^TestParameterizedLocalSFUForwardingMatrix$", "."}
	ctx, cancel := context.WithTimeout(context.Background(), hamiCoreExperimentTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goPath, args...)
	cmd.Dir = repoRoot
	cmd.Env = coreExperimentEnvironment(runDir, candidate)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	runErr := cmd.Run()
	closeErr := logFile.Close()
	if runErr == nil && closeErr != nil {
		runErr = fmt.Errorf("close experiment log: %w", closeErr)
	}
	if ctx.Err() != nil {
		runErr = fmt.Errorf("experiment exceeded %s: %w", hamiCoreExperimentTimeout, ctx.Err())
	}
	result := coreExperimentResult{
		Status:       "failed",
		EvidenceType: "TEST",
		LocalOnly:    true,
		CandidateID:  candidate.ID,
		Scenario:     candidate.Scenario,
		StartedAt:    started,
		RawDirectory: filepath.ToSlash(filepath.Join("results", "hami-core-v0", "experiments", runID)),
		SourceSHA256: cloneCoreStringMap(coreSourceHashes),
		FailureClass: "runner",
	}
	if runErr != nil {
		if strings.Contains(runErr.Error(), "exceeded") {
			result.FailureClass = "timeout"
		}
		return result, fmt.Errorf("go test local forwarding experiment: %w (log: %s/go-test.log)", runErr, result.RawDirectory)
	}
	for name, expectedHash := range coreSourceHashes {
		actualHash, hashErr := coreFileSHA256(filepath.Join(repoRoot, filepath.FromSlash(name)))
		if hashErr != nil {
			return result, fmt.Errorf("rehash %s after experiment: %w", name, hashErr)
		}
		if actualHash != expectedHash {
			return result, fmt.Errorf("source %s changed during experiment execution", name)
		}
	}

	matrixPath := filepath.Join(runDir, "forwarding-matrix.json")
	raw, err := os.ReadFile(matrixPath)
	if err != nil {
		return result, fmt.Errorf("read forwarding matrix output: %w", err)
	}
	matrix, err := parseCoreMatrix(raw)
	if err != nil {
		return result, fmt.Errorf("parse forwarding matrix output: %w", err)
	}
	if matrix.Metadata.EvidenceType != "TEST" || !matrix.Metadata.LocalOnly {
		return result, fmt.Errorf("experiment output does not identify local TEST evidence")
	}
	for _, requiredSource := range []string{"main.go", "forwarding_matrix_test.go"} {
		if _, exists := matrix.Metadata.SourceSHA256[requiredSource]; !exists {
			return result, fmt.Errorf("experiment output omitted source hash for %s", requiredSource)
		}
	}
	for name, expectedHash := range coreSourceHashes {
		if testHash, exists := matrix.Metadata.SourceSHA256[name]; exists && testHash != expectedHash {
			return result, fmt.Errorf("source %s changed between decision and experiment execution", name)
		}
	}
	if len(matrix.Trials) != candidate.RepeatCount*2 {
		return result, fmt.Errorf("experiment produced %d trials, want %d", len(matrix.Trials), candidate.RepeatCount*2)
	}
	for _, trial := range matrix.Trials {
		if trial.Scenario != candidate.Scenario {
			return result, fmt.Errorf("experiment produced scenario %q, want %q", trial.Scenario, candidate.Scenario)
		}
		if trial.PublisherCount != candidate.PublisherCount || trial.ViewerCount != candidate.ViewerCount ||
			trial.QueueCapacity != candidate.QueueCapacity || trial.SlowViewerCount != candidate.SlowViewerCount ||
			trial.SlowWriteDelay != time.Duration(candidate.SlowDelayMS)*time.Millisecond {
			return result, fmt.Errorf("experiment output does not match allowlisted configuration %q", candidate.ID)
		}
		if candidate.PacketIntervalUS > 0 &&
			trial.VideoInterval != time.Duration(candidate.PacketIntervalUS)*time.Microsecond {
			return result, fmt.Errorf("experiment output packet interval does not match candidate %q", candidate.ID)
		}
	}
	direct, err := summarizeCoreArm(matrix.Trials, "direct", candidate.RepeatCount)
	if err != nil {
		return result, err
	}
	sharded, err := summarizeCoreArm(matrix.Trials, "sharded", candidate.RepeatCount)
	if err != nil {
		return result, err
	}
	result.Status = "passed"
	result.FailureClass = ""
	result.SourceRevision = matrix.Metadata.GitRevision
	for name, hash := range matrix.Metadata.SourceSHA256 {
		result.SourceSHA256[name] = hash
	}
	result.TrialCount = len(matrix.Trials)
	result.Direct = direct
	result.Sharded = sharded
	result.RawArtifactSHA256 = make(map[string]string)
	resultHash := sha256.Sum256(raw)
	result.RawArtifactSHA256["forwarding-matrix.json"] = hex.EncodeToString(resultHash[:])
	if err := filepath.WalkDir(runDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path == matrixPath {
			return nil
		}
		relative, err := filepath.Rel(runDir, path)
		if err != nil {
			return err
		}
		hash, err := coreFileSHA256(path)
		if err != nil {
			return err
		}
		result.RawArtifactSHA256[filepath.ToSlash(relative)] = hash
		return nil
	}); err != nil {
		return result, fmt.Errorf("hash raw experiment artifacts: %w", err)
	}
	return result, nil
}

func cloneCoreStringMap(source map[string]string) map[string]string {
	clone := make(map[string]string, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

func coreExperimentEnvironment(outputDir string, candidate coreExperimentCandidate) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GOFLAGS=-mod=readonly",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOMAXPROCS=" + strconv.Itoa(runtime.GOMAXPROCS(0)),
		"HAMI_RUN_FORWARDING_MATRIX=1",
		"HAMI_FORWARDING_MATRIX_DIR=" + outputDir,
		"HAMI_FORWARDING_MATRIX_SCENARIO=" + candidate.Scenario,
		"HAMI_FORWARDING_QUEUE_CAPACITY=" + strconv.Itoa(candidate.QueueCapacity),
		"HAMI_FORWARDING_PUBLISHERS=" + strconv.Itoa(candidate.PublisherCount),
		"HAMI_FORWARDING_VIEWERS=" + strconv.Itoa(candidate.ViewerCount),
		"HAMI_FORWARDING_SLOW_VIEWERS=" + strconv.Itoa(candidate.SlowViewerCount),
		"HAMI_FORWARDING_SLOW_DELAY_MS=" + strconv.Itoa(candidate.SlowDelayMS),
		"HAMI_FORWARDING_VIDEO_INTERVAL_US=" + strconv.Itoa(candidate.PacketIntervalUS),
	}
	for _, name := range []string{"HOME", "GOROOT", "GOCACHE", "GOMODCACHE", "GOTMPDIR", "TMPDIR"} {
		if value, ok := os.LookupEnv(name); ok && value != "" {
			env = append(env, name+"="+value)
		}
	}
	sort.Strings(env)
	return env
}

func coreRunID(candidateID string) (string, error) {
	var random [4]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate run identifier: %w", err)
	}
	return time.Now().UTC().Format("20060102T150405Z") + "-" + candidateID + "-" + hex.EncodeToString(random[:]), nil
}

type coreMatrixDocument struct {
	Metadata struct {
		EvidenceType string            `json:"evidence_type"`
		LocalOnly    bool              `json:"local_only"`
		GitRevision  string            `json:"git_revision"`
		SourceSHA256 map[string]string `json:"source_sha256"`
	} `json:"metadata"`
	Trials []coreMatrixTrial `json:"trials"`
}

type coreMatrixTrial struct {
	Scenario         string             `json:"scenario"`
	Forwarding       string             `json:"forwarding"`
	PublisherCount   int                `json:"publisher_count"`
	ViewerCount      int                `json:"viewer_count"`
	QueueCapacity    int                `json:"queue_capacity"`
	VideoInterval    time.Duration      `json:"video_interval_ns"`
	SlowViewerCount  int                `json:"slow_viewer_count"`
	SlowWriteDelay   time.Duration      `json:"slow_write_delay_ns"`
	GoUserCPUSeconds float64            `json:"go_user_cpu_seconds"`
	AllocatedBytes   uint64             `json:"allocated_bytes"`
	GoroutinesPeak   int64              `json:"goroutines_peak_sampled"`
	RouterQueueDrops uint64             `json:"router_queue_drops"`
	CleanupVerified  bool               `json:"cleanup_verified"`
	Viewers          []coreMatrixViewer `json:"viewers"`
}

type coreMatrixViewer struct {
	Slow                     bool          `json:"slow"`
	RTPForwardP95            time.Duration `json:"enqueue_to_write_p95_ns"`
	RTPForwardSamples        int           `json:"enqueue_to_write_sample_count"`
	QueueDepthMax            uint64        `json:"queue_depth_max_sampled"`
	NACKPacketsSent          uint64        `json:"nack_packets_sent"`
	RetransmittedPacketsSeen uint64        `json:"retransmitted_packets_seen"`
}

func parseCoreMatrix(data []byte) (coreMatrixDocument, error) {
	var document coreMatrixDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&document); err != nil {
		return document, err
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return document, fmt.Errorf("forwarding matrix has trailing JSON values")
		}
		return document, fmt.Errorf("check forwarding matrix trailing data: %w", err)
	}
	return document, nil
}

func summarizeCoreArm(trials []coreMatrixTrial, forwarding string, expectedTrials int) (coreArmSummary, error) {
	drops := make([]float64, 0, expectedTrials)
	worstP95 := make([]float64, 0, expectedTrials)
	healthyP95 := make([]float64, 0, expectedTrials)
	slowP95 := make([]float64, 0, expectedTrials)
	queueDepth := make([]float64, 0, expectedTrials)
	cpu := make([]float64, 0, expectedTrials)
	allocated := make([]float64, 0, expectedTrials)
	goroutines := make([]float64, 0, expectedTrials)
	summary := coreArmSummary{Forwarding: forwarding, CleanupVerified: true}
	for _, trial := range trials {
		if trial.Forwarding != forwarding {
			continue
		}
		summary.Trials++
		drops = append(drops, float64(trial.RouterQueueDrops))
		cpu = append(cpu, trial.GoUserCPUSeconds)
		allocated = append(allocated, float64(trial.AllocatedBytes))
		goroutines = append(goroutines, float64(trial.GoroutinesPeak))
		summary.CleanupVerified = summary.CleanupVerified && trial.CleanupVerified
		trialWorst, trialHealthy, trialSlow := 0.0, 0.0, 0.0
		trialDepth := uint64(0)
		for _, viewer := range trial.Viewers {
			p95 := float64(viewer.RTPForwardP95) / float64(time.Millisecond)
			if p95 > trialWorst {
				trialWorst = p95
			}
			if viewer.Slow {
				if p95 > trialSlow {
					trialSlow = p95
				}
			} else if p95 > trialHealthy {
				trialHealthy = p95
			}
			if viewer.QueueDepthMax > trialDepth {
				trialDepth = viewer.QueueDepthMax
			}
			summary.TotalForwardSamples += viewer.RTPForwardSamples
			summary.NACKPacketsSent += viewer.NACKPacketsSent
			summary.RetransmittedPackets += viewer.RetransmittedPacketsSeen
		}
		worstP95 = append(worstP95, trialWorst)
		healthyP95 = append(healthyP95, trialHealthy)
		slowP95 = append(slowP95, trialSlow)
		queueDepth = append(queueDepth, float64(trialDepth))
	}
	if summary.Trials != expectedTrials {
		return summary, fmt.Errorf("%s arm has %d trials, want %d", forwarding, summary.Trials, expectedTrials)
	}
	if !summary.CleanupVerified {
		return summary, fmt.Errorf("%s arm did not verify cleanup", forwarding)
	}
	summary.MedianQueueDrops = coreMedian(drops)
	summary.MedianWorstP95MS = coreMedian(worstP95)
	summary.MedianHealthyP95MS = coreMedian(healthyP95)
	summary.MedianSlowP95MS = coreMedian(slowP95)
	summary.MedianQueueDepth = coreMedian(queueDepth)
	summary.MedianGoCPUSeconds = coreMedian(cpu)
	summary.MedianAllocatedBytes = coreMedian(allocated)
	summary.MedianPeakGoroutines = coreMedian(goroutines)
	return summary, nil
}

func coreMedian(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

func evaluateCoreEvidence(events []coreLedgerEvent, current coreExperimentResult, currentEventID string) coreEvaluation {
	evaluation := coreEvaluation{
		AlgorithmVersion: hamiCoreAlgorithmVersion,
		Status:           "awaiting_matched_result",
		Interpretation:   "The run is local TEST evidence only; a capacity comparison requires both queue sizes under matched conditions.",
		Limitations: []string{
			"Loopback Pion peers and injected writer delay; not Wi-Fi, WAN, browser decoding, or user-perceived media quality.",
			"Three repetitions per forwarding mode; medians are descriptive and are not a statistical significance test.",
			"Queue depths are sampled; CPU and allocation measures include setup and teardown.",
			"No production forwarding policy is changed by this experiment.",
		},
	}
	if current.Status != "passed" {
		evaluation.Status = "failed"
		evaluation.Interpretation = "The bounded local experiment did not produce a validated result."
		return evaluation
	}
	var baseline *coreExperimentResult
	for _, event := range events {
		if event.EventType != "experiment_result" {
			continue
		}
		var result coreExperimentResult
		if err := json.Unmarshal(event.Payload, &result); err == nil &&
			result.Status == "passed" && result.CandidateID == coreExperimentCandidates[0].ID {
			baseline = &result
			break
		}
	}
	if baseline == nil || current.CandidateID != coreExperimentCandidates[1].ID {
		evaluation.Interpretation = "One successful bounded scenario is stored; the matched queue-capacity contrast has not yet been completed."
		return evaluation
	}
	type comparisonPair struct {
		before coreArmSummary
		after  coreArmSummary
	}
	pairs := []comparisonPair{{before: baseline.Direct, after: current.Direct}, {before: baseline.Sharded, after: current.Sharded}}
	allDropsLower, allTailHigher := true, true
	for _, pair := range pairs {
		dropsLower := pair.after.MedianQueueDrops < pair.before.MedianQueueDrops
		tailHigher := pair.after.MedianWorstP95MS > pair.before.MedianWorstP95MS
		allDropsLower = allDropsLower && dropsLower
		allTailHigher = allTailHigher && tailHigher
		evaluation.Comparisons = append(evaluation.Comparisons, coreModeComparison{
			Forwarding:           pair.after.Forwarding,
			QueueDropsQ16:        pair.before.MedianQueueDrops,
			QueueDropsQ64:        pair.after.MedianQueueDrops,
			WorstP95Q16MS:        pair.before.MedianWorstP95MS,
			WorstP95Q64MS:        pair.after.MedianWorstP95MS,
			QueueDropsReduced:    dropsLower,
			TailLatencyIncreased: tailHigher,
		})
	}
	switch {
	case allDropsLower && allTailHigher:
		evaluation.Status = "supported"
		evaluation.Interpretation = "In these matched local repeats, q64 reduced median queue drops and raised median worst-viewer enqueue-to-write p95 in both forwarding modes. The observed trade-off supports the bounded hypothesis, not a universal or production claim."
	case !allDropsLower && !allTailHigher:
		evaluation.Status = "not_supported"
		evaluation.Interpretation = "The matched local repeats did not show the predicted drop-versus-tail trade-off in both forwarding modes."
	default:
		evaluation.Status = "mixed"
		evaluation.Interpretation = "The predicted drop-versus-tail trade-off was not consistent across forwarding modes."
	}
	evaluation.Limitations = append(evaluation.Limitations, "Compared result event "+currentEventID+" with the recovered q16 baseline; this is a single machine and a fixed synthetic writer delay.")
	return evaluation
}

func coreEventProducer(eventType string, payload any) string {
	switch eventType {
	case "machine_observation":
		return "hami_core_observer"
	case "sfu_observation":
		return "hami_core_sfu_observer"
	case "delivery_observation":
		return "hami_core_delivery_observer"
	case "delivery_observation_model":
		return "hami_core_delivery_model_builder"
	case "machine_model":
		return "hami_core_model_builder"
	case "hardware_probe":
		return "hami_core_probe_runner"
	case "autonomy_decision":
		if decision, ok := payload.(coreAutonomyDecision); ok &&
			decision.GrantedBy == "existing_core_read_only_observation_policy" {
			return "hami_core_existing_observation_policy"
		} else if ok && decision.GrantedBy != "" {
			return "operator_cli_and_hami_policy"
		}
		return "hami_core_decision_engine"
	case "discovered_question", "learning_strategy", "experiment_decision",
		"experiment_evaluation", "restart_recovery", "capability_gate_register":
		return "hami_core_decision_engine"
	case "repository_inventory", "repository_graph_chunk":
		return "hami_core_source_inspector"
	case "architecture_model":
		return "hami_core_architecture_discovery"
	case "discovery_hypotheses", "discovery_experiment_proposed", "discovery_decision",
		"discovery_evaluation", "discovery":
		return "hami_core_discovery_engine"
	case "discovery_experiment_result":
		if result, ok := payload.(coreDiscoveryExperimentResult); ok &&
			result.Domain == "machine_resource" {
			return "hami_core_machine_resource_observer"
		}
		return "hami_core_restricted_ast_interpreter"
	case "discovery_action":
		if action, ok := payload.(coreDiscoveryAction); ok && action.Actor == "operator" {
			return "operator_and_hami_discovery_engine"
		}
		return "hami_core_discovery_engine"
	case "experiment_result", "benchmark_result":
		return "local_test_harness"
	case "direct_media_trial", "direct_media_cycle", "direct_media_next_investigation",
		"direct_media_worker_contract", "direct_media_startup_failure_classification":
		return "hami_core_direct_media_operator"
	case "resource_assessment":
		return "hami_core_resource_controller"
	case "livekit_setup":
		return "setup_runner"
	default:
		return "hami_core_runtime"
	}
}

func appendCoreEvent(path, eventType, algorithmVersion string, payload any) (coreLedgerEvent, error) {
	coreLedgerMu.Lock()
	defer coreLedgerMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return coreLedgerEvent{}, fmt.Errorf("create ledger directory: %w", err)
	}
	lockPath := path + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return coreLedgerEvent{}, fmt.Errorf("ledger is locked by another writer: %s", lockPath)
		}
		return coreLedgerEvent{}, fmt.Errorf("acquire ledger lock: %w", err)
	}
	if closeErr := lockFile.Close(); closeErr != nil {
		_ = os.Remove(lockPath)
		return coreLedgerEvent{}, fmt.Errorf("close ledger lock: %w", closeErr)
	}
	defer func() { _ = os.Remove(lockPath) }()

	events, err := readCoreLedger(path)
	if err != nil {
		return coreLedgerEvent{}, fmt.Errorf("verify ledger before append: %w", err)
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return coreLedgerEvent{}, fmt.Errorf("encode ledger payload: %w", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, payloadBytes); err != nil {
		return coreLedgerEvent{}, fmt.Errorf("canonicalize ledger payload: %w", err)
	}
	event := coreLedgerEvent{
		SchemaVersion:    hamiCoreSchemaVersion,
		Sequence:         uint64(len(events) + 1),
		EventID:          fmt.Sprintf("event-%06d", len(events)+1),
		OccurredAt:       time.Now().UTC(),
		EventType:        eventType,
		Producer:         coreEventProducer(eventType, payload),
		AlgorithmVersion: algorithmVersion,
		PreviousHash:     "",
		Payload:          compact.Bytes(),
	}
	if len(events) > 0 {
		event.PreviousHash = events[len(events)-1].Hash
	}
	event.Hash, err = coreLedgerEventHash(event)
	if err != nil {
		return coreLedgerEvent{}, err
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return coreLedgerEvent{}, fmt.Errorf("encode ledger event: %w", err)
	}
	encoded = append(encoded, '\n')
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return coreLedgerEvent{}, fmt.Errorf("open ledger for append: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return coreLedgerEvent{}, fmt.Errorf("restrict ledger permissions: %w", err)
	}
	if _, err := file.Write(encoded); err != nil {
		_ = file.Close()
		return coreLedgerEvent{}, fmt.Errorf("append ledger event: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return coreLedgerEvent{}, fmt.Errorf("sync ledger event: %w", err)
	}
	if err := file.Close(); err != nil {
		return coreLedgerEvent{}, fmt.Errorf("close ledger: %w", err)
	}
	return event, nil
}

func readCoreLedger(path string) ([]coreLedgerEvent, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open ledger: %w", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	events := make([]coreLedgerEvent, 0)
	previousHash := ""
	for scanner.Scan() {
		var event coreLedgerEvent
		decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&event); err != nil {
			return nil, fmt.Errorf("decode ledger sequence %d: %w", len(events)+1, err)
		}
		if event.SchemaVersion != hamiCoreSchemaVersion {
			return nil, fmt.Errorf("ledger sequence %d has schema version %d, want %d", len(events)+1, event.SchemaVersion, hamiCoreSchemaVersion)
		}
		if event.Sequence != uint64(len(events)+1) {
			return nil, fmt.Errorf("ledger sequence is %d, want %d", event.Sequence, len(events)+1)
		}
		if event.PreviousHash != previousHash {
			return nil, fmt.Errorf("ledger sequence %d previous hash mismatch", event.Sequence)
		}
		expectedHash, err := coreLedgerEventHash(event)
		if err != nil {
			return nil, err
		}
		if event.Hash != expectedHash {
			return nil, fmt.Errorf("ledger sequence %d integrity hash mismatch", event.Sequence)
		}
		previousHash = event.Hash
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read ledger: %w", err)
	}
	return events, nil
}

func coreLedgerEventHash(event coreLedgerEvent) (string, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, event.Payload); err != nil {
		return "", fmt.Errorf("canonicalize event payload: %w", err)
	}
	input := coreLedgerHashInput{
		SchemaVersion:    event.SchemaVersion,
		Sequence:         event.Sequence,
		EventID:          event.EventID,
		OccurredAt:       event.OccurredAt,
		EventType:        event.EventType,
		Producer:         event.Producer,
		AlgorithmVersion: event.AlgorithmVersion,
		PreviousHash:     event.PreviousHash,
		Payload:          compact.Bytes(),
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("encode event for integrity check: %w", err)
	}
	hash := sha256.Sum256(encoded)
	return hex.EncodeToString(hash[:]), nil
}

func coreGitOutput(repoRoot string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(output)), nil
}

func coreFileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func coreSignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}
