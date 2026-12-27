package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestServeICEPeerSettingsDefaultsToLoopback(t *testing.T) {
	settings, mux, err := serveICEPeerSettings(serveICEConfig{})
	if err != nil {
		t.Fatalf("serveICEPeerSettings default: %v", err)
	}
	if mux != nil {
		t.Fatal("loopback-only serve settings unexpectedly created a public mux")
	}
	_ = settings
}

func TestServeICEPeerSettingsRequiresValidPublicPortRange(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  serveICEConfig
	}{
		{name: "missing range", cfg: serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10")}},
		{name: "loopback address", cfg: serveICEConfig{advertisedIP: net.ParseIP("127.0.0.1"), portMin: 40000, portMax: 45000}},
		{name: "reversed range", cfg: serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10"), portMin: 45000, portMax: 40000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateServeICEConfig(tc.cfg); err == nil {
				t.Fatal("invalid public ICE config accepted")
			}
		})
	}
}

func TestServeICEPeerSettingsAcceptsPublicMapping(t *testing.T) {
	cfg := serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10"), portMin: 40000, portMax: 45000}
	if err := validateServeICEConfig(cfg); err != nil {
		t.Fatalf("validate public ICE config: %v", err)
	}
	settings, mux, err := serveICEPeerSettings(cfg)
	if err != nil {
		t.Fatalf("serveICEPeerSettings public: %v", err)
	}
	if mux != nil {
		_ = mux.Close()
	}
	_ = settings
}

func TestLoadServeICEConfigRequiresCompletePublicMapping(t *testing.T) {
	tests := []struct {
		name        string
		ip          string
		portMin     string
		portMax     string
		wantErr     bool
		wantAddress string
	}{
		{name: "default loopback", wantAddress: ""},
		{name: "partial mapping", ip: "203.0.113.10", portMin: "40000", wantErr: true},
		{name: "valid IPv4 mapping", ip: "203.0.113.10", portMin: "40000", portMax: "40100", wantAddress: "203.0.113.10"},
		{name: "private address", ip: "192.168.1.10", portMin: "40000", portMax: "40100", wantErr: true},
		{name: "zero port", ip: "203.0.113.10", portMin: "0", portMax: "40100", wantErr: true},
		{name: "reversed range", ip: "203.0.113.10", portMin: "40100", portMax: "40000", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", tc.ip)
			t.Setenv("HAMI_SFU_ICE_PORT_MIN", tc.portMin)
			t.Setenv("HAMI_SFU_ICE_PORT_MAX", tc.portMax)
			config, err := loadServeICEConfig()
			if (err != nil) != tc.wantErr {
				t.Fatalf("loadServeICEConfig() error = %v, wantErr %t", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			address := ""
			if config.advertisedIP != nil {
				address = config.advertisedIP.String()
			}
			if address != tc.wantAddress {
				t.Fatalf("advertised IP = %q, want %q", address, tc.wantAddress)
			}
		})
	}
}

func TestServeICEPeerSettingsGatherConfiguredAddressAndPortRange(t *testing.T) {
	const (
		advertisedIP = "203.0.113.10"
		portMin      = 60000
		portMax      = 60100
	)
	config := serveICEConfig{
		advertisedIP: net.ParseIP(advertisedIP),
		portMin:      portMin,
		portMax:      portMax,
	}
	settings, mux, err := serveICEPeerSettings(config)
	if err != nil {
		t.Fatalf("serveICEPeerSettings: %v", err)
	}
	if mux != nil {
		defer func() { _ = mux.Close() }()
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create peer connection: %v", err)
	}
	defer func() { _ = peer.Close() }()
	if _, err := peer.CreateDataChannel("ice-config-test", nil); err != nil {
		t.Fatalf("create data channel: %v", err)
	}
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	select {
	case <-gathered:
	case <-time.After(10 * time.Second):
		t.Fatal("ICE gathering did not complete")
	}
	local := peer.LocalDescription()
	if local == nil {
		t.Fatal("local description is nil after ICE gathering")
	}
	for _, line := range strings.Split(local.SDP, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 8 || !strings.HasPrefix(fields[0], "a=candidate:") || fields[6] != "typ" || fields[7] != "host" {
			continue
		}
		port, err := strconv.Atoi(fields[5])
		if err != nil {
			t.Fatalf("parse host candidate port %q: %v", fields[5], err)
		}
		if fields[4] != advertisedIP {
			t.Fatalf("host candidate address = %q, want configured %q", fields[4], advertisedIP)
		}
		if port < portMin || port > portMax {
			t.Fatalf("host candidate port = %d, want within %d-%d", port, portMin, portMax)
		}
		return
	}
	t.Fatalf("no host candidate used configured address %s and UDP range %d-%d", advertisedIP, portMin, portMax)
}

func newBrowserServeTestServer(
	t *testing.T,
	adminKey string,
) (*m7hRemoteSFUServer, *sfuAuthVerifier, profileConfig) {
	return newBrowserServeTestServerWithAPI(t, adminKey, webrtc.NewAPI())
}

func newBrowserServeTestServerWithAPI(
	t *testing.T,
	adminKey string,
	api *webrtc.API,
) (*m7hRemoteSFUServer, *sfuAuthVerifier, profileConfig) {
	return newBrowserServeTestServerWithRoomLimit(t, adminKey, api, 4)
}

func newBrowserServeTestServerWithRoomLimit(
	t *testing.T,
	adminKey string,
	api *webrtc.API,
	maxRooms int,
) (*m7hRemoteSFUServer, *sfuAuthVerifier, profileConfig) {
	t.Helper()
	t.Setenv("HAMI_ADMIN_KEY", adminKey)
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{
		auth:        verifier,
		requireAuth: true,
		apis:        []*webrtc.API{api},
		publishers:  make(map[string]m7hRemotePublisherState),
		viewers:     make(map[string]viewerEndpoint),
	}
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatalf("load test room profile: %v", err)
	}
	if err := server.initializeRooms(verifier.room, maxRooms, profile); err != nil {
		t.Fatalf("initialize browser serve test server: %v", err)
	}
	t.Cleanup(func() {
		if err := server.closeRooms(); err != nil {
			t.Errorf("close browser serve test server: %v", err)
		}
	})
	return server, verifier, profile
}

type browserServeRTCPRecorder struct {
	mu     sync.Mutex
	writes []browserServeRTCPWrite
}

type browserServeRTCPWrite struct {
	peerID  string
	packets []browserServeRTCPPacket
	bytes   int
	err     string
}

type browserServeRTCPPacket struct {
	typeName   string
	senderSSRC uint32
	mediaSSRC  uint32
	firSSRCs   []uint32
	nackPairs  []rtcp.NackPair
}

type browserServePublisherIdentity struct {
	peerID string
	ssrc   uint32
}

type browserServeRTCPRecorderFactory struct {
	recorder *browserServeRTCPRecorder
}

func (factory browserServeRTCPRecorderFactory) NewInterceptor(id string) (interceptor.Interceptor, error) {
	return &browserServeRTCPRecorderInterceptor{
		peerID:   id,
		recorder: factory.recorder,
	}, nil
}

type browserServeRTCPRecorderInterceptor struct {
	interceptor.NoOp
	peerID   string
	recorder *browserServeRTCPRecorder
}

func (recording *browserServeRTCPRecorderInterceptor) BindRTCPWriter(writer interceptor.RTCPWriter) interceptor.RTCPWriter {
	return interceptor.RTCPWriterFunc(func(packets []rtcp.Packet, attributes interceptor.Attributes) (int, error) {
		snapshots := make([]browserServeRTCPPacket, 0, len(packets))
		for _, packet := range packets {
			switch feedback := packet.(type) {
			case *rtcp.PictureLossIndication:
				snapshots = append(snapshots, browserServeRTCPPacket{
					typeName:   "PLI",
					senderSSRC: feedback.SenderSSRC,
					mediaSSRC:  feedback.MediaSSRC,
				})
			case *rtcp.FullIntraRequest:
				snapshot := browserServeRTCPPacket{
					typeName:   "FIR",
					senderSSRC: feedback.SenderSSRC,
				}
				for _, entry := range feedback.FIR {
					snapshot.firSSRCs = append(snapshot.firSSRCs, entry.SSRC)
				}
				snapshots = append(snapshots, snapshot)
			case *rtcp.TransportLayerNack:
				snapshots = append(snapshots, browserServeRTCPPacket{
					typeName:   "NACK",
					senderSSRC: feedback.SenderSSRC,
					mediaSSRC:  feedback.MediaSSRC,
					nackPairs:  append([]rtcp.NackPair(nil), feedback.Nacks...),
				})
			}
		}

		written, err := writer.Write(packets, attributes)
		if len(snapshots) != 0 {
			write := browserServeRTCPWrite{
				peerID:  recording.peerID,
				packets: snapshots,
				bytes:   written,
			}
			if err != nil {
				write.err = err.Error()
			}
			recording.recorder.mu.Lock()
			recording.recorder.writes = append(recording.recorder.writes, write)
			recording.recorder.mu.Unlock()
		}
		return written, err
	})
}

func (recorder *browserServeRTCPRecorder) snapshot() []browserServeRTCPWrite {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	return append([]browserServeRTCPWrite(nil), recorder.writes...)
}

func browserServeNegotiatedRTCPFeedback(peer *webrtc.PeerConnection) []string {
	description := peer.RemoteDescription()
	if description == nil {
		return nil
	}
	var feedback []string
	inVideo := false
	seen := make(map[string]bool, 2)
	for _, line := range strings.Split(description.SDP, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=") {
			inVideo = strings.HasPrefix(line, "m=video ")
			continue
		}
		if inVideo && strings.HasPrefix(line, "a=rtcp-fb:") {
			line = strings.ToLower(line)
			kind := ""
			switch {
			case strings.HasSuffix(line, "nack pli"):
				kind = "nack pli"
			case strings.HasSuffix(line, "ccm fir"):
				kind = "ccm fir"
			}
			if kind != "" && !seen[kind] {
				feedback = append(feedback, line)
				seen[kind] = true
			}
		}
	}
	return feedback
}

func browserServeHasNegotiatedRTCPFeedback(feedback []string, want string) bool {
	for _, item := range feedback {
		if strings.HasSuffix(item, want) {
			return true
		}
	}
	return false
}

func newBrowserServeRTCPRecordingAPI(t *testing.T, recorder *browserServeRTCPRecorder) *webrtc.API {
	t.Helper()
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		t.Fatalf("register default codecs for RTCP recorder: %v", err)
	}
	registry := &interceptor.Registry{}
	registry.Add(browserServeRTCPRecorderFactory{recorder: recorder})
	if err := webrtc.RegisterDefaultInterceptors(mediaEngine, registry); err != nil {
		t.Fatalf("register default interceptors for RTCP recorder: %v", err)
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
	)
}

func TestRemoteClientIPCanonicalizesAndRejectsMalformedAddresses(t *testing.T) {
	for _, tc := range []struct {
		remoteAddr string
		want       string
	}{
		{remoteAddr: "192.0.2.10:12345", want: "192.0.2.10"},
		{remoteAddr: "[::ffff:192.0.2.10]:12345", want: "192.0.2.10"},
		{remoteAddr: "[fe80::1%en0]:12345", want: "fe80::1"},
	} {
		got, err := remoteClientIP(tc.remoteAddr)
		if err != nil {
			t.Errorf("remoteClientIP(%q): %v", tc.remoteAddr, err)
			continue
		}
		if got != tc.want {
			t.Errorf("remoteClientIP(%q) = %q, want %q", tc.remoteAddr, got, tc.want)
		}
	}
	if _, err := remoteClientIP("not-an-address"); err == nil {
		t.Fatal("malformed remote address was accepted")
	}
}

func TestBrowserMetricsRouteRequiresAdminAuthentication(t *testing.T) {
	t.Run("missing admin key fails closed", func(t *testing.T) {
		server, verifier, _ := newBrowserServeTestServer(t, "")
		mux := newBrowserServeMux(server, newServeState(), verifier, false)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated metrics status = %d, want %d: %s", response.Code, http.StatusUnauthorized, response.Body.String())
		}
	})

	t.Run("missing admin authenticator fails closed", func(t *testing.T) {
		server, verifier, _ := newBrowserServeTestServer(t, "")
		server.admin = nil
		mux := newBrowserServeMux(server, newServeState(), verifier, false)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("metrics without admin authenticator status = %d, want %d", response.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("configured admin key is required", func(t *testing.T) {
		const adminKey = "serve-metrics-admin-key-with-at-least-32-bytes"
		server, verifier, _ := newBrowserServeTestServer(t, adminKey)
		mux := newBrowserServeMux(server, newServeState(), verifier, false)

		for _, authorization := range []string{"", "Bearer wrong-key"} {
			request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			request.Header.Set("Authorization", authorization)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("metrics authorization %q status = %d, want %d", authorization, response.Code, http.StatusUnauthorized)
			}
		}

		request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		request.Header.Set("Authorization", "Bearer "+adminKey)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "hami_sfu_rooms 1") {
			t.Fatalf("authorized metrics status=%d body=%q", response.Code, response.Body.String())
		}
	})
}

// The shipped alerts and dashboard once named metrics that only the proof
// harness has, so no alert could fire on a production server.
func TestShippedAlertsAndDashboardUseServedMetrics(t *testing.T) {
	const adminKey = "serve-metrics-admin-key-with-at-least-32-bytes"
	server, verifier, _ := newBrowserServeTestServer(t, adminKey)
	mux := newBrowserServeMux(server, newServeState(), verifier, false)
	scrape := func() string {
		request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		request.Header.Set("Authorization", "Bearer "+adminKey)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return "\n" + response.Body.String()
	}
	served := scrape()
	for _, path := range []string{"observability/alerts.yaml", "observability/dashboard.json"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		names := regexp.MustCompile(`hami_[a-z_]+`).FindAllString(string(data), -1)
		if len(names) == 0 {
			t.Errorf("%s uses no Hami metric", path)
		}
		for _, name := range names {
			if !strings.Contains(served, "\n"+name+" ") {
				t.Errorf("%s uses %s, which serve does not export", path, name)
			}
		}
		for _, runbook := range regexp.MustCompile(`runbook: "([^"#]+)#([^"]+)"`).FindAllStringSubmatch(string(data), -1) {
			if text, err := os.ReadFile(runbook[1]); err != nil || !strings.Contains(string(text), "## "+runbook[2]+" ") {
				t.Errorf("%s links to a missing runbook entry %s#%s", path, runbook[1], runbook[2])
			}
		}
	}

	// A counter must not fall when a room closes: Prometheus would take that
	// for a restart and count everything twice.
	room, err := server.rooms.createRoom("closing", "H264", defaultProfileConfig())
	if err != nil {
		t.Fatal(err)
	}
	runtime, release, err := room.acquireRuntime()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	runtime.router.rtpForwarded.Add(7)
	total := 7
	forwarded := func(step string) {
		t.Helper()
		if got := scrape(); !strings.Contains(got, fmt.Sprintf("\nhami_sfu_rtp_forwarded_packets_total %d\n", total)) {
			t.Fatalf("the forwarded counter is wrong with the room %s:%s", step, got)
		}
	}
	forwarded("open")
	deleted := make(chan error, 1)
	go func() { deleted <- server.rooms.deleteRoom("closing") }()
	for {
		if _, exists := server.rooms.getRoom("closing"); !exists {
			break
		}
		time.Sleep(time.Millisecond)
	}
	forwarded("closing") // the operation that is still active holds up the close
	release()
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	forwarded("closed")
	server.router.rtpForwarded.Add(5) // another room goes on
	total += 5
	forwarded("closed, and 5 more packets in another room")
}

func TestServePublisherJoinRateLimitsAtRoute(t *testing.T) {
	testServeJoinRateLimitAtRoute(t, "/publisher", sfuTokenRolePublish)
}

func TestServeViewerJoinRateLimitsAtRoute(t *testing.T) {
	testServeJoinRateLimitAtRoute(t, "/viewer", sfuTokenRoleSubscribe)
}

func testServeJoinRateLimitAtRoute(t *testing.T, path, role string) {
	t.Helper()
	for _, dimension := range []string{"account", "ip"} {
		t.Run(dimension, func(t *testing.T) {
			server, verifier, profile := newBrowserServeTestServer(t, "")
			if _, err := server.rooms.createRoom("cold-room", "H264", profile); err != nil {
				t.Fatalf("create cold room: %v", err)
			}
			state := newServeState()
			mux := newBrowserServeMux(server, state, verifier, false)

			limit := joinLimitPerAccountPerMin
			if dimension == "ip" {
				limit = joinLimitPerIPPerMin
			}
			for i := 0; i < limit; i++ {
				subject := "same-account"
				ip := fmt.Sprintf("198.51.100.%d", i+1)
				if dimension == "ip" {
					subject = fmt.Sprintf("account-%d", i)
					ip = "203.0.113.10"
				}
				status := sendBrowserJoinRequest(t, mux, verifier, path, role, "default", subject, ip)
				if status == http.StatusTooManyRequests {
					t.Fatalf("request %d was rate-limited before the configured %d-request threshold", i+1, limit)
				}
			}

			subject, ip := "same-account", "198.51.100.99"
			if dimension == "ip" {
				subject, ip = "account-over-limit", "203.0.113.10"
			}
			status := sendBrowserJoinRequest(t, mux, verifier, path, role, "cold-room", subject, ip)
			if status != http.StatusTooManyRequests {
				t.Fatalf("over-limit %s request status = %d, want %d", dimension, status, http.StatusTooManyRequests)
			}

			room, ok := server.rooms.getRoom("cold-room")
			if !ok {
				t.Fatal("cold room disappeared")
			}
			room.lifecycleMu.Lock()
			runtimeCreated := room.runtime != nil
			room.lifecycleMu.Unlock()
			if runtimeCreated {
				t.Fatal("rate-limited request created the cold room media runtime")
			}
		})
	}
}

func sendBrowserJoinRequest(
	t *testing.T,
	mux *http.ServeMux,
	verifier *sfuAuthVerifier,
	path, role, room, subject, ip string,
) int {
	t.Helper()
	token, err := mintBrowserSFUTokenForRoom(verifier, room, subject, role, browserTokenDefaultTTL)
	if err != nil {
		t.Fatalf("mint %s token: %v", role, err)
	}
	var body string
	if role == sfuTokenRolePublish {
		encoded, err := json.Marshal(map[string]string{
			"room_id": room, "publisher_id": subject, "offer": "not-an-SDP-offer", "token": token,
		})
		if err != nil {
			t.Fatalf("marshal publisher request: %v", err)
		}
		body = string(encoded)
	} else {
		encoded, err := json.Marshal(m7hRemoteViewerRequest{
			RoomID: room, ViewerID: subject,
			Key:   sfuTrackKey{PublisherID: "publisher", TrackID: "video"},
			Offer: "not-an-SDP-offer", Token: token,
		})
		if err != nil {
			t.Fatalf("marshal viewer request: %v", err)
		}
		body = string(encoded)
	}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.RemoteAddr = net.JoinHostPort(ip, "12345")
	if role == sfuTokenRoleSubscribe {
		ctx, cancel := context.WithCancel(request.Context())
		cancel()
		request = request.WithContext(ctx)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response.Code
}

func TestPublisherMediaTracksReturnsSortedUniqueTracks(t *testing.T) {
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{
			{PublisherID: "publisher-1", TrackID: "video", Layer: "0"}: {kind: "video"},
			{PublisherID: "publisher-1", TrackID: "video", Layer: "1"}: {kind: "video"},
			{PublisherID: "publisher-1", TrackID: "audio"}:             {kind: "audio"},
			{PublisherID: "publisher-2", TrackID: "other-video"}:       {kind: "video"},
			{PublisherID: "publisher-1", TrackID: "unknown"}:           {kind: "data"},
		},
	}
	got := publisherMediaTracks(router, "publisher-1")
	want := []serveMediaTrack{{ID: "audio", Kind: "audio"}, {ID: "video", Kind: "video"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("publisherMediaTracks() = %#v, want %#v", got, want)
	}
}

func TestRemoteViewerRequestSubscriberID(t *testing.T) {
	tests := []struct {
		name string
		req  m7hRemoteViewerRequest
		want string
	}{
		{name: "defaults to viewer identity", req: m7hRemoteViewerRequest{ViewerID: " viewer-1 "}, want: "viewer-1"},
		{name: "uses unique subscriber identity", req: m7hRemoteViewerRequest{ViewerID: "viewer-1", SubscriberID: " viewer-1-streamer-1 "}, want: "viewer-1-streamer-1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.req.subscriberID(); got != test.want {
				t.Fatalf("subscriberID() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRemoteViewerRequestTrackKeys(t *testing.T) {
	request := m7hRemoteViewerRequest{
		Key: sfuTrackKey{PublisherID: "legacy", TrackID: "video"},
		Keys: []sfuTrackKey{
			{PublisherID: "host-1", TrackID: "video"},
			{PublisherID: "host-1", TrackID: "audio"},
			{PublisherID: "host-1", TrackID: "video"},
		},
	}
	keys, err := request.trackKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("deduplicated keys = %d, want 2", len(keys))
	}

	legacy, err := (m7hRemoteViewerRequest{Key: sfuTrackKey{PublisherID: "host-1", TrackID: "video"}}).trackKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != 1 || legacy[0].TrackID != "video" {
		t.Fatalf("legacy key normalization = %+v", legacy)
	}

	atLimit := make([]sfuTrackKey, maxM7HRemoteViewerKeys)
	for i := range atLimit {
		atLimit[i] = sfuTrackKey{PublisherID: fmt.Sprintf("host-%d", i/2), TrackID: fmt.Sprintf("track-%d", i)}
	}
	accepted, err := (m7hRemoteViewerRequest{Keys: atLimit}).trackKeys()
	if err != nil {
		t.Fatalf("exact maximum of %d tracks was rejected: %v", maxM7HRemoteViewerKeys, err)
	}
	if len(accepted) != maxM7HRemoteViewerKeys {
		t.Fatalf("accepted track count = %d, want %d", len(accepted), maxM7HRemoteViewerKeys)
	}
	tooMany := append(append([]sfuTrackKey(nil), atLimit...), sfuTrackKey{PublisherID: "host-10", TrackID: "extra"})
	if _, err := (m7hRemoteViewerRequest{Keys: tooMany}).trackKeys(); err == nil {
		t.Fatal("expected track-key bound to reject twenty-one tracks")
	}
}

func TestValidateServeICEConfigRejectsIPv6ULAAndLinkLocal(t *testing.T) {
	for _, tc := range []struct {
		name string
		ip   string
	}{
		{name: "ULA fc00::/7", ip: "fd12:3456:789a:1::1"},
		{name: "link-local fe80::/10", ip: "fe80::1"},
		{name: "loopback ::1", ip: "::1"},
		{name: "unspecified ::", ip: "::"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := serveICEConfig{advertisedIP: net.ParseIP(tc.ip), portMin: 60000, portMax: 60100}
			if err := validateServeICEConfig(cfg); err == nil {
				t.Fatalf("accepted non-routable IPv6 address %s as public ICE", tc.ip)
			}
		})
	}
}

func TestValidateServeICEConfigRejectsIPv4Private(t *testing.T) {
	for _, ip := range []string{"10.0.0.1", "172.16.0.1", "192.168.1.1"} {
		t.Run(ip, func(t *testing.T) {
			cfg := serveICEConfig{advertisedIP: net.ParseIP(ip), portMin: 60000, portMax: 60100}
			if err := validateServeICEConfig(cfg); err == nil {
				t.Fatalf("accepted RFC 1918 address %s as public ICE", ip)
			}
		})
	}
}

func TestValidateServeICEConfigAcceptsGlobalIPv6(t *testing.T) {
	cfg := serveICEConfig{
		advertisedIP: net.ParseIP("2001:4860:4860::8888"),
		portMin:      60000,
		portMax:      60100,
	}
	if err := validateServeICEConfig(cfg); err != nil {
		t.Fatalf("rejected global IPv6 address: %v", err)
	}
}

func TestServeICEPeerSettingsIPv6SelectsUDP6(t *testing.T) {
	cfg := serveICEConfig{
		advertisedIP: net.ParseIP("2001:4860:4860::8888"),
		portMin:      60000,
		portMax:      60100,
	}
	if got := serveICEPeerNetworkType(cfg.advertisedIP); got != webrtc.NetworkTypeUDP6 {
		t.Fatalf("serveICEPeerNetworkType(IPv6) = %v, want UDP6", got)
	}
	if err := validateServeICEConfig(cfg); err != nil {
		t.Fatalf("validate IPv6 config: %v", err)
	}
	settings, mux, err := serveICEPeerSettings(cfg)
	if err != nil {
		t.Fatalf("serveICEPeerSettings IPv6: %v", err)
	}
	if mux != nil {
		_ = mux.Close()
	}
	_ = settings
}

func TestServeICEPeerSettingsIPv4MappedIPv6UsesUDP4(t *testing.T) {
	// ::ffff:203.0.113.10 is IPv4-mapped IPv6. ParseIP returns 16 bytes
	// but To4() is non-nil, so the network type must be UDP4, not UDP6.
	cfg := serveICEConfig{
		advertisedIP: net.ParseIP("::ffff:203.0.113.10"),
		portMin:      60000,
		portMax:      60100,
	}
	if got := serveICEPeerNetworkType(cfg.advertisedIP); got != webrtc.NetworkTypeUDP4 {
		t.Fatalf("serveICEPeerNetworkType(IPv4-mapped IPv6) = %v, want UDP4", got)
	}
	if err := validateServeICEConfig(cfg); err != nil {
		t.Fatalf("validate mapped config: %v", err)
	}
	settings, mux, err := serveICEPeerSettings(cfg)
	if err != nil {
		t.Fatalf("serveICEPeerSettings mapped: %v", err)
	}
	if mux != nil {
		_ = mux.Close()
	}
	_ = settings
}

func TestWaitForTracksIgnoresFeedbackErrorsWhenSourceIsRegistered(t *testing.T) {
	key := sfuTrackKey{PublisherID: "publisher-1", TrackID: "video"}
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{
			key: {},
		},
		forwardingErrors: []string{"read viewer viewer-1 RTCP feedback: EOF"},
	}
	if err := router.waitForTracks(context.Background(), []sfuMediaSource{{key: key}}); err != nil {
		t.Fatalf("waitForTracks rejected a registered source due to an unrelated feedback error: %v", err)
	}
}

func TestPreferredViewerResponseTrackKeyUsesVideoBeforeAudio(t *testing.T) {
	audioKey := sfuTrackKey{PublisherID: "host-1", TrackID: "audio"}
	videoKey := sfuTrackKey{PublisherID: "host-1", TrackID: "video"}
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{
			audioKey: {kind: "audio"},
			videoKey: {kind: "video"},
		},
	}
	if got := preferredViewerResponseTrackKey(router, []sfuTrackKey{audioKey, videoKey}); got != videoKey {
		t.Fatalf("preferred response key = %+v, want video key %+v", got, videoKey)
	}
	if got := preferredViewerResponseTrackKey(router, []sfuTrackKey{audioKey}); got != audioKey {
		t.Fatalf("audio-only response key = %+v, want %+v", got, audioKey)
	}
}

func TestRequestViewerRenditionRecoveryMarksAllSelectedVideoTracks(t *testing.T) {
	audioKey := sfuTrackKey{PublisherID: "host-1", TrackID: "audio"}
	videoKey := sfuTrackKey{PublisherID: "host-1", TrackID: "video"}
	otherVideoKey := sfuTrackKey{PublisherID: "host-2", TrackID: "video"}
	audio := &sfuSubscription{key: audioKey}
	video := &sfuSubscription{key: videoKey, h264Video: true}
	otherVideo := &sfuSubscription{key: otherVideoKey, h264Video: true}
	router := &sfuRouter{
		viewers: map[string]*sfuViewer{
			"subscriber-1": {
				subscriptions: map[sfuTrackKey]*sfuSubscription{
					audioKey:      audio,
					videoKey:      video,
					otherVideoKey: otherVideo,
				},
			},
		},
	}

	if err := router.requestViewerRenditionRecovery("subscriber-1", []sfuTrackKey{
		audioKey, videoKey, otherVideoKey,
	}); err != nil {
		t.Fatalf("requestViewerRenditionRecovery: %v", err)
	}
	if video.keyframeNeededAt.Load() == 0 || otherVideo.keyframeNeededAt.Load() == 0 {
		t.Fatal("rendition recovery did not mark every selected H.264 video track")
	}
	if audio.keyframeNeededAt.Load() != 0 {
		t.Fatal("rendition recovery marked an audio track for keyframe recovery")
	}
	if err := router.requestViewerRenditionRecovery("subscriber-1", []sfuTrackKey{
		videoKey, {PublisherID: "host-3", TrackID: "video"},
	}); err == nil {
		t.Fatal("missing selected subscription was accepted")
	}
}

func TestServeHandleViewerLeaveRemovesOwnedViewer(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	token, err := mintBrowserSFUToken(verifier, "viewer-1", sfuTokenRoleSubscribe, time.Hour)
	if err != nil {
		t.Fatalf("mint viewer token: %v", err)
	}
	otherToken, err := mintBrowserSFUToken(verifier, "viewer-2", sfuTokenRoleSubscribe, time.Hour)
	if err != nil {
		t.Fatalf("mint other viewer token: %v", err)
	}
	api := webrtc.NewAPI()
	router, err := newSFURouter(api)
	if err != nil {
		t.Fatalf("newSFURouter: %v", err)
	}
	t.Cleanup(func() { _ = router.close() })
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	const subscriberID = "viewer-1-streamer-1"
	if err := router.registerViewer(subscriberID, peer); err != nil {
		t.Fatalf("registerViewer: %v", err)
	}
	server := &m7hRemoteSFUServer{
		router: router,
		auth:   verifier,
		viewers: map[string]viewerEndpoint{
			subscriberID: {id: subscriberID, viewerID: "viewer-1"},
		},
	}
	handler := serveHandleViewerLeave(server)
	post := func(request serveViewerLeaveRequest) *httptest.ResponseRecorder {
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatalf("marshal leave request: %v", err)
		}
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/viewer/leave", strings.NewReader(string(body)))
		handler.ServeHTTP(recorder, req)
		return recorder
	}

	wrongOwner := post(serveViewerLeaveRequest{
		ViewerID:     "viewer-2",
		SubscriberID: subscriberID,
		Token:        otherToken,
	})
	if wrongOwner.Code != http.StatusForbidden {
		t.Fatalf("wrong owner leave status = %d, want %d: %s", wrongOwner.Code, http.StatusForbidden, wrongOwner.Body.String())
	}
	if _, exists := server.viewers[subscriberID]; !exists {
		t.Fatal("wrong owner removed the viewer endpoint")
	}

	response := post(serveViewerLeaveRequest{
		ViewerID:     "viewer-1",
		SubscriberID: subscriberID,
		Token:        token,
	})
	if response.Code != http.StatusOK {
		t.Fatalf("leave status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if _, exists := server.viewers[subscriberID]; exists {
		t.Fatal("viewer endpoint remains after leave")
	}
	router.mu.RLock()
	_, exists := router.viewers[subscriberID]
	router.mu.RUnlock()
	if exists {
		t.Fatal("router viewer remains after leave")
	}
}

func waitForServeLifecycleCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for browser media endpoint cleanup")
}

func TestServePeerLifecycleConnectTimeoutCleansUnestablishedPeer(t *testing.T) {
	api := webrtc.NewAPI()
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create peer: %v", err)
	}
	t.Cleanup(func() { _ = peer.Close() })

	cleanupCalls := make(chan struct{}, 2)
	watchServePeerLifecycleWithTimeout(peer, 25*time.Millisecond, 25*time.Millisecond, func() {
		cleanupCalls <- struct{}{}
	})

	select {
	case <-cleanupCalls:
	case <-time.After(time.Second):
		t.Fatal("unestablished peer was not cleaned after its connection deadline")
	}

	_ = peer.Close()
	select {
	case <-cleanupCalls:
		t.Fatal("peer lifecycle invoked cleanup more than once")
	case <-time.After(40 * time.Millisecond):
	}
}

func TestServePublisherConnectTimeoutReleasesPublisherAndRoomPresence(t *testing.T) {
	api := webrtc.NewAPI()
	router, err := newSFURouter(api)
	if err != nil {
		t.Fatalf("create router: %v", err)
	}
	t.Cleanup(func() { _ = router.close() })

	peer, err := router.registerPublisher(api, "publisher-timeout")
	if err != nil {
		t.Fatalf("register publisher peer: %v", err)
	}
	admission := &sfuProcessAdmission{maxPublishers: 1}
	if !admission.reservePublisher() {
		t.Fatal("could not reserve publisher admission")
	}
	server := &m7hRemoteSFUServer{
		router:    router,
		admission: admission,
		publishers: map[string]m7hRemotePublisherState{
			"publisher-timeout": {peer: peer},
		},
		viewers: make(map[string]viewerEndpoint),
	}
	state := newServeState()
	state.openRoom("room-timeout")
	state.addMember(&serveMember{ID: "publisher-timeout", Room: "room-timeout"})

	watchServePeerLifecycleWithTimeout(peer, 25*time.Millisecond, 25*time.Millisecond, func() {
		cleanupServePublisherPeer(server, state, "room-timeout", "publisher-timeout", peer)
	})
	waitForServeLifecycleCondition(t, func() bool {
		server.mu.RLock()
		_, registered := server.publishers["publisher-timeout"]
		server.mu.RUnlock()
		router.mu.RLock()
		_, routed := router.publishers["publisher-timeout"]
		router.mu.RUnlock()
		publishers, _ := admission.counts()
		return !registered && !routed && publishers == 0 && len(state.listMembers("room-timeout")) == 0
	})

	if !admission.reservePublisher() {
		t.Fatal("publisher admission slot was not released after connection timeout")
	}
	defer admission.releasePublisher()
	if _, err := router.registerPublisher(api, "publisher-timeout"); err != nil {
		t.Fatalf("same publisher ID could not register after timeout cleanup: %v", err)
	}
}

func TestServePublisherPeerCloseReleasesPublisherAndRoomPresence(t *testing.T) {
	api := webrtc.NewAPI()
	router, err := newSFURouter(api)
	if err != nil {
		t.Fatalf("create router: %v", err)
	}
	t.Cleanup(func() { _ = router.close() })

	peer, err := router.registerPublisher(api, "publisher-1")
	if err != nil {
		t.Fatalf("register publisher peer: %v", err)
	}
	admission := &sfuProcessAdmission{maxPublishers: 1}
	if !admission.reservePublisher() {
		t.Fatal("could not reserve publisher admission")
	}
	server := &m7hRemoteSFUServer{
		router:    router,
		admission: admission,
		publishers: map[string]m7hRemotePublisherState{
			"publisher-1": {peer: peer},
		},
		viewers: make(map[string]viewerEndpoint),
	}
	state := newServeState()
	state.openRoom("room-1")
	state.addMember(&serveMember{ID: "publisher-1", Room: "room-1"})

	watchServePeerLifecycle(peer, func() {
		cleanupServePublisherPeer(server, state, "room-1", "publisher-1", peer)
	})
	if err := peer.Close(); err != nil {
		t.Fatalf("close publisher peer: %v", err)
	}

	waitForServeLifecycleCondition(t, func() bool {
		server.mu.RLock()
		_, registered := server.publishers["publisher-1"]
		server.mu.RUnlock()
		router.mu.RLock()
		_, routed := router.publishers["publisher-1"]
		router.mu.RUnlock()
		publishers, _ := admission.counts()
		return !registered && !routed && publishers == 0 && len(state.listMembers("room-1")) == 0
	})
}

func TestServeViewerPeerCloseReleasesSubscriptionAndAdmission(t *testing.T) {
	api := webrtc.NewAPI()
	router, err := newSFURouter(api)
	if err != nil {
		t.Fatalf("create router: %v", err)
	}
	t.Cleanup(func() { _ = router.close() })

	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create viewer peer: %v", err)
	}
	if err := router.registerViewer("viewer-1:publisher-1", peer); err != nil {
		t.Fatalf("register viewer peer: %v", err)
	}
	admission := &sfuProcessAdmission{maxSubscribers: 1}
	if !admission.reserveSubscriber() {
		t.Fatal("could not reserve subscriber admission")
	}
	server := &m7hRemoteSFUServer{
		router:     router,
		admission:  admission,
		publishers: make(map[string]m7hRemotePublisherState),
		viewers: map[string]viewerEndpoint{
			"viewer-1:publisher-1": {
				id: "viewer-1:publisher-1", viewerID: "viewer-1",
			},
		},
	}

	watchServePeerLifecycle(peer, func() {
		cleanupServeViewerPeer(server, "viewer-1:publisher-1", peer)
	})
	if err := peer.Close(); err != nil {
		t.Fatalf("close viewer peer: %v", err)
	}

	waitForServeLifecycleCondition(t, func() bool {
		server.mu.RLock()
		_, registered := server.viewers["viewer-1:publisher-1"]
		server.mu.RUnlock()
		router.mu.RLock()
		_, routed := router.viewers["viewer-1:publisher-1"]
		router.mu.RUnlock()
		_, subscribers := admission.counts()
		return !registered && !routed && subscribers == 0
	})
}

type serveIsolationRTPFeeder struct {
	stop     chan struct{}
	done     chan struct{}
	errors   chan error
	stopOnce sync.Once
}

func startServeIsolationRTPFeeder(track *webrtc.TrackLocalStaticRTP, marker byte) *serveIsolationRTPFeeder {
	feeder := &serveIsolationRTPFeeder{
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		errors: make(chan error, 1),
	}
	go func() {
		defer close(feeder.done)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		var sequence uint16 = 100
		var timestamp uint32 = 9000
		write := func() bool {
			err := track.WriteRTP(&rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    96,
					SequenceNumber: sequence,
					Timestamp:      timestamp,
					Marker:         true,
				},
				Payload: []byte{0x65, marker, byte(sequence >> 8), byte(sequence)},
			})
			if err != nil {
				select {
				case feeder.errors <- err:
				default:
				}
				return false
			}
			sequence++
			timestamp += 3000
			return true
		}
		if !write() {
			return
		}
		for {
			select {
			case <-feeder.stop:
				return
			case <-ticker.C:
				if !write() {
					return
				}
			}
		}
	}()
	return feeder
}

func (feeder *serveIsolationRTPFeeder) stopAndWait(t *testing.T) {
	t.Helper()
	feeder.stopOnce.Do(func() { close(feeder.stop) })
	<-feeder.done
	select {
	case err := <-feeder.errors:
		t.Fatalf("write isolation RTP: %v", err)
	default:
	}
}

type serveIsolationFeedbackWatch struct {
	packets chan rtcp.Packet
	stop    chan struct{}
	done    chan struct{}
}

func watchServePublisherFeedback(sender *webrtc.RTPSender) *serveIsolationFeedbackWatch {
	watch := &serveIsolationFeedbackWatch{
		packets: make(chan rtcp.Packet, 128),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go func() {
		defer close(watch.done)
		for {
			packets, _, err := sender.ReadRTCP()
			if err != nil {
				return
			}
			for _, packet := range packets {
				select {
				case watch.packets <- packet:
				case <-watch.stop:
					return
				}
			}
		}
	}()
	return watch
}

func assertServeRoomMedia(
	t *testing.T,
	packets <-chan productionRTPPacket,
	wantMarker byte,
	minPackets int,
) productionRTPPacket {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	var latest productionRTPPacket
	seen := 0
	for seen < minPackets {
		select {
		case packet := <-packets:
			if len(packet.payload) < 2 {
				t.Fatalf("received short RTP payload: %v", packet.payload)
			}
			if packet.payload[1] != wantMarker {
				t.Fatalf("viewer received media marker %#x, want only %#x", packet.payload[1], wantMarker)
			}
			latest = packet
			seen++
		case <-deadline.C:
			t.Fatalf("received %d room-local packets, want %d", seen, minPackets)
		}
	}
	quietWindow := time.NewTimer(200 * time.Millisecond)
	defer quietWindow.Stop()
	for {
		select {
		case packet := <-packets:
			if len(packet.payload) < 2 || packet.payload[1] != wantMarker {
				t.Fatalf("viewer received cross-room media payload: %v", packet.payload)
			}
			latest = packet
		case <-quietWindow.C:
			return latest
		}
	}
}

func assertServeUpstreamNACK(
	t *testing.T,
	watch *serveIsolationFeedbackWatch,
	publisherSSRC uint32,
	nackSequence uint16,
	feedbackSnapshot func() sfuFeedbackCounts,
) {
	t.Helper()
	gotNACK := false
	var observed []string
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !gotNACK {
		select {
		case packet := <-watch.packets:
			observed = append(observed, fmt.Sprintf("%T %+v", packet, packet))
			switch feedback := packet.(type) {
			case *rtcp.TransportLayerNack:
				if feedback.MediaSSRC == publisherSSRC {
					for _, sequence := range nackPairSequences(feedback.Nacks) {
						if sequence == nackSequence {
							gotNACK = true
						}
					}
				}
			}
		case <-deadline.C:
			feedback := feedbackSnapshot()
			t.Fatalf("publisher NACK missing: NACK=%t SSRC=%d NACK-sequence=%d observed=%v subscription=%+v",
				gotNACK, publisherSSRC, nackSequence, observed, feedback)
		}
	}
}

func serveRoomSubscriptionFeedback(
	t *testing.T,
	server *m7hRemoteSFUServer,
	room, subscriberID string,
) sfuFeedbackCounts {
	t.Helper()
	runtime, release, err := server.acquireRoom(room)
	if err != nil {
		t.Fatalf("acquire %s runtime for feedback snapshot: %v", room, err)
	}
	defer release()
	return runtime.router.subscriptionFeedback(subscriberID, sfuTrackKey{
		PublisherID: "same-publisher",
		TrackID:     "video-0",
	})
}

func assertNoServeUpstreamFeedback(t *testing.T, watch *serveIsolationFeedbackWatch, window time.Duration) {
	t.Helper()
	timer := time.NewTimer(window)
	defer timer.Stop()
	for {
		select {
		case packet := <-watch.packets:
			switch packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest, *rtcp.TransportLayerNack:
				t.Fatalf("publisher received unexpected upstream feedback: %T", packet)
			}
		case <-timer.C:
			return
		}
	}
}

func sendServeViewerKeyframeFeedback(viewer *productionPionClient, received productionRTPPacket) error {
	if received.ssrc == 0 {
		return fmt.Errorf("viewer has no received RTP SSRC")
	}
	controlPackets := []rtcp.Packet{
		&rtcp.PictureLossIndication{
			SenderSSRC: received.ssrc + 1,
			MediaSSRC:  received.ssrc,
		},
		&rtcp.FullIntraRequest{
			SenderSSRC: received.ssrc + 1,
			FIR: []rtcp.FIREntry{{
				SSRC:           received.ssrc,
				SequenceNumber: 1,
			}},
		},
	}
	return viewer.peer.WriteRTCP(controlPackets)
}

func sendServeViewerNACK(viewer *productionPionClient, received productionRTPPacket) (uint16, error) {
	if received.ssrc == 0 {
		return 0, fmt.Errorf("viewer has no received RTP SSRC")
	}
	missing := received.sequence + 1000
	err := writeViewerNACK(viewer.peer, streamSnapshot{
		SSRC:               received.ssrc,
		LastSequenceNumber: received.sequence,
		PacketsReceived:    1,
	}, []uint16{missing})
	return missing, err
}

func browserServeFeedbackTestRequest(
	t *testing.T,
	ctx context.Context,
	client *http.Client,
	method, target, adminKey string,
) int {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		t.Fatalf("create %s request: %v", method, err)
	}
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func assertServePublisherReceivesKeyframeFeedback(
	t *testing.T,
	watch *serveIsolationFeedbackWatch,
	publisherSSRC uint32,
	feedbackSnapshot func() sfuFeedbackCounts,
	negotiatedFeedback []string,
	publisherPeerID string,
	outboundWrites *browserServeRTCPRecorder,
) {
	t.Helper()
	gotPLI, gotFIR := false, false
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for !gotPLI || !gotFIR {
		select {
		case packet := <-watch.packets:
			switch feedback := packet.(type) {
			case *rtcp.PictureLossIndication:
				gotPLI = gotPLI || feedback.MediaSSRC == publisherSSRC
			case *rtcp.FullIntraRequest:
				for _, entry := range feedback.FIR {
					gotFIR = gotFIR || entry.SSRC == publisherSSRC
				}
			}
		case <-deadline.C:
			t.Fatalf("publisher did not receive PLI/FIR: PLI=%t FIR=%t SSRC=%d peer=%s subscription=%+v negotiated SDP=%v outbound RTCP writes=%+v",
				gotPLI, gotFIR, publisherSSRC, publisherPeerID, feedbackSnapshot(), negotiatedFeedback, outboundWrites.snapshot())
		}
	}

	var matchingWrites []browserServeRTCPWrite
	for _, write := range outboundWrites.snapshot() {
		if write.peerID != publisherPeerID {
			continue
		}
		for _, packet := range write.packets {
			matches := packet.typeName == "PLI" && packet.mediaSSRC == publisherSSRC
			if packet.typeName == "FIR" {
				for _, ssrc := range packet.firSSRCs {
					matches = matches || ssrc == publisherSSRC
				}
			}
			if matches {
				matchingWrites = append(matchingWrites, write)
				break
			}
		}
	}
	if len(matchingWrites) == 0 {
		t.Fatalf("publisher observed PLI/FIR but the expected server peer write was not recorded: peer=%s SSRC=%d writes=%+v",
			publisherPeerID, publisherSSRC, outboundWrites.snapshot())
	}
	for _, write := range matchingWrites {
		if write.bytes <= 0 || write.err != "" {
			t.Fatalf("publisher RTCP writer boundary returned bytes=%d error=%q: %+v", write.bytes, write.err, write)
		}
	}
	t.Logf("publisher RTCP received PLI/FIR: peer=%s SSRC=%d negotiated=%v writer results=%+v",
		publisherPeerID, publisherSSRC, negotiatedFeedback, matchingWrites)
}

func TestBrowserServeCrossRoomRTPAndRTCPFeedbackIsolation(t *testing.T) {
	const adminKey = "hami-cross-room-feedback-admin-key-32-bytes"
	const publisherID = "same-publisher"
	const viewerID = "same-viewer"
	const subscriberID = "same-subscriber"
	const markerRoomA = 0xa1
	const markerRoomB = 0xb2

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	rtcpRecorder := &browserServeRTCPRecorder{}
	api := newBrowserServeRTCPRecordingAPI(t, rtcpRecorder)
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	roomA := verifier.room
	roomB := "cross-feedback-room-b"
	state := newServeState()
	state.openRoom(roomA)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom
	mux := newBrowserServeMux(server, state, verifier, false)
	httpServer := httptest.NewServer(corsMiddleware(mux))
	t.Cleanup(httpServer.Close)
	client := &http.Client{Timeout: 5 * time.Second}
	if err := createProductionRoom(ctx, client, httpServer.URL, adminKey, roomB); err != nil {
		t.Fatalf("create room B through admin route: %v", err)
	}

	publishTokenA, err := mintBrowserSFUTokenForRoom(verifier, roomA, publisherID, sfuTokenRolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	publishTokenB, err := mintBrowserSFUTokenForRoom(verifier, roomB, publisherID, sfuTokenRolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewTokenA, err := mintBrowserSFUTokenForRoom(verifier, roomA, viewerID, sfuTokenRoleSubscribe, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewTokenB, err := mintBrowserSFUTokenForRoom(verifier, roomB, viewerID, sfuTokenRoleSubscribe, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	var publishers []*productionPionClient
	var viewers []*productionPionClient
	var feeders []*serveIsolationRTPFeeder
	var feedbackWatches []*serveIsolationFeedbackWatch
	t.Cleanup(func() {
		for _, feeder := range feeders {
			feeder.stopAndWait(t)
		}
		for _, watch := range feedbackWatches {
			close(watch.stop)
		}
		for _, endpoint := range append(publishers, viewers...) {
			endpoint.close()
		}
		for _, endpoint := range viewers {
			if endpoint.readerDone == nil {
				continue
			}
			select {
			case <-endpoint.readerDone:
			case <-time.After(2 * time.Second):
				t.Errorf("viewer RTP reader did not stop")
			}
		}
		for _, watch := range feedbackWatches {
			select {
			case <-watch.done:
			case <-time.After(2 * time.Second):
				t.Errorf("publisher RTCP reader did not stop")
			}
		}
	})

	publisherA, trackA, err := startProductionPublisher(ctx, client, httpServer.URL, "", "", roomA, publisherID, publishTokenA)
	if err != nil {
		t.Fatalf("publish in room A through /publisher: %v", err)
	}
	publishers = append(publishers, publisherA)
	feedbackA := watchServePublisherFeedback(publisherA.rtcpSender)
	feedbackWatches = append(feedbackWatches, feedbackA)
	negotiatedFeedbackA := browserServeNegotiatedRTCPFeedback(publisherA.peer)
	for _, required := range []string{"nack pli", "ccm fir"} {
		if !browserServeHasNegotiatedRTCPFeedback(negotiatedFeedbackA, required) {
			t.Fatalf("room A publisher did not negotiate %q feedback: %v", required, negotiatedFeedbackA)
		}
	}

	publisherB, trackB, err := startProductionPublisher(ctx, client, httpServer.URL, "", "", roomB, publisherID, publishTokenB)
	if err != nil {
		t.Fatalf("publish in room B through /publisher: %v", err)
	}
	publishers = append(publishers, publisherB)
	feedbackB := watchServePublisherFeedback(publisherB.rtcpSender)
	feedbackWatches = append(feedbackWatches, feedbackB)
	negotiatedFeedbackB := browserServeNegotiatedRTCPFeedback(publisherB.peer)
	for _, required := range []string{"nack pli", "ccm fir"} {
		if !browserServeHasNegotiatedRTCPFeedback(negotiatedFeedbackB, required) {
			t.Fatalf("room B publisher did not negotiate %q feedback: %v", required, negotiatedFeedbackB)
		}
	}

	packetsA := make(chan productionRTPPacket, 4096)
	feeders = append(feeders, startServeIsolationRTPFeeder(trackA, markerRoomA))
	viewerA, err := startProductionViewerObserving(ctx, client, httpServer.URL, roomA, viewerID, subscriberID, publisherID, viewTokenA,
		func(packet productionRTPPacket) { packetsA <- packet })
	if err != nil {
		t.Fatalf("subscribe in room A through /viewer: %v", err)
	}
	viewers = append(viewers, viewerA)
	packetsB := make(chan productionRTPPacket, 4096)
	feeders = append(feeders, startServeIsolationRTPFeeder(trackB, markerRoomB))
	viewerB, err := startProductionViewerObserving(ctx, client, httpServer.URL, roomB, viewerID, subscriberID, publisherID, viewTokenB,
		func(packet productionRTPPacket) { packetsB <- packet })
	if err != nil {
		t.Fatalf("subscribe in room B through /viewer: %v", err)
	}
	viewers = append(viewers, viewerB)

	receivedA := assertServeRoomMedia(t, packetsA, markerRoomA, 10)
	receivedB := assertServeRoomMedia(t, packetsB, markerRoomB, 10)
	if receivedA.ssrc == receivedB.ssrc {
		t.Fatalf("independent room viewers unexpectedly share RTP SSRC %d", receivedA.ssrc)
	}
	feeders[0].stopAndWait(t)
	assertNoServeUpstreamFeedback(t, feedbackA, 150*time.Millisecond)
	assertNoServeUpstreamFeedback(t, feedbackB, 150*time.Millisecond)

	sourcePublisher := func(room string) browserServePublisherIdentity {
		t.Helper()
		runtime, release, err := server.acquireRoom(room)
		if err != nil {
			t.Fatalf("acquire %s runtime: %v", room, err)
		}
		defer release()
		runtime.router.mu.RLock()
		source := runtime.router.tracks[sfuTrackKey{PublisherID: publisherID, TrackID: "video-0"}]
		viewer := runtime.router.viewers[subscriberID]
		var subscription *sfuSubscription
		if viewer != nil {
			subscription = viewer.subscriptions[sfuTrackKey{PublisherID: publisherID, TrackID: "video-0"}]
		}
		runtime.router.mu.RUnlock()
		if source == nil || source.remote == nil {
			t.Fatalf("%s source track is not registered", room)
		}
		if got := source.packetHorizon(); got != sfuPacketHistoryWindow {
			t.Fatalf("%s registered track history = %s, want %s", room, got, sfuPacketHistoryWindow)
		}
		runtime.mu.RLock()
		registeredPublisher := runtime.publishers[publisherID].peer
		runtime.mu.RUnlock()
		if source.publisherPeer != registeredPublisher {
			t.Fatalf("%s source points at the wrong publisher PeerConnection", room)
		}
		if subscription == nil || subscription.currentSource() != source {
			t.Fatalf("%s subscription points at the wrong source track", room)
		}
		return browserServePublisherIdentity{
			peerID: registeredPublisher.ID(),
			ssrc:   uint32(source.remote.SSRC()),
		}
	}
	publisherAIdentity := sourcePublisher(roomA)
	publisherBIdentity := sourcePublisher(roomB)
	t.Logf("room A server publisher peer=%s source SSRC=%d; room B server publisher peer=%s source SSRC=%d",
		publisherAIdentity.peerID, publisherAIdentity.ssrc, publisherBIdentity.peerID, publisherBIdentity.ssrc)
	if err := sendServeViewerKeyframeFeedback(viewerA, receivedA); err != nil {
		t.Fatalf("send room A PLI/FIR: %v", err)
	}
	assertServePublisherReceivesKeyframeFeedback(t, feedbackA, publisherAIdentity.ssrc, func() sfuFeedbackCounts {
		return serveRoomSubscriptionFeedback(t, server, roomA, subscriberID)
	}, negotiatedFeedbackA, publisherAIdentity.peerID, rtcpRecorder)
	assertNoServeUpstreamFeedback(t, feedbackB, 200*time.Millisecond)
	nackA, err := sendServeViewerNACK(viewerA, receivedA)
	if err != nil {
		t.Fatalf("send room A NACK: %v", err)
	}
	assertServeUpstreamNACK(t, feedbackA, publisherAIdentity.ssrc, nackA, func() sfuFeedbackCounts {
		return serveRoomSubscriptionFeedback(t, server, roomA, subscriberID)
	})
	assertNoServeUpstreamFeedback(t, feedbackB, 200*time.Millisecond)

	if err := sendServeViewerKeyframeFeedback(viewerB, receivedB); err != nil {
		t.Fatalf("send room B PLI/FIR: %v", err)
	}
	assertServePublisherReceivesKeyframeFeedback(t, feedbackB, publisherBIdentity.ssrc, func() sfuFeedbackCounts {
		return serveRoomSubscriptionFeedback(t, server, roomB, subscriberID)
	}, negotiatedFeedbackB, publisherBIdentity.peerID, rtcpRecorder)
	assertNoServeUpstreamFeedback(t, feedbackA, 200*time.Millisecond)
	nackB, err := sendServeViewerNACK(viewerB, receivedB)
	if err != nil {
		t.Fatalf("send room B NACK: %v", err)
	}
	assertServeUpstreamNACK(t, feedbackB, publisherBIdentity.ssrc, nackB, func() sfuFeedbackCounts {
		return serveRoomSubscriptionFeedback(t, server, roomB, subscriberID)
	})
	assertNoServeUpstreamFeedback(t, feedbackA, 200*time.Millisecond)

	status, body, err := productionPostJSON(client, httpServer.URL+"/publisher/leave", "", map[string]string{
		"room_id": roomA, "publisher_id": publisherID, "token": publishTokenA,
	})
	if err != nil || status != http.StatusOK {
		t.Fatalf("leave room A publisher: status=%d err=%v body=%s", status, err, body)
	}
	status, body, err = productionPostJSON(client, httpServer.URL+"/viewer/leave", "", map[string]string{
		"room_id": roomA, "viewer_id": viewerID, "subscriber_id": subscriberID, "token": viewTokenA,
	})
	if err != nil || status != http.StatusOK {
		t.Fatalf("leave room A viewer: status=%d err=%v body=%s", status, err, body)
	}
	publisherA.close()
	viewerA.close()
	select {
	case <-viewerA.readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("room A viewer RTP reader did not stop after leave")
	}
	select {
	case <-feedbackA.done:
	case <-time.After(2 * time.Second):
		t.Fatal("room A publisher RTCP reader did not stop after leave")
	}
	if status := browserServeFeedbackTestRequest(t, ctx, client, http.MethodDelete, httpServer.URL+"/admin/rooms/"+roomA, adminKey); status != http.StatusOK {
		t.Fatalf("delete room A: status=%d, want %d", status, http.StatusOK)
	}

	runtimeB, releaseB, err := server.acquireRoom(roomB)
	if err != nil {
		t.Fatalf("room B unavailable after room A deletion: %v", err)
	}
	tracks, activeViewers, subscriptions, authorizations := runtimeB.router.counts()
	releaseB()
	if tracks != 1 || activeViewers != 1 || subscriptions != 1 || authorizations != 1 {
		t.Fatalf("room B state changed after room A leave/delete: tracks=%d viewers=%d subscriptions=%d authorizations=%d",
			tracks, activeViewers, subscriptions, authorizations)
	}
	baselineB := receivedB
	for {
		select {
		case packet := <-packetsB:
			if len(packet.payload) < 2 || packet.payload[1] != markerRoomB {
				t.Fatalf("room B viewer received cross-room payload after room A deletion: %v", packet.payload)
			}
			baselineB = packet
		default:
			goto drainedRoomB
		}
	}
drainedRoomB:
	nextB := assertServeRoomMediaAfter(t, packetsB, markerRoomB, baselineB.sequence)
	// This subscription forwards one PLI/FIR of each type; prove post-delete feedback with a fresh NACK instead.
	nackAfterDelete, err := sendServeViewerNACK(viewerB, nextB)
	if err != nil {
		t.Fatalf("send room B NACK after room A deletion: %v", err)
	}
	assertServeUpstreamNACK(t, feedbackB, publisherBIdentity.ssrc, nackAfterDelete, func() sfuFeedbackCounts {
		return serveRoomSubscriptionFeedback(t, server, roomB, subscriberID)
	})
}

func assertServeRoomMediaAfter(
	t *testing.T,
	packets <-chan productionRTPPacket,
	wantMarker byte,
	sequence uint16,
) productionRTPPacket {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case packet := <-packets:
			if len(packet.payload) < 2 || packet.payload[1] != wantMarker {
				t.Fatalf("received cross-room RTP payload: %v", packet.payload)
			}
			if int16(packet.sequence-sequence) > 0 {
				return packet
			}
		case <-deadline.C:
			t.Fatalf("room B did not deliver media after room A deletion")
		}
	}
}

func TestBrowserServePublisherScopedAudienceBlocksUnauthorizedSubscription(t *testing.T) {
	const adminKey = "hami-publisher-scope-test-admin-key-32-bytes"
	const publisherA = "publisher-a"
	const publisherB = "publisher-b"
	const viewerID = "viewer-scoped"
	const markerA = 0xa1

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	server, verifier, _ := newBrowserServeTestServer(t, adminKey)
	state := newServeState()
	state.openRoom(verifier.room)
	mux := newBrowserServeMux(server, state, verifier, false)
	httpServer := httptest.NewServer(corsMiddleware(mux))
	t.Cleanup(httpServer.Close)
	client := &http.Client{Timeout: 5 * time.Second}

	publishTokenA, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, publisherA, sfuTokenRolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	publishTokenB, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, publisherB, sfuTokenRolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewToken, err := mintBrowserSFUTokenForRoomWithPublishers(verifier, verifier.room, viewerID, sfuTokenRoleSubscribe, time.Hour, []string{publisherA})
	if err != nil {
		t.Fatal(err)
	}

	publisherAEndpoint, trackA, err := startProductionPublisher(ctx, client, httpServer.URL, "", "", verifier.room, publisherA, publishTokenA)
	if err != nil {
		t.Fatalf("publish A: %v", err)
	}
	t.Cleanup(publisherAEndpoint.close)
	publisherBEndpoint, trackB, err := startProductionPublisher(ctx, client, httpServer.URL, "", "", verifier.room, publisherB, publishTokenB)
	if err != nil {
		t.Fatalf("publish B: %v", err)
	}
	t.Cleanup(publisherBEndpoint.close)
	feederA := startServeIsolationRTPFeeder(trackA, markerA)
	feederB := startServeIsolationRTPFeeder(trackB, 0xb2)
	t.Cleanup(func() { feederA.stopAndWait(t) })
	t.Cleanup(func() { feederB.stopAndWait(t) })

	packets := make(chan productionRTPPacket, 4096)
	viewer, err := startProductionViewerObserving(ctx, client, httpServer.URL, verifier.room, viewerID, "scoped-a", publisherA, viewToken,
		func(packet productionRTPPacket) { packets <- packet })
	if err != nil {
		t.Fatalf("authorized publisher A subscription failed: %v", err)
	}
	t.Cleanup(viewer.close)
	assertServeRoomMedia(t, packets, markerA, 8)

	if _, err := startProductionViewerObserving(ctx, client, httpServer.URL, verifier.room, viewerID, "scoped-b", publisherB, viewToken, nil); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("unauthorized publisher B subscription error = %v, want HTTP 403", err)
	}

	response, err := client.Get(httpServer.URL + "/rooms/" + verifier.room + "/members?token=" + url.QueryEscape(viewToken))
	if err != nil {
		t.Fatalf("read scoped members: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("scoped members status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	var members struct {
		Members []serveMember `json:"members"`
	}
	if err := json.NewDecoder(response.Body).Decode(&members); err != nil {
		t.Fatalf("decode scoped members: %v", err)
	}
	if len(members.Members) != 1 || members.Members[0].ID != publisherA {
		t.Fatalf("scoped members = %+v, want only %s", members.Members, publisherA)
	}

	runtime, release, err := server.acquireRoom(verifier.room)
	if err != nil {
		t.Fatalf("acquire test room: %v", err)
	}
	defer release()
	runtime.mu.RLock()
	_, unauthorizedEndpointExists := runtime.viewers["scoped-b"]
	runtime.mu.RUnlock()
	if unauthorizedEndpointExists {
		t.Fatal("unauthorized subscription allocated a viewer endpoint")
	}
}

func TestBrowserServeShutdownDrainsActiveRooms(t *testing.T) {
	const adminKey = "hami-active-room-shutdown-admin-key-32-bytes"

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	server, verifier, _ := newBrowserServeTestServerWithRoomLimit(t, adminKey, webrtc.NewAPI(), 4)
	roomA := verifier.room
	roomB := "active-shutdown-room-b"
	state := newServeState()
	state.openRoom(roomA)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom
	httpServer := httptest.NewServer(corsMiddleware(newBrowserServeMux(server, state, verifier, true)))
	t.Cleanup(httpServer.Close)
	client := &http.Client{Timeout: 10 * time.Second}
	if err := createProductionRoom(ctx, client, httpServer.URL, adminKey, roomB); err != nil {
		t.Fatalf("create second shutdown room: %v", err)
	}

	type roomSession struct {
		roomID         string
		publisherID    string
		viewerID       string
		subscriberID   string
		viewToken      string
		marker         byte
		publisher      *productionPionClient
		publisherTrack *webrtc.TrackLocalStaticRTP
		viewer         *productionPionClient
		packets        chan productionRTPPacket
		feeder         *serveIsolationRTPFeeder
		feedback       *serveIsolationFeedbackWatch
		runtime        *m7hRemoteSFUServer
		serverPub      *webrtc.PeerConnection
		serverViewer   *webrtc.PeerConnection
		track          *sfuPublishedTrack
		subscription   *sfuSubscription
		received       productionRTPPacket
		publisherSSRC  uint32
	}
	sessions := []roomSession{
		{roomID: roomA, publisherID: "shutdown-publisher-a", viewerID: "shutdown-viewer-a", subscriberID: "shutdown-subscriber-a", marker: 0xa1},
		{roomID: roomB, publisherID: "shutdown-publisher-b", viewerID: "shutdown-viewer-b", subscriberID: "shutdown-subscriber-b", marker: 0xb2},
	}
	var publishers, viewers []*productionPionClient
	t.Cleanup(func() {
		for i := range sessions {
			if sessions[i].feeder != nil {
				sessions[i].feeder.stopAndWait(t)
			}
			if sessions[i].feedback != nil {
				select {
				case <-sessions[i].feedback.done:
				default:
					close(sessions[i].feedback.stop)
				}
			}
		}
		for _, endpoint := range append(publishers, viewers...) {
			endpoint.close()
		}
		for _, endpoint := range viewers {
			if endpoint.readerDone == nil {
				continue
			}
			select {
			case <-endpoint.readerDone:
			case <-time.After(2 * time.Second):
				t.Errorf("viewer RTP reader did not stop")
			}
		}
		for i := range sessions {
			if sessions[i].feedback != nil {
				select {
				case <-sessions[i].feedback.done:
				case <-time.After(2 * time.Second):
					t.Errorf("publisher RTCP reader did not stop for room %s", sessions[i].roomID)
				}
			}
		}
		client.CloseIdleConnections()
	})

	for i := range sessions {
		session := &sessions[i]
		publishToken, err := mintProductionToken(
			ctx, client, httpServer.URL, httpServer.URL, session.roomID,
			sfuTokenRolePublish, session.publisherID, "",
		)
		if err != nil {
			t.Fatalf("mint publisher token for room %s through /browser-token: %v", session.roomID, err)
		}
		session.viewToken, err = mintProductionToken(
			ctx, client, httpServer.URL, httpServer.URL, session.roomID,
			sfuTokenRoleSubscribe, session.viewerID, "",
		)
		if err != nil {
			t.Fatalf("mint viewer token for room %s through /browser-token: %v", session.roomID, err)
		}
		session.publisher, session.publisherTrack, err = startProductionPublisher(
			ctx, client, httpServer.URL, "", "", session.roomID, session.publisherID, publishToken,
		)
		if err != nil {
			t.Fatalf("start publisher in room %s: %v", session.roomID, err)
		}
		publishers = append(publishers, session.publisher)
	}

	client.CloseIdleConnections()
	baselineGoroutines := runtime.NumGoroutine()

	for i := range sessions {
		session := &sessions[i]
		session.packets = make(chan productionRTPPacket, 4096)
		session.feeder = startServeIsolationRTPFeeder(session.publisherTrack, session.marker)
	}
	for i := range sessions {
		session := &sessions[i]
		var err error
		session.viewer, err = startProductionViewerObserving(
			ctx, client, httpServer.URL, session.roomID, session.viewerID,
			session.subscriberID, session.publisherID, session.viewToken,
			func(packet productionRTPPacket) { session.packets <- packet },
		)
		if err != nil {
			t.Fatalf("start viewer in room %s: %v", session.roomID, err)
		}
		viewers = append(viewers, session.viewer)
		session.received = assertServeRoomMedia(t, session.packets, session.marker, 10)
	}

	for i := range sessions {
		session := &sessions[i]
		runtime, release, err := server.acquireRoom(session.roomID)
		if err != nil {
			t.Fatalf("acquire room %s runtime before shutdown: %v", session.roomID, err)
		}
		session.runtime = runtime
		release()
		key := sfuTrackKey{PublisherID: session.publisherID, TrackID: "video-0"}
		if err := func() error {
			runtime.router.mu.RLock()
			defer runtime.router.mu.RUnlock()
			viewer := runtime.router.viewers[session.subscriberID]
			session.serverPub = runtime.router.publishers[session.publisherID]
			if viewer != nil {
				session.serverViewer = viewer.peer
				session.subscription = viewer.subscriptions[key]
			}
			session.track = runtime.router.tracks[key]
			if session.serverPub == nil || session.serverViewer == nil || session.subscription == nil ||
				session.track == nil || session.track.remote == nil {
				return fmt.Errorf("active publisher, viewer, subscription, or track is missing")
			}
			session.publisherSSRC = uint32(session.track.remote.SSRC())
			return nil
		}(); err != nil {
			t.Fatalf("capture room %s shutdown resources: %v", session.roomID, err)
		}

		session.feedback = watchServePublisherFeedback(session.publisher.rtcpSender)
		if err := sendServeViewerKeyframeFeedback(session.viewer, session.received); err != nil {
			t.Fatalf("send PLI/FIR from room %s viewer: %v", session.roomID, err)
		}
		gotPLI, gotFIR := false, false
		deadline := time.NewTimer(5 * time.Second)
		for !gotPLI || !gotFIR {
			select {
			case packet := <-session.feedback.packets:
				switch feedback := packet.(type) {
				case *rtcp.PictureLossIndication:
					gotPLI = gotPLI || feedback.MediaSSRC == session.publisherSSRC
				case *rtcp.FullIntraRequest:
					for _, entry := range feedback.FIR {
						gotFIR = gotFIR || entry.SSRC == session.publisherSSRC
					}
				}
			case <-deadline.C:
				deadline.Stop()
				t.Fatalf("publisher in room %s did not receive PLI/FIR before shutdown: PLI=%t FIR=%t",
					session.roomID, gotPLI, gotFIR)
			}
		}
		deadline.Stop()
		nackSequence, err := sendServeViewerNACK(session.viewer, session.received)
		if err != nil {
			t.Fatalf("send NACK from room %s viewer: %v", session.roomID, err)
		}
		assertServeUpstreamNACK(t, session.feedback, session.publisherSSRC, nackSequence, func() sfuFeedbackCounts {
			return runtime.router.subscriptionFeedback(session.subscriberID, key)
		})
	}

	if gotPub, gotSub := server.admission.counts(); gotPub != 2 || gotSub != 2 {
		t.Fatalf("active process admission before shutdown = publishers:%d subscribers:%d, want 2 each", gotPub, gotSub)
	}
	for i := range sessions {
		session := &sessions[i]
		tracks, viewers, subscriptions, authorizations := session.runtime.router.counts()
		if tracks != 1 || viewers != 1 || subscriptions != 1 || authorizations != 1 {
			t.Fatalf("room %s was not active before shutdown: tracks=%d viewers=%d subscriptions=%d authorizations=%d",
				session.roomID, tracks, viewers, subscriptions, authorizations)
		}
	}

	for i := range sessions {
		sessions[i].feeder.stopAndWait(t)
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := httpServer.Config.Shutdown(shutdownCtx); err != nil {
		shutdownCancel()
		t.Fatalf("shutdown browser-serving HTTP server: %v", err)
	}
	shutdownCancel()
	if err := server.closeRooms(); err != nil {
		t.Fatalf("close all browser-serving rooms: %v", err)
	}
	httpServer.Close()

	if got := server.rooms.listRooms(); len(got) != 0 {
		t.Fatalf("room registry after shutdown = %v, want empty", got)
	}
	if gotPub, gotSub := server.admission.counts(); gotPub != 0 || gotSub != 0 {
		t.Fatalf("process admission after shutdown = publishers:%d subscribers:%d, want 0 each", gotPub, gotSub)
	}
	for i := range sessions {
		session := &sessions[i]
		if session.serverPub.ConnectionState() != webrtc.PeerConnectionStateClosed {
			t.Errorf("room %s server publisher state after shutdown = %s, want closed",
				session.roomID, session.serverPub.ConnectionState())
		}
		if session.serverViewer.ConnectionState() != webrtc.PeerConnectionStateClosed {
			t.Errorf("room %s server viewer state after shutdown = %s, want closed",
				session.roomID, session.serverViewer.ConnectionState())
		}
		session.runtime.router.mu.RLock()
		routerClosed := session.runtime.router.closed
		session.runtime.router.mu.RUnlock()
		if !routerClosed {
			t.Errorf("room %s router was not closed", session.roomID)
		}
		if tracks, viewers, subscriptions, authorizations := session.runtime.router.counts(); tracks != 0 || viewers != 0 || subscriptions != 0 || authorizations != 0 {
			t.Errorf("room %s router resources after shutdown: tracks=%d viewers=%d subscriptions=%d authorizations=%d",
				session.roomID, tracks, viewers, subscriptions, authorizations)
		}
		session.runtime.mu.RLock()
		runtimePublishers, runtimeViewers := len(session.runtime.publishers), len(session.runtime.viewers)
		session.runtime.mu.RUnlock()
		if runtimePublishers != 0 || runtimeViewers != 0 {
			t.Errorf("room %s endpoint maps after shutdown: publishers=%d viewers=%d",
				session.roomID, runtimePublishers, runtimeViewers)
		}
		session.runtime.router.mu.RLock()
		routerPublishers, routerViewers, routerTracks := len(session.runtime.router.publishers), len(session.runtime.router.viewers), len(session.runtime.router.tracks)
		session.runtime.router.mu.RUnlock()
		if routerPublishers != 0 || routerViewers != 0 || routerTracks != 0 {
			t.Errorf("room %s router maps after shutdown: publishers=%d viewers=%d tracks=%d",
				session.roomID, routerPublishers, routerViewers, routerTracks)
		}
		if session.subscription.isActive() {
			t.Errorf("room %s subscription remains active after shutdown", session.roomID)
		}
		if len(session.subscription.rtpQueue) != 0 {
			t.Errorf("room %s RTP queue was not closed and drained", session.roomID)
		} else {
			select {
			case _, ok := <-session.subscription.rtpQueue:
				if ok {
					t.Errorf("room %s RTP queue still contained a packet after shutdown", session.roomID)
				}
			default:
				t.Errorf("room %s RTP queue remains open after shutdown", session.roomID)
			}
		}
		if len(session.subscription.nackQueue) != 0 {
			t.Errorf("room %s NACK queue was not closed and drained", session.roomID)
		} else {
			select {
			case _, ok := <-session.subscription.nackQueue:
				if ok {
					t.Errorf("room %s NACK queue still contained feedback after shutdown", session.roomID)
				}
			default:
				t.Errorf("room %s NACK queue remains open after shutdown", session.roomID)
			}
		}
		session.track.upstreamMu.RLock()
		upstreamClosed := session.track.upstreamClosed
		session.track.upstreamMu.RUnlock()
		if !upstreamClosed {
			t.Errorf("room %s upstream feedback queue remains open", session.roomID)
		}
		if len(session.track.upstreamQueue) != 0 {
			t.Errorf("room %s upstream feedback queue was not closed and drained", session.roomID)
		} else {
			select {
			case _, ok := <-session.track.upstreamQueue:
				if ok {
					t.Errorf("room %s upstream feedback queue still contained a packet after shutdown", session.roomID)
				}
			default:
				t.Errorf("room %s upstream feedback queue remains open after shutdown", session.roomID)
			}
		}
		state.mu.Lock()
		roomClosed := state.closedRooms[session.roomID]
		_, hasBroker := state.brokers[session.roomID]
		state.mu.Unlock()
		if !roomClosed || hasBroker {
			t.Errorf("room %s browser state after shutdown: closed=%t broker_present=%t", session.roomID, roomClosed, hasBroker)
		}
	}

	for _, endpoint := range append(publishers, viewers...) {
		peerClosed := make(chan struct{})
		var peerClosedOnce sync.Once
		endpoint.peer.OnConnectionStateChange(func(connectionState webrtc.PeerConnectionState) {
			if connectionState == webrtc.PeerConnectionStateClosed {
				peerClosedOnce.Do(func() { close(peerClosed) })
			}
		})
		endpoint.close()
		if endpoint.peer.ConnectionState() != webrtc.PeerConnectionStateClosed {
			select {
			case <-peerClosed:
			case <-time.After(2 * time.Second):
				t.Errorf("client peer state after shutdown = %s, want closed", endpoint.peer.ConnectionState())
			}
		}
	}
	for _, endpoint := range viewers {
		select {
		case <-endpoint.readerDone:
		case <-time.After(2 * time.Second):
			t.Errorf("viewer RTP reader did not stop after shutdown")
		}
	}
	for i := range sessions {
		select {
		case <-sessions[i].feedback.done:
		case <-time.After(2 * time.Second):
			t.Errorf("publisher RTCP reader did not stop after shutdown in room %s", sessions[i].roomID)
		}
	}
	client.CloseIdleConnections()
	goroutineCountSoon(t, baselineGoroutines, 10*time.Second)
	t.Logf("browser-serving shutdown drained %d active rooms; goroutines baseline=%d after=%d allowance=0",
		len(sessions), baselineGoroutines, runtime.NumGoroutine())
}

func TestBrowserServeConcurrentFiveRoomChurn(t *testing.T) {
	const (
		adminKey     = "hami-five-room-churn-admin-key-32-bytes"
		publisherID  = "same-five-room-publisher"
		viewerID     = "same-five-room-viewer"
		subscriberID = "same-five-room-subscriber"
	)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	server, verifier, _ := newBrowserServeTestServerWithRoomLimit(t, adminKey, webrtc.NewAPI(), 8)
	state := newServeState()
	state.openRoom(verifier.room)
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom
	mux := newBrowserServeMux(server, state, verifier, true)
	httpServer := httptest.NewServer(corsMiddleware(mux))
	t.Cleanup(httpServer.Close)
	client := &http.Client{Timeout: 10 * time.Second}

	roomIDs := make([]string, 5)
	for i := range roomIDs {
		roomIDs[i] = fmt.Sprintf("five-room-churn-%d", i)
	}

	type operation struct {
		name string
		run  func() error
	}
	runConcurrent := func(label string, operations []operation) {
		t.Helper()
		start := make(chan struct{})
		errs := make(chan error, len(operations))
		var workers sync.WaitGroup
		for _, op := range operations {
			op := op
			workers.Add(1)
			go func() {
				defer workers.Done()
				<-start
				if err := op.run(); err != nil {
					errs <- fmt.Errorf("%s: %w", op.name, err)
				}
			}()
		}
		close(start)
		workers.Wait()
		close(errs)
		var failures []string
		for err := range errs {
			failures = append(failures, err.Error())
		}
		if len(failures) != 0 {
			t.Fatalf("%s failed: %s", label, strings.Join(failures, "; "))
		}
	}

	createRooms := func() {
		operations := make([]operation, 0, len(roomIDs))
		for _, roomID := range roomIDs {
			roomID := roomID
			operations = append(operations, operation{
				name: "create " + roomID,
				run:  func() error { return createProductionRoom(ctx, client, httpServer.URL, adminKey, roomID) },
			})
		}
		runConcurrent("concurrent room creation", operations)
	}

	deleteRoom := func(roomID string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, httpServer.URL+"/admin/rooms/"+roomID, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	}

	verifyRoomList := func(want []string) {
		t.Helper()
		status, body, err := productionGet(client, httpServer.URL+"/admin/rooms", adminKey)
		if err != nil {
			t.Fatalf("list rooms through admin route: %v", err)
		}
		if status != http.StatusOK {
			t.Fatalf("list rooms through admin route: HTTP %d: %s", status, body)
		}
		var response struct {
			Rooms []string `json:"rooms"`
		}
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatalf("decode room list: %v", err)
		}
		want = append([]string(nil), want...)
		sort.Strings(want)
		if !reflect.DeepEqual(response.Rooms, want) {
			t.Fatalf("listed rooms=%v, want %v", response.Rooms, want)
		}
	}

	expectedRooms := func(includeChurnRooms bool) []string {
		rooms := []string{verifier.room}
		if includeChurnRooms {
			rooms = append(rooms, roomIDs...)
		}
		return rooms
	}

	type roomRun struct {
		publisher *productionPionClient
		track     *webrtc.TrackLocalStaticRTP
		viewer    *productionPionClient
		feeder    *serveIsolationRTPFeeder
		packets   chan productionRTPPacket
		marker    byte
	}
	var endpoints []*productionPionClient
	var feeders []*serveIsolationRTPFeeder
	t.Cleanup(func() {
		for _, feeder := range feeders {
			feeder.stopAndWait(t)
		}
		for _, endpoint := range endpoints {
			endpoint.close()
		}
		for _, endpoint := range endpoints {
			if endpoint.readerDone == nil {
				continue
			}
			select {
			case <-endpoint.readerDone:
			case <-time.After(2 * time.Second):
				t.Errorf("viewer RTP reader did not stop")
			}
		}
	})

	runMediaCycle := func(previous map[string]*m7hRemoteSFUServer) map[string]*m7hRemoteSFUServer {
		t.Helper()
		publishTokens := make(map[string]string, len(roomIDs))
		viewTokens := make(map[string]string, len(roomIDs))
		for _, roomID := range roomIDs {
			publishToken, err := mintProductionToken(ctx, client, httpServer.URL, httpServer.URL,
				roomID, sfuTokenRolePublish, publisherID, "")
			if err != nil {
				t.Fatalf("mint publisher token for %s through /browser-token: %v", roomID, err)
			}
			viewToken, err := mintProductionToken(ctx, client, httpServer.URL, httpServer.URL,
				roomID, sfuTokenRoleSubscribe, viewerID, "")
			if err != nil {
				t.Fatalf("mint viewer token for %s through /browser-token: %v", roomID, err)
			}
			publishTokens[roomID] = publishToken
			viewTokens[roomID] = viewToken
		}

		runs := make([]roomRun, len(roomIDs))
		publisherResults := make(chan struct {
			index int
			run   roomRun
			err   error
		}, len(roomIDs))
		publisherStart := make(chan struct{})
		for i, roomID := range roomIDs {
			go func(index int, roomID string) {
				<-publisherStart
				publisher, track, err := startProductionPublisher(
					ctx, client, httpServer.URL, "", "", roomID, publisherID, publishTokens[roomID],
				)
				publisherResults <- struct {
					index int
					run   roomRun
					err   error
				}{index: index, run: roomRun{publisher: publisher, track: track, marker: byte(0x41 + index)}, err: err}
			}(i, roomID)
		}
		close(publisherStart)
		var publisherFailures []string
		for range roomIDs {
			result := <-publisherResults
			if result.err != nil {
				publisherFailures = append(publisherFailures, fmt.Sprintf("%s publisher: %v", roomIDs[result.index], result.err))
				continue
			}
			runs[result.index] = result.run
			endpoints = append(endpoints, result.run.publisher)
		}
		if len(publisherFailures) != 0 {
			t.Fatalf("concurrent publisher joins failed: %s", strings.Join(publisherFailures, "; "))
		}

		for i := range runs {
			runs[i].feeder = startServeIsolationRTPFeeder(runs[i].track, runs[i].marker)
			runs[i].packets = make(chan productionRTPPacket, 4096)
			feeders = append(feeders, runs[i].feeder)
		}

		viewerResults := make(chan struct {
			index  int
			viewer *productionPionClient
			err    error
		}, len(roomIDs))
		viewerStart := make(chan struct{})
		for i, roomID := range roomIDs {
			go func(index int, roomID string) {
				<-viewerStart
				viewer, err := startProductionViewerObserving(
					ctx, client, httpServer.URL, roomID, viewerID, subscriberID, publisherID, viewTokens[roomID],
					func(packet productionRTPPacket) { runs[index].packets <- packet },
				)
				viewerResults <- struct {
					index  int
					viewer *productionPionClient
					err    error
				}{index: index, viewer: viewer, err: err}
			}(i, roomID)
		}
		close(viewerStart)
		var viewerFailures []string
		for range roomIDs {
			result := <-viewerResults
			if result.err != nil {
				viewerFailures = append(viewerFailures, fmt.Sprintf("%s viewer: %v", roomIDs[result.index], result.err))
				continue
			}
			runs[result.index].viewer = result.viewer
			endpoints = append(endpoints, result.viewer)
		}
		if len(viewerFailures) != 0 {
			t.Fatalf("concurrent viewer joins failed: %s", strings.Join(viewerFailures, "; "))
		}

		runtimes := make(map[string]*m7hRemoteSFUServer, len(roomIDs))
		seenRuntimes := make(map[*m7hRemoteSFUServer]string, len(roomIDs))
		for i, roomID := range roomIDs {
			runtime, release, err := server.acquireRoom(roomID)
			if err != nil {
				t.Fatalf("acquire active runtime for %s: %v", roomID, err)
			}
			tracks, viewers, subscriptions, authorizations := runtime.router.counts()
			if tracks != 1 || viewers != 1 || subscriptions != 1 || authorizations != 1 {
				release()
				t.Fatalf("%s active state: tracks=%d viewers=%d subscriptions=%d authorizations=%d",
					roomID, tracks, viewers, subscriptions, authorizations)
			}
			if otherRoom, exists := seenRuntimes[runtime]; exists {
				release()
				t.Fatalf("%s and %s share one room runtime", otherRoom, roomID)
			}
			if oldRuntime := previous[roomID]; oldRuntime != nil && oldRuntime == runtime {
				release()
				t.Fatalf("%s reused its deleted room runtime after recreation", roomID)
			}
			seenRuntimes[runtime] = roomID
			runtimes[roomID] = runtime
			release()

			received := assertServeRoomMedia(t, runs[i].packets, runs[i].marker, 10)
			t.Logf("%s delivered %d room-local RTP packets with marker %#x (SSRC %d)",
				roomID, 10, runs[i].marker, received.ssrc)
		}
		t.Logf("five rooms simultaneously active through /publisher and /viewer")

		for _, run := range runs {
			run.feeder.stopAndWait(t)
		}

		leaveOps := make([]operation, 0, len(roomIDs)*2)
		for _, roomID := range roomIDs {
			roomID := roomID
			leaveOps = append(leaveOps,
				operation{
					name: roomID + " publisher leave",
					run: func() error {
						status, body, err := productionPostJSON(client, httpServer.URL+"/publisher/leave", "", map[string]string{
							"room_id": roomID, "publisher_id": publisherID, "token": publishTokens[roomID],
						})
						if err != nil {
							return err
						}
						if status != http.StatusOK {
							return fmt.Errorf("HTTP %d: %s", status, body)
						}
						return nil
					},
				},
				operation{
					name: roomID + " viewer leave",
					run: func() error {
						status, body, err := productionPostJSON(client, httpServer.URL+"/viewer/leave", "", map[string]string{
							"room_id": roomID, "viewer_id": viewerID, "subscriber_id": subscriberID, "token": viewTokens[roomID],
						})
						if err != nil {
							return err
						}
						if status != http.StatusOK {
							return fmt.Errorf("HTTP %d: %s", status, body)
						}
						return nil
					},
				},
			)
		}
		runConcurrent("concurrent publisher/viewer leaves", leaveOps)
		for _, run := range runs {
			run.publisher.close()
			run.viewer.close()
		}
		for i, run := range runs {
			select {
			case <-run.viewer.readerDone:
			case <-time.After(2 * time.Second):
				t.Fatalf("%s viewer RTP reader did not stop after leave", roomIDs[i])
			}
		}

		publishers, subscribers := server.admission.counts()
		if publishers != 0 || subscribers != 0 {
			t.Fatalf("process admission not released after concurrent leaves: publishers=%d subscribers=%d", publishers, subscribers)
		}
		for _, roomID := range roomIDs {
			runtime, release, err := server.acquireRoom(roomID)
			if err != nil {
				t.Fatalf("acquire %s after leave: %v", roomID, err)
			}
			tracks, viewers, subscriptions, authorizations := runtime.router.counts()
			runtime.mu.RLock()
			publisherCount, viewerCount := len(runtime.publishers), len(runtime.viewers)
			runtime.mu.RUnlock()
			release()
			if tracks != 0 || viewers != 0 || subscriptions != 0 || authorizations != 0 ||
				publisherCount != 0 || viewerCount != 0 {
				t.Fatalf("%s not clean after leave: tracks=%d viewers=%d subscriptions=%d authorizations=%d publishers=%d endpoints=%d",
					roomID, tracks, viewers, subscriptions, authorizations, publisherCount, viewerCount)
			}
			state.mu.Lock()
			_, memberPresent := state.members[serveMemberKey{room: roomID, id: publisherID}]
			state.mu.Unlock()
			if memberPresent {
				t.Fatalf("%s publisher presence remained after leave", roomID)
			}
		}
		t.Logf("all five rooms released publisher/viewer endpoints, tracks, subscriptions, and process admission")
		return runtimes
	}

	createRooms()
	verifyRoomList(expectedRooms(true))
	firstRuntimes := runMediaCycle(nil)

	deleteOps := make([]operation, 0, len(roomIDs))
	for _, roomID := range roomIDs {
		roomID := roomID
		deleteOps = append(deleteOps, operation{
			name: "delete " + roomID,
			run:  func() error { return deleteRoom(roomID) },
		})
	}
	runConcurrent("concurrent room deletion", deleteOps)
	verifyRoomList(expectedRooms(false))

	createRooms()
	verifyRoomList(expectedRooms(true))
	// Each complete cycle uses the production default limits; reset only the test limiter state between cycles.
	state.joinLimits = newJoinRateLimits()
	runMediaCycle(firstRuntimes)

	deleteOps = deleteOps[:0]
	for _, roomID := range roomIDs {
		roomID := roomID
		deleteOps = append(deleteOps, operation{
			name: "delete " + roomID,
			run:  func() error { return deleteRoom(roomID) },
		})
	}
	runConcurrent("concurrent final room deletion", deleteOps)
	verifyRoomList(expectedRooms(false))
	t.Logf("concurrent five-room create/join/leave/delete/recreate/media-recovery proof completed")

}

func TestBrowserServeShutdownWithActiveSSECompletesPromptly(t *testing.T) {
	verifier, err := newSFUAuthVerifier([]byte("0123456789abcdef0123456789abcdef"), "default")
	if err != nil {
		t.Fatalf("newSFUAuthVerifier: %v", err)
	}
	settings, mux, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("loopbackSettings: %v", err)
	}
	defer func() {
		if mux != nil {
			_ = mux.Close()
		}
	}()
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatalf("loadProfileConfig: %v", err)
	}
	server := &m7hRemoteSFUServer{
		auth:        verifier,
		requireAuth: true,
		apis:        []*webrtc.API{webrtc.NewAPI(webrtc.WithSettingEngine(settings))},
		publishers:  make(map[string]m7hRemotePublisherState),
		viewers:     make(map[string]viewerEndpoint),
	}
	state := newServeState()
	if err := server.initializeRooms("default", 8, profile); err != nil {
		t.Fatalf("initializeRooms: %v", err)
	}
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom
	state.openRoom("default")
	defer func() { _ = server.closeRooms() }()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	httpServer := &http.Server{
		Handler:           corsMiddleware(newBrowserServeMux(server, state, verifier, false)),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- httpServer.Serve(listener)
	}()

	token, err := mintBrowserSFUToken(verifier, "viewer-sse", sfuTokenRoleSubscribe, time.Minute)
	if err != nil {
		t.Fatalf("mintBrowserSFUToken: %v", err)
	}
	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+listener.Addr().String()+"/rooms/default/events?token="+url.QueryEscape(token), nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d, want 200", resp.StatusCode)
	}

	started := time.Now()
	if err := shutdownServeHTTP(httpServer, server, 1500*time.Millisecond); err != nil {
		t.Fatalf("shutdownServeHTTP failed (hung on active SSE): %v (elapsed=%s)", err, time.Since(started))
	}
	if elapsed := time.Since(started); elapsed > 1*time.Second {
		t.Fatalf("shutdown took %s with active SSE client; want < 1s", elapsed)
	}
}

func TestServeRejectsOversizedSDPOffer(t *testing.T) {
	verifier, err := newSFUAuthVerifier([]byte("0123456789abcdef0123456789abcdef"), "default")
	if err != nil {
		t.Fatalf("newSFUAuthVerifier: %v", err)
	}
	settings, mux, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("loopbackSettings: %v", err)
	}
	defer func() {
		if mux != nil {
			_ = mux.Close()
		}
	}()
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatalf("loadProfileConfig: %v", err)
	}
	server := &m7hRemoteSFUServer{
		auth:           verifier,
		requireAuth:    true,
		apis:           []*webrtc.API{webrtc.NewAPI(webrtc.WithSettingEngine(settings))},
		publishers:     make(map[string]m7hRemotePublisherState),
		viewers:        make(map[string]viewerEndpoint),
		maxPublishers:  10,
		maxSubscribers: 10,
	}
	state := newServeState()
	if err := server.initializeRooms("default", 8, profile); err != nil {
		t.Fatalf("initializeRooms: %v", err)
	}
	defer func() { _ = server.closeRooms() }()

	httpMux := newBrowserServeMux(server, state, verifier, false)
	oversizedSDP := strings.Repeat("a", maxSDPBytes+1)
	pubToken, err := mintBrowserSFUToken(verifier, "pub-oversize", sfuTokenRolePublish, time.Minute)
	if err != nil {
		t.Fatalf("mintBrowserSFUToken: %v", err)
	}
	reqBody, _ := json.Marshal(map[string]any{
		"room_id":      "default",
		"publisher_id": "pub-oversize",
		"offer":        oversizedSDP,
		"token":        pubToken,
	})
	req := httptest.NewRequest(http.MethodPost, "/publisher", strings.NewReader(string(reqBody)))
	req.RemoteAddr = "127.0.0.1:41000"
	rec := httptest.NewRecorder()
	httpMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized /publisher SDP status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "exceeds limit") {
		t.Fatalf("expected validateSDPSize error, got %s", rec.Body.String())
	}
}

func TestServeTrustedProxyForwardedIPRateLimit(t *testing.T) {
	t.Setenv("HAMI_TRUSTED_PROXY_CIDRS", "127.0.0.1/32")
	verifier, err := newSFUAuthVerifier([]byte("0123456789abcdef0123456789abcdef"), "default")
	if err != nil {
		t.Fatalf("newSFUAuthVerifier: %v", err)
	}
	settings, mux, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("loopbackSettings: %v", err)
	}
	defer func() {
		if mux != nil {
			_ = mux.Close()
		}
	}()
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatalf("loadProfileConfig: %v", err)
	}
	server := &m7hRemoteSFUServer{
		auth:        verifier,
		requireAuth: true,
		apis:        []*webrtc.API{webrtc.NewAPI(webrtc.WithSettingEngine(settings))},
		publishers:  make(map[string]m7hRemotePublisherState),
		viewers:     make(map[string]viewerEndpoint),
	}
	state := newServeState()
	if err := server.initializeRooms("default", 8, profile); err != nil {
		t.Fatalf("initializeRooms: %v", err)
	}
	defer func() { _ = server.closeRooms() }()

	// Exhaust 10 joins/min from client A through the trusted proxy 127.0.0.1.
	for i := 0; i < joinLimitPerIPPerMin; i++ {
		sub := fmt.Sprintf("viewer-a-%d", i)
		tok, err := mintBrowserSFUToken(verifier, sub, sfuTokenRoleSubscribe, time.Minute)
		if err != nil {
			t.Fatalf("mint token: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/viewer", nil)
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("X-Forwarded-For", "203.0.113.10")
		rec := httptest.NewRecorder()
		_, _, release, ok := acquireRateLimitedBrowserRoom(rec, req, server, state, tok, sfuTokenRoleSubscribe, sub, "default")
		if !ok {
			t.Fatalf("client A join %d unexpectedly rejected: %d %s", i, rec.Code, rec.Body.String())
		}
		release()
	}

	// Client B through the same trusted proxy must still be allowed (distinct X-Forwarded-For IP).
	tokB, err := mintBrowserSFUToken(verifier, "viewer-b-0", sfuTokenRoleSubscribe, time.Minute)
	if err != nil {
		t.Fatalf("mint token B: %v", err)
	}
	reqB := httptest.NewRequest(http.MethodPost, "/viewer", nil)
	reqB.RemoteAddr = "127.0.0.1:50001"
	reqB.Header.Set("X-Forwarded-For", "203.0.113.11")
	recB := httptest.NewRecorder()
	_, _, releaseB, ok := acquireRateLimitedBrowserRoom(recB, reqB, server, state, tokB, sfuTokenRoleSubscribe, "viewer-b-0", "default")
	if !ok {
		t.Fatalf("client B through trusted proxy was rate-limited by client A's IP: %d %s", recB.Code, recB.Body.String())
	}
	releaseB()

	// Untrusted direct peer must NOT be able to spoof X-Forwarded-For.
	reqSpoof := httptest.NewRequest(http.MethodPost, "/viewer", nil)
	reqSpoof.RemoteAddr = "198.51.100.5:50002"
	reqSpoof.Header.Set("X-Forwarded-For", "203.0.113.99")
	gotIP, err := remoteClientIPFromRequest(reqSpoof)
	if err != nil || gotIP != "198.51.100.5" {
		t.Fatalf("untrusted RemoteAddr spoofed IP: got=%q err=%v, want 198.51.100.5", gotIP, err)
	}
}

func TestServeSlowViewerDropReleasesViewerAndAdmission(t *testing.T) {
	verifier, err := newSFUAuthVerifier([]byte("0123456789abcdef0123456789abcdef"), "default")
	if err != nil {
		t.Fatalf("newSFUAuthVerifier: %v", err)
	}
	settings, mux, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("loopbackSettings: %v", err)
	}
	defer func() {
		if mux != nil {
			_ = mux.Close()
		}
	}()
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatalf("loadProfileConfig: %v", err)
	}
	server := &m7hRemoteSFUServer{
		auth:           verifier,
		requireAuth:    true,
		apis:           []*webrtc.API{webrtc.NewAPI(webrtc.WithSettingEngine(settings))},
		publishers:     make(map[string]m7hRemotePublisherState),
		viewers:        make(map[string]viewerEndpoint),
		maxPublishers:  10,
		maxSubscribers: 10,
	}
	if err := server.initializeRooms("default", 8, profile); err != nil {
		t.Fatalf("initializeRooms: %v", err)
	}
	defer func() { _ = server.closeRooms() }()

	runtime, release, err := server.acquireRoom("default")
	if err != nil {
		t.Fatalf("acquireRoom: %v", err)
	}
	defer release()

	peer, err := runtime.apis[0].NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer peer.Close()

	subscriberID := "slow-viewer-sub"
	if err := runtime.router.registerViewer(subscriberID, peer); err != nil {
		t.Fatalf("registerViewer: %v", err)
	}
	if !runtime.admission.reserveSubscriber() {
		t.Fatalf("reserveSubscriber failed")
	}
	runtime.mu.Lock()
	runtime.viewers[subscriberID] = viewerEndpoint{id: subscriberID, viewerID: "slow-viewer"}
	runtime.mu.Unlock()

	sub := &sfuSubscription{
		viewerID:   subscriberID,
		router:     runtime.router,
		viewerPeer: peer,
		active:     true,
		rtpQueue:   make(chan queuedRTP, 1),
		nackQueue:  make(chan queuedNACK, 1),
		onSlowViewerDrop: func() {
			cleanupServeViewerPeer(runtime, subscriberID, peer)
		},
	}
	sub.setMaxLayer(layerBase)
	for i := 0; i < slowViewerStepDownStrikes; i++ {
		sub.recordQueueFullDrop()
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, subs := runtime.admission.counts()
		runtime.mu.RLock()
		_, stillPresent := runtime.viewers[subscriberID]
		runtime.mu.RUnlock()
		if subs == 0 && !stillPresent {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, subs := runtime.admission.counts()
	runtime.mu.RLock()
	_, stillPresent := runtime.viewers[subscriberID]
	runtime.mu.RUnlock()
	t.Fatalf("slow viewer drop leaked resources: admissionSubscribers=%d viewerPresent=%t", subs, stillPresent)
}

func TestSubscriptionAllowsRepeatedPLIAfterCooldown(t *testing.T) {
	sub := &sfuSubscription{active: true}
	now := time.Now()
	if sub.shouldDeduplicateFeedback("pli", now) {
		t.Fatalf("first PLI should not be deduplicated")
	}
	sub.recordPLIReceivedAt(now)
	if !sub.shouldDeduplicateFeedback("pli", now.Add(200*time.Millisecond)) {
		t.Fatalf("immediate duplicate PLI within cooldown should be deduplicated")
	}
	if sub.shouldDeduplicateFeedback("pli", now.Add(2*time.Second)) {
		t.Fatalf("PLI after cooldown must be forwarded for long-lived stream recovery")
	}
}

func TestServeViewerRejectsOverLimitBeforePeerConnection(t *testing.T) {
	verifier, err := newSFUAuthVerifier([]byte("0123456789abcdef0123456789abcdef"), "default")
	if err != nil {
		t.Fatalf("newSFUAuthVerifier: %v", err)
	}
	settings, mux, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("loopbackSettings: %v", err)
	}
	defer func() {
		if mux != nil {
			_ = mux.Close()
		}
	}()
	profile, err := loadProfileConfig("")
	if err != nil {
		t.Fatalf("loadProfileConfig: %v", err)
	}
	server := &m7hRemoteSFUServer{
		auth:           verifier,
		requireAuth:    true,
		apis:           []*webrtc.API{webrtc.NewAPI(webrtc.WithSettingEngine(settings))},
		publishers:     make(map[string]m7hRemotePublisherState),
		viewers:        make(map[string]viewerEndpoint),
		maxPublishers:  10,
		maxSubscribers: 1,
	}
	state := newServeState()
	if err := server.initializeRooms("default", 8, profile); err != nil {
		t.Fatalf("initializeRooms: %v", err)
	}
	defer func() { _ = server.closeRooms() }()

	runtime, release, err := server.acquireRoom("default")
	if err != nil {
		t.Fatalf("acquireRoom: %v", err)
	}
	defer release()
	runtime.mu.Lock()
	runtime.publishers["pub-1"] = m7hRemotePublisherState{shard: 0}
	runtime.viewers["existing-viewer"] = viewerEndpoint{id: "existing-viewer", viewerID: "existing-viewer"}
	runtime.mu.Unlock()
	if !runtime.admission.reserveSubscriber() {
		t.Fatalf("reserveSubscriber failed")
	}

	httpMux := newBrowserServeMux(server, state, verifier, false)
	viewToken, err := mintBrowserSFUToken(verifier, "viewer-2", sfuTokenRoleSubscribe, time.Minute)
	if err != nil {
		t.Fatalf("mintBrowserSFUToken: %v", err)
	}
	// If admission is checked before PeerConnection/SDP/track lookup, an over-limit
	// request returns 503 immediately without touching SDP or PeerConnection.
	reqBody, _ := json.Marshal(map[string]any{
		"room_id":       "default",
		"viewer_id":     "viewer-2",
		"subscriber_id": "viewer-2",
		"key":           map[string]string{"publisher_id": "pub-1", "track_id": "missing-track"},
		"offer":         "v=0\r\ninvalid",
		"token":         viewToken,
	})
	req := httptest.NewRequest(http.MethodPost, "/viewer", strings.NewReader(string(reqBody)))
	req.RemoteAddr = "127.0.0.1:41005"
	rec := httptest.NewRecorder()
	httpMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("over-limit /viewer status=%d body=%s, want 503 before PeerConnection/SDP", rec.Code, rec.Body.String())
	}
}

// TestServeSFUAPIKeepsDefaultMediaCapabilities: dropping the per-viewer packet
// history must not change what serve mode negotiates with browsers.
func TestServeSFUAPIKeepsDefaultMediaCapabilities(t *testing.T) {
	serveAPI, err := newServeSFUAPI(webrtc.SettingEngine{})
	if err != nil {
		t.Fatalf("newServeSFUAPI: %v", err)
	}
	capabilities := func(api *webrtc.API) []string {
		t.Helper()
		peer, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatalf("create peer: %v", err)
		}
		defer func() { _ = peer.Close() }()
		for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
			if _, err := peer.AddTransceiverFromKind(kind); err != nil {
				t.Fatalf("add %s transceiver: %v", kind, err)
			}
		}
		offer, err := peer.CreateOffer(nil)
		if err != nil {
			t.Fatalf("create offer: %v", err)
		}
		var lines []string
		for _, line := range strings.Split(offer.SDP, "\r\n") {
			for _, prefix := range []string{"m=", "a=rtpmap:", "a=fmtp:", "a=rtcp-fb:", "a=extmap:"} {
				if strings.HasPrefix(line, prefix) {
					lines = append(lines, line)
				}
			}
		}
		sort.Strings(lines)
		return lines
	}
	got, want := capabilities(serveAPI), capabilities(webrtc.NewAPI())
	if len(want) == 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("serve capabilities differ from the Pion defaults\n got: %v\nwant: %v", got, want)
	}
}
