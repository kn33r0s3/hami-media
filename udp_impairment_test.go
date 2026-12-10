package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

type udpImpairmentTestDatagram struct {
	data []byte
	addr net.Addr
}

type udpImpairmentTestPacketConn struct {
	mu     sync.Mutex
	reads  chan udpImpairmentTestDatagram
	writes []udpImpairmentTestDatagram
	closed bool
}

func newUDPImpairmentTestPacketConn() *udpImpairmentTestPacketConn {
	return &udpImpairmentTestPacketConn{
		reads: make(chan udpImpairmentTestDatagram, 4),
	}
}

func (c *udpImpairmentTestPacketConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, nil, net.ErrClosed
	}
	c.mu.Unlock()
	datagram := <-c.reads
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
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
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
	target := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	other := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50001}
	underlying := newUDPImpairmentTestPacketConn()
	controller := newUDPImpairmentController()
	if err := controller.setTarget(target); err != nil {
		t.Fatalf("set target: %v", err)
	}
	controller.setEnabled(true)
	mux := newUDPImpairmentMux(&udpImpairmentTestMux{conn: underlying}, controller)
	conn, err := mux.GetConn("test-ufrag", target)
	if err != nil {
		t.Fatalf("GetConn: %v", err)
	}

	underlying.reads <- udpImpairmentTestDatagram{data: []byte("drop"), addr: target}
	underlying.reads <- udpImpairmentTestDatagram{data: []byte("keep"), addr: other}
	buffer := make([]byte, 16)
	n, addr, err := conn.ReadFrom(buffer)
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if got := string(buffer[:n]); got != "keep" {
		t.Fatalf("ReadFrom payload = %q, want keep", got)
	}
	if addr.String() != other.String() {
		t.Fatalf("ReadFrom address = %s, want %s", addr, other)
	}

	if n, err := conn.WriteTo([]byte("drop"), target); err != nil || n != len("drop") {
		t.Fatalf("WriteTo target: n=%d err=%v", n, err)
	}
	if n, err := conn.WriteTo([]byte("keep"), other); err != nil || n != len("keep") {
		t.Fatalf("WriteTo other: n=%d err=%v", n, err)
	}
	writes := underlying.queuedWrites()
	if len(writes) != 1 || string(writes[0].data) != "keep" || writes[0].addr.String() != other.String() {
		t.Fatalf("underlying writes = %#v, want only other-peer datagram", writes)
	}

	controller.setEnabled(false)
	underlying.reads <- udpImpairmentTestDatagram{data: []byte("restored"), addr: target}
	n, addr, err = conn.ReadFrom(buffer)
	if err != nil {
		t.Fatalf("ReadFrom after restore: %v", err)
	}
	if got := string(buffer[:n]); got != "restored" || addr.String() != target.String() {
		t.Fatalf("ReadFrom after restore = %q from %s, want restored from %s", got, addr, target)
	}

	snapshot := controller.snapshot()
	if snapshot.DroppedReads != 1 || snapshot.DroppedWrites != 1 {
		t.Fatalf("drop counters = %+v, want one read and one write", snapshot)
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
	t.Cleanup(func() {
		if err := baseMux.Close(); err != nil {
			t.Errorf("close loopback ICE mux: %v", err)
		}
	})
	controller := newUDPImpairmentController()
	impairmentMux := newUDPImpairmentMux(baseMux, controller)
	settings.SetICEUDPMux(impairmentMux)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))

	const adminKey = "hami-terminal-failure-admin-key-32"
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	server.settingsByShard = []webrtc.SettingEngine{settings}
	server.muxByShard = []ice.UDPMux{impairmentMux}
	server.muxes = []ice.UDPMux{impairmentMux}
	state := newServeState()
	state.openRoom(verifier.room)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom

	controlHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, &net.AddrError{Err: "POST required", Addr: r.URL.Path})
			return
		}
		if !isLoopbackRemoteAddr(r.RemoteAddr) {
			writeM7HJSONError(w, http.StatusForbidden, &net.AddrError{Err: "UDP terminal-failure control accepts loopback clients only", Addr: r.RemoteAddr})
			return
		}
		var request struct {
			Address string `json:"address"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if request.Address != "" {
			target, err := net.ResolveUDPAddr("udp4", request.Address)
			if err != nil || target.Port == 0 {
				writeM7HJSONError(w, http.StatusBadRequest, &net.AddrError{Err: "valid IPv4 UDP target required", Addr: request.Address})
				return
			}
			if err := controller.setTarget(target); err != nil {
				writeM7HJSONError(w, http.StatusBadRequest, err)
				return
			}
		}
		controller.setEnabled(request.Enabled)
		writeM7HJSON(w, http.StatusOK, controller.snapshot())
	})
	rootMux := http.NewServeMux()
	rootMux.Handle("/test/udp-impairment", controlHandler)
	rootMux.Handle("/", corsMiddleware(newBrowserServeMux(server, state, verifier, true)))
	httpServer := httptest.NewServer(rootMux)
	t.Cleanup(httpServer.Close)

	resultsPath := filepath.Join(t.TempDir(), "terminal-failure-results.json")
	command := exec.Command(nodePath, "test/browser_e2e.mjs")
	command.Dir = "."
	command.Env = append(os.Environ(),
		"HAMI_E2E_BINARY="+binaryPath,
		"HAMI_E2E_CHROME="+chromePath,
		"HAMI_E2E_SERVER_URL="+httpServer.URL,
		"HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL="+httpServer.URL+"/test/udp-impairment",
		"HAMI_E2E_NETWORK_IMPAIRMENT_ONLY=0",
		"HAMI_E2E_TERMINAL_FAILURE_ONLY=1",
		"HAMI_E2E_RECONNECT_ONLY=0",
		"HAMI_E2E_PRODUCTION_ONLY=0",
		"HAMI_E2E_RESULTS="+resultsPath,
	)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run real-browser terminal failure harness: %v", err)
	}
	var result struct {
		T02TerminalFailure struct {
			Pass bool `json:"pass"`
		} `json:"T02TerminalFailure"`
	}
	file, err := os.Open(resultsPath)
	if err != nil {
		t.Fatalf("open browser terminal-failure result: %v", err)
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&result); err != nil {
		t.Fatalf("decode browser terminal-failure result: %v", err)
	}
	if !result.T02TerminalFailure.Pass {
		t.Fatal("browser terminal-failure result did not pass")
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
	t.Cleanup(func() {
		if err := baseMux.Close(); err != nil {
			t.Errorf("close loopback ICE mux: %v", err)
		}
	})
	controller := newUDPImpairmentController()
	impairmentMux := newUDPImpairmentMux(baseMux, controller)
	settings.SetICEUDPMux(impairmentMux)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))

	const adminKey = "hami-udp-impairment-admin-key-32-bytes"
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	server.settingsByShard = []webrtc.SettingEngine{settings}
	server.muxByShard = []ice.UDPMux{impairmentMux}
	server.muxes = []ice.UDPMux{impairmentMux}
	state := newServeState()
	state.openRoom(verifier.room)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom

	controlHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, &net.AddrError{Err: "POST required", Addr: r.URL.Path})
			return
		}
		if !isLoopbackRemoteAddr(r.RemoteAddr) {
			writeM7HJSONError(w, http.StatusForbidden, &net.AddrError{Err: "UDP impairment control accepts loopback clients only", Addr: r.RemoteAddr})
			return
		}
		var request struct {
			Address string `json:"address"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if request.Address != "" {
			target, err := net.ResolveUDPAddr("udp4", request.Address)
			if err != nil || target.Port == 0 {
				writeM7HJSONError(w, http.StatusBadRequest, &net.AddrError{Err: "valid IPv4 UDP target required", Addr: request.Address})
				return
			}
			if err := controller.setTarget(target); err != nil {
				writeM7HJSONError(w, http.StatusBadRequest, err)
				return
			}
		}
		controller.setEnabled(request.Enabled)
		writeM7HJSON(w, http.StatusOK, controller.snapshot())
	})
	rootMux := http.NewServeMux()
	rootMux.Handle("/test/udp-impairment", controlHandler)
	rootMux.Handle("/", corsMiddleware(newBrowserServeMux(server, state, verifier, true)))
	httpServer := httptest.NewServer(rootMux)
	t.Cleanup(httpServer.Close)

	resultsPath := filepath.Join(t.TempDir(), "udp-impairment-results.json")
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

type udpImpairmentSnapshot struct {
	Target        string
	Enabled       bool
	DroppedReads  uint64
	DroppedWrites uint64
}

type udpImpairmentController struct {
	mu            sync.RWMutex
	target        netip.AddrPort
	enabled       bool
	droppedReads  atomic.Uint64
	droppedWrites atomic.Uint64
}

func newUDPImpairmentController() *udpImpairmentController {
	return &udpImpairmentController{}
}

func (c *udpImpairmentController) setTarget(addr net.Addr) error {
	target, err := udpAddrPort(addr)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.target = target
	c.mu.Unlock()
	return nil
}

func (c *udpImpairmentController) setEnabled(enabled bool) {
	c.mu.Lock()
	c.enabled = enabled
	c.mu.Unlock()
}

func (c *udpImpairmentController) shouldDrop(addr net.Addr) bool {
	peer, err := udpAddrPort(addr)
	if err != nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.enabled && c.target.IsValid() && peer == c.target
}

func (c *udpImpairmentController) snapshot() udpImpairmentSnapshot {
	c.mu.RLock()
	target := c.target
	enabled := c.enabled
	c.mu.RUnlock()
	return udpImpairmentSnapshot{
		Target:        target.String(),
		Enabled:       enabled,
		DroppedReads:  c.droppedReads.Load(),
		DroppedWrites: c.droppedWrites.Load(),
	}
}

func udpAddrPort(addr net.Addr) (netip.AddrPort, error) {
	if addr == nil {
		return netip.AddrPort{}, &net.AddrError{Err: "missing UDP address", Addr: "<nil>"}
	}
	target, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.AddrPort{}, &net.AddrError{Err: "invalid UDP address", Addr: addr.String()}
	}
	return netip.AddrPortFrom(target.Addr().Unmap(), target.Port()), nil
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
	return &udpImpairmentPacketConn{
		PacketConn: conn,
		controller: m.controller,
	}, nil
}

type udpImpairmentPacketConn struct {
	net.PacketConn
	controller *udpImpairmentController
}

func (c *udpImpairmentPacketConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(buffer)
		if err != nil {
			return n, addr, err
		}
		if c.controller.shouldDrop(addr) {
			c.controller.droppedReads.Add(1)
			continue
		}
		return n, addr, nil
	}
}

func (c *udpImpairmentPacketConn) WriteTo(buffer []byte, addr net.Addr) (int, error) {
	if c.controller.shouldDrop(addr) {
		c.controller.droppedWrites.Add(1)
		return len(buffer), nil
	}
	return c.PacketConn.WriteTo(buffer, addr)
}
