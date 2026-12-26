package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestSFUServerStatsCPUUsesProcessUsage(t *testing.T) {
	before, err := m7hProcessCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU before snapshot: %v", err)
	}
	stats := (&m7hRemoteSFUServer{}).statsSnapshot()
	after, err := m7hProcessCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU after snapshot: %v", err)
	}
	if stats.ProcessCPUError != "" {
		t.Fatalf("stats snapshot could not read process CPU: %s", stats.ProcessCPUError)
	}
	if stats.ProcessCPUSeconds < before || stats.ProcessCPUSeconds > after {
		t.Fatalf("stats process CPU seconds = %f, want within [%f, %f]",
			stats.ProcessCPUSeconds, before, after)
	}
}

func TestRoomManagerConcurrentCreateIsUnique(t *testing.T) {
	manager := newRoomManager()
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	for _, invalidName := range []string{"", "../room", "room/child", " room", "room "} {
		if _, err := manager.createRoom(invalidName, "H264", cfg); err == nil {
			t.Errorf("accepted invalid room name %q", invalidName)
		}
	}

	var created atomic.Int32
	var workers sync.WaitGroup
	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if _, err := manager.createRoom("shared", "H264", cfg); err == nil {
				created.Add(1)
			}
		}()
	}
	workers.Wait()
	if got := created.Load(); got != 1 {
		t.Fatalf("successful creates = %d, want exactly 1", got)
	}
	if got := len(manager.listRooms()); got != 1 {
		t.Fatalf("rooms = %d, want 1", got)
	}
}

func TestRoomManagerConcurrentCreateJoinLeaveAcrossRooms(t *testing.T) {
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	manager := newRoomManagerWithRuntime(func(name string) (*m7hRemoteSFUServer, error) {
		return &m7hRemoteSFUServer{roomID: name}, nil
	}, 64)

	const roomCount = 64
	var workers sync.WaitGroup
	errs := make(chan error, roomCount)
	for i := range roomCount {
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			name := fmt.Sprintf("room-%02d", i)
			room, err := manager.createRoom(name, "H264", cfg)
			if err != nil {
				errs <- fmt.Errorf("create %s: %w", name, err)
				return
			}
			runtime, release, err := room.acquireRuntime()
			if err != nil {
				errs <- fmt.Errorf("acquire %s: %w", name, err)
				return
			}
			if runtime.roomID != name {
				release()
				errs <- fmt.Errorf("room %s acquired runtime for %s", name, runtime.roomID)
				return
			}
			for _, participant := range []*roomParticipant{
				{ID: "shared-publisher-id", Role: "publish"},
				{ID: "shared-viewer-id", Role: "subscribe"},
			} {
				if err := room.join(participant); err != nil {
					release()
					errs <- fmt.Errorf("join %s in %s: %w", participant.ID, name, err)
					return
				}
			}
			for _, id := range []string{"shared-viewer-id", "shared-publisher-id"} {
				if err := room.leave(id); err != nil {
					release()
					errs <- fmt.Errorf("leave %s from %s: %w", id, name, err)
					return
				}
			}
			release()
			if err := manager.deleteRoom(name); err != nil {
				errs <- fmt.Errorf("delete %s: %w", name, err)
			}
		}(i)
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if got := len(manager.listRooms()); got != 0 {
		t.Fatalf("rooms after concurrent churn = %d, want 0", got)
	}
}

func TestRoomManagerBlocksRecreationUntilDeletionDrains(t *testing.T) {
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	manager := newRoomManagerWithRuntime(func(name string) (*m7hRemoteSFUServer, error) {
		return &m7hRemoteSFUServer{roomID: name}, nil
	}, 2)
	room, err := manager.createRoom("reused", "H264", cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, release, err := room.acquireRuntime()
	if err != nil {
		t.Fatal(err)
	}

	deleted := make(chan error, 1)
	go func() { deleted <- manager.deleteRoom("reused") }()
	deadline := time.Now().Add(time.Second)
	for {
		manager.mu.RLock()
		_, deleting := manager.deleting["reused"]
		manager.mu.RUnlock()
		if deleting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("room deletion did not enter draining state")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := manager.createRoom("reused", "H264", cfg); err == nil {
		t.Fatal("room was recreated before the previous runtime drained")
	}
	release()
	if err := <-deleted; err != nil {
		t.Fatalf("delete room: %v", err)
	}
	if _, err := manager.createRoom("reused", "H264", cfg); err != nil {
		t.Fatalf("recreate room after drain: %v", err)
	}
}

func TestRoomRuntimeScaleThrough100Rooms(t *testing.T) {
	t.Setenv("HAMI_ADMIN_KEY", "")
	verifier, err := newSFUAuthVerifier([]byte(testSFUAuthKey), "room-001")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	server := &m7hRemoteSFUServer{
		auth:               verifier,
		apis:               []*webrtc.API{webrtc.NewAPI()},
		publishers:         make(map[string]m7hRemotePublisherState),
		viewers:            make(map[string]viewerEndpoint),
		maxRoomPublishers:  8,
		maxRoomSubscribers: 32,
	}
	server.rooms = newRoomManagerWithRuntime(server.createRoomRuntime, 100)
	defer func() {
		if err := server.closeRooms(); err != nil {
			t.Errorf("close room runtimes: %v", err)
		}
	}()

	var baseline runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&baseline)
	creationLatencies := make([]time.Duration, 0, 100)
	started := time.Now()
	targets := map[int]bool{1: true, 10: true, 100: true}
	for count := 1; count <= 100; count++ {
		createStarted := time.Now()
		room, err := server.rooms.createRoom(fmt.Sprintf("room-%03d", count), "H264", cfg)
		if err != nil {
			t.Fatalf("create room %d: %v", count, err)
		}
		roomRuntime, release, err := room.acquireRuntime()
		if err != nil {
			t.Fatalf("initialize room runtime %d: %v", count, err)
		}
		if roomRuntime.router == nil {
			t.Fatalf("room runtime %d has no SFU router", count)
		}
		release()
		creationLatencies = append(creationLatencies, time.Since(createStarted))
		if !targets[count] {
			continue
		}
		runtime.GC()
		var current runtime.MemStats
		runtime.ReadMemStats(&current)
		ordered := append([]time.Duration(nil), creationLatencies...)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
		p50 := ordered[(len(ordered)*50+99)/100-1]
		p95 := ordered[(len(ordered)*95+99)/100-1]
		stats := server.statsSnapshot()
		if stats.RoomCount != count || len(stats.Rooms) != count {
			t.Fatalf("active room stats at scale point %d = %d rooms/%d entries", count, stats.RoomCount, len(stats.Rooms))
		}
		heapDelta := int64(current.HeapAlloc) - int64(baseline.HeapAlloc)
		t.Logf("ROOM_SCALE rooms=%d participants=0 elapsed_ms=%d create_p50_us=%d create_p95_us=%d heap_delta_after_gc_bytes=%d",
			count, time.Since(started).Milliseconds(), p50.Microseconds(), p95.Microseconds(), heapDelta)
	}

	cleanupStarted := time.Now()
	if err := server.closeRooms(); err != nil {
		t.Fatalf("close rooms: %v", err)
	}
	if got := len(server.rooms.listRooms()); got != 0 {
		t.Fatalf("rooms after cleanup = %d, want 0", got)
	}
	t.Logf("ROOM_SCALE cleanup_rooms=100 cleanup_ms=%d", time.Since(cleanupStarted).Milliseconds())
}

func TestRoomRuntimesAndTokensAreIsolated(t *testing.T) {
	t.Setenv("HAMI_ADMIN_KEY", "")
	verifier, err := newSFUAuthVerifier([]byte(testSFUAuthKey), "room-a")
	if err != nil {
		t.Fatal(err)
	}
	api := webrtc.NewAPI()
	server := &m7hRemoteSFUServer{
		auth:               verifier,
		apis:               []*webrtc.API{api},
		publishers:         make(map[string]m7hRemotePublisherState),
		viewers:            make(map[string]viewerEndpoint),
		maxRoomPublishers:  4,
		maxRoomSubscribers: 4,
	}
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if err := server.initializeRooms("room-a", 10, cfg); err != nil {
		t.Fatalf("initialize room manager: %v", err)
	}
	defer func() {
		if err := server.closeRooms(); err != nil {
			t.Errorf("close rooms: %v", err)
		}
	}()
	if _, err := server.rooms.createRoom("room-b", "H264", cfg); err != nil {
		t.Fatalf("create second room: %v", err)
	}

	roomA, releaseA, err := server.acquireRoom("room-a")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseA()
	roomB, releaseB, err := server.acquireRoom("room-b")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseB()
	if roomA == roomB || roomA.router == roomB.router {
		t.Fatal("rooms share a runtime or media router")
	}

	roomA.mu.Lock()
	roomA.publishers["same-id"] = m7hRemotePublisherState{}
	roomA.mu.Unlock()
	roomB.mu.RLock()
	_, exists := roomB.publishers["same-id"]
	roomB.mu.RUnlock()
	if exists {
		t.Fatal("publisher ID from room-a appeared in room-b")
	}
	roomA.router.mu.Lock()
	roomA.router.m7hPublisherReceiveStats["same-id"] = &m7hPublisherReceiveStats{publisherID: "same-id"}
	roomA.router.mu.Unlock()
	roomB.router.mu.Lock()
	roomB.router.m7hPublisherReceiveStats["same-id"] = &m7hPublisherReceiveStats{publisherID: "same-id"}
	roomB.router.mu.Unlock()
	if got := len(server.publisherReceiveStatsSnapshot()); got != 2 {
		t.Fatalf("process receive-stat sample contains %d publishers, want both rooms", got)
	}

	token, err := mintBrowserSFUTokenForRoom(verifier, "room-a", "viewer", sfuTokenRoleSubscribe, browserTokenDefaultTTL)
	if err != nil {
		t.Fatal(err)
	}
	scoped, roomID, releaseToken, err := server.acquireRoomForBrowserToken(token, sfuTokenRoleSubscribe, "viewer", "room-a")
	if err != nil {
		t.Fatalf("acquire token's room: %v", err)
	}
	releaseToken()
	if scoped != roomA || roomID != "room-a" {
		t.Fatalf("token scoped to runtime=%p room=%q, want runtime=%p room=room-a", scoped, roomID, roomA)
	}
	if _, _, _, err := server.acquireRoomForBrowserToken(token, sfuTokenRoleSubscribe, "viewer", "room-b"); err == nil {
		t.Fatal("room-a token accepted for room-b")
	}

	releaseB()
	releaseA()
	if err := server.rooms.deleteRoom("room-b"); err != nil {
		t.Fatalf("delete room-b: %v", err)
	}
	_, releaseStillActive, err := server.acquireRoom("room-a")
	if err != nil {
		t.Fatalf("room-a was affected by deleting room-b: %v", err)
	}
	releaseStillActive()
}

func TestServeStateClosesRoomStreamsAndClearsRoomState(t *testing.T) {
	state := newServeState()
	state.addMember(&serveMember{ID: "same-id", Room: "room-a"})
	state.addMember(&serveMember{ID: "same-id", Room: "room-b"})
	state.addChat("room-a", serveChatMessage{Text: "old"})
	broker, events, ok := state.subscribeRoom("room-a")
	if !ok {
		t.Fatal("could not subscribe to active room")
	}

	state.closeRoom("room-a")
	if _, open := <-events; open {
		t.Fatal("room stream remained open after room closure")
	}
	broker.unsubscribe(events)
	if got := len(state.listMembers("room-a")); got != 0 {
		t.Fatalf("room-a members after closure = %d, want 0", got)
	}
	if got := len(state.listMembers("room-b")); got != 1 {
		t.Fatalf("room-b members after room-a closure = %d, want 1", got)
	}

	state.openRoom("room-a")
	if got := len(state.recentChat("room-a")); got != 0 {
		t.Fatalf("recreated room has %d stale chat messages, want 0", got)
	}
	recreatedBroker, recreatedEvents, ok := state.subscribeRoom("room-a")
	if !ok {
		t.Fatal("recreated room did not accept a new event stream")
	}
	recreatedBroker.unsubscribe(recreatedEvents)
}

func TestBrowserStatsRequireAdminForRoomNames(t *testing.T) {
	const adminKey = "multiroom-admin-key-with-at-least-32-bytes"
	t.Setenv("HAMI_ADMIN_KEY", adminKey)
	verifier, err := newSFUAuthVerifier([]byte(testSFUAuthKey), "room-a")
	if err != nil {
		t.Fatal(err)
	}
	server := &m7hRemoteSFUServer{
		auth:       verifier,
		apis:       []*webrtc.API{webrtc.NewAPI()},
		publishers: make(map[string]m7hRemotePublisherState),
		viewers:    make(map[string]viewerEndpoint),
	}
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if err := server.initializeRooms("room-a", 4, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := server.rooms.createRoom("room-b", "H264", cfg); err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		roomID           string
		ingressPackets   uint64
		ingressBytes     uint64
		forwardedPackets uint64
		forwardedBytes   uint64
		queueDrops       uint64
		forwardNanos     uint64
		forwardSamples   uint64
		queueWaitNanos   uint64
		queueWaitSamples uint64
	}{
		{roomID: "room-a", ingressPackets: 10, ingressBytes: 1000, forwardedPackets: 8, forwardedBytes: 800, queueDrops: 2, forwardNanos: 600, forwardSamples: 2, queueWaitNanos: 400, queueWaitSamples: 4},
		{roomID: "room-b", ingressPackets: 3, ingressBytes: 300, forwardedPackets: 2, forwardedBytes: 200, queueDrops: 1, forwardNanos: 1000, forwardSamples: 1, queueWaitNanos: 600, queueWaitSamples: 2},
	} {
		room, ok := server.rooms.getRoom(sample.roomID)
		if !ok {
			t.Fatalf("get room %q", sample.roomID)
		}
		runtime, release, err := room.acquireRuntime()
		if err != nil {
			t.Fatalf("acquire room %q: %v", sample.roomID, err)
		}
		router := runtime.router
		feedbackSamples := []struct {
			viewer  string
			loss    uint32
			lossAge time.Duration
			rtt     int64
			rttAge  time.Duration
		}{
			{viewer: "private-viewer-a", loss: 0, lossAge: time.Second, rtt: 100, rttAge: time.Second},
			{viewer: "private-viewer-stale", loss: 255, lossAge: 31 * time.Second, rtt: 999, rttAge: 31 * time.Second},
		}
		if sample.roomID == "room-b" {
			feedbackSamples = []struct {
				viewer  string
				loss    uint32
				lossAge time.Duration
				rtt     int64
				rttAge  time.Duration
			}{
				{viewer: "private-viewer-b", loss: 128, lossAge: 2 * time.Second, rtt: 300, rttAge: 2 * time.Second},
			}
		}
		now := time.Now()
		router.mu.Lock()
		for _, sample := range feedbackSamples {
			subscription := &sfuSubscription{adaptation: newAdaptiveRenditionController("top")}
			subscription.receiverReportFractionLost.Store(sample.loss)
			subscription.receiverReportAtUnixNano.Store(now.Add(-sample.lossAge).UnixNano())
			subscription.rttKnown.Store(true)
			subscription.rttMs.Store(sample.rtt)
			subscription.rttObservedAtUnixNano.Store(now.Add(-sample.rttAge).UnixNano())
			// Room shutdown closes every viewer peer, as production viewers always have one.
			peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				router.mu.Unlock()
				t.Fatal(err)
			}
			router.viewers[sample.viewer] = &sfuViewer{
				id:            sample.viewer,
				peer:          peer,
				subscriptions: map[sfuTrackKey]*sfuSubscription{{}: subscription},
			}
		}
		router.mu.Unlock()
		router.rtpIngressPackets.Store(sample.ingressPackets)
		router.rtpIngressPayloadBytes.Store(sample.ingressBytes)
		router.rtpForwarded.Store(sample.forwardedPackets)
		router.rtpForwardPayloadBytes.Store(sample.forwardedBytes)
		router.rtpQueueDropped.Store(sample.queueDrops)
		router.rtpForwardNanos.Store(sample.forwardNanos)
		router.rtpForwardSamples.Store(sample.forwardSamples)
		router.rtpQueueWaitNanos.Store(sample.queueWaitNanos)
		router.rtpQueueWaitSamples.Store(sample.queueWaitSamples)
		release()
	}
	defer func() {
		if err := server.closeRooms(); err != nil {
			t.Errorf("close rooms: %v", err)
		}
	}()

	handler := browserStatsHandler(server)
	publicResponse := httptest.NewRecorder()
	handler.ServeHTTP(publicResponse, httptest.NewRequest(http.MethodGet, "/stats", nil))
	var publicStats sfuServerStats
	if err := json.NewDecoder(publicResponse.Body).Decode(&publicStats); err != nil {
		t.Fatal(err)
	}
	if publicResponse.Code != http.StatusOK || publicStats.RoomCount != 2 || len(publicStats.Rooms) != 0 {
		t.Fatalf("unauthorized stats response exposed room details: status=%d stats=%+v", publicResponse.Code, publicStats)
	}
	if publicStats.ReceiverFeedback != nil {
		t.Fatalf("unauthenticated /stats exposed receiver feedback aggregates: %+v", publicStats.ReceiverFeedback)
	}
	if publicStats.RTPIngressPackets != 13 || publicStats.RTPQueueDrops != 3 ||
		publicStats.RTPForwardedPayloadBytes != 1000 || publicStats.RTPForwardWriteSamples != 3 ||
		publicStats.RTPForwardWriteMeanNS < 533 || publicStats.RTPForwardWriteMeanNS > 534 {
		t.Fatalf("aggregate forwarding stats = %+v", publicStats)
	}

	adminRequest := httptest.NewRequest(http.MethodGet, "/stats", nil)
	adminRequest.Header.Set("Authorization", "Bearer "+adminKey)
	adminResponse := httptest.NewRecorder()
	handler.ServeHTTP(adminResponse, adminRequest)
	var adminStats sfuServerStats
	if err := json.NewDecoder(adminResponse.Body).Decode(&adminStats); err != nil {
		t.Fatal(err)
	}
	if adminResponse.Code != http.StatusOK || len(adminStats.Rooms) != 2 {
		t.Fatalf("authorized stats response omitted room details: status=%d stats=%+v", adminResponse.Code, adminStats)
	}
	if adminStats.ReceiverFeedback == nil ||
		adminStats.ReceiverFeedback.EligibleSubscriptions != 3 ||
		adminStats.ReceiverFeedback.ReceiverReportFreshSubscriptions != 2 ||
		adminStats.ReceiverFeedback.ReceiverRTTFreshSubscriptions != 2 ||
		adminStats.ReceiverFeedback.ReceiverRTTP50MS == nil || *adminStats.ReceiverFeedback.ReceiverRTTP50MS != 100 ||
		adminStats.ReceiverFeedback.ReceiverRTTP95MS == nil || *adminStats.ReceiverFeedback.ReceiverRTTP95MS != 300 {
		t.Fatalf("authenticated stats receiver feedback = %+v", adminStats.ReceiverFeedback)
	}
	if adminStats.RTPQueueDrops != 3 || adminStats.RTPQueueWaitSamples != 6 ||
		adminStats.RTPQueueWaitMeanNS < 166 || adminStats.RTPQueueWaitMeanNS > 167 {
		t.Fatalf("aggregate queue stats = %+v", adminStats)
	}
	roomNames := make(map[string]bool, len(adminStats.Rooms))
	roomDrops := make(map[string]uint64, len(adminStats.Rooms))
	for _, room := range adminStats.Rooms {
		roomNames[room.RoomID] = true
		roomDrops[room.RoomID] = room.RTPQueueDrops
	}
	if !roomNames["room-a"] || !roomNames["room-b"] {
		t.Fatalf("authorized stats room names = %v, want room-a and room-b", roomNames)
	}
	if roomDrops["room-a"] != 2 || roomDrops["room-b"] != 1 {
		t.Fatalf("room-scoped queue drops = %v, want room-a=2 and room-b=1", roomDrops)
	}
}

func TestRoomRuntimeStartsViewersFromHistory(t *testing.T) {
	server, _, _ := newBrowserServeTestServer(t, "")
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.setServeAPIs(settings); err != nil {
		t.Fatal(err)
	}
	room, err := server.rooms.createRoom("new-room", "H264", defaultProfileConfig())
	if err != nil {
		t.Fatal(err)
	}
	runtime, release, err := room.acquireRuntime()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !runtime.router.joinFromHistory {
		t.Fatal("viewers of a new room do not start from the history")
	}
	if runtime.viewerAPI == nil || runtime.viewerAPI != server.viewerAPI {
		t.Fatal("viewers of a new room do not use the API for connections that only send")
	}
}
