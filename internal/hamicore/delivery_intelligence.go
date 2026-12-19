package hamicore

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const coreDeliveryIntelligenceVersion = "hami-core-delivery-intelligence/v1"

type coreDeliveryIntelligenceMetric struct {
	Name                    string   `json:"name"`
	Formula                 string   `json:"formula"`
	Unit                    string   `json:"unit"`
	Status                  string   `json:"status"`
	Median                  *float64 `json:"median,omitempty"`
	MedianAbsoluteDeviation *float64 `json:"median_absolute_deviation,omitempty"`
	SampleCount             int      `json:"sample_count"`
	MinimumSamples          int      `json:"minimum_samples"`
	RepeatStatus            string   `json:"repeat_status"`
	Scope                   string   `json:"scope"`
	Interpretation          string   `json:"interpretation"`
	UnavailableReason       string   `json:"unavailable_reason,omitempty"`
}

type coreDeliveryIntelligenceBlockedAnalysis struct {
	Name            string   `json:"name"`
	Status          string   `json:"status"`
	Reason          string   `json:"reason"`
	RequiredSignals []string `json:"required_signals"`
}

type coreDeliveryIntelligenceReport struct {
	Version                  string                                   `json:"version"`
	LedgerIntegrityVerified  bool                                     `json:"ledger_integrity_verified"`
	EvidenceClass            coreEvidenceClass                         `json:"evidence_class"`
	SourceEvidenceClasses    []coreEvidenceClass                       `json:"source_evidence_classes"`
	Status                   string                                   `json:"status"`
	ObservationCount         int                                      `json:"observation_count"`
	ValidIntervalCount       int                                      `json:"valid_interval_count"`
	FirstObservedAt          string                                   `json:"first_observed_at_utc,omitempty"`
	LastObservedAt           string                                   `json:"last_observed_at_utc,omitempty"`
	EvidenceEventIDs         []string                                 `json:"evidence_event_ids"`
	Metrics                  []coreDeliveryIntelligenceMetric         `json:"metrics"`
	BlockedAnalyses          []coreDeliveryIntelligenceBlockedAnalysis `json:"blocked_analyses"`
	Limitations              []string                                 `json:"limitations"`
	Guardrails               []string                                 `json:"guardrails"`
}

type coreDeliveryIntelligenceMetricDefinition struct {
	name           string
	formula        string
	unit           string
	scope          string
	interpretation string
}

func runCoreDeliveryIntelligenceCommand(args []string) error {
	fs := flag.NewFlagSet("core delivery-intelligence", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "verified Hami knowledge ledger")
	minSamples := fs.Int("min-samples", 3, "minimum interval samples before the repeat-count gate is met")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("core delivery-intelligence does not accept positional arguments")
	}
	if *minSamples < 1 || *minSamples > 1000 {
		return fmt.Errorf("min-samples must be between 1 and 1000")
	}

	// readCoreLedger verifies sequence, previous-hash linkage, and every event hash.
	// This command deliberately does not append to the evidence ledger.
	events, err := readCoreLedger(*store)
	if err != nil {
		return fmt.Errorf("read verified Hami Core ledger: %w", err)
	}
	report, err := buildCoreDeliveryIntelligenceReport(events, *minSamples)
	if err != nil {
		return fmt.Errorf("build delivery-intelligence report: %w", err)
	}
	report.LedgerIntegrityVerified = true
	return writeCoreJSON(os.Stdout, report)
}

func buildCoreDeliveryIntelligenceReport(events []coreLedgerEvent, minSamples int) (coreDeliveryIntelligenceReport, error) {
	if minSamples < 1 {
		return coreDeliveryIntelligenceReport{}, fmt.Errorf("minimum sample count must be positive")
	}

	definitions := []coreDeliveryIntelligenceMetricDefinition{
		{name: "cpu_seconds_per_gib_forwarded", formula: "((server_cpu_percent_of_one_core / 100) * interval_seconds) / (forwarded_payload_bytes / 2^30)", unit: "CPU_seconds/GiB", scope: "Hami SFU process CPU divided by forwarded RTP payload only; excludes protocol headers and host-unrelated work.", interpretation: "Lower values indicate less measured SFU process CPU time per GiB of forwarded RTP payload in comparable workloads."},
		{name: "queue_drops_per_1000_forwarded_packets", formula: "(server_rtp_queue_drop_delta / forwarded_rtp_packet_delta) * 1000", unit: "queue_drops/1000_forwarded_packets", scope: "Server-side RTP queue-drop counter only; this is not receiver packet loss or end-to-end loss.", interpretation: "A local queue-pressure indicator. Compare only under matched packetization and forwarding workloads."},
		{name: "mean_forwarded_payload_mbps_per_active_subscriber", formula: "forwarded_payload_bytes_per_second * 8 / 1000000 / active_subscribers", unit: "Mbps/active_subscriber", scope: "Room/server aggregate divided by the active subscriber count at the sample; an average, not an individual viewer measurement.", interpretation: "Describes average forwarded payload intensity; it cannot reveal the worst-connected subscriber or individual track demand."},
		{name: "forwarded_to_ingress_payload_ratio", formula: "forwarded_rtp_payload_bytes_delta / ingress_rtp_payload_bytes_delta", unit: "ratio", scope: "Hami SFU aggregate RTP payload counters for the same valid sampling interval.", interpretation: "Measures fanout amplification of RTP payload within the SFU counters, not total Internet egress cost."},
		{name: "host_wide_transmit_to_forwarded_payload_ratio", formula: "aligned_host_interface_transmit_bytes_per_second / forwarded_rtp_payload_bytes_per_second", unit: "ratio", scope: "Host-wide non-loopback interface transmit counters divided by Hami forwarded payload; unrelated host processes are included.", interpretation: "A diagnostic comparison only. It must not be reported as Hami-only wire overhead or physical replication cost."},
	}

	values := make(map[string][]float64, len(definitions))
	for _, definition := range definitions {
		values[definition.name] = []float64{}
	}

	report := coreDeliveryIntelligenceReport{
		Version:                 coreDeliveryIntelligenceVersion,
		EvidenceClass:           coreEvidenceHypothesis,
		Status:                  "no_delivery_observations",
		EvidenceEventIDs:        []string{},
		Metrics:                 []coreDeliveryIntelligenceMetric{},
		BlockedAnalyses:         []coreDeliveryIntelligenceBlockedAnalysis{
			{Name: "sustainable_bandwidth_envelope_per_viewer", Status: "blocked_missing_telemetry", Reason: "The current stats endpoint provides room/server aggregates, not receiver-specific goodput, delay, or feedback trends.", RequiredSignals: []string{"per-subscriber unique received media goodput over timestamped windows", "per-subscriber RTT or transport feedback and a stable baseline RTT", "per-subscriber queue-delay trend or equivalent congestion signal", "sample freshness, loss/reordering context, and measurement validity"}},
			{Name: "marginal_media_value_per_bit_allocation", Status: "blocked_missing_telemetry", Reason: "Aggregate counters do not expose per-track/per-subscriber layer costs or measured quality outcomes.", RequiredSignals: []string{"per-subscriber and per-track selected-layer bitrate", "application-provided importance weights for tracks", "measured quality or continuity outcome for each candidate layer", "available layer/rendition capability and keyframe-switch constraints"}},
			{Name: "deadline_weighted_packet_repair", Status: "blocked_missing_telemetry", Reason: "The current stats endpoint does not expose packet-level NACK, retransmission success, packet deadlines, or receiver playout deadlines.", RequiredSignals: []string{"packet/sequence identity and media deadline", "RTT distribution and retransmission arrival probability", "queue residence time and retransmission success/failure", "receiver playout or frame-continuity impact"}},
			{Name: "topology_break_even_surface", Status: "blocked_missing_telemetry", Reason: "One-host aggregate observations cannot price multi-node paths or compare real topology failure domains.", RequiredSignals: []string{"per-node CPU, memory, NIC capacity, and metered egress", "inter-node link bandwidth, RTT, loss, and transfer cost", "per-room placement and replication path evidence", "node/edge failure probability and recovery measurements"}},
		},
		Limitations: []string{
			"Median and median absolute deviation summarize observed intervals; they are not confidence intervals, capacity guarantees, or forecasts.",
			"Host interface counters include unrelated host processes and cannot be attributed exclusively to Hami-media.",
			"Forwarded RTP payload counters exclude RTP/UDP/IP, DTLS/SRTP, link, and other transport overhead.",
			"Aggregate per-subscriber averages do not describe the distribution or worst viewer.",
			"Only valid interval deltas are summarized; cumulative first samples and reset/unaligned counters are not treated as rates.",
		},
		Guardrails: []string{
			"Read-only: no media configuration, forwarding, adaptation, queue, retransmission, or topology setting is changed.",
			"Hami Core stays outside the RTP packet hot path.",
			"Do not promote any metric to a production recommendation without matched experiments and an explicit acceptance gate.",
			"Descriptive correlation does not establish causation; compare only matched codec, bitrate, packetization, room mix, host, and sampling conditions.",
		},
	}

	classSet := make(map[coreEvidenceClass]bool)
	var firstObserved, lastObserved string
	for _, event := range events {
		if event.EventType != "delivery_observation" {
			continue
		}
		var observation coreDeliveryObservation
		if err := json.Unmarshal(event.Payload, &observation); err != nil {
			return coreDeliveryIntelligenceReport{}, fmt.Errorf("decode delivery observation %s: %w", event.EventID, err)
		}
		if observation.Schema != "hami-delivery-economics-observation/v1" {
			return coreDeliveryIntelligenceReport{}, fmt.Errorf("delivery observation %s has unsupported schema %q", event.EventID, observation.Schema)
		}
		if observation.ObservedAt.IsZero() {
			return coreDeliveryIntelligenceReport{}, fmt.Errorf("delivery observation %s has no observation timestamp", event.EventID)
		}

		report.ObservationCount++
		report.EvidenceEventIDs = append(report.EvidenceEventIDs, event.EventID)
		stamp := observation.ObservedAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
		if firstObserved == "" || stamp < firstObserved {
			firstObserved = stamp
		}
		if lastObserved == "" || stamp > lastObserved {
			lastObserved = stamp
		}

		class := observation.EvidenceClass
		version := strings.ToLower(event.AlgorithmVersion)
		if event.Producer != "hami_core_delivery_observer" {
			class = coreEvidenceHypothesis
		} else if strings.Contains(version, "test") || strings.Contains(version, "fixture") {
			class = coreEvidenceTest
		} else {
			switch class {
			case coreEvidenceReal, coreEvidenceTest, coreEvidenceMock, coreEvidenceHypothesis:
			default:
				class = coreEvidenceHypothesis
			}
		}
		classSet[class] = true

		intervalHasMetric := false
		add := func(name string, value float64) {
			if finite(value) {
				values[name] = append(values[name], value)
				intervalHasMetric = true
			}
		}

		cpuPercent, cpuOK := coreDeliveryMetricValue(observation.Deltas.ServerCPUPercentOfOneCore)
		intervalSeconds, intervalOK := coreDeliveryMetricValue(observation.Deltas.SFUIntervalSeconds)
		forwardedBytes, bytesOK := coreDeliveryCounterValue(observation.Deltas.RTPForwardedPayloadBytes)
		if cpuOK && intervalOK && bytesOK && cpuPercent >= 0 && intervalSeconds > 0 && forwardedBytes > 0 {
			cpuSeconds := cpuPercent / 100 * intervalSeconds
			gib := float64(forwardedBytes) / float64(uint64(1)<<30)
			if gib > 0 {
				add("cpu_seconds_per_gib_forwarded", cpuSeconds/gib)
			}
		}

		queueDrops, dropsOK := coreDeliveryCounterValue(observation.Deltas.RTPQueueDrops)
		forwardedPackets, packetsOK := coreDeliveryCounterValue(observation.Deltas.RTPForwardedPackets)
		if dropsOK && packetsOK && forwardedPackets > 0 {
			add("queue_drops_per_1000_forwarded_packets", float64(queueDrops)/float64(forwardedPackets)*1000)
		}
		if subscriberRate, ok := coreDeliveryMetricValue(observation.Deltas.ForwardedPerActiveSubscriber); ok && subscriberRate >= 0 {
			add("mean_forwarded_payload_mbps_per_active_subscriber", subscriberRate*8/1_000_000)
		}
		if fanout, ok := coreDeliveryMetricValue(observation.Deltas.ForwardedToIngressAmplification); ok && fanout >= 0 {
			add("forwarded_to_ingress_payload_ratio", fanout)
		}
		if hostRatio, ok := coreDeliveryMetricValue(observation.Deltas.HostTransmitToForwardedPayload); ok && hostRatio >= 0 {
			add("host_wide_transmit_to_forwarded_payload_ratio", hostRatio)
		}
		if intervalHasMetric {
			report.ValidIntervalCount++
		}
	}

	if firstObserved != "" {
		report.FirstObservedAt = firstObserved
		report.LastObservedAt = lastObserved
	}
	report.SourceEvidenceClasses = sortedCoreEvidenceClasses(classSet)
	if len(report.SourceEvidenceClasses) == 1 {
		report.EvidenceClass = report.SourceEvidenceClasses[0]
	} else if len(report.SourceEvidenceClasses) > 1 {
		report.EvidenceClass = coreEvidenceHypothesis
	}
	for _, definition := range definitions {
		report.Metrics = append(report.Metrics, summarizeCoreDeliveryIntelligenceMetric(definition, values[definition.name], minSamples))
	}

	switch {
	case report.ObservationCount == 0:
		report.Status = "no_delivery_observations"
	case report.ValidIntervalCount == 0:
		report.Status = "awaiting_valid_interval"
	case report.ValidIntervalCount < minSamples:
		report.Status = "provisional_insufficient_repeats"
	default:
		report.Status = "descriptive_summary_ready"
	}
	return report, nil
}

func coreDeliveryMetricValue(value coreDeliveryMetric) (float64, bool) {
	if value.Status != "available" || value.Value == nil || !finite(*value.Value) {
		return 0, false
	}
	return *value.Value, true
}

func coreDeliveryCounterValue(value coreDeliveryCounterDelta) (uint64, bool) {
	if value.Status != "available" || value.Value == nil {
		return 0, false
	}
	return *value.Value, true
}

func summarizeCoreDeliveryIntelligenceMetric(definition coreDeliveryIntelligenceMetricDefinition, samples []float64, minSamples int) coreDeliveryIntelligenceMetric {
	result := coreDeliveryIntelligenceMetric{
		Name:           definition.name,
		Formula:        definition.formula,
		Unit:           definition.unit,
		Status:         "unavailable",
		SampleCount:    len(samples),
		MinimumSamples: minSamples,
		RepeatStatus:   "not_evaluable",
		Scope:          definition.scope,
		Interpretation: definition.interpretation,
	}
	if len(samples) == 0 {
		result.UnavailableReason = "no interval contained all required valid counters"
		return result
	}
	median := coreDeliveryMedian(samples)
	deviations := make([]float64, len(samples))
	for index, sample := range samples {
		difference := sample - median
		if difference < 0 {
			difference = -difference
		}
		deviations[index] = difference
	}
	mad := coreDeliveryMedian(deviations)
	result.Status = "available"
	result.Median = &median
	result.MedianAbsoluteDeviation = &mad
	if len(samples) < minSamples {
		result.RepeatStatus = "insufficient_repeats"
	} else {
		result.RepeatStatus = "repeat_count_met_descriptive_only"
	}
	return result
}

func coreDeliveryMedian(values []float64) float64 {
	ordered := append([]float64(nil), values...)
	sort.Float64s(ordered)
	middle := len(ordered) / 2
	if len(ordered)%2 == 1 {
		return ordered[middle]
	}
	return (ordered[middle-1] + ordered[middle]) / 2
}

func sortedCoreEvidenceClasses(classes map[coreEvidenceClass]bool) []coreEvidenceClass {
	result := make([]coreEvidenceClass, 0, len(classes))
	for class := range classes {
		result = append(result, class)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}
