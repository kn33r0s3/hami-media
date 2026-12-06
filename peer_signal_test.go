package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServeHandlePeerSignalUsesSignedSenderAndTargetsRecipient(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{auth: verifier, requireAuth: true}
	state := newServeState()
	broker, events, ok := state.subscribeRoom(verifier.room)
	state.addPeerPresence(verifier.room, "viewer-1", events, []string{sfuTokenRoleSubscribe})
	if !ok {
		t.Fatal("room broker unavailable")
	}
	defer broker.unsubscribe(events)

	token, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "publisher-1", sfuTokenRolePublish, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(servePeerSignalRequest{
		Token: token, To: "viewer-1", SignalID: "offer-1", Kind: "offer", SDP: "v=0\r\n",
	})
	request := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/peer-signal", strings.NewReader(string(body)))
	response := httptest.NewRecorder()

	serveHandlePeerSignal(response, request, server, state, verifier.room)

	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusAccepted, response.Body.String())
	}
	select {
	case event := <-events:
		if event.Type != "peer-signal" {
			t.Fatalf("event type = %q, want peer-signal", event.Type)
		}
		signal, ok := event.Data.(servePeerSignalEvent)
		if !ok {
			t.Fatalf("event data type = %T", event.Data)
		}
		if signal.From != "publisher-1" || signal.To != "viewer-1" || signal.SignalID != "offer-1" || signal.Kind != "offer" {
			t.Fatalf("unexpected signal: %+v", signal)
		}
	case <-request.Context().Done():
		t.Fatal("request unexpectedly cancelled")
	default:
		t.Fatal("peer signal was not published")
	}
}

func TestServePeerSignalRejectsInvalidAuthorizationAndPayload(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{auth: verifier, requireAuth: true}
	state := newServeState()
	validToken, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "publisher-1", sfuTokenRolePublish, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		body servePeerSignalRequest
		want int
	}{
		{name: "invalid token", body: servePeerSignalRequest{Token: "bad", To: "viewer", SignalID: "id", Kind: "offer", SDP: "v=0"}, want: http.StatusUnauthorized},
		{name: "unknown kind", body: servePeerSignalRequest{Token: validToken, To: "viewer", SignalID: "id", Kind: "candidate", SDP: "candidate"}, want: http.StatusBadRequest},
		{name: "self signaling", body: servePeerSignalRequest{Token: validToken, To: "publisher-1", SignalID: "id", Kind: "offer", SDP: "v=0"}, want: http.StatusBadRequest},
		{name: "oversized SDP", body: servePeerSignalRequest{Token: validToken, To: "viewer", SignalID: "id", Kind: "offer", SDP: strings.Repeat("x", maxPeerSignalSDPBytes+1)}, want: http.StatusBadRequest},
		{name: "signal ID whitespace", body: servePeerSignalRequest{Token: validToken, To: "viewer", SignalID: "bad id", Kind: "offer", SDP: "v=0"}, want: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(tc.body)
			request := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/peer-signal", strings.NewReader(string(body)))
			response := httptest.NewRecorder()
			serveHandlePeerSignal(response, request, server, state, verifier.room)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.want, response.Body.String())
			}
		})
	}
}

func TestPeerSignalSSEVisibilityIsRecipientOnly(t *testing.T) {
	event := sseEvent{Type: "peer-signal", Data: servePeerSignalEvent{From: "publisher", To: "viewer", SignalID: "id", Kind: "offer", SDP: "secret-sdp"}}
	if !sseEventVisibleToSubject(event, "viewer") {
		t.Fatal("target participant did not receive signal")
	}
	if sseEventVisibleToSubject(event, "other-viewer") {
		t.Fatal("non-target participant could receive SDP")
	}
	if sseEventVisibleToSubject(event, "") {
		t.Fatal("anonymous participant could receive SDP")
	}
	if !sseEventVisibleToSubject(sseEvent{Type: "chat", Data: "hello"}, "other-viewer") {
		t.Fatal("ordinary room events should remain visible")
	}
}

func TestServePeerSignalRequiresPublishForOffers(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{auth: verifier, requireAuth: true}
	state := newServeState()
	viewerToken, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "viewer-1", sfuTokenRoleSubscribe, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(servePeerSignalRequest{
		Token: viewerToken, To: "publisher-1", SignalID: "offer-from-viewer",
		Kind: "offer", SDP: "v=0\\r\\n",
	})
	request := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/peer-signal", strings.NewReader(string(body)))
	response := httptest.NewRecorder()
	serveHandlePeerSignal(response, request, server, state, verifier.room)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("subscribe-only offer status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestServePeerSignalRejectsOfflineRecipient(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{auth: verifier, requireAuth: true}
	state := newServeState()
	token, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "publisher-1", sfuTokenRolePublish, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(servePeerSignalRequest{
		Token: token, To: "offline-viewer", SignalID: "offer-offline", Kind: "offer", SDP: "v=0\\r\\n",
	})
	request := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/peer-signal", strings.NewReader(string(body)))
	response := httptest.NewRecorder()
	serveHandlePeerSignal(response, request, server, state, verifier.room)
	if response.Code != http.StatusConflict {
		t.Fatalf("offline target status = %d, want %d", response.Code, http.StatusConflict)
	}
}

func TestServeStatePeerPresenceIsReferenceCounted(t *testing.T) {
	state := newServeState()
	first := make(chan sseEvent, 1)
	second := make(chan sseEvent, 1)
	state.addPeerPresence("room", "peer", first, nil)
	state.addPeerPresence("room", "peer", second, []string{sfuTokenRoleRelay, sfuTokenRoleSubscribe})
	if !state.hasPeerPresence("room", "peer") {
		t.Fatal("peer should be present after two connections")
	}
	state.removePeerPresence("room", "peer", first)
	if !state.hasPeerPresence("room", "peer") {
		t.Fatal("peer should remain present while one connection is open")
	}
	state.removePeerPresence("room", "peer", second)
	if state.hasPeerPresence("room", "peer") {
		t.Fatal("peer should be absent after all connections close")
	}
}

func TestServeStatePeerSignalFailsWhenAllTargetQueuesAreFull(t *testing.T) {
	state := newServeState()
	broker := state.broker("room")
	channel := broker.subscribe()
	defer broker.unsubscribe(channel)
	for i := 0; i < cap(channel); i++ {
		channel <- sseEvent{Type: "occupied"}
	}
	state.addPeerPresence("room", "peer", channel, []string{sfuTokenRoleSubscribe})
	event := sseEvent{Type: "peer-signal", Data: servePeerSignalEvent{From: "sender", To: "peer", SignalID: "s1", Kind: "offer", SDP: "v=0"}}
	if state.deliverPeerSignal("room", "peer", event) {
		t.Fatal("delivery should fail when the only target queue is full")
	}
	if len(channel) != cap(channel) {
		t.Fatalf("queue length = %d, want full capacity %d", len(channel), cap(channel))
	}
}

func TestServeStatePeerSignalTargetsOnlyIntendedIdentity(t *testing.T) {
	state := newServeState()
	broker := state.broker("room")
	target := broker.subscribe()
	other := broker.subscribe()
	defer broker.unsubscribe(target)
	defer broker.unsubscribe(other)
	state.addPeerPresence("room", "target", target, nil)
	state.addPeerPresence("room", "other", other, nil)
	event := sseEvent{Type: "peer-signal", Data: servePeerSignalEvent{From: "sender", To: "target", SignalID: "s1", Kind: "offer", SDP: "v=0"}}
	if !state.deliverPeerSignal("room", "target", event) {
		t.Fatal("target delivery failed")
	}
	if len(target) != 1 || len(other) != 0 {
		t.Fatalf("target queue=%d, other queue=%d; want 1 and 0", len(target), len(other))
	}
}

func TestServeSSERegistersAndRemovesPeerPresence(t *testing.T) {
	state := newServeState()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/rooms/room/events", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	done := make(chan struct{})

	go func() {
		serveSSE(response, request, state, "room", "peer-1", []string{sfuTokenRoleSubscribe})
		close(done)
	}()

	deadline := time.Now().Add(time.Second)
	for !state.hasPeerPresence("room", "peer-1") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !state.hasPeerPresence("room", "peer-1") {
		cancel()
		<-done
		t.Fatal("SSE connection did not register peer presence")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSE handler did not stop after request cancellation")
	}
	if state.hasPeerPresence("room", "peer-1") {
		t.Fatal("SSE disconnect left stale peer presence")
	}
}

func TestPeerSignalDeliverySafeDuringSSEUnsubscribe(t *testing.T) {
	state := newServeState()
	broker := state.broker("room")
	const iterations = 100

	for i := 0; i < iterations; i++ {
		channel := broker.subscribe()
		state.addPeerPresence("room", "viewer", channel, []string{sfuTokenRoleRelay, sfuTokenRoleSubscribe})
		event := sseEvent{
			Type: "peer-signal",
			Data: servePeerSignalEvent{
				From: "publisher", To: "viewer", SignalID: "race", Kind: "offer", SDP: "v=0",
			},
		}

		var group sync.WaitGroup
		group.Add(2)
		go func() {
			defer group.Done()
			for j := 0; j < 8; j++ {
				state.deliverPeerSignal("room", "viewer", event)
			}
		}()
		go func() {
			defer group.Done()
			broker.unsubscribe(channel)
			state.removePeerPresence("room", "viewer", channel)
		}()
		group.Wait()
	}
	if state.hasPeerPresence("room", "viewer") {
		t.Fatal("unsubscribed viewer remained present")
	}
}

func TestPeerSignalDeliverySafeDuringRoomClose(t *testing.T) {
	state := newServeState()
	broker := state.broker("room")
	channel := broker.subscribe()
	state.addPeerPresence("room", "viewer", channel, []string{sfuTokenRoleRelay, sfuTokenRoleSubscribe})
	event := sseEvent{
		Type: "peer-signal",
		Data: servePeerSignalEvent{
			From: "publisher", To: "viewer", SignalID: "close-race", Kind: "offer", SDP: "v=0",
		},
	}

	var group sync.WaitGroup
	group.Add(2)
	go func() {
		defer group.Done()
		for i := 0; i < 32; i++ {
			state.deliverPeerSignal("room", "viewer", event)
		}
	}()
	go func() {
		defer group.Done()
		state.closeRoom("room")
	}()
	group.Wait()

	if state.hasPeerPresence("room", "viewer") {
		t.Fatal("room shutdown left peer presence registered")
	}
}

func TestServeStatePeerPresenceListsRelayCapabilityDeterministically(t *testing.T) {
	state := newServeState()
	state.addPeerPresence("room", "viewer-z", make(chan sseEvent, 1), []string{sfuTokenRoleSubscribe})
	state.addPeerPresence("room", "relay-a", make(chan sseEvent, 1), []string{sfuTokenRoleRelay, sfuTokenRoleSubscribe})
	state.addPeerPresence("room", "viewer-b", make(chan sseEvent, 1), []string{sfuTokenRoleSubscribe})
	peers := state.listPeerPresence("room")
	if len(peers) != 3 || peers[0].ID != "relay-a" || !peers[0].CanRelay ||
		peers[1].ID != "viewer-b" || peers[1].CanRelay || peers[2].ID != "viewer-z" || peers[2].CanRelay {
		t.Fatalf("unexpected peer roster: %+v", peers)
	}
}

func TestServeHandlePeerListRequiresSubscribeAndReturnsRelayMetadata(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{auth: verifier, requireAuth: true}
	state := newServeState()
	state.addPeerPresence(verifier.room, "relay-1", make(chan sseEvent, 1), []string{sfuTokenRoleRelay, sfuTokenRoleSubscribe})
	state.addPeerPresence(verifier.room, "viewer-1", make(chan sseEvent, 1), []string{sfuTokenRoleSubscribe})
	token, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "viewer-1", sfuTokenRoleSubscribe, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/rooms/"+verifier.room+"/peers?token="+token, nil)
	response := httptest.NewRecorder()
	serveHandlePeerList(response, request, server, state, verifier.room)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	var payload struct {
		Self  string             `json:"self"`
		Peers []servePeerSummary `json:"peers"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Self != "viewer-1" || len(payload.Peers) != 2 || !payload.Peers[0].CanRelay {
		t.Fatalf("unexpected peer response: %+v", payload)
	}
	bad := httptest.NewRecorder()
	serveHandlePeerList(bad, httptest.NewRequest(http.MethodGet, "/rooms/"+verifier.room+"/peers?token=bad", nil), server, state, verifier.room)
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d", bad.Code)
	}
}

func TestServePeerSignalAcceptsRelayRoleButRejectsSubscribeOnlyOffer(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	server := &m7hRemoteSFUServer{auth: verifier, requireAuth: true}
	state := newServeState()
	broker := state.broker(verifier.room)
	target := broker.subscribe()
	defer broker.unsubscribe(target)
	state.addPeerPresence(verifier.room, "viewer-1", target, []string{sfuTokenRoleSubscribe})
	relayToken, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "relay-1", sfuTokenRoleRelay, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(servePeerSignalRequest{Token: relayToken, To: "viewer-1", SignalID: "relay-offer", Kind: "offer", SDP: "v=0\\r\\n"})
	request := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/peer-signal", strings.NewReader(string(body)))
	response := httptest.NewRecorder()
	serveHandlePeerSignal(response, request, server, state, verifier.room)
	if response.Code != http.StatusAccepted {
		t.Fatalf("relay offer status = %d: %s", response.Code, response.Body.String())
	}
	subscribeToken, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "viewer-2", sfuTokenRoleSubscribe, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = json.Marshal(servePeerSignalRequest{Token: subscribeToken, To: "viewer-1", SignalID: "viewer-offer", Kind: "offer", SDP: "v=0\\r\\n"})
	request = httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/peer-signal", strings.NewReader(string(body)))
	response = httptest.NewRecorder()
	serveHandlePeerSignal(response, request, server, state, verifier.room)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("subscribe-only offer status = %d", response.Code)
	}
}
