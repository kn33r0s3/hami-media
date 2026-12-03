package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestUpdateManagedSubscriberControlIsBoundedAndReversible(t *testing.T) {
	key := sfuTrackKey{PublisherID: "publisher", TrackID: "video"}
	subscription := &sfuSubscription{rtpQueue: make(chan queuedRTP, 64)}
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{
			key: {key: key},
		},
		viewers: map[string]*sfuViewer{
			"viewer": {subscriptions: map[sfuTrackKey]*sfuSubscription{key: subscription}},
		},
		faultInjectors: make(map[string]*faultInjector),
	}

	queueLimit := 16
	writeDelay := 5 * time.Millisecond
	snapshot, err := router.updateManagedSubscriberControl("viewer", key, &queueLimit, &writeDelay)
	if err != nil {
		t.Fatalf("apply managed controls: %v", err)
	}
	if snapshot.QueueLimit != queueLimit || snapshot.QueueCapacity != 64 || snapshot.WriteDelayNanos != uint64(writeDelay) {
		t.Fatalf("applied control snapshot = %+v", snapshot)
	}

	invalidLimit := 65
	if _, err := router.updateManagedSubscriberControl("viewer", key, &invalidLimit, nil); err == nil {
		t.Fatal("queue limit above physical capacity was accepted")
	}
	invalidDelay := 101 * time.Millisecond
	changedLimit := 12
	if _, err := router.updateManagedSubscriberControl("viewer", key, &changedLimit, &invalidDelay); err == nil {
		t.Fatal("slow-consumer delay above the bound was accepted")
	}
	if got := subscription.rtpQueueLimit.Load(); got != int64(queueLimit) {
		t.Fatalf("invalid update partially changed queue limit to %d", got)
	}

	clearDelay := time.Duration(0)
	snapshot, err = router.updateManagedSubscriberControl("viewer", key, nil, &clearDelay)
	if err != nil {
		t.Fatalf("restore original write delay: %v", err)
	}
	if snapshot.WriteDelayNanos != 0 || subscription.faultInjector != nil {
		t.Fatalf("write-delay rollback failed: snapshot=%+v injector=%p", snapshot, subscription.faultInjector)
	}
}

func TestManagedRuntimeControlsRequireLoopbackListenAddress(t *testing.T) {
	for _, test := range []struct {
		address string
		want    bool
	}{
		{address: "127.0.0.1:0", want: true},
		{address: "[::1]:18080", want: true},
		{address: "localhost:8080", want: false},
		{address: "0.0.0.0:8080", want: false},
		{address: ":8080", want: false},
	} {
		t.Run(test.address, func(t *testing.T) {
			if got := isLoopbackListenAddress(test.address); got != test.want {
				t.Fatalf("isLoopbackListenAddress(%q) = %t, want %t", test.address, got, test.want)
			}
		})
	}
}

func TestManagedSubscriberControlRouteIsOptInAdminAndLoopbackOnly(t *testing.T) {
	const adminKey = "managed-runtime-controls-admin-key-32-bytes"
	t.Setenv("HAMI_ADMIN_KEY", adminKey)
	auth := testSFUAuthVerifier(t)
	makeServer := func(enabled bool) *m7hRemoteSFUServer {
		server := &m7hRemoteSFUServer{allowManagedRuntimeControls: enabled}
		server.admin = newAdminServer(nil, []byte(adminKey), nil, nil)
		return server
	}
	path := "/admin/operator/subscriber-control?room_id=room&subscriber_id=subscriber"
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = "127.0.0.1:12345"

	disabled := httptest.NewRecorder()
	disabledRequest := request.Clone(request.Context())
	disabledRequest.Header.Set("Authorization", "Bearer "+adminKey)
	newBrowserServeMux(makeServer(false), newServeState(), auth, false).ServeHTTP(disabled, disabledRequest)
	if disabled.Code != http.StatusNotFound {
		t.Fatalf("disabled control route status = %d, want 404", disabled.Code)
	}

	enabledMux := newBrowserServeMux(makeServer(true), newServeState(), auth, false)
	unauthorized := httptest.NewRecorder()
	enabledMux.ServeHTTP(unauthorized, request)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized control route status = %d, want 401", unauthorized.Code)
	}

	external := httptest.NewRequest(http.MethodGet, path, nil)
	external.RemoteAddr = "203.0.113.8:12345"
	external.Header.Set("Authorization", "Bearer "+adminKey)
	forbidden := httptest.NewRecorder()
	enabledMux.ServeHTTP(forbidden, external)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("external control route status = %d, want 403", forbidden.Code)
	}
}
