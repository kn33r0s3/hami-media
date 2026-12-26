package hamicore

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type coreNetworkInterfaceCounter struct {
	InterfaceID   string `json:"interface_id"`
	ReceiveBytes  uint64 `json:"receive_bytes"`
	TransmitBytes uint64 `json:"transmit_bytes"`
	Status        string `json:"status"`
	Reason        string `json:"reason,omitempty"`
	name          string
}

type coreNetworkByteCounters struct {
	ReceiveBytes  uint64
	TransmitBytes uint64
}

type coreDeliveryMetric struct {
	Value  *float64 `json:"value,omitempty"`
	Unit   string   `json:"unit"`
	Status string   `json:"status"`
	Reason string   `json:"reason,omitempty"`
}

type coreDeliveryCounterDelta struct {
	Value  *uint64 `json:"value,omitempty"`
	Unit   string  `json:"unit"`
	Status string  `json:"status"`
	Reason string  `json:"reason,omitempty"`
}

type coreDeliveryInterfaceObservation struct {
	InterfaceID            string                   `json:"interface_id"`
	ReceiveBytes           uint64                   `json:"receive_bytes"`
	TransmitBytes          uint64                   `json:"transmit_bytes"`
	ReceiveBytesDelta      coreDeliveryCounterDelta `json:"receive_bytes_delta"`
	TransmitBytesDelta     coreDeliveryCounterDelta `json:"transmit_bytes_delta"`
	ReceiveBytesPerSecond  coreDeliveryMetric       `json:"receive_bytes_per_second"`
	TransmitBytesPerSecond coreDeliveryMetric       `json:"transmit_bytes_per_second"`
	CounterStatus          string                   `json:"counter_status"`
	Reason                 string                   `json:"reason,omitempty"`
	name                   string
}

type coreDeliveryHostObservation struct {
	OS                            string                             `json:"os"`
	Architecture                  string                             `json:"architecture"`
	NetworkCountersObservedAt     time.Time                          `json:"network_counters_observed_at_utc,omitempty"`
	NetworkReceiveBytes           coreDeliveryCounterDelta           `json:"network_receive_bytes"`
	NetworkTransmitBytes          coreDeliveryCounterDelta           `json:"network_transmit_bytes"`
	NetworkReceiveBytesDelta      coreDeliveryCounterDelta           `json:"network_receive_bytes_delta"`
	NetworkTransmitBytesDelta     coreDeliveryCounterDelta           `json:"network_transmit_bytes_delta"`
	NetworkReceiveBytesPerSecond  coreDeliveryMetric                 `json:"network_receive_bytes_per_second"`
	NetworkTransmitBytesPerSecond coreDeliveryMetric                 `json:"network_transmit_bytes_per_second"`
	NetworkInterfaces             []coreDeliveryInterfaceObservation `json:"network_interfaces"`
	Measurements                  []coreReading                      `json:"selected_host_measurements"`
	NetworkIsHostWide             bool                               `json:"network_counters_are_host_wide"`
	NetworkIsHamiOnly             bool                               `json:"network_counters_are_hami_only"`
}

type coreDeliveryRoomDelta struct {
	RoomID                   string                   `json:"room_id"`
	RTPIngressPackets        coreDeliveryCounterDelta `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes   coreDeliveryCounterDelta `json:"rtp_ingress_payload_bytes"`
	RTPForwardedPackets      coreDeliveryCounterDelta `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes coreDeliveryCounterDelta `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDrops            coreDeliveryCounterDelta `json:"rtp_queue_drops"`
}

type coreDeliveryDeltas struct {
	SFUIntervalSeconds                        coreDeliveryMetric       `json:"sfu_sampling_interval_seconds"`
	HostIntervalSeconds                       coreDeliveryMetric       `json:"host_sampling_interval_seconds"`
	IntervalsAligned                          string                   `json:"host_sfu_interval_alignment"`
	RTPIngressPackets                         coreDeliveryCounterDelta `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes                    coreDeliveryCounterDelta `json:"rtp_ingress_payload_bytes"`
	RTPForwardedPackets                       coreDeliveryCounterDelta `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes                  coreDeliveryCounterDelta `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDrops                             coreDeliveryCounterDelta `json:"rtp_queue_drops"`
	IngressPayloadBytesPerSecond              coreDeliveryMetric       `json:"ingress_payload_bytes_per_second"`
	ForwardedPayloadBytesPerSecond            coreDeliveryMetric       `json:"forwarded_payload_bytes_per_second"`
	ForwardedToIngressAmplification           coreDeliveryMetric       `json:"forwarded_to_ingress_amplification"`
	ForwardedPerActiveSubscriber              coreDeliveryMetric       `json:"forwarded_payload_bytes_per_second_per_active_subscriber"`
	ForwardedPerPublisher                     coreDeliveryMetric       `json:"forwarded_payload_bytes_per_second_per_active_publisher"`
	HostTransmitToForwardedPayload            coreDeliveryMetric       `json:"host_transmit_to_forwarded_payload_ratio"`
	HostTransmitMinusForwardedPayload         coreDeliveryMetric       `json:"host_transmit_minus_forwarded_payload_bytes_per_second"`
	ServerCPUPercentOfOneCore                 coreDeliveryMetric       `json:"server_cpu_percent_of_one_core"`
	PacketLoss                                coreDeliveryMetric       `json:"packet_loss_packets"`
	Retransmissions                           coreDeliveryMetric       `json:"retransmission_packets"`
	PerTrackForwarding                        coreDeliveryMetric       `json:"per_track_forwarding"`
	ReceiverFeedbackEligibleSubscriptionCount coreDeliveryMetric       `json:"receiver_feedback_eligible_subscription_count"`
	ReceiverReportFreshSubscriptionCount      coreDeliveryMetric       `json:"receiver_report_fresh_subscription_count"`
	ReceiverRTTFreshSubscriptionCount         coreDeliveryMetric       `json:"receiver_rtt_fresh_subscription_count"`
	ReceiverReportCoverageFraction            coreDeliveryMetric       `json:"receiver_report_coverage_fraction"`
	ReceiverRTTP50MS                          coreDeliveryMetric       `json:"receiver_rtt_p50_ms"`
	ReceiverRTTP95MS                          coreDeliveryMetric       `json:"receiver_rtt_p95_ms"`
	ReceiverLossP50Fraction                   coreDeliveryMetric       `json:"receiver_loss_p50_fraction"`
	ReceiverLossP95Fraction                   coreDeliveryMetric       `json:"receiver_loss_p95_fraction"`
	ReceiverLossMaxFraction                   coreDeliveryMetric       `json:"receiver_loss_max_fraction"`
	Rooms                                     []coreDeliveryRoomDelta  `json:"rooms"`
}

type coreDeliveryObservation struct {
	Schema             string                      `json:"schema"`
	EvidenceClass      coreEvidenceClass           `json:"evidence_class"`
	ObservedAt         time.Time                   `json:"observed_at_utc"`
	Endpoint           string                      `json:"endpoint"`
	SFU                coreSFUObservation          `json:"sfu"`
	Host               coreDeliveryHostObservation `json:"host"`
	MetricAvailability map[string]string           `json:"metric_availability"`
	Deltas             coreDeliveryDeltas          `json:"interval_metrics"`
	Entities           []coreEntity                `json:"entities"`
}

type coreDeliveryLedgerModel struct {
	EvidenceClass   coreEvidenceClass `json:"evidence_class"`
	EvidenceEventID string            `json:"evidence_event_id"`
	Entities        []coreEntity      `json:"entities"`
	Relations       []coreRelation    `json:"relations"`
	Limitations     []string          `json:"limitations"`
}

func runCoreObserveDeliveryCommand(args []string) error {
	fs := flag.NewFlagSet("core observe-delivery", flag.ContinueOnError)
	store := fs.String("store", filepath.Join("results", "hami-core-v0", "knowledge.jsonl"), "versioned Hami knowledge ledger")
	endpoint := fs.String("url", "http://127.0.0.1:8095/stats", "loopback browser-server stats endpoint")
	interval := fs.Duration("interval", 5*time.Second, "delay between samples")
	count := fs.Int("count", 10, "sample count (0 runs until interrupted; maximum 3600)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("core observe-delivery does not accept positional arguments")
	}
	if *interval < time.Second || *interval > 10*time.Minute {
		return errors.New("observe-delivery interval must be between 1s and 10m")
	}
	if *count < 0 || *count > 3600 {
		return errors.New("observe-delivery count must be between 0 and 3600")
	}

	ctx, stop := coreSignalContext()
	defer stop()
	adminKey := os.Getenv("HAMI_ADMIN_KEY")
	var previous *coreDeliveryObservation
	for sampleNumber := 0; *count == 0 || sampleNumber < *count; sampleNumber++ {
		sfu, available, err := observeCoreSFUWithAvailability(ctx, *endpoint, adminKey)
		if err != nil {
			return fmt.Errorf("observe local Hami-media SFU: %w", err)
		}
		host, err := observeCoreMachine(ctx, false)
		if err != nil {
			return fmt.Errorf("observe host delivery counters: %w", err)
		}
		observation := buildCoreDeliveryObservation(sfu, host, available, previous)
		evidence, err := appendCoreEvent(*store, "delivery_observation", "hami-core-delivery-observer/v1", observation)
		if err != nil {
			return fmt.Errorf("persist delivery observation: %w", err)
		}
		model := buildCoreDeliveryLedgerModel(observation, evidence.EventID)
		modelEvent, err := appendCoreEvent(*store, "delivery_observation_model", "hami-core-delivery-model/v1", model)
		if err != nil {
			return fmt.Errorf("persist delivery observation model: %w", err)
		}
		if err := writeCoreJSON(os.Stdout, struct {
			EventID      string                  `json:"event_id"`
			ModelEventID string                  `json:"model_event_id"`
			Observation  coreDeliveryObservation `json:"observation"`
		}{EventID: evidence.EventID, ModelEventID: modelEvent.EventID, Observation: observation}); err != nil {
			return err
		}
		previous = &observation
		if *count > 0 && sampleNumber+1 >= *count {
			break
		}
		timer := time.NewTimer(*interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func buildCoreDeliveryObservation(
	sfu coreSFUObservation,
	host coreObservation,
	available map[string]bool,
	previous *coreDeliveryObservation,
) coreDeliveryObservation {
	observation := coreDeliveryObservation{
		Schema:        "hami-delivery-economics-observation/v1",
		EvidenceClass: coreEvidenceReal,
		ObservedAt:    sfu.ObservedAt,
		Endpoint:      sfu.Endpoint,
		SFU:           sfu,
		MetricAvailability: map[string]string{
			"packet_loss":             "unavailable_packet_loss_counts_not_exposed_by_stats_api",
			"retransmissions":         "unavailable_stats_api_does_not_expose_retransmissions",
			"per_track_forwarding":    "unavailable_stats_api_exposes_room_aggregates_not_track_counters",
			"server_rss":              "unavailable_stats_api_exposes_heap_alloc_not_rss",
			"receiver_feedback_scope": "unavailable_stats_response_omitted_receiver_feedback",
		},
		Entities: []coreEntity{
			{ID: "hami-sfu", Kind: "media_server", Status: "observed", Attributes: map[string]string{"metrics_source": "authenticated_loopback_stats"}},
			{ID: "host-network", Kind: "host_network", Status: "observed", Attributes: map[string]string{"scope": "all_non_loopback_interfaces"}},
		},
	}
	for metricName, fieldNames := range map[string][]string{
		"active_room_count":                        {"active_rooms"},
		"rtp_ingress_packets":                      {"rtp_ingress_packets"},
		"rtp_ingress_payload_bytes":                {"rtp_ingress_payload_bytes"},
		"rtp_forwarded_packets":                    {"rtp_forwarded_packets"},
		"rtp_forwarded_payload_bytes":              {"rtp_forwarded_payload_bytes"},
		"rtp_queue_drops":                          {"rtp_queue_drops"},
		"rtp_queue_depth":                          {"rtp_queue_depth"},
		"publisher_count":                          {"publishers"},
		"subscriber_count":                         {"subscribers"},
		"process_heap_alloc_bytes":                 {"process_heap_alloc_bytes"},
		"process_cpu_seconds":                      {"process_cpu_seconds"},
		"receiver_feedback_eligible_subscriptions": {"receiver_feedback:eligible_subscriptions", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_report_fresh_subscriptions":      {"receiver_feedback:receiver_report_fresh_subscriptions", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_rtt_fresh_subscriptions":         {"receiver_feedback:receiver_rtt_fresh_subscriptions", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_rtt_p50_ms":                      {"receiver_feedback:receiver_rtt_p50_ms", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_rtt_p95_ms":                      {"receiver_feedback:receiver_rtt_p95_ms", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_loss_p50_fraction":               {"receiver_feedback:receiver_loss_p50_fraction", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_loss_p95_fraction":               {"receiver_feedback:receiver_loss_p95_fraction", "receiver_feedback:receiver_feedback_freshness_window_ms"},
		"receiver_loss_max_fraction":               {"receiver_feedback:receiver_loss_max_fraction", "receiver_feedback:receiver_feedback_freshness_window_ms"},
	} {
		status := "available_from_authenticated_hami_stats"
		for _, field := range fieldNames {
			if !available[field] {
				status = "unavailable_stats_response_omitted_" + field
				break
			}
		}
		observation.MetricAvailability[metricName] = status
	}
	if observation.MetricAvailability["rtp_ingress_payload_bytes"] == "available_from_authenticated_hami_stats" &&
		observation.MetricAvailability["rtp_forwarded_payload_bytes"] == "available_from_authenticated_hami_stats" {
		observation.MetricAvailability["rtp_payload_bytes"] = "available_from_authenticated_hami_stats"
	} else {
		observation.MetricAvailability["rtp_payload_bytes"] = "unavailable_one_or_more_payload_counters_missing"
	}
	if available["receiver_feedback:receiver_feedback_freshness_window_ms"] && sfu.ReceiverFeedback != nil && sfu.ReceiverFeedback.ReceiverFeedbackFreshnessWindowMS > 0 {
		observation.MetricAvailability["receiver_feedback_scope"] = "available_anonymized_adaptive_subscription_level_latest_values"
	}
	if len(host.NetworkInterfaces) == 0 {
		observation.MetricAvailability["per_interface_network"] = "unavailable_platform_reader_or_no_non_loopback_interfaces"
	} else if !allCoreNetworkInterfacesAvailable(host.NetworkInterfaces) {
		observation.MetricAvailability["per_interface_network"] = "partial_or_unavailable_interface_counters"
	} else {
		observation.MetricAvailability["per_interface_network"] = "available_interface_names_and_addresses_not_persisted"
	}
	roomMetricsAvailable := len(sfu.Rooms) >= sfu.ActiveRooms
	for _, room := range sfu.Rooms {
		for _, name := range []string{
			"rtp_ingress_packets", "rtp_ingress_payload_bytes",
			"rtp_forwarded_packets", "rtp_forwarded_payload_bytes", "rtp_queue_drops",
		} {
			roomMetricsAvailable = roomMetricsAvailable && available["room:"+room.RoomID+":"+name]
		}
	}
	if !roomMetricsAvailable {
		observation.MetricAvailability["per_room_forwarding"] = "partial_or_unavailable_stats_room_coverage"
	} else {
		observation.MetricAvailability["per_room_forwarding"] = "available_from_authenticated_hami_stats"
	}
	observation.Host = buildCoreDeliveryHostObservation(host, previous)
	observation.Deltas = buildCoreDeliveryDeltas(sfu, host, observation.Host, available, previous)
	for _, room := range sfu.Rooms {
		observation.Entities = append(observation.Entities, coreEntity{
			ID: "room:" + room.RoomID, Kind: "media_room", Status: "observed",
			Attributes: map[string]string{"room_id": room.RoomID},
		})
	}
	return observation
}

func allCoreNetworkInterfacesAvailable(interfaces []coreNetworkInterfaceCounter) bool {
	for _, current := range interfaces {
		if current.Status != "available" {
			return false
		}
	}
	return true
}

func buildCoreDeliveryHostObservation(host coreObservation, previous *coreDeliveryObservation) coreDeliveryHostObservation {
	result := coreDeliveryHostObservation{
		OS: host.OS, Architecture: host.Architecture,
		NetworkCountersObservedAt:     host.NetworkCountersAt,
		NetworkReceiveBytes:           unavailableCounter("bytes", "no previous host counter sample"),
		NetworkTransmitBytes:          unavailableCounter("bytes", "no previous host counter sample"),
		NetworkReceiveBytesDelta:      unavailableCounter("bytes", "no previous host counter sample"),
		NetworkTransmitBytesDelta:     unavailableCounter("bytes", "no previous host counter sample"),
		NetworkReceiveBytesPerSecond:  unavailableMetric("bytes/second", "no previous host counter sample"),
		NetworkTransmitBytesPerSecond: unavailableMetric("bytes/second", "no previous host counter sample"),
		NetworkInterfaces:             []coreDeliveryInterfaceObservation{},
		Measurements:                  selectedHostMeasurements(host.Measurements),
		NetworkIsHostWide:             true,
		NetworkIsHamiOnly:             false,
	}
	result.NetworkInterfaces = make([]coreDeliveryInterfaceObservation, 0, len(host.NetworkInterfaces))
	priorInterfaces := make(map[string]coreNetworkInterfaceCounter)
	interfaceIntervalsValid := previous != nil && len(previous.Host.NetworkInterfaces) == len(host.NetworkInterfaces)
	var previousHost coreDeliveryHostObservation
	if previous != nil {
		previousHost = previous.Host
	}
	for _, prior := range previousHost.NetworkInterfaces {
		priorInterfaces[prior.InterfaceID] = coreNetworkInterfaceCounter{
			InterfaceID: prior.InterfaceID, ReceiveBytes: prior.ReceiveBytes, TransmitBytes: prior.TransmitBytes,
			Status: prior.CounterStatus, name: prior.name,
		}
	}
	var receiveTotal, transmitTotal uint64
	totalValid := true
	for _, current := range host.NetworkInterfaces {
		item := coreDeliveryInterfaceObservation{
			InterfaceID:            current.InterfaceID,
			ReceiveBytes:           current.ReceiveBytes,
			TransmitBytes:          current.TransmitBytes,
			ReceiveBytesDelta:      unavailableCounter("bytes", "no previous interface counter sample"),
			TransmitBytesDelta:     unavailableCounter("bytes", "no previous interface counter sample"),
			ReceiveBytesPerSecond:  unavailableMetric("bytes/second", "no previous interface counter sample"),
			TransmitBytesPerSecond: unavailableMetric("bytes/second", "no previous interface counter sample"),
			CounterStatus:          current.Status,
			Reason:                 current.Reason,
			name:                   current.name,
		}
		if prior, ok := priorInterfaces[current.InterfaceID]; ok {
			if current.name != "" && prior.name != "" && current.name != prior.name {
				item.CounterStatus = "interface_recreated"
				item.Reason = "the anonymized interface slot refers to a different interface than the previous sample"
				interfaceIntervalsValid = false
			} else if current.ReceiveBytes < prior.ReceiveBytes || current.TransmitBytes < prior.TransmitBytes {
				item.CounterStatus = "counter_reset"
				item.Reason = "one or more cumulative interface counters decreased"
				interfaceIntervalsValid = false
			} else if current.Status == "available" {
				seconds := host.NetworkCountersAt.Sub(previous.Host.NetworkCountersObservedAt).Seconds()
				if previous != nil && seconds > 0 {
					item.CounterStatus = "available"
					item.ReceiveBytesDelta = counterDelta(prior.ReceiveBytes, current.ReceiveBytes, "bytes")
					item.TransmitBytesDelta = counterDelta(prior.TransmitBytes, current.TransmitBytes, "bytes")
					item.ReceiveBytesPerSecond = rateFromCounter(item.ReceiveBytesDelta, seconds)
					item.TransmitBytesPerSecond = rateFromCounter(item.TransmitBytesDelta, seconds)
				} else {
					interfaceIntervalsValid = false
				}
			}
		} else if previous != nil {
			item.CounterStatus = "new_interface"
			item.Reason = "interface has no matching previous counter sample"
			interfaceIntervalsValid = false
		}
		if current.Status != "available" || ^uint64(0)-receiveTotal < current.ReceiveBytes ||
			^uint64(0)-transmitTotal < current.TransmitBytes {
			totalValid = false
			interfaceIntervalsValid = false
		} else {
			receiveTotal += current.ReceiveBytes
			transmitTotal += current.TransmitBytes
		}
		result.NetworkInterfaces = append(result.NetworkInterfaces, item)
	}
	if totalValid && len(host.NetworkInterfaces) > 0 {
		result.NetworkReceiveBytes = counter(receiveTotal, "bytes")
		result.NetworkTransmitBytes = counter(transmitTotal, "bytes")
	}
	if previous != nil {
		priorRX, priorTX, err := sumDeliveryInterfaceBytes(previous.Host.NetworkInterfaces)
		currentRX, currentTX, currentErr := sumCurrentDeliveryInterfaceBytes(host.NetworkInterfaces)
		if err == nil && currentErr == nil && totalValid && interfaceIntervalsValid &&
			host.NetworkCountersAt.After(previous.Host.NetworkCountersObservedAt) {
			rxDelta := counterDelta(priorRX, currentRX, "bytes")
			txDelta := counterDelta(priorTX, currentTX, "bytes")
			result.NetworkReceiveBytesDelta = rxDelta
			result.NetworkTransmitBytesDelta = txDelta
			seconds := host.NetworkCountersAt.Sub(previous.Host.NetworkCountersObservedAt).Seconds()
			if rxDelta.Status == "available" {
				result.NetworkReceiveBytesPerSecond = metric(float64(*rxDelta.Value)/seconds, "bytes/second")
			} else {
				result.NetworkReceiveBytesPerSecond = unavailableMetric("bytes/second", rxDelta.Reason)
			}
			if txDelta.Status == "available" {
				result.NetworkTransmitBytesPerSecond = metric(float64(*txDelta.Value)/seconds, "bytes/second")
			} else {
				result.NetworkTransmitBytesPerSecond = unavailableMetric("bytes/second", txDelta.Reason)
			}
		} else {
			reason := "host interval is invalid, counter reset, interface set changed, or counters overflowed"
			result.NetworkReceiveBytesDelta = unavailableCounter("bytes", reason)
			result.NetworkTransmitBytesDelta = unavailableCounter("bytes", reason)
			result.NetworkReceiveBytesPerSecond = unavailableMetric("bytes/second", reason)
			result.NetworkTransmitBytesPerSecond = unavailableMetric("bytes/second", reason)
		}
	}
	return result
}

func buildCoreDeliveryDeltas(
	sfu coreSFUObservation,
	host coreObservation,
	hostDelivery coreDeliveryHostObservation,
	available map[string]bool,
	previous *coreDeliveryObservation,
) coreDeliveryDeltas {
	result := coreDeliveryDeltas{
		SFUIntervalSeconds:                        unavailableMetric("seconds", "first sample establishes cumulative counters only"),
		HostIntervalSeconds:                       unavailableMetric("seconds", "first sample establishes cumulative counters only"),
		IntervalsAligned:                          "unavailable_first_sample",
		RTPIngressPackets:                         unavailableCounter("packets", "first sample establishes cumulative counters only"),
		RTPIngressPayloadBytes:                    unavailableCounter("bytes", "first sample establishes cumulative counters only"),
		RTPForwardedPackets:                       unavailableCounter("packets", "first sample establishes cumulative counters only"),
		RTPForwardedPayloadBytes:                  unavailableCounter("bytes", "first sample establishes cumulative counters only"),
		RTPQueueDrops:                             unavailableCounter("packets", "first sample establishes cumulative counters only"),
		IngressPayloadBytesPerSecond:              unavailableMetric("bytes/second", "first sample establishes cumulative counters only"),
		ForwardedPayloadBytesPerSecond:            unavailableMetric("bytes/second", "first sample establishes cumulative counters only"),
		ForwardedToIngressAmplification:           unavailableMetric("ratio", "requires valid non-zero ingress payload-byte delta"),
		ForwardedPerActiveSubscriber:              unavailableMetric("bytes/second/subscriber", "requires a positive active subscriber count and valid interval"),
		ForwardedPerPublisher:                     unavailableMetric("bytes/second/publisher", "requires a positive active publisher count and valid interval"),
		HostTransmitToForwardedPayload:            unavailableMetric("ratio", "requires aligned host and SFU counter intervals"),
		HostTransmitMinusForwardedPayload:         unavailableMetric("bytes/second", "requires aligned host and SFU counter intervals"),
		ServerCPUPercentOfOneCore:                 unavailableMetric("percent", "requires two valid process CPU samples"),
		PacketLoss:                                unavailableMetric("packets", "stats API does not expose packet loss"),
		Retransmissions:                           unavailableMetric("packets", "stats API does not expose retransmissions"),
		PerTrackForwarding:                        unavailableMetric("status", "stats API exposes forwarding aggregates per room, not per track"),
		ReceiverFeedbackEligibleSubscriptionCount: unavailableMetric("subscriptions", "receiver feedback object or eligibility count unavailable"),
		ReceiverReportFreshSubscriptionCount:      unavailableMetric("subscriptions", "receiver feedback object or report count unavailable"),
		ReceiverRTTFreshSubscriptionCount:         unavailableMetric("subscriptions", "receiver feedback object or RTT count unavailable"),
		ReceiverReportCoverageFraction:            unavailableMetric("fraction", "requires authenticated feedback counts and positive eligible-subscription denominator"),
		ReceiverRTTP50MS:                          unavailableMetric("milliseconds", "no fresh valid RTT samples"),
		ReceiverRTTP95MS:                          unavailableMetric("milliseconds", "no fresh valid RTT samples"),
		ReceiverLossP50Fraction:                   unavailableMetric("fraction", "no fresh RTCP fraction-lost samples"),
		ReceiverLossP95Fraction:                   unavailableMetric("fraction", "no fresh RTCP fraction-lost samples"),
		ReceiverLossMaxFraction:                   unavailableMetric("fraction", "no fresh RTCP fraction-lost samples"),
		Rooms:                                     []coreDeliveryRoomDelta{},
	}
	if feedback := sfu.ReceiverFeedback; feedback != nil &&
		available["receiver_feedback:receiver_feedback_freshness_window_ms"] &&
		feedback.ReceiverFeedbackFreshnessWindowMS > 0 {
		if available["receiver_feedback:eligible_subscriptions"] {
			result.ReceiverFeedbackEligibleSubscriptionCount = metric(float64(feedback.EligibleSubscriptions), "subscriptions")
		}
		if available["receiver_feedback:receiver_report_fresh_subscriptions"] {
			result.ReceiverReportFreshSubscriptionCount = metric(float64(feedback.ReceiverReportFreshSubscriptions), "subscriptions")
			if feedback.EligibleSubscriptions > 0 {
				result.ReceiverReportCoverageFraction = metric(float64(feedback.ReceiverReportFreshSubscriptions)/float64(feedback.EligibleSubscriptions), "fraction")
			} else {
				result.ReceiverReportCoverageFraction = unavailableMetric("fraction", "there are no eligible adaptive subscriptions")
			}
		}
		if available["receiver_feedback:receiver_rtt_fresh_subscriptions"] {
			result.ReceiverRTTFreshSubscriptionCount = metric(float64(feedback.ReceiverRTTFreshSubscriptions), "subscriptions")
		}
		if available["receiver_feedback:receiver_rtt_p50_ms"] && feedback.ReceiverRTTP50MS != nil {
			result.ReceiverRTTP50MS = metric(*feedback.ReceiverRTTP50MS, "milliseconds")
		}
		if available["receiver_feedback:receiver_rtt_p95_ms"] && feedback.ReceiverRTTP95MS != nil {
			result.ReceiverRTTP95MS = metric(*feedback.ReceiverRTTP95MS, "milliseconds")
		}
		if available["receiver_feedback:receiver_loss_p50_fraction"] && feedback.ReceiverLossP50Fraction != nil {
			result.ReceiverLossP50Fraction = metric(*feedback.ReceiverLossP50Fraction, "fraction")
		}
		if available["receiver_feedback:receiver_loss_p95_fraction"] && feedback.ReceiverLossP95Fraction != nil {
			result.ReceiverLossP95Fraction = metric(*feedback.ReceiverLossP95Fraction, "fraction")
		}
		if available["receiver_feedback:receiver_loss_max_fraction"] && feedback.ReceiverLossMaxFraction != nil {
			result.ReceiverLossMaxFraction = metric(*feedback.ReceiverLossMaxFraction, "fraction")
		}
	}
	if previous == nil {
		return result
	}

	seconds := sfu.ObservedAt.Sub(previous.SFU.ObservedAt).Seconds()
	if seconds > 0 && finite(seconds) {
		result.SFUIntervalSeconds = metric(seconds, "seconds")
	} else {
		result.SFUIntervalSeconds = unavailableMetric("seconds", "SFU observation timestamp did not advance")
	}
	hostSeconds := host.NetworkCountersAt.Sub(previous.Host.NetworkCountersObservedAt).Seconds()
	if hostSeconds > 0 && finite(hostSeconds) {
		result.HostIntervalSeconds = metric(hostSeconds, "seconds")
	} else {
		result.HostIntervalSeconds = unavailableMetric("seconds", "host network counter timestamp did not advance")
	}
	result.IntervalsAligned = "unavailable_invalid_intervals"
	if seconds > 0 && hostSeconds > 0 {
		tolerance := math.Max(0.25, math.Max(seconds, hostSeconds)*0.1)
		if math.Abs(seconds-hostSeconds) <= tolerance {
			result.IntervalsAligned = "aligned_within_tolerance"
		} else {
			result.IntervalsAligned = "unaligned"
		}
	}

	result.RTPIngressPackets = deliveryCounterDelta(available, "rtp_ingress_packets", previous.SFU.RTPIngressPackets, sfu.RTPIngressPackets, "packets")
	result.RTPIngressPayloadBytes = deliveryCounterDelta(available, "rtp_ingress_payload_bytes", previous.SFU.RTPIngressPayloadBytes, sfu.RTPIngressPayloadBytes, "bytes")
	result.RTPForwardedPackets = deliveryCounterDelta(available, "rtp_forwarded_packets", previous.SFU.RTPForwardedPackets, sfu.RTPForwardedPackets, "packets")
	result.RTPForwardedPayloadBytes = deliveryCounterDelta(available, "rtp_forwarded_payload_bytes", previous.SFU.RTPForwardedPayloadBytes, sfu.RTPForwardedPayloadBytes, "bytes")
	result.RTPQueueDrops = deliveryCounterDelta(available, "rtp_queue_drops", previous.SFU.RTPQueueDrops, sfu.RTPQueueDrops, "packets")
	if seconds <= 0 {
		result.IngressPayloadBytesPerSecond = unavailableMetric("bytes/second", "SFU sampling interval is invalid")
		result.ForwardedPayloadBytesPerSecond = unavailableMetric("bytes/second", "SFU sampling interval is invalid")
	} else {
		result.IngressPayloadBytesPerSecond = rateFromCounter(result.RTPIngressPayloadBytes, seconds)
		result.ForwardedPayloadBytesPerSecond = rateFromCounter(result.RTPForwardedPayloadBytes, seconds)
	}
	result.ForwardedToIngressAmplification = ratioFromCounters(result.RTPForwardedPayloadBytes, result.RTPIngressPayloadBytes)
	if sfu.Subscribers > 0 {
		result.ForwardedPerActiveSubscriber = divideMetric(result.ForwardedPayloadBytesPerSecond, float64(sfu.Subscribers), "bytes/second/subscriber", "no active subscribers")
	} else {
		result.ForwardedPerActiveSubscriber = unavailableMetric("bytes/second/subscriber", "subscriber denominator is zero")
	}
	if sfu.Publishers > 0 {
		result.ForwardedPerPublisher = divideMetric(result.ForwardedPayloadBytesPerSecond, float64(sfu.Publishers), "bytes/second/publisher", "no active publishers")
	} else {
		result.ForwardedPerPublisher = unavailableMetric("bytes/second/publisher", "publisher denominator is zero")
	}
	if result.IntervalsAligned == "aligned_within_tolerance" {
		hostTxRate := hostDelivery.NetworkTransmitBytesPerSecond
		if hostTxRate.Status == "available" &&
			result.ForwardedPayloadBytesPerSecond.Status == "available" &&
			result.ForwardedPayloadBytesPerSecond.Value != nil {
			hostRate := hostTxRate.Value
			forwardedRate := result.ForwardedPayloadBytesPerSecond.Value
			if hostRate != nil && *forwardedRate > 0 {
				result.HostTransmitToForwardedPayload = metric(*hostRate / *forwardedRate, "ratio")
				result.HostTransmitMinusForwardedPayload = metric(*hostRate-*forwardedRate, "bytes/second")
			} else {
				result.HostTransmitToForwardedPayload = unavailableMetric("ratio", "forwarded payload throughput is zero or host rate unavailable")
				result.HostTransmitMinusForwardedPayload = unavailableMetric("bytes/second", "host or SFU rate unavailable")
			}
		} else {
			result.HostTransmitToForwardedPayload = unavailableMetric("ratio", "host or SFU counter delta is unavailable")
			result.HostTransmitMinusForwardedPayload = unavailableMetric("bytes/second", "host or SFU counter delta is unavailable")
		}
	} else {
		result.HostTransmitToForwardedPayload = unavailableMetric("ratio", "host and SFU sampling intervals are not aligned")
		result.HostTransmitMinusForwardedPayload = unavailableMetric("bytes/second", "host and SFU sampling intervals are not aligned")
	}
	if previous.SFU.ProcessCPUError != "" || sfu.ProcessCPUError != "" {
		result.ServerCPUPercentOfOneCore = unavailableMetric("percent", "server process CPU counter is unavailable")
	} else if sfu.ProcessCPUSeconds < previous.SFU.ProcessCPUSeconds {
		result.ServerCPUPercentOfOneCore = unavailableMetric("percent", "server process CPU counter decreased")
	} else if seconds > 0 {
		result.ServerCPUPercentOfOneCore = metric((sfu.ProcessCPUSeconds-previous.SFU.ProcessCPUSeconds)/seconds*100, "percent")
	}
	if !available["process_cpu_seconds"] {
		result.ServerCPUPercentOfOneCore = unavailableMetric("percent", "stats response omitted process CPU counter")
	}
	result.Rooms = buildCoreDeliveryRoomDeltas(previous.SFU.Rooms, sfu.Rooms, available)
	return result
}

func buildCoreDeliveryRoomDeltas(before, after []coreSFURoomObservation, available map[string]bool) []coreDeliveryRoomDelta {
	prior := make(map[string]coreSFURoomObservation, len(before))
	for _, room := range before {
		prior[room.RoomID] = room
	}
	result := make([]coreDeliveryRoomDelta, 0, len(after))
	for _, current := range after {
		old, ok := prior[current.RoomID]
		delta := coreDeliveryRoomDelta{RoomID: current.RoomID}
		if !ok {
			delta.RTPIngressPackets = unavailableCounter("packets", "room is new or absent from previous sample")
			delta.RTPIngressPayloadBytes = unavailableCounter("bytes", "room is new or absent from previous sample")
			delta.RTPForwardedPackets = unavailableCounter("packets", "room is new or absent from previous sample")
			delta.RTPForwardedPayloadBytes = unavailableCounter("bytes", "room is new or absent from previous sample")
			delta.RTPQueueDrops = unavailableCounter("packets", "room is new or absent from previous sample")
		} else {
			prefix := "room:" + current.RoomID + ":"
			delta.RTPIngressPackets = deliveryCounterDelta(available, prefix+"rtp_ingress_packets", old.RTPIngressPackets, current.RTPIngressPackets, "packets")
			delta.RTPIngressPayloadBytes = deliveryCounterDelta(available, prefix+"rtp_ingress_payload_bytes", old.RTPIngressPayloadBytes, current.RTPIngressPayloadBytes, "bytes")
			delta.RTPForwardedPackets = deliveryCounterDelta(available, prefix+"rtp_forwarded_packets", old.RTPForwardedPackets, current.RTPForwardedPackets, "packets")
			delta.RTPForwardedPayloadBytes = deliveryCounterDelta(available, prefix+"rtp_forwarded_payload_bytes", old.RTPForwardedPayloadBytes, current.RTPForwardedPayloadBytes, "bytes")
			delta.RTPQueueDrops = deliveryCounterDelta(available, prefix+"rtp_queue_drops", old.RTPQueueDrops, current.RTPQueueDrops, "packets")
		}
		result = append(result, delta)
	}
	return result
}

func buildCoreDeliveryLedgerModel(observation coreDeliveryObservation, evidenceID string) coreDeliveryLedgerModel {
	model := coreDeliveryLedgerModel{
		EvidenceClass:   observation.EvidenceClass,
		EvidenceEventID: evidenceID,
		Entities:        observation.Entities,
		Limitations: []string{
			"Host network counters include traffic from all host processes and are not Hami-only.",
			"Forwarded RTP payload bytes exclude RTP, UDP/IP, DTLS/SRTP, link, and retransmission overhead.",
			"Network-interface byte counters do not establish where packets were physically replicated.",
			"Packet loss, retransmissions, and per-track forwarding are unavailable from the current stats API.",
		},
	}
	model.Relations = []coreRelation{
		{From: "hami-sfu", Relation: "observed_on_host", To: "host-network", Layer: "host", Mechanism: "temporally_correlated_counters", Observation: "SFU payload counters and host-wide interface counters were sampled in separate read-only observations.", EvidenceID: evidenceID, Provenance: "authenticated loopback stats plus OS interface counters", EvidenceClass: string(observation.EvidenceClass), Confidence: 0.9, Limitations: []string{"Host counters include unrelated process traffic."}},
	}
	for _, room := range observation.SFU.Rooms {
		model.Relations = append(model.Relations, coreRelation{
			From: "hami-sfu", Relation: "forwards_media_for", To: "room:" + room.RoomID,
			Layer: "application", Mechanism: "SFU room aggregate counters",
			Observation: "Per-room cumulative RTP payload counters and queue metrics were read from the authenticated stats endpoint.",
			EvidenceID:  evidenceID, ObservedAt: observation.ObservedAt,
			Provenance: "Hami /stats endpoint", EvidenceClass: string(observation.EvidenceClass),
			Confidence: 1, Limitations: []string{"No per-track attribution is exposed."},
		})
	}
	return model
}

func coreNetworkInterfaceCountersFromMap(raw map[string]coreNetworkByteCounters) []coreNetworkInterfaceCounter {
	names := make([]string, 0, len(raw))
	for name := range raw {
		if name != "" && !isLoopbackInterfaceName(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	result := make([]coreNetworkInterfaceCounter, 0, len(names))
	for index, name := range names {
		counter := raw[name]
		result = append(result, coreNetworkInterfaceCounter{
			InterfaceID:   fmt.Sprintf("interface-%02d", index+1),
			ReceiveBytes:  counter.ReceiveBytes,
			TransmitBytes: counter.TransmitBytes,
			Status:        "available",
			name:          name,
		})
	}
	return result
}

func sumCoreNetworkCounters(interfaces []coreNetworkInterfaceCounter) (uint64, uint64, error) {
	var receive, transmit uint64
	for _, iface := range interfaces {
		if iface.Status != "available" {
			return 0, 0, errors.New("interface counter unavailable")
		}
		if math.MaxUint64-receive < iface.ReceiveBytes || math.MaxUint64-transmit < iface.TransmitBytes {
			return 0, 0, errors.New("interface counter sum overflow")
		}
		receive += iface.ReceiveBytes
		transmit += iface.TransmitBytes
	}
	if len(interfaces) == 0 {
		return 0, 0, errors.New("no interface counters available")
	}
	return receive, transmit, nil
}

func isLoopbackInterfaceName(name string) bool {
	return name == "lo" || name == "lo0"
}

func sumDeliveryInterfaceBytes(interfaces []coreDeliveryInterfaceObservation) (uint64, uint64, error) {
	var receive, transmit uint64
	for _, iface := range interfaces {
		if iface.CounterStatus == "" || iface.CounterStatus == "unavailable" || iface.CounterStatus == "inaccessible" {
			return 0, 0, errors.New("interface counter unavailable")
		}
		if math.MaxUint64-receive < iface.ReceiveBytes || math.MaxUint64-transmit < iface.TransmitBytes {
			return 0, 0, errors.New("interface counter sum overflow")
		}
		receive += iface.ReceiveBytes
		transmit += iface.TransmitBytes
	}
	if len(interfaces) == 0 {
		return 0, 0, errors.New("no interface counters available")
	}
	return receive, transmit, nil
}

func sumCurrentDeliveryInterfaceBytes(interfaces []coreNetworkInterfaceCounter) (uint64, uint64, error) {
	var receive, transmit uint64
	for _, iface := range interfaces {
		if iface.Status != "available" {
			return 0, 0, errors.New("interface counter unavailable")
		}
		if math.MaxUint64-receive < iface.ReceiveBytes || math.MaxUint64-transmit < iface.TransmitBytes {
			return 0, 0, errors.New("interface counter sum overflow")
		}
		receive += iface.ReceiveBytes
		transmit += iface.TransmitBytes
	}
	if len(interfaces) == 0 {
		return 0, 0, errors.New("no interface counters available")
	}
	return receive, transmit, nil
}

func selectedHostMeasurements(readings []coreReading) []coreReading {
	wanted := []struct {
		name string
		unit string
	}{
		{"system_cpu_utilization", "percent"},
		{"memory_available_bytes", "bytes"},
		{"memory_used_bytes", "bytes"},
		{"memory_pressure_level", "level"},
		{"swap_used_bytes", "bytes"},
		{"physical_memory_bytes", "bytes"},
		{"network_receive_bytes", "bytes"},
		{"network_transmit_bytes", "bytes"},
	}
	byName := make(map[string]coreReading, len(readings))
	for _, reading := range readings {
		byName[reading.Name] = reading
	}
	result := make([]coreReading, 0, len(wanted))
	for _, metric := range wanted {
		reading, ok := byName[metric.name]
		if !ok {
			reading = coreReading{
				Name: metric.name, Unit: metric.unit, Status: "unavailable",
				Source: "Hami Core host observation",
				Reason: "host platform reader did not report this metric",
			}
		}
		result = append(result, reading)
	}
	return result
}

func deliveryCounterDelta(available map[string]bool, key string, before, after uint64, unit string) coreDeliveryCounterDelta {
	if !available[key] {
		return unavailableCounter(unit, "required cumulative metric is absent from stats response")
	}
	return counterDelta(before, after, unit)
}

func counterDelta(before, after uint64, unit string) coreDeliveryCounterDelta {
	if after < before {
		return unavailableCounter(unit, "cumulative counter decreased; reset, restart, or rollover detected")
	}
	value := after - before
	return coreDeliveryCounterDelta{Value: &value, Unit: unit, Status: "available"}
}

func rateFromCounter(delta coreDeliveryCounterDelta, seconds float64) coreDeliveryMetric {
	if delta.Status != "available" || delta.Value == nil {
		return unavailableMetric("bytes/second", delta.Reason)
	}
	if seconds <= 0 || !finite(seconds) {
		return unavailableMetric("bytes/second", "sampling interval is invalid")
	}
	return metric(float64(*delta.Value)/seconds, "bytes/second")
}

func ratioFromCounters(numerator, denominator coreDeliveryCounterDelta) coreDeliveryMetric {
	if numerator.Status != "available" || denominator.Status != "available" ||
		numerator.Value == nil || denominator.Value == nil {
		return unavailableMetric("ratio", "one or both cumulative counter deltas are unavailable")
	}
	if *denominator.Value == 0 {
		return unavailableMetric("ratio", "ingress payload-byte delta is zero")
	}
	return metric(float64(*numerator.Value)/float64(*denominator.Value), "ratio")
}

func divideMetric(value coreDeliveryMetric, divisor float64, unit, zeroReason string) coreDeliveryMetric {
	if value.Status != "available" || value.Value == nil {
		return unavailableMetric(unit, value.Reason)
	}
	if divisor <= 0 {
		return unavailableMetric(unit, zeroReason)
	}
	return metric(*value.Value/divisor, unit)
}

func metric(value float64, unit string) coreDeliveryMetric {
	if !finite(value) {
		return unavailableMetric(unit, "derived value is not finite")
	}
	return coreDeliveryMetric{Value: &value, Unit: unit, Status: "available"}
}

func unavailableMetric(unit, reason string) coreDeliveryMetric {
	return coreDeliveryMetric{Unit: unit, Status: "unavailable", Reason: reason}
}

func counter(value uint64, unit string) coreDeliveryCounterDelta {
	return coreDeliveryCounterDelta{Value: &value, Unit: unit, Status: "available"}
}

func unavailableCounter(unit, reason string) coreDeliveryCounterDelta {
	return coreDeliveryCounterDelta{Unit: unit, Status: "unavailable", Reason: reason}
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func parseCoreLinuxNetworkInterfaceCounters(data string) ([]coreNetworkInterfaceCounter, error) {
	raw := make(map[string]coreNetworkByteCounters)
	lines := strings.Split(data, "\n")
	if len(lines) < 3 {
		return nil, errors.New("/proc/net/dev did not contain interface rows")
	}
	for _, line := range lines[2:] {
		name, counters, ok := strings.Cut(line, ":")
		if !ok {
			if strings.TrimSpace(line) != "" {
				return nil, errors.New("/proc/net/dev contained an interface row without a colon")
			}
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" || isLoopbackInterfaceName(name) {
			continue
		}
		fields := strings.Fields(counters)
		if len(fields) < 9 {
			return nil, fmt.Errorf("/proc/net/dev interface row for %q has fewer than 9 counters", name)
		}
		rx, rxErr := strconv.ParseUint(fields[0], 10, 64)
		tx, txErr := strconv.ParseUint(fields[8], 10, 64)
		if rxErr != nil || txErr != nil {
			return nil, fmt.Errorf("parse /proc/net/dev byte counters for %q: rx=%v tx=%v", name, rxErr, txErr)
		}
		if _, exists := raw[name]; exists {
			return nil, fmt.Errorf("/proc/net/dev repeated interface %q", name)
		}
		raw[name] = coreNetworkByteCounters{ReceiveBytes: rx, TransmitBytes: tx}
	}
	result := coreNetworkInterfaceCountersFromMap(raw)
	if len(result) == 0 {
		return nil, errors.New("/proc/net/dev exposed no non-loopback interface counters")
	}
	return result, nil
}

func parseCoreDarwinNetworkInterfaceCounters(data string) ([]coreNetworkInterfaceCounter, error) {
	raw := make(map[string]coreNetworkByteCounters)
	receiveIndex, transmitIndex := -1, -1
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		for index, field := range fields {
			switch strings.ToLower(field) {
			case "ibytes":
				receiveIndex = index
			case "obytes":
				transmitIndex = index
			}
		}
		if len(fields) < 3 || !hasCoreDarwinLinkAddress(fields) || isLoopbackInterfaceName(fields[0]) {
			continue
		}
		if receiveIndex < 0 || transmitIndex < 0 || len(fields) <= receiveIndex || len(fields) <= transmitIndex {
			return nil, fmt.Errorf("netstat link row for %q has no matching Ibytes/Obytes columns", fields[0])
		}
		rx, rxErr := strconv.ParseUint(fields[receiveIndex], 10, 64)
		tx, txErr := strconv.ParseUint(fields[transmitIndex], 10, 64)
		if rxErr != nil || txErr != nil {
			return nil, fmt.Errorf("parse netstat byte counters for %q: rx=%v tx=%v", fields[0], rxErr, txErr)
		}
		counter := raw[fields[0]]
		if math.MaxUint64-counter.ReceiveBytes < rx || math.MaxUint64-counter.TransmitBytes < tx {
			return nil, errors.New("netstat interface counter sum overflow")
		}
		counter.ReceiveBytes += rx
		counter.TransmitBytes += tx
		raw[fields[0]] = counter
	}
	result := coreNetworkInterfaceCountersFromMap(raw)
	if len(result) == 0 {
		return nil, errors.New("netstat returned no non-loopback link counters")
	}
	return result, nil
}

func hasCoreDarwinLinkAddress(fields []string) bool {
	for _, field := range fields {
		if strings.HasPrefix(field, "<Link#") {
			return true
		}
	}
	return false
}
