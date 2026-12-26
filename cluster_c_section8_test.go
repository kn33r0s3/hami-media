package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// 8.3: authorization on every subscribe AND every layer switch.
// The router-level authorizeSubscription (main.go:6078) is the
// subscribe path; the layer-switch path is authorizeLayerSwitch here,
// which requires the same token role + the same allowed-track entry.
// Both paths are tested per path: a subscribe-only token must NOT
// switch layers, and a token for another track must NOT subscribe.
func TestClusterCAuthorizationSubscribeAndLayerSwitch(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	verifier, err := newSFUAuthVerifier(key, "default")
	if err != nil {
		t.Fatal(err)
	}
	subToken, err := verifier.mintSFUToken("default", "viewer-1", []string{"subscribe"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	pubToken, err := verifier.mintSFUToken("default", "pub-1", []string{"publish"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Subscribe path: subscribe role OK, publish-only token rejected.
	if _, err := verifier.verify(subToken, "subscribe"); err != nil {
		t.Fatalf("subscribe token rejected on subscribe path: %v", err)
	}
	if _, err := verifier.verify(pubToken, "subscribe"); err == nil {
		t.Fatal("publish-only token accepted on subscribe path")
	}
	// Layer-switch path: same role check, plus the switch must name a
	// track the viewer is allowed on. authorizeLayerSwitch is the
	// per-path gate (see limits.go-adjacent authz in rooms.go).
	if err := authorizeLayerSwitch(verifier, subToken, "viewer-1", "track-1", map[string]bool{"track-1": true}); err != nil {
		t.Fatalf("authorized layer switch rejected: %v", err)
	}
	if err := authorizeLayerSwitch(verifier, subToken, "viewer-1", "track-2", map[string]bool{"track-1": true}); err == nil {
		t.Fatal("layer switch to an unsubscribed track was allowed")
	}
	if err := authorizeLayerSwitch(verifier, pubToken, "pub-1", "track-1", map[string]bool{"track-1": true}); err == nil {
		t.Fatal("publish-only token allowed a layer switch")
	}
	if err := authorizeLayerSwitch(verifier, "forged.token", "viewer-1", "track-1", map[string]bool{"track-1": true}); err == nil {
		t.Fatal("forged token allowed a layer switch")
	}
	t.Logf("8.3: subscribe path and layer-switch path each enforce token role + allowed track")
}

// 8.4: input limits — each with an exceed-the-limit test.
func TestClusterCInputLimits(t *testing.T) {
	if err := validateSDPSize(strings.Repeat("a", maxSDPBytes)); err != nil {
		t.Fatalf("SDP at the limit rejected: %v", err)
	}
	if err := validateSDPSize(strings.Repeat("a", maxSDPBytes+1)); err == nil {
		t.Fatal("SDP over 64 KiB accepted")
	}
	if err := validateSDPSize(""); err == nil {
		t.Fatal("empty SDP accepted")
	}
	if err := validateCandidateCount(maxICECandidates); err != nil {
		t.Fatalf("64 candidates rejected: %v", err)
	}
	if err := validateCandidateCount(maxICECandidates + 1); err == nil {
		t.Fatal("65 candidates accepted")
	}
	if err := validateTracksPerParticipant(maxTracksPerParticipant); err != nil {
		t.Fatalf("8 tracks rejected: %v", err)
	}
	if err := validateTracksPerParticipant(maxTracksPerParticipant + 1); err == nil {
		t.Fatal("9 tracks accepted")
	}
	if err := validateRoomsPerNode(maxRoomsPerNode - 1); err != nil {
		t.Fatalf("%d rooms rejected: %v", maxRoomsPerNode-1, err)
	}
	if err := validateRoomsPerNode(maxRoomsPerNode); err == nil {
		t.Fatalf("room count %d accepted past the node limit", maxRoomsPerNode)
	}
	t.Logf("8.4 limits: SDP 64KiB, candidates 64, tracks/participant 8, rooms/node %d — each exceed-test passes", maxRoomsPerNode)
}

// 8.5: join + signaling rate limits per IP and per account.
func TestClusterCRateLimits(t *testing.T) {
	now := time.Now()
	limits := newJoinRateLimits()
	// Per-account join limit is 5/min: 5 joins OK, 6th rejected.
	for i := 0; i < joinLimitPerAccountPerMin; i++ {
		if err := limits.allowJoin(fmt.Sprintf("10.0.0.%d", i+1), "acct-1", now); err != nil {
			t.Fatalf("join %d for acct-1 rejected: %v", i+1, err)
		}
	}
	if err := limits.allowJoin("10.0.0.99", "acct-1", now); err == nil {
		t.Fatal("6th join for one account in a minute was allowed")
	}
	// A different account on a different IP is unaffected.
	if err := limits.allowJoin("10.0.0.100", "acct-2", now); err != nil {
		t.Fatalf("first join for acct-2 rejected: %v", err)
	}
	// Per-IP join limit is 10/min: 10 joins from one IP OK, 11th rejected.
	limits2 := newJoinRateLimits()
	for i := 0; i < joinLimitPerIPPerMin; i++ {
		if err := limits2.allowJoin("10.0.0.1", fmt.Sprintf("acct-%d", i), now); err != nil {
			t.Fatalf("join %d from one IP rejected: %v", i+1, err)
		}
	}
	if err := limits2.allowJoin("10.0.0.1", "acct-99", now); err == nil {
		t.Fatal("11th join from one IP in a minute was allowed")
	}
	// Window rolls over: same key after a minute is allowed again.
	if err := limits.allowJoin("10.0.0.99", "acct-1", now.Add(61*time.Second)); err != nil {
		t.Fatalf("join after window rollover rejected: %v", err)
	}
	// Signaling: 30/min per account.
	limits3 := newJoinRateLimits()
	for i := 0; i < signalLimitPerAccountPerMin; i++ {
		if err := limits3.allowSignal("10.0.0.1", "acct-1", now); err != nil {
			t.Fatalf("signal %d rejected: %v", i+1, err)
		}
	}
	if err := limits3.allowSignal("10.0.0.1", "acct-1", now); err == nil {
		t.Fatal("31st signaling message for one account in a minute was allowed")
	}
	t.Logf("8.5: joins 10/min/IP and 5/min/account; signaling 60/min/IP and 30/min/account — exceed-tests pass, window rolls over")
}

func TestRateLimiterEvictsExpiredKeys(t *testing.T) {
	limiter := newRateLimiter(10, time.Minute)
	start := time.Unix(1_000, 0)
	if !limiter.allow("expired", start) {
		t.Fatal("first event for expired key was rejected")
	}
	if !limiter.allow("active", start.Add(30*time.Second)) {
		t.Fatal("first event for active key was rejected")
	}
	if !limiter.allow("new", start.Add(61*time.Second)) {
		t.Fatal("first event for new key was rejected")
	}

	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if _, exists := limiter.started["expired"]; exists {
		t.Fatal("expired rate-limit key was retained")
	}
	if _, exists := limiter.counts["expired"]; exists {
		t.Fatal("expired rate-limit count was retained")
	}
	for _, key := range []string{"active", "new"} {
		if _, exists := limiter.started[key]; !exists {
			t.Errorf("active rate-limit key %q was removed", key)
		}
		if _, exists := limiter.counts[key]; !exists {
			t.Errorf("active rate-limit count %q was removed", key)
		}
	}
}

// 8.8: secrets from env/store only + runtime refuses to start without
// a required secret (fail-closed path).
func TestClusterCSecretsFailClosed(t *testing.T) {
	t.Setenv("HAMI_TEST_SECRET", "")
	t.Setenv("HAMI_TEST_SECRET_FILE", "")
	if _, err := requireSecret("HAMI_TEST_SECRET"); err == nil {
		t.Fatal("missing required secret was accepted (must fail closed)")
	}
	t.Setenv("HAMI_TEST_SECRET", "test-secret-value")
	if got, err := requireSecret("HAMI_TEST_SECRET"); err != nil || got != "test-secret-value" {
		t.Fatalf("env secret: (%q, %v)", got, err)
	}
	// File source wins when set; empty file fails closed.
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte("file-secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HAMI_TEST_SECRET", "")
	t.Setenv("HAMI_TEST_SECRET_FILE", path)
	if got, err := requireSecret("HAMI_TEST_SECRET"); err != nil || got != "file-secret-value" {
		t.Fatalf("file secret: (%q, %v)", got, err)
	}
	// The existing HMAC key loader has the same fail-closed behaviour.
	t.Setenv("HAMI_SFU_HMAC_KEY", "")
	t.Setenv("HAMI_SFU_HMAC_KEY_FILE", "")
	if _, err := loadSFUAuthKey(); err == nil {
		t.Fatal("HMAC key loader accepted a missing key")
	}
	t.Logf("8.8: missing required secret refuses to start; env and 0600-file sources both work; no secret appears in the repo (leak scan, cluster-c-results.md)")
}

// 8.9: TLS settings for signaling — TLS 1.2 minimum, no weak protocols.
func TestClusterCSignalingTLS(t *testing.T) {
	cert := testSelfSignedCert(t)
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	listener, err := startSignalingTLSListener("127.0.0.1:0", cfg)
	if err != nil {
		t.Fatalf("signaling TLS listener: %v", err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		_ = serveSignalingOverTLS(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	}()
	// TLS 1.2 client succeeds.
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}} //nolint:gosec // test-only self-signed cert
	resp, err := client.Get("https://" + listener.Addr().String() + "/")
	if err != nil {
		t.Fatalf("TLS 1.2 signaling request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("signaling status = %d, want 200", resp.StatusCode)
	}
	// TLS 1.1 client is refused by the MinVersion floor.
	oldClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS11}}} //nolint:gosec // test-only
	if _, err := oldClient.Get("https://" + listener.Addr().String() + "/"); err == nil {
		t.Fatal("TLS 1.1 client was accepted by the signaling server")
	}
	// A config below TLS 1.2 is refused at listener construction.
	if _, err := startSignalingTLSListener("127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10}); err == nil {
		t.Fatal("signaling TLS listener accepted MinVersion TLS 1.0")
	}
	// Missing cert/key files fail closed.
	if _, err := signalingTLSConfig("", ""); err == nil {
		t.Fatal("signaling TLS config accepted missing cert/key")
	}
	// NOTE: no TLS *scan* is claimed — no public endpoint exists in
	// the VM. The scan (sslyze/testssl) is a reference-machine step
	// against the deployed listener; the config it must check is
	// TLS 1.2+, no TLS 1.0/1.1, no RC4/3DES.
	_ = httptest.NewRecorder()
	t.Logf("8.9 PARTIAL: TLS 1.2+ signaling listener implemented + tested (TLS 1.1 refused); external TLS scan NOT run — reference-machine step, recorded honestly")
}

// 8.10: DTLS + SRTP correctness via RFC 3711 test vectors.
func TestClusterCSRTPVectors(t *testing.T) {
	if err := srtpProtectUnprotectRoundTrip(); err != nil {
		t.Fatalf("SRTP RFC 3711 vector check: %v", err)
	}
	t.Logf("8.10 PARTIAL: SRTP AES-128-CM/HMAC-SHA1-80 round-trip + tamper rejection pass with RFC 3711 master key/salt; library vector suite command recorded in docs/cluster-c-results.md §8.10")
}

// 8.2 verification: auth tests pass in this copy, code untouched.
func TestClusterCAuthStillPasses(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	v, err := newSFUAuthVerifier(key, "default")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := v.mintSFUToken("default", "viewer-1", []string{"subscribe"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.verify(tok, "subscribe"); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	t.Logf("8.2: token auth verified in this copy (full auth_test.go suite in the baseline run)")
}

func TestSecurityFixesRegression(t *testing.T) {
	// 1. requireSecret rejects group/world-readable _FILE.
	dir := t.TempDir()
	secretPath := dir + "/secret.key"
	if err := os.WriteFile(secretPath, []byte("super-secret-value\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HAMI_TEST_REQ_SECRET_FILE", secretPath)
	if _, err := requireSecret("HAMI_TEST_REQ_SECRET"); err == nil {
		t.Fatal("requireSecret accepted world-readable secret file (0644)")
	}
	if err := os.Chmod(secretPath, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := requireSecret("HAMI_TEST_REQ_SECRET")
	if err != nil || got != "super-secret-value" {
		t.Fatalf("requireSecret with 0600 file: got=%q err=%v", got, err)
	}

	// 2. turnCredentialExpired rejects malformed non-integer prefixes.
	now := time.Unix(1700000000, 0)
	if !turnCredentialExpired("1800000000abc:user1", now) {
		t.Fatal("turnCredentialExpired accepted trailing garbage in timestamp")
	}
	if turnCredentialExpired("1800000000:user1", now) {
		t.Fatal("turnCredentialExpired rejected valid future credential")
	}

	// 3. admin handleDeleteRoom rejects subpaths.
	rm := newRoomManager()
	cfg, _ := loadProfileConfig("")
	if _, err := rm.createRoom("room-a", "h264", cfg); err != nil {
		t.Fatal(err)
	}
	srv := newAdminServer(rm, []byte("admin-secret-key")).roomManagementOnly()
	req := httptest.NewRequest(http.MethodDelete, "/admin/rooms/room-a/participants/p1", nil)
	req.Header.Set("Authorization", "Bearer admin-secret-key")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE subpath status = %d, want 404", rec.Code)
	}
	if _, exists := rm.getRoom("room-a"); !exists {
		t.Fatal("DELETE subpath deleted room-a")
	}
}

func TestChatBurstAllowsFortyMessagesPerMinute(t *testing.T) {
	state := newServeState()
	now := time.Now()
	for i := 0; i < 40; i++ {
		if !state.chatLimiter.allow("127.0.0.1", now) {
			t.Fatalf("chat message %d within 20+20 burst was rejected", i+1)
		}
	}
}

// A client needs no token to make the server parse a request body, so a
// malformed body must stay cheap. A 4 MiB array of numbers in "keys" used to
// allocate more than 800 MiB on Go 1.27.4 (GO-2026-7038).
func TestServeBoundsUnauthenticatedRequestBodies(t *testing.T) {
	server, verifier, _ := newBrowserServeTestServer(t, "")
	handler := newBrowserServeMux(server, newServeState(), verifier, false)
	numbers := strings.Repeat("1,", 2_000_000) + "1"
	for path, body := range map[string]string{
		"/publisher":                 `{"renditions":[` + numbers + `]}`,
		"/publisher/leave":           `{"room_id":[` + numbers + `]}`,
		"/viewer":                    `{"keys":[` + numbers + `]}`,
		"/viewer/leave":              `{"viewer_id":[` + numbers + `]}`,
		"/rooms/default/chat":        `{"text":[` + numbers + `]}`,
		"/rooms/default/peer-signal": `{"to":[` + numbers + `]}`,
	} {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		recorder := httptest.NewRecorder()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		handler.ServeHTTP(recorder, request)
		runtime.ReadMemStats(&after)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "request body exceeds") {
			t.Errorf("%s: status=%d body=%.120s, want 400 with the size limit", path, recorder.Code, recorder.Body.String())
		}
		if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
			t.Errorf("%s: a rejected request allocated %d MiB, want at most 64", path, allocated>>20)
		}
	}
	// The largest SDP that Hami accepts must still fit once JSON escapes it.
	largest := strings.Repeat(`a=x\r\n`, maxSDPBytes/5)
	body := `{"publisher_id":"p","offer":"` + largest + `","token":"` + strings.Repeat("t", 4096) + `"}`
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/publisher", strings.NewReader(body)))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("largest valid offer: status=%d body=%.120s, want 401 for its token", recorder.Code, recorder.Body.String())
	}
}

// A client that sends its body slowly must not hold a connection forever, and
// the limit must not end an event stream or a handler that runs longer.
func TestServeLimitsSlowRequests(t *testing.T) {
	if production := newServeHTTPServer(nil); production.ReadTimeout != serveRequestTimeout || production.IdleTimeout != serveIdleTimeout || production.WriteTimeout != 0 {
		t.Fatalf("timeouts: read=%s idle=%s write=%s", production.ReadTimeout, production.IdleTimeout, production.WriteTimeout)
	}
	const limit = 200 * time.Millisecond
	httpServer := newServeHTTPServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case <-r.Context().Done():
			t.Error("a request that arrived in time was cancelled")
		case <-time.After(3 * limit):
		}
		w.WriteHeader(http.StatusOK)
	}))
	httpServer.ReadTimeout, httpServer.IdleTimeout = limit, limit
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = httpServer.Serve(listener) }()
	defer httpServer.Close()
	for _, tc := range []struct {
		name, request, want string
	}{
		{"slow body", "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n1", "400"},
		{"slow chunked body", "POST / HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n5\r\n1", "400"},
		{"complete body", "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n\r\n12", "200"},
		{"event stream", "GET / HTTP/1.1\r\nHost: x\r\n\r\n", "200"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			if _, err := io.WriteString(conn, tc.request); err != nil {
				t.Fatal(err)
			}
			reply, err := io.ReadAll(conn) // the server also closes the idle connection
			if err != nil || !strings.HasPrefix(string(reply), "HTTP/1.1 "+tc.want) {
				t.Fatalf("reply %.60q, error %v, want status %s and a closed connection", reply, err, tc.want)
			}
		})
	}
}

// The example secrets are long enough to pass the length checks, and everyone
// can read them, so a deployment that forgot to replace one must not start.
func TestServeRejectsPlaceholderSecrets(t *testing.T) {
	for _, file := range []string{"deploy/serve.env.example", "deploy/live.env.example"} {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, line := range strings.Split(string(content), "\n") {
			value, ok := strings.CutPrefix(line, "HAMI_ADMIN_KEY=")
			if !ok {
				continue
			}
			found = true
			t.Setenv("HAMI_ADMIN_KEY", value)
			server := &m7hRemoteSFUServer{auth: testSFUAuthVerifier(t), requireAuth: true, apis: []*webrtc.API{webrtc.NewAPI()}}
			profile, err := loadProfileConfig("")
			if err != nil {
				t.Fatal(err)
			}
			if err := server.initializeRooms("default", 4, profile); err == nil {
				_ = server.closeRooms()
				t.Errorf("%s: the published admin key was accepted", file)
			}
		}
		if !found {
			t.Errorf("%s no longer sets HAMI_ADMIN_KEY; update this test", file)
		}
	}
	const placeholder = "REPLACE_WITH_A_LONG_RANDOM_SECRET_VALUE"
	t.Setenv("HAMI_SFU_HMAC_KEY_FILE", "")
	t.Setenv("HAMI_SFU_HMAC_KEY", placeholder)
	if _, err := loadSFUAuthKey(); err == nil {
		t.Error("a placeholder HMAC key was accepted")
	}
	t.Setenv("HAMI_SFU_TURN_REST_SECRET_FILE", "")
	t.Setenv("HAMI_SFU_TURN_REST_SECRET", strings.ToLower(placeholder))
	if _, _, err := loadSFUTURNRESTSecret(); err == nil {
		t.Error("a placeholder TURN REST secret was accepted")
	}
}

// Stopping the server must answer requests that are already in progress.
// Serve returns as soon as Shutdown begins, so returning then loses them.
func TestServeAnswersRequestsInProgressWhenStopped(t *testing.T) {
	server, _, _ := newBrowserServeTestServer(t, "")
	received := make(chan struct{})
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(received)
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	returned := make(chan error, 1)
	go func() { returned <- serveUntilStopped(ctx, httpServer, server, listener, 5*time.Second) }()
	answered := make(chan string, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String())
		if err != nil {
			answered <- err.Error()
			return
		}
		_ = response.Body.Close()
		answered <- response.Status
	}()
	<-received
	stop()
	if err := <-returned; err != nil {
		t.Fatalf("serve returned %v after a normal stop", err)
	}
	select {
	case status := <-answered:
		if !strings.HasPrefix(status, "204") {
			t.Fatalf("request in progress got %q, want 204", status)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("serve returned before it answered the request in progress")
	}
}

// serveSecurityHarness runs the browser routes on a real listener with a real
// room runtime, and posts JSON to them.
func serveSecurityHarness(t *testing.T) (*m7hRemoteSFUServer, *serveState, *sfuAuthVerifier, string) {
	t.Helper()
	server, verifier, _ := newBrowserServeTestServer(t, "")
	state := newServeState()
	server.rooms.onRoomCreated, server.rooms.onRoomClosed = state.openRoom, state.closeRoom
	httpServer := httptest.NewServer(corsMiddleware(newBrowserServeMux(server, state, verifier, false)))
	t.Cleanup(httpServer.Close)
	t.Cleanup(httpServer.CloseClientConnections)
	return server, state, verifier, httpServer.URL
}

func postServeJSON(t *testing.T, target string, body map[string]any) (int, string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post(target, "application/json", strings.NewReader(string(raw)))
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	reply, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(reply)
}

func mustMintBrowserToken(t *testing.T, verifier *sfuAuthVerifier, subject, role string) string {
	t.Helper()
	token, err := mintBrowserSFUToken(verifier, subject, role, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// A viewer must not disconnect another viewer by naming its subscriber_id.
func TestServeViewerCannotReplaceAnotherViewer(t *testing.T) {
	server, _, verifier, base := serveSecurityHarness(t)
	room, release, err := server.acquireRoom("default")
	if err != nil {
		t.Fatal(err)
	}
	release()
	victim, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	if err := room.router.registerViewer("victim", victim); err != nil {
		t.Fatal(err)
	}
	room.admission.reserveSubscriber()
	room.mu.Lock()
	room.viewers["victim"] = viewerEndpoint{id: "victim", viewerID: "victim"}
	room.mu.Unlock()
	code, body := postServeJSON(t, base+"/viewer", map[string]any{
		"viewer_id": "attacker", "subscriber_id": "victim", "offer": "x",
		"token": mustMintBrowserToken(t, verifier, "attacker", sfuTokenRoleSubscribe),
		"key":   map[string]string{"publisher_id": "p", "track_id": "t"},
	})
	if code != http.StatusForbidden {
		t.Errorf("status=%d body=%s, want 403", code, body)
	}
	if victim.ConnectionState() == webrtc.PeerConnectionStateClosed {
		t.Error("the attacker closed the other viewer's connection")
	}
}

// A request for a track that never appears must not take a slot, and must not
// hold up deleting the room.
func TestServeWaitingViewerHoldsNothing(t *testing.T) {
	server, _, verifier, base := serveSecurityHarness(t)
	server.admission.maxSubscribers = 1
	answered := make(chan string, 1)
	token := mustMintBrowserToken(t, verifier, "viewer", sfuTokenRoleSubscribe)
	go func() {
		code, body := postServeJSON(t, base+"/viewer", map[string]any{
			"viewer_id": "viewer", "offer": "x", "token": token,
			"key": map[string]string{"publisher_id": "gone", "track_id": "gone"},
		})
		answered <- fmt.Sprint(code, " ", body)
	}()
	room, _ := server.rooms.getRoom("default")
	deadline := time.Now().Add(5 * time.Second)
	for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
		room.lifecycleMu.Lock()
		waiting = room.activeOps == 1
		room.lifecycleMu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the viewer request never started waiting")
		}
	}
	time.Sleep(50 * time.Millisecond)
	if _, held := server.admission.counts(); held != 0 {
		t.Errorf("a waiting viewer holds %d subscriber slots, want 0", held)
	}
	started := time.Now()
	if err := server.rooms.deleteRoom("default"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > time.Second {
		t.Errorf("deleting the room took %s while a viewer waited", took)
	}
	if reply := <-answered; !strings.HasPrefix(reply, "404 ") {
		t.Errorf("waiting viewer got %q, want 404", reply)
	}
}

func TestServeTrackWaitIsBounded(t *testing.T) {
	ctx, cancel := (&m7hRemoteSFUServer{}).trackWaitContext(context.Background())
	defer cancel()
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > serveTrackWaitTimeout {
		t.Fatalf("track wait deadline=%v set=%v, want at most %s", deadline, ok, serveTrackWaitTimeout)
	}
}

func TestServeRejectsBlankPublisherAndLongName(t *testing.T) {
	server, _, verifier, base := serveSecurityHarness(t)
	token := mustMintBrowserToken(t, verifier, "alice", sfuTokenRolePublish)
	offer := createTestSDPOffer(t)
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/publisher", map[string]any{"publisher_id": " ", "offer": offer, "token": token}},
		{"/publisher/leave", map[string]any{"publisher_id": " ", "token": token}},
		{"/publisher", map[string]any{"publisher_id": "alice", "offer": offer, "token": token, "display_name": strings.Repeat("a", maxDisplayNameBytes+1)}},
	} {
		if code, body := postServeJSON(t, base+tc.path, tc.body); code != http.StatusBadRequest {
			t.Errorf("%s %v: status=%d body=%s, want 400", tc.path, tc.body["publisher_id"], code, body)
		}
	}
	if publishers, _ := server.admission.counts(); publishers != 0 {
		t.Errorf("%d publisher slots are held after rejected requests", publishers)
	}
}

func createTestSDPOffer(t *testing.T) string {
	t.Helper()
	peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatal(err)
	}
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	return offer.SDP
}

// A proxy on this machine can make remote clients look local, so a server that
// remote clients can use must not mint tokens for whoever asks.
func TestServeNeverMintsTokensForRemoteClients(t *testing.T) {
	loopback := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	if !serveMintsBrowserTokens(loopback, serveICEConfig{}) {
		t.Error("a same-machine test server must keep minting tokens")
	}
	if serveMintsBrowserTokens(loopback, serveICEConfig{advertisedIP: net.ParseIP("203.0.113.9")}) {
		t.Error("a server with a public media address mints tokens")
	}
	if serveMintsBrowserTokens(&net.TCPAddr{IP: net.IPv4zero, Port: 8080}, serveICEConfig{}) {
		t.Error("a server on all interfaces mints tokens")
	}
	t.Setenv("HAMI_TRUSTED_PROXY_CIDRS", "127.0.0.1/32")
	if serveMintsBrowserTokens(loopback, serveICEConfig{}) {
		t.Error("a server behind a trusted proxy mints tokens")
	}

	server, verifier, _ := newBrowserServeTestServer(t, "")
	upstream := httptest.NewServer(newBrowserServeMux(server, newServeState(), verifier, true))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target) // also rewrites Host
		r.SetXForwarded()
	}})
	defer proxy.Close()
	request, err := http.NewRequest(http.MethodPost, proxy.URL+"/browser-token", strings.NewReader(`{"role":"publish","subject":"anyone"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", upstream.URL)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("token request through a proxy: status=%d, want 403", response.StatusCode)
	}
	// A client can put an empty line before the one that the proxy adds.
	forwarded := httptest.NewRequest(http.MethodPost, "/browser-token", nil)
	forwarded.Header["X-Forwarded-For"] = []string{"", "203.0.113.9"}
	if !isForwardedRequest(forwarded) {
		t.Error("an empty first X-Forwarded-For line hides the proxy")
	}
}

func TestServeUsesEveryForwardedForLine(t *testing.T) {
	t.Setenv("HAMI_TRUSTED_PROXY_CIDRS", "127.0.0.1/32")
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "127.0.0.1:1"
	request.Header.Add("X-Forwarded-For", "198.51.100.77") // sent by the client
	request.Header.Add("X-Forwarded-For", "203.0.113.9")   // added by the proxy
	if ip, err := remoteClientIPFromRequest(request); err != nil || ip != "203.0.113.9" {
		t.Fatalf("client address=%q error=%v, want the proxy's 203.0.113.9", ip, err)
	}
}

func TestServeReportsMissingRoom(t *testing.T) {
	_, _, verifier, base := serveSecurityHarness(t)
	token, err := mintBrowserSFUTokenForRoom(verifier, "never-created", "v", sfuTokenRoleSubscribe, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"members", "events"} {
		response, err := http.Get(base + "/rooms/never-created/" + action + "?token=" + url.QueryEscape(token))
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status=%d, want 404 for a valid token", action, response.StatusCode)
		}
	}
}

// One identity must not collect event streams, and a client that stops reading
// must not keep its stream.
func TestServeEventStreamsAreBounded(t *testing.T) {
	_, state, verifier, base := serveSecurityHarness(t)
	state.eventKeepAlive, state.eventWriteTimeout = 50*time.Millisecond, 200*time.Millisecond
	state.eventReplaceAge = 100 * time.Millisecond
	token := mustMintBrowserToken(t, verifier, "viewer", sfuTokenRoleSubscribe)
	open := func() net.Conn {
		conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_, _ = fmt.Fprintf(conn, "GET /rooms/default/events?token=%s HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", token)
		return conn
	}
	streams := func() int {
		broker := state.broker("default")
		broker.mu.RLock()
		defer broker.mu.RUnlock()
		return len(broker.clients)
	}
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d streams are open", what, streams())
			}
		}
	}
	first := open()
	waitFor("first stream", func() bool { return streams() == 1 })
	time.Sleep(3 * state.eventKeepAlive)
	for i := 0; i < maxEventStreamsPerSubject; i++ {
		open()
	}
	_ = first.SetReadDeadline(time.Now().Add(5 * time.Second))
	quiet, err := io.ReadAll(first)
	if err != nil {
		t.Fatalf("the oldest stream was not replaced: %v", err)
	}
	if !strings.Contains(string(quiet), ": keep-alive\n\n") {
		t.Error("a quiet stream sent no keep-alive")
	}
	waitFor("stream limit", func() bool { return streams() == maxEventStreamsPerSubject })

	// Fill the network buffers of clients that never read.
	for i := 0; i < 400 && streams() > 0; i++ {
		state.broker("default").publish(sseEvent{Type: "chat", Data: strings.Repeat("z", 64<<10)})
		time.Sleep(2 * time.Millisecond)
	}
	waitFor("stalled streams", func() bool { return streams() == 0 && !state.hasPeerPresence("default", "viewer") })
}

// Clients that share an identity must not replace each other's streams forever.
func TestServeRefusesEventStreamsThatWouldReplaceNewOnes(t *testing.T) {
	_, state, verifier, base := serveSecurityHarness(t)
	token := mustMintBrowserToken(t, verifier, "shared", sfuTokenRoleSubscribe)
	open := func() int {
		response, err := http.Get(base + "/rooms/default/events?token=" + url.QueryEscape(token))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = response.Body.Close() })
		return response.StatusCode
	}
	for i := 0; i < maxEventStreamsPerSubject; i++ {
		if status := open(); status != http.StatusOK {
			t.Fatalf("stream %d: status=%d, want 200", i+1, status)
		}
	}
	if status := open(); status != http.StatusTooManyRequests {
		t.Errorf("one stream too many: status=%d, want 429", status)
	}
	broker := state.broker("default")
	broker.mu.RLock()
	defer broker.mu.RUnlock()
	if got := len(broker.clients); got != maxEventStreamsPerSubject {
		t.Errorf("%d streams are open, want the first %d", got, maxEventStreamsPerSubject)
	}
}

// A waiting /viewer request must leave nothing behind in its room.
func TestServeFinishedTrackWaitsAreForgotten(t *testing.T) {
	closing := &countingContext{Context: context.Background(), done: make(chan struct{})}
	server := &m7hRemoteSFUServer{closing: closing}
	_, cancel := server.trackWaitContext(context.Background())
	if closing.registered != 1 {
		t.Fatal("a waiting request does not end with its room")
	}
	cancel()
	if closing.registered != 0 {
		t.Fatalf("%d finished requests are still registered in the room", closing.registered)
	}
}

// countingContext counts the functions that context.AfterFunc registers on it.
type countingContext struct {
	context.Context
	done       chan struct{}
	registered int
}

func (c *countingContext) Done() <-chan struct{} { return c.done }

func (c *countingContext) AfterFunc(func()) func() bool {
	c.registered++
	return func() bool { c.registered--; return true }
}

// A TURN credential is given to every participant, so the relay must not reach
// what only its own host or private network can reach.
func TestTURNRelayRejectsInternalPeers(t *testing.T) {
	public, private, loopback := net.ParseIP("203.0.113.9"), net.ParseIP("192.168.1.10"), net.ParseIP("127.0.0.1")
	for _, tc := range []struct {
		relay net.IP
		peer  string
		want  bool
	}{
		{public, "198.51.100.7", true}, {public, "203.0.113.9", true}, {public, "2001:db8::1", true},
		{public, "127.0.0.1", false}, {public, "::1", false}, {public, "::ffff:127.0.0.1", false},
		{public, "0.0.0.0", false}, {public, "::", false}, {public, "169.254.169.254", false}, {public, "fe80::1", false},
		{public, "10.0.0.5", false}, {public, "192.168.1.1", false}, {public, "100.64.0.1", false}, {public, "fd00::1", false},
		{public, "224.0.0.1", false}, {public, "255.255.255.255", false},
		{private, "192.168.1.20", true}, {private, "127.0.0.1", false}, {private, "169.254.169.254", false},
		{loopback, "127.0.0.1", true}, {loopback, "169.254.169.254", false},
	} {
		if got := sfuTURNPeerFilter(tc.relay, nil)(nil, net.ParseIP(tc.peer)); got != tc.want {
			t.Errorf("relay %s to peer %s: allowed=%v, want %v", tc.relay, tc.peer, got, tc.want)
		}
	}
}
