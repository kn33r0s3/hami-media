package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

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

	tooMany := make([]sfuTrackKey, maxM7HRemoteViewerKeys+1)
	for i := range tooMany {
		tooMany[i] = sfuTrackKey{PublisherID: "host", TrackID: fmt.Sprintf("track-%d", i)}
	}
	if _, err := (m7hRemoteViewerRequest{Keys: tooMany}).trackKeys(); err == nil {
		t.Fatal("expected track-key bound to reject excess tracks")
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
