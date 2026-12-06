package hamicore

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestOperatorDerivesSchedulerCandidateFromObservedMachine(t *testing.T) {
	tests := []struct {
		name        string
		current     int
		logicalCPUs int
		demand      float64
		repeats     int
		want        int
	}{
		{name: "measured demand rounds up", current: 10, logicalCPUs: 10, demand: 6.2, repeats: 3, want: 7},
		{name: "demand capped by machine", current: 8, logicalCPUs: 4, demand: 2.4, repeats: 3, want: 3},
		{name: "retain one scheduler", current: 2, logicalCPUs: 2, demand: 0.7, repeats: 3, want: 1},
		{name: "cannot reduce one scheduler", current: 1, logicalCPUs: 1, demand: 0.4, repeats: 3, want: 1},
		{name: "invalid current scheduler", current: 0, logicalCPUs: 8, demand: 2, repeats: 3, want: 0},
		{name: "insufficient evidence", current: 8, logicalCPUs: 8, demand: 2, repeats: 1, want: 8},
		{name: "demand exceeds machine capacity", current: 8, logicalCPUs: 4, demand: 5, repeats: 3, want: 8},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			baseline := make([]operatorRTPTrial, test.repeats)
			for index := range baseline {
				baseline[index] = operatorTestTrial(1, 20*time.Millisecond)
				baseline[index].Elapsed = int64(time.Second)
				baseline[index].ProcessCPU = test.demand
			}
			if got := deriveOperatorGOMAXPROCS(test.current, test.logicalCPUs, baseline); got != test.want {
				t.Fatalf("deriveOperatorGOMAXPROCS(%d, %d, measured trials) = %d, want %d",
					test.current, test.logicalCPUs, got, test.want)
			}
		})
	}
}

func TestOperatorSkipsMatchingRejectedSchedulerAction(t *testing.T) {
	source := map[string]string{"main.go": "main", "internal/hamicore/core.go": "core"}
	baseline := []operatorRTPTrial{
		operatorTestTrial(2, 20*time.Millisecond),
		operatorTestTrial(2, 20*time.Millisecond),
	}
	baseline[0].SlowConsumerDelayMS, baseline[1].SlowConsumerDelayMS = 40, 40
	prior := &operatorDecision{
		Status: "rejected_and_rolled_back", ObservedGOMAXPROCS: 8, CandidateGOMAXPROCS: 3,
		MachineIdentity: "machine", BinarySHA256: "binary", SourceSHA256: source,
		Baseline: baseline,
	}
	if !operatorShouldSkipRejectedSchedulerAction(prior, "machine", source, "binary", 8, 3, baseline) {
		t.Fatal("matching rejected scheduler action was not suppressed")
	}
	changed := append([]operatorRTPTrial(nil), baseline...)
	changed[0].ProcessCPU = 3
	changed[1].ProcessCPU = 3
	if operatorShouldSkipRejectedSchedulerAction(prior, "machine", source, "binary", 8, 3, changed) {
		t.Fatal("materially changed CPU demand incorrectly suppressed a new evaluation")
	}
}

func TestOperatorResourceGateFailsClosed(t *testing.T) {
	for _, status := range []string{
		"blocked: used swap exceeds existing gate",
		"unknown: memory pressure unavailable",
		"baseline_only",
	} {
		if operatorResourceGateAllows(coreResourceAssessment{ExistingMediaGate: status}) {
			t.Errorf("resource gate status %q was allowed", status)
		}
	}
	if !operatorResourceGateAllows(coreResourceAssessment{
		ExistingMediaGate: "meets_observed_existing_gates",
	}) {
		t.Fatal("passing protected resource gate was rejected")
	}
}

func TestOperatorAuthorizationIsExpiringAndActionScoped(t *testing.T) {
	now := time.Now().UTC()
	scope := operatorAuthorization{
		IssuedAt: now, ExpiresAt: now.Add(time.Minute),
		Scope: "loopback-only", Loopback: true, MaxServices: 1,
		Actions: []string{"start-managed-process", "configure-runtime-scheduler", "stop-owned-process"},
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

func TestManagedRTPOutcomeLedgerTwoRoomSlowViewerReproduction(t *testing.T) {
	repoRoot, err := findCoreRepositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	sourceHashes, err := operatorSourceHashes(repoRoot)
	if err != nil {
		t.Fatalf("hash operator source: %v", err)
	}
	binary, binaryHash, err := buildManagedMediaBinary(repoRoot)
	if err != nil {
		t.Fatalf("build managed Hami-media: %v", err)
	}
	defer func() {
		if err := os.RemoveAll(filepath.Dir(binary)); err != nil {
			t.Errorf("remove owned managed build directory: %v", err)
		}
	}()
	t.Logf("managed RTP source_sha256=%v binary_sha256=%s", sourceHashes, binaryHash)

	now := time.Now().UTC()
	authorization := operatorAuthorization{
		ID: "rtp-outcome-ledger-test", IssuedAt: now, ExpiresAt: now.Add(5 * time.Minute),
		Scope: "test-owned Hami-media process bound to loopback",
		Actions: []string{
			"build-managed-binary", "start-managed-process", "create-two-local-rooms",
			"mint-short-lived-local-session-tokens", "set-managed-subscriber-queue-limit",
			"set-managed-subscriber-write-delay", "configure-runtime-scheduler", "send-bounded-Pion-RTP",
			"stop-owned-process", "remove-owned-temporary-runtime",
		},
		MaxServices: 1, Loopback: true,
	}
	trial, err := runManagedMediaTrial(
		repoRoot, binary, binaryHash, sourceHashes["main.go"],
		runtime.GOMAXPROCS(0), 18, 40, 1, time.Second, authorization,
	)
	if err != nil {
		t.Fatalf("run controlled two-room RTP trial: %v; trial=%+v", err, trial)
	}
	if trial.RTPPacketsSent != uint64(operatorRooms*operatorPacketsPerRoom) {
		t.Fatalf("sent packets = %d, want %d", trial.RTPPacketsSent, operatorRooms*operatorPacketsPerRoom)
	}
	if len(trial.SubscriberResults) != operatorRooms {
		t.Fatalf("subscriber results = %d, want one per room: %+v", len(trial.SubscriberResults), trial.SubscriberResults)
	}

	var received, uniqueReceived, fanout, terminal, unresolved, overaccounted uint64
	var layerFiltered, recoveryFiltered, queueRejected, writeSuccess, retransmitSuccess uint64
	var slow operatorSubscriberControl
	for _, subscriber := range trial.SubscriberResults {
		t.Logf("RTP subscriber disposition room=%s report=%+v", subscriber.RoomID, subscriber)
		received += subscriber.ClientReceivedPackets
		uniqueReceived += subscriber.ClientUniqueReceivedPackets
		fanout += subscriber.Reconciliation.Considered
		terminal += subscriber.Reconciliation.TerminalDispositions
		unresolved += subscriber.Reconciliation.Unresolved
		overaccounted += subscriber.Reconciliation.Overaccounted
		layerFiltered += subscriber.LayerFiltered
		recoveryFiltered += subscriber.KeyframeRecoveryFiltered
		queueRejected += subscriber.QueueFullRejected
		writeSuccess += subscriber.OriginalWriteSucceeded
		retransmitSuccess += subscriber.RetransmitWriteSucceeded
		if subscriber.ClientUniqueReceivedPackets > subscriber.ClientReceivedPackets {
			t.Errorf("room %s unique received=%d exceeds total receive attempts=%d",
				subscriber.RoomID, subscriber.ClientUniqueReceivedPackets, subscriber.ClientReceivedPackets)
		}
		if !subscriber.Reconciliation.Complete {
			t.Errorf("room %s reconciliation incomplete: %+v", subscriber.RoomID, subscriber.Reconciliation)
		}
		if subscriber.FanoutConsidered != uint64(operatorPacketsPerRoom) {
			t.Errorf("room %s fanout considered=%d, want %d media packets (track source reads include the pre-subscription seed)",
				subscriber.RoomID, subscriber.FanoutConsidered, operatorPacketsPerRoom)
		}
		if subscriber.TrackSourcePacketsRead < subscriber.FanoutConsidered {
			t.Errorf("room %s track source reads=%d less than subscriber fanout=%d",
				subscriber.RoomID, subscriber.TrackSourcePacketsRead, subscriber.FanoutConsidered)
		}
		if subscriber.RoomID == "operator-room-2" {
			slow = subscriber
		}
	}
	if received != trial.RTPPacketsRead {
		t.Errorf("per-subscriber client receives sum=%d, operator total=%d", received, trial.RTPPacketsRead)
	}
	if uniqueReceived != trial.RTPUniquePacketsRead {
		t.Errorf("per-subscriber unique receive sum=%d, operator unique total=%d", uniqueReceived, trial.RTPUniquePacketsRead)
	}
	if slow.RoomID == "" {
		t.Fatal("slow-room subscriber result is missing")
	}
	if slow.QueueLimit != 18 || slow.WriteDelayNS != uint64(40*time.Millisecond) {
		t.Fatalf("slow subscriber control readback=%+v, want queue 18 and 40ms write delay", slow)
	}
	if slow.QueueFullRejected == 0 || slow.KeyframeRecoveryFiltered == 0 || slow.OriginalWriteSucceeded == 0 {
		t.Fatalf("delta-only slow subscriber did not exercise queue rejection, keyframe recovery filtering, and writes: %+v", slow)
	}
	if fanout != trial.RTPPacketsSent || terminal != fanout || unresolved != 0 || overaccounted != 0 {
		t.Fatalf("operator subscriber dispositions do not reconcile: fanout=%d terminal=%d sent=%d unresolved=%d overaccounted=%d",
			fanout, terminal, trial.RTPPacketsSent, unresolved, overaccounted)
	}
	t.Logf("RTP outcome reproduction sent_originals=%d track_source_reads=%d subscriber_fanout=%d client_packets=%d client_unique_sequences=%d terminal=%d layer_filtered=%d keyframe_recovery_filtered=%d queue_rejected=%d original_write_success=%d retransmit_write_success=%d unresolved=%d overaccounted=%d discrepancy_reproduced=%t",
		trial.RTPPacketsSent, trial.RTPIngressPackets, fanout, trial.RTPPacketsRead, trial.RTPUniquePacketsRead,
		terminal, layerFiltered, recoveryFiltered, queueRejected, writeSuccess, retransmitSuccess,
		unresolved, overaccounted, trial.RTPPacketsRead < trial.RTPPacketsSent && unresolved == 0 && overaccounted == 0)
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

func TestOperatorClaimsRespectMeasuredBoundarySearchAndRollback(t *testing.T) {
	baseline := []operatorRTPTrial{
		operatorTestTrial(2, 20*time.Millisecond),
		operatorTestTrial(2, 20*time.Millisecond),
	}
	candidate := []operatorRTPTrial{
		operatorTestTrial(1, 15*time.Millisecond),
		operatorTestTrial(1, 15*time.Millisecond),
	}
	for index := range baseline {
		baseline[index].Elapsed = int64(time.Second)
		candidate[index].Elapsed = int64(time.Second)
		baseline[index].HeapAllocBytes = 2048
		candidate[index].HeapAllocBytes = 1024
	}
	claims := assessOperatorDecisionClaims(operatorDecision{
		Baseline: baseline, Candidate: candidate, RollbackStatus: "verified",
	})
	if claims.Status != "assessed_within_declared_boundary" ||
		claims.GlobalMinimumStatus != "not_claimable" ||
		claims.SearchSpaceStatus != "not_exhausted" ||
		claims.RollbackStatus != "verified" {
		t.Fatalf("operator claim levels lost boundary, search, or rollback limits: %+v", claims)
	}
	if got := claims.Profiles[0].ParetoEfficientCandidates; len(got) != 1 || got[0] != "candidate" {
		t.Fatalf("strictly dominated baseline was not excluded: %v", got)
	}
	if len(claims.MeasurementBoundary.Excluded) == 0 {
		t.Fatal("operator claim omitted work outside its measured boundary")
	}

	incomplete := assessOperatorDecisionClaims(operatorDecision{Baseline: baseline})
	if incomplete.Status != "insufficient_evidence" ||
		incomplete.BestMeasuredStatus != "not_assessed" ||
		incomplete.GlobalMinimumStatus != "not_claimable" {
		t.Fatalf("single-arm evidence supported a comparison: %+v", incomplete)
	}
}

func TestOperatorCyclePersistsClaimAssessmentWithExistingDecision(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "knowledge.jsonl")
	outputDir := filepath.Join(dir, "cycles")
	if err := os.Mkdir(outputDir, 0o700); err != nil {
		t.Fatal(err)
	}
	baseline := []operatorRTPTrial{
		operatorTestTrial(2, 20*time.Millisecond),
		operatorTestTrial(2, 20*time.Millisecond),
	}
	candidate := []operatorRTPTrial{
		operatorTestTrial(1, 15*time.Millisecond),
		operatorTestTrial(1, 15*time.Millisecond),
	}
	for index := range baseline {
		baseline[index].Elapsed = int64(time.Second)
		candidate[index].Elapsed = int64(time.Second)
	}
	decision := operatorDecision{
		Status: "rejected_and_rolled_back", Baseline: baseline, Candidate: candidate,
		RollbackStatus: "verified", RollbackVerified: true,
	}
	if err := persistOperatorDecision(store, outputDir, decision, "auth-event"); err != nil {
		t.Fatalf("persist operator decision: %v", err)
	}
	events, err := readCoreLedger(store)
	if err != nil || len(events) != 1 {
		t.Fatalf("operator decision ledger events=%d err=%v", len(events), err)
	}
	var persisted operatorDecision
	if err := json.Unmarshal(events[0].Payload, &persisted); err != nil {
		t.Fatalf("decode persisted operator decision: %v", err)
	}
	if persisted.Claims.Status != "assessed_within_declared_boundary" ||
		persisted.Claims.RollbackStatus != "verified" ||
		persisted.Claims.GlobalMinimumStatus != "not_claimable" {
		t.Fatalf("persisted operator cycle omitted its bounded claims or rollback: %+v", persisted.Claims)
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

func TestManagedProcessIdentityIncludesPIDParentStartAndExecutable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	identity, err := readManagedProcessIdentity(ctx, os.Getpid())
	if err != nil {
		t.Fatalf("read current process identity: %v", err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if identity.PID != os.Getpid() || identity.ParentPID <= 0 ||
		identity.StartedAt.IsZero() || identity.Executable == "" ||
		!managedProcessExecutableMatches(identity.Executable, executable) {
		t.Fatalf("current process identity = %+v", identity)
	}
	if !managedProcessIdentityMatches(identity, identity) {
		t.Fatal("identical managed process identity did not match")
	}
	for _, changed := range []managedProcessIdentity{
		{PID: identity.PID + 1, ParentPID: identity.ParentPID, StartedAt: identity.StartedAt, Executable: identity.Executable},
		{PID: identity.PID, ParentPID: identity.ParentPID + 1, StartedAt: identity.StartedAt, Executable: identity.Executable},
		{PID: identity.PID, ParentPID: identity.ParentPID, StartedAt: identity.StartedAt.Add(time.Second), Executable: identity.Executable},
		{PID: identity.PID, ParentPID: identity.ParentPID, StartedAt: identity.StartedAt, Executable: "/not/the/current/executable"},
	} {
		if managedProcessIdentityMatches(identity, changed) {
			t.Errorf("changed process identity was accepted: %+v", changed)
		}
	}
}

func TestManagedMediaServiceStopIsIdempotentAfterExit(t *testing.T) {
	command := exec.Command("true")
	if err := command.Run(); err != nil {
		t.Fatalf("run completed owned child: %v", err)
	}
	logFile, err := os.CreateTemp(t.TempDir(), "managed-service-*.log")
	if err != nil {
		t.Fatal(err)
	}
	service := &managedMediaService{
		command: command,
		log:     logFile,
		done:    make(chan struct{}),
	}
	close(service.done)
	if err := service.stop(); err != nil {
		t.Fatalf("first stop after child exit: %v", err)
	}
	if err := service.stop(); err != nil {
		t.Fatalf("duplicate stop after child exit: %v", err)
	}
	if _, err := os.Stat(logFile.Name()); !os.IsNotExist(err) {
		t.Fatalf("managed child log was not finalized once: %v", err)
	}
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
