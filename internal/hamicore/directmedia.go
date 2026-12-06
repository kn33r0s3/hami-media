package hamicore

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	directMediaAlgorithmVersion                      = "hami-core-direct-media/v2"
	directMediaExperimentalAdmissionSamples          = 3
	directMediaExperimentalAdmissionInterval         = 5 * time.Second
	directMediaExperimentalMinAvailableBytes         = 4 << 30
	directMediaExperimentalMinRuntimeAvailableBytes  = 3 << 30
	directMediaExperimentalMinAdmissionCPUIdle       = 50
	directMediaExperimentalMinRuntimeCPUIdle         = 30
	directMediaExperimentalMaxReceivers              = 1
	directMediaExperimentalMaxSourceFrames           = 180
	directMediaExperimentalMaxFrameRate              = 30
	directMediaExperimentalMinEgressImprovementRatio = 0.10
)

type directMediaExperimentalSample struct {
	EventID                  string    `json:"event_id"`
	ObservedAt               time.Time `json:"observed_at_utc"`
	PressureLevel            *float64  `json:"memory_pressure_level"`
	PressureDelta            *float64  `json:"memory_pressure_level_delta,omitempty"`
	AvailableMemory          *float64  `json:"available_memory_bytes"`
	AvailableMemoryDelta     *float64  `json:"available_memory_bytes_delta,omitempty"`
	UsedMemory               *float64  `json:"used_memory_bytes"`
	CompressedStoredMemory   *float64  `json:"compressed_stored_memory_bytes"`
	CompressedOccupiedMemory *float64  `json:"compressed_occupied_memory_bytes"`
	SwapUsed                 *float64  `json:"swap_used_bytes"`
	SwapOutRate              *float64  `json:"swapouts_per_second"`
	SwapInRate               *float64  `json:"swapins_per_second"`
	PageInRate               *float64  `json:"pageins_per_second"`
	PageoutRate              *float64  `json:"pageouts_per_second"`
	CPUUtilization           *float64  `json:"system_cpu_utilization_percent"`
	CPUUtilizationDelta      *float64  `json:"system_cpu_utilization_delta_percent_points,omitempty"`
	CPUIdle                  *float64  `json:"system_cpu_idle_percent"`
	AvailableDisk            *float64  `json:"storage_available_bytes"`
	AdmissionPassed          []string  `json:"passed_conditions,omitempty"`
	AdmissionFailures        []string  `json:"failures,omitempty"`
	AdmissionUnknowns        []string  `json:"unknown_conditions,omitempty"`
}

type directMediaCoreDiscovery struct {
	AlgorithmVersion      string    `json:"algorithm_version"`
	Status                string    `json:"status"`
	Hypothesis            string    `json:"hypothesis"`
	HypothesisOrigin      string    `json:"hypothesis_origin"`
	EvidenceIDs           []string  `json:"evidence_ids"`
	WorkerContractEventID string    `json:"worker_contract_event_id,omitempty"`
	RecoveryEventID       string    `json:"recovery_event_id,omitempty"`
	ProtectedGate         string    `json:"protected_production_gate"`
	SelectedAction        string    `json:"selected_action"`
	Authorization         string    `json:"authorization"`
	ActualAction          string    `json:"actual_action"`
	Outcome               string    `json:"outcome"`
	ObservedAt            time.Time `json:"observed_at_utc"`
	Rationale             string    `json:"rationale"`
	Falsifier             string    `json:"falsifier"`
	Limitations           []string  `json:"limitations,omitempty"`
}

type directMediaWorkerContract struct {
	Schema                  string   `json:"schema"`
	Commands                []string `json:"commands"`
	Transports              []string `json:"transports,omitempty"`
	ReceiverSelfTestCommand string   `json:"receiver_self_test_command"`
}

type directMediaWorkerContractEvidence struct {
	Executable string                    `json:"executable"`
	SHA256     string                    `json:"sha256"`
	Contract   directMediaWorkerContract `json:"contract"`
	VerifiedAt time.Time                 `json:"verified_at_utc"`
}

type directMediaStartupFailureEvidence struct {
	CycleEventID          string `json:"cycle_event_id"`
	ResultsDirectory      string `json:"results_directory"`
	CycleFileSHA256       string `json:"cycle_file_sha256"`
	ReceiverStderrSHA256  string `json:"receiver_stderr_sha256"`
	Failure               string `json:"failure"`
	WorkerContractEventID string `json:"worker_contract_event_id"`
	ClassificationEventID string `json:"classification_event_id,omitempty"`
}

type directMediaExperimentalAdmission struct {
	Policy                 string                          `json:"policy"`
	Status                 string                          `json:"status"`
	Reason                 string                          `json:"reason,omitempty"`
	StartedAt              time.Time                       `json:"started_at_utc"`
	CompletedAt            time.Time                       `json:"completed_at_utc,omitempty"`
	WindowStatus           string                          `json:"stability_window_status"`
	NeedAnotherObservation bool                            `json:"need_another_observation"`
	RecoveryAvailable      bool                            `json:"recovery_available"`
	RecoveryReason         string                          `json:"recovery_reason"`
	UnknownConditions      []string                        `json:"unknown_conditions,omitempty"`
	MinimumAvailableBytes  uint64                          `json:"minimum_available_bytes"`
	MinimumCPUIdlePercent  float64                         `json:"minimum_cpu_idle_percent"`
	RequiredPressureLevel  float64                         `json:"required_memory_pressure_level"`
	RequiredSwapOutRate    float64                         `json:"required_swapout_rate_per_second"`
	MaximumReceivers       int                             `json:"maximum_receivers"`
	MaximumSourceFrames    int                             `json:"maximum_source_frames"`
	MaximumFrameRate       float64                         `json:"maximum_frame_rate"`
	Samples                []directMediaExperimentalSample `json:"samples"`
}

type directMediaResourceGuard struct {
	previous coreObservation
	store    string
}

type directMediaPacket struct {
	SequenceNumber uint16 `json:"sequence_number"`
	RTPTimestamp   uint32 `json:"rtp_timestamp"`
	Marker         bool   `json:"marker"`
	DatagramBytes  int    `json:"datagram_bytes"`
	PayloadBytes   int    `json:"payload_bytes"`
	AtUnixNano     int64  `json:"at_unix_nano"`
}

type directMediaUsage struct {
	PID         int     `json:"pid"`
	UserCPUMS   float64 `json:"user_cpu_ms"`
	SystemCPUMS float64 `json:"system_cpu_ms"`
	MaxRSSBytes uint64  `json:"max_rss_bytes"`
}

type directMediaPublisher struct {
	Role                  string              `json:"role"`
	StartedAt             time.Time           `json:"started_at_utc"`
	CompletedAt           time.Time           `json:"completed_at_utc"`
	Transport             string              `json:"transport"`
	SourceSHA256          string              `json:"source_sha256"`
	SourceBytes           uint64              `json:"source_bytes"`
	EncodedStreamSHA256   string              `json:"encoded_stream_sha256"`
	Frames                uint64              `json:"frames"`
	FrameRate             float64             `json:"frame_rate"`
	Packets               uint64              `json:"packets"`
	PayloadBytes          uint64              `json:"payload_bytes"`
	DatagramBytes         uint64              `json:"datagram_bytes"`
	EgressPackets         uint64              `json:"egress_packets"`
	EgressPayloadBytes    uint64              `json:"egress_payload_bytes"`
	Destinations          []string            `json:"destinations,omitempty"`
	TransmissionErrors    []string            `json:"transmission_errors,omitempty"`
	PacketRecords         []directMediaPacket `json:"packet_records"`
	Usage                 directMediaUsage    `json:"process_usage"`
	Interface             string              `json:"interface"`
	MulticastGroup        string              `json:"multicast_group"`
	Port                  int                 `json:"port"`
	TTL                   int                 `json:"ttl"`
	PacketizationIdentity string              `json:"packetization_identity"`
}

type directMediaReceiver struct {
	Role                string              `json:"role"`
	StartedAt           time.Time           `json:"started_at_utc"`
	CompletedAt         time.Time           `json:"completed_at_utc"`
	Transport           string              `json:"transport"`
	ReceiverID          string              `json:"receiver_id"`
	Interface           string              `json:"interface"`
	MulticastGroup      string              `json:"multicast_group"`
	Port                int                 `json:"port"`
	LocalAddress        string              `json:"local_address"`
	Packets             uint64              `json:"packets"`
	PayloadBytes        uint64              `json:"payload_bytes"`
	DatagramBytes       uint64              `json:"datagram_bytes"`
	Frames              uint64              `json:"frames"`
	ReconstructedNals   uint64              `json:"reconstructed_nals"`
	ReconstructedSHA256 string              `json:"reconstructed_sha256"`
	ReceiveErrors       []string            `json:"receive_errors,omitempty"`
	PacketRecords       []directMediaPacket `json:"packet_records"`
	Usage               directMediaUsage    `json:"process_usage"`
}

type directMediaInterfaceObservation struct {
	Name              string   `json:"name"`
	Index             int      `json:"index"`
	Flags             string   `json:"flags"`
	MulticastReported bool     `json:"multicast_reported"`
	HardwareAddress   string   `json:"hardware_address,omitempty"`
	Addresses         []string `json:"addresses"`
	ObservationSource string   `json:"observation_source"`
}

type directMediaInterfaceCounters struct {
	Status        string    `json:"status"`
	Interface     string    `json:"interface"`
	ObservedAt    time.Time `json:"observed_at_utc"`
	InputBytes    uint64    `json:"input_bytes,omitempty"`
	OutputBytes   uint64    `json:"output_bytes,omitempty"`
	InputPackets  uint64    `json:"input_packets,omitempty"`
	OutputPackets uint64    `json:"output_packets,omitempty"`
	Error         string    `json:"error,omitempty"`
}

type directMediaDelivery struct {
	ReceiverID            string           `json:"receiver_id"`
	ExpectedPackets       uint64           `json:"expected_packets"`
	ReceivedPackets       uint64           `json:"received_packets"`
	UniquePackets         uint64           `json:"unique_packets"`
	LostPackets           uint64           `json:"lost_packets"`
	DuplicatePackets      uint64           `json:"duplicate_packets"`
	ReorderedPackets      uint64           `json:"reordered_packets"`
	SequenceGaps          uint64           `json:"sequence_gaps"`
	ReceivedPayloadBytes  uint64           `json:"received_payload_bytes"`
	ReceivedDatagramBytes uint64           `json:"received_datagram_bytes"`
	MarkerFrames          uint64           `json:"marker_frames"`
	EncodedHashMatches    bool             `json:"encoded_hash_matches"`
	DecodedFrames         uint64           `json:"decoded_frames"`
	DecodedFrameHash      string           `json:"decoded_frame_hash,omitempty"`
	DecodedHashMatches    bool             `json:"decoded_hash_matches"`
	DecodeStatus          string           `json:"decode_status"`
	MeanLatencyMS         float64          `json:"mean_latency_ms,omitempty"`
	P95LatencyMS          float64          `json:"p95_latency_ms,omitempty"`
	P99LatencyMS          float64          `json:"p99_latency_ms,omitempty"`
	MeanJitterMS          float64          `json:"mean_jitter_ms,omitempty"`
	ReceiverUsage         directMediaUsage `json:"receiver_usage"`
	ReconstructedSHA256   string           `json:"reconstructed_sha256"`
	ReceiveErrors         []string         `json:"receive_errors,omitempty"`
}

type directMediaSFUViewer struct {
	Received struct {
		PacketsReceived          uint64 `json:"packets_received"`
		BytesReceived            uint64 `json:"bytes_received"`
		RTPDatagramBytesReceived uint64 `json:"rtp_datagram_bytes_received"`
	} `json:"rtp_received"`
	RTPForwarding struct {
		TrackSourcePacketsRead uint64 `json:"track_source_packets_read"`
		FanoutConsidered       uint64 `json:"fanout_considered"`
		WriteSucceeded         uint64 `json:"write_succeeded"`
		WriteErrors            uint64 `json:"write_errors"`
		QueueDropped           uint64 `json:"queue_dropped"`
	} `json:"rtp_forwarding"`
	PeerConnection             string `json:"peer_connection_state"`
	OnlyRequestedTrackReceived bool   `json:"only_requested_track_received"`
	Latency                    *struct {
		Frames    uint64 `json:"frames"`
		Unmatched uint64 `json:"unmatched"`
		P95Nanos  int64  `json:"p95_ns"`
		P99Nanos  int64  `json:"p99_ns"`
		PassP95   bool   `json:"pass_p95"`
		PassP99   bool   `json:"pass_p99"`
	} `json:"latency,omitempty"`
}

type directMediaSFUResult struct {
	EvidenceType       string                 `json:"evidence_type"`
	LocalOnly          bool                   `json:"local_only"`
	PublisherState     string                 `json:"publisher_peer_connection_state"`
	MediaDurationMS    int64                  `json:"media_duration_ms"`
	VideoFramesSent    uint64                 `json:"video_frames_sent"`
	LatencyPending     uint64                 `json:"latency_pending_deliveries"`
	UnauthorizedDenied bool                   `json:"unauthorized_subscription_denied"`
	RTPWriteErrors     uint64                 `json:"rtp_write_errors"`
	Viewers            []directMediaSFUViewer `json:"viewers"`
	CleanupVerified    bool                   `json:"cleanup_verified"`
	MeasurementPass    *bool                  `json:"measurement_pass"`
	ForwardingErrors   []string               `json:"forwarding_errors"`
	ProcessUsage       directMediaUsage       `json:"process_usage"`
	ProcessUsageError  string                 `json:"process_usage_error,omitempty"`
	Error              string                 `json:"error,omitempty"`
}

type directMediaSFUTrial struct {
	ReceiverCount            int                          `json:"receiver_count"`
	Status                   string                       `json:"status"`
	Result                   *directMediaSFUResult        `json:"result,omitempty"`
	BoundedQualityPass       bool                         `json:"bounded_local_quality_pass"`
	SourcePacketsExpected    uint64                       `json:"source_packets_expected"`
	ApplicationPayloadBytes  uint64                       `json:"application_payload_bytes"`
	ApplicationRTPBytes      uint64                       `json:"application_rtp_bytes"`
	TrackSourcePacketsRead   uint64                       `json:"track_source_packets_read"`
	SourcePacketCountMatches bool                         `json:"source_packet_count_matches"`
	ViewerPackets            uint64                       `json:"viewer_packets"`
	ViewerDecodedFrames      string                       `json:"viewer_decoded_frames_status"`
	InterfaceBefore          directMediaInterfaceCounters `json:"interface_before"`
	InterfaceAfter           directMediaInterfaceCounters `json:"interface_after"`
	InterfaceInputDelta      uint64                       `json:"interface_input_delta_bytes"`
	InterfaceOutputDelta     uint64                       `json:"interface_output_delta_bytes"`
	ProcessUsage             *directMediaUsage            `json:"sfu_process_usage,omitempty"`
	Error                    string                       `json:"error,omitempty"`
}

type directMediaTrial struct {
	ReceiverCount        int                          `json:"receiver_count"`
	Interface            string                       `json:"interface"`
	MulticastGroup       string                       `json:"multicast_group"`
	Port                 int                          `json:"port"`
	TTL                  int                          `json:"ttl"`
	StartedAt            time.Time                    `json:"started_at_utc"`
	CompletedAt          time.Time                    `json:"completed_at_utc"`
	SourceSHA256         string                       `json:"source_sha256"`
	EncodedStreamSHA256  string                       `json:"encoded_stream_sha256"`
	Publisher            directMediaPublisher         `json:"publisher"`
	Receivers            []directMediaDelivery        `json:"receivers"`
	InterfaceBefore      directMediaInterfaceCounters `json:"interface_before"`
	InterfaceAfter       directMediaInterfaceCounters `json:"interface_after"`
	InterfaceInputDelta  uint64                       `json:"interface_input_delta_bytes"`
	InterfaceOutputDelta uint64                       `json:"interface_output_delta_bytes"`
	CleanupVerified      bool                         `json:"cleanup_verified"`
	SFU                  directMediaSFUTrial          `json:"matched_sfu"`
	Failure              string                       `json:"failure,omitempty"`
}

type directMediaCycle struct {
	SchemaVersion          int                               `json:"schema_version"`
	AlgorithmVersion       string                            `json:"algorithm_version"`
	StartedAt              time.Time                         `json:"started_at_utc"`
	CompletedAt            time.Time                         `json:"completed_at_utc"`
	Hypothesis             string                            `json:"hypothesis"`
	HypothesisOrigin       string                            `json:"hypothesis_origin"`
	Authorization          map[string]any                    `json:"authorization"`
	SourcePath             string                            `json:"source_path"`
	SourceSHA256           string                            `json:"source_sha256"`
	SourceBytes            int64                             `json:"source_bytes"`
	FrameRate              float64                           `json:"frame_rate"`
	SourceDecodedFrames    uint64                            `json:"source_decoded_frames"`
	SourceDecodedFrameHash string                            `json:"source_decoded_frame_hash,omitempty"`
	ExperimentalAdmission  *directMediaExperimentalAdmission `json:"experimental_admission,omitempty"`
	MachineObservationID   string                            `json:"machine_observation_event_id,omitempty"`
	MachineModelEventID    string                            `json:"machine_model_event_id,omitempty"`
	DiscoveryEventID       string                            `json:"discovery_event_id,omitempty"`
	CoreDiscovery          *directMediaCoreDiscovery         `json:"core_discovery,omitempty"`
	SourceRevision         string                            `json:"source_revision"`
	WorkingTreeDirty       bool                              `json:"working_tree_dirty"`
	ExecutableSHA256       string                            `json:"executable_sha256"`
	MediaWorkerExecutable  string                            `json:"media_worker_executable"`
	MediaWorkerSHA256      string                            `json:"media_worker_sha256"`
	Decoder                string                            `json:"decoder"`
	Interface              directMediaInterfaceObservation   `json:"network_interface"`
	ReceiverCounts         []int                             `json:"receiver_counts"`
	Trials                 []directMediaTrial                `json:"trials"`
	Outcome                string                            `json:"outcome"`
	NextInvestigation      string                            `json:"next_investigation"`
	ObservationWallMS      float64                           `json:"observation_wall_ms"`
	ObservationAllocB      uint64                            `json:"observation_alloc_bytes"`
	Limitations            []string                          `json:"limitations"`
	ResultsDirectory       string                            `json:"results_directory"`
	LedgerStore            string                            `json:"ledger_store"`
	LedgerEvents           []coreLedgerEvent                 `json:"ledger_events,omitempty"`
}

func deriveCoreDirectMediaCanary(
	events []coreLedgerEvent,
	admission directMediaExperimentalAdmission,
	workerContractEventID string,
	recovery *directMediaStartupFailureEvidence,
) directMediaCoreDiscovery {
	discovery := directMediaCoreDiscovery{
		AlgorithmVersion: directMediaAlgorithmVersion,
		Status:           "refused",
		HypothesisOrigin: "hami_core_runtime_evidence_rule",
		SelectedAction:   "none",
		ActualAction:     "none",
		Outcome:          "no_action",
		ObservedAt:       time.Now().UTC(),
		Falsifier:        "Refuse or stop if any current admission metric is unavailable/outside its bound, the runtime watchdog trips, media integrity fails, or managed-child cleanup cannot be verified.",
		Limitations: []string{
			"Loopback observations do not measure Wi-Fi airtime or physical-radio behavior.",
			"Process RSS and loopback counters do not identify unmanaged application ownership or electrical-level events.",
		},
	}
	discovery.WorkerContractEventID = workerContractEventID
	if !directMediaHasWorkerContractEvent(events, workerContractEventID) {
		discovery.Rationale = "Core refused because the compatible media-worker contract was not recorded before discovery."
		return discovery
	}
	if admission.Status != "admitted" || len(admission.Samples) != directMediaExperimentalAdmissionSamples {
		discovery.Rationale = "Core requires a complete three-sample admission before selecting a canary."
		return discovery
	}
	minimumAvailable := math.MaxFloat64
	minimumCPUIdle := math.MaxFloat64
	for index, sample := range admission.Samples {
		if sample.EventID == "" || sample.PressureLevel == nil || *sample.PressureLevel != coreResourceNormalPressureLevel ||
			sample.AvailableMemory == nil || *sample.AvailableMemory < float64(directMediaExperimentalMinAvailableBytes) ||
			sample.CPUIdle == nil || *sample.CPUIdle < directMediaExperimentalMinAdmissionCPUIdle ||
			sample.AvailableDisk == nil || *sample.AvailableDisk < float64(coreResourceMinFreeDiskBytes) {
			discovery.Rationale = "Core refused because a repeated admission sample lacked or failed a required pressure, memory, CPU, or disk observation."
			return discovery
		}
		if index > 0 && (sample.SwapOutRate == nil || *sample.SwapOutRate > 0 ||
			sample.SwapInRate == nil || sample.PageoutRate == nil) {
			discovery.Rationale = "Core refused because active swap-out or interval paging telemetry was unavailable or unsafe."
			return discovery
		}
		if *sample.AvailableMemory < minimumAvailable {
			minimumAvailable = *sample.AvailableMemory
		}
		if *sample.CPUIdle < minimumCPUIdle {
			minimumCPUIdle = *sample.CPUIdle
		}
		discovery.EvidenceIDs = append(discovery.EvidenceIDs, sample.EventID)
	}

	var priorCycleEvent *coreLedgerEvent
	var priorCycle struct {
		Outcome          string `json:"outcome"`
		ResultsDirectory string `json:"results_directory"`
	}
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].EventType != "direct_media_cycle" {
			continue
		}
		if err := json.Unmarshal(events[index].Payload, &priorCycle); err != nil {
			discovery.Rationale = "Core refused because the latest direct-media cycle could not be decoded."
			return discovery
		}
		priorCycleEvent = &events[index]
		break
	}
	if priorCycleEvent == nil || priorCycle.ResultsDirectory == "" {
		discovery.Rationale = "Core found no recent direct-media cycle to justify a bounded repeat."
		return discovery
	}
	if priorCycle.Outcome == "incomplete" {
		if recovery == nil || recovery.CycleEventID != priorCycleEvent.EventID ||
			recovery.WorkerContractEventID != workerContractEventID ||
			recovery.ClassificationEventID == "" ||
			!directMediaHasRecoveryEvent(events, recovery) {
			discovery.Rationale = "Core refused because the latest incomplete cycle is not a verified pre-media worker-command mismatch."
			return discovery
		}
		discovery.RecoveryEventID = recovery.ClassificationEventID
		discovery.EvidenceIDs = append(discovery.EvidenceIDs, recovery.ClassificationEventID)
	} else if priorCycle.Outcome != "experimental_candidate_rejected_resource_stop" {
		discovery.Rationale = "Core found no recent resource-stopped direct-media cycle; only one verified pre-media worker-command mismatch may be retried."
		return discovery
	}
	discovery.EvidenceIDs = append(discovery.EvidenceIDs, priorCycleEvent.EventID)
	resourceStopEvent := priorCycleEvent
	if priorCycle.Outcome == "incomplete" {
		resourceStopEvent = nil
		for index := len(events) - 1; index >= 0; index-- {
			event := &events[index]
			if event.EventType != "direct_media_cycle" || event.EventID == priorCycleEvent.EventID {
				continue
			}
			var olderCycle struct {
				Outcome          string `json:"outcome"`
				ResultsDirectory string `json:"results_directory"`
			}
			if err := json.Unmarshal(event.Payload, &olderCycle); err != nil {
				discovery.Rationale = "Core refused because an earlier direct-media cycle could not be decoded."
				return discovery
			}
			if olderCycle.Outcome != "experimental_candidate_rejected_resource_stop" ||
				olderCycle.ResultsDirectory == "" {
				discovery.Rationale = "Core found no immediately preceding resource-stopped cycle before the verified startup failure."
				return discovery
			}
			resourceStopEvent = event
			priorCycle = olderCycle
			break
		}
		if resourceStopEvent == nil {
			discovery.Rationale = "Core found no immediately preceding resource-stopped cycle before the verified startup failure."
			return discovery
		}
		discovery.EvidenceIDs = append(discovery.EvidenceIDs, resourceStopEvent.EventID)
	}
	var priorTrialEvent *coreLedgerEvent
	var priorTrial struct {
		ReceiverCount   int                   `json:"receiver_count"`
		CleanupVerified bool                  `json:"cleanup_verified"`
		Receivers       []directMediaDelivery `json:"receivers"`
		SFU             directMediaSFUTrial   `json:"matched_sfu"`
	}
	for index := len(events) - 1; index >= 0; index-- {
		event := &events[index]
		if event.EventType != "direct_media_trial" {
			continue
		}
		var metadata struct {
			ResultsDirectory string `json:"results_directory"`
		}
		if json.Unmarshal(event.Payload, &metadata) != nil || metadata.ResultsDirectory != priorCycle.ResultsDirectory {
			continue
		}
		if err := json.Unmarshal(event.Payload, &priorTrial); err != nil {
			continue
		}
		priorTrialEvent = event
		break
	}
	if priorTrialEvent == nil || priorTrial.ReceiverCount != 1 || !priorTrial.CleanupVerified ||
		priorTrial.SFU.Status != "aborted_resource_watchdog" || len(priorTrial.Receivers) != 1 {
		discovery.Rationale = "Core found no verified one-receiver delivery and owned-child cleanup from the preceding resource-stopped cycle."
		return discovery
	}
	receiver := priorTrial.Receivers[0]
	if receiver.LostPackets != 0 || receiver.DuplicatePackets != 0 || receiver.ReorderedPackets != 0 ||
		!receiver.EncodedHashMatches || !receiver.DecodedHashMatches || receiver.DecodedFrames == 0 {
		discovery.Rationale = "Core refused because the previous one-receiver multicast result did not preserve packet and decoded-frame integrity."
		return discovery
	}
	discovery.EvidenceIDs = append(discovery.EvidenceIDs, priorTrialEvent.EventID)
	latestSample := admission.Samples[len(admission.Samples)-1]
	switch {
	case latestSample.SwapUsed == nil:
		discovery.ProtectedGate = "unknown: used swap telemetry unavailable"
	case *latestSample.SwapUsed > coreResourceMaxUsedSwapBytes:
		discovery.ProtectedGate = "blocked: used swap exceeds the existing 512 MiB stop rule"
	default:
		discovery.ProtectedGate = "meets the existing used-swap threshold"
	}
	swapUsedGiB := 0.0
	if latestSample.SwapUsed != nil {
		swapUsedGiB = *latestSample.SwapUsed / float64(uint64(1)<<30)
	}
	discovery.Status = "selected"
	discovery.Hypothesis = fmt.Sprintf(
		"Historical swap occupancy (%.2f GiB) is blocking the protected production gate, but the prior one-receiver multicast arm preserved all %d packets and %d decoded frames; the SFU arm was stopped by its CPU watchdog. Three new NORMAL-pressure samples retain at least %.2f GiB available memory and %.2f%% CPU idle, with zero swap-outs and measured swap-in/page-out rates. A fresh one-receiver matched loopback canary may therefore run safely without changing the production gate.",
		swapUsedGiB,
		receiver.ReceivedPackets,
		receiver.DecodedFrames,
		minimumAvailable/float64(uint64(1)<<30),
		minimumCPUIdle,
	)
	if recovery != nil {
		discovery.Hypothesis += " The immediately preceding attempt produced no media because its standalone executable lacked the receiver command; this single retry uses a separately verified worker that advertises both required commands."
	}
	discovery.SelectedAction = "run one matched loopback receiver canary; do not extend fan-out in this cycle"
	discovery.ActualAction = "Core-managed canary selected; pending execution"
	discovery.Outcome = "selected_pending_execution"
	discovery.ProtectedGate += "; bounded-local policy separately passed all three admission samples"
	discovery.Rationale = "Core correlated the prior event-linked packet/decode success and watchdog stop with fresh repeated machine observations. It selected one receiver only; historical swap occupancy is not treated as active swap-out evidence, and no unmanaged process or production policy is changed."
	discovery.Rationale = "Core correlated prior event-linked packet/decode success and watchdog-stop evidence with fresh repeated machine observations. It selected one receiver only; historical swap occupancy remains distinct from active pressure, and no unmanaged process or production policy is changed."
	if recovery != nil {
		discovery.Rationale += " The immediately preceding incomplete cycle was classified as a pre-media command-contract failure: its preserved receiver stderr named the unsupported command, and its publisher, receiver, and SFU records show zero media work. The current worker contract has now been verified and recorded, so Core selected exactly one bounded retry."
	}
	evidenceIDs := []string{priorCycleEvent.EventID, priorTrialEvent.EventID, workerContractEventID}
	if resourceStopEvent.EventID != priorCycleEvent.EventID {
		evidenceIDs = append(evidenceIDs, resourceStopEvent.EventID)
	}
	discovery.EvidenceIDs = append(evidenceIDs,
		admission.Samples[0].EventID, admission.Samples[1].EventID, admission.Samples[2].EventID)
	if recovery != nil {
		discovery.EvidenceIDs = append(discovery.EvidenceIDs, recovery.ClassificationEventID)
	}
	return discovery
}

func directMediaHasWorkerContractEvent(events []coreLedgerEvent, eventID string) bool {
	if eventID == "" {
		return false
	}
	for _, event := range events {
		if event.EventID != eventID || event.EventType != "direct_media_worker_contract" {
			continue
		}
		var evidence directMediaWorkerContractEvidence
		if json.Unmarshal(event.Payload, &evidence) != nil {
			return false
		}
		return evidence.Executable != "" && evidence.SHA256 != "" && !evidence.VerifiedAt.IsZero() &&
			evidence.Contract.Schema == "hami-media-direct-media-worker/v1" &&
			evidence.Contract.ReceiverSelfTestCommand == "--self-test" &&
			containsDirectMediaCommand(evidence.Contract.Commands, "direct-media-publish") &&
			containsDirectMediaCommand(evidence.Contract.Commands, "direct-media-receive")
	}
	return false
}

func directMediaHasRecoveryEvent(events []coreLedgerEvent, recovery *directMediaStartupFailureEvidence) bool {
	for _, event := range events {
		if event.EventID != recovery.ClassificationEventID ||
			event.EventType != "direct_media_startup_failure_classification" {
			continue
		}
		var evidence directMediaStartupFailureEvidence
		if json.Unmarshal(event.Payload, &evidence) != nil {
			return false
		}
		return evidence.CycleEventID == recovery.CycleEventID &&
			evidence.ResultsDirectory == recovery.ResultsDirectory &&
			evidence.CycleFileSHA256 == recovery.CycleFileSHA256 &&
			evidence.ReceiverStderrSHA256 == recovery.ReceiverStderrSHA256 &&
			evidence.Failure == recovery.Failure &&
			evidence.WorkerContractEventID == recovery.WorkerContractEventID
	}
	return false
}

func containsDirectMediaCommand(commands []string, required string) bool {
	for _, command := range commands {
		if command == required {
			return true
		}
	}
	return false
}

func directMediaClassifyKnownWorkerMismatch(
	events []coreLedgerEvent,
	resultsRoot string,
	workerContractEventID string,
) (*directMediaStartupFailureEvidence, error) {
	var latest *coreLedgerEvent
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].EventType == "direct_media_cycle" {
			latest = &events[index]
			break
		}
	}
	if latest == nil || !directMediaHasWorkerContractEvent(events, workerContractEventID) {
		return nil, nil
	}
	var metadata struct {
		Outcome          string `json:"outcome"`
		ResultsDirectory string `json:"results_directory"`
	}
	if err := json.Unmarshal(latest.Payload, &metadata); err != nil {
		return nil, fmt.Errorf("decode latest direct-media cycle for startup-failure classification: %w", err)
	}
	if metadata.Outcome != "incomplete" || metadata.ResultsDirectory == "" ||
		!directMediaPathIsWithin(metadata.ResultsDirectory, resultsRoot) {
		return nil, nil
	}
	cyclePath := filepath.Join(metadata.ResultsDirectory, "cycle.json")
	if !directMediaPathIsWithin(cyclePath, resultsRoot) {
		return nil, nil
	}
	cycleBytes, err := os.ReadFile(cyclePath)
	if err != nil {
		return nil, fmt.Errorf("read latest incomplete direct-media cycle evidence: %w", err)
	}
	var cycle directMediaCycle
	if err := json.Unmarshal(cycleBytes, &cycle); err != nil {
		return nil, fmt.Errorf("decode latest incomplete direct-media cycle evidence: %w", err)
	}
	if cycle.Outcome != "incomplete" || filepath.Clean(cycle.ResultsDirectory) != filepath.Clean(metadata.ResultsDirectory) ||
		len(cycle.Trials) != 1 {
		return nil, nil
	}
	trial := cycle.Trials[0]
	expectedFailure := "receiver 1 failed before readiness: EOF"
	if trial.ReceiverCount != 1 || trial.Failure != expectedFailure || trial.Publisher.Packets != 0 ||
		trial.Publisher.Frames != 0 || len(trial.Receivers) != 0 || trial.SFU.Status != "" {
		return nil, nil
	}
	stderrPath := filepath.Join(metadata.ResultsDirectory, "multicast-rx-01", "receiver-01", "receiver.stderr.log")
	if !directMediaPathIsWithin(stderrPath, resultsRoot) {
		return nil, nil
	}
	stderr, err := os.ReadFile(stderrPath)
	if err != nil {
		return nil, fmt.Errorf("read preserved receiver startup stderr: %w", err)
	}
	if !strings.Contains(string(stderr), `unknown core command "direct-media-receive"`) {
		return nil, nil
	}
	cycleHash := sha256.Sum256(cycleBytes)
	stderrHash := sha256.Sum256(stderr)
	return &directMediaStartupFailureEvidence{
		CycleEventID:          latest.EventID,
		ResultsDirectory:      metadata.ResultsDirectory,
		CycleFileSHA256:       hex.EncodeToString(cycleHash[:]),
		ReceiverStderrSHA256:  hex.EncodeToString(stderrHash[:]),
		Failure:               expectedFailure,
		WorkerContractEventID: workerContractEventID,
	}, nil
}

func directMediaPathIsWithin(path, root string) bool {
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(pathAbs)
	if err != nil {
		return false
	}
	realRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(realRoot, realPath)
	return err == nil && relative != "." && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func directMediaExperimentalFailures(
	observation coreObservation,
	requireSwapRate bool,
	minimumAvailableBytes uint64,
	minimumCPUIdle float64,
) []string {
	var failures []string
	if observation.OS != "darwin" {
		failures = append(failures, "experimental policy requires macOS memory-pressure telemetry")
	}
	pressure := coreReadingValue(observation.Measurements, "memory_pressure_level")
	if pressure == nil {
		failures = append(failures, "memory pressure is unavailable")
	} else if *pressure != coreResourceNormalPressureLevel {
		failures = append(failures, fmt.Sprintf("memory pressure level %.0f is not NORMAL", *pressure))
	}
	available := coreReadingValue(observation.Measurements, "memory_available_bytes")
	if available == nil {
		failures = append(failures, "available memory is unavailable")
	} else if *available < float64(minimumAvailableBytes) {
		failures = append(failures, fmt.Sprintf("available memory %.0f bytes is below %d bytes", *available, minimumAvailableBytes))
	}
	if requireSwapRate {
		swapOutRate := coreReadingValue(observation.Measurements, "swapouts_per_second")
		if swapOutRate == nil {
			failures = append(failures, "swap-out rate is unavailable")
		} else if *swapOutRate > 0 {
			failures = append(failures, fmt.Sprintf("swap-outs are increasing at %.3f pages/second", *swapOutRate))
		}
	}
	cpuIdle := coreReadingValue(observation.Measurements, "system_cpu_idle_percent")
	if cpuIdle == nil {
		failures = append(failures, "system CPU idle is unavailable")
	} else if *cpuIdle < minimumCPUIdle {
		failures = append(failures, fmt.Sprintf("system CPU idle %.2f%% is below %.2f%%", *cpuIdle, minimumCPUIdle))
	}
	diskAvailable := coreReadingValue(observation.Measurements, "storage_available_bytes")
	if diskAvailable == nil {
		failures = append(failures, "available disk space is unavailable")
	} else if *diskAvailable < float64(coreResourceMinFreeDiskBytes) {
		failures = append(failures, fmt.Sprintf("available disk %.0f bytes is below %d bytes", *diskAvailable, coreResourceMinFreeDiskBytes))
	}
	return failures
}

func directMediaObservationSummary(
	observation coreObservation,
	eventID string,
	failures []string,
	hasPrevious bool,
) directMediaExperimentalSample {
	sample := directMediaExperimentalSample{
		EventID:         eventID,
		ObservedAt:      observation.ObservedAt,
		PressureLevel:   coreReadingValue(observation.Measurements, "memory_pressure_level"),
		PressureDelta:   coreReadingValue(observation.Measurements, "memory_pressure_level_delta"),
		AvailableMemory: coreReadingValue(observation.Measurements, "memory_available_bytes"),
		AvailableMemoryDelta: coreReadingValue(
			observation.Measurements, "memory_available_bytes_delta",
		),
		UsedMemory:               coreReadingValue(observation.Measurements, "memory_used_bytes"),
		CompressedStoredMemory:   coreReadingValue(observation.Measurements, "memory_compressed_stored_bytes"),
		CompressedOccupiedMemory: coreReadingValue(observation.Measurements, "memory_compressed_occupied_bytes"),
		SwapUsed:                 coreReadingValue(observation.Measurements, "swap_used_bytes"),
		SwapOutRate:              coreReadingValue(observation.Measurements, "swapouts_per_second"),
		SwapInRate:               coreReadingValue(observation.Measurements, "swapins_per_second"),
		PageInRate:               coreReadingValue(observation.Measurements, "pageins_per_second"),
		PageoutRate:              coreReadingValue(observation.Measurements, "pageouts_per_second"),
		CPUUtilization:           coreReadingValue(observation.Measurements, "system_cpu_utilization"),
		CPUUtilizationDelta: coreReadingValue(
			observation.Measurements, "system_cpu_utilization_delta_percent_points",
		),
		CPUIdle:           coreReadingValue(observation.Measurements, "system_cpu_idle_percent"),
		AvailableDisk:     coreReadingValue(observation.Measurements, "storage_available_bytes"),
		AdmissionFailures: append([]string(nil), failures...),
	}
	sample.AdmissionPassed, sample.AdmissionUnknowns = directMediaExperimentalConditionSummary(
		observation, hasPrevious,
	)
	return sample
}

func directMediaExperimentalConditionSummary(
	observation coreObservation,
	hasPrevious bool,
) ([]string, []string) {
	var passed, unknown []string
	if observation.OS != "darwin" {
		unknown = append(unknown, "platform-specific memory-pressure telemetry is unavailable")
	}
	pressure := coreReadingValue(observation.Measurements, "memory_pressure_level")
	if pressure == nil {
		unknown = append(unknown, "memory-pressure reading is unavailable")
	} else if *pressure == coreResourceNormalPressureLevel {
		passed = append(passed, "memory pressure is NORMAL")
	}
	available := coreReadingValue(observation.Measurements, "memory_available_bytes")
	if available == nil {
		unknown = append(unknown, "available-memory reading is unavailable")
	} else if *available >= float64(directMediaExperimentalMinAvailableBytes) {
		passed = append(passed, "available memory meets the 4 GiB reserve")
	}
	swapouts := coreReadingValue(observation.Measurements, "swapouts_per_second")
	if !hasPrevious {
		unknown = append(unknown, "swap-out interval rate is baseline-only")
	} else if swapouts == nil {
		unknown = append(unknown, "swap-out interval rate is unavailable")
	} else if *swapouts == 0 {
		passed = append(passed, "no swap-outs observed in the interval")
	}
	cpuIdle := coreReadingValue(observation.Measurements, "system_cpu_idle_percent")
	if cpuIdle == nil {
		unknown = append(unknown, "CPU-idle reading is unavailable")
	} else if *cpuIdle >= directMediaExperimentalMinAdmissionCPUIdle {
		passed = append(passed, "CPU idle meets the 50% reserve")
	}
	disk := coreReadingValue(observation.Measurements, "storage_available_bytes")
	if disk == nil {
		unknown = append(unknown, "available-disk reading is unavailable")
	} else if *disk >= float64(coreResourceMinFreeDiskBytes) {
		passed = append(passed, "available disk meets the 10 GiB reserve")
	}
	if coreReadingValue(observation.Measurements, "swapins_per_second") == nil ||
		coreReadingValue(observation.Measurements, "pageins_per_second") == nil ||
		coreReadingValue(observation.Measurements, "pageouts_per_second") == nil {
		unknown = append(unknown, "one or more paging interval rates are unavailable")
	}
	return passed, unknown
}

func directMediaRecordResourceObservation(
	store string,
	observation *coreObservation,
	previous coreObservation,
	hasPrevious bool,
	selectedAction string,
	result string,
) (string, error) {
	machineEvent, err := appendCoreEvent(store, "machine_observation", directMediaAlgorithmVersion, *observation)
	if err != nil {
		return "", fmt.Errorf("persist direct-media machine observation: %w", err)
	}
	assessment := assessCoreResourceObservation(*observation, previous, hasPrevious)
	assessment.ObservationEventID = machineEvent.EventID
	assessment.CandidateAction = "run a bounded local matched media comparison"
	assessment.SelectedAction = selectedAction
	assessment.ActualAction = "no media process launched during resource admission"
	assessment.Result = result
	assessment.Rationale = "Core preserves the existing production swap rule and independently evaluates repeated pressure, available-memory, swap-out, CPU-idle, and disk evidence for this explicitly authorized local-only trial."
	if _, err := appendCoreEvent(store, "resource_assessment", directMediaAlgorithmVersion, assessment); err != nil {
		return "", fmt.Errorf("persist direct-media resource assessment: %w", err)
	}
	return machineEvent.EventID, nil
}

func directMediaResolveWorkerExecutable(requested string) (string, directMediaWorkerContract, error) {
	executable := requested
	if executable == "" {
		var err error
		executable, err = os.Executable()
		if err != nil {
			return "", directMediaWorkerContract{}, fmt.Errorf("resolve current executable for the media-worker contract check: %w", err)
		}
	} else if !filepath.IsAbs(executable) {
		if strings.ContainsRune(executable, os.PathSeparator) {
			absolute, err := filepath.Abs(executable)
			if err != nil {
				return "", directMediaWorkerContract{}, fmt.Errorf("resolve --media-executable path: %w", err)
			}
			executable = absolute
		} else {
			resolved, err := exec.LookPath(executable)
			if err != nil {
				return "", directMediaWorkerContract{}, fmt.Errorf("locate --media-executable %q: %w", executable, err)
			}
			executable = resolved
		}
	}
	info, err := os.Stat(executable)
	if err != nil {
		return "", directMediaWorkerContract{}, fmt.Errorf("inspect media-worker executable %q: %w", executable, err)
	}
	if !info.Mode().IsRegular() {
		return "", directMediaWorkerContract{}, fmt.Errorf("media-worker executable %q is not a regular file", executable)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, executable, "direct-media-contract").Output()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if ctx.Err() != nil {
			return "", directMediaWorkerContract{}, fmt.Errorf("media-worker contract probe timed out for %q: %w", executable, ctx.Err())
		}
		if detail == "" {
			detail = err.Error()
		}
		return "", directMediaWorkerContract{}, fmt.Errorf(
			"media executable %q does not implement the shared direct-media worker contract; use a current hami-media or hami-core executable, or pass --media-executable pointing to a compatible worker (probe: %s)",
			executable, detail,
		)
	}
	contract, err := parseDirectMediaWorkerContract(output)
	if err != nil {
		return "", directMediaWorkerContract{}, fmt.Errorf("validate media-worker contract from %q: %w", executable, err)
	}
	selfTestCtx, selfTestCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer selfTestCancel()
	selfTestOutput, err := exec.CommandContext(
		selfTestCtx, executable, "direct-media-receive", contract.ReceiverSelfTestCommand,
	).Output()
	if err != nil {
		if selfTestCtx.Err() != nil {
			return "", directMediaWorkerContract{}, fmt.Errorf(
				"media-worker receiver self-test timed out for %q: %w", executable, selfTestCtx.Err(),
			)
		}
		return "", directMediaWorkerContract{}, fmt.Errorf(
			"media-worker receiver self-test failed for %q: %w: %s",
			executable, err, strings.TrimSpace(string(selfTestOutput)),
		)
	}
	var selfTest struct {
		Ready          bool   `json:"ready"`
		SelfTest       bool   `json:"self_test"`
		Command        string `json:"command"`
		NetworkStarted bool   `json:"network_started"`
	}
	if err := json.Unmarshal(selfTestOutput, &selfTest); err != nil {
		return "", directMediaWorkerContract{}, fmt.Errorf("decode media-worker receiver self-test: %w", err)
	}
	if !selfTest.Ready || !selfTest.SelfTest || selfTest.Command != "direct-media-receive" ||
		selfTest.NetworkStarted {
		return "", directMediaWorkerContract{}, fmt.Errorf(
			"media-worker receiver self-test returned unsafe or incomplete readiness: %+v", selfTest,
		)
	}
	return executable, contract, nil
}

func validateDirectMediaWorkerContract(output []byte) error {
	_, err := parseDirectMediaWorkerContract(output)
	return err
}

func parseDirectMediaWorkerContract(output []byte) (directMediaWorkerContract, error) {
	var contract directMediaWorkerContract
	if err := json.Unmarshal(output, &contract); err != nil {
		return directMediaWorkerContract{}, fmt.Errorf("decode contract response: %w", err)
	}
	if contract.Schema != "hami-media-direct-media-worker/v1" {
		return directMediaWorkerContract{}, fmt.Errorf("unsupported schema %q", contract.Schema)
	}
	commands := make(map[string]bool, len(contract.Commands))
	for _, command := range contract.Commands {
		commands[command] = true
	}
	for _, required := range []string{"direct-media-publish", "direct-media-receive"} {
		if !commands[required] {
			return directMediaWorkerContract{}, fmt.Errorf("missing required command %q", required)
		}
	}
	if contract.ReceiverSelfTestCommand != "--self-test" {
		return directMediaWorkerContract{}, fmt.Errorf(
			"receiver self-test command must be %q", "--self-test",
		)
	}
	return contract, nil
}

func directMediaCollectExperimentalAdmission(
	ctx context.Context,
	store string,
	first coreObservation,
	priorOutcome, priorNext string,
) (directMediaExperimentalAdmission, *directMediaResourceGuard, error) {
	report := directMediaExperimentalAdmission{
		Policy:                 "bounded-local-media/v1",
		Status:                 "collecting",
		StartedAt:              time.Now().UTC(),
		WindowStatus:           "collecting",
		NeedAnotherObservation: true,
		RecoveryAvailable:      false,
		RecoveryReason:         "No stale, registered Core-owned child with verified launch identity and inactive operation is available.",
		MinimumAvailableBytes:  directMediaExperimentalMinAvailableBytes,
		MinimumCPUIdlePercent:  directMediaExperimentalMinAdmissionCPUIdle,
		RequiredPressureLevel:  coreResourceNormalPressureLevel,
		RequiredSwapOutRate:    0,
		MaximumReceivers:       directMediaExperimentalMaxReceivers,
		MaximumSourceFrames:    directMediaExperimentalMaxSourceFrames,
		MaximumFrameRate:       directMediaExperimentalMaxFrameRate,
		Samples:                make([]directMediaExperimentalSample, 0, directMediaExperimentalAdmissionSamples),
	}
	previous := coreObservation{}
	hasPrevious := false
	var windowFailures []string
	unknownConditions := make(map[string]struct{})
	observation := first
	for index := 0; index < directMediaExperimentalAdmissionSamples; index++ {
		if index > 0 {
			timer := time.NewTimer(directMediaExperimentalAdmissionInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				report.Status = "rejected"
				report.Reason = "stability window interrupted before the required observations completed: " + ctx.Err().Error()
				report.WindowStatus = "incomplete_context_cancelled"
				break
			case <-timer.C:
			}
			if report.WindowStatus == "incomplete_context_cancelled" {
				break
			}
			sampleCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			next, err := observeCoreMachine(sampleCtx, false)
			cancel()
			if err != nil {
				report.Status = "rejected"
				report.Reason = "resource observation failed: " + err.Error()
				report.WindowStatus = "incomplete_observation_failure"
				report.NeedAnotherObservation = true
				unknownConditions["resource observation failed; stability evidence is incomplete"] = struct{}{}
				break
			}
			observation = next
		}
		if hasPrevious {
			addCoreResourceDeltas(&observation, previous)
		}
		failures := directMediaExperimentalFailures(
			observation,
			hasPrevious,
			directMediaExperimentalMinAvailableBytes,
			directMediaExperimentalMinAdmissionCPUIdle,
		)
		selectedAction := "defer; bounded local admission sample failed"
		result := "experimental_admission_rejected"
		if len(failures) == 0 {
			selectedAction = "continue bounded local admission sampling"
			result = "experimental_admission_sample_passed"
		}
		eventID, err := directMediaRecordResourceObservation(
			store, &observation, previous, hasPrevious, selectedAction, result,
		)
		if err != nil {
			return report, nil, err
		}
		sample := directMediaObservationSummary(observation, eventID, failures, hasPrevious)
		report.Samples = append(report.Samples, sample)
		if len(failures) != 0 {
			for _, failure := range failures {
				windowFailures = append(windowFailures, fmt.Sprintf("sample %d: %s", index+1, failure))
			}
		}
		for _, unknown := range sample.AdmissionUnknowns {
			unknownConditions[unknown] = struct{}{}
		}
		previous = observation
		hasPrevious = true
	}
	if report.WindowStatus == "collecting" &&
		len(report.Samples) == directMediaExperimentalAdmissionSamples &&
		len(windowFailures) == 0 {
		report.Status = "admitted"
		report.Reason = "three consecutive samples passed: NORMAL pressure, >=4 GiB available memory, zero swap-outs, >=50% CPU idle, and >=10 GiB available disk"
		report.WindowStatus = "complete_stable"
		report.NeedAnotherObservation = false
	} else if report.WindowStatus == "collecting" {
		report.Status = "rejected"
		report.WindowStatus = "complete_rejected"
		report.NeedAnotherObservation = len(report.Samples) < directMediaExperimentalAdmissionSamples
		report.Reason = "no workload admitted; " + strings.Join(windowFailures, "; ")
		if len(windowFailures) == 0 {
			report.Reason = "no workload admitted; the required stability window did not complete"
		}
	}
	for unknown := range unknownConditions {
		report.UnknownConditions = append(report.UnknownConditions, unknown)
	}
	sort.Strings(report.UnknownConditions)
	report.CompletedAt = time.Now().UTC()
	if report.WindowStatus == "incomplete_context_cancelled" ||
		report.WindowStatus == "incomplete_observation_failure" {
		report.NeedAnotherObservation = true
	}
	decision := map[string]any{
		"status":                     report.Status,
		"policy":                     report.Policy,
		"window_status":              report.WindowStatus,
		"started_at_utc":             report.StartedAt,
		"completed_at_utc":           report.CompletedAt,
		"need_another_observation":   report.NeedAnotherObservation,
		"recovery_available":         report.RecoveryAvailable,
		"recovery_reason":            report.RecoveryReason,
		"production_gate":            assessCoreResourceObservation(observation, previous, hasPrevious).ExistingMediaGate,
		"sample_count":               len(report.Samples),
		"samples":                    report.Samples,
		"unknown_conditions":         report.UnknownConditions,
		"selected_action":            report.Status,
		"prior_direct_media_outcome": priorOutcome,
		"prior_direct_media_next":    priorNext,
		"authorization":              "explicit --authorize-local-multicast and --authorize-bounded-local-experiment",
		"candidate":                  "matched loopback multicast versus Hami SFU, one publisher and one receiver, <=180 frames",
	}
	if report.Reason != "" {
		decision["reason"] = report.Reason
	}
	if _, err := appendCoreEvent(store, "direct_media_preflight_decision", directMediaAlgorithmVersion, decision); err != nil {
		return report, nil, fmt.Errorf("persist bounded local admission decision: %w", err)
	}
	if report.Status != "admitted" {
		return report, nil, nil
	}
	return report, &directMediaResourceGuard{previous: previous, store: store}, nil
}

func (guard *directMediaResourceGuard) checkDuringRun() error {
	if guard == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	observation, err := observeCoreMachine(ctx, false)
	cancel()
	if err != nil {
		return fmt.Errorf("resource watchdog observation failed closed: %w", err)
	}
	addCoreResourceDeltas(&observation, guard.previous)
	failures := directMediaExperimentalFailures(
		observation,
		true,
		directMediaExperimentalMinRuntimeAvailableBytes,
		directMediaExperimentalMinRuntimeCPUIdle,
	)
	action := "continue bounded local media trial"
	result := "experimental_runtime_sample_passed"
	if len(failures) != 0 {
		action = "stop bounded local media trial"
		result = "experimental_runtime_stop_condition"
	}
	if _, err := directMediaRecordResourceObservation(
		guard.store, &observation, guard.previous, true, action, result,
	); err != nil {
		return err
	}
	guard.previous = observation
	if len(failures) != 0 {
		return fmt.Errorf("bounded local resource stop condition: %s", strings.Join(failures, "; "))
	}
	return nil
}

func runCoreDirectMediaCommand(args []string) (returnErr error) {
	storePath := filepath.Join("results", "hami-core-operator-v1", "knowledge.jsonl")
	var cycle directMediaCycle
	cycleStarted := false
	ledgerAttempted := false
	cycleSaved := false
	cyclePath := ""
	defer func() {
		if !cycleStarted {
			return
		}
		if cycle.CompletedAt.IsZero() {
			cycle.CompletedAt = time.Now().UTC()
		}
		if returnErr != nil && cycle.Outcome == "" {
			cycle.Outcome = "incomplete"
			cycle.NextInvestigation = "Review preserved partial trial evidence and resolve the recorded failure before another transmission."
			cycle.Limitations = append(cycle.Limitations, "cycle terminated before all trials completed: "+returnErr.Error())
		}
		if !ledgerAttempted {
			ledgerAttempted = true
			if err := directMediaAppendLedger(storePath, &cycle); err != nil {
				returnErr = errors.Join(returnErr, err)
			}
		}
		if !cycleSaved {
			raw, err := json.MarshalIndent(cycle, "", "  ")
			if err == nil {
				err = writeDirectMediaExclusive(cyclePath, append(raw, '\n'), 0o600)
			}
			if err != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("persist direct-media cycle evidence: %w", err))
			} else {
				cycleSaved = true
			}
		}
	}()
	fs := flag.NewFlagSet("core direct-media", flag.ContinueOnError)
	source := fs.String("source", "", "raw Annex-B H.264 source file")
	frameRate := fs.Float64("frame-rate", 0, "source frame rate (1..120)")
	ifaceName := fs.String("interface", "", "explicit up multicast interface name")
	group := fs.String("group", "", "explicit administratively scoped IPv4 group in 239.0.0.0/8")
	port := fs.Int("port", 0, "multicast destination port; 0 selects a currently free ephemeral port")
	ttl := fs.Int("ttl", -1, "multicast TTL (required; bounded to 1)")
	authorize := fs.Bool("authorize-local-multicast", false, "authorize this local-link-only multicast experiment")
	boundedLocalExperiment := fs.Bool("authorize-bounded-local-experiment", false, "authorize Core's separate repeated-sample policy for one matched loopback trial with one receiver")
	mediaExecutable := fs.String("media-executable", "", "Hami-media executable implementing direct-media-contract (defaults to this executable)")
	outputRoot := fs.String("output", "", "new results directory root (defaults under results/)")
	store := fs.String("store", storePath, "existing hash-linked Hami Core operator ledger")
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("core direct-media takes no positional arguments")
	}
	if !*authorize {
		return errors.New("core direct-media requires --authorize-local-multicast")
	}
	if *source == "" || *frameRate < 1 || *frameRate > 120 || *ifaceName == "" || *group == "" || *ttl != 1 {
		return errors.New("source, frame-rate 1..120, interface, 239/8 group, and explicit TTL 1 are required")
	}
	if *boundedLocalExperiment && *frameRate > directMediaExperimentalMaxFrameRate {
		return fmt.Errorf("--authorize-bounded-local-experiment limits frame rate to %d fps", directMediaExperimentalMaxFrameRate)
	}
	if *port != 0 && (*port < 1024 || *port > 65535) {
		return fmt.Errorf("port %d must be 0 (ephemeral) or 1024..65535", *port)
	}
	operationCtx, operationCancel := coreSignalContext()
	defer operationCancel()
	if _, err := directMediaGroup(*group, 1024); err != nil {
		return err
	}
	executable, workerContract, err := directMediaResolveWorkerExecutable(*mediaExecutable)
	if err != nil {
		return err
	}
	iface, err := net.InterfaceByName(*ifaceName)
	if err != nil {
		return fmt.Errorf("resolve interface %q: %w", *ifaceName, err)
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
		return fmt.Errorf("interface %s is not both up and multicast-capable", *ifaceName)
	}
	workerBytes, err := os.ReadFile(executable)
	if err != nil {
		return fmt.Errorf("read validated Hami-media worker executable identity: %w", err)
	}
	workerHash := sha256.Sum256(workerBytes)
	workerContractEvent, err := appendCoreEvent(
		*store,
		"direct_media_worker_contract",
		directMediaAlgorithmVersion,
		directMediaWorkerContractEvidence{
			Executable: executable,
			SHA256:     hex.EncodeToString(workerHash[:]),
			Contract:   workerContract,
			VerifiedAt: time.Now().UTC(),
		},
	)
	if err != nil {
		return fmt.Errorf("persist validated media-worker contract: %w", err)
	}
	var priorDirectMediaOutcome, priorDirectMediaNext string
	priorDirectMediaEvents, err := readCoreLedger(*store)
	if err != nil {
		return fmt.Errorf("load prior direct-media evidence: %w", err)
	}
	priorDirectMediaOutcome, priorDirectMediaNext, err = latestDirectMediaCycleDecision(priorDirectMediaEvents)
	if err != nil {
		return fmt.Errorf("decode prior direct-media decision: %w", err)
	}
	recoveryEvidence, err := directMediaClassifyKnownWorkerMismatch(
		priorDirectMediaEvents, "results", workerContractEvent.EventID,
	)
	if err != nil {
		return fmt.Errorf("classify preserved pre-media startup failure: %w", err)
	}
	if recoveryEvidence != nil {
		recoveryEvent, err := appendCoreEvent(
			*store,
			"direct_media_startup_failure_classification",
			directMediaAlgorithmVersion,
			recoveryEvidence,
		)
		if err != nil {
			return fmt.Errorf("persist pre-media startup-failure classification: %w", err)
		}
		recoveryEvidence.ClassificationEventID = recoveryEvent.EventID
		priorDirectMediaEvents = append(priorDirectMediaEvents, recoveryEvent)
	}
	observationCtx, observationCancel := context.WithTimeout(operationCtx, 20*time.Second)
	observation, err := observeCoreMachine(observationCtx, false)
	observationCancel()
	if err != nil {
		return fmt.Errorf("observe host before direct-media workload: %w", err)
	}
	resourceAssessment := assessCoreResourceObservation(observation, coreObservation{}, false)
	var experimentalAdmission *directMediaExperimentalAdmission
	var resourceGuard *directMediaResourceGuard
	var coreDiscovery *directMediaCoreDiscovery
	if *boundedLocalExperiment {
		admissionCtx, cancel := context.WithTimeout(operationCtx, 2*time.Minute)
		report, guard, err := directMediaCollectExperimentalAdmission(
			admissionCtx, *store, observation, priorDirectMediaOutcome, priorDirectMediaNext,
		)
		cancel()
		if err != nil {
			return fmt.Errorf("bounded local admission failed: %w", err)
		}
		experimentalAdmission = &report
		resourceGuard = guard
		if report.Status != "admitted" {
			return fmt.Errorf("bounded local experiment not admitted: %s", report.Reason)
		}
		discovery := deriveCoreDirectMediaCanary(
			priorDirectMediaEvents, report, workerContractEvent.EventID, recoveryEvidence,
		)
		discovery.Authorization = "explicit --authorize-local-multicast and --authorize-bounded-local-experiment"
		if discovery.Status != "selected" {
			if _, err := appendCoreEvent(*store, "direct_media_discovery", directMediaAlgorithmVersion, discovery); err != nil {
				return fmt.Errorf("persist Core canary refusal: %w", err)
			}
			return fmt.Errorf("Hami Core did not select a bounded media canary: %s", discovery.Rationale)
		}
		coreDiscovery = &discovery
	} else if !directMediaHostGateAllows(resourceAssessment) {
		machineEvent, err := appendCoreEvent(*store, "machine_observation", directMediaAlgorithmVersion, observation)
		if err != nil {
			return fmt.Errorf("persist direct-media preflight observation: %w", err)
		}
		resourceAssessment.ObservationEventID = machineEvent.EventID
		resourceAssessment.CandidateAction = "compare direct multicast and Hami SFU media delivery"
		resourceAssessment.SelectedAction = "defer; protected host preflight blocked media workloads"
		resourceAssessment.ActualAction = "no multicast publisher, receiver, or SFU process launched"
		resourceAssessment.Result = "blocked_before_media_process_start"
		resourceAssessment.Rationale = "Hami Core observed current host resource readings and applied the existing protected preflight. It did not lower the swap threshold or start a media process."
		if _, err := appendCoreEvent(*store, "resource_assessment", directMediaAlgorithmVersion, resourceAssessment); err != nil {
			return fmt.Errorf("persist direct-media preflight assessment: %w", err)
		}
		if _, err := appendCoreEvent(*store, "direct_media_preflight_decision", directMediaAlgorithmVersion, map[string]any{
			"status":                                "blocked_before_media_process_start",
			"selected_action":                       resourceAssessment.SelectedAction,
			"existing_media_gate":                   resourceAssessment.ExistingMediaGate,
			"memory_pressure":                       resourceAssessment.MemoryPressureState,
			"swap_activity":                         resourceAssessment.SwapActivityState,
			"machine_event_id":                      machineEvent.EventID,
			"prior_direct_media_outcome":            priorDirectMediaOutcome,
			"prior_direct_media_next_investigation": priorDirectMediaNext,
			"authorization_flag":                    "present but does not override the protected host preflight",
			"candidate":                             "matched direct-multicast versus Hami SFU loopback comparison",
		}); err != nil {
			return fmt.Errorf("persist direct-media preflight decision: %w", err)
		}
		return fmt.Errorf("direct-media workload blocked by existing host preflight: %s", resourceAssessment.ExistingMediaGate)
	}
	sourceAbs, err := filepath.Abs(*source)
	if err != nil {
		return fmt.Errorf("resolve source path: %w", err)
	}
	sourceInfo, err := os.Stat(sourceAbs)
	if err != nil {
		return fmt.Errorf("stat H.264 source: %w", err)
	}
	if !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 || sourceInfo.Size() > 64<<20 {
		return fmt.Errorf("H.264 source must be a regular file between 1 byte and 64 MiB (got %d)", sourceInfo.Size())
	}
	sourceBytes, err := os.ReadFile(sourceAbs)
	if err != nil {
		return fmt.Errorf("read H.264 source: %w", err)
	}
	sourceHash := sha256.Sum256(sourceBytes)

	startedAt := time.Now().UTC()
	var beforeMem runtime.MemStats
	runtime.ReadMemStats(&beforeMem)
	runDir, err := createDirectMediaRunDir(*outputRoot)
	if err != nil {
		return err
	}
	sourceCopy := filepath.Join(runDir, "source.h264")
	if err := writeDirectMediaExclusive(sourceCopy, sourceBytes, 0o600); err != nil {
		return err
	}
	ffmpeg, ffmpegErr := exec.LookPath("ffmpeg")
	decoder := ""
	if ffmpegErr == nil {
		version, versionErr := exec.Command(ffmpeg, "-version").Output()
		if versionErr != nil {
			return fmt.Errorf("identify FFmpeg decoder: %w", versionErr)
		}
		decoder = strings.SplitN(string(version), "\n", 2)[0]
	}
	var sourceDecoded directMediaDecoded
	if ffmpeg != "" {
		sourceDecoded, err = directMediaDecode(ffmpeg, sourceCopy)
		if err != nil {
			return fmt.Errorf("decode preserved source with FFmpeg: %w", err)
		}
	}
	if *boundedLocalExperiment {
		if ffmpeg == "" || sourceDecoded.Frames == 0 || sourceDecoded.Frames > directMediaExperimentalMaxSourceFrames {
			return fmt.Errorf(
				"--authorize-bounded-local-experiment requires FFmpeg and a decodable source of 1..%d frames",
				directMediaExperimentalMaxSourceFrames,
			)
		}
	}
	revision, dirty, executableHash, err := directMediaSourceIdentity()
	if err != nil {
		return err
	}
	interfaceObservation, err := directMediaObserveInterface(iface)
	if err != nil {
		return err
	}
	cycle = directMediaCycle{
		SchemaVersion:    hamiCoreSchemaVersion,
		AlgorithmVersion: directMediaAlgorithmVersion,
		StartedAt:        startedAt,
		Hypothesis:       "Core will derive this hypothesis from the existing ledger and the repeated live host samples before selecting a trial.",
		HypothesisOrigin: "core_runtime_discovery_pending",
		Authorization: map[string]any{
			"granted_by":     "explicit --authorize-local-multicast flag",
			"scope":          "one selected local interface; one administratively scoped 239/8 multicast group; TTL=1; UDP destination port in 1024..65535; no production routing changes",
			"expires_at_utc": startedAt.Add(30 * time.Minute),
			"reversible":     true,
			"recovery":       "terminate only experiment-owned publisher/receiver processes and close their sockets",
		},
		SourcePath:             sourceAbs,
		SourceSHA256:           hex.EncodeToString(sourceHash[:]),
		SourceBytes:            int64(len(sourceBytes)),
		FrameRate:              *frameRate,
		SourceDecodedFrames:    sourceDecoded.Frames,
		SourceDecodedFrameHash: sourceDecoded.FrameHash,
		ExperimentalAdmission:  experimentalAdmission,
		CoreDiscovery:          coreDiscovery,
		SourceRevision:         revision,
		WorkingTreeDirty:       dirty,
		ExecutableSHA256:       executableHash,
		MediaWorkerExecutable:  executable,
		MediaWorkerSHA256:      hex.EncodeToString(workerHash[:]),
		Decoder:                decoder,
		Interface:              interfaceObservation,
		ReceiverCounts:         []int{1, 2, 5, 10},
		ResultsDirectory:       runDir,
		LedgerStore:            *store,
		Limitations: []string{
			"Same-host multicast validates socket fanout and RTP recovery, not delivery to another physical machine.",
			"Interface counters are whole-interface counters and can include concurrent unrelated traffic.",
			"Host interface byte counters do not measure Wi-Fi airtime or AP retransmissions.",
			"FFmpeg verifies decoded frame hashes; it does not prove display or perceptual quality.",
			"The initial multicast hypothesis was supplied by the operator; only the measured outcome and next investigation are Hami Core decisions.",
		},
	}
	if *boundedLocalExperiment {
		cycle.Authorization["granted_by"] = "explicit --authorize-local-multicast and --authorize-bounded-local-experiment flags"
		cycle.Authorization["scope"] = "Core-supervised loopback only; one publisher; one receiver process; at most 180 H.264 frames at <=30 fps; no production routing changes"
		cycle.ReceiverCounts = []int{1}
		if coreDiscovery != nil {
			cycle.Hypothesis = coreDiscovery.Hypothesis
			cycle.HypothesisOrigin = coreDiscovery.HypothesisOrigin
			cycle.MachineObservationID = experimentalAdmission.Samples[len(experimentalAdmission.Samples)-1].EventID
		}
	}
	cycleStarted = true
	storePath = *store
	cyclePath = filepath.Join(runDir, "cycle.json")
	var sfuPreflightBlock string
	for _, receiverCount := range cycle.ReceiverCounts {
		trialDir := filepath.Join(runDir, fmt.Sprintf("multicast-rx-%02d", receiverCount))
		if err := os.Mkdir(trialDir, 0o700); err != nil {
			return fmt.Errorf("create trial directory: %w", err)
		}
		trial, err := directMediaRunTrial(
			operationCtx,
			executable, sourceCopy, hex.EncodeToString(sourceHash[:]),
			*frameRate, iface, *group, *port, *ttl, receiverCount, ffmpeg, sourceDecoded,
			trialDir, resourceGuard,
		)
		if err != nil {
			trial.Failure = err.Error()
			cycle.Trials = append(cycle.Trials, trial)
			if resourceGuard != nil && strings.Contains(err.Error(), "bounded local resource stop condition") {
				cycle.Outcome = "experimental_candidate_rejected_resource_stop"
				cycle.NextInvestigation = "Do not resume this trial automatically; review the Core watchdog samples and wait for a fresh repeated-sample admission."
			}
			return fmt.Errorf("multicast trial with %d receivers: %w", receiverCount, err)
		}
		if sfuPreflightBlock != "" {
			trial.SFU = directMediaSFUTrial{
				ReceiverCount:       receiverCount,
				Status:              "blocked_after_prior_host_preflight",
				Error:               sfuPreflightBlock,
				ViewerDecodedFrames: "not_run",
				InterfaceBefore: directMediaInterfaceCounters{
					Status:     "not_measured",
					Interface:  "lo0",
					ObservedAt: time.Now().UTC(),
					Error:      "SFU trial skipped after the same cycle's host preflight block",
				},
				InterfaceAfter: directMediaInterfaceCounters{
					Status:     "not_measured",
					Interface:  "lo0",
					ObservedAt: time.Now().UTC(),
					Error:      "SFU trial skipped after the same cycle's host preflight block",
				},
			}
		} else {
			trial.SFU = directMediaRunSFUComparison(
				executable, sourceCopy, *frameRate, trial.Publisher,
				receiverCount, ffmpeg, trialDir, resourceGuard,
			)
			if trial.SFU.Status == "blocked_host_preflight" {
				sfuPreflightBlock = trial.SFU.Error
			}
		}
		cycle.Trials = append(cycle.Trials, trial)
		if trial.SFU.Status == "aborted_resource_watchdog" {
			cycle.Outcome = "experimental_candidate_rejected_resource_stop"
			cycle.NextInvestigation = "Do not resume this trial automatically; review the Core watchdog samples and wait for a fresh repeated-sample admission."
			return fmt.Errorf("Hami SFU arm stopped by Core's resource watchdog: %s", trial.SFU.Error)
		}
	}
	if experimentalAdmission != nil {
		cycle.Outcome, cycle.NextInvestigation = directMediaDecideExperimental(cycle.Trials)
	} else {
		cycle.Outcome, cycle.NextInvestigation = directMediaDecideNext(cycle.Trials)
	}
	cycle.CompletedAt = time.Now().UTC()
	var afterMem runtime.MemStats
	runtime.ReadMemStats(&afterMem)
	cycle.ObservationWallMS = float64(cycle.CompletedAt.Sub(cycle.StartedAt)) / float64(time.Millisecond)
	if afterMem.TotalAlloc >= beforeMem.TotalAlloc {
		cycle.ObservationAllocB = afterMem.TotalAlloc - beforeMem.TotalAlloc
	}
	ledgerAttempted = true
	if err := directMediaAppendLedger(storePath, &cycle); err != nil {
		return err
	}
	rawCycle, err := json.MarshalIndent(cycle, "", "  ")
	if err != nil {
		return fmt.Errorf("encode direct-media cycle: %w", err)
	}
	if err := writeDirectMediaExclusive(cyclePath, append(rawCycle, '\n'), 0o600); err != nil {
		return err
	}
	cycleSaved = true
	return json.NewEncoder(os.Stdout).Encode(cycle)
}

func directMediaHostGateAllows(assessment coreResourceAssessment) bool {
	return assessment.ExistingMediaGate == "meets_observed_existing_gates"
}

func latestDirectMediaCycleDecision(events []coreLedgerEvent) (outcome, nextInvestigation string, err error) {
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].EventType != "direct_media_cycle" {
			continue
		}
		var decision struct {
			Outcome           string `json:"outcome"`
			NextInvestigation string `json:"next_investigation"`
		}
		if err := json.Unmarshal(events[index].Payload, &decision); err != nil {
			return "", "", fmt.Errorf("decode event %s: %w", events[index].EventID, err)
		}
		return decision.Outcome, decision.NextInvestigation, nil
	}
	return "", "", nil
}

func directMediaRunTrial(
	ctx context.Context,
	executable, sourceCopy, sourceHash string,
	frameRate float64,
	iface *net.Interface,
	group string,
	port, ttl, receiverCount int,
	ffmpeg string,
	sourceDecoded directMediaDecoded,
	trialDir string,
	resourceGuard *directMediaResourceGuard,
) (directMediaTrial, error) {
	trial := directMediaTrial{
		ReceiverCount:  receiverCount,
		Interface:      iface.Name,
		MulticastGroup: group,
		TTL:            ttl,
		StartedAt:      time.Now().UTC(),
		SourceSHA256:   sourceHash,
	}
	selectedPort := port
	if selectedPort == 0 {
		var err error
		selectedPort, err = allocateDirectMediaPort()
		if err != nil {
			return trial, err
		}
	}
	trial.Port = selectedPort
	groupAddr, err := directMediaGroup(group, selectedPort)
	if err != nil {
		return trial, err
	}
	_ = groupAddr
	trial.InterfaceBefore = directMediaReadInterfaceCounters(iface.Name)
	processes := make([]*directMediaReceiverProcess, 0, receiverCount)
	cleanup := func() error {
		var cleanupErr error
		for _, process := range processes {
			if err := stopDirectMediaReceiver(process); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
		return cleanupErr
	}
	for i := 0; i < receiverCount; i++ {
		if err := ctx.Err(); err != nil {
			return trial, errors.Join(err, cleanup())
		}
		receiverDir := filepath.Join(trialDir, fmt.Sprintf("receiver-%02d", i+1))
		if err := os.Mkdir(receiverDir, 0o700); err != nil {
			return trial, errors.Join(fmt.Errorf("create receiver directory: %w", err), cleanup())
		}
		process, err := startDirectMediaReceiver(ctx, executable, iface.Name, group, selectedPort, i+1, receiverDir, resourceGuard)
		if err != nil {
			return trial, errors.Join(err, cleanup())
		}
		processes = append(processes, process)
	}
	publisherPath := filepath.Join(trialDir, "publisher.json")
	publisherStderrPath := filepath.Join(trialDir, "publisher.stderr.log")
	publisherOutput, err := os.OpenFile(publisherPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return trial, errors.Join(err, cleanup())
	}
	publisherStderr, err := os.OpenFile(publisherStderrPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = publisherOutput.Close()
		return trial, errors.Join(err, cleanup())
	}
	if err := ctx.Err(); err != nil {
		_ = publisherOutput.Close()
		_ = publisherStderr.Close()
		return trial, errors.Join(err, cleanup())
	}
	timeout := 5 * time.Minute
	publisherCtx, cancelPublisher := context.WithTimeout(ctx, timeout)
	defer cancelPublisher()
	publisherCmd := exec.Command(
		executable,
		"direct-media-publish",
		"--source", sourceCopy,
		"--frame-rate", strconv.FormatFloat(frameRate, 'f', -1, 64),
		"--interface", iface.Name,
		"--group", group,
		"--port", strconv.Itoa(selectedPort),
		"--ttl", strconv.Itoa(ttl),
	)
	publisherCmd.Stdout = publisherOutput
	publisherCmd.Stderr = publisherStderr
	if err := publisherCmd.Start(); err != nil {
		_ = publisherOutput.Close()
		_ = publisherStderr.Close()
		return trial, errors.Join(fmt.Errorf("start managed multicast publisher: %w", err), cleanup())
	}
	publisherWaitErr := directMediaWaitManagedCommand(publisherCtx, publisherCmd, resourceGuard)
	_ = publisherOutput.Close()
	_ = publisherStderr.Close()
	if publisherWaitErr != nil {
		return trial, errors.Join(
			fmt.Errorf("publisher process %d: %w (stderr: %s)", publisherCmd.Process.Pid, publisherWaitErr, publisherStderrPath),
			cleanup(),
		)
	}
	var publisher directMediaPublisher
	rawPublisher, err := os.ReadFile(publisherPath)
	if err != nil {
		return trial, errors.Join(err, cleanup())
	}
	if err := json.Unmarshal(rawPublisher, &publisher); err != nil {
		return trial, errors.Join(fmt.Errorf("parse publisher result: %w", err), cleanup())
	}
	trial.Publisher = publisher
	trial.EncodedStreamSHA256 = publisher.EncodedStreamSHA256
	if publisher.SourceSHA256 != sourceHash {
		return trial, errors.Join(
			errors.New("publisher source hash differs from the preserved source identity"),
			cleanup(),
		)
	}
	timer := time.NewTimer(250 * time.Millisecond)
	select {
	case <-ctx.Done():
		timer.Stop()
		return trial, errors.Join(ctx.Err(), cleanup())
	case <-timer.C:
	}
	if resourceGuard != nil {
		if err := resourceGuard.checkDuringRun(); err != nil {
			return trial, errors.Join(err, cleanup())
		}
	}
	cleanupVerified := true
	for _, process := range processes {
		if err := stopDirectMediaReceiver(process); err != nil {
			cleanupVerified = false
			return trial, errors.Join(err, cleanup())
		}
		receiverResult, err := directMediaReadReceiverResult(process.resultsPath)
		if err != nil {
			cleanupVerified = false
			return trial, errors.Join(err, cleanup())
		}
		delivery := directMediaEvaluateReceiver(publisher, receiverResult, ffmpeg, sourceDecoded, process.recoveredPath)
		trial.Receivers = append(trial.Receivers, delivery)
	}
	trial.CleanupVerified = cleanupVerified
	trial.InterfaceAfter = directMediaReadInterfaceCounters(iface.Name)
	trial.InterfaceInputDelta = directMediaDelta(trial.InterfaceBefore.InputBytes, trial.InterfaceAfter.InputBytes)
	trial.InterfaceOutputDelta = directMediaDelta(trial.InterfaceBefore.OutputBytes, trial.InterfaceAfter.OutputBytes)
	trial.CompletedAt = time.Now().UTC()
	return trial, nil
}

func directMediaWaitManagedCommand(ctx context.Context, cmd *exec.Cmd, resourceGuard *directMediaResourceGuard) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var ticker *time.Ticker
	var watchdog <-chan time.Time
	if resourceGuard != nil {
		ticker = time.NewTicker(time.Second)
		watchdog = ticker.C
		defer ticker.Stop()
	}
	stopProcess := func(reason error) error {
		signalErr := cmd.Process.Signal(syscall.SIGTERM)
		if signalErr != nil && !errors.Is(signalErr, os.ErrProcessDone) {
			reason = errors.Join(reason, fmt.Errorf("signal owned process %d: %w", cmd.Process.Pid, signalErr))
		}
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case waitErr := <-done:
			return errors.Join(reason, waitErr)
		case <-timer.C:
		}
		if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			reason = errors.Join(reason, fmt.Errorf("kill owned process %d after graceful timeout: %w", cmd.Process.Pid, killErr))
		}
		timer.Reset(2 * time.Second)
		select {
		case waitErr := <-done:
			return errors.Join(reason, waitErr)
		case <-timer.C:
			return errors.Join(reason, fmt.Errorf("owned process %d did not exit after termination escalation", cmd.Process.Pid))
		}
	}
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return stopProcess(fmt.Errorf("publisher context ended: %w", ctx.Err()))
		case <-watchdog:
			if err := resourceGuard.checkDuringRun(); err != nil {
				return stopProcess(err)
			}
		}
	}
}

type directMediaReceiverProcess struct {
	cmd           *exec.Cmd
	stdout        *bufio.Reader
	readyPending  <-chan directMediaReadyResult
	stderr        *os.File
	results       *os.File
	resultsPath   string
	recoveredPath string
	stopOnce      sync.Once
	stopErr       error
}

type directMediaReadyResult struct {
	line []byte
	err  error
}

func startDirectMediaReceiver(
	ctx context.Context,
	executable, iface, group string, port, index int, directory string,
	resourceGuard *directMediaResourceGuard,
) (*directMediaReceiverProcess, error) {
	resultsPath := filepath.Join(directory, "receiver.jsonl")
	recoveredPath := filepath.Join(directory, "recovered.h264")
	stderr, err := os.OpenFile(filepath.Join(directory, "receiver.stderr.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(
		executable,
		"direct-media-receive",
		"--interface", iface,
		"--group", group,
		"--port", strconv.Itoa(port),
		"--receiver-id", fmt.Sprintf("receiver-%02d", index),
		"--recovered", recoveredPath,
	)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stderr.Close()
		return nil, err
	}
	process := &directMediaReceiverProcess{
		cmd: cmd, stdout: bufio.NewReader(stdout), stderr: stderr,
		resultsPath: resultsPath, recoveredPath: recoveredPath,
	}
	if err := cmd.Start(); err != nil {
		_ = stderr.Close()
		return nil, fmt.Errorf("start receiver %d: %w", index, err)
	}
	readyCtx, cancelReady := context.WithTimeout(ctx, 15*time.Second)
	defer cancelReady()
	ready := make(chan directMediaReadyResult, 1)
	process.readyPending = ready
	go func() {
		line, readErr := process.stdout.ReadBytes('\n')
		ready <- directMediaReadyResult{line: line, err: readErr}
	}()
	var readyLine directMediaReadyResult
	var watchdogTicker *time.Ticker
	var watchdog <-chan time.Time
	if resourceGuard != nil {
		watchdogTicker = time.NewTicker(time.Second)
		watchdog = watchdogTicker.C
		defer watchdogTicker.Stop()
	}
	for {
		select {
		case readyLine = <-ready:
			process.readyPending = nil
			goto receiverReady
		case <-readyCtx.Done():
			return nil, errors.Join(
				fmt.Errorf("receiver %d did not become ready: %w", index, readyCtx.Err()),
				stopDirectMediaReceiver(process),
			)
		case <-watchdog:
			if err := resourceGuard.checkDuringRun(); err != nil {
				return nil, errors.Join(
					fmt.Errorf("receiver %d stopped by resource watchdog: %w", index, err),
					stopDirectMediaReceiver(process),
				)
			}
		}
	}
receiverReady:
	if readyLine.err != nil {
		return nil, errors.Join(
			fmt.Errorf("receiver %d failed before readiness: %w", index, readyLine.err),
			stopDirectMediaReceiver(process),
		)
	}
	var readyPayload struct {
		Ready bool `json:"ready"`
	}
	if err := json.Unmarshal(readyLine.line, &readyPayload); err != nil || !readyPayload.Ready {
		return nil, errors.Join(
			fmt.Errorf("receiver %d returned invalid readiness: %s", index, strings.TrimSpace(string(readyLine.line))),
			stopDirectMediaReceiver(process),
		)
	}
	resultFile, err := os.OpenFile(resultsPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, errors.Join(err, stopDirectMediaReceiver(process))
	}
	if _, err := resultFile.Write(readyLine.line); err != nil {
		_ = resultFile.Close()
		process.results = nil
		return nil, errors.Join(err, stopDirectMediaReceiver(process))
	}
	process.results = resultFile
	return process, nil
}

func stopDirectMediaReceiver(process *directMediaReceiverProcess) error {
	if process == nil {
		return nil
	}
	process.stopOnce.Do(func() {
		process.stopErr = stopDirectMediaReceiverOnce(process)
	})
	return process.stopErr
}

func stopDirectMediaReceiverOnce(process *directMediaReceiverProcess) error {
	if process.cmd == nil || process.cmd.Process == nil {
		return errors.New("receiver process identity is unavailable during cleanup")
	}
	pid := process.cmd.Process.Pid
	var resultErr error
	if err := process.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		resultErr = errors.Join(resultErr, fmt.Errorf("signal owned receiver PID %d: %w", pid, err))
	}
	if process.readyPending != nil {
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-process.readyPending:
			process.readyPending = nil
		case <-timer.C:
			if err := process.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				resultErr = errors.Join(resultErr, fmt.Errorf("kill owned receiver PID %d while waiting for readiness reader: %w", pid, err))
			}
			timer.Reset(2 * time.Second)
			select {
			case <-process.readyPending:
				process.readyPending = nil
			case <-timer.C:
				resultErr = errors.Join(resultErr, fmt.Errorf("receiver PID %d readiness reader did not stop", pid))
			}
		}
		timer.Stop()
	}
	writer := io.Writer(io.Discard)
	if process.results != nil {
		writer = process.results
	}
	copyDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(writer, process.stdout)
		copyDone <- err
	}()
	grace := time.NewTimer(2 * time.Second)
	select {
	case err := <-copyDone:
		grace.Stop()
		if err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("capture receiver PID %d result: %w", pid, err))
		}
	case <-grace.C:
		if err := process.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			resultErr = errors.Join(resultErr, fmt.Errorf("kill owned receiver PID %d after graceful timeout: %w", pid, err))
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case err := <-copyDone:
			if err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("capture receiver PID %d result: %w", pid, err))
			}
		case <-timer.C:
			resultErr = errors.Join(resultErr, fmt.Errorf("receiver PID %d did not close output after termination escalation", pid))
		}
		timer.Stop()
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- process.cmd.Wait() }()
	timer := time.NewTimer(2 * time.Second)
	select {
	case waitErr := <-waitDone:
		if waitErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("receiver PID %d exited unsuccessfully: %w", pid, waitErr))
		}
	case <-timer.C:
		resultErr = errors.Join(resultErr, fmt.Errorf("receiver PID %d did not exit after cleanup", pid))
	}
	timer.Stop()
	if process.results != nil {
		if err := process.results.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close receiver result: %w", err))
		}
	}
	if process.stderr != nil {
		if err := process.stderr.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close receiver stderr: %w", err))
		}
	}
	return resultErr
}

func directMediaReadReceiverResult(path string) (directMediaReceiver, error) {
	file, err := os.Open(path)
	if err != nil {
		return directMediaReceiver{}, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 32<<20)
	var result directMediaReceiver
	lineCount := 0
	for scanner.Scan() {
		lineCount++
		if lineCount == 1 {
			continue
		}
		if err := json.Unmarshal(scanner.Bytes(), &result); err != nil {
			return result, fmt.Errorf("parse receiver result %s: %w", path, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return result, err
	}
	if lineCount < 2 || result.Role != "receiver" {
		return result, fmt.Errorf("receiver result %s is incomplete", path)
	}
	return result, nil
}

func directMediaEvaluateReceiver(publisher directMediaPublisher, receiver directMediaReceiver, ffmpeg string, sourceDecoded directMediaDecoded, recoveredPath string) directMediaDelivery {
	delivery := directMediaDelivery{
		ReceiverID:            receiver.ReceiverID,
		ExpectedPackets:       uint64(len(publisher.PacketRecords)),
		ReceivedPackets:       receiver.Packets,
		ReceivedPayloadBytes:  receiver.PayloadBytes,
		ReceivedDatagramBytes: receiver.DatagramBytes,
		MarkerFrames:          receiver.Frames,
		ReceiverUsage:         receiver.Usage,
		ReconstructedSHA256:   receiver.ReconstructedSHA256,
		ReceiveErrors:         append([]string(nil), receiver.ReceiveErrors...),
	}
	expected := make(map[uint16]int, len(publisher.PacketRecords))
	sentAt := make(map[uint16]int64, len(publisher.PacketRecords))
	for index, packet := range publisher.PacketRecords {
		expected[packet.SequenceNumber] = index
		sentAt[packet.SequenceNumber] = packet.AtUnixNano
	}
	seen := make(map[uint16]bool, len(receiver.PacketRecords))
	maxRank := -1
	var latencies []float64
	var jitterSamples []float64
	var previousTransit float64
	haveTransit := false
	var jitter float64
	for _, packet := range receiver.PacketRecords {
		rank, ok := expected[packet.SequenceNumber]
		if !ok {
			continue
		}
		if seen[packet.SequenceNumber] {
			continue
		}
		seen[packet.SequenceNumber] = true
		if rank < maxRank {
			delivery.ReorderedPackets++
		} else {
			maxRank = rank
		}
		sent := sentAt[packet.SequenceNumber]
		if packet.AtUnixNano >= sent {
			latency := float64(packet.AtUnixNano-sent) / float64(time.Millisecond)
			latencies = append(latencies, latency)
			transit := float64(packet.AtUnixNano-sent) / float64(time.Millisecond)
			if haveTransit {
				d := transit - previousTransit
				if d < 0 {
					d = -d
				}
				jitter += (d - jitter) / 16
				jitterSamples = append(jitterSamples, jitter)
			}
			previousTransit = transit
			haveTransit = true
		}
	}
	delivery.UniquePackets = uint64(len(seen))
	if delivery.ExpectedPackets >= delivery.UniquePackets {
		delivery.LostPackets = delivery.ExpectedPackets - delivery.UniquePackets
		delivery.SequenceGaps = delivery.LostPackets
	}
	if delivery.ReceivedPackets >= delivery.UniquePackets {
		delivery.DuplicatePackets += delivery.ReceivedPackets - delivery.UniquePackets
	}
	delivery.EncodedHashMatches = receiver.ReconstructedSHA256 != "" &&
		receiver.ReconstructedSHA256 == publisher.EncodedStreamSHA256
	if ffmpeg == "" {
		delivery.DecodeStatus = "unavailable_ffmpeg_not_found"
		return directMediaFinishDelivery(delivery, latencies, jitterSamples)
	}
	decoded, err := directMediaDecode(ffmpeg, recoveredPath)
	if err != nil {
		delivery.DecodeStatus = "decode_failed: " + err.Error()
		return directMediaFinishDelivery(delivery, latencies, jitterSamples)
	}
	delivery.DecodeStatus = "decoded"
	delivery.DecodedFrames = decoded.Frames
	delivery.DecodedFrameHash = decoded.FrameHash
	delivery.DecodedHashMatches = decoded.Frames == sourceDecoded.Frames && decoded.FrameHash == sourceDecoded.FrameHash
	return directMediaFinishDelivery(delivery, latencies, jitterSamples)
}

type directMediaDecoded struct {
	Frames    uint64
	FrameHash string
}

func directMediaDecode(ffmpeg, path string) (directMediaDecoded, error) {
	cmd := exec.Command(ffmpeg, "-v", "error", "-f", "h264", "-i", path, "-an", "-f", "framemd5", "-")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return directMediaDecoded{}, fmt.Errorf("ffmpeg decode: %w: %s", err, strings.TrimSpace(string(output)))
	}
	digest := sha256.New()
	var frames uint64
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) < 6 {
			return directMediaDecoded{}, fmt.Errorf("unexpected framemd5 record %q", line)
		}
		frameHash := strings.TrimSpace(fields[len(fields)-1])
		if _, err := io.WriteString(digest, frameHash); err != nil {
			return directMediaDecoded{}, err
		}
		frames++
	}
	if err := scanner.Err(); err != nil {
		return directMediaDecoded{}, err
	}
	if frames == 0 {
		return directMediaDecoded{}, errors.New("FFmpeg decoded zero frames")
	}
	return directMediaDecoded{Frames: frames, FrameHash: hex.EncodeToString(digest.Sum(nil))}, nil
}

func directMediaFinishDelivery(delivery directMediaDelivery, latencies, jitterSamples []float64) directMediaDelivery {
	if len(latencies) > 0 {
		sort.Float64s(latencies)
		delivery.MeanLatencyMS = directMediaMean(latencies)
		delivery.P95LatencyMS = directMediaPercentile(latencies, 0.95)
		delivery.P99LatencyMS = directMediaPercentile(latencies, 0.99)
	}
	if len(jitterSamples) > 0 {
		delivery.MeanJitterMS = directMediaMean(jitterSamples)
	}
	return delivery
}

func directMediaRunSFUComparison(
	executable, source string,
	frameRate float64,
	publisher directMediaPublisher,
	receiverCount int,
	ffmpeg, trialDir string,
	resourceGuard *directMediaResourceGuard,
) directMediaSFUTrial {
	result := directMediaSFUTrial{ReceiverCount: receiverCount, ViewerDecodedFrames: "not_measured_by_existing_sfu_rtp_proof"}
	sfuDir := filepath.Join(trialDir, "matched-sfu")
	if err := os.Mkdir(sfuDir, 0o700); err != nil {
		result.Status, result.Error = "unavailable", err.Error()
		return result
	}
	before := directMediaReadInterfaceCounters("lo0")
	result.InterfaceBefore = before
	outputPath := filepath.Join(sfuDir, "sfu.json")
	stderrPath := filepath.Join(sfuDir, "sfu.stderr.log")
	output, err := os.OpenFile(outputPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		result.Status, result.Error = "unavailable", err.Error()
		return result
	}
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = output.Close()
		result.Status, result.Error = "unavailable", err.Error()
		return result
	}
	frameInterval := time.Duration(math.Round(float64(time.Second) / frameRate))
	duration := time.Duration(publisher.Frames) * frameInterval
	args := []string{
		"-mode=sfu-single",
		"-video-file", source,
		"-frame-rate", strconv.FormatFloat(frameRate, 'f', -1, 64),
		"-duration", duration.String(),
		"-sfu-publishers", "1",
		"-sfu-viewers-per-publisher", strconv.Itoa(receiverCount),
	}
	if resourceGuard != nil {
		args = append(args, "-bounded-local-experiment")
	}
	timeout := 10 * time.Minute
	if resourceGuard != nil {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdout = output
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = output.Close()
		_ = stderr.Close()
		result.Status, result.Error = "failed", fmt.Sprintf("start managed Hami SFU proof: %v", err)
		return result
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	nextResourceCheck := time.Now().Add(time.Second)
	var waitErr error
	for {
		select {
		case waitErr = <-done:
			goto sfuDone
		case <-ticker.C:
			log, readErr := os.ReadFile(stderrPath)
			if resourceGuard != nil && time.Now().After(nextResourceCheck) {
				nextResourceCheck = time.Now().Add(time.Second)
				if err := resourceGuard.checkDuringRun(); err != nil {
					result.Status = "aborted_resource_watchdog"
					result.Error = err.Error()
					if signalErr := cmd.Process.Signal(syscall.SIGTERM); signalErr != nil && !errors.Is(signalErr, os.ErrProcessDone) {
						result.Error += "; could not stop owned SFU process: " + signalErr.Error()
					}
					waitErr = <-done
					goto sfuDone
				}
			}
			if readErr != nil {
				continue
			}
			if reason := directMediaHostPreflightBlock(string(log)); reason != "" {
				result.Status = "blocked_host_preflight"
				result.Error = reason
				if signalErr := cmd.Process.Signal(syscall.SIGTERM); signalErr != nil && !errors.Is(signalErr, os.ErrProcessDone) {
					result.Error += "; could not stop owned SFU process: " + signalErr.Error()
				}
				waitErr = <-done
				goto sfuDone
			}
		case <-ctx.Done():
			result.Status = "timed_out"
			result.Error = fmt.Sprintf("Hami SFU proof exceeded %s", timeout)
			_ = cmd.Process.Signal(syscall.SIGTERM)
			waitErr = <-done
			goto sfuDone
		}
	}
sfuDone:
	_ = output.Close()
	_ = stderr.Close()
	result.InterfaceAfter = directMediaReadInterfaceCounters("lo0")
	result.InterfaceInputDelta = directMediaDelta(result.InterfaceBefore.InputBytes, result.InterfaceAfter.InputBytes)
	result.InterfaceOutputDelta = directMediaDelta(result.InterfaceBefore.OutputBytes, result.InterfaceAfter.OutputBytes)
	if result.Status == "blocked_host_preflight" || result.Status == "timed_out" ||
		result.Status == "aborted_resource_watchdog" {
		return result
	}
	raw, readErr := os.ReadFile(outputPath)
	if readErr != nil {
		if result.Error == "" {
			result.Error = readErr.Error()
		}
		result.Status = "failed"
		return result
	}
	var sfuResult directMediaSFUResult
	if err := json.Unmarshal(raw, &sfuResult); err != nil {
		result.Status = "failed"
		result.Error = fmt.Sprintf("parse Hami SFU result: %v", err)
		return result
	}
	result.Result = &sfuResult
	if result.Result.Error != "" {
		result.Status = "failed"
		result.Error = result.Result.Error
		return result
	}
	if waitErr != nil {
		result.Status = "failed"
		result.Error = waitErr.Error()
	}
	processUsage := result.Result.ProcessUsage
	result.ProcessUsage = &processUsage
	if result.Result.ProcessUsageError != "" {
		result.Error = "SFU process resource measurement: " + result.Result.ProcessUsageError
	}
	result.SourcePacketsExpected = publisher.Packets
	for _, viewer := range result.Result.Viewers {
		result.ApplicationPayloadBytes += viewer.Received.BytesReceived
		result.ApplicationRTPBytes += viewer.Received.RTPDatagramBytesReceived
		result.ViewerPackets += viewer.Received.PacketsReceived
		if result.TrackSourcePacketsRead == 0 {
			result.TrackSourcePacketsRead = viewer.RTPForwarding.TrackSourcePacketsRead
		}
	}
	result.SourcePacketCountMatches = result.TrackSourcePacketsRead == publisher.Packets
	if result.Status == "" {
		result.Status = "completed"
	}
	if ffmpeg == "" {
		result.ViewerDecodedFrames = "unavailable_ffmpeg_not_found"
	}
	if result.Result.VideoFramesSent == 0 {
		result.Status = "failed"
		result.Error = "Hami SFU reported zero source frames"
	}
	result.BoundedQualityPass = directMediaBoundedSFUQualityPass(
		result,
		publisher.Frames,
		publisher.Packets,
	)
	return result
}

func directMediaBoundedSFUQualityPass(
	trial directMediaSFUTrial,
	expectedFrames, expectedPackets uint64,
) bool {
	result := trial.Result
	if trial.Status != "completed" || result == nil || !result.LocalOnly ||
		result.PublisherState != "connected" || !result.UnauthorizedDenied ||
		result.LatencyPending != 0 || result.RTPWriteErrors != 0 ||
		len(result.ForwardingErrors) != 0 || !result.CleanupVerified ||
		expectedFrames == 0 || result.VideoFramesSent != expectedFrames ||
		result.MediaDurationMS <= 0 || len(result.Viewers) != trial.ReceiverCount ||
		!trial.SourcePacketCountMatches || trial.SourcePacketsExpected != expectedPackets ||
		trial.TrackSourcePacketsRead != expectedPackets {
		return false
	}
	for _, viewer := range result.Viewers {
		if !viewer.OnlyRequestedTrackReceived || viewer.PeerConnection != "connected" ||
			viewer.Received.PacketsReceived != expectedPackets ||
			viewer.RTPForwarding.TrackSourcePacketsRead != expectedPackets ||
			viewer.RTPForwarding.FanoutConsidered != expectedPackets ||
			viewer.RTPForwarding.WriteSucceeded != expectedPackets ||
			viewer.RTPForwarding.WriteErrors != 0 || viewer.RTPForwarding.QueueDropped != 0 ||
			viewer.Latency == nil || viewer.Latency.Frames != expectedFrames ||
			viewer.Latency.Unmatched != 0 || !viewer.Latency.PassP95 || !viewer.Latency.PassP99 {
			return false
		}
	}
	return true
}

func directMediaHostPreflightBlock(log string) string {
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "host_preflight=NOT_READY") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func directMediaDecideNext(trials []directMediaTrial) (string, string) {
	if len(trials) == 0 {
		return "inconclusive_no_trials", "Investigate why no bounded multicast trials completed."
	}
	packets, datagramBytes := trials[0].Publisher.Packets, trials[0].Publisher.DatagramBytes
	deliveryVerified := true
	sfuBlocked := false
	for _, trial := range trials {
		sfuBlocked = sfuBlocked || strings.Contains(trial.SFU.Status, "blocked")
		if trial.Publisher.Packets != packets || trial.Publisher.DatagramBytes != datagramBytes {
			return "publisher_traffic_varied", "Repeat the matched source and packetization check before inferring receiver scaling."
		}
		if len(trial.Receivers) != trial.ReceiverCount || !trial.CleanupVerified {
			deliveryVerified = false
			continue
		}
		for _, receiver := range trial.Receivers {
			if receiver.LostPackets != 0 || receiver.DuplicatePackets != 0 ||
				receiver.ReorderedPackets != 0 || !receiver.EncodedHashMatches ||
				!receiver.DecodedHashMatches || receiver.DecodedFrames == 0 {
				deliveryVerified = false
			}
		}
	}
	if deliveryVerified {
		if sfuBlocked {
			return "same_host_multicast_scaling_supported_sfu_comparison_blocked", "After the existing SFU host preflight reports normal memory pressure and acceptable swap use, rerun the matched SFU baseline; then seek explicit authorization for a separate-host multicast trial."
		}
		return "same_host_multicast_scaling_supported", "Use an explicitly authorized second host to test cross-host multicast delivery and capture AP-level airtime; do not infer Wi-Fi airtime from host counters."
	}
	return "multicast_delivery_or_decode_incomplete", "Investigate the first receiver with loss, encoded-hash mismatch, decode mismatch, or cleanup failure before attempting cross-host transmission."
}

func directMediaDecideExperimental(trials []directMediaTrial) (string, string) {
	validOneReceiverTrial := len(trials) == 1 && trials[0].ReceiverCount == 1
	validOneAndTwoReceiverTrials := len(trials) == 2 &&
		trials[0].ReceiverCount == 1 && trials[1].ReceiverCount == 2
	if !validOneReceiverTrial && !validOneAndTwoReceiverTrials {
		return "experimental_candidate_rejected_incomplete_matched_trials",
			"Preserve the partial evidence and rerun only after a one-receiver multicast/SFU pair completes under the bounded policy."
	}
	for _, trial := range trials {
		if !trial.CleanupVerified || len(trial.Receivers) != trial.ReceiverCount ||
			trial.SFU.Status != "completed" || trial.SFU.Result == nil ||
			!trial.SFU.BoundedQualityPass ||
			!trial.SFU.Result.LocalOnly || !trial.SFU.Result.CleanupVerified ||
			trial.SFU.Result.VideoFramesSent == 0 ||
			trial.SFU.Result.VideoFramesSent != trial.Publisher.Frames ||
			len(trial.SFU.Result.ForwardingErrors) != 0 || trial.SFU.Result.Error != "" ||
			!trial.SFU.SourcePacketCountMatches ||
			trial.SourceSHA256 == "" || trial.SourceSHA256 != trial.Publisher.SourceSHA256 {
			return "experimental_candidate_rejected_quality_or_cleanup_failure",
				"Reject the delivery candidate; investigate media correctness, the SFU proof, source identity, or owned-child cleanup before another trial."
		}
		for _, receiver := range trial.Receivers {
			if receiver.LostPackets != 0 || receiver.DuplicatePackets != 0 ||
				receiver.ReorderedPackets != 0 || !receiver.EncodedHashMatches ||
				!receiver.DecodedHashMatches || receiver.DecodedFrames == 0 {
				return "experimental_candidate_rejected_multicast_quality_regression",
					"Reject the multicast candidate because receiver packet integrity or decoded-frame identity failed."
			}
		}
		if len(trial.SFU.Result.Viewers) != trial.ReceiverCount {
			return "experimental_candidate_rejected_sfu_receiver_mismatch",
				"Reject the comparison because the SFU did not report every matched receiver."
		}
		if trial.InterfaceBefore.Status != "measured" || trial.InterfaceAfter.Status != "measured" ||
			trial.SFU.InterfaceBefore.Status != "measured" || trial.SFU.InterfaceAfter.Status != "measured" {
			return "experimental_candidate_rejected_egress_measurement_unavailable",
				"Reject the advantage claim because one or both arms lack measured loopback interface counters."
		}
		for _, viewer := range trial.SFU.Result.Viewers {
			if viewer.PeerConnection != "connected" || viewer.RTPForwarding.WriteErrors != 0 ||
				viewer.RTPForwarding.QueueDropped != 0 || viewer.Received.PacketsReceived == 0 {
				return "experimental_candidate_rejected_sfu_quality_failure",
					"Reject the comparison because the SFU arm reported a disconnected viewer, forwarding error, queue drop, or no received packets."
			}
		}
	}
	comparison := trials[len(trials)-1]
	direct := comparison.InterfaceOutputDelta
	sfu := comparison.SFU.InterfaceOutputDelta
	if direct == 0 || sfu == 0 || float64(direct) > float64(sfu)*(1-directMediaExperimentalMinEgressImprovementRatio) ||
		sfu-direct < 1024 {
		return "experimental_candidate_rejected_no_meaningful_egress_advantage",
			fmt.Sprintf("Retain the baseline: same-host loopback did not show at least 10%% and 1 KiB lower measured interface egress for multicast at %d receiver(s). Repeat on an isolated network before claiming network savings.", comparison.ReceiverCount)
	}
	return "experimental_candidate_retained_loopback_egress",
		"Retain only as a same-host loopback result: repeat the matched comparison on an isolated physical network before making any cross-host, Wi-Fi, or LiveKit superiority claim."
}

func directMediaAppendLedger(store string, cycle *directMediaCycle) error {
	trialEventIDs := make([]string, 0, len(cycle.Trials))
	for _, trial := range cycle.Trials {
		payload := map[string]any{
			"receiver_count":           trial.ReceiverCount,
			"multicast_group":          trial.MulticastGroup,
			"interface":                trial.Interface,
			"port":                     trial.Port,
			"ttl":                      trial.TTL,
			"publisher_packets":        trial.Publisher.Packets,
			"publisher_payload_bytes":  trial.Publisher.PayloadBytes,
			"publisher_datagram_bytes": trial.Publisher.DatagramBytes,
			"receivers":                trial.Receivers,
			"interface_before":         trial.InterfaceBefore,
			"interface_after":          trial.InterfaceAfter,
			"cleanup_verified":         trial.CleanupVerified,
			"matched_sfu":              trial.SFU,
			"source_sha256":            trial.SourceSHA256,
			"encoded_stream_sha256":    trial.EncodedStreamSHA256,
			"failure":                  trial.Failure,
			"results_directory":        cycle.ResultsDirectory,
		}
		event, err := appendCoreEvent(store, "direct_media_trial", directMediaAlgorithmVersion, payload)
		if err != nil {
			return fmt.Errorf("append direct-media trial to existing Core ledger: %w", err)
		}
		trialEventIDs = append(trialEventIDs, event.EventID)
	}
	if cycle.MachineObservationID != "" && len(trialEventIDs) > 0 {
		events, err := readCoreLedger(store)
		if err != nil {
			return fmt.Errorf("read direct-media pathway evidence: %w", err)
		}
		var observation coreObservation
		observationFound := false
		for _, event := range events {
			if event.EventID != cycle.MachineObservationID || event.EventType != "machine_observation" {
				continue
			}
			if err := json.Unmarshal(event.Payload, &observation); err != nil {
				return fmt.Errorf("decode machine observation %s for pathway model: %w", event.EventID, err)
			}
			observationFound = true
			break
		}
		if !observationFound {
			return fmt.Errorf("machine observation %s for pathway model is missing from the Core ledger", cycle.MachineObservationID)
		}
		model := buildCoreMachineModel(observation, cycle.MachineObservationID)
		addCoreDirectMediaPathway(&model, *cycle, trialEventIDs)
		modelEvent, err := appendCoreEvent(store, "machine_model", directMediaAlgorithmVersion, model)
		if err != nil {
			return fmt.Errorf("append observed direct-media machine model: %w", err)
		}
		cycle.MachineModelEventID = modelEvent.EventID
	}
	if cycle.CoreDiscovery != nil {
		cycle.CoreDiscovery.ObservedAt = cycle.CompletedAt
		cycle.CoreDiscovery.Outcome = cycle.Outcome
		switch {
		case len(cycle.Trials) == 0:
			cycle.CoreDiscovery.ActualAction = "Core selected the canary, but no media trial was launched"
		case cycle.Outcome == "experimental_candidate_rejected_resource_stop":
			cycle.CoreDiscovery.ActualAction = "Core stopped the managed SFU child after a runtime CPU-idle hard stop"
		case cycle.Trials[0].Publisher.Packets == 0:
			cycle.CoreDiscovery.ActualAction = "Core attempted a managed one-receiver canary, but the receiver failed before readiness; no publisher packets or SFU comparison were observed"
		default:
			cycle.CoreDiscovery.ActualAction = "Core launched and monitored the one-receiver managed local media canary"
		}
		discoveryEvent, err := appendCoreEvent(
			store, "direct_media_discovery", directMediaAlgorithmVersion, cycle.CoreDiscovery,
		)
		if err != nil {
			return fmt.Errorf("append Core direct-media discovery: %w", err)
		}
		cycle.DiscoveryEventID = discoveryEvent.EventID
	}
	cyclePayload := map[string]any{
		"hypothesis":                   cycle.Hypothesis,
		"hypothesis_origin":            cycle.HypothesisOrigin,
		"authorization":                cycle.Authorization,
		"source_revision":              cycle.SourceRevision,
		"working_tree_dirty":           cycle.WorkingTreeDirty,
		"source_sha256":                cycle.SourceSHA256,
		"executable_sha256":            cycle.ExecutableSHA256,
		"media_worker_executable":      cycle.MediaWorkerExecutable,
		"media_worker_sha256":          cycle.MediaWorkerSHA256,
		"network_interface":            cycle.Interface,
		"receiver_counts":              cycle.ReceiverCounts,
		"experimental_admission":       cycle.ExperimentalAdmission,
		"machine_observation_event_id": cycle.MachineObservationID,
		"machine_model_event_id":       cycle.MachineModelEventID,
		"discovery_event_id":           cycle.DiscoveryEventID,
		"core_discovery":               cycle.CoreDiscovery,
		"outcome":                      cycle.Outcome,
		"limitations":                  cycle.Limitations,
		"trial_event_ids":              trialEventIDs,
		"next_investigation":           cycle.NextInvestigation,
		"results_directory":            cycle.ResultsDirectory,
	}
	if _, err := appendCoreEvent(store, "direct_media_cycle", directMediaAlgorithmVersion, cyclePayload); err != nil {
		return fmt.Errorf("append direct-media cycle to existing Core ledger: %w", err)
	}
	if _, err := appendCoreEvent(store, "direct_media_next_investigation", directMediaAlgorithmVersion, map[string]any{
		"outcome":                      cycle.Outcome,
		"next_investigation":           cycle.NextInvestigation,
		"evidence_directory":           cycle.ResultsDirectory,
		"derived_from_receiver_counts": cycle.ReceiverCounts,
		"discovery_event_id":           cycle.DiscoveryEventID,
	}); err != nil {
		return fmt.Errorf("append next direct-media investigation to existing Core ledger: %w", err)
	}
	return nil
}

func addCoreDirectMediaPathway(model *coreMachineModel, cycle directMediaCycle, trialEventIDs []string) {
	limitations := []string{
		"Same-host loopback interface counters are not physical-network or Wi-Fi airtime measurements.",
		"Interface byte deltas may include concurrent traffic and are not per-flow electrical-layer observations.",
		"FFmpeg frame hashes establish decode identity, not display or perceptual quality.",
	}
	for index, trial := range cycle.Trials {
		if index >= len(trialEventIDs) {
			break
		}
		evidenceID := trialEventIDs[index]
		observedAt := trial.CompletedAt
		if observedAt.IsZero() {
			observedAt = trial.StartedAt
		}
		prefix := strings.ReplaceAll(evidenceID, "-", "_")
		publisherID := "media_publisher_" + prefix
		sourceID := "encoded_h264_" + prefix
		rtpID := "rtp_stream_" + prefix
		socketID := "udp_socket_" + prefix
		interfaceID := "network_interface_" + prefix
		physicalID := "physical_link_" + prefix
		sfuArmID := "matched_sfu_arm_" + prefix
		publisherObserved := trial.Publisher.Usage.PID > 0 || trial.Publisher.Packets > 0
		streamObserved := trial.Publisher.Packets > 0 && trial.EncodedStreamSHA256 != ""
		sfuStatus := trial.SFU.Status
		if sfuStatus == "" {
			sfuStatus = "not_run"
		}
		interfaceStatus := "unavailable"
		if trial.InterfaceBefore.Status == "measured" && trial.InterfaceAfter.Status == "measured" {
			interfaceStatus = "measured"
		}
		model.Entities = append(model.Entities,
			coreEntity{ID: publisherID, Kind: "managed_media_process", Status: coreObservedStatus(publisherObserved), Attributes: map[string]string{
				"role": "publisher", "pid": strconv.Itoa(trial.Publisher.Usage.PID),
				"management_scope": "core_managed_child",
				"source_sha256":    trial.Publisher.SourceSHA256,
				"frames":           strconv.FormatUint(trial.Publisher.Frames, 10),
				"user_cpu_ms":      strconv.FormatFloat(trial.Publisher.Usage.UserCPUMS, 'f', -1, 64),
				"system_cpu_ms":    strconv.FormatFloat(trial.Publisher.Usage.SystemCPUMS, 'f', -1, 64),
				"max_rss_bytes":    strconv.FormatUint(trial.Publisher.Usage.MaxRSSBytes, 10),
			}},
			coreEntity{ID: sourceID, Kind: "h264_annexb_source", Status: coreObservedStatus(trial.SourceSHA256 != ""), Attributes: map[string]string{
				"codec": "H.264", "source_sha256": trial.SourceSHA256,
			}},
			coreEntity{ID: rtpID, Kind: "rtp_stream", Status: coreObservedStatus(streamObserved), Attributes: map[string]string{
				"packets":               strconv.FormatUint(trial.Publisher.Packets, 10),
				"payload_bytes":         strconv.FormatUint(trial.Publisher.PayloadBytes, 10),
				"datagram_bytes":        strconv.FormatUint(trial.Publisher.DatagramBytes, 10),
				"packetizer":            trial.Publisher.PacketizationIdentity,
				"encoded_stream_sha256": trial.EncodedStreamSHA256,
			}},
			coreEntity{ID: socketID, Kind: "udp_multicast_endpoint", Status: coreObservedStatus(streamObserved), Attributes: map[string]string{
				"network_layer": "IPv4", "transport": "UDP", "group": trial.MulticastGroup,
				"port": strconv.Itoa(trial.Port), "ttl": strconv.Itoa(trial.TTL),
				"source_port": "not captured",
			}},
			coreEntity{ID: interfaceID, Kind: "network_interface", Status: interfaceStatus, Attributes: map[string]string{
				"name": trial.Interface, "observation_source": cycle.Interface.ObservationSource,
				"input_delta_bytes":       strconv.FormatUint(trial.InterfaceInputDelta, 10),
				"output_delta_bytes":      strconv.FormatUint(trial.InterfaceOutputDelta, 10),
				"counters_status":         interfaceStatus,
				"hardware_address_status": "not used to infer radio airtime",
			}},
			coreEntity{ID: physicalID, Kind: "physical_network_path", Status: "unknown", Attributes: map[string]string{
				"radio_airtime": "unknown", "driver_events": "not captured",
				"reason": "The trial used a host interface counter; no radio or PHY instrumentation was collected.",
			}},
			coreEntity{ID: sfuArmID, Kind: "matched_sfu_experiment", Status: sfuStatus, Attributes: map[string]string{
				"receiver_count":               strconv.Itoa(trial.SFU.ReceiverCount),
				"source_packets_expected":      strconv.FormatUint(trial.SFU.SourcePacketsExpected, 10),
				"track_source_packets_read":    strconv.FormatUint(trial.SFU.TrackSourcePacketsRead, 10),
				"source_packet_count_matches":  strconv.FormatBool(trial.SFU.SourcePacketCountMatches),
				"interface_output_delta_bytes": strconv.FormatUint(trial.SFU.InterfaceOutputDelta, 10),
				"endpoint":                     "not captured by this pathway model",
			}},
		)
		addRelation := func(from, relation, to, layer, mechanism, observation, evidenceClass string, confidence float64, relationLimitations ...string) {
			model.Relations = append(model.Relations, coreRelation{
				From: from, Relation: relation, To: to, Layer: layer, Mechanism: mechanism,
				Observation: observation, EvidenceID: evidenceID, ObservedAt: observedAt,
				Provenance: "hami_core_direct_media_trial", EvidenceClass: evidenceClass,
				Confidence: confidence, Limitations: append([]string(nil), relationLimitations...),
			})
		}
		if publisherObserved {
			addRelation("hami-media", "launches_managed_child", publisherID, "process", "Core-managed executable lifecycle",
				fmt.Sprintf("Publisher PID %d and %d packets were recorded in the trial.", trial.Publisher.Usage.PID, trial.Publisher.Packets), "DIRECTLY_OBSERVED", 1)
			addRelation(publisherID, "reads", sourceID, "application", "H.264 source SHA-256 and frame count",
				fmt.Sprintf("Publisher consumed source %s and emitted %d frames.", trial.SourceSHA256, trial.Publisher.Frames), "DIRECTLY_OBSERVED", 1)
			if trial.Publisher.Usage.PID > 0 {
				addRelation(publisherID, "consumes_cpu", "cpu", "resource", "process user/system CPU-time deltas",
					fmt.Sprintf("Publisher used %.3f ms user CPU and %.3f ms system CPU.", trial.Publisher.Usage.UserCPUMS, trial.Publisher.Usage.SystemCPUMS), "DIRECTLY_OBSERVED", 0.98)
				addRelation(publisherID, "consumes_resident_memory", "memory", "resource", "process maximum RSS sample",
					fmt.Sprintf("Publisher maximum RSS was %d bytes; this is RSS, not a macOS phys_footprint measurement.", trial.Publisher.Usage.MaxRSSBytes), "DIRECTLY_OBSERVED", 0.9,
					"Maximum RSS is not equivalent to physical footprint or reclaimable memory.")
			}
		}
		if streamObserved {
			addRelation(sourceID, "packetized_as", rtpID, "transport", trial.Publisher.PacketizationIdentity,
				fmt.Sprintf("%d RTP packets carried encoded stream %s.", trial.Publisher.Packets, trial.EncodedStreamSHA256), "DIRECTLY_OBSERVED", 1)
			addRelation(rtpID, "sent_to", socketID, "transport", "UDP/IPv4 multicast with TTL 1",
				fmt.Sprintf("Publisher sent %d packets to %s:%d.", trial.Publisher.Packets, trial.MulticastGroup, trial.Port), "DIRECTLY_OBSERVED", 1)
		}
		interfaceEvidenceClass, interfaceConfidence := "UNKNOWN", float64(0)
		interfaceObservation := "Selected interface counters were unavailable for this arm."
		if interfaceStatus == "measured" {
			interfaceEvidenceClass, interfaceConfidence = "DIRECTLY_OBSERVED", 0.9
			interfaceObservation = fmt.Sprintf("The selected interface %s reported an output delta of %d bytes.", trial.Interface, trial.InterfaceOutputDelta)
		}
		addRelation(socketID, "egresses_on", interfaceID, "network_interface", "explicit selected interface and interface counters",
			interfaceObservation, interfaceEvidenceClass, interfaceConfidence,
			"Interface counters are whole-interface deltas and may include unrelated traffic.")
		addRelation(interfaceID, "continues_to", physicalID, "physical", "unavailable physical-layer instrumentation",
			"No radio airtime, access-point retransmission, driver-level, or electrical-layer event was measured.", "UNKNOWN", 0,
			"Do not infer Wi-Fi or physical-radio behavior from loopback or interface byte counters.")
		if trial.SFU.Status != "" {
			addRelation("hami-media", "runs_matched_sfu_arm", sfuArmID, "application", "Core-managed matched SFU trial",
				fmt.Sprintf("Matched SFU arm status was %s; track source packets read=%d/%d.", trial.SFU.Status, trial.SFU.TrackSourcePacketsRead, trial.SFU.SourcePacketsExpected), "DIRECTLY_OBSERVED", 1,
				"SFU network endpoint and per-flow physical-layer path were not captured.")
		}
		if trial.SFU.ProcessUsage != nil {
			sfuProcessID := "matched_sfu_process_" + prefix
			model.Entities = append(model.Entities, coreEntity{
				ID: sfuProcessID, Kind: "managed_sfu_process", Status: "observed",
				Attributes: map[string]string{
					"pid":           strconv.Itoa(trial.SFU.ProcessUsage.PID),
					"user_cpu_ms":   strconv.FormatFloat(trial.SFU.ProcessUsage.UserCPUMS, 'f', -1, 64),
					"system_cpu_ms": strconv.FormatFloat(trial.SFU.ProcessUsage.SystemCPUMS, 'f', -1, 64),
					"max_rss_bytes": strconv.FormatUint(trial.SFU.ProcessUsage.MaxRSSBytes, 10),
				},
			})
			addRelation(sfuArmID, "launches_managed_child", sfuProcessID, "process", "Core-managed SFU process usage",
				fmt.Sprintf("SFU child PID %d was measured.", trial.SFU.ProcessUsage.PID), "DIRECTLY_OBSERVED", 1)
			addRelation(sfuProcessID, "consumes_cpu", "cpu", "resource", "process user/system CPU-time deltas",
				fmt.Sprintf("SFU used %.3f ms user CPU and %.3f ms system CPU.", trial.SFU.ProcessUsage.UserCPUMS, trial.SFU.ProcessUsage.SystemCPUMS), "DIRECTLY_OBSERVED", 0.98)
			addRelation(sfuProcessID, "consumes_resident_memory", "memory", "resource", "process maximum RSS sample",
				fmt.Sprintf("SFU maximum RSS was %d bytes.", trial.SFU.ProcessUsage.MaxRSSBytes), "DIRECTLY_OBSERVED", 0.9,
				"Maximum RSS is not equivalent to physical footprint or reclaimable memory.")
		}
		if trial.SFU.Result != nil {
			for receiverIndex, viewer := range trial.SFU.Result.Viewers {
				viewerID := fmt.Sprintf("matched_sfu_receiver_%s_%d", prefix, receiverIndex+1)
				model.Entities = append(model.Entities, coreEntity{
					ID: viewerID, Kind: "matched_sfu_viewer", Status: viewer.PeerConnection,
					Attributes: map[string]string{
						"packets_received":  strconv.FormatUint(viewer.Received.PacketsReceived, 10),
						"packets_forwarded": strconv.FormatUint(viewer.RTPForwarding.WriteSucceeded, 10),
						"write_errors":      strconv.FormatUint(viewer.RTPForwarding.WriteErrors, 10),
						"queue_dropped":     strconv.FormatUint(viewer.RTPForwarding.QueueDropped, 10),
					},
				})
				addRelation(sfuArmID, "forwards_to", viewerID, "transport", "Pion/WebRTC viewer forwarding counters",
					fmt.Sprintf("Viewer state=%s, received=%d, forwarded=%d, write_errors=%d, queue_drops=%d.", viewer.PeerConnection, viewer.Received.PacketsReceived, viewer.RTPForwarding.WriteSucceeded, viewer.RTPForwarding.WriteErrors, viewer.RTPForwarding.QueueDropped), "DIRECTLY_OBSERVED", 0.98,
					"These are SFU forwarding counters; this trial does not equate packet receipt with decoded display.")
			}
		}
		for _, receiver := range trial.Receivers {
			receiverID := "media_receiver_" + prefix + "_" + strings.ReplaceAll(receiver.ReceiverID, "-", "_")
			decodedID := "decoded_h264_" + prefix + "_" + strings.ReplaceAll(receiver.ReceiverID, "-", "_")
			model.Entities = append(model.Entities,
				coreEntity{ID: receiverID, Kind: "managed_media_receiver", Status: "observed", Attributes: map[string]string{
					"receiver_id": receiver.ReceiverID, "packets": strconv.FormatUint(receiver.ReceivedPackets, 10),
					"process_id":    strconv.Itoa(receiver.ReceiverUsage.PID),
					"user_cpu_ms":   strconv.FormatFloat(receiver.ReceiverUsage.UserCPUMS, 'f', -1, 64),
					"system_cpu_ms": strconv.FormatFloat(receiver.ReceiverUsage.SystemCPUMS, 'f', -1, 64),
					"max_rss_bytes": strconv.FormatUint(receiver.ReceiverUsage.MaxRSSBytes, 10),
				}},
				coreEntity{ID: decodedID, Kind: "decoded_media", Status: receiver.DecodeStatus, Attributes: map[string]string{
					"frames":       strconv.FormatUint(receiver.DecodedFrames, 10),
					"frame_hash":   receiver.DecodedFrameHash,
					"hash_matches": strconv.FormatBool(receiver.DecodedHashMatches),
					"decoder":      cycle.Decoder,
				}},
			)
			addRelation(interfaceID, "delivers_to", receiverID, "network_interface", "receiver packet sequence and byte counters",
				fmt.Sprintf("Receiver observed %d/%d packets, %d lost, %d duplicated, %d reordered.", receiver.ReceivedPackets, receiver.ExpectedPackets, receiver.LostPackets, receiver.DuplicatePackets, receiver.ReorderedPackets), "DIRECTLY_OBSERVED", 1)
			addRelation(receiverID, "decodes_to", decodedID, "media", "FFmpeg decode and SHA-256 frame comparison",
				fmt.Sprintf("Receiver decoded %d frames; decoded hash match=%t.", receiver.DecodedFrames, receiver.DecodedHashMatches), "DIRECTLY_OBSERVED", 1,
				"Frame-hash equality does not prove display, audio continuity, or perceptual quality.")
			addRelation(receiverID, "consumes_cpu", "cpu", "resource", "process user/system CPU-time deltas",
				fmt.Sprintf("Receiver used %.3f ms user CPU and %.3f ms system CPU.", receiver.ReceiverUsage.UserCPUMS, receiver.ReceiverUsage.SystemCPUMS), "DIRECTLY_OBSERVED", 0.98)
			addRelation(receiverID, "consumes_resident_memory", "memory", "resource", "process maximum RSS sample",
				fmt.Sprintf("Receiver maximum RSS was %d bytes.", receiver.ReceiverUsage.MaxRSSBytes), "DIRECTLY_OBSERVED", 0.9,
				"Maximum RSS is not equivalent to physical footprint or reclaimable memory.")
		}
		pathStatus, evidenceClass, confidence := "incomplete loopback trial", "INCOMPLETE", float64(0.25)
		publisherStatus, packetizationStatus, deliveryStatus, decodeStatus := "not_observed", "not_observed", "not_observed", "not_observed"
		if publisherObserved {
			publisherStatus = "observed"
		}
		if streamObserved {
			packetizationStatus, deliveryStatus = "observed", "observed"
		}
		if len(trial.Receivers) > 0 {
			decodeStatus = "observed"
		}
		if streamObserved && len(trial.Receivers) == trial.ReceiverCount && trial.CleanupVerified {
			pathStatus, evidenceClass, confidence = "measured loopback trial", "DIRECTLY_OBSERVED", 0.98
		}
		pathLimitations := append([]string(nil), limitations...)
		if trial.Failure != "" {
			pathLimitations = append(pathLimitations, "Trial failure: "+trial.Failure)
		}
		model.ExecutionPaths = append(model.ExecutionPaths, coreExecutionPath{
			Name: "hami-core-direct-media-" + prefix, Status: pathStatus,
			EvidenceClass: evidenceClass, Confidence: confidence,
			Steps: []coreExecutionStep{
				{Operation: "managed H.264 publisher", Evidence: evidenceID, Status: publisherStatus},
				{Operation: "H.264 RTP packetization", Evidence: evidenceID, Status: packetizationStatus},
				{Operation: "UDP multicast socket/interface delivery", Evidence: evidenceID, Status: deliveryStatus},
				{Operation: "receiver packet verification and FFmpeg decode", Evidence: evidenceID, Status: decodeStatus},
				{Operation: "matched Hami SFU arm", Evidence: evidenceID, Status: sfuStatus},
				{Operation: "physical radio/PHY delivery", Evidence: evidenceID, Status: "unknown"},
			},
			Limitations: pathLimitations,
		})
	}
}

func coreObservedStatus(observed bool) string {
	if observed {
		return "observed"
	}
	return "not_observed"
}

func createDirectMediaRunDir(outputRoot string) (string, error) {
	if outputRoot == "" {
		outputRoot = filepath.Join("results", "hami-direct-media-"+time.Now().UTC().Format("20060102"))
	}
	root, err := filepath.Abs(outputRoot)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("create results root: %w", err)
	}
	runDir := filepath.Join(root, "cycle-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.Mkdir(runDir, 0o700); err != nil {
		return "", fmt.Errorf("create unique results directory %s: %w", runDir, err)
	}
	return runDir, nil
}

func writeDirectMediaExclusive(path string, contents []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("create evidence file %s without overwrite: %w", path, err)
	}
	if _, err := file.Write(contents); err != nil {
		_ = file.Close()
		return fmt.Errorf("write evidence file %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync evidence file %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close evidence file %s: %w", path, err)
	}
	return nil
}

func directMediaGroup(group string, port int) (*net.UDPAddr, error) {
	ip := net.ParseIP(group).To4()
	if ip == nil || !ip.IsMulticast() || ip[0] != 239 {
		return nil, fmt.Errorf("group %q must be an IPv4 administratively scoped multicast address in 239.0.0.0/8", group)
	}
	if port != 0 && (port < 1024 || port > 65535) {
		return nil, fmt.Errorf("port %d must be 0 or in 1024..65535", port)
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}

func allocateDirectMediaPort() (int, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return 0, fmt.Errorf("allocate isolated UDP port: %w", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	if err := conn.Close(); err != nil {
		return 0, fmt.Errorf("release UDP port reservation: %w", err)
	}
	if port < 1024 {
		return 0, fmt.Errorf("ephemeral port allocator returned restricted port %d", port)
	}
	return port, nil
}

func directMediaReadInterfaceCounters(name string) directMediaInterfaceCounters {
	result := directMediaInterfaceCounters{
		Interface:  name,
		ObservedAt: time.Now().UTC(),
		Status:     "unavailable",
	}
	output, err := exec.Command("netstat", "-ibn").CombinedOutput()
	if err != nil {
		result.Error = fmt.Sprintf("netstat -ibn: %v: %s", err, strings.TrimSpace(string(output)))
		return result
	}
	parsed, err := directMediaParseInterfaceCounters(string(output), name)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Status = "measured"
	result.InputBytes = parsed.InputBytes
	result.OutputBytes = parsed.OutputBytes
	result.InputPackets = parsed.InputPackets
	result.OutputPackets = parsed.OutputPackets
	return result
}

func directMediaParseInterfaceCounters(output, name string) (directMediaInterfaceCounters, error) {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[0] != name {
			continue
		}
		hasLinkAddress := false
		for _, field := range fields[1:] {
			if strings.HasPrefix(field, "<Link#") {
				hasLinkAddress = true
				break
			}
		}
		if !hasLinkAddress {
			continue
		}
		counters := fields[len(fields)-7:]
		values := make([]uint64, len(counters))
		valid := true
		for index, value := range counters {
			parsed, parseErr := strconv.ParseUint(value, 10, 64)
			if parseErr != nil {
				valid = false
				break
			}
			values[index] = parsed
		}
		if !valid {
			continue
		}
		return directMediaInterfaceCounters{
			Interface:     name,
			InputPackets:  values[0],
			InputBytes:    values[2],
			OutputPackets: values[3],
			OutputBytes:   values[5],
		}, nil
	}
	return directMediaInterfaceCounters{}, fmt.Errorf("netstat output did not contain parseable link counters for interface %s", name)
}

func directMediaDelta(before, after uint64) uint64 {
	if after < before {
		return 0
	}
	return after - before
}

func directMediaObserveInterface(iface *net.Interface) (directMediaInterfaceObservation, error) {
	observation := directMediaInterfaceObservation{
		Name:              iface.Name,
		Index:             iface.Index,
		Flags:             iface.Flags.String(),
		MulticastReported: iface.Flags&net.FlagMulticast != 0,
		HardwareAddress:   iface.HardwareAddr.String(),
		ObservationSource: "Go net.Interface plus Interface.Addrs; multicast support is reported by OS flags, not independently tested hardware capability",
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return observation, fmt.Errorf("read addresses for %s: %w", iface.Name, err)
	}
	for _, address := range addresses {
		observation.Addresses = append(observation.Addresses, address.String())
	}
	return observation, nil
}

func directMediaSourceIdentity() (revision string, dirty bool, executableHash string, err error) {
	revisionBytes, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", false, "", fmt.Errorf("read current Git revision: %w", err)
	}
	statusBytes, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		return "", false, "", fmt.Errorf("read current Git worktree state: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return "", false, "", fmt.Errorf("resolve current Hami executable: %w", err)
	}
	executableBytes, err := os.ReadFile(executable)
	if err != nil {
		return "", false, "", fmt.Errorf("read current Hami executable identity: %w", err)
	}
	sum := sha256.Sum256(executableBytes)
	return strings.TrimSpace(string(revisionBytes)), len(bytes.TrimSpace(statusBytes)) != 0, hex.EncodeToString(sum[:]), nil
}

func directMediaPercentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	index := int(float64(len(sorted)-1) * p)
	return sorted[index]
}

func directMediaMean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var total float64
	for _, value := range values {
		total += value
	}
	return total / float64(len(values))
}
