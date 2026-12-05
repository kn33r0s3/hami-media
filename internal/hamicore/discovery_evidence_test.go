package hamicore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCoreMeasuredBenchmarkEvidenceValidatesAndIngestsIdempotently(t *testing.T) {
	root := t.TempDir()
	artifactPath, artifact := writeCoreMeasuredBenchmarkFixture(t, root)
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	legacy, err := appendCoreEvent(store, "legacy_knowledge", "test/v1", map[string]string{
		"claim": "pre-existing ledger data",
	})
	if err != nil {
		t.Fatal(err)
	}

	event, duplicate, err := ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath)
	if err != nil {
		t.Fatalf("ingest valid artifact: %v", err)
	}
	if duplicate || event.EventType != "benchmark_evidence_ingested" {
		t.Fatalf("first ingest = event %+v, duplicate=%v", event, duplicate)
	}
	var record coreMeasuredBenchmarkEvidence
	if err := json.Unmarshal(event.Payload, &record); err != nil {
		t.Fatal(err)
	}
	if record.Artifact.ExperimentID != artifact.ExperimentID ||
		record.Artifact.EvidenceClass != coreEvidenceTest ||
		record.Evidence.Class != coreEvidenceTest ||
		record.Operation.Class != coreEvidenceTest ||
		record.ArtifactSHA256 == "" || record.IntegritySHA256 == "" ||
		record.IntegritySHA256 != record.Artifact.IntegritySHA256 {
		t.Fatalf("ingested evidence lost identity, integrity, or TEST classification: %+v", record)
	}
	if record.Claims.Status != "insufficient_evidence" ||
		record.Claims.GlobalMinimumStatus != "not_claimable" {
		t.Fatalf("legacy evidence made unsupported claims: %+v", record.Claims)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatalf("verify ledger after ingestion: %v", err)
	}
	if len(events) != 2 || events[0].EventID != legacy.EventID || events[0].Hash != legacy.Hash {
		t.Fatalf("ingestion changed prior ledger entries: %+v", events)
	}
	if events[1].EventID != event.EventID {
		t.Fatalf("evidence event was not retrievable from the ledger: %+v", events[1])
	}

	repeated, duplicate, err := ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath)
	if err != nil {
		t.Fatalf("repeat valid ingestion: %v", err)
	}
	if !duplicate || repeated.EventID != event.EventID {
		t.Fatalf("repeat ingest = event %+v, duplicate=%v; want same event", repeated, duplicate)
	}
	events, err = readCoreLedger(store)
	if err != nil || len(events) != 2 {
		t.Fatalf("duplicate ingestion changed ledger: events=%d err=%v", len(events), err)
	}
}

func TestCoreMeasuredBenchmarkClaimLevelsRequireDeclaredEvidence(t *testing.T) {
	_, artifact := writeCoreMeasuredBenchmarkFixture(t, t.TempDir())
	artifact.EffectContract = &coreEffectContract{
		Statement:  "Preserve the operation output for every benchmark input.",
		Guarantees: []string{"byte-identical output"},
	}
	artifact.Correctness.VerifiedGuarantees = []string{"byte-identical output"}
	artifact.Boundary = &coreMeasurementBoundary{
		Included: []string{"benchmark process operation"},
		Excluded: []string{"compile time", "device energy", "network work"},
	}
	artifact.Methods = map[string]string{
		"ns_per_op":          "paired Go benchmark samples; median and MAD",
		"bytes_per_op":       "paired Go benchmark samples; median and MAD",
		"allocations_per_op": "paired Go benchmark samples; median and MAD",
	}
	artifact.SearchSpace = &coreDiscoverySearchSpace{
		ID:                    "declared-baseline-vs-optimized",
		DeclaredCandidateIDs:  []string{"baseline", "optimized"},
		EvaluatedCandidateIDs: []string{"optimized", "baseline"},
		Exhaustive:            true,
	}

	claims := assessCoreMeasuredBenchmarkClaims(artifact)
	if claims.Status != "assessed" ||
		claims.BestMeasuredStatus != "assessed_by_metric_within_declared_boundary" ||
		claims.ParetoStatus != "assessed_with_uncertainty_within_declared_boundary" ||
		claims.SearchSpaceStatus != "declared_search_space_exhausted" ||
		claims.GlobalMinimumStatus != "not_claimable" ||
		len(claims.Profiles) != len(artifact.Profiles) {
		t.Fatalf("complete declared comparison produced incorrect claim assessment: %+v", claims)
	}
	if got := claims.Profiles[0].ParetoEfficientCandidates; len(got) != 1 || got[0] != "optimized" {
		t.Fatalf("strictly dominated baseline was not excluded from Pareto set: %v", got)
	}
	if got := claims.Profiles[0].CostVectors["optimized"]; len(got) != 3 ||
		got[0].Dimension != "computation" || got[1].Dimension != "memory" {
		t.Fatalf("measured costs lost their declared dimensions: %+v", got)
	}

	tradeoff := artifact
	tradeoff.Profiles = append([]coreMeasuredBenchmarkProfile(nil), artifact.Profiles...)
	tradeoff.Profiles[0].Optimized = append([]coreMeasuredBenchmarkSample(nil), artifact.Profiles[0].Optimized...)
	for index := range tradeoff.Profiles[0].Optimized {
		tradeoff.Profiles[0].Optimized[index].BytesPerOp = 2048
	}
	tradeoffClaims := assessCoreMeasuredBenchmarkClaims(tradeoff)
	if got := tradeoffClaims.Profiles[0].ParetoEfficientCandidates; len(got) != 2 {
		t.Fatalf("computation/communication tradeoff was collapsed to a single winner: %v", got)
	}

	incomplete := artifact
	incomplete.SearchSpace = &coreDiscoverySearchSpace{
		ID: "partial", DeclaredCandidateIDs: []string{"baseline", "optimized", "unmeasured"},
		EvaluatedCandidateIDs: []string{"baseline", "optimized"}, Exhaustive: true,
	}
	incompleteClaims := assessCoreMeasuredBenchmarkClaims(incomplete)
	if incompleteClaims.SearchSpaceStatus != "not_exhausted" ||
		incompleteClaims.GlobalMinimumStatus != "not_claimable" {
		t.Fatalf("incomplete search was promoted to exhaustive or global: %+v", incompleteClaims)
	}

	incomplete.Correctness.VerifiedGuarantees = nil
	if got := assessCoreMeasuredBenchmarkClaims(incomplete); got.Status != "insufficient_evidence" {
		t.Fatalf("unverified effect guarantee supported claims: %+v", got)
	}

	incomplete.EffectContract = nil
	if got := assessCoreMeasuredBenchmarkClaims(incomplete); got.Status != "insufficient_evidence" ||
		got.BestMeasuredStatus != "not_assessed" {
		t.Fatalf("missing effect contract did not block claims: %+v", got)
	}
}

func TestCoreMeasuredBenchmarkEvidenceRejectsTamperedMalformedAndStaleArtifacts(t *testing.T) {
	root := t.TempDir()
	artifactPath, artifact := writeCoreMeasuredBenchmarkFixture(t, root)
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")

	raw, err := os.ReadFile(artifactPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(raw, []byte("controlled-fixture"), []byte("tampered-fixture"), 1)
	if bytes.Equal(raw, tampered) {
		t.Fatal("test fixture did not contain the tamper marker")
	}
	tamperedPath := filepath.Join(t.TempDir(), "tampered.json")
	if err := os.WriteFile(tamperedPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ingestCoreMeasuredBenchmarkEvidence(root, store, tamperedPath); err == nil ||
		!strings.Contains(err.Error(), "integrity") {
		t.Fatalf("tampered artifact error = %v, want explicit integrity rejection", err)
	}

	malformedPath := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(malformedPath, []byte(`{"schema":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ingestCoreMeasuredBenchmarkEvidence(root, store, malformedPath); err == nil {
		t.Fatal("malformed artifact was accepted")
	}

	artifact.EvidenceClass = coreEvidenceReal
	if err := writeSealedCoreMeasuredBenchmarkArtifact(artifactPath, artifact); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath); err == nil ||
		!strings.Contains(err.Error(), "classified TEST") {
		t.Fatalf("non-TEST classification error = %v", err)
	}

	artifact.EvidenceClass = coreEvidenceTest
	if err := writeSealedCoreMeasuredBenchmarkArtifact(artifactPath, artifact); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(root, filepath.FromSlash(artifact.Operation.Source))
	if err := os.WriteFile(sourcePath, []byte("package h264\n// changed source\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath); err == nil ||
		!strings.Contains(err.Error(), "stale evidence") {
		t.Fatalf("stale source error = %v, want explicit stale-evidence rejection", err)
	}
	events, err := readCoreLedger(store)
	if err != nil || len(events) != 0 {
		t.Fatalf("rejected artifacts contaminated the ledger: events=%d err=%v", len(events), err)
	}
}

func TestCoreMeasuredBenchmarkFollowupsUseGenericMeasurementsAndAllocationEvidence(t *testing.T) {
	record := syntheticCoreMeasuredBenchmarkEvidence(
		"prefix_bits", 0, 3, 10, 50,
	)
	plans, reason := coreMeasuredBenchmarkFollowups(record, "event-evidence")
	if len(plans) == 0 {
		t.Fatalf("generic evidence did not produce a follow-up: %s", reason)
	}
	plan := plans[0]
	if plan.Hypotheses[0].Class != coreEvidenceHypothesis ||
		plan.Hypotheses[0].Status != "untested" ||
		!strings.Contains(plan.Hypotheses[0].Statement, "prefix_bits") ||
		!strings.Contains(plan.Hypotheses[0].Statement, "allocations/op changed") ||
		!strings.Contains(plan.Hypotheses[0].Prediction, "five repeated trials") ||
		plan.Experiment.SafetyClass != "bounded_cpu_only_local_benchmark_requires_explicit_operator_authorization" ||
		!strings.Contains(plan.Experiment.SelectionReason, "existing discovery score") {
		t.Fatalf("generated hypothesis or experiment is not grounded and gated: hypothesis=%+v experiment=%+v",
			plan.Hypotheses[0], plan.Experiment)
	}
	if len(plan.Experiment.EvidenceIDs) < 2 || plan.Experiment.SourceSHA256 == "" ||
		len(plan.Experiment.MeasurementCriteria) == 0 || len(plan.Experiment.ResourceBudget) == 0 {
		t.Fatalf("follow-up omitted evidence, source, measurement, or resource provenance: %+v", plan.Experiment)
	}

	decreasing := syntheticCoreMeasuredBenchmarkEvidence("payload_bytes", 0, 64, 50, 10)
	reversedPlans, reason := coreMeasuredBenchmarkFollowups(decreasing, "event-other-evidence")
	if len(reversedPlans) == 0 ||
		!strings.Contains(reversedPlans[0].Hypotheses[0].Statement, "decreased") ||
		!strings.Contains(reversedPlans[0].Experiment.Hypothesis, "payload_bytes") {
		t.Fatalf("different metric pattern did not produce its own hypothesis: plans=%+v reason=%s",
			reversedPlans, reason)
	}
}

func TestCoreMeasuredBenchmarkDiscoveryMarksChangedSourcesStale(t *testing.T) {
	root := t.TempDir()
	artifactPath, artifact := writeCoreMeasuredBenchmarkFixture(t, root)
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	if _, _, err := ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath); err != nil {
		t.Fatalf("ingest valid source-pinned evidence: %v", err)
	}
	sourcePath := filepath.Join(root, filepath.FromSlash(artifact.Operation.Source))
	if err := os.WriteFile(sourcePath, []byte("package hamicore\nfunc parse() bool { return false }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	plans, statuses, err := buildCoreMeasuredBenchmarkPlans(root, events)
	if err != nil {
		t.Fatalf("recheck source-pinned evidence: %v", err)
	}
	if len(plans) != 0 || len(statuses) != 1 || statuses[0].Status != "stale_evidence" ||
		!strings.Contains(statuses[0].Reason, "source hash changed") {
		t.Fatalf("changed source did not invalidate the evidence plan: plans=%+v statuses=%+v", plans, statuses)
	}
}

func TestCoreEvidenceFollowupSelectionPreservesPriorOutcomesAndBlocks(t *testing.T) {
	experiment := coreDiscoveryExperiment{
		Domain: "benchmark_evidence_followup", ID: "followup-id",
		ConditionFingerprint: "condition", SourceSHA256: "source-hash",
	}
	for _, test := range []struct {
		resultStatus string
		wantStatus   string
	}{
		{resultStatus: "passed", wantStatus: "completed"},
		{resultStatus: "failed", wantStatus: "failed"},
		{resultStatus: "inconclusive", wantStatus: "inconclusive"},
	} {
		payload, err := json.Marshal(coreDiscoveryExperimentResult{
			Domain: experiment.Domain, ExperimentID: experiment.ID, Status: test.resultStatus,
		})
		if err != nil {
			t.Fatal(err)
		}
		status := coreEvidenceFollowupPriorStatus([]coreLedgerEvent{{
			EventType: "discovery_experiment_result", EventID: "result-event", Payload: payload,
		}}, experiment)
		if status == nil || status.Status != test.wantStatus || status.RelatedEventID != "result-event" {
			t.Errorf("prior %q result status = %+v, want %q", test.resultStatus, status, test.wantStatus)
		}
	}

	proposalPayload, err := json.Marshal(experiment)
	if err != nil {
		t.Fatal(err)
	}
	pending := coreEvidenceFollowupPriorStatus([]coreLedgerEvent{{
		EventType: "discovery_experiment_proposed", EventID: "proposal-event", Payload: proposalPayload,
	}}, experiment)
	if pending == nil || pending.Status != "pending" {
		t.Fatalf("equivalent prior proposal status = %+v, want pending", pending)
	}

	for _, test := range []struct {
		actionStatus string
		wantStatus   string
	}{
		{actionStatus: "blocked_resource", wantStatus: "blocked_resource"},
		{actionStatus: "blocked_authorization", wantStatus: "needs_authorization"},
		{actionStatus: "blocked_resource_and_authorization", wantStatus: "blocked_resource_and_authorization"},
	} {
		payload, err := json.Marshal(coreDiscoveryAction{
			ExperimentID: experiment.ID, Status: test.actionStatus,
		})
		if err != nil {
			t.Fatal(err)
		}
		status := coreEvidenceFollowupPriorStatus([]coreLedgerEvent{{
			EventType: "discovery_action", EventID: "action-event", Payload: payload,
		}}, experiment)
		if status == nil || status.Status != test.wantStatus {
			t.Errorf("prior %q action status = %+v, want %q", test.actionStatus, status, test.wantStatus)
		}
	}
}

func TestCoreEvidenceFollowupDeduplicationRequiresEquivalentConfiguration(t *testing.T) {
	record := syntheticCoreMeasuredBenchmarkEvidence("prefix_bits", 0, 3, 10, 50)
	candidates, reason := coreMeasuredBenchmarkFollowups(record, "evidence-event")
	if len(candidates) == 0 {
		t.Fatalf("failed to create candidate fixture: %s", reason)
	}
	candidate := candidates[0].Experiment
	changed := candidate
	changed.ID = "different-config-id"
	changed.ConditionFingerprint = "different-condition"
	payload, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	prior := corePriorEvidenceFollowupForArtifact([]coreLedgerEvent{{
		EventType: "discovery_experiment_proposed", EventID: "different-proposal",
		Payload: payload,
	}}, "evidence-event", candidates)
	if prior != nil {
		t.Fatalf("materially changed follow-up configuration was mistaken for a prior attempt: %+v", prior)
	}

	payload, err = json.Marshal(candidate)
	if err != nil {
		t.Fatal(err)
	}
	prior = corePriorEvidenceFollowupForArtifact([]coreLedgerEvent{{
		EventType: "discovery_experiment_proposed", EventID: "equivalent-proposal",
		Payload: payload,
	}}, "evidence-event", candidates)
	if prior == nil || prior.Status != "pending" {
		t.Fatalf("equivalent prior configuration was not suppressed: %+v", prior)
	}
}

func TestCoreMeasuredBenchmarkDiscoveryPersistsHypothesisAndGatedOutcome(t *testing.T) {
	root := t.TempDir()
	artifactPath, _ := writeCoreMeasuredBenchmarkFixture(t, root)
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	if _, duplicate, err := ingestCoreMeasuredBenchmarkEvidence(root, store, artifactPath); err != nil || duplicate {
		t.Fatalf("initial evidence ingestion failed: duplicate=%v err=%v", duplicate, err)
	}
	observer := func(context.Context, bool) (coreObservation, error) {
		return coreMachineResourceFixture(time.Now().UTC(), 0), nil
	}
	output, err := runCoreDiscoveryCycleContextWithEvidenceObserver(
		context.Background(), root, store, false, observer,
	)
	if err != nil {
		t.Fatalf("run evidence-focused Core cycle: %v", err)
	}
	if output.Experiment == nil || output.Experiment.Domain != "benchmark_evidence_followup" ||
		len(output.Hypotheses) == 0 || output.Hypotheses[0].Class != coreEvidenceHypothesis ||
		output.DecisionEventID == "" || output.Authorization == nil || output.Authorization.Allowed ||
		output.AuthorizationEventID == "" || output.FollowupStatus != "blocked_resource_and_authorization" {
		t.Fatalf("Core did not complete and gate the evidence decision path: %+v", output)
	}
	if !strings.Contains(output.Authorization.Reason, "512 MiB") ||
		!strings.Contains(output.Hypotheses[0].Statement, "allocations/op changed") {
		t.Fatalf("Core omitted the measured trade-off or precise resource block: %+v", output)
	}

	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatalf("verify learning-loop ledger: %v", err)
	}
	for _, eventType := range []string{
		"benchmark_evidence_ingested", "machine_observation", "resource_assessment",
		"machine_model", "discovery_hypotheses", "discovery_experiment_proposed",
		"discovery_decision", "autonomy_decision", "discovery_action",
	} {
		if !containsCoreLedgerEvent(events, eventType) {
			t.Errorf("ledger omitted integrated learning-loop event %q", eventType)
		}
	}
	if containsCoreLedgerEvent(events, "discovery_experiment_started") ||
		containsCoreLedgerEvent(events, "discovery_experiment_result") {
		t.Fatal("blocked follow-up was reported as started or completed")
	}
	proposals, actions := countCoreLedgerEventType(events, "discovery_experiment_proposed"),
		countCoreLedgerEventType(events, "discovery_action")
	second, err := runCoreDiscoveryCycleContextWithEvidenceObserver(
		context.Background(), root, store, false, observer,
	)
	if err != nil {
		t.Fatalf("repeat evidence-focused observation: %v", err)
	}
	events, err = readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	if second.Experiment != nil || second.FollowupStatus != "blocked_resource_and_authorization" ||
		countCoreLedgerEventType(events, "discovery_experiment_proposed") != proposals ||
		countCoreLedgerEventType(events, "discovery_action") != actions {
		t.Fatalf("repeated observation did not suppress the blocked experiment: output=%+v events=%d",
			second, len(events))
	}
}

func TestCoreMeasuredBenchmarkResourceGateRequiresObservedSafeConditions(t *testing.T) {
	base := coreObservation{
		ResourceAssessment: &coreResourceAssessment{
			MemoryPressureState: "normal", CPUState: "available", ExistingMediaGate: "allowed",
		},
		Measurements: []coreReading{{
			Name: "swap_used_bytes", Value: 0, Status: "available",
		}},
	}
	if allowed, reason := coreMeasuredBenchmarkResourceGate(base); !allowed {
		t.Fatalf("known safe resource fixture blocked: %s", reason)
	}
	cases := []struct {
		name        string
		observation coreObservation
		wantReason  string
	}{
		{
			name: "missing swap telemetry", observation: coreObservation{
				ResourceAssessment: base.ResourceAssessment,
			}, wantReason: "telemetry is unavailable",
		},
		{
			name: "swap above stop rule", observation: coreObservation{
				ResourceAssessment: base.ResourceAssessment,
				Measurements: []coreReading{{
					Name: "swap_used_bytes", Value: float64(coreResourceMaxUsedSwapBytes + 1), Status: "available",
				}},
			}, wantReason: "512 MiB",
		},
		{
			name: "pressure unknown", observation: coreObservation{
				ResourceAssessment: &coreResourceAssessment{
					MemoryPressureState: "unknown", CPUState: "available", ExistingMediaGate: "allowed",
				},
				Measurements: base.Measurements,
			}, wantReason: "pressure is not confirmed NORMAL",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			allowed, reason := coreMeasuredBenchmarkResourceGate(test.observation)
			if allowed || !strings.Contains(reason, test.wantReason) {
				t.Fatalf("resource gate = allowed %v, reason %q; want block containing %q",
					allowed, reason, test.wantReason)
			}
		})
	}
}

func writeCoreMeasuredBenchmarkFixture(
	t *testing.T,
	root string,
) (string, coreMeasuredBenchmarkArtifact) {
	t.Helper()
	sourceDir := filepath.Join(root, "internal", "hamicore")
	if err := os.MkdirAll(sourceDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sourceContents := map[string][]byte{
		"internal/hamicore/h264.go":      []byte("package hamicore\nfunc parse() bool { return true }\n"),
		"internal/hamicore/h264_test.go": []byte("package hamicore\nfunc benchmark() {}\n"),
	}
	sourceHashes := make(map[string]string, len(sourceContents))
	for relative, contents := range sourceContents {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(contents)
		sourceHashes[relative] = hex.EncodeToString(digest[:])
	}
	artifact := coreMeasuredBenchmarkArtifact{
		Schema: "hami-benchmark-evidence/v2", ExperimentID: "test-input-shape-contrast",
		MeasuredAt: time.Now().UTC(), EvidenceClass: coreEvidenceTest,
		Operation: coreMeasuredBenchmarkOperation{
			Name: "syntheticMeasuredOperation", Source: "internal/hamicore/h264.go",
			Outcome:      "measure synthetic operation latency and allocation behavior",
			BaselineWork: "copy and scan the complete input", OptimizedWork: "scan only the required prefix",
		},
		SourceSHA256: sourceHashes,
		Environment: map[string]string{
			"go_version": "go1.27.4", "goos": "darwin", "goarch": "arm64",
			"cpu": "controlled-fixture", "gomaxprocs": "1",
		},
		Command: []string{
			"GOMAXPROCS=1", "go", "test", "./internal/hamicore", "-benchmem",
			"-benchtime=250ms", "-count=5",
		},
		Profiles: []coreMeasuredBenchmarkProfile{
			{
				Name: "short-prefix", InputShape: map[string]float64{"prefix_bits": 1, "input_bytes": 1200},
				Baseline: []coreMeasuredBenchmarkSample{
					{NSPerOp: 100, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 102, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 98, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 101, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 99, BytesPerOp: 1280, AllocationsPerOp: 1},
				},
				Optimized: []coreMeasuredBenchmarkSample{
					{NSPerOp: 10, AllocationsPerOp: 0}, {NSPerOp: 11, AllocationsPerOp: 0},
					{NSPerOp: 9, AllocationsPerOp: 0}, {NSPerOp: 10, AllocationsPerOp: 0},
					{NSPerOp: 10, AllocationsPerOp: 0},
				},
			},
			{
				Name: "longer-prefix", InputShape: map[string]float64{"prefix_bits": 3, "input_bytes": 1200},
				Baseline: []coreMeasuredBenchmarkSample{
					{NSPerOp: 100, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 101, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 99, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 100, BytesPerOp: 1280, AllocationsPerOp: 1},
					{NSPerOp: 100, BytesPerOp: 1280, AllocationsPerOp: 1},
				},
				Optimized: []coreMeasuredBenchmarkSample{
					{NSPerOp: 50, AllocationsPerOp: 0}, {NSPerOp: 51, AllocationsPerOp: 0},
					{NSPerOp: 49, AllocationsPerOp: 0}, {NSPerOp: 50, AllocationsPerOp: 0},
					{NSPerOp: 50, AllocationsPerOp: 0},
				},
			},
		},
		Correctness: coreMeasuredBenchmarkCorrectness{
			Status: "PASS", Comparison: "Both implementations returned identical outputs for every paired input.",
		},
		Limitations: []string{"Synthetic microbenchmark fixture; not a media-path measurement."},
	}
	artifactPath := filepath.Join(t.TempDir(), "evidence.json")
	if err := writeSealedCoreMeasuredBenchmarkArtifact(artifactPath, artifact); err != nil {
		t.Fatal(err)
	}
	return artifactPath, artifact
}

func writeSealedCoreMeasuredBenchmarkArtifact(
	path string,
	artifact coreMeasuredBenchmarkArtifact,
) error {
	artifact.IntegritySHA256 = ""
	raw, err := json.Marshal(artifact)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		return err
	}
	delete(document, "integrity_sha256")
	canonical, err := json.Marshal(document)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(canonical)
	artifact.IntegritySHA256 = hex.EncodeToString(digest[:])
	raw, err = json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func syntheticCoreMeasuredBenchmarkEvidence(
	dimension string,
	lowValue, highValue, lowOptimizedNS, highOptimizedNS float64,
) coreMeasuredBenchmarkEvidence {
	profile := func(name string, value, optimizedNS float64) coreMeasuredBenchmarkProfile {
		samples := func(ns float64) []coreMeasuredBenchmarkSample {
			return []coreMeasuredBenchmarkSample{
				{NSPerOp: ns - 1, BytesPerOp: 1024, AllocationsPerOp: 1},
				{NSPerOp: ns, BytesPerOp: 1024, AllocationsPerOp: 1},
				{NSPerOp: ns + 1, BytesPerOp: 1024, AllocationsPerOp: 1},
				{NSPerOp: ns, BytesPerOp: 1024, AllocationsPerOp: 1},
				{NSPerOp: ns, BytesPerOp: 1024, AllocationsPerOp: 1},
			}
		}
		optimized := samples(optimizedNS)
		for index := range optimized {
			optimized[index].BytesPerOp = 0
			optimized[index].AllocationsPerOp = 0
		}
		return coreMeasuredBenchmarkProfile{
			Name: name, InputShape: map[string]float64{dimension: value, "input_bytes": 1200},
			Baseline: samples(100), Optimized: optimized,
		}
	}
	return coreMeasuredBenchmarkEvidence{
		ExperimentID:   "synthetic-generic-evidence",
		ArtifactSHA256: strings.Repeat("a", 64),
		Evidence:       coreKnowledgeEvidence{ID: "evidence-synthetic"},
		Operation:      coreKnowledgeEntity{ID: "operation-synthetic"},
		Capability:     coreDiscoveredCapability{ID: "capability-synthetic"},
		Artifact: coreMeasuredBenchmarkArtifact{
			ExperimentID: "synthetic-generic-evidence", MeasuredAt: time.Now().UTC(),
			EvidenceClass: coreEvidenceTest,
			Operation: coreMeasuredBenchmarkOperation{
				Name: "syntheticMeasuredOperation", Source: "internal/hamicore/h264.go",
			},
			SourceSHA256: map[string]string{"internal/hamicore/h264.go": strings.Repeat("b", 64)},
			Profiles: []coreMeasuredBenchmarkProfile{
				profile("low", lowValue, lowOptimizedNS),
				profile("high", highValue, highOptimizedNS),
			},
		},
	}
}

func containsCoreLedgerEvent(events []coreLedgerEvent, eventType string) bool {
	return countCoreLedgerEventType(events, eventType) > 0
}

func countCoreLedgerEventType(events []coreLedgerEvent, eventType string) int {
	count := 0
	for _, event := range events {
		if event.EventType == eventType {
			count++
		}
	}
	return count
}
