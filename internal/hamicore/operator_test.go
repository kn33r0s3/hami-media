package hamicore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOperatorDerivesSchedulerCandidateFromObservedMachine(t *testing.T) {
	tests := []struct {
		current int
		cpus    int
		want    int
	}{
		{current: 10, cpus: 10, want: 7},
		{current: 8, cpus: 4, want: 3},
		{current: 2, cpus: 2, want: 1},
		{current: 1, cpus: 1, want: 1},
		{current: 0, cpus: 8, want: 0},
	}
	for _, test := range tests {
		if got := deriveOperatorGOMAXPROCS(test.current, test.cpus); got != test.want {
			t.Errorf("deriveOperatorGOMAXPROCS(%d, %d) = %d, want %d", test.current, test.cpus, got, test.want)
		}
	}
}

func TestOperatorAuthorizationIsExpiringAndActionScoped(t *testing.T) {
	now := time.Now().UTC()
	scope := operatorAuthorization{
		IssuedAt: now, ExpiresAt: now.Add(time.Minute),
		Scope: "loopback-only", Loopback: true, MaxServices: 1,
		Actions: []string{"start-managed-process", "stop-owned-process"},
	}
	if err := validateOperatorAuthorization(scope, now); err != nil {
		t.Fatalf("valid local scope rejected: %v", err)
	}
	expired := scope
	expired.ExpiresAt = now.Add(-time.Second)
	if err := validateOperatorAuthorization(expired, now); err == nil {
		t.Fatal("expired scope was accepted")
	}
	future := scope
	future.IssuedAt = now.Add(time.Minute)
	if err := validateOperatorAuthorization(future, now); err == nil {
		t.Fatal("future-issued scope was accepted")
	}
	unbounded := scope
	unbounded.ExpiresAt = now.Add(operatorMaxScope + time.Minute)
	if err := validateOperatorAuthorization(unbounded, now); err == nil {
		t.Fatal("overlong scope was accepted")
	}
	external := scope
	external.Actions = []string{"modify-firewall"}
	if err := validateOperatorAuthorization(external, now); err == nil {
		t.Fatal("unregistered external action was accepted")
	}
}

func TestOperatorRequiresCorrectnessAndTailLatencyBeforePromotion(t *testing.T) {
	baseline := []operatorRTPTrial{
		operatorTestTrial(2, 20*time.Millisecond),
		operatorTestTrial(2, 21*time.Millisecond),
	}
	improved := []operatorRTPTrial{
		operatorTestTrial(1.5, 18*time.Millisecond),
		operatorTestTrial(1.5, 19*time.Millisecond),
	}
	if !operatorCandidateImproves(baseline, improved) {
		t.Fatal("safe resource improvement was not accepted")
	}
	harmful := append([]operatorRTPTrial(nil), improved...)
	harmful[0].MediaP99 = int64(151 * time.Millisecond)
	if operatorCandidateImproves(baseline, harmful) {
		t.Fatal("candidate above hard latency limit was promoted")
	}
	lossy := append([]operatorRTPTrial(nil), improved...)
	lossy[0].RTPPacketsRead--
	if operatorCandidateImproves(baseline, lossy) {
		t.Fatal("candidate with packet loss was promoted")
	}
	dropped := append([]operatorRTPTrial(nil), improved...)
	dropped[0].QueueDrops = 1
	if operatorCandidateImproves(baseline, dropped) {
		t.Fatal("candidate with queue drops was promoted")
	}
}

func TestOperatorDerivesQueueLimitFromMeasuredLatencyAndCapacity(t *testing.T) {
	tests := []struct {
		name        string
		capacity    int
		observedP99 time.Duration
		limit       time.Duration
		want        int
	}{
		{name: "latency already within limit", capacity: 64, observedP99: 100 * time.Millisecond, limit: 150 * time.Millisecond, want: 0},
		{name: "derive from measured ratio", capacity: 64, observedP99: 300 * time.Millisecond, limit: 150 * time.Millisecond, want: 32},
		{name: "retain at least one slot", capacity: 64, observedP99: 20 * time.Second, limit: 150 * time.Millisecond, want: 1},
		{name: "invalid capacity", capacity: 1, observedP99: 300 * time.Millisecond, limit: 150 * time.Millisecond, want: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := deriveOperatorQueueLimit(test.capacity, int64(test.observedP99), int64(test.limit))
			if got != test.want {
				t.Fatalf("deriveOperatorQueueLimit(%d, %s, %s) = %d, want %d",
					test.capacity, test.observedP99, test.limit, got, test.want)
			}
		})
	}
}

func TestOperatorDoesNotRepeatRejectedQueueActionUnderMatchingConditions(t *testing.T) {
	source := map[string]string{"main.go": "main", "serve.go": "serve"}
	prior := &operatorDecision{
		Status: "rejected_and_rolled_back", CandidateQueueLimit: 18,
		MachineIdentity: "machine", BinarySHA256: "binary", SourceSHA256: source,
		Baseline: []operatorRTPTrial{{
			QueueCapacity: 64, SlowConsumerDelayMS: 40, MediaP99: int64(500 * time.Millisecond),
		}},
	}
	if !operatorShouldSkipRejectedQueueAction(prior, "machine", source, "binary", 18, 40, 64, int64(510*time.Millisecond)) {
		t.Fatal("matching rejected action was not suppressed")
	}
	if operatorShouldSkipRejectedQueueAction(prior, "machine", source, "binary", 18, 40, 64, int64(400*time.Millisecond)) {
		t.Fatal("materially changed latency conditions incorrectly suppressed a new evaluation")
	}
	changedSource := map[string]string{"main.go": "changed", "serve.go": "serve"}
	if operatorShouldSkipRejectedQueueAction(prior, "machine", changedSource, "binary", 18, 40, 64, int64(500*time.Millisecond)) {
		t.Fatal("changed source incorrectly suppressed a new evaluation")
	}
}

func TestReadManagedProcessPSReportsCurrentProcess(t *testing.T) {
	rss, err := readManagedProcessPS(os.Getpid(), "rss")
	if err != nil {
		t.Fatalf("read process RSS: %v", err)
	}
	if rss <= 0 {
		t.Fatalf("process RSS = %d KB, want positive value", rss)
	}
	nice, err := readManagedProcessPS(os.Getpid(), "ni")
	if err != nil {
		t.Fatalf("read process nice value: %v", err)
	}
	t.Logf("current process nice value: %d", nice)
}

func operatorTestTrial(cpu float64, p99 time.Duration) operatorRTPTrial {
	return operatorRTPTrial{
		Connected: true, CleanupVerified: true, TopologyVerified: true,
		RoomIsolationVerified: true, RTPPacketsSent: 240, RTPPacketsRead: 240,
		ProcessCPU: cpu, MediaP99: int64(p99),
	}
}

func TestOperatorHistoryRecoversPreviousDecision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.jsonl")
	previous := operatorDecision{Status: "rejected_and_rolled_back", CandidateGOMAXPROCS: 7}
	if _, err := appendCoreEvent(path, "operator_cycle_result", operatorAlgorithmVersion, previous); err != nil {
		t.Fatal(err)
	}
	events, err := readCoreLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	count, recovered := operatorHistory(events)
	if count != 1 || recovered == nil || recovered.Status != previous.Status {
		t.Fatalf("history = (%d, %+v), want previous decision %+v", count, recovered, previous)
	}
}

func TestOperatorReusesKnowledgeOnlyForExactMachineAndBuildIdentity(t *testing.T) {
	source := map[string]string{
		"main.go": "main-source", "internal/hamicore/core.go": "core-source",
	}
	prior := &operatorDecision{
		Status: "candidate_verified", CandidateGOMAXPROCS: 6, LogicalCPUs: 8, MachineIdentity: "machine",
		SourceSHA256: map[string]string{
			"main.go": "main-source", "internal/hamicore/core.go": "core-source",
		},
		BinarySHA256: "binary",
	}
	value, reused := reuseVerifiedOperatorConfiguration(prior, 8, 8, "machine", source, "binary", 7)
	if value != 6 || !reused {
		t.Fatalf("matching verified knowledge = (%d, %t), want (6, true)", value, reused)
	}
	value, reused = reuseVerifiedOperatorConfiguration(prior, 8, 8, "machine", source, "new-binary", 7)
	if value != 7 || reused {
		t.Fatalf("stale binary knowledge = (%d, %t), want (7, false)", value, reused)
	}
	value, reused = reuseVerifiedOperatorConfiguration(prior, 8, 8, "other-machine", source, "binary", 7)
	if value != 7 || reused {
		t.Fatalf("stale machine knowledge = (%d, %t), want (7, false)", value, reused)
	}
	source["main.go"] = "changed-source"
	value, reused = reuseVerifiedOperatorConfiguration(prior, 8, 8, "machine", source, "binary", 7)
	if value != 7 || reused {
		t.Fatalf("stale source knowledge = (%d, %t), want (7, false)", value, reused)
	}
}
