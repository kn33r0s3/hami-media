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

	proposal, err := runCoreDiscoveryCycle(root, ledger, false)
	if err != nil {
		t.Fatalf("read-only discovery cycle: %v", err)
	}
	if proposal.Experiment == nil || proposal.Experiment.FunctionName != functionName {
		t.Fatalf("selected unfamiliar function = %+v, want %s", proposal.Experiment, functionName)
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

	baseline, err := runCoreDiscoveryCycle(root, ledger, true)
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

	confirmation, err := runCoreDiscoveryCycle(root, ledger, true)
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
	foundInventory, foundGraphChunk, foundHypotheses, foundProposal, foundResult, foundEvaluation, foundDiscovery, foundAction := false, false, false, false, false, false, false, false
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
	if !foundInventory || !foundGraphChunk || !foundHypotheses || !foundProposal || !foundResult ||
		!foundEvaluation || !foundDiscovery || !foundAction {
		t.Fatalf("ledger lacks knowledge representation event types: inventory=%t hypotheses=%t proposal=%t result=%t evaluation=%t discovery=%t action=%t",
			foundInventory, foundHypotheses, foundProposal, foundResult, foundEvaluation, foundDiscovery, foundAction)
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
	output, err := runCoreDiscoveryCycle(root, filepath.Join(t.TempDir(), "knowledge.jsonl"), true)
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
	if err := runCoreDiscoveryAgent(
		context.Background(), root, ledger, time.Second, 5*time.Second, 2,
		true, io.Discard, io.Discard,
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
