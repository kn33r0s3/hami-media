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
	model := buildCoreMachineModel(observation, "event-000001")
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
}

func TestCoreObservationDoesNotPersistInterfaceIdentifiers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	observation, err := observeCoreMachine(ctx, false)
	if err != nil {
		t.Fatalf("observe machine: %v", err)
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
