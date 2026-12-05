package hamicore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCoreDiscoveryEvaluationKeepsMinimumClaimsUnproven(t *testing.T) {
	evaluation := evaluateCoreDiscovery(
		coreDiscoveryExperiment{ID: "source-scaling"},
		coreDiscoveryExperimentResult{Status: "failed"},
		"result-event",
	)
	if evaluation.Claims.Status != "insufficient_evidence" ||
		evaluation.Claims.BestMeasuredStatus != "not_assessed" ||
		evaluation.Claims.ParetoStatus != "not_assessed" ||
		evaluation.Claims.SearchSpaceStatus != "not_exhausted" ||
		evaluation.Claims.GlobalMinimumStatus != "not_claimable" {
		t.Fatalf("ordinary source-discovery evaluation made unsupported minimum claims: %+v", evaluation.Claims)
	}
}

func TestCoreAutonomousDiscoveryFindsAndLearnsUnfamiliarCapability(t *testing.T) {
	root := t.TempDir()
	functionName := "Probe" + randomDiscoverySuffix(t)
	sourcePath := filepath.Join(root, "testdata", "unfamiliar.go")
	if err := os.MkdirAll(filepath.Dir(sourcePath), 0o700); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`package fixture

type Unfamiliar interface {
	Execute([]int) int
}

func helper(values []int) int {
	return len(values)
}

func %s(values []int) int {
	count := 0
	for _, left := range values {
		for _, right := range values {
			if left == right {
				count++
			}
		}
	}
	return count
}

func connect(values []int) int {
	return helper(values)
}
`, functionName)
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(t.TempDir(), "knowledge.jsonl")
	runSourceCycle := func(authorize bool) (coreDiscoveryCycleOutput, error) {
		observe := func(context.Context, bool) (coreObservation, error) {
			return coreObservation{
				ObservedAt:    time.Now().UTC(),
				EvidenceClass: coreEvidenceTest,
				OS:            "test",
				Measurements: []coreReading{
					{Name: "logical_cpus", Value: 8, Unit: "count", Status: "available"},
				},
			}, nil
		}
		return runCoreDiscoveryCycleContextWithObserver(
			context.Background(), root, ledger, authorize, false, observe,
		)
	}

	proposal, err := runSourceCycle(false)
	if err != nil {
		t.Fatalf("read-only discovery cycle: %v", err)
	}
	if proposal.Experiment == nil || proposal.Experiment.FunctionName != functionName {
		t.Fatalf("selected unfamiliar function = %+v, want %s", proposal.Experiment, functionName)
	}
	if proposal.Architecture == nil || proposal.ArchitectureEventID == "" ||
		proposal.Architecture.SourceFingerprint != proposal.Inventory.Fingerprint ||
		proposal.Architecture.InventoryEventID != proposal.InventoryEventID {
		t.Fatalf("discovery omitted its source-pinned architecture model: architecture=%+v event=%q",
			proposal.Architecture, proposal.ArchitectureEventID)
	}
	if proposal.Authorization == nil || proposal.Authorization.Allowed || proposal.Result != nil {
		t.Fatalf("unauthorized proposal executed: authorization=%+v result=%+v", proposal.Authorization, proposal.Result)
	}
	if !containsCoreCapability(proposal.Inventory.Capabilities, "nested_iteration", functionName) {
		t.Fatalf("source-derived inventory omitted nested iteration capability: %+v", proposal.Inventory.Capabilities)
	}
	if !containsCoreEntity(proposal.Inventory.Entities, "interface", "Unfamiliar") ||
		!containsCoreEntity(proposal.Inventory.Entities, "function", functionName) {
		t.Fatalf("inventory did not capture interface/function entities: %+v", proposal.Inventory.Entities)
	}
	if !containsCoreRelation(proposal.Inventory.Relations, "defines") ||
		!containsCoreRelation(proposal.Inventory.Relations, "calls") {
		t.Fatalf("inventory did not capture source relationships: %+v", proposal.Inventory.Relations)
	}
	if len(proposal.Hypotheses) != 2 || proposal.Hypotheses[0].Class != coreEvidenceHypothesis ||
		proposal.Hypotheses[1].Class != coreEvidenceHypothesis ||
		proposal.Experiment.SafetyClass != "restricted_in_process_go_ast_interpreter_no_native_execution" {
		t.Fatalf("proposal lacks competing hypotheses or bounded experiment definition: hypotheses=%+v experiment=%+v", proposal.Hypotheses, proposal.Experiment)
	}
	if !strings.Contains(proposal.Experiment.ExpectedResult, "3.0") ||
		len(proposal.Experiment.Variables) == 0 ||
		len(proposal.Experiment.Controls) < 2 ||
		len(proposal.Experiment.EvidenceToAccept) == 0 ||
		len(proposal.Experiment.EvidenceToReject) == 0 {
		t.Fatalf("experiment omitted measurable prediction, controls, or decision evidence: %+v", proposal.Experiment)
	}

	baseline, err := runSourceCycle(true)
	if err != nil {
		t.Fatalf("authorized baseline discovery: %v", err)
	}
	if baseline.Experiment == nil || baseline.Experiment.Stage != "baseline" ||
		baseline.Result == nil || baseline.Result.Status != "passed" ||
		baseline.Evaluation == nil || baseline.Evaluation.Status != "supported" ||
		baseline.Evaluation.ResultEventID != baseline.ResultEventID ||
		baseline.Discovery == nil {
		t.Fatalf("baseline did not produce and evaluate a discovery: %+v", baseline)
	}
	if baseline.Result.Points[0].Output != 8 || baseline.Result.Points[1].Output != 16 ||
		baseline.Result.Points[2].Output != 32 {
		t.Fatalf("interpreter results = %+v, want exact self-match counts for generated inputs", baseline.Result.Points)
	}
	if baseline.Result.Points[1].Steps <= baseline.Result.Points[0].Steps*3 ||
		baseline.Result.Points[2].Steps <= baseline.Result.Points[1].Steps*3 {
		t.Fatalf("unfamiliar nested iteration did not produce predicted growth: %+v", baseline.Result)
	}
	if baseline.Result.Class != coreEvidenceTest || baseline.Discovery.Class != coreEvidenceTest {
		t.Fatalf("fixture measurements were not labeled TEST evidence: result=%+v discovery=%+v", baseline.Result, baseline.Discovery)
	}

	confirmation, err := runSourceCycle(true)
	if err != nil {
		t.Fatalf("restart-informed confirmation: %v", err)
	}
	if confirmation.Experiment == nil || confirmation.Experiment.Stage != "confirmation" ||
		confirmation.Experiment.Variables["input_lengths"] == nil ||
		!strings.Contains(confirmation.Experiment.Hypothesis, "observing a step-count ratio") ||
		!containsString(confirmation.Experiment.EvidenceIDs, baseline.ResultEventID) ||
		confirmation.Result == nil || confirmation.Result.Status != "passed" {
		t.Fatalf("follow-up was not influenced by recovered baseline evidence: %+v", confirmation)
	}
	if len(confirmation.Experiment.EvidenceToAccept) == 0 {
		t.Fatalf("confirmation omitted its acceptance criteria: %+v", confirmation.Experiment)
	}

	restarted, err := readCoreLedger(ledger)
	if err != nil {
		t.Fatalf("verify ledger after restart path: %v", err)
	}
	if len(restarted) == 0 {
		t.Fatal("discovery history was not persisted")
	}
	foundInventory, foundGraphChunk, foundArchitecture, foundHypotheses, foundProposal, foundResult, foundEvaluation, foundDiscovery, foundAction := false, false, false, false, false, false, false, false, false
	eventByID := make(map[string]coreLedgerEvent, len(restarted))
	for _, event := range restarted {
		eventByID[event.EventID] = event
		switch event.EventType {
		case "repository_inventory":
			foundInventory = true
			var inventoryRecord coreRepositoryInventoryRecord
			if err := json.Unmarshal(event.Payload, &inventoryRecord); err != nil {
				t.Fatal(err)
			}
			entityCount, relationCount, evidenceCount, capabilityCount := 0, 0, 0, 0
			for _, chunkID := range inventoryRecord.GraphChunkEventIDs {
				chunkEvent, exists := eventByID[chunkID]
				if !exists {
					for _, candidate := range restarted {
						if candidate.EventID == chunkID {
							chunkEvent, exists = candidate, true
							break
						}
					}
				}
				if !exists || chunkEvent.EventType != "repository_graph_chunk" {
					t.Fatalf("inventory references missing graph chunk %s", chunkID)
				}
				var chunk coreRepositoryGraphChunk
				if err := json.Unmarshal(chunkEvent.Payload, &chunk); err != nil {
					t.Fatal(err)
				}
				foundGraphChunk = true
				entityCount += len(chunk.Entities)
				relationCount += len(chunk.Relations)
				evidenceCount += len(chunk.Evidence)
				capabilityCount += len(chunk.Capabilities)
			}
			if entityCount != inventoryRecord.EntityCount || relationCount != inventoryRecord.RelationCount ||
				evidenceCount != inventoryRecord.EvidenceCount || capabilityCount != inventoryRecord.CapabilityCount {
				t.Fatalf("persisted graph chunk counts = %d/%d/%d/%d, want %d/%d/%d/%d",
					entityCount, relationCount, evidenceCount, capabilityCount,
					inventoryRecord.EntityCount, inventoryRecord.RelationCount, inventoryRecord.EvidenceCount, inventoryRecord.CapabilityCount)
			}
		case "repository_graph_chunk":
			foundGraphChunk = true
		case "architecture_model":
			foundArchitecture = true
		case "discovery_hypotheses":
			foundHypotheses = true
		case "discovery_experiment_proposed":
			foundProposal = true
		case "discovery_experiment_result":
			foundResult = true
		case "discovery_evaluation":
			foundEvaluation = true
		case "discovery":
			foundDiscovery = true
		case "discovery_action":
			foundAction = true
		}
	}
	if !foundInventory || !foundGraphChunk || !foundArchitecture || !foundHypotheses || !foundProposal || !foundResult ||
		!foundEvaluation || !foundDiscovery || !foundAction {
		t.Fatalf("ledger lacks knowledge representation event types: inventory=%t graph=%t architecture=%t hypotheses=%t proposal=%t result=%t evaluation=%t discovery=%t action=%t",
			foundInventory, foundGraphChunk, foundArchitecture, foundHypotheses, foundProposal, foundResult,
			foundEvaluation, foundDiscovery, foundAction)
	}
	if producer := coreEventProducer("discovery_experiment_result", baseline.Result); producer != "hami_core_restricted_ast_interpreter" {
		t.Fatalf("result provenance producer = %q", producer)
	}
	var persisted coreDiscoveryExperimentResult
	for _, event := range restarted {
		if event.EventType == "discovery_experiment_result" {
			if err := json.Unmarshal(event.Payload, &persisted); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if persisted.ExperimentID != baseline.Experiment.ID || persisted.SourceSHA256 != baseline.Experiment.SourceSHA256 {
		t.Fatalf("persisted result provenance = %+v", persisted)
	}
	t.Logf(
		"unfamiliar=%s source_sha256=%s baseline_steps=%v baseline_ratios=%v confirmation_steps=%v confirmation_ratios=%v ledger_events=%d final_ledger_hash=%s",
		functionName, baseline.Result.SourceSHA256, baseline.Result.Points, baseline.Result.StepRatios,
		confirmation.Result.Points, confirmation.Result.StepRatios, len(restarted),
		restarted[len(restarted)-1].Hash,
	)
}

func TestCoreDiscoveryNeverExecutesUnsupportedSource(t *testing.T) {
	root := t.TempDir()
	sourcePath := filepath.Join(root, "testdata", "untrusted.go")
	sentinel := filepath.Join(t.TempDir(), "should-not-exist")
	if err := os.MkdirAll(filepath.Dir(sourcePath), 0o700); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`package fixture
import "os"
func init() { _ = os.WriteFile(%q, []byte("executed"), 0o600) }
func Candidate(values []int) int {
	count := 0
	for _, left := range values {
		for _, right := range values {
			_ = os.WriteFile(%q, []byte("executed"), 0o600)
			if left == right { count++ }
		}
	}
	return count
}
`, sentinel, sentinel)
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	observer := func(context.Context, bool) (coreObservation, error) {
		return coreObservation{
			ObservedAt: time.Now().UTC(), EvidenceClass: coreEvidenceTest, OS: "test",
			Measurements: []coreReading{{Name: "logical_cpus", Value: 8, Unit: "count", Status: "available"}},
		}, nil
	}
	output, err := runCoreDiscoveryCycleContextWithObserver(
		context.Background(), root, filepath.Join(t.TempDir(), "knowledge.jsonl"), true, false, observer,
	)
	if err != nil {
		t.Fatalf("read-only unsupported-source cycle: %v", err)
	}
	if output.Experiment != nil || output.Result != nil {
		t.Fatalf("unsupported source was proposed for execution: %+v", output)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("untrusted source was executed or sentinel stat failed: %v", err)
	}
}

func TestCoreDiscoveryInterpreterEnforcesStepBudget(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", `package fixture
func Candidate(values []int) int {
	count := 0
	for _, outer := range values {
		for _, inner := range values {
			if outer == inner { count++ }
		}
	}
	return count
}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	fn := file.Decls[0].(*ast.FuncDecl)
	if _, _, err := interpretCoreIntegerFunction(context.Background(), fn, coreDiscoveryInput(16, "ascending"), 20); err == nil ||
		!strings.Contains(err.Error(), "exceeded 20 steps") {
		t.Fatalf("interpreter budget error = %v, want bounded step failure", err)
	}
	voidFile, err := parser.ParseFile(token.NewFileSet(), "void.go", "package fixture\nfunc Initialize() {}\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCoreInterpreterFunction(voidFile.Decls[0].(*ast.FuncDecl)); err == nil {
		t.Fatal("function without a supported signature was accepted by the interpreter")
	}
}

func TestCoreDiscoveryAuthorizationIsScopedToCandidateAndSource(t *testing.T) {
	experiment := coreDiscoveryExperiment{
		ID: "experiment-1", SourceSHA256: strings.Repeat("a", 64),
		SafetyClass:   "restricted_in_process_go_ast_interpreter_no_native_execution",
		TimeoutMillis: int64(coreDiscoveryTimeout / time.Millisecond),
		Variables:     map[string]any{"input_lengths": []int{8, 16, 32}, "input_pattern": "ascending"},
		ResourceBudget: map[string]int64{
			"max_input_length":                coreDiscoveryMaxInput,
			"max_interpreter_steps_per_input": coreDiscoveryMaxSteps,
			"max_source_file_bytes":           coreDiscoveryMaxBytes,
		},
	}
	now := time.Now().UTC()
	denied := authorizeCoreDiscoveryExperiment(experiment, false, now)
	if denied.Allowed {
		t.Fatal("missing explicit authorization was accepted")
	}
	granted := authorizeCoreDiscoveryExperiment(experiment, true, now)
	if err := validateCoreDiscoveryAuthorization(experiment, granted, now.Add(time.Second)); err != nil {
		t.Fatalf("valid exact authorization was rejected: %v", err)
	}
	if err := validateCoreDiscoveryAuthorization(experiment, granted, *granted.ExpiresAt); err == nil {
		t.Fatal("expired authorization was accepted")
	}
	experiment.SourceSHA256 = strings.Repeat("b", 64)
	if err := validateCoreDiscoveryAuthorization(experiment, granted, now); err == nil {
		t.Fatal("authorization for a different source hash was accepted")
	}
	experiment.SourceSHA256 = strings.Repeat("a", 64)
	experiment.ResourceBudget["max_input_length"] = coreDiscoveryMaxInput + 1
	if authorizeCoreDiscoveryExperiment(experiment, true, now).Allowed {
		t.Fatal("experiment exceeding the input budget was authorized")
	}
}

func TestCoreDiscoveryUsesOutcomesForContrastsAndDoesNotRetryFailures(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "testdata", "unlisted.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	source := []byte(`package fixture
func Unlisted(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}
`)
	if err := os.WriteFile(path, source, 0o600); err != nil {
		t.Fatal(err)
	}
	inventory, functions, err := inspectCoreRepository(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(functions) != 1 {
		t.Fatalf("discovered functions = %d, want one", len(functions))
	}
	baselineID := coreDiscoveryExperimentID(functions[0].ID, "baseline")

	failedLedger := filepath.Join(t.TempDir(), "failed.jsonl")
	if _, err := appendCoreEvent(failedLedger, "discovery_experiment_result", coreDiscoveryVersion,
		coreDiscoveryExperimentResult{Status: "failed", ExperimentID: baselineID, CandidateID: functions[0].ID}); err != nil {
		t.Fatal(err)
	}
	failedEvents, err := readCoreLedger(failedLedger)
	if err != nil {
		t.Fatal(err)
	}
	if plans := buildCoreDiscoveryPlans(inventory, functions, failedEvents); len(plans) != 0 {
		t.Fatalf("failed experiment was automatically retried: %+v", plans)
	}

	contrastLedger := filepath.Join(t.TempDir(), "contrast.jsonl")
	baseline := coreDiscoveryExperimentResult{
		Status: "passed", ExperimentID: baselineID, CandidateID: functions[0].ID,
		SourceSHA256: functions[0].SourceSHA256, StepRatios: []float64{2, 2},
	}
	resultEvent, err := appendCoreEvent(contrastLedger, "discovery_experiment_result", coreDiscoveryVersion, baseline)
	if err != nil {
		t.Fatal(err)
	}
	evaluation := coreDiscoveryEvaluation{
		Status: "not_supported", ExperimentID: baselineID, ResultEventID: resultEvent.EventID,
		SourceSHA256: functions[0].SourceSHA256,
	}
	if _, err := appendCoreEvent(contrastLedger, "discovery_evaluation", coreDiscoveryVersion, evaluation); err != nil {
		t.Fatal(err)
	}
	contrastEvents, err := readCoreLedger(contrastLedger)
	if err != nil {
		t.Fatal(err)
	}
	plans := buildCoreDiscoveryPlans(inventory, functions, contrastEvents)
	if len(plans) != 1 || plans[0].Experiment.Stage != "input-contrast" ||
		plans[0].Experiment.Variables["input_pattern"] != "all-equal" ||
		!containsString(plans[0].Experiment.EvidenceIDs, resultEvent.EventID) ||
		plans[0].Hypotheses[0].Confidence != 0.2 ||
		plans[0].Hypotheses[0].Status != "not_supported" {
		t.Fatalf("prior result did not generate an evidence-linked contrast: %+v", plans)
	}
}

func TestCoreMachineDiscoveryGeneratesAndRanksEvidenceDerivedExperiment(t *testing.T) {
	now := time.Now().UTC()
	observation := coreMachineResourceFixture(now, 0)
	observation.EvidenceClass = coreEvidenceReal
	plan := buildCoreMachineResourcePlan(t.TempDir(), observation, "event-000001", nil, now)
	if plan == nil {
		t.Fatal("high occupied swap and non-normal pressure did not produce an investigation")
	}
	if plan.Experiment.Domain != "machine_resource" ||
		plan.Experiment.Stage != "bounded-resource-observation-window" ||
		plan.Experiment.ConditionFingerprint == "" ||
		plan.Experiment.ExpectedInformationGain <= 0 ||
		plan.Experiment.RiskScore != 0 ||
		len(plan.Hypotheses) < 4 {
		t.Fatalf("generated machine experiment is incomplete: %+v", plan)
	}
	for _, hypothesis := range plan.Hypotheses {
		if len(hypothesis.ContextEvidenceIDs) == 0 || hypothesis.FalsificationCondition == "" ||
			hypothesis.ConfidenceBasis == "" || hypothesis.Class != coreEvidenceHypothesis {
			t.Fatalf("hypothesis lacks provenance, falsifier, or confidence basis: %+v", hypothesis)
		}
	}
	sourceAlternative := coreDiscoveryPlan{
		Experiment: coreDiscoveryExperiment{ID: "source-alternative"},
		Score:      2,
	}
	scores := coreDiscoveryCandidateScores(plan, []coreDiscoveryPlan{sourceAlternative})
	if len(scores) != 2 || scores[0].CandidateID != plan.Experiment.ID ||
		scores[0].Score <= scores[1].Score ||
		!strings.Contains(scores[1].Reason, "lower current-objective relevance") {
		t.Fatalf("candidate ranking did not expose the selected experiment and rejected alternative: %+v", scores)
	}
	allowed := authorizeCoreMachineObservationExperiment(plan.Experiment, now)
	if !allowed.Allowed || allowed.GrantedBy != "existing_core_read_only_observation_policy" {
		t.Fatalf("existing read-only capability was not authorized: %+v", allowed)
	}
	if err := validateCoreMachineObservationAuthorization(plan.Experiment, allowed, now.Add(time.Second)); err != nil {
		t.Fatalf("valid machine observation authorization was rejected: %v", err)
	}
	if err := validateCoreMachineObservationAuthorization(plan.Experiment, allowed, *allowed.ExpiresAt); err == nil {
		t.Fatal("expired machine observation authorization was accepted")
	}
	mismatched := allowed
	mismatched.CandidateID = "different-experiment"
	if err := validateCoreMachineObservationAuthorization(plan.Experiment, mismatched, now); err == nil {
		t.Fatal("authorization for a different machine experiment was accepted")
	}
	unsafe := plan.Experiment
	unsafe.SafetyClass = "terminate_process"
	if authorizeCoreMachineObservationExperiment(unsafe, now).Allowed {
		t.Fatal("unsafe machine experiment was authorized")
	}

	changed := coreMachineResourceFixture(now, 0)
	for index := range changed.Measurements {
		if changed.Measurements[index].Name == "memory_pressure_level" {
			changed.Measurements[index].Value = 1
		}
		if changed.Measurements[index].Name == "swap_used_bytes" {
			changed.Measurements[index].Value = 128 << 20
		}
	}
	if next := buildCoreMachineResourcePlan(t.TempDir(), changed, "event-000002", nil, now); next != nil {
		t.Fatalf("a changed, normal resource state still selected the same pressure investigation: %+v", next)
	}

	failedResult := coreDiscoveryExperimentResult{
		Domain: "machine_resource", ExperimentID: plan.Experiment.ID,
		ConditionFingerprint: plan.Experiment.ConditionFingerprint,
		Status:               "failed", FinishedAt: now,
	}
	failedEvent := coreLedgerEvent{
		EventID: "event-000003", EventType: "discovery_experiment_result",
		OccurredAt: now, Payload: mustJSONForDiscoveryTest(t, failedResult),
	}
	if repeated := buildCoreMachineResourcePlan(
		t.TempDir(), observation, "event-000004", []coreLedgerEvent{failedEvent}, now.Add(time.Minute),
	); repeated != nil {
		t.Fatalf("recent failed experiment was selected again without new evidence: %+v", repeated)
	}
	if newWindow := buildCoreMachineResourcePlan(
		t.TempDir(), observation, "event-000005", []coreLedgerEvent{failedEvent}, now.Add(coreDiscoveryResourceCooldown+time.Second),
	); newWindow == nil {
		t.Fatal("stale failed evidence permanently blocked a new observation window")
	}
}

func TestCoreMachineDiscoveryLearnsStableSwapWithoutClaimingCause(t *testing.T) {
	now := time.Now().UTC()
	plan := buildCoreMachineResourcePlan(
		t.TempDir(), coreMachineResourceFixture(now, 0), "event-000001", nil, now,
	)
	if plan == nil {
		t.Fatal("test fixture did not produce a machine hypothesis")
	}
	samples := make([]coreDiscoveryResourceSample, 3)
	for index := range samples {
		observation := coreMachineResourceFixture(now.Add(time.Duration(index)*time.Second), index)
		eventID := fmt.Sprintf("event-%06d", index+1)
		samples[index] = summarizeCoreDiscoveryResourceSample(observation, eventID)
		if index > 0 {
			zero := 0.0
			pageIn := float64(index * 20)
			pageOut := float64(index * 5)
			samples[index].SwapOutRate = &zero
			samples[index].PageOutRate = &pageOut
			samples[index].SwapInRate = &zero
			samples[index].PageInRate = &pageIn
		}
	}
	result := coreDiscoveryExperimentResult{
		Domain: "machine_resource", Status: "passed", ExperimentID: plan.Experiment.ID,
		ConditionFingerprint: plan.Experiment.ConditionFingerprint,
		MachineSamples:       samples, Class: coreEvidenceReal,
	}
	result.HypothesisOutcomes, result.ObservedOutcome, result.Unknowns =
		coreDiscoveryMachineOutcomes(plan.Experiment, samples)
	activeID, retainedID, footprintID, compressionID :=
		plan.Experiment.HypothesisIDs[0], plan.Experiment.HypothesisIDs[1],
		plan.Experiment.HypothesisIDs[2], plan.Experiment.HypothesisIDs[3]
	if result.HypothesisOutcomes[activeID] != "not_supported_no_swapouts_observed" ||
		result.HypothesisOutcomes[retainedID] != "supported_as_temporal_description" ||
		result.HypothesisOutcomes[footprintID] != "not_supported_below_1_percent_measurement_criterion" ||
		result.HypothesisOutcomes[compressionID] != "supported_as_material_coobserved_state_not_causality" {
		t.Fatalf("measured intervals did not update the competing hypotheses: %+v", result.HypothesisOutcomes)
	}
	if !strings.Contains(result.ObservedOutcome, "swap-out rates were 0.000 → 0.000 pages/s") ||
		!strings.Contains(result.ObservedOutcome, "page-out rates were 5.000 → 10.000 pages/s") ||
		!strings.Contains(result.ObservedOutcome, "compressed memory was 8589934592 bytes (33.33% of physical memory)") ||
		!strings.Contains(result.ObservedOutcome, "CPU idle was 84.90 → 84.90 → 84.90%") {
		t.Fatalf("result omitted exact measured intervals or confused page-outs with swap-outs: %s", result.ObservedOutcome)
	}
	evaluation := evaluateCoreDiscovery(plan.Experiment, result, "event-000010")
	if evaluation.Status != "supported" ||
		!strings.Contains(evaluation.Interpretation, "do not explain why pressure is present") ||
		!strings.Contains(evaluation.Interpretation, "Compressed memory was a material co-observed state") ||
		!strings.Contains(evaluation.NextInvestigation, "cause remains unidentifiable") ||
		evaluation.UpdatedHypothesisConfidences[activeID] >= 0.5 ||
		evaluation.UpdatedHypothesisConfidences[retainedID] <= 0.5 {
		t.Fatalf("evaluation overstated or failed to learn from the measurement: %+v", evaluation)
	}
}

func TestCoreMachineDiscoveryMissingPagingTelemetryRemainsUnknown(t *testing.T) {
	now := time.Now().UTC()
	plan := buildCoreMachineResourcePlan(
		t.TempDir(), coreMachineResourceFixture(now, 0), "event-000001", nil, now,
	)
	if plan == nil {
		t.Fatal("test fixture did not produce a machine hypothesis")
	}
	samples := make([]coreDiscoveryResourceSample, coreDiscoveryResourceSamples)
	for index := range samples {
		samples[index] = summarizeCoreDiscoveryResourceSample(
			coreMachineResourceFixture(now.Add(time.Duration(index)*time.Second), index),
			fmt.Sprintf("event-%06d", index+1),
		)
		samples[index].SwapOutRate = nil
		samples[index].PageOutRate = nil
		samples[index].PageInRate = nil
		samples[index].SwapInRate = nil
	}
	outcomes, observed, unknowns := coreDiscoveryMachineOutcomes(plan.Experiment, samples)
	activeID := plan.Experiment.HypothesisIDs[0]
	if outcomes[activeID] != "inconclusive" ||
		!strings.Contains(observed, "swap-out rates were unknown → unknown pages/s") ||
		!strings.Contains(observed, "interval counters were unavailable") ||
		len(unknowns) == 0 {
		t.Fatalf("missing telemetry was converted into a conclusion: outcomes=%+v observed=%q unknowns=%+v",
			outcomes, observed, unknowns)
	}
}

func TestCoreMachineDiscoveryCyclePersistsRealDecisionAndResumesWithoutRepeating(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(t.TempDir(), "machine-discovery.jsonl")
	observations := 0
	observer := func(context.Context, bool) (coreObservation, error) {
		index := observations
		observations++
		return coreMachineResourceFixture(time.Now().UTC(), index), nil
	}
	output, err := runCoreDiscoveryCycleContextWithObserver(
		context.Background(), root, store, false, false, observer,
	)
	if err != nil {
		t.Fatalf("run machine-resource discovery: %v", err)
	}
	if observations != coreDiscoveryResourceSamples ||
		output.Experiment == nil || output.Experiment.Domain != "machine_resource" ||
		output.Result == nil || output.Result.Status != "passed" ||
		output.Result.Class != coreEvidenceTest ||
		output.Evaluation == nil || output.Discovery == nil ||
		output.Discovery.Class != coreEvidenceTest ||
		output.MachineModelEventID == "" || output.DecisionEventID == "" {
		t.Fatalf("bounded discovery cycle did not complete as TEST evidence with provenance: calls=%d output=%+v", observations, output)
	}
	if output.Discovery == nil {
		t.Fatal("machine discovery result was not persisted")
	}
	evidenceIDs := make(map[string]struct{}, len(output.Discovery.EvidenceIDs))
	for _, evidenceID := range output.Discovery.EvidenceIDs {
		if _, exists := evidenceIDs[evidenceID]; exists {
			t.Fatalf("discovery provenance repeated evidence event %q: %+v", evidenceID, output.Discovery.EvidenceIDs)
		}
		evidenceIDs[evidenceID] = struct{}{}
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatalf("verify discovery ledger: %v", err)
	}
	for _, eventType := range []string{
		"machine_observation", "machine_model", "resource_assessment",
		"discovery_hypotheses", "discovery_experiment_proposed", "discovery_decision",
		"autonomy_decision", "discovery_experiment_started", "discovery_experiment_result",
		"discovery_evaluation", "discovery", "discovery_action",
	} {
		found := false
		for _, event := range events {
			if event.EventType == eventType {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("ledger omitted discovery cycle event %q", eventType)
		}
	}
	firstResultCount := countDiscoveryMachineResults(events)
	if firstResultCount != 1 {
		t.Fatalf("machine experiment result count = %d, want one", firstResultCount)
	}

	secondCalls := 0
	restartedObserver := func(context.Context, bool) (coreObservation, error) {
		secondCalls++
		return coreMachineResourceFixture(time.Now().UTC(), 0), nil
	}
	restarted, err := runCoreDiscoveryCycleContextWithObserver(
		context.Background(), root, store, false, true, restartedObserver,
	)
	if err != nil {
		t.Fatalf("resume discovery after restart: %v", err)
	}
	events, err = readCoreLedger(store)
	if err != nil {
		t.Fatalf("verify resumed ledger: %v", err)
	}
	if secondCalls != 1 || countDiscoveryMachineResults(events) != firstResultCount ||
		restarted.Experiment != nil || len(events) == 0 {
		t.Fatalf("restart repeated an uninformative resource experiment: calls=%d output=%+v results=%d",
			secondCalls, restarted, countDiscoveryMachineResults(events))
	}
	foundRecovery := false
	for _, event := range events {
		if event.EventType == "restart_recovery" {
			foundRecovery = true
		}
	}
	if !foundRecovery {
		t.Fatal("restart did not record recovery of prior discovery knowledge")
	}
}

func TestCoreMachineDiscoveryCancellationIsBoundedAndRecordedAsFailure(t *testing.T) {
	now := time.Now().UTC()
	plan := buildCoreMachineResourcePlan(
		t.TempDir(), coreMachineResourceFixture(now, 0), "event-000001", nil, now,
	)
	if plan == nil {
		t.Fatal("test fixture did not produce a resource observation experiment")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	observer := func(context.Context, bool) (coreObservation, error) {
		calls++
		return coreMachineResourceFixture(time.Now().UTC(), calls), nil
	}
	result, _, err := runCoreMachineResourceExperiment(
		ctx, filepath.Join(t.TempDir(), "ledger.jsonl"), observer,
		coreMachineResourceFixture(now, 0), "event-000001", plan.Experiment,
	)
	if err == nil || calls != 0 || result.Status != "failed" ||
		result.FailureClass != "cancelled" || len(result.MachineSamples) != 1 {
		t.Fatalf("cancelled observation did not stop safely with a partial record: err=%v calls=%d result=%+v", err, calls, result)
	}
	evaluation := evaluateCoreDiscovery(plan.Experiment, result, "event-000002")
	if evaluation.Status != "failed" ||
		!strings.Contains(evaluation.Interpretation, "partial samples and failure are retained") ||
		!strings.Contains(evaluation.NextInvestigation, "Wait for a changed host condition") {
		t.Fatalf("failed observation did not update learning/stopping state: %+v", evaluation)
	}
}

func coreMachineResourceFixture(observedAt time.Time, index int) coreObservation {
	physicalMemory := float64(24 << 30)
	swapUsed := float64(3_370_000_000)
	available := float64(5_700_000_000)
	pressure := 2.0
	compressed := float64(8 << 30)
	pageins := float64(1000 + index*100)
	pageouts := 100.0
	swapouts := 200.0
	return coreObservation{
		ObservedAt: observedAt, ResourceCountersAt: observedAt, NetworkCountersAt: observedAt,
		EvidenceClass: coreEvidenceTest, OS: "darwin", Architecture: "arm64",
		Processes: []coreProcessSample{{
			ID: "core-self", ManagementScope: "core_self", OwnerScope: "same_user",
			PhysicalFootprintBytes: 16 << 20, PhysicalFootprintStatus: "available",
		}},
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: pressure, Unit: "level", Status: "available", Confidence: 0.95},
			{Name: "physical_memory_bytes", Value: physicalMemory, Unit: "bytes", Status: "available", Confidence: 1},
			{Name: "memory_available_bytes", Value: available, Unit: "bytes", Status: "available", Confidence: 0.95},
			{Name: "memory_used_bytes", Value: physicalMemory - available, Unit: "bytes", Status: "available", Confidence: 0.8},
			{Name: "memory_compressed_stored_bytes", Value: compressed * 1.5, Unit: "bytes", Status: "available", Confidence: 0.95},
			{Name: "memory_compressed_occupied_bytes", Value: compressed, Unit: "bytes", Status: "available", Confidence: 0.95},
			{Name: "swap_used_bytes", Value: swapUsed, Unit: "bytes", Status: "available", Confidence: 0.95},
			{Name: "memory_pressure_level_delta", Value: 0, Unit: "levels", Status: "available", Confidence: 0.9},
			{Name: "pageins_total", Value: pageins, Unit: "pages", Status: "available", Confidence: 0.95},
			{Name: "pageouts_total", Value: pageouts, Unit: "pages", Status: "available", Confidence: 0.95},
			{Name: "swapouts_total", Value: swapouts, Unit: "pages", Status: "available", Confidence: 0.95},
			{Name: "swapins_total", Value: 1000, Unit: "pages", Status: "available", Confidence: 0.95},
			{Name: "system_cpu_idle_percent", Value: 84.9, Unit: "percent", Status: "available", Confidence: 0.9},
			{Name: "process_inventory", Value: 1, Unit: "status", Status: "available", Confidence: 0.95},
		},
	}
}

func mustJSONForDiscoveryTest(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func countDiscoveryMachineResults(events []coreLedgerEvent) int {
	count := 0
	for _, event := range events {
		if event.EventType != "discovery_experiment_result" {
			continue
		}
		var result coreDiscoveryExperimentResult
		if json.Unmarshal(event.Payload, &result) == nil && result.Domain == "machine_resource" {
			count++
		}
	}
	return count
}

func TestCoreDiscoveryAgentRunsBoundedEvidenceDrivenCycles(t *testing.T) {
	root := t.TempDir()
	functionName := "Inspect" + randomDiscoverySuffix(t)
	sourcePath := filepath.Join(root, "testdata", "agent_fixture.go")
	if err := os.MkdirAll(filepath.Dir(sourcePath), 0o700); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`package fixture
func %s(values []int) int {
	total := 0
	for _, left := range values {
		for _, right := range values {
			if left == right { total++ }
		}
	}
	return total
}
`, functionName)
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(t.TempDir(), "agent-knowledge.jsonl")
	observe := func(context.Context, bool) (coreObservation, error) {
		return coreObservation{
			ObservedAt: time.Now().UTC(),
			OS:         "test",
			Measurements: []coreReading{
				{Name: "logical_cpus", Value: 8, Unit: "count", Status: "available"},
			},
		}, nil
	}
	if err := runCoreDiscoveryAgentWithObserver(
		context.Background(), root, ledger, time.Second, 5*time.Second, 2,
		true, io.Discard, io.Discard, observe,
	); err != nil {
		t.Fatalf("run bounded discovery agent: %v", err)
	}
	events, err := readCoreLedger(ledger)
	if err != nil {
		t.Fatalf("read bounded discovery agent ledger: %v", err)
	}
	var resultIDs []string
	var proposals []coreDiscoveryExperiment
	inventoryEvents, observationEvents, recoveryEvents := 0, 0, 0
	for _, event := range events {
		if event.EventType == "discovery_experiment_result" {
			var result coreDiscoveryExperimentResult
			if err := json.Unmarshal(event.Payload, &result); err != nil {
				t.Fatal(err)
			}
			resultIDs = append(resultIDs, result.ExperimentID)
		} else if event.EventType == "discovery_experiment_proposed" {
			var proposal coreDiscoveryExperiment
			if err := json.Unmarshal(event.Payload, &proposal); err != nil {
				t.Fatal(err)
			}
			proposals = append(proposals, proposal)
		} else if event.EventType == "repository_inventory" {
			inventoryEvents++
		} else if event.EventType == "machine_observation" {
			observationEvents++
		} else if event.EventType == "restart_recovery" {
			recoveryEvents++
		}
	}
	if len(resultIDs) != 2 || len(proposals) != 2 ||
		proposals[0].Stage != "baseline" || proposals[1].Stage != "confirmation" ||
		proposals[0].FunctionName != functionName ||
		!strings.Contains(proposals[1].Hypothesis, "observing a step-count ratio") ||
		inventoryEvents != 1 || observationEvents != 2 || recoveryEvents != 0 {
		t.Fatalf("agent cycles did not deduplicate inventory or select an evidence-driven follow-up: results=%v proposals=%+v inventory=%d observations=%d recoveries=%d",
			resultIDs, proposals, inventoryEvents, observationEvents, recoveryEvents)
	}
	last := events[len(events)-1]
	if last.EventType != "discovery_action" {
		t.Fatalf("final agent event = %s, want action record", last.EventType)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledStore := filepath.Join(t.TempDir(), "cancelled.jsonl")
	if err := runCoreDiscoveryAgent(
		cancelled, root, cancelledStore, time.Second, time.Second, 0,
		true, io.Discard, io.Discard,
	); err != nil {
		t.Fatalf("cancelled agent should stop cleanly: %v", err)
	}
	if _, err := os.Stat(cancelledStore); !os.IsNotExist(err) {
		t.Fatalf("cancelled agent started a cycle before observing cancellation: %v", err)
	}
}

func randomDiscoverySuffix(t *testing.T) string {
	t.Helper()
	buffer := make([]byte, 6)
	if _, err := rand.Read(buffer); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buffer)
}

func containsCoreCapability(capabilities []coreDiscoveredCapability, name, function string) bool {
	for _, capability := range capabilities {
		if capability.Name == name && capability.EntityName == function {
			return true
		}
	}
	return false
}

func containsCoreEntity(entities []coreKnowledgeEntity, kind, name string) bool {
	for _, entity := range entities {
		if entity.Kind == kind && entity.Name == name {
			return true
		}
	}
	return false
}

func containsCoreRelation(relations []coreKnowledgeRelation, kind string) bool {
	for _, relation := range relations {
		if relation.Kind == kind {
			return true
		}
	}
	return false
}
