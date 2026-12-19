package hamicore

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCoreDeliveryCalculatesRatesAndForwardingAmplification(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	available := deliveryTestMetrics()
	beforeSFU := coreSFUObservation{
		ObservedAt: start, Endpoint: "http://127.0.0.1:8095/stats",
		Publishers: 2, Subscribers: 4, RTPIngressPackets: 100, RTPIngressPayloadBytes: 10_000,
		RTPForwardedPackets: 250, RTPForwardedPayloadBytes: 25_000,
		RTPQueueDrops: 3, ProcessCPUSeconds: 10,
		Rooms: []coreSFURoomObservation{{RoomID: "room-a", RTPIngressPayloadBytes: 10_000, RTPForwardedPayloadBytes: 25_000}},
	}
	beforeHost := deliveryTestHost(start, 100_000, 200_000)
	previous := buildCoreDeliveryObservation(beforeSFU, beforeHost, available, nil)

	afterSFU := beforeSFU
	afterSFU.Rooms = append([]coreSFURoomObservation(nil), beforeSFU.Rooms...)
	afterSFU.ObservedAt = start.Add(2 * time.Second)
	afterSFU.RTPIngressPackets += 20
	afterSFU.RTPIngressPayloadBytes += 2_000
	afterSFU.RTPForwardedPackets += 80
	afterSFU.RTPForwardedPayloadBytes += 6_000
	afterSFU.RTPQueueDrops += 1
	afterSFU.ProcessCPUSeconds += 0.5
	afterSFU.Rooms[0].RTPIngressPayloadBytes += 2_000
	afterSFU.Rooms[0].RTPForwardedPayloadBytes += 6_000
	afterHost := deliveryTestHost(start.Add(2*time.Second), 106_000, 204_000)
	observation := buildCoreDeliveryObservation(afterSFU, afterHost, available, &previous)

	assertDeliveryMetric(t, observation.Deltas.IngressPayloadBytesPerSecond, 1_000)
	assertDeliveryMetric(t, observation.Deltas.ForwardedPayloadBytesPerSecond, 3_000)
	assertDeliveryMetric(t, observation.Deltas.ForwardedToIngressAmplification, 3)
	assertDeliveryMetric(t, observation.Deltas.ForwardedPerActiveSubscriber, 750)
	assertDeliveryMetric(t, observation.Deltas.ForwardedPerPublisher, 1_500)
	assertDeliveryMetric(t, observation.Deltas.ServerCPUPercentOfOneCore, 25)
	if observation.Host.NetworkTransmitBytesPerSecond.Status != "available" {
		t.Fatalf("host network measurement = %+v", observation.Host)
	}
	assertDeliveryMetric(t, observation.Host.NetworkTransmitBytesPerSecond, 2_000)
	assertDeliveryMetric(t, observation.Deltas.HostTransmitToForwardedPayload, 2.0/3.0)
	if len(observation.Deltas.Rooms) != 1 ||
		observation.Deltas.Rooms[0].RTPForwardedPayloadBytes.Value == nil ||
		*observation.Deltas.Rooms[0].RTPForwardedPayloadBytes.Value != 6_000 {
		t.Fatalf("per-room forwarded-byte delta = %+v", observation.Deltas.Rooms)
	}
	if observation.Host.NetworkIsHamiOnly || !observation.Host.NetworkIsHostWide {
		t.Fatalf("host traffic scope was mislabeled: %+v", observation.Host)
	}
	if observation.Deltas.PacketLoss.Status != "unavailable" ||
		observation.Deltas.Retransmissions.Status != "unavailable" ||
		observation.Deltas.PerTrackForwarding.Status != "unavailable" {
		t.Fatalf("unexposed metrics were not marked unavailable: %+v", observation.Deltas)
	}
}

func TestCoreDeliveryInvalidCountersAndZeroDenominatorsStayUnavailable(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	available := deliveryTestMetrics()
	before := coreSFUObservation{
		ObservedAt: start, Publishers: 0, Subscribers: 0,
		RTPIngressPayloadBytes: 100, RTPForwardedPayloadBytes: 500,
	}
	prev := buildCoreDeliveryObservation(before, deliveryTestHost(start, 100, 100), available, nil)
	after := before
	after.ObservedAt = start.Add(time.Second)
	after.RTPIngressPayloadBytes = 100
	after.RTPForwardedPayloadBytes = 10
	current := buildCoreDeliveryObservation(after, deliveryTestHost(start.Add(time.Second), 200, 200), available, &prev)
	if current.Deltas.RTPForwardedPayloadBytes.Status != "unavailable" ||
		current.Deltas.RTPForwardedPayloadBytes.Reason == "" {
		t.Fatalf("counter reset did not produce explicit unavailable delta: %+v", current.Deltas.RTPForwardedPayloadBytes)
	}
	for _, metric := range []coreDeliveryMetric{
		current.Deltas.ForwardedToIngressAmplification,
		current.Deltas.ForwardedPerActiveSubscriber,
		current.Deltas.ForwardedPerPublisher,
		current.Deltas.HostTransmitToForwardedPayload,
	} {
		if metric.Status != "unavailable" || metric.Value != nil {
			t.Fatalf("invalid derived result was presented as a value: %+v", metric)
		}
	}

	missing := deliveryTestMetrics()
	delete(missing, "rtp_ingress_payload_bytes")
	withoutIngress := buildCoreDeliveryObservation(after, deliveryTestHost(start.Add(2*time.Second), 300, 300), missing, &prev)
	if withoutIngress.Deltas.RTPIngressPayloadBytes.Status != "unavailable" ||
		!strings.Contains(withoutIngress.Deltas.RTPIngressPayloadBytes.Reason, "absent") {
		t.Fatalf("missing counter was not identified: %+v", withoutIngress.Deltas.RTPIngressPayloadBytes)
	}
}

func TestCoreDeliveryRejectsHostInterfaceResetAndRecreation(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	available := deliveryTestMetrics()
	sfu := coreSFUObservation{ObservedAt: start, RTPIngressPayloadBytes: 10, RTPForwardedPayloadBytes: 20}
	previous := buildCoreDeliveryObservation(sfu, deliveryTestHost(start, 1_000, 2_000), available, nil)

	resetHost := deliveryTestHost(start.Add(time.Second), 900, 2_100)
	reset := buildCoreDeliveryObservation(coreSFUObservation{
		ObservedAt: start.Add(time.Second), RTPIngressPayloadBytes: 20, RTPForwardedPayloadBytes: 30,
	}, resetHost, available, &previous)
	if reset.Host.NetworkReceiveBytesPerSecond.Status != "unavailable" {
		t.Fatalf("host counter reset yielded a rate: %+v", reset.Host)
	}

	recreatedHost := deliveryTestHost(start.Add(2*time.Second), 1_100, 2_200)
	recreatedHost.NetworkInterfaces[0].name = "recreated-device"
	recreated := buildCoreDeliveryObservation(coreSFUObservation{
		ObservedAt: start.Add(2 * time.Second), RTPIngressPayloadBytes: 30, RTPForwardedPayloadBytes: 40,
	}, recreatedHost, available, &previous)
	if recreated.Host.NetworkTransmitBytesPerSecond.Status != "unavailable" {
		t.Fatalf("interface recreation yielded aggregate rate: %+v", recreated.Host)
	}
	if recreated.Host.NetworkInterfaces[0].CounterStatus != "interface_recreated" {
		t.Fatalf("interface recreation status = %+v", recreated.Host.NetworkInterfaces[0])
	}
}

func TestCoreNetworkInterfaceParsersDoNotPersistNames(t *testing.T) {
	linux, err := parseCoreLinuxNetworkInterfaceCounters(
		"Inter-| Receive | Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n" +
			"eth0: 1000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0\nlo: 88 1 0 0 0 0 0 0 99 1 0 0 0 0 0 0\n",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(linux) != 1 || linux[0].ReceiveBytes != 1000 || linux[0].TransmitBytes != 9000 {
		t.Fatalf("Linux interface counters = %+v", linux)
	}
	mac, err := parseCoreDarwinNetworkInterfaceCounters(
		"Name Mtu Network Address Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll\n" +
			"en0 1500 <Link#4> aa:bb:cc:dd:ee:ff 10 0 1200 20 0 3400 0\n" +
			"lo0 16384 <Link#1> 00:00:00:00:00:00 1 0 10 1 0 10 0\n",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(mac) != 1 || mac[0].ReceiveBytes != 1200 || mac[0].TransmitBytes != 3400 {
		t.Fatalf("macOS interface counters = %+v", mac)
	}
	data, err := json.Marshal(append(linux, mac...))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "eth0") || strings.Contains(string(data), "en0") ||
		strings.Contains(string(data), "aa:bb:cc:dd:ee:ff") {
		t.Fatalf("interface name or MAC escaped into persisted shape: %s", data)
	}
	if _, err := parseCoreLinuxNetworkInterfaceCounters(
		"Inter-| Receive | Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n" +
			"eth0: malformed 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0\n",
	); err == nil {
		t.Fatal("malformed Linux interface counter was silently ignored")
	}
	if _, err := parseCoreDarwinNetworkInterfaceCounters(
		"Name Mtu Network Address Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll\n" +
			"en0 1500 <Link#4> aa:bb:cc:dd:ee:ff 10 0 invalid 20 0 3400 0\n",
	); err == nil {
		t.Fatal("malformed macOS interface counter was silently ignored")
	}
}

func TestCoreDeliveryHostMeasurementsMarkMissingMetricsUnavailable(t *testing.T) {
	readings := selectedHostMeasurements([]coreReading{{
		Name: "memory_used_bytes", Unit: "bytes", Status: "inaccessible",
		Reason: "reader permission denied",
	}})
	if len(readings) != 8 {
		t.Fatalf("selected host metrics count = %d, want 8", len(readings))
	}
	if readings[0].Name != "system_cpu_utilization" || readings[0].Status != "unavailable" {
		t.Fatalf("missing CPU metric was not explicit: %+v", readings[0])
	}
	if readings[2].Name != "memory_used_bytes" || readings[2].Status != "inaccessible" ||
		readings[2].Reason != "reader permission denied" {
		t.Fatalf("existing unavailable metric details were lost: %+v", readings[2])
	}
}

func TestCoreDeliveryStatsIntegrationRequiresBearerAndTracksMissingFields(t *testing.T) {
	const adminKey = "hami-core-delivery-admin-key-at-least-32-bytes"
	var authorized bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorized = r.Header.Get("Authorization") == "Bearer "+adminKey
		if !authorized {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"active_rooms":1,"publishers":1,"subscribers":2,"subscriptions":2,"receiver_feedback":{"eligible_subscriptions":2,"receiver_report_fresh_subscriptions":1,"receiver_rtt_fresh_subscriptions":1,"receiver_feedback_freshness_window_ms":30000,"receiver_rtt_p50_ms":150,"receiver_rtt_p95_ms":220,"receiver_loss_p50_fraction":0.03,"receiver_loss_p95_fraction":0.08,"receiver_loss_max_fraction":0.08},"rtp_ingress_packets":10,"rtp_ingress_payload_bytes":1000,"rtp_forwarded_packets":20,"rtp_forwarded_payload_bytes":2000,"rtp_queue_drops":1,"rooms":[{"room_id":"room-a","rtp_ingress_packets":10,"rtp_forwarded_payload_bytes":2000}]}`))
	}))
	defer server.Close()

	observation, available, err := observeCoreSFUWithAvailability(context.Background(), server.URL+"/stats", adminKey)
	if err != nil {
		t.Fatal(err)
	}
	if !authorized || !available["rtp_ingress_payload_bytes"] ||
		available["rtp_forwarded_payload_bytes"] != true ||
		available["room:room-a:rtp_forwarded_payload_bytes"] != true ||
		available["room:room-a:rtp_ingress_payload_bytes"] ||
		!available["receiver_feedback:eligible_subscriptions"] ||
		!available["receiver_feedback:receiver_report_fresh_subscriptions"] ||
		!available["receiver_feedback:receiver_rtt_fresh_subscriptions"] ||
		!available["receiver_feedback:receiver_feedback_freshness_window_ms"] ||
		!available["receiver_feedback:receiver_rtt_p50_ms"] ||
		!available["receiver_feedback:receiver_loss_p95_fraction"] {
		t.Fatalf("auth or metric availability incorrect: authorized=%t availability=%v", authorized, available)
	}
	if observation.ObservedAt.IsZero() {
		t.Fatal("stats capture timestamp missing")
	}
	if observation.ReceiverFeedback == nil ||
		observation.ReceiverFeedback.EligibleSubscriptions != 2 ||
		observation.ReceiverFeedback.ReceiverReportFreshSubscriptions != 1 ||
		observation.ReceiverFeedback.ReceiverRTTFreshSubscriptions != 1 ||
		observation.ReceiverFeedback.ReceiverFeedbackFreshnessWindowMS != 30000 ||
		observation.ReceiverFeedback.ReceiverRTTP50MS == nil ||
		*observation.ReceiverFeedback.ReceiverRTTP50MS != 150 ||
		observation.ReceiverFeedback.ReceiverLossP95Fraction == nil ||
		*observation.ReceiverFeedback.ReceiverLossP95Fraction != 0.08 {
		t.Fatalf("receiver feedback fields not decoded: %+v", observation.ReceiverFeedback)
	}
	deltas := buildCoreDeliveryDeltas(observation, coreObservation{}, coreDeliveryHostObservation{}, available, nil)
	if deltas.ReceiverReportCoverageFraction.Status != "available" ||
		deltas.ReceiverReportCoverageFraction.Value == nil || *deltas.ReceiverReportCoverageFraction.Value != 0.5 ||
		deltas.ReceiverRTTP50MS.Value == nil || *deltas.ReceiverRTTP50MS.Value != 150 {
		t.Fatalf("first-sample feedback gauges = %+v", deltas)
	}
	withoutFeedback := buildCoreDeliveryDeltas(coreSFUObservation{Subscriptions: 2}, coreObservation{}, coreDeliveryHostObservation{}, nil, nil)
	if withoutFeedback.ReceiverReportCoverageFraction.Status != "unavailable" ||
		withoutFeedback.ReceiverRTTP50MS.Status != "unavailable" ||
		withoutFeedback.ReceiverLossP95Fraction.Status != "unavailable" {
		t.Fatalf("missing feedback was converted to zero: %+v", withoutFeedback)
	}
}

func TestCoreObserveDeliveryCommandPersistsLinkedEvidenceWithoutCredentials(t *testing.T) {
	const adminKey = "hami-core-delivery-admin-key-at-least-32-bytes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+adminKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"active_rooms":1,"publishers":1,"subscribers":1,"rtp_ingress_packets":1,"rtp_ingress_payload_bytes":1200,"rtp_forwarded_packets":1,"rtp_forwarded_payload_bytes":1200,"rtp_queue_drops":0,"process_cpu_seconds":1,"process_heap_alloc_bytes":2048,"rooms":[{"room_id":"room-a","publishers":1,"subscribers":1,"rtp_ingress_packets":1,"rtp_ingress_payload_bytes":1200,"rtp_forwarded_packets":1,"rtp_forwarded_payload_bytes":1200,"rtp_queue_drops":0}]}`))
	}))
	defer server.Close()
	t.Setenv("HAMI_ADMIN_KEY", adminKey)

	store := filepath.Join(t.TempDir(), "delivery.jsonl")
	oldStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	runErr := runCoreObserveDeliveryCommand([]string{
		"-store", store, "-url", server.URL + "/stats", "-count", "1",
	})
	_ = writer.Close()
	os.Stdout = oldStdout
	output, readErr := io.ReadAll(reader)
	_ = reader.Close()
	if runErr != nil {
		t.Fatalf("run observe-delivery: %v", runErr)
	}
	if readErr != nil {
		t.Fatalf("read command output: %v", readErr)
	}
	if !json.Valid(bytes.TrimSpace(output)) {
		t.Fatalf("command output is not one JSON record: %s", output)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].EventType != "delivery_observation" ||
		events[1].EventType != "delivery_observation_model" {
		t.Fatalf("delivery evidence events = %+v", events)
	}
	if events[0].Producer != "hami_core_delivery_observer" ||
		events[1].Producer != "hami_core_delivery_model_builder" ||
		!bytes.Contains(events[1].Payload, []byte(events[0].EventID)) {
		t.Fatalf("delivery evidence provenance/link is missing: %+v", events)
	}
	if bytes.Contains(output, []byte(adminKey)) || bytes.Contains(events[0].Payload, []byte(adminKey)) {
		t.Fatal("admin key leaked into command output or evidence")
	}
}

func deliveryTestMetrics() map[string]bool {
	return map[string]bool{
		"rtp_ingress_packets": true, "rtp_ingress_payload_bytes": true,
		"rtp_forwarded_packets": true, "rtp_forwarded_payload_bytes": true,
		"rtp_queue_drops": true, "process_cpu_seconds": true,
		"room:room-a:rtp_ingress_packets":         true,
		"room:room-a:rtp_ingress_payload_bytes":   true,
		"room:room-a:rtp_forwarded_packets":       true,
		"room:room-a:rtp_forwarded_payload_bytes": true,
		"room:room-a:rtp_queue_drops":             true,
	}
}

func deliveryTestHost(at time.Time, received, sent uint64) coreObservation {
	return coreObservation{
		ObservedAt: at, OS: "linux", Architecture: "amd64", NetworkCountersAt: at,
		NetworkInterfaces: []coreNetworkInterfaceCounter{{
			InterfaceID: "interface-01", ReceiveBytes: received, TransmitBytes: sent,
			Status: "available", name: "eth0",
		}},
		Measurements: []coreReading{
			{Name: "memory_available_bytes", Value: 1 << 30, Unit: "bytes", Status: "available"},
		},
	}
}

func assertDeliveryMetric(t *testing.T, got coreDeliveryMetric, want float64) {
	t.Helper()
	if got.Status != "available" || got.Value == nil || mathAbs(*got.Value-want) > 1e-8 {
		t.Fatalf("metric = %+v, want %v", got, want)
	}
}

func mathAbs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}
