package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
)

var errSFURoomNotFound = errors.New("SFU room does not exist")

type sfuProcessAdmission struct {
	mu             sync.Mutex
	maxPublishers  int
	maxSubscribers int
	publishers     int
	subscribers    int
}

type endpointOperationLock struct {
	mu   sync.Mutex
	refs int
}

func (server *m7hRemoteSFUServer) lockEndpoint(kind, id string) func() {
	key := kind + "\x00" + id
	server.endpointLocksMu.Lock()
	if server.endpointLocks == nil {
		server.endpointLocks = make(map[string]*endpointOperationLock)
	}
	lock := server.endpointLocks[key]
	if lock == nil {
		lock = &endpointOperationLock{}
		server.endpointLocks[key] = lock
	}
	lock.refs++
	server.endpointLocksMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		server.endpointLocksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(server.endpointLocks, key)
		}
		server.endpointLocksMu.Unlock()
	}
}

func (a *sfuProcessAdmission) reservePublisher() bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.maxPublishers > 0 && a.publishers >= a.maxPublishers {
		return false
	}
	a.publishers++
	return true
}

func (a *sfuProcessAdmission) releasePublisher() {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.publishers > 0 {
		a.publishers--
	}
	a.mu.Unlock()
}

func (a *sfuProcessAdmission) reserveSubscriber() bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.maxSubscribers > 0 && a.subscribers >= a.maxSubscribers {
		return false
	}
	a.subscribers++
	return true
}

func (a *sfuProcessAdmission) releaseSubscriber() {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.subscribers > 0 {
		a.subscribers--
	}
	a.mu.Unlock()
}

func (a *sfuProcessAdmission) counts() (publishers, subscribers int) {
	if a == nil {
		return 0, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.publishers, a.subscribers
}

func (server *m7hRemoteSFUServer) rootServer() *m7hRemoteSFUServer {
	if server.parent != nil {
		return server.parent
	}
	return server
}

func (server *m7hRemoteSFUServer) readinessFailures() []string {
	if server == nil {
		return []string{"server"}
	}
	root := server.rootServer()
	var failing []string
	if root.auth == nil || len(root.auth.key) < sfuTokenMinKeyBytes {
		failing = append(failing, "token_auth")
	}
	if len(root.apis) == 0 || root.apis[0] == nil {
		failing = append(failing, "pion_api")
	}
	if root.rooms == nil {
		failing = append(failing, "room_manager")
	} else if err := root.rooms.readinessError(root.defaultRoom); err != nil {
		failing = append(failing, "room_runtime")
	}
	return failing
}

func (server *m7hRemoteSFUServer) createRoomRuntime(roomID string) (*m7hRemoteSFUServer, error) {
	root := server.rootServer()
	if root.auth == nil || len(root.auth.key) == 0 {
		return nil, errors.New("room runtime requires an SFU auth key")
	}
	if len(root.apis) == 0 || root.apis[0] == nil {
		return nil, errors.New("room runtime requires a configured Pion API")
	}
	auth, err := newSFUAuthVerifier(root.auth.key, roomID)
	if err != nil {
		return nil, err
	}
	auth.turnURL = root.auth.turnURL
	auth.turnSecret = root.auth.turnSecret
	auth.revocations = root.auth.revocations
	router, err := newSFURouter(root.apis[0])
	if err != nil {
		return nil, err
	}
	router.m7hPublisherReceiveStats = make(map[string]*m7hPublisherReceiveStats)
	maxRoomPublishers := root.maxRoomPublishers
	if maxRoomPublishers == 0 {
		maxRoomPublishers = root.maxPublishers
	}
	maxRoomSubscribers := root.maxRoomSubscribers
	if maxRoomSubscribers == 0 {
		maxRoomSubscribers = root.maxSubscribers
	}

	return &m7hRemoteSFUServer{
		router:                      router,
		apis:                        root.apis,
		muxByShard:                  root.muxByShard,
		settingsByShard:             root.settingsByShard,
		auth:                        auth,
		requireAuth:                 root.requireAuth,
		allowTestFaultInjection:     root.allowTestFaultInjection,
		allowManagedRuntimeControls: root.allowManagedRuntimeControls,
		publishers:                  make(map[string]m7hRemotePublisherState),
		viewers:                     make(map[string]viewerEndpoint),
		maxPublishers:               maxRoomPublishers,
		maxSubscribers:              maxRoomSubscribers,
		roomID:                      roomID,
		parent:                      root,
		admission:                   root.admission,
	}, nil
}

func (server *m7hRemoteSFUServer) initializeRooms(defaultRoom string, maxRooms int, profile profileConfig) error {
	if strings.TrimSpace(defaultRoom) == "" {
		return errors.New("default room is required")
	}
	adminKey := []byte(strings.TrimSpace(os.Getenv("HAMI_ADMIN_KEY")))
	if len(adminKey) != 0 && len(adminKey) < 32 {
		return errors.New("HAMI_ADMIN_KEY must contain at least 32 bytes")
	}
	root := server.rootServer()
	if root.rooms != nil {
		return errors.New("room manager is already initialized")
	}
	root.defaultRoom = defaultRoom
	root.admission = &sfuProcessAdmission{
		maxPublishers:  root.maxPublishers,
		maxSubscribers: root.maxSubscribers,
	}
	root.rooms = newRoomManagerWithRuntime(root.createRoomRuntime, maxRooms)
	if _, err := root.rooms.createRoom(defaultRoom, "H264", profile); err != nil {
		root.rooms = nil
		return fmt.Errorf("create default room %q: %w", defaultRoom, err)
	}
	room, ok := root.rooms.getRoom(defaultRoom)
	if !ok {
		return errors.New("default room disappeared during initialization")
	}
	runtime, release, err := room.acquireRuntime()
	if err != nil {
		return err
	}
	release()
	root.router = runtime.router
	root.publishers = runtime.publishers
	root.viewers = runtime.viewers
	root.admin = newAdminServer(root.rooms, adminKey, nil, nil)
	root.admin.auth = root.auth
	return nil
}

func (server *m7hRemoteSFUServer) acquireRoom(roomID string) (*m7hRemoteSFUServer, func(), error) {
	root := server.rootServer()
	if root.rooms == nil {
		if roomID == "" && server.auth != nil {
			roomID = server.auth.room
		}
		if server.auth != nil && roomID != server.auth.room {
			return nil, nil, errSFUAuthWrongRoom
		}
		return server, func() {}, nil
	}
	if roomID == "" {
		roomID = root.defaultRoom
	}
	room, ok := root.rooms.getRoom(roomID)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", errSFURoomNotFound, roomID)
	}
	runtime, release, err := room.acquireRuntime()
	if err != nil {
		return nil, nil, err
	}
	return runtime, release, nil
}

func (server *m7hRemoteSFUServer) acquireRoomForToken(
	token, role, identity, requestedRoom string,
) (*m7hRemoteSFUServer, string, func(), error) {
	if server.auth == nil {
		if server.requireAuth {
			return nil, "", nil, errSFUAuthNoKey
		}
		return server, "", func() {}, nil
	}
	expectedRoom := server.auth.room
	if server.rootServer().rooms != nil {
		expectedRoom = ""
	}
	claims, err := server.auth.verifyForRoom(token, role, expectedRoom)
	if err != nil {
		return nil, "", nil, err
	}
	if strings.TrimSpace(identity) == "" || claims.Subject != identity {
		return nil, "", nil, errSFUAuthWrongSubject
	}
	if requestedRoom != "" && requestedRoom != claims.Room {
		return nil, "", nil, errSFUAuthWrongRoom
	}
	runtime, release, err := server.acquireRoom(claims.Room)
	if err != nil {
		return nil, "", nil, err
	}
	return runtime, claims.Room, release, nil
}

func (server *m7hRemoteSFUServer) acquireRoomForBrowserToken(
	token, role, identity, requestedRoom string,
) (*m7hRemoteSFUServer, string, func(), error) {
	if server.auth == nil {
		if server.requireAuth {
			return nil, "", nil, errSFUAuthNoKey
		}
		return server, "", func() {}, nil
	}
	expectedRoom := server.auth.room
	if server.rootServer().rooms != nil {
		expectedRoom = ""
	}
	claims, err := verifyBrowserSFUTokenForRoom(server.auth, token, role, identity, expectedRoom)
	if err != nil {
		return nil, "", nil, err
	}
	if requestedRoom != "" && requestedRoom != claims.Room {
		return nil, "", nil, errSFUAuthWrongRoom
	}
	runtime, release, err := server.acquireRoom(claims.Room)
	if err != nil {
		return nil, "", nil, err
	}
	return runtime, claims.Room, release, nil
}

func (server *m7hRemoteSFUServer) closeRoom() error {
	server.mu.Lock()
	publishers, subscribers := len(server.publishers), len(server.viewers)
	server.publishers = make(map[string]m7hRemotePublisherState)
	server.viewers = make(map[string]viewerEndpoint)
	server.mu.Unlock()
	for range publishers {
		server.admission.releasePublisher()
	}
	for range subscribers {
		server.admission.releaseSubscriber()
	}
	var err error
	if server.router != nil {
		err = server.router.close()
	}
	root := server.rootServer()
	if root.onRoomClosed != nil {
		root.onRoomClosed(server.roomID)
	}
	return err
}

func (server *m7hRemoteSFUServer) cleanupRoomState() (m7hRemoteCleanupResponse, error) {
	server.stateOps.Lock()
	defer server.stateOps.Unlock()
	server.mu.Lock()
	viewers := make([]viewerEndpoint, 0, len(server.viewers))
	for _, viewer := range server.viewers {
		viewers = append(viewers, viewer)
	}
	publisherIDs := make([]string, 0, len(server.publishers))
	for publisherID := range server.publishers {
		publisherIDs = append(publisherIDs, publisherID)
	}
	server.viewers = make(map[string]viewerEndpoint)
	server.publishers = make(map[string]m7hRemotePublisherState)
	server.mu.Unlock()

	var errs []error
	for _, viewer := range viewers {
		if err := server.router.unsubscribe(viewer.id, viewer.key); err != nil {
			errs = append(errs, err)
		}
		if err := server.router.removeViewer(viewer.id); err != nil {
			errs = append(errs, err)
		}
		server.admission.releaseSubscriber()
	}
	for _, publisherID := range publisherIDs {
		for _, key := range server.router.trackKeysForPublisher(publisherID) {
			if err := server.router.unregisterTrack(key); err != nil {
				errs = append(errs, err)
			}
		}
		if err := server.router.unregisterPublisher(publisherID); err != nil {
			errs = append(errs, err)
		}
		server.router.mu.Lock()
		delete(server.router.m7hPublisherReceiveStats, publisherID)
		server.router.mu.Unlock()
		server.admission.releasePublisher()
	}
	tracks, viewerCount, subscriptions, authorizations := server.router.counts()
	response := m7hRemoteCleanupResponse{
		TracksRemaining:         tracks,
		ViewersRemaining:        viewerCount,
		SubscriptionsRemaining:  subscriptions,
		AuthorizationsRemaining: authorizations,
		CleanupVerified:         tracks == 0 && viewerCount == 0 && subscriptions == 0 && authorizations == 0,
	}
	return response, errors.Join(errs...)
}

func (server *m7hRemoteSFUServer) closeRooms() error {
	root := server.rootServer()
	if root.rooms == nil {
		if root.router != nil {
			return root.router.close()
		}
		return nil
	}
	return root.rooms.closeAll()
}

func (server *m7hRemoteSFUServer) metricsHandler() http.Handler {
	root := server.rootServer()
	if root.rooms == nil {
		if root.router == nil {
			return http.NotFoundHandler()
		}
		return root.router.metricsHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		stats := root.statsSnapshot()
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = fmt.Fprintf(w,
			"hami_sfu_rooms %d\nhami_sfu_publishers %d\nhami_sfu_subscribers %d\nhami_sfu_participants %d\nhami_sfu_tracks %d\nhami_sfu_subscriptions %d\ngo_memstats_heap_alloc_bytes %d\ngo_goroutines %d\n",
			stats.RoomCount, stats.Publishers, stats.Subscribers, stats.Publishers+stats.Subscribers,
			stats.Tracks, stats.Subscriptions, memory.HeapAlloc, runtime.NumGoroutine())
	})
}

type sfuForwardingMetrics struct {
	RTPIngressPackets           uint64  `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes      uint64  `json:"rtp_ingress_payload_bytes"`
	RTPFanoutConsidered         uint64  `json:"rtp_fanout_considered"`
	RTPLayerFiltered            uint64  `json:"rtp_layer_filtered"`
	RTPInactiveFiltered         uint64  `json:"rtp_inactive_filtered"`
	RTPSourceSelectionFiltered  uint64  `json:"rtp_source_selection_filtered"`
	RTPKeyframeRecoveryFiltered uint64  `json:"rtp_keyframe_recovery_filtered"`
	RTPAdaptiveSourceFiltered   uint64  `json:"rtp_adaptive_source_filtered"`
	RTPQueueEnqueued            uint64  `json:"rtp_queue_enqueued"`
	RTPQueueDequeued            uint64  `json:"rtp_queue_dequeued"`
	RTPForwardedPackets         uint64  `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes    uint64  `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDrops               uint64  `json:"rtp_queue_drops"`
	RTPIntentionalShed          uint64  `json:"rtp_intentional_shed"`
	RTPQueueFullRejected        uint64  `json:"rtp_queue_full_rejected"`
	RTPQueueEvicted             uint64  `json:"rtp_queue_evicted"`
	RTPStaleDisposed            uint64  `json:"rtp_stale_disposed"`
	RTPLifecycleCancelled       uint64  `json:"rtp_lifecycle_cancelled"`
	RTPOriginalWriteAttempts    uint64  `json:"rtp_original_write_attempts"`
	RTPOriginalWriteSucceeded   uint64  `json:"rtp_original_write_succeeded"`
	RTPOriginalWriteFailed      uint64  `json:"rtp_original_write_failed"`
	RTPOriginalFaultInjected    uint64  `json:"rtp_original_fault_injected_drops"`
	RTPRetransmitWriteAttempts  uint64  `json:"rtp_retransmit_write_attempts"`
	RTPRetransmitWriteSucceeded uint64  `json:"rtp_retransmit_write_succeeded"`
	RTPRetransmitWriteFailed    uint64  `json:"rtp_retransmit_write_failed"`
	RTPRetransmitFaultInjected  uint64  `json:"rtp_retransmit_fault_injected_drops"`
	RTPLayerStepdowns           uint64  `json:"rtp_layer_stepdowns"`
	RTPSlowViewerTerminations   uint64  `json:"rtp_slow_viewer_terminations"`
	RTPQueueDepth               int     `json:"rtp_queue_depth"`
	RTPForwardWriteSamples      uint64  `json:"rtp_forward_write_samples"`
	RTPForwardWriteMeanNS       float64 `json:"rtp_forward_write_mean_ns"`
	RTPQueueWaitSamples         uint64  `json:"rtp_queue_wait_samples"`
	RTPQueueWaitMeanNS          float64 `json:"rtp_queue_wait_mean_ns"`
	rtpForwardWriteNanos        uint64  `json:"-"`
	rtpQueueWaitNanos           uint64  `json:"-"`
}

func (metrics *sfuForwardingMetrics) add(other sfuForwardingMetrics) {
	metrics.RTPIngressPackets += other.RTPIngressPackets
	metrics.RTPIngressPayloadBytes += other.RTPIngressPayloadBytes
	metrics.RTPFanoutConsidered += other.RTPFanoutConsidered
	metrics.RTPLayerFiltered += other.RTPLayerFiltered
	metrics.RTPInactiveFiltered += other.RTPInactiveFiltered
	metrics.RTPSourceSelectionFiltered += other.RTPSourceSelectionFiltered
	metrics.RTPKeyframeRecoveryFiltered += other.RTPKeyframeRecoveryFiltered
	metrics.RTPAdaptiveSourceFiltered += other.RTPAdaptiveSourceFiltered
	metrics.RTPQueueEnqueued += other.RTPQueueEnqueued
	metrics.RTPQueueDequeued += other.RTPQueueDequeued
	metrics.RTPForwardedPackets += other.RTPForwardedPackets
	metrics.RTPForwardedPayloadBytes += other.RTPForwardedPayloadBytes
	metrics.RTPQueueDrops += other.RTPQueueDrops
	metrics.RTPIntentionalShed += other.RTPIntentionalShed
	metrics.RTPQueueFullRejected += other.RTPQueueFullRejected
	metrics.RTPQueueEvicted += other.RTPQueueEvicted
	metrics.RTPStaleDisposed += other.RTPStaleDisposed
	metrics.RTPLifecycleCancelled += other.RTPLifecycleCancelled
	metrics.RTPOriginalWriteAttempts += other.RTPOriginalWriteAttempts
	metrics.RTPOriginalWriteSucceeded += other.RTPOriginalWriteSucceeded
	metrics.RTPOriginalWriteFailed += other.RTPOriginalWriteFailed
	metrics.RTPOriginalFaultInjected += other.RTPOriginalFaultInjected
	metrics.RTPRetransmitWriteAttempts += other.RTPRetransmitWriteAttempts
	metrics.RTPRetransmitWriteSucceeded += other.RTPRetransmitWriteSucceeded
	metrics.RTPRetransmitWriteFailed += other.RTPRetransmitWriteFailed
	metrics.RTPRetransmitFaultInjected += other.RTPRetransmitFaultInjected
	metrics.RTPLayerStepdowns += other.RTPLayerStepdowns
	metrics.RTPSlowViewerTerminations += other.RTPSlowViewerTerminations
	metrics.RTPQueueDepth += other.RTPQueueDepth
	metrics.RTPForwardWriteSamples += other.RTPForwardWriteSamples
	metrics.RTPQueueWaitSamples += other.RTPQueueWaitSamples
	metrics.rtpForwardWriteNanos += other.rtpForwardWriteNanos
	metrics.rtpQueueWaitNanos += other.rtpQueueWaitNanos
}

func (metrics *sfuForwardingMetrics) finish() {
	if metrics.RTPForwardWriteSamples > 0 {
		metrics.RTPForwardWriteMeanNS = float64(metrics.rtpForwardWriteNanos) / float64(metrics.RTPForwardWriteSamples)
	}
	if metrics.RTPQueueWaitSamples > 0 {
		metrics.RTPQueueWaitMeanNS = float64(metrics.rtpQueueWaitNanos) / float64(metrics.RTPQueueWaitSamples)
	}
}

func (router *sfuRouter) forwardingStats() sfuForwardingMetrics {
	if router == nil {
		return sfuForwardingMetrics{}
	}
	var queueDepth int
	var metrics sfuForwardingMetrics
	router.mu.RLock()
	for _, viewer := range router.viewers {
		for _, subscription := range viewer.subscriptions {
			if subscription.egressShard == nil {
				queueDepth += len(subscription.rtpQueue)
			}
			metricsFromSubscription(&metrics, subscription)
		}
	}
	for _, track := range router.tracks {
		if track == nil {
			continue
		}
		for _, shard := range track.egressShards {
			if shard != nil {
				queueDepth += len(shard.queue)
			}
		}
	}
	router.mu.RUnlock()

	metrics.RTPIngressPackets = router.rtpIngressPackets.Load()
	metrics.RTPIngressPayloadBytes = router.rtpIngressPayloadBytes.Load()
	metrics.RTPForwardedPackets = router.rtpForwarded.Load()
	metrics.RTPForwardedPayloadBytes = router.rtpForwardPayloadBytes.Load()
	metrics.RTPQueueDrops = router.rtpQueueDropped.Load()
	metrics.RTPIntentionalShed = router.rtpIntentionalShed.Load()
	metrics.RTPQueueDepth = queueDepth
	metrics.RTPForwardWriteSamples = router.rtpForwardSamples.Load()
	metrics.RTPQueueWaitSamples = router.rtpQueueWaitSamples.Load()
	metrics.rtpForwardWriteNanos = router.rtpForwardNanos.Load()
	metrics.rtpQueueWaitNanos = router.rtpQueueWaitNanos.Load()
	metrics.finish()
	return metrics
}

func metricsFromSubscription(metrics *sfuForwardingMetrics, subscription *sfuSubscription) {
	metrics.RTPFanoutConsidered += subscription.rtpFanoutConsidered.Load()
	metrics.RTPLayerFiltered += subscription.layerFiltered.Load()
	metrics.RTPInactiveFiltered += subscription.rtpInactiveFiltered.Load()
	metrics.RTPSourceSelectionFiltered += subscription.rtpSourceSelectionFiltered.Load()
	metrics.RTPKeyframeRecoveryFiltered += subscription.rtpKeyframeFiltered.Load()
	metrics.RTPAdaptiveSourceFiltered += subscription.rtpAdaptiveFiltered.Load()
	metrics.RTPQueueEnqueued += subscription.rtpQueueEnqueued.Load()
	metrics.RTPQueueDequeued += subscription.rtpQueueDequeued.Load()
	metrics.RTPQueueFullRejected += subscription.rtpQueueFullRejected.Load()
	metrics.RTPQueueEvicted += subscription.rtpQueueEvicted.Load()
	metrics.RTPStaleDisposed += subscription.rtpStaleDisposed.Load()
	metrics.RTPLifecycleCancelled += subscription.rtpLifecycleCancelled.Load()
	metrics.RTPOriginalWriteAttempts += subscription.rtpOriginalWriteAttempts.Load()
	metrics.RTPOriginalWriteSucceeded += subscription.rtpOriginalWriteSucceeded.Load()
	metrics.RTPOriginalWriteFailed += subscription.rtpOriginalWriteFailed.Load()
	metrics.RTPOriginalFaultInjected += subscription.rtpOriginalFaultInjected.Load()
	metrics.RTPRetransmitWriteAttempts += subscription.rtpRetransmitWriteAttempts.Load()
	metrics.RTPRetransmitWriteSucceeded += subscription.rtpRetransmitWriteSucceeded.Load()
	metrics.RTPRetransmitWriteFailed += subscription.rtpRetransmitWriteFailed.Load()
	metrics.RTPRetransmitFaultInjected += subscription.rtpRetransmitFaultInjected.Load()
	metrics.RTPLayerStepdowns += subscription.layerStepDowns.Load()
	metrics.RTPSlowViewerTerminations += subscription.slowViewerDrops.Load()
}

type sfuRoomStats struct {
	RoomID                 string                     `json:"room_id"`
	Publishers             int                        `json:"publishers"`
	Subscribers            int                        `json:"subscribers"`
	Tracks                 int                        `json:"tracks"`
	Subscriptions          int                        `json:"subscriptions"`
	ForwardingBySubscriber []sfuRTPForwardingSnapshot `json:"forwarding_by_subscriber,omitempty"`
	sfuForwardingMetrics
}

type sfuServerStats struct {
	RoomCount     int            `json:"active_rooms"`
	Publishers    int            `json:"publishers"`
	Subscribers   int            `json:"subscribers"`
	Tracks        int            `json:"tracks"`
	Subscriptions int            `json:"subscriptions"`
	Rooms         []sfuRoomStats `json:"rooms"`
	sfuForwardingMetrics
	ProcessCPUSeconds float64 `json:"process_cpu_seconds"`
	ProcessCPUError   string  `json:"process_cpu_error,omitempty"`
	ProcessHeapAlloc  uint64  `json:"process_heap_alloc_bytes"`
	ProcessGoroutines int     `json:"process_goroutines"`
}

func (server *m7hRemoteSFUServer) statsSnapshot() sfuServerStats {
	return server.statsSnapshotWithSubscriberDetails(false)
}

func (server *m7hRemoteSFUServer) statsSnapshotWithSubscriberDetails(includeSubscriberDetails bool) sfuServerStats {
	root := server.rootServer()
	var result sfuServerStats
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	result.ProcessHeapAlloc = memory.HeapAlloc
	result.ProcessGoroutines = runtime.NumGoroutine()
	if cpuSeconds, err := m7hProcessCPUSeconds(); err != nil {
		result.ProcessCPUError = err.Error()
	} else {
		result.ProcessCPUSeconds = cpuSeconds
	}
	if root.rooms == nil {
		result.RoomCount = 1
		server.mu.RLock()
		result.Publishers = len(server.publishers)
		result.Subscribers = len(server.viewers)
		server.mu.RUnlock()
		if server.router != nil {
			result.Tracks, _, result.Subscriptions, _ = server.router.counts()
			result.sfuForwardingMetrics = server.router.forwardingStats()
		}
		result.Rooms = []sfuRoomStats{{
			RoomID: server.roomID, Publishers: result.Publishers,
			Subscribers: result.Subscribers, Tracks: result.Tracks,
			Subscriptions: result.Subscriptions, sfuForwardingMetrics: result.sfuForwardingMetrics,
		}}
		if includeSubscriberDetails && server.router != nil {
			result.Rooms[0].ForwardingBySubscriber = server.router.forwardingSnapshots(server.roomID)
		}
		return result
	}

	names := root.rooms.listRooms()
	result.RoomCount = len(names)
	for _, name := range names {
		room, ok := root.rooms.getRoom(name)
		if !ok {
			continue
		}
		runtime, release, err := room.acquireRuntime()
		if err != nil {
			continue
		}
		runtime.mu.RLock()
		roomStats := sfuRoomStats{
			RoomID:      name,
			Publishers:  len(runtime.publishers),
			Subscribers: len(runtime.viewers),
		}
		runtime.mu.RUnlock()
		roomStats.Tracks, _, roomStats.Subscriptions, _ = runtime.router.counts()
		roomStats.sfuForwardingMetrics = runtime.router.forwardingStats()
		if includeSubscriberDetails {
			roomStats.ForwardingBySubscriber = runtime.router.forwardingSnapshots(name)
		}
		release()
		result.Publishers += roomStats.Publishers
		result.Subscribers += roomStats.Subscribers
		result.Tracks += roomStats.Tracks
		result.Subscriptions += roomStats.Subscriptions
		result.sfuForwardingMetrics.add(roomStats.sfuForwardingMetrics)
		result.Rooms = append(result.Rooms, roomStats)
	}
	result.sfuForwardingMetrics.finish()
	return result
}

func (server *m7hRemoteSFUServer) roomAdminHandler() http.Handler {
	root := server.rootServer()
	if root.admin == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeM7HJSONError(w, http.StatusServiceUnavailable, errors.New("room management is unavailable"))
		})
	}
	return root.admin.roomManagementOnly()
}

func writeRoomScopeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errSFURoomNotFound):
		writeM7HJSONError(w, http.StatusNotFound, err)
	case errors.Is(err, errSFUAuthNoKey),
		errors.Is(err, errSFUAuthMissingToken),
		errors.Is(err, errSFUAuthMalformed),
		errors.Is(err, errSFUAuthBadSignature),
		errors.Is(err, errSFUAuthExpired),
		errors.Is(err, errSFUAuthWrongRoom),
		errors.Is(err, errSFUAuthWrongRole),
		errors.Is(err, errSFUAuthWrongSubject):
		writeM7HJSONError(w, http.StatusUnauthorized, errors.New("invalid or expired token"))
	default:
		writeM7HJSONError(w, http.StatusServiceUnavailable, err)
	}
}
