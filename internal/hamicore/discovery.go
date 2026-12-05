package hamicore

import (
	"bytes"
	"context"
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
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	coreDiscoveryVersion          = "hami-core-autonomous-discovery/v1"
	coreDiscoveryMaxFiles         = 4096
	coreDiscoveryMaxBytes         = 1 << 20
	coreDiscoveryMaxTotalBytes    = 64 << 20
	coreDiscoveryMaxSymbols       = 3000
	coreDiscoveryMaxLinks         = 4000
	coreDiscoveryMaxInput         = 64
	coreDiscoveryMaxSteps         = 100000
	coreDiscoveryMaxAgentCycles   = 24
	coreDiscoveryTimeout          = 250 * time.Millisecond
	coreDiscoveryResourceSamples  = 3
	coreDiscoveryResourceInterval = time.Second
	coreDiscoveryResourceCooldown = 15 * time.Minute
)

type coreEvidenceClass string

const (
	coreEvidenceReal       coreEvidenceClass = "REAL"
	coreEvidenceTest       coreEvidenceClass = "TEST"
	coreEvidenceMock       coreEvidenceClass = "MOCK"
	coreEvidenceHypothesis coreEvidenceClass = "HYPOTHESIS"
)

type coreKnowledgeEvidence struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	Claim        string            `json:"claim"`
	SourcePath   string            `json:"source_path,omitempty"`
	SourceSHA256 string            `json:"source_sha256,omitempty"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	Confidence   float64           `json:"confidence"`
	ObservedAt   time.Time         `json:"observed_at_utc"`
}
type coreKnowledgeEntity struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	Name         string            `json:"name"`
	SourcePath   string            `json:"source_path,omitempty"`
	SourceSHA256 string            `json:"source_sha256,omitempty"`
	EvidenceID   string            `json:"evidence_id"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	Confidence   float64           `json:"confidence"`
	ObservedAt   time.Time         `json:"observed_at_utc"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

type coreKnowledgeRelation struct {
	ID           string            `json:"id"`
	From         string            `json:"from"`
	Kind         string            `json:"kind"`
	To           string            `json:"to"`
	EvidenceID   string            `json:"evidence_id"`
	SourceSHA256 string            `json:"source_sha256"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	Confidence   float64           `json:"confidence"`
	ObservedAt   time.Time         `json:"observed_at_utc"`
}

type coreDiscoveredCapability struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	EntityID     string            `json:"entity_id"`
	EntityName   string            `json:"entity_name"`
	EvidenceID   string            `json:"evidence_id"`
	SourceSHA256 string            `json:"source_sha256"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	Confidence   float64           `json:"confidence"`
	ObservedAt   time.Time         `json:"observed_at_utc"`
}

type coreRepositoryInventory struct {
	Version      string                     `json:"version"`
	Fingerprint  string                     `json:"fingerprint"`
	ObservedAt   time.Time                  `json:"observed_at_utc"`
	FilesScanned int                        `json:"files_scanned"`
	Entities     []coreKnowledgeEntity      `json:"entities"`
	Relations    []coreKnowledgeRelation    `json:"relations"`
	Evidence     []coreKnowledgeEvidence    `json:"evidence"`
	Capabilities []coreDiscoveredCapability `json:"capabilities"`
	Limitations  []string                   `json:"limitations,omitempty"`
}

type coreRepositoryInventoryRecord struct {
	Version            string    `json:"version"`
	Fingerprint        string    `json:"fingerprint"`
	ObservedAt         time.Time `json:"observed_at_utc"`
	FilesScanned       int       `json:"files_scanned"`
	EntityCount        int       `json:"entity_count"`
	RelationCount      int       `json:"relation_count"`
	EvidenceCount      int       `json:"evidence_count"`
	CapabilityCount    int       `json:"capability_count"`
	GraphChunkEventIDs []string  `json:"graph_chunk_event_ids"`
	Limitations        []string  `json:"limitations,omitempty"`
}

type coreRepositoryGraphChunk struct {
	ChunkID              string                     `json:"chunk_id"`
	InventoryFingerprint string                     `json:"inventory_fingerprint"`
	Category             string                     `json:"category"`
	Index                int                        `json:"index"`
	Entities             []coreKnowledgeEntity      `json:"entities,omitempty"`
	Relations            []coreKnowledgeRelation    `json:"relations,omitempty"`
	Evidence             []coreKnowledgeEvidence    `json:"evidence,omitempty"`
	Capabilities         []coreDiscoveredCapability `json:"capabilities,omitempty"`
}

type coreSourceFeatures struct {
	LoopDepth       int
	RangeLoops      int
	BranchCount     int
	CallCount       int
	AllocationCount int
	MapTypes        int
	ChannelOps      int
	GoroutineOps    int
	LockOps         int
}

type coreSourceFunction struct {
	ID            string
	Name          string
	SourcePath    string
	SourceSHA256  string
	EvidenceID    string
	Class         coreEvidenceClass
	Package       string
	Decl          *ast.FuncDecl
	Features      coreSourceFeatures
	Interpretable bool
}

type coreDiscoveryHypothesis struct {
	ID                       string            `json:"id"`
	Statement                string            `json:"statement"`
	Prediction               string            `json:"prediction"`
	Alternative              string            `json:"alternative_explanation"`
	EntityIDs                []string          `json:"entity_ids"`
	ContextEvidenceIDs       []string          `json:"context_evidence_ids"`
	EvidenceIDs              []string          `json:"supporting_evidence_ids"`
	ContradictingEvidenceIDs []string          `json:"contradicting_evidence_ids"`
	Unknowns                 []string          `json:"unknowns,omitempty"`
	ConfidenceBasis          string            `json:"confidence_basis"`
	FalsificationCondition   string            `json:"falsification_condition"`
	SourceSHA256             string            `json:"source_sha256"`
	Class                    coreEvidenceClass `json:"evidence_class"`
	Provenance               string            `json:"provenance"`
	Confidence               float64           `json:"confidence"`
	Status                   string            `json:"status"`
	ObservedAt               time.Time         `json:"observed_at_utc"`
}

type coreDiscoveryExperiment struct {
	Domain                  string            `json:"domain,omitempty"`
	CapabilityID            string            `json:"capability_id,omitempty"`
	ID                      string            `json:"id"`
	CandidateID             string            `json:"candidate_id"`
	Stage                   string            `json:"stage"`
	FunctionID              string            `json:"function_id"`
	FunctionName            string            `json:"function_name"`
	SourcePath              string            `json:"source_path"`
	SourceSHA256            string            `json:"source_sha256"`
	HypothesisIDs           []string          `json:"hypothesis_ids"`
	EvidenceIDs             []string          `json:"evidence_ids"`
	Hypothesis              string            `json:"hypothesis"`
	ExpectedResult          string            `json:"expected_result"`
	ExpectedGrowth          string            `json:"expected_growth"`
	AlternativeExplanations []string          `json:"alternative_explanations"`
	Variables               map[string]any    `json:"variables"`
	Controls                []string          `json:"controls"`
	MeasurementCriteria     []string          `json:"measurement_criteria"`
	ResourceBudget          map[string]int64  `json:"resource_budget"`
	TimeoutMillis           int64             `json:"timeout_millis"`
	SafetyClass             string            `json:"safety_class"`
	EvidenceToAccept        []string          `json:"evidence_to_accept"`
	EvidenceToReject        []string          `json:"evidence_to_reject"`
	ConditionFingerprint    string            `json:"condition_fingerprint,omitempty"`
	ExpectedInformationGain float64           `json:"expected_information_gain,omitempty"`
	CapabilityValue         float64           `json:"capability_value,omitempty"`
	ObjectiveRelevance      float64           `json:"objective_relevance,omitempty"`
	EvidenceQuality         float64           `json:"evidence_quality,omitempty"`
	EstimatedCostSeconds    float64           `json:"estimated_cost_seconds,omitempty"`
	RiskScore               float64           `json:"risk_score,omitempty"`
	AuthorizationBasis      string            `json:"authorization_basis,omitempty"`
	SelectionReason         string            `json:"selection_reason,omitempty"`
	Class                   coreEvidenceClass `json:"evidence_class"`
	Provenance              string            `json:"provenance"`
	Confidence              float64           `json:"confidence"`
	ProposedAt              time.Time         `json:"proposed_at_utc"`
}

type coreDiscoveryPoint struct {
	InputLength int   `json:"input_length"`
	Steps       int64 `json:"interpreter_steps"`
	Output      int64 `json:"output"`
}

type coreDiscoveryExperimentResult struct {
	Domain               string                        `json:"domain,omitempty"`
	Status               string                        `json:"status"`
	ExperimentID         string                        `json:"experiment_id"`
	CandidateID          string                        `json:"candidate_id"`
	SourceSHA256         string                        `json:"source_sha256"`
	ConditionFingerprint string                        `json:"condition_fingerprint,omitempty"`
	Pattern              string                        `json:"input_pattern"`
	Points               []coreDiscoveryPoint          `json:"points"`
	StepRatios           []float64                     `json:"step_ratios,omitempty"`
	MachineSamples       []coreDiscoveryResourceSample `json:"machine_samples,omitempty"`
	HypothesisOutcomes   map[string]string             `json:"hypothesis_outcomes,omitempty"`
	ObservedOutcome      string                        `json:"observed_outcome,omitempty"`
	Unknowns             []string                      `json:"unknowns,omitempty"`
	StartedAt            time.Time                     `json:"started_at_utc"`
	FinishedAt           time.Time                     `json:"finished_at_utc"`
	FailureClass         string                        `json:"failure_class,omitempty"`
	Failure              string                        `json:"failure,omitempty"`
	Measurement          string                        `json:"measurement"`
	Class                coreEvidenceClass             `json:"evidence_class"`
	Provenance           string                        `json:"provenance"`
}

type coreMeasuredBenchmarkSample struct {
	NSPerOp          float64 `json:"ns_per_op"`
	BytesPerOp       uint64  `json:"bytes_per_op"`
	AllocationsPerOp uint64  `json:"allocations_per_op"`
}

type coreMeasuredBenchmarkProfile struct {
	Name       string                        `json:"name"`
	InputShape map[string]float64            `json:"input_shape"`
	Baseline   []coreMeasuredBenchmarkSample `json:"baseline"`
	Optimized  []coreMeasuredBenchmarkSample `json:"optimized"`
}

type coreMeasuredBenchmarkOperation struct {
	Name          string `json:"name"`
	Source        string `json:"source"`
	Outcome       string `json:"outcome"`
	BaselineWork  string `json:"baseline_work"`
	OptimizedWork string `json:"optimized_work"`
}

type coreMeasuredBenchmarkCorrectness struct {
	Status             string   `json:"status"`
	Comparison         string   `json:"comparison"`
	VerifiedGuarantees []string `json:"verified_guarantees,omitempty"`
}

type coreMeasuredBenchmarkArtifact struct {
	Schema          string                           `json:"schema"`
	ExperimentID    string                           `json:"experiment_id"`
	MeasuredAt      time.Time                        `json:"measured_at_utc"`
	EvidenceClass   coreEvidenceClass                `json:"evidence_class"`
	Operation       coreMeasuredBenchmarkOperation   `json:"operation"`
	SourceSHA256    map[string]string                `json:"source_sha256"`
	Environment     map[string]string                `json:"environment"`
	Command         []string                         `json:"command"`
	Profiles        []coreMeasuredBenchmarkProfile   `json:"profiles"`
	Correctness     coreMeasuredBenchmarkCorrectness `json:"correctness"`
	Limitations     []string                         `json:"limitations"`
	EffectContract  *coreEffectContract              `json:"effect_contract,omitempty"`
	Boundary        *coreMeasurementBoundary         `json:"measurement_boundary,omitempty"`
	Methods         map[string]string                `json:"measurement_methods,omitempty"`
	SearchSpace     *coreDiscoverySearchSpace        `json:"search_space,omitempty"`
	IntegritySHA256 string                           `json:"integrity_sha256"`
}

type coreEffectContract struct {
	Statement  string   `json:"statement"`
	Guarantees []string `json:"guarantees"`
}

type coreMeasurementBoundary struct {
	Included []string `json:"included"`
	Excluded []string `json:"excluded"`
}

type coreDiscoverySearchSpace struct {
	ID                    string   `json:"id"`
	DeclaredCandidateIDs  []string `json:"declared_candidate_ids"`
	EvaluatedCandidateIDs []string `json:"evaluated_candidate_ids"`
	Exhaustive            bool     `json:"exhaustive"`
}

type coreClaimCostMeasurement struct {
	Dimension   string  `json:"dimension"`
	Metric      string  `json:"metric"`
	Unit        string  `json:"unit"`
	Direction   string  `json:"direction"`
	Value       float64 `json:"value"`
	Uncertainty float64 `json:"uncertainty"`
	Method      string  `json:"method"`
}

type coreProfileClaimAssessment struct {
	Profile                   string                                `json:"profile"`
	BestMeasuredByMetric      map[string][]string                   `json:"best_measured_by_metric"`
	ParetoEfficientCandidates []string                              `json:"pareto_efficient_candidates"`
	CostVectors               map[string][]coreClaimCostMeasurement `json:"cost_vectors"`
}

type coreDiscoveryClaimAssessment struct {
	Status              string                       `json:"status"`
	EffectContract      string                       `json:"effect_contract,omitempty"`
	EffectGuarantees    []string                     `json:"effect_guarantees,omitempty"`
	BestMeasuredStatus  string                       `json:"best_measured_status"`
	ParetoStatus        string                       `json:"pareto_status"`
	SearchSpaceStatus   string                       `json:"search_space_status"`
	GlobalMinimumStatus string                       `json:"global_minimum_status"`
	Profiles            []coreProfileClaimAssessment `json:"profiles,omitempty"`
	MeasurementBoundary *coreMeasurementBoundary     `json:"measurement_boundary,omitempty"`
	MeasurementMethods  map[string]string            `json:"measurement_methods,omitempty"`
	RollbackStatus      string                       `json:"rollback_status"`
	Limitations         []string                     `json:"limitations,omitempty"`
}

type coreMeasuredBenchmarkEvidence struct {
	ExperimentID    string                        `json:"experiment_id"`
	ArtifactSHA256  string                        `json:"artifact_sha256"`
	IntegritySHA256 string                        `json:"integrity_sha256"`
	Evidence        coreKnowledgeEvidence         `json:"evidence"`
	Operation       coreKnowledgeEntity           `json:"operation_entity"`
	Relations       []coreKnowledgeRelation       `json:"relations"`
	Capability      coreDiscoveredCapability      `json:"capability"`
	Artifact        coreMeasuredBenchmarkArtifact `json:"artifact"`
	Claims          coreDiscoveryClaimAssessment  `json:"claims"`
}

type coreEvidenceCandidateStatus struct {
	ExperimentID    string `json:"experiment_id"`
	EvidenceEventID string `json:"evidence_event_id"`
	FollowupID      string `json:"followup_id,omitempty"`
	Status          string `json:"status"`
	Reason          string `json:"reason"`
	RelatedEventID  string `json:"related_event_id,omitempty"`
}

type coreDiscoveryResourceSample struct {
	EventID                           string            `json:"event_id"`
	ObservedAt                        time.Time         `json:"observed_at_utc"`
	EvidenceClass                     coreEvidenceClass `json:"evidence_class"`
	MemoryPressureLevel               *float64          `json:"memory_pressure_level,omitempty"`
	PhysicalMemoryBytes               *float64          `json:"physical_memory_bytes,omitempty"`
	MemoryAvailableBytes              *float64          `json:"memory_available_bytes,omitempty"`
	MemoryUsedBytes                   *float64          `json:"memory_used_bytes,omitempty"`
	CompressedStoredBytes             *float64          `json:"memory_compressed_stored_bytes,omitempty"`
	CompressedOccupiedBytes           *float64          `json:"memory_compressed_occupied_bytes,omitempty"`
	SwapUsedBytes                     *float64          `json:"swap_used_bytes,omitempty"`
	SwapInRate                        *float64          `json:"swapins_per_second,omitempty"`
	SwapOutRate                       *float64          `json:"swapouts_per_second,omitempty"`
	PageInRate                        *float64          `json:"pageins_per_second,omitempty"`
	PageOutRate                       *float64          `json:"pageouts_per_second,omitempty"`
	CPUIdlePercent                    *float64          `json:"system_cpu_idle_percent,omitempty"`
	CoreProcessCount                  int               `json:"core_process_count"`
	CoreDescendantCount               int               `json:"core_descendant_count"`
	CoreSelfPhysicalFootprintBytes    *float64          `json:"core_self_physical_footprint_bytes,omitempty"`
	CoreDescendantFootprintBytes      *float64          `json:"core_descendant_footprint_bytes,omitempty"`
	ProcessInventoryStatus            string            `json:"process_inventory_status"`
	ManagedChildOwnershipStillUnknown bool              `json:"managed_child_ownership_still_unknown"`
}

type coreDiscoveryEvaluation struct {
	Status                       string                       `json:"status"`
	Interpretation               string                       `json:"interpretation"`
	Claims                       coreDiscoveryClaimAssessment `json:"claims"`
	ExperimentID                 string                       `json:"experiment_id"`
	ResultEventID                string                       `json:"result_event_id"`
	SourceSHA256                 string                       `json:"source_sha256"`
	UpdatedHypothesisConfidences map[string]float64           `json:"updated_hypothesis_confidences"`
	NextInvestigation            string                       `json:"next_investigation,omitempty"`
	Limitations                  []string                     `json:"limitations,omitempty"`
	Class                        coreEvidenceClass            `json:"evidence_class"`
	Provenance                   string                       `json:"provenance"`
	EvaluatedAt                  time.Time                    `json:"evaluated_at_utc"`
}

type coreDiscoveryRecord struct {
	ID           string            `json:"id"`
	Statement    string            `json:"statement"`
	Status       string            `json:"status"`
	ExperimentID string            `json:"experiment_id"`
	EvidenceIDs  []string          `json:"evidence_event_ids"`
	SourceSHA256 string            `json:"source_sha256"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	Confidence   float64           `json:"confidence"`
	DiscoveredAt time.Time         `json:"discovered_at_utc"`
	Limitations  []string          `json:"limitations"`
}

type coreDiscoveryAction struct {
	ID                   string            `json:"id"`
	Kind                 string            `json:"kind"`
	Status               string            `json:"status"`
	Actor                string            `json:"actor"`
	Scope                string            `json:"scope"`
	TargetEntityID       string            `json:"target_entity_id,omitempty"`
	CapabilityID         string            `json:"capability_id,omitempty"`
	ExperimentID         string            `json:"experiment_id,omitempty"`
	AuthorizationEventID string            `json:"authorization_event_id,omitempty"`
	TargetOwnership      string            `json:"target_ownership,omitempty"`
	PredictedEffect      string            `json:"predicted_effect,omitempty"`
	CleanupPlan          string            `json:"cleanup_plan,omitempty"`
	SourceSHA256         string            `json:"source_sha256,omitempty"`
	EvidenceIDs          []string          `json:"evidence_event_ids,omitempty"`
	Class                coreEvidenceClass `json:"evidence_class"`
	Provenance           string            `json:"provenance"`
	OccurredAt           time.Time         `json:"occurred_at_utc"`
}

type coreDiscoveryPlan struct {
	Function         coreSourceFunction
	Hypotheses       []coreDiscoveryHypothesis
	Experiment       coreDiscoveryExperiment
	Score            float64
	ScoreReason      string
	PriorEvidenceIDs []string
}

type coreDiscoveryCycleOutput struct {
	Message                   string                         `json:"message"`
	EvidenceIngestionEventID  string                         `json:"evidence_ingestion_event_id,omitempty"`
	EvidenceIngestionStatus   string                         `json:"evidence_ingestion_status,omitempty"`
	EvidenceClaims            *coreDiscoveryClaimAssessment  `json:"evidence_claims,omitempty"`
	MachineObservationEventID string                         `json:"machine_observation_event_id,omitempty"`
	MachineModelEventID       string                         `json:"machine_model_event_id,omitempty"`
	MachineObservation        *coreObservation               `json:"machine_observation,omitempty"`
	EvidenceCandidates        []coreEvidenceCandidateStatus  `json:"evidence_candidates,omitempty"`
	FollowupStatus            string                         `json:"followup_status,omitempty"`
	InventoryEventID          string                         `json:"inventory_event_id"`
	ArchitectureEventID       string                         `json:"architecture_event_id,omitempty"`
	HypothesisEventID         string                         `json:"hypothesis_event_id,omitempty"`
	ExperimentEventID         string                         `json:"experiment_event_id,omitempty"`
	DecisionEventID           string                         `json:"decision_event_id,omitempty"`
	AuthorizationEventID      string                         `json:"authorization_event_id,omitempty"`
	StartedEventID            string                         `json:"started_event_id,omitempty"`
	ResultEventID             string                         `json:"result_event_id,omitempty"`
	EvaluationEventID         string                         `json:"evaluation_event_id,omitempty"`
	DiscoveryEventID          string                         `json:"discovery_event_id,omitempty"`
	Inventory                 coreRepositoryInventory        `json:"inventory"`
	Architecture              *coreDeliveryArchitecture      `json:"delivery_architecture,omitempty"`
	Hypotheses                []coreDiscoveryHypothesis      `json:"hypotheses,omitempty"`
	Experiment                *coreDiscoveryExperiment       `json:"experiment,omitempty"`
	CandidateScores           []coreCandidateScore           `json:"candidate_scores,omitempty"`
	Authorization             *coreAutonomyDecision          `json:"authorization,omitempty"`
	Result                    *coreDiscoveryExperimentResult `json:"result,omitempty"`
	Evaluation                *coreDiscoveryEvaluation       `json:"evaluation,omitempty"`
	Discovery                 *coreDiscoveryRecord           `json:"discovery,omitempty"`
}

type coreParsedSource struct {
	relative string
	hash     string
	class    coreEvidenceClass
	file     *ast.File
}

func runCoreDiscoverCommand(args []string) error {
	fs := flag.NewFlagSet("core discover", flag.ContinueOnError)
	root := fs.String("root", "", "source tree to inspect (defaults to the current repository)")
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	authorize := fs.Bool("authorize-safe-experiment", false, "authorize one bounded, source-hash-pinned AST-interpreter experiment")
	evidencePath := fs.String("evidence", "", "validate and ingest a TEST benchmark evidence artifact before discovery")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core discover does not accept positional arguments")
	}
	repoRoot := *root
	if repoRoot == "" {
		var err error
		repoRoot, err = findCoreRepositoryRoot()
		if err != nil {
			return err
		}
	}
	var evidenceEvent coreLedgerEvent
	evidenceStatus := ""
	if *evidencePath != "" {
		event, duplicate, err := ingestCoreMeasuredBenchmarkEvidence(repoRoot, *store, *evidencePath)
		if err != nil {
			return fmt.Errorf("ingest benchmark evidence: %w", err)
		}
		evidenceEvent = event
		evidenceStatus = "ingested"
		if duplicate {
			evidenceStatus = "duplicate"
		}
	}
	var output coreDiscoveryCycleOutput
	var err error
	if evidenceEvent.EventID != "" {
		output, err = runCoreDiscoveryCycleContextWithEvidenceObserver(
			context.Background(), repoRoot, *store, true, observeCoreMachine,
		)
	} else {
		output, err = runCoreDiscoveryCycle(repoRoot, *store, *authorize)
	}
	if evidenceEvent.EventID != "" {
		output.EvidenceIngestionEventID = evidenceEvent.EventID
		output.EvidenceIngestionStatus = evidenceStatus
		var evidence coreMeasuredBenchmarkEvidence
		if decodeErr := json.Unmarshal(evidenceEvent.Payload, &evidence); decodeErr != nil {
			err = errors.Join(err, fmt.Errorf("decode ingested evidence claims: %w", decodeErr))
		} else {
			output.EvidenceClaims = &evidence.Claims
		}
	}
	if writeErr := writeCoreJSON(os.Stdout, output); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	return err
}

func ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath string) (coreLedgerEvent, bool, error) {
	info, err := os.Lstat(artifactPath)
	if err != nil {
		return coreLedgerEvent{}, false, fmt.Errorf("inspect evidence artifact: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
		return coreLedgerEvent{}, false, errors.New("evidence artifact must be a regular file between 1 byte and 1 MiB")
	}
	raw, err := os.ReadFile(artifactPath)
	if err != nil {
		return coreLedgerEvent{}, false, fmt.Errorf("read evidence artifact: %w", err)
	}
	artifact, artifactSHA256, err := validateCoreMeasuredBenchmarkArtifact(root, raw)
	if err != nil {
		return coreLedgerEvent{}, false, err
	}
	events, err := readCoreLedger(store)
	if err != nil {
		return coreLedgerEvent{}, false, fmt.Errorf("verify knowledge ledger before ingestion: %w", err)
	}
	record := buildCoreMeasuredBenchmarkEvidence(artifact, artifactSHA256)
	for _, event := range events {
		if event.EventType != "benchmark_evidence_ingested" {
			continue
		}
		var existing coreMeasuredBenchmarkEvidence
		if err := json.Unmarshal(event.Payload, &existing); err != nil {
			return coreLedgerEvent{}, false, fmt.Errorf("decode evidence event %s: %w", event.EventID, err)
		}
		if existing.ArtifactSHA256 == artifactSHA256 {
			return event, true, nil
		}
	}
	event, err := appendCoreEvent(store, "benchmark_evidence_ingested", coreDiscoveryVersion, record)
	if err != nil {
		return coreLedgerEvent{}, false, fmt.Errorf("persist validated benchmark evidence: %w", err)
	}
	return event, false, nil
}

func validateCoreMeasuredBenchmarkArtifact(root string, raw []byte) (coreMeasuredBenchmarkArtifact, string, error) {
	if len(raw) == 0 || len(raw) > 1<<20 {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("evidence artifact size is outside the 1 MiB limit")
	}
	integrity, err := coreMeasuredBenchmarkIntegrity(raw)
	if err != nil {
		return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("verify artifact integrity: %w", err)
	}
	var artifact coreMeasuredBenchmarkArtifact
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&artifact); err != nil {
		return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("decode evidence artifact: %w", err)
	}
	if err := ensureCoreJSONEOF(decoder); err != nil {
		return coreMeasuredBenchmarkArtifact{}, "", err
	}
	if artifact.IntegritySHA256 == "" || artifact.IntegritySHA256 != integrity {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("artifact integrity_sha256 does not match canonical contents")
	}
	if artifact.Schema != "hami-benchmark-evidence/v2" {
		return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("unsupported benchmark evidence schema %q", artifact.Schema)
	}
	if artifact.ExperimentID == "" || len(artifact.ExperimentID) > 128 ||
		strings.ContainsAny(artifact.ExperimentID, " \t\r\n") {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("experiment_id is missing or invalid")
	}
	if artifact.MeasuredAt.IsZero() || artifact.MeasuredAt.After(time.Now().UTC().Add(5*time.Minute)) {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("measured_at_utc is missing or in the future")
	}
	if artifact.EvidenceClass != coreEvidenceTest {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("benchmark evidence must remain classified TEST")
	}
	if artifact.Operation.Name == "" || artifact.Operation.Source == "" ||
		artifact.Operation.Outcome == "" || artifact.Operation.BaselineWork == "" ||
		artifact.Operation.OptimizedWork == "" {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("operation identity, outcome, and baseline/optimized work descriptions are required")
	}
	if len(artifact.SourceSHA256) == 0 || artifact.SourceSHA256[artifact.Operation.Source] == "" {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("source_sha256 must pin the operation source")
	}
	for path, expected := range artifact.SourceSHA256 {
		if !isCoreSHA256(expected) {
			return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("source hash for %q is not a SHA-256 digest", path)
		}
		resolved, err := resolveCoreEvidenceSource(root, path)
		if err != nil {
			return coreMeasuredBenchmarkArtifact{}, "", err
		}
		actual, err := coreFileSHA256(resolved)
		if err != nil {
			return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("hash source %q: %w", path, err)
		}
		if actual != expected {
			return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("stale evidence: source hash mismatch for %s", path)
		}
	}
	if len(artifact.Command) == 0 || len(artifact.Profiles) < 2 ||
		len(artifact.Profiles) > 16 || len(artifact.Limitations) == 0 {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("command, at least two input profiles, and limitations are required")
	}
	if artifact.Correctness.Status != "PASS" || artifact.Correctness.Comparison == "" {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("correctness comparison must be recorded as PASS")
	}
	for _, key := range []string{"go_version", "goos", "goarch", "cpu", "gomaxprocs"} {
		if artifact.Environment[key] == "" {
			return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("environment is missing %q", key)
		}
	}
	if artifact.Environment["gomaxprocs"] != "1" {
		return coreMeasuredBenchmarkArtifact{}, "", errors.New("bounded benchmark evidence must record GOMAXPROCS=1")
	}
	seenProfiles := make(map[string]bool, len(artifact.Profiles))
	for _, profile := range artifact.Profiles {
		if profile.Name == "" || seenProfiles[profile.Name] || len(profile.InputShape) == 0 {
			return coreMeasuredBenchmarkArtifact{}, "", errors.New("profile names must be unique and each profile needs an input_shape")
		}
		seenProfiles[profile.Name] = true
		if len(profile.Baseline) < 3 || len(profile.Baseline) != len(profile.Optimized) {
			return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("profile %q must have at least three paired baseline/optimized samples", profile.Name)
		}
		for name, value := range profile.InputShape {
			if name == "" || math.IsNaN(value) || math.IsInf(value, 0) {
				return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("profile %q has an invalid input shape dimension", profile.Name)
			}
		}
		for _, sample := range append(append([]coreMeasuredBenchmarkSample(nil), profile.Baseline...), profile.Optimized...) {
			if sample.NSPerOp <= 0 || math.IsNaN(sample.NSPerOp) || math.IsInf(sample.NSPerOp, 0) {
				return coreMeasuredBenchmarkArtifact{}, "", fmt.Errorf("profile %q contains an invalid ns/op measurement", profile.Name)
			}
		}
	}
	for key, value := range artifact.Environment {
		if key == "" || value == "" {
			return coreMeasuredBenchmarkArtifact{}, "", errors.New("environment keys and values must be non-empty")
		}
	}
	digest := sha256.Sum256(raw)
	return artifact, hex.EncodeToString(digest[:]), nil
}

func coreMeasuredBenchmarkIntegrity(raw []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		return "", err
	}
	if err := ensureCoreJSONEOF(decoder); err != nil {
		return "", err
	}
	integrity, ok := document["integrity_sha256"].(string)
	if !ok || !isCoreSHA256(integrity) {
		return "", errors.New("integrity_sha256 is missing or invalid")
	}
	delete(document, "integrity_sha256")
	canonical, err := json.Marshal(document)
	if err != nil {
		return "", fmt.Errorf("canonicalize evidence artifact: %w", err)
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func ensureCoreJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("evidence artifact contains trailing JSON data")
		}
		return fmt.Errorf("decode trailing JSON data: %w", err)
	}
	return nil
}

func resolveCoreEvidenceSource(root, relative string) (string, error) {
	if filepath.IsAbs(relative) || !filepath.IsLocal(filepath.FromSlash(relative)) {
		return "", fmt.Errorf("source path %q must be repository-relative", relative)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve repository root symlinks: %w", err)
	}
	path := filepath.Join(root, filepath.FromSlash(relative))
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("inspect source %q: %w", relative, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("source %q is not a regular file", relative)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve source %q: %w", relative, err)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source %q resolves outside the repository", relative)
	}
	return resolved, nil
}

func isCoreSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && hex.EncodeToString(decoded) == value
}

func buildCoreMeasuredBenchmarkEvidence(
	artifact coreMeasuredBenchmarkArtifact,
	artifactSHA256 string,
) coreMeasuredBenchmarkEvidence {
	sourceHash := artifact.SourceSHA256[artifact.Operation.Source]
	evidenceID := coreKnowledgeID(
		"evidence", artifactSHA256, artifact.ExperimentID, artifact.IntegritySHA256,
	)
	entityID := coreKnowledgeID(
		"entity", artifact.Operation.Name, artifact.Operation.Source, sourceHash,
	)
	capabilityID := coreKnowledgeID(
		"capability", "benchmark-evidence-ingestion", artifactSHA256, coreDiscoveryVersion,
	)
	now := artifact.MeasuredAt.UTC()
	evidence := coreKnowledgeEvidence{
		ID: evidenceID, Kind: "benchmark_measurement",
		Claim:      "A local TEST benchmark measured the recorded baseline and optimized input profiles; it does not establish production or media-path performance.",
		SourcePath: artifact.Operation.Source, SourceSHA256: sourceHash,
		Class: coreEvidenceTest, Provenance: "validated local Go benchmark artifact",
		Confidence: 0.8, ObservedAt: now,
	}
	entity := coreKnowledgeEntity{
		ID: entityID, Kind: "operation", Name: artifact.Operation.Name,
		SourcePath: artifact.Operation.Source, SourceSHA256: sourceHash,
		EvidenceID: evidenceID, Class: coreEvidenceTest,
		Provenance: "benchmark artifact " + artifactSHA256,
		Confidence: evidence.Confidence, ObservedAt: now,
		Attributes: map[string]string{
			"experiment_id":  artifact.ExperimentID,
			"platform":       artifact.Environment["goos"] + "/" + artifact.Environment["goarch"],
			"input_profiles": strconv.Itoa(len(artifact.Profiles)),
		},
	}
	relation := coreKnowledgeRelation{
		ID:   coreKnowledgeID("relation", entityID, "measured_by", evidenceID),
		From: entityID, Kind: "measured_by", To: evidenceID, EvidenceID: evidenceID,
		SourceSHA256: sourceHash, Class: coreEvidenceTest,
		Provenance: "validated local Go benchmark artifact", Confidence: evidence.Confidence,
		ObservedAt: now,
	}
	capability := coreDiscoveredCapability{
		ID: capabilityID, Name: "validated benchmark evidence ingestion",
		EntityID: entityID, EntityName: entity.Name, EvidenceID: evidenceID,
		SourceSHA256: sourceHash, Class: coreEvidenceTest,
		Provenance: coreDiscoveryVersion, Confidence: evidence.Confidence, ObservedAt: now,
	}
	return coreMeasuredBenchmarkEvidence{
		ExperimentID: artifact.ExperimentID, ArtifactSHA256: artifactSHA256,
		IntegritySHA256: artifact.IntegritySHA256, Evidence: evidence,
		Operation: entity, Relations: []coreKnowledgeRelation{relation},
		Capability: capability, Artifact: artifact,
		Claims: assessCoreMeasuredBenchmarkClaims(artifact),
	}
}

func assessCoreMeasuredBenchmarkClaims(
	artifact coreMeasuredBenchmarkArtifact,
) coreDiscoveryClaimAssessment {
	assessment := coreDiscoveryClaimAssessment{
		Status: "insufficient_evidence", BestMeasuredStatus: "not_assessed",
		ParetoStatus: "not_assessed", SearchSpaceStatus: "not_exhausted",
		GlobalMinimumStatus: "not_claimable", RollbackStatus: "not_applicable_read_only_benchmark",
		Limitations: []string{
			"Global minimum is not inferred from the cheapest candidate observed; this evaluator has no proof checker for the relevant mechanism space.",
			"Cost claims apply only to the explicitly declared measurement boundary and cannot establish total-system savings when relevant work is excluded.",
			"Benchmark guarantee verification is reported by the artifact harness and is not an independent formal proof.",
			"Benchmark evidence ingestion does not apply a live configuration; promotion and rollback remain governed by the managed operator.",
		},
	}
	if artifact.EffectContract != nil {
		assessment.EffectContract = artifact.EffectContract.Statement
		assessment.EffectGuarantees = normalizedCoreClaimStrings(artifact.EffectContract.Guarantees)
	}
	if artifact.Boundary != nil {
		assessment.MeasurementBoundary = artifact.Boundary
	}
	assessment.MeasurementMethods = artifact.Methods
	if artifact.EffectContract == nil ||
		strings.TrimSpace(artifact.EffectContract.Statement) == "" ||
		len(normalizedCoreClaimStrings(artifact.EffectContract.Guarantees)) == 0 ||
		len(normalizedCoreClaimStrings(artifact.EffectContract.Guarantees)) != len(artifact.EffectContract.Guarantees) {
		assessment.Limitations = append(assessment.Limitations,
			"Effect contract and required guarantees are missing; neither candidate is admissible.")
		return assessment
	}
	if artifact.Boundary == nil ||
		len(normalizedCoreClaimStrings(artifact.Boundary.Included)) == 0 ||
		len(normalizedCoreClaimStrings(artifact.Boundary.Included)) != len(artifact.Boundary.Included) ||
		len(normalizedCoreClaimStrings(artifact.Boundary.Excluded)) == 0 ||
		len(normalizedCoreClaimStrings(artifact.Boundary.Excluded)) != len(artifact.Boundary.Excluded) {
		assessment.Limitations = append(assessment.Limitations,
			"Measurement boundary must explicitly identify included and excluded work.")
		return assessment
	}
	if !strings.EqualFold(strings.TrimSpace(artifact.Correctness.Status), "pass") ||
		strings.TrimSpace(artifact.Correctness.Comparison) == "" {
		assessment.Limitations = append(assessment.Limitations,
			"Effect equivalence has not been verified against the declared contract.")
		return assessment
	}
	verifiedGuarantees := make(map[string]bool, len(artifact.Correctness.VerifiedGuarantees))
	for _, guarantee := range artifact.Correctness.VerifiedGuarantees {
		verifiedGuarantees[strings.TrimSpace(guarantee)] = true
	}
	for _, guarantee := range assessment.EffectGuarantees {
		if !verifiedGuarantees[guarantee] {
			assessment.Limitations = append(assessment.Limitations,
				fmt.Sprintf("Declared effect guarantee %q lacks an explicit verification result.", guarantee))
			return assessment
		}
	}
	metrics := []string{"ns_per_op", "bytes_per_op", "allocations_per_op"}
	for _, metric := range metrics {
		if strings.TrimSpace(artifact.Methods[metric]) == "" {
			assessment.Limitations = append(assessment.Limitations,
				fmt.Sprintf("Measurement method for %s is missing.", metric))
			return assessment
		}
	}
	if len(artifact.Profiles) < 2 {
		assessment.Limitations = append(assessment.Limitations,
			"At least two input profiles are required for an evidence-based comparison.")
		return assessment
	}
	for _, profile := range artifact.Profiles {
		if len(profile.Baseline) < 3 || len(profile.Baseline) != len(profile.Optimized) {
			assessment.Limitations = append(assessment.Limitations,
				fmt.Sprintf("Profile %q lacks complete paired measurements.", profile.Name))
			return assessment
		}
	}
	assessment.Status = "assessed"
	assessment.BestMeasuredStatus = "assessed_by_metric_within_declared_boundary"
	assessment.ParetoStatus = "assessed_with_uncertainty_within_declared_boundary"
	for _, profile := range artifact.Profiles {
		claim := assessCoreProfileClaims(profile, artifact.Methods)
		assessment.Profiles = append(assessment.Profiles, claim)
	}
	if coreSearchSpaceExhausted(artifact.SearchSpace) {
		assessment.SearchSpaceStatus = "declared_search_space_exhausted"
	} else {
		assessment.Limitations = append(assessment.Limitations,
			"The declared mechanism search space is absent, incomplete, or not marked exhaustive.")
	}
	return assessment
}

func normalizedCoreClaimStrings(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func assessCoreProfileClaims(
	profile coreMeasuredBenchmarkProfile,
	methods map[string]string,
) coreProfileClaimAssessment {
	metricSamples := func(samples []coreMeasuredBenchmarkSample) map[string][]float64 {
		values := map[string][]float64{
			"ns_per_op": {}, "bytes_per_op": {}, "allocations_per_op": {},
		}
		for _, sample := range samples {
			values["ns_per_op"] = append(values["ns_per_op"], sample.NSPerOp)
			values["bytes_per_op"] = append(values["bytes_per_op"], float64(sample.BytesPerOp))
			values["allocations_per_op"] = append(values["allocations_per_op"], float64(sample.AllocationsPerOp))
		}
		return values
	}
	baseline, optimized := metricSamples(profile.Baseline), metricSamples(profile.Optimized)
	result := coreProfileClaimAssessment{
		Profile:              profile.Name,
		BestMeasuredByMetric: make(map[string][]string),
		CostVectors: map[string][]coreClaimCostMeasurement{
			"baseline": {}, "optimized": {},
		},
	}
	metricUnits := map[string]string{
		"ns_per_op": "ns/op", "bytes_per_op": "bytes/op",
		"allocations_per_op": "allocations/op",
	}
	metricDimensions := map[string]string{
		"ns_per_op": "computation", "bytes_per_op": "memory",
		"allocations_per_op": "memory",
	}
	for _, metric := range []string{"ns_per_op", "bytes_per_op", "allocations_per_op"} {
		baseMedian := coreMedianFloat(baseline[metric])
		optimizedMedian := coreMedianFloat(optimized[metric])
		result.BestMeasuredByMetric[metric] = []string{"baseline"}
		if optimizedMedian < baseMedian {
			result.BestMeasuredByMetric[metric] = []string{"optimized"}
		} else if optimizedMedian == baseMedian {
			result.BestMeasuredByMetric[metric] = []string{"baseline", "optimized"}
		}
		result.CostVectors["baseline"] = append(result.CostVectors["baseline"], coreClaimCostMeasurement{
			Dimension: metricDimensions[metric], Metric: metric, Unit: metricUnits[metric],
			Direction: "minimize", Value: baseMedian,
			Uncertainty: coreMedianAbsoluteDeviation(baseline[metric], baseMedian),
			Method:      methods[metric],
		})
		result.CostVectors["optimized"] = append(result.CostVectors["optimized"], coreClaimCostMeasurement{
			Dimension: metricDimensions[metric], Metric: metric, Unit: metricUnits[metric],
			Direction: "minimize", Value: optimizedMedian,
			Uncertainty: coreMedianAbsoluteDeviation(optimized[metric], optimizedMedian),
			Method:      methods[metric],
		})
	}
	if !coreCostVectorRobustlyDominates(result.CostVectors["optimized"], result.CostVectors["baseline"]) {
		result.ParetoEfficientCandidates = append(result.ParetoEfficientCandidates, "baseline")
	}
	if !coreCostVectorRobustlyDominates(result.CostVectors["baseline"], result.CostVectors["optimized"]) {
		result.ParetoEfficientCandidates = append(result.ParetoEfficientCandidates, "optimized")
	}
	return result
}

func coreMedianAbsoluteDeviation(values []float64, median float64) float64 {
	deviations := make([]float64, len(values))
	for index, value := range values {
		deviations[index] = math.Abs(value - median)
	}
	return coreMedianFloat(deviations)
}

func coreCostVectorRobustlyDominates(left, right []coreClaimCostMeasurement) bool {
	if len(left) == 0 || len(left) != len(right) {
		return false
	}
	strict := false
	for index := range left {
		if left[index].Dimension != right[index].Dimension ||
			left[index].Metric != right[index].Metric ||
			left[index].Unit != right[index].Unit ||
			left[index].Direction != right[index].Direction ||
			left[index].Method != right[index].Method {
			return false
		}
		leftLower := left[index].Value - left[index].Uncertainty
		leftUpper := left[index].Value + left[index].Uncertainty
		rightLower := right[index].Value - right[index].Uncertainty
		rightUpper := right[index].Value + right[index].Uncertainty
		switch left[index].Direction {
		case "minimize":
			if leftUpper > rightLower {
				return false
			}
			strict = strict || leftUpper < rightLower
		case "maximize":
			if leftLower < rightUpper {
				return false
			}
			strict = strict || leftLower > rightUpper
		default:
			return false
		}
	}
	return strict
}

func unassessedCoreDiscoveryClaims() coreDiscoveryClaimAssessment {
	return coreDiscoveryClaimAssessment{
		Status: "insufficient_evidence", BestMeasuredStatus: "not_assessed",
		ParetoStatus: "not_assessed", SearchSpaceStatus: "not_exhausted",
		GlobalMinimumStatus: "not_claimable", RollbackStatus: "not_applicable",
		Limitations: []string{
			"This discovery result contains no effect-equivalence contract and complete multi-dimensional cost vector.",
			"Global minimum is not inferred from the cheapest candidate observed; no proof checker covers the relevant mechanism space.",
		},
	}
}

func coreSearchSpaceExhausted(space *coreDiscoverySearchSpace) bool {
	if space == nil || strings.TrimSpace(space.ID) == "" || !space.Exhaustive ||
		len(space.DeclaredCandidateIDs) != 2 || len(space.EvaluatedCandidateIDs) != 2 ||
		len(space.DeclaredCandidateIDs) != len(space.EvaluatedCandidateIDs) {
		return false
	}
	declared := make(map[string]bool, len(space.DeclaredCandidateIDs))
	for _, id := range space.DeclaredCandidateIDs {
		if strings.TrimSpace(id) == "" || declared[id] {
			return false
		}
		declared[id] = true
	}
	if !declared["baseline"] || !declared["optimized"] {
		return false
	}
	for _, id := range space.EvaluatedCandidateIDs {
		if !declared[id] {
			return false
		}
		delete(declared, id)
	}
	return len(declared) == 0
}

func runCoreDiscoveryAgentCommand(args []string) error {
	fs := flag.NewFlagSet("core discovery-agent", flag.ContinueOnError)
	root := fs.String("root", "", "source tree to inspect (defaults to the current repository)")
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	interval := fs.Duration("interval", time.Minute, "minimum delay between bounded discovery cycles")
	maxRuntime := fs.Duration("max-runtime", time.Hour, "maximum continuous run time")
	count := fs.Int("count", 0, "number of cycles (0 runs until interrupted, max-runtime, or the 24-cycle ceiling)")
	authorize := fs.Bool("authorize-safe-experiment", false, "authorize only bounded AST-interpreter experiments in each cycle")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core discovery-agent does not accept positional arguments")
	}
	if *interval < time.Second || *interval > time.Hour {
		return fmt.Errorf("discovery-agent interval must be between 1s and 1h")
	}
	if *maxRuntime < time.Second || *maxRuntime > 24*time.Hour {
		return fmt.Errorf("discovery-agent max-runtime must be between 1s and 24h")
	}
	if *count < 0 || *count > 24 {
		return fmt.Errorf("discovery-agent count must be between 0 and 24")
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
	return runCoreDiscoveryAgent(ctx, repoRoot, *store, *interval, *maxRuntime, *count, *authorize, os.Stdout, os.Stderr)
}

func runCoreDiscoveryAgent(
	parent context.Context,
	root, store string,
	interval, maxRuntime time.Duration,
	count int,
	authorize bool,
	stdout, stderr io.Writer,
) error {
	return runCoreDiscoveryAgentWithObserver(
		parent, root, store, interval, maxRuntime, count, authorize,
		stdout, stderr, observeCoreMachine,
	)
}

type coreDiscoveryMachineObserver func(context.Context, bool) (coreObservation, error)

func runCoreDiscoveryAgentWithObserver(
	parent context.Context,
	root, store string,
	interval, maxRuntime time.Duration,
	count int,
	authorize bool,
	stdout, stderr io.Writer,
	observe coreDiscoveryMachineObserver,
) error {
	ctx, cancel := context.WithTimeout(parent, maxRuntime)
	defer cancel()
	if count < 0 || count > coreDiscoveryMaxAgentCycles ||
		interval < time.Second || interval > time.Hour ||
		maxRuntime < time.Second || maxRuntime > 24*time.Hour {
		return fmt.Errorf("discovery agent limits are outside the configured safety envelope")
	}
	if count == 0 {
		count = coreDiscoveryMaxAgentCycles
	}
	for cycle := 0; cycle < count; cycle++ {
		if err := ctx.Err(); err != nil {
			return nil
		}
		fmt.Fprintf(stderr, "Hami Core discovery cycle %d starting\n", cycle+1)
		output, err := runCoreDiscoveryCycleContextWithObserver(
			ctx, root, store, authorize, cycle == 0, observe,
		)
		if writeErr := writeCoreJSON(stdout, output); writeErr != nil {
			return errors.Join(err, writeErr)
		}
		if err != nil {
			fmt.Fprintf(stderr, "Hami Core discovery cycle %d stopped safely: %v\n", cycle+1, err)
			return fmt.Errorf("discovery cycle %d: %w", cycle+1, err)
		}
		if count != 0 && cycle+1 == count {
			return nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func runCoreDiscoveryCycle(root, store string, authorize bool) (coreDiscoveryCycleOutput, error) {
	return runCoreDiscoveryCycleContext(context.Background(), root, store, authorize, true)
}

func runCoreDiscoveryCycleContext(
	ctx context.Context,
	root, store string,
	authorize bool,
	recordRestart bool,
) (coreDiscoveryCycleOutput, error) {
	return runCoreDiscoveryCycleContextWithObserver(
		ctx, root, store, authorize, recordRestart, observeCoreMachine,
	)
}

func runCoreDiscoveryCycleContextWithObserver(
	ctx context.Context,
	root, store string,
	authorize bool,
	recordRestart bool,
	observe coreDiscoveryMachineObserver,
) (coreDiscoveryCycleOutput, error) {
	return runCoreDiscoveryCycleContextWithOptions(
		ctx, root, store, authorize, recordRestart, observe, false,
	)
}

func runCoreDiscoveryCycleContextWithEvidenceObserver(
	ctx context.Context,
	root, store string,
	recordRestart bool,
	observe coreDiscoveryMachineObserver,
) (coreDiscoveryCycleOutput, error) {
	return runCoreDiscoveryCycleContextWithOptions(
		ctx, root, store, false, recordRestart, observe, true,
	)
}

func runCoreDiscoveryCycleContextWithOptions(
	ctx context.Context,
	root, store string,
	authorize bool,
	recordRestart bool,
	observe coreDiscoveryMachineObserver,
	focusEvidence bool,
) (coreDiscoveryCycleOutput, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return coreDiscoveryCycleOutput{}, fmt.Errorf("resolve source root: %w", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		return coreDiscoveryCycleOutput{}, fmt.Errorf("inspect source root: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return coreDiscoveryCycleOutput{}, fmt.Errorf("source root %q is not a directory", root)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		return coreDiscoveryCycleOutput{}, fmt.Errorf("recover discovery ledger: %w", err)
	}
	output := coreDiscoveryCycleOutput{Message: "Hami Core inspected source and has not yet established a discovery."}
	if recordRestart && len(events) > 0 {
		recovery := coreRestartRecovery{
			Mode: "source_discovery", Recovered: len(events), LastHash: events[len(events)-1].Hash,
			IntegrityOK: true, SelectionUses: "hash-verified source inventory and prior discovery experiment outcomes",
		}
		if _, err := appendCoreEvent(store, "restart_recovery", coreDiscoveryVersion, recovery); err != nil {
			return output, fmt.Errorf("persist discovery restart recovery: %w", err)
		}
		events, err = readCoreLedger(store)
		if err != nil {
			return output, fmt.Errorf("reload discovery ledger: %w", err)
		}
	}

	observation, err := observe(ctx, false)
	if err != nil {
		return output, fmt.Errorf("observe machine before source discovery: %w", err)
	}
	observation, observationEvent, err := persistCoreDiscoveryMachineObservation(
		store, observation, coreObservation{}, false,
	)
	if err != nil {
		return output, fmt.Errorf("persist discovery machine observation: %w", err)
	}
	output.MachineObservationEventID = observationEvent.EventID
	output.MachineObservation = &observation
	model := buildCoreMachineModel(observation, observationEvent.EventID)
	modelEvent, err := appendCoreEvent(store, "machine_model", coreDiscoveryVersion, model)
	if err != nil {
		return output, fmt.Errorf("persist discovery machine model: %w", err)
	}
	output.MachineModelEventID = modelEvent.EventID

	if focusEvidence {
		events, err = readCoreLedger(store)
		if err != nil {
			return output, fmt.Errorf("reload measured evidence: %w", err)
		}
		plans, statuses, err := buildCoreMeasuredBenchmarkPlans(root, events)
		if err != nil {
			return output, err
		}
		output.EvidenceCandidates = statuses
		output.CandidateScores = coreDiscoveryCandidateScores(nil, plans)
		if len(plans) == 0 {
			output.FollowupStatus = coreEvidenceNoPlanStatus(statuses)
			output.Message = "Hami Core observed the host and retrieved prior TEST evidence, but no fresh eligible follow-up remains."
			return output, nil
		}
		return runCoreMeasuredEvidencePlan(
			ctx, store, observation, observationEvent, modelEvent, plans[0], plans, statuses, output,
		)
	}

	inventory, functions, err := inspectCoreRepository(ctx, root)
	if err != nil {
		return output, err
	}
	events, err = readCoreLedger(store)
	if err != nil {
		return output, fmt.Errorf("reload source inventory history: %w", err)
	}
	inventoryEvent, exists := latestMatchingCoreInventory(events, inventory.Fingerprint)
	if !exists {
		inventoryEvent, err = persistCoreRepositoryInventory(store, inventory, events)
		if err != nil {
			return output, fmt.Errorf("persist repository inventory: %w", err)
		}
	}
	output.InventoryEventID = inventoryEvent.EventID
	output.Inventory = inventory
	events, err = readCoreLedger(store)
	if err != nil {
		return output, fmt.Errorf("reload inventory evidence: %w", err)
	}
	architecture, err := buildCoreDeliveryArchitecture(
		inventory, functions, inventoryEvent.EventID, events,
	)
	if err != nil {
		return output, fmt.Errorf("reconstruct source delivery architecture: %w", err)
	}
	architectureEvent, err := persistCoreDeliveryArchitecture(store, architecture, events)
	if err != nil {
		return output, fmt.Errorf("persist source delivery architecture: %w", err)
	}
	if err := json.Unmarshal(architectureEvent.Payload, &architecture); err != nil {
		return output, fmt.Errorf("decode persisted source delivery architecture: %w", err)
	}
	output.Architecture = &architecture
	output.ArchitectureEventID = architectureEvent.EventID
	events, err = readCoreLedger(store)
	if err != nil {
		return output, fmt.Errorf("reload architecture evidence: %w", err)
	}
	plans := buildCoreDiscoveryPlans(inventory, functions, events)
	measuredPlans, evidenceStatuses, err := buildCoreMeasuredBenchmarkPlans(root, events)
	if err != nil {
		return output, err
	}
	plans = append(plans, measuredPlans...)
	output.EvidenceCandidates = evidenceStatuses
	machinePlan := buildCoreMachineResourcePlan(root, observation, observationEvent.EventID, events, time.Now().UTC())
	output.CandidateScores = coreDiscoveryCandidateScores(machinePlan, plans)
	if machinePlan != nil {
		bestSourceScore := 0.0
		for _, plan := range plans {
			score := coreDiscoverySourcePlanScore(plan)
			if score > bestSourceScore {
				bestSourceScore = score
			}
		}
		if machinePlan.Score >= bestSourceScore {
			return runCoreMachineDiscoveryCycle(
				ctx, store, observe, observation, observationEvent,
				inventoryEvent, machinePlan, output,
			)
		}
	}
	if len(plans) == 0 {
		if machinePlan != nil {
			output.Message = "Hami Core retained the resource observation but selected no experiment because another candidate has higher expected value or the same condition was recently tested."
		} else {
			output.Message = "Hami Core recorded source facts, but found no unattempted function that fits the bounded interpreter."
		}
		action := coreDiscoveryAction{
			ID: "source-scan-" + inventory.Fingerprint[:16], Kind: "source_inspection",
			Status: "completed_no_safe_experiment", Actor: "HAMI", Scope: "read-only Go AST inspection",
			Class: coreEvidenceReal, Provenance: coreDiscoveryVersion, OccurredAt: time.Now().UTC(),
		}
		if _, err := appendCoreEvent(store, "discovery_action", coreDiscoveryVersion, action); err != nil {
			return output, fmt.Errorf("persist no-action discovery record: %w", err)
		}
		return output, nil
	}
	sort.Slice(plans, func(i, j int) bool {
		left, right := coreDiscoverySourcePlanScore(plans[i]), coreDiscoverySourcePlanScore(plans[j])
		if left != right {
			return left > right
		}
		return plans[i].Experiment.ID < plans[j].Experiment.ID
	})
	selected := plans[0]
	if selected.Experiment.Domain == "benchmark_evidence_followup" {
		return runCoreMeasuredEvidencePlan(
			ctx, store, observation, observationEvent, modelEvent,
			selected, plans, evidenceStatuses, output,
		)
	}
	output.Hypotheses = selected.Hypotheses
	hypothesisEvent, err := appendCoreEvent(store, "discovery_hypotheses", coreDiscoveryVersion, selected.Hypotheses)
	if err != nil {
		return output, fmt.Errorf("persist source-derived hypotheses: %w", err)
	}
	output.HypothesisEventID = hypothesisEvent.EventID
	output.Experiment = &selected.Experiment
	output.ExperimentEventID = ""
	experimentEvent, err := appendCoreEvent(store, "discovery_experiment_proposed", coreDiscoveryVersion, selected.Experiment)
	if err != nil {
		return output, fmt.Errorf("persist generated experiment: %w", err)
	}
	output.ExperimentEventID = experimentEvent.EventID
	decision := coreDecision{
		AlgorithmVersion: coreDiscoveryVersion, Status: "selected",
		Hypothesis: selected.Experiment.Hypothesis,
		Hypotheses: []coreHypothesis{
			{ID: selected.Hypotheses[0].ID, Statement: selected.Hypotheses[0].Statement, Prediction: selected.Hypotheses[0].Prediction, Confidence: selected.Hypotheses[0].Confidence, Status: selected.Hypotheses[0].Status},
			{ID: selected.Hypotheses[1].ID, Statement: selected.Hypotheses[1].Statement, Prediction: selected.Hypotheses[1].Prediction, Confidence: selected.Hypotheses[1].Confidence, Status: selected.Hypotheses[1].Status},
		},
		Prediction: selected.Experiment.ExpectedResult, Confidence: selected.Experiment.Confidence,
		Rationale: selected.ScoreReason,
		EvidenceEventIDs: append(
			[]string{observationEvent.EventID, inventoryEvent.EventID, hypothesisEvent.EventID},
			selected.PriorEvidenceIDs...,
		),
		CandidateScores: output.CandidateScores,
	}
	decisionEvent, err := appendCoreEvent(store, "discovery_decision", coreDiscoveryVersion, decision)
	if err != nil {
		return output, fmt.Errorf("persist experiment decision: %w", err)
	}
	output.DecisionEventID = decisionEvent.EventID

	authorization := authorizeCoreDiscoveryExperiment(selected.Experiment, authorize, time.Now().UTC())
	output.Authorization = &authorization
	authorizationEvent, err := appendCoreEvent(store, "autonomy_decision", coreDiscoveryVersion, authorization)
	if err != nil {
		return output, fmt.Errorf("persist safe-experiment authorization: %w", err)
	}
	output.AuthorizationEventID = authorizationEvent.EventID
	if !authorization.Allowed {
		action := coreDiscoveryAction{
			ID: selected.Experiment.ID + "/authorize", Kind: "experiment_authorization",
			Status: "denied", Actor: "HAMI", Scope: authorization.Scope, ExperimentID: selected.Experiment.ID,
			SourceSHA256: selected.Experiment.SourceSHA256,
			EvidenceIDs:  []string{authorizationEvent.EventID}, Class: coreEvidenceHypothesis,
			Provenance: coreDiscoveryVersion, OccurredAt: time.Now().UTC(),
		}
		if _, err := appendCoreEvent(store, "discovery_action", coreDiscoveryVersion, action); err != nil {
			return output, fmt.Errorf("persist denied action: %w", err)
		}
		output.Message = "Hami Core discovered source capabilities and designed a bounded experiment; execution awaits explicit operator authorization."
		return output, nil
	}

	if err := validateCoreDiscoveryAuthorization(selected.Experiment, authorization, time.Now().UTC()); err != nil {
		return output, err
	}
	start := struct {
		Experiment    coreDiscoveryExperiment `json:"experiment"`
		Authorization coreAutonomyDecision    `json:"authorization"`
		Runner        string                  `json:"runner"`
	}{
		Experiment: selected.Experiment, Authorization: authorization,
		Runner: "restricted interpreter for an allowlisted Go AST subset; no Go code is compiled or executed",
	}
	startEvent, err := appendCoreEvent(store, "discovery_experiment_started", coreDiscoveryVersion, start)
	if err != nil {
		return output, fmt.Errorf("persist experiment start: %w", err)
	}
	output.StartedEventID = startEvent.EventID
	result := runCoreDiscoveryExperiment(ctx, root, selected.Function, selected.Experiment)
	resultEvent, err := appendCoreEvent(store, "discovery_experiment_result", coreDiscoveryVersion, result)
	if err != nil {
		return output, fmt.Errorf("persist safe interpreter result: %w", err)
	}
	output.Result = &result
	output.ResultEventID = resultEvent.EventID
	evaluation := evaluateCoreDiscovery(selected.Experiment, result, resultEvent.EventID)
	output.Evaluation = &evaluation
	evaluationEvent, err := appendCoreEvent(store, "discovery_evaluation", coreDiscoveryVersion, evaluation)
	if err != nil {
		return output, fmt.Errorf("persist experiment evaluation: %w", err)
	}
	output.EvaluationEventID = evaluationEvent.EventID
	if evaluation.Status == "supported" {
		record := coreDiscoveryRecord{
			ID:        "discovery-" + selected.Experiment.CandidateID + "-" + selected.Experiment.Stage,
			Statement: evaluation.Interpretation, Status: evaluation.Status,
			ExperimentID: selected.Experiment.ID,
			EvidenceIDs:  []string{inventoryEvent.EventID, hypothesisEvent.EventID, startEvent.EventID, resultEvent.EventID, evaluationEvent.EventID},
			SourceSHA256: selected.Experiment.SourceSHA256, Class: coreEvidenceTest,
			Provenance: coreDiscoveryVersion, Confidence: evaluation.UpdatedHypothesisConfidences[selected.Hypotheses[0].ID],
			DiscoveredAt: time.Now().UTC(),
			Limitations: []string{
				"Step counts come from a restricted AST interpreter, not native execution or wall-clock performance.",
				"Evidence applies only to the pinned source hash and the tested synthetic input sizes.",
			},
		}
		discoveryEvent, err := appendCoreEvent(store, "discovery", coreDiscoveryVersion, record)
		if err != nil {
			return output, fmt.Errorf("persist supported discovery: %w", err)
		}
		output.DiscoveryEventID = discoveryEvent.EventID
		output.Discovery = &record
	}
	action := coreDiscoveryAction{
		ID: selected.Experiment.ID + "/execute", Kind: "restricted_ast_experiment",
		Status: result.Status, Actor: "HAMI", Scope: authorization.Scope, ExperimentID: selected.Experiment.ID,
		SourceSHA256: selected.Experiment.SourceSHA256,
		EvidenceIDs:  []string{authorizationEvent.EventID, startEvent.EventID, resultEvent.EventID, evaluationEvent.EventID},
		Class:        coreEvidenceTest, Provenance: coreDiscoveryVersion, OccurredAt: time.Now().UTC(),
	}
	if _, err := appendCoreEvent(store, "discovery_action", coreDiscoveryVersion, action); err != nil {
		return output, fmt.Errorf("persist executed action: %w", err)
	}
	output.Message = "Hami Core inspected unfamiliar source, generated competing hypotheses, designed and authorized a bounded AST experiment, evaluated its measured result, and persisted the outcome."
	if result.Status != "passed" {
		return output, fmt.Errorf("safe discovery experiment %s failed: %s", result.ExperimentID, result.Failure)
	}
	return output, nil
}

func runCoreMeasuredEvidencePlan(
	ctx context.Context,
	store string,
	observation coreObservation,
	observationEvent, modelEvent coreLedgerEvent,
	selected coreDiscoveryPlan,
	alternatives []coreDiscoveryPlan,
	statuses []coreEvidenceCandidateStatus,
	output coreDiscoveryCycleOutput,
) (coreDiscoveryCycleOutput, error) {
	if err := ctx.Err(); err != nil {
		return output, err
	}
	if len(selected.Experiment.EvidenceIDs) == 0 || len(selected.Hypotheses) == 0 {
		return output, errors.New("selected evidence follow-up has no evidence reference or hypothesis")
	}
	events, err := readCoreLedger(store)
	if err != nil {
		return output, fmt.Errorf("reload selected benchmark evidence: %w", err)
	}
	var evidence coreMeasuredBenchmarkEvidence
	for _, event := range events {
		if event.EventID != selected.Experiment.EvidenceIDs[0] {
			continue
		}
		if err := json.Unmarshal(event.Payload, &evidence); err != nil {
			return output, fmt.Errorf("decode selected benchmark evidence %s: %w", event.EventID, err)
		}
		break
	}
	if evidence.ArtifactSHA256 == "" {
		return output, errors.New("selected benchmark evidence event is missing from the verified ledger")
	}
	output.EvidenceCandidates = statuses
	output.CandidateScores = coreDiscoveryCandidateScores(nil, alternatives)
	output.Hypotheses = selected.Hypotheses
	output.Experiment = &selected.Experiment
	hypothesisEvent, err := appendCoreEvent(
		store, "discovery_hypotheses", coreDiscoveryVersion, selected.Hypotheses,
	)
	if err != nil {
		return output, fmt.Errorf("persist evidence-derived hypothesis: %w", err)
	}
	output.HypothesisEventID = hypothesisEvent.EventID
	experimentEvent, err := appendCoreEvent(
		store, "discovery_experiment_proposed", coreDiscoveryVersion, selected.Experiment,
	)
	if err != nil {
		return output, fmt.Errorf("persist evidence-derived follow-up: %w", err)
	}
	output.ExperimentEventID = experimentEvent.EventID
	evidenceIDs := append([]string(nil), selected.Experiment.EvidenceIDs...)
	evidenceIDs = append(evidenceIDs, observationEvent.EventID, modelEvent.EventID, hypothesisEvent.EventID)
	for _, event := range events {
		if event.EventType != "resource_assessment" {
			continue
		}
		var assessment coreResourceAssessment
		if json.Unmarshal(event.Payload, &assessment) == nil &&
			assessment.ObservationEventID == observationEvent.EventID {
			evidenceIDs = append(evidenceIDs, event.EventID)
			break
		}
	}
	decision := coreDecision{
		AlgorithmVersion: coreDiscoveryVersion, Status: "selected_pending_gates",
		Hypothesis: selected.Experiment.Hypothesis,
		Hypotheses: []coreHypothesis{{
			ID: selected.Hypotheses[0].ID, Statement: selected.Hypotheses[0].Statement,
			Prediction: selected.Hypotheses[0].Prediction,
			Confidence: selected.Hypotheses[0].Confidence, Status: selected.Hypotheses[0].Status,
		}},
		Prediction: selected.Experiment.ExpectedResult,
		Confidence: selected.Experiment.Confidence, Rationale: selected.Experiment.SelectionReason,
		EvidenceEventIDs: deduplicateStrings(evidenceIDs),
		CandidateScores:  output.CandidateScores,
	}
	decisionEvent, err := appendCoreEvent(store, "discovery_decision", coreDiscoveryVersion, decision)
	if err != nil {
		return output, fmt.Errorf("persist evidence-driven selection: %w", err)
	}
	output.DecisionEventID = decisionEvent.EventID

	resourceAllowed, resourceReason := coreMeasuredBenchmarkResourceGate(observation)
	authorization := coreAutonomyDecision{
		Decision: "deny", Level: "red",
		Scope: selected.Experiment.SafetyClass, CandidateID: selected.Experiment.ID,
		SourceSHA256: selected.Experiment.SourceSHA256, Allowed: false,
		Reason: "No explicit operator authorization was supplied for this exact native benchmark.",
		ProhibitedActions: []string{
			"native benchmark execution", "media startup", "network access",
			"production changes", "process termination", "external communication",
		},
	}
	if !resourceAllowed {
		authorization.Reason += " Resource gate: " + resourceReason
	}
	authorizationEvent, err := appendCoreEvent(
		store, "autonomy_decision", coreDiscoveryVersion, authorization,
	)
	if err != nil {
		return output, fmt.Errorf("persist evidence-follow-up authorization decision: %w", err)
	}
	output.AuthorizationEventID = authorizationEvent.EventID
	output.Authorization = &authorization
	actionStatus := "blocked_authorization"
	output.FollowupStatus = "needs_authorization"
	if !resourceAllowed {
		actionStatus = "blocked_resource_and_authorization"
		output.FollowupStatus = actionStatus
	}
	actionEvidence := append([]string(nil), evidenceIDs...)
	actionEvidence = append(actionEvidence, experimentEvent.EventID, decisionEvent.EventID, authorizationEvent.EventID)
	action := coreDiscoveryAction{
		ID: selected.Experiment.ID + "/gate", Kind: "bounded_benchmark_followup",
		Status: actionStatus, Actor: "HAMI", Scope: selected.Experiment.SafetyClass,
		TargetEntityID: evidence.Operation.ID, CapabilityID: evidence.Capability.ID,
		ExperimentID:         selected.Experiment.ID,
		AuthorizationEventID: authorizationEvent.EventID,
		TargetOwnership:      "The target is a repository benchmark; no process or shared service is controlled.",
		PredictedEffect:      selected.Experiment.ExpectedResult,
		CleanupPlan:          "No benchmark subprocess is started; no cleanup or rollback action is required.",
		SourceSHA256:         selected.Experiment.SourceSHA256,
		EvidenceIDs:          deduplicateStrings(actionEvidence), Class: coreEvidenceHypothesis,
		Provenance: coreDiscoveryVersion, OccurredAt: time.Now().UTC(),
	}
	actionEvent, err := appendCoreEvent(store, "discovery_action", coreDiscoveryVersion, action)
	if err != nil {
		return output, fmt.Errorf("persist blocked evidence-follow-up action: %w", err)
	}
	for index := range output.EvidenceCandidates {
		if output.EvidenceCandidates[index].FollowupID == selected.Experiment.ID {
			output.EvidenceCandidates[index].Status = output.FollowupStatus
			output.EvidenceCandidates[index].Reason = authorization.Reason
			output.EvidenceCandidates[index].RelatedEventID = actionEvent.EventID
		}
	}
	output.Message = "Hami Core validated and persisted TEST benchmark evidence, observed the host, generated a falsifiable HYPOTHESIS, selected a follow-up using the existing discovery score, and recorded that execution was blocked by the applicable gates."
	return output, nil
}

func coreMeasuredBenchmarkResourceGate(observation coreObservation) (bool, string) {
	assessment := observation.ResourceAssessment
	if assessment == nil {
		return false, "the existing Core resource assessment is unavailable"
	}
	swapUsed, available := coreDiscoveryMeasurement(observation, "swap_used_bytes")
	if !available {
		return false, "used-swap telemetry is unavailable"
	}
	if swapUsed > float64(coreResourceMaxUsedSwapBytes) {
		return false, "used swap exceeds the existing protected 512 MiB stop rule"
	}
	if assessment.MemoryPressureState != "normal" {
		return false, "memory pressure is not confirmed NORMAL"
	}
	if assessment.CPUState == "saturated" {
		return false, "the existing Core resource assessment reports saturated CPU"
	}
	if strings.HasPrefix(assessment.ExistingMediaGate, "blocked:") {
		return false, assessment.ExistingMediaGate
	}
	if strings.HasPrefix(assessment.ExistingMediaGate, "unknown:") {
		return false, assessment.ExistingMediaGate
	}
	return true, "existing host resource assessment meets observed gates"
}

func coreEvidenceNoPlanStatus(statuses []coreEvidenceCandidateStatus) string {
	for _, preferred := range []string{
		"blocked_resource", "blocked_resource_and_authorization", "needs_authorization",
		"completed", "failed", "inconclusive", "stale_evidence", "pending",
	} {
		for _, status := range statuses {
			if status.Status == preferred {
				return preferred
			}
		}
	}
	return "no_eligible_followup"
}

func persistCoreDiscoveryMachineObservation(
	store string,
	observation, previous coreObservation,
	hasPrevious bool,
) (coreObservation, coreLedgerEvent, error) {
	if observation.EvidenceClass == "" {
		observation.EvidenceClass = coreEvidenceTest
	}
	if hasPrevious {
		addCoreNetworkDelta(&observation, previous)
		addCoreResourceDeltas(&observation, previous)
	}
	event, err := appendCoreEvent(store, "machine_observation", coreDiscoveryVersion, observation)
	if err != nil {
		return coreObservation{}, coreLedgerEvent{}, err
	}
	assessment := assessCoreResourceObservation(observation, previous, hasPrevious)
	assessment.ObservationEventID = event.EventID
	if _, err := appendCoreEvent(store, "resource_assessment", coreResourceAlgorithmVersion, assessment); err != nil {
		return coreObservation{}, coreLedgerEvent{}, err
	}
	observation.ResourceAssessment = &assessment
	return observation, event, nil
}

func coreDiscoveryMeasurement(observation coreObservation, name string) (float64, bool) {
	for _, reading := range observation.Measurements {
		if reading.Name != name || reading.Status != "available" {
			continue
		}
		if math.IsNaN(reading.Value) || math.IsInf(reading.Value, 0) {
			return 0, false
		}
		return reading.Value, true
	}
	return 0, false
}

func coreDiscoveryMeasurementStatus(observation coreObservation, name string) string {
	for _, reading := range observation.Measurements {
		if reading.Name == name {
			return reading.Status
		}
	}
	return "unknown"
}

func coreDiscoveryResourceConditionFingerprint(observation coreObservation) string {
	pressure, pressureOK := coreDiscoveryMeasurement(observation, "memory_pressure_level")
	swapUsed, swapOK := coreDiscoveryMeasurement(observation, "swap_used_bytes")
	available, availableOK := coreDiscoveryMeasurement(observation, "memory_available_bytes")
	cpuIdle, cpuOK := coreDiscoveryMeasurement(observation, "system_cpu_idle_percent")
	compressed, compressedOK := coreDiscoveryMeasurement(observation, "memory_compressed_occupied_bytes")
	processInventory := coreDiscoveryMeasurementStatus(observation, "process_inventory")
	pressureState := "unknown"
	if pressureOK {
		pressureState = fmt.Sprintf("level-%.0f", pressure)
	}
	swapBand := "unknown"
	if swapOK {
		switch {
		case swapUsed == 0:
			swapBand = "zero"
		case swapUsed <= float64(coreResourceMaxUsedSwapBytes):
			swapBand = "below-existing-gate"
		case swapUsed <= 2<<30:
			swapBand = "above-gate-to-2gib"
		default:
			swapBand = "above-2gib"
		}
	}
	availableBand := "unknown"
	if availableOK {
		switch {
		case available < 4<<30:
			availableBand = "below-4gib"
		case available < 8<<30:
			availableBand = "4-to-8gib"
		default:
			availableBand = "at-least-8gib"
		}
	}
	cpuBand := "unknown"
	if cpuOK {
		switch {
		case cpuIdle < 30:
			cpuBand = "below-30-percent-idle"
		case cpuIdle < 50:
			cpuBand = "30-to-50-percent-idle"
		default:
			cpuBand = "at-least-50-percent-idle"
		}
	}
	compressionStatus := "unavailable"
	if compressedOK && compressed > 0 {
		compressionStatus = "present"
	} else if compressedOK {
		compressionStatus = "zero"
	}
	signature := strings.Join([]string{
		pressureState, swapBand, availableBand, cpuBand, compressionStatus, processInventory,
		coreDiscoveryMeasurementStatus(observation, "pageins_total"),
		coreDiscoveryMeasurementStatus(observation, "pageouts_total"),
		coreDiscoveryMeasurementStatus(observation, "swapouts_total"),
	}, "|")
	return coreKnowledgeID("machine-condition", signature, "", coreDiscoveryVersion)
}

func buildCoreMachineResourcePlan(
	root string,
	observation coreObservation,
	observationEventID string,
	events []coreLedgerEvent,
	now time.Time,
) *coreDiscoveryPlan {
	pressure, hasPressure := coreDiscoveryMeasurement(observation, "memory_pressure_level")
	swapUsed, hasSwap := coreDiscoveryMeasurement(observation, "swap_used_bytes")
	if !(hasPressure && pressure > coreResourceNormalPressureLevel) &&
		!(hasSwap && swapUsed > float64(coreResourceMaxUsedSwapBytes)) {
		return nil
	}
	fingerprint := coreDiscoveryResourceConditionFingerprint(observation)
	for _, event := range events {
		if event.EventType != "discovery_experiment_proposed" &&
			event.EventType != "discovery_experiment_result" {
			continue
		}
		var prior coreDiscoveryExperiment
		if event.EventType == "discovery_experiment_proposed" {
			if json.Unmarshal(event.Payload, &prior) != nil {
				continue
			}
		} else {
			var result coreDiscoveryExperimentResult
			if json.Unmarshal(event.Payload, &result) != nil {
				continue
			}
			if result.Domain != "machine_resource" {
				continue
			}
			prior.Domain = result.Domain
			prior.ConditionFingerprint = result.ConditionFingerprint
		}
		if prior.Domain != "machine_resource" || prior.ConditionFingerprint != fingerprint {
			continue
		}
		age := now.Sub(event.OccurredAt)
		if age >= 0 && age < coreDiscoveryResourceCooldown {
			return nil
		}
	}

	unknowns := []string{
		"One host snapshot cannot establish whether occupied swap is actively changing.",
		"Pressure attribution to unmanaged processes is intentionally unavailable in this privacy-bounded observer.",
	}
	if coreDiscoveryMeasurementStatus(observation, "swapouts_total") != "available" ||
		coreDiscoveryMeasurementStatus(observation, "pageouts_total") != "available" {
		unknowns = append(unknowns, "Native paging counters are unavailable or have no comparable interval yet.")
	}
	if coreDiscoveryMeasurementStatus(observation, "process_inventory") != "available" {
		unknowns = append(unknowns, "Core-descendant process inventory is unavailable.")
	}
	evidenceIDs := []string{observationEventID}
	observedCondition := "the current non-normal memory-pressure reading"
	if hasSwap && swapUsed > float64(coreResourceMaxUsedSwapBytes) {
		observedCondition = fmt.Sprintf("occupied swap of %.0f bytes, above the existing protected 512 MiB gate", swapUsed)
	}
	if hasPressure {
		observedCondition += fmt.Sprintf(" and pressure level %.0f", pressure)
	}
	sourceHash := ""
	sourcePath := ""
	if observation.EvidenceClass == coreEvidenceReal {
		if rootInfo, err := os.Stat(root); err == nil && rootInfo.IsDir() {
			sourcePath = "internal/hamicore/core.go"
			if hash, hashErr := coreFileSHA256(filepath.Join(root, filepath.FromSlash(sourcePath))); hashErr == nil {
				sourceHash = hash
			} else {
				sourcePath = ""
			}
		}
	}
	observedAt := observation.ObservedAt
	if observedAt.IsZero() {
		observedAt = now
	}
	pressureHypothesisID := coreKnowledgeID("hypothesis", fingerprint, "active-swapout", coreDiscoveryVersion)
	occupancyHypothesisID := coreKnowledgeID("hypothesis", fingerprint, "retained-swap-occupancy", coreDiscoveryVersion)
	coreFootprintHypothesisID := coreKnowledgeID("hypothesis", fingerprint, "core-self-footprint", coreDiscoveryVersion)
	compressionHypothesisID := coreKnowledgeID("hypothesis", fingerprint, "compressed-memory-coobservation", coreDiscoveryVersion)
	activeSupport, activeContradiction := []string{}, []string{}
	if rate, available := coreDiscoveryMeasurement(observation, "swapouts_per_second"); available {
		if rate > 0 {
			activeSupport = append(activeSupport, observationEventID)
		} else {
			activeContradiction = append(activeContradiction, observationEventID)
		}
	}
	occupancySupport, occupancyContradiction := []string{}, []string{}
	if rate, available := coreDiscoveryMeasurement(observation, "swapouts_per_second"); available {
		if rate == 0 {
			occupancySupport = append(occupancySupport, observationEventID)
		} else {
			occupancyContradiction = append(occupancyContradiction, observationEventID)
		}
	}
	footprintSupport, footprintContradiction := []string{}, []string{}
	if total, totalAvailable := coreDiscoveryMeasurement(observation, "physical_memory_bytes"); totalAvailable && total > 0 {
		if footprint, footprintAvailable := coreDiscoveryMeasurement(observation, "hami_core_process_physical_footprint_bytes"); footprintAvailable {
			if footprint/total >= 0.01 {
				footprintSupport = append(footprintSupport, observationEventID)
			} else {
				footprintContradiction = append(footprintContradiction, observationEventID)
			}
		}
	}
	compressionSupport, compressionContradiction := []string{}, []string{}
	if total, totalAvailable := coreDiscoveryMeasurement(observation, "physical_memory_bytes"); totalAvailable && total > 0 {
		if compressed, compressedAvailable := coreDiscoveryMeasurement(observation, "memory_compressed_occupied_bytes"); compressedAvailable {
			if compressed/total >= 0.01 {
				compressionSupport = append(compressionSupport, observationEventID)
			} else {
				compressionContradiction = append(compressionContradiction, observationEventID)
			}
		}
	}
	hypotheses := []coreDiscoveryHypothesis{
		{
			ID: pressureHypothesisID,
			Statement: fmt.Sprintf(
				"%s is accompanied by active swap-out during the investigation window.",
				observedCondition,
			),
			Prediction:  "At least one of the next two native-counter intervals reports positive swap-outs.",
			Alternative: "Occupied swap is stable and both swap-out counter intervals remain zero.",
			EntityIDs:   []string{"machine", "memory"}, ContextEvidenceIDs: append([]string{}, evidenceIDs...),
			EvidenceIDs: activeSupport, ContradictingEvidenceIDs: activeContradiction,
			Unknowns:               append([]string(nil), unknowns...),
			ConfidenceBasis:        "The current pressure/swap readings are direct observations, but a single sample has no interval activity data.",
			FalsificationCondition: "Both measured intervals have available zero swap-out rates.",
			SourceSHA256:           sourceHash, Class: coreEvidenceHypothesis,
			Provenance: coreDiscoveryVersion, Confidence: 0.45, Status: "untested", ObservedAt: observedAt,
		},
		{
			ID: occupancyHypothesisID,
			Statement: fmt.Sprintf(
				"During the investigation window, %s persists as occupied swap without ongoing swap-out churn.",
				observedCondition,
			),
			Prediction:  "Swap occupancy changes by less than 1%% and both measured swap-out rates are zero.",
			Alternative: "Swap occupancy or swap-out counters rise materially during the same window.",
			EntityIDs:   []string{"machine", "memory"}, ContextEvidenceIDs: append([]string{}, evidenceIDs...),
			EvidenceIDs: occupancySupport, ContradictingEvidenceIDs: occupancyContradiction,
			Unknowns:               append([]string(nil), unknowns...),
			ConfidenceBasis:        "High occupied swap is observed; persistence and absence of current swap-out activity are not yet measured.",
			FalsificationCondition: "Either interval has positive swap-outs or occupancy changes by at least 1%.",
			SourceSHA256:           sourceHash, Class: coreEvidenceHypothesis,
			Provenance: coreDiscoveryVersion, Confidence: 0.4, Status: "competing", ObservedAt: observedAt,
		},
		{
			ID:          coreFootprintHypothesisID,
			Statement:   "Hami Core's own measured physical footprint is at least 1% of reported physical memory.",
			Prediction:  "Core's measured physical footprint exceeds 1% of reported physical memory in at least two samples.",
			Alternative: "Core's own physical footprint remains below 1% of physical memory.",
			EntityIDs:   []string{"process", "memory"}, ContextEvidenceIDs: append([]string{}, evidenceIDs...),
			EvidenceIDs: footprintSupport, ContradictingEvidenceIDs: footprintContradiction,
			Unknowns:               []string{"A process footprint is not a causal explanation for system-wide pressure."},
			ConfidenceBasis:        "The observer can measure Core itself, but the current sample alone cannot establish sustained contribution.",
			FalsificationCondition: "Core's measured footprint remains below 1% of physical memory in every sample.",
			SourceSHA256:           sourceHash, Class: coreEvidenceHypothesis,
			Provenance: coreDiscoveryVersion, Confidence: 0.15, Status: "competing", ObservedAt: observedAt,
		},
		{
			ID:          compressionHypothesisID,
			Statement:   "Compressed memory occupies at least 1% of physical memory during the observed pressure/swap condition; this is a co-observation, not a causal explanation.",
			Prediction:  "Measured compressed memory is at least 1% of physical memory in two or more of the next three samples.",
			Alternative: "Compressed memory remains below 1% of physical memory or cannot be measured.",
			EntityIDs:   []string{"machine", "memory"}, ContextEvidenceIDs: append([]string{}, evidenceIDs...),
			EvidenceIDs: compressionSupport, ContradictingEvidenceIDs: compressionContradiction,
			Unknowns:               []string{"Co-occurrence does not establish that compression causes or resolves pressure."},
			ConfidenceBasis:        "Compression and physical memory are directly observable, but their causal relationship to pressure is not.",
			FalsificationCondition: "Compressed memory remains below 1% of physical memory in all three samples.",
			SourceSHA256:           sourceHash, Class: coreEvidenceHypothesis,
			Provenance: coreDiscoveryVersion, Confidence: 0.3, Status: "competing", ObservedAt: observedAt,
		},
	}
	for index := range hypotheses {
		if sourceHash != "" {
			hypotheses[index].Provenance = coreDiscoveryVersion + "; observer source hash " + sourceHash
		}
	}
	observerCost := observation.Observer.Duration.Seconds()
	if observerCost < 0 {
		observerCost = 0
	}
	estimatedCost := 2*observerCost + 2*coreDiscoveryResourceInterval.Seconds()
	if estimatedCost < 2*coreDiscoveryResourceInterval.Seconds() {
		estimatedCost = 2 * coreDiscoveryResourceInterval.Seconds()
	}
	evidenceQuality := 0.35
	for _, name := range []string{
		"memory_pressure_level", "swap_used_bytes", "memory_compressed_occupied_bytes",
		"swapouts_total", "pageouts_total", "system_cpu_idle_percent",
	} {
		if coreDiscoveryMeasurementStatus(observation, name) == "available" {
			evidenceQuality += 0.1
		}
	}
	if evidenceQuality > 1 {
		evidenceQuality = 1
	}
	informationGain := 0.85
	if len(unknowns) > 2 {
		informationGain -= float64(len(unknowns)-2) * 0.08
	}
	if informationGain < 0.4 {
		informationGain = 0.4
	}
	experimentID := coreKnowledgeID(
		"experiment", fingerprint, "bounded-resource-observation-window", coreDiscoveryVersion,
	)
	experiment := coreDiscoveryExperiment{
		Domain: "machine_resource", CapabilityID: "capability:observe-machine-resource-telemetry",
		ID: experimentID, CandidateID: fingerprint,
		Stage: "bounded-resource-observation-window", SourcePath: sourcePath, SourceSHA256: sourceHash,
		HypothesisIDs:  []string{pressureHypothesisID, occupancyHypothesisID, coreFootprintHypothesisID, compressionHypothesisID},
		EvidenceIDs:    evidenceIDs,
		Hypothesis:     "Distinguish current paging activity from retained swap occupancy while measuring co-observed compression and Core's own process footprint.",
		ExpectedResult: "Three timestamped observations produce two interval deltas for pressure, swap/page activity, memory compression, CPU, and Core-process footprint.",
		AlternativeExplanations: []string{
			"Paging activity is present and may coincide with the observed pressure/swap state.",
			"Swap occupancy is stable without current swap-outs; its cause and relationship to pressure remain unknown.",
			"Core's own process footprint is or is not material by the stated 1% measurement criterion.",
			"Compressed memory is materially present, but co-occurrence does not establish a causal role.",
		},
		Variables: map[string]any{
			"sample_count":            coreDiscoveryResourceSamples,
			"minimum_interval_millis": coreDiscoveryResourceInterval.Milliseconds(),
			"condition_fingerprint":   fingerprint,
			"metrics": []string{
				"memory_pressure_level", "memory_available_bytes", "memory_used_bytes",
				"memory_compressed_occupied_bytes", "swap_used_bytes", "swapins_per_second",
				"swapouts_per_second", "pageins_per_second", "pageouts_per_second",
				"system_cpu_idle_percent", "Core physical footprint", "Core descendant inventory",
			},
		},
		Controls: []string{
			"Use only the existing read-only Core machine observer and native interval counters.",
			"Retain only Core and its descendants; do not identify or sample unrelated process details.",
			"Do not start, stop, signal, or reconfigure any process; do not open sockets or run media.",
		},
		MeasurementCriteria: []string{
			"Pressure level and available/used memory deltas over two intervals.",
			"Swap occupancy and swap-in/swap-out plus page-in/page-out rates over two intervals.",
			"Compressed memory and Core-owned process identity/footprint observations.",
		},
		ResourceBudget: map[string]int64{
			"maximum_samples":         coreDiscoveryResourceSamples,
			"minimum_interval_millis": coreDiscoveryResourceInterval.Milliseconds(),
			"maximum_duration_millis": 30_000,
		},
		TimeoutMillis: 30_000, SafetyClass: "read_only_host_resource_observation",
		EvidenceToAccept: []string{
			"All three samples have timestamped measurements and event IDs.",
			"Every causal statement is limited to observed counter deltas; unknown process attribution remains explicit.",
		},
		EvidenceToReject: []string{
			"Do not infer active swap-out from occupied swap alone.",
			"Do not attribute system pressure to unrelated processes or to a Core child without verified ownership and measured effect.",
		},
		ConditionFingerprint: fingerprint, ExpectedInformationGain: informationGain,
		CapabilityValue: 0.8, ObjectiveRelevance: 1, EvidenceQuality: evidenceQuality,
		EstimatedCostSeconds: estimatedCost, RiskScore: 0,
		AuthorizationBasis: "Existing read-only machine-observation capability; no process mutation or network action.",
		SelectionReason:    "This bounded observation window can distinguish the competing paging-versus-retained-swap hypotheses and measure Core's own footprint with no workload or process mutation.",
		Class:              coreEvidenceHypothesis, Provenance: coreDiscoveryVersion,
		Confidence: informationGain * evidenceQuality, ProposedAt: now,
	}
	score := coreDiscoveryExperimentScore(experiment)
	return &coreDiscoveryPlan{
		Hypotheses: hypotheses, Experiment: experiment, Score: score,
		ScoreReason: fmt.Sprintf(
			"selected for information gain %.2f, capability value %.2f, objective relevance %.2f, evidence quality %.2f, cost %.1fs, and zero mutation risk",
			experiment.ExpectedInformationGain, experiment.CapabilityValue, experiment.ObjectiveRelevance,
			experiment.EvidenceQuality, experiment.EstimatedCostSeconds,
		),
		PriorEvidenceIDs: append([]string(nil), evidenceIDs...),
	}
}

func coreDiscoveryExperimentScore(experiment coreDiscoveryExperiment) float64 {
	costScore := 1 - math.Min(experiment.EstimatedCostSeconds/30, 1)
	return 0.35*experiment.ExpectedInformationGain +
		0.2*experiment.CapabilityValue +
		0.2*experiment.ObjectiveRelevance +
		0.15*experiment.EvidenceQuality +
		0.05*costScore +
		0.05*(1-experiment.RiskScore)
}

func coreDiscoverySourcePlanScore(plan coreDiscoveryPlan) float64 {
	if plan.Experiment.Domain == "benchmark_evidence_followup" {
		return plan.Score
	}
	return math.Min(plan.Score/(plan.Score+4), 0.75)
}

func buildCoreMeasuredBenchmarkPlans(
	root string,
	events []coreLedgerEvent,
) ([]coreDiscoveryPlan, []coreEvidenceCandidateStatus, error) {
	var plans []coreDiscoveryPlan
	var statuses []coreEvidenceCandidateStatus
	for _, event := range events {
		if event.EventType != "benchmark_evidence_ingested" {
			continue
		}
		var record coreMeasuredBenchmarkEvidence
		if err := json.Unmarshal(event.Payload, &record); err != nil {
			return nil, statuses, fmt.Errorf("decode benchmark evidence event %s: %w", event.EventID, err)
		}
		if !isCoreSHA256(record.ArtifactSHA256) ||
			!isCoreSHA256(record.IntegritySHA256) ||
			record.Artifact.IntegritySHA256 != record.IntegritySHA256 ||
			record.ExperimentID != record.Artifact.ExperimentID ||
			record.Artifact.EvidenceClass != coreEvidenceTest ||
			record.Evidence.Class != coreEvidenceTest ||
			record.Operation.Class != coreEvidenceTest ||
			record.Capability.Class != coreEvidenceTest {
			return nil, statuses, fmt.Errorf(
				"benchmark evidence event %s is incomplete or does not preserve validated TEST classification",
				event.EventID,
			)
		}
		if err := validateCoreEvidenceSourceSnapshot(root, record.Artifact.SourceSHA256); err != nil {
			statuses = append(statuses, coreEvidenceCandidateStatus{
				ExperimentID: record.ExperimentID, EvidenceEventID: event.EventID,
				Status: "stale_evidence", Reason: err.Error(),
			})
			continue
		}
		candidates, reason := coreMeasuredBenchmarkFollowups(record, event.EventID)
		if len(candidates) == 0 {
			statuses = append(statuses, coreEvidenceCandidateStatus{
				ExperimentID: record.ExperimentID, EvidenceEventID: event.EventID,
				Status: "inconclusive", Reason: reason,
			})
			continue
		}
		if prior := corePriorEvidenceFollowupForArtifact(events, event.EventID, candidates); prior != nil {
			for _, candidate := range candidates {
				status := *prior
				status.ExperimentID = record.ExperimentID
				status.EvidenceEventID = event.EventID
				if candidate.Experiment.ID != prior.FollowupID {
					status.FollowupID = candidate.Experiment.ID
					status.Status = "not_selected"
					status.Reason = "This evidence already has an equivalent selected follow-up; other input-dimension candidates are not reconsidered without new evidence."
					status.RelatedEventID = ""
				}
				statuses = append(statuses, status)
			}
			continue
		}
		for _, candidate := range candidates {
			prior := coreEvidenceFollowupPriorStatus(events, candidate.Experiment)
			if prior != nil {
				prior.ExperimentID = record.ExperimentID
				prior.EvidenceEventID = event.EventID
				prior.FollowupID = candidate.Experiment.ID
				statuses = append(statuses, *prior)
				continue
			}
			plans = append(plans, candidate)
			statuses = append(statuses, coreEvidenceCandidateStatus{
				ExperimentID: record.ExperimentID, EvidenceEventID: event.EventID,
				FollowupID: candidate.Experiment.ID, Status: "eligible",
				Reason: candidate.ScoreReason,
			})
		}
	}
	sort.Slice(plans, func(i, j int) bool {
		left, right := coreDiscoverySourcePlanScore(plans[i]), coreDiscoverySourcePlanScore(plans[j])
		if left != right {
			return left > right
		}
		return plans[i].Experiment.ID < plans[j].Experiment.ID
	})
	return plans, statuses, nil
}

func corePriorEvidenceFollowupForArtifact(
	events []coreLedgerEvent,
	evidenceEventID string,
	candidates []coreDiscoveryPlan,
) *coreEvidenceCandidateStatus {
	for index := len(events) - 1; index >= 0; index-- {
		event := events[index]
		if event.EventType != "discovery_experiment_proposed" {
			continue
		}
		var proposed coreDiscoveryExperiment
		if json.Unmarshal(event.Payload, &proposed) != nil || proposed.Domain != "benchmark_evidence_followup" {
			continue
		}
		hasEvidenceReference := false
		for _, reference := range proposed.EvidenceIDs {
			if reference == evidenceEventID {
				hasEvidenceReference = true
				break
			}
		}
		if !hasEvidenceReference {
			continue
		}
		for _, candidate := range candidates {
			if candidate.Experiment.ID != proposed.ID ||
				candidate.Experiment.ConditionFingerprint != proposed.ConditionFingerprint ||
				candidate.Experiment.SourceSHA256 != proposed.SourceSHA256 {
				continue
			}
			status := coreEvidenceFollowupPriorStatus(events, proposed)
			if status != nil {
				return status
			}
			return &coreEvidenceCandidateStatus{
				FollowupID: proposed.ID, Status: "pending",
				Reason:         "This equivalent source-pinned follow-up was already proposed.",
				RelatedEventID: event.EventID,
			}
		}
	}
	return nil
}

func validateCoreEvidenceSourceSnapshot(root string, sourceHashes map[string]string) error {
	if len(sourceHashes) == 0 {
		return errors.New("source snapshot is empty")
	}
	for path, expected := range sourceHashes {
		resolved, err := resolveCoreEvidenceSource(root, path)
		if err != nil {
			return err
		}
		actual, err := coreFileSHA256(resolved)
		if err != nil {
			return fmt.Errorf("hash current source %s: %w", path, err)
		}
		if actual != expected {
			return fmt.Errorf("stale evidence: source hash changed for %s", path)
		}
	}
	return nil
}

func coreMeasuredBenchmarkFollowups(
	record coreMeasuredBenchmarkEvidence,
	evidenceEventID string,
) ([]coreDiscoveryPlan, string) {
	type profileStats struct {
		profile         coreMeasuredBenchmarkProfile
		baselineNS      float64
		optimizedNS     float64
		baselineMAD     float64
		optimizedMAD    float64
		baselineBytes   float64
		optimizedBytes  float64
		baselineAllocs  float64
		optimizedAllocs float64
	}
	if len(record.Artifact.Profiles) < 2 {
		return nil, "At least two measured input profiles are required for an evidence-linked comparison."
	}
	stats := make([]profileStats, 0, len(record.Artifact.Profiles))
	for _, profile := range record.Artifact.Profiles {
		if len(profile.Baseline) < 3 || len(profile.Baseline) != len(profile.Optimized) {
			return nil, fmt.Sprintf("Profile %q has incomplete paired benchmark measurements.", profile.Name)
		}
		baseline := make([]float64, len(profile.Baseline))
		optimized := make([]float64, len(profile.Optimized))
		baselineBytes := make([]float64, len(profile.Baseline))
		optimizedBytes := make([]float64, len(profile.Optimized))
		baselineAllocs := make([]float64, len(profile.Baseline))
		optimizedAllocs := make([]float64, len(profile.Optimized))
		for index, sample := range profile.Baseline {
			baseline[index] = sample.NSPerOp
			baselineBytes[index] = float64(sample.BytesPerOp)
			baselineAllocs[index] = float64(sample.AllocationsPerOp)
		}
		for index, sample := range profile.Optimized {
			optimized[index] = sample.NSPerOp
			optimizedBytes[index] = float64(sample.BytesPerOp)
			optimizedAllocs[index] = float64(sample.AllocationsPerOp)
		}
		baseMedian, candidateMedian := coreMedianFloat(baseline), coreMedianFloat(optimized)
		stats = append(stats, profileStats{
			profile: profile, baselineNS: baseMedian, optimizedNS: candidateMedian,
			baselineMAD:   coreMeasuredRelativeMAD(baseline, baseMedian),
			optimizedMAD:  coreMeasuredRelativeMAD(optimized, candidateMedian),
			baselineBytes: coreMedianFloat(baselineBytes), optimizedBytes: coreMedianFloat(optimizedBytes),
			baselineAllocs: coreMedianFloat(baselineAllocs), optimizedAllocs: coreMedianFloat(optimizedAllocs),
		})
	}
	dimensions := make(map[string]bool)
	for key := range stats[0].profile.InputShape {
		dimensions[key] = true
	}
	for _, item := range stats[1:] {
		for key := range dimensions {
			if _, ok := item.profile.InputShape[key]; !ok {
				delete(dimensions, key)
			}
		}
	}
	if len(dimensions) == 0 {
		return nil, "The measured profiles do not share a comparable input-shape dimension."
	}
	dimensionNames := make([]string, 0, len(dimensions))
	for dimension := range dimensions {
		dimensionNames = append(dimensionNames, dimension)
	}
	sort.Strings(dimensionNames)
	var plans []coreDiscoveryPlan
	for _, dimension := range dimensionNames {
		ordered := append([]profileStats(nil), stats...)
		sort.Slice(ordered, func(i, j int) bool {
			return ordered[i].profile.InputShape[dimension] < ordered[j].profile.InputShape[dimension]
		})
		low, high := ordered[0], ordered[len(ordered)-1]
		lowValue := low.profile.InputShape[dimension]
		highValue := high.profile.InputShape[dimension]
		if lowValue == highValue || low.optimizedNS <= 0 || low.baselineNS <= 0 {
			continue
		}
		baselineRatio := high.baselineNS / low.baselineNS
		optimizedRatio := high.optimizedNS / low.optimizedNS
		relativeEffect := optimizedRatio/baselineRatio - 1
		noiseFloor := math.Max(0.05, 2*math.Max(
			math.Max(low.baselineMAD, high.baselineMAD),
			math.Max(low.optimizedMAD, high.optimizedMAD),
		))
		if math.Abs(relativeEffect) <= noiseFloor {
			continue
		}
		direction := "increased"
		if relativeEffect < 0 {
			direction = "decreased"
		}
		effectPercent := relativeEffect * 100
		noisePercent := noiseFloor * 100
		sourceHash := record.Artifact.SourceSHA256[record.Artifact.Operation.Source]
		evidenceIDs := []string{evidenceEventID, record.Evidence.ID}
		hypothesisID := coreKnowledgeID(
			"hypothesis", record.ArtifactSHA256, dimension, sourceHash,
		)
		statement := fmt.Sprintf(
			"Across the measured TEST profiles, changing %s from %.4g to %.4g %s the optimized-to-baseline latency ratio by %.1f%%. Median allocations/op changed from %.4g to %.4g in the low profile and %.4g to %.4g in the high profile; the allocation reduction coexists with this latency sensitivity. Input-shape-dependent work may explain the contrast, but the samples do not establish causality.",
			dimension, lowValue, highValue, direction, math.Abs(effectPercent),
			low.baselineAllocs, low.optimizedAllocs, high.baselineAllocs, high.optimizedAllocs,
		)
		prediction := fmt.Sprintf(
			"With other input dimensions held constant and at least three values of %s, five repeated trials should preserve the observed direction with a median optimized-to-baseline ratio change greater than %.1f%%.",
			dimension, noisePercent,
		)
		alternative := "The profile gap may be benchmark noise, CPU scheduling/frequency variation, compiler effects, or another input property that co-varies with this dimension."
		confidence := math.Min(0.75, 0.35+math.Abs(relativeEffect)/(math.Abs(relativeEffect)+noiseFloor)*0.4)
		hypothesis := coreDiscoveryHypothesis{
			ID: hypothesisID, Statement: statement, Prediction: prediction,
			Alternative: alternative, ContextEvidenceIDs: []string{},
			EvidenceIDs: evidenceIDs, ContradictingEvidenceIDs: []string{},
			Unknowns: []string{
				"The artifact has only two measured input profiles; the varied dimension is correlated with all other profile differences.",
				"Five microbenchmark repeats do not establish production impact or causality.",
			},
			ConfidenceBasis:        fmt.Sprintf("TEST evidence with %d repeated baseline/candidate measurements per profile; the observed relative effect %.1f%% exceeds a conservative %.1f%% noise floor.", len(low.profile.Baseline), math.Abs(effectPercent), noisePercent),
			FalsificationCondition: fmt.Sprintf("The measured direction reverses or the optimized-to-baseline ratio difference is at or below %.1f%% across a controlled multi-value follow-up.", noisePercent),
			SourceSHA256:           sourceHash, Class: coreEvidenceHypothesis,
			Provenance: coreDiscoveryVersion + "; derived from TEST benchmark evidence",
			Confidence: confidence, Status: "untested", ObservedAt: record.Artifact.MeasuredAt,
		}
		followupValues := []float64{
			lowValue, highValue, highValue + (highValue - lowValue),
			highValue + 2*(highValue-lowValue),
		}
		conditionJSON, _ := json.Marshal(struct {
			ArtifactSHA256 string            `json:"artifact_sha256"`
			Dimension      string            `json:"dimension"`
			Values         []float64         `json:"values"`
			SourceSHA256   map[string]string `json:"source_sha256"`
		}{record.ArtifactSHA256, dimension, followupValues, record.Artifact.SourceSHA256})
		conditionSum := sha256.Sum256(conditionJSON)
		followupID := coreKnowledgeID(
			"experiment", record.ArtifactSHA256, dimension, hex.EncodeToString(conditionSum[:]),
		)
		experiment := coreDiscoveryExperiment{
			Domain: "benchmark_evidence_followup",
			ID:     followupID, CandidateID: followupID, Stage: "input-shape-contrast",
			FunctionID: record.Operation.ID, FunctionName: record.Artifact.Operation.Name,
			SourcePath: record.Artifact.Operation.Source, SourceSHA256: sourceHash,
			HypothesisIDs: []string{hypothesis.ID}, EvidenceIDs: evidenceIDs,
			Hypothesis: statement, ExpectedResult: prediction,
			ExpectedGrowth:          "measured profile sensitivity across a controlled input dimension",
			AlternativeExplanations: []string{alternative},
			Variables: map[string]any{
				"input_dimension": dimension, "observed_low_value": lowValue,
				"observed_high_value": highValue, "followup_values": followupValues,
				"low_profile": low.profile.Name, "high_profile": high.profile.Name,
				"baseline_latency_ratio": baselineRatio, "optimized_latency_ratio": optimizedRatio,
				"low_baseline_bytes_per_op": low.baselineBytes, "low_optimized_bytes_per_op": low.optimizedBytes,
				"high_baseline_bytes_per_op": high.baselineBytes, "high_optimized_bytes_per_op": high.optimizedBytes,
				"low_baseline_allocations_per_op": low.baselineAllocs, "low_optimized_allocations_per_op": low.optimizedAllocs,
				"high_baseline_allocations_per_op": high.baselineAllocs, "high_optimized_allocations_per_op": high.optimizedAllocs,
				"noise_floor_percent": noisePercent, "source_sha256": record.Artifact.SourceSHA256,
			},
			Controls: []string{
				"Hold all declared input_shape dimensions except the selected dimension constant.",
				"Pin the source files to the recorded SHA-256 values.",
				"Use the same Go version, GOOS/GOARCH, GOMAXPROCS, benchmark command, and five-repeat protocol.",
			},
			MeasurementCriteria: []string{
				"Record raw ns/op, B/op, and allocs/op for baseline and optimized implementations at every dimension value.",
				"Compare per-profile medians and robust spread against the recorded noise floor.",
				"Retain the independent baseline/candidate allocation comparison and classify output TEST.",
			},
			ResourceBudget: map[string]int64{
				"max_gomaxprocs": 1, "max_repeat_count": 5, "max_runtime_millis": 15_000,
			},
			TimeoutMillis: 15_000,
			SafetyClass:   "bounded_cpu_only_local_benchmark_requires_explicit_operator_authorization",
			EvidenceToAccept: []string{
				prediction, "All source hashes remain current and raw five-repeat measurements are retained.",
			},
			EvidenceToReject: []string{
				hypothesis.FalsificationCondition, "Any source hash or benchmark configuration mismatch invalidates the comparison.",
			},
			ConditionFingerprint:    hex.EncodeToString(conditionSum[:]),
			ExpectedInformationGain: math.Min(0.95, math.Abs(relativeEffect)/(math.Abs(relativeEffect)+noiseFloor)),
			CapabilityValue:         0.65, ObjectiveRelevance: 0.8,
			EvidenceQuality: 0.75, EstimatedCostSeconds: 8, RiskScore: 0.05,
			AuthorizationBasis: "Existing Core policy requires a scoped operator grant for native benchmark execution; AST-interpreter authorization does not cover this action.",
			SelectionReason: fmt.Sprintf(
				"Selected from evidence-derived input-dimension candidates by the existing discovery score: information gain %.2f, value %.2f, relevance %.2f, evidence quality %.2f, estimated cost %.1fs, risk %.2f; observed effect %.1f%% exceeds noise floor %.1f%%.",
				math.Min(0.95, math.Abs(relativeEffect)/(math.Abs(relativeEffect)+noiseFloor)),
				0.65, 0.8, 0.75, 8.0, 0.05, math.Abs(effectPercent), noisePercent,
			),
			Class: coreEvidenceHypothesis, Provenance: coreDiscoveryVersion,
			Confidence: confidence, ProposedAt: time.Now().UTC(),
		}
		plans = append(plans, coreDiscoveryPlan{
			Function: coreSourceFunction{
				ID: record.Operation.ID, Name: record.Artifact.Operation.Name,
				SourcePath: record.Artifact.Operation.Source, SourceSHA256: sourceHash,
				EvidenceID: record.Evidence.ID, Class: coreEvidenceTest,
			},
			Hypotheses: []coreDiscoveryHypothesis{hypothesis},
			Experiment: experiment, Score: coreDiscoveryExperimentScore(experiment),
			ScoreReason: experiment.SelectionReason, PriorEvidenceIDs: evidenceIDs,
		})
	}
	if len(plans) == 0 {
		return nil, "No shared numeric input dimension has an optimized-to-baseline profile change above the robust repeat noise floor."
	}
	return plans, ""
}

func coreMeasuredRelativeMAD(samples []float64, median float64) float64 {
	if median <= 0 || len(samples) == 0 {
		return 0
	}
	deviations := make([]float64, len(samples))
	for index, sample := range samples {
		deviations[index] = math.Abs(sample-median) / median
	}
	return coreMedianFloat(deviations)
}

func corePriorEvidenceFollowupOutcome(
	events []coreLedgerEvent,
	experimentID string,
) (string, string, string) {
	status := ""
	reason := ""
	relatedEventID := ""
	for _, event := range events {
		if event.EventType != "discovery_experiment_result" {
			continue
		}
		var result coreDiscoveryExperimentResult
		if json.Unmarshal(event.Payload, &result) != nil ||
			result.ExperimentID != experimentID ||
			result.Domain != "benchmark_evidence_followup" {
			continue
		}
		relatedEventID = event.EventID
		switch result.Status {
		case "passed":
			status, reason = "completed", "A result for this source-pinned configuration is already recorded."
		case "failed":
			status, reason = "failed", "The prior attempt failed; this evidence cannot be rerun without a changed configuration or new authorization."
		default:
			status, reason = "inconclusive", "The prior attempt was inconclusive; new evidence is required before reconsidering it."
		}
		return status, reason, relatedEventID
	}
	return "", "", ""
}

func coreEvidenceFollowupPriorStatus(
	events []coreLedgerEvent,
	experiment coreDiscoveryExperiment,
) *coreEvidenceCandidateStatus {
	if status, reason, eventID := corePriorEvidenceFollowupOutcome(events, experiment.ID); status != "" {
		return &coreEvidenceCandidateStatus{
			FollowupID: experiment.ID, Status: status, Reason: reason, RelatedEventID: eventID,
		}
	}
	var pending *coreEvidenceCandidateStatus
	for _, event := range events {
		if event.EventType == "discovery_experiment_proposed" {
			var prior coreDiscoveryExperiment
			if json.Unmarshal(event.Payload, &prior) == nil &&
				prior.ID == experiment.ID &&
				prior.ConditionFingerprint == experiment.ConditionFingerprint &&
				prior.SourceSHA256 == experiment.SourceSHA256 {
				pending = &coreEvidenceCandidateStatus{
					FollowupID: experiment.ID, Status: "pending",
					Reason:         "Equivalent source and condition were already proposed; do not repeat without new information.",
					RelatedEventID: event.EventID,
				}
			}
		}
		if event.EventType == "discovery_action" {
			var action coreDiscoveryAction
			if json.Unmarshal(event.Payload, &action) != nil || action.ExperimentID != experiment.ID {
				continue
			}
			switch action.Status {
			case "blocked_resource":
				return &coreEvidenceCandidateStatus{
					FollowupID: experiment.ID, Status: "blocked_resource",
					Reason:         "The prior host resource gate blocked this same experiment; a new resource observation is required.",
					RelatedEventID: event.EventID,
				}
			case "blocked_authorization":
				return &coreEvidenceCandidateStatus{
					FollowupID: experiment.ID, Status: "needs_authorization",
					Reason:         "The prior authorization was denied; repeated observations do not grant permission.",
					RelatedEventID: event.EventID,
				}
			case "blocked_resource_and_authorization":
				return &coreEvidenceCandidateStatus{
					FollowupID: experiment.ID, Status: "blocked_resource_and_authorization",
					Reason:         "The prior resource assessment failed and native benchmark authorization is absent.",
					RelatedEventID: event.EventID,
				}
			}
		}
	}
	return pending
}

func coreDiscoveryCandidateScores(machinePlan *coreDiscoveryPlan, sourcePlans []coreDiscoveryPlan) []coreCandidateScore {
	scores := make([]coreCandidateScore, 0, len(sourcePlans)+1)
	if machinePlan != nil {
		scores = append(scores, coreCandidateScore{
			CandidateID: machinePlan.Experiment.ID, Score: machinePlan.Score, Status: "eligible",
			Reason: machinePlan.ScoreReason,
		})
	}
	for _, plan := range sourcePlans {
		score := coreDiscoverySourcePlanScore(plan)
		reason := plan.ScoreReason
		if machinePlan != nil {
			reason = "lower current-objective relevance than the evidence-linked machine-resource observation; " + reason
		}
		scores = append(scores, coreCandidateScore{
			CandidateID: plan.Experiment.ID, Score: score, Status: "eligible", Reason: reason,
		})
	}
	sort.Slice(scores, func(i, j int) bool {
		if scores[i].Score != scores[j].Score {
			return scores[i].Score > scores[j].Score
		}
		return scores[i].CandidateID < scores[j].CandidateID
	})
	return scores
}

func authorizeCoreMachineObservationExperiment(
	experiment coreDiscoveryExperiment,
	now time.Time,
) coreAutonomyDecision {
	decision := coreAutonomyDecision{
		Decision: "deny", Level: "red", Scope: "no-action",
		CandidateID: experiment.ID, SourceSHA256: experiment.SourceSHA256,
		Reason: "The proposed machine experiment is outside the existing read-only observation capability.",
		ProhibitedActions: []string{
			"process signals", "process reconfiguration", "network access", "media startup",
			"external communication", "production configuration changes",
		},
	}
	if experiment.Domain != "machine_resource" ||
		experiment.SafetyClass != "read_only_host_resource_observation" ||
		experiment.RiskScore != 0 ||
		experiment.ResourceBudget["maximum_samples"] != coreDiscoveryResourceSamples ||
		experiment.ResourceBudget["minimum_interval_millis"] != coreDiscoveryResourceInterval.Milliseconds() ||
		experiment.ResourceBudget["maximum_duration_millis"] > 30_000 ||
		experiment.TimeoutMillis <= 0 || experiment.TimeoutMillis > 30_000 ||
		experiment.ConditionFingerprint == "" {
		return decision
	}
	expiresAt := now.Add(time.Duration(experiment.TimeoutMillis) * time.Millisecond)
	decision.Decision, decision.Level = "allow", "green"
	decision.Scope = "Core host resource observation only; no process mutation, network access, or media startup"
	decision.Allowed = true
	decision.Reason = "This exact bounded experiment uses the existing read-only observer capability and cannot mutate or launch a process."
	decision.GrantedBy = "existing_core_read_only_observation_policy"
	decision.IssuedAt, decision.ExpiresAt = &now, &expiresAt
	return decision
}

func validateCoreMachineObservationAuthorization(
	experiment coreDiscoveryExperiment,
	authorization coreAutonomyDecision,
	now time.Time,
) error {
	if !authorization.Allowed ||
		authorization.GrantedBy != "existing_core_read_only_observation_policy" ||
		authorization.CandidateID != experiment.ID ||
		authorization.SourceSHA256 != experiment.SourceSHA256 ||
		authorization.ExpiresAt == nil || !now.Before(*authorization.ExpiresAt) {
		return errors.New("machine observation policy decision is absent, expired, or mismatched")
	}
	return nil
}

func runCoreMachineDiscoveryCycle(
	ctx context.Context,
	store string,
	observe coreDiscoveryMachineObserver,
	baseline coreObservation,
	observationEvent, inventoryEvent coreLedgerEvent,
	plan *coreDiscoveryPlan,
	output coreDiscoveryCycleOutput,
) (coreDiscoveryCycleOutput, error) {
	output.Hypotheses = plan.Hypotheses
	output.Experiment = &plan.Experiment
	hypothesisEvent, err := appendCoreEvent(store, "discovery_hypotheses", coreDiscoveryVersion, plan.Hypotheses)
	if err != nil {
		return output, fmt.Errorf("persist machine-derived hypotheses: %w", err)
	}
	output.HypothesisEventID = hypothesisEvent.EventID
	experimentEvent, err := appendCoreEvent(store, "discovery_experiment_proposed", coreDiscoveryVersion, plan.Experiment)
	if err != nil {
		return output, fmt.Errorf("persist machine observation experiment: %w", err)
	}
	output.ExperimentEventID = experimentEvent.EventID
	decision := coreDecision{
		AlgorithmVersion: coreDiscoveryVersion, Status: "selected",
		Hypothesis: plan.Experiment.Hypothesis, Prediction: plan.Experiment.ExpectedResult,
		Confidence: plan.Experiment.Confidence, Rationale: plan.ScoreReason,
		EvidenceEventIDs: append([]string{observationEvent.EventID, hypothesisEvent.EventID, inventoryEvent.EventID},
			plan.PriorEvidenceIDs...),
		CandidateScores: output.CandidateScores,
	}
	for _, hypothesis := range plan.Hypotheses {
		decision.Hypotheses = append(decision.Hypotheses, coreHypothesis{
			ID: hypothesis.ID, Statement: hypothesis.Statement, Prediction: hypothesis.Prediction,
			Confidence: hypothesis.Confidence, Status: hypothesis.Status,
		})
	}
	decisionEvent, err := appendCoreEvent(store, "discovery_decision", coreDiscoveryVersion, decision)
	if err != nil {
		return output, fmt.Errorf("persist machine experiment selection: %w", err)
	}
	output.DecisionEventID = decisionEvent.EventID

	authorization := authorizeCoreMachineObservationExperiment(plan.Experiment, time.Now().UTC())
	output.Authorization = &authorization
	authorizationEvent, err := appendCoreEvent(store, "autonomy_decision", coreDiscoveryVersion, authorization)
	if err != nil {
		return output, fmt.Errorf("persist machine observation policy decision: %w", err)
	}
	output.AuthorizationEventID = authorizationEvent.EventID
	if !authorization.Allowed {
		action := coreDiscoveryAction{
			ID: plan.Experiment.ID + "/authorize", Kind: "machine_observation_authorization",
			Status: "denied", Actor: "HAMI", Scope: authorization.Scope,
			TargetEntityID: "machine", CapabilityID: plan.Experiment.CapabilityID,
			ExperimentID: plan.Experiment.ID, AuthorizationEventID: authorizationEvent.EventID,
			TargetOwnership: "The host is observed only through the existing platform adapter; no process action is permitted.",
			PredictedEffect: plan.Experiment.ExpectedResult,
			CleanupPlan:     "No mutation or child process is started.",
			SourceSHA256:    plan.Experiment.SourceSHA256, EvidenceIDs: []string{authorizationEvent.EventID},
			Class: coreEvidenceHypothesis, Provenance: coreDiscoveryVersion, OccurredAt: time.Now().UTC(),
		}
		if _, err := appendCoreEvent(store, "discovery_action", coreDiscoveryVersion, action); err != nil {
			return output, fmt.Errorf("persist denied machine observation: %w", err)
		}
		output.Message = "Hami Core identified a resource question but its existing policy denied the proposed experiment."
		return output, nil
	}
	if err := validateCoreMachineObservationAuthorization(
		plan.Experiment, authorization, time.Now().UTC(),
	); err != nil {
		return output, err
	}
	startEvent, err := appendCoreEvent(store, "discovery_experiment_started", coreDiscoveryVersion, map[string]any{
		"experiment": plan.Experiment, "authorization": authorization,
		"runner": "existing Core read-only machine observer; no process mutation or network access",
	})
	if err != nil {
		return output, fmt.Errorf("persist machine observation start: %w", err)
	}
	output.StartedEventID = startEvent.EventID
	experimentCtx, cancelExperiment := context.WithTimeout(ctx, time.Duration(plan.Experiment.TimeoutMillis)*time.Millisecond)
	result, lastObservation, err := runCoreMachineResourceExperiment(
		experimentCtx, store, observe, baseline, observationEvent.EventID, plan.Experiment,
	)
	cancelExperiment()
	if err != nil && result.Failure == "" {
		result.FailureClass = "machine_observation_runner"
		result.Failure = err.Error()
		result.Status = "failed"
		result.FinishedAt = time.Now().UTC()
	}
	resultEvent, appendErr := appendCoreEvent(store, "discovery_experiment_result", coreDiscoveryVersion, result)
	if appendErr != nil {
		return output, errors.Join(err, fmt.Errorf("persist machine observation result: %w", appendErr))
	}
	output.Result, output.ResultEventID = &result, resultEvent.EventID
	if len(result.MachineSamples) > 0 {
		output.MachineObservationEventID = result.MachineSamples[len(result.MachineSamples)-1].EventID
		output.MachineObservation = &lastObservation
		model := buildCoreMachineModel(lastObservation, output.MachineObservationEventID)
		modelEvent, modelErr := appendCoreEvent(store, "machine_model", coreDiscoveryVersion, model)
		if modelErr != nil {
			return output, errors.Join(err, fmt.Errorf("persist post-experiment machine model: %w", modelErr))
		}
		output.MachineModelEventID = modelEvent.EventID
	}
	evaluation := evaluateCoreDiscovery(plan.Experiment, result, resultEvent.EventID)
	output.Evaluation = &evaluation
	evaluationEvent, err := appendCoreEvent(store, "discovery_evaluation", coreDiscoveryVersion, evaluation)
	if err != nil {
		return output, errors.Join(err, fmt.Errorf("persist machine experiment evaluation: %w", err))
	}
	output.EvaluationEventID = evaluationEvent.EventID
	evidenceIDs := []string{
		observationEvent.EventID, inventoryEvent.EventID, hypothesisEvent.EventID,
		startEvent.EventID, resultEvent.EventID, evaluationEvent.EventID,
	}
	for _, sample := range result.MachineSamples {
		evidenceIDs = append(evidenceIDs, sample.EventID)
	}
	confidence := 0.0
	for _, value := range evaluation.UpdatedHypothesisConfidences {
		if value > confidence {
			confidence = value
		}
	}
	if result.Status == "passed" {
		record := coreDiscoveryRecord{
			ID: "discovery-" + plan.Experiment.ID, Statement: evaluation.Interpretation,
			Status: evaluation.Status, ExperimentID: plan.Experiment.ID, EvidenceIDs: deduplicateStrings(evidenceIDs),
			SourceSHA256: plan.Experiment.SourceSHA256, Class: result.Class,
			Provenance: coreDiscoveryVersion, Confidence: confidence, DiscoveredAt: time.Now().UTC(),
			Limitations: append([]string(nil), evaluation.Limitations...),
		}
		discoveryEvent, err := appendCoreEvent(store, "discovery", coreDiscoveryVersion, record)
		if err != nil {
			return output, fmt.Errorf("persist machine-resource discovery: %w", err)
		}
		output.DiscoveryEventID, output.Discovery = discoveryEvent.EventID, &record
	}
	action := coreDiscoveryAction{
		ID: plan.Experiment.ID + "/execute", Kind: "read_only_machine_resource_observation",
		Status: result.Status, Actor: "HAMI", Scope: authorization.Scope,
		TargetEntityID: "machine", CapabilityID: plan.Experiment.CapabilityID,
		ExperimentID: plan.Experiment.ID, AuthorizationEventID: authorizationEvent.EventID,
		TargetOwnership: "The host is observed through the existing platform adapter; no process is claimed, signaled, or reconfigured.",
		PredictedEffect: plan.Experiment.ExpectedResult,
		CleanupPlan:     "No mutation or child process is started; stop sampling at the three-sample budget or on cancellation.",
		SourceSHA256:    plan.Experiment.SourceSHA256,
		EvidenceIDs:     []string{authorizationEvent.EventID, startEvent.EventID, resultEvent.EventID, evaluationEvent.EventID},
		Class:           result.Class, Provenance: coreDiscoveryVersion, OccurredAt: time.Now().UTC(),
	}
	if _, err := appendCoreEvent(store, "discovery_action", coreDiscoveryVersion, action); err != nil {
		return output, errors.Join(err, fmt.Errorf("persist machine observation action: %w", err))
	}
	output.Message = "Hami Core generated competing machine-resource hypotheses from current telemetry, selected a bounded read-only observation window by expected information gain, compared the measured intervals with predictions, and persisted the evidence and remaining unknowns."
	if result.Status != "passed" {
		return output, errors.Join(err, fmt.Errorf("machine resource experiment %s failed: %s", result.ExperimentID, result.Failure))
	}
	return output, nil
}

func runCoreMachineResourceExperiment(
	parent context.Context,
	store string,
	observe coreDiscoveryMachineObserver,
	baseline coreObservation,
	baselineEventID string,
	experiment coreDiscoveryExperiment,
) (coreDiscoveryExperimentResult, coreObservation, error) {
	startedAt := time.Now().UTC()
	result := coreDiscoveryExperimentResult{
		Domain: "machine_resource", Status: "failed", ExperimentID: experiment.ID,
		CandidateID: experiment.CandidateID, SourceSHA256: experiment.SourceSHA256,
		ConditionFingerprint: experiment.ConditionFingerprint, StartedAt: startedAt,
		Class: baseline.EvidenceClass, Provenance: coreDiscoveryVersion,
		Measurement: "timestamped native host observations and consecutive counter deltas",
		MachineSamples: []coreDiscoveryResourceSample{
			summarizeCoreDiscoveryResourceSample(baseline, baselineEventID),
		},
	}
	if result.Class == "" {
		result.Class = coreEvidenceTest
	}
	if experiment.ResourceBudget["maximum_samples"] != coreDiscoveryResourceSamples {
		result.FailureClass = "invalid_experiment_budget"
		result.Failure = "machine observation sample budget did not match the bounded policy"
		result.FinishedAt = time.Now().UTC()
		return result, baseline, errors.New(result.Failure)
	}
	observations := []coreObservation{baseline}
	for sampleNumber := 1; sampleNumber < coreDiscoveryResourceSamples; sampleNumber++ {
		previous := observations[len(observations)-1]
		wait := time.Until(previous.ObservedAt.Add(coreDiscoveryResourceInterval))
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-parent.Done():
				timer.Stop()
				result.FailureClass = "cancelled"
				result.Failure = parent.Err().Error()
				result.FinishedAt = time.Now().UTC()
				result.Unknowns = []string{"The requested observation window was cancelled before all intervals were sampled."}
				return result, previous, parent.Err()
			case <-timer.C:
			}
		}
		if err := parent.Err(); err != nil {
			result.FailureClass = "cancelled"
			result.Failure = err.Error()
			result.FinishedAt = time.Now().UTC()
			result.Unknowns = []string{"The requested observation window was cancelled before all intervals were sampled."}
			return result, previous, err
		}
		observation, err := observe(parent, false)
		if err != nil {
			result.FailureClass = "observation_failed"
			result.Failure = err.Error()
			result.FinishedAt = time.Now().UTC()
			result.Unknowns = []string{"A full interval series was not available because the platform observer failed."}
			return result, previous, fmt.Errorf("observe machine sample %d: %w", sampleNumber+1, err)
		}
		observation, event, err := persistCoreDiscoveryMachineObservation(store, observation, previous, true)
		if err != nil {
			result.FailureClass = "ledger_persist_failed"
			result.Failure = err.Error()
			result.FinishedAt = time.Now().UTC()
			return result, previous, fmt.Errorf("persist machine sample %d: %w", sampleNumber+1, err)
		}
		observations = append(observations, observation)
		result.MachineSamples = append(
			result.MachineSamples, summarizeCoreDiscoveryResourceSample(observation, event.EventID),
		)
	}
	result.Status = "passed"
	result.FinishedAt = time.Now().UTC()
	result.HypothesisOutcomes, result.ObservedOutcome, result.Unknowns =
		coreDiscoveryMachineOutcomes(experiment, result.MachineSamples)
	return result, observations[len(observations)-1], nil
}

func summarizeCoreDiscoveryResourceSample(
	observation coreObservation,
	eventID string,
) coreDiscoveryResourceSample {
	sample := coreDiscoveryResourceSample{
		EventID: eventID, ObservedAt: observation.ObservedAt,
		EvidenceClass:                     observation.EvidenceClass,
		ProcessInventoryStatus:            coreDiscoveryMeasurementStatus(observation, "process_inventory"),
		ManagedChildOwnershipStillUnknown: true,
	}
	sample.MemoryPressureLevel = coreDiscoverySampleValue(observation, "memory_pressure_level")
	sample.PhysicalMemoryBytes = coreDiscoverySampleValue(observation, "physical_memory_bytes")
	sample.MemoryAvailableBytes = coreDiscoverySampleValue(observation, "memory_available_bytes")
	sample.MemoryUsedBytes = coreDiscoverySampleValue(observation, "memory_used_bytes")
	sample.CompressedStoredBytes = coreDiscoverySampleValue(observation, "memory_compressed_stored_bytes")
	sample.CompressedOccupiedBytes = coreDiscoverySampleValue(observation, "memory_compressed_occupied_bytes")
	sample.SwapUsedBytes = coreDiscoverySampleValue(observation, "swap_used_bytes")
	sample.SwapInRate = coreDiscoverySampleValue(observation, "swapins_per_second")
	sample.SwapOutRate = coreDiscoverySampleValue(observation, "swapouts_per_second")
	sample.PageInRate = coreDiscoverySampleValue(observation, "pageins_per_second")
	sample.PageOutRate = coreDiscoverySampleValue(observation, "pageouts_per_second")
	sample.CPUIdlePercent = coreDiscoverySampleValue(observation, "system_cpu_idle_percent")
	var selfFootprint, descendantFootprint float64
	selfMeasured, descendantMeasured := false, false
	for _, process := range observation.Processes {
		switch process.ManagementScope {
		case "core_self":
			sample.CoreProcessCount++
			if process.PhysicalFootprintStatus == "available" {
				selfFootprint += float64(process.PhysicalFootprintBytes)
				selfMeasured = true
			}
		case "current_core_descendant_unregistered":
			sample.CoreDescendantCount++
			if process.PhysicalFootprintStatus == "available" {
				descendantFootprint += float64(process.PhysicalFootprintBytes)
				descendantMeasured = true
			}
		}
	}
	if selfMeasured {
		sample.CoreSelfPhysicalFootprintBytes = &selfFootprint
	}
	if descendantMeasured {
		sample.CoreDescendantFootprintBytes = &descendantFootprint
	}
	return sample
}

func coreDiscoverySampleValue(observation coreObservation, name string) *float64 {
	value, available := coreDiscoveryMeasurement(observation, name)
	if !available {
		return nil
	}
	return &value
}

func coreDiscoveryMachineOutcomes(
	experiment coreDiscoveryExperiment,
	samples []coreDiscoveryResourceSample,
) (map[string]string, string, []string) {
	outcomes := make(map[string]string)
	unknowns := []string{
		"Observed native counter deltas do not identify which unmanaged process or kernel subsystem caused system-wide pressure.",
		"Current Core-descendant process-tree membership does not prove registration in the managed-child lifecycle.",
	}
	if len(samples) < coreDiscoveryResourceSamples {
		return outcomes, "The observation window did not contain the required three timestamped samples.", append(
			unknowns, "At least two comparable intervals are required to assess paging activity.",
		)
	}
	activeHypothesisID, retainedHypothesisID, coreFootprintHypothesisID, compressionHypothesisID := "", "", "", ""
	if len(experiment.HypothesisIDs) >= 4 {
		activeHypothesisID, retainedHypothesisID, coreFootprintHypothesisID =
			experiment.HypothesisIDs[0], experiment.HypothesisIDs[1], experiment.HypothesisIDs[2]
		compressionHypothesisID = experiment.HypothesisIDs[3]
	}
	swapoutKnown, swapoutsZero, swapoutsActive := 0, true, false
	pageoutKnown := 0
	for _, sample := range samples[1:] {
		if sample.SwapOutRate != nil {
			swapoutKnown++
			swapoutsZero = swapoutsZero && *sample.SwapOutRate == 0
			swapoutsActive = swapoutsActive || *sample.SwapOutRate > 0
		}
		if sample.PageOutRate != nil {
			pageoutKnown++
		}
	}
	startSwap, endSwap := samples[0].SwapUsedBytes, samples[len(samples)-1].SwapUsedBytes
	swapStable := false
	swapDelta := ""
	if startSwap != nil && endSwap != nil {
		delta := math.Abs(*endSwap - *startSwap)
		base := math.Max(math.Abs(*startSwap), 1)
		swapStable = delta/base < 0.01
		swapDelta = fmt.Sprintf("occupied swap changed by %.0f bytes", *endSwap-*startSwap)
	} else {
		unknowns = append(unknowns, "Swap occupancy could not be compared between the first and last sample.")
	}
	if swapoutsActive {
		outcomes[activeHypothesisID] = "supported_for_observation_window"
	} else if swapoutKnown == 2 && swapoutsZero {
		outcomes[activeHypothesisID] = "not_supported_no_swapouts_observed"
	} else {
		outcomes[activeHypothesisID] = "inconclusive"
		unknowns = append(unknowns, "Comparable swap-out interval rates were not available for both intervals.")
	}
	if swapoutKnown == 2 && swapoutsZero && swapStable {
		outcomes[retainedHypothesisID] = "supported_as_temporal_description"
	} else if swapoutsActive || !swapStable {
		outcomes[retainedHypothesisID] = "not_supported_by_observed_intervals"
	} else {
		outcomes[retainedHypothesisID] = "inconclusive"
	}
	physicalFootprintMeasured, footprintAboveThreshold := 0, 0
	for _, sample := range samples {
		if sample.CoreSelfPhysicalFootprintBytes == nil || sample.PhysicalMemoryBytes == nil ||
			*sample.PhysicalMemoryBytes <= 0 {
			continue
		}
		physicalFootprintMeasured++
		if *sample.CoreSelfPhysicalFootprintBytes/(*sample.PhysicalMemoryBytes) >= 0.01 {
			footprintAboveThreshold++
		}
	}
	switch {
	case physicalFootprintMeasured == len(samples) && footprintAboveThreshold >= 2:
		outcomes[coreFootprintHypothesisID] = "supported_by_measured_footprint_ratio_not_causality"
	case physicalFootprintMeasured == len(samples):
		outcomes[coreFootprintHypothesisID] = "not_supported_below_1_percent_measurement_criterion"
	default:
		outcomes[coreFootprintHypothesisID] = "unknown_footprint_telemetry_incomplete"
		unknowns = append(unknowns, "Core physical footprint or physical-memory telemetry was incomplete in one or more samples.")
	}
	compressionMeasured, compressionAboveThreshold := 0, 0
	for _, sample := range samples {
		if sample.CompressedOccupiedBytes == nil || sample.PhysicalMemoryBytes == nil ||
			*sample.PhysicalMemoryBytes <= 0 {
			continue
		}
		compressionMeasured++
		if *sample.CompressedOccupiedBytes/(*sample.PhysicalMemoryBytes) >= 0.01 {
			compressionAboveThreshold++
		}
	}
	switch {
	case compressionMeasured == len(samples) && compressionAboveThreshold >= 2:
		outcomes[compressionHypothesisID] = "supported_as_material_coobserved_state_not_causality"
	case compressionMeasured == len(samples):
		outcomes[compressionHypothesisID] = "not_supported_below_1_percent_measurement_criterion"
	default:
		outcomes[compressionHypothesisID] = "unknown_compression_telemetry_incomplete"
		unknowns = append(unknowns, "Compressed-memory or physical-memory telemetry was incomplete in one or more samples.")
	}
	pageActivity, pageActivityKnown := false, 0
	for _, sample := range samples[1:] {
		if sample.PageInRate != nil {
			pageActivityKnown++
			pageActivity = pageActivity || *sample.PageInRate > 0
		}
		if sample.PageOutRate != nil {
			pageActivityKnown++
			pageActivity = pageActivity || *sample.PageOutRate > 0
		}
		if sample.SwapInRate != nil {
			pageActivityKnown++
			pageActivity = pageActivity || *sample.SwapInRate > 0
		}
	}
	pressureLevels := make([]string, 0, len(samples))
	for _, sample := range samples {
		if sample.MemoryPressureLevel == nil {
			pressureLevels = append(pressureLevels, "unknown")
		} else {
			pressureLevels = append(pressureLevels, strconv.FormatFloat(*sample.MemoryPressureLevel, 'f', -1, 64))
		}
	}
	swapoutSummary := coreDiscoveryRateSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.SwapOutRate
	})
	swapinSummary := coreDiscoveryRateSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.SwapInRate
	})
	pageinSummary := coreDiscoveryRateSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.PageInRate
	})
	pageoutSummary := coreDiscoveryRateSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.PageOutRate
	})
	cpuIdleSummary := coreDiscoveryValueSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.CPUIdlePercent
	})
	compressionSummary := coreDiscoveryMemoryRatioSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.CompressedOccupiedBytes
	})
	coreFootprintSummary := coreDiscoveryMemoryRatioSummary(samples, func(sample coreDiscoveryResourceSample) *float64 {
		return sample.CoreSelfPhysicalFootprintBytes
	})
	outcome := fmt.Sprintf(
		"Across three samples pressure levels were %s; occupied swap was %s; compressed memory was %s; Core physical footprint was %s; swap-out rates were %s; swap-in rates were %s; page-in rates were %s; page-out rates were %s; CPU idle was %s; %s. %s. This describes the short observation window only and does not attribute the system condition to an unmanaged process or establish causation.",
		strings.Join(pressureLevels, " → "), coreDiscoveryByteSummary(startSwap, endSwap),
		compressionSummary, coreFootprintSummary, swapoutSummary, swapinSummary,
		pageinSummary, pageoutSummary, cpuIdleSummary, swapDelta,
		pageActivitySummary(pageActivity, pageActivityKnown),
	)
	if swapoutKnown != 2 || pageoutKnown != 2 {
		unknowns = append(unknowns, "At least one native paging-rate interval was unavailable, so paging-activity attribution is incomplete.")
	}
	return outcomes, outcome, deduplicateStrings(unknowns)
}

func coreDiscoveryRateSummary(
	samples []coreDiscoveryResourceSample,
	value func(coreDiscoveryResourceSample) *float64,
) string {
	values := make([]string, 0, len(samples)-1)
	for _, sample := range samples[1:] {
		reading := value(sample)
		if reading == nil {
			values = append(values, "unknown")
			continue
		}
		values = append(values, strconv.FormatFloat(*reading, 'f', 3, 64))
	}
	return strings.Join(values, " → ") + " pages/s"
}

func coreDiscoveryValueSummary(
	samples []coreDiscoveryResourceSample,
	value func(coreDiscoveryResourceSample) *float64,
) string {
	values := make([]string, 0, len(samples))
	for _, sample := range samples {
		reading := value(sample)
		if reading == nil {
			values = append(values, "unknown")
			continue
		}
		values = append(values, strconv.FormatFloat(*reading, 'f', 2, 64))
	}
	return strings.Join(values, " → ") + "%"
}

func coreDiscoveryByteSummary(start, end *float64) string {
	if start == nil || end == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.0f → %.0f bytes", *start, *end)
}

func coreDiscoveryMemoryRatioSummary(
	samples []coreDiscoveryResourceSample,
	value func(coreDiscoveryResourceSample) *float64,
) string {
	values := make([]string, 0, len(samples))
	for _, sample := range samples {
		reading := value(sample)
		if reading == nil || sample.PhysicalMemoryBytes == nil || *sample.PhysicalMemoryBytes <= 0 {
			values = append(values, "unknown")
			continue
		}
		ratio := *reading / *sample.PhysicalMemoryBytes * 100
		values = append(values, fmt.Sprintf("%.0f bytes (%.2f%% of physical memory)", *reading, ratio))
	}
	return strings.Join(values, " → ")
}

func pageActivitySummary(active bool, knownIntervals int) string {
	if active {
		return "one or more page-in/page-out/swap-in counters advanced"
	}
	if knownIntervals == 0 {
		return "page-in/page-out/swap-in interval counters were unavailable"
	}
	return "no page-in/page-out/swap-in activity was observed"
}

func deduplicateStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func evaluateCoreMachineResourceDiscovery(
	experiment coreDiscoveryExperiment,
	result coreDiscoveryExperimentResult,
	resultEventID string,
) coreDiscoveryEvaluation {
	evaluation := coreDiscoveryEvaluation{
		Status: "inconclusive", ExperimentID: experiment.ID, ResultEventID: resultEventID,
		SourceSHA256: experiment.SourceSHA256, UpdatedHypothesisConfidences: make(map[string]float64),
		Claims: unassessedCoreDiscoveryClaims(),
		Class:  result.Class, Provenance: coreDiscoveryVersion, EvaluatedAt: time.Now().UTC(),
		Limitations: []string{
			"Three local observations characterize only this short time window.",
			"Paging counter activity does not identify a process or prove the cause of memory pressure.",
			"Core-descendant presence is not proof of registered managed-child ownership.",
			"Unrelated process details are intentionally not collected or published.",
		},
	}
	if result.Status != "passed" {
		evaluation.Status = "failed"
		evaluation.Interpretation = "The bounded read-only observation experiment did not complete; its partial samples and failure are retained, and this condition will not be retried during the cooldown."
		evaluation.NextInvestigation = "Wait for a changed host condition or a supported telemetry capability before repeating the failed observation."
		return evaluation
	}
	if len(experiment.HypothesisIDs) < 4 || len(result.MachineSamples) != coreDiscoveryResourceSamples {
		evaluation.Interpretation = "The observation experiment completed with an incomplete hypothesis/sample contract; no competing explanation is accepted."
		evaluation.NextInvestigation = "Repair the experiment contract before using its observations for causal claims."
		return evaluation
	}
	activeID, retainedID, footprintID, compressionID :=
		experiment.HypothesisIDs[0], experiment.HypothesisIDs[1], experiment.HypothesisIDs[2], experiment.HypothesisIDs[3]
	for id, outcome := range result.HypothesisOutcomes {
		switch outcome {
		case "supported_for_observation_window", "supported_as_temporal_description",
			"supported_as_material_coobserved_state_not_causality":
			evaluation.UpdatedHypothesisConfidences[id] = 0.8
		case "not_supported_no_swapouts_observed", "not_supported_by_observed_intervals",
			"not_supported_below_1_percent_measurement_criterion":
			evaluation.UpdatedHypothesisConfidences[id] = 0.2
		default:
			evaluation.UpdatedHypothesisConfidences[id] = 0.5
		}
	}
	activeOutcome := result.HypothesisOutcomes[activeID]
	retainedOutcome := result.HypothesisOutcomes[retainedID]
	footprintOutcome := result.HypothesisOutcomes[footprintID]
	compressionOutcome := result.HypothesisOutcomes[compressionID]
	switch {
	case activeOutcome == "supported_for_observation_window":
		evaluation.Status = "supported"
		evaluation.Interpretation = result.ObservedOutcome +
			" The active-paging hypothesis is supported for this window; this is temporal correlation, not an identified cause of system pressure."
		evaluation.NextInvestigation = "Only after a distinct pressure or paging-state transition, compare a new interval window; continue to leave unmanaged process attribution unknown."
	case retainedOutcome == "supported_as_temporal_description":
		evaluation.Status = "supported"
		evaluation.Interpretation = result.ObservedOutcome +
			" The retained-occupancy hypothesis is supported as a temporal description only. Stable occupied swap and zero swap-outs do not explain why pressure is present."
		evaluation.NextInvestigation = "The cause remains unidentifiable with current telemetry. Wait for a meaningful state transition or add an OS-supported pressure-attribution capability; do not infer an unrelated-process cause."
	case activeOutcome == "not_supported_no_swapouts_observed" &&
		retainedOutcome == "not_supported_by_observed_intervals":
		evaluation.Status = "not_supported"
		evaluation.Interpretation = result.ObservedOutcome +
			" Neither competing paging explanation fits the measured window; the available counters do not identify the pressure source."
		evaluation.NextInvestigation = "Find a supported pressure-attribution measurement before proposing an intervention."
	default:
		evaluation.Interpretation = result.ObservedOutcome +
			" The competing explanations remain unresolved because required interval telemetry was missing or conflicting."
		evaluation.NextInvestigation = "Obtain the missing native interval counter or wait for a new timestamped observation; no process action is justified."
	}
	if footprintOutcome == "supported_by_measured_footprint_ratio_not_causality" {
		evaluation.Interpretation += " Core's own process footprint crossed the stated 1% measurement criterion; this does not establish that it caused the system condition."
	} else if footprintOutcome == "unknown_footprint_telemetry_incomplete" {
		evaluation.Limitations = append(evaluation.Limitations, "Core's own physical-footprint measurement remains unknown because host or process telemetry was incomplete.")
	}
	if compressionOutcome == "supported_as_material_coobserved_state_not_causality" {
		evaluation.Interpretation += " Compressed memory was a material co-observed state by the predefined 1% criterion; this does not establish that it caused the pressure or accumulated swap."
	} else if compressionOutcome == "unknown_compression_telemetry_incomplete" {
		evaluation.Limitations = append(evaluation.Limitations, "Compressed-memory co-observation remains unknown because host telemetry was incomplete.")
	}
	evaluation.Limitations = append(evaluation.Limitations, result.Unknowns...)
	return evaluation
}

func latestMatchingCoreInventory(events []coreLedgerEvent, fingerprint string) (coreLedgerEvent, bool) {
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].EventType != "repository_inventory" {
			continue
		}
		var inventory coreRepositoryInventoryRecord
		if json.Unmarshal(events[index].Payload, &inventory) == nil && inventory.Fingerprint == fingerprint {
			return events[index], true
		}
	}
	return coreLedgerEvent{}, false
}

func persistCoreRepositoryInventory(
	store string,
	inventory coreRepositoryInventory,
	events []coreLedgerEvent,
) (coreLedgerEvent, error) {
	existingChunks := make(map[string]string)
	for _, event := range events {
		if event.EventType != "repository_graph_chunk" {
			continue
		}
		var chunk coreRepositoryGraphChunk
		if json.Unmarshal(event.Payload, &chunk) == nil && chunk.ChunkID != "" {
			existingChunks[chunk.ChunkID] = event.EventID
		}
	}
	chunks, err := coreRepositoryGraphChunks(inventory)
	if err != nil {
		return coreLedgerEvent{}, err
	}
	chunkEventIDs := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		if eventID := existingChunks[chunk.ChunkID]; eventID != "" {
			chunkEventIDs = append(chunkEventIDs, eventID)
			continue
		}
		event, err := appendCoreEvent(store, "repository_graph_chunk", coreDiscoveryVersion, chunk)
		if err != nil {
			return coreLedgerEvent{}, fmt.Errorf("persist %s graph chunk %d: %w", chunk.Category, chunk.Index, err)
		}
		chunkEventIDs = append(chunkEventIDs, event.EventID)
	}
	record := coreRepositoryInventoryRecord{
		Version: inventory.Version, Fingerprint: inventory.Fingerprint, ObservedAt: inventory.ObservedAt,
		FilesScanned: inventory.FilesScanned, EntityCount: len(inventory.Entities),
		RelationCount: len(inventory.Relations), EvidenceCount: len(inventory.Evidence),
		CapabilityCount: len(inventory.Capabilities), GraphChunkEventIDs: chunkEventIDs,
		Limitations: append([]string(nil), inventory.Limitations...),
	}
	event, err := appendCoreEvent(store, "repository_inventory", coreDiscoveryVersion, record)
	if err != nil {
		return coreLedgerEvent{}, err
	}
	return event, nil
}

func coreRepositoryGraphChunks(inventory coreRepositoryInventory) ([]coreRepositoryGraphChunk, error) {
	const chunkSize = 100
	chunks := make([]coreRepositoryGraphChunk, 0,
		(len(inventory.Entities)+chunkSize-1)/chunkSize+
			(len(inventory.Relations)+chunkSize-1)/chunkSize+
			(len(inventory.Evidence)+chunkSize-1)/chunkSize+
			(len(inventory.Capabilities)+chunkSize-1)/chunkSize)
	appendChunk := func(category string, index int, value any) error {
		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode %s graph chunk %d: %w", category, index, err)
		}
		sum := sha256.Sum256(append(
			[]byte(inventory.Fingerprint+"\x00"+category+"\x00"+strconv.Itoa(index)+"\x00"),
			encoded...,
		))
		chunk := coreRepositoryGraphChunk{
			ChunkID: hex.EncodeToString(sum[:]), InventoryFingerprint: inventory.Fingerprint,
			Category: category, Index: index,
		}
		switch category {
		case "entities":
			chunk.Entities = value.([]coreKnowledgeEntity)
		case "relations":
			chunk.Relations = value.([]coreKnowledgeRelation)
		case "evidence":
			chunk.Evidence = value.([]coreKnowledgeEvidence)
		case "capabilities":
			chunk.Capabilities = value.([]coreDiscoveredCapability)
		}
		chunks = append(chunks, chunk)
		return nil
	}
	for start, index := 0, 0; start < len(inventory.Entities); start, index = start+chunkSize, index+1 {
		end := min(start+chunkSize, len(inventory.Entities))
		if err := appendChunk("entities", index, inventory.Entities[start:end]); err != nil {
			return nil, err
		}
	}
	for start, index := 0, 0; start < len(inventory.Relations); start, index = start+chunkSize, index+1 {
		end := min(start+chunkSize, len(inventory.Relations))
		if err := appendChunk("relations", index, inventory.Relations[start:end]); err != nil {
			return nil, err
		}
	}
	for start, index := 0, 0; start < len(inventory.Evidence); start, index = start+chunkSize, index+1 {
		end := min(start+chunkSize, len(inventory.Evidence))
		if err := appendChunk("evidence", index, inventory.Evidence[start:end]); err != nil {
			return nil, err
		}
	}
	for start, index := 0, 0; start < len(inventory.Capabilities); start, index = start+chunkSize, index+1 {
		end := min(start+chunkSize, len(inventory.Capabilities))
		if err := appendChunk("capabilities", index, inventory.Capabilities[start:end]); err != nil {
			return nil, err
		}
	}
	return chunks, nil
}

func inspectCoreRepository(ctx context.Context, root string) (coreRepositoryInventory, []coreSourceFunction, error) {
	capturedAt := time.Now().UTC()
	inventory := coreRepositoryInventory{
		Version: coreDiscoveryVersion, ObservedAt: capturedAt,
		Entities: make([]coreKnowledgeEntity, 0), Relations: make([]coreKnowledgeRelation, 0),
		Evidence: make([]coreKnowledgeEvidence, 0), Capabilities: make([]coreDiscoveredCapability, 0),
	}
	parsed := make([]coreParsedSource, 0)
	totalBytes := int64(0)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk source tree at %q: %w", path, walkErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() && path != root {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "results" {
				return filepath.SkipDir
			}
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		if len(parsed) >= coreDiscoveryMaxFiles {
			return fmt.Errorf("source scan exceeded the %d-file safety limit", coreDiscoveryMaxFiles)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect source file %q: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > coreDiscoveryMaxBytes {
			inventory.Limitations = append(inventory.Limitations,
				fmt.Sprintf("Skipped %s: source file exceeds %d bytes.", filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator))), coreDiscoveryMaxBytes))
			return nil
		}
		totalBytes += info.Size()
		if totalBytes > coreDiscoveryMaxTotalBytes {
			return fmt.Errorf("source scan exceeded the %d-byte total safety limit", coreDiscoveryMaxTotalBytes)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read source file %q: %w", path, err)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("make source path relative: %w", err)
		}
		relative = filepath.ToSlash(relative)
		file, err := parser.ParseFile(token.NewFileSet(), relative, raw, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse source file %s: %w", relative, err)
		}
		sum := sha256.Sum256(raw)
		parsed = append(parsed, coreParsedSource{
			relative: relative, hash: hex.EncodeToString(sum[:]),
			class: coreEvidenceClassForPath(relative), file: file,
		})
		return nil
	})
	if err != nil {
		return coreRepositoryInventory{}, nil, err
	}
	sort.Slice(parsed, func(i, j int) bool { return parsed[i].relative < parsed[j].relative })
	inventory.FilesScanned = len(parsed)
	fingerprint := sha256.New()
	for _, source := range parsed {
		_, _ = fmt.Fprintf(fingerprint, "%s\x00%s\n", source.relative, source.hash)
	}
	inventory.Fingerprint = hex.EncodeToString(fingerprint.Sum(nil))

	functionIDs := make(map[string]map[string][]string)
	for _, source := range parsed {
		packageKey := filepath.ToSlash(filepath.Dir(source.relative)) + ":" + source.file.Name.Name
		if functionIDs[packageKey] == nil {
			functionIDs[packageKey] = make(map[string][]string)
		}
		for _, decl := range source.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			name := coreSourceFunctionName(fn)
			functionIDs[packageKey][name] = append(
				functionIDs[packageKey][name],
				coreKnowledgeID("function", source.relative, name, source.hash),
			)
		}
	}

	functions := make([]coreSourceFunction, 0)
	entityIDs := make(map[string]bool)
	addEntity := func(entity coreKnowledgeEntity) {
		if entityIDs[entity.ID] || len(inventory.Entities) >= coreDiscoveryMaxSymbols {
			return
		}
		entityIDs[entity.ID] = true
		inventory.Entities = append(inventory.Entities, entity)
	}
	addRelation := func(relation coreKnowledgeRelation) {
		if len(inventory.Relations) >= coreDiscoveryMaxLinks {
			return
		}
		inventory.Relations = append(inventory.Relations, relation)
	}
	for _, source := range parsed {
		evidenceID := "source:" + coreKnowledgeID("file", source.relative, "", source.hash)
		inventory.Evidence = append(inventory.Evidence, coreKnowledgeEvidence{
			ID: evidenceID, Kind: "go_source_file",
			Claim:      "The identified Go source file was read and parsed; hashes establish the inspected content.",
			SourcePath: source.relative, SourceSHA256: source.hash, Class: source.class,
			Provenance: "go/parser AST inspection", Confidence: 1, ObservedAt: capturedAt,
		})
		packageName := source.file.Name.Name
		packagePath := filepath.ToSlash(filepath.Dir(source.relative))
		packageID := coreKnowledgeID("package", packagePath, packageName, "")
		fileID := coreKnowledgeID("file", source.relative, "", source.hash)
		addEntity(coreKnowledgeEntity{
			ID: packageID, Kind: "package", Name: packageName, SourcePath: packagePath,
			EvidenceID: evidenceID, Class: source.class, Provenance: "go/parser AST inspection",
			Confidence: 1, ObservedAt: capturedAt,
		})
		addEntity(coreKnowledgeEntity{
			ID: fileID, Kind: "source_file", Name: filepath.Base(source.relative),
			SourcePath: source.relative, SourceSHA256: source.hash, EvidenceID: evidenceID,
			Class: source.class, Provenance: "go/parser AST inspection",
			Confidence: 1, ObservedAt: capturedAt,
		})
		addRelation(coreKnowledgeRelation{
			ID:   coreKnowledgeID("relation", packageID, "defines", fileID),
			From: packageID, Kind: "contains", To: fileID, EvidenceID: evidenceID,
			SourceSHA256: source.hash, Class: source.class, Provenance: "go/parser AST inspection",
			Confidence: 1, ObservedAt: capturedAt,
		})
		for _, spec := range source.file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return coreRepositoryInventory{}, nil, fmt.Errorf("decode import in %s: %w", source.relative, err)
			}
			importID := coreKnowledgeID("import", importPath, "", "")
			addEntity(coreKnowledgeEntity{
				ID: importID, Kind: "imported_package", Name: importPath, EvidenceID: evidenceID,
				Class: source.class, Provenance: "go/parser AST inspection", Confidence: 1, ObservedAt: capturedAt,
			})
			addRelation(coreKnowledgeRelation{
				ID:   coreKnowledgeID("relation", fileID, "imports", importID),
				From: fileID, Kind: "imports", To: importID, EvidenceID: evidenceID,
				SourceSHA256: source.hash, Class: source.class, Provenance: "go/parser AST inspection",
				Confidence: 1, ObservedAt: capturedAt,
			})
		}
		for _, decl := range source.file.Decls {
			switch declaration := decl.(type) {
			case *ast.FuncDecl:
				name := coreSourceFunctionName(declaration)
				id := coreKnowledgeID("function", source.relative, name, source.hash)
				features := inspectCoreFunction(declaration)
				entity := coreKnowledgeEntity{
					ID: id, Kind: "function", Name: name, SourcePath: source.relative,
					SourceSHA256: source.hash, EvidenceID: evidenceID, Class: source.class,
					Provenance: "go/parser AST inspection", Confidence: 0.95, ObservedAt: capturedAt,
					Attributes: map[string]string{
						"loop_depth":  strconv.Itoa(features.LoopDepth),
						"range_loops": strconv.Itoa(features.RangeLoops),
						"branches":    strconv.Itoa(features.BranchCount),
						"calls":       strconv.Itoa(features.CallCount),
						"allocations": strconv.Itoa(features.AllocationCount),
					},
				}
				addEntity(entity)
				addRelation(coreKnowledgeRelation{
					ID:   coreKnowledgeID("relation", fileID, "defines", id),
					From: fileID, Kind: "defines", To: id, EvidenceID: evidenceID,
					SourceSHA256: source.hash, Class: source.class, Provenance: "go/parser AST inspection",
					Confidence: 1, ObservedAt: capturedAt,
				})
				packageKey := packagePath + ":" + packageName
				for _, called := range coreCalledNames(declaration) {
					possibleTargets := functionIDs[packageKey][called]
					resolved := len(possibleTargets) == 1
					targetID := ""
					if resolved {
						targetID = possibleTargets[0]
					}
					if !resolved {
						targetID = coreKnowledgeID("symbol_reference", packageKey, called, "")
						addEntity(coreKnowledgeEntity{
							ID: targetID, Kind: "symbol_reference", Name: called, SourcePath: source.relative,
							EvidenceID: evidenceID, Class: source.class, Provenance: "go/parser AST inspection",
							Confidence: 0.6, ObservedAt: capturedAt,
						})
					}
					confidence := 0.95
					if !resolved {
						confidence = 0.6
					}
					addRelation(coreKnowledgeRelation{
						ID:   coreKnowledgeID("relation", id, "calls", targetID),
						From: id, Kind: "calls", To: targetID, EvidenceID: evidenceID,
						SourceSHA256: source.hash, Class: source.class,
						Provenance: "go/parser AST inspection; selector and external calls are not runtime-resolved",
						Confidence: confidence, ObservedAt: capturedAt,
					})
				}
				function := coreSourceFunction{
					ID: id, Name: name, SourcePath: source.relative, SourceSHA256: source.hash,
					EvidenceID: evidenceID, Class: source.class, Package: packageName,
					Decl: declaration, Features: features,
				}
				function.Interpretable = validateCoreInterpreterFunction(declaration) == nil
				functions = append(functions, function)
				for _, capability := range coreCapabilitiesForFunction(features) {
					inventory.Capabilities = append(inventory.Capabilities, coreDiscoveredCapability{
						ID:   coreKnowledgeID("capability", id, capability, source.hash),
						Name: capability, EntityID: id, EntityName: name, EvidenceID: evidenceID,
						SourceSHA256: source.hash, Class: source.class,
						Provenance: "syntax-derived capability; not a runtime guarantee",
						Confidence: 0.9, ObservedAt: capturedAt,
					})
				}
			case *ast.GenDecl:
				for _, spec := range declaration.Specs {
					typeSpec, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					kind := "type"
					if _, ok := typeSpec.Type.(*ast.InterfaceType); ok {
						kind = "interface"
					}
					id := coreKnowledgeID(kind, source.relative, typeSpec.Name.Name, source.hash)
					addEntity(coreKnowledgeEntity{
						ID: id, Kind: kind, Name: typeSpec.Name.Name, SourcePath: source.relative,
						SourceSHA256: source.hash, EvidenceID: evidenceID, Class: source.class,
						Provenance: "go/parser AST inspection", Confidence: 1, ObservedAt: capturedAt,
					})
					addRelation(coreKnowledgeRelation{
						ID:   coreKnowledgeID("relation", fileID, "defines", id),
						From: fileID, Kind: "defines", To: id, EvidenceID: evidenceID,
						SourceSHA256: source.hash, Class: source.class,
						Provenance: "go/parser AST inspection", Confidence: 1, ObservedAt: capturedAt,
					})
				}
			}
		}
	}
	if len(inventory.Entities) >= coreDiscoveryMaxSymbols {
		inventory.Limitations = append(inventory.Limitations, "Entity inventory reached its configured cap; the fingerprint still covers all parsed files.")
	}
	if len(inventory.Relations) >= coreDiscoveryMaxLinks {
		inventory.Limitations = append(inventory.Limitations, "Relation inventory reached its configured cap; the fingerprint still covers all parsed files.")
	}
	sort.Slice(functions, func(i, j int) bool { return functions[i].ID < functions[j].ID })
	sort.Slice(inventory.Entities, func(i, j int) bool { return inventory.Entities[i].ID < inventory.Entities[j].ID })
	sort.Slice(inventory.Relations, func(i, j int) bool { return inventory.Relations[i].ID < inventory.Relations[j].ID })
	sort.Slice(inventory.Evidence, func(i, j int) bool { return inventory.Evidence[i].ID < inventory.Evidence[j].ID })
	sort.Slice(inventory.Capabilities, func(i, j int) bool {
		if inventory.Capabilities[i].EntityID != inventory.Capabilities[j].EntityID {
			return inventory.Capabilities[i].EntityID < inventory.Capabilities[j].EntityID
		}
		return inventory.Capabilities[i].Name < inventory.Capabilities[j].Name
	})
	return inventory, functions, nil
}

func coreEvidenceClassForPath(path string) coreEvidenceClass {
	lower := strings.ToLower(filepath.ToSlash(path))
	if strings.HasSuffix(lower, "_test.go") || strings.Contains("/"+lower+"/", "/testdata/") {
		return coreEvidenceTest
	}
	base := strings.ToLower(filepath.Base(path))
	for _, marker := range []string{"mock", "fake", "stub"} {
		if strings.Contains(base, marker) {
			return coreEvidenceMock
		}
	}
	return coreEvidenceReal
}

func coreKnowledgeID(kind, source, name, extra string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + source + "\x00" + name + "\x00" + extra))
	return kind + ":" + hex.EncodeToString(sum[:12])
}

func coreSourceFunctionName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	receiver := fn.Recv.List[0].Type
	for {
		pointer, ok := receiver.(*ast.StarExpr)
		if !ok {
			break
		}
		receiver = pointer.X
	}
	if ident, ok := receiver.(*ast.Ident); ok {
		return ident.Name + "." + fn.Name.Name
	}
	return "receiver." + fn.Name.Name
}

func inspectCoreFunction(fn *ast.FuncDecl) coreSourceFeatures {
	features := coreSourceFeatures{}
	depth := 0
	stack := make([]ast.Node, 0)
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		if node == nil {
			if len(stack) > 0 {
				last := stack[len(stack)-1]
				if _, ok := last.(*ast.RangeStmt); ok {
					depth--
				} else if _, ok := last.(*ast.ForStmt); ok {
					depth--
				}
				stack = stack[:len(stack)-1]
			}
			return true
		}
		switch node := node.(type) {
		case *ast.RangeStmt:
			features.RangeLoops++
			depth++
			if depth > features.LoopDepth {
				features.LoopDepth = depth
			}
		case *ast.ForStmt:
			depth++
			if depth > features.LoopDepth {
				features.LoopDepth = depth
			}
		case *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt:
			features.BranchCount++
		case *ast.GoStmt:
			features.GoroutineOps++
		case *ast.SendStmt, *ast.ChanType:
			features.ChannelOps++
		case *ast.MapType:
			features.MapTypes++
		case *ast.CallExpr:
			features.CallCount++
			name := coreCallName(node)
			switch name {
			case "make", "new", "append":
				features.AllocationCount++
			case "Lock", "RLock", "TryLock", "TryRLock", "Unlock", "RUnlock":
				features.LockOps++
			}
		}
		stack = append(stack, node)
		return true
	})
	return features
}

func coreCallName(call *ast.CallExpr) string {
	switch function := call.Fun.(type) {
	case *ast.Ident:
		return function.Name
	case *ast.SelectorExpr:
		return function.Sel.Name
	default:
		return ""
	}
}

func coreCalledNames(fn *ast.FuncDecl) []string {
	names := make([]string, 0)
	seen := make(map[string]bool)
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := ""
		switch target := call.Fun.(type) {
		case *ast.Ident:
			name = target.Name
		case *ast.SelectorExpr:
			name = target.Sel.Name
		}
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		return true
	})
	sort.Strings(names)
	return names
}

func coreCapabilitiesForFunction(features coreSourceFeatures) []string {
	capabilities := make([]string, 0, 5)
	if features.RangeLoops > 0 {
		capabilities = append(capabilities, "slice_or_collection_iteration")
	}
	if features.LoopDepth > 1 {
		capabilities = append(capabilities, "nested_iteration")
	}
	if features.MapTypes > 0 {
		capabilities = append(capabilities, "map_data_structure")
	}
	if features.AllocationCount > 0 {
		capabilities = append(capabilities, "dynamic_allocation_or_append")
	}
	if features.ChannelOps > 0 || features.GoroutineOps > 0 {
		capabilities = append(capabilities, "concurrent_communication")
	}
	if features.LockOps > 0 {
		capabilities = append(capabilities, "explicit_synchronization")
	}
	return capabilities
}

func buildCoreDiscoveryPlans(inventory coreRepositoryInventory, functions []coreSourceFunction, events []coreLedgerEvent) []coreDiscoveryPlan {
	results := make(map[string]coreDiscoveryExperimentResult)
	resultEventIDs := make(map[string]string)
	evaluations := make(map[string]coreDiscoveryEvaluation)
	attempted := make(map[string]bool)
	for _, event := range events {
		switch event.EventType {
		case "discovery_experiment_result":
			var result coreDiscoveryExperimentResult
			if json.Unmarshal(event.Payload, &result) == nil && result.ExperimentID != "" {
				results[result.ExperimentID] = result
				resultEventIDs[result.ExperimentID] = event.EventID
				attempted[result.ExperimentID] = true
			}
		case "discovery_evaluation":
			var evaluation coreDiscoveryEvaluation
			if json.Unmarshal(event.Payload, &evaluation) == nil && evaluation.ExperimentID != "" {
				evaluations[evaluation.ExperimentID] = evaluation
			}
		}
	}
	plans := make([]coreDiscoveryPlan, 0)
	for _, function := range functions {
		if function.Features.RangeLoops == 0 || !function.Interpretable {
			continue
		}
		candidateID := function.ID
		stage := "baseline"
		pattern := "ascending"
		sizes := []int{8, 16, 32}
		priorID := coreDiscoveryExperimentID(candidateID, stage)
		priorEvidenceIDs := make([]string, 0, 1)
		if prior, exists := results[priorID]; exists {
			if prior.Status != "passed" {
				continue
			}
			evaluation, evaluated := evaluations[priorID]
			if !evaluated {
				continue
			}
			if eventID := resultEventIDs[priorID]; eventID != "" {
				priorEvidenceIDs = append(priorEvidenceIDs, eventID)
			}
			switch evaluation.Status {
			case "supported":
				stage, sizes = "confirmation", []int{16, 32, 64}
			case "not_supported":
				stage, pattern, sizes = "input-contrast", "all-equal", []int{8, 16, 32}
			case "mixed":
				stage, pattern, sizes = "repeatability", "alternating", []int{8, 16, 32}
			default:
				continue
			}
		}
		experimentID := coreDiscoveryExperimentID(candidateID, stage)
		if attempted[experimentID] {
			continue
		}
		hypotheses := buildCoreDiscoveryHypotheses(inventory, function, results, evaluations)
		if len(hypotheses) < 2 {
			continue
		}
		hypothesisIDs := []string{hypotheses[0].ID, hypotheses[1].ID}
		prediction := "The interpreter step-count ratio for doubling input size is at least 3.0 at both adjacent sizes."
		reject := "Both adjacent step-count ratios are at most 2.5, or source-hash/step-budget validation fails."
		if function.Features.LoopDepth < 2 {
			prediction = "The interpreter step-count ratio for doubling input size is between 1.5 and 2.5 at both adjacent sizes."
			reject = "Both adjacent step-count ratios are at least 3.0, or source-hash/step-budget validation fails."
		}
		expectedGrowth := "superlinear"
		if function.Features.LoopDepth < 2 {
			expectedGrowth = "linear"
		}
		if stage == "confirmation" {
			prediction = "The larger 16/32/64 inputs preserve the previously observed superlinear step-count ratio."
			reject = "The larger input range fails to preserve the baseline ratio, suggesting a size-dependent branch or an unstable inference."
		}
		experiment := coreDiscoveryExperiment{
			Domain: "source_scaling",
			ID:     experimentID, CandidateID: candidateID, Stage: stage,
			FunctionID: function.ID, FunctionName: function.Name, SourcePath: function.SourcePath,
			SourceSHA256: function.SourceSHA256, HypothesisIDs: hypothesisIDs,
			EvidenceIDs: append([]string{function.EvidenceID}, priorEvidenceIDs...),
			Hypothesis:  hypotheses[0].Statement, ExpectedResult: prediction,
			ExpectedGrowth:          expectedGrowth,
			AlternativeExplanations: []string{hypotheses[1].Statement},
			Variables:               map[string]any{"input_lengths": sizes, "input_pattern": pattern, "interpreter_step_limit": coreDiscoveryMaxSteps},
			Controls: []string{
				"Keep the inspected function source hash constant across all sizes.",
				"Generate deterministic input values with the recorded pattern.",
				"Run only the restricted AST interpreter; do not compile or invoke source code.",
			},
			MeasurementCriteria: []string{
				"Interpreter operation steps at each input length.",
				"Returned integer for each deterministic input.",
				"Adjacent step-count ratios and whether they meet the prediction threshold.",
			},
			ResourceBudget: map[string]int64{
				"max_input_length":                coreDiscoveryMaxInput,
				"max_interpreter_steps_per_input": coreDiscoveryMaxSteps,
				"max_source_file_bytes":           coreDiscoveryMaxBytes,
			},
			TimeoutMillis:    int64(coreDiscoveryTimeout / time.Millisecond),
			SafetyClass:      "restricted_in_process_go_ast_interpreter_no_native_execution",
			EvidenceToAccept: []string{prediction, "All output points are produced within the declared step and timeout budget."},
			EvidenceToReject: []string{reject, "The experiment is never accepted if source bytes differ from the inspected SHA-256."},
			Class:            coreEvidenceHypothesis, Provenance: coreDiscoveryVersion,
			Confidence: hypotheses[0].Confidence, ProposedAt: time.Now().UTC(),
		}
		score := float64(function.Features.LoopDepth) + float64(function.Features.BranchCount)/10
		scoreReason := fmt.Sprintf(
			"source-derived information priority: %d nested-loop level(s), %d branch(es), and a bounded interpreter plan; identifier names are not used in the score",
			function.Features.LoopDepth, function.Features.BranchCount,
		)
		plans = append(plans, coreDiscoveryPlan{
			Function: function, Hypotheses: hypotheses, Experiment: experiment,
			Score: score, ScoreReason: scoreReason, PriorEvidenceIDs: priorEvidenceIDs,
		})
	}
	return plans
}

func coreDiscoveryExperimentID(candidateID, stage string) string {
	return coreKnowledgeID("experiment", candidateID, stage, coreDiscoveryVersion)
}

func buildCoreDiscoveryHypotheses(
	inventory coreRepositoryInventory,
	function coreSourceFunction,
	results map[string]coreDiscoveryExperimentResult,
	evaluations map[string]coreDiscoveryEvaluation,
) []coreDiscoveryHypothesis {
	statement := fmt.Sprintf(
		"Collection iteration in %s may scale approximately linearly with input length.",
		function.Name,
	)
	prediction := "Doubling input size yields an interpreter step-count ratio between 1.5 and 2.5."
	alternative := "A nested range traversal or branch-dependent work may cause a different scaling curve."
	confidence := 0.65
	if function.Features.LoopDepth > 1 {
		statement = fmt.Sprintf(
			"Nested collection iteration in %s may cause interpreter work to grow faster than input length.",
			function.Name,
		)
		prediction = "Doubling input size yields an interpreter step-count ratio of at least 3.0 at both adjacent sizes."
		alternative = "Branches or empty/early-selected work may keep effective interpreter work near-linear for some input patterns."
		confidence = 0.72
	}
	candidateID := function.ID
	if baseline, exists := results[coreDiscoveryExperimentID(candidateID, "baseline")]; exists {
		if evaluation, evaluated := evaluations[baseline.ExperimentID]; evaluated && len(baseline.StepRatios) > 0 {
			ratio := baseline.StepRatios[len(baseline.StepRatios)-1]
			if evaluation.Status == "supported" {
				confidence = 0.9
			} else if evaluation.Status == "not_supported" {
				confidence = 0.2
			} else {
				confidence = 0.5
			}
			statement = fmt.Sprintf(
				"After observing a step-count ratio of %.2f in %s, the source-derived scaling hypothesis should be tested at a larger input range.",
				ratio, function.Name,
			)
		}
	}
	evidenceID := function.EvidenceID
	observedAt := inventory.ObservedAt
	first := coreDiscoveryHypothesis{
		ID:        coreKnowledgeID("hypothesis", function.ID, "scaling", function.SourceSHA256),
		Statement: statement, Prediction: prediction,
		Alternative: alternative, EvidenceIDs: []string{evidenceID},
		SourceSHA256: function.SourceSHA256, Class: coreEvidenceHypothesis,
		Provenance: "inferred from AST loop-depth and branch features; not a measured fact",
		Confidence: confidence, Status: "untested", ObservedAt: observedAt,
	}
	second := coreDiscoveryHypothesis{
		ID:          coreKnowledgeID("hypothesis", function.ID, "alternative", function.SourceSHA256),
		Statement:   alternative,
		Prediction:  "The interpreter step-count ratios remain below the primary threshold or differ across input patterns.",
		Alternative: statement, EvidenceIDs: []string{evidenceID},
		SourceSHA256: function.SourceSHA256, Class: coreEvidenceHypothesis,
		Provenance: "competing explanation generated from observed branch and loop structure",
		Confidence: 1 - confidence, Status: "competing", ObservedAt: observedAt,
	}
	if baseline, exists := results[coreDiscoveryExperimentID(candidateID, "baseline")]; exists {
		if evaluation, evaluated := evaluations[baseline.ExperimentID]; evaluated {
			switch evaluation.Status {
			case "supported":
				first.Status, second.Status = "supported", "not_supported"
			case "not_supported":
				first.Status, second.Status = "not_supported", "supported"
			default:
				first.Status, second.Status = "inconclusive", "inconclusive"
			}
		}
	}
	return []coreDiscoveryHypothesis{first, second}
}

func authorizeCoreDiscoveryExperiment(experiment coreDiscoveryExperiment, explicitlyAuthorized bool, now time.Time) coreAutonomyDecision {
	decision := coreAutonomyDecision{
		Decision: "deny", Level: "red", Scope: experiment.SafetyClass,
		Allowed: false, CandidateID: experiment.ID, SourceSHA256: experiment.SourceSHA256,
		ProhibitedActions: []string{
			"native source execution", "production code modification", "network access",
			"credential access", "public communication", "spending", "firewall changes", "firmware changes",
		},
	}
	if !explicitlyAuthorized {
		decision.Reason = "Read-only source discovery is allowed, but experiment execution requires an explicit operator grant."
		return decision
	}
	sizes, sizesOK := experiment.Variables["input_lengths"].([]int)
	pattern, patternOK := experiment.Variables["input_pattern"].(string)
	budgetInput := experiment.ResourceBudget["max_input_length"]
	budgetSteps := experiment.ResourceBudget["max_interpreter_steps_per_input"]
	budgetBytes := experiment.ResourceBudget["max_source_file_bytes"]
	validSizes := sizesOK && len(sizes) >= 2 && len(sizes) <= 3
	if validSizes {
		for _, size := range sizes {
			validSizes = validSizes && size > 0 && size <= coreDiscoveryMaxInput
		}
	}
	if experiment.SafetyClass != "restricted_in_process_go_ast_interpreter_no_native_execution" ||
		len(experiment.SourceSHA256) != 64 || experiment.TimeoutMillis <= 0 ||
		experiment.TimeoutMillis > int64(coreDiscoveryTimeout/time.Millisecond) ||
		budgetInput <= 0 || budgetInput > coreDiscoveryMaxInput ||
		budgetSteps <= 0 || budgetSteps > coreDiscoveryMaxSteps ||
		budgetBytes <= 0 || budgetBytes > coreDiscoveryMaxBytes ||
		!validSizes || !patternOK ||
		(pattern != "ascending" && pattern != "all-equal" && pattern != "alternating") {
		decision.Reason = "The generated experiment exceeds the restricted interpreter safety envelope."
		return decision
	}
	expiresAt := now.Add(10 * time.Minute)
	decision.Decision = "allow"
	decision.Level = "green"
	decision.Allowed = true
	decision.Reason = "Operator authorized one exact source-hash-pinned experiment within the bounded AST interpreter."
	decision.GrantedBy = "operator_cli"
	decision.IssuedAt = &now
	decision.ExpiresAt = &expiresAt
	return decision
}

func validateCoreDiscoveryAuthorization(experiment coreDiscoveryExperiment, authorization coreAutonomyDecision, now time.Time) error {
	if !authorization.Allowed || authorization.Decision != "allow" ||
		authorization.GrantedBy != "operator_cli" ||
		authorization.CandidateID != experiment.ID ||
		authorization.SourceSHA256 != experiment.SourceSHA256 ||
		authorization.Scope != experiment.SafetyClass ||
		authorization.IssuedAt == nil || authorization.ExpiresAt == nil ||
		now.Before(*authorization.IssuedAt) ||
		!authorization.ExpiresAt.After(*authorization.IssuedAt) ||
		!now.Before(*authorization.ExpiresAt) {
		return fmt.Errorf("discovery experiment authorization is absent, expired, or mismatched")
	}
	return nil
}

func runCoreDiscoveryExperiment(parent context.Context, root string, function coreSourceFunction, experiment coreDiscoveryExperiment) coreDiscoveryExperimentResult {
	startedAt := time.Now().UTC()
	result := coreDiscoveryExperimentResult{
		Status: "failed", ExperimentID: experiment.ID, CandidateID: experiment.CandidateID,
		SourceSHA256: experiment.SourceSHA256, Measurement: "restricted AST interpreter operation steps",
		Class: coreEvidenceTest, Provenance: coreDiscoveryVersion, StartedAt: startedAt,
	}
	fail := func(class string, err error) coreDiscoveryExperimentResult {
		result.FailureClass = class
		result.Failure = err.Error()
		result.FinishedAt = time.Now().UTC()
		return result
	}
	if function.ID != experiment.FunctionID || function.SourceSHA256 != experiment.SourceSHA256 {
		return fail("candidate_mismatch", fmt.Errorf("selected source identity differs from experiment proposal"))
	}
	cleanSourcePath := filepath.Clean(filepath.FromSlash(experiment.SourcePath))
	if filepath.IsAbs(experiment.SourcePath) || cleanSourcePath != filepath.FromSlash(experiment.SourcePath) ||
		cleanSourcePath == "." || strings.HasPrefix(cleanSourcePath, ".."+string(filepath.Separator)) {
		return fail("source_path", fmt.Errorf("experiment source path is not a safe relative path"))
	}
	sourcePath := filepath.Join(root, filepath.FromSlash(experiment.SourcePath))
	info, err := os.Lstat(sourcePath)
	if err != nil {
		return fail("source_read", fmt.Errorf("inspect pinned source: %w", err))
	}
	if !info.Mode().IsRegular() || info.Size() > coreDiscoveryMaxBytes {
		return fail("source_type", fmt.Errorf("pinned source is not a bounded regular file"))
	}
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		return fail("source_read", fmt.Errorf("read pinned source: %w", err))
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != experiment.SourceSHA256 {
		return fail("source_changed", fmt.Errorf("source changed after discovery"))
	}
	file, err := parser.ParseFile(token.NewFileSet(), experiment.SourcePath, raw, 0)
	if err != nil {
		return fail("source_parse", fmt.Errorf("parse pinned source: %w", err))
	}
	var selected *ast.FuncDecl
	for _, declaration := range file.Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if ok && coreSourceFunctionName(fn) == experiment.FunctionName {
			selected = fn
			break
		}
	}
	if selected == nil || validateCoreInterpreterFunction(selected) != nil {
		return fail("interpreter_validation", fmt.Errorf("pinned function no longer fits the safe interpreter"))
	}
	pattern, _ := experiment.Variables["input_pattern"].(string)
	sizes, ok := experiment.Variables["input_lengths"].([]int)
	if !ok || len(sizes) < 2 {
		return fail("experiment_parameters", fmt.Errorf("input sizes are invalid"))
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(experiment.TimeoutMillis)*time.Millisecond)
	defer cancel()
	for _, size := range sizes {
		if size < 1 || size > coreDiscoveryMaxInput {
			return fail("resource_budget", fmt.Errorf("input length %d exceeds the interpreter safety envelope", size))
		}
		values := coreDiscoveryInput(size, pattern)
		output, steps, err := interpretCoreIntegerFunction(ctx, selected, values, coreDiscoveryMaxSteps)
		if err != nil {
			class := "interpreter_error"
			if errors.Is(err, context.DeadlineExceeded) {
				class = "timeout"
			}
			return fail(class, err)
		}
		result.Points = append(result.Points, coreDiscoveryPoint{InputLength: size, Steps: steps, Output: output})
	}
	for index := 1; index < len(result.Points); index++ {
		before := result.Points[index-1].Steps
		after := result.Points[index].Steps
		if before == 0 {
			return fail("invalid_measurement", fmt.Errorf("interpreter step count was zero"))
		}
		result.StepRatios = append(result.StepRatios, float64(after)/float64(before))
	}
	result.Status = "passed"
	result.FinishedAt = time.Now().UTC()
	return result
}

func coreDiscoveryInput(size int, pattern string) []int64 {
	input := make([]int64, size)
	for index := range input {
		switch pattern {
		case "all-equal":
			input[index] = 1
		case "alternating":
			input[index] = int64(index % 2)
		default:
			input[index] = int64(index + 1)
		}
	}
	return input
}

func evaluateCoreDiscovery(
	experiment coreDiscoveryExperiment,
	result coreDiscoveryExperimentResult,
	resultEventID string,
) coreDiscoveryEvaluation {
	if experiment.Domain == "machine_resource" {
		return evaluateCoreMachineResourceDiscovery(experiment, result, resultEventID)
	}
	evaluation := coreDiscoveryEvaluation{
		Status: "failed", ExperimentID: experiment.ID,
		ResultEventID: resultEventID, SourceSHA256: experiment.SourceSHA256,
		UpdatedHypothesisConfidences: make(map[string]float64),
		Claims:                       unassessedCoreDiscoveryClaims(),
		Class:                        coreEvidenceTest, Provenance: coreDiscoveryVersion, EvaluatedAt: time.Now().UTC(),
	}
	if result.Status != "passed" {
		evaluation.Interpretation = "The safe experiment failed within its bounded runner. The failure is retained as evidence and will not be automatically repeated."
		return evaluation
	}
	primaryID, alternativeID := "", ""
	if len(experiment.HypothesisIDs) >= 2 {
		primaryID, alternativeID = experiment.HypothesisIDs[0], experiment.HypothesisIDs[1]
	}
	allHigh, allLow, allLinear := len(result.StepRatios) > 0, len(result.StepRatios) > 0, len(result.StepRatios) > 0
	for _, ratio := range result.StepRatios {
		allHigh = allHigh && ratio >= 3.0
		allLow = allLow && ratio <= 2.5
		allLinear = allLinear && ratio >= 1.5 && ratio <= 2.5
	}
	switch {
	case experiment.ExpectedGrowth == "linear" && allLinear:
		evaluation.Status = "supported"
		evaluation.Interpretation = fmt.Sprintf(
			"On the pinned source and synthetic inputs, interpreter work grew approximately linearly: adjacent step-count ratios were %s. This supports the source-derived scaling hypothesis only for the restricted interpreter and tested sizes.",
			coreFormatRatios(result.StepRatios),
		)
		evaluation.UpdatedHypothesisConfidences[primaryID] = 0.9
		evaluation.UpdatedHypothesisConfidences[alternativeID] = 0.1
		evaluation.NextInvestigation = "Confirm the supported pattern at larger bounded input sizes."
	case experiment.ExpectedGrowth == "linear" && allHigh:
		evaluation.Status = "not_supported"
		evaluation.Interpretation = fmt.Sprintf(
			"The source-derived linear-work prediction was not observed; adjacent step-count ratios were %s.",
			coreFormatRatios(result.StepRatios),
		)
		evaluation.UpdatedHypothesisConfidences[primaryID] = 0.2
		evaluation.UpdatedHypothesisConfidences[alternativeID] = 0.8
		evaluation.NextInvestigation = "Contrast input distributions before making a broader claim."
	case experiment.ExpectedGrowth != "linear" && allHigh:
		evaluation.Status = "supported"
		evaluation.Interpretation = fmt.Sprintf(
			"On the pinned source and synthetic inputs, interpreter work grew superlinearly: adjacent step-count ratios were %s. This supports the source-derived scaling hypothesis only for the restricted interpreter and tested sizes.",
			coreFormatRatios(result.StepRatios),
		)
		evaluation.UpdatedHypothesisConfidences[primaryID] = 0.9
		evaluation.UpdatedHypothesisConfidences[alternativeID] = 0.1
		evaluation.NextInvestigation = "Confirm the supported pattern at larger bounded input sizes."
	case experiment.ExpectedGrowth != "linear" && allLow:
		evaluation.Status = "not_supported"
		evaluation.Interpretation = fmt.Sprintf(
			"The predicted superlinear interpreter work was not observed on these inputs; adjacent step-count ratios were %s. The competing input/branch explanation remains viable.",
			coreFormatRatios(result.StepRatios),
		)
		evaluation.UpdatedHypothesisConfidences[primaryID] = 0.2
		evaluation.UpdatedHypothesisConfidences[alternativeID] = 0.8
		evaluation.NextInvestigation = "Contrast input distributions before making a broader claim."
	default:
		evaluation.Status = "mixed"
		evaluation.Interpretation = fmt.Sprintf(
			"The interpreter result was mixed across adjacent sizes; step-count ratios were %s. Neither competing explanation is established.",
			coreFormatRatios(result.StepRatios),
		)
		evaluation.UpdatedHypothesisConfidences[primaryID] = 0.5
		evaluation.UpdatedHypothesisConfidences[alternativeID] = 0.5
		evaluation.NextInvestigation = "Repeat with an independently varied deterministic input pattern."
	}
	return evaluation
}

func coreFormatRatios(ratios []float64) string {
	values := make([]string, len(ratios))
	for index, ratio := range ratios {
		values[index] = strconv.FormatFloat(ratio, 'f', 2, 64)
	}
	return strings.Join(values, ", ")
}

type coreInterpreterValue struct {
	integer int64
	boolean bool
	slice   []int64
	kind    string
}

type coreInterpreter struct {
	ctx      context.Context
	maxSteps int64
	steps    int64
	scopes   []map[string]coreInterpreterValue
}

type coreInterpreterFlow struct {
	returned bool
	value    int64
}

func validateCoreInterpreterFunction(fn *ast.FuncDecl) error {
	if fn == nil || fn.Type == nil || fn.Type.Params == nil || fn.Type.Results == nil ||
		fn.Recv != nil || len(fn.Type.Params.List) != 1 ||
		len(fn.Type.Params.List[0].Names) != 1 || len(fn.Type.Results.List) != 1 {
		return fmt.Errorf("function signature is outside the safe interpreter subset")
	}
	parameter, ok := fn.Type.Params.List[0].Type.(*ast.ArrayType)
	if !ok || parameter.Len != nil {
		return fmt.Errorf("function parameter must be one []int slice")
	}
	element, ok := parameter.Elt.(*ast.Ident)
	if !ok || element.Name != "int" {
		return fmt.Errorf("function parameter must be one []int slice")
	}
	result, ok := fn.Type.Results.List[0].Type.(*ast.Ident)
	if !ok || result.Name != "int" {
		return fmt.Errorf("function result must be one int")
	}
	if err := validateCoreInterpreterStatement(fn.Body); err != nil {
		return err
	}
	return nil
}

func validateCoreInterpreterStatement(statement ast.Stmt) error {
	switch node := statement.(type) {
	case *ast.BlockStmt:
		for _, item := range node.List {
			if err := validateCoreInterpreterStatement(item); err != nil {
				return err
			}
		}
	case *ast.RangeStmt:
		if node.Tok != token.DEFINE {
			return fmt.Errorf("range assignment must declare fresh iteration variables")
		}
		if _, ok := node.X.(*ast.Ident); !ok {
			return fmt.Errorf("range expression must be a named slice")
		}
		for _, expression := range []ast.Expr{node.Key, node.Value} {
			if expression != nil {
				if _, ok := expression.(*ast.Ident); !ok {
					return fmt.Errorf("range variables must be identifiers")
				}
			}
		}
		return validateCoreInterpreterStatement(node.Body)
	case *ast.IfStmt:
		if node.Init != nil {
			if err := validateCoreInterpreterStatement(node.Init); err != nil {
				return err
			}
		}
		if err := validateCoreInterpreterExpression(node.Cond); err != nil {
			return err
		}
		if err := validateCoreInterpreterStatement(node.Body); err != nil {
			return err
		}
		if node.Else != nil {
			return validateCoreInterpreterStatement(node.Else)
		}
	case *ast.AssignStmt:
		if len(node.Lhs) != 1 || len(node.Rhs) != 1 {
			return fmt.Errorf("parallel assignment is outside the safe interpreter subset")
		}
		if node.Tok != token.DEFINE && node.Tok != token.ASSIGN &&
			node.Tok != token.ADD_ASSIGN && node.Tok != token.SUB_ASSIGN {
			return fmt.Errorf("assignment operator is outside the safe interpreter subset")
		}
		if _, ok := node.Lhs[0].(*ast.Ident); !ok {
			return fmt.Errorf("assignment target must be a local identifier")
		}
		return validateCoreInterpreterExpression(node.Rhs[0])
	case *ast.IncDecStmt:
		if _, ok := node.X.(*ast.Ident); !ok {
			return fmt.Errorf("increment target must be a local identifier")
		}
	case *ast.DeclStmt:
		declaration, ok := node.Decl.(*ast.GenDecl)
		if !ok || declaration.Tok != token.VAR {
			return fmt.Errorf("only local var declarations are supported")
		}
		for _, specification := range declaration.Specs {
			value, ok := specification.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || len(value.Values) > 1 {
				return fmt.Errorf("local declaration is outside the safe interpreter subset")
			}
			if value.Type != nil {
				ident, ok := value.Type.(*ast.Ident)
				if !ok || ident.Name != "int" {
					return fmt.Errorf("local declaration type must be int")
				}
				if value.Type == nil && len(value.Values) == 0 {
					return fmt.Errorf("local declaration requires an integer type or initializer")
				}
			}
			for _, expression := range value.Values {
				if err := validateCoreInterpreterExpression(expression); err != nil {
					return err
				}
			}
		}
	case *ast.ReturnStmt:
		if len(node.Results) != 1 {
			return fmt.Errorf("return must have exactly one integer expression")
		}
		return validateCoreInterpreterExpression(node.Results[0])
	case *ast.EmptyStmt:
		return nil
	default:
		return fmt.Errorf("statement %T is outside the safe interpreter subset", statement)
	}
	return nil
}

func validateCoreInterpreterExpression(expression ast.Expr) error {
	switch node := expression.(type) {
	case *ast.Ident:
		return nil
	case *ast.BasicLit:
		if node.Kind != token.INT {
			return fmt.Errorf("only integer literals are supported")
		}
	case *ast.ParenExpr:
		return validateCoreInterpreterExpression(node.X)
	case *ast.UnaryExpr:
		if node.Op != token.NOT && node.Op != token.ADD && node.Op != token.SUB {
			return fmt.Errorf("unary operator is outside the safe interpreter subset")
		}
		return validateCoreInterpreterExpression(node.X)
	case *ast.BinaryExpr:
		switch node.Op {
		case token.ADD, token.SUB, token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ, token.LAND, token.LOR:
		default:
			return fmt.Errorf("binary operator is outside the safe interpreter subset")
		}
		if err := validateCoreInterpreterExpression(node.X); err != nil {
			return err
		}
		return validateCoreInterpreterExpression(node.Y)
	case *ast.CallExpr:
		identifier, ok := node.Fun.(*ast.Ident)
		if !ok || identifier.Name != "len" || len(node.Args) != 1 {
			return fmt.Errorf("only the builtin len([]int) call is supported")
		}
		return validateCoreInterpreterExpression(node.Args[0])
	default:
		return fmt.Errorf("expression %T is outside the safe interpreter subset", expression)
	}
	return nil
}

func interpretCoreIntegerFunction(ctx context.Context, fn *ast.FuncDecl, input []int64, maxSteps int64) (int64, int64, error) {
	if len(input) > coreDiscoveryMaxInput || maxSteps < 1 {
		return 0, 0, fmt.Errorf("interpreter input exceeds its resource budget")
	}
	if err := validateCoreInterpreterFunction(fn); err != nil {
		return 0, 0, err
	}
	interpreter := &coreInterpreter{
		ctx: ctx, maxSteps: maxSteps,
		scopes: []map[string]coreInterpreterValue{{}},
	}
	interpreter.define(fn.Type.Params.List[0].Names[0].Name, coreInterpreterValue{slice: input, kind: "slice"})
	flow, err := interpreter.execute(fn.Body)
	if err != nil {
		return 0, interpreter.steps, err
	}
	if !flow.returned {
		return 0, interpreter.steps, fmt.Errorf("interpreted function returned no value")
	}
	return flow.value, interpreter.steps, nil
}

func (interpreter *coreInterpreter) consumeStep() error {
	interpreter.steps++
	if interpreter.steps > interpreter.maxSteps {
		return fmt.Errorf("AST interpreter exceeded %d steps", interpreter.maxSteps)
	}
	if err := interpreter.ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (interpreter *coreInterpreter) define(name string, value coreInterpreterValue) {
	if name == "_" {
		return
	}
	interpreter.scopes[len(interpreter.scopes)-1][name] = value
}

func (interpreter *coreInterpreter) lookup(name string) (coreInterpreterValue, error) {
	for scope := len(interpreter.scopes) - 1; scope >= 0; scope-- {
		if value, ok := interpreter.scopes[scope][name]; ok {
			return value, nil
		}
	}
	switch name {
	case "true":
		return coreInterpreterValue{boolean: true, kind: "bool"}, nil
	case "false":
		return coreInterpreterValue{kind: "bool"}, nil
	}
	return coreInterpreterValue{}, fmt.Errorf("unknown local identifier %q", name)
}

func (interpreter *coreInterpreter) assign(name string, value coreInterpreterValue, define bool) error {
	if name == "_" {
		return nil
	}
	if define {
		interpreter.define(name, value)
		return nil
	}
	for scope := len(interpreter.scopes) - 1; scope >= 0; scope-- {
		if _, exists := interpreter.scopes[scope][name]; exists {
			interpreter.scopes[scope][name] = value
			return nil
		}
	}
	return fmt.Errorf("assignment to undefined local identifier %q", name)
}

func (interpreter *coreInterpreter) execute(statement ast.Stmt) (coreInterpreterFlow, error) {
	if err := interpreter.consumeStep(); err != nil {
		return coreInterpreterFlow{}, err
	}
	switch node := statement.(type) {
	case *ast.BlockStmt:
		interpreter.scopes = append(interpreter.scopes, make(map[string]coreInterpreterValue))
		defer func() { interpreter.scopes = interpreter.scopes[:len(interpreter.scopes)-1] }()
		for _, item := range node.List {
			flow, err := interpreter.execute(item)
			if err != nil || flow.returned {
				return flow, err
			}
		}
	case *ast.RangeStmt:
		container, err := interpreter.evaluate(node.X)
		if err != nil {
			return coreInterpreterFlow{}, err
		}
		if container.kind != "slice" {
			return coreInterpreterFlow{}, fmt.Errorf("range expression is not an interpreted slice")
		}
		for index, item := range container.slice {
			if err := interpreter.consumeStep(); err != nil {
				return coreInterpreterFlow{}, err
			}
			interpreter.scopes = append(interpreter.scopes, make(map[string]coreInterpreterValue))
			if node.Key != nil {
				if key, ok := node.Key.(*ast.Ident); ok {
					interpreter.define(key.Name, coreInterpreterValue{integer: int64(index), kind: "int"})
				}
			}
			if node.Value != nil {
				if value, ok := node.Value.(*ast.Ident); ok {
					interpreter.define(value.Name, coreInterpreterValue{integer: item, kind: "int"})
				}
			}
			flow, err := interpreter.execute(node.Body)
			interpreter.scopes = interpreter.scopes[:len(interpreter.scopes)-1]
			if err != nil || flow.returned {
				return flow, err
			}
		}
	case *ast.IfStmt:
		interpreter.scopes = append(interpreter.scopes, make(map[string]coreInterpreterValue))
		defer func() { interpreter.scopes = interpreter.scopes[:len(interpreter.scopes)-1] }()
		if node.Init != nil {
			flow, err := interpreter.execute(node.Init)
			if err != nil || flow.returned {
				return flow, err
			}
		}
		condition, err := interpreter.evaluate(node.Cond)
		if err != nil {
			return coreInterpreterFlow{}, err
		}
		if condition.kind != "bool" {
			return coreInterpreterFlow{}, fmt.Errorf("if condition is not boolean")
		}
		if condition.boolean {
			return interpreter.execute(node.Body)
		}
		if node.Else != nil {
			return interpreter.execute(node.Else)
		}
	case *ast.AssignStmt:
		value, err := interpreter.evaluate(node.Rhs[0])
		if err != nil {
			return coreInterpreterFlow{}, err
		}
		name := node.Lhs[0].(*ast.Ident).Name
		switch node.Tok {
		case token.DEFINE:
			if err := interpreter.assign(name, value, true); err != nil {
				return coreInterpreterFlow{}, err
			}
		case token.ASSIGN:
			if err := interpreter.assign(name, value, false); err != nil {
				return coreInterpreterFlow{}, err
			}
		case token.ADD_ASSIGN, token.SUB_ASSIGN:
			current, err := interpreter.lookup(name)
			if err != nil {
				return coreInterpreterFlow{}, err
			}
			if current.kind != "int" || value.kind != "int" {
				return coreInterpreterFlow{}, fmt.Errorf("compound assignment requires integers")
			}
			operator := token.ADD
			if node.Tok == token.SUB_ASSIGN {
				operator = token.SUB
			}
			updated, err := coreCheckedInteger(operator, current.integer, value.integer)
			if err != nil {
				return coreInterpreterFlow{}, err
			}
			if err := interpreter.assign(name, coreInterpreterValue{integer: updated, kind: "int"}, false); err != nil {
				return coreInterpreterFlow{}, err
			}
		}
	case *ast.IncDecStmt:
		identifier := node.X.(*ast.Ident).Name
		value, err := interpreter.lookup(identifier)
		if err != nil {
			return coreInterpreterFlow{}, err
		}
		delta := int64(1)
		if node.Tok == token.DEC {
			delta = -1
		}
		updated, err := coreCheckedInteger(token.ADD, value.integer, delta)
		if err != nil {
			return coreInterpreterFlow{}, err
		}
		if err := interpreter.assign(identifier, coreInterpreterValue{integer: updated, kind: "int"}, false); err != nil {
			return coreInterpreterFlow{}, err
		}
	case *ast.DeclStmt:
		declaration := node.Decl.(*ast.GenDecl)
		for _, specification := range declaration.Specs {
			valueSpec := specification.(*ast.ValueSpec)
			value := coreInterpreterValue{kind: "int"}
			if len(valueSpec.Values) == 1 {
				var err error
				value, err = interpreter.evaluate(valueSpec.Values[0])
				if err != nil {
					return coreInterpreterFlow{}, err
				}
			}
			interpreter.define(valueSpec.Names[0].Name, value)
		}
	case *ast.ReturnStmt:
		value, err := interpreter.evaluate(node.Results[0])
		if err != nil {
			return coreInterpreterFlow{}, err
		}
		if value.kind != "int" {
			return coreInterpreterFlow{}, fmt.Errorf("return value is not an integer")
		}
		return coreInterpreterFlow{returned: true, value: value.integer}, nil
	case *ast.EmptyStmt:
		return coreInterpreterFlow{}, nil
	default:
		return coreInterpreterFlow{}, fmt.Errorf("unsupported interpreted statement %T", statement)
	}
	return coreInterpreterFlow{}, nil
}

func (interpreter *coreInterpreter) evaluate(expression ast.Expr) (coreInterpreterValue, error) {
	if err := interpreter.consumeStep(); err != nil {
		return coreInterpreterValue{}, err
	}
	switch node := expression.(type) {
	case *ast.Ident:
		return interpreter.lookup(node.Name)
	case *ast.BasicLit:
		value, err := strconv.ParseInt(node.Value, 0, 64)
		if err != nil {
			return coreInterpreterValue{}, fmt.Errorf("parse integer literal %s: %w", node.Value, err)
		}
		return coreInterpreterValue{integer: value, kind: "int"}, nil
	case *ast.ParenExpr:
		return interpreter.evaluate(node.X)
	case *ast.UnaryExpr:
		value, err := interpreter.evaluate(node.X)
		if err != nil {
			return coreInterpreterValue{}, err
		}
		switch node.Op {
		case token.NOT:
			if value.kind != "bool" {
				return coreInterpreterValue{}, fmt.Errorf("logical negation requires a boolean")
			}
			return coreInterpreterValue{boolean: !value.boolean, kind: "bool"}, nil
		case token.ADD:
			return value, nil
		case token.SUB:
			if value.kind != "int" || value.integer == -1<<63 {
				return coreInterpreterValue{}, fmt.Errorf("integer negation is outside the safe range")
			}
			return coreInterpreterValue{integer: -value.integer, kind: "int"}, nil
		}
	case *ast.BinaryExpr:
		left, err := interpreter.evaluate(node.X)
		if err != nil {
			return coreInterpreterValue{}, err
		}
		right, err := interpreter.evaluate(node.Y)
		if err != nil {
			return coreInterpreterValue{}, err
		}
		if left.kind == "int" && right.kind == "int" {
			if node.Op == token.ADD || node.Op == token.SUB {
				value, err := coreCheckedInteger(node.Op, left.integer, right.integer)
				return coreInterpreterValue{integer: value, kind: "int"}, err
			}
			switch node.Op {
			case token.EQL:
				return coreInterpreterValue{boolean: left.integer == right.integer, kind: "bool"}, nil
			case token.NEQ:
				return coreInterpreterValue{boolean: left.integer != right.integer, kind: "bool"}, nil
			case token.LSS:
				return coreInterpreterValue{boolean: left.integer < right.integer, kind: "bool"}, nil
			case token.GTR:
				return coreInterpreterValue{boolean: left.integer > right.integer, kind: "bool"}, nil
			case token.LEQ:
				return coreInterpreterValue{boolean: left.integer <= right.integer, kind: "bool"}, nil
			case token.GEQ:
				return coreInterpreterValue{boolean: left.integer >= right.integer, kind: "bool"}, nil
			}
		}
		if left.kind == "bool" && right.kind == "bool" {
			switch node.Op {
			case token.EQL:
				return coreInterpreterValue{boolean: left.boolean == right.boolean, kind: "bool"}, nil
			case token.NEQ:
				return coreInterpreterValue{boolean: left.boolean != right.boolean, kind: "bool"}, nil
			case token.LAND:
				return coreInterpreterValue{boolean: left.boolean && right.boolean, kind: "bool"}, nil
			case token.LOR:
				return coreInterpreterValue{boolean: left.boolean || right.boolean, kind: "bool"}, nil
			}
		}
		return coreInterpreterValue{}, fmt.Errorf("binary expression has unsupported operand types or operator")
	case *ast.CallExpr:
		identifier := node.Fun.(*ast.Ident)
		if identifier.Name != "len" || len(node.Args) != 1 {
			return coreInterpreterValue{}, fmt.Errorf("only len([]int) is interpreted")
		}
		value, err := interpreter.evaluate(node.Args[0])
		if err != nil {
			return coreInterpreterValue{}, err
		}
		if value.kind != "slice" {
			return coreInterpreterValue{}, fmt.Errorf("len argument is not an interpreted slice")
		}
		return coreInterpreterValue{integer: int64(len(value.slice)), kind: "int"}, nil
	}
	return coreInterpreterValue{}, fmt.Errorf("unsupported interpreted expression %T", expression)
}

func coreCheckedInteger(operator token.Token, left, right int64) (int64, error) {
	const maxInt64 = int64(1<<63 - 1)
	const minInt64 = -1 << 63
	switch operator {
	case token.ADD:
		if right > 0 && left > maxInt64-right || right < 0 && left < minInt64-right {
			return 0, fmt.Errorf("integer addition overflow")
		}
		return left + right, nil
	case token.SUB:
		if right < 0 && left > maxInt64+right || right > 0 && left < minInt64+right {
			return 0, fmt.Errorf("integer subtraction overflow")
		}
		return left - right, nil
	default:
		return 0, fmt.Errorf("unsupported checked integer operation %s", operator)
	}
}
