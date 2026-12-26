package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestRetransmitWindowDrivesCacheHorizon (4.3): the packet-cache
// horizon is the single retransmit window (time), not the packet
// count. The same age boundary holds at 6 packets/s and at 187
// packets/s — only the cached COUNT differs — and the boundary moves
// when the single value moves.
func TestRetransmitWindowDrivesCacheHorizon(t *testing.T) {
	origWindow := sfuRetransmitWindow
	defer func() { sfuRetransmitWindow = origWindow }()
	sfuRetransmitWindow = 500 * time.Millisecond

	// 6 packets/s: one packet every ~166 ms.
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	track := &sfuPublishedTrack{
		packetCache: make(map[uint16]*rtp.Packet),
		packetClock: func() time.Time { return now },
	}
	remember := func(sequence uint16) {
		track.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: sequence},
			Payload: []byte{0x41, 0x9a},
		}, layerDelta)
	}
	remember(1) // T+0
	now = now.Add(499 * time.Millisecond)
	remember(2) // T+499ms: seq 1 is 499 ms old, inside the window.
	if _, missing := track.cachedPackets([]uint16{1}); len(missing) != 0 {
		t.Fatalf("6 pkt/s: sequence 1 evicted at age 499 ms, inside the 500 ms window")
	}
	now = now.Add(2 * time.Millisecond)
	remember(3) // T+501ms: seq 1 is 501 ms old, past the window.
	if _, missing := track.cachedPackets([]uint16{1}); len(missing) != 1 {
		t.Fatal("6 pkt/s: sequence 1 must be evicted at age 501 ms, past the 500 ms window")
	}
	if packets, missing := track.cachedPackets([]uint16{2, 3}); len(packets) != 2 || len(missing) != 0 {
		t.Fatalf("6 pkt/s: sequences 2,3 = %d packets, missing %v, want both cached", len(packets), missing)
	}

	// 187 packets/s: one packet every ~5.35 ms. 100 packets span
	// ~535 ms, so the first 7 (older than 500 ms at the end) are
	// evicted and the remaining 93 stay — same age boundary, very
	// different count.
	now = time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	fast := &sfuPublishedTrack{
		packetCache: make(map[uint16]*rtp.Packet),
		packetClock: func() time.Time { return now },
	}
	interval := 5350 * time.Microsecond // ~187 packets/s
	for sequence := uint16(1); sequence <= 100; sequence++ {
		fast.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: sequence},
			Payload: []byte{0x41, 0x9a},
		}, layerDelta)
		now = now.Add(interval)
	}
	if _, missing := fast.cachedPackets([]uint16{7}); len(missing) != 1 {
		t.Fatal("187 pkt/s: sequence 7 (age ~503 ms) must be evicted past the window")
	}
	if packets, missing := fast.cachedPackets([]uint16{8}); len(packets) != 1 || len(missing) != 0 {
		t.Fatal("187 pkt/s: sequence 8 (age ~498 ms) must still be cached inside the window")
	}
	if got := fast.packetCachePackets.Load(); got != 93 {
		t.Fatalf("187 pkt/s: cached packets = %d, want 93 (100 remembered, 7 expired)", got)
	}

	// The boundary moves with the single value: at 200 ms, a packet
	// is kept at 199 ms and gone at 201 ms.
	sfuRetransmitWindow = 200 * time.Millisecond
	now = time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	short := &sfuPublishedTrack{
		packetCache: make(map[uint16]*rtp.Packet),
		packetClock: func() time.Time { return now },
	}
	short.rememberPacket(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 1},
		Payload: []byte{0x41, 0x9a},
	}, layerDelta)
	now = now.Add(199 * time.Millisecond)
	short.rememberPacket(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 2},
		Payload: []byte{0x41, 0x9a},
	}, layerDelta)
	if _, missing := short.cachedPackets([]uint16{1}); len(missing) != 0 {
		t.Fatal("200 ms window: sequence 1 evicted at age 199 ms")
	}
	now = now.Add(2 * time.Millisecond)
	short.rememberPacket(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 3},
		Payload: []byte{0x41, 0x9a},
	}, layerDelta)
	if _, missing := short.cachedPackets([]uint16{1}); len(missing) != 1 {
		t.Fatal("200 ms window: sequence 1 must be evicted at age 201 ms")
	}
}

func TestPacketCacheRefreshMaintainsReceiptOrderAcrossSequenceWrap(t *testing.T) {
	origWindow := sfuRetransmitWindow
	defer func() { sfuRetransmitWindow = origWindow }()
	sfuRetransmitWindow = 500 * time.Millisecond

	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	track := &sfuPublishedTrack{
		packetCache: make(map[uint16]*rtp.Packet),
		packetClock: func() time.Time { return now },
	}
	remember := func(sequence uint16, payload []byte) {
		track.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: sequence},
			Payload: payload,
		}, layerDelta)
	}

	remember(65535, []byte{1})
	now = now.Add(100 * time.Millisecond)
	remember(0, []byte{2})
	now = now.Add(300 * time.Millisecond)
	remember(65535, []byte{3, 4, 5})

	if got := track.packetCachePackets.Load(); got != 2 {
		t.Fatalf("cached packets after duplicate refresh = %d, want 2", got)
	}
	if got := track.packetCachePayloadBytes.Load(); got != 4 {
		t.Fatalf("cached payload bytes after duplicate refresh = %d, want 4", got)
	}

	now = now.Add(201 * time.Millisecond)
	packets, missing := track.cachedPackets([]uint16{0, 65535})
	if len(missing) != 1 || missing[0] != 0 {
		t.Fatalf("expired sequences = %v, want [0]", missing)
	}
	if got := track.packetCachePackets.Load(); got != 1 {
		t.Fatalf("cached packets after expiration = %d, want 1", got)
	}
	if got := track.packetCachePayloadBytes.Load(); got != 3 {
		t.Fatalf("cached payload bytes after expiration = %d, want 3", got)
	}

	packets, missing = track.cachedPackets([]uint16{65535})
	if len(missing) != 0 || len(packets) != 1 {
		t.Fatalf("refreshed sequence 65535: packets=%d missing=%v, want one packet", len(packets), missing)
	}
	if got := packets[0].Payload; len(got) != 3 || got[0] != 3 {
		t.Fatalf("refreshed payload = %v, want [3 4 5]", got)
	}
}

func TestPacketCacheRefreshMovesEntryToEvictionTail(t *testing.T) {
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	track := &sfuPublishedTrack{
		packetCache: make(map[uint16]*rtp.Packet),
		packetClock: func() time.Time { return now },
	}
	remember := func(sequence uint16, payload []byte) {
		track.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: sequence},
			Payload: payload,
		}, layerDelta)
	}

	for sequence := uint16(0); sequence < uint16(len(track.packetOrder)); sequence++ {
		remember(sequence, []byte{1})
	}
	now = now.Add(time.Millisecond)
	remember(0, []byte{2, 3, 4})
	remember(uint16(len(track.packetOrder)), []byte{5})

	if _, exists := track.packetCache[0]; !exists {
		t.Fatal("refreshed sequence 0 was evicted instead of the oldest receipt")
	}
	if _, exists := track.packetCache[1]; exists {
		t.Fatal("sequence 1 should be evicted as the oldest receipt")
	}
	if got := track.packetCachePackets.Load(); got != int64(len(track.packetOrder)) {
		t.Fatalf("cached packets = %d, want %d", got, len(track.packetOrder))
	}
	if got := track.packetCachePayloadBytes.Load(); got != int64(len(track.packetOrder))+2 {
		t.Fatalf("cached payload bytes = %d, want %d", got, len(track.packetOrder)+2)
	}
}

// TestRetransmitWindowDrivesNACKAggregation (4.3): the NACK dedup
// window is the same single value — a retransmit inside the window is
// skipped as a duplicate, past it the sequence is fresh again.
func TestRetransmitWindowDrivesNACKAggregation(t *testing.T) {
	origWindow := sfuRetransmitWindow
	defer func() { sfuRetransmitWindow = origWindow }()
	sfuRetransmitWindow = 200 * time.Millisecond
	now := time.Now()
	retransmittedAt := map[uint16]time.Time{100: now}
	pairs := rtcp.NackPairsFromSequenceNumbers([]uint16{100})
	fresh, duplicates, _ := selectNACKSequences(pairs, 200, retransmittedAt, sfuRetransmitWindow, now.Add(199*time.Millisecond))
	if len(fresh) != 0 || duplicates != 1 {
		t.Fatalf("inside window: fresh=%v duplicates=%d, want none and 1", fresh, duplicates)
	}
	fresh, _, _ = selectNACKSequences(pairs, 200, retransmittedAt, sfuRetransmitWindow, now.Add(201*time.Millisecond))
	if len(fresh) != 1 || fresh[0] != 100 {
		t.Fatalf("past window: fresh=%v, want [100]", fresh)
	}
}

// TestRetransmitWindowDrivesQueueAge (4.3): the queue-age drop is the
// same single value — a packet aged inside the window forwards, past
// it the packet is shed as stale and marks keyframe recovery.
func TestRetransmitWindowDrivesQueueAge(t *testing.T) {
	origWindow := sfuRetransmitWindow
	defer func() { sfuRetransmitWindow = origWindow }()
	sfuRetransmitWindow = 200 * time.Millisecond
	router := &sfuRouter{}
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}
	downTrack, err := webrtc.NewTrackLocalStaticRTP(codec, "video", "stream")
	if err != nil {
		t.Fatalf("NewTrackLocalStaticRTP: %v", err)
	}
	subscription := &sfuSubscription{active: true, h264Video: true, downTrack: downTrack}
	now := time.Now()
	router.forwardQueuedRTP(subscription, queuedRTP{
		packet:     &rtp.Packet{Payload: []byte{0x41, 0x80}},
		enqueuedAt: now.Add(-199 * time.Millisecond),
		layer:      layerDelta,
	})
	if got := subscription.rtpWriteSucceeded.Load(); got != 1 {
		t.Fatalf("inside window: writes = %d, want 1 (packet must forward)", got)
	}
	router.forwardQueuedRTP(subscription, queuedRTP{
		packet:     &rtp.Packet{Payload: []byte{0x41, 0x80}},
		enqueuedAt: now.Add(-201 * time.Millisecond),
		layer:      layerDelta,
	})
	if got := subscription.rtpWriteSucceeded.Load(); got != 1 {
		t.Fatalf("past window: writes = %d, want 1 (stale packet must not forward)", got)
	}
	if subscription.keyframeNeededAt.Load() == 0 {
		t.Fatal("past window: stale packet must mark keyframe recovery")
	}
	if got := router.rtpQueueDropped.Load(); got != 1 {
		t.Fatalf("past window: queue drops = %d, want 1", got)
	}
}

// TestNACKRepairsLostRetransmission: when a retransmission is itself lost the
// viewer NACKs the sequence again, and the shared cache must resend it while
// the packet is still inside the retransmit window. A repeat that arrives
// before the previous resend could have landed stays a duplicate.
func TestNACKRepairsLostRetransmission(t *testing.T) {
	router, subscription, viewerSSRC, cleanup := newFaultInjectionRouter(t, nil)
	defer cleanup()
	resent := 0
	subscription.writeRTPOverride = func(*rtp.Packet) error { resent++; return nil }
	subscription.source.rememberPacket(&rtp.Packet{
		Header:  rtp.Header{Version: 2, SequenceNumber: 10},
		Payload: []byte{0x41, 0x01},
	}, layerDelta)
	nackAfter := func(sinceLastResend time.Duration) int {
		t.Helper()
		before := resent
		if sinceLastResend > 0 {
			subscription.retransmittedAt[10] = time.Now().Add(-sinceLastResend)
		}
		if err := router.handleNACK(subscription, &rtcp.TransportLayerNack{
			MediaSSRC: viewerSSRC,
			Nacks:     []rtcp.NackPair{{PacketID: 10}},
		}); err != nil {
			t.Fatalf("handleNACK: %v", err)
		}
		return resent - before
	}
	if got := nackAfter(0); got != 1 {
		t.Fatalf("first NACK resent %d packets, want 1", got)
	}
	if got := nackAfter(5 * time.Millisecond); got != 0 {
		t.Fatalf("immediate repeat resent %d packets, want 0", got)
	}
	if got := nackAfter(100 * time.Millisecond); got != 1 {
		t.Fatalf("NACK after a lost resend resent %d packets, want 1", got)
	}
	// With a known round trip, a repeat inside it is a duplicate.
	subscription.rttMs.Store(200)
	subscription.rttKnown.Store(true)
	if got := nackAfter(150 * time.Millisecond); got != 0 {
		t.Fatalf("repeat inside the round trip resent %d packets, want 0", got)
	}
	if got := nackAfter(210 * time.Millisecond); got != 1 {
		t.Fatalf("repeat after the round trip resent %d packets, want 1", got)
	}
}

// TestSharedCacheRepairsLongRoundTrip: a viewer whose NACK takes longer than
// the 500 ms retransmit window to arrive (satellite, congested mobile) is still
// repaired from the registered track's bounded shared history.
func TestSharedCacheRepairsLongRoundTrip(t *testing.T) {
	router, subscription, viewerSSRC, cleanup := newFaultInjectionRouter(t, nil)
	defer cleanup()
	resent := 0
	subscription.writeRTPOverride = func(*rtp.Packet) error { resent++; return nil }
	source := subscription.source
	source.packetHistory = sfuPacketHistoryWindow
	remember := func(sequence uint16, age time.Duration) {
		source.packetClock = func() time.Time { return time.Now().Add(-age) }
		source.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{Version: 2, SequenceNumber: sequence},
			Payload: []byte{0x41, 0x01},
		}, layerDelta)
		source.packetClock = nil
	}
	nack := func(sequence uint16) int {
		t.Helper()
		before := resent
		if err := router.handleNACK(subscription, &rtcp.TransportLayerNack{
			MediaSSRC: viewerSSRC,
			Nacks:     []rtcp.NackPair{{PacketID: sequence}},
		}); err != nil && sequence == 11 {
			t.Fatalf("handleNACK: %v", err)
		}
		return resent - before
	}
	remember(10, sfuPacketHistoryWindow+time.Second)
	remember(11, 900*time.Millisecond)
	if got := nack(11); got != 1 {
		t.Fatalf("NACK 900 ms after the packet resent %d packets, want 1", got)
	}
	if got := nack(10); got != 0 {
		t.Fatalf("packet older than the shared history was resent %d times, want 0", got)
	}
}

// TestServeRoomsSendRedundantNACKRepair: serve rooms send the first repair of
// a packet twice. With a single copy, losing the repair costs another NACK round trip, which
// Chrome shows as a short freeze. Other modes keep a single copy.
func TestServeRoomsSendRedundantNACKRepair(t *testing.T) {
	for _, redundant := range []bool{false, true} {
		root := &m7hRemoteSFUServer{
			auth:                testSFUAuthVerifier(t),
			apis:                []*webrtc.API{webrtc.NewAPI()},
			redundantNACKRepair: redundant,
		}
		profile, err := loadProfileConfig("")
		if err != nil {
			t.Fatalf("load profile: %v", err)
		}
		if err := root.initializeRooms(root.auth.room, 1, profile); err != nil {
			t.Fatalf("initialize rooms: %v", err)
		}
		runtime, release, err := root.acquireRoom(root.auth.room)
		if err != nil {
			t.Fatalf("acquire room: %v", err)
		}
		_, subscription, viewerSSRC, cleanup := newFaultInjectionRouter(t, nil)
		var written []uint16
		subscription.writeRTPOverride = func(packet *rtp.Packet) error {
			written = append(written, packet.SequenceNumber)
			return nil
		}
		subscription.source.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{Version: 2, SequenceNumber: 10},
			Payload: []byte{0x41, 0x01},
		}, layerDelta)
		if err := runtime.router.handleNACK(subscription, &rtcp.TransportLayerNack{
			MediaSSRC: viewerSSRC,
			Nacks:     []rtcp.NackPair{{PacketID: 10}},
		}); err != nil {
			t.Fatalf("handleNACK: %v", err)
		}
		want := []uint16{10}
		if redundant {
			want = []uint16{10, 10}
		}
		if !reflect.DeepEqual(written, want) {
			t.Fatalf("redundant=%t: repairs written = %v, want %v", redundant, written, want)
		}
		// Later repairs of the same packet go out once, so a client that
		// repeats its NACK inside a long round trip cannot double them all.
		written = nil
		subscription.retransmittedAt[10] = time.Now().Add(-100 * time.Millisecond)
		if err := runtime.router.handleNACK(subscription, &rtcp.TransportLayerNack{
			MediaSSRC: viewerSSRC,
			Nacks:     []rtcp.NackPair{{PacketID: 10}},
		}); err != nil {
			t.Fatalf("repeated handleNACK: %v", err)
		}
		if !reflect.DeepEqual(written, []uint16{10}) {
			t.Fatalf("redundant=%t: repeated repairs = %v, want [10]", redundant, written)
		}
		cleanup()
		release()
		if err := root.closeRooms(); err != nil {
			t.Fatalf("close rooms: %v", err)
		}
	}
}

// Chrome does not wait for the repair of a keyframe's parameter sets. It decodes
// the rest of the keyframe, fails, and stands still until the next keyframe.
func TestParameterSetsAreSentTwice(t *testing.T) {
	for _, test := range []struct {
		name            string
		redundant, h264 bool
		payload         []byte
		layer           packetLayer
		want            int
	}{
		{"aggregated", true, true, []byte{0x78, 0, 1, 0x67, 0, 1, 0x68}, layerBase, 2},
		{"picture parameters", true, true, []byte{0x68, 1}, layerBase, 2},
		{"keyframe", true, true, []byte{0x65, 0x80}, layerKey, 1},
		{"other frame", true, true, []byte{0x41, 0x80}, layerDelta, 1},
		{"sound", true, false, []byte{0x68, 1}, layerBase, 1},
		{"other modes", false, true, []byte{0x68, 1}, layerBase, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var written []*rtp.Packet
			source := recoveryTestSource("track")
			router := &sfuRouter{redundantNACKRepair: test.redundant}
			subscription := recoveryTestSubscription(router, source, func(packet *rtp.Packet) error {
				written = append(written, packet.Clone())
				if len(written) > 1 {
					return errors.New("the copy is lost")
				}
				return nil
			})
			subscription.h264Video, subscription.sequenceSkip = test.h264, 7
			router.forwardQueuedRTP(subscription, queuedRTP{
				packet: recoveryTestPacket(3, false, test.payload...), layer: test.layer, enqueuedAt: time.Now(), source: source,
			})
			if router.rtpForwarded.Load() != 1 || router.rtpDropped.Load() != 0 {
				t.Errorf("one packet counts as %d forwarded and %d dropped", router.rtpForwarded.Load(), router.rtpDropped.Load())
			}
			if len(written) != test.want || !reflect.DeepEqual(written[0], written[len(written)-1]) || written[0].SequenceNumber != 65532 {
				t.Fatalf("written = %v, want %d equal copies with number 65532", written, test.want)
			}
		})
	}
}

// TestAdaptiveNACKRoutesCoverSharedHistory: an adaptive viewer's sequence
// numbers are rewritten, so a repair needs the route to the source packet.
// Routes must live as long as the packets they point to, in time and count.
func TestAdaptiveNACKRoutesCoverSharedHistory(t *testing.T) {
	const offset, timestampOffset, first = 1000, 9000, 100
	const age = 900 * time.Millisecond
	setup := func(t *testing.T, packets int) (func(uint16) []rtp.Packet, *sfuSubscription) {
		router, subscription, viewerSSRC, cleanup := newFaultInjectionRouter(t, nil)
		t.Cleanup(cleanup)
		source := subscription.source
		source.key = sfuTrackKey{PublisherID: "publisher", TrackID: "camera", Layer: "top"}
		source.packetHistory = sfuPacketHistoryWindow
		subscription.adaptiveSourceMode.Store(true)
		subscription.activeSource.Store(source)
		subscription.rtpSequenceOffsets = map[sfuTrackKey]uint16{source.key: offset}
		subscription.rtpTimestampOffsets = map[sfuTrackKey]uint32{source.key: timestampOffset}
		sentAt := time.Now().Add(-age)
		source.packetClock = func() time.Time { return sentAt }
		for index := range packets {
			sequence := uint16(first + index)
			packet := &rtp.Packet{
				Header:  rtp.Header{Version: 2, SequenceNumber: sequence, Timestamp: 1},
				Payload: []byte{0x41, 0x01},
			}
			source.rememberPacket(packet, layerDelta)
			sent := *packet
			if !subscription.prepareAdaptivePacket(source, &sent, sequence, sentAt) {
				t.Fatalf("packet %d was not prepared", sequence)
			}
			subscription.recordAdaptiveOutput(source, sequence, &sent)
		}
		source.packetClock = nil
		var written []rtp.Packet
		subscription.writeRTPOverride = func(packet *rtp.Packet) error {
			written = append(written, *packet)
			return nil
		}
		return func(sequence uint16) []rtp.Packet {
			written = nil
			if err := router.handleNACK(subscription, &rtcp.TransportLayerNack{
				MediaSSRC: viewerSSRC,
				Nacks:     []rtcp.NackPair{{PacketID: sequence}},
			}); err != nil {
				t.Fatalf("handleNACK: %v", err)
			}
			return written
		}, subscription
	}
	for _, packets := range []int{2, 800} {
		nack, _ := setup(t, packets)
		got := nack(first + offset)
		if len(got) != 1 {
			t.Fatalf("%d packets sent: NACK after %s resent %d packets, want 1", packets, age, len(got))
		}
		if got[0].SequenceNumber != first+offset || got[0].Timestamp != 1+timestampOffset {
			t.Fatalf("resent sequence=%d timestamp=%d, want the rewritten %d and %d",
				got[0].SequenceNumber, got[0].Timestamp, first+offset, 1+timestampOffset)
		}
	}
	// A measured round trip sets a playout deadline inside the history the
	// track really keeps, so a long but usable round trip is still repaired.
	nack, subscription := setup(t, 2)
	subscription.rttMs.Store(600)
	subscription.rttKnown.Store(true)
	if got := nack(first + offset); len(got) != 1 {
		t.Fatalf("600 ms round trip: packet inside the shared history was resent %d times, want 1", len(got))
	}
	if subscription.keyframeNeededAt.Load() != 0 {
		t.Fatal("repairable packet started keyframe recovery")
	}
	// Past that deadline the packet is not resent and a keyframe is needed.
	nack, subscription = setup(t, 2)
	subscription.rttMs.Store(3000)
	subscription.rttKnown.Store(true)
	if got := nack(first + offset); len(got) != 0 {
		t.Fatalf("packet past its playout deadline was resent %d times, want 0", len(got))
	}
	if subscription.keyframeNeededAt.Load() == 0 {
		t.Fatal("packet past its playout deadline did not start keyframe recovery")
	}
}

func recoveryTestPacket(sequence uint16, marker bool, payload ...byte) *rtp.Packet {
	return &rtp.Packet{
		Header:  rtp.Header{Version: 2, SequenceNumber: sequence, Timestamp: uint32(sequence) * 3000, Marker: marker},
		Payload: payload,
	}
}

// recoveryTestSource is a video track whose upstream feedback the test reads.
// startNACKWorker runs a viewer's worker. The test must stop the viewer, in a
// defer or a later Cleanup. The next test then starts after the worker has
// ended: some tests change settings that it reads.
func startNACKWorker(t *testing.T, router *sfuRouter, subscription *sfuSubscription) {
	t.Helper()
	stopped := make(chan struct{})
	t.Cleanup(func() { <-stopped })
	go func() {
		defer close(stopped)
		router.nackWorker(subscription)
	}()
}

func recoveryTestSource(trackID string) *sfuPublishedTrack {
	source := &sfuPublishedTrack{
		key: sfuTrackKey{PublisherID: "publisher", TrackID: trackID}, kind: "video",
		remote: &webrtc.TrackRemote{}, publisherPeer: &webrtc.PeerConnection{},
		packetCache: map[uint16]*rtp.Packet{}, packetHistory: sfuPacketHistoryWindow,
		upstreamQueue: make(chan upstreamFeedback, 16),
	}
	source.upstreamWriterOnce.Do(func() {})
	return source
}

func recoveryTestSubscription(router *sfuRouter, source *sfuPublishedTrack, write func(*rtp.Packet) error) *sfuSubscription {
	subscription := &sfuSubscription{
		viewerID: "viewer", key: source.key, source: source, router: router, active: true, h264Video: true,
		retransmittedAt: map[uint16]time.Time{}, rtpQueue: make(chan queuedRTP, sfuRTPQueueSize),
		nackQueue: make(chan queuedNACK, 1), writeRTPOverride: write,
	}
	subscription.setMaxLayer(layerDelta)
	return subscription
}

// A viewer whose video is withheld must keep asking for a keyframe. Its first
// request may have been suppressed because another viewer had just asked.
func TestWithheldVideoRequestsKeyframeAgain(t *testing.T) {
	router := &sfuRouter{}
	source := recoveryTestSource("camera")
	subscription := recoveryTestSubscription(router, source, func(*rtp.Packet) error { return nil })
	source.recoveryKeyframeAt.Store(monotonicNanos(time.Now())) // another viewer's request
	subscription.markNeedsKeyframe()
	router.requestRecoveryKeyframe(subscription)
	forward := func(sequence uint16) {
		router.forwardQueuedRTP(subscription, queuedRTP{
			packet: recoveryTestPacket(sequence, true, 0x41, 1), layer: layerDelta, enqueuedAt: time.Now(), source: source,
		})
	}
	forward(1)
	if got := len(source.upstreamQueue); got != 0 {
		t.Fatalf("%d keyframe requests inside the one-second limit, want 0", got)
	}
	source.recoveryKeyframeAt.Store(monotonicNanos(time.Now().Add(-time.Second)))
	forward(2)
	forward(3)
	if got := len(source.upstreamQueue); got != 1 {
		t.Fatalf("%d keyframe requests after the limit passed, want 1", got)
	}
}

// A viewer that was stepped down has its deltas filtered before the worker that
// repeats requests, so the filter must repeat them.
func TestSteppedDownViewerRequestsKeyframeAgain(t *testing.T) {
	router := &sfuRouter{}
	source := recoveryTestSource("camera")
	subscription := recoveryTestSubscription(router, source, nil)
	subscription.markNeedsKeyframe()
	for i := 0; i < slowViewerStepDownStrikes; i++ {
		subscription.recordQueueFullDrop()
	}
	delta := func() {
		router.enqueueRTPFromSource(subscription, source, recoveryTestPacket(1, true, 0x41, 1), layerDelta, time.Now())
	}
	delta()
	if got := len(source.upstreamQueue); got != 1 {
		t.Fatalf("%d keyframe requests while the viewer waits for one, want 1", got)
	}
	subscription.completeKeyframeRecovery()
	source.recoveryKeyframeAt.Store(0)
	delta()
	if got := len(source.upstreamQueue); got != 1 {
		t.Fatalf("%d keyframe requests after the viewer got its keyframe, want still 1", got)
	}
}

// The hidden layer's packets are not sent to the viewer, so they must not hide
// that its queue is full.
func TestStalledSimulcastViewerStepsDown(t *testing.T) {
	middle, top, subscription, _ := adaptiveRecoveryFixture(nil)
	subscription.rtpQueue = make(chan queuedRTP, 4) // nobody reads it
	for i := uint16(0); i < 4+slowViewerStepDownStrikes; i++ {
		for _, source := range []*sfuPublishedTrack{middle, top} {
			subscription.router.enqueueRTPFromSource(subscription, source, recoveryTestPacket(i, true, 0x41, 1), layerDelta, time.Now())
		}
	}
	if got := subscription.layerStepDowns.Load(); got != 1 {
		t.Fatalf("a stalled viewer stepped down %d times, want 1", got)
	}
}

func TestViewerRecoveryRequestsKeyframeFromEveryTrack(t *testing.T) {
	router := &sfuRouter{viewers: map[string]*sfuViewer{}}
	viewer := &sfuViewer{subscriptions: map[sfuTrackKey]*sfuSubscription{}}
	router.viewers["viewer"] = viewer
	camera, screen := recoveryTestSource("camera"), recoveryTestSource("screen")
	for _, source := range []*sfuPublishedTrack{camera, screen} {
		viewer.subscriptions[source.key] = recoveryTestSubscription(router, source, nil)
	}
	if err := router.requestViewerRenditionRecovery("viewer", []sfuTrackKey{camera.key, screen.key}); err != nil {
		t.Fatal(err)
	}
	if len(camera.upstreamQueue) != 1 || len(screen.upstreamQueue) != 1 {
		t.Fatalf("keyframe requests: camera=%d screen=%d, want one each", len(camera.upstreamQueue), len(screen.upstreamQueue))
	}
}

// One stall must not leave a viewer with keyframes only for the whole session.
func TestSlowViewerRegainsFullVideo(t *testing.T) {
	router := &sfuRouter{}
	source := recoveryTestSource("camera")
	subscription := recoveryTestSubscription(router, source, nil)
	stepDown := func() {
		for i := 0; i < slowViewerStepDownStrikes; i++ {
			subscription.recordQueueFullDrop()
		}
		if got := subscription.maxLayerValue(); got != layerKey {
			t.Fatalf("layer after a stall=%v, want keyframes only", got)
		}
	}
	delta := func(at time.Time) {
		router.enqueueRTPFromSource(subscription, source, recoveryTestPacket(1, true, 0x41, 1), layerDelta, at)
	}
	stepDown()
	delta(time.Now().Add(slowViewerRestoreHold / 2))
	if subscription.maxLayerValue() != layerKey {
		t.Fatal("full video returned before the viewer was stable")
	}
	delta(time.Now().Add(slowViewerRestoreHold + time.Millisecond))
	if subscription.maxLayerValue() != layerDelta {
		t.Fatal("full video never returned after the stall")
	}
	if subscription.keyframeNeededAt.Load() == 0 || len(source.upstreamQueue) != 1 {
		t.Fatal("full video returned without waiting for a new keyframe")
	}
	// A viewer that stalls again at once must wait longer.
	stepDown()
	delta(time.Now().Add(slowViewerRestoreHold + time.Millisecond))
	if subscription.maxLayerValue() != layerKey {
		t.Fatal("a viewer that keeps stalling was restored without a longer wait")
	}
	delta(time.Now().Add(2*slowViewerRestoreHold + time.Millisecond))
	if subscription.maxLayerValue() != layerDelta {
		t.Fatal("full video never returned after the second stall")
	}
}

// Packets withheld from a slow viewer must not all be sent once it recovers,
// but the recovery keyframe itself must stay repairable.
func TestNACKSkipsVideoWithheldBeforeRecovery(t *testing.T) {
	router := &sfuRouter{redundantNACKRepair: true}
	source := recoveryTestSource("camera")
	peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "v", "s")
	if err != nil {
		t.Fatal(err)
	}
	sender, err := peer.AddTrack(track)
	if err != nil {
		t.Fatal(err)
	}
	var written []uint16
	subscription := recoveryTestSubscription(router, source, func(packet *rtp.Packet) error {
		written = append(written, packet.SequenceNumber)
		return nil
	})
	subscription.sender = sender
	subscription.markNeedsKeyframe()
	forward := func(packet *rtp.Packet, layer packetLayer) {
		source.rememberPacket(packet, layer)
		router.forwardQueuedRTP(subscription, queuedRTP{packet: packet, layer: layer, enqueuedAt: time.Now(), source: source})
	}
	first := uint16(65500) // the withheld range crosses the sequence wrap
	requested := make([]uint16, 0, 103)
	for i := uint16(0); i < 100; i++ {
		forward(recoveryTestPacket(first+i, true, 0x41, 1), layerDelta)
		requested = append(requested, first+i)
	}
	config, keyframe, end := recoveryTestPacket(first+100, false, 0x67, 1), recoveryTestPacket(first+101, false, 0x65, 1), recoveryTestPacket(first+102, true, 0x65, 2)
	keyframe.Timestamp, end.Timestamp = config.Timestamp, config.Timestamp
	forward(config, layerBase)
	forward(keyframe, layerKey)
	forward(end, layerKey)
	requested = append(requested, first+100, first+101, first+102)
	written = nil
	err = router.handleNACK(subscription, &rtcp.TransportLayerNack{
		MediaSSRC: uint32(sender.GetParameters().Encodings[0].SSRC),
		Nacks:     rtcp.NackPairsFromSequenceNumbers(requested),
	})
	if err != nil {
		t.Fatal(err)
	}
	repaired := map[uint16]bool{}
	for _, sequence := range written {
		repaired[sequence] = true
	}
	if want := map[uint16]bool{first + 100: true, first + 101: true, first + 102: true}; !reflect.DeepEqual(repaired, want) {
		t.Fatalf("repaired %d different packets %v, want only the keyframe's three", len(repaired), written)
	}
}

// Parameter sets can reach the server after the keyframe that they belong to.
// They must stay repairable too.
func TestNACKRepairsReorderedParameterSets(t *testing.T) {
	for name, order := range map[string][]int{"after the first packet": {1, 0, 2}, "after the last packet": {1, 2, 0}} {
		t.Run(name, func(t *testing.T) {
			subscription := recoveryTestSubscription(&sfuRouter{}, recoveryTestSource("camera"), func(*rtp.Packet) error { return nil })
			subscription.markNeedsKeyframe()
			frame := []*rtp.Packet{recoveryTestPacket(100, false, 0x67, 1), recoveryTestPacket(101, false, 0x65, 1), recoveryTestPacket(102, true, 0x65, 2)}
			for _, index := range order {
				packet, layer := frame[index], layerKey
				packet.Timestamp = frame[0].Timestamp
				if index == 0 {
					layer = layerBase
				}
				subscription.router.forwardQueuedRTP(subscription, queuedRTP{packet: packet, layer: layer, enqueuedAt: time.Now(), source: subscription.source})
			}
			if subscription.keyframeNeededAt.Load() != 0 {
				t.Fatal("the keyframe did not end recovery")
			}
			if subscription.beforeRepairFloor(100, time.Now()) {
				t.Error("the keyframe's parameter sets cannot be repaired")
			}
			if !subscription.beforeRepairFloor(99, time.Now()) {
				t.Error("a packet withheld before the keyframe can be resent")
			}
		})
	}
}

func adaptiveRecoveryFixture(write func(*rtp.Packet) error) (middle, top *sfuPublishedTrack, subscription *sfuSubscription, feed func(*sfuPublishedTrack, *rtp.Packet)) {
	router := &sfuRouter{}
	middle, top = recoveryTestSource("camera"), recoveryTestSource("camera")
	middle.key.Layer, top.key.Layer = "middle", "top"
	subscription = recoveryTestSubscription(router, middle, write)
	subscription.candidateSources = []*sfuPublishedTrack{middle}
	subscription.addAdaptiveSource(top)
	var classifier packetLayerClassifier
	feed = func(source *sfuPublishedTrack, packet *rtp.Packet) {
		router.enqueueRTPFromSource(subscription, source, packet, classifier.classify(webrtc.MimeTypeH264, packet), time.Now())
		select {
		case queued := <-subscription.rtpQueue:
			router.forwardQueuedRTP(subscription, queued)
		default:
		}
	}
	return middle, top, subscription, feed
}

// Browsers send a layer's parameter sets in their own packet before the IDR.
// A viewer that switches layers cannot decode the new one without them.
func TestAdaptiveSwitchStartsWithParameterSets(t *testing.T) {
	var written [][]byte
	middle, top, subscription, feed := adaptiveRecoveryFixture(func(packet *rtp.Packet) error {
		written = append(written, packet.Payload)
		return nil
	})
	feed(middle, recoveryTestPacket(100, true, 0x41, 1))
	subscription.adaptation.forceTarget("top", time.Now())
	feed(top, recoveryTestPacket(400, true, 0x41, 9))
	if len(top.upstreamQueue) != 1 {
		t.Fatal("a switch that waits for the new layer did not request its keyframe")
	}
	config, start, end := recoveryTestPacket(500, false, 0x78, 0, 4, 0x67, 0x42, 0, 0x1f, 0, 2, 0x68, 0xce),
		recoveryTestPacket(501, false, 0x7c, 0x85, 1), recoveryTestPacket(502, true, 0x7c, 0x45, 2)
	start.Timestamp, end.Timestamp = config.Timestamp, config.Timestamp
	want := [][]byte{{0x41, 1}, config.Payload, start.Payload, end.Payload, {0x41, 3}}
	for _, packet := range []*rtp.Packet{config, start, end, recoveryTestPacket(503, true, 0x41, 3)} {
		feed(top, packet)
	}
	if !reflect.DeepEqual(written, want) {
		t.Fatalf("viewer received %x, want %x", written, want)
	}
}

// A packet that the publisher repairs late must not move the output position
// back, because the next switch would then reuse sequence numbers.
func TestAdaptiveSwitchNeverReusesSequenceNumbers(t *testing.T) {
	seen := map[uint16]byte{}
	middle, top, subscription, feed := adaptiveRecoveryFixture(func(packet *rtp.Packet) error {
		if previous, sent := seen[packet.SequenceNumber]; sent && previous != packet.Payload[1] {
			t.Errorf("sequence %d was sent with payload %d and again with %d", packet.SequenceNumber, previous, packet.Payload[1])
		}
		seen[packet.SequenceNumber] = packet.Payload[1]
		return nil
	})
	for _, sequence := range []uint16{100, 102, 103, 104, 101} {
		feed(middle, recoveryTestPacket(sequence, true, 0x41, byte(sequence)))
	}
	subscription.adaptation.forceTarget("top", time.Now())
	feed(top, recoveryTestPacket(500, false, 0x65, 200))
	feed(top, recoveryTestPacket(501, true, 0x65, 201))
	if len(seen) != 7 {
		t.Fatalf("viewer received %d different sequence numbers, want 7", len(seen))
	}
	// The new layer has no free number for a packet from before the switch.
	feed(top, recoveryTestPacket(499, true, 0x41, 199))
	feed(top, recoveryTestPacket(503, true, 0x41, 203))
	feed(top, recoveryTestPacket(502, true, 0x41, 202))
	if len(seen) != 9 {
		t.Fatalf("viewer received %d different sequence numbers after the switch, want 9", len(seen))
	}
}

// Numbers wrap at 65536. A long time without video must not look like a late
// packet, or the next switch would continue from an old position.
func TestAdaptiveSwitchAfterLongGapMovesForward(t *testing.T) {
	var last *rtp.Packet
	middle, top, subscription, feed := adaptiveRecoveryFixture(func(packet *rtp.Packet) error {
		if last != nil && (int32(packet.Timestamp-last.Timestamp) <= 0 || packet.SequenceNumber == last.SequenceNumber) {
			t.Errorf("sequence %d timestamp %d follows sequence %d timestamp %d",
				packet.SequenceNumber, packet.Timestamp, last.SequenceNumber, last.Timestamp)
		}
		last = &rtp.Packet{Header: packet.Header}
		return nil
	})
	feed(middle, recoveryTestPacket(100, true, 0x41, 1))
	feed(middle, recoveryTestPacket(35100, true, 0x65, 1)) // 35,000 packets were withheld
	subscription.adaptation.forceTarget("top", time.Now())
	feed(top, recoveryTestPacket(500, true, 0x65, 2))
	if subscription.activeSource.Load() != top {
		t.Fatal("the layer switch did not happen")
	}
}

// An upgrade waits for a stable estimate. A keyframe requested before that
// would be refused, and every viewer of the new layer would pay for it.
func TestAdaptiveUpgradeRequestsOnlyUsableKeyframes(t *testing.T) {
	_, top, subscription, feed := adaptiveRecoveryFixture(func(*rtp.Packet) error { return nil })
	want := func(desiredFor time.Duration, requests int) {
		t.Helper()
		now := time.Now()
		c := subscription.adaptation
		c.mu.Lock()
		c.desiredRID, c.desiredSince, c.desiredSamples, c.lastFeedback = "top", now.Add(-desiredFor), sfuAdaptiveMinimumSamples, now
		c.mu.Unlock()
		feed(top, recoveryTestPacket(400, true, 0x41, 9))
		if got := len(top.upstreamQueue); got != requests {
			t.Fatalf("%d keyframe requests after %s, want %d", got, desiredFor, requests)
		}
	}
	want(keyframeInterval/2, 0)
	want(keyframeInterval, 1)
	feed(top, recoveryTestPacket(401, true, 0x65, 9))
	if subscription.activeSource.Load() != top {
		t.Fatal("the requested keyframe was refused")
	}
}

// The publisher's header extensions belong to its own connection, and one
// malformed packet must not end its track. Both need real connections.
func TestForwardedTrackSurvivesBadPacketAndDropsPublisherExtensions(t *testing.T) {
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	api, err := newServeSFUAPI(settings)
	if err != nil {
		t.Fatal(err)
	}
	router, err := newSFURouter(api)
	if err != nil {
		t.Fatal(err)
	}
	defer router.close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := func() *webrtc.PeerConnection {
		clientSettings, _, err := loopbackSettings(false, 0)
		if err != nil {
			t.Fatal(err)
		}
		engine := &webrtc.MediaEngine{}
		if err := engine.RegisterDefaultCodecs(); err != nil {
			t.Fatal(err)
		}
		peer, err := webrtc.NewAPI(webrtc.WithMediaEngine(engine), webrtc.WithSettingEngine(clientSettings),
			webrtc.WithInterceptorRegistry(&interceptor.Registry{})).NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		return peer
	}
	connect := func(peer, serverPeer *webrtc.PeerConnection) {
		offer, err := peer.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := peer.SetLocalDescription(offer); err != nil {
			t.Fatal(err)
		}
		if err := waitICEGathering(peer); err != nil {
			t.Fatal(err)
		}
		answer, err := answerM7HRemoteOffer(ctx, serverPeer, peer.LocalDescription().SDP)
		if err != nil {
			t.Fatal(err)
		}
		if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
			t.Fatal(err)
		}
	}

	publisher := client()
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}, "camera", "stream")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	serverPublisher, err := router.registerPublisher(api, "publisher")
	if err != nil {
		t.Fatal(err)
	}
	connect(publisher, serverPublisher)
	key := sfuTrackKey{PublisherID: "publisher", TrackID: "camera"}
	sequence := uint16(0)
	send := func(change func(*rtp.Packet)) {
		sequence++
		packet := recoveryTestPacket(sequence, true, 0x65, 7)
		if err := packet.Header.SetExtension(3, []byte("11")); err != nil {
			t.Fatal(err)
		}
		if change != nil {
			change(packet)
		}
		_ = track.WriteRTP(packet)
		time.Sleep(5 * time.Millisecond)
	}
	for {
		send(nil)
		if _, err := router.resolveTrackKey(key); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the track was never registered")
		}
	}

	received := make(chan *rtp.Packet, 4096)
	viewer := client()
	viewer.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			packet, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			received <- packet
		}
	})
	if _, err := viewer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	serverViewer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.registerViewer("viewer", serverViewer); err != nil {
		t.Fatal(err)
	}
	if err := router.authorizeSubscription("viewer", key); err != nil {
		t.Fatal(err)
	}
	if err := router.subscribe("viewer", key); err != nil {
		t.Fatal(err)
	}
	connect(viewer, serverViewer)

	receive := func(after uint16, what string) {
		t.Helper()
		for ctx.Err() == nil {
			send(nil)
			for len(received) > 0 {
				packet := <-received
				if ids := packet.Header.GetExtensionIDs(); len(ids) != 0 {
					t.Fatalf("viewer received the publisher's header extensions %v", ids)
				}
				if int16(packet.SequenceNumber-after) > 0 {
					return
				}
			}
		}
		t.Fatalf("viewer received no video %s", what)
	}
	receive(0, "before the malformed packet")
	send(func(packet *rtp.Packet) { // the padding length exceeds the packet
		packet.Header.Padding = true
		packet.Payload = []byte{0x65, 250}
	})
	time.Sleep(100 * time.Millisecond)
	receive(sequence, "after one malformed packet")
}

// joinTest is a room on the production /publisher and /viewer routes with one
// publisher that sends numbered H.264 packets at 30 frames per second.
type joinTest struct {
	t         *testing.T
	ctx       context.Context
	url       string
	verifier  *sfuAuthVerifier
	router    *sfuRouter
	state     *serveState
	started   time.Time
	keyframe  atomic.Bool // send a keyframe next
	feedback  *serveIsolationFeedbackWatch
	mu        sync.Mutex
	sentAt    map[uint16]time.Time
	frames    map[uint16]uint32 // the publisher's timestamp of each packet
	keyframes []uint16          // first sequence of each keyframe sent
}

const joinTestFrame = 33 * time.Millisecond

func newJoinTest(t *testing.T) *joinTest {
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	api, err := newServeSFUAPI(settings)
	if err != nil {
		t.Fatal(err)
	}
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, "hami-join-from-history-admin-key-32-bytes", api)
	if err := server.setServeAPIs(settings); err != nil {
		t.Fatal(err)
	}
	runtime, release, err := server.acquireRoom(verifier.room)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	// This test server creates its first room before it has these settings.
	runtime.router.joinFromHistory, runtime.viewerAPI = server.joinFromHistory, server.viewerAPI
	state := newServeState()
	state.openRoom(verifier.room)
	httpServer := httptest.NewServer(newBrowserServeMux(server, state, verifier, false))
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	join := &joinTest{t: t, ctx: ctx, url: httpServer.URL, verifier: verifier, router: runtime.router, state: state, sentAt: map[uint16]time.Time{}, frames: map[uint16]uint32{}}
	token, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, "host", sfuTokenRolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	publisher, track, err := startProductionPublisher(ctx, http.DefaultClient, join.url, "", "", verifier.room, "host", token)
	if err != nil {
		t.Fatal(err)
	}
	join.feedback = watchServePublisherFeedback(publisher.rtcpSender)
	for publisher.peer.ConnectionState() != webrtc.PeerConnectionStateConnected {
		if ctx.Err() != nil {
			t.Fatal("the publisher did not connect")
		}
		time.Sleep(time.Millisecond)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	join.started = time.Now()
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(joinTestFrame)
		defer ticker.Stop()
		sequence := uint16(65500) // every test crosses the sequence wrap
		for {
			nals := []byte{0x41, 0x41}
			if join.keyframe.Swap(false) {
				nals = []byte{0x67, 0x68, 0x65, 0x65, 0x65}
				join.mu.Lock()
				join.keyframes = append(join.keyframes, sequence)
				join.mu.Unlock()
			}
			timestamp := uint32(time.Since(join.started).Seconds() * 90000)
			for index, nal := range nals {
				join.mu.Lock()
				join.sentAt[sequence], join.frames[sequence] = time.Now(), timestamp
				join.mu.Unlock()
				_ = track.WriteRTP(&rtp.Packet{
					Header:  rtp.Header{Version: 2, SequenceNumber: sequence, Timestamp: timestamp, Marker: index == len(nals)-1},
					Payload: []byte{nal, 0x80, byte(sequence >> 8), byte(sequence)},
				})
				sequence++
			}
			select {
			case <-ticker.C:
			case <-stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-stopped
		publisher.close()
		close(join.feedback.stop)
	})
	return join
}

type joinTestPacket struct {
	sequence  uint16 // the publisher's
	output    uint16 // the viewer's
	timestamp uint32
	nal       byte
	at        time.Time
}

// view joins a viewer on /viewer and returns the packets that it receives.
func (join *joinTest) view(id string) (*productionPionClient, <-chan joinTestPacket) {
	join.t.Helper()
	token, err := mintBrowserSFUTokenForRoom(join.verifier, join.verifier.room, id, sfuTokenRoleSubscribe, time.Hour)
	if err != nil {
		join.t.Fatal(err)
	}
	packets := make(chan joinTestPacket, 4096)
	viewer, err := startProductionViewerObserving(join.ctx, http.DefaultClient, join.url, join.verifier.room, id, id, "host", token,
		func(packet productionRTPPacket) {
			packets <- joinTestPacket{uint16(packet.payload[2])<<8 | uint16(packet.payload[3]), packet.sequence, packet.timestamp, packet.payload[0], time.Now()}
		})
	if err != nil {
		join.t.Fatal(err)
	}
	join.t.Cleanup(viewer.close)
	return viewer, packets
}

func (join *joinTest) next(packets <-chan joinTestPacket) joinTestPacket {
	join.t.Helper()
	select {
	case packet := <-packets:
		return packet
	case <-time.After(5 * time.Second):
		join.t.Fatal("the viewer received no packet for 5 s")
		return joinTestPacket{}
	}
}

func (join *joinTest) sent(sequence uint16) time.Time {
	join.mu.Lock()
	defer join.mu.Unlock()
	return join.sentAt[sequence]
}

// firstKeyframe is the first sequence of the first keyframe sent.
func (join *joinTest) firstKeyframe() uint16 {
	join.mu.Lock()
	defer join.mu.Unlock()
	if len(join.keyframes) == 0 {
		join.t.Fatal("the publisher has not sent a keyframe")
	}
	return join.keyframes[0]
}

// keyframeRequests counts the requests that reach the publisher in the window.
func (join *joinTest) keyframeRequests(window time.Duration) (requests int) {
	deadline := time.After(window)
	for {
		select {
		case packet := <-join.feedback.packets:
			switch packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				requests++
			}
		case <-deadline:
			return requests
		}
	}
}

// A new viewer must get its first picture from the packets that the server
// already holds. It stays behind, because its connection may have no room for
// more, until the next keyframe.
func TestNewViewerStartsFromSharedHistory(t *testing.T) {
	join := newJoinTest(t)
	join.keyframe.Store(true)
	time.Sleep(400 * time.Millisecond)
	join.keyframeRequests(0)
	// One lost packet must be repaired while the viewer is behind.
	join.router.SetFaultInjector("late", newFaultInjector().DropOrdinal(15))
	viewer, packets := join.view("late")

	first := join.next(packets)
	if want := join.firstKeyframe(); first.nal != 0x67 || first.sequence != want {
		t.Fatalf("the first packet is %d (NAL %#x), want the cached keyframe's first packet %d", first.sequence, first.nal, want)
	}
	behind := first.at.Sub(join.sent(first.sequence))
	if behind < 250*time.Millisecond {
		t.Fatalf("the viewer started only %v behind; the test needs more", behind)
	}
	received := map[uint16]joinTestPacket{first.output: first}
	highest, level, repaired := first.output, time.Time{}, time.Time{}
	for end := time.After(2 * time.Second); end != nil; {
		select {
		case packet := <-packets:
			if _, repeated := received[packet.output]; repeated {
				t.Fatalf("packet %d arrived twice", packet.output)
			}
			received[packet.output] = packet
			if int16(packet.output-highest) < 0 {
				repaired = packet.at
				continue
			}
			highest = packet.output
			sent := join.sent(packet.sequence)
			if media, taken := sent.Sub(join.sent(first.sequence)), packet.at.Sub(first.at); level.IsZero() && packet.nal != 0x67 && taken < media-60*time.Millisecond {
				t.Fatalf("sent %v of video in %v, want no faster than real time", media, taken)
			}
			if level.IsZero() && packet.at.Sub(sent) < 60*time.Millisecond {
				level = packet.at
				if packet.nal != 0x67 {
					t.Fatalf("the viewer became live with NAL %#x, want a keyframe's first packet", packet.nal)
				}
			}
		case feedback := <-join.feedback.packets:
			if _, ok := feedback.(*rtcp.PictureLossIndication); ok {
				if asked := time.Since(first.at); asked < startLagLimit-50*time.Millisecond || !level.IsZero() {
					t.Fatalf("the viewer cost the publisher a keyframe after %v, live %t", asked, !level.IsZero())
				}
				join.keyframe.Store(true)
			}
		case <-end:
			end = nil
		}
	}
	for output := first.output; output != highest; output++ {
		if _, ok := received[output]; !ok {
			t.Fatalf("packet %d is missing between %d and %d", output, first.output, highest)
		}
	}
	if level.IsZero() || level.Sub(first.at) > startLagLimit+300*time.Millisecond {
		t.Fatalf("the viewer started %v behind and was live after %v", behind, level.Sub(first.at))
	}
	if repaired.IsZero() || repaired.After(level) {
		t.Fatalf("the lost packet was repaired at %v, want before the viewer was live at %v", repaired, level)
	}
	// The timestamps must follow the time of arrival, or a browser takes the
	// stream for a late one and plays it without a buffer. All packets of a
	// frame need the same one, repairs included, and none may go back.
	frames, previous := map[uint32]uint32{}, first.timestamp
	for output := first.output; output != highest; output++ {
		packet := received[output]
		join.mu.Lock()
		frame := join.frames[packet.sequence]
		join.mu.Unlock()
		if at, seen := frames[frame]; seen && at != packet.timestamp {
			t.Fatalf("packet %d has timestamp %d, but its frame has %d", output, packet.timestamp, at)
		}
		frames[frame] = packet.timestamp
		if int32(packet.timestamp-previous) < 0 {
			t.Fatalf("the timestamp of packet %d goes back by %d", output, previous-packet.timestamp)
		}
		previous = packet.timestamp
		media := time.Duration(float64(packet.timestamp) / 90000 * float64(time.Second))
		if off := packet.at.Sub(join.started) - media; off < -80*time.Millisecond || off > 80*time.Millisecond && packet.at != repaired {
			t.Fatalf("packet %d arrived %v after the time of its timestamp", output, off)
		}
	}
	// Pion derives its reports from the last packet's timestamp. Wrong ones,
	// also during the catch-up, would make the viewer delay its audio.
	reports := 0
	receiver := viewer.peer.GetReceivers()[0]
	for reports == 0 {
		if err := receiver.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		feedback, _, err := receiver.ReadRTCP()
		if err != nil {
			t.Fatalf("no sender report: %v", err)
		}
		for _, packet := range feedback {
			if report, ok := packet.(*rtcp.SenderReport); ok {
				reports++
				at := time.Unix(int64(report.NTPTime>>32)-2208988800, int64((report.NTPTime&0xffffffff)*1e9>>32))
				media := time.Duration(float64(report.RTPTime) / 90000 * float64(time.Second))
				if off := at.Sub(join.started) - media; off < -100*time.Millisecond || off > 100*time.Millisecond {
					t.Fatalf("a sender report is wrong by %v", off)
				}
			}
		}
	}
}

// Without a recent keyframe the viewer must wait for one, not for packets that
// it cannot decode, and all waiting viewers must share one request.
func TestNewViewersShareOneKeyframeRequest(t *testing.T) {
	join := newJoinTest(t)
	time.Sleep(300 * time.Millisecond)
	var queues []<-chan joinTestPacket
	for _, id := range []string{"one", "two", "three"} {
		_, packets := join.view(id)
		queues = append(queues, packets)
	}
	if requests := join.keyframeRequests(400 * time.Millisecond); requests != 1 {
		t.Fatalf("three joins sent %d keyframe requests, want 1", requests)
	}
	join.keyframe.Store(true)
	for index, packets := range queues {
		if first := join.next(packets); first.nal != 0x67 || first.sequence != join.firstKeyframe() {
			t.Fatalf("viewer %d started with packet %d (NAL %#x), want the new keyframe's first packet", index, first.sequence, first.nal)
		}
	}
}

// Some encoders never send an IDR picture. Their viewers must still get video.
func TestNewViewerStopsWaitingForKeyframe(t *testing.T) {
	join := newJoinTest(t)
	_, packets := join.view("patient")
	joined := time.Now()
	first := join.next(packets)
	if waited := time.Since(joined); first.nal != 0x41 || waited < time.Second {
		t.Fatalf("got NAL %#x after %v, want live video after the wait", first.nal, waited)
	}
	// The first request can get lost.
	if requests := join.keyframeRequests(100 * time.Millisecond); requests < 2 {
		t.Fatalf("the waiting viewer sent %d keyframe requests, want one per second", requests)
	}
}

// Connecting takes time. The new keyframe can come meanwhile.
func TestNewViewerRequestsKeyframeBeforeItConnects(t *testing.T) {
	join := newJoinTest(t)
	peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	key := sfuTrackKey{PublisherID: "host", TrackID: "video-0"}
	if err := join.router.waitForTracks(join.ctx, []sfuMediaSource{{key: key}}); err != nil {
		t.Fatal(err)
	}
	if err := join.router.registerViewer("early", peer); err != nil {
		t.Fatal(err)
	}
	if err := join.router.authorizeSubscription("early", key); err != nil {
		t.Fatal(err)
	}
	if err := join.router.subscribe("early", key); err != nil {
		t.Fatal(err)
	}
	defer join.router.removeViewer("early")
	if requests := join.keyframeRequests(200 * time.Millisecond); requests != 1 {
		t.Fatalf("%d keyframe requests before the viewer connected, want 1", requests)
	}
}

// Many viewers lose the same packet. Each keyframe costs every viewer
// bandwidth, so their requests must be merged, but none may be forgotten.
func TestViewerKeyframeRequestsAreMerged(t *testing.T) {
	join := newJoinTest(t)
	join.keyframe.Store(true)
	time.Sleep(200 * time.Millisecond)
	var viewers []*productionPionClient
	for _, id := range []string{"one", "two", "three", "four"} {
		viewer, packets := join.view(id)
		join.next(packets)
		viewers = append(viewers, viewer)
	}
	ask := func() {
		for _, viewer := range viewers {
			ssrc := uint32(viewer.peer.GetReceivers()[0].Track().SSRC())
			if err := viewer.peer.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	join.keyframeRequests(0)
	ask()
	if requests := join.keyframeRequests(viewerKeyframeGap / 2); requests != 1 {
		t.Fatalf("four viewers' requests reached the publisher %d times, want 1", requests)
	}
	// No keyframe came, so the others' requests are still open.
	if requests := join.keyframeRequests(viewerKeyframeGap); requests != 1 {
		t.Fatalf("%d more requests while no keyframe came, want 1", requests)
	}
	join.keyframe.Store(true)
	time.Sleep(viewerKeyframeGap)
	ask()
	time.Sleep(viewerKeyframeGap / 5)
	join.keyframe.Store(true) // answers all four
	if requests := join.keyframeRequests(3 * viewerKeyframeGap); requests != 1 {
		t.Fatalf("%d requests although a keyframe answered them all, want 1", requests)
	}
}

// startTestSubscription waits for its first picture and has a real sender,
// whose transport connects when connect is called.
func startTestSubscription(t *testing.T, subscription *sfuSubscription) (connect func()) {
	t.Helper()
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	api, err := newServeSFUAPI(settings)
	if err != nil {
		t.Fatal(err)
	}
	var peers [2]*webrtc.PeerConnection
	for i := range peers {
		if peers[i], err = api.NewPeerConnection(webrtc.Configuration{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peers[i].Close() })
	}
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "v", "s")
	if err != nil {
		t.Fatal(err)
	}
	if subscription.sender, err = peers[0].AddTrack(track); err != nil {
		t.Fatal(err)
	}
	subscription.starting = true
	return func() {
		t.Helper()
		offer, err := peers[0].CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		gathered := webrtc.GatheringCompletePromise(peers[0])
		if err := peers[0].SetLocalDescription(offer); err != nil {
			t.Fatal(err)
		}
		<-gathered
		answer, err := answerM7HRemoteOffer(t.Context(), peers[1], peers[0].LocalDescription().SDP)
		if err != nil {
			t.Fatal(err)
		}
		if err := peers[0].SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the viewer's transport", func() bool {
			return subscription.sender.Transport().State() == webrtc.DTLSTransportStateConnected
		})
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited 10 s for %s", what)
		}
	}
}

// A static screen share sends little: the server must not wait for the next
// packet to give a viewer the keyframe that it already has. It must wait for
// the viewer's connection, because Pion drops what comes before that.
func TestViewerStartsWhilePublisherIsQuiet(t *testing.T) {
	source, router := recoveryTestSource("screen"), &sfuRouter{joinFromHistory: true}
	var written atomic.Int64
	subscription := recoveryTestSubscription(router, source, func(*rtp.Packet) error { written.Add(1); return nil })
	connect := startTestSubscription(t, subscription)
	keyframe := recoveryTestPacket(1, true, 0x65, 1)
	source.rememberPacket(keyframe, layerKey)
	startNACKWorker(t, router, subscription)
	t.Cleanup(subscription.stop)
	router.enqueueRTPFromSource(subscription, source, keyframe, layerKey, time.Now())
	time.Sleep(50 * time.Millisecond)
	if got := written.Load(); got != 0 {
		t.Fatalf("%d packets sent before the viewer had connected", got)
	}
	connect()
	waitFor(t, "the first picture", func() bool { return written.Load() == 1 })
}

// The viewer's simulcast layer can end before its first picture, or during the
// catch-up. Live packets then move the viewer to another layer.
func TestViewerStartSurvivesTheEndOfItsLayer(t *testing.T) {
	for _, during := range []string{"connecting", "catching up"} {
		t.Run(during, func(t *testing.T) {
			var payloads []byte
			middle, top, subscription, feed := adaptiveRecoveryFixture(nil)
			now := time.Now()
			middle.packetClock = func() time.Time { return now }
			subscription.writeRTPOverride = func(packet *rtp.Packet) error {
				if len(payloads) == 0 && during == "catching up" {
					subscription.removeCandidateSource(middle, time.Now())
				}
				payloads = append(payloads, packet.Payload[len(packet.Payload)-1])
				return nil
			}
			startTestSubscription(t, subscription)
			middle.rememberPacket(recoveryTestPacket(100, true, 0x65, 1), layerKey)
			now = now.Add(time.Second)
			middle.rememberPacket(recoveryTestPacket(101, true, 0x41, 2), layerDelta)
			want := []byte{1, 8, 9}
			if during == "connecting" {
				subscription.removeCandidateSource(middle, time.Now())
				want = want[1:]
			}
			began := time.Now()
			subscription.router.startFromHistory(subscription)
			if elapsed := time.Since(began); elapsed > 300*time.Millisecond {
				t.Errorf("the catch-up went on for %v without its layer", elapsed)
			}
			feed(top, recoveryTestPacket(400, true, 0x65, 8))
			feed(top, recoveryTestPacket(401, true, 0x41, 9))
			if !reflect.DeepEqual(payloads, want) {
				t.Fatalf("the viewer got payloads %v, want %v", payloads, want)
			}
		})
	}
}

// A viewer cannot decode a stream that begins inside a keyframe, and it does
// not ask for packets from before its first one.
func TestViewerStartNeedsTheWholeKeyframe(t *testing.T) {
	sps, pps, idr := []byte{0x67, 1}, []byte{0x68, 1}, []byte{0x65, 0x80}
	for _, test := range []struct {
		name    string
		before  bool // the packet before the keyframe is there
		packets [][]byte
		missing int
		age     time.Duration
		want    bool
	}{
		{"complete", true, [][]byte{sps, pps, idr}, -1, 0, true},
		{"parameter set missing", true, [][]byte{sps, pps, idr}, 1, 0, false},
		{"first slice cut off", true, [][]byte{sps, pps, {0x7c, 0x85, 1}, {0x7c, 0x45, 1}, {0x7c, 0x85, 2}, {0x7c, 0x45, 2}}, 3, 0, false},
		{"earlier frame's end lost", false, [][]byte{sps, pps, idr}, -1, 0, true},
		{"start unknown", false, [][]byte{idr}, -1, 0, false},
		{"first packet lost", true, [][]byte{sps, pps, idr}, 0, 0, false},
		{"empty packet after a loss", false, [][]byte{{}, sps, pps, idr}, -1, 0, false},
		{"too old", true, [][]byte{sps, pps, idr}, -1, startKeyframeMaxAge + time.Millisecond, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := recoveryTestSource("camera")
			now := time.Now()
			source.packetClock = func() time.Time { return now }
			var layers packetLayerClassifier
			add := func(packet *rtp.Packet) {
				source.rememberPacket(packet, layers.classify(webrtc.MimeTypeH264, packet))
			}
			add(recoveryTestPacket(98, true, 0x41, 1))
			if test.before {
				add(recoveryTestPacket(99, true, 0x41, 1))
			}
			for i, payload := range test.packets {
				packet := recoveryTestPacket(uint16(100+i), i == len(test.packets)-1, payload...)
				packet.Timestamp = 300000
				if i != test.missing {
					add(packet)
				}
			}
			now = now.Add(test.age)
			cursor, found := source.keyframeCursor()
			if found != test.want || found && cursor != 99 {
				t.Fatalf("start after packet %d (found %v), want found %v and packet 99", cursor, found, test.want)
			}
		})
	}
}

// When many viewers become level at once, none may search the whole history:
// the publisher's reader waits for the same lock.
func TestLevelViewerDoesNotSearchTheHistory(t *testing.T) {
	source := recoveryTestSource("camera")
	for i := range sfuPacketCachePackets {
		source.rememberPacket(recoveryTestPacket(uint16(i), true, 0x41, 1), layerDelta)
	}
	timed := func(cursor uint16) time.Duration {
		began := time.Now()
		for range 500 {
			if packet, _ := source.packetAfter(cursor); packet != nil {
				t.Fatalf("packet %d follows %d", packet.SequenceNumber, cursor)
			}
		}
		return time.Since(began)
	}
	search := timed(source.lastSequence + 1)
	if level := timed(source.lastSequence); level > search/10 {
		t.Fatalf("a level viewer takes %v for 500 checks, and a full search takes %v", level, search)
	}
}

// A viewer that is slower than the stream must reach the live queue, where the
// slow-viewer policy can see it.
func TestSlowViewerLeavesTheCatchUp(t *testing.T) {
	source, router := recoveryTestSource("camera"), &sfuRouter{joinFromHistory: true}
	written := 0
	subscription := recoveryTestSubscription(router, source, func(*rtp.Packet) error {
		written++
		time.Sleep(4 * time.Millisecond)
		return nil
	})
	startTestSubscription(t, subscription)
	source.rememberPacket(recoveryTestPacket(0, true, 0x65, 1), layerKey)
	for i := 1; i < 1000; i++ {
		source.rememberPacket(recoveryTestPacket(uint16(i), true, 0x41, 1), layerDelta)
	}
	router.startFromHistory(subscription)
	if written > 700 || subscription.starting || subscription.keyframeNeededAt.Load() == 0 {
		t.Fatalf("%d of 1000 packets sent, starting %v, keyframe wanted %v; want the viewer live and waiting for a keyframe after about 2 s",
			written, subscription.starting, subscription.keyframeNeededAt.Load() != 0)
	}
}

// The start skips what it has sent. It must not take a publisher whose numbers
// jump back for that.
func TestViewerFollowsSequenceJumpAfterStart(t *testing.T) {
	source := recoveryTestSource("camera")
	subscription := recoveryTestSubscription(&sfuRouter{}, source, nil)
	subscription.finishStart(source, 20000)
	for _, test := range []struct {
		sequence uint16
		sent     bool
	}{{20000, false}, {19500, false}, {1000, true}} {
		subscription.startSource = source
		subscription.router.enqueueRTPFromSource(subscription, source, recoveryTestPacket(test.sequence, true, 0x41, 1), layerDelta, time.Now())
		if sent := len(subscription.rtpQueue) == 1; sent != test.sent {
			t.Errorf("packet %d after a start up to 20000: sent %v, want %v", test.sequence, sent, test.sent)
		}
	}
}

// A full shard queue loses nothing for a viewer that is still starting: it
// reads the packet from the history.
func TestShardDropDoesNotPauseStartingViewer(t *testing.T) {
	source, router := recoveryTestSource("camera"), &sfuRouter{}
	starting, live := recoveryTestSubscription(router, source, nil), recoveryTestSubscription(router, source, nil)
	starting.starting, live.viewerID = true, "live"
	shard := &sfuEgressShard{router: router, subscriptions: map[string]*sfuSubscription{"viewer": starting, "live": live}}
	shard.recordQueueDrop()
	if starting.keyframeNeededAt.Load() != 0 || live.keyframeNeededAt.Load() == 0 {
		t.Fatalf("keyframe wanted: starting viewer %v, live viewer %v; want only the live one",
			starting.keyframeNeededAt.Load() != 0, live.keyframeNeededAt.Load() != 0)
	}
}

// A simulcast viewer starts from its own layer's history, and a later layer
// switch must continue the same sequence numbers.
func TestSimulcastViewerStartsFromItsLayerHistory(t *testing.T) {
	var written []uint16
	var payloads []byte
	middle, top, subscription, feed := adaptiveRecoveryFixture(func(packet *rtp.Packet) error {
		written, payloads = append(written, packet.SequenceNumber), append(payloads, packet.Payload[len(packet.Payload)-1])
		return nil
	})
	startTestSubscription(t, subscription)
	var middleLayers, topLayers packetLayerClassifier
	remember := func(source *sfuPublishedTrack, classifier *packetLayerClassifier, packet *rtp.Packet) {
		source.rememberPacket(packet, classifier.classify(webrtc.MimeTypeH264, packet))
	}
	remember(middle, &middleLayers, recoveryTestPacket(99, true, 0x41, 1))
	config, keyframe := recoveryTestPacket(100, false, 0x67, 2), recoveryTestPacket(101, true, 0x65, 3)
	config.Timestamp = keyframe.Timestamp
	remember(middle, &middleLayers, config)
	remember(middle, &middleLayers, keyframe)
	last := recoveryTestPacket(102, true, 0x41, 4)
	remember(middle, &middleLayers, last)
	remember(top, &topLayers, recoveryTestPacket(400, true, 0x65, 90))

	subscription.router.startFromHistory(subscription)
	if want := []byte{2, 3, 4}; !reflect.DeepEqual(payloads, want) {
		t.Fatalf("the viewer started with payloads %v, want %v", payloads, want)
	}
	feed(middle, last) // the publisher's reader had stored it, but not yet sent it on
	feed(middle, recoveryTestPacket(103, true, 0x41, 5))
	subscription.adaptation.forceTarget("top", time.Now())
	feed(top, recoveryTestPacket(401, true, 0x65, 6))
	feed(top, recoveryTestPacket(402, true, 0x41, 7))
	if want := []byte{2, 3, 4, 5, 6, 7}; !reflect.DeepEqual(payloads, want) {
		t.Fatalf("payloads %v, want %v", payloads, want)
	}
	if want := []uint16{100, 101, 102, 103, 104, 105}; !reflect.DeepEqual(written, want) {
		t.Fatalf("sequence numbers %v, want %v", written, want)
	}
}

// A viewer may leave, or its publisher may, while it is catching up.
func TestViewerLeavesDuringCatchUp(t *testing.T) {
	source := recoveryTestSource("camera")
	now := time.Now()
	source.packetClock = func() time.Time { return now }
	subscription := recoveryTestSubscription(&sfuRouter{}, source, func(*rtp.Packet) error { return nil })
	startTestSubscription(t, subscription)
	source.rememberPacket(recoveryTestPacket(1, true, 0x65, 1), layerKey)
	now = now.Add(time.Second)
	source.rememberPacket(recoveryTestPacket(2, true, 0x41, 1), layerDelta)
	done := make(chan struct{})
	go func() {
		subscription.router.startFromHistory(subscription)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	subscription.stop()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("the catch-up continued after the viewer left")
	}
	if got := subscription.rtpWriteSucceeded.Load(); got != 1 {
		t.Fatalf("%d packets sent, want only the first", got)
	}
}

// Every viewer that disconnects can add an error. A server that runs for
// months must not keep them all.
func TestForwardingErrorsAreBounded(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	router := &sfuRouter{}
	for i := range 3 * maxForwardingErrors {
		router.recordError(fmt.Errorf("error %d", i))
	}
	if errors := router.errorsSnapshot(); len(errors) != maxForwardingErrors || errors[0] != "error 0" {
		t.Fatalf("%d errors kept, want the first %d", len(errors), maxForwardingErrors)
	}
}

// The history holds a limited number of packets. When the keyframe is the
// oldest one left, its parameter sets may be gone.
func TestViewerDoesNotStartWithoutEvictedParameterSets(t *testing.T) {
	source := recoveryTestSource("camera")
	add := func(sequence uint16, layer packetLayer, payload ...byte) {
		packet := recoveryTestPacket(sequence, true, payload...)
		packet.Timestamp = 3000 * uint32(max(sequence, 2)) // 0 to 2 are one frame
		source.rememberPacket(packet, layer)
	}
	add(0, layerKey, 0x67, 1)
	add(1, layerKey, 0x68, 1)
	add(2, layerKey, 0x65, 0x80)
	if cursor, found := source.keyframeCursor(); !found || cursor != 65535 {
		t.Fatalf("start after packet %d (found %v), want the first parameter set", cursor, found)
	}
	for sequence := uint16(3); sequence < sfuPacketCachePackets+2; sequence++ {
		add(sequence, layerDelta, 0x41, 1)
	}
	if cursor, found := source.keyframeCursor(); found {
		t.Fatalf("a viewer starts after packet %d, without the parameter sets", cursor)
	}
}

// A repaired packet can be the last one that the publisher sent. A viewer that
// is too late then used to search the history again and again, on a whole core.
func TestSlowViewerLeavesTheCatchUpAfterALateRepair(t *testing.T) {
	source, router := recoveryTestSource("camera"), &sfuRouter{joinFromHistory: true}
	now := time.Now()
	source.packetClock = func() time.Time { return now }
	subscription := recoveryTestSubscription(router, source, func(*rtp.Packet) error {
		time.Sleep(sfuRetransmitWindow + 100*time.Millisecond)
		return nil
	})
	startTestSubscription(t, subscription)
	source.rememberPacket(recoveryTestPacket(0, true, 0x65, 1), layerKey)
	for _, sequence := range []uint16{1, 2, 4, 5, 3} {
		source.rememberPacket(recoveryTestPacket(sequence, true, 0x41, 1), layerDelta)
	}
	done := make(chan struct{})
	go func() { router.startFromHistory(subscription); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		subscription.stop()
		<-done
		t.Fatal("the viewer is still starting after 3 s")
	}
}

// lateViewer is a viewer that starts behind: the history has 30 frames in
// behind. It calls sent after each packet.
func lateViewer(t *testing.T, behind time.Duration, sent func(*rtp.Packet)) (*sfuPublishedTrack, *sfuSubscription) {
	source, router := recoveryTestSource("camera"), &sfuRouter{joinFromHistory: true}
	subscription := recoveryTestSubscription(router, source, func(packet *rtp.Packet) error {
		sent(packet)
		return nil
	})
	startTestSubscription(t, subscription)
	began := time.Now().Add(-behind)
	for i := range 30 {
		source.packetClock = func() time.Time { return began.Add(time.Duration(i) * behind / 30) }
		packet, layer := recoveryTestPacket(uint16(i), true, 0x41, byte(i)), layerDelta
		if i == 0 {
			packet, layer = recoveryTestPacket(0, true, 0x65, 0), layerKey
		}
		packet.Timestamp = uint32(i) * uint32(behind.Seconds()*3000)
		source.rememberPacket(packet, layer)
	}
	source.packetClock = time.Now
	return source, subscription
}

// Extra speed fills a connection that is hardly faster than the video. Only a
// short lag may be caught up that way, or a long one that no keyframe ends.
func TestLateViewerGetsVideoInRealTime(t *testing.T) {
	for _, test := range []struct {
		name     string
		behind   time.Duration
		waited   time.Duration // after frame 10
		speed    [2]float64    // before and after that
		requests int
	}{
		{"short lag", 120 * time.Millisecond, 0, [2]float64{1.25, 1.25}, 0},
		{"long lag", time.Second, 0, [2]float64{1, 1}, 0},
		{"after a second", time.Second, startLagLimit, [2]float64{1, 1}, 1},
		{"no keyframe comes", time.Second, startLagLimit + startKeyframeWait, [2]float64{1, 1.25}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var subscription *sfuSubscription
			var timestamps []uint32
			var times []time.Time
			source, subscription := lateViewer(t, test.behind, func(packet *rtp.Packet) {
				timestamps, times = append(timestamps, packet.Timestamp), append(times, time.Now())
				if len(times) == 11 {
					subscription.startedAt = subscription.startedAt.Add(-test.waited)
				}
			})
			subscription.router.startFromHistory(subscription)
			if len(timestamps) != 30 || len(source.upstreamQueue) != test.requests {
				t.Fatalf("%d packets and %d keyframe requests, want 30 and %d", len(timestamps), len(source.upstreamQueue), test.requests)
			}
			frame := test.behind.Seconds() * 3000
			for i := 1; i < len(timestamps); i++ {
				speed := test.speed[0]
				if i > 11 {
					speed = test.speed[1]
				}
				if step := float64(timestamps[i] - timestamps[i-1]); step < frame/speed-2 || step > frame/speed+2 {
					t.Errorf("frame %d follows after %.0f timestamp units, want %.0f", i, step, frame/speed)
				}
				due := time.Duration(timestamps[i]-timestamps[0]) * time.Second / 90000
				if off := times[i].Sub(times[0]) - due; off < -5*time.Millisecond || off > 60*time.Millisecond {
					t.Errorf("frame %d was sent %v after the time of its timestamp", i, off)
				}
				if repair := subscription.startTimestamp(source, uint32(i)*uint32(frame)); repair != timestamps[i] {
					t.Errorf("a repair of frame %d has timestamp %d, want %d", i, repair, timestamps[i])
				}
			}
		})
	}
}

// At the next keyframe the viewer continues live. It must not notice what it
// skipped: a gap in the sequence numbers looks like loss, a browser drops
// frames whose timestamps go back, and repairs still need the right packet.
func TestLateViewerContinuesLiveAtAKeyframe(t *testing.T) {
	for _, late := range []time.Duration{0, 150 * time.Millisecond} { // a big keyframe takes longer to arrive
		for _, layers := range []bool{false, true} {
			t.Run(fmt.Sprintf("late %v layers %t", late, layers), func(t *testing.T) {
				var sent []*rtp.Packet
				var source *sfuPublishedTrack
				began := time.Now().Add(-time.Second)
				source, subscription := lateViewer(t, time.Second, func(packet *rtp.Packet) {
					sent = append(sent, &rtp.Packet{Header: packet.Header.Clone(), Payload: packet.Payload})
					if len(sent) != 6 {
						return
					}
					live := uint32((time.Since(began) - late).Seconds() * 90000)
					for i, nal := range []byte{0x67, 0x68, 0x65, 0x65, 0x41} {
						packet, layer := recoveryTestPacket(uint16(30+i), i >= 3, nal, byte(30+i)), layerKey
						packet.Timestamp = live
						if nal == 0x41 {
							packet.Timestamp, layer = live+3000, layerDelta
						}
						source.rememberPacket(packet, layer)
					}
				})
				if layers {
					source.key.Layer = "middle"
					subscription.adaptation = newAdaptiveRenditionController("middle")
					subscription.adaptiveSourceMode.Store(true)
					subscription.activeSource.Store(source)
					subscription.candidateSources = []*sfuPublishedTrack{source}
				}
				began = time.Now().Add(-time.Second)
				subscription.router.startFromHistory(subscription)
				payloads := []byte{}
				for i, packet := range sent {
					payloads = append(payloads, packet.Payload[1])
					if packet.SequenceNumber != uint16(i) {
						t.Errorf("packet %d has sequence number %d", i, packet.SequenceNumber)
					}
				}
				if want := []byte{0, 1, 2, 3, 4, 5, 30, 31, 32, 33, 34}; !reflect.DeepEqual(payloads, want) {
					t.Fatalf("the viewer got packets %v, want %v", payloads, want)
				}
				if a, b, c, d := sent[5].Timestamp, sent[6].Timestamp, sent[9].Timestamp, sent[10].Timestamp; int32(b-a) <= 0 || b != c || int32(d-c) <= 0 {
					t.Errorf("the timestamps %d, %d, %d, %d do not increase", a, b, c, d)
				}
				if elapsed := time.Since(began) - time.Second; elapsed > 400*time.Millisecond {
					t.Errorf("the viewer was live after %v", elapsed)
				}
				if len(source.upstreamQueue) != 0 {
					t.Error("the viewer requested a keyframe although it had one")
				}
				if spans := subscription.startSpans; len(spans) != 2 || spans[1].catchUp != startCatchUp {
					t.Errorf("the viewer does not catch up after the keyframe: %+v", spans)
				}
				// Live packets and repairs follow the same numbers.
				subscription.router.forwardQueuedRTP(subscription, queuedRTP{
					packet: recoveryTestPacket(35, true, 0x41, 35), layer: layerDelta, enqueuedAt: time.Now(), source: source,
				})
				if last := sent[len(sent)-1]; last.SequenceNumber != 11 || last.Payload[1] != 35 {
					t.Errorf("the next live packet is %d with number %d, want 35 with number 11", last.Payload[1], last.SequenceNumber)
				}
				now := time.Now()
				if route, found := subscription.routeNACKSequence(8, subscription.latestOutputSequence(), now); !found || route.inputSequence != 32 || subscription.beforeRepairFloor(8, now) {
					t.Errorf("a repair of packet 8 sends %d (found %t), want 32", route.inputSequence, found)
				}
				if route, _ := subscription.routeNACKSequence(5, subscription.latestOutputSequence(), now); layers && route.inputSequence != 5 {
					t.Errorf("number 5 now leads to packet %d, which the viewer never got", route.inputSequence)
				}
				if latest := subscription.latestOutputSequence(); latest != 10 && latest != 11 { // 35 is not in the history
					t.Errorf("the newest number is %d; the server uses it to refuse repairs of packets that it never sent", latest)
				}
				if !subscription.beforeRepairFloor(5, now) {
					t.Error("the server repairs video from before the keyframe")
				}
			})
		}
	}
}

// A viewer of another layer starts from that layer's history, like a new one.
func TestLayerSwitchNeedsNoNewKeyframe(t *testing.T) {
	for _, fromHistory := range []bool{true, false} {
		source, router := recoveryTestSource("camera"), &sfuRouter{joinFromHistory: fromHistory}
		subscription := recoveryTestSubscription(router, source, nil)
		subscription.starting = fromHistory
		router.viewers = map[string]*sfuViewer{"viewer": {subscriptions: map[sfuTrackKey]*sfuSubscription{source.key: subscription}}}
		if err := router.requestViewerRenditionRecovery("viewer", []sfuTrackKey{source.key}); err != nil {
			t.Fatal(err)
		}
		if got, want := len(source.upstreamQueue) == 0, fromHistory; got != want {
			t.Fatalf("start from history %v: no keyframe request %v, want %v", fromHistory, got, want)
		}
	}
}

// Timestamps wrap around after 13 hours, so the start must not change them for ever.
func TestViewerStartTimestampsEnd(t *testing.T) {
	source, router := recoveryTestSource("camera"), &sfuRouter{joinFromHistory: true}
	subscription := recoveryTestSubscription(router, source, func(*rtp.Packet) error { return nil })
	subscription.startedFrom = source
	forward := func(sequence uint16) {
		router.forwardQueuedRTP(subscription, queuedRTP{
			packet: recoveryTestPacket(sequence, true, 0x65, 1), layer: layerKey, enqueuedAt: time.Now(), source: source,
		})
	}
	subscription.startedAt = time.Now()
	forward(1)
	if subscription.startedFrom != source {
		t.Fatal("the start ended at once; repairs would get other timestamps")
	}
	subscription.startedAt = time.Now().Add(-2 * time.Minute)
	forward(2)
	if subscription.startedFrom != nil {
		t.Fatal("the start still changes timestamps after two minutes")
	}
}

// startedViewer starts a viewer from a history with frames of the given ages, the
// first of them a keyframe. sent holds what the viewer got.
func startedViewer(t *testing.T, layer string, duringStart func(source *sfuPublishedTrack, sent int), ages ...time.Duration) (*sfuSubscription, *sfuPublishedTrack, *[]rtp.Packet) {
	t.Helper()
	source, router, sent := recoveryTestSource("camera"), &sfuRouter{joinFromHistory: true}, &[]rtp.Packet{}
	source.key.Layer = layer
	now := time.Now()
	for i, age := range ages {
		at := now.Add(-age)
		source.packetClock = func() time.Time { return at }
		packet, l := recoveryTestPacket(uint16(i), true, 0x41, byte(i)), layerDelta
		if i == 0 {
			packet, l = recoveryTestPacket(0, true, 0x65, 0), layerKey
		}
		packet.Timestamp = uint32((ages[0] - age).Seconds() * startClockRate)
		source.rememberPacket(packet, l)
	}
	source.packetClock = time.Now
	subscription := recoveryTestSubscription(router, source, func(packet *rtp.Packet) error {
		*sent = append(*sent, *packet.Clone())
		if duringStart != nil {
			duringStart(source, len(*sent))
		}
		return nil
	})
	if layer != "" {
		subscription.candidateSources = []*sfuPublishedTrack{source}
	}
	startTestSubscription(t, subscription)
	router.startFromHistory(subscription)
	if subscription.isStarting() {
		t.Fatal("the start did not end")
	}
	return subscription, source, sent
}

// feedViewer passes a live packet through the viewer's queue.
func feedViewer(subscription *sfuSubscription, source *sfuPublishedTrack, packet *rtp.Packet) {
	var classifier packetLayerClassifier
	layer := classifier.classify(webrtc.MimeTypeH264, packet)
	source.rememberPacket(packet, layer)
	subscription.router.enqueueRTPFromSource(subscription, source, packet, layer, time.Now())
	for len(subscription.rtpQueue) > 0 {
		subscription.router.forwardQueuedRTP(subscription, <-subscription.rtpQueue)
	}
}

// A publisher can register its second layer after a viewer has jumped to a
// keyframe. Using a sequence number twice would lose packets and break SRTP.
func TestLayerThatArrivesAfterAJumpContinuesTheNumbers(t *testing.T) {
	const ms = time.Millisecond
	subscription, base, sent := startedViewer(t, "base", func(source *sfuPublishedTrack, sent int) {
		if sent == 2 { // a new keyframe: packets 2 to 5 are left out
			keyframe := recoveryTestPacket(6, true, 0x65, 6)
			keyframe.Timestamp = 600 * startClockRate / 1000
			source.rememberPacket(keyframe, layerKey)
		}
	}, 600*ms, 570*ms, 540*ms, 510*ms, 480*ms, 450*ms)
	if subscription.sequenceSkip != 4 {
		t.Fatalf("the start left out %d packets, want 4", subscription.sequenceSkip)
	}
	top := recoveryTestSource("camera")
	top.key.Layer = "top"
	if !subscription.addAdaptiveSource(top) {
		t.Fatal("the second layer was refused")
	}
	feedViewer(subscription, base, recoveryTestPacket(7, true, 0x41, 7))
	feedViewer(subscription, base, recoveryTestPacket(9, true, 0x41, 9)) // the publisher's packet 8 is missing
	if route, found := subscription.routeNACKSequence(4, subscription.latestOutputSequence(), time.Now()); !found || route.inputSequence != 8 {
		t.Errorf("the repair of number 4 leads to packet %d (%t), want 8", route.inputSequence, found)
	}
	subscription.adaptation.forceTarget("top", time.Now())
	feedViewer(subscription, top, recoveryTestPacket(5000, true, 0x65, 50))
	feedViewer(subscription, top, recoveryTestPacket(5001, true, 0x41, 51))
	numbers := []uint16{}
	for _, packet := range *sent {
		numbers = append(numbers, packet.SequenceNumber)
	}
	if want := []uint16{0, 1, 2, 3, 5, 6, 7}; !reflect.DeepEqual(numbers, want) {
		t.Fatalf("the viewer got the numbers %v, want %v", numbers, want)
	}
}

// When a static screen or a paused layer has nothing newer than an old keyframe,
// the viewer is level at once. Its timestamps must not stay late for ever.
func TestStartLagEndsWhenNothingIsLeftToSend(t *testing.T) {
	const lag = 900 * time.Millisecond
	subscription, source, sent := startedViewer(t, "", nil, lag+30*time.Millisecond, lag)
	last := (*sent)[1].Timestamp
	if late := last - 2700; late < uint32(lag.Seconds()*startClockRate) {
		t.Fatalf("the last packet of the start is %d ticks late, want its real lag", late)
	}
	for i, elapsed := range []uint32{60, 61, 62} { // seconds
		packet := recoveryTestPacket(uint16(i+2), true, 0x41, 1)
		packet.Timestamp = elapsed * startClockRate
		feedViewer(subscription, source, packet)
		if got := (*sent)[len(*sent)-1].Timestamp; got != packet.Timestamp {
			t.Fatalf("a live packet after %d s is %d ticks late", elapsed, got-packet.Timestamp)
		}
	}
	// The next frame may come a little early. Time must still go forward.
	subscription, source, sent = startedViewer(t, "", nil, lag+30*time.Millisecond, lag)
	last = (*sent)[1].Timestamp
	for i, timestamp := range []uint32{2700, 2700 + startClockRate/2, 2700 + startClockRate} {
		packet := recoveryTestPacket(uint16(i+2), true, 0x41, 1)
		packet.Timestamp = timestamp
		feedViewer(subscription, source, packet)
		got := (*sent)[len(*sent)-1].Timestamp
		if i == 0 && got != last || i > 0 && int32(got-last) <= 0 {
			t.Fatalf("packet %d has timestamp %d after %d", i, got, last)
		}
		last = got
	}
	// The next frame may also come after the one that follows it.
	subscription, source, sent = startedViewer(t, "", nil, lag+30*time.Millisecond, lag)
	for _, frame := range []uint32{2, 1} {
		packet := recoveryTestPacket(uint16(1+frame), true, 0x41, 1)
		packet.Timestamp = 80700 + frame*3000 // after about the lag
		feedViewer(subscription, source, packet)
	}
	if second, first := (*sent)[2], (*sent)[3]; int32(first.Timestamp-(*sent)[1].Timestamp) <= 0 || int32(second.Timestamp-first.Timestamp) <= 0 {
		t.Fatalf("the frames have the timestamps %d, %d and %d", (*sent)[1].Timestamp, first.Timestamp, second.Timestamp)
	}
}

// Each return to the layer that the viewer started with must not add the lag
// of the start again.
func TestStartLagDoesNotAddUpOverLayerSwitches(t *testing.T) {
	for _, next := range []uint32{startClockRate, 3000} { // 3000: the publisher stalled, and sends its next frames late
		subscription, base, sent := startedViewer(t, "base", nil, 900*time.Millisecond)
		top := recoveryTestSource("camera")
		top.key.Layer = "top"
		subscription.addAdaptiveSource(top)
		sequences := map[*sfuPublishedTrack]uint16{base: 1, top: 1}
		feed := func(source *sfuPublishedTrack, nal byte) {
			packet, last := recoveryTestPacket(sequences[source], true, nal, 1), (*sent)[len(*sent)-1].Timestamp
			packet.Timestamp = next
			sequences[source]++
			next += sourceFrameDurationTicks(source)
			feedViewer(subscription, source, packet)
			if step := int32((*sent)[len(*sent)-1].Timestamp - last); step <= 0 || step > 9000 {
				t.Fatalf("the timestamps step by %d ticks between two frames", step)
			}
		}
		feed(base, 0x41)
		for i := 0; i < 4; i++ {
			for _, source := range []*sfuPublishedTrack{top, base} {
				subscription.adaptation.forceTarget(source.key.Layer, time.Now())
				feed(source, 0x65)
				feed(source, 0x41)
			}
		}
	}
}

type demandTestEvent struct {
	serveDemandEvent
	at time.Time
}

// demand opens the event stream of an identity as a publisher does.
func (join *joinTest) demand(id, role, option string) <-chan demandTestEvent {
	join.t.Helper()
	token, err := mintBrowserSFUTokenForRoom(join.verifier, join.verifier.room, id, role, time.Hour)
	if err != nil {
		join.t.Fatal(err)
	}
	request, _ := http.NewRequestWithContext(join.ctx, http.MethodGet, join.url+"/rooms/"+join.verifier.room+"/events?token="+token+option, nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		join.t.Fatalf("open the event stream: %v %v", response, err)
	}
	events, closed := make(chan demandTestEvent, 256), make(chan struct{})
	join.t.Cleanup(func() { _ = response.Body.Close(); <-closed })
	go func() {
		defer close(closed)
		lines := bufio.NewScanner(response.Body)
		for demand := false; lines.Scan(); {
			if data, found := strings.CutPrefix(lines.Text(), "data: "); found && demand {
				event := demandTestEvent{at: time.Now()}
				if err := json.Unmarshal([]byte(data), &event.serveDemandEvent); err != nil {
					join.t.Errorf("demand event: %v", err)
				}
				events <- event
			}
			demand = lines.Text() == "event: publisher-demand"
		}
	}()
	return events
}

func nextDemand(t *testing.T, events <-chan demandTestEvent, within time.Duration) demandTestEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(within):
		t.Fatalf("no demand event within %v", within)
		return demandTestEvent{}
	}
}

// Video that nobody watches costs the publisher bandwidth and battery. The
// server must announce the pause, repeat it, and end it for a new viewer before
// that viewer has its answer.
func TestUnwatchedVideoPausesUntilAViewerJoins(t *testing.T) {
	join := newJoinTest(t)
	join.state.demandGrace, join.state.demandCheck, join.state.demandLease = 300*time.Millisecond, 20*time.Millisecond, 600*time.Millisecond
	opened := time.Now()
	events := join.demand("host", sfuTokenRolePublish, "&demand=1")
	others := []<-chan demandTestEvent{
		join.demand("other-host", sfuTokenRolePublish, "&demand=1"),
		join.demand("viewer", sfuTokenRoleSubscribe, "&demand=1"),
		join.demand("old-sdk", sfuTokenRolePublish, ""),
	}

	pause := nextDemand(t, events, 2*time.Second)
	if len(pause.Paused) != 1 || pause.Paused[0] != (servePausedLayer{TrackID: "video-0"}) || pause.PublisherID != "host" || pause.ExpiresMS != 600 {
		t.Fatalf("the first event is %+v, want a pause of video-0", pause.serveDemandEvent)
	}
	if waited := pause.at.Sub(opened); waited < 300*time.Millisecond {
		t.Fatalf("the video paused after %v, want at least the grace time", waited)
	}
	for i := 0; i < 3; i++ { // the lease must not end while the pause lasts
		if again := nextDemand(t, events, 500*time.Millisecond); len(again.Paused) != 1 {
			t.Fatalf("the repeated event is %+v", again.serveDemandEvent)
		}
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("viewer-%d", i)
		join.state.demandMu.Lock()
		feeds := len(join.state.demandFeeds)
		join.state.demandMu.Unlock()
		if feeds != 2 {
			t.Fatalf("%d identities have a demand feed, want the 2 that asked with a publish token", feeds)
		}
		join.view(id)
		answered := time.Now()
		resume := nextDemand(t, events, time.Second)
		for len(resume.Paused) != 0 { // a repeat may be on its way
			resume = nextDemand(t, events, time.Second)
		}
		if resume.at.After(answered) {
			t.Errorf("the video resumed %v after the viewer had its answer", resume.at.Sub(answered))
		}
		// Joining and leaving within the grace time must not reach the publisher.
		join.view(id + "-short")
		for _, viewerID := range []string{id, id + "-short"} {
			if err := join.router.removeViewer(viewerID); err != nil {
				t.Fatal(err)
			}
		}
		left := time.Now()
		if again := nextDemand(t, events, 2*time.Second); len(again.Paused) != 1 || again.at.Sub(left) < 280*time.Millisecond {
			t.Fatalf("after the last viewer left: %+v after %v", again.serveDemandEvent, again.at.Sub(left))
		}
	}
	for _, other := range others {
		select {
		case event := <-other:
			t.Fatalf("another participant received %+v", event.serveDemandEvent)
		default:
		}
	}
}

// Viewers that come and go between two checks must keep the video on: pausing
// and resuming it for each of them would cost more than it saves.
func TestShortVisitsBetweenChecksDelayThePause(t *testing.T) {
	state := newServeState()
	track := &sfuPublishedTrack{key: sfuTrackKey{PublisherID: "host", TrackID: "camera"}, kind: "video"}
	feed, stop := state.addDemandFeed("room", "host", nil)
	defer stop()
	feed.needed = func() map[*sfuPublishedTrack]bool { return map[*sfuPublishedTrack]bool{track: false} }
	visit := time.Now()
	feed.next("host", time.Minute, visit.Add(-state.demandGrace+time.Millisecond))
	state.noteDemand("room", track.key)
	if event := feed.next("host", time.Minute, visit.Add(state.demandGrace-time.Millisecond)); event != nil {
		t.Fatalf("paused %v after a visit: %+v", state.demandGrace-time.Millisecond, event)
	}
	if event := feed.next("host", time.Minute, visit.Add(state.demandGrace+time.Second)); event == nil || len(event.Paused) != 1 {
		t.Fatalf("the unwatched video is not paused: %+v", event)
	}
}

// A viewer that joins while the pause is being decided must not stay without
// video until the next check.
func TestPauseDecisionSeesAViewerThatJoinsMeanwhile(t *testing.T) {
	state := newServeState()
	state.demandGrace = 0
	track := &sfuPublishedTrack{key: sfuTrackKey{PublisherID: "host", TrackID: "camera"}, kind: "video"}
	feed, stop := state.addDemandFeed("room", "host", nil)
	watched, reads := false, 0
	feed.needed = func() map[*sfuPublishedTrack]bool {
		reads++
		needed := map[*sfuPublishedTrack]bool{track: watched}
		if reads == 2 { // the viewer joins after this look
			watched = true
			state.noteDemand("room", track.key)
		}
		return needed
	}
	now := time.Now()
	if event := feed.next("host", time.Minute, now); event != nil {
		t.Fatalf("paused without the grace time: %+v", event)
	}
	event := feed.next("host", time.Minute, now.Add(time.Second))
	if event == nil || len(event.Paused) != 0 {
		t.Fatalf("the watched video is paused: %+v", event)
	}
	watched = false
	feed.next("host", time.Minute, now)
	if event := feed.next("host", time.Minute, now); event == nil || len(event.Paused) != 1 {
		t.Fatalf("the unwatched video is not paused: %+v", event)
	}
	for i := 0; i < 3; i++ { // only a paused layer of this publisher wakes the feed, and once is enough
		state.noteDemand("room", sfuTrackKey{PublisherID: "host", TrackID: "other"})
		state.noteDemand("room", sfuTrackKey{PublisherID: "guest", TrackID: "camera"})
		state.noteDemand("other-room", track.key)
	}
	if len(feed.wake) != 0 {
		t.Fatal("an unrelated viewer woke the feed")
	}
	state.noteDemand("room", track.key)
	state.noteDemand("room", track.key)
	if len(feed.wake) != 1 {
		t.Fatal("a viewer of the paused video did not wake the feed")
	}
	stop()
	if len(state.demandFeeds) != 0 {
		t.Fatal("a closed event stream leaves its feed behind")
	}
}

// A simulcast viewer needs the layer that it gets, the layer that it is about
// to get, and the lowest one for a bad connection. The others can pause.
func TestSimulcastDemandCountsOnlyUsedLayers(t *testing.T) {
	router := &sfuRouter{tracks: map[sfuTrackKey]*sfuPublishedTrack{}}
	var asked []string
	router.demandChanged = func(key sfuTrackKey) { asked = append(asked, key.Layer) }
	layers := map[string]*sfuPublishedTrack{}
	for _, name := range []string{"base", "middle", "top"} {
		key := sfuTrackKey{PublisherID: "host", TrackID: "camera", Layer: name}
		layers[name] = &sfuPublishedTrack{key: key, kind: "video", subscribers: map[string]*sfuSubscription{}}
		router.tracks[key] = layers[name]
	}
	router.tracks[sfuTrackKey{PublisherID: "host", TrackID: "microphone"}] = &sfuPublishedTrack{kind: "audio"}
	router.tracks[sfuTrackKey{PublisherID: "guest", TrackID: "camera"}] = &sfuPublishedTrack{kind: "video"}
	needed := func() string {
		names := []string{}
		all := router.neededVideo("host")
		if len(all) != 3 {
			t.Fatalf("the demand covers %d layers, want the 3 video layers of this publisher", len(all))
		}
		for _, name := range []string{"base", "middle", "top"} {
			if all[layers[name]] {
				names = append(names, name)
			}
		}
		return strings.Join(names, " ")
	}
	if got := needed(); got != "" {
		t.Fatalf("without viewers the needed layers are %q", got)
	}
	watch := func(id, layer string) *sfuSubscription {
		subscription := &sfuSubscription{
			viewerID: id, router: router, key: layers[layer].key, adaptation: newAdaptiveRenditionController(layer),
			candidateSources: []*sfuPublishedTrack{layers["base"], layers["middle"], layers["top"]},
		}
		subscription.adaptiveSourceMode.Store(true)
		subscription.activeSource.Store(layers[layer])
		for _, track := range layers {
			track.subscribers[id] = subscription
		}
		return subscription
	}
	viewer := watch("one", "top")
	peer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "camera", "host")
	if err != nil {
		t.Fatal(err)
	}
	if viewer.sender, err = peer.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	if got := needed(); got != "base top" {
		t.Fatalf("with one viewer of top the needed layers are %q", got)
	}
	// The viewer's next layer has to be on air before the switch.
	viewer.observeREMB(&rtcp.ReceiverEstimatedMaximumBitrate{Bitrate: 400_000})
	if got := needed(); got != "base middle top" || fmt.Sprint(asked) != "[middle]" {
		t.Fatalf("before a switch to middle the needed layers are %q and the publisher was asked for %v", got, asked)
	}
	asked = nil
	viewer.adaptation = newAdaptiveRenditionController("top")
	ssrc := uint32(viewer.sender.GetParameters().Encodings[0].SSRC)
	for i := 0; i < 50 && len(asked) == 0; i++ {
		viewer.observeReceiverReport(&rtcp.ReceiverReport{Reports: []rtcp.ReceptionReport{{SSRC: ssrc, FractionLost: 128}}})
	}
	if got := needed(); got == "base top" || len(asked) != 1 {
		t.Fatalf("after losses the needed layers are %q and the publisher was asked for %v", got, asked)
	}
	asked = []string{"middle"}
	viewer.adaptation = newAdaptiveRenditionController("top")
	viewer.noteTarget("")
	watch("two", "base")
	if got := needed(); got != "base top" || len(asked) != 1 {
		t.Fatalf("with viewers of top and base the needed layers are %q, asked %v", got, asked)
	}
	// The top layer ends. Its viewer continues with the next lower one.
	viewer.removeCandidateSource(layers["top"], time.Now())
	if fmt.Sprint(asked) != "[middle middle]" {
		t.Fatalf("after the end of top the publisher was asked for %v", asked)
	}
}

// A link that is much too slow for its layer has a full queue. More video of
// that layer and its repairs would only delay the keyframe of the lower one.
func TestOverloadedViewerLeavesTheHighLayerAtOnce(t *testing.T) {
	var base, middle, top *sfuPublishedTrack
	var viewer *sfuSubscription
	var sent []rtp.Packet
	var highest, total uint32
	reportAt := func(highest, total uint32, fraction uint8) {
		viewer.observeReceiverReport(&rtcp.ReceiverReport{Reports: []rtcp.ReceptionReport{{
			SSRC:               uint32(viewer.sender.GetParameters().Encodings[0].SSRC),
			LastSequenceNumber: highest, TotalLost: total, FractionLost: fraction,
		}}})
	}
	report := func(packets, lost uint32) {
		highest, total = highest+packets, total+lost
		reportAt(highest, total, uint8(lost*255/packets))
	}
	overload := func() {
		for range 5 {
			report(10, 7)
		}
	}
	feed := func(source *sfuPublishedTrack, sequence uint16, marker bool, nal byte) {
		feedViewer(viewer, source, recoveryTestPacket(sequence, marker, nal, byte(sequence)))
	}
	setup := func(t *testing.T, layer string) {
		sent, total = nil, 0
		base, middle, top = recoveryTestSource("camera"), recoveryTestSource("camera"), recoveryTestSource("camera")
		base.key.Layer, middle.key.Layer, top.key.Layer = "base", "middle", "top"
		active := map[string]*sfuPublishedTrack{"base": base, "middle": middle, "top": top}[layer]
		for source, kbps := range map[*sfuPublishedTrack]int{base: 150, middle: 500, top: 1500} {
			for i := range 50 { // what the layers have sent until now
				source.packetClock = func() time.Time { return time.Now().Add(time.Duration(i-50) * 33 * time.Millisecond) }
				source.rememberPacket(recoveryTestPacket(uint16(900+i), true, make([]byte, kbps*33/8)...), layerDelta)
			}
			source.packetClock = nil
		}
		viewer = recoveryTestSubscription(&sfuRouter{joinFromHistory: true}, active, func(packet *rtp.Packet) error {
			sent = append(sent, *packet.Clone())
			return nil
		})
		viewer.candidateSources = []*sfuPublishedTrack{base, middle, top}
		viewer.adaptation = newAdaptiveRenditionController(layer)
		viewer.adaptiveSourceMode.Store(true)
		viewer.activeSource.Store(active)
		startTestSubscription(t, viewer)
		viewer.starting = false
		feed(active, 1000, true, 0x65)
		feed(active, 1001, true, 0x41)
		highest = 950 // the queue on the way is full
		reportAt(highest, 0, 0)
	}
	repair := func(t *testing.T, sequences ...uint16) {
		t.Helper()
		if err := viewer.router.handleNACK(viewer, &rtcp.TransportLayerNack{
			MediaSSRC: uint32(viewer.sender.GetParameters().Encodings[0].SSRC), Nacks: rtcp.NackPairsFromSequenceNumbers(sequences),
		}); err != nil {
			t.Fatal(err)
		}
	}
	remb := func(kbps ...float32) {
		for _, kbps := range kbps {
			viewer.observeREMB(&rtcp.ReceiverEstimatedMaximumBitrate{Bitrate: kbps * 1000})
		}
	}
	// The overloaded viewer has waited long enough for the queue in front of it.
	waited := func() {
		viewer.router.leavesLayer(viewer, time.Now())
		viewer.adaptation.heldSince = viewer.adaptation.heldSince.Add(-queueRoomTime)
	}
	expect := func(t *testing.T, what string, want ...uint16) {
		t.Helper()
		got := []uint16{}
		for _, packet := range sent {
			got = append(got, packet.SequenceNumber)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: the viewer got the numbers %v, want %v", what, got, want)
		}
	}

	t.Run("overload", func(t *testing.T) {
		setup(t, "top")
		overload()
		feed(top, 1002, true, 0x41)
		waited()
		repair(t, 1001)
		expect(t, "after most packets were lost", 1000, 1001)
		if len(base.upstreamQueue) != 1 || len(top.upstreamQueue) != 0 {
			t.Fatalf("the publisher got %d requests for base and %d for top, want 1 and 0", len(base.upstreamQueue), len(top.upstreamQueue))
		}
		viewer.withheldAt = viewer.withheldAt.Add(-600 * time.Millisecond)
		feed(base, 700, false, 0x67)
		repair(t, 1000, 1001) // useless before a keyframe
		feed(base, 701, true, 0x65)
		expect(t, "with the lower layer", 1000, 1001, 1002, 1003)
		repair(t, 1003)
		expect(t, "after a repair", 1000, 1001, 1002, 1003, 1003)
		if step := sent[2].Timestamp - sent[1].Timestamp; step < startClockRate*6/10 || step > startClockRate {
			t.Fatalf("after 600 ms without video the timestamps go on after %d ticks", step)
		}
	})
	// The queue on the way is still full when the overload shows. A keyframe that
	// is sent at once loses packets, and Chromium then shows nothing for up to three
	// seconds, although the packets are repaired.
	t.Run("the queue gets room for the keyframe", func(t *testing.T) {
		setup(t, "top")
		overload()
		feed(top, 1002, true, 0x41)
		time.Sleep(queueRoomTime / 3)
		feed(base, 700, true, 0x41)
		feed(top, 1003, true, 0x41)
		if len(base.upstreamQueue) != 0 {
			t.Fatal("the publisher was asked for a keyframe while the queue is full")
		}
		time.Sleep(queueRoomTime)
		feed(top, 1004, true, 0x41)
		if len(base.upstreamQueue) != 1 {
			t.Fatalf("the publisher got %d requests for base after the wait, want 1", len(base.upstreamQueue))
		}
		feed(base, 703, false, 0x67)
		feed(base, 704, true, 0x65)
		expect(t, "with the keyframe", 1000, 1001, 1002, 1003)
		// The next overload waits again, and needs new losses.
		viewer.adaptation.currentRID = "middle"
		viewer.adaptation.forceTarget("base", time.Now())
		if layer, _ := viewer.adaptation.escapeLayer(time.Now()); layer != "" {
			t.Fatal("losses from before the switch count after it")
		}
		for range 5 {
			report(20, 14)
		}
		if layer, room := viewer.adaptation.escapeLayer(time.Now()); layer != "base" || room {
			t.Fatalf("a new overload leaves for %q, room %v", layer, room)
		}
	})
	// Refusing it would cost more than a full queue: the next request has to wait
	// for viewerKeyframeGap.
	t.Run("a keyframe that comes during the wait", func(t *testing.T) {
		setup(t, "top")
		overload()
		feed(top, 1002, true, 0x41)
		feed(base, 700, false, 0x67) // for another viewer, or asked for before the loss
		feed(base, 701, true, 0x65)
		expect(t, "with that keyframe", 1000, 1001, 1002, 1003)
	})
	// At the start, a keyframe of the lower layer can come before 20 packets are judged.
	for _, test := range []struct {
		name          string
		reports, lost uint32
		withheld      bool
	}{{"most of a few packets", 2, 3, true}, {"some of a few packets", 2, 1, false}, {"too few packets", 1, 3, false}} {
		t.Run(test.name+" lost", func(t *testing.T) {
			setup(t, "top")
			viewer.adaptation.forceTarget("base", time.Now()) // the step down is decided
			for range test.reports {
				report(4, test.lost)
			}
			feed(top, 1002, true, 0x41)
			if !test.withheld {
				expect(t, "after the reports", 1000, 1001, 1002)
				return
			}
			expect(t, "after the reports", 1000, 1001)
			report(2, 1)
			viewer.adaptation.lossyAt = time.Now().Add(-overloadHold - time.Millisecond)
			viewer.adaptation.heldSince = viewer.adaptation.lossyAt
			reportAt(highest, total, 0)     // no packet was sent since
			reportAt(highest-2, total-1, 0) // late
			if layer, _ := viewer.adaptation.escapeLayer(time.Now()); layer != "" {
				t.Fatal("the same loss counts again with the next report")
			}
			report(8, 6) // a new overload, long after the first one
			if _, room := viewer.adaptation.escapeLayer(time.Now()); room {
				t.Fatal("a second overload does not wait for room in the queue")
			}
		})
	}
	t.Run("a burst of loss on a good link", func(t *testing.T) {
		setup(t, "top")
		remb(1600, 1600, 1600)
		report(4, 3)
		report(4, 3)
		remb(1600)
		feed(top, 1002, true, 0x41)
		expect(t, "after the burst", 1000, 1001, 1002)
	})
	t.Run("only repairs withheld", func(t *testing.T) {
		setup(t, "top")
		overload()
		repair(t, 1001)
		waited()
		feed(base, 700, false, 0x67)
		repair(t, 1000, 1001)
		expect(t, "during the keyframe", 1000, 1001, 1002)
	})
	t.Run("late packet after the pause", func(t *testing.T) {
		setup(t, "top")
		for sequence := uint16(1002); sequence <= 1030; sequence++ {
			if sequence != 1029 {
				feed(top, sequence, true, 0x41)
			}
		}
		overload()
		report(30, 21)
		repair(t, 1001)
		viewer.adaptation.forceTarget("top", time.Now())
		feed(top, 1029, true, 0x41) // older than the last report
		for range 5 {
			report(20, 14)
		}
		viewer.adaptation.forceTarget("base", time.Now())
		if !viewer.router.leavesLayer(viewer, time.Now()) {
			t.Fatal("a new overload is not noticed")
		}
	})
	t.Run("switch while waiting for a keyframe", func(t *testing.T) {
		setup(t, "top")
		viewer.markNeedsKeyframe() // no overload: a packet was dropped
		time.Sleep(100 * time.Millisecond)
		viewer.adaptation.forceTarget("base", time.Now())
		feed(base, 700, false, 0x67)
		repair(t, 1000, 1001)
		expect(t, "during the keyframe", 1000, 1001, 1002)
		if step := sent[2].Timestamp - sent[1].Timestamp; step < startClockRate/10 {
			t.Fatalf("after 100 ms without video the timestamps go on after %d ticks", step)
		}
	})
	t.Run("no lower keyframe", func(t *testing.T) {
		setup(t, "top")
		overload()
		for sequence := uint16(1002); sequence < 1050; sequence++ {
			feed(top, sequence, true, 0x41)
		}
		viewer.adaptation.overloadedAt = time.Now().Add(-overloadHold - time.Millisecond)
		viewer.adaptation.lossyAt = viewer.adaptation.overloadedAt
		feed(top, 1050, true, 0x41) // useless without the frames before it
		if expect(t, "after a second without the lower layer", 1000, 1001); len(top.upstreamQueue) != 1 {
			t.Fatal("the publisher was not asked for a keyframe of the old layer")
		}
		feed(top, 1051, true, 0x65)
		repair(t, 1040, 1041)
		expect(t, "with the old layer again", 1000, 1001, 1051)
		// The viewer takes the numbers that it did not get for lost packets.
		highest, total = 1051, total+49
		reportAt(highest, total, 255)
		if viewer.router.leavesLayer(viewer, time.Now()) {
			t.Fatal("the pause itself counts as overload")
		}
		for range 5 {
			report(10, 7)
		}
		if !viewer.router.leavesLayer(viewer, time.Now()) {
			t.Fatal("a new overload is not noticed")
		}
	})
	silence := func(source *sfuPublishedTrack) {
		source.lastPacketAt.Add(-int64(1100 * time.Millisecond))
	}
	// Frames of 33 ms arrive over the given time.
	arrive := func(source *sfuPublishedTrack, over time.Duration, sizes ...int) {
		source.rateSince, source.rateBytes = time.Now().Add(-over), 0
		for i, size := range sizes {
			source.packetClock = func() time.Time {
				return time.Now().Add(over * time.Duration(i-len(sizes)+1) / time.Duration(len(sizes)))
			}
			source.rememberPacket(recoveryTestPacket(uint16(950+i), true, make([]byte, size)...), layerDelta)
		}
		source.packetClock = nil
	}
	frame := 1500 * 33 / 8
	// Browsers lower their report when packets take longer and longer to arrive.
	// The queue on the way fills then, but nothing is lost yet.
	for _, test := range []struct {
		name, want string
		reports    []float32
		before     func()
		keeps      bool // the current layer until the next one is there
	}{
		{name: "room for the middle layer", reports: []float32{734}, want: "middle"},
		{name: "no room for the middle layer", reports: []float32{357}, want: "base"},
		{name: "no room for any layer", reports: []float32{100}, want: "base"},
		{name: "more reports", reports: []float32{734, 725, 725, 725}, want: "middle"},
		{name: "a little too slow", reports: []float32{1400, 1100}},
		{name: "an empty report", reports: []float32{0}},
		{name: "a huge report", reports: []float32{2.4e21}},
		// The publisher's upload is slow, not the viewer's link. The layer may stop
		// soon, but what comes of it still reaches the viewer.
		{name: "a slow upload", reports: []float32{1400, 260}, want: "base", keeps: true, before: func() { arrive(top, time.Second, frame, frame, frame, frame, frame, frame) }},
		{name: "a slow upload and the same report again", reports: []float32{1400, 260, 260, 260, 260}, want: "base", keeps: true, before: func() { arrive(top, time.Second, frame, frame, frame, frame, frame, frame) }},
		{name: "a slow upload and room for the middle layer", reports: []float32{1400, 700, 640}, want: "base", keeps: true, before: func() { arrive(top, time.Second, frame, frame, frame, frame, frame, frame) }},
		{name: "a slow upload that recovers", reports: []float32{1400, 260, 1100}, before: func() { arrive(top, time.Second, frame, frame, frame, frame, frame, frame) }},
		// The picture gets still while the queue in front of the viewer is full.
		{name: "a slow link and less to send", reports: []float32{1400, 260, 150}, want: "base", before: func() {
			arrive(top, time.Second, frame, frame, frame, frame, frame, frame)
			viewer.adaptation.minimumRTT, viewer.adaptation.lastRTT = 40, 150
		}},
		{name: "a little less than usual is no slow upload", reports: []float32{1400, 950}, want: "middle", keeps: true, before: func() {
			sizes := make([]int, 26) // instead of 30 frames
			for i := range sizes {
				sizes[i] = frame
			}
			arrive(top, time.Second, sizes...)
		}},
		// Chromium reports 85 % of what arrives, again and again, so the report gets far
		// lower than what the publisher still sends.
		{name: "a slow upload and a report that keeps falling", reports: []float32{1400, 260, 221, 188, 160, 136, 115}, want: "base", keeps: true, before: func() { arrive(top, time.Second, frame, frame, frame, frame, frame, frame) }},
		{name: "a large keyframe", reports: []float32{1400, 1250}, before: func() {
			arrive(top, 300*time.Millisecond, frame, 10*frame, frame, frame, frame, frame, frame, frame, frame)
		}},
		{name: "a silent layer", reports: []float32{734}, before: func() { silence(middle) }, want: "base"},
		{name: "only silent layers", reports: []float32{734}, before: func() { silence(middle); silence(base) }},
	} {
		t.Run("bandwidth report/"+test.name, func(t *testing.T) {
			setup(t, "top")
			if test.before != nil {
				test.before()
			}
			remb(test.reports...)
			feed(top, 1002, true, 0x41)
			if test.want == "" {
				expect(t, "without an overload", 1000, 1001, 1002)
				return
			}
			if test.keeps {
				expect(t, "after the report", 1000, 1001, 1002)
			} else {
				expect(t, "after the report", 1000, 1001)
			}
			next := map[string]*sfuPublishedTrack{"base": base, "middle": middle}[test.want]
			if test.keeps {
				feed(next, 699, true, 0x41)
			}
			if len(next.upstreamQueue) != 1 || len(base.upstreamQueue)+len(middle.upstreamQueue) != 1 {
				t.Fatalf("the publisher got %d requests for base and %d for middle", len(base.upstreamQueue), len(middle.upstreamQueue))
			}
			feed(next, 700, true, 0x65)
			if test.keeps {
				expect(t, "with the lower layer", 1000, 1001, 1002, 1003)
			} else {
				expect(t, "with the lower layer", 1000, 1001, 1002)
			}
		})
	}
	t.Run("bandwidth report/after a step up", func(t *testing.T) {
		setup(t, "middle")
		remb(760) // as much as a browser reports for this layer on any link
		viewer.adaptation.forceTarget("top", time.Now())
		feed(top, 700, true, 0x65)
		remb(800, 800)
		feed(top, 701, true, 0x41)
		expect(t, "while the reports rise", 1000, 1001, 1002, 1003)
		remb(765)
		feed(top, 702, true, 0x41)
		expect(t, "after a lower report", 1000, 1001, 1002, 1003)
	})
	t.Run("bandwidth report/lowest layer", func(t *testing.T) {
		setup(t, "base")
		remb(60)
		feed(base, 1002, true, 0x41)
		expect(t, "without a lower layer", 1000, 1001, 1002)
	})
	t.Run("no decision yet", func(t *testing.T) {
		setup(t, "top")
		report(30, 21) // the choice of a lower layer needs a second report
		feed(top, 1002, true, 0x41)
		expect(t, "before the server can change the layer", 1000, 1001, 1002)
	})
	t.Run("old reports", func(t *testing.T) {
		setup(t, "top")
		report(20, 10)
		report(1, 0)
		waited()
		feed(middle, 700, false, 0x67)
		report(10, 7) // these are still about the old layer
		report(20, 14)
		report(1, 0)
		feed(middle, 701, true, 0x65)
		expect(t, "after reports from before the switch", 1000, 1001, 1002, 1003)
	})
	for _, test := range []struct {
		name   string
		report func()
	}{
		{"random loss", func() {
			for range 8 {
				report(1, 1)
				report(9, 0)
			}
		}},
		{"lost report", func() {
			report(1, 1)
			highest += 100
			report(1, 1)
			report(1, 1)
		}},
		{"late report", func() {
			report(1, 1)
			report(1, 1)
			report(1, 1)
			reportAt(highest+101, total+1, 255)
			reportAt(highest+100, total, 0)
			reportAt(highest+102, total+2, 255)
			reportAt(highest+122, (total-5)&0xffffff, 0) // repairs lower the total, even below 0
		}},
		{"first report", func() {
			viewer.adaptation = newAdaptiveRenditionController("top")
			reportAt(700, 600, 255)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setup(t, "top")
			test.report()
			viewer.adaptation.forceTarget("base", time.Now())
			feed(top, 1002, true, 0x41)
			expect(t, "without an overload", 1000, 1001, 1002)
		})
	}
	t.Run("lowest layer", func(t *testing.T) {
		setup(t, "base")
		overload()
		feed(base, 1002, true, 0x41)
		expect(t, "without a lower layer", 1000, 1001, 1002)
		viewer.adaptation.forceTarget("top", time.Now())
		feed(base, 1003, true, 0x41)
		expect(t, "before a higher layer", 1000, 1001, 1002, 1003)
	})
	t.Run("during the start", func(t *testing.T) {
		setup(t, "top")
		overload()
		viewer.starting = true // it takes no packets of other layers yet
		if viewer.router.leavesLayer(viewer, time.Now()) {
			t.Fatal("the start lost its layer")
		}
		// It went on sending, so the wait for room in the queue begins after it.
		time.Sleep(queueRoomTime)
		viewer.router.leavesLayer(viewer, time.Now())
		viewer.starting = false
		if _, room := viewer.adaptation.escapeLayer(time.Now()); room {
			t.Fatal("the keyframe does not wait until the queue has room")
		}
	})
}

// watchLink plays a viewer behind a link whose rate changes over time, and
// returns its layer in every second. The browser reports like Chromium: 85 % of
// what arrives, if that is less than before, while the queue grows. It repeats that
// for 10 seconds, and then reports 8 % more each second, up to 1.5 times what
// arrives plus 10 kbps.
func watchLink(c *adaptiveRenditionController, rates map[string]int, seconds int, link func(second int) int) []string {
	var layers, rids []string
	for rid := range rates {
		rids = append(rids, rid)
	}
	now := c.lastFeedback // an earlier call's end
	report, held, queue, highest, total := 2000, 0, 0, uint32(1000), uint32(0)
	if !now.IsZero() {
		report, highest, total = c.bandwidthKbps, c.lossHighest, c.lossTotal
	} else {
		now = time.Now()
	}
	for second := range seconds {
		now = now.Add(time.Second)
		capacity, sent := link(second), rates[c.current()]
		grown := queue + sent - capacity
		lost := max(0, grown-capacity/2) // the queue holds half a second
		before := queue
		queue = min(max(0, grown), capacity/2)
		arrived := min(sent, capacity)
		if less := arrived * 85 / 100; queue > before && less < report {
			report, held = less, 10
		} else if limit := arrived*3/2 + 10; held > 0 {
			held--
		} else if report < limit {
			report = min(report*108/100+1, limit)
		}
		highest, total = highest+uint32(sent/9), total+uint32(lost/9)
		c.noteLoss(highest, total, now)
		c.observeLossReportWithRTT(float64(lost)/float64(sent), 40+queue*1000/capacity, true, now, rids)
		for range 5 { // it repeats a report
			c.noteBandwidth(report, rates[c.current()], rates, now)
			c.observeREMB(float32(report)*1000, now, rids)
		}
		target, _ := c.escapeLayer(now)
		if target == "" && second%2 == 0 {
			target = c.desiredRID
		}
		if target != "" && c.applyAtKeyframe(target, now.Add(queueRoomTime)) {
			c.restartLoss(uint16(highest))
		}
		layers = append(layers, c.current())
	}
	return layers
}

func TestViewerReturnsToTheHighLayerWhenTheLinkAllowsIt(t *testing.T) {
	t.Parallel()
	const good = 20_000
	raises := func(layers []string) (at []int) {
		for i := 1; i < len(layers); i++ {
			from, _ := sfuRenditionRank(layers[i-1])
			if to, _ := sfuRenditionRank(layers[i]); to > from {
				at = append(at, i)
			}
		}
		return at
	}
	// A layer of a still picture sends little, and a browser cannot report much
	// more than what arrives.
	for _, base := range []int{30, 100, 150, 180, 210} {
		t.Run(fmt.Sprintf("short stall/base sends %d", base), func(t *testing.T) {
			rates := map[string]int{"base": base, "middle": 500, "top": 1500}
			layers := watchLink(newAdaptiveRenditionController("top"), rates, 60, func(second int) int {
				if second == 5 || second == 6 {
					return 250
				}
				return good
			})
			if layers[8] == "top" {
				t.Fatal("fixture: the stall has no effect")
			}
			if layers[45] != "top" || layers[59] != "top" {
				t.Fatalf("on a good link, 40 seconds after a stall of two seconds: %v", layers)
			}
		})
	}
	for _, slow := range []int{200, 250, 420, 470, 865, 1300} { // for ten minutes
		t.Run(fmt.Sprintf("slow link/%d kbps", slow), func(t *testing.T) {
			rates := map[string]int{"base": 150, "middle": 500, "top": 1500}
			c := newAdaptiveRenditionController("top")
			layers := watchLink(c, rates, 600, func(int) int { return slow })
			at := raises(layers)
			if len(at) > 15 {
				t.Fatalf("%d steps up in ten minutes, at %v", len(at), at)
			}
			if len(at) < 2 {
				t.Fatalf("steps up at %v: the viewer would not notice a better link", at)
			}
			if slow > 500 && slices.Contains(layers, "base") {
				t.Fatalf("the middle layer fits: %v", layers)
			}
			// Every packet waits longer meanwhile, and then packets are lost.
			for _, start := range at {
				if start+6 < len(layers) && layers[start+6] == layers[start] && rates[layers[start]] > slow {
					t.Fatalf("a layer that does not fit stays for more than 5 seconds, from %d: %v", start, layers)
				}
			}
			if last := at[len(at)-1] - at[len(at)-2]; last > 90 {
				t.Fatalf("%d seconds between the last two steps up", last)
			}
			// The link gets better.
			layers = watchLink(c, rates, 100, func(int) int { return good })
			if layers[99] != "top" {
				t.Fatalf("on a good link after a slow one: %v", layers)
			}
		})
	}
	t.Run("one layer at a time", func(t *testing.T) {
		rates := map[string]int{"base": 150, "middle": 500, "top": 1500}
		c := newAdaptiveRenditionController("base")
		if layers := watchLink(c, rates, 60, func(int) int { return 865 }); !slices.Contains(layers, "middle") ||
			slices.Index(layers, "top") >= 0 && slices.Index(layers, "top") < slices.Index(layers, "middle") {
			t.Fatalf("a link of 865 kbps has room for the middle layer: %v", layers)
		}
	})
	// The rates of the layers count, not a fixed table.
	t.Run("a layer that sends little", func(t *testing.T) {
		c := newAdaptiveRenditionController("top")
		layers := watchLink(c, map[string]int{"base": 40, "middle": 90, "top": 200}, 30, func(int) int { return 400 })
		if slices.Contains(layers, "middle") || slices.Contains(layers, "base") {
			t.Fatalf("the link carries twice the rate of the top layer: %v", layers)
		}
	})
	t.Run("layers that send much", func(t *testing.T) {
		c := newAdaptiveRenditionController("top")
		layers := watchLink(c, map[string]int{"base": 400, "middle": 1500, "top": 4000}, 300, func(int) int { return 2000 })
		if at := raises(layers); layers[20] != "middle" || len(at) > 10 {
			t.Fatalf("steps up at %v: %v", at, layers)
		}
	})
	t.Run("a step up that lasts", func(t *testing.T) {
		rates := map[string]int{"base": 150, "middle": 500, "top": 1500}
		c := newAdaptiveRenditionController("top")
		watchLink(c, rates, 200, func(int) int { return 865 }) // several steps up fail
		watchLink(c, rates, 100, func(int) int { return good })
		layers := watchLink(c, rates, 40, func(second int) int {
			if second < 2 {
				return 250
			}
			return good
		})
		if layers[3] == "top" || layers[39] != "top" {
			t.Fatalf("the old failures still count after 100 good seconds: %v", layers)
		}
	})
	t.Run("long round trip", func(t *testing.T) {
		c := newAdaptiveRenditionController("base")
		rates, rids, now := map[string]int{"base": 150, "middle": 500}, []string{"base", "middle"}, time.Now()
		for second := range 60 { // 300 ms and up to 150 ms of jitter
			now = now.Add(time.Second)
			c.observeLossReportWithRTT(0, 300+second*70%150, true, now, rids)
			c.noteBandwidth(800, rates[c.current()], rates, now)
			c.observeREMB(800_000, now, rids)
			if c.desiredRID != "" {
				c.applyAtKeyframe(c.desiredRID, now)
			}
			if second > 20 && c.current() != "middle" {
				t.Fatalf("after %d seconds on a good but long link the viewer has the layer %s", second, c.current())
			}
		}
	})
	// Without a growing round trip, the link is not the reason for lost packets.
	for _, test := range []struct{ percent, seconds int }{{3, 105}, {5, 105}, {10, 105}} {
		t.Run(fmt.Sprintf("random loss/%d percent", test.percent), func(t *testing.T) {
			rates, rids := map[string]int{"base": 150, "middle": 500, "top": 1500}, []string{"base", "middle", "top"}
			for seed := range int64(5) {
				c := newAdaptiveRenditionController("top")
				rng, now, highest, total, onTop := rand.New(rand.NewSource(seed)), time.Now(), uint32(1000), uint32(0), 0
				for i := range 5 * 120 { // five reports in every second
					now = now.Add(200 * time.Millisecond)
					packets, lost := max(5, rates[c.current()]/45), 0
					for range packets {
						if rng.Intn(100) < test.percent {
							lost++
						}
					}
					highest, total = highest+uint32(packets), total+uint32(lost)
					c.noteLoss(highest, total, now)
					c.observeLossReportWithRTT(float64(lost)/float64(packets), 60+rng.Intn(60), true, now, rids)
					c.noteBandwidth(1300+rng.Intn(100), rates[c.current()], rates, now)
					c.observeREMB(1_300_000, now, rids)
					if c.desiredRID != "" && i%5 == 0 && c.applyAtKeyframe(c.desiredRID, now) {
						c.restartLoss(uint16(highest))
					}
					if c.current() == "top" {
						onTop++
					}
				}
				if onTop < 5*test.seconds {
					t.Fatalf("seed %d: the viewer has the top layer for %d of 120 seconds", seed, onTop/5)
				}
			}
		})
	}
	t.Run("regular short stalls", func(t *testing.T) {
		rates := map[string]int{"base": 150, "middle": 500, "top": 1500}
		layers := watchLink(newAdaptiveRenditionController("top"), rates, 300, func(second int) int {
			if second%30 == 5 {
				return 250
			}
			return good
		})
		base := 0
		for _, layer := range layers[60:] {
			if layer == "base" {
				base++
			}
		}
		if base > 120 {
			t.Fatalf("with a stall of one second in every 30, the viewer has the lowest layer for %d of 240 seconds: %v", base, layers)
		}
	})
	rates, rids := map[string]int{"base": 150, "middle": 500, "top": 1500}, []string{"base", "middle", "top"}
	t.Run("the keyframe comes late", func(t *testing.T) {
		for _, test := range []struct {
			last int
			want bool
		}{{640, true}, {1100, false}} {
			c, now := newAdaptiveRenditionController("top"), time.Now()
			for i, kbps := range []int{1400, 600, 600, 610, 620, 630, test.last, test.last} {
				now = now.Add(400 * time.Millisecond)
				c.noteBandwidth(kbps, 1500, rates, now)
				c.observeREMB(float32(kbps)*1000, now, rids)
				if want := i > 0 && i < 6 || i >= 6 && test.want; c.targetReady("middle", now) != want {
					t.Fatalf("%d kbps in report %d: the viewer waits for middle: %t", kbps, i, !want)
				}
			}
		}
	})
	t.Run("the next layer does not come", func(t *testing.T) {
		rates := map[string]int{"base": 150, "middle": 0, "top": 1500}
		c, now, chosen := newAdaptiveRenditionController("base"), time.Now(), []string{}
		for i := range 5 * 30 {
			now = now.Add(200 * time.Millisecond)
			c.noteBandwidth(225, rates[c.current()], rates, now)
			c.observeREMB(225_000, now, []string{"base", "middle", "top"})
			if want := c.desiredRID; want != "" && (len(chosen) == 0 || chosen[len(chosen)-1] != want) {
				chosen = append(chosen, want)
			}
			if i%5 == 0 && rates[c.desiredRID] > 0 {
				c.applyAtKeyframe(c.desiredRID, now)
			}
		}
		if c.current() != "top" || !slices.Equal(chosen[:2], []string{"middle", "top"}) {
			t.Fatalf("the viewer has %s and chose %v", c.current(), chosen)
		}
	})
	// observe gives the controller one loss report and one bandwidth report.
	observe := func(c *adaptiveRenditionController, now time.Time, lost uint32, kbps int) {
		c.noteLoss(c.lossHighest+100, c.lossTotal+lost, now)
		c.observeLossReportWithRTT(float64(lost)/100, 60, true, now, rids)
		c.noteBandwidth(kbps, rates[c.current()], rates, now)
		c.observeREMB(float32(kbps)*1000, now, rids)
	}
	t.Run("heavy loss without a longer round trip", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("top"), time.Now()
		for range 5 {
			now = now.Add(time.Second)
			observe(c, now, 0, 1400)
		}
		now = now.Add(time.Second)
		if observe(c, now, 35, 1400); c.desiredRID != "" {
			t.Fatalf("after a single bad report the viewer wants %q", c.desiredRID)
		}
		for range 8 {
			now = now.Add(time.Second)
			observe(c, now, 35, 1400)
		}
		if c.desiredRID != "middle" || !c.applyAtKeyframe("middle", now) {
			t.Fatalf("with 35 %% loss the viewer wants %q", c.desiredRID)
		}
		c.restartLoss(uint16(c.lossHighest))
		for range 3 {
			now = now.Add(time.Second)
			if observe(c, now, 0, 600); c.desiredRID != "" {
				t.Fatalf("without loss after the switch the viewer wants %q", c.desiredRID)
			}
		}
	})
	// after plays one report in every second and returns the second in which the
	// viewer wants the layer, or -1.
	after := func(c *adaptiveRenditionController, now *time.Time, want string, seconds, kbps int) int {
		for second := range seconds {
			*now = now.Add(time.Second)
			if observe(c, *now, 0, kbps); c.desiredRID == want {
				return second
			}
		}
		return -1
	}
	leave := func(t *testing.T, c *adaptiveRenditionController, now time.Time, kbps int, want string) {
		t.Helper()
		observe(c, now, 0, 1400)
		if observe(c, now, 0, kbps); c.desiredRID != want || !c.applyAtKeyframe(want, now) {
			t.Fatalf("fixture: with %d kbps the viewer wants %q", kbps, c.desiredRID)
		}
		c.restartLoss(uint16(c.lossHighest))
	}
	t.Run("the browser holds its low report", func(t *testing.T) {
		for _, test := range []struct {
			kbps     int
			on, next string
		}{{600, "middle", "top"}, {90, "base", "middle"}} {
			c, now := newAdaptiveRenditionController("top"), time.Now()
			leave(t, c, now, test.kbps, test.on)
			if second := after(c, &now, test.next, 15, test.kbps); second < 4 || second > 8 {
				t.Fatalf("with %d kbps all the time, the viewer tries %s after %d seconds", test.kbps, test.next, second)
			}
		}
	})
	t.Run("room for the next layer", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("top"), time.Now()
		leave(t, c, now, 600, "middle")
		if second := after(c, &now, "top", 5, 750); second != 0 {
			t.Fatalf("the viewer tries top after %d seconds", second)
		}
	})
	t.Run("a lower report starts the calm time again", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("top"), time.Now()
		leave(t, c, now, 650, "middle")
		after(c, &now, "top", 3, 650)
		if second := after(c, &now, "top", 15, 600); second < 4 || second > 8 {
			t.Fatalf("the viewer tries top after %d seconds", second)
		}
	})
	t.Run("a step up starts the calm time again", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("base"), time.Now()
		after(c, &now, "", 20, 160)
		if after(c, &now, "", 4, 230); !c.applyAtKeyframe("middle", now) {
			t.Fatalf("fixture: the viewer wants %q", c.desiredRID)
		}
		if second := after(c, &now, "top", 15, 600); second < 4 || second > 8 {
			t.Fatalf("the viewer tries top after %d seconds", second)
		}
	})
	t.Run("a longer way", func(t *testing.T) { // other packets take the same way
		c, now := newAdaptiveRenditionController("top"), time.Now()
		rtt := func(ms int) { c.observeLossReportWithRTT(0, ms, true, now, rids) }
		rtt(40)
		c.noteBandwidth(1400, 1500, rates, now)
		rtt(300)
		if c.noteBandwidth(1500, 1500, rates, now); c.choice != "top" {
			t.Fatalf("without a step up before, a longer round trip alone makes the viewer choose %q", c.choice)
		}
		if c.noteBandwidth(600, 1500, rates, now); !c.applyAtKeyframe("middle", now) {
			t.Fatal("fixture: the viewer keeps top")
		}
		c.restartLoss(0)
		rtt(300)
		c.forceTarget("top", now)
		c.applyAtKeyframe("top", now)
		rtt(300)
		if c.noteBandwidth(1500, 1500, rates, now.Add(time.Second)); c.choice != "top" {
			t.Fatalf("the round trip from before the step down counts, and the viewer chooses %q", c.choice)
		}
	})
	t.Run("a paused layer gets its time every time", func(t *testing.T) {
		c, now, paused := newAdaptiveRenditionController("base"), time.Now(), map[string]int{"base": 150, "middle": 0, "top": 1500}
		for i, want := range []string{"middle", "base", "middle"} {
			now = now.Add(20 * time.Second)
			c.noteBandwidth([]int{230, 160, 230}[i], 150, paused, now)
			if c.choice != want {
				t.Fatalf("report %d: the viewer chooses %q, want %q", i, c.choice, want)
			}
		}
	})
	t.Run("waits between failed steps up", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("base"), time.Now()
		to := func(rid string, later time.Duration) {
			t.Helper()
			now = now.Add(later)
			if c.forceTarget(rid, now); !c.applyAtKeyframe(rid, now) {
				t.Fatalf("fixture: no switch to %s", rid)
			}
		}
		for i, want := range []time.Duration{20, 40, 60, 60} {
			to("top", time.Hour)
			to("base", time.Second)
			if wait := c.raiseAfter.Sub(now); wait != want*time.Second {
				t.Fatalf("after %d failures the viewer waits %v", i+1, wait)
			}
		}
		if observe(c, now, 0, 230); c.desiredRID != "middle" {
			t.Fatalf("top failed, and the viewer wants %q instead of middle", c.desiredRID)
		}
		to("top", time.Hour)
		to("base", time.Hour) // this step up was a success
		to("top", time.Hour)
		to("base", time.Second)
		if wait := c.raiseAfter.Sub(now); wait != 20*time.Second {
			t.Fatalf("after a success the viewer waits %v", wait)
		}
	})
	t.Run("no more bandwidth reports", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("top"), time.Now()
		observe(c, now, 0, 5000)
		for second := 0; c.desiredRID == ""; second++ {
			now = now.Add(time.Second)
			c.observeLossReportWithRTT(0.3, 60, true, now, rids)
			if second > 30 {
				t.Fatal("the last bandwidth report counts for ever")
			}
		}
	})
	t.Run("a silent layer and other reports", func(t *testing.T) {
		c, now := newAdaptiveRenditionController("top"), time.Now()
		observe(c, now, 0, 5000)
		c.forceTarget("base", now)
		observe(c, now.Add(time.Second), 0, 5000)
		if now = now.Add(time.Second); !c.applyAtKeyframe("base", now) {
			t.Fatal("a report ended the switch away from a silent layer")
		}
		if c.observeLossReportWithRTT(0, 60, true, now, rids); c.desiredRID != "" {
			t.Fatalf("right after the switch the viewer wants %q again", c.desiredRID)
		}
		c.forceTarget("middle", now)
		c.observeREMB(5_000_000, now, []string{"top"}) // the other layers have ended
		if c.desiredRID == "middle" {
			t.Fatal("the viewer waits for a layer that has ended")
		}
	})
	t.Run("the layer ends while the viewer waits", func(t *testing.T) {
		rates := map[string]int{"base": 150, "middle": 500, "top": 1500}
		c := newAdaptiveRenditionController("top")
		for second := 0; c.current() != "base" || !c.raiseAfter.After(c.lastFeedback.Add(5*time.Second)); second++ {
			watchLink(c, rates, 1, func(int) int { return 250 })
			if second > 300 {
				t.Fatal("fixture: the viewer never waits on the lowest layer")
			}
		}
		now := c.lastFeedback.Add(time.Second)
		c.forceTarget("middle", now)
		c.observeREMB(200_000, now, []string{"middle", "top"})
		if !c.applyAtKeyframe("middle", now) {
			t.Fatal("the viewer stays without video")
		}
	})
}

// layerFeed is a publisher with three layers and one viewer, on a simulated clock.
type layerFeed struct {
	router *sfuRouter
	layers map[string]*sfuPublishedTrack
	viewer *sfuSubscription
	clock  time.Time
	every  time.Duration     // between two frames
	size   int               // of a frame
	slower map[string]uint16 // layers that send only every nth frame
	last   time.Time         // the viewer's last packet
	asked  map[string]int
	frames uint16
}

func newLayerFeed(from string) *layerFeed {
	f := &layerFeed{
		router: &sfuRouter{joinFromHistory: true}, layers: map[string]*sfuPublishedTrack{}, clock: time.Now(),
		every: 33 * time.Millisecond, size: 1, asked: map[string]int{},
	}
	var sources []*sfuPublishedTrack
	for _, name := range []string{"base", "middle", "top"} {
		source := recoveryTestSource("camera")
		source.key.Layer, source.packetClock = name, func() time.Time { return f.clock }
		f.layers[name] = source
		sources = append(sources, source)
	}
	f.viewer = recoveryTestSubscription(f.router, f.layers[from], func(*rtp.Packet) error {
		f.last = f.clock
		return nil
	})
	f.viewer.candidateSources, f.viewer.adaptation = sources, newAdaptiveRenditionController(from)
	f.viewer.adaptiveSourceMode.Store(true)
	f.viewer.activeSource.Store(f.layers[from])
	return f
}

// send sends one frame of every layer for the given time, the lowest layer first.
// A keyframe comes when the server has asked for one.
func (f *layerFeed) send(over time.Duration, silent ...string) {
	for end := f.clock.Add(over); f.clock.Before(end); {
		f.clock = f.clock.Add(f.every)
		f.frames++
		for _, name := range []string{"base", "middle", "top"} {
			source := f.layers[name]
			if source == nil || f.slower[name] > 0 && f.frames%f.slower[name] != 0 {
				continue
			}
			packet, l := recoveryTestPacket(f.frames, true, append([]byte{0x41}, make([]byte, f.size)...)...), layerDelta
			if slices.Contains(silent, name) {
				// Browsers measure their upload with empty packets.
				packet = &rtp.Packet{Header: rtp.Header{SequenceNumber: f.frames, Padding: true}, PaddingSize: 255}
			} else if len(source.upstreamQueue) > 0 {
				<-source.upstreamQueue
				f.asked[name]++
				packet, l = recoveryTestPacket(f.frames, true, 0x65, 1), layerKey
			}
			source.rememberPacket(packet, l)
			f.router.enqueueRTPFromSource(f.viewer, source, packet, l, f.clock)
			for len(f.viewer.rtpQueue) > 0 {
				f.router.forwardQueuedRTP(f.viewer, <-f.viewer.rtpQueue)
			}
		}
	}
}

func (f *layerFeed) layer() string {
	if active := f.viewer.activeSource.Load(); active != nil {
		return active.key.Layer
	}
	return ""
}

// A publisher with a weak upload stops its higher layers. Their tracks stay.
func TestViewerLeavesASilentLayer(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, from, want string
		silent           []string
	}{
		{"top", "top", "middle", []string{"top"}},
		{"top and middle", "top", "base", []string{"top", "middle"}},
		{"middle", "middle", "base", []string{"middle"}},
		{"base", "base", "middle", []string{"base"}},
		{"another layer", "middle", "middle", []string{"top"}},
		{"nothing sends", "top", "top", []string{"base", "middle", "top"}},
	} {
		for _, sentBefore := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/sent before %t", test.name, sentBefore), func(t *testing.T) {
				f := newLayerFeed(test.from)
				if sentBefore {
					if f.send(2 * time.Second); f.last != f.clock {
						t.Fatal("fixture: no video at first")
					}
				}
				f.send(1200*time.Millisecond, test.silent...)
				if got := f.layer(); got != test.want {
					t.Fatalf("after %v went silent the viewer has %q, want %q", test.silent, got, test.want)
				}
				if len(test.silent) < 3 && f.last != f.clock {
					t.Fatalf("no video for %v, although other layers send", f.clock.Sub(f.last))
				}
			})
		}
	}
	t.Run("one after another", func(t *testing.T) {
		f := newLayerFeed("top")
		f.send(2 * time.Second)
		f.send(400*time.Millisecond, "top")
		f.send(1200*time.Millisecond, "top", "middle")
		if f.layer() != "base" || f.last != f.clock {
			t.Fatalf("the viewer has %q and got its last packet %v ago", f.layer(), f.clock.Sub(f.last))
		}
	})
	// The lowest layer's frame arrives just before the others.
	for _, every := range []time.Duration{200, 400, 600, 1000, 2000} {
		for _, layers := range [][]string{{"base", "middle", "top"}, {"base", "top"}} {
			t.Run(fmt.Sprintf("a still screen/%d ms/%d layers", every, len(layers)), func(t *testing.T) {
				f := newLayerFeed("top")
				if len(layers) == 2 {
					f.viewer.removeCandidateSource(f.layers["middle"], f.clock)
					delete(f.layers, "middle")
				}
				f.every = every * time.Millisecond
				f.send(time.Minute)
				if f.layer() != "top" || f.asked["base"]+f.asked["middle"] > 0 {
					t.Fatalf("the viewer has %q, and the publisher got %v requests", f.layer(), f.asked)
				}
			})
		}
	}
	t.Run("the rates of a still screen", func(t *testing.T) {
		for _, every := range []time.Duration{33, 1000, 3000} {
			f := newLayerFeed("top")
			f.every, f.size = every*time.Millisecond, 4000
			f.send(10 * f.every)
			before := f.clock.Add(f.every - time.Millisecond) // the next frame
			if sending, rates := f.viewer.layerRates(before); sending == 0 || rates["base"] == 0 || rates["middle"] == 0 || rates["top"] == 0 {
				t.Fatalf("a frame every %v: the viewer's layer sends %d kbps, and the rates are %v", f.every, sending, rates)
			}
			f.send(max(4*f.every, 1200*time.Millisecond), "middle")
			if _, rates := f.viewer.layerRates(f.clock); rates["base"] == 0 || rates["middle"] != 0 || rates["top"] == 0 {
				t.Fatalf("a frame every %v, middle is silent: the rates are %v", f.every, rates)
			}
		}
	})
	t.Run("the publisher stalls", func(t *testing.T) {
		f := newLayerFeed("top")
		for range 10 {
			f.send(2 * time.Second)
			f.clock = f.clock.Add(700 * time.Millisecond)
		}
		if f.layer() != "top" || f.asked["base"]+f.asked["middle"] > 0 {
			t.Fatalf("the viewer has %q, and the publisher got %v requests", f.layer(), f.asked)
		}
	})
	t.Run("a layer that begins late", func(t *testing.T) {
		f := newLayerFeed("top")
		f.send(800*time.Millisecond, "top")
		f.send(time.Second)
		if f.layer() != "top" || f.asked["base"]+f.asked["middle"] > 0 {
			t.Fatalf("the viewer has %q, and the publisher got %v requests", f.layer(), f.asked)
		}
	})
	t.Run("a layer already chosen", func(t *testing.T) {
		f := newLayerFeed("top")
		f.send(2 * time.Second)
		f.send(330*time.Millisecond, "top")
		f.viewer.adaptation.noteBandwidth(200, 300, map[string]int{"base": 150, "middle": 500, "top": 1500}, f.clock)
		f.clock = f.clock.Add(300 * time.Millisecond)
		f.viewer.leaveSilentLayer(f.layers["middle"], f.clock)
		if !f.viewer.adaptation.wants("base") {
			t.Fatal("the viewer's link has room for base only, but it now wants another layer")
		}
	})
	t.Run("a step up is waiting", func(t *testing.T) {
		f := newLayerFeed("middle")
		f.send(2 * time.Second)
		rates, rids := map[string]int{"base": 150, "middle": 500, "top": 1500}, []string{"base", "middle", "top"}
		f.viewer.adaptation.noteBandwidth(800, 500, rates, f.clock)
		f.viewer.adaptation.observeREMB(800_000, f.clock, rids)
		if !f.viewer.adaptation.wants("top") || f.viewer.adaptation.targetReady("top", f.clock) {
			t.Fatal("fixture: no step up is waiting")
		}
		f.send(700*time.Millisecond, "middle")
		if f.layer() != "top" || f.last != f.clock {
			t.Fatalf("the viewer has %q and got its last packet %v ago", f.layer(), f.clock.Sub(f.last))
		}
	})
	t.Run("the layer ends and the next one is silent", func(t *testing.T) {
		f := newLayerFeed("top")
		f.send(2 * time.Second)
		f.send(400*time.Millisecond, "middle")
		f.viewer.removeCandidateSource(f.layers["top"], f.clock)
		delete(f.layers, "top")
		f.send(1200*time.Millisecond, "middle")
		if f.layer() != "base" || f.last != f.clock {
			t.Fatalf("the viewer has %q and got its last packet %v ago", f.layer(), f.clock.Sub(f.last))
		}
	})
	t.Run("the layer ends before the others begin", func(t *testing.T) {
		f := newLayerFeed("top")
		f.send(2*time.Second, "base", "middle")
		f.viewer.removeCandidateSource(f.layers["top"], f.clock)
		delete(f.layers, "top")
		f.clock = f.clock.Add(4 * time.Second)
		f.send(1500 * time.Millisecond)
		if f.layer() == "" || f.last != f.clock {
			t.Fatalf("the viewer has %q and got its last packet %v ago", f.layer(), f.clock.Sub(f.last))
		}
	})
	t.Run("the lowest layer has fewer frames", func(t *testing.T) {
		for phase := range time.Duration(8) {
			f := newLayerFeed("middle")
			f.slower = map[string]uint16{"base": 4}
			f.send(2*time.Second + phase*f.every)
			f.send(1200*time.Millisecond, "middle")
			if f.layer() != "base" || f.asked["top"] > 0 {
				t.Fatalf("phase %d: the viewer has %q, and the publisher got %v requests", phase, f.layer(), f.asked)
			}
			f.send(5 * time.Second)
			if f.layer() != "base" || f.asked["middle"]+f.asked["top"] > 0 {
				t.Fatalf("phase %d: later the viewer has %q, and the publisher got %v requests", phase, f.layer(), f.asked)
			}
		}
	})
	t.Run("the switch at the same time", func(t *testing.T) {
		for range 3000 {
			f := newLayerFeed("top")
			f.viewer.othersSendSince.Store(1)
			f.viewer.writeRTPOverride = func(*rtp.Packet) error { return nil }
			done := make(chan struct{})
			go func() { // the viewer's worker
				defer close(done)
				for queued := range f.viewer.rtpQueue {
					f.router.forwardQueuedRTP(f.viewer, queued)
				}
			}()
			for i := range uint16(9) {
				f.clock = f.clock.Add(f.every)
				packet, l := recoveryTestPacket(i, true, 0x41, 1), layerDelta
				if i == 4 {
					packet, l = recoveryTestPacket(i, true, 0x65, 1), layerKey
				}
				f.layers["base"].rememberPacket(packet, l)
				f.router.enqueueRTPFromSource(f.viewer, f.layers["base"], packet, l, f.clock)
			}
			close(f.viewer.rtpQueue)
			<-done
			if f.layer() == "base" && f.viewer.adaptation.wants("base") {
				t.Fatal("the viewer has base and still waits for it")
			}
		}
	})
	t.Run("the second layer comes", func(t *testing.T) { // for the race detector
		base, top := recoveryTestSource("camera"), recoveryTestSource("camera")
		base.key.Layer, top.key.Layer = "base", "top"
		viewer := recoveryTestSubscription(&sfuRouter{}, top, func(*rtp.Packet) error { return nil })
		viewer.candidateSources = []*sfuPublishedTrack{top}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 1000 {
				viewer.leaveSilentLayer(base, time.Now())
			}
		}()
		viewer.addAdaptiveSource(base)
		<-done
	})
}

// A viewer that joins must not wait for a keyframe of a layer that sends nothing.
func TestJoiningViewerDoesNotWaitForASilentLayer(t *testing.T) {
	t.Parallel()
	for _, sentBefore := range []bool{false, true} {
		t.Run(fmt.Sprintf("sent before %t", sentBefore), func(t *testing.T) { testJoinWithASilentLayer(t, sentBefore) })
	}
}

func testJoinWithASilentLayer(t *testing.T, sentBefore bool) {
	t.Parallel()
	f := newLayerFeed("top")
	if sentBefore { // its keyframe is no longer in the history
		for i := uint16(1); i < 20; i++ {
			f.layers["top"].rememberPacket(recoveryTestPacket(i, true, 0x41, 1), layerDelta)
		}
	}
	first := make(chan time.Time, 1)
	f.viewer.writeRTPOverride = func(*rtp.Packet) error {
		select {
		case first <- time.Now():
		default:
		}
		return nil
	}
	for _, source := range f.layers {
		source.packetClock = nil
	}
	startTestSubscription(t, f.viewer)() // connects
	started, done := time.Now(), make(chan struct{})
	go func() {
		defer close(done)
		f.router.startFromHistory(f.viewer)
		for {
			select {
			case queued := <-f.viewer.rtpQueue:
				f.router.forwardQueuedRTP(f.viewer, queued)
			case <-t.Context().Done():
				return
			}
		}
	}()
	for i := uint16(1); ; i++ {
		for _, name := range []string{"base", "middle"} {
			source := f.layers[name]
			packet, l := recoveryTestPacket(i, true, 0x41, 1), layerDelta
			if len(source.upstreamQueue) > 0 {
				<-source.upstreamQueue
				packet, l = recoveryTestPacket(i, true, 0x65, 1), layerKey
			}
			source.rememberPacket(packet, l)
			f.router.enqueueRTPFromSource(f.viewer, source, packet, l, time.Now())
		}
		select {
		case at := <-first:
			if wait := at.Sub(started); wait > 1500*time.Millisecond || f.layer() != "middle" {
				t.Fatalf("the first packet came after %v from layer %q", wait, f.layer())
			}
			return
		case <-time.After(33 * time.Millisecond):
			if time.Since(started) > 5*time.Second {
				t.Fatal("no video for 5 seconds")
			}
		}
	}
}
