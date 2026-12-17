package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

type udpImpairmentTestDatagram struct {
	data []byte
	addr net.Addr
	err  error
}

type udpImpairmentTestPacketConn struct {
	mu        sync.Mutex
	closeOnce sync.Once
	reads     chan udpImpairmentTestDatagram
	readCalls chan struct{}
	writes    []udpImpairmentTestDatagram
	closed    bool
}

func newUDPImpairmentTestPacketConn() *udpImpairmentTestPacketConn {
	return &udpImpairmentTestPacketConn{
		reads:     make(chan udpImpairmentTestDatagram, 4),
		readCalls: make(chan struct{}, 8),
	}
}

func (c *udpImpairmentTestPacketConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, nil, net.ErrClosed
	}
	c.mu.Unlock()
	c.readCalls <- struct{}{}
	datagram, ok := <-c.reads
	if !ok {
		return 0, nil, net.ErrClosed
	}
	n := copy(buffer, datagram.data)
	return n, datagram.addr, nil
}

func (c *udpImpairmentTestPacketConn) WriteTo(buffer []byte, addr net.Addr) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, net.ErrClosed
	}
	c.writes = append(c.writes, udpImpairmentTestDatagram{
		data: append([]byte(nil), buffer...),
		addr: addr,
	})
	return len(buffer), nil
}

func (c *udpImpairmentTestPacketConn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		close(c.reads)
		c.mu.Unlock()
	})
	return nil
}

func (*udpImpairmentTestPacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
}

func (*udpImpairmentTestPacketConn) SetDeadline(time.Time) error {
	return nil
}

func (*udpImpairmentTestPacketConn) SetReadDeadline(time.Time) error {
	return nil
}

func (*udpImpairmentTestPacketConn) SetWriteDeadline(time.Time) error {
	return nil
}

func (c *udpImpairmentTestPacketConn) queuedWrites() []udpImpairmentTestDatagram {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]udpImpairmentTestDatagram(nil), c.writes...)
}

type udpImpairmentTestMux struct {
	conn *udpImpairmentTestPacketConn
}

func (m *udpImpairmentTestMux) GetConn(string, net.Addr) (net.PacketConn, error) {
	return m.conn, nil
}

func (*udpImpairmentTestMux) RemoveConnByUfrag(string) {}

func (m *udpImpairmentTestMux) GetListenAddresses() []net.Addr {
	return []net.Addr{m.conn.LocalAddr()}
}

func (*udpImpairmentTestMux) Close() error {
	return nil
}

func TestUDPImpairmentMuxDropsOnlySelectedPeerInBothDirections(t *testing.T) {
	remoteA := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	remoteB := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50001}
	underlying := newUDPImpairmentTestPacketConn()
	controller := newUDPImpairmentController()
	mux := newUDPImpairmentMux(&udpImpairmentTestMux{conn: underlying}, controller)
	publisherConn, err := mux.GetConn("PublisherUfrag1234", underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn publisher: %v", err)
	}
	viewerConn, err := mux.GetConn("ViewerUfrag123456", underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn viewer: %v", err)
	}
	if _, err := controller.setEnabled("PublisherUfrag1234", true); err != nil {
		t.Fatalf("enable publisher impairment: %v", err)
	}

	buffer := make([]byte, 16)
	readResult := make(chan udpImpairmentTestDatagram, 1)
	go func() {
		n, addr, err := publisherConn.ReadFrom(buffer)
		if err != nil {
			readResult <- udpImpairmentTestDatagram{data: []byte(err.Error())}
			return
		}
		readResult <- udpImpairmentTestDatagram{data: append([]byte(nil), buffer[:n]...), addr: addr}
	}()
	<-underlying.readCalls
	underlying.reads <- udpImpairmentTestDatagram{data: []byte("drop-a"), addr: remoteA}
	<-underlying.readCalls
	underlying.reads <- udpImpairmentTestDatagram{data: []byte("drop-b"), addr: remoteB}
	<-underlying.readCalls
	if _, err := controller.setEnabled("PublisherUfrag1234", false); err != nil {
		t.Fatalf("restore publisher impairment: %v", err)
	}
	underlying.reads <- udpImpairmentTestDatagram{data: []byte("restored"), addr: remoteA}
	got := <-readResult
	if string(got.data) != "restored" || got.addr.String() != remoteA.String() {
		t.Fatalf("ReadFrom after restore = %q from %v, want restored from %s", got.data, got.addr, remoteA)
	}

	if _, err := controller.setEnabled("PublisherUfrag1234", true); err != nil {
		t.Fatalf("re-enable publisher impairment: %v", err)
	}
	if n, err := publisherConn.WriteTo([]byte("drop-a"), remoteA); err != nil || n != len("drop-a") {
		t.Fatalf("publisher WriteTo remote A: n=%d err=%v", n, err)
	}
	if n, err := publisherConn.WriteTo([]byte("drop-b"), remoteB); err != nil || n != len("drop-b") {
		t.Fatalf("publisher WriteTo remote B: n=%d err=%v", n, err)
	}
	if n, err := viewerConn.WriteTo([]byte("viewer"), remoteA); err != nil || n != len("viewer") {
		t.Fatalf("viewer WriteTo: n=%d err=%v", n, err)
	}
	writes := underlying.queuedWrites()
	if len(writes) != 1 || string(writes[0].data) != "viewer" || writes[0].addr.String() != remoteA.String() {
		t.Fatalf("underlying writes = %#v, want only the viewer's datagram", writes)
	}
	snapshots := controller.snapshotAll()
	publisherSnapshot := snapshotForAgent(t, snapshots, agentIDForUfrag("PublisherUfrag1234"))
	viewerSnapshot := snapshotForAgent(t, snapshots, agentIDForUfrag("ViewerUfrag123456"))
	if publisherSnapshot.DroppedReads != 2 || publisherSnapshot.DroppedWrites != 2 {
		t.Fatalf("publisher drop counters = %+v, want two reads and writes", publisherSnapshot)
	}
	if viewerSnapshot.DroppedReads != 0 || viewerSnapshot.DroppedWrites != 0 {
		t.Fatalf("viewer drop counters = %+v, want zero", viewerSnapshot)
	}
	if err := publisherConn.Close(); err != nil {
		t.Fatalf("close publisher connection: %v", err)
	}
	snapshots = controller.snapshotAll()
	publisherSnapshot = snapshotForAgent(t, snapshots, agentIDForUfrag("PublisherUfrag1234"))
	if publisherSnapshot.Registered || publisherSnapshot.Enabled {
		t.Fatalf("publisher impairment state after conn close = %+v, want removed and disabled", publisherSnapshot)
	}
	if got := controller.activeCount(); got != 1 {
		t.Fatalf("active agents after publisher close = %d, want viewer only", got)
	}
	if err := viewerConn.Close(); err != nil {
		t.Fatalf("close viewer connection: %v", err)
	}
}

func TestUDPImpairmentMuxSTUNBindingOnlyFiltersSelectedUfrag(t *testing.T) {
	remote := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	underlying := newUDPImpairmentTestPacketConn()
	controller := newUDPImpairmentController()
	mux := newUDPImpairmentMux(&udpImpairmentTestMux{conn: underlying}, controller)
	publisherConn, err := mux.GetConn("PublisherUfrag1234", underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn publisher: %v", err)
	}
	viewerConn, err := mux.GetConn("ViewerUfrag123456", underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn viewer: %v", err)
	}
	defer publisherConn.Close()
	defer viewerConn.Close()

	if _, err := controller.setModeEnabled("PublisherUfrag1234", true, udpImpairmentModeSTUNBindingOnly); err != nil {
		t.Fatalf("enable STUN Binding impairment: %v", err)
	}
	bindingRequest := udpImpairmentSTUNPacket(t, stun.BindingRequest)
	bindingSuccess := udpImpairmentSTUNPacket(t, stun.BindingSuccess)
	bindingError := udpImpairmentSTUNPacket(t, stun.BindingError)
	nonBindingSTUN := udpImpairmentSTUNPacket(t, stun.NewType(stun.MethodAllocate, stun.ClassRequest))
	bindingIndication := udpImpairmentSTUNPacket(t, stun.NewType(stun.MethodBinding, stun.ClassIndication))
	malformedSTUN := append([]byte(nil), bindingRequest...)
	malformedSTUN[3] = 4
	var malformedMessage stun.Message
	if err := stun.Decode(malformedSTUN, &malformedMessage); err == nil {
		t.Fatal("malformed STUN fixture unexpectedly decoded")
	}
	nonSTUN := []byte("non-stun media packet")

	got := readUDPImpairmentSequence(t, publisherConn, underlying,
		udpImpairmentTestDatagram{data: bindingRequest, addr: remote},
		udpImpairmentTestDatagram{data: bindingSuccess, addr: remote},
		udpImpairmentTestDatagram{data: bindingError, addr: remote},
		udpImpairmentTestDatagram{data: nonBindingSTUN, addr: remote},
	)
	if string(got.data) != string(nonBindingSTUN) || got.addr.String() != remote.String() {
		t.Fatalf("ReadFrom after Binding drops = %q from %v, want non-Binding STUN from %s", got.data, got.addr, remote)
	}
	for _, packet := range [][]byte{bindingIndication, malformedSTUN, nonSTUN} {
		got = readUDPImpairmentSequence(t, publisherConn, underlying,
			udpImpairmentTestDatagram{data: packet, addr: remote},
		)
		if string(got.data) != string(packet) || got.addr.String() != remote.String() {
			t.Fatalf("ReadFrom forwarded packet = %q from %v, want %q from %s", got.data, got.addr, packet, remote)
		}
	}
	got = readUDPImpairmentSequence(t, viewerConn, underlying,
		udpImpairmentTestDatagram{data: bindingRequest, addr: remote},
	)
	if string(got.data) != string(bindingRequest) {
		t.Fatalf("second ufrag ReadFrom = %q, want unaffected Binding request", got.data)
	}

	for _, packet := range [][]byte{bindingRequest, bindingSuccess, bindingError} {
		if n, err := publisherConn.WriteTo(packet, remote); err != nil || n != len(packet) {
			t.Fatalf("publisher WriteTo Binding packet: n=%d err=%v", n, err)
		}
	}
	for _, packet := range [][]byte{nonBindingSTUN, bindingIndication, malformedSTUN, nonSTUN} {
		if n, err := publisherConn.WriteTo(packet, remote); err != nil || n != len(packet) {
			t.Fatalf("publisher WriteTo forwarded packet: n=%d err=%v", n, err)
		}
	}
	if n, err := viewerConn.WriteTo(bindingRequest, remote); err != nil || n != len(bindingRequest) {
		t.Fatalf("viewer WriteTo Binding request: n=%d err=%v", n, err)
	}

	publisherSnapshot := snapshotForAgent(t, controller.snapshotAll(), agentIDForUfrag("PublisherUfrag1234"))
	if publisherSnapshot.Mode != udpImpairmentModeSTUNBindingOnly ||
		publisherSnapshot.DroppedReads != 3 || publisherSnapshot.DroppedWrites != 3 ||
		publisherSnapshot.DroppedBindingRequestsRead != 1 ||
		publisherSnapshot.DroppedBindingResponsesRead != 2 ||
		publisherSnapshot.DroppedBindingRequestsWritten != 1 ||
		publisherSnapshot.DroppedBindingResponsesWritten != 2 {
		t.Fatalf("publisher STUN impairment snapshot = %+v, want directional Binding request/response drops", publisherSnapshot)
	}
	if publisherSnapshot.ForwardedNonBindingReads != 2 ||
		publisherSnapshot.ForwardedNonBindingWrites != 2 ||
		publisherSnapshot.ForwardedBindingIndicationsRead != 1 ||
		publisherSnapshot.ForwardedBindingIndicationsWritten != 1 ||
		publisherSnapshot.ForwardedMalformedReads != 1 ||
		publisherSnapshot.ForwardedMalformedWrites != 1 {
		t.Fatalf("publisher forwarding counters = %+v, want non-Binding, Binding indication, and malformed packets forwarded", publisherSnapshot)
	}
	viewerSnapshot := snapshotForAgent(t, controller.snapshotAll(), agentIDForUfrag("ViewerUfrag123456"))
	if viewerSnapshot.DroppedReads != 0 || viewerSnapshot.DroppedWrites != 0 {
		t.Fatalf("second ufrag was impaired: %+v", viewerSnapshot)
	}
	writes := underlying.queuedWrites()
	wantWrites := [][]byte{nonBindingSTUN, bindingIndication, malformedSTUN, nonSTUN, bindingRequest}
	if len(writes) != len(wantWrites) {
		t.Fatalf("underlying writes = %d, want %d forwarded packets", len(writes), len(wantWrites))
	}
	for i := range wantWrites {
		if string(writes[i].data) != string(wantWrites[i]) {
			t.Fatalf("underlying write %d = %q, want %q", i, writes[i].data, wantWrites[i])
		}
	}
	if err := publisherConn.Close(); err != nil {
		t.Fatalf("close publisher connection: %v", err)
	}
	publisherSnapshot = snapshotForAgent(t, controller.snapshotAll(), agentIDForUfrag("PublisherUfrag1234"))
	if publisherSnapshot.Registered || publisherSnapshot.Enabled ||
		publisherSnapshot.Mode != udpImpairmentModeSTUNBindingOnly || controller.activeCount() != 1 {
		t.Fatalf("publisher impairment state after close = %+v, active=%d", publisherSnapshot, controller.activeCount())
	}
	if err := viewerConn.Close(); err != nil {
		t.Fatalf("close viewer connection: %v", err)
	}
	if controller.activeCount() != 0 {
		t.Fatalf("active agents after close = %d, want 0", controller.activeCount())
	}
	testUDPImpairmentAuthenticatedBindingReject(t)
}

func testUDPImpairmentAuthenticatedBindingReject(t *testing.T) {
	t.Helper()
	const publisherUfrag = "ServerUfrag1234"
	const viewerUfrag = "ViewerUfrag123456"
	const serverICECredential = "0123456789abcdefghijkl"
	remote := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50002}
	underlying := newUDPImpairmentTestPacketConn()
	controller := newUDPImpairmentController()
	mux := newUDPImpairmentMux(&udpImpairmentTestMux{conn: underlying}, controller)
	publisherConn, err := mux.GetConn(publisherUfrag, underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn publisher: %v", err)
	}
	viewerConn, err := mux.GetConn(viewerUfrag, underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn viewer: %v", err)
	}
	if _, err := controller.setModeEnabledWithICEPassword(
		publisherUfrag, true, udpImpairmentModeBindingReject, ""); !errors.Is(err, errInvalidUDPImpairmentPassword) {
		t.Fatalf("binding-reject accepted an empty ICE password: %v", err)
	}
	if _, err := controller.setModeEnabledWithICEPassword(
		publisherUfrag, true, udpImpairmentModeBindingReject, serverICECredential); err != nil {
		t.Fatalf("enable authenticated Binding rejection: %v", err)
	}

	request, err := stun.Build(
		stun.TransactionID,
		stun.BindingRequest,
		stun.NewShortTermIntegrity(serverICECredential),
	)
	if err != nil {
		t.Fatalf("build authenticated Binding request: %v", err)
	}
	media := []byte("forward after rejected Binding request")
	got := readUDPImpairmentSequence(t, publisherConn, underlying,
		udpImpairmentTestDatagram{data: append([]byte(nil), request.Raw...), addr: remote},
		udpImpairmentTestDatagram{data: media, addr: remote},
	)
	if string(got.data) != string(media) || got.addr.String() != remote.String() {
		t.Fatalf("ReadFrom after authenticated Binding rejection = %q from %v, want media packet", got.data, got.addr)
	}

	writes := underlying.queuedWrites()
	if len(writes) != 1 || writes[0].addr.String() != remote.String() {
		t.Fatalf("underlying writes after rejection = %+v, want one signed error response", writes)
	}
	var response stun.Message
	if err := stun.Decode(writes[0].data, &response); err != nil {
		t.Fatalf("decode STUN Binding error response: %v", err)
	}
	if response.Type != stun.NewType(stun.MethodBinding, stun.ClassErrorResponse) {
		t.Fatalf("STUN response type = %s, want Binding Error Response", response.Type)
	}
	if response.TransactionID != request.TransactionID {
		t.Fatalf("STUN response transaction ID = %x, want %x", response.TransactionID, request.TransactionID)
	}
	var errorCode stun.ErrorCodeAttribute
	if err := errorCode.GetFrom(&response); err != nil {
		t.Fatalf("decode STUN error code: %v", err)
	}
	if errorCode.Code != stun.CodeUnauthorized {
		t.Fatalf("STUN error code = %d, want %d", errorCode.Code, stun.CodeUnauthorized)
	}
	if err := stun.NewShortTermIntegrity(serverICECredential).Check(&response); err != nil {
		t.Fatalf("STUN Binding error response integrity: %v", err)
	}

	if n, err := publisherConn.WriteTo(request.Raw, remote); err != nil || n != len(request.Raw) {
		t.Fatalf("publisher outbound Binding request: n=%d err=%v", n, err)
	}
	if n, err := viewerConn.WriteTo(request.Raw, remote); err != nil || n != len(request.Raw) {
		t.Fatalf("viewer Binding request: n=%d err=%v", n, err)
	}
	writes = underlying.queuedWrites()
	if len(writes) != 2 || !bytes.Equal(writes[1].data, request.Raw) {
		t.Fatalf("writes after outbound checks = %+v, want only viewer Binding request forwarded", writes)
	}
	snapshot := snapshotForAgent(t, controller.snapshotAll(), agentIDForUfrag(publisherUfrag))
	if snapshot.RejectedBindingRequestsRead != 1 ||
		snapshot.DroppedBindingRequestsWritten != 1 ||
		snapshot.DroppedBindingRequestsRead != 1 {
		t.Fatalf("binding-reject counters = %+v, want one authenticated rejection and one outbound request drop", snapshot)
	}
	if err := publisherConn.Close(); err != nil {
		t.Fatalf("close publisher conn: %v", err)
	}
	if err := viewerConn.Close(); err != nil {
		t.Fatalf("close viewer conn: %v", err)
	}
	if controller.activeCount() != 0 {
		t.Fatalf("active impairment agents after cleanup = %d, want 0", controller.activeCount())
	}
}

func udpImpairmentSTUNPacket(t *testing.T, messageType stun.MessageType) []byte {
	t.Helper()
	message, err := stun.Build(stun.TransactionID, messageType)
	if err != nil {
		t.Fatalf("build STUN test packet: %v", err)
	}
	return append([]byte(nil), message.Raw...)
}

func readUDPImpairmentSequence(
	t *testing.T,
	conn net.PacketConn,
	underlying *udpImpairmentTestPacketConn,
	packets ...udpImpairmentTestDatagram,
) udpImpairmentTestDatagram {
	t.Helper()
	result := make(chan udpImpairmentTestDatagram, 1)
	go func() {
		buffer := make([]byte, 1500)
		n, addr, err := conn.ReadFrom(buffer)
		result <- udpImpairmentTestDatagram{
			data: append([]byte(nil), buffer[:n]...),
			addr: addr,
			err:  err,
		}
	}()
	for _, packet := range packets {
		<-underlying.readCalls
		underlying.reads <- packet
	}
	got := <-result
	if got.err != nil {
		t.Fatalf("ReadFrom: %v", got.err)
	}
	return got
}

func TestUDPImpairmentControlRejectsUnknownAndMalformedUfrags(t *testing.T) {
	underlying := newUDPImpairmentTestPacketConn()
	controller := newUDPImpairmentController()
	mux := newUDPImpairmentMux(&udpImpairmentTestMux{conn: underlying}, controller)
	conn, err := mux.GetConn("KnownUfrag123456", underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn: %v", err)
	}
	defer conn.Close()
	handler := newUDPImpairmentControlHandler(controller)

	for _, testCase := range []struct {
		name       string
		body       string
		remoteAddr string
		wantStatus int
	}{
		{name: "malformed ufrag", body: `{"ice_ufrag":"bad ufrag","enabled":true}`, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusBadRequest},
		{name: "unknown ufrag", body: `{"ice_ufrag":"UnknownUfrag1234","enabled":true}`, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusNotFound},
		{name: "unknown impairment mode", body: `{"ice_ufrag":"KnownUfrag123456","enabled":true,"mode":"unknown"}`, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusBadRequest},
		{name: "non-loopback", body: `{"ice_ufrag":"KnownUfrag123456","enabled":true}`, remoteAddr: "192.0.2.1:1234", wantStatus: http.StatusForbidden},
		{name: "enable without ufrag", body: `{"enabled":true}`, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusBadRequest},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/test/udp-impairment", strings.NewReader(testCase.body))
			request.RemoteAddr = testCase.remoteAddr
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != testCase.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, testCase.wantStatus, response.Body.String())
			}
			if strings.Contains(response.Body.String(), "KnownUfrag123456") ||
				strings.Contains(response.Body.String(), "UnknownUfrag1234") {
				t.Fatalf("control response exposed an ICE ufrag: %s", response.Body.String())
			}
		})
	}

	request := httptest.NewRequest(http.MethodPost, "/test/udp-impairment", strings.NewReader(`{"ice_ufrag":"KnownUfrag123456","enabled":true}`))
	request.RemoteAddr = "127.0.0.1:1234"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("enable known ufrag status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "KnownUfrag123456") {
		t.Fatalf("control response exposed an ICE ufrag: %s", response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/test/udp-impairment", strings.NewReader(
		`{"ice_ufrag":"KnownUfrag123456","enabled":true,"mode":"stun-binding-only"}`,
	))
	request.RemoteAddr = "127.0.0.1:1234"
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("enable STUN Binding mode status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	var snapshot udpImpairmentSnapshot
	if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
		t.Fatalf("decode STUN Binding mode snapshot: %v", err)
	}
	if snapshot.Mode != udpImpairmentModeSTUNBindingOnly {
		t.Fatalf("control response mode = %q, want %q", snapshot.Mode, udpImpairmentModeSTUNBindingOnly)
	}
}

func snapshotForAgent(t *testing.T, snapshots []udpImpairmentSnapshot, agentID string) udpImpairmentSnapshot {
	t.Helper()
	for _, snapshot := range snapshots {
		if snapshot.AgentID == agentID {
			return snapshot
		}
	}
	t.Fatalf("agent snapshot %q not found in %+v", agentID, snapshots)
	return udpImpairmentSnapshot{}
}

func TestUDPImpairmentMuxRemovalDisablesAndRemovesUfragState(t *testing.T) {
	underlying := newUDPImpairmentTestPacketConn()
	controller := newUDPImpairmentController()
	mux := newUDPImpairmentMux(&udpImpairmentTestMux{conn: underlying}, controller)
	conn, err := mux.GetConn("RemovedUfrag12345", underlying.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn: %v", err)
	}
	if _, err := controller.setModeEnabled("RemovedUfrag12345", true, udpImpairmentModeSTUNBindingOnly); err != nil {
		t.Fatalf("enable impairment: %v", err)
	}

	mux.RemoveConnByUfrag("RemovedUfrag12345")
	snapshot := snapshotForAgent(t, controller.snapshotAll(), agentIDForUfrag("RemovedUfrag12345"))
	if snapshot.Registered || snapshot.Enabled || snapshot.Mode != udpImpairmentModeSTUNBindingOnly ||
		controller.activeCount() != 0 {
		t.Fatalf("state after RemoveConnByUfrag = %+v, active=%d; want removed and disabled", snapshot, controller.activeCount())
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close connection after ufrag removal: %v", err)
	}
}


func parseSDPICECredentials(sdp string) (string, string) {
	var ufrag, password string
	for _, rawLine := range strings.Split(sdp, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if ufrag == "" && strings.HasPrefix(line, "a=ice-ufrag:") {
			ufrag = strings.TrimSpace(strings.TrimPrefix(line, "a=ice-ufrag:"))
		}
		if password == "" && strings.HasPrefix(line, "a=ice-pwd:") {
			password = strings.TrimSpace(strings.TrimPrefix(line, "a=ice-pwd:"))
		}
	}
	return ufrag, password
}

// TestBrowserServeInitialICEFailureReconnect applies an authenticated STUN
// Binding rejection before the browser receives its first publisher answer.
func TestBrowserServeInitialICEFailureReconnect(t *testing.T) {
	if os.Getenv("HAMI_RUN_BROWSER_INITIAL_ICE_FAILURE") != "1" {
		t.Skip("set HAMI_RUN_BROWSER_INITIAL_ICE_FAILURE=1 to run the initial native ICE failure diagnostic")
	}
	chromePath := os.Getenv("HAMI_E2E_CHROME")
	binaryPath := os.Getenv("HAMI_E2E_BINARY")
	if chromePath == "" || binaryPath == "" {
		t.Fatal("HAMI_E2E_CHROME and HAMI_E2E_BINARY are required")
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("find Node.js for browser E2E harness: %v", err)
	}
	settings, baseMux, err := loopbackSettings(true, 8*1024*1024)
	if err != nil {
		t.Fatalf("create loopback ICE mux: %v", err)
	}
	controller := newUDPImpairmentController()
	impairmentMux := newUDPImpairmentMux(baseMux, controller)
	t.Cleanup(func() {
		controller.removeAll()
		if err := impairmentMux.Close(); err != nil {
			t.Errorf("close loopback ICE mux: %v", err)
		}
		if got := controller.activeCount(); got != 0 {
			t.Errorf("active ICE impairment agents after cleanup = %d, want 0", got)
		}
	})
	settings.SetICEUDPMux(impairmentMux)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	const adminKey = "hami-initial-ice-failure-admin-key-32"
	const targetPublisherID = "t02-initial-ice-failure-publisher"
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	server.allowManagedRuntimeControls = true
	server.settingsByShard = []webrtc.SettingEngine{settings}
	server.muxByShard = []ice.UDPMux{impairmentMux}
	server.muxes = []ice.UDPMux{impairmentMux}
	state := newServeState()
	state.openRoom(verifier.room)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom

	mediaHandler := newBrowserServeMux(server, state, verifier, true)
	var faultClaimed atomic.Bool
	var faultApplied atomic.Bool
	var faultPhaseSequence atomic.Int64
	var faultArmedSequence atomic.Int64
	var answerReleasedSequence atomic.Int64
	var faultArmedAtNS atomic.Int64
	var answerReleasedAtNS atomic.Int64
	var faultMu sync.Mutex
	faultAgentID, faultError := "", ""
	setFaultError := func(err error) {
		faultMu.Lock()
		faultError = err.Error()
		faultMu.Unlock()
	}
	publisherFaultHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/publisher" {
			mediaHandler.ServeHTTP(w, r)
			return
		}
		body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if readErr != nil {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("invalid initial publisher request"))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var request struct {
			PublisherID string `json:"publisher_id"`
			Offer       string `json:"offer"`
		}
		if err := json.Unmarshal(body, &request); err != nil || request.PublisherID != targetPublisherID ||
			!faultClaimed.CompareAndSwap(false, true) {
			r.Body = io.NopCloser(bytes.NewReader(body))
			mediaHandler.ServeHTTP(w, r)
			return
		}

		// The real handler registers its local ICE ufrag and creates the answer.
		// Hold the unchanged answer until the corresponding UDP mux agent is
		// configured, so the browser cannot succeed a first connectivity check.
		recorder := httptest.NewRecorder()
		mediaHandler.ServeHTTP(recorder, r)
		if recorder.Code != http.StatusOK {
			for key, values := range recorder.Header() {
				for _, value := range values {
					w.Header().Add(key, value)
				}
			}
			w.WriteHeader(recorder.Code)
			_, _ = io.Copy(w, recorder.Body)
			return
		}
		var answer struct {
			Answer string `json:"answer"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
			setFaultError(fmt.Errorf("decode publisher answer before first ICE check: %w", err))
			http.Error(w, "initial ICE fault setup failed", http.StatusInternalServerError)
			return
		}
		serverUfrag, serverPassword := parseSDPICECredentials(answer.Answer)
		if serverUfrag == "" || serverPassword == "" {
			setFaultError(errors.New("server answer did not contain ICE ufrag and password"))
			http.Error(w, "initial ICE fault credentials unavailable", http.StatusInternalServerError)
			return
		}
		snapshot, err := controller.setModeEnabledWithICEPassword(
			serverUfrag, true, udpImpairmentModeBindingReject, serverPassword,
		)
		if err != nil {
			setFaultError(fmt.Errorf("enable initial authenticated Binding rejection: %w", err))
			http.Error(w, "initial ICE fault agent unavailable", http.StatusInternalServerError)
			return
		}
		faultMu.Lock()
		faultAgentID = snapshot.AgentID
		faultMu.Unlock()
		faultArmedAtNS.Store(time.Now().UnixNano())
		faultArmedSequence.Store(faultPhaseSequence.Add(1))
		faultApplied.Store(true)
		answerReleasedAtNS.Store(time.Now().UnixNano())
		answerReleasedSequence.Store(faultPhaseSequence.Add(1))
		for key, values := range recorder.Header() {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(recorder.Code)
		_, _ = io.Copy(w, recorder.Body)
	})

	rootMux := http.NewServeMux()
	rootMux.Handle("/", corsMiddleware(publisherFaultHandler))
	httpServer := httptest.NewServer(rootMux)
	t.Cleanup(httpServer.Close)
	resultsPath := browserE2EResultsPath(t, "initial-ice-failure-results.json")
	command := exec.Command(nodePath, "test/browser_e2e.mjs")
	command.Dir = "."
	command.Env = append(os.Environ(),
		"HAMI_E2E_BINARY="+binaryPath,
		"HAMI_E2E_CHROME="+chromePath,
		"HAMI_E2E_SERVER_URL="+httpServer.URL,
		"HAMI_E2E_INITIAL_ICE_FAILURE_ONLY=1",
		"HAMI_E2E_INITIAL_ICE_FAILURE_PUBLISHER_ID="+targetPublisherID,
		"HAMI_E2E_RESULTS="+resultsPath,
		"HAMI_E2E_TELEMETRY="+resultsPath+".telemetry.jsonl",
	)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	runErr := command.Run()

	resultsFile, readErr := os.Open(resultsPath)
	if readErr != nil {
		faultMu.Lock()
		detail := faultError
		faultMu.Unlock()
		t.Fatalf("open initial ICE result (node error: %v, fault applied: %v, fault error: %q): %v",
			runErr, faultApplied.Load(), detail, readErr)
	}
	var browserResults map[string]json.RawMessage
	if err := json.NewDecoder(resultsFile).Decode(&browserResults); err != nil {
		_ = resultsFile.Close()
		t.Fatalf("decode initial ICE result: %v", err)
	}
	if err := resultsFile.Close(); err != nil {
		t.Fatalf("close initial ICE result: %v", err)
	}
	var got struct {
		Pass                          bool   `json:"pass"`
		NativeICEFailed               bool   `json:"nativeICEFailed"`
		HamiICEFailedHandlerObserved  bool   `json:"hamiICEFailedHandlerObserved"`
		ICEFailedRecoveryTriggered    bool   `json:"iceFailedRecoveryTriggered"`
		PublisherReplacementConnected bool   `json:"publisherReplacementConnected"`
		PublisherIdentityPreserved    bool   `json:"publisherIdentityPreserved"`
		ViewerDecodedAfterRecovery    bool   `json:"viewerDecodedAfterRecovery"`
		AudioPacketsResumed           bool   `json:"audioPacketsResumed"`
		VideoPacketsAndFramesAdvanced bool   `json:"videoPacketsAndFramesAdvanced"`
		CleanupPassed                 bool   `json:"cleanupPassed"`
		Reason                        string `json:"reason"`
	}
	if err := json.Unmarshal(browserResults["T02InitialICEFailure"], &got); err != nil {
		t.Fatalf("decode T02InitialICEFailure browser fields: %v", err)
	}
	faultMu.Lock()
	appliedAgentID, appliedError := faultAgentID, faultError
	faultMu.Unlock()
	faultWasApplied := faultApplied.Load()
	faultArmedAt := faultArmedAtNS.Load()
	answerReleasedAt := answerReleasedAtNS.Load()
	faultArmedOrder := faultArmedSequence.Load()
	answerReleasedOrder := answerReleasedSequence.Load()
	faultAppliedBeforeAnswer := faultWasApplied && faultArmedOrder > 0 && answerReleasedOrder > faultArmedOrder
	var rejectedRequests uint64
	var agentSnapshotFound bool
	var appliedMode udpImpairmentMode
	if appliedAgentID != "" {
		for _, snapshot := range controller.snapshotAll() {
			if snapshot.AgentID == appliedAgentID {
				rejectedRequests = snapshot.RejectedBindingRequestsRead
				agentSnapshotFound = true
				appliedMode = snapshot.Mode
				break
			}
		}
	}
	activeAgentsAfterCleanup := controller.activeCount()
	faultEvidence := struct {
		Applied                              bool              `json:"applied"`
		AppliedBeforeAnswerReleased          bool              `json:"appliedBeforeAnswerReleased"`
		ArmedOrder                           int64             `json:"armedOrder"`
		AnswerReleasedOrder                  int64             `json:"answerReleasedOrder"`
		ArmedAtUnixNS                        int64             `json:"armedAtUnixNs"`
		AnswerReleasedAtUnixNS               int64             `json:"answerReleasedAtUnixNs"`
		AgentID                              string            `json:"agentId,omitempty"`
		AgentSnapshotFound                   bool              `json:"agentSnapshotFound"`
		Mode                                 udpImpairmentMode `json:"mode,omitempty"`
		RejectedAuthenticatedBindingRequests uint64            `json:"rejectedAuthenticatedBindingRequests"`
		ActiveAgentsAfterCleanup             int               `json:"activeAgentsAfterCleanup"`
		SetupError                           string            `json:"setupError,omitempty"`
	}{
		Applied:                              faultWasApplied,
		AppliedBeforeAnswerReleased:          faultAppliedBeforeAnswer,
		ArmedOrder:                           faultArmedOrder,
		AnswerReleasedOrder:                  answerReleasedOrder,
		ArmedAtUnixNS:                        faultArmedAt,
		AnswerReleasedAtUnixNS:               answerReleasedAt,
		AgentID:                              appliedAgentID,
		AgentSnapshotFound:                   agentSnapshotFound,
		Mode:                                 appliedMode,
		RejectedAuthenticatedBindingRequests: rejectedRequests,
		ActiveAgentsAfterCleanup:             activeAgentsAfterCleanup,
		SetupError:                           appliedError,
	}
	encodedFaultEvidence, err := json.Marshal(faultEvidence)
	if err != nil {
		t.Fatalf("marshal initial ICE fault evidence: %v", err)
	}
	browserResults["T02InitialICEFaultInjection"] = encodedFaultEvidence
	updatedResults, err := json.MarshalIndent(browserResults, "", "  ")
	if err != nil {
		t.Fatalf("marshal initial ICE result with server-side fault evidence: %v", err)
	}
	if err := os.WriteFile(resultsPath, updatedResults, 0o600); err != nil {
		t.Fatalf("persist initial ICE fault evidence: %v", err)
	}
	if !faultWasApplied || !faultAppliedBeforeAnswer {
		t.Errorf("initial publisher answer was not faulted before release: applied=%v armedOrder=%d releasedOrder=%d error=%q",
			faultWasApplied, faultArmedOrder, answerReleasedOrder, appliedError)
	}
	if !agentSnapshotFound || appliedMode != udpImpairmentModeBindingReject || rejectedRequests == 0 {
		t.Errorf("initial ICE agent evidence incomplete: found=%v mode=%q rejected=%d agent=%q",
			agentSnapshotFound, appliedMode, rejectedRequests, appliedAgentID)
	}
	if activeAgentsAfterCleanup != 0 {
		t.Errorf("initial ICE diagnostic leaked %d impairment agents", activeAgentsAfterCleanup)
	}
	if runErr != nil || !got.Pass || !got.NativeICEFailed || !got.HamiICEFailedHandlerObserved ||
		!got.ICEFailedRecoveryTriggered || !got.PublisherReplacementConnected || !got.PublisherIdentityPreserved ||
		!got.ViewerDecodedAfterRecovery || !got.AudioPacketsResumed || !got.VideoPacketsAndFramesAdvanced || !got.CleanupPassed {
		t.Fatalf("initial native ICE failure/recovery did not pass (node error %v, rejected Binding requests %d): %+v",
			runErr, rejectedRequests, got)
	}
}

func TestBrowserServeTerminalFailureReconnect(t *testing.T) {
	if os.Getenv("HAMI_RUN_BROWSER_TERMINAL_FAILURE") != "1" {
		t.Skip("set HAMI_RUN_BROWSER_TERMINAL_FAILURE=1 to run the real-browser terminal ICE failure proof")
	}
	chromePath := os.Getenv("HAMI_E2E_CHROME")
	if chromePath == "" {
		t.Fatal("HAMI_E2E_CHROME is required")
	}
	binaryPath := os.Getenv("HAMI_E2E_BINARY")
	if binaryPath == "" {
		t.Fatal("HAMI_E2E_BINARY is required")
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("find Node.js for browser E2E harness: %v", err)
	}

	settings, baseMux, err := loopbackSettings(true, 8*1024*1024)
	if err != nil {
		t.Fatalf("create loopback ICE mux: %v", err)
	}
	controller := newUDPImpairmentController()
	impairmentMux := newUDPImpairmentMux(baseMux, controller)
	t.Cleanup(func() {
		controller.removeAll()
		if err := impairmentMux.Close(); err != nil {
			t.Errorf("close loopback ICE mux: %v", err)
		}
		if got := controller.activeCount(); got != 0 {
			t.Errorf("active ICE impairment agents after cleanup = %d, want 0", got)
		}
	})
	settings.SetICEUDPMux(impairmentMux)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))

	const adminKey = "hami-terminal-failure-admin-key-32"
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	server.allowManagedRuntimeControls = true
	server.settingsByShard = []webrtc.SettingEngine{settings}
	server.muxByShard = []ice.UDPMux{impairmentMux}
	server.muxes = []ice.UDPMux{impairmentMux}
	state := newServeState()
	state.openRoom(verifier.room)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom

	rootMux := http.NewServeMux()
	rootMux.Handle("/test/udp-impairment", newUDPImpairmentControlHandler(controller))
	rootMux.Handle("/", corsMiddleware(newBrowserServeMux(server, state, verifier, true)))
	httpServer := httptest.NewServer(rootMux)
	t.Cleanup(httpServer.Close)

	resultsPath := browserE2EResultsPath(t, "terminal-failure-results.json")
	command := exec.Command(nodePath, "test/browser_e2e.mjs")
	command.Dir = "."
	nativeCloseProbe := os.Getenv("HAMI_RUN_BROWSER_NATIVE_CLOSE") == "1"
	nativeCloseCase := os.Getenv("HAMI_E2E_NATIVE_CLOSE_CASE")
	impairmentMode := udpImpairmentModeSTUNBindingOnly
	if os.Getenv("HAMI_E2E_DEFER_AGGREGATE_FAILURE") == "1" {
		impairmentMode = udpImpairmentModeAllUDP
	}
	if configuredMode := os.Getenv("HAMI_E2E_UDP_IMPAIRMENT_MODE"); configuredMode != "" {
		impairmentMode = udpImpairmentMode(configuredMode)
		if !validUDPImpairmentMode(impairmentMode) {
			t.Fatalf("invalid HAMI_E2E_UDP_IMPAIRMENT_MODE %q", configuredMode)
		}
	}
	command.Env = append(os.Environ(),
		"HAMI_E2E_BINARY="+binaryPath,
		"HAMI_E2E_CHROME="+chromePath,
		"HAMI_E2E_SERVER_URL="+httpServer.URL,
		"HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL="+httpServer.URL+"/test/udp-impairment",
		"HAMI_E2E_UDP_IMPAIRMENT_MODE="+string(impairmentMode),
		"HAMI_E2E_NETWORK_IMPAIRMENT_ONLY=0",
		"HAMI_E2E_TERMINAL_FAILURE_ONLY=1",
		"HAMI_E2E_RECONNECT_ONLY=0",
		"HAMI_E2E_PRODUCTION_ONLY=0",
		"HAMI_E2E_RESULTS="+resultsPath,
	)
	if nativeCloseProbe {
		command.Env = append(command.Env,
			"HAMI_E2E_TERMINAL_FAILURE_ONLY=0",
			"HAMI_E2E_NATIVE_CLOSE_PROBE=1",
			"HAMI_E2E_NATIVE_CLOSE_CASE="+nativeCloseCase,
		)
	}
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run real-browser terminal failure harness: %v", err)
	}
	var result struct {
		T02TerminalFailure struct {
			Pass                    bool `json:"pass"`
			TransportSamplingStarts []struct {
				Started bool `json:"started"`
			} `json:"transportSamplingStarts"`
			TransportObservation struct {
				Pass                   bool `json:"pass"`
				StartsBeforeImpairment bool `json:"startsBeforeImpairment"`
				Stopped                bool `json:"stopped"`
				Publisher              struct {
					StartsBeforeFault        bool `json:"startsBeforeFault"`
					SnapshotCount            int  `json:"snapshotCount"`
					CandidatePairReportCount int  `json:"candidatePairReportCount"`
					IceTransportStateCount   int  `json:"iceTransportStateCount"`
					DtlsTransportStateCount  int  `json:"dtlsTransportStateCount"`
				} `json:"publisher"`
				Viewer struct {
					StartsBeforeFault        bool `json:"startsBeforeFault"`
					SnapshotCount            int  `json:"snapshotCount"`
					CandidatePairReportCount int  `json:"candidatePairReportCount"`
					IceTransportStateCount   int  `json:"iceTransportStateCount"`
					DtlsTransportStateCount  int  `json:"dtlsTransportStateCount"`
				} `json:"viewer"`
			} `json:"transportObservation"`
		} `json:"T02TerminalFailure"`
		NativeCloseProbe struct {
			Pass bool   `json:"pass"`
			Case string `json:"case"`
		} `json:"NativeCloseProbe"`
	}
	file, err := os.Open(resultsPath)
	if err != nil {
		t.Fatalf("open browser terminal-failure result: %v", err)
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&result); err != nil {
		t.Fatalf("decode browser terminal-failure result: %v", err)
	}
	if nativeCloseProbe {
		if !result.NativeCloseProbe.Pass {
			t.Fatalf("native close probe %q did not pass", result.NativeCloseProbe.Case)
		}
	} else if !result.T02TerminalFailure.Pass {
		t.Fatal("browser terminal-failure result did not pass")
	} else {
		observation := result.T02TerminalFailure.TransportObservation
		if !observation.Pass || !observation.StartsBeforeImpairment || !observation.Stopped {
			t.Fatalf("transport observation did not start before impairment and stop cleanly: %+v", observation)
		}
		if len(result.T02TerminalFailure.TransportSamplingStarts) != 2 {
			t.Fatalf("transport observers started for %d peers, want publisher and viewer",
				len(result.T02TerminalFailure.TransportSamplingStarts))
		}
		for _, start := range result.T02TerminalFailure.TransportSamplingStarts {
			if !start.Started {
				t.Fatal("transport observer did not start for both initial peers")
			}
		}
		for name, peer := range map[string]struct {
			StartsBeforeFault        bool `json:"startsBeforeFault"`
			SnapshotCount            int  `json:"snapshotCount"`
			CandidatePairReportCount int  `json:"candidatePairReportCount"`
			IceTransportStateCount   int  `json:"iceTransportStateCount"`
			DtlsTransportStateCount  int  `json:"dtlsTransportStateCount"`
		}{
			"publisher": observation.Publisher,
			"viewer":    observation.Viewer,
		} {
			if !peer.StartsBeforeFault || peer.SnapshotCount == 0 ||
				peer.CandidatePairReportCount == 0 ||
				peer.IceTransportStateCount == 0 ||
				peer.DtlsTransportStateCount == 0 {
				t.Errorf("%s transport evidence is incomplete: %+v", name, peer)
			}
		}
	}
}

func TestBrowserServeUDPImpairmentReconnect(t *testing.T) {
	if os.Getenv("HAMI_RUN_BROWSER_UDP_IMPAIRMENT") != "1" {
		t.Skip("set HAMI_RUN_BROWSER_UDP_IMPAIRMENT=1 to run the real-browser UDP impairment proof")
	}
	chromePath := os.Getenv("HAMI_E2E_CHROME")
	if chromePath == "" {
		t.Fatal("HAMI_E2E_CHROME is required")
	}
	binaryPath := os.Getenv("HAMI_E2E_BINARY")
	if binaryPath == "" {
		t.Fatal("HAMI_E2E_BINARY is required")
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("find Node.js for browser E2E harness: %v", err)
	}

	settings, baseMux, err := loopbackSettings(true, 8*1024*1024)
	if err != nil {
		t.Fatalf("create loopback ICE mux: %v", err)
	}
	controller := newUDPImpairmentController()
	impairmentMux := newUDPImpairmentMux(baseMux, controller)
	t.Cleanup(func() {
		controller.removeAll()
		if err := impairmentMux.Close(); err != nil {
			t.Errorf("close loopback ICE mux: %v", err)
		}
		if got := controller.activeCount(); got != 0 {
			t.Errorf("active ICE impairment agents after cleanup = %d, want 0", got)
		}
	})
	settings.SetICEUDPMux(impairmentMux)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))

	const adminKey = "hami-udp-impairment-admin-key-32-bytes"
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	server.allowManagedRuntimeControls = true
	server.settingsByShard = []webrtc.SettingEngine{settings}
	server.muxByShard = []ice.UDPMux{impairmentMux}
	server.muxes = []ice.UDPMux{impairmentMux}
	state := newServeState()
	state.openRoom(verifier.room)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom

	rootMux := http.NewServeMux()
	rootMux.Handle("/test/udp-impairment", newUDPImpairmentControlHandler(controller))
	rootMux.Handle("/", corsMiddleware(newBrowserServeMux(server, state, verifier, true)))
	httpServer := httptest.NewServer(rootMux)
	t.Cleanup(httpServer.Close)

	resultsPath := browserE2EResultsPath(t, "udp-impairment-results.json")
	command := exec.Command(nodePath, "test/browser_e2e.mjs")
	command.Dir = "."
	command.Env = append(os.Environ(),
		"HAMI_E2E_BINARY="+binaryPath,
		"HAMI_E2E_CHROME="+chromePath,
		"HAMI_E2E_SERVER_URL="+httpServer.URL,
		"HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL="+httpServer.URL+"/test/udp-impairment",
		"HAMI_E2E_NETWORK_IMPAIRMENT_ONLY=1",
		"HAMI_E2E_RECONNECT_ONLY=0",
		"HAMI_E2E_PRODUCTION_ONLY=0",
		"HAMI_E2E_RESULTS="+resultsPath,
	)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run real-browser UDP impairment harness: %v", err)
	}
	var result struct {
		T02UDPImpairment struct {
			Pass bool `json:"pass"`
		} `json:"T02UDPImpairment"`
	}
	file, err := os.Open(resultsPath)
	if err != nil {
		t.Fatalf("open browser impairment result: %v", err)
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&result); err != nil {
		t.Fatalf("decode browser impairment result: %v", err)
	}
	if !result.T02UDPImpairment.Pass {
		t.Fatal("browser UDP impairment result did not pass")
	}
}

func browserE2EResultsPath(t *testing.T, fallbackName string) string {
	t.Helper()
	if path := os.Getenv("HAMI_E2E_RESULTS"); path != "" {
		return path
	}
	return filepath.Join(t.TempDir(), fallbackName)
}

type udpImpairmentMode string

const (
	udpImpairmentModeAllUDP          udpImpairmentMode = "all-udp"
	udpImpairmentModeSTUNBindingOnly udpImpairmentMode = "stun-binding-only"
	udpImpairmentModeBindingReject   udpImpairmentMode = "binding-reject"
)

type udpImpairmentSnapshot struct {
	AgentID                            string            `json:"agentId"`
	Registered                         bool              `json:"registered"`
	Enabled                            bool              `json:"enabled"`
	Mode                               udpImpairmentMode `json:"mode"`
	DroppedReads                       uint64            `json:"droppedReads"`
	DroppedWrites                      uint64            `json:"droppedWrites"`
	DroppedBindingRequestsRead         uint64            `json:"droppedBindingRequestsRead"`
	DroppedBindingResponsesRead        uint64            `json:"droppedBindingResponsesRead"`
	DroppedBindingRequestsWritten      uint64            `json:"droppedBindingRequestsWritten"`
	DroppedBindingResponsesWritten     uint64            `json:"droppedBindingResponsesWritten"`
	RejectedBindingRequestsRead        uint64            `json:"rejectedBindingRequestsRead"`
	ForwardedNonBindingReads           uint64            `json:"forwardedNonBindingReads"`
	ForwardedNonBindingWrites          uint64            `json:"forwardedNonBindingWrites"`
	ForwardedBindingIndicationsRead    uint64            `json:"forwardedBindingIndicationsRead"`
	ForwardedBindingIndicationsWritten uint64            `json:"forwardedBindingIndicationsWritten"`
	ForwardedMalformedReads            uint64            `json:"forwardedMalformedReads"`
	ForwardedMalformedWrites           uint64            `json:"forwardedMalformedWrites"`
}

type udpImpairmentController struct {
	mu      sync.RWMutex
	agents  map[string]*udpImpairmentAgent
	history map[string]udpImpairmentSnapshot
}

type udpImpairmentAgent struct {
	id                                 string
	refs                               int
	enabled                            bool
	mode                               udpImpairmentMode
	icePassword                        string
	droppedReads                       atomic.Uint64
	droppedWrites                      atomic.Uint64
	droppedBindingRequestsRead         atomic.Uint64
	droppedBindingResponsesRead        atomic.Uint64
	droppedBindingRequestsWritten      atomic.Uint64
	droppedBindingResponsesWritten     atomic.Uint64
	rejectedBindingRequestsRead        atomic.Uint64
	forwardedNonBindingReads           atomic.Uint64
	forwardedNonBindingWrites          atomic.Uint64
	forwardedBindingIndicationsRead    atomic.Uint64
	forwardedBindingIndicationsWritten atomic.Uint64
	forwardedMalformedReads            atomic.Uint64
	forwardedMalformedWrites           atomic.Uint64
}

var (
	errInvalidUDPImpairmentUfrag    = errors.New("invalid ICE ufrag")
	errUnknownUDPImpairmentUfrag    = errors.New("unknown ICE ufrag")
	errInvalidUDPImpairmentMode     = errors.New("invalid UDP impairment mode")
	errInvalidUDPImpairmentPassword = errors.New("invalid ICE password for binding-reject mode")
)

type udpImpairmentControlRequest struct {
	Ufrag       json.RawMessage `json:"ice_ufrag"`
	Enabled     *bool           `json:"enabled"`
	Mode        string          `json:"mode,omitempty"`
	ICEPassword string          `json:"ice_pwd,omitempty"`
}

type udpImpairmentControlResponse struct {
	Agents       []udpImpairmentSnapshot `json:"agents"`
	ActiveAgents int                     `json:"activeAgents"`
}

func newUDPImpairmentController() *udpImpairmentController {
	return &udpImpairmentController{
		agents:  make(map[string]*udpImpairmentAgent),
		history: make(map[string]udpImpairmentSnapshot),
	}
}

func (c *udpImpairmentController) register(ufrag string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if agent, ok := c.agents[ufrag]; ok {
		agent.refs++
		return
	}
	id := agentIDForUfrag(ufrag)
	delete(c.history, id)
	c.agents[ufrag] = &udpImpairmentAgent{id: id, refs: 1, mode: udpImpairmentModeAllUDP}
}

func (c *udpImpairmentController) release(ufrag string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	agent, ok := c.agents[ufrag]
	if !ok {
		return
	}
	agent.refs--
	if agent.refs <= 0 {
		c.removeLocked(ufrag, agent)
	}
}

func (c *udpImpairmentController) setEnabled(ufrag string, enabled bool) (udpImpairmentSnapshot, error) {
	return c.setModeEnabled(ufrag, enabled, udpImpairmentModeAllUDP)
}

func (c *udpImpairmentController) setModeEnabled(
	ufrag string,
	enabled bool,
	mode udpImpairmentMode,
) (udpImpairmentSnapshot, error) {
	return c.setModeEnabledWithICEPassword(ufrag, enabled, mode, "")
}

func (c *udpImpairmentController) setModeEnabledWithICEPassword(
	ufrag string,
	enabled bool,
	mode udpImpairmentMode,
	icePassword string,
) (udpImpairmentSnapshot, error) {
	if !validUDPImpairmentUfrag(ufrag) {
		return udpImpairmentSnapshot{}, errInvalidUDPImpairmentUfrag
	}
	if !validUDPImpairmentMode(mode) {
		return udpImpairmentSnapshot{}, errInvalidUDPImpairmentMode
	}
	if enabled && mode == udpImpairmentModeBindingReject && !validUDPImpairmentICEPassword(icePassword) {
		return udpImpairmentSnapshot{}, errInvalidUDPImpairmentPassword
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	agent, ok := c.agents[ufrag]
	if !ok {
		return udpImpairmentSnapshot{}, errUnknownUDPImpairmentUfrag
	}
	agent.enabled = enabled
	agent.mode = mode
	if enabled && mode == udpImpairmentModeBindingReject {
		agent.icePassword = icePassword
	} else {
		agent.icePassword = ""
	}
	return agent.snapshot(true), nil
}

func (c *udpImpairmentController) disableAll() udpImpairmentControlResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, agent := range c.agents {
		agent.enabled = false
		agent.icePassword = ""
	}
	return c.snapshotLocked()
}

func (c *udpImpairmentController) snapshotAll() []udpImpairmentSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snapshotLocked().Agents
}

func (c *udpImpairmentController) snapshotLocked() udpImpairmentControlResponse {
	agents := make([]udpImpairmentSnapshot, 0, len(c.agents)+len(c.history))
	for _, agent := range c.agents {
		agents = append(agents, agent.snapshot(true))
	}
	for _, snapshot := range c.history {
		agents = append(agents, snapshot)
	}
	sort.Slice(agents, func(i, j int) bool {
		return agents[i].AgentID < agents[j].AgentID
	})
	return udpImpairmentControlResponse{Agents: agents, ActiveAgents: len(c.agents)}
}

func (c *udpImpairmentController) removeLocked(ufrag string, agent *udpImpairmentAgent) {
	agent.enabled = false
	agent.icePassword = ""
	c.history[agent.id] = agent.snapshot(false)
	delete(c.agents, ufrag)
}

func (c *udpImpairmentController) removeUfrag(ufrag string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if agent, ok := c.agents[ufrag]; ok {
		c.removeLocked(ufrag, agent)
	}
}

func (c *udpImpairmentController) removeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ufrag, agent := range c.agents {
		c.removeLocked(ufrag, agent)
	}
}

func (c *udpImpairmentController) activeCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.agents)
}

func (c *udpImpairmentController) rejectBindingRequest(ufrag string, packet []byte) ([]byte, bool) {
	c.mu.RLock()
	agent := c.agents[ufrag]
	if agent == nil || !agent.enabled || agent.mode != udpImpairmentModeBindingReject {
		c.mu.RUnlock()
		return nil, false
	}
	icePassword := agent.icePassword
	c.mu.RUnlock()

	if !stun.IsMessage(packet) {
		return nil, false
	}
	var request stun.Message
	if err := stun.Decode(packet, &request); err != nil || request.Type != stun.BindingRequest {
		return nil, false
	}
	integrity := stun.NewShortTermIntegrity(icePassword)
	if err := integrity.Check(&request); err != nil {
		return nil, false
	}
	response, err := stun.Build(
		&request,
		stun.NewType(stun.MethodBinding, stun.ClassErrorResponse),
		stun.ErrorCodeAttribute{
			Code:   stun.CodeUnauthorized,
			Reason: []byte("Unauthorized"),
		},
		integrity,
	)
	if err != nil {
		return nil, false
	}
	agent.droppedReads.Add(1)
	agent.droppedBindingRequestsRead.Add(1)
	agent.rejectedBindingRequestsRead.Add(1)
	return response.Raw, true
}

func (c *udpImpairmentController) shouldDrop(ufrag string, write bool, packet []byte) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	agent := c.agents[ufrag]
	if agent == nil || !agent.enabled {
		return false
	}

	if agent.mode == udpImpairmentModeAllUDP {
		if write {
			agent.droppedWrites.Add(1)
		} else {
			agent.droppedReads.Add(1)
		}
		return true
	}
	if agent.mode == udpImpairmentModeBindingReject {
		if !write || classifyUDPImpairmentPacket(packet) != udpImpairmentPacketBindingRequest {
			return false
		}
		agent.droppedWrites.Add(1)
		agent.droppedBindingRequestsWritten.Add(1)
		return true
	}

	switch classifyUDPImpairmentPacket(packet) {
	case udpImpairmentPacketBindingRequest:
		if write {
			agent.droppedWrites.Add(1)
			agent.droppedBindingRequestsWritten.Add(1)
		} else {
			agent.droppedReads.Add(1)
			agent.droppedBindingRequestsRead.Add(1)
		}
		return true
	case udpImpairmentPacketBindingResponse:
		if write {
			agent.droppedWrites.Add(1)
			agent.droppedBindingResponsesWritten.Add(1)
		} else {
			agent.droppedReads.Add(1)
			agent.droppedBindingResponsesRead.Add(1)
		}
		return true
	case udpImpairmentPacketMalformed:
		if write {
			agent.forwardedMalformedWrites.Add(1)
		} else {
			agent.forwardedMalformedReads.Add(1)
		}
		return false
	case udpImpairmentPacketBindingIndication:
		if write {
			agent.forwardedBindingIndicationsWritten.Add(1)
		} else {
			agent.forwardedBindingIndicationsRead.Add(1)
		}
		return false
	default:
		if write {
			agent.forwardedNonBindingWrites.Add(1)
		} else {
			agent.forwardedNonBindingReads.Add(1)
		}
		return false
	}
}

func (a *udpImpairmentAgent) snapshot(registered bool) udpImpairmentSnapshot {
	return udpImpairmentSnapshot{
		AgentID:                            a.id,
		Registered:                         registered,
		Enabled:                            a.enabled,
		Mode:                               a.mode,
		DroppedReads:                       a.droppedReads.Load(),
		DroppedWrites:                      a.droppedWrites.Load(),
		DroppedBindingRequestsRead:         a.droppedBindingRequestsRead.Load(),
		DroppedBindingResponsesRead:        a.droppedBindingResponsesRead.Load(),
		DroppedBindingRequestsWritten:      a.droppedBindingRequestsWritten.Load(),
		DroppedBindingResponsesWritten:     a.droppedBindingResponsesWritten.Load(),
		RejectedBindingRequestsRead:        a.rejectedBindingRequestsRead.Load(),
		ForwardedNonBindingReads:           a.forwardedNonBindingReads.Load(),
		ForwardedNonBindingWrites:          a.forwardedNonBindingWrites.Load(),
		ForwardedBindingIndicationsRead:    a.forwardedBindingIndicationsRead.Load(),
		ForwardedBindingIndicationsWritten: a.forwardedBindingIndicationsWritten.Load(),
		ForwardedMalformedReads:            a.forwardedMalformedReads.Load(),
		ForwardedMalformedWrites:           a.forwardedMalformedWrites.Load(),
	}
}

type udpImpairmentPacketClass uint8

const (
	udpImpairmentPacketNonBinding udpImpairmentPacketClass = iota
	udpImpairmentPacketBindingRequest
	udpImpairmentPacketBindingResponse
	udpImpairmentPacketBindingIndication
	udpImpairmentPacketMalformed
)

func classifyUDPImpairmentPacket(packet []byte) udpImpairmentPacketClass {
	if !stun.IsMessage(packet) {
		return udpImpairmentPacketNonBinding
	}
	var message stun.Message
	if err := stun.Decode(packet, &message); err != nil {
		return udpImpairmentPacketMalformed
	}
	if message.Type.Method != stun.MethodBinding {
		return udpImpairmentPacketNonBinding
	}
	switch message.Type.Class {
	case stun.ClassRequest:
		return udpImpairmentPacketBindingRequest
	case stun.ClassSuccessResponse, stun.ClassErrorResponse:
		return udpImpairmentPacketBindingResponse
	case stun.ClassIndication:
		return udpImpairmentPacketBindingIndication
	default:
		return udpImpairmentPacketNonBinding
	}
}

func agentIDForUfrag(ufrag string) string {
	digest := sha256.Sum256([]byte(ufrag))
	return hex.EncodeToString(digest[:])
}

func validUDPImpairmentUfrag(ufrag string) bool {
	if len(ufrag) < 4 || len(ufrag) > 256 {
		return false
	}
	for _, char := range ufrag {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '+' || char == '/' {
			continue
		}
		return false
	}
	return true
}

func validUDPImpairmentMode(mode udpImpairmentMode) bool {
	return mode == udpImpairmentModeAllUDP ||
		mode == udpImpairmentModeSTUNBindingOnly ||
		mode == udpImpairmentModeBindingReject
}

func validUDPImpairmentICEPassword(password string) bool {
	if len(password) < 22 || len(password) > 256 {
		return false
	}
	for _, char := range password {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '+' || char == '/' {
			continue
		}
		return false
	}
	return true
}

type udpImpairmentMux struct {
	ice.UDPMux
	controller *udpImpairmentController
}

func newUDPImpairmentMux(mux ice.UDPMux, controller *udpImpairmentController) *udpImpairmentMux {
	return &udpImpairmentMux{UDPMux: mux, controller: controller}
}

func (m *udpImpairmentMux) GetConn(ufrag string, addr net.Addr) (net.PacketConn, error) {
	conn, err := m.UDPMux.GetConn(ufrag, addr)
	if err != nil {
		return nil, err
	}
	m.controller.register(ufrag)
	return &udpImpairmentPacketConn{
		PacketConn: conn,
		controller: m.controller,
		ufrag:      ufrag,
	}, nil
}

func (m *udpImpairmentMux) RemoveConnByUfrag(ufrag string) {
	m.controller.removeUfrag(ufrag)
	m.UDPMux.RemoveConnByUfrag(ufrag)
}

func (m *udpImpairmentMux) Close() error {
	m.controller.removeAll()
	return m.UDPMux.Close()
}

type udpImpairmentPacketConn struct {
	net.PacketConn
	controller *udpImpairmentController
	ufrag      string
	closeOnce  sync.Once
	closeErr   error
}

func (c *udpImpairmentPacketConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(buffer)
		if err != nil {
			return n, addr, err
		}
		if response, rejected := c.controller.rejectBindingRequest(c.ufrag, buffer[:n]); rejected {
			if _, err := c.PacketConn.WriteTo(response, addr); err != nil {
				return 0, nil, err
			}
			continue
		}
		if c.controller.shouldDrop(c.ufrag, false, buffer[:n]) {
			continue
		}
		return n, addr, nil
	}
}

func (c *udpImpairmentPacketConn) WriteTo(buffer []byte, addr net.Addr) (int, error) {
	if c.controller.shouldDrop(c.ufrag, true, buffer) {
		return len(buffer), nil
	}
	return c.PacketConn.WriteTo(buffer, addr)
}

func (c *udpImpairmentPacketConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.PacketConn.Close()
		c.controller.release(c.ufrag)
	})
	return c.closeErr
}

func newUDPImpairmentControlHandler(controller *udpImpairmentController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("POST required"))
			return
		}
		if !isLoopbackRemoteAddr(r.RemoteAddr) {
			writeM7HJSONError(w, http.StatusForbidden, errors.New("UDP impairment control accepts loopback clients only"))
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		var request udpImpairmentControlRequest
		if err := decoder.Decode(&request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("invalid UDP impairment control request"))
			return
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("invalid UDP impairment control request"))
			return
		}
		if request.Enabled == nil {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("enabled is required"))
			return
		}
		mode := udpImpairmentMode(request.Mode)
		if request.Mode == "" {
			mode = udpImpairmentModeAllUDP
		}
		if !validUDPImpairmentMode(mode) {
			writeM7HJSONError(w, http.StatusBadRequest, errInvalidUDPImpairmentMode)
			return
		}
		if len(request.Ufrag) == 0 {
			if *request.Enabled {
				writeM7HJSONError(w, http.StatusBadRequest, errors.New("ice_ufrag is required to enable impairment"))
				return
			}
			writeM7HJSON(w, http.StatusOK, controller.disableAll())
			return
		}
		var ufrag string
		if err := json.Unmarshal(request.Ufrag, &ufrag); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, errInvalidUDPImpairmentUfrag)
			return
		}
		snapshot, err := controller.setModeEnabledWithICEPassword(
			ufrag, *request.Enabled, mode, request.ICEPassword)
		switch {
		case errors.Is(err, errInvalidUDPImpairmentUfrag):
			writeM7HJSONError(w, http.StatusBadRequest, errInvalidUDPImpairmentUfrag)
		case errors.Is(err, errInvalidUDPImpairmentMode):
			writeM7HJSONError(w, http.StatusBadRequest, errInvalidUDPImpairmentMode)
		case errors.Is(err, errInvalidUDPImpairmentPassword):
			writeM7HJSONError(w, http.StatusBadRequest, errInvalidUDPImpairmentPassword)
		case errors.Is(err, errUnknownUDPImpairmentUfrag):
			writeM7HJSONError(w, http.StatusNotFound, errUnknownUDPImpairmentUfrag)
		case err != nil:
			writeM7HJSONError(w, http.StatusInternalServerError, errors.New("failed to update UDP impairment"))
		default:
			writeM7HJSON(w, http.StatusOK, snapshot)
		}
	})
}
