package hamicore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pion/rtp"
	"golang.org/x/net/ipv4"
)

type directMediaPacketConnFunc func([]byte, *ipv4.ControlMessage, net.Addr) (int, error)

func (f directMediaPacketConnFunc) WriteTo(packet []byte, control *ipv4.ControlMessage, addr net.Addr) (int, error) {
	return f(packet, control, addr)
}

func TestDirectMulticastRTPWriterWritePreservesSerializedDatagram(t *testing.T) {
	packet := &rtp.Packet{
		Header: rtp.Header{
			Version:          2,
			Padding:          true,
			PaddingSize:      2,
			Extension:        true,
			ExtensionProfile: 0xBEDE,
			SequenceNumber:   0x1234,
			Timestamp:        0x56789abc,
			SSRC:             0x10203040,
		},
		Payload: []byte{0x65, 0xaa, 0xbb},
	}
	raw, err := packet.Marshal()
	if err != nil {
		t.Fatalf("marshal test RTP packet: %v", err)
	}

	var written []byte
	writer := &directMulticastRTPWriter{
		conn: directMediaPacketConnFunc(func(datagram []byte, _ *ipv4.ControlMessage, _ net.Addr) (int, error) {
			written = append([]byte(nil), datagram...)
			return len(datagram), nil
		}),
		group: &net.UDPAddr{IP: net.ParseIP("239.255.42.99"), Port: 5000},
	}
	n, err := writer.Write(raw)
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if n != len(raw) || !bytes.Equal(written, raw) {
		t.Fatalf("Write() sent %d bytes %x, want the exact %d-byte datagram %x", n, written, len(raw), raw)
	}
	if len(writer.result.PacketRecords) != 1 {
		t.Fatalf("packet record count = %d, want 1", len(writer.result.PacketRecords))
	}
	record := writer.result.PacketRecords[0]
	if record.SequenceNumber != packet.SequenceNumber || record.RTPTimestamp != packet.Timestamp ||
		record.Marker != packet.Marker || record.DatagramBytes != len(raw) || record.PayloadBytes != len(packet.Payload) {
		t.Fatalf("packet record = %+v, does not describe the parsed RTP datagram", record)
	}
}

func TestDirectMulticastRTPWriterFansOutUnicastWithoutChangingSourcePacket(t *testing.T) {
	packet := &rtp.Packet{
		Header:  rtp.Header{Version: 2, SequenceNumber: 7, Timestamp: 9000},
		Payload: []byte{0x65, 0xaa},
	}
	raw, err := packet.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	destinations := []*net.UDPAddr{
		{IP: net.ParseIP("192.168.1.10"), Port: 5000},
		{IP: net.ParseIP("192.168.1.11"), Port: 5000},
	}
	var sent []string
	control := &ipv4.ControlMessage{IfIndex: 42}
	writer := &directMulticastRTPWriter{
		conn: directMediaPacketConnFunc(func(datagram []byte, message *ipv4.ControlMessage, address net.Addr) (int, error) {
			if !bytes.Equal(datagram, raw) {
				t.Fatalf("unicast copy = %x, want original RTP datagram %x", datagram, raw)
			}
			if message == nil || message.IfIndex != control.IfIndex {
				t.Fatalf("unicast interface control = %+v, want interface index %d", message, control.IfIndex)
			}
			sent = append(sent, address.String())
			return len(datagram), nil
		}),
		destinations: destinations,
		control:      control,
	}
	n, err := writer.Write(raw)
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if n != len(raw) {
		t.Fatalf("Write() returned %d bytes, want source datagram size %d", n, len(raw))
	}
	if len(sent) != len(destinations) || sent[0] != destinations[0].String() || sent[1] != destinations[1].String() {
		t.Fatalf("sent destinations = %v, want %v", sent, destinations)
	}
	if writer.result.Packets != 1 || writer.result.EgressPackets != 2 ||
		writer.result.DatagramBytes != uint64(len(raw)*2) ||
		writer.result.EgressPayloadBytes != uint64(len(packet.Payload)*2) ||
		len(writer.result.PacketRecords) != 1 {
		t.Fatalf("unicast fan-out counters = %+v", writer.result)
	}
}

func TestDirectMulticastRTPWriterPreservesPartialUnicastFanoutEvidence(t *testing.T) {
	packet := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 8}, Payload: []byte{0x65}}
	raw, err := packet.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	writer := &directMulticastRTPWriter{
		conn: directMediaPacketConnFunc(func(datagram []byte, _ *ipv4.ControlMessage, _ net.Addr) (int, error) {
			writes++
			if writes == 2 {
				return 0, errors.New("receiver route unavailable")
			}
			return len(datagram), nil
		}),
		destinations: []*net.UDPAddr{
			{IP: net.ParseIP("192.168.1.10"), Port: 5000},
			{IP: net.ParseIP("192.168.1.11"), Port: 5000},
		},
	}
	if _, err := writer.Write(raw); err == nil {
		t.Fatal("Write() succeeded despite a failed destination")
	}
	if writer.result.Packets != 1 || writer.result.EgressPackets != 1 ||
		writer.result.DatagramBytes != uint64(len(raw)) || len(writer.result.PacketRecords) != 1 ||
		len(writer.result.TransmissionErrors) != 1 {
		t.Fatalf("partial fanout evidence = %+v", writer.result)
	}
}

func TestDirectMulticastRTPWriterWriteRejectsMalformedDatagram(t *testing.T) {
	writes := 0
	writer := &directMulticastRTPWriter{
		conn: directMediaPacketConnFunc(func([]byte, *ipv4.ControlMessage, net.Addr) (int, error) {
			writes++
			return 0, nil
		}),
	}
	if _, err := writer.Write([]byte{0x80}); err == nil {
		t.Fatal("Write() accepted a malformed RTP datagram")
	}
	if writes != 0 {
		t.Fatalf("malformed RTP datagram was transmitted %d times", writes)
	}
}

func TestWriteDirectH264PayloadReassemblesSingleAndSTAPA(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    []byte
		nals    uint64
	}{
		{
			name:    "single NAL",
			payload: []byte{0x65, 0xaa},
			want:    []byte{0, 0, 0, 1, 0x65, 0xaa},
			nals:    1,
		},
		{
			name:    "STAP-A",
			payload: []byte{0x78, 0, 2, 0x67, 1, 0, 2, 0x68, 2},
			want:    []byte{0, 0, 0, 1, 0x67, 1, 0, 0, 0, 1, 0x68, 2},
			nals:    2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			var fuBuffer []byte
			var fuActive bool
			var nals uint64
			if err := writeDirectH264Payload(&output, test.payload, &fuBuffer, &fuActive, &nals); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(output.Bytes(), test.want) || nals != test.nals {
				t.Fatalf("reconstructed=%x NALs=%d, want %x NALs=%d", output.Bytes(), nals, test.want, test.nals)
			}
		})
	}
}

func TestWriteDirectH264PayloadReassemblesFUA(t *testing.T) {
	var output bytes.Buffer
	var fuBuffer []byte
	var fuActive bool
	var nals uint64
	for _, payload := range [][]byte{
		{0x7c, 0x85, 0xaa},
		{0x7c, 0x05, 0xbb},
		{0x7c, 0x45, 0xcc},
	} {
		if err := writeDirectH264Payload(&output, payload, &fuBuffer, &fuActive, &nals); err != nil {
			t.Fatal(err)
		}
	}
	want := []byte{0, 0, 0, 1, 0x65, 0xaa, 0xbb, 0xcc}
	if !bytes.Equal(output.Bytes(), want) || nals != 1 || fuActive {
		t.Fatalf("reconstructed=%x NALs=%d FU-active=%t, want %x, 1, false", output.Bytes(), nals, fuActive, want)
	}
}

func TestWriteDirectH264PayloadRejectsMalformedFragments(t *testing.T) {
	tests := [][]byte{
		nil,
		{0x78, 0, 5, 0x67},
		{0x7c, 0x05, 0xaa},
	}
	for _, payload := range tests {
		var output bytes.Buffer
		var fuBuffer []byte
		var fuActive bool
		var nals uint64
		if err := writeDirectH264Payload(&output, payload, &fuBuffer, &fuActive, &nals); err == nil {
			t.Fatalf("writeDirectH264Payload(%x) unexpectedly succeeded", payload)
		}
	}
}

func TestDirectMediaGroupRequiresScopedIPv4Multicast(t *testing.T) {
	if _, err := directMediaGroup("239.255.42.99", 1024); err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"127.0.0.1", "224.0.0.1", "ff02::1"} {
		if _, err := directMediaGroup(group, 1024); err == nil {
			t.Fatalf("directMediaGroup(%q, 1024) unexpectedly succeeded", group)
		}
	}
	if _, err := directMediaGroup("239.255.42.99", 80); err == nil {
		t.Fatal("directMediaGroup accepted a restricted port")
	}
}

func TestDirectMediaUnicastDestinationRequiresLocalIPv4AndUsablePort(t *testing.T) {
	for _, value := range []string{
		"192.168.1.20:5000",
		"10.0.0.5:65535",
		"127.0.0.1:5000",
		"169.254.1.2:5000",
	} {
		if _, err := directMediaUnicastDestination(value); err != nil {
			t.Errorf("directMediaUnicastDestination(%q): %v", value, err)
		}
	}
	for _, value := range []string{
		"8.8.8.8:5000",
		"192.168.1.20:80",
		"192.168.1.20:65536",
		"receiver.example:5000",
		"[::1]:5000",
		"[::ffff:192.168.1.20]:5000",
	} {
		if _, err := directMediaUnicastDestination(value); err == nil {
			t.Errorf("directMediaUnicastDestination(%q) unexpectedly succeeded", value)
		}
	}
}

func TestDirectMediaIPv4SubnetContainsRejectsNetworkAndBroadcastAddresses(t *testing.T) {
	_, subnet, err := net.ParseCIDR("192.168.1.20/24")
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"192.168.1.20", "192.168.1.99"} {
		if !directMediaIPv4SubnetContains(subnet, net.ParseIP(address)) {
			t.Errorf("subnet should contain receiver address %s", address)
		}
	}
	for _, address := range []string{"192.168.1.0", "192.168.1.255", "192.168.2.1"} {
		if directMediaIPv4SubnetContains(subnet, net.ParseIP(address)) {
			t.Errorf("subnet should reject non-host address %s", address)
		}
	}
}

func TestDirectMediaWorkerContractIsValidatedBeforeUse(t *testing.T) {
	valid := []byte(`{"schema":"hami-media-direct-media-worker/v1","commands":["direct-media-publish","direct-media-receive"],"receiver_self_test_command":"--self-test"}`)
	if err := validateDirectMediaWorkerContract(valid); err != nil {
		t.Fatalf("valid worker contract rejected: %v", err)
	}
	for _, invalid := range [][]byte{
		[]byte(`{"schema":"other/v1","commands":["direct-media-publish","direct-media-receive"],"receiver_self_test_command":"--self-test"}`),
		[]byte(`{"schema":"hami-media-direct-media-worker/v1","commands":["direct-media-publish"],"receiver_self_test_command":"--self-test"}`),
		[]byte(`{"schema":"hami-media-direct-media-worker/v1","commands":["direct-media-publish","direct-media-receive"]}`),
		[]byte(`not json`),
	} {
		if err := validateDirectMediaWorkerContract(invalid); err == nil {
			t.Errorf("invalid worker contract accepted: %s", invalid)
		}
	}
	worker := filepath.Join(t.TempDir(), "hami-media-worker")
	probe := `#!/bin/sh
if [ "$1" = "direct-media-contract" ]; then
  printf '%s\n' '{"schema":"hami-media-direct-media-worker/v1","commands":["direct-media-publish","direct-media-receive"],"receiver_self_test_command":"--self-test"}'
elif [ "$1" = "direct-media-receive" ] && [ "$2" = "--self-test" ]; then
  printf '%s\n' '{"ready":true,"self_test":true,"command":"direct-media-receive","network_started":false}'
else
  echo "unexpected worker invocation" >&2
  exit 2
fi
`
	if err := os.WriteFile(worker, []byte(probe), 0o700); err != nil {
		t.Fatal(err)
	}
	resolved, contract, err := directMediaResolveWorkerExecutable(worker)
	if err != nil {
		t.Fatalf("contract-compatible executable rejected: %v", err)
	}
	if resolved != worker {
		t.Fatalf("resolved worker = %q, want %q", resolved, worker)
	}
	if contract.Schema != "hami-media-direct-media-worker/v1" ||
		!containsDirectMediaCommand(contract.Commands, "direct-media-publish") ||
		!containsDirectMediaCommand(contract.Commands, "direct-media-receive") ||
		contract.ReceiverSelfTestCommand != "--self-test" {
		t.Fatalf("resolved worker contract = %+v", contract)
	}
}

func TestDirectMediaWorkerContractAdvertisesComparisonTransports(t *testing.T) {
	contract := currentDirectMediaWorkerContract()
	if len(contract.Transports) != 2 || contract.Transports[0] != "multicast" || contract.Transports[1] != "unicast" {
		t.Fatalf("worker transports = %v, want multicast and unicast", contract.Transports)
	}
}

func TestDirectMediaReceiverSelfTestSubprocessReadinessAndFailure(t *testing.T) {
	const modeEnv = "HAMI_CORE_DIRECT_MEDIA_SELF_TEST_CHILD"
	if mode := os.Getenv(modeEnv); mode != "" {
		args := []string{"direct-media-receive", "--self-test"}
		if mode == "invalid" {
			args = append(args, "--unexpected")
		}
		if err := Run(args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	run := func(mode string) ([]byte, error) {
		command := exec.Command(os.Args[0], "-test.run=^TestDirectMediaReceiverSelfTestSubprocessReadinessAndFailure$")
		command.Env = append(os.Environ(), modeEnv+"="+mode)
		return command.CombinedOutput()
	}

	output, err := run("ready")
	if err != nil {
		t.Fatalf("receiver self-test subprocess failed: %v: %s", err, output)
	}
	var readiness struct {
		Ready          bool   `json:"ready"`
		SelfTest       bool   `json:"self_test"`
		Command        string `json:"command"`
		NetworkStarted bool   `json:"network_started"`
	}
	if err := json.Unmarshal(output, &readiness); err != nil {
		t.Fatalf("decode receiver self-test readiness: %v: %s", err, output)
	}
	if !readiness.Ready || !readiness.SelfTest || readiness.Command != "direct-media-receive" ||
		readiness.NetworkStarted {
		t.Fatalf("unsafe or incomplete receiver self-test response: %+v", readiness)
	}

	output, err = run("invalid")
	if err == nil || !strings.Contains(string(output), "flag provided but not defined") {
		t.Fatalf("invalid receiver self-test invocation = %v, output %q", err, output)
	}
}

func TestDirectMediaTrialDoesNotLaunchPublisherBeforeReceiverReadiness(t *testing.T) {
	worker := filepath.Join(t.TempDir(), "failing-worker")
	script := `#!/bin/sh
if [ "$1" = "direct-media-receive" ]; then
  echo "fixture receiver startup failure" >&2
  exit 23
fi
if [ "$1" = "direct-media-publish" ]; then
  echo "publisher must not launch" >&2
  exit 24
fi
exit 2
`
	if err := os.WriteFile(worker, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(interfaces) == 0 {
		t.Skip("host has no network interface for the read-only interface-counter snapshot")
	}
	trialDirectory := filepath.Join(t.TempDir(), "trial")
	if err := os.Mkdir(trialDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	trial, err := directMediaRunTrial(
		context.Background(),
		worker, "unused-source", strings.Repeat("a", 64), 5, &interfaces[0],
		"239.255.42.99", 0, 1, 1, "", directMediaDecoded{}, trialDirectory, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "receiver 1 failed before readiness") {
		t.Fatalf("receiver startup failure = %v, want explicit readiness failure", err)
	}
	if trial.Publisher.Packets != 0 {
		t.Fatalf("failed readiness returned publisher packets: %+v", trial.Publisher)
	}
	for _, path := range []string{
		filepath.Join(trialDirectory, "publisher.json"),
		filepath.Join(trialDirectory, "publisher.stderr.log"),
	} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("publisher artifact exists before receiver readiness: %s (%v)", path, statErr)
		}
	}
}

func TestDirectMediaTrialCancellationAndPartialStartupCleanOwnedReceivers(t *testing.T) {
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(interfaces) == 0 {
		t.Skip("host has no network interface for the read-only interface-counter snapshot")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name          string
		mode          string
		receiverCount int
		cancel        bool
		wantError     string
	}{
		{name: "cancellation before readiness", mode: "cancel", receiverCount: 1, cancel: true, wantError: "context canceled"},
		{name: "partial receiver startup", mode: "partial", receiverCount: 2, wantError: "receiver 2 failed before readiness"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			pidPath := filepath.Join(directory, "receiver.pid")
			publisherMarker := filepath.Join(directory, "publisher.started")
			t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_HELPER", test.mode)
			t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_PID", pidPath)
			t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_PUBLISHER", publisherMarker)
			t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_BINARY", binary)

			worker := filepath.Join(directory, "worker")
			script := `#!/bin/sh
if [ "$1" = "direct-media-publish" ]; then
  printf started > "$HAMI_DIRECT_MEDIA_LIFECYCLE_PUBLISHER"
  exit 0
fi
receiver_id=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--receiver-id" ]; then
    receiver_id="$2"
    shift 2
  else
    shift
  fi
done
export HAMI_DIRECT_MEDIA_LIFECYCLE_RECEIVER_ID="$receiver_id"
exec "$HAMI_DIRECT_MEDIA_LIFECYCLE_BINARY" -test.run=^TestDirectMediaLifecycleWorkerHelper$
`
			if err := os.WriteFile(worker, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			trialDir := filepath.Join(directory, "trial")
			if err := os.Mkdir(trialDir, 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() {
				_, runErr := directMediaRunTrial(
					ctx, worker, "unused-source", strings.Repeat("a", 64),
					5, &interfaces[0], "239.255.42.99", 0, 1,
					test.receiverCount, "", directMediaDecoded{}, trialDir, nil,
				)
				result <- runErr
			}()
			if test.cancel {
				pid := waitForPIDFile(t, pidPath)
				cancel()
				if err := <-result; err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("cancelled trial error = %v, want %q", err, test.wantError)
				}
				waitForProcessExit(t, pid)
			} else {
				if err := <-result; err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("partial startup error = %v, want %q", err, test.wantError)
				}
				waitForProcessExit(t, waitForPIDFile(t, pidPath))
				cancel()
			}
			if _, err := os.Stat(publisherMarker); !os.IsNotExist(err) {
				t.Fatalf("publisher launched before all receivers were ready: %v", err)
			}
		})
	}
}

func TestDirectMediaLifecycleWorkerHelper(t *testing.T) {
	mode := os.Getenv("HAMI_DIRECT_MEDIA_LIFECYCLE_HELPER")
	if mode == "" {
		return
	}
	if mode == "partial" && os.Getenv("HAMI_DIRECT_MEDIA_LIFECYCLE_RECEIVER_ID") == "receiver-02" {
		os.Exit(23)
	}
	pidPath := os.Getenv("HAMI_DIRECT_MEDIA_LIFECYCLE_PID")
	if mode == "ignore-term" {
		signal.Ignore(syscall.SIGTERM)
		if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			os.Exit(24)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		os.Exit(24)
	}
	if mode == "partial" {
		fmt.Println(`{"ready":true}`)
	}
	<-signals
	os.Exit(0)
}

func TestDirectMediaReceiverCleanupIsIdempotent(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(interfaces) == 0 {
		t.Skip("host has no network interface")
	}
	directory := t.TempDir()
	pidPath := filepath.Join(directory, "receiver.pid")
	t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_HELPER", "partial")
	t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_PID", pidPath)
	t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_BINARY", binary)
	worker := filepath.Join(directory, "worker")
	script := `#!/bin/sh
receiver_id=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--receiver-id" ]; then
    receiver_id="$2"
    shift 2
  else
    shift
  fi
done
export HAMI_DIRECT_MEDIA_LIFECYCLE_RECEIVER_ID="$receiver_id"
exec "$HAMI_DIRECT_MEDIA_LIFECYCLE_BINARY" -test.run=^TestDirectMediaLifecycleWorkerHelper$
`
	if err := os.WriteFile(worker, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	process, err := startDirectMediaReceiver(
		context.Background(), worker, interfaces[0].Name, "239.255.42.99", 30000, 1, directory, nil,
	)
	if err != nil {
		t.Fatalf("start managed receiver: %v", err)
	}
	pid := waitForPIDFile(t, pidPath)
	if err := stopDirectMediaReceiver(process); err != nil {
		t.Fatalf("first receiver cleanup: %v", err)
	}
	if err := stopDirectMediaReceiver(process); err != nil {
		t.Fatalf("duplicate receiver cleanup: %v", err)
	}
	waitForProcessExit(t, pid)
}

func TestDirectMediaPublisherCancellationEscalatesAndReaps(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(t.TempDir(), "publisher.pid")
	t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_HELPER", "ignore-term")
	t.Setenv("HAMI_DIRECT_MEDIA_LIFECYCLE_PID", pidPath)
	command := exec.Command(binary, "-test.run=^TestDirectMediaLifecycleWorkerHelper$")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	pid := waitForPIDFile(t, pidPath)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = directMediaWaitManagedCommand(ctx, command, nil)
	if err == nil || !strings.Contains(err.Error(), "publisher context ended") {
		t.Fatalf("publisher cancellation result = %v, want explicit cancellation", err)
	}
	waitForProcessExit(t, pid)
}

func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr != nil || pid <= 0 {
				t.Fatalf("invalid receiver PID file: %q, err=%v", data, parseErr)
			}
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("receiver PID file was not created: %s", path)
	return 0
}

func waitForProcessExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if err != nil {
			t.Fatalf("probe receiver PID %d: %v", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Core-owned receiver PID %d remained alive after cleanup", pid)
}

func TestDirectMediaClassifiesOnlyKnownPreMediaWorkerMismatch(t *testing.T) {
	resultsRoot := t.TempDir()
	resultsDirectory := filepath.Join(resultsRoot, "cycle")
	receiverLog := filepath.Join(resultsDirectory, "multicast-rx-01", "receiver-01", "receiver.stderr.log")
	if err := os.MkdirAll(filepath.Dir(receiverLog), 0o700); err != nil {
		t.Fatal(err)
	}
	stderr := []byte(`hami-core: unknown core command "direct-media-receive"`)
	if err := os.WriteFile(receiverLog, stderr, 0o600); err != nil {
		t.Fatal(err)
	}
	cycle := directMediaCycle{
		Outcome:          "incomplete",
		ResultsDirectory: resultsDirectory,
		Trials: []directMediaTrial{{
			ReceiverCount: 1,
			Failure:       "receiver 1 failed before readiness: EOF",
		}},
	}
	cycleBytes, err := json.Marshal(cycle)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resultsDirectory, "cycle.json"), cycleBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	workerEvent, err := appendCoreEvent(store, "direct_media_worker_contract", directMediaAlgorithmVersion,
		directMediaWorkerContractEvidence{
			Executable: "/tmp/hami-media",
			SHA256:     strings.Repeat("a", 64),
			Contract: directMediaWorkerContract{
				Schema:                  "hami-media-direct-media-worker/v1",
				Commands:                []string{"direct-media-publish", "direct-media-receive"},
				ReceiverSelfTestCommand: "--self-test",
			},
			VerifiedAt: time.Now().UTC(),
		})
	if err != nil {
		t.Fatal(err)
	}
	cycleEvent, err := appendCoreEvent(store, "direct_media_cycle", directMediaAlgorithmVersion, map[string]any{
		"outcome":           "incomplete",
		"results_directory": resultsDirectory,
	})
	if err != nil {
		t.Fatal(err)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := directMediaClassifyKnownWorkerMismatch(events, resultsRoot, workerEvent.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if evidence == nil || evidence.CycleEventID != cycleEvent.EventID ||
		evidence.WorkerContractEventID != workerEvent.EventID ||
		len(evidence.CycleFileSHA256) != 64 || len(evidence.ReceiverStderrSHA256) != 64 {
		t.Fatalf("known pre-media failure was not precisely classified: %+v", evidence)
	}

	if err := os.WriteFile(receiverLog, []byte("receiver failed for another reason"), 0o600); err != nil {
		t.Fatal(err)
	}
	evidence, err = directMediaClassifyKnownWorkerMismatch(events, resultsRoot, workerEvent.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if evidence != nil {
		t.Fatalf("unrelated receiver failure was eligible for retry: %+v", evidence)
	}

	if err := os.WriteFile(receiverLog, stderr, 0o600); err != nil {
		t.Fatal(err)
	}
	cycle.Trials[0].Publisher.Packets = 1
	cycleBytes, err = json.Marshal(cycle)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resultsDirectory, "cycle.json"), cycleBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	evidence, err = directMediaClassifyKnownWorkerMismatch(events, resultsRoot, workerEvent.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if evidence != nil {
		t.Fatalf("failure with publisher media activity was eligible for retry: %+v", evidence)
	}
}

func TestDirectMediaReceiverEvaluationCountsLossDuplicateAndReorder(t *testing.T) {
	publisher := directMediaPublisher{
		PacketRecords: []directMediaPacket{
			{SequenceNumber: 40, AtUnixNano: 1_000_000},
			{SequenceNumber: 41, AtUnixNano: 2_000_000},
			{SequenceNumber: 42, AtUnixNano: 3_000_000},
		},
		EncodedStreamSHA256: "expected",
	}
	receiver := directMediaReceiver{
		ReceiverID: "r1",
		Packets:    3,
		PacketRecords: []directMediaPacket{
			{SequenceNumber: 42, AtUnixNano: 4_000_000},
			{SequenceNumber: 40, AtUnixNano: 5_000_000},
			{SequenceNumber: 40, AtUnixNano: 6_000_000},
		},
	}
	got := directMediaEvaluateReceiver(publisher, receiver, "", directMediaDecoded{}, "unused")
	if got.UniquePackets != 2 || got.LostPackets != 1 || got.DuplicatePackets != 1 ||
		got.ReorderedPackets != 1 || got.SequenceGaps != 1 {
		t.Fatalf("unexpected sequence evidence: %+v", got)
	}
}

func TestDirectMediaAuthorizationAndDerivedNextInvestigation(t *testing.T) {
	if err := runCoreDirectMediaCommand([]string{"--source", "unused"}); err == nil ||
		!strings.Contains(err.Error(), "--authorize-local-multicast") {
		t.Fatalf("missing explicit local-multicast authorization error = %v", err)
	}
	if err := runCoreDirectMediaCommand([]string{"--authorize-bounded-local-experiment"}); err == nil ||
		!strings.Contains(err.Error(), "--authorize-local-multicast") {
		t.Fatalf("bounded experiment without local-multicast authorization error = %v", err)
	}
	trials := []directMediaTrial{
		{
			ReceiverCount:   1,
			Publisher:       directMediaPublisher{Packets: 10, DatagramBytes: 100},
			CleanupVerified: true,
			Receivers: []directMediaDelivery{{
				LostPackets: 0, EncodedHashMatches: true, DecodedHashMatches: true, DecodedFrames: 5,
			}},
		},
		{
			ReceiverCount:   2,
			Publisher:       directMediaPublisher{Packets: 10, DatagramBytes: 100},
			CleanupVerified: true,
			Receivers: []directMediaDelivery{
				{LostPackets: 0, EncodedHashMatches: true, DecodedHashMatches: true, DecodedFrames: 5},
				{LostPackets: 0, EncodedHashMatches: true, DecodedHashMatches: true, DecodedFrames: 5},
			},
		},
	}
	outcome, next := directMediaDecideNext(trials)
	if outcome != "same_host_multicast_scaling_supported" ||
		!strings.Contains(next, "second host") || !strings.Contains(next, "airtime") {
		t.Fatalf("unexpected Hami decision: outcome=%q next=%q", outcome, next)
	}
	for index := range trials {
		trials[index].SFU.Status = "blocked_host_preflight"
	}
	outcome, next = directMediaDecideNext(trials)
	if outcome != "same_host_multicast_scaling_supported_sfu_comparison_blocked" ||
		!strings.Contains(next, "normal memory pressure") {
		t.Fatalf("unexpected preflight-constrained decision: outcome=%q next=%q", outcome, next)
	}
}

func TestDirectMediaExperimentalAdmissionUsesCurrentPressureAndRates(t *testing.T) {
	now := time.Now().UTC()
	previous := coreObservation{
		OS: "darwin", ResourceCountersAt: now,
		Measurements: []coreReading{
			{Name: "swapouts_total", Value: 100, Status: "available"},
		},
	}
	current := coreObservation{
		OS: "darwin", ResourceCountersAt: now.Add(5 * time.Second),
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: 1, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(7 << 30), Status: "available"},
			{Name: "swap_used_bytes", Value: float64(3 << 30), Status: "available"},
			{Name: "swap_free_bytes", Value: float64(1 << 30), Status: "available"},
			{Name: "swapouts_total", Value: 100, Status: "available"},
			{Name: "system_cpu_idle_percent", Value: 84, Status: "available"},
			{Name: "storage_available_bytes", Value: float64(100 << 30), Status: "available"},
		},
	}
	addCoreResourceDeltas(&current, previous)
	if failures := directMediaExperimentalFailures(
		current, true, directMediaExperimentalMinAvailableBytes, directMediaExperimentalMinAdmissionCPUIdle,
	); len(failures) != 0 {
		t.Fatalf("normal pressure with high historical swap and no swap-outs should be admitted: %v", failures)
	}

	for _, test := range []struct {
		name       string
		change     func(*coreObservation)
		wantReason string
	}{
		{
			name: "pressure",
			change: func(observation *coreObservation) {
				setCoreTestReading(observation, "memory_pressure_level", 2)
			},
			wantReason: "not NORMAL",
		},
		{
			name: "swap-outs",
			change: func(observation *coreObservation) {
				setCoreTestReading(observation, "swapouts_per_second", 0.2)
			},
			wantReason: "swap-outs are increasing",
		},
		{
			name: "available-memory",
			change: func(observation *coreObservation) {
				setCoreTestReading(observation, "memory_available_bytes", float64(3<<30))
			},
			wantReason: "available memory",
		},
		{
			name: "cpu",
			change: func(observation *coreObservation) {
				setCoreTestReading(observation, "system_cpu_idle_percent", 20)
			},
			wantReason: "CPU idle",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := current
			changed.Measurements = append([]coreReading(nil), current.Measurements...)
			test.change(&changed)
			if failures := directMediaExperimentalFailures(
				changed, true, directMediaExperimentalMinAvailableBytes, directMediaExperimentalMinAdmissionCPUIdle,
			); !strings.Contains(strings.Join(failures, "; "), test.wantReason) {
				t.Fatalf("bounded policy failures = %v, want %q", failures, test.wantReason)
			}
		})
	}
}

func TestDirectMediaAdmissionSummarySeparatesFailuresFromUnknowns(t *testing.T) {
	observation := coreObservation{
		OS: "darwin",
		Measurements: []coreReading{
			{Name: "memory_pressure_level", Value: 2, Status: "available"},
			{Name: "memory_available_bytes", Value: float64(3 << 30), Status: "available"},
			{Name: "swapouts_per_second", Value: 0, Status: "available"},
			{Name: "system_cpu_idle_percent", Value: 80, Status: "available"},
			{Name: "storage_available_bytes", Value: float64(100 << 30), Status: "available"},
		},
	}
	failures := directMediaExperimentalFailures(
		observation, true, directMediaExperimentalMinAvailableBytes, directMediaExperimentalMinAdmissionCPUIdle,
	)
	sample := directMediaObservationSummary(observation, "event-1", failures, true)
	if !containsString(sample.AdmissionFailures, "memory pressure level 2 is not NORMAL") ||
		!strings.Contains(strings.Join(sample.AdmissionFailures, "; "), "available memory") {
		t.Fatalf("known admission failures were not preserved: %+v", sample)
	}
	unknowns := strings.Join(sample.AdmissionUnknowns, "; ")
	if strings.Contains(unknowns, "pressure") || strings.Contains(unknowns, "available-memory") ||
		!strings.Contains(unknowns, "paging interval rates are unavailable") {
		t.Fatalf("known failures were mislabeled as unknown, or missing telemetry was omitted: %+v", sample)
	}

	baseline := directMediaObservationSummary(observation, "event-2", failures, false)
	if !strings.Contains(strings.Join(baseline.AdmissionUnknowns, "; "), "baseline-only") {
		t.Fatalf("first-sample baseline uncertainty was not recorded: %+v", baseline.AdmissionUnknowns)
	}
}

func TestDirectMediaExperimentalDecisionRequiresVerifiedAdvantage(t *testing.T) {
	makeTrial := func(receiverCount int, directEgress, sfuEgress uint64) directMediaTrial {
		viewers := make([]directMediaSFUViewer, receiverCount)
		for i := range viewers {
			viewers[i].PeerConnection = "connected"
			viewers[i].Received.PacketsReceived = 100
			viewers[i].OnlyRequestedTrackReceived = true
			viewers[i].RTPForwarding.TrackSourcePacketsRead = 100
			viewers[i].RTPForwarding.FanoutConsidered = 100
			viewers[i].RTPForwarding.WriteSucceeded = 100
			viewers[i].Latency = &struct {
				Frames    uint64 `json:"frames"`
				Unmatched uint64 `json:"unmatched"`
				P95Nanos  int64  `json:"p95_ns"`
				P99Nanos  int64  `json:"p99_ns"`
				PassP95   bool   `json:"pass_p95"`
				PassP99   bool   `json:"pass_p99"`
			}{
				Frames: 90, PassP95: true, PassP99: true,
			}

		}
		receivers := make([]directMediaDelivery, receiverCount)
		for i := range receivers {
			receivers[i] = directMediaDelivery{
				LostPackets: 0, DuplicatePackets: 0, ReorderedPackets: 0,
				EncodedHashMatches: true, DecodedHashMatches: true, DecodedFrames: 90,
			}
		}
		return directMediaTrial{
			ReceiverCount: receiverCount,
			SourceSHA256:  "source-hash",
			Publisher: directMediaPublisher{
				Packets: 100, DatagramBytes: 10000, Frames: 90, SourceSHA256: "source-hash",
			},
			Receivers:            receivers,
			CleanupVerified:      true,
			InterfaceOutputDelta: directEgress,
			InterfaceBefore:      directMediaInterfaceCounters{Status: "measured"},
			InterfaceAfter:       directMediaInterfaceCounters{Status: "measured"},
			SFU: directMediaSFUTrial{
				Status:                   "completed",
				ReceiverCount:            receiverCount,
				SourcePacketsExpected:    100,
				TrackSourcePacketsRead:   100,
				SourcePacketCountMatches: true,
				InterfaceOutputDelta:     sfuEgress,
				InterfaceBefore:          directMediaInterfaceCounters{Status: "measured"},
				InterfaceAfter:           directMediaInterfaceCounters{Status: "measured"},
				Result: &directMediaSFUResult{
					MeasurementPass:    new(bool),
					LocalOnly:          true,
					PublisherState:     "connected",
					UnauthorizedDenied: true,
					CleanupVerified:    true,
					MediaDurationMS:    3000,
					VideoFramesSent:    90,
					Viewers:            viewers,
				},
			},
		}
	}
	trials := []directMediaTrial{
		makeTrial(1, 10000, 11000),
		makeTrial(2, 10000, 20000),
	}
	for index := range trials {
		trials[index].SFU.BoundedQualityPass = directMediaBoundedSFUQualityPass(
			trials[index].SFU,
			trials[index].Publisher.Frames,
			trials[index].Publisher.Packets,
		)
	}
	outcome, _ := directMediaDecideExperimental(trials)
	if outcome != "experimental_candidate_retained_loopback_egress" {
		t.Fatalf("decision with verified 50%% two-receiver egress reduction = %q", outcome)
	}
	oneReceiver := makeTrial(1, 10000, 12000)
	oneReceiver.SFU.BoundedQualityPass = directMediaBoundedSFUQualityPass(
		oneReceiver.SFU,
		oneReceiver.Publisher.Frames,
		oneReceiver.Publisher.Packets,
	)
	oneReceiverOutcome, _ := directMediaDecideExperimental([]directMediaTrial{oneReceiver})
	if oneReceiverOutcome != "experimental_candidate_retained_loopback_egress" {
		t.Fatalf("Core's bounded one-receiver matched decision = %q", oneReceiverOutcome)
	}
	if *trials[1].SFU.Result.MeasurementPass {
		t.Fatal("bounded comparison unexpectedly passed the existing full-duration production gate")
	}
	trials[1].SFU.Result.Viewers[0].Latency.PassP95 = false
	trials[1].SFU.BoundedQualityPass = directMediaBoundedSFUQualityPass(
		trials[1].SFU,
		trials[1].Publisher.Frames,
		trials[1].Publisher.Packets,
	)
	outcome, _ = directMediaDecideExperimental(trials)
	if outcome != "experimental_candidate_rejected_quality_or_cleanup_failure" {
		t.Fatalf("decision with failed bounded p95 quality gate = %q", outcome)
	}
	trials[1] = makeTrial(2, 10000, 10500)
	trials[1].SFU.BoundedQualityPass = directMediaBoundedSFUQualityPass(
		trials[1].SFU,
		trials[1].Publisher.Frames,
		trials[1].Publisher.Packets,
	)
	outcome, _ = directMediaDecideExperimental(trials)
	if outcome != "experimental_candidate_rejected_no_meaningful_egress_advantage" {
		t.Fatalf("decision without a 10%% egress improvement = %q", outcome)
	}
}

func setCoreTestReading(observation *coreObservation, name string, value float64) {
	for index := range observation.Measurements {
		if observation.Measurements[index].Name == name {
			observation.Measurements[index].Value = value
			return
		}
	}
	observation.Measurements = append(observation.Measurements, coreReading{
		Name: name, Value: value, Status: "available",
	})
}

func TestDirectMediaHostGateFailsClosed(t *testing.T) {
	for _, status := range []string{
		"blocked: used swap exceeds the existing 512 MiB stop rule",
		"unknown: swap usage unavailable",
		"",
	} {
		if directMediaHostGateAllows(coreResourceAssessment{ExistingMediaGate: status}) {
			t.Errorf("direct-media host gate allowed status %q", status)
		}
	}
	if !directMediaHostGateAllows(coreResourceAssessment{
		ExistingMediaGate: "meets_observed_existing_gates",
	}) {
		t.Fatal("direct-media host gate rejected an assessment that passes protected rules")
	}
}

func TestDirectMediaRecoversMostRecentCoreDecision(t *testing.T) {
	events := []coreLedgerEvent{
		{EventType: "direct_media_cycle", Payload: json.RawMessage(`{"outcome":"older","next_investigation":"old"}`)},
		{EventType: "direct_media_trial", Payload: json.RawMessage(`{}`)},
		{EventType: "direct_media_cycle", Payload: json.RawMessage(`{"outcome":"same_host_multicast_scaling_supported_sfu_comparison_blocked","next_investigation":"wait for the protected SFU gate"}`)},
	}
	outcome, next, err := latestDirectMediaCycleDecision(events)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != "same_host_multicast_scaling_supported_sfu_comparison_blocked" ||
		next != "wait for the protected SFU gate" {
		t.Fatalf("latest direct-media Core decision = (%q, %q)", outcome, next)
	}
}

func TestDirectMediaHostPreflightBlockExtractsReason(t *testing.T) {
	log := "host_preflight_sample={...}\nhost_preflight=NOT_READY reasons=\"memory pressure\" recheck_after=10m0s\n"
	if got := directMediaHostPreflightBlock(log); !strings.Contains(got, "memory pressure") {
		t.Fatalf("preflight block reason = %q", got)
	}
}

func TestDirectMediaParseInterfaceCountersHandlesBlankLinkAddress(t *testing.T) {
	output := `Name       Mtu   Network       Address            Ipkts Ierrs     Ibytes    Opkts Oerrs     Obytes  Coll
lo0        16384 <Link#1>                      41814607     0 63294763559 41814607     0 63294763559     0
lo0        16384 127           127.0.0.1       41814607     - 63294763559 41814607     - 63294763559     -`
	got, err := directMediaParseInterfaceCounters(output, "lo0")
	if err != nil {
		t.Fatal(err)
	}
	if got.InputPackets != 41814607 || got.OutputPackets != 41814607 ||
		got.InputBytes != 63294763559 || got.OutputBytes != 63294763559 {
		t.Fatalf("unexpected lo0 counters: %+v", got)
	}
	if _, err := directMediaParseInterfaceCounters(output, "en0"); err == nil {
		t.Fatal("missing interface counters unexpectedly parsed")
	}
}

func TestDirectMediaLedgerBuildsEvidenceLinkedPathway(t *testing.T) {
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	now := time.Now().UTC()
	observation := coreObservation{
		ObservedAt: now, OS: "darwin", Architecture: "arm64", GoVersion: "go1.27.4",
		Measurements: []coreReading{
			{Name: "physical_memory_bytes", Value: float64(16 << 30), Status: "available"},
			{Name: "network_interfaces", Value: 1, Status: "available"},
		},
	}
	machineEvent, err := appendCoreEvent(store, "machine_observation", directMediaAlgorithmVersion, observation)
	if err != nil {
		t.Fatal(err)
	}
	cycle := directMediaCycle{
		CompletedAt: now, Outcome: "experimental_candidate_rejected_no_meaningful_egress_advantage",
		MachineObservationID: machineEvent.EventID, Decoder: "ffmpeg",
		Interface:        directMediaInterfaceObservation{Name: "lo0", ObservationSource: "Go net.Interface"},
		ResultsDirectory: "results/test-cycle", ReceiverCounts: []int{1},
		CoreDiscovery: &directMediaCoreDiscovery{
			Status: "selected", HypothesisOrigin: "hami_core_runtime_evidence_rule",
			Hypothesis:  "bounded synthetic test hypothesis",
			EvidenceIDs: []string{machineEvent.EventID},
		},
		Trials: []directMediaTrial{{
			ReceiverCount: 1, Interface: "lo0", MulticastGroup: "239.255.42.99", Port: 12000, TTL: 1,
			StartedAt: now.Add(-time.Second), CompletedAt: now,
			SourceSHA256: "source-sha", EncodedStreamSHA256: "encoded-sha",
			Publisher: directMediaPublisher{
				SourceSHA256: "source-sha", EncodedStreamSHA256: "encoded-sha",
				Frames: 3, Packets: 2, PayloadBytes: 1200, DatagramBytes: 1280,
				PacketizationIdentity: "H.264 RTP packetizer",
				Usage:                 directMediaUsage{PID: 101, UserCPUMS: 4, SystemCPUMS: 2, MaxRSSBytes: 4096},
			},
			Receivers: []directMediaDelivery{{
				ReceiverID: "receiver-1", ExpectedPackets: 2, ReceivedPackets: 2,
				EncodedHashMatches: true, DecodedHashMatches: true, DecodedFrames: 3,
				DecodedFrameHash: "decoded-sha", DecodeStatus: "success",
				ReceiverUsage: directMediaUsage{PID: 102, UserCPUMS: 2, MaxRSSBytes: 2048},
			}},
			InterfaceBefore:      directMediaInterfaceCounters{Status: "measured"},
			InterfaceAfter:       directMediaInterfaceCounters{Status: "measured"},
			InterfaceOutputDelta: 1280, CleanupVerified: true,
			SFU: directMediaSFUTrial{
				Status: "aborted_resource_watchdog", ReceiverCount: 1,
				SourcePacketsExpected: 2, TrackSourcePacketsRead: 1,
			},
		}},
	}
	if err := directMediaAppendLedger(store, &cycle); err != nil {
		t.Fatalf("append evidence-linked direct-media cycle: %v", err)
	}
	if cycle.MachineModelEventID == "" || cycle.DiscoveryEventID == "" {
		t.Fatalf("cycle did not retain machine-model/discovery event IDs: %+v", cycle)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	var trialEventID string
	var model coreMachineModel
	foundModel, foundDiscovery, foundCycle := false, false, false
	for _, event := range events {
		switch event.EventType {
		case "direct_media_trial":
			trialEventID = event.EventID
		case "machine_model":
			if event.EventID == cycle.MachineModelEventID {
				if err := json.Unmarshal(event.Payload, &model); err != nil {
					t.Fatal(err)
				}
				foundModel = true
			}
		case "direct_media_discovery":
			foundDiscovery = foundDiscovery || event.EventID == cycle.DiscoveryEventID
		case "direct_media_cycle":
			foundCycle = true
		}
	}

	if !foundModel || !foundDiscovery || !foundCycle || trialEventID == "" {
		t.Fatalf("ledger lacks linked trial/model/discovery/cycle events: model=%t discovery=%t cycle=%t trial=%q", foundModel, foundDiscovery, foundCycle, trialEventID)
	}
	if model.ModelVersion != "hami-machine-model/v2" {
		t.Fatalf("machine model version = %q", model.ModelVersion)
	}
	relations := make(map[string]coreRelation)
	for _, relation := range model.Relations {
		if relation.EvidenceID == trialEventID {
			relations[relation.Relation] = relation
		}
	}

	for _, name := range []string{"packetized_as", "sent_to", "egresses_on", "delivers_to", "decodes_to"} {
		relation, exists := relations[name]
		if !exists || relation.Provenance != "hami_core_direct_media_trial" ||
			relation.ObservedAt.IsZero() || relation.Mechanism == "" || relation.Observation == "" {
			t.Fatalf("runtime pathway relation %q lacks event-linked evidence/provenance: %+v", name, relation)
		}
	}
	if relation := relations["continues_to"]; relation.EvidenceClass != "UNKNOWN" ||
		relation.Confidence != 0 || !strings.Contains(strings.Join(relation.Limitations, " "), "radio") {
		t.Fatalf("physical network was not explicitly left unknown: %+v", relation)
	}
}

func TestCoreDirectMediaPathwayDoesNotInventUnobservedSteps(t *testing.T) {
	model := coreMachineModel{}
	cycle := directMediaCycle{
		Interface: directMediaInterfaceObservation{Name: "lo0"},
		Trials: []directMediaTrial{{
			ReceiverCount: 1, Interface: "lo0", SourceSHA256: "source-sha",
			Failure: "receiver failed before readiness: EOF",
		}},
	}
	addCoreDirectMediaPathway(&model, cycle, []string{"event-failed-trial"})
	relations := make(map[string]bool)
	for _, relation := range model.Relations {
		relations[relation.Relation] = true
	}
	for _, unobserved := range []string{"launches_managed_child", "packetized_as", "sent_to", "delivers_to", "decodes_to", "runs_matched_sfu_arm"} {
		if relations[unobserved] {
			t.Errorf("failed trial fabricated %q relationship", unobserved)
		}
	}
	if len(model.ExecutionPaths) != 1 || model.ExecutionPaths[0].EvidenceClass != "INCOMPLETE" ||
		model.ExecutionPaths[0].Steps[0].Status != "not_observed" ||
		model.ExecutionPaths[0].Steps[1].Status != "not_observed" {
		t.Fatalf("failed trial pathway was not marked incomplete: %+v", model.ExecutionPaths)
	}
}
