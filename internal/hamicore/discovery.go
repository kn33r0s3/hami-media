package hamicore

import (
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
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	coreDiscoveryVersion        = "hami-core-autonomous-discovery/v1"
	coreDiscoveryMaxFiles       = 4096
	coreDiscoveryMaxBytes       = 1 << 20
	coreDiscoveryMaxTotalBytes  = 64 << 20
	coreDiscoveryMaxSymbols     = 3000
	coreDiscoveryMaxLinks       = 4000
	coreDiscoveryMaxInput       = 64
	coreDiscoveryMaxSteps       = 100000
	coreDiscoveryMaxAgentCycles = 24
	coreDiscoveryTimeout        = 250 * time.Millisecond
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
	ID           string            `json:"id"`
	Statement    string            `json:"statement"`
	Prediction   string            `json:"prediction"`
	Alternative  string            `json:"alternative_explanation"`
	EvidenceIDs  []string          `json:"supporting_evidence_ids"`
	SourceSHA256 string            `json:"source_sha256"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	Confidence   float64           `json:"confidence"`
	Status       string            `json:"status"`
	ObservedAt   time.Time         `json:"observed_at_utc"`
}

type coreDiscoveryExperiment struct {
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
	Status       string               `json:"status"`
	ExperimentID string               `json:"experiment_id"`
	CandidateID  string               `json:"candidate_id"`
	SourceSHA256 string               `json:"source_sha256"`
	Pattern      string               `json:"input_pattern"`
	Points       []coreDiscoveryPoint `json:"points"`
	StepRatios   []float64            `json:"step_ratios,omitempty"`
	StartedAt    time.Time            `json:"started_at_utc"`
	FinishedAt   time.Time            `json:"finished_at_utc"`
	FailureClass string               `json:"failure_class,omitempty"`
	Failure      string               `json:"failure,omitempty"`
	Measurement  string               `json:"measurement"`
	Class        coreEvidenceClass    `json:"evidence_class"`
	Provenance   string               `json:"provenance"`
}

type coreDiscoveryEvaluation struct {
	Status                       string             `json:"status"`
	Interpretation               string             `json:"interpretation"`
	ExperimentID                 string             `json:"experiment_id"`
	ResultEventID                string             `json:"result_event_id"`
	SourceSHA256                 string             `json:"source_sha256"`
	UpdatedHypothesisConfidences map[string]float64 `json:"updated_hypothesis_confidences"`
	NextInvestigation            string             `json:"next_investigation,omitempty"`
	Class                        coreEvidenceClass  `json:"evidence_class"`
	Provenance                   string             `json:"provenance"`
	EvaluatedAt                  time.Time          `json:"evaluated_at_utc"`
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
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	Status       string            `json:"status"`
	Actor        string            `json:"actor"`
	Scope        string            `json:"scope"`
	ExperimentID string            `json:"experiment_id,omitempty"`
	SourceSHA256 string            `json:"source_sha256,omitempty"`
	EvidenceIDs  []string          `json:"evidence_event_ids,omitempty"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Provenance   string            `json:"provenance"`
	OccurredAt   time.Time         `json:"occurred_at_utc"`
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
	MachineObservationEventID string                         `json:"machine_observation_event_id,omitempty"`
	MachineObservation        *coreObservation               `json:"machine_observation,omitempty"`
	InventoryEventID          string                         `json:"inventory_event_id"`
	HypothesisEventID         string                         `json:"hypothesis_event_id,omitempty"`
	ExperimentEventID         string                         `json:"experiment_event_id,omitempty"`
	DecisionEventID           string                         `json:"decision_event_id,omitempty"`
	AuthorizationEventID      string                         `json:"authorization_event_id,omitempty"`
	StartedEventID            string                         `json:"started_event_id,omitempty"`
	ResultEventID             string                         `json:"result_event_id,omitempty"`
	EvaluationEventID         string                         `json:"evaluation_event_id,omitempty"`
	DiscoveryEventID          string                         `json:"discovery_event_id,omitempty"`
	Inventory                 coreRepositoryInventory        `json:"inventory"`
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
	output, err := runCoreDiscoveryCycle(repoRoot, *store, *authorize)
	if writeErr := writeCoreJSON(os.Stdout, output); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	return err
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
		output, err := runCoreDiscoveryCycleContext(ctx, root, store, authorize, cycle == 0)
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

	observation, err := observeCoreMachine(ctx, false)
	if err != nil {
		return output, fmt.Errorf("observe machine before source discovery: %w", err)
	}
	observationEvent, err := appendCoreEvent(store, "machine_observation", coreDiscoveryVersion, observation)
	if err != nil {
		return output, fmt.Errorf("persist discovery machine observation: %w", err)
	}
	output.MachineObservationEventID = observationEvent.EventID
	output.MachineObservation = &observation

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
	plans := buildCoreDiscoveryPlans(inventory, functions, events)
	if len(plans) == 0 {
		output.Message = "Hami Core recorded source facts, but found no unattempted function that fits the bounded interpreter."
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
		if plans[i].Score != plans[j].Score {
			return plans[i].Score > plans[j].Score
		}
		return plans[i].Experiment.ID < plans[j].Experiment.ID
	})
	selected := plans[0]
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
	for _, plan := range plans {
		output.CandidateScores = append(output.CandidateScores, coreCandidateScore{
			CandidateID: plan.Experiment.ID, Score: plan.Score, Status: "eligible", Reason: plan.ScoreReason,
		})
	}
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
			ID: experimentID, CandidateID: candidateID, Stage: stage,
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
	evaluation := coreDiscoveryEvaluation{
		Status: "failed", ExperimentID: experiment.ID,
		ResultEventID: resultEventID, SourceSHA256: experiment.SourceSHA256,
		UpdatedHypothesisConfidences: make(map[string]float64),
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
