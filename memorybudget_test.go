package main

import (
	"context"
	"math"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// newMemoryBudgetViewer builds one idle viewer the way the router
// does: a real Pion PeerConnection with a downtrack, a
// sfuSubscription with production queue sizes, and a nackWorker.
// No ICE/SDP/UDP is involved, so this runs in the VM.
func newMemoryBudgetViewer(t *testing.T, viewerID string) (*sfuSubscription, func()) {
	t.Helper()
	api := webrtc.NewAPI()
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}
	downTrack, err := webrtc.NewTrackLocalStaticRTP(codec, "video", "stream")
	if err != nil {
		t.Fatalf("NewTrackLocalStaticRTP: %v", err)
	}
	sender, err := peer.AddTrack(downTrack)
	if err != nil {
		t.Fatalf("AddTrack: %v", err)
	}
	source := &sfuPublishedTrack{packetCache: make(map[uint16]*rtp.Packet)}
	router := &sfuRouter{}
	subscription := &sfuSubscription{
		viewerID:        viewerID,
		source:          source,
		router:          router,
		h264Video:       true,
		downTrack:       downTrack,
		sender:          sender,
		active:          true,
		retransmittedAt: make(map[uint16]time.Time),
		rtpQueue:        make(chan queuedRTP, sfuRTPQueueSize),
		nackQueue:       make(chan queuedNACK, nackQueueSize),
	}
	startNACKWorker(t, router, subscription)
	cleanup := func() {
		close(subscription.rtpQueue)
		close(subscription.nackQueue)
		_ = peer.Close()
	}
	return subscription, cleanup
}

// heapAllocAfterGC returns HeapAlloc after a full GC, so the reading
// is the live heap, not garbage awaiting collection.
func heapAllocAfterGC() uint64 {
	runtime.GC()
	runtime.GC() // a sync.Pool keeps its contents through one collection
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	return memory.HeapAlloc
}

func medianUint64(values []uint64) uint64 {
	sorted := append([]uint64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

// leastSquaresSlope returns the slope of y against x (bytes per
// viewer when x is a viewer count).
func leastSquaresSlope(xs, ys []float64) float64 {
	var meanX, meanY float64
	for i := range xs {
		meanX += xs[i]
		meanY += ys[i]
	}
	meanX /= float64(len(xs))
	meanY /= float64(len(ys))
	var numerator, denominator float64
	for i := range xs {
		numerator += (xs[i] - meanX) * (ys[i] - meanY)
		denominator += (xs[i] - meanX) * (xs[i] - meanX)
	}
	return numerator / denominator
}

// TestPerViewerMemoryBudgetMeasured (5.10): measures HeapAlloc per
// viewer at object level — one idle viewer is a Pion PeerConnection
// plus a sfuSubscription with production queues — and enforces that
// the measured cost fits inside the budget formula's per-viewer
// estimate (500,000 B), so the formula's x2 multiplier is genuine
// headroom, not cover for an underestimate. The in-flight variant
// measures the same viewers with full 64-packet queues.
func TestPerViewerMemoryBudgetMeasured(t *testing.T) {
	steps := []int{0, 10, 20, 40}
	heaps := make([]uint64, len(steps))
	var subscriptions []*sfuSubscription
	var cleanups []func()
	defer func() {
		for _, cleanup := range cleanups {
			cleanup()
		}
	}()
	for i, want := range steps {
		for len(subscriptions) < want {
			id := len(subscriptions)
			subscription, cleanup := newMemoryBudgetViewer(t, "hami-sfu-viewer-mem-"+strconv.Itoa(id))
			subscriptions = append(subscriptions, subscription)
			cleanups = append(cleanups, cleanup)
		}
		samples := make([]uint64, 0, 3)
		for s := 0; s < 3; s++ {
			samples = append(samples, heapAllocAfterGC())
		}
		heaps[i] = medianUint64(samples)
		t.Logf("viewers=%d heapAlloc=%d bytes (median of 3 GC readings)", want, heaps[i])
	}
	xs := make([]float64, len(steps))
	ys := make([]float64, len(steps))
	for i := range steps {
		xs[i] = float64(steps[i])
		ys[i] = float64(heaps[i])
	}
	perViewer := leastSquaresSlope(xs, ys)
	t.Logf("measured per-viewer heap: %.0f bytes/viewer (least-squares slope over %v)", perViewer, steps)
	if perViewer > 500_000 {
		t.Fatalf("measured per-viewer heap %.0f bytes exceeds the 500,000 B estimate in defaultSFUHeapBudgetForViewers", perViewer)
	}
	measuredTotal := heaps[len(heaps)-1] - heaps[0]
	budget := defaultSFUHeapBudgetForViewers(steps[len(steps)-1])
	t.Logf("measured total for %d viewers: %d bytes; budget formula: %d bytes", steps[len(steps)-1], measuredTotal, budget)
	if uint64(measuredTotal) > budget {
		t.Fatalf("measured total heap %d bytes for %d viewers exceeds the budget formula %d bytes", measuredTotal, steps[len(steps)-1], budget)
	}

	// In-flight variant: fill every viewer's 64-packet queue with
	// 1200-byte video packets (shared payload, one copy per slot)
	// and measure the extra heap per viewer.
	payload := append([]byte{0x41, 0x9a}, make([]byte, 1198)...)
	now := time.Now()
	for _, subscription := range subscriptions {
		for i := 0; i < sfuRTPQueueSize; i++ {
			packet := &rtp.Packet{
				Header:  rtp.Header{SequenceNumber: uint16(2000 + i), Timestamp: 1000000},
				Payload: payload,
			}
			if _, err := subscription.enqueueRTP(packet, layerDelta, now); err != nil {
				t.Fatalf("enqueueRTP: %v", err)
			}
		}
	}
	samples := make([]uint64, 0, 3)
	for s := 0; s < 3; s++ {
		samples = append(samples, heapAllocAfterGC())
	}
	fullHeap := medianUint64(samples)
	inFlightDelta := int64(fullHeap) - int64(heaps[len(heaps)-1])
	if inFlightDelta < 0 {
		inFlightDelta = 0
	}
	inFlightPerViewer := float64(inFlightDelta) / float64(len(subscriptions))
	t.Logf("in-flight: full queues add %.0f bytes/viewer (heap %d -> %d)", inFlightPerViewer, heaps[len(heaps)-1], fullHeap)
	if inFlightPerViewer > 500_000 {
		t.Fatalf("in-flight queue cost %.0f bytes/viewer exceeds the 500,000 B estimate", inFlightPerViewer)
	}
}

// TestServeViewerKeepsNoPrivatePacketHistory: serve viewers are repaired from
// the publisher track's shared packet cache, so sending media to a connected
// viewer must not retain a private copy of the recent packets. Pion's default
// NACK responder keeps 1,024 copies, about 1.5 MB, per video sender.
func TestServeViewerKeepsNoPrivatePacketHistory(t *testing.T) {
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatalf("loopbackSettings: %v", err)
	}
	serverAPI, err := newServeSFUAPI(settings)
	if err != nil {
		t.Fatalf("newServeSFUAPI: %v", err)
	}
	clientAPI, err := newLocalSFULightAPI(settings)
	if err != nil {
		t.Fatalf("newLocalSFULightAPI: %v", err)
	}
	server, err := serverAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create server peer: %v", err)
	}
	defer func() { _ = server.Close() }()
	client, err := clientAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create client peer: %v", err)
	}
	defer func() { _ = client.Close() }()
	client.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, readErr := track.ReadRTP(); readErr != nil {
				return
			}
		}
	})
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "stream",
	)
	if err != nil {
		t.Fatalf("create track: %v", err)
	}
	sender, err := server.AddTrack(track)
	if err != nil {
		t.Fatalf("add track: %v", err)
	}
	drainRTCP(sender)
	negotiate := func(from, to *webrtc.PeerConnection, create func() (webrtc.SessionDescription, error)) {
		t.Helper()
		description, createErr := create()
		if createErr != nil {
			t.Fatalf("create description: %v", createErr)
		}
		gathered := webrtc.GatheringCompletePromise(from)
		if setErr := from.SetLocalDescription(description); setErr != nil {
			t.Fatalf("set local description: %v", setErr)
		}
		<-gathered
		if setErr := to.SetRemoteDescription(*from.LocalDescription()); setErr != nil {
			t.Fatalf("set remote description: %v", setErr)
		}
	}
	negotiate(server, client, func() (webrtc.SessionDescription, error) { return server.CreateOffer(nil) })
	negotiate(client, server, func() (webrtc.SessionDescription, error) { return client.CreateAnswer(nil) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := waitForConnected(ctx, server, client); err != nil {
		t.Fatal(err)
	}

	payload := make([]byte, 1200)
	payload[0] = 0x41
	send := func(first, count int) {
		t.Helper()
		for sequence := first; sequence < first+count; sequence++ {
			if writeErr := track.WriteRTP(&rtp.Packet{
				Header:  rtp.Header{Version: 2, SequenceNumber: uint16(sequence)},
				Payload: payload,
			}); writeErr != nil {
				t.Fatalf("write RTP: %v", writeErr)
			}
			if sequence%64 == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}
	send(0, 16)
	before := heapAllocAfterGC()
	send(16, 1100)
	after := heapAllocAfterGC()
	const limit = 512 << 10
	if after > before+limit {
		t.Fatalf("viewer retained %d bytes after 1,100 packets, want at most %d", after-before, limit)
	}
}

// TestSubscriptionHoldsNoUnusedNACKRoutes: only adaptive viewers rewrite
// sequence numbers, so other viewers must not carry the route table.
func TestSubscriptionHoldsNoUnusedNACKRoutes(t *testing.T) {
	const limit = 2048
	if size := unsafe.Sizeof(sfuSubscription{}); size > limit {
		t.Fatalf("sfuSubscription is %d bytes, want at most %d", size, limit)
	}
}

// A viewer's server-side peer only sends. It must negotiate exactly what the
// publisher's peer does, without the three goroutines that serve received
// media: one of them wakes ten times per second for every viewer.
func TestServeViewerPeerDoesNoReceiverWork(t *testing.T) {
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	server := &m7hRemoteSFUServer{apis: make([]*webrtc.API, 1)}
	if err := server.setServeAPIs(settings); err != nil {
		t.Fatal(err)
	}
	client, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err := client.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	offer, err := client.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	const peers = 10
	var answers [2]string
	var goroutines [2]int
	for i, api := range []*webrtc.API{server.apis[0], server.viewerAPI} {
		before := runtime.NumGoroutine()
		opened := make([]*webrtc.PeerConnection, peers)
		for n := range opened {
			if opened[n], err = api.NewPeerConnection(webrtc.Configuration{}); err != nil {
				t.Fatal(err)
			}
			for _, mime := range []string{webrtc.MimeTypeH264, webrtc.MimeTypeOpus} {
				track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: mime}, mime, "stream")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := opened[n].AddTrack(track); err != nil {
					t.Fatal(err)
				}
			}
			if err := opened[n].SetRemoteDescription(offer); err != nil {
				t.Fatal(err)
			}
		}
		answer, err := opened[0].CreateAnswer(nil)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(answer.SDP, "\r\n")
		sort.Strings(lines) // Pion lists extensions in any order
		for _, line := range lines {
			if regexp.MustCompile("^(m=|a=(rtpmap|fmtp|rtcp-fb|extmap|sendonly|sendrecv|inactive))").MatchString(line) {
				answers[i] += line + "\n"
			}
		}
		goroutines[i] = runtime.NumGoroutine() - before
		for _, peer := range opened {
			_ = peer.Close()
		}
		waitFor(t, "the peers to close", func() bool { return runtime.NumGoroutine() <= before })
	}
	if answers[0] != answers[1] || !strings.Contains(answers[0], "transport-cc") {
		t.Errorf("the viewer peer negotiates\n%s\nwant\n%s", answers[1], answers[0])
	}
	if saved := float64(goroutines[0]-goroutines[1]) / peers; math.Round(saved) != 3 {
		t.Errorf("%d viewer peers have %d goroutines, and %d publisher peers have %d; want 3 fewer for each",
			peers, goroutines[1], peers, goroutines[0])
	}
}
