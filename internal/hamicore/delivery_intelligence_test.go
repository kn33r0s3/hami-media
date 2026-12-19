package hamicore

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCoreDeliveryIntelligenceUsesMedianAndMAD(t *testing.T) {
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	intervals := []float64{1, 2, 100}
	queueDrops := []uint64{1, 2, 10}
	fanout := []float64{1, 2, 100}
	for index := range intervals {
		observedAt := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC).Add(time.Duration(index+1) * time.Second)
		observation := coreDeliveryObservation{
			Schema:        "hami-delivery-economics-observation/v1",
			EvidenceClass: coreEvidenceTest,
			ObservedAt:    observedAt,
			SFU:           coreSFUObservation{ObservedAt: observedAt},
			Deltas: coreDeliveryDeltas{
				SFUIntervalSeconds:              metric(intervals[index], "seconds"),
				ServerCPUPercentOfOneCore:       metric(100, "percent"),
				RTPForwardedPayloadBytes:        counter(1<<30, "bytes"),
				RTPQueueDrops:                   counter(queueDrops[index], "packets"),
				RTPForwardedPackets:             counter(100, "packets"),
				ForwardedPerActiveSubscriber:    metric(float64(index+1)*125_000, "bytes/second/subscriber"),
				ForwardedToIngressAmplification: metric(fanout[index], "ratio"),
			},
		}
		if _, err := appendCoreEvent(store, "delivery_observation", "hami-core-delivery-test-fixture/v1", observation); err != nil {
			t.Fatal(err)
		}
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildCoreDeliveryIntelligenceReport(events, 3)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "descriptive_summary_ready" || report.ObservationCount != 3 || report.ValidIntervalCount != 3 {
		t.Fatalf("report status/counts = %s / %d / %d", report.Status, report.ObservationCount, report.ValidIntervalCount)
	}
	if report.EvidenceClass != coreEvidenceTest || len(report.EvidenceEventIDs) != 3 {
		t.Fatalf("evidence classification/linkage = %s / %v", report.EvidenceClass, report.EvidenceEventIDs)
	}
	assertMetric := func(name string, wantMedian, wantMAD float64) {
		t.Helper()
		for _, item := range report.Metrics {
			if item.Name != name {
				continue
			}
			if item.Status != "available" || item.Median == nil || item.MedianAbsoluteDeviation == nil {
				t.Fatalf("%s not available: %+v", name, item)
			}
			if *item.Median != wantMedian || *item.MedianAbsoluteDeviation != wantMAD {
				t.Fatalf("%s median/MAD = %v/%v, want %v/%v", name, *item.Median, *item.MedianAbsoluteDeviation, wantMedian, wantMAD)
			}
			if item.RepeatStatus != "repeat_count_met_descriptive_only" {
				t.Fatalf("%s repeat status = %q", name, item.RepeatStatus)
			}
			return
		}
		t.Fatalf("metric %q missing", name)
	}
	assertMetric("cpu_seconds_per_gib_forwarded", 2, 1)
	assertMetric("queue_drops_per_1000_forwarded_packets", 20, 10)
	assertMetric("mean_forwarded_payload_mbps_per_active_subscriber", 2, 1)
	assertMetric("forwarded_to_ingress_payload_ratio", 2, 1)
	for _, blocked := range report.BlockedAnalyses {
		if blocked.Status != "blocked_missing_telemetry" || len(blocked.RequiredSignals) == 0 {
			t.Fatalf("unsupported analysis was not explicitly blocked: %+v", blocked)
		}
	}
}

func TestCoreDeliveryIntelligenceDowngradesMixedEvidence(t *testing.T) {
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	for index, class := range []coreEvidenceClass{coreEvidenceMock, coreEvidenceTest} {
		observedAt := time.Date(2026, 12, 19, 2, 0, 0, 0, time.UTC).Add(time.Duration(index) * time.Second)
		observation := coreDeliveryObservation{
			Schema:        "hami-delivery-economics-observation/v1",
			EvidenceClass: class,
			ObservedAt:    observedAt,
		}
		if _, err := appendCoreEvent(store, "delivery_observation", "hami-core-delivery-observer/v1", observation); err != nil {
			t.Fatal(err)
		}
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildCoreDeliveryIntelligenceReport(events, 3)
	if err != nil {
		t.Fatal(err)
	}
	if report.EvidenceClass != coreEvidenceHypothesis || len(report.SourceEvidenceClasses) != 2 {
		t.Fatalf("mixed evidence was promoted: class=%s sources=%v", report.EvidenceClass, report.SourceEvidenceClasses)
	}
	if report.Status != "awaiting_valid_interval" {
		t.Fatalf("report status = %q", report.Status)
	}
}

func TestCoreDeliveryIntelligenceRejectsUnknownObservationSchema(t *testing.T) {
	observation := coreDeliveryObservation{Schema: "future/unsupported", ObservedAt: time.Now().UTC()}
	payload, err := json.Marshal(observation)
	if err != nil {
		t.Fatal(err)
	}
	events := []coreLedgerEvent{{EventType: "delivery_observation", EventID: "event-test", Payload: payload}}
	if _, err := buildCoreDeliveryIntelligenceReport(events, 3); err == nil {
		t.Fatal("unsupported delivery observation schema was accepted")
	}
}

func TestCoreDeliveryIntelligenceCommandIsReadOnly(t *testing.T) {
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	observedAt := time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)
	observation := coreDeliveryObservation{
		Schema:        "hami-delivery-economics-observation/v1",
		EvidenceClass: coreEvidenceTest,
		ObservedAt:    observedAt,
		Deltas: coreDeliveryDeltas{
			SFUIntervalSeconds:        metric(1, "seconds"),
			ServerCPUPercentOfOneCore: metric(10, "percent"),
			RTPForwardedPayloadBytes:  counter(1<<20, "bytes"),
		},
	}
	if _, err := appendCoreEvent(store, "delivery_observation", "hami-core-delivery-test-fixture/v1", observation); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	runErr := runCoreDeliveryIntelligenceCommand([]string{"-store", store})
	_ = writer.Close()
	os.Stdout = oldStdout
	output, readErr := io.ReadAll(reader)
	_ = reader.Close()
	if runErr != nil {
		t.Fatalf("run delivery-intelligence: %v", runErr)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !json.Valid(bytes.TrimSpace(output)) {
		t.Fatalf("command output is not one JSON record: %s", output)
	}
	var report coreDeliveryIntelligenceReport
	if err := json.Unmarshal(output, &report); err != nil {
		t.Fatal(err)
	}
	if !report.LedgerIntegrityVerified {
		t.Fatal("command did not report successful ledger verification")
	}
	after, err := os.ReadFile(store)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("read-only delivery-intelligence command modified the evidence ledger")
	}
}

func TestCoreDeliveryIntelligenceNoObservationsIsExplicit(t *testing.T) {
	report, err := buildCoreDeliveryIntelligenceReport(nil, 3)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "no_delivery_observations" || report.ObservationCount != 0 || len(report.Metrics) != 5 {
		t.Fatalf("empty-ledger report = %+v", report)
	}
	for _, item := range report.Metrics {
		if item.Status != "unavailable" || item.Median != nil || item.SampleCount != 0 {
			t.Fatalf("empty-ledger metric invented a value: %+v", item)
		}
	}
}
