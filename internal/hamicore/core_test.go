package hamicore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCoreLedgerDetectsPayloadTampering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	result := coreExperimentResult{Status: "passed", CandidateID: "one-slow-q16", Scenario: "one-slow-q16"}
	if _, err := appendCoreEvent(path, "experiment_result", hamiCoreAlgorithmVersion, result); err != nil {
		t.Fatalf("append initial event: %v", err)
	}
	if events, err := readCoreLedger(path); err != nil || len(events) != 1 {
		t.Fatalf("read valid ledger: events=%d err=%v", len(events), err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read ledger for tampering: %v", err)
	}
	tampered := strings.Replace(string(data), `"status":"passed"`, `"status":"failed"`, 1)
	if tampered == string(data) {
		t.Fatal("test payload field was not found")
	}
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatalf("write tampered ledger: %v", err)
	}
	if _, err := readCoreLedger(path); err == nil || !strings.Contains(err.Error(), "integrity hash mismatch") {
		t.Fatalf("read tampered ledger error = %v, want integrity failure", err)
	}
}

func TestCoreSelectorUsesRecoveredEvidenceToChooseMatchedCapacity(t *testing.T) {
	cold := selectCoreExperiment(nil)
	if cold.Selected == nil || cold.Selected.ID != "one-slow-q16" {
		t.Fatalf("cold selection = %+v, want q16 baseline", cold)
	}

	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	result := coreExperimentResult{
		Status: "passed", EvidenceType: "TEST", LocalOnly: true,
		CandidateID: "one-slow-q16", Scenario: "one-slow-q16",
	}
	if _, err := appendCoreEvent(path, "experiment_result", hamiCoreAlgorithmVersion, result); err != nil {
		t.Fatalf("persist q16 result: %v", err)
	}
	recovered, err := readCoreLedger(path)
	if err != nil {
		t.Fatalf("recover ledger after restart: %v", err)
	}
	warm := selectCoreExperiment(recovered)
	if warm.Selected == nil || warm.Selected.ID != "one-slow-q64" {
		t.Fatalf("restart selection = %+v, want q64 matched cell", warm)
	}
	if len(warm.EvidenceEventIDs) != 1 || warm.EvidenceEventIDs[0] != recovered[0].EventID {
		t.Fatalf("restart decision evidence = %v, want recovered q16 event %s", warm.EvidenceEventIDs, recovered[0].EventID)
	}
}

func TestCoreSelectorStopsAfterFailedAction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	result := coreExperimentResult{Status: "failed", CandidateID: "one-slow-q16", Scenario: "one-slow-q16"}
	if _, err := appendCoreEvent(path, "experiment_result", hamiCoreAlgorithmVersion, result); err != nil {
		t.Fatalf("persist failed result: %v", err)
	}
	events, err := readCoreLedger(path)
	if err != nil {
		t.Fatalf("read failed result: %v", err)
	}
	decision := selectCoreExperiment(events)
	if decision.Status != "stopped" || decision.Selected != nil {
		t.Fatalf("failed action decision = %+v, want stopped with no action", decision)
	}
}

func TestCoreAutonomyAllowsOnlyExactLocalCandidates(t *testing.T) {
	allowed := authorizeCoreExperiment(coreExperimentCandidates[0])
	if !allowed.Allowed || allowed.Level != "green" {
		t.Fatalf("allowlisted candidate decision = %+v, want green allow", allowed)
	}
	deniedCandidate := coreExperimentCandidates[0]
	deniedCandidate.ID = "outside-envelope"
	deniedCandidate.QueueCapacity = 1024
	denied := authorizeCoreExperiment(deniedCandidate)
	if denied.Allowed || denied.Level != "red" || denied.Decision != "deny" {
		t.Fatalf("outside-envelope decision = %+v, want red deny", denied)
	}
}

func TestCoreDiscoveryTransfersQ64ToEvolvedCandidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	result := coreExperimentResult{
		Status: "passed", CandidateID: "one-slow-q64", Scenario: "one-slow-q64",
		Direct:  coreArmSummary{MedianQueueDrops: 24, MedianWorstP95MS: 290},
		Sharded: coreArmSummary{MedianQueueDrops: 168, MedianWorstP95MS: 233},
	}
	if _, err := appendCoreEvent(path, "experiment_result", hamiCoreAlgorithmVersion, result); err != nil {
		t.Fatalf("append q64 evidence: %v", err)
	}
	events, err := readCoreLedger(path)
	if err != nil {
		t.Fatalf("read q64 evidence: %v", err)
	}
	question, strategy, decision := discoverCoreNextExperiment(events)
	if decision.Selected == nil || decision.Selected.ID != "evolved-q128-v22-r10ms" {
		t.Fatalf("evolved decision = %+v, want q128 fanout transfer", decision)
	}
	if question.Domain != "queue-capacity-transfer" || len(question.EvidenceIDs) != 1 {
		t.Fatalf("discovered question = %+v", question)
	}
	if strategy.Version != "hami-core-discovery/v1.1" || len(strategy.SuccessMetric) == 0 {
		t.Fatalf("learning strategy = %+v", strategy)
	}
	autonomy := authorizeEvolvedExperiment(*decision.Selected)
	if !autonomy.Allowed || autonomy.Level != "green" {
		t.Fatalf("evolved autonomy = %+v, want green", autonomy)
	}
}

func TestCoreDiscoveryRejectsUnsafeEvolvedCandidate(t *testing.T) {
	candidate := coreExperimentCandidate{
		ID: "evolved-unsafe", QueueCapacity: 4096, PublisherCount: 100,
		ViewerCount: 10000, SlowViewerCount: 100, SlowDelayMS: 10000,
		RepeatCount: 100, PacketIntervalUS: 1,
	}
	decision := authorizeEvolvedExperiment(candidate)
	if decision.Allowed || decision.Level != "red" || decision.Decision != "deny" {
		t.Fatalf("unsafe evolved candidate = %+v, want red deny", decision)
	}
}

func TestCoreCrossDomainDiscoveryFindsRealBenchmarkCapability(t *testing.T) {
	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		t.Fatalf("find repository root: %v", err)
	}
	candidate, question, scores, err := discoverCrossDomainCandidate(repoRoot, nil)
	if err != nil {
		t.Fatalf("discover benchmark: %v", err)
	}
	if !strings.HasPrefix(candidate.Name, "Benchmark") || candidate.SourceFile == "" || candidate.SourceSHA256 == "" {
		t.Fatalf("discovered candidate = %+v", candidate)
	}
	if question.Domain != candidate.Domain || len(question.Statement) == 0 || len(scores) < 2 {
		t.Fatalf("discovered question = %+v", question)
	}
}

func TestCoreDiscoveryFindsUnlistedBenchmarksAndDoesNotRetryFailures(t *testing.T) {
	root := t.TempDir()
	source := []byte("package fixture\nimport \"testing\"\nfunc BenchmarkNovelCapability(b *testing.B) {}\nfunc BenchmarkQueueSignal(b *testing.B) {}\nfunc ordinaryHelper(b *testing.B) {}\n")
	if err := os.WriteFile(filepath.Join(root, "fixture_test.go"), source, 0o600); err != nil {
		t.Fatalf("write fixture benchmarks: %v", err)
	}
	events := []coreLedgerEvent{{
		EventID: "event-000001", EventType: "benchmark_result",
		Payload: json.RawMessage(`{"status":"failed","candidate_id":"BenchmarkNovelCapability","benchmark":"BenchmarkNovelCapability"}`),
	}}
	candidates, evidenceIDs, domainCounts, err := discoverCoreBenchmarkCandidates(root, events)
	if err != nil {
		t.Fatalf("discover fixture benchmarks: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Name != "BenchmarkQueueSignal" {
		t.Fatalf("discovered candidates = %+v, want only unattempted BenchmarkQueueSignal", candidates)
	}
	if len(evidenceIDs) != 1 || evidenceIDs[0] != events[0].EventID {
		t.Fatalf("discovery evidence IDs = %v", evidenceIDs)
	}
	if domainCounts["general-benchmark"] != 1 {
		t.Fatalf("attempt count by domain = %v", domainCounts)
	}
	if domain := coreBenchmarkDomain("BenchmarkEnqueueRTPUnpooled"); domain != "queue-scheduling" {
		t.Fatalf("unpooled enqueue benchmark domain = %q, want queue-scheduling", domain)
	}
}

func TestCoreBenchmarkAuthorizationIsScopedAndExpires(t *testing.T) {
	now := time.Now().UTC()
	candidate := coreBenchmarkCandidate{
		ID: "BenchmarkFresh", Name: "BenchmarkFresh", SourceFile: "bench_test.go", SourceSHA256: "source-hash",
	}
	denied := authorizeCoreBenchmark(candidate, false, now)
	if denied.Allowed || denied.Decision != "deny" {
		t.Fatalf("missing operator authorization = %+v, want deny", denied)
	}
	deniedJSON, err := json.Marshal(denied)
	if err != nil {
		t.Fatalf("encode denied authorization: %v", err)
	}
	if strings.Contains(string(deniedJSON), "issued_at_utc") || strings.Contains(string(deniedJSON), "expires_at_utc") {
		t.Fatalf("denied authorization advertises zero timestamps: %s", deniedJSON)
	}
	granted := authorizeCoreBenchmark(candidate, true, now)
	if !granted.Allowed || granted.CandidateID != candidate.ID || granted.SourceSHA256 != candidate.SourceSHA256 {
		t.Fatalf("explicit authorization = %+v, want candidate-scoped grant", granted)
	}
	if err := validateCoreBenchmarkAuthorization(candidate, granted, now.Add(9*time.Minute)); err != nil {
		t.Fatalf("validate unexpired authorization: %v", err)
	}
	if err := validateCoreBenchmarkAuthorization(candidate, granted, *granted.ExpiresAt); err == nil {
		t.Fatal("expired authorization was accepted")
	}
	candidate.SourceSHA256 = "different-source"
	if err := validateCoreBenchmarkAuthorization(candidate, granted, now); err == nil {
		t.Fatal("authorization for a different source was accepted")
	}
}

func TestCoreBenchmarkSourceMustMatchPinnedHash(t *testing.T) {
	root := t.TempDir()
	source := []byte("package fixture\nimport \"testing\"\nfunc BenchmarkPinned(b *testing.B) {}\n")
	if err := os.WriteFile(filepath.Join(root, "bench_test.go"), source, 0o600); err != nil {
		t.Fatalf("write benchmark source: %v", err)
	}
	sum := sha256.Sum256(source)
	candidate := coreBenchmarkCandidate{
		ID: "BenchmarkPinned", Name: "BenchmarkPinned", SourceFile: "bench_test.go", SourceSHA256: hex.EncodeToString(sum[:]),
	}
	if err := validateCoreBenchmarkSource(candidate, root); err != nil {
		t.Fatalf("validate pinned source: %v", err)
	}
	source = append(source, []byte("\n// changed after discovery\n")...)
	if err := os.WriteFile(filepath.Join(root, "bench_test.go"), source, 0o600); err != nil {
		t.Fatalf("change benchmark source: %v", err)
	}
	if err := validateCoreBenchmarkSource(candidate, root); err == nil {
		t.Fatal("changed benchmark source was accepted")
	}
}

func TestCoreAgentPropagatesInvestigationFailure(t *testing.T) {
	err := runCoreAgentCommand([]string{"-mode", "benchmark", "-store", t.TempDir(), "-count", "1"})
	if err == nil || !strings.Contains(err.Error(), "agent cycle 1") {
		t.Fatalf("agent error = %v, want explicit cycle failure", err)
	}
}

func TestCoreLedgerAddsProducerAndReadsLegacyEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	if _, err := appendCoreEvent(path, "experiment_decision", "test/v1", map[string]string{"decision": "selected"}); err != nil {
		t.Fatalf("append decision event: %v", err)
	}
	events, err := readCoreLedger(path)
	if err != nil {
		t.Fatalf("read event with producer: %v", err)
	}
	if len(events) != 1 || events[0].Producer != "hami_core_decision_engine" {
		t.Fatalf("new event = %+v, want explicit producer", events)
	}
	if _, err := appendCoreEvent(path, "autonomy_decision", "test/v1", coreAutonomyDecision{
		Decision: "allow", Allowed: true, GrantedBy: "operator_cli",
	}); err != nil {
		t.Fatalf("append operator-scoped authorization: %v", err)
	}
	events, err = readCoreLedger(path)
	if err != nil {
		t.Fatalf("read operator authorization event: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("authorization ledger event count = %d, want 2", len(events))
	}
	if events[1].Producer != "operator_cli_and_hami_policy" {
		t.Fatalf("authorization event = %+v, want operator and Core attribution", events[1])
	}

	legacy := coreLedgerEvent{
		SchemaVersion: hamiCoreSchemaVersion, Sequence: 1, EventID: "event-000001",
		OccurredAt: time.Now().UTC(), EventType: "experiment_result", Payload: json.RawMessage(`{}`),
	}
	legacy.Hash, err = coreLedgerEventHash(legacy)
	if err != nil {
		t.Fatalf("hash legacy event: %v", err)
	}
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("encode legacy event: %v", err)
	}
	legacyPath := filepath.Join(t.TempDir(), "legacy.jsonl")
	if err := os.WriteFile(legacyPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatalf("write legacy event: %v", err)
	}
	if _, err := readCoreLedger(legacyPath); err != nil {
		t.Fatalf("read legacy event without producer: %v", err)
	}
}

func TestCoreBenchmarkParser(t *testing.T) {
	raw := []byte("BenchmarkCopyRTPPacketUnpooled-10 1000 123 ns/op 12000.00 MB/s 48 B/op 2 allocs/op\nBenchmarkCopyRTPPacketUnpooled-10 1000 143 ns/op 11000.00 MB/s 48 B/op 2 allocs/op\n")
	ns, bytes, allocs, err := parseCoreBenchmark(raw, "BenchmarkCopyRTPPacketUnpooled")
	if err != nil {
		t.Fatalf("parse benchmark: %v", err)
	}
	if len(ns) != 2 || coreMedianFloat(ns) != 133 || len(bytes) != 2 || len(allocs) != 2 {
		t.Fatalf("benchmark parse = ns=%v bytes=%v allocs=%v", ns, bytes, allocs)
	}
	if coreMedianFloat(bytes) != 48 || coreMedianFloat(allocs) != 2 {
		t.Fatalf("benchmark allocation parse = bytes=%v allocs=%v", bytes, allocs)
	}
	if _, _, _, err := parseCoreBenchmark([]byte("BenchmarkCopyRTPPacketUnpooled-10 1000 123 ns/op\n"), "BenchmarkCopyRTPPacketUnpooled"); err == nil {
		t.Fatal("benchmark output without allocation metrics was accepted")
	}
	splitOutput := []byte("BenchmarkMultiroomRoomStatsSnapshot-10\thami SFU egress shards: count=0\n 1810150 653.2 ns/op 2176 B/op 26 allocs/op\n")
	ns, bytes, allocs, err = parseCoreBenchmark(splitOutput, "BenchmarkMultiroomRoomStatsSnapshot")
	if err != nil {
		t.Fatalf("parse benchmark output split by concurrent diagnostic: %v", err)
	}
	if len(ns) != 1 || ns[0] != 653.2 || len(bytes) != 1 || bytes[0] != 2176 || len(allocs) != 1 || allocs[0] != 26 {
		t.Fatalf("split benchmark parse = ns=%v bytes=%v allocs=%v", ns, bytes, allocs)
	}
}

func TestCoreDiscoveryUsesFailedResultToConstructFanoutFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	for _, result := range []coreExperimentResult{
		{Status: "passed", CandidateID: "one-slow-q64", Scenario: "one-slow-q64"},
		{Status: "failed", CandidateID: "evolved-q128-v22-r10ms", Scenario: "evolved-q128-v22-r10ms"},
	} {
		if _, err := appendCoreEvent(path, "experiment_result", hamiCoreAlgorithmVersion, result); err != nil {
			t.Fatalf("append evidence: %v", err)
		}
	}
	events, err := readCoreLedger(path)
	if err != nil {
		t.Fatalf("read evidence: %v", err)
	}
	question, _, decision := discoverCoreNextExperiment(events)
	if question.ID != "q64-fanout-transfer" {
		t.Fatalf("fallback question = %+v", question)
	}
	if decision.Selected == nil || decision.Selected.ID != "evolved-q64-v22-r10ms" ||
		decision.Selected.QueueCapacity != 64 || decision.Selected.ViewerCount != 22 {
		t.Fatalf("fallback decision = %+v", decision)
	}
}

func TestCoreEvaluationRetainsPerModeMetricDeltas(t *testing.T) {
	baseline := coreExperimentResult{
		Status: "passed", CandidateID: "one-slow-q64",
		Direct:  coreArmSummary{MedianQueueDrops: 10, MedianWorstP95MS: 8, MedianHealthyP95MS: 3, MedianSlowP95MS: 8, MedianGoCPUSeconds: 1, MedianAllocatedBytes: 1000, MedianPeakGoroutines: 20},
		Sharded: coreArmSummary{MedianQueueDrops: 0, MedianWorstP95MS: 5, MedianHealthyP95MS: 2, MedianSlowP95MS: 5, MedianGoCPUSeconds: 0.8, MedianAllocatedBytes: 900, MedianPeakGoroutines: 18},
	}
	encoded, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	events := []coreLedgerEvent{{EventID: "baseline-event", EventType: "experiment_result", Payload: encoded}}
	current := coreExperimentResult{
		Status: "passed", CandidateID: "evolved-q128-v22-r10ms",
		Direct:  coreArmSummary{MedianQueueDrops: 4, MedianWorstP95MS: 11, MedianHealthyP95MS: 4, MedianSlowP95MS: 11, MedianGoCPUSeconds: 1.2, MedianAllocatedBytes: 1200, MedianPeakGoroutines: 22},
		Sharded: coreArmSummary{MedianQueueDrops: 1, MedianWorstP95MS: 6, MedianHealthyP95MS: 2.5, MedianSlowP95MS: 6, MedianGoCPUSeconds: 0.9, MedianAllocatedBytes: 950, MedianPeakGoroutines: 19},
	}
	got := evaluateEvolvedEvidence(events, current, "current-event")
	if got.Status != "measured" || got.BaselineEventID != "baseline-event" {
		t.Fatalf("evaluation status/baseline = %q/%q", got.Status, got.BaselineEventID)
	}
	if len(got.MetricDeltas) != 14 {
		t.Fatalf("metric delta count = %d, want 14", len(got.MetricDeltas))
	}
	find := func(mode, metric string) coreMetricDelta {
		t.Helper()
		for _, delta := range got.MetricDeltas {
			if delta.Mode == mode && delta.Metric == metric {
				return delta
			}
		}
		t.Fatalf("missing %s/%s delta", mode, metric)
		return coreMetricDelta{}
	}
	queue := find("direct", "median_queue_drops")
	if queue.Delta != -6 || queue.Direction != "decreased" || queue.PercentChange != -60 || !queue.PercentChangeAvailable {
		t.Fatalf("direct queue delta = %+v", queue)
	}
	tail := find("direct", "worst_viewer_p95_ms")
	if tail.Delta != 3 || tail.Direction != "increased" {
		t.Fatalf("direct tail delta = %+v", tail)
	}
	zeroBaseline := find("sharded", "median_queue_drops")
	if zeroBaseline.PercentChangeAvailable {
		t.Fatalf("zero-baseline percent change should be unavailable: %+v", zeroBaseline)
	}
	healthy := find("sharded", "healthy_viewer_p95_ms")
	if healthy.Direction != "increased" || healthy.Delta != 0.5 {
		t.Fatalf("sharded healthy p95 delta = %+v", healthy)
	}
}

func TestCoreMachineModelIncludesHumanAndApplicationRelationships(t *testing.T) {
	observation := coreObservation{OS: "darwin", Architecture: "arm64", GoVersion: "go1.27.4"}
	observationEventID := "event-000001"
	model := buildCoreMachineModel(observation, observationEventID)
	kinds := make(map[string]coreEntity)
	for _, entity := range model.Entities {
		kinds[entity.ID] = entity
	}
	for _, required := range []string{"operator-safety-policy", "hami-media", "pion-webrtc", "experiment-bounded-forwarding"} {
		if _, exists := kinds[required]; !exists {
			t.Fatalf("machine model omitted required entity %q", required)
		}
	}
	if kinds["operator-safety-policy"].Status != "preconfigured" || kinds["hami-media"].Status != "preconfigured-reference" {
		t.Fatalf("model mislabeled configured metadata as observed: %+v", kinds)
	}
	if !strings.Contains(model.Provenance, "not inferred or source-inspected") {
		t.Fatalf("model provenance does not distinguish configuration from observations: %q", model.Provenance)
	}
	foundConstraint := false
	for _, relation := range model.Relations {
		if relation.From == "operator-safety-policy" && relation.Relation == "constrain" &&
			relation.To == "experiment-bounded-forwarding" {
			foundConstraint = true
		}
	}
	if !foundConstraint {
		t.Fatal("machine model omitted the built-in operator safety policy")
	}
	capabilityID := "capability:observe-machine-resource-telemetry"
	actionID := "action:machine-observation:" + observationEventID
	if kinds[capabilityID].Kind != "capability" || kinds[actionID].Kind != "action" {
		t.Fatalf("machine observation capability/action missing from the six-primitive model: capability=%+v action=%+v", kinds[capabilityID], kinds[actionID])
	}
	foundCapabilityLink, foundActionEvidence := false, false
	for _, relation := range model.Relations {
		if relation.From == capabilityID && relation.Relation == "enables" && relation.To == actionID &&
			relation.EvidenceID == observationEventID {
			foundCapabilityLink = true
		}
		if relation.From == actionID && relation.Relation == "observes" && relation.To == "machine" &&
			relation.EvidenceID == observationEventID {
			foundActionEvidence = true
		}
	}
	if !foundCapabilityLink || !foundActionEvidence {
		t.Fatalf("machine observation action lacks capability/evidence links: capability=%v action=%v", foundCapabilityLink, foundActionEvidence)
	}
}

func TestCoreDarwinResourceParsers(t *testing.T) {
	vmStat := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free: 2.
Pages active: 3.
Pages inactive: 4.
Pages speculative: 5.
Pages wired down: 6.
Pages purgeable: 7.
File-backed pages: 8.
Anonymous pages: 9.
Pages stored in compressor: 10.
Pages occupied by compressor: 11.
Translation faults: 12.
Pageins: 13.
Pageouts: 14.
Swapins: 15.
Swapouts: 16.
`
	pageSize, counters, err := parseCoreDarwinVMStat(vmStat)
	if err != nil {
		t.Fatalf("parse vm_stat: %v", err)
	}
	if pageSize != 16384 || counters["Pages inactive"] != 4 || counters["Swapouts"] != 16 {
		t.Fatalf("page size/counters = %d, %+v", pageSize, counters)
	}

	user, system, idle, err := parseCoreTopCPUUsage("CPU usage: 8.00% user, 2.00% sys, 90.00% idle\n")
	if err != nil || user != 8 || system != 2 || idle != 90 {
		t.Fatalf("parse top CPU = (%v, %v, %v), err=%v", user, system, idle, err)
	}
	load, err := parseCoreLoadAverage("{ 1.25 2.50 3.75 }\n")
	if err != nil || load != [3]float64{1.25, 2.5, 3.75} {
		t.Fatalf("parse load average = %v, err=%v", load, err)
	}
	transfers, megabytes, err := parseCoreDarwinIOStat("disk0\nKB/t tps MB/s\n1.0 2.0 0.10\n3.0 4.0 0.20\n")
	if err != nil || transfers != 4 || megabytes != 0.2 {
		t.Fatalf("parse iostat = (%v, %v), err=%v", transfers, megabytes, err)
	}
	cpuSeconds, err := parseCoreDarwinCPUTime("1-02:03:04.05")
	if err != nil || cpuSeconds != 93784.05 {
		t.Fatalf("parse cumulative process CPU time = (%v, %v)", cpuSeconds, err)
	}
	if _, err := parseCoreDarwinCPUTime("bad"); err == nil {
		t.Fatal("invalid cumulative process CPU time was accepted")
	}
	footprint, err := parseCorePhysicalFootprint("pid: 123\nphys_footprint: 4096\n")
	if err != nil || footprint != 4096 {
		t.Fatalf("parse physical footprint = (%d, %v)", footprint, err)
	}
	if _, err := parseCorePhysicalFootprint("pid: 123\n"); err == nil {
		t.Fatal("footprint output without phys_footprint was accepted")
	}
}

func TestCoreResourceAssessmentDistinguishesSwapOccupancyFromActivity(t *testing.T) {
	now := time.Now().UTC()
	previous := coreObservation{
		OS: "darwin", ResourceCountersAt: now,
		Measurements: []coreReading{
			{Name: "swap_used_bytes", Value: float64(3 << 30), Status: "available"},
			{Name: "swap_free_bytes", Value: float64(1 << 30), Status: "available"},
			{Name: "swapins_total", Value: 45, Status: "available"},
			{Name: "swapouts_total", Value: 100, Status: "available"},
			{Name: "pageouts_total", Value: 200, Status: "available"},
		},
	}
	current := coreObservation{
		OS: "darwin", ObservedAt: now.Add(20 * time.Second), ResourceCountersAt: now.Add(20 * time.Second),
		Observer: coreObserverCost{Duration: 2 * time.Second, AllocatedBytes: 4096},
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: 1, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(9 << 30), Status: "available"},
			{Name: "swap_used_bytes", Value: float64(3 << 30), Status: "available"},
			{Name: "swap_free_bytes", Value: float64(1 << 30), Status: "available"},
			{Name: "swapouts_total", Value: 100, Status: "available"},
			{Name: "pageouts_total", Value: 203, Status: "available"},
			{Name: "pageins_total", Value: 500, Status: "available"},
			{Name: "swapins_total", Value: 50, Status: "available"},
			{Name: "page_faults_total", Value: 1000, Status: "available"},
			{Name: "system_cpu_idle_percent", Value: 85, Status: "available"},
			{Name: "storage_available_bytes", Value: float64(600 << 30), Status: "available"},
		},
	}
	addCoreResourceDeltas(&current, previous)
	assessment := assessCoreResourceObservation(current, previous, true)
	if assessment.State != "normal_pressure_high_swap_occupancy_no_swapout_observed" ||
		assessment.MemoryPressureState != "normal" ||
		assessment.SwapActivityState != "no_swapouts_during_interval" ||
		assessment.SwapInActivityState != "activity_observed" ||
		assessment.PageoutActivityState != "activity_observed" ||
		!strings.Contains(assessment.Hypothesis, "likely historical") ||
		!strings.Contains(assessment.Diagnosis, "page-in, page-out, or swap-in activity is recorded separately") {
		t.Fatalf("high historical swap assessment = %+v", assessment)
	}
	if !strings.Contains(assessment.ExistingMediaGate, "512 MiB") ||
		!strings.Contains(assessment.MediaPerformance, "existing Hami-media preflight gate") ||
		assessment.Rollback != "not_applicable_no_action" {
		t.Fatalf("assessment did not preserve the media stop rule and no-action outcome: %+v", assessment)
	}
	swapRate := coreReadingValue(current.Measurements, "swapouts_per_second")
	pageoutRate := coreReadingValue(current.Measurements, "pageouts_per_second")
	if swapRate == nil || *swapRate != 0 || pageoutRate == nil || *pageoutRate != 0.15 {
		t.Fatalf("swap/pageout rates = %v/%v, want 0/0.15", swapRate, pageoutRate)
	}

	activeCurrent := coreObservation{
		OS: "darwin", ObservedAt: now.Add(20 * time.Second), ResourceCountersAt: now.Add(20 * time.Second),
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: 1, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(9 << 30), Status: "available"},
			{Name: "swap_used_bytes", Value: float64(3 << 30), Status: "available"},
			{Name: "swap_free_bytes", Value: float64(1 << 30), Status: "available"},
			{Name: "swapouts_total", Value: 110, Status: "available"},
			{Name: "pageouts_total", Value: 203, Status: "available"},
			{Name: "pageins_total", Value: 500, Status: "available"},
			{Name: "swapins_total", Value: 50, Status: "available"},
			{Name: "page_faults_total", Value: 1000, Status: "available"},
			{Name: "system_cpu_idle_percent", Value: 85, Status: "available"},
			{Name: "storage_available_bytes", Value: float64(600 << 30), Status: "available"},
		},
	}
	addCoreResourceDeltas(&activeCurrent, previous)
	active := assessCoreResourceObservation(activeCurrent, previous, true)
	if active.State != "active_swap_out" || active.SwapActivityState != "active_swap_out" ||
		!strings.Contains(active.Hypothesis, "increased during the sample interval") {
		t.Fatalf("active swap-out assessment = %+v", active)
	}

	atSwapLimit := coreObservation{
		OS: "darwin",
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: 1, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(9 << 30), Status: "available"},
			{Name: "swap_used_bytes", Value: float64(coreResourceMaxUsedSwapBytes), Status: "available"},
			{Name: "swap_free_bytes", Value: float64(1 << 30), Status: "available"},
			{Name: "storage_available_bytes", Value: float64(600 << 30), Status: "available"},
		},
	}
	boundary := assessCoreResourceObservation(atSwapLimit, coreObservation{}, false)
	if boundary.ExistingMediaGate != "meets_observed_existing_gates" {
		t.Fatalf("exact 512 MiB boundary should retain the existing pass behavior: %+v", boundary)
	}
}

func TestCoreResourceAssessmentFlagsPressureNoSwapCPUAndDiskStops(t *testing.T) {
	now := time.Now().UTC()
	previous := coreObservation{
		OS: "darwin", ResourceCountersAt: now,
		Measurements: []coreReading{{Name: "swapouts_total", Value: 10, Status: "available"}},
	}
	current := coreObservation{
		OS: "darwin", ObservedAt: now.Add(time.Second), ResourceCountersAt: now.Add(time.Second),
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: 2, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(7 << 30), Status: "available"},
			{Name: "swap_used_bytes", Value: 0, Status: "available"},
			{Name: "swap_free_bytes", Value: 0, Status: "available"},
			{Name: "swapouts_total", Value: 10, Status: "available"},
			{Name: "system_cpu_idle_percent", Value: 0, Status: "available"},
			{Name: "storage_available_bytes", Value: float64(9 << 30), Status: "available"},
		},
	}
	addCoreResourceDeltas(&current, previous)
	assessment := assessCoreResourceObservation(current, previous, true)
	if assessment.State != "non_normal_memory_pressure" ||
		assessment.MemoryPressureState != "non_normal" ||
		assessment.ReclaimableMemoryState != "insufficient_for_existing_no_swap_gate" ||
		assessment.CPUState != "saturated" ||
		assessment.DiskState != "capacity_below_existing_10_gib_gate" {
		t.Fatalf("resource risk assessment = %+v", assessment)
	}
	for _, expected := range []string{
		"not NORMAL", "8 GiB", "10 GiB",
	} {
		if !strings.Contains(assessment.ExistingMediaGate, expected) {
			t.Errorf("existing gate %q omitted %q", assessment.ExistingMediaGate, expected)
		}
	}
}

func TestCoreResourceAssessmentUsesPressureAndPagingTrends(t *testing.T) {
	now := time.Now().UTC()
	previous := coreObservation{
		OS: "darwin", ObservedAt: now, ResourceCountersAt: now,
		Measurements: []coreReading{
			{Name: "physical_memory_bytes", Value: float64(32 << 30), Status: "available"},
			{Name: "memory_pressure_level", Value: 2, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(6 << 30), Status: "available"},
			{Name: "system_cpu_utilization", Value: 20, Status: "available"},
			{Name: "swapins_total", Value: 10, Status: "available"},
			{Name: "swapouts_total", Value: 20, Status: "available"},
			{Name: "pageins_total", Value: 30, Status: "available"},
			{Name: "pageouts_total", Value: 40, Status: "available"},
		},
	}
	current := coreObservation{
		OS: "darwin", ObservedAt: now.Add(10 * time.Second), ResourceCountersAt: now.Add(10 * time.Second),
		Measurements: []coreReading{
			{Name: "physical_memory_bytes", Value: float64(32 << 30), Status: "available"},
			{Name: "memory_pressure_level", Value: 2, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(6 << 30), Status: "available"},
			{Name: "system_cpu_utilization", Value: 35, Status: "available"},
			{Name: "swapins_total", Value: 10, Status: "available"},
			{Name: "swapouts_total", Value: 20, Status: "available"},
			{Name: "pageins_total", Value: 30, Status: "available"},
			{Name: "pageouts_total", Value: 40, Status: "available"},
		},
	}
	addCoreResourceDeltas(&current, previous)
	assessment := assessCoreResourceObservation(current, previous, true)
	if assessment.MemoryPressureTrend != "stable" ||
		assessment.CPUTrend != "increasing" ||
		assessment.PageinActivityState != "no_activity_during_interval" ||
		assessment.PageoutActivityState != "no_activity_during_interval" ||
		!strings.Contains(assessment.Diagnosis, "counters were stable") ||
		!strings.Contains(assessment.Diagnosis, "cause remains unattributed") {
		t.Fatalf("stable paging diagnosis = %+v", assessment)
	}

	active := current
	active.Measurements = append([]coreReading(nil), current.Measurements...)
	setCoreTestReading(&active, "pageins_per_second", 0.1)
	assessment = assessCoreResourceObservation(active, previous, true)
	if assessment.PageinActivityState != "activity_observed" ||
		!strings.Contains(assessment.Diagnosis, "paging activity increased") ||
		!strings.Contains(assessment.Diagnosis, "does not establish which process caused") {
		t.Fatalf("active paging diagnosis = %+v", assessment)
	}
}

func TestAppendDerivedCoreMemoryMetricsReportsResidualAndUnknowns(t *testing.T) {
	measurements := []coreReading{
		{Name: "physical_memory_bytes", Value: 16 << 30, Status: "available"},
		{Name: "memory_available_bytes", Value: 5 << 30, Status: "available"},
	}
	appendDerivedCoreMemoryMetrics(&measurements)
	used := coreReadingValue(measurements, "memory_used_bytes")
	if used == nil || *used != 11<<30 {
		t.Fatalf("derived used-memory residual = %v, want 11 GiB", used)
	}
	if reading := measurements[len(measurements)-1]; !strings.Contains(reading.Reason, "not an application-attributed working set") {
		t.Fatalf("derived memory metric omitted its limitation: %+v", reading)
	}

	measurements = []coreReading{
		{Name: "physical_memory_bytes", Value: 4 << 30, Status: "available"},
		{Name: "memory_available_bytes", Value: 5 << 30, Status: "available"},
	}
	appendDerivedCoreMemoryMetrics(&measurements)
	if used := coreReadingValue(measurements, "memory_used_bytes"); used != nil ||
		measurements[len(measurements)-1].Status != "unavailable" {
		t.Fatalf("inconsistent memory readings were accepted: %+v", measurements[len(measurements)-1])
	}
}

func TestCoreProcessInventoryUsesSnapshotAliasesAndParentRelations(t *testing.T) {
	output := strings.Join([]string{
		"1 0 501 0.0 10 0:00.00 Thu Dec 3 19:09:48 2026 /sbin/launchd",
		"2 1 501 1.5 20 0:00.25 Thu Dec 3 19:10:01 2026 /Applications/Hami Core.app/Contents/MacOS/hami-core",
		"3 2 501 2.0 30 0:01.50 Thu 26 Nov 17:34:35 2026 /Applications/Hami Media.app/Contents/MacOS/hami-media",
		"4 2 502 0.0 40 0:00.00 Thu Dec 3 19:10:03 2026 /System/Library/PrivateFrameworks/worker",
	}, "\n")
	processes, err := parseCoreDarwinProcessList(output, 501, 2)
	if err != nil {
		t.Fatalf("parse process inventory: %v", err)
	}
	if len(processes) != 4 || processes[1].Name != "hami-core" ||
		processes[1].ManagementScope != "core_self" ||
		processes[2].ParentID != processes[1].ID ||
		processes[2].ManagementScope != "current_core_descendant_unregistered" ||
		processes[3].OwnerScope != "other_user" ||
		processes[2].CPUTimeSeconds != 1.5 ||
		processes[2].startedAt.Month() != time.November || processes[2].startedAt.Day() != 26 ||
		processes[2].PhysicalFootprintStatus != "not_collected" {
		t.Fatalf("process inventory = %+v", processes)
	}
	encoded, err := json.Marshal(processes)
	if err != nil {
		t.Fatalf("marshal process inventory: %v", err)
	}
	if strings.Contains(string(encoded), `"pid"`) ||
		strings.Contains(string(encoded), `"uid"`) ||
		strings.Contains(string(encoded), "501") ||
		strings.Contains(string(encoded), "502") {
		t.Fatalf("process inventory retained raw identifiers: %s", encoded)
	}

	model := buildCoreMachineModel(coreObservation{
		OS: "darwin", Processes: processes,
	}, "observation-1")
	var foundParentRelation bool
	for _, relation := range model.Relations {
		if relation.From == processes[2].ID && relation.Relation == "child_of" &&
			relation.To == processes[1].ID && relation.EvidenceID == "observation-1" {
			foundParentRelation = true
		}
	}
	if !foundParentRelation {
		t.Fatalf("machine model omitted process ancestry: %+v", model.Relations)
	}
}

func TestRetainCoreProcessSamplesExcludesUnrelatedAndOtherUserDetails(t *testing.T) {
	retained := retainCoreProcessSamples([]coreProcessSample{
		{ID: "process-1", Name: "core", ManagementScope: "core_self", OwnerScope: "same_user"},
		{ID: "process-2", ParentID: "process-1", Name: "managed-worker", ManagementScope: "current_core_descendant_unregistered", OwnerScope: "same_user"},
		{ID: "process-3", ParentID: "process-1", Name: "other-user-child", ManagementScope: "current_core_descendant_unregistered", OwnerScope: "other_user"},
		{ID: "process-4", Name: "unrelated-app", ManagementScope: "unmanaged", OwnerScope: "same_user"},
	})
	if len(retained) != 2 || retained[0].Name != "core" || retained[1].Name != "managed-worker" {
		t.Fatalf("retained process observations = %+v", retained)
	}
	if retained[1].ID != "process-2" || retained[1].ParentID != "process-1" {
		t.Fatalf("retained process aliases/ancestry = %+v", retained)
	}
}

func TestCoreProcessCPUDeltaMatchesPIDAndStartTime(t *testing.T) {
	now := time.Now().UTC()
	previous := coreObservation{
		ResourceCountersAt: now,
		Processes: []coreProcessSample{{
			ID: "process-1", Name: "hami-media", CPUTimeSeconds: 10,
			pid: 44, startedAt: now.Add(-time.Minute),
		}},
	}
	current := coreObservation{
		ResourceCountersAt: now.Add(5 * time.Second),
		Processes: []coreProcessSample{
			{ID: "process-1", Name: "hami-media", CPUTimeSeconds: 11, pid: 44, startedAt: now.Add(-time.Minute)},
			{ID: "process-2", Name: "hami-media", CPUTimeSeconds: 2, pid: 45, startedAt: now.Add(-time.Second)},
		},
	}
	addCoreProcessDeltas(&current, previous, 5*time.Second)
	if current.Processes[0].CPUIntervalStatus != "available" ||
		current.Processes[0].CPUPercentInterval != 20 {
		t.Fatalf("matched process CPU delta = %+v", current.Processes[0])
	}
	if current.Processes[1].CPUIntervalStatus != "new_or_restarted_process" {
		t.Fatalf("new process should not inherit prior CPU: %+v", current.Processes[1])
	}
}

func TestAggregateCoreProcessFootprintExcludesUnregisteredDescendants(t *testing.T) {
	reading := aggregateCoreProcessFootprint([]coreProcessSample{
		{ManagementScope: "core_self", PhysicalFootprintStatus: "available", PhysicalFootprintBytes: 1200},
		{ManagementScope: "current_core_descendant_unregistered", PhysicalFootprintStatus: "available", PhysicalFootprintBytes: 3000},
		{ManagementScope: "unmanaged", PhysicalFootprintStatus: "available", PhysicalFootprintBytes: 9000},
	})
	if reading.Status != "available" || reading.Value != 1200 {
		t.Fatalf("Hami Core process footprint aggregate = %+v", reading)
	}
}

func TestCoreObservationDoesNotPersistInterfaceIdentifiers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	observation, err := observeCoreMachine(ctx, false)
	if err != nil {
		t.Fatalf("observe machine: %v", err)
	}
	if observation.OS == "darwin" {
		for _, name := range []string{
			"memory_pressure_level", "memory_available_bytes", "memory_free_bytes",
			"memory_inactive_bytes", "memory_wired_bytes", "memory_purgeable_bytes",
			"memory_file_backed_bytes", "memory_compressed_occupied_bytes",
			"swap_used_bytes", "swapins_total", "swapouts_total", "pageins_total",
			"pageouts_total", "system_cpu_utilization", "system_cpu_idle_percent",
			"system_load_1m", "storage_available_bytes", "disk_transfers_per_second",
			"disk_megabytes_per_second", "process_inventory",
		} {
			if coreReadingValue(observation.Measurements, name) == nil {
				t.Errorf("macOS resource observation omitted available %q", name)
			}
		}
		for _, name := range []string{"disk_io_pressure", "process_memory_footprint_bytes"} {
			var found bool
			for _, reading := range observation.Measurements {
				if reading.Name == name {
					found = true
					if reading.Status != "unavailable" || reading.Reason == "" {
						t.Errorf("%s must be explicitly unavailable with a reason: %+v", name, reading)
					}
					break
				}
			}
			if !found {
				t.Errorf("macOS observer omitted explicit unsupported metric %q", name)
			}
		}
		if observation.ResourceCountersAt.IsZero() || len(observation.Processes) == 0 {
			t.Fatalf("macOS observation omitted timestamped VM counters or process inventory: %+v", observation)
		}
		var foundCoreFootprint bool
		for _, process := range observation.Processes {
			if process.ManagementScope == "core_self" {
				foundCoreFootprint = true
				if process.PhysicalFootprintStatus != "available" || process.PhysicalFootprintBytes == 0 {
					t.Errorf("Hami Core process physical footprint = %+v", process)
				}
			}
		}
		if !foundCoreFootprint {
			t.Error("macOS observation omitted Hami Core's own process footprint")
		}
		managedFootprint := coreReadingValue(observation.Measurements, "hami_core_process_physical_footprint_bytes")
		if managedFootprint == nil || *managedFootprint <= 0 {
			t.Errorf("macOS observation omitted the Hami-owned process footprint aggregate: %+v", managedFootprint)
		}
	}

	encoded, err := json.Marshal(observation)
	if err != nil {
		t.Fatalf("encode observation: %v", err)
	}
	text := string(encoded)
	for _, forbidden := range []string{`"HardwareAddr"`, `"Addresses"`, `"MACAddress"`, `"serial-number"`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("observation contains forbidden identifier field %q", forbidden)
		}
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("enumerate interfaces for privacy assertion: %v", err)
	}
	for _, iface := range interfaces {
		for _, identifier := range []string{iface.Name, iface.HardwareAddr.String()} {
			if len(identifier) >= 6 && strings.Contains(text, identifier) {
				t.Fatalf("observation persisted interface identifier %q", identifier)
			}
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			identifier := address.String()
			if len(identifier) >= 6 && strings.Contains(text, identifier) {
				t.Fatalf("observation persisted interface address %q", identifier)
			}
		}
	}
}

func TestCoreObserveSFUReadsOnlyAuthenticatedLoopbackStats(t *testing.T) {
	const adminKey = "hami-core-observer-admin-key-at-least-32-bytes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+adminKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"active_rooms":2,"publishers":3,"subscribers":6,"tracks":4,"subscriptions":6,"rtp_ingress_packets":40,"rtp_ingress_payload_bytes":4000,"rtp_forwarded_packets":35,"rtp_forwarded_payload_bytes":3500,"rtp_queue_drops":7,"rtp_queue_depth":2,"rtp_forward_write_samples":35,"rtp_forward_write_mean_ns":1500,"rtp_queue_wait_samples":35,"rtp_queue_wait_mean_ns":2500,"process_cpu_seconds":12.5,"process_heap_alloc_bytes":65536,"process_goroutines":24,"rooms":[{"room_id":"room-a","publishers":2,"subscribers":4,"tracks":2,"subscriptions":4,"rtp_ingress_packets":30,"rtp_queue_drops":5,"rtp_queue_depth":2},{"room_id":"room-b","publishers":1,"subscribers":2,"tracks":2,"subscriptions":2,"rtp_ingress_packets":10,"rtp_queue_drops":2}]}`))
	}))
	defer server.Close()

	observation, err := observeCoreSFU(context.Background(), server.URL+"/stats", adminKey)
	if err != nil {
		t.Fatalf("observe authenticated loopback SFU: %v", err)
	}
	if observation.ActiveRooms != 2 || observation.Publishers != 3 ||
		observation.Subscribers != 6 || len(observation.Rooms) != 2 {
		t.Fatalf("SFU observation = %+v", observation)
	}
	if observation.RTPIngressPackets != 40 || observation.RTPForwardedPackets != 35 ||
		observation.RTPQueueDrops != 7 || observation.RTPQueueDepth != 2 ||
		observation.ProcessHeapAlloc != 65536 || observation.ProcessGoroutines != 24 ||
		observation.Rooms[0].RTPQueueDrops != 5 || observation.Rooms[1].RTPQueueDrops != 2 {
		t.Fatalf("SFU forwarding/resource observation = %+v", observation)
	}
	if observation.ObservedAt.IsZero() || observation.Endpoint != server.URL+"/stats" {
		t.Fatalf("SFU observation omitted capture provenance: %+v", observation)
	}
	if producer := coreEventProducer("sfu_observation", observation); producer != "hami_core_sfu_observer" {
		t.Fatalf("SFU observation producer = %q", producer)
	}

	for _, endpoint := range []string{
		"https://127.0.0.1/stats",
		"http://example.com/stats",
		"http://127.0.0.1/stats?token=secret",
		"http://127.0.0.1/rooms",
	} {
		if _, err := observeCoreSFU(context.Background(), endpoint, adminKey); err == nil {
			t.Errorf("accepted unsafe stats endpoint %q", endpoint)
		}
	}
}

func TestCoreObserveSFUPreservesProcessCPUReadError(t *testing.T) {
	const adminKey = "hami-core-observer-admin-key-at-least-32-bytes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+adminKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"process_cpu_error":"getrusage unavailable"}`))
	}))
	defer server.Close()

	observation, err := observeCoreSFU(context.Background(), server.URL+"/stats", adminKey)
	if err != nil {
		t.Fatalf("observe SFU with unavailable process CPU metric: %v", err)
	}
	if observation.ProcessCPUError != "getrusage unavailable" {
		t.Fatalf("process CPU error = %q, want it preserved", observation.ProcessCPUError)
	}
}

func TestCoreInvestigationUsesLiveSFUAndPriorBenchmarkEvidence(t *testing.T) {
	root := t.TempDir()
	source := []byte(`package main
import "testing"
func BenchmarkMultiroomRoomRuntimeLifecycle(b *testing.B) {}
func BenchmarkMultiroomRoomStatsSnapshot(b *testing.B) {}
`)
	if err := os.WriteFile(filepath.Join(root, "bench_test.go"), source, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "knowledge.jsonl")
	observation := coreSFUObservation{
		ActiveRooms: 2, Publishers: 3, Subscribers: 6, Tracks: 4, Subscriptions: 6,
		RTPForwardedPackets: 35, RTPQueueDrops: 7, RTPQueueDepth: 2,
	}
	observationEvent, err := appendCoreEvent(path, "sfu_observation", "test/v1", observation)
	if err != nil {
		t.Fatalf("append SFU observation: %v", err)
	}
	events, err := readCoreLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	candidate, question, _, err := discoverCrossDomainCandidate(root, events)
	if err != nil {
		t.Fatalf("discover from live SFU observation: %v", err)
	}
	if candidate.Name != "BenchmarkMultiroomRoomStatsSnapshot" ||
		!strings.Contains(question.Statement, "2 rooms") ||
		!strings.Contains(question.Statement, "7 RTP queue drops") ||
		!strings.Contains(question.Statement, "35 forwarded packets") ||
		!containsString(candidate.SourceEvidenceIDs, observationEvent.EventID) {
		t.Fatalf("first SFU-driven candidate=%+v question=%+v", candidate, question)
	}

	previous := coreBenchmarkResult{
		Status: "passed", CandidateID: candidate.ID, Benchmark: candidate.Name,
		Domain: candidate.Domain, NSPerOp: 12000, BytesPerOp: 96, AllocationsPerOp: 2,
	}
	resultEvent, err := appendCoreEvent(path, "benchmark_result", "test/v1", previous)
	if err != nil {
		t.Fatalf("append benchmark result: %v", err)
	}
	events, err = readCoreLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	next, nextQuestion, _, err := discoverCrossDomainCandidate(root, events)
	if err != nil {
		t.Fatalf("discover follow-up from prior result: %v", err)
	}
	if next.Name != "BenchmarkMultiroomRoomRuntimeLifecycle" ||
		!strings.Contains(nextQuestion.Statement, "12000 ns/op") ||
		!containsString(next.SourceEvidenceIDs, resultEvent.EventID) {
		t.Fatalf("follow-up candidate=%+v question=%+v", next, nextQuestion)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestCoreMatrixParserRejectsTrailingJSON(t *testing.T) {
	if _, err := parseCoreMatrix([]byte(`{} {}`)); err == nil {
		t.Fatal("parseCoreMatrix accepted a second JSON value")
	}
}

func TestCoreSummarizeArmUsesMedianQueueAndTailMeasurements(t *testing.T) {
	trials := []coreMatrixTrial{
		{
			Forwarding: "direct", RouterQueueDrops: 4, CleanupVerified: true,
			Viewers: []coreMatrixViewer{
				{RTPForwardP95: 3 * time.Millisecond, Slow: false, RTPForwardSamples: 100},
				{RTPForwardP95: 8 * time.Millisecond, Slow: true, RTPForwardSamples: 100},
			},
		},
	}
	summary, err := summarizeCoreArm(trials, "direct", 1)
	if err != nil {
		t.Fatalf("summarize direct arm: %v", err)
	}
	if summary.MedianQueueDrops != 4 || summary.MedianHealthyP95MS != 3 || summary.MedianSlowP95MS != 8 ||
		summary.MedianWorstP95MS != 8 || summary.TotalForwardSamples != 200 {
		t.Fatalf("unexpected arm summary: %+v", summary)
	}
}

func TestCoreNetworkDeltaUsesCounterSampleTimes(t *testing.T) {
	previous := coreObservation{
		NetworkCountersAt: time.Unix(100, 0),
		Measurements: []coreReading{
			{Name: "network_receive_bytes", Value: 1000, Status: "available"},
			{Name: "network_transmit_bytes", Value: 500, Status: "available"},
		},
	}
	current := coreObservation{
		ObservedAt:        time.Unix(100, int64(2*time.Second)),
		NetworkCountersAt: time.Unix(100, int64(500*time.Millisecond)),
		Measurements: []coreReading{
			{Name: "network_receive_bytes", Value: 2500, Status: "available"},
			{Name: "network_transmit_bytes", Value: 1000, Status: "available"},
		},
	}
	addCoreNetworkDelta(&current, previous)
	if got := coreReadingValue(current.Measurements, "network_receive_bytes_per_second"); got == nil || *got != 3000 {
		t.Fatalf("receive rate = %v, want 3000 bytes/s from counter sample timestamps", got)
	}
	if got := coreReadingValue(current.Measurements, "network_transmit_bytes_per_second"); got == nil || *got != 1000 {
		t.Fatalf("transmit rate = %v, want 1000 bytes/s from counter sample timestamps", got)
	}
}
