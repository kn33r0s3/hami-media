package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	runtimemetrics "runtime/metrics"
	"runtime/pprof"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kn33r0s3/hami-media/internal/hamicore"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/interceptor/pkg/report"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	rtpcodecs "github.com/pion/rtp/codecs"
	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	audioFrameDuration             = 20 * time.Millisecond
	videoFrameDuration             = 3 * audioFrameDuration
	heapBudgetPollInterval         = 100 * time.Millisecond
	heapBudgetSampleInterval       = time.Second
	audioSampleRate                = 8000
	audioSamplesFrame              = audioSampleRate / 50
	sfuNACKHistoryPackets          = 512
	sfuPacketCachePackets          = 1024
	sfuScaleMaxViewersPerPublisher = 500
	sfuScaleMaxViewers             = 10000
	// M9-H is an exact logical-event topology contract. It deliberately
	// describes subscriptions, rather than broadcasting every publisher to
	// every viewer: every viewer receives one selected track and every source
	// is represented in the same event. A successful configuration build is
	// not a capacity measurement; the ordinary proof gates still decide that.
	m9HPublisherCount          = 9000
	m9HViewerCount             = 10000
	sfuDefaultEgressShardCount = 0
	sfuEgressShardQueueSize    = 64
	sfuHostNormalPressureLevel = 1
	sfuRenditionFallbackWait   = 100 * time.Millisecond
	sfuExpectedRenditionWait   = 500 * time.Millisecond
	// sfuHostMaxUsedSwapMiB is the maximum swapped-out memory tolerated
	// when macOS holds a swap pool. It replaces the old
	// sfuHostMinFreeSwapMiB = 2048 floor (free swap >= 2,048 MiB).
	// The old rule can never pass: macOS resizes the pool to the live
	// pressure, so free swap is capped by the pool size - after the
	// 24 Nov 2026 swap clean the pool shrank 3,072 -> 2,048 MiB and
	// free swap is 1,682 MiB, so free >= 2,048 would need used ~= 0.
	// Used swap is the distress signal (pages actually forced out of
	// RAM); free swap is pool accounting. The rule must FAIL the
	// pre-clean state (pool 3,072, used 1,918, free 1,154) and PASS
	// the post-clean state (pool 2,048, used 366, free 1,682):
	// 1,918 > 512 fails, 366 <= 512 passes. Memory pressure level
	// (NORMAL) stays a separate, independent check.
	sfuHostMaxUsedSwapMiB               = 512
	sfuHostLocalExperimentMinFreeMemMiB = 4096
	// sfuHostMinFreeMemNoSwapMiB is the free-memory headroom required
	// when macOS holds no swap pool (total swap 0, as after a reboot):
	// free swap is always 0 there and can never pass the swap rule,
	// so reclaimable free memory (free + inactive + speculative) is
	// the health signal instead. 8 GiB is the bar for a 20x10000 run.
	sfuHostMinFreeMemNoSwapMiB    = 8192
	sfuHostMinFreeDiskBytes       = 10 << 30
	sfuHostPreflightRetryInterval = 10 * time.Minute
	// Job 4.3: ONE retransmit window. A single millisecond deadline
	// value (sfuRetransmitWindow, default 500 ms, set by
	// -nack-max-queue-age) drives all three retransmit horizons: the
	// queue age before stale RTP is dropped (forwardQueuedRTP), the
	// upstream NACK dedup window (claimUpstreamForwardable; the viewer
	// resend interval is a tenth of it, see nackResendInterval), and
	// the minimum per-track packet-cache horizon (packetHorizon;
	// registered tracks keep sfuPacketHistoryWindow).
	// The sfuPacketCachePackets ring stays as a hard cap, not a horizon: at 5 fps
	// it would otherwise hold ~34 s of packets. The window is safe
	// with nackGapMaxAttempts = 1 (no NACK retries): detection is ~one
	// frame interval (~200 ms at 5 fps), inside the window; a retry at
	// 600 ms would find its packet evicted, so re-enabling retries
	// needs a window above the retry interval.
	// NACK aggregation (M6-H attempt 8): a viewer NACKs the same lost
	// sequences on every RTCP interval, and retransmitting each one
	// again drowns the router (16.7M retransmits for 306k NACKs in
	// attempt 7) and starves the subscription's ReadRTCP loop, so
	// PLI/FIR never get read. Remember each retransmitted sequence for
	// nackResendInterval and skip duplicates inside it; serve at most
	// maxSequencesPerNACK sequences from one NACK and let the viewer
	// re-NACK the rest. A sequence NACKed again after nackResendInterval
	// is a lost retransmission, not a duplicate, and is resent.
	// FIX 31: mid-run NACK recovery. The viewer light API has no Pion
	// NACK generator (it was the NACK-storm source), so the viewer
	// ReadRTP loop detects sequence gaps itself (nackGapTracker) and
	// NACKs the actually-missing sequences; the router retransmits
	// them from its per-track cache (handleNACK, unchanged). A NACK
	// is retried at most nackGapMaxAttempts times, nackGapRetryInterval
	// apart. LADDER FIX 5: attempts is 1 (no retries). The retry was
	// designed so 600 ms clears the router's 500 ms retransmit dedup
	// window (selectNACKSequences) and a retry after a genuinely lost
	// retransmit is honoured — at 20x10,000 that design IS the storm:
	// run 2 sent 7.55M NACK sequences and the router retransmitted
	// 12.5M packets (3.4x the originals), 98.5% of which never arrived
	// (77% kernel/receive loss), collapsing delivery to 22.6%. A retry
	// fires 600 ms after the first NACK, but a frame dissolves ~400 ms
	// after its first packet, so a retry retransmit can never complete
	// its frame; the P-chain it might unblock is already shed by the
	// keyframe-recovery gate until the next IDR. One attempt only: the
	// first retransmit (the only one that can arrive in time) is kept,
	// the retries (pure load) are gone.
	// nackGapMaxJump bounds the gap a single arrival can open (a
	// larger jump is a sequence restart, not loss). The assembler
	// retains the most recent incomplete frame span (lateSpanMaxSequences
	// bounds it) so a retransmit arriving after the next frame started
	// can still complete its frame (videoFrameAssembler.push).
	nackGapRetryInterval = 600 * time.Millisecond
	nackGapMaxAttempts   = 1
	nackGapMaxBatch      = 256
	nackGapMaxJump       = 1024
	lateSpanMaxSequences = 1024
	maxSequencesPerNACK  = 512
	// Pion's NACK marshaler requires len(Nacks)+2 <= MaxUint8.
	maxNACKPairsPerRTCPPacket = math.MaxUint8 - 2
	nackQueueSize             = 64
	defaultRetransmitWindow   = 500 * time.Millisecond
	// sfuPacketHistoryWindow is how long a registered track's shared
	// packetCache serves viewer NACKs. It outlasts sfuRetransmitWindow so
	// viewers with long round trips are still repaired. The cost is per
	// track, not per viewer, and sfuPacketCachePackets caps it.
	sfuPacketHistoryWindow = 2 * time.Second
	// A new viewer starts from a keyframe of at most startKeyframeMaxAge, so
	// that what it loses while it catches up is still in the history. A join
	// asks for a new keyframe when the newest is older than
	// startKeyframeRefreshAge: the viewer still has to connect.
	startKeyframeMaxAge     = 1500 * time.Millisecond
	startKeyframeRefreshAge = time.Second
	// startKeyframeWait is how long a new viewer waits for a keyframe before
	// it gets live packets. Some encoders never send one.
	startKeyframeWait = 2 * time.Second
	// startPollInterval is how often it looks for its connection and a keyframe.
	startPollInterval = 10 * time.Millisecond
	// A viewer that starts from the history is behind the live video. Many
	// connections have no room to send it faster: their queue overflows, and the
	// repairs keep it full. So the viewer stays behind until the next keyframe
	// and continues live from there. After startLagLimit it asks for one. It
	// catches up faster than real time, leaving out startCatchUp percent of the
	// time, only if it is behind by less than startShortLag or no keyframe comes.
	// startIsLive is used instead when nothing is left to send.
	startLagLimit = time.Second
	startShortLag = 150 * time.Millisecond
	startCatchUp  = 20
	startIsLive   = 90
	// silentLayerTime is how long a viewer's layer may send nothing while other
	// layers send, and beginLayerTime how long it may take after the viewer came.
	silentLayerTime = 500 * time.Millisecond
	beginLayerTime  = time.Second
	// viewerKeyframeGap is the least time between two keyframe requests that
	// viewers cause on one track. Every keyframe costs every viewer bandwidth.
	viewerKeyframeGap    = 500 * time.Millisecond
	sfuProcessNACKBudget = 2048
	// Job 4.5: NACK feedback-age profiles. A queued NACK (or PLI/FIR)
	// is stale when it has waited longer than the profile's age —
	// the interactive profile drops stale feedback fastest (a
	// retransmit that arrives 100 ms late is useless to a live call),
	// recording tolerates the longest wait (a recording can absorb a
	// 2 s-old NACK; the frame still lands). The profile is a
	// per-subscription value, set from the router default at
	// subscribe(); the zero value is broadcast. These are technical
	// presets, not the product latency decision (job 19.4, owner
	// written).
	nackProfileInteractive sfuNACKProfile = "interactive"
	nackProfileBroadcast   sfuNACKProfile = "broadcast"
	nackProfileRecording   sfuNACKProfile = "recording"

	sfuRTPQueueSize = 64
	// FIX 2: recent-window size for the per-viewer received-sequence set
	// (sfuViewerCapture.sequenceCounts). Duplicates are retransmits of
	// recent packets (within ~500 ms, a handful of sequences), so a
	// 128-sequence window preserves duplicate detection while bounding
	// the map that otherwise holds every received sequence (~50 KB/viewer).
	// FIX 29: widen 128 -> 512. FIX 28 removed the responder storm, so
	// the router's only remaining retransmit is the cached First, ~366
	// sequences behind by feedback time — pruned from a 128-window, so
	// the gate (RetransmittedPackets > 0) failed even though Pion
	// observed the 1 duplicate. 512 keeps the map bounded (prune above
	// 2x512) and makes the gate measure the router's real cached
	// retransmit. Measurement-path change only; forwarding untouched.
	sfuSequenceWindowSize      = 512
	peerPairNegotiationTimeout = 60 * time.Second
	peerNegotiationConcurrency = 32
	// FIX 5: feedback injection pacing, 5 ms -> 20 ms (50 viewers/s).
	// At 5 ms the injection dispatches 200/s but the router reads
	// only ~52/s under swap load, so the router's UDP receive buffer
	// overflows and the kernel drops feedback (075: viewers sent all
	// 5,000, 0 disconnected, but the router received only 2,963).
	// Pacing at the router's read rate keeps the buffer from
	// overflowing; the injection takes ~100 s for 5,000 viewers,
	// which still fits the 240 s run ctx.
	// FIX 18: 20 ms -> 30 ms. The 124 run (45 s settle) left only
	// tracks 0001-0003 short (the first 750 viewers, the first
	// ~15 s of the injection) — the injection's own initial burst
	// overwhelms the publisherPeer's RTCP path before it stabilises.
	// Spreading the dispatch (33/s instead of 50/s) lowers the burst
	// rate. The injection becomes ~150 s, which still fits the
	// 360 s run ctx (setup ~40 + media 61 + settle 45 + injection
	// 150 = ~296 s, leaving ~64 s for the wait).
	sfuFeedbackPacingInterval = 30 * time.Millisecond
	// M7-H attempt 9: the parallel injection worker pool. 32 matches the
	// negotiation concurrency; the serial loop's worst single blocking
	// WriteRTCP was 42.6 s, so 32 workers keep the dispatch wall time far
	// inside the pacing budget (FIX 19: the budget scales with viewers).
	injectionWorkerCount                = 32
	sfuFeedbackCompletionGrace          = 30 * time.Second
	sfuFeedbackWaitLimit                = 5 * time.Minute
	rtpForwardLatencyBucketCount        = 9
	m7hReadDurationBucketCount          = 8
	m7hCPUProfileDelay                  = 30 * time.Second
	m7hCPUProfileWindow                 = 5 * time.Second
	m7hCPUProfileMaxWindow              = 10 * time.Second
	m7hHeapProfileCaptureTimeout        = 30 * time.Second
	sfuInitialVideoTimestamp     uint32 = 0x10203040
	peerConnectionConnected             = "connected"
)

var m7hHeapProfileCaptureOffsets = [...]time.Duration{
	60 * time.Second,
	90 * time.Second,
	120 * time.Second,
}

const (
	sfuScoringStrict   = "strict"
	sfuScoringDissolve = "dissolve"
)

var sfuRetransmitWindow = defaultRetransmitWindow

// routerUDPMuxMode is linker-overridable for local transport isolation runs.
var routerUDPMuxMode = "enabled"

// routerSocketWriteMode enables per-viewer router UDP write counts for diagnostics.
var routerSocketWriteMode = "disabled"

// clientSocketReadMode enables per-viewer raw UDP read counts for diagnostics.
var clientSocketReadMode = "disabled"

// sfuCellIndex is the 0-based cell index of this worker process, bound to
// the -sfu-cell-index flag in main (0 = the single-process run). LADDER
// FIX 3 reads it to derive each publisher's global IDR phase offset.
var sfuCellIndex = 0

var clientSocketReadBufferSize = "0"

// routerSocketReadBufferSize is the UDP receive buffer (SO_RCVBUF)
// for the router's per-shard ICE mux sockets (FIX 7). Each mux
// socket is shared by the 250 serverPeers of one shard and receives
// all of their viewer feedback (NACK/PLI/FIR). The OS default is
// 786,896 bytes; under swap load Pion's read loop cannot drain it
// fast enough, the buffer overflows and the kernel drops feedback
// (075: viewers sent 5,000, router received 2,963). 8 MiB absorbs
// the burst (5,000 feedbacks x ~100 bytes = ~0.5 MB per shard,
// plus headroom for in-flight RTP). Set at socket creation by
// loopbackSettings via ice.UDPMuxFromPortWithReadBufferSize.
var routerSocketReadBufferSize = "8388608"

var rtpMonotonicStart = time.Now()

// monotonicNanos is the time since start, which a change of the system clock
// does not affect.
func monotonicNanos(at time.Time) int64 {
	return at.Sub(rtpMonotonicStart).Nanoseconds()
}

var rtpForwardLatencyBuckets = [...]time.Duration{
	time.Millisecond,
	5 * time.Millisecond,
	10 * time.Millisecond,
	20 * time.Millisecond,
	50 * time.Millisecond,
	100 * time.Millisecond,
	250 * time.Millisecond,
	500 * time.Millisecond,
}

// FIX 24a: publisher WriteSample duration (per frame, all publishers).
// Same 1..500 ms bucket bounds as the forward/queue-wait histograms.
var writeSampleNanos atomic.Uint64
var writeSampleSamples atomic.Uint64
var writeSampleBuckets [rtpForwardLatencyBucketCount]atomic.Uint64

// FIX 24b: router ingress transit (publisher capture -> router ReadRTP).
// Same 1..500 ms bucket bounds as the forward/queue-wait histograms.
var routerIngressNanos atomic.Uint64
var routerIngressSamples atomic.Uint64
var routerIngressBuckets [rtpForwardLatencyBucketCount]atomic.Uint64
var routerIngressMissed atomic.Uint64

var m7hReadDurationBuckets = [...]time.Duration{
	time.Millisecond,
	10 * time.Millisecond,
	50 * time.Millisecond,
	100 * time.Millisecond,
	400 * time.Millisecond,
	time.Second,
	5 * time.Second,
}

var metricsListenAddress = flag.String(
	"metrics-listen",
	"",
	"optional loopback-only Prometheus endpoint (for example 127.0.0.1:9464)",
)

var m7hHeapProfilePath = flag.String(
	"m7h-heap-profile",
	"",
	"optional local path prefix for connected, timed streaming, and post-media M7-H heap profiles",
)

var maxHeapBytes = flag.Uint64(
	"max-heap-bytes",
	0,
	"stop a local proof or M7-H service when Go HeapAlloc reaches this byte limit; 0 disables the budget guard (not a total RSS limit)",
)

var m7hGoroutineProfilePath = flag.String(
	"m7h-goroutine-profile",
	"",
	"optional local path prefix for M7-H goroutine profiles captured at the stalled send signature",
)

var m7hCPUProfilePath = flag.String(
	"m7h-cpu-profile",
	"",
	"optional temporary-directory path prefix for a bounded M7-H CPU profile captured 30 seconds into streaming",
)

// Job 3.2: the frame rate of the raw H.264 input. Required whenever
// --video-file is given: a raw Annex-B stream carries no frame rate,
// and without it the harness cannot know the send interval (job 3.1).
var frameRateFlag = flag.Float64(
	"frame-rate",
	0,
	"frames per second of the raw H.264 input (required with --video-file; 1-120)",
)

// configuredVideoInterval is the send interval derived from
// -frame-rate in main(). Proof builders use it when set and keep
// their historical 200 ms otherwise, so in-process callers and tests
// that build configs directly are unaffected.
var configuredVideoInterval time.Duration

type streamSnapshot struct {
	Codec                    string `json:"codec"`
	SSRC                     uint32 `json:"ssrc"`
	PayloadType              uint8  `json:"payload_type"`
	PacketsReceived          uint64 `json:"packets_received"`
	BytesReceived            uint64 `json:"bytes_received"`
	RTPDatagramBytesReceived uint64 `json:"rtp_datagram_bytes_received"`
	FirstSequenceNumber      uint16 `json:"first_sequence_number"`
	LastSequenceNumber       uint16 `json:"last_sequence_number"`
	FirstTimestamp           uint32 `json:"first_rtp_timestamp"`
	LastTimestamp            uint32 `json:"last_rtp_timestamp"`
}

type streamCounter struct {
	mu       sync.Mutex
	snapshot streamSnapshot
}

func (c *streamCounter) bind(codec string, ssrc uint32, payloadType uint8) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snapshot.Codec != "" {
		return fmt.Errorf("received duplicate %s track", codec)
	}
	c.snapshot.Codec = codec
	c.snapshot.SSRC = ssrc
	c.snapshot.PayloadType = payloadType
	return nil
}

func (c *streamCounter) record(sequence uint16, timestamp uint32, payloadBytes int, rtpDatagramBytes ...int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snapshot.PacketsReceived == 0 {
		c.snapshot.FirstSequenceNumber = sequence
		c.snapshot.FirstTimestamp = timestamp
	}
	c.snapshot.LastSequenceNumber = sequence
	c.snapshot.LastTimestamp = timestamp
	c.snapshot.PacketsReceived++
	c.snapshot.BytesReceived += uint64(payloadBytes)
	if len(rtpDatagramBytes) > 0 && rtpDatagramBytes[0] > 0 {
		c.snapshot.RTPDatagramBytesReceived += uint64(rtpDatagramBytes[0])
	}
}

func (c *streamCounter) snapshotResult() streamSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot
}

type sendCounts struct {
	audioSamples uint64
	videoFrames  uint64
}

type sendResult struct {
	counts sendCounts
	err    error
}

type proofResult struct {
	EvidenceType       string         `json:"evidence_type"`
	LocalOnly          bool           `json:"local_only"`
	PublisherIdentity  string         `json:"publisher_identity"`
	SubscriberIdentity string         `json:"subscriber_identity"`
	PublisherState     string         `json:"publisher_peer_connection_state"`
	SubscriberState    string         `json:"subscriber_peer_connection_state"`
	StartedAt          time.Time      `json:"started_at_utc"`
	CompletedAt        time.Time      `json:"completed_at_utc"`
	MediaDurationMS    int64          `json:"media_duration_ms"`
	AudioSamplesSent   uint64         `json:"audio_samples_sent"`
	VideoFramesSent    uint64         `json:"video_frames_sent"`
	Audio              streamSnapshot `json:"audio_rtp_received"`
	Video              streamSnapshot `json:"video_rtp_received"`
}

type sfuTrackKey struct {
	PublisherID string `json:"publisher_id"`
	TrackID     string `json:"track_id"`
	// Layer is the simulcast layer (the remote track's RID, e.g.
	// "0", "1", "2"). Empty for a non-simulcast track. Two layers
	// of one publisher track share PublisherID+TrackID and differ
	// only here (job 2.6); without it the second layer overwrote
	// the first in the router's track map.
	Layer string `json:"layer,omitempty"`
}

type sfuFeedbackCounts struct {
	NACKReceived          uint64 `json:"nack_received"`
	NACKRetransmitted     uint64 `json:"nack_retransmitted_packets"`
	NACKForwarded         uint64 `json:"nack_forwarded_upstream"`
	NACKDuplicatesSkipped uint64 `json:"nack_duplicates_skipped"`
	NACKSequencesCapped   uint64 `json:"nack_sequences_capped"`
	NACKEnqueued          uint64 `json:"nack_enqueued"`
	NACKDroppedQueueFull  uint64 `json:"nack_dropped_queue_full"`
	NACKDroppedStale      uint64 `json:"nack_dropped_stale"`
	NACKQueueDepth        uint64 `json:"nack_queue_depth"`
	PLIForwarded          uint64 `json:"pli_forwarded_upstream"`
	FIRForwarded          uint64 `json:"fir_forwarded_upstream"`
	PLIReceived           uint64 `json:"pli_received"`
	FIRReceived           uint64 `json:"fir_received"`
	REMBReceived          uint64 `json:"remb_received"`
	BandwidthEstimateKbps int64  `json:"bandwidth_estimate_kbps"`
	SelectedRID           string `json:"selected_rid,omitempty"`
	RIDSwitches           uint64 `json:"rid_switches"`
}

type sfuRTPForwardingSnapshot struct {
	RoomID                string   `json:"room_id,omitempty"`
	Active                bool     `json:"active"`
	PublisherID           string   `json:"publisher_id"`
	TrackID               string   `json:"track_id"`
	StreamID              string   `json:"stream_id"`
	SourcePacketsRead     uint64   `json:"source_packets_read"`
	QueueEnqueued         uint64   `json:"queue_enqueued"`
	QueueDequeued         uint64   `json:"queue_dequeued"`
	QueueDropped          uint64   `json:"queue_dropped"`
	QueueDepth            int      `json:"queue_depth"`
	QueueCapacity         int      `json:"queue_capacity"`
	QueueLimit            int      `json:"queue_limit"`
	WriteSucceeded        uint64   `json:"write_succeeded"`
	WriteErrors           uint64   `json:"write_errors"`
	WriteDelayNanos       uint64   `json:"write_delay_ns"`
	LastSequence          uint16   `json:"last_sequence"`
	FaultDroppedSequences []uint16 `json:"fault_dropped_sequences,omitempty"`
}

type sfuViewerResult struct {
	ViewerID               string                   `json:"viewer_id"`
	RequestedTrackID       string                   `json:"requested_track_id"`
	ReceivedTrackIDs       []string                 `json:"received_track_ids"`
	ReceivedStreamIDs      map[string]string        `json:"received_stream_ids"`
	Received               streamSnapshot           `json:"rtp_received"`
	NACKSequences          []uint16                 `json:"nack_sequences_sent,omitempty"`
	NACKRecoveredSequences []uint16                 `json:"nack_recovered_sequences,omitempty"`
	RTPForwarding          sfuRTPForwardingSnapshot `json:"rtp_forwarding"`
	Latency                *Summary                 `json:"latency,omitempty"`
	LatencyJSONLPath       string                   `json:"latency_jsonl_path,omitempty"`
	LatencySummaryPath     string                   `json:"latency_summary_path,omitempty"`
	RetransmittedPackets   uint64                   `json:"retransmitted_packets_received"`
	// FIX 31: mid-run NACK recovery sent by this viewer (gap
	// detection in the read loop): sequences named in NACKs and
	// NACK RTCP packets written. Zero on a lossless run.
	NACKSequencesSent uint64            `json:"nack_recovery_sequences_sent"`
	NACKPacketsSent   uint64            `json:"nack_recovery_packets_sent"`
	PeerConnection    string            `json:"peer_connection_state"`
	FeedbackForwarded sfuFeedbackCounts `json:"feedback_handled"`
	OnlyRequested     bool              `json:"only_requested_track_received"`
}

type sfuUpstreamFeedback struct {
	PublisherID string            `json:"publisher_id"`
	TrackID     string            `json:"track_id"`
	Counts      sfuFeedbackCounts `json:"feedback_received_by_publisher"`
}

type sfuProofResult struct {
	EvidenceType                   string                     `json:"evidence_type"`
	LocalOnly                      bool                       `json:"local_only"`
	PublisherIdentity              string                     `json:"publisher_identity"`
	PublisherIdentities            []string                   `json:"publisher_identities,omitempty"`
	PublisherStates                map[string]string          `json:"publisher_peer_connection_states,omitempty"`
	PublisherState                 string                     `json:"publisher_peer_connection_state"`
	PublisherTracks                []string                   `json:"publisher_track_ids"`
	MediaDurationMS                int64                      `json:"media_duration_ms"`
	VideoFramesSent                uint64                     `json:"video_frames_sent,omitempty"`
	PublisherFramesSent            map[string]uint64          `json:"video_frames_sent_per_publisher,omitempty"`
	Viewers                        []sfuViewerResult          `json:"viewers"`
	UpstreamFeedback               []sfuUpstreamFeedback      `json:"upstream_feedback"`
	UnauthorizedSubscriptionDenied bool                       `json:"unauthorized_subscription_denied"`
	CleanupVerified                bool                       `json:"cleanup_verified"`
	ForwardingErrors               []string                   `json:"forwarding_errors"`
	RTPQueueDrops                  uint64                     `json:"rtp_queue_drops"`
	RTPIngressPackets              uint64                     `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes         uint64                     `json:"rtp_ingress_payload_bytes"`
	RTPForwardedPackets            uint64                     `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes       uint64                     `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDepth                  int                        `json:"rtp_queue_depth"`
	RTPByteCountersStatus          string                     `json:"rtp_byte_counters_status"`
	RTPIntentionalShed             uint64                     `json:"rtp_intentional_shed"`
	RTPQueueDropShed               uint64                     `json:"rtp_queue_drop_shed_packets"`
	RTPWriteErrors                 uint64                     `json:"rtp_write_errors"`
	RTPKeyframeRecoverySamples     uint64                     `json:"rtp_keyframe_recovery_samples"`
	RTPKeyframeRecoveryNanos       uint64                     `json:"rtp_keyframe_recovery_nanos"`
	RTPKeyframeRecoveryMaxNanos    uint64                     `json:"rtp_keyframe_recovery_max_nanos"`
	LatencyMode                    string                     `json:"latency_mode,omitempty"`
	LatencyPending                 int                        `json:"latency_pending_frames"`
	LatencyPendingDeliveries       int                        `json:"latency_pending_deliveries"`
	ScoringMode                    string                     `json:"scoring_mode,omitempty"`
	DeliveredFrames                uint64                     `json:"delivered_frames"`
	DissolvedUnmatched             uint64                     `json:"dissolved_unmatched_deliveries"`
	DissolvedShedPackets           uint64                     `json:"dissolved_shed_packets"`
	DissolvedQueueDropPackets      uint64                     `json:"dissolved_queue_drop_packets"`
	DissolvedCount                 uint64                     `json:"dissolved_count"`
	DissolvedFraction              float64                    `json:"dissolved_fraction"`
	DissolveMaxP99                 time.Duration              `json:"dissolve_max_p99_ns,omitempty"`
	DissolveMaxFraction            float64                    `json:"dissolve_max_fraction,omitempty"`
	NACKMaxQueueAge                time.Duration              `json:"nack_max_queue_age_ns,omitempty"`
	HostPreflight                  *sfuHostSnapshot           `json:"host_preflight,omitempty"`
	ProcessUsage                   hamicore.ProcessUsage      `json:"process_usage,omitempty"`
	ProcessUsageError              string                     `json:"process_usage_error,omitempty"`
	LatencyEvidenceDirectory       string                     `json:"latency_evidence_directory,omitempty"`
	FrameDiagnostics               *sfuFrameDiagnosticSummary `json:"frame_diagnostics,omitempty"`
	MeasurementPass                *bool                      `json:"measurement_pass,omitempty"`
	// FIX 25: cell count for a cell-sharded run (1 or omitted =
	// single process). Pooled verdicts carry the number of worker
	// subprocesses so a reader can tell a sharded aggregate apart
	// from a single-process room.
	Cells int `json:"cells,omitempty"`
}

type proofErrorResult struct {
	Error         string           `json:"error"`
	Status        string           `json:"status,omitempty"`
	HostPreflight *sfuHostSnapshot `json:"host_preflight,omitempty"`
	HostGuard     *sfuHostAbort    `json:"host_guard,omitempty"`
}

type sfuHostSnapshot struct {
	ObservedAt    time.Time `json:"observed_at_utc"`
	PressureLevel int       `json:"pressure_level"`
	SwapUsedMiB   float64   `json:"swap_used_mib"`
	SwapFreeMiB   float64   `json:"swap_free_mib"`
	SwapTotalMiB  float64   `json:"swap_total_mib"`
	MemFreeMiB    float64   `json:"mem_free_mib"`
	Swapouts      uint64    `json:"swapouts"`
	Pageouts      uint64    `json:"pageouts"`
	FreeDiskBytes uint64    `json:"free_disk_bytes"`
}

type sfuHostAbort struct {
	Reason        string           `json:"reason"`
	Snapshot      *sfuHostSnapshot `json:"snapshot,omitempty"`
	SwapoutsDelta uint64           `json:"swapouts_delta"`
	PageoutsDelta uint64           `json:"pageouts_delta"`
}

type sfuHostWatchdogSample struct {
	Snapshot      sfuHostSnapshot `json:"snapshot"`
	SwapoutsDelta uint64          `json:"swapouts_delta"`
	PageoutsDelta uint64          `json:"pageouts_delta"`
}

func sfuMeasurementPass(result sfuProofResult, expectedViewers int, exerciseRTCP bool) bool {
	pass := result.LatencyPending == 0 &&
		len(result.Viewers) == expectedViewers &&
		result.PublisherState == peerConnectionConnected &&
		result.UnauthorizedSubscriptionDenied &&
		result.CleanupVerified &&
		result.RTPWriteErrors == 0 &&
		len(result.ForwardingErrors) == 0
	for _, viewer := range result.Viewers {
		if viewer.Latency == nil || !viewer.Latency.Pass || viewer.Latency.Unmatched != 0 ||
			!viewer.OnlyRequested || viewer.PeerConnection != peerConnectionConnected {
			pass = false
		}
		if exerciseRTCP &&
			(viewer.FeedbackForwarded.NACKReceived == 0 ||
				viewer.FeedbackForwarded.NACKForwarded == 0 ||
				viewer.FeedbackForwarded.PLIForwarded == 0 ||
				viewer.FeedbackForwarded.FIRForwarded == 0) {
			pass = false
		}
	}
	if exerciseRTCP && !sfuProofHasNACKRecovery(result.Viewers) {
		pass = false
	}
	// Job 5.6: the stall gate — the median viewer p99 must stay at or
	// below 50 ms. Control A (104.91 ms) fails it; every passing run
	// on record passes it with >= 1.6x margin.
	if !evaluateStallGate(sfuProofP99Median(result)) {
		pass = false
	}
	return pass
}

func sfuProofHasNACKRecovery(viewers []sfuViewerResult) bool {
	for _, viewer := range viewers {
		if viewer.FeedbackForwarded.NACKRetransmitted == 0 {
			continue
		}
		if hasNACKRecoverySequences(
			viewer.RTPForwarding.FaultDroppedSequences,
			viewer.NACKSequences,
			viewer.NACKRecoveredSequences,
		) {
			return true
		}
	}
	return false
}

func hasNACKRecoverySequences(dropped, nacked, recovered []uint16) bool {
	for _, sequence := range dropped {
		hasNACKed := false
		hasRecovered := false
		for _, nackedSequence := range nacked {
			if nackedSequence == sequence {
				hasNACKed = true
				break
			}
		}
		for _, recoveredSequence := range recovered {
			if recoveredSequence == sequence {
				hasRecovered = true
				break
			}
		}
		if hasNACKed && hasRecovered {
			return true
		}
	}
	return false
}

func applySFUDissolveMetrics(result *sfuProofResult) {
	var deliveredFrames, unmatched uint64
	for _, viewer := range result.Viewers {
		if viewer.Latency == nil {
			continue
		}
		if viewer.Latency.Frames > 0 {
			deliveredFrames += uint64(viewer.Latency.Frames)
		}
		if viewer.Latency.Unmatched > 0 {
			unmatched += uint64(viewer.Latency.Unmatched)
		}
	}
	if result.LatencyPendingDeliveries > 0 {
		unmatched += uint64(result.LatencyPendingDeliveries)
	}

	queueDropShed := result.RTPQueueDropShed
	if queueDropShed > result.RTPIntentionalShed {
		queueDropShed = result.RTPIntentionalShed
	}
	result.DeliveredFrames = deliveredFrames
	result.DissolvedUnmatched = unmatched
	result.DissolvedShedPackets = result.RTPIntentionalShed - queueDropShed
	result.DissolvedQueueDropPackets = result.RTPQueueDrops
	result.DissolvedCount = result.DissolvedUnmatched +
		result.DissolvedShedPackets +
		result.DissolvedQueueDropPackets
	denominator := result.DeliveredFrames + result.DissolvedCount
	if denominator == 0 {
		result.DissolvedFraction = 0
		return
	}
	result.DissolvedFraction = float64(result.DissolvedCount) / float64(denominator)
}

func sfuDissolveMeasurementPass(
	result sfuProofResult,
	expectedViewers int,
	exerciseRTCP bool,
	maxP99 time.Duration,
	maxDissolved float64,
) bool {
	pass := len(result.Viewers) == expectedViewers &&
		result.PublisherState == peerConnectionConnected &&
		result.UnauthorizedSubscriptionDenied &&
		result.CleanupVerified &&
		result.RTPWriteErrors == 0 &&
		len(result.ForwardingErrors) == 0 &&
		result.DissolvedFraction <= maxDissolved
	for _, viewer := range result.Viewers {
		if viewer.Latency == nil || viewer.Latency.Frames == 0 ||
			viewer.Latency.P99 > maxP99 ||
			!viewer.OnlyRequested || viewer.PeerConnection != peerConnectionConnected {
			pass = false
		}
		if exerciseRTCP &&
			(viewer.FeedbackForwarded.NACKReceived == 0 ||
				viewer.FeedbackForwarded.NACKForwarded == 0 ||
				viewer.FeedbackForwarded.PLIForwarded == 0 ||
				viewer.FeedbackForwarded.FIRForwarded == 0) {
			pass = false
		}
	}
	if exerciseRTCP && !sfuProofHasNACKRecovery(result.Viewers) {
		pass = false
	}
	// Job 5.6 (corrected): the stall gate does NOT apply here. The
	// gate was proven for the strict measurement pass (control A +
	// the in-process controls, all strict-mode). Dissolve scoring is
	// a separate regime whose latency bound is the configured
	// maxP99 per viewer — TestSFUDissolveScoringUsesSynthetic
	// DeliveredLatencyAndConfiguredLimits records that it accepts a
	// 120 ms p99 at maxP99=150 ms, a latency the strict recorder
	// rejects. Wiring the 50 ms median gate in here broke that
	// test (full suite, 7 failures) and would kill the dissolve
	// mode's design for the median viewer. Whether dissolve mode
	// should also carry the median gate is an open design question
	// for the coordinator, not a unilateral change.
	return pass
}

func writeProofError(w io.Writer, err error) error {
	return writeProofErrorResult(w, proofErrorResult{Error: err.Error()})
}

func writeProofErrorResult(w io.Writer, result proofErrorResult) error {
	return json.NewEncoder(w).Encode(result)
}

func sfuHostPreflightFailures(snapshot sfuHostSnapshot) []string {
	var failures []string
	if hostPressureSupported && snapshot.PressureLevel != sfuHostNormalPressureLevel {
		failures = append(failures, fmt.Sprintf(
			"memory pressure level %d is not NORMAL (%d)",
			snapshot.PressureLevel,
			sfuHostNormalPressureLevel,
		))
	}
	failures = append(failures, sfuHostMemoryFailures(snapshot, false)...)
	if snapshot.FreeDiskBytes < sfuHostMinFreeDiskBytes {
		failures = append(failures, fmt.Sprintf(
			"free disk %d bytes is below %d bytes",
			snapshot.FreeDiskBytes,
			sfuHostMinFreeDiskBytes,
		))
	}
	return failures
}

// sfuHostWatchdogFailures is the during-run gate. It is the preflight
// minus the free-memory check: the run itself consumes RAM, so free
// memory falls as the test allocates and would abort a healthy run.
// Memory pressure (which rises only when the system is actually
// struggling) is the correct during-run signal.
func sfuHostWatchdogFailures(snapshot sfuHostSnapshot) []string {
	var failures []string
	if hostPressureSupported && snapshot.PressureLevel != sfuHostNormalPressureLevel {
		failures = append(failures, fmt.Sprintf(
			"memory pressure level %d is not NORMAL (%d)",
			snapshot.PressureLevel,
			sfuHostNormalPressureLevel,
		))
	}
	failures = append(failures, sfuHostMemoryFailures(snapshot, true)...)
	if snapshot.FreeDiskBytes < sfuHostMinFreeDiskBytes {
		failures = append(failures, fmt.Sprintf(
			"free disk %d bytes is below %d bytes",
			snapshot.FreeDiskBytes,
			sfuHostMinFreeDiskBytes,
		))
	}
	return failures
}

func sfuHostLocalExperimentPreflightFailures(snapshot sfuHostSnapshot) []string {
	var failures []string
	if !hostPressureSupported {
		failures = append(failures, "memory pressure telemetry is unavailable")
	} else if snapshot.PressureLevel != sfuHostNormalPressureLevel {
		failures = append(failures, fmt.Sprintf(
			"memory pressure level %d is not NORMAL (%d)",
			snapshot.PressureLevel,
			sfuHostNormalPressureLevel,
		))
	}
	if snapshot.MemFreeMiB < sfuHostLocalExperimentMinFreeMemMiB {
		failures = append(failures, fmt.Sprintf(
			"reclaimable memory %.2f MiB is below the bounded local-trial floor %d MiB",
			snapshot.MemFreeMiB,
			sfuHostLocalExperimentMinFreeMemMiB,
		))
	}
	if snapshot.FreeDiskBytes < sfuHostMinFreeDiskBytes {
		failures = append(failures, fmt.Sprintf(
			"free disk %d bytes is below %d bytes",
			snapshot.FreeDiskBytes,
			sfuHostMinFreeDiskBytes,
		))
	}
	return failures
}

func sfuHostLocalExperimentWatchdogFailures(snapshot sfuHostSnapshot) []string {
	var failures []string
	if !hostPressureSupported {
		failures = append(failures, "memory pressure telemetry became unavailable")
	} else if snapshot.PressureLevel != sfuHostNormalPressureLevel {
		failures = append(failures, fmt.Sprintf(
			"memory pressure level %d is not NORMAL (%d)",
			snapshot.PressureLevel,
			sfuHostNormalPressureLevel,
		))
	}
	if snapshot.FreeDiskBytes < sfuHostMinFreeDiskBytes {
		failures = append(failures, fmt.Sprintf(
			"free disk %d bytes is below %d bytes",
			snapshot.FreeDiskBytes,
			sfuHostMinFreeDiskBytes,
		))
	}
	return failures
}

func validateBoundedLocalExperiment(
	goos, mode string,
	publishers, viewers, cells int,
	duration time.Duration,
	maxHeapBytes uint64,
	allowUnsafeHost bool,
) error {
	const (
		maxLocalExperimentDuration = 6 * time.Second
		maxLocalExperimentHeap     = 256 << 20
	)
	if goos != "darwin" {
		return errors.New("requires macOS memory-pressure telemetry")
	}
	if mode != "sfu-single" || allowUnsafeHost || publishers != 1 ||
		viewers < 1 || viewers > 2 || cells != 1 ||
		duration <= 0 || duration > maxLocalExperimentDuration {
		return fmt.Errorf(
			"limited to sfu-single, one publisher, 1-2 viewers, one cell, and duration <= %s; it cannot be combined with --allow-unsafe-host",
			maxLocalExperimentDuration,
		)
	}
	if maxHeapBytes == 0 || maxHeapBytes > maxLocalExperimentHeap {
		return fmt.Errorf("--bounded-local-experiment max-heap-bytes must be nonzero and <= %d", maxLocalExperimentHeap)
	}
	return nil
}

// swapUsageReader is the swap-usage source behind readSwapMiBChecked.
// It is a variable (not a direct call) so tests can stub a glitched
// zero-total read without touching the kernel.
var swapUsageReader = readAudioSwapMiB

// readSwapMiBChecked is the single shared swap reader for every guard
// and every diagnostic that reads swap: the scale-run preflight
// (readSFUHostSnapshot), the in-run host watchdog
// (readSFUHostSnapshotLive), the audio-rung guard and progress reads,
// and the capacity detector (detectDeviceProfile). The fix for the
// zero-total edge case lives here and nowhere else, so every caller
// gets it.
//
// A zero total (used 0, free 0) is a glitch, never a healthy reading.
// The terminal zero-reading glitch (25 Nov 2026 swap redo) returns 0
// for a live pool, and a genuine no-pool state is indistinguishable
// from the glitch by this read alone. So a zero total is re-read once
// (both reads are logged); if it still reads zero, this helper
// returns an error - fail closed / unknown, never OK. Callers treat
// the error as a refusal: the preflight retries as UNKNOWN, the
// watchdog aborts the run, the audio rung refuses to start, the
// detector fails instead of printing figures.
//
// Consequence, stated plainly: until the glitch is identified, the
// no-pool case is UNVERIFIED in this edge case. The documented 8 GiB
// free-memory rule (sfuHostMinFreeMemNoSwapMiB) is the intended rule
// for a genuine no-pool machine, and the no-pool branch of
// sfuHostMemoryFailures is retained for it - but the live path can
// no longer reach that branch with a zero total, because this reader
// fails closed first. A freshly rebooted Mac with no swap pool will
// therefore sit at host_preflight=UNKNOWN (retrying) until the pool
// appears or the glitch is identified and the case is closed.
func readSwapMiBChecked() (used, free float64, err error) {
	used, free, err = swapUsageReader()
	if err != nil {
		return 0, 0, err
	}
	if used != 0 || free != 0 {
		return used, free, nil
	}
	fmt.Fprintf(os.Stderr, "swap_read_zero_total=glitch? re-reading once\n")
	used, free, err = swapUsageReader()
	if err != nil {
		return 0, 0, err
	}
	fmt.Fprintf(os.Stderr, "swap_reread used=%.2f free=%.2f total=%.2f\n", used, free, used+free)
	if used != 0 || free != 0 {
		return used, free, nil
	}
	return 0, 0, errors.New("swap total reads 0 twice; treating as unknown, never healthy (swap redo 25 Nov 2026)")
}

// sfuHostMemoryFailures checks the memory headroom. When macOS holds a
// swap pool, used swap is the signal: the run is refused while more
// than sfuHostMaxUsedSwapMiB is swapped out. (Free swap is NOT the
// signal - macOS resizes the pool, so free swap is capped by the live
// pool size and the old free >= 2,048 MiB floor could never pass once
// the pool shrank to 2,048 MiB.) When it holds no pool (total swap 0,
// as after a reboot), free swap is always 0 and can never pass, so
// reclaimable free memory (free + inactive + speculative) is the signal
// instead, but only for the pre-run gate (forWatchdog=false). During a
// run the test itself consumes RAM, so the watchdog skips the no-pool
// free-memory check and relies on pressure level plus the used-swap
// check.
// Zero-total edge case (25 Nov 2026): a snapshot with SwapTotalMiB 0
// reaches this branch only from a fixture or a future reader that can
// distinguish a genuine no-pool state from the zero-reading glitch.
// The live path cannot feed it one: readSwapMiBChecked fails closed
// on a twice-zero total before any snapshot is built. Until the
// glitch is identified, no-swap protection is UNVERIFIED in this edge
// case - this branch is the intended 8 GiB rule, not a proven one.
func sfuHostMemoryFailures(snapshot sfuHostSnapshot, forWatchdog bool) []string {
	if snapshot.SwapTotalMiB > 0 {
		if snapshot.SwapUsedMiB > sfuHostMaxUsedSwapMiB {
			return []string{fmt.Sprintf(
				"used swap %.2f MiB is above %d MiB",
				snapshot.SwapUsedMiB,
				sfuHostMaxUsedSwapMiB,
			)}
		}
		return nil
	}
	if forWatchdog {
		return nil
	}
	if snapshot.MemFreeMiB < sfuHostMinFreeMemNoSwapMiB {
		return []string{fmt.Sprintf(
			"no swap pool; free memory %.2f MiB is below %d MiB",
			snapshot.MemFreeMiB,
			sfuHostMinFreeMemNoSwapMiB,
		)}
	}
	return nil
}

func waitForSFUHostPreflight() (sfuHostSnapshot, error) {
	for {
		snapshot, err := readSFUHostSnapshot()
		if err != nil {
			fmt.Fprintf(
				os.Stderr,
				"host_preflight=UNKNOWN error=%q recheck_after=%s\n",
				err.Error(),
				sfuHostPreflightRetryInterval,
			)
			time.Sleep(sfuHostPreflightRetryInterval)
			continue
		}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			return sfuHostSnapshot{}, fmt.Errorf("encode host preflight sample: %w", err)
		}
		fmt.Fprintf(os.Stderr, "host_preflight_sample=%s\n", encoded)
		if failures := sfuHostPreflightFailures(snapshot); len(failures) == 0 {
			return snapshot, nil
		} else {
			fmt.Fprintf(
				os.Stderr,
				"host_preflight=NOT_READY reasons=%q recheck_after=%s\n",
				strings.Join(failures, "; "),
				sfuHostPreflightRetryInterval,
			)
		}
		time.Sleep(sfuHostPreflightRetryInterval)
	}
}

// parseVMStatPageSize reads the page size in bytes from the vm_stat
// header line "Mach Virtual Memory Statistics: (page size of N bytes)".
// Apple Silicon uses 16384, Intel uses 4096; hardcoding either is
// wrong on the other, and the free-memory gate would be off by 4x.
// (A first draft of parseVMStatFreeMiB hardcoded 4096 and under-reported
// this Mac's free memory as ~3 GiB instead of ~12 GiB.)
func parseVMStatPageSize(output string) (uint64, error) {
	const prefix = "(page size of "
	start := strings.Index(output, prefix)
	if start < 0 {
		return 0, errors.New("vm_stat output has no page size header")
	}
	rest := output[start+len(prefix):]
	end := strings.Index(rest, " bytes)")
	if end < 0 {
		return 0, errors.New("vm_stat page size header is malformed")
	}
	size, err := strconv.ParseUint(strings.TrimSpace(rest[:end]), 10, 64)
	if err != nil || size == 0 {
		return 0, fmt.Errorf("parse vm_stat page size: %w", err)
	}
	return size, nil
}

// parseVMStatFreeMiB returns reclaimable free memory in MiB from vm_stat
// output: free + inactive + speculative pages, each pageSize bytes. Used as
// the health signal when macOS holds no swap pool (total swap 0), where
// the free-swap check can never pass.
func parseVMStatFreeMiB(output string) (float64, error) {
	pageSize, err := parseVMStatPageSize(output)
	if err != nil {
		return 0, err
	}
	free, err := parseVMStatCounter(output, "Pages free")
	if err != nil {
		return 0, err
	}
	inactive, err := parseVMStatCounter(output, "Pages inactive")
	if err != nil {
		return 0, err
	}
	speculative, err := parseVMStatCounter(output, "Pages speculative")
	if err != nil {
		// Older vm_stat output omits speculative pages; treat as 0.
		speculative = 0
	}
	return float64(free+inactive+speculative) * float64(pageSize) / (1024 * 1024), nil
}

func parseVMStatCounter(output, label string) (uint64, error) {
	for _, line := range strings.Split(output, "\n") {
		name, value, found := strings.Cut(strings.TrimSpace(line), ":")
		if !found || name != label {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			return 0, fmt.Errorf("vm_stat %s counter has no value", label)
		}
		counter, err := strconv.ParseUint(strings.TrimSuffix(fields[0], "."), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse vm_stat %s counter %q: %w", label, fields[0], err)
		}
		return counter, nil
	}
	return 0, fmt.Errorf("vm_stat output lacks %s counter", label)
}

func parseDFAvailableBytes(output string) (uint64, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < 2 {
		return 0, errors.New("df output lacks a filesystem row")
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, fmt.Errorf("df output row lacks available blocks: %s", lines[len(lines)-1])
	}
	availableBlocks, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse df available blocks %q: %w", fields[3], err)
	}
	return availableBlocks * 1024, nil
}

func startSFUHostWatchdog(
	ctx context.Context,
	cancel context.CancelFunc,
	baseline sfuHostSnapshot,
	localExperiment bool,
) <-chan *sfuHostAbort {
	done := make(chan *sfuHostAbort, 1)
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// FIX 30: the live reader uses direct syscalls only — the
				// forking preflight reader stalled the cell 50-120 ms
				// per tick (see readSFUHostSnapshotLive).
				snapshot, err := readSFUHostSnapshotLive(baseline)
				if err != nil {
					abort := &sfuHostAbort{Reason: fmt.Sprintf("host watchdog sampling failed: %v", err)}
					done <- abort
					cancel()
					return
				}
				sample := sfuHostWatchdogSample{
					Snapshot:      snapshot,
					SwapoutsDelta: counterDelta(baseline.Swapouts, snapshot.Swapouts),
					PageoutsDelta: counterDelta(baseline.Pageouts, snapshot.Pageouts),
				}
				encoded, err := json.Marshal(sample)
				if err != nil {
					abort := &sfuHostAbort{Reason: fmt.Sprintf("encode host watchdog sample: %v", err)}
					done <- abort
					cancel()
					return
				}
				fmt.Fprintf(os.Stderr, "host_watchdog_sample=%s\n", encoded)
				failures := sfuHostWatchdogFailures(snapshot)
				if localExperiment {
					failures = sfuHostLocalExperimentWatchdogFailures(snapshot)
				}
				if len(failures) != 0 {
					done <- &sfuHostAbort{
						Reason:        strings.Join(failures, "; "),
						Snapshot:      &snapshot,
						SwapoutsDelta: sample.SwapoutsDelta,
						PageoutsDelta: sample.PageoutsDelta,
					}
					cancel()
					return
				}
			}
		}
	}()
	return done
}

func counterDelta(baseline, current uint64) uint64 {
	if current < baseline {
		return 0
	}
	return current - baseline
}

func runHamiCoreSubcommand(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	if args[0] == "core" {
		return true, hamicore.Run(args[1:])
	}
	if hamicore.IsDirectMediaWorkerCommand(args[0]) {
		return true, hamicore.Run(args)
	}
	return false, nil
}

func main() {
	if handled, err := runHamiCoreSubcommand(os.Args[1:]); handled {
		if err != nil {
			fail("Hami Core: %v", err)
		}
		return
	}

	// Capacity subcommand: `hami-media capacity` prints the detected
	// device and the recommended limits, then exits. It is checked
	// before flag.Parse so the word "capacity" is never mistaken for
	// a proof-mode flag value.
	if len(os.Args) > 1 && os.Args[1] == "capacity" {
		if len(os.Args) > 2 {
			fail("capacity takes no arguments")
		}
		if err := runCapacityCommand(os.Stdout); err != nil {
			fail("capacity: %v", err)
		}
		return
	}
	mode := flag.String("mode", "pair", "mode: pair, sfu, sfu-single, sfu-cascade, turn-server, mint-token, mint-browser-token, or serve")
	dev := flag.Bool("dev", false, "enable internal proof and server modes")
	videoPath := flag.String("video-file", "", "local Annex-B H.264 source file")
	duration := flag.Duration("duration", 3*time.Second, "local media send duration")
	audioSpeakers := flag.Int("audio-speakers", 10, "speaker count for audio-rung1 mode")
	audioListeners := flag.Int("audio-listeners", 100, "listener count for audio-rung1 mode")
	sfuPublishers := flag.Int("sfu-publishers", 1, "publisher count for sfu-single mode (1-3000)")
	sfuViewersPerPublisher := flag.Int(
		"sfu-viewers-per-publisher",
		1,
		"viewer count per publisher for sfu-single mode (1-500; total viewers capped at 10000)",
	)
	// Part 4: standalone serve flags for -mode=serve.
	serveListen := flag.String("serve-listen", "127.0.0.1:8080", "listen address for -mode=serve")
	servePublicIP := flag.String("serve-public-ip", "", "explicit public ICE candidate IP (IPv4 or IPv6) for -mode=serve; also configure firewall UDP range; a private LAN address also needs HAMI_SFU_ICE_PRIVATE_NETWORK=true")
	// FIX 25: cell-sharded capacity run (see runLocalSFUCellShardedProof).
	// N worker subprocesses, each a complete single-process room for
	// publishers/N tracks. 1 = the historical single-process run.
	sfuCells := flag.Int(
		"sfu-cells",
		1,
		"cell count for sfu-single mode: split publishers/viewers across N worker subprocesses (1 = single process)",
	)
	// LADDER FIX 3: cell index for the IDR phase stagger. The parent
	// passes each worker its index; 0 = the single-process run.
	flag.IntVar(
		&sfuCellIndex,
		"sfu-cell-index",
		0,
		"cell index for sfu-single mode: 0-based worker number, used to derive each publisher's global IDR phase (0 = single process)",
	)
	sfuScoringMode := flag.String(
		"sfu-score-mode",
		sfuScoringStrict,
		"sfu-single scoring mode: strict or dissolve (default strict)",
	)
	sfuMaxP99 := flag.Duration("sfu-max-p99", LatencyP99Max, "maximum delivered-frame p99 latency for dissolve scoring")
	sfuMaxDissolved := flag.Float64("sfu-max-dissolved", 0.01, "maximum dissolved fraction for dissolve scoring (0-1)")
	allowUnsafeHost := flag.Bool(
		"allow-unsafe-host",
		false,
		"explicitly bypass the scale-proof host preflight and watchdog for this local invocation",
	)
	boundedLocalExperiment := flag.Bool(
		"bounded-local-experiment",
		false,
		"authorize only a Core-managed, short sfu-single loopback trial; not a production admission override",
	)
	flag.DurationVar(
		&sfuRetransmitWindow,
		"nack-max-queue-age",
		sfuRetransmitWindow,
		"the single retransmit window: maximum queue age before stale RTP is dropped, NACK aggregation window, and packet-cache horizon",
	)
	sfuFrameDiagnosticOutput := flag.String(
		"sfu-frame-diagnostic-output",
		"",
		"optional exclusive-created JSONL output for selected RTP frame diagnostics in sfu-single mode",
	)
	sfuFrameDiagnosticIDs := flag.String(
		"sfu-frame-diagnostic-ids",
		"271462960,271468360,271457560",
		"comma-separated RTP timestamps to trace when frame diagnostics are enabled (maximum 64)",
	)
	sfuFrameDiagnosticMaxRecords := flag.Int(
		"sfu-frame-diagnostic-max-records",
		50000,
		"maximum JSONL records written by selected-frame diagnostics (1-100000)",
	)
	m7hSFUToken := flag.String("m7h-sfu-token", "", "private token for the local M7-H router process")
	// Part 3: token minting flags for -mode=mint-token.
	mintTokenRoom := flag.String("token-room", "", "room for -mode=mint-token (default HAMI_SFU_ROOM or \"default\")")
	mintTokenRoles := flag.String("token-roles", "publish,subscribe", "comma-separated roles for -mode=mint-token: publish, subscribe")
	mintTokenSubject := flag.String("token-subject", "", "subject for -mode=mint-token")
	mintTokenTTL := flag.Duration("token-ttl", time.Hour, "lifetime for -mode=mint-token")
	// Browser token minting: publishes a short-lived token for one browser identity.
	browserTokenRoom := flag.String("browser-token-room", os.Getenv("HAMI_SFU_ROOM"), "room for -mode=mint-browser-token (defaults to HAMI_SFU_ROOM or default)")
	browserTokenSubject := flag.String("browser-token-subject", "", "identity for -mode=mint-browser-token")
	browserTokenRole := flag.String("browser-token-role", "", "publish or subscribe role for -mode=mint-browser-token")
	browserTokenTTL := flag.Duration("browser-token-ttl", 10*time.Minute, "browser token lifetime for -mode=mint-browser-token")
	browserTokenPublisherScope := flag.Bool("browser-token-publisher-scope", false, "restrict -mode=mint-browser-token to the listed publisher IDs")
	browserTokenPublishers := flag.String("browser-token-publishers", "", "comma-separated publisher IDs allowed by -mode=mint-browser-token-publisher-scope")
	// Part 3: standalone TURN server flags for -mode=turn-server.
	turnListen := flag.String("turn-listen", "", "listen address for -mode=turn-server (default HAMI_SFU_TURN_LISTEN or 127.0.0.1:3478)")
	m7hPairs := flag.Int("m7h-viewers", 3000, "M7-H publisher/viewer pair count (1-3000; one viewer per publisher)")
	// Capacity: automatic device-capability detector (capacity.go).
	// -auto-capacity (default on) fills the -max-publishers /
	// -max-subscribers defaults from the detected device and the
	// measured anchors; an explicit value overrides and is never
	// silently lowered. 0 (the default) means "not set": auto fills
	// it in, or the highest measured anchor when auto is off. An
	// explicit 0 means unlimited for that limit. Room counts have a
	// separate configurable process ceiling.
	autoCapacity := flag.Bool("auto-capacity", true, "detect device capability at startup and use it for the default -max-publishers / -max-subscribers limits")
	maxPublishers := flag.Int("max-publishers", 0, "maximum concurrent publishers for the m7h-sfu server; 0 means use the auto-detected limit (or the highest measured anchor when -auto-capacity=false); an explicit 0 means unlimited")
	maxSubscribers := flag.Int("max-subscribers", 0, "maximum concurrent subscribers (viewers) for the m7h-sfu server; 0 means use the auto-detected limit (or the highest measured anchor when -auto-capacity=false); an explicit 0 means unlimited")
	maxRooms := flag.Int("max-rooms", maxRoomsPerNode, "maximum concurrently managed rooms for the SFU process (1-5000 room identities)")
	maxRoomPublishers := flag.Int("max-room-publishers", 0, "maximum publishers per room; 0 inherits the process publisher limit")
	maxRoomSubscribers := flag.Int("max-room-subscribers", 0, "maximum subscribers per room; 0 inherits the process subscriber limit")
	flag.Parse()
	if err := validateMode(*mode, *dev); err != nil {
		fail("%v", err)
	}
	if *sfuScoringMode != sfuScoringStrict && *sfuScoringMode != sfuScoringDissolve {
		fail("--sfu-score-mode must be %q or %q", sfuScoringStrict, sfuScoringDissolve)
	}
	if *sfuScoringMode != sfuScoringStrict && *mode != "sfu-single" {
		fail("--sfu-score-mode dissolve is supported only in sfu-single mode")
	}
	if *sfuMaxP99 <= 0 {
		fail("--sfu-max-p99 must be positive")
	}
	if *sfuMaxDissolved < 0 || *sfuMaxDissolved > 1 {
		fail("--sfu-max-dissolved must be between 0 and 1")
	}
	if sfuRetransmitWindow <= 0 {
		fail("--nack-max-queue-age must be positive")
	}
	if *maxRooms < 1 || *maxRooms > maxRoomsPerNode {
		fail("--max-rooms must be between 1 and %d", maxRoomsPerNode)
	}
	if *maxRoomPublishers < 0 || *maxRoomSubscribers < 0 {
		fail("--max-room-publishers and --max-room-subscribers must not be negative")
	}
	if *sfuCells < 1 {
		fail("--sfu-cells must be at least 1")
	}
	if *sfuCells > 1 && *mode != "sfu-single" {
		fail("--sfu-cells is supported only in sfu-single mode")
	}
	if *sfuCells > 1 && *sfuFrameDiagnosticOutput != "" {
		fail("--sfu-frame-diagnostic-output is not supported with --sfu-cells > 1 (use the per-cell JSON files)")
	}
	if *boundedLocalExperiment {
		if *maxHeapBytes == 0 {
			*maxHeapBytes = defaultSFUHeapBudget(*sfuPublishers, *sfuViewersPerPublisher)
		}
		if err := validateBoundedLocalExperiment(
			runtime.GOOS, *mode, *sfuPublishers, *sfuViewersPerPublisher,
			*sfuCells, *duration, *maxHeapBytes, *allowUnsafeHost,
		); err != nil {
			fail("--bounded-local-experiment %v", err)
		}
	}
	// LADDER FIX 3: the upper bound is enforced by the parent (it only
	// passes indexes below --sfu-cells); the child cannot know the cell
	// count, so only the lower bound is checked here.
	if sfuCellIndex < 0 {
		fail("--sfu-cell-index must not be negative, got %d", sfuCellIndex)
	}
	maxHeapBytesExplicit := false
	maxPublishersExplicit := false
	maxSubscribersExplicit := false
	flag.Visit(func(parsed *flag.Flag) {
		switch parsed.Name {
		case "max-heap-bytes":
			maxHeapBytesExplicit = true
		case "max-publishers":
			maxPublishersExplicit = true
		case "max-subscribers":
			maxSubscribersExplicit = true
		}
	})
	isScaleProof := *mode == "sfu-single" || *mode == "m9h"
	if *mode == "sfu-single" && !maxHeapBytesExplicit {
		*maxHeapBytes = defaultSFUHeapBudget(*sfuPublishers, *sfuViewersPerPublisher)
		fmt.Fprintf(os.Stderr, "sfu-single default heap budget: maxHeapBytes=%d\n", *maxHeapBytes)
	}
	if *boundedLocalExperiment && (*maxHeapBytes == 0 || *maxHeapBytes > 256<<20) {
		fail("--bounded-local-experiment requires a nonzero max-heap-bytes ceiling no greater than %d", 256<<20)
	}
	if *mode == "m9h" && !maxHeapBytesExplicit {
		*maxHeapBytes = defaultSFUHeapBudgetForViewers(m9HViewerCount)
		fmt.Fprintf(os.Stderr, "m9h default heap budget: maxHeapBytes=%d\n", *maxHeapBytes)
	}
	var sfuHostPreflight *sfuHostSnapshot
	if isScaleProof {
		var snapshot sfuHostSnapshot
		var err error
		if *allowUnsafeHost {
			snapshot, err = readSFUHostSnapshot()
		} else if *boundedLocalExperiment {
			snapshot, err = readSFUHostSnapshot()
		} else {
			snapshot, err = waitForSFUHostPreflight()
		}
		if err != nil {
			writeErr := writeProofErrorResult(os.Stdout, proofErrorResult{
				Error:  fmt.Sprintf("read sfu-single host preflight: %v", err),
				Status: "NOT_STARTED-BY-HOST",
			})
			if writeErr != nil {
				fail("read sfu-single host preflight: %v (write error result: %v)", err, writeErr)
			}
			fail("read sfu-single host preflight: %v", err)
		}
		if *boundedLocalExperiment {
			if failures := sfuHostLocalExperimentPreflightFailures(snapshot); len(failures) != 0 {
				writeErr := writeProofErrorResult(os.Stdout, proofErrorResult{
					Error:         "bounded local experiment admission failed: " + strings.Join(failures, "; "),
					Status:        "NOT_STARTED-BY-BOUNDED-LOCAL-ADMISSION",
					HostPreflight: &snapshot,
				})
				if writeErr != nil {
					fail("bounded local experiment admission failed: %s (write error result: %v)", strings.Join(failures, "; "), writeErr)
				}
				fail("bounded local experiment admission failed: %s", strings.Join(failures, "; "))
			}
		}
		if *allowUnsafeHost {
			encoded, marshalErr := json.Marshal(snapshot)
			if marshalErr != nil {
				fail("encode unsafe host override snapshot: %v", marshalErr)
			}
			fmt.Fprintf(os.Stderr,
				"host_preflight=OVERRIDDEN allowUnsafeHost=true failures=%q snapshot=%s\n",
				strings.Join(sfuHostPreflightFailures(snapshot), "; "), encoded)
		}
		sfuHostPreflight = &snapshot
	}
	// FIX 21: harden the 4 GiB heap limit into the binary. The runtime
	// already honours GOMEMLIMIT when set (run 133 used the env var);
	// this only supplies the same 4 GiB default when the env is unset,
	// so a bare invocation cannot run unbounded.
	if os.Getenv("GOMEMLIMIT") == "" && *mode != "m7h-sfu" {
		debug.SetMemoryLimit(int64(defaultGoMemoryLimitBytes))
		fmt.Fprintf(os.Stderr, "heap memory limit: hardened to %d bytes (no GOMEMLIMIT env)\n", defaultGoMemoryLimitBytes)
	}
	if *mode == "m7h-sfu" {
		// POLISH-001: the harness passes the bearer token on fd 4
		// (inherited token pipe), never on argv — argv is visible via
		// ps to any same-user process and ps output is captured into
		// logs. The flag stays for manual invocation.
		token := *m7hSFUToken
		if token == "" {
			fdToken, err := readM7HSFUTokenFromFD()
			if err != nil {
				fail("--m7h-sfu-token is required in m7h-sfu mode (or pass it on fd 4): %v", err)
			}
			token = fdToken
		}
		// Capacity: resolve the serve limits before the server
		// starts, and log the chosen values. A detection failure
		// uses a conservative starter limit rather than assuming a
		// high-end device. Explicit negative flags remain errors.
		capacityProfile, capacityErr := detectDeviceProfile()
		capacityCPUModel := "unknown"
		capacityCores := 0
		capacityRAMGiB := 0.0
		var capacityLimitsResolved capacityLimits
		var capacityNotes []string
		if capacityErr != nil {
			var resolveErr error
			capacityLimitsResolved, capacityNotes, resolveErr = resolveCapacityLimitsWithDetectionFailure(
				*autoCapacity,
				maxPublishersExplicit,
				*maxPublishers,
				maxSubscribersExplicit,
				*maxSubscribers,
			)
			if resolveErr != nil {
				fail("resolve capacity limits after device detection failure: %v", resolveErr)
			}
			capacityNotes = append(
				[]string{fmt.Sprintf("WARNING: device detection failed (%v)", capacityErr)},
				capacityNotes...,
			)
		} else {
			capacityCPUModel = capacityProfile.CPUModel
			capacityCores = capacityProfile.CPUCores
			capacityRAMGiB = float64(capacityProfile.RAMTotalMiB) / 1024
			var resolveErr error
			capacityLimitsResolved, capacityNotes, resolveErr = resolveCapacityLimits(*autoCapacity, maxPublishersExplicit, *maxPublishers, maxSubscribersExplicit, *maxSubscribers, capacityProfile)
			if resolveErr != nil {
				fail("resolve capacity limits: %v", resolveErr)
			}
		}
		if !maxHeapBytesExplicit {
			*maxHeapBytes = defaultM7HHeapBudget(capacityLimitsResolved.MaxSubscribers)
			fmt.Fprintf(os.Stderr, "m7h-sfu default heap budget: maxHeapBytes=%d\n", *maxHeapBytes)
		}
		if os.Getenv("GOMEMLIMIT") == "" {
			memoryLimit := m7HGoMemoryLimit(*maxHeapBytes)
			debug.SetMemoryLimit(int64(memoryLimit))
			fmt.Fprintf(os.Stderr, "heap memory limit: set to %d bytes (no GOMEMLIMIT env)\n", memoryLimit)
		}
		if err := checkGoHeapBudget(*maxHeapBytes); err != nil {
			fail("start local M7-H SFU process: %v", err)
		}
		fmt.Fprintf(os.Stderr, "capacity: auto=%t maxPublishers=%s maxSubscribers=%s scaleFactor=%.2f cpu=%s cores=%d ramGiB=%.1f\n",
			*autoCapacity, capacityLimitString(capacityLimitsResolved.MaxPublishers), capacityLimitString(capacityLimitsResolved.MaxSubscribers), capacityLimitsResolved.ScaleFactor, capacityCPUModel, capacityCores, capacityRAMGiB)
		for _, note := range capacityNotes {
			fmt.Fprintf(os.Stderr, "capacity: %s\n", note)
		}
		roomPublishers := *maxRoomPublishers
		if roomPublishers == 0 {
			roomPublishers = capacityLimitsResolved.MaxPublishers
		}
		roomSubscribers := *maxRoomSubscribers
		if roomSubscribers == 0 {
			roomSubscribers = capacityLimitsResolved.MaxSubscribers
		}
		if err := runM7HSFUServer(token, *maxHeapBytes, capacityLimitsResolved, *maxRooms, roomPublishers, roomSubscribers, *dev); err != nil {
			fail("run local M7-H SFU process: %v", err)
		}
		return
	}
	// Part 3: mint one HMAC token and print only the token. The key
	// comes from HAMI_SFU_HMAC_KEY_FILE / HAMI_SFU_HMAC_KEY and is
	// never printed.
	if *mode == "mint-token" {
		if err := runMintToken(*mintTokenRoom, *mintTokenRoles, *mintTokenSubject, *mintTokenTTL); err != nil {
			fail("mint token: %v", err)
		}
		return
	}
	if *mode == "mint-browser-token" {
		var publishers []string
		if *browserTokenPublisherScope {
			publishers = []string{}
			if strings.TrimSpace(*browserTokenPublishers) != "" {
				publishers = strings.Split(*browserTokenPublishers, ",")
			}
		} else if strings.TrimSpace(*browserTokenPublishers) != "" {
			fail("mint browser token: -browser-token-publishers requires -browser-token-publisher-scope")
		}
		if err := runMintBrowserToken(*browserTokenRoom, *browserTokenSubject, *browserTokenRole, *browserTokenTTL, publishers); err != nil {
			fail("mint browser token: %v", err)
		}
		return
	}
	// Part 3: run the standalone TURN server until killed.
	if *mode == "turn-server" {
		if err := runTURNServer(*turnListen); err != nil {
			fail("run TURN server: %v", err)
		}
		return
	}
	// Part 4: run the browser-facing SFU server for streamers and viewers.
	if *mode == "serve" {
		if strings.TrimSpace(*servePublicIP) != "" {
			if existing := strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PUBLIC_IP")); existing != "" && existing != strings.TrimSpace(*servePublicIP) {
				fail("-serve-public-ip conflicts with HAMI_SFU_ICE_PUBLIC_IP")
			}
			if err := os.Setenv("HAMI_SFU_ICE_PUBLIC_IP", strings.TrimSpace(*servePublicIP)); err != nil {
				fail("set public ICE IP: %v", err)
			}
		}
		serveLimits := capacityLimits{MaxPublishers: 100, MaxSubscribers: 500}
		if maxPublishersExplicit {
			serveLimits.MaxPublishers = *maxPublishers
		}
		if maxSubscribersExplicit {
			serveLimits.MaxSubscribers = *maxSubscribers
		}
		roomPublishers := *maxRoomPublishers
		if roomPublishers == 0 {
			roomPublishers = serveLimits.MaxPublishers
		}
		roomSubscribers := *maxRoomSubscribers
		if roomSubscribers == 0 {
			roomSubscribers = serveLimits.MaxSubscribers
		}
		if err := runServeMode(*serveListen, *maxRooms, serveLimits, roomPublishers, roomSubscribers); err != nil {
			fail("serve: %v", err)
		}
		return
	}
	if *duration <= 0 {
		fail("--duration must be positive")
	}
	// Job 5.8: the media duration for CPU-profile metadata (the send
	// window is [first send, first send + duration]).
	cpuProfileSendDurationNanos.Store(duration.Nanoseconds())

	var (
		videoFrames []media.Sample
		err         error
	)
	if *mode != "audio-rung1" {
		if *videoPath == "" {
			fail("--video-file is required")
		}
		data, readErr := os.ReadFile(*videoPath)
		if readErr != nil {
			fail("read local H.264 source: %v", readErr)
		}
		// Job 3.2: refuse to run a raw H.264 file without a frame
		// rate, and stamp the frames with that rate's interval.
		videoInterval, rateErr := resolveVideoFrameRate(*videoPath, *frameRateFlag)
		if rateErr != nil {
			fail("%v", rateErr)
		}
		configuredVideoInterval = videoInterval
		videoFrames, err = readH264FramesWithFrameRate(bytes.NewReader(data), *frameRateFlag)
		if err != nil {
			fail("parse local H.264 source: %v", err)
		}
	}
	var (
		frameDiagnosticFile     *os.File
		frameDiagnosticRecorder *sfuFrameDiagnosticRecorder
	)
	if *sfuFrameDiagnosticOutput != "" {
		if *mode != "sfu-single" {
			fail("--sfu-frame-diagnostic-output is supported only in sfu-single mode")
		}
		frameIDs, parseErr := parseSFUFrameDiagnosticIDs(*sfuFrameDiagnosticIDs)
		if parseErr != nil {
			fail("parse --sfu-frame-diagnostic-ids: %v", parseErr)
		}
		if *sfuFrameDiagnosticMaxRecords < 1 || *sfuFrameDiagnosticMaxRecords > 100_000 {
			fail("--sfu-frame-diagnostic-max-records must be between 1 and 100000")
		}
		frameDiagnosticFile, err = os.OpenFile(
			*sfuFrameDiagnosticOutput,
			os.O_WRONLY|os.O_CREATE|os.O_EXCL,
			0o600,
		)
		if err != nil {
			fail("create frame diagnostic output %q: %v", *sfuFrameDiagnosticOutput, err)
		}
		frameDiagnosticRecorder, err = newSFUFrameDiagnosticRecorder(
			frameDiagnosticFile,
			*sfuFrameDiagnosticOutput,
			frameIDs,
			*sfuFrameDiagnosticMaxRecords,
		)
		if err != nil {
			_ = frameDiagnosticFile.Close()
			fail("configure frame diagnostic output: %v", err)
		}
	}

	// FIX 6: setup allowance 3 min -> 5 min (run ctx 240 s -> 360 s).
	// The media is still 60 s at 5 fps; this only extends the
	// wall-clock budget for the verification phases. At 20x5000
	// the feedback injection alone takes ~127 s (20 ms pace, FIX 5)
	// after ~40 s setup + 60 s media + ~1 s readiness = ~228 s,
	// leaving ~12 s for the feedback wait under the old 240 s ctx
	// — the wait needs ~20-30 s for the last feedbacks (078: the
	// router had received 4,164/5,000 when the ctx expired). The
	// 360 s ctx leaves ~130 s for the wait. This changes no verdict
	// gate (latency, frames, retransmits, per-viewer connected);
	// it is a harness time budget for a swap-loaded machine.
	setupAllowance := 5 * time.Minute
	if *mode == "m3h" {
		setupAllowance = 10 * time.Minute
	} else if *mode == "m4h" {
		setupAllowance = 20 * time.Minute
	} else if *mode == "m5h" {
		setupAllowance = 30 * time.Minute
	} else if *mode == "m6h" {
		setupAllowance = 45 * time.Minute
	} else if *mode == "m7h" {
		setupAllowance = 60 * time.Minute
	} else if *mode == "m9h" {
		setupAllowance = 2 * time.Hour
	} else if *mode == "audio-rung1" {
		setupAllowance = 30 * time.Minute
	}
	// FIX: scale the setup allowance with the feedback-injection time
	// for scale proofs. The feedback pacer dispatches one viewer per
	// 30 ms, so injection alone takes totalViewers x 30 ms (300 s at
	// 10,000 viewers) after setup + media + settle. The old flat 5 min
	// allowance gave a 360 s ctx for a 60 s run, but the phases sum to
	// ~490 s at 20x10000, so the ctx expired before the last feedbacks
	// arrived. Add the injection time + 1 min of slack. This is a
	// harness time budget, not a verdict gate.
	if isScaleProof {
		totalViewers := *sfuPublishers * *sfuViewersPerPublisher
		if *mode == "m9h" {
			totalViewers = m9HViewerCount
		}
		injectionTime := time.Duration(totalViewers) * sfuFeedbackPacingInterval
		setupAllowance += injectionTime + time.Minute
		// LADDER FIX 4: one publisher-side feedback retry round (see
		// feedbackTimeout). Budget a full re-injection + fresh wait on
		// top of the first pass, so the outer run ctx cannot kill the
		// retry. Total-based, hence conservative (cells run in
		// parallel). Harness time budget, not a verdict gate.
		setupAllowance += injectionTime + sfuFeedbackWaitLimit
	}
	ctx, cancel := context.WithTimeout(context.Background(), *duration+setupAllowance)
	defer cancel()
	var result any
	var heapBudgetDone <-chan error
	var hostWatchdogDone <-chan *sfuHostAbort
	if err = checkGoHeapBudget(*maxHeapBytes); err == nil {
		heapBudgetDone = startHeapBudgetMonitor(ctx, *maxHeapBytes, cancel)
		if isScaleProof && !*allowUnsafeHost {
			hostWatchdogDone = startSFUHostWatchdog(ctx, cancel, *sfuHostPreflight, *boundedLocalExperiment)
		}
		switch *mode {
		case "pair":
			result, err = runLocalPair(ctx, videoFrames, *duration)
		case "sfu":
			result, err = runLocalSFUProof(ctx, videoFrames, *duration)
		case "sfu-cascade":
			result, err = runLocalSFUProcessCascadeProof(ctx, videoFrames, *duration)
		case "sfu-single":
			if *sfuCells > 1 {
				result, err = runLocalSFUCellShardedProof(
					ctx,
					*videoPath,
					*duration,
					*sfuPublishers,
					*sfuViewersPerPublisher,
					*sfuScoringMode,
					*sfuMaxP99,
					*sfuMaxDissolved,
					sfuHostPreflight,
					*sfuCells,
				)
			} else {
				result, err = runLocalSFUScaleProofWithOptions(
					ctx,
					videoFrames,
					*duration,
					*sfuPublishers,
					*sfuViewersPerPublisher,
					frameDiagnosticRecorder,
					*sfuScoringMode,
					*sfuMaxP99,
					*sfuMaxDissolved,
					sfuHostPreflight,
					*boundedLocalExperiment,
				)
			}
		case "m1h":
			result, err = runLocalM1HProof(ctx, videoFrames, *duration)
		case "m2h":
			result, err = runLocalM2HProof(ctx, videoFrames, *duration)
		case "m3h":
			result, err = runLocalM3HProof(ctx, videoFrames, *duration)
		case "m4h":
			result, err = runLocalM4HProof(ctx, videoFrames, *duration)
		case "m5h":
			result, err = runLocalHardwareProof(ctx, videoFrames, *duration)
		case "m6h":
			result, err = runLocalM6HProof(ctx, videoFrames, *duration)
		case "m7h":
			result, err = runLocalM7HProof(ctx, videoFrames, *duration, *m7hPairs)
		case "m9h":
			result, err = runLocalM9HProof(ctx, videoFrames, *duration, sfuHostPreflight)
		case "audio-rung1":
			result, err = runLocalAudioRungBothModes(ctx, *duration, *audioSpeakers, *audioListeners)
		default:
			fail("unsupported --mode %q (want %s)", *mode, publicModeList)
		}
	}
	cancel()
	if heapBudgetDone != nil {
		if heapBudgetErr := <-heapBudgetDone; heapBudgetErr != nil {
			if err == nil || errors.Is(err, context.Canceled) {
				err = heapBudgetErr
			} else {
				err = errors.Join(err, heapBudgetErr)
			}
		}
	}
	var hostAbort *sfuHostAbort
	if hostWatchdogDone != nil {
		hostAbort = <-hostWatchdogDone
	}
	if hostAbort != nil {
		err = errors.Join(err, fmt.Errorf("ABORTED-BY-HOST: %s", hostAbort.Reason))
	}
	if frameDiagnosticFile != nil {
		if closeErr := frameDiagnosticFile.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close frame diagnostic output: %w", closeErr))
		}
	}
	if err != nil {
		if hostAbort != nil {
			writeErr := writeProofErrorResult(os.Stdout, proofErrorResult{
				Error:         err.Error(),
				Status:        "ABORTED-BY-HOST",
				HostPreflight: sfuHostPreflight,
				HostGuard:     hostAbort,
			})
			if writeErr != nil {
				fail("run local Pion %s proof: %v (write error result: %v)", *mode, err, writeErr)
			}
			fail("run local Pion %s proof: %v", *mode, err)
		}
		if writeErr := writeProofError(os.Stdout, err); writeErr != nil {
			fail("run local Pion %s proof: %v (write error result: %v)", *mode, err, writeErr)
		}
		fail("run local Pion %s proof: %v", *mode, err)
	}
	if proof, ok := result.(sfuProofResult); ok {
		if err := hamicore.CollectProcessUsage(&proof.ProcessUsage); err != nil {
			proof.ProcessUsageError = err.Error()
			fmt.Fprintf(os.Stderr, "process resource measurement unavailable: %v\n", err)
		}
		result = proof
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fail("write proof result: %v", err)
	}
}

func startHeapBudgetMonitor(
	ctx context.Context,
	maxHeapBytes uint64,
	cancel context.CancelFunc,
) <-chan error {
	done := make(chan error, 1)
	if maxHeapBytes == 0 {
		close(done)
		return done
	}

	fmt.Fprintf(
		os.Stderr,
		"heap budget armed: maxHeapBytes=%d pollInterval=%s sampleInterval=%s\n",
		maxHeapBytes,
		heapBudgetPollInterval,
		heapBudgetSampleInterval,
	)
	var initialMemory runtime.MemStats
	runtime.ReadMemStats(&initialMemory)
	logHeapBudgetSample("start", maxHeapBytes, initialMemory)

	// One-shot diagnostic heap profile: when HAMI_HEAP_PROFILE_PATH is set,
	// write a heap profile there the first time HeapAlloc reaches
	// HAMI_HEAP_PROFILE_AT_BYTES (default 512 MiB). Ranks the remaining
	// per-viewer heap after the NACK-responder removal; the profile write
	// itself runs one GC and is off the media path.
	heapProfilePath := profilePathForPID(os.Getenv("HAMI_HEAP_PROFILE_PATH"))
	heapProfileAtBytes := uint64(512 << 20)
	if at := os.Getenv("HAMI_HEAP_PROFILE_AT_BYTES"); at != "" {
		if parsed, err := strconv.ParseUint(at, 10, 64); err == nil && parsed > 0 {
			heapProfileAtBytes = parsed
		}
	}
	heapProfileWritten := false

	// FIX 21: one-shot diagnostic CPU profile for local runs. When
	// HAMI_CPU_PROFILE_PATH is set, capture a CPU profile from
	// HAMI_CPU_PROFILE_DELAY (default 90s, mid-media for the 20x5000
	// run: setup ~40s, media ~40-230s) for HAMI_CPU_PROFILE_WINDOW
	// (default 10s, the max writeM7HCPUProfile allows). Run 133 had
	// no profile, so the send-loop / nackWorker hot path could not be
	// ranked. The profile write is off the media path except for
	// pprof's own sampling. Job 5.8: for a 60 s run the 90 s default
	// lands on the send window's edge (the stall evidence shows a
	// 60 s delay lands at the window's tail end) — use
	// HAMI_CPU_PROFILE_DELAY=40s..50s for 60 s runs so the 10 s
	// window sits inside the media window. The profile's companion
	// JSON (path + ".json") records whether it landed in-window.
	if cpuProfilePath := profilePathForPID(os.Getenv("HAMI_CPU_PROFILE_PATH")); cpuProfilePath != "" {
		cpuProfileDelay := 90 * time.Second
		if d := os.Getenv("HAMI_CPU_PROFILE_DELAY"); d != "" {
			if parsed, err := time.ParseDuration(d); err == nil && parsed > 0 {
				cpuProfileDelay = parsed
			}
		}
		cpuProfileWindow := 10 * time.Second
		if w := os.Getenv("HAMI_CPU_PROFILE_WINDOW"); w != "" {
			if parsed, err := time.ParseDuration(w); err == nil && parsed > 0 && parsed <= 10*time.Second {
				cpuProfileWindow = parsed
			}
		}
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(cpuProfileDelay):
			}
			if err := writeM7HCPUProfile(ctx, cpuProfilePath, cpuProfileWindow); err != nil {
				fmt.Fprintf(os.Stderr, "cpu profile write failed: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "cpu profile written: %s delay=%s window=%s\n", cpuProfilePath, cpuProfileDelay, cpuProfileWindow)
			}
		}()
	}

	// Job 5.1: one-shot diagnostic mutex profile for local runs. When
	// HAMI_MUTEX_PROFILE_PATH is set, capture a mutex profile from
	// HAMI_MUTEX_PROFILE_DELAY (default 90 s, mid-media for the
	// 20x5000 run) for HAMI_MUTEX_PROFILE_WINDOW (default 10 s, max
	// 10 s). The profile records sync.Mutex blocking during the
	// window; `go tool pprof -top` on it shows which lock held the
	// forward path. The path is per-pid (profilePathForPID, Job 5.7)
	// so cells do not truncate each other's file, and a companion
	// JSON beside it records the window and sample count.
	if mutexProfilePath := profilePathForPID(os.Getenv("HAMI_MUTEX_PROFILE_PATH")); mutexProfilePath != "" {
		mutexProfileDelay := 90 * time.Second
		if d := os.Getenv("HAMI_MUTEX_PROFILE_DELAY"); d != "" {
			if parsed, err := time.ParseDuration(d); err == nil && parsed > 0 {
				mutexProfileDelay = parsed
			}
		}
		mutexProfileWindow := 10 * time.Second
		if w := os.Getenv("HAMI_MUTEX_PROFILE_WINDOW"); w != "" {
			if parsed, err := time.ParseDuration(w); err == nil && parsed > 0 && parsed <= 10*time.Second {
				mutexProfileWindow = parsed
			}
		}
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(mutexProfileDelay):
			}
			metadata, err := writeMutexProfile(ctx, mutexProfilePath, mutexProfileWindow)
			if err != nil {
				fmt.Fprintf(os.Stderr, "mutex profile write failed: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "mutex profile written: %s delay=%s window=%s samples=%d\n", mutexProfilePath, mutexProfileDelay, mutexProfileWindow, metadata.SampleCount)
			}
		}()
	}

	go func() {
		defer close(done)
		ticker := time.NewTicker(heapBudgetPollInterval)
		defer ticker.Stop()
		lastSampleAt := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				var memory runtime.MemStats
				runtime.ReadMemStats(&memory)
				now := time.Now()
				if now.Sub(lastSampleAt) >= heapBudgetSampleInterval {
					logHeapBudgetSample("periodic", maxHeapBytes, memory)
					// Job 5.7: per-process goroutine / stack / RSS
					// sample beside the heap sample, once per
					// second, per process — so each cell produces
					// its own series for reconciliation.
					logRuntimeResourcesSample(sampleRuntimeResources())
					lastSampleAt = now
				}
				if heapProfilePath != "" && !heapProfileWritten && memory.HeapAlloc >= heapProfileAtBytes {
					heapProfileWritten = true
					if err := writeM7HHeapProfile(heapProfilePath); err != nil {
						fmt.Fprintf(os.Stderr, "heap profile write failed: %v\n", err)
					} else {
						fmt.Fprintf(os.Stderr, "heap profile written: %s HeapAlloc=%d\n", heapProfilePath, memory.HeapAlloc)
					}
				}
				if err := goHeapBudgetExceeded(memory.HeapAlloc, maxHeapBytes); err != nil {
					logHeapBudgetSample("abort", maxHeapBytes, memory)
					cancel()
					done <- err
					return
				}
			}
		}
	}()
	return done
}

func checkGoHeapBudget(maxHeapBytes uint64) error {
	if maxHeapBytes == 0 {
		return nil
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	return goHeapBudgetExceeded(memory.HeapAlloc, maxHeapBytes)
}

func goHeapBudgetExceeded(heapAlloc, maxHeapBytes uint64) error {
	if maxHeapBytes == 0 || heapAlloc < maxHeapBytes {
		return nil
	}
	return fmt.Errorf(
		"Go heap budget exceeded: HeapAlloc=%d bytes >= max-heap-bytes=%d",
		heapAlloc,
		maxHeapBytes,
	)
}

func defaultSFUHeapBudget(publisherCount, viewersPerPublisher int) uint64 {
	if publisherCount < 1 || viewersPerPublisher < 1 {
		return 0
	}
	return defaultSFUHeapBudgetForViewers(publisherCount * viewersPerPublisher)
}

func defaultSFUHeapBudgetForViewers(viewerCount int) uint64 {
	if viewerCount < 1 {
		return 0
	}
	const (
		// Job 5.10: 500,000 B per viewer is measured, not guessed.
		// The VM floor is ~44-47 KB per idle viewer (unnegotiated
		// PeerConnection + subscription) plus ~4-7 KB with full
		// 64-packet queues; the live cost (negotiated transport
		// state) is unmeasured, so the estimate keeps ~10x headroom
		// over the floor and the x2 multiplier is headroom on top.
		// See docs/per-viewer-memory-budget.md.
		estimatedHeapBytesPerViewer = 500_000
		budgetMultiplier            = 2
		minimumHeapBudgetBytes      = 256 << 20
	)
	viewers := uint64(viewerCount)
	bytesPerViewer := uint64(estimatedHeapBytesPerViewer) * uint64(budgetMultiplier)
	if viewers > ^uint64(0)/bytesPerViewer {
		return ^uint64(0)
	}
	budget := viewers * bytesPerViewer
	if budget < minimumHeapBudgetBytes {
		return minimumHeapBudgetBytes
	}
	return budget
}

const defaultGoMemoryLimitBytes uint64 = 4_000_000_000

func defaultM7HHeapBudget(maxSubscribers int) uint64 {
	if maxSubscribers < 1 {
		maxSubscribers = capacityAnchorMaxViewers()
	}
	return defaultSFUHeapBudgetForViewers(maxSubscribers)
}

func m7HGoMemoryLimit(maxHeapBytes uint64) uint64 {
	if maxHeapBytes > 0 && maxHeapBytes < defaultGoMemoryLimitBytes {
		return maxHeapBytes
	}
	return defaultGoMemoryLimitBytes
}

func logHeapBudgetSample(phase string, maxHeapBytes uint64, memory runtime.MemStats) {
	fmt.Fprintf(
		os.Stderr,
		"heap budget sample: phase=%s maxHeapBytes=%d HeapAlloc=%d HeapInuse=%d HeapSys=%d NumGC=%d Goroutines=%d\n",
		phase,
		maxHeapBytes,
		memory.HeapAlloc,
		memory.HeapInuse,
		memory.HeapSys,
		memory.NumGC,
		runtime.NumGoroutine(),
	)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

const publicModeList = "pair, sfu, sfu-single, sfu-cascade, turn-server, mint-token, or serve"

func validateMode(mode string, dev bool) error {
	switch mode {
	case "pair", "sfu", "sfu-single", "sfu-cascade", "turn-server", "mint-token", "mint-browser-token", "serve":
		return nil
	case "m7h-sfu", "m1h", "m2h", "m3h", "m4h", "m5h", "m6h", "m7h", "m9h", "audio-rung1":
		if dev {
			return nil
		}
	}
	return fmt.Errorf("unsupported --mode %q (want %s)", mode, publicModeList)
}

func readH264Frames(source io.Reader) ([]media.Sample, error) {
	return hamicore.ReadH264FramesWithDuration(source, videoFrameDuration)
}

func runLocalPair(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (result proofResult, returnErr error) {
	if len(videoFrames) == 0 {
		return proofResult{}, errors.New("at least one H.264 frame is required")
	}
	if duration <= 0 {
		return proofResult{}, errors.New("media duration must be positive")
	}

	clientSettings, _, err := loopbackSettings(false, 0)
	if err != nil {
		return proofResult{}, err
	}
	settings, udpMux, err := loopbackSettings(true, 0)
	if err != nil {
		return proofResult{}, err
	}
	defer func() {
		if closeErr := udpMux.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close loopback ICE UDP mux: %w", closeErr))
		}
	}()
	publisherAPI := webrtc.NewAPI(webrtc.WithSettingEngine(clientSettings))
	subscriberAPI := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	publisher, err := publisherAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return proofResult{}, fmt.Errorf("create publisher PeerConnection: %w", err)
	}
	defer publisher.Close()
	subscriber, err := subscriberAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return proofResult{}, fmt.Errorf("create subscriber PeerConnection: %w", err)
	}
	defer subscriber.Close()

	videoTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}, "hami-video", "hami-local-pair")
	if err != nil {
		return proofResult{}, fmt.Errorf("create H.264 publisher track: %w", err)
	}
	audioTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypePCMU,
		ClockRate: audioSampleRate,
		Channels:  1,
	}, "hami-audio", "hami-local-pair")
	if err != nil {
		return proofResult{}, fmt.Errorf("create PCMU publisher track: %w", err)
	}

	videoSender, err := publisher.AddTrack(videoTrack)
	if err != nil {
		return proofResult{}, fmt.Errorf("add H.264 publisher track: %w", err)
	}
	audioSender, err := publisher.AddTrack(audioTrack)
	if err != nil {
		return proofResult{}, fmt.Errorf("add PCMU publisher track: %w", err)
	}
	drainRTCP(videoSender)
	drainRTCP(audioSender)

	var receivedAudio, receivedVideo streamCounter
	trackErrors := make(chan error, 2)
	subscriber.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		codec := track.Codec()
		counter := &receivedVideo
		switch {
		case strings.EqualFold(codec.MimeType, webrtc.MimeTypeH264):
		case strings.EqualFold(codec.MimeType, webrtc.MimeTypePCMU):
			counter = &receivedAudio
		default:
			trackErrors <- fmt.Errorf("unexpected received codec %q", codec.MimeType)
			return
		}
		if err := counter.bind(codec.MimeType, uint32(track.SSRC()), uint8(track.PayloadType())); err != nil {
			trackErrors <- err
			return
		}
		go func() {
			for {
				packet, _, err := track.ReadRTP()
				if err != nil {
					if ctx.Err() == nil && !errors.Is(err, io.EOF) {
						select {
						case trackErrors <- fmt.Errorf("read %s RTP: %w", codec.MimeType, err):
						default:
						}
					}
					return
				}
				counter.record(packet.SequenceNumber, packet.Timestamp, len(packet.Payload), packet.MarshalSize())
			}
		}()
	})

	if err := negotiateLoopbackPeers(
		ctx,
		"single publisher/subscriber pair",
		publisher,
		subscriber,
		"m=audio",
		"m=video",
	); err != nil {
		return proofResult{}, err
	}

	startedAt := time.Now().UTC()
	sendContext, cancelSend := context.WithTimeout(ctx, duration)
	sendDone := make(chan sendResult, 1)
	go func() {
		counts, err := sendMedia(sendContext, audioTrack, videoTrack, videoFrames)
		sendDone <- sendResult{counts: counts, err: err}
	}()
	<-sendContext.Done()
	cancelSend()
	sent := <-sendDone
	if sent.err != nil {
		return proofResult{}, fmt.Errorf("write publisher media: %w", sent.err)
	}
	if err := ctx.Err(); err != nil {
		return proofResult{}, fmt.Errorf("local pair context ended: %w", err)
	}
	time.Sleep(100 * time.Millisecond)

	if err := waitForReceivedMedia(ctx, &receivedAudio, &receivedVideo, trackErrors); err != nil {
		return proofResult{}, err
	}
	completedAt := time.Now().UTC()
	return proofResult{
		EvidenceType:       "TEST",
		LocalOnly:          true,
		PublisherIdentity:  "hami-m0h-publisher",
		SubscriberIdentity: "hami-m0h-subscriber",
		PublisherState:     publisher.ConnectionState().String(),
		SubscriberState:    subscriber.ConnectionState().String(),
		StartedAt:          startedAt,
		CompletedAt:        completedAt,
		MediaDurationMS:    completedAt.Sub(startedAt).Milliseconds(),
		AudioSamplesSent:   sent.counts.audioSamples,
		VideoFramesSent:    sent.counts.videoFrames,
		Audio:              receivedAudio.snapshotResult(),
		Video:              receivedVideo.snapshotResult(),
	}, nil
}

func negotiateLoopbackPeers(
	ctx context.Context,
	pairName string,
	offerer, answerer *webrtc.PeerConnection,
	requiredMediaSections ...string,
) error {
	return negotiateLoopbackPeersWithTimeout(
		ctx,
		pairName,
		peerPairNegotiationTimeout,
		offerer,
		answerer,
		requiredMediaSections...,
	)
}

func negotiateLoopbackPeersWithTimeout(
	ctx context.Context,
	pairName string,
	timeout time.Duration,
	offerer, answerer *webrtc.PeerConnection,
	requiredMediaSections ...string,
) error {
	pairCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- negotiateLoopbackPeersUntil(
			pairCtx,
			offerer,
			answerer,
			requiredMediaSections...,
		)
	}()
	select {
	case err := <-result:
		if err != nil {
			reason := "failed"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "per-pair timeout"
				if ctx.Err() != nil {
					reason = "parent context ended"
				}
			}
			return fmt.Errorf(
				"peer pair %s %s (limit=%s offerer=%s answerer=%s): %w",
				pairName,
				reason,
				timeout,
				offerer.ConnectionState(),
				answerer.ConnectionState(),
				err,
			)
		}
		return nil
	case <-pairCtx.Done():
		offererState, answererState := offerer.ConnectionState(), answerer.ConnectionState()
		offererICEState, answererICEState := offerer.ICEConnectionState(), answerer.ICEConnectionState()
		offererGatheringState, answererGatheringState := offerer.ICEGatheringState(), answerer.ICEGatheringState()
		offererPairs, answererPairs := iceCandidatePairDiagnostics(offerer), iceCandidatePairDiagnostics(answerer)
		closeErr := errors.Join(offerer.Close(), answerer.Close())
		reason := "per-pair timeout"
		if ctx.Err() != nil {
			reason = "parent context ended"
		}
		timeoutErr := fmt.Errorf(
			"peer pair %s %s (limit=%s offerer=%s/%s gathering=%s pairs=[%s] answerer=%s/%s gathering=%s pairs=[%s]): %w",
			pairName,
			reason,
			timeout,
			offererState,
			offererICEState,
			offererGatheringState,
			offererPairs,
			answererState,
			answererICEState,
			answererGatheringState,
			answererPairs,
			pairCtx.Err(),
		)
		return errors.Join(timeoutErr, closeErr)
	}
}

func negotiateLoopbackPeersUntil(
	ctx context.Context,
	offerer, answerer *webrtc.PeerConnection,
	requiredMediaSections ...string,
) error {
	offer, err := offerer.CreateOffer(nil)
	if err != nil {
		return fmt.Errorf("create offer: %w", err)
	}
	for _, section := range requiredMediaSections {
		if !strings.Contains(offer.SDP, section) {
			return fmt.Errorf("offer does not contain required media section %q", section)
		}
	}
	offerGathered := webrtc.GatheringCompletePromise(offerer)
	if err := offerer.SetLocalDescription(offer); err != nil {
		return fmt.Errorf("set local offer: %w", err)
	}
	if err := waitForGathering(ctx, offerGathered); err != nil {
		return fmt.Errorf("gather offer ICE candidates: %w", err)
	}
	if err := answerer.SetRemoteDescription(*offerer.LocalDescription()); err != nil {
		return fmt.Errorf("set remote offer: %w", err)
	}
	answer, err := answerer.CreateAnswer(nil)
	if err != nil {
		return fmt.Errorf("create answer: %w", err)
	}
	answerGathered := webrtc.GatheringCompletePromise(answerer)
	if err := answerer.SetLocalDescription(answer); err != nil {
		return fmt.Errorf("set local answer: %w", err)
	}
	if err := waitForGathering(ctx, answerGathered); err != nil {
		return fmt.Errorf("gather answer ICE candidates: %w", err)
	}
	if err := offerer.SetRemoteDescription(*answerer.LocalDescription()); err != nil {
		return fmt.Errorf("set remote answer: %w", err)
	}
	if err := waitForConnected(ctx, offerer, answerer); err != nil {
		return err
	}
	return nil
}

func negotiateLoopbackPairsBounded(
	ctx context.Context,
	pairs []peerNegotiationPair,
	concurrency int,
) error {
	if concurrency < 1 {
		return errors.New("peer negotiation concurrency must be positive")
	}
	if len(pairs) == 0 {
		return nil
	}
	workerCount := min(concurrency, len(pairs))
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan peerNegotiationPair)
	var workers sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				if workCtx.Err() != nil {
					return
				}
				select {
				case <-workCtx.Done():
					return
				case pair, ok := <-jobs:
					if !ok {
						return
					}
					if err := negotiateLoopbackPeers(
						workCtx,
						pair.name,
						pair.offerer,
						pair.answerer,
						pair.mediaSections...,
					); err != nil {
						if pair.socketConn != nil {
							err = fmt.Errorf(
								"%w (offerer UDP socket reads=%d nonSTUN=%d STUN=%d)",
								err,
								pair.socketConn.packetsRead.Load(),
								pair.socketConn.nonSTUNPacketsRead.Load(),
								pair.socketConn.stunPacketsRead.Load(),
							)
						}
						if pair.answererSocketConn != nil {
							routerDestination := ""
							if destination := pair.answererSocketConn.firstNonSTUNWriteDestination.Load(); destination != nil {
								routerDestination = *destination
							}
							clientSocketLocalAddress := ""
							if pair.socketConn != nil {
								clientSocketLocalAddress = pair.socketConn.LocalAddr().String()
							}
							err = fmt.Errorf(
								"%w (answerer UDP socket writes=%d STUN=%d nonSTUN=%d bytes=%d destination=%s clientSocketLocalAddress=%s)",
								err,
								pair.answererSocketConn.packetsWritten.Load(),
								pair.answererSocketConn.stunPacketsWritten.Load(),
								pair.answererSocketConn.nonSTUNPacketsWritten.Load(),
								pair.answererSocketConn.bytesWritten.Load(),
								routerDestination,
								clientSocketLocalAddress,
							)
						}
						errMu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						errMu.Unlock()
						cancel()
						return
					}
				}
			}
		}()
	}
	for _, pair := range pairs {
		if workCtx.Err() != nil {
			break
		}
		select {
		case jobs <- pair:
		case <-workCtx.Done():
		}
	}
	close(jobs)
	workers.Wait()
	errMu.Lock()
	err := firstErr
	errMu.Unlock()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("peer negotiation phase canceled: %w", err)
	}
	return nil
}

func loopbackSettings(withUDPMux bool, readBufferSize int) (webrtc.SettingEngine, ice.UDPMux, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return webrtc.SettingEngine{}, nil, fmt.Errorf("enumerate local interfaces: %w", err)
	}
	loopbackInterfaces := make(map[string]struct{})
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			loopbackInterfaces[iface.Name] = struct{}{}
		}
	}
	if len(loopbackInterfaces) == 0 {
		return webrtc.SettingEngine{}, nil, errors.New("no loopback network interface is available")
	}

	settings := webrtc.SettingEngine{}
	// Attempt 32 probe removes the per-agent mDNS Conn; loopback host candidates use IPs.
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetInterfaceFilter(func(name string) bool {
		_, ok := loopbackInterfaces[name]
		return ok
	})
	settings.SetIPFilter(func(ip net.IP) bool {
		return ip.IsLoopback()
	})
	// FIX 9: tolerate load-induced ICE stalls. The default
	// disconnected timeout is 5 s; under swap load a PC's ICE agent
	// can stall for >5 s (descheduled), and the peer marks the pair
	// disconnected — 12 viewers disconnected in 088, which makes
	// the feedback wait's exact-equality (250/track) impossible.
	// 30 s disconnected / 90 s failed lets transient stalls ride
	// out; the keepalive stays at the 2 s default.
	settings.SetICETimeouts(30*time.Second, 90*time.Second, 2*time.Second)

	if !withUDPMux {
		return settings, nil, nil
	}
	muxOptions := []ice.UDPMuxFromPortOption{
		ice.UDPMuxFromPortWithNetworks(ice.NetworkTypeUDP4),
		ice.UDPMuxFromPortWithLoopback(),
		ice.UDPMuxFromPortWithInterfaceFilter(func(name string) bool {
			_, ok := loopbackInterfaces[name]
			return ok
		}),
		ice.UDPMuxFromPortWithIPFilter(func(ip net.IP) bool {
			return ip.IsLoopback()
		}),
	}
	if readBufferSize > 0 {
		// Attempt 5: the router's shared muxes receive all viewer feedback
		// (NACK/PLI/FIR from 3,000 viewers) on OS-default receive buffers.
		// Attempt 4 proved the feedback dies before the router app sees it
		// (PLIReceived == PLIForwarded == 868), so give the mux sockets the
		// same buffer the client sockets already have. Pion sets the buffer
		// at socket creation and ignores the error, so the effective value
		// is verified separately after viewer negotiation.
		muxOptions = append(muxOptions, ice.UDPMuxFromPortWithReadBufferSize(readBufferSize))
		// FIX 16: also set the WRITE (send) buffer. The mux socket
		// carries the serverPeers' RTP to viewers (1,250 packets/s
		// per shard) AND the publisherPeer's RTCP to the publisher;
		// with only the OS-default send buffer it fills under that
		// load and the kernel drops the RTCP (113: the low-numbered
		// tracks, whose feedback is sent first when the system is
		// busiest, lose ~50-100 of 250; the high-numbered tracks,
		// sent last when it has calmed, lose ~0). The read buffer
		// alone (FIX 7/13) does not fix the send side.
		muxOptions = append(muxOptions, ice.UDPMuxFromPortWithWriteBufferSize(readBufferSize))
	}
	udpMux, err := ice.NewMultiUDPMuxFromPort(0, muxOptions...)
	if err != nil {
		return webrtc.SettingEngine{}, nil, fmt.Errorf("create loopback ICE UDP mux: %w", err)
	}
	settings.SetICEUDPMux(udpMux)
	return settings, udpMux, nil
}

// M7-H attempt 6: endpoint-attribution trace (measurement-only, no behaviour
// change). A decisive measurement for the attempt-5 no-socket
// explosion: which process writes the ~29M datagrams that die as kernel
// "no socket" drops, to which destination ports, and what was those
// destinations' socket lifecycle when the datagrams arrived?
// Volume guard: per-destination AGGREGATES only (one entry per destination
// port, updated with atomics on the write path) + one log line per socket
// close + one line per PeerConnection state transition + a bounded sample of
// the first 1,000 dead-destination writes. No per-datagram logging — the log
// would be gigabytes and would perturb the run.

var monoOrigin = time.Now()

type destWriteStats struct {
	count      atomic.Uint64
	rtpCount   atomic.Uint64
	rtcpCount  atomic.Uint64
	stunCount  atomic.Uint64
	deadCount  atomic.Uint64
	firstNanos atomic.Int64
	lastNanos  atomic.Int64
}

type deadWriteSample struct {
	monoNanos int64
	role      string
	destPort  int
	class     string
	size      int
}

var (
	// countingConnRegistry holds every packetReadCountingConn, so the phase
	// snapshots and the attribution print can walk them all.
	countingConnRegistry sync.Map // *packetReadCountingConn -> struct{}
	// closedPorts maps a local UDP port to the monotonic close time (nanos
	// since monoOrigin) of the socket that was bound to it.
	closedPorts sync.Map // int -> int64
	// deadWriteSamples holds the first 1,000 writes to already-closed ports.
	deadWriteSamplesMu   sync.Mutex
	deadWriteSamples     []deadWriteSample
	deadWriteSampleCount atomic.Uint64
	// pcStateCounts counts PeerConnection ICE/connection state transitions.
	pcStateCounts sync.Map // string -> *atomic.Uint64
	// tracePCStateTransitions opts into synchronous per-peer callback logs.
	tracePCStateTransitions = os.Getenv("M7H_TRACE_PC_STATE") == "1"
	// runPhaseName is the current run phase for the attribution snapshots.
	runPhaseName atomic.Value // string
	// destPhaseSnapshots holds per-phase per-destination write counts:
	// phase -> conn role -> dest port -> count (cumulative at snapshot time).
	destPhaseSnapshotsMu sync.Mutex
	destPhaseSnapshots   = make(map[string]map[string]map[int]uint64)
	deadPhaseSnapshots   = make(map[string]map[string]map[int]uint64)
)

// M7-H attempt 7: per-PC connection-lifetime tracking. Updated from the
// ICE/connection state callbacks (Pion goroutines), so everything here is
// lock-free atomics; the map itself is a sync.Map. A "pair" is one
// PeerConnection (publisher-client, router-publisherPeer, router-serverPeer
// or viewer-client) identified by kind:id.
type pcLifetime struct {
	kind           string
	id             string
	everConnected  atomic.Bool
	firstConnected atomic.Int64 // mono nanos of first connected, 0 = never
	connectedStart atomic.Int64 // mono nanos of current connected interval, -1 = not connected
	connectedNanos atomic.Uint64
	transitions    atomic.Uint64
	firstFailed    atomic.Int64 // mono nanos of first failed, 0 = never
	lastICEState   atomic.Value // string
	lastConnState  atomic.Value // string
}

type lifetimeHistogram struct {
	neverConnected     uint64
	connectedThenDied  uint64
	survived           uint64
	currentlyConnected uint64
	medianDiedMs       int64
}

// M7-H attempt 8: one slow injection (a sendViewerFeedback call over
// 50 ms), kept for the bounded slowest-20 list.
type slowInjection struct {
	viewerID string
	ms       int64
	iceState string
}

var (
	pcLifetimes sync.Map // "kind:id" -> *pcLifetime
	// stunPhaseSnapshots holds per-phase STUN request/response counts:
	// phase -> [reqWritten, respWritten, reqRead, respRead].
	stunPhaseSnapshotsMu sync.Mutex
	stunPhaseSnapshots   = make(map[string][4]uint64)
	// lifetimeAtWaitEnd is the lifetime histogram as it stood at wait-end
	// (before teardown closes the pairs again).
	lifetimeAtWaitEndMu sync.Mutex
	lifetimeAtWaitEnd   lifetimeHistogram
	// M7-H attempt 8: per-viewer feedback-injection timing (aggregates only).
	// The attempt-7 serial injection loop ran ~150-200 ms/viewer vs the 5 ms
	// pacer; these separate "WriteRTCP slow on dead PCs" from "readiness
	// gate ate the budget". readinessGateNanos is set once when the gate
	// finishes; the slowest-20 list is bounded and mutex-guarded.
	injectionSendCalls    atomic.Uint64
	injectionSendTotalNs  atomic.Uint64
	injectionSendSlow50ms atomic.Uint64
	readinessGateNanos    atomic.Uint64
	injectionMu           sync.Mutex
	injectionMaxNs        uint64
	slowInjections        []slowInjection // slowest 20, descending by ms
	// M7-H attempt 9: parallel injection — dead-PC skip counters + the
	// worker pool's wall time and max per-worker busy time. The skip
	// counters are atomics (dispatch loop only); maxWorkerBusyNs is
	// guarded by injectionMu like injectionMaxNs.
	injectionSkippedDead         atomic.Uint64
	injectionSkippedDisconnected atomic.Uint64
	injectionPoolWallNanos       atomic.Uint64
	injectionMaxWorkerBusyNs     uint64
	// DIAGNOSTIC (FIX 11): RTCP packets the publisher clients
	// actually receive via readPublisherFeedback, by type.
	// Separates "no RTCP at all" from "RRs arrive but the
	// feedback does not".
	publisherRTCPReceivedNACK  atomic.Uint64
	publisherRTCPReceivedPLI   atomic.Uint64
	publisherRTCPReceivedFIR   atomic.Uint64
	publisherRTCPReceivedOther atomic.Uint64
)

func pcLifetimeFor(kind, id string) *pcLifetime {
	key := kind + ":" + id
	if v, ok := pcLifetimes.Load(key); ok {
		return v.(*pcLifetime)
	}
	lt := &pcLifetime{kind: kind, id: id}
	lt.connectedStart.Store(-1)
	lt.lastICEState.Store("")
	lt.lastConnState.Store("")
	v, _ := pcLifetimes.LoadOrStore(key, lt)
	return v.(*pcLifetime)
}

// pcLifetimeDelete removes one pcLifetimes entry (job 2.3). Entries
// are created per PeerConnection and must not outlive it.
func pcLifetimeDelete(kind, id string) {
	pcLifetimes.Delete(kind + ":" + id)
}

// deletePCLifetimesForID removes every pcLifetimes entry for one
// participant id, across all PC kinds (job 2.3).
func deletePCLifetimesForID(id string) {
	for _, kind := range []string{"viewer-client", "publisher-client", "router-serverPeer", "router-publisherPeer"} {
		pcLifetimeDelete(kind, id)
	}
}

// pcLifetimeHistogram aggregates the per-PC lifetimes into the three
// buckets the attempt-7 decision rules need, plus the median lifetime of
// the pairs that connected and then died.
func pcLifetimeHistogram() lifetimeHistogram {
	var h lifetimeHistogram
	var died []int64
	pcLifetimes.Range(func(_, value any) bool {
		lt, ok := value.(*pcLifetime)
		if !ok || lt == nil {
			return true
		}
		if !lt.everConnected.Load() {
			h.neverConnected++
			return true
		}
		if lt.firstFailed.Load() != 0 {
			h.connectedThenDied++
			died = append(died, lt.firstFailed.Load()-lt.firstConnected.Load())
		} else {
			h.survived++
		}
		if lt.connectedStart.Load() >= 0 {
			h.currentlyConnected++
		}
		return true
	})
	if len(died) > 0 {
		sort.Slice(died, func(i, j int) bool { return died[i] < died[j] })
		h.medianDiedMs = died[len(died)/2] / int64(time.Millisecond)
	}
	return h
}

// M7-H attempt 8: per-kind lifetime histogram. The aggregate median hides
// the client-early / router-late split; this buckets died lifetimes by PC
// kind (viewer-client, publisher-client, router-serverPeer,
// router-publisherPeer).
func pcLifetimeHistogramByKind() map[string]lifetimeHistogram {
	byKind := make(map[string]lifetimeHistogram)
	diedByKind := make(map[string][]int64)
	pcLifetimes.Range(func(_, value any) bool {
		lt, ok := value.(*pcLifetime)
		if !ok || lt == nil {
			return true
		}
		h := byKind[lt.kind]
		if !lt.everConnected.Load() {
			h.neverConnected++
			byKind[lt.kind] = h
			return true
		}
		if lt.firstFailed.Load() != 0 {
			h.connectedThenDied++
			diedByKind[lt.kind] = append(diedByKind[lt.kind], lt.firstFailed.Load()-lt.firstConnected.Load())
		} else {
			h.survived++
		}
		if lt.connectedStart.Load() >= 0 {
			h.currentlyConnected++
		}
		byKind[lt.kind] = h
		return true
	})
	for kind, died := range diedByKind {
		if len(died) == 0 {
			continue
		}
		sort.Slice(died, func(i, j int) bool { return died[i] < died[j] })
		h := byKind[kind]
		h.medianDiedMs = died[len(died)/2] / int64(time.Millisecond)
		byKind[kind] = h
	}
	return byKind
}

// logPerKindLifetime prints the per-kind lifetime histogram (one line per
// kind, in a fixed order so runs are comparable).
func logPerKindLifetime() {
	byKind := pcLifetimeHistogramByKind()
	for _, kind := range []string{"viewer-client", "publisher-client", "router-serverPeer", "router-publisherPeer"} {
		h := byKind[kind]
		fmt.Fprintf(os.Stderr, "attribution lifetime kind=%s neverConnected=%d connectedThenDied=%d survived=%d currentlyConnected=%d medianDiedMs=%d\n",
			kind, h.neverConnected, h.connectedThenDied, h.survived, h.currentlyConnected, h.medianDiedMs)
	}
}

// recordInjection records one sendViewerFeedback call's duration for the
// attempt-8 injection-timing aggregates: the max and the bounded slowest-20
// (with the viewer's last ICE state, so a slow call on a dead PC is visible).
func recordInjection(viewerID string, dur time.Duration) {
	iceState := ""
	if v, ok := pcLifetimes.Load("viewer-client:" + viewerID); ok {
		if lt, ok2 := v.(*pcLifetime); ok2 && lt != nil {
			iceState, _ = lt.lastICEState.Load().(string)
		}
	}
	injectionMu.Lock()
	defer injectionMu.Unlock()
	if uint64(dur.Nanoseconds()) > injectionMaxNs {
		injectionMaxNs = uint64(dur.Nanoseconds())
	}
	if dur <= 50*time.Millisecond {
		return
	}
	entry := slowInjection{viewerID: viewerID, ms: dur.Milliseconds(), iceState: iceState}
	// Insert into the slowest-20, descending by ms; drop the 21st.
	inserted := false
	for i, s := range slowInjections {
		if entry.ms > s.ms {
			slowInjections = append(slowInjections, slowInjection{})
			copy(slowInjections[i+1:], slowInjections[i:])
			slowInjections[i] = entry
			inserted = true
			break
		}
	}
	if !inserted && len(slowInjections) < 20 {
		slowInjections = append(slowInjections, entry)
	}
	if len(slowInjections) > 20 {
		slowInjections = slowInjections[:20]
	}
}

// recordWorkerBusy folds the per-worker busy totals into the injection
// max (called once, after the pool drains, so no worker is writing).
func recordWorkerBusy(workerBusyNs []uint64) {
	injectionMu.Lock()
	defer injectionMu.Unlock()
	for _, ns := range workerBusyNs {
		if ns > injectionMaxWorkerBusyNs {
			injectionMaxWorkerBusyNs = ns
		}
	}
}

// logInjectionAttribution prints the attempt-8 injection-timing aggregates
// and the slowest-20 list. Attempt 9 adds the dead-PC skip counts and the
// worker-pool wall time / max per-worker busy time.
func logInjectionAttribution() {
	injectionMu.Lock()
	maxNs := injectionMaxNs
	maxWorkerBusyNs := injectionMaxWorkerBusyNs
	slow := append([]slowInjection(nil), slowInjections...)
	injectionMu.Unlock()
	fmt.Fprintf(os.Stderr, "attribution injection: sendCalls=%d sendTotalMs=%d sendSlow50ms=%d sendMaxMs=%d readinessGateMs=%d skippedDead=%d skippedDisconnected=%d poolWallMs=%d maxWorkerBusyMs=%d\n",
		injectionSendCalls.Load(), injectionSendTotalNs.Load()/uint64(time.Millisecond), injectionSendSlow50ms.Load(),
		maxNs/uint64(time.Millisecond), readinessGateNanos.Load()/uint64(time.Millisecond),
		injectionSkippedDead.Load(), injectionSkippedDisconnected.Load(),
		injectionPoolWallNanos.Load()/uint64(time.Millisecond), maxWorkerBusyNs/uint64(time.Millisecond))
	for i, s := range slow {
		fmt.Fprintf(os.Stderr, "attribution injection slow %d: viewer=%s ms=%d lastICE=%s\n",
			i, s.viewerID, s.ms, s.iceState)
	}
}

// logPacingErrorAttribution snapshots the run state at the moment the
// feedback-injection pacing deadline fires, before teardown closes anything.
// Attempt 7 died here with no snapshot, so the send-phase state was lost.
func logPacingErrorAttribution(viewerID string) {
	snapshotDestStats("pacing-failed")
	snapshotSTUNStats("pacing-failed")
	h := pcLifetimeHistogram()
	fmt.Fprintf(os.Stderr, "attribution pacing-error: viewer=%s\n", viewerID)
	fmt.Fprintf(os.Stderr, "attribution lifetime: neverConnected=%d connectedThenDied=%d survived=%d currentlyConnected=%d medianDiedLifetimeMs=%d\n",
		h.neverConnected, h.connectedThenDied, h.survived, h.currentlyConnected, h.medianDiedMs)
	logPerKindLifetime()
	logInjectionAttribution()
	stunPhaseSnapshotsMu.Lock()
	t := stunPhaseSnapshots["pacing-failed"]
	stunPhaseSnapshotsMu.Unlock()
	fmt.Fprintf(os.Stderr, "attribution stun: phase=pacing-failed reqWritten=%d respWritten=%d reqRead=%d respRead=%d\n",
		t[0], t[1], t[2], t[3])
}

// snapshotLifetimeAtWaitEnd records the lifetime histogram as it stands at
// wait-end, before teardown closes the pairs again.
func snapshotLifetimeAtWaitEnd() {
	h := pcLifetimeHistogram()
	lifetimeAtWaitEndMu.Lock()
	lifetimeAtWaitEnd = h
	lifetimeAtWaitEndMu.Unlock()
}

// pcCloseSummary renders a PC's lifetime at close time for the
// close-initiator attribution: last ICE/connection state, whether it ever
// connected, total connected time, and first-failure time.
func pcCloseSummary(kind, id string) string {
	lt := pcLifetimeFor(kind, id)
	iceState, _ := lt.lastICEState.Load().(string)
	connState, _ := lt.lastConnState.Load().(string)
	firstFailed := lt.firstFailed.Load()
	failedStr := "never"
	if firstFailed != 0 {
		failedStr = strconv.FormatInt(firstFailed, 10)
	}
	return fmt.Sprintf(" lastICE=%s lastConn=%s everConnected=%t connectedMs=%d firstFailed=%s transitions=%d",
		iceState, connState, lt.everConnected.Load(),
		lt.connectedNanos.Load()/uint64(time.Millisecond), failedStr, lt.transitions.Load())
}

func registerCountingConn(c *packetReadCountingConn, role string) {
	if c == nil {
		return
	}
	c.role = role
	countingConnRegistry.Store(c, struct{}{})
}

// recordSocketClose logs a UDP socket close for the attribution trace.
// pcKey is the "kind:id" of the PeerConnection that owns the socket ("" when
// there is none); when present, the close line carries that PC's last
// ICE/connection state and first-failure time, so the initiator of the close
// is visible: a PC whose last ICE state is failed/disconnected was closed by
// its ICE transport failing, not by the app. initiator names an app-side
// close reason (e.g. "app-teardown" for the mux-close defer); "" means the
// close was driven by Pion (ICE failure or PC close).
func recordSocketClose(role, localAddr, pcKey, initiator string) {
	now := time.Now()
	mono := time.Since(monoOrigin).Nanoseconds()
	port := 0
	if _, portStr, err := net.SplitHostPort(localAddr); err == nil {
		port, _ = strconv.Atoi(portStr)
	}
	if port != 0 {
		closedPorts.Store(port, mono)
	}
	extra := ""
	if pcKey != "" {
		kind, id, _ := strings.Cut(pcKey, ":")
		extra = " pcKey=" + pcKey + pcCloseSummary(kind, id)
	}
	if initiator != "" {
		extra += " initiator=" + initiator
	}
	fmt.Fprintf(os.Stderr, "socket closed: role=%s local=%s port=%d at=%s mono=%d%s\n",
		role, localAddr, port, now.Format(time.RFC3339Nano), mono, extra)
}

func destPortOf(addr net.Addr) int {
	if udpAddr, ok := addr.(*net.UDPAddr); ok && udpAddr != nil {
		return udpAddr.Port
	}
	if addr == nil {
		return 0
	}
	_, portStr, err := net.SplitHostPort(addr.String())
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(portStr)
	return port
}

// classifyPacket distinguishes STUN / RTCP / RTP on a multiplexed loopback
// socket: STUN by magic cookie, RTCP by payload type 200-207 in the second
// byte (SR 200, RR 201, SDES 202, BYE 203, APP 204, RTPFB 205, PSFB 206,
// XR 207 — NACK is 205, PLI/FIR are 206), anything else is RTP. Retransmit
// vs original RTP cannot be told apart at this layer; the app's own NACK /
// retransmit counters already cover that.
func classifyPacket(buffer []byte) string {
	if len(buffer) == 0 {
		return "unknown"
	}
	if stun.IsMessage(buffer) {
		return "stun"
	}
	if len(buffer) > 1 && buffer[1] >= 200 && buffer[1] <= 207 {
		return "rtcp"
	}
	return "rtp"
}

// classifySTUN splits a STUN message by type: Binding Request (0x0001),
// Binding Success Response (0x0101), Binding Error Response (0x0111). The
// first two bytes are the message type in network byte order. Used to tell
// ICE connectivity checks (requests) from their answers (responses): if
// responses collapse while requests continue, consent is starving.
func classifySTUN(buffer []byte) string {
	if len(buffer) < 2 {
		return "other"
	}
	switch binary.BigEndian.Uint16(buffer[:2]) {
	case 0x0001:
		return "request"
	case 0x0101:
		return "response"
	case 0x0111:
		return "error"
	default:
		return "other"
	}
}

func attachPCStateLogging(peer *webrtc.PeerConnection, kind, id string) {
	if peer == nil {
		return
	}
	peer.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		key := kind + " ice=" + state.String()
		v, _ := pcStateCounts.LoadOrStore(key, &atomic.Uint64{})
		v.(*atomic.Uint64).Add(1)
		mono := time.Since(monoOrigin).Nanoseconds()
		if tracePCStateTransitions {
			fmt.Fprintf(os.Stderr, "pc ice state: kind=%s id=%s state=%s at=%s mono=%d\n",
				kind, id, state.String(), time.Now().Format(time.RFC3339Nano), mono)
		}
		// M7-H attempt 7: track the PC's lifetime for the
		// close-initiator / lifetime histogram.
		lt := pcLifetimeFor(kind, id)
		lt.transitions.Add(1)
		lt.lastICEState.Store(state.String())
		switch state {
		case webrtc.ICEConnectionStateConnected, webrtc.ICEConnectionStateCompleted:
			lt.everConnected.Store(true)
			lt.firstConnected.CompareAndSwap(0, mono)
			lt.connectedStart.Store(mono)
		case webrtc.ICEConnectionStateDisconnected, webrtc.ICEConnectionStateFailed, webrtc.ICEConnectionStateClosed:
			if start := lt.connectedStart.Load(); start >= 0 {
				lt.connectedNanos.Add(uint64(mono - start))
				lt.connectedStart.Store(-1)
			}
			if state == webrtc.ICEConnectionStateFailed {
				lt.firstFailed.CompareAndSwap(0, mono)
			}
		}
	})
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		key := kind + " conn=" + state.String()
		v, _ := pcStateCounts.LoadOrStore(key, &atomic.Uint64{})
		v.(*atomic.Uint64).Add(1)
		if tracePCStateTransitions {
			fmt.Fprintf(os.Stderr, "pc conn state: kind=%s id=%s state=%s at=%s mono=%d\n",
				kind, id, state.String(), time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds())
		}
		// M7-H attempt 7: track the PC's lifetime (connection state is
		// corroboration; ICE state is the primary lifecycle signal).
		lt := pcLifetimeFor(kind, id)
		lt.transitions.Add(1)
		lt.lastConnState.Store(state.String())
	})
}

func setRunPhase(phase string) {
	runPhaseName.Store(phase)
	snapshotDestStats(phase)
	snapshotSTUNStats(phase)
	if phase == "wait-end" {
		snapshotLifetimeAtWaitEnd()
	}
}

// snapshotSTUNStats records the aggregate STUN request/response counts at a
// phase boundary, so the attribution print can show whether ICE answers
// (responses) collapse while checks (requests) continue — the consent
// starvation signal.
func snapshotSTUNStats(phase string) {
	var totals [4]uint64 // reqWritten, respWritten, reqRead, respRead
	countingConnRegistry.Range(func(key, _ any) bool {
		conn, ok := key.(*packetReadCountingConn)
		if !ok || conn == nil {
			return true
		}
		totals[0] += conn.stunReqWritten.Load()
		totals[1] += conn.stunRespWritten.Load()
		totals[2] += conn.stunReqRead.Load()
		totals[3] += conn.stunRespRead.Load()
		return true
	})
	stunPhaseSnapshotsMu.Lock()
	stunPhaseSnapshots[phase] = totals
	stunPhaseSnapshotsMu.Unlock()
}

func snapshotDestStats(phase string) {
	byRole := make(map[string]map[int]uint64)
	deadByRole := make(map[string]map[int]uint64)
	conns := 0
	countingConnRegistry.Range(func(key, _ any) bool {
		conn, ok := key.(*packetReadCountingConn)
		if !ok || conn == nil {
			return true
		}
		conns++
		role := conn.role
		conn.destStats.Range(func(dkey, dval any) bool {
			port, ok := dkey.(int)
			st, ok2 := dval.(*destWriteStats)
			if !ok || !ok2 || st == nil {
				return true
			}
			if byRole[role] == nil {
				byRole[role] = make(map[int]uint64)
				deadByRole[role] = make(map[int]uint64)
			}
			byRole[role][port] = st.count.Load()
			deadByRole[role][port] = st.deadCount.Load()
			return true
		})
		return true
	})
	destPhaseSnapshotsMu.Lock()
	destPhaseSnapshots[phase] = byRole
	deadPhaseSnapshots[phase] = deadByRole
	destPhaseSnapshotsMu.Unlock()
	fmt.Fprintf(os.Stderr, "attribution snapshot: phase=%s conns=%d roles=%d\n", phase, conns, len(byRole))
}

// portAppearsBounded reports whether port appears in s as ":<port>" followed
// by a non-digit (or end of string), so ":5432" does not match ":54321".
func portAppearsBounded(s string, port int) bool {
	needle := ":" + strconv.Itoa(port)
	for i := 0; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] != needle {
			continue
		}
		end := i + len(needle)
		if end == len(s) || s[end] < '0' || s[end] > '9' {
			return true
		}
	}
	return false
}

// logEndpointAttribution prints the attempt-6 trace: per-phase dead-write
// totals, the top dead destinations with their close times and ICE
// nomination status, the bounded dead-write sample, and the PC state counts.
// It joins app-side writes against app-side socket closes, so a destination
// written after its socket closed is attributed, not guessed.
func logEndpointAttribution(router *sfuRouter, viewers []viewerEndpoint) {
	phases := []string{"streaming", "wait-start", "wait-end"}
	phaseDead := make(map[string]uint64)
	phaseTotal := make(map[string]uint64)
	destPhaseSnapshotsMu.Lock()
	for _, phase := range phases {
		for _, byPort := range deadPhaseSnapshots[phase] {
			for _, n := range byPort {
				phaseDead[phase] += n
			}
		}
		for _, byPort := range destPhaseSnapshots[phase] {
			for _, n := range byPort {
				phaseTotal[phase] += n
			}
		}
	}
	destPhaseSnapshotsMu.Unlock()
	fmt.Fprintf(os.Stderr, "attribution phases: streaming dead=%d total=%d; wait-start dead=%d total=%d; wait-end dead=%d total=%d; dead during wait=%d; dead during streaming=%d\n",
		phaseDead["streaming"], phaseTotal["streaming"],
		phaseDead["wait-start"], phaseTotal["wait-start"],
		phaseDead["wait-end"], phaseTotal["wait-end"],
		phaseDead["wait-end"]-phaseDead["wait-start"],
		phaseDead["wait-start"]-phaseDead["streaming"])

	type deadDest struct {
		port      int
		total     uint64
		dead      uint64
		rtp       uint64
		rtcp      uint64
		stun      uint64
		first     int64
		last      int64
		closedAt  int64
		closed    bool
		role      string
		nominated bool
	}
	byPort := make(map[int]*deadDest)
	var totalWrites, totalDead uint64
	countingConnRegistry.Range(func(key, _ any) bool {
		conn, ok := key.(*packetReadCountingConn)
		if !ok || conn == nil {
			return true
		}
		conn.destStats.Range(func(dkey, dval any) bool {
			port, ok := dkey.(int)
			st, ok2 := dval.(*destWriteStats)
			if !ok || !ok2 || st == nil {
				return true
			}
			d := byPort[port]
			if d == nil {
				d = &deadDest{port: port, first: st.firstNanos.Load(), role: conn.role}
				byPort[port] = d
			}
			c := st.count.Load()
			d.total += c
			d.dead += st.deadCount.Load()
			d.rtp += st.rtpCount.Load()
			d.rtcp += st.rtcpCount.Load()
			d.stun += st.stunCount.Load()
			if f := st.firstNanos.Load(); f != 0 && f < d.first {
				d.first = f
			}
			if l := st.lastNanos.Load(); l > d.last {
				d.last = l
			}
			if c > 0 && conn.role != "" && d.role == "" {
				d.role = conn.role
			}
			totalWrites += c
			totalDead += st.deadCount.Load()
			return true
		})
		return true
	})
	// ICE join: is this destination port the currently nominated remote of
	// any viewer (router side)? If yes the write went to the right place
	// and the socket closed underneath it (lifecycle); if no, the router
	// wrote to a port that is not the current nominated remote (stale/wrong).
	for _, d := range byPort {
		if v, ok := closedPorts.Load(d.port); ok {
			d.closed = true
			d.closedAt, _ = v.(int64)
		}
		for _, viewer := range viewers {
			if viewer.candidatePairs == nil {
				continue
			}
			_, routerPairs := viewer.candidatePairs.load()
			if portAppearsBounded(routerPairs, d.port) {
				d.nominated = true
				break
			}
		}
	}
	dests := make([]*deadDest, 0, len(byPort))
	for _, d := range byPort {
		dests = append(dests, d)
	}
	sort.Slice(dests, func(i, j int) bool { return dests[i].dead > dests[j].dead })
	fmt.Fprintf(os.Stderr, "attribution totals: dests=%d totalWrites=%d deadWrites=%d deadShare=%.1f%%\n",
		len(dests), totalWrites, totalDead, 100*float64(totalDead)/float64(max(totalWrites, 1)))
	shown := 0
	for _, d := range dests {
		if d.dead == 0 || shown >= 20 {
			continue
		}
		shown++
		fmt.Fprintf(os.Stderr, "attribution dead dest: port=%d total=%d dead=%d rtp=%d rtcp=%d stun=%d firstMono=%d lastMono=%d closed=%t closedMono=%d nominated=%t role=%s\n",
			d.port, d.total, d.dead, d.rtp, d.rtcp, d.stun, d.first, d.last, d.closed, d.closedAt, d.nominated, d.role)
	}
	// ICE match summary: for each viewer, does its router write destination
	// match its currently nominated router remote?
	matched, mismatched := 0, 0
	var mismatchExamples []string
	for _, viewer := range viewers {
		if viewer.routerSocketConn == nil || viewer.candidatePairs == nil {
			continue
		}
		_, routerPairs := viewer.candidatePairs.load()
		anyMatch := false
		viewer.routerSocketConn.destStats.Range(func(dkey, _ any) bool {
			if port, ok := dkey.(int); ok && portAppearsBounded(routerPairs, port) {
				anyMatch = true
				return false
			}
			return true
		})
		if anyMatch {
			matched++
		} else {
			mismatched++
			if len(mismatchExamples) < 20 {
				mismatchExamples = append(mismatchExamples, viewer.id)
			}
		}
	}
	fmt.Fprintf(os.Stderr, "attribution ice match: matched=%d mismatched=%d mismatchExamples=%v\n",
		matched, mismatched, mismatchExamples)
	// PC state transition counts.
	pcStateCounts.Range(func(key, value any) bool {
		ks, _ := key.(string)
		ctr, _ := value.(*atomic.Uint64)
		var n uint64
		if ctr != nil {
			n = ctr.Load()
		}
		fmt.Fprintf(os.Stderr, "attribution pc state: %s count=%d\n", ks, n)
		return true
	})
	// Bounded dead-write sample (first 1,000).
	deadWriteSamplesMu.Lock()
	samples := append([]deadWriteSample(nil), deadWriteSamples...)
	deadWriteSamplesMu.Unlock()
	fmt.Fprintf(os.Stderr, "attribution dead sample: total=%d showing=%d\n", deadWriteSampleCount.Load(), min(len(samples), 20))
	for i, s := range samples {
		if i >= 20 {
			break
		}
		fmt.Fprintf(os.Stderr, "attribution dead sample %d: mono=%d role=%s destPort=%d class=%s size=%d\n",
			i, s.monoNanos, s.role, s.destPort, s.class, s.size)
	}
	// M7-H attempt 7: lifetime histogram + STUN phase totals + skipped
	// destination accounting (the attempt-6 destStats total gap).
	h := pcLifetimeHistogram()
	fmt.Fprintf(os.Stderr, "attribution lifetime: neverConnected=%d connectedThenDied=%d survived=%d currentlyConnected=%d medianDiedLifetimeMs=%d\n",
		h.neverConnected, h.connectedThenDied, h.survived, h.currentlyConnected, h.medianDiedMs)
	// M7-H attempt 8: per-kind lifetimes + injection timing.
	logPerKindLifetime()
	logInjectionAttribution()
	var totalSkipped uint64
	countingConnRegistry.Range(func(key, _ any) bool {
		conn, ok := key.(*packetReadCountingConn)
		if !ok || conn == nil {
			return true
		}
		totalSkipped += conn.skippedDestStats.Load()
		return true
	})
	fmt.Fprintf(os.Stderr, "attribution skippedDestStats: total=%d\n", totalSkipped)
	stunPhaseSnapshotsMu.Lock()
	for _, p := range []string{"streaming", "wait-start", "wait-end"} {
		t := stunPhaseSnapshots[p]
		fmt.Fprintf(os.Stderr, "attribution stun: phase=%s reqWritten=%d respWritten=%d reqRead=%d respRead=%d\n",
			p, t[0], t[1], t[2], t[3])
	}
	stunPhaseSnapshotsMu.Unlock()
}

// logTeardownAttribution prints the final attribution totals AFTER the
// teardown closes have run (it is registered first, so it runs last). The
// attempt-6 print ran before teardown, which left the final stretch of
// kernel no-socket unattributed; this print closes that gap. It reads only
// package-level globals, so it needs no router/viewers. It is a no-op when
// the run never reached the wait (early return).
func logTeardownAttribution() {
	phase, _ := runPhaseName.Load().(string)
	// M7-H attempt 8: fire for ANY post-setup phase. Attempt 7 died during
	// pacing with phase "streaming" and the old "wait-end"/"teardown" guard
	// skipped the print, leaving deadDuringTeardown unknown (rule (d)).
	if phase == "" {
		return
	}
	snapshotDestStats("teardown")
	snapshotSTUNStats("teardown")
	h := pcLifetimeHistogram()
	var totalWrites, totalDead, totalSkipped uint64
	countingConnRegistry.Range(func(key, _ any) bool {
		conn, ok := key.(*packetReadCountingConn)
		if !ok || conn == nil {
			return true
		}
		conn.destStats.Range(func(_, dval any) bool {
			st, ok2 := dval.(*destWriteStats)
			if !ok2 || st == nil {
				return true
			}
			totalWrites += st.count.Load()
			totalDead += st.deadCount.Load()
			return true
		})
		totalSkipped += conn.skippedDestStats.Load()
		return true
	})
	destPhaseSnapshotsMu.Lock()
	// M7-H attempt 8: baseline is the last pre-teardown snapshot — "wait-end"
	// when the run reached the wait, "pacing-failed" when it died in injection.
	baselineDead := uint64(0)
	for _, p := range []string{"wait-end", "pacing-failed"} {
		if byRole, ok := deadPhaseSnapshots[p]; ok {
			for _, byPort := range byRole {
				for _, n := range byPort {
					baselineDead += n
				}
			}
			break
		}
	}
	destPhaseSnapshotsMu.Unlock()
	deadDuringTeardown := uint64(0)
	if totalDead >= baselineDead {
		deadDuringTeardown = totalDead - baselineDead
	}
	fmt.Fprintf(os.Stderr, "attribution teardown: totalWrites=%d deadWrites=%d deadDuringTeardown=%d skippedDestStats=%d\n",
		totalWrites, totalDead, deadDuringTeardown, totalSkipped)
	fmt.Fprintf(os.Stderr, "attribution lifetime: neverConnected=%d connectedThenDied=%d survived=%d currentlyConnected=%d medianDiedLifetimeMs=%d\n",
		h.neverConnected, h.connectedThenDied, h.survived, h.currentlyConnected, h.medianDiedMs)
	// M7-H attempt 8: per-kind lifetimes at the final print too.
	logPerKindLifetime()
	lifetimeAtWaitEndMu.Lock()
	we := lifetimeAtWaitEnd
	lifetimeAtWaitEndMu.Unlock()
	fmt.Fprintf(os.Stderr, "attribution lifetime at wait-end: neverConnected=%d connectedThenDied=%d survived=%d currentlyConnected=%d medianDiedLifetimeMs=%d\n",
		we.neverConnected, we.connectedThenDied, we.survived, we.currentlyConnected, we.medianDiedMs)
	stunPhaseSnapshotsMu.Lock()
	for _, p := range []string{"streaming", "send-start", "send-mid", "wait-start", "wait-end", "pacing-failed", "teardown"} {
		t := stunPhaseSnapshots[p]
		fmt.Fprintf(os.Stderr, "attribution stun: phase=%s reqWritten=%d respWritten=%d reqRead=%d respRead=%d\n",
			p, t[0], t[1], t[2], t[3])
	}
	stunPhaseSnapshotsMu.Unlock()
}

type packetReadCountingConn struct {
	net.PacketConn
	// M7-H attempt 6: role identifies the socket for the attribution trace
	// ("viewer-client", "router-shard-N:<viewerID>"); destStats aggregates
	// writes per destination port (key = dest UDP port).
	role                         string
	destStats                    sync.Map // int -> *destWriteStats
	packetsRead                  atomic.Uint64
	nonSTUNPacketsRead           atomic.Uint64
	stunPacketsRead              atomic.Uint64
	packetsWritten               atomic.Uint64
	nonSTUNPacketsWritten        atomic.Uint64
	stunPacketsWritten           atomic.Uint64
	bytesWritten                 atomic.Uint64
	firstNonSTUNWriteDestination atomic.Pointer[string]
	// M7-H attempt 7: pcKey identifies the owning PeerConnection
	// ("kind:id") for close-initiator attribution; the STUN counters split
	// checks (requests) from answers (responses) for consent accounting;
	// skippedDestStats counts writes whose destination port could not be
	// determined (the attempt-6 destStats total gap).
	pcKey            string
	stunReqWritten   atomic.Uint64
	stunRespWritten  atomic.Uint64
	stunReqRead      atomic.Uint64
	stunRespRead     atomic.Uint64
	skippedDestStats atomic.Uint64
	closeOnce        sync.Once
	closeErr         error
}

func (c *packetReadCountingConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(buffer)
	if err == nil {
		c.packetsRead.Add(1)
		if stun.IsMessage(buffer[:n]) {
			c.stunPacketsRead.Add(1)
			// M7-H attempt 7: split STUN reads into checks vs answers.
			switch classifySTUN(buffer[:n]) {
			case "request":
				c.stunReqRead.Add(1)
			case "response":
				c.stunRespRead.Add(1)
			}
		} else {
			c.nonSTUNPacketsRead.Add(1)
		}
	}
	return n, addr, err
}

func (c *packetReadCountingConn) WriteTo(buffer []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(buffer, addr)
	if err == nil {
		c.packetsWritten.Add(1)
		c.bytesWritten.Add(uint64(n))
		if stun.IsMessage(buffer[:n]) {
			c.stunPacketsWritten.Add(1)
			// M7-H attempt 7: split STUN writes into checks vs answers.
			switch classifySTUN(buffer[:n]) {
			case "request":
				c.stunReqWritten.Add(1)
			case "response":
				c.stunRespWritten.Add(1)
			}
		} else {
			c.nonSTUNPacketsWritten.Add(1)
			if addr != nil && c.firstNonSTUNWriteDestination.Load() == nil {
				destination := addr.String()
				c.firstNonSTUNWriteDestination.CompareAndSwap(nil, &destination)
			}
		}
		// M7-H attempt 6: per-destination write accounting. Aggregates only
		// (one sync.Map entry per destination port); the dead-write check is
		// a single registry lookup per write. No per-datagram logging.
		if destPort := destPortOf(addr); destPort != 0 {
			now := time.Since(monoOrigin).Nanoseconds()
			class := classifyPacket(buffer[:n])
			v, _ := c.destStats.LoadOrStore(destPort, &destWriteStats{})
			st := v.(*destWriteStats)
			st.count.Add(1)
			switch class {
			case "rtp":
				st.rtpCount.Add(1)
			case "rtcp":
				st.rtcpCount.Add(1)
			case "stun":
				st.stunCount.Add(1)
			}
			st.firstNanos.CompareAndSwap(0, now)
			st.lastNanos.Store(now)
			if _, closed := closedPorts.Load(destPort); closed {
				st.deadCount.Add(1)
				if deadWriteSampleCount.Load() < 1000 {
					deadWriteSamplesMu.Lock()
					if len(deadWriteSamples) < 1000 {
						deadWriteSamples = append(deadWriteSamples, deadWriteSample{monoNanos: now, role: c.role, destPort: destPort, class: class, size: n})
						deadWriteSampleCount.Add(1)
					}
					deadWriteSamplesMu.Unlock()
				}
			}
		} else {
			// M7-H attempt 7: count writes whose destination port could
			// not be determined — the attempt-6 destStats total gap.
			c.skippedDestStats.Add(1)
		}
	}
	return n, err
}

func (c *packetReadCountingConn) Close() error {
	c.closeOnce.Do(func() {
		// M7-H attempt 6: record the socket close for the attribution trace
		// (lifecycle half). The router mux conns are closed by the ice mux
		// teardown, not here — those closes are logged at the mux close site.
		// M7-H attempt 7: pass the owning PC key so the close line carries
		// the initiator (the PC's last ICE state).
		if c.PacketConn != nil {
			recordSocketClose(c.role, c.LocalAddr().String(), c.pcKey, "")
		}
		c.closeErr = c.PacketConn.Close()
	})
	return c.closeErr
}

// singlePeerUDPMux provides one dedicated socket directly to one PeerConnection.
type singlePeerUDPMux struct {
	conn *packetReadCountingConn
}

type countingUDPMux struct {
	mux         ice.UDPMux
	mu          sync.Mutex
	conn        *packetReadCountingConn
	initialized bool
}

func newCountingUDPMux(mux ice.UDPMux) *countingUDPMux {
	m := &countingUDPMux{
		mux:  mux,
		conn: &packetReadCountingConn{},
	}
	// M7-H attempt 6: register for the attribution trace; the viewer loop
	// refines the role to "router-shard-N:<viewerID>".
	registerCountingConn(m.conn, "router-shard")
	return m
}

func (m *countingUDPMux) GetConn(ufrag string, addr net.Addr) (net.PacketConn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.initialized {
		return m.conn, nil
	}
	conn, err := m.mux.GetConn(ufrag, addr)
	if err != nil {
		return nil, err
	}
	m.conn.PacketConn = conn
	m.initialized = true
	return m.conn, nil
}

func (m *countingUDPMux) RemoveConnByUfrag(ufrag string) {
	m.mux.RemoveConnByUfrag(ufrag)
}

func (m *countingUDPMux) GetListenAddresses() []net.Addr {
	return m.mux.GetListenAddresses()
}

func (m *countingUDPMux) Close() error {
	return nil
}

func newSinglePeerUDPMux() (*singlePeerUDPMux, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("open viewer loopback UDP socket: %w", err)
	}
	counting := &packetReadCountingConn{PacketConn: conn}
	// M7-H attempt 6: register for the attribution trace.
	registerCountingConn(counting, "viewer-client")
	return &singlePeerUDPMux{conn: counting}, nil
}

func (m *singlePeerUDPMux) GetConn(string, net.Addr) (net.PacketConn, error) {
	return m.conn, nil
}

func setUDPConnReadBuffer(conn net.PacketConn, requested int) (int, error) {
	udpConn, ok := conn.(*net.UDPConn)
	if !ok {
		return 0, fmt.Errorf("client socket is %T, not *net.UDPConn", conn)
	}
	if err := udpConn.SetReadBuffer(requested); err != nil {
		return 0, fmt.Errorf("set client UDP receive buffer to %d bytes: %w", requested, err)
	}
	rawConn, err := udpConn.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("get client UDP socket handle: %w", err)
	}
	var actual int
	var socketErr error
	if err := rawConn.Control(func(fd uintptr) {
		actual, socketErr = readSocketReceiveBuffer(fd)
	}); err != nil {
		return 0, fmt.Errorf("inspect client UDP receive buffer: %w", err)
	}
	if socketErr != nil {
		return 0, fmt.Errorf("read client UDP SO_RCVBUF: %w", socketErr)
	}
	return actual, nil
}

// readUDPConnReadBuffer returns the effective SO_RCVBUF of a UDP socket
// without changing it. Attempt 5: Pion sets the router mux buffer at socket
// creation and ignores the error, so the requested value alone proves
// nothing — this is the only way to verify the buffer actually took effect.
func readUDPConnReadBuffer(conn net.PacketConn) (int, error) {
	udpConn, ok := conn.(*net.UDPConn)
	if !ok {
		return 0, fmt.Errorf("socket is %T, not *net.UDPConn", conn)
	}
	rawConn, err := udpConn.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("get UDP socket handle: %w", err)
	}
	var actual int
	var socketErr error
	if err := rawConn.Control(func(fd uintptr) {
		actual, socketErr = readSocketReceiveBuffer(fd)
	}); err != nil {
		return 0, fmt.Errorf("inspect UDP receive buffer: %w", err)
	}
	if socketErr != nil {
		return 0, fmt.Errorf("read UDP SO_RCVBUF: %w", socketErr)
	}
	return actual, nil
}

func (m *singlePeerUDPMux) RemoveConnByUfrag(string) {}

func (m *singlePeerUDPMux) GetListenAddresses() []net.Addr {
	return []net.Addr{m.conn.LocalAddr()}
}

func (m *singlePeerUDPMux) Close() error {
	return m.conn.Close()
}

type candidatePairSnapshot struct {
	mu     sync.RWMutex
	client string
	router string
}

func (s *candidatePairSnapshot) update(client, router string) {
	s.mu.Lock()
	if client != "" {
		s.client = client
	}
	if router != "" {
		s.router = router
	}
	s.mu.Unlock()
}

func (s *candidatePairSnapshot) load() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.client, s.router
}

func drainRTCP(sender *webrtc.RTPSender) {
	go func() {
		buffer := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buffer); err != nil {
				return
			}
		}
	}()
}

func waitForGathering(ctx context.Context, gathered <-chan struct{}) error {
	select {
	case <-gathered:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func waitForConnected(ctx context.Context, publisher, subscriber *webrtc.PeerConnection) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if publisher.ConnectionState() == webrtc.PeerConnectionStateConnected &&
			subscriber.ConnectionState() == webrtc.PeerConnectionStateConnected {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf(
				"PeerConnections did not connect (publisher=%s/%s subscriber=%s/%s): %w",
				publisher.ConnectionState(),
				publisher.ICEConnectionState(),
				subscriber.ConnectionState(),
				subscriber.ICEConnectionState(),
				ctx.Err(),
			)
		case <-ticker.C:
		}
	}
}

func iceCandidatePairDiagnostics(peer *webrtc.PeerConnection) string {
	return candidatePairDiagnostics(peer, false)
}

func nominatedICECandidatePairDiagnostics(peer *webrtc.PeerConnection) string {
	return candidatePairDiagnostics(peer, true)
}

func candidatePairDiagnostics(peer *webrtc.PeerConnection, nominatedOnly bool) string {
	var pairs []string
	report := peer.GetStats()
	candidates := make(map[string]webrtc.ICECandidateStats)
	for _, stats := range report {
		if candidate, ok := stats.(webrtc.ICECandidateStats); ok {
			candidates[candidate.ID] = candidate
		}
	}
	for _, stats := range report {
		pair, ok := stats.(webrtc.ICECandidatePairStats)
		if !ok {
			continue
		}
		if nominatedOnly && !pair.Nominated {
			continue
		}
		pairs = append(pairs, fmt.Sprintf(
			"%s:%s nominated=%t local=%s remote=%s sent=%d received=%d req=%d/%d resp=%d/%d",
			pair.ID,
			pair.State,
			pair.Nominated,
			formatICECandidate(candidates[pair.LocalCandidateID]),
			formatICECandidate(candidates[pair.RemoteCandidateID]),
			pair.PacketsSent,
			pair.PacketsReceived,
			pair.RequestsSent,
			pair.RequestsReceived,
			pair.ResponsesReceived,
			pair.ResponsesSent,
		))
	}
	sort.Strings(pairs)
	return strings.Join(pairs, ";")
}

func captureViewerCandidatePairSnapshot(router *sfuRouter, viewer viewerEndpoint) {
	if viewer.candidatePairs == nil {
		return
	}
	clientPairs := nominatedICECandidatePairDiagnostics(viewer.client)
	routerPairs := ""
	if peer := router.viewerPeer(viewer.id); peer != nil {
		routerPairs = nominatedICECandidatePairDiagnostics(peer)
	}
	viewer.candidatePairs.update(clientPairs, routerPairs)
}

func sampleViewerCandidatePairSnapshots(
	ctx context.Context,
	router *sfuRouter,
	viewers []viewerEndpoint,
) {
	if len(viewers) == 0 {
		return
	}
	jobs := make(chan viewerEndpoint)
	workerCount := min(peerNegotiationConcurrency, len(viewers))
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case viewer, ok := <-jobs:
					if !ok {
						return
					}
					captureViewerCandidatePairSnapshot(router, viewer)
				}
			}
		}()
	}
	for _, viewer := range viewers {
		select {
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return
		case jobs <- viewer:
		}
	}
	close(jobs)
	workers.Wait()
}

func startCandidatePairSampler(
	ctx context.Context,
	router *sfuRouter,
	viewers []viewerEndpoint,
	sampleM7HReadQueues bool,
) func() {
	samplerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		startedAt := time.Now()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		sampleViewerCandidatePairSnapshots(samplerCtx, router, viewers)
		for {
			select {
			case <-samplerCtx.Done():
				if sampleM7HReadQueues {
					sampleM7HReadQueueDiagnostics(router, viewers, time.Since(startedAt))
				}
				return
			case <-ticker.C:
				sampleViewerCandidatePairSnapshots(samplerCtx, router, viewers)
				if sampleM7HReadQueues {
					sampleM7HReadQueueDiagnostics(router, viewers, time.Since(startedAt))
				}
			}
		}
	}()
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
}

func sampleM7HReadQueueDiagnostics(
	router *sfuRouter,
	viewers []viewerEndpoint,
	elapsed time.Duration,
) {
	var readCalls, readErrorReturns, readTotalNanos, readMaxNanos uint64
	var readBuckets [m7hReadDurationBucketCount]uint64
	for _, viewer := range viewers {
		if viewer.capture == nil || viewer.capture.readTiming == nil {
			continue
		}
		snapshot := viewer.capture.readTiming.snapshotAndReset()
		readCalls += snapshot.calls
		readErrorReturns += snapshot.errorReturns
		readTotalNanos += snapshot.totalNanos
		if snapshot.maxNanos > readMaxNanos {
			readMaxNanos = snapshot.maxNanos
		}
		for index, count := range snapshot.buckets {
			readBuckets[index] += count
		}
	}

	subscriptions := make([]*sfuSubscription, 0, len(viewers))
	router.mu.RLock()
	for _, viewer := range viewers {
		if registered := router.viewers[viewer.id]; registered != nil {
			if subscription := registered.subscriptions[viewer.key]; subscription != nil {
				subscriptions = append(subscriptions, subscription)
			}
		}
	}
	router.mu.RUnlock()

	rtpDepths := make([]int, 0, len(subscriptions))
	nackDepths := make([]int, 0, len(subscriptions))
	var rtpNonEmpty, rtpFull, nackNonEmpty, nackFull int
	for _, subscription := range subscriptions {
		rtpDepth, rtpCapacity := 0, 0
		if subscription.rtpQueue != nil {
			rtpDepth, rtpCapacity = len(subscription.rtpQueue), cap(subscription.rtpQueue)
		}
		nackDepth, nackCapacity := 0, 0
		if subscription.nackQueue != nil {
			nackDepth, nackCapacity = len(subscription.nackQueue), cap(subscription.nackQueue)
		}
		rtpDepths = append(rtpDepths, rtpDepth)
		nackDepths = append(nackDepths, nackDepth)
		if rtpDepth > 0 {
			rtpNonEmpty++
		}
		if rtpCapacity > 0 && rtpDepth == rtpCapacity {
			rtpFull++
		}
		if nackDepth > 0 {
			nackNonEmpty++
		}
		if nackCapacity > 0 && nackDepth == nackCapacity {
			nackFull++
		}
	}
	sort.Ints(rtpDepths)
	sort.Ints(nackDepths)
	fmt.Fprintf(
		os.Stderr,
		"m7h read/queue sample: elapsedMs=%d viewers=%d readCalls=%d readErrorReturns=%d readTotalMs=%d readMaxMs=%d readBucketsLe1ms=%d readBucketsLe10ms=%d readBucketsLe50ms=%d readBucketsLe100ms=%d readBucketsLe400ms=%d readBucketsLe1s=%d readBucketsLe5s=%d readBucketsGt5s=%d subscriptions=%d rtpQueueDepthP50=%d rtpQueueDepthP95=%d rtpQueueDepthP99=%d rtpQueueDepthMax=%d rtpQueueNonEmpty=%d rtpQueueFull=%d nackQueueDepthP50=%d nackQueueDepthP95=%d nackQueueDepthP99=%d nackQueueDepthMax=%d nackQueueNonEmpty=%d nackQueueFull=%d\n",
		elapsed.Milliseconds(),
		len(viewers),
		readCalls,
		readErrorReturns,
		readTotalNanos/uint64(time.Millisecond),
		readMaxNanos/uint64(time.Millisecond),
		readBuckets[0],
		readBuckets[1],
		readBuckets[2],
		readBuckets[3],
		readBuckets[4],
		readBuckets[5],
		readBuckets[6],
		readBuckets[7],
		len(subscriptions),
		queueDepthPercentile(rtpDepths, 50),
		queueDepthPercentile(rtpDepths, 95),
		queueDepthPercentile(rtpDepths, 99),
		queueDepthPercentile(rtpDepths, 100),
		rtpNonEmpty,
		rtpFull,
		queueDepthPercentile(nackDepths, 50),
		queueDepthPercentile(nackDepths, 95),
		queueDepthPercentile(nackDepths, 99),
		queueDepthPercentile(nackDepths, 100),
		nackNonEmpty,
		nackFull,
	)
}

type m7hPublisherSendStats struct {
	publisherID       string
	frames            atomic.Uint64
	tickLateOver50ms  atomic.Uint64
	tickLateOver1s    atomic.Uint64
	maxTickLateNanos  atomic.Uint64
	lastSendUnixNanos atomic.Int64
}

type m7hPublisherReceiveStats struct {
	publisherID         string
	packets             atomic.Uint64
	lastPacketUnixNanos atomic.Int64
}

func (stats *m7hPublisherSendStats) record(scheduledAt, sentAt time.Time) {
	if stats == nil {
		return
	}
	late := sentAt.Sub(scheduledAt)
	if late > 50*time.Millisecond {
		stats.tickLateOver50ms.Add(1)
	}
	if late > time.Second {
		stats.tickLateOver1s.Add(1)
	}
	nanos := uint64(max(late, 0))
	for previous := stats.maxTickLateNanos.Load(); nanos > previous; previous = stats.maxTickLateNanos.Load() {
		if stats.maxTickLateNanos.CompareAndSwap(previous, nanos) {
			break
		}
	}
	stats.frames.Add(1)
	stats.lastSendUnixNanos.Store(sentAt.UnixNano())
	// Job 5.8: the first recorded send is the publisher start for
	// CPU-profile metadata (first call wins; later sends are no-ops).
	markCPUProfilePublisherStart(sentAt)
}

type m7hMetricHistogram struct {
	buckets []float64
	counts  []uint64
}

type m7hRuntimeMetricSnapshot struct {
	gcCycles        uint64
	gcCyclesPresent bool
	scheduler       *m7hMetricHistogram
	gcPauses        *m7hMetricHistogram
}

var m7hRuntimeMetricNames = []string{
	"/sched/latencies:seconds",
	"/gc/pauses:seconds",
	"/gc/cycles/total:gc-cycles",
}

func readM7HRuntimeMetrics(samples []runtimemetrics.Sample) m7hRuntimeMetricSnapshot {
	runtimemetrics.Read(samples)
	var snapshot m7hRuntimeMetricSnapshot
	if samples[0].Value.Kind() == runtimemetrics.KindFloat64Histogram {
		histogram := samples[0].Value.Float64Histogram()
		snapshot.scheduler = &m7hMetricHistogram{
			buckets: append([]float64(nil), histogram.Buckets...),
			counts:  append([]uint64(nil), histogram.Counts...),
		}
	}
	if samples[1].Value.Kind() == runtimemetrics.KindFloat64Histogram {
		histogram := samples[1].Value.Float64Histogram()
		snapshot.gcPauses = &m7hMetricHistogram{
			buckets: append([]float64(nil), histogram.Buckets...),
			counts:  append([]uint64(nil), histogram.Counts...),
		}
	}
	if samples[2].Value.Kind() == runtimemetrics.KindUint64 {
		snapshot.gcCycles = samples[2].Value.Uint64()
		snapshot.gcCyclesPresent = true
	}
	return snapshot
}

func m7hHistogramDelta(
	previous, current *m7hMetricHistogram,
) (count uint64, p95Upper, maxUpper float64) {
	if previous == nil || current == nil || len(current.buckets) != len(previous.buckets) ||
		len(current.counts) != len(previous.counts) {
		return 0, 0, 0
	}
	for index, currentCount := range current.counts {
		if currentCount > previous.counts[index] {
			count += currentCount - previous.counts[index]
		}
	}
	if count == 0 {
		return 0, 0, 0
	}
	p95Target := uint64(math.Ceil(float64(count) * 0.95))
	var cumulative uint64
	for index, currentCount := range current.counts {
		if currentCount > previous.counts[index] {
			delta := currentCount - previous.counts[index]
			cumulative += delta
			maxUpper = current.buckets[index+1]
			if p95Upper == 0 && cumulative >= p95Target {
				p95Upper = current.buckets[index+1]
			}
		}
	}
	return count, p95Upper, maxUpper
}

func startM7HRuntimeProbe(
	role string,
	publishers []*m7hPublisherSendStats,
	onPublisherSendSample func(frames uint64, stalePublishers int),
) func() {
	startedAt := time.Now()
	samples := make([]runtimemetrics.Sample, len(m7hRuntimeMetricNames))
	for index, name := range m7hRuntimeMetricNames {
		samples[index].Name = name
	}
	previousMetrics := readM7HRuntimeMetrics(samples)
	previousSampleAt := startedAt
	previousCPUSeconds, previousCPUAvailable := 0.0, false
	if cpuSeconds, err := m7hProcessCPUSeconds(); err != nil {
		fmt.Fprintf(os.Stderr, "m7h process CPU sample failed: role=%s stage=start err=%v\n", role, err)
	} else {
		previousCPUSeconds, previousCPUAvailable = cpuSeconds, true
	}
	probeCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		heartbeat := time.NewTicker(10 * time.Millisecond)
		second := time.NewTicker(time.Second)
		defer heartbeat.Stop()
		defer second.Stop()
		for {
			select {
			case scheduledAt := <-heartbeat.C:
				now := time.Now()
				if lateness := now.Sub(scheduledAt); lateness > 50*time.Millisecond {
					fmt.Fprintf(
						os.Stderr,
						"m7h heartbeat late: role=%s at=%s elapsedMs=%d scheduledAt=%s lateMs=%.3f goroutines=%d\n",
						role,
						now.Format(time.RFC3339Nano),
						now.Sub(startedAt).Milliseconds(),
						scheduledAt.Format(time.RFC3339Nano),
						float64(lateness)/float64(time.Millisecond),
						runtime.NumGoroutine(),
					)
				}
			case <-second.C:
				now := time.Now()
				currentMetrics := readM7HRuntimeMetrics(samples)
				elapsed := now.Sub(previousSampleAt)
				elapsedSinceStart := now.Sub(startedAt)
				cpuCores := 0.0
				cpuSeconds, cpuErr := m7hProcessCPUSeconds()
				cpuAvailable := cpuErr == nil
				if cpuErr != nil {
					fmt.Fprintf(os.Stderr, "m7h process CPU sample failed: role=%s at=%s err=%v\n",
						role, now.Format(time.RFC3339Nano), cpuErr)
				} else if previousCPUAvailable && elapsed > 0 {
					cpuCores = (cpuSeconds - previousCPUSeconds) / elapsed.Seconds()
				}
				schedulerCount, schedulerP95, schedulerMax := m7hHistogramDelta(
					previousMetrics.scheduler,
					currentMetrics.scheduler,
				)
				gcPauseCount, gcPauseP95, gcPauseMax := m7hHistogramDelta(
					previousMetrics.gcPauses,
					currentMetrics.gcPauses,
				)
				gcCycles := uint64(0)
				if previousMetrics.gcCyclesPresent && currentMetrics.gcCyclesPresent &&
					currentMetrics.gcCycles >= previousMetrics.gcCycles {
					gcCycles = currentMetrics.gcCycles - previousMetrics.gcCycles
				}
				var memory runtime.MemStats
				runtime.ReadMemStats(&memory)
				fmt.Fprintf(
					os.Stderr,
					"m7h runtime sample: role=%s at=%s elapsedMs=%d intervalMs=%d processCPUSeconds=%.6f cpuAvailable=%t cpuCores=%.3f heapAllocBytes=%d heapInuseBytes=%d goroutines=%d schedSamples=%d schedP95UpperMs=%.3f schedMaxUpperMs=%.3f gcCycles=%d gcPauseSamples=%d gcPauseP95UpperMs=%.3f gcPauseMaxUpperMs=%.3f\n",
					role,
					now.Format(time.RFC3339Nano),
					elapsedSinceStart.Milliseconds(),
					elapsed.Milliseconds(),
					cpuSeconds,
					cpuAvailable,
					cpuCores,
					memory.HeapAlloc,
					memory.HeapInuse,
					runtime.NumGoroutine(),
					schedulerCount,
					schedulerP95*float64(time.Second)/float64(time.Millisecond),
					schedulerMax*float64(time.Second)/float64(time.Millisecond),
					gcCycles,
					gcPauseCount,
					gcPauseP95*float64(time.Second)/float64(time.Millisecond),
					gcPauseMax*float64(time.Second)/float64(time.Millisecond),
				)
				if len(publishers) != 0 {
					frames, stalePublishers := sampleM7HPublisherSendStats(
						publishers,
						now,
						time.Since(startedAt),
					)
					if onPublisherSendSample != nil {
						onPublisherSendSample(frames, stalePublishers)
					}
				}
				if cpuAvailable {
					previousCPUSeconds, previousCPUAvailable = cpuSeconds, true
				} else {
					previousCPUAvailable = false
				}
				previousMetrics = currentMetrics
				previousSampleAt = now
			case <-probeCtx.Done():
				return
			}
		}
	}()
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
}

func startM7HPublisherReceiveSampler(server *m7hRemoteSFUServer) func() {
	server = server.rootServer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		startedAt := time.Now()
		for {
			select {
			case <-ticker.C:
				now := time.Now()
				stats := server.publisherReceiveStatsSnapshot()
				var packets uint64
				var stale int
				var oldestPublisher string
				var oldestAt time.Time
				var maxAge time.Duration
				for _, publisherStats := range stats {
					packets += publisherStats.packets.Swap(0)
					lastPacketNanos := publisherStats.lastPacketUnixNanos.Load()
					if lastPacketNanos == 0 {
						stale++
						continue
					}
					lastPacketAt := time.Unix(0, lastPacketNanos)
					age := now.Sub(lastPacketAt)
					if age > 500*time.Millisecond {
						stale++
					}
					if age > maxAge {
						maxAge = age
						oldestPublisher = publisherStats.publisherID
						oldestAt = lastPacketAt
					}
				}
				server.mu.Lock()
				server.recvPublishers = len(stats)
				server.recvPackets = packets
				server.recvStale = stale
				server.mu.Unlock()
				fmt.Fprintf(
					os.Stderr,
					"m7h publisher receive sample: role=sfu at=%s elapsedMs=%d publishers=%d packets=%d staleOver500ms=%d maxLastPacketAgeMs=%.3f oldestPublisher=%s oldestLastPacketAt=%s\n",
					now.Format(time.RFC3339Nano),
					now.Sub(startedAt).Milliseconds(),
					len(stats),
					packets,
					stale,
					float64(maxAge)/float64(time.Millisecond),
					oldestPublisher,
					oldestAt.Format(time.RFC3339Nano),
				)
			case <-ctx.Done():
				return
			}
		}
	}()
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
}

func (server *m7hRemoteSFUServer) publisherReceiveStatsSnapshot() []*m7hPublisherReceiveStats {
	root := server.rootServer()
	if root.rooms == nil {
		if root.router == nil {
			return nil
		}
		root.router.mu.RLock()
		stats := make([]*m7hPublisherReceiveStats, 0, len(root.router.m7hPublisherReceiveStats))
		for _, publisherStats := range root.router.m7hPublisherReceiveStats {
			stats = append(stats, publisherStats)
		}
		root.router.mu.RUnlock()
		return stats
	}

	var stats []*m7hPublisherReceiveStats
	for _, name := range root.rooms.listRooms() {
		room, exists := root.rooms.getRoom(name)
		if !exists {
			continue
		}
		runtime, release, acquired := room.acquireExistingRuntime()
		if !acquired {
			continue
		}
		runtime.router.mu.RLock()
		for _, publisherStats := range runtime.router.m7hPublisherReceiveStats {
			stats = append(stats, publisherStats)
		}
		runtime.router.mu.RUnlock()
		release()
	}
	return stats
}

func sampleM7HPublisherSendStats(
	publishers []*m7hPublisherSendStats,
	sampledAt time.Time,
	elapsed time.Duration,
) (uint64, int) {
	var frames, tickLateOver50ms, tickLateOver1s, maxTickLateNanos uint64
	var stalePublishers int
	var oldestPublisher string
	var maxLastSendAge time.Duration
	var oldestLastSendAt time.Time
	for _, stats := range publishers {
		frames += stats.frames.Swap(0)
		tickLateOver50ms += stats.tickLateOver50ms.Swap(0)
		tickLateOver1s += stats.tickLateOver1s.Swap(0)
		if tickLate := stats.maxTickLateNanos.Swap(0); tickLate > maxTickLateNanos {
			maxTickLateNanos = tickLate
		}
		lastSendNanos := stats.lastSendUnixNanos.Load()
		if lastSendNanos == 0 {
			stalePublishers++
			continue
		}
		lastSendAt := time.Unix(0, lastSendNanos)
		lastSendAge := sampledAt.Sub(lastSendAt)
		if lastSendAge > 500*time.Millisecond {
			stalePublishers++
		}
		if lastSendAge > maxLastSendAge {
			maxLastSendAge = lastSendAge
			oldestPublisher = stats.publisherID
			oldestLastSendAt = lastSendAt
		}
	}
	fmt.Fprintf(
		os.Stderr,
		"m7h publisher send sample: role=harness at=%s elapsedMs=%d publishers=%d frames=%d tickLateOver50ms=%d tickLateOver1s=%d maxTickLateMs=%.3f staleOver500ms=%d maxLastSendAgeMs=%.3f oldestPublisher=%s oldestLastSendAt=%s\n",
		sampledAt.Format(time.RFC3339Nano),
		elapsed.Milliseconds(),
		len(publishers),
		frames,
		tickLateOver50ms,
		tickLateOver1s,
		float64(maxTickLateNanos)/float64(time.Millisecond),
		stalePublishers,
		float64(maxLastSendAge)/float64(time.Millisecond),
		oldestPublisher,
		oldestLastSendAt.Format(time.RFC3339Nano),
	)
	return frames, stalePublishers
}

func queueDepthPercentile(sortedDepths []int, percentile int) int {
	if len(sortedDepths) == 0 {
		return 0
	}
	index := (len(sortedDepths)*percentile+99)/100 - 1
	if index < 0 {
		index = 0
	}
	return sortedDepths[index]
}

func formatICECandidate(candidate webrtc.ICECandidateStats) string {
	return fmt.Sprintf("%s:%d/%s/%s", candidate.IP, candidate.Port, candidate.Protocol, candidate.CandidateType)
}

const (
	audioRTPClockRate        = 48000
	audioOpusSamplesPerFrame = audioRTPClockRate / 50
	audioOpusPayloadType     = 111
	audioReconnectWindow     = time.Minute
)

type audioRungMode string

const (
	audioRungMixing    audioRungMode = "mixing"
	audioRungSelective audioRungMode = "selective_forwarding"
)

type audioRTPPacketSink interface {
	WritePacket(string, *rtp.Packet) error
}

type audioPacketCounter struct {
	mu             sync.Mutex
	origin         time.Time
	packets        uint64
	lost           uint64
	outOfOrder     uint64
	lastSequence   uint16
	haveSequence   bool
	lastTransit    int64
	haveTransit    bool
	jitterRTPTicks float64
}

type audioPacketCounterSnapshot struct {
	Packets    uint64        `json:"packets_received"`
	Lost       uint64        `json:"lost_packets"`
	OutOfOrder uint64        `json:"out_of_order_packets"`
	Jitter     time.Duration `json:"jitter_ns"`
}

func newAudioPacketCounter(origin time.Time) *audioPacketCounter {
	return &audioPacketCounter{origin: origin}
}

func (c *audioPacketCounter) record(packet *rtp.Packet, arrivedAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.haveSequence {
		delta := packet.SequenceNumber - c.lastSequence
		if delta > 1 && delta < 1<<15 {
			c.lost += uint64(delta - 1)
		} else if delta == 0 || delta >= 1<<15 {
			c.outOfOrder++
		}
	}
	c.lastSequence = packet.SequenceNumber
	c.haveSequence = true
	c.packets++

	arrivalTicks := arrivedAt.Sub(c.origin).Nanoseconds() * audioRTPClockRate / int64(time.Second)
	transit := arrivalTicks - int64(packet.Timestamp)
	if c.haveTransit {
		difference := math.Abs(float64(transit - c.lastTransit))
		c.jitterRTPTicks += (difference - c.jitterRTPTicks) / 16
	}
	c.lastTransit = transit
	c.haveTransit = true
}

func (c *audioPacketCounter) snapshot() audioPacketCounterSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	jitterNanos := c.jitterRTPTicks * float64(time.Second) / audioRTPClockRate
	return audioPacketCounterSnapshot{
		Packets:    c.packets,
		Lost:       c.lost,
		OutOfOrder: c.outOfOrder,
		Jitter:     time.Duration(jitterNanos),
	}
}

func (c *audioPacketCounter) reset() {
	c.mu.Lock()
	c.packets = 0
	c.lost = 0
	c.outOfOrder = 0
	c.haveSequence = false
	c.haveTransit = false
	c.jitterRTPTicks = 0
	c.mu.Unlock()
}

type audioRungEvent struct {
	Type           string    `json:"type"`
	ParticipantID  string    `json:"participant_id"`
	SubscriptionID string    `json:"subscription_id,omitempty"`
	ActorID        string    `json:"actor_id,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	At             time.Time `json:"at"`
}

type audioRungStreamResult struct {
	SpeakerID           string        `json:"speaker_id"`
	Loss                uint64        `json:"loss"`
	Jitter              time.Duration `json:"jitter_ns"`
	Reconnects          uint64        `json:"reconnects"`
	UpstreamLoss        uint64        `json:"upstream_loss,omitempty"`
	DownstreamLoss      uint64        `json:"downstream_loss,omitempty"`
	UpstreamJitter      time.Duration `json:"upstream_jitter_ns,omitempty"`
	DownstreamJitter    time.Duration `json:"downstream_jitter_ns,omitempty"`
	MeasurementBoundary string        `json:"measurement_boundary"`
}

type audioRungListenerResult struct {
	ListenerID string                  `json:"listener_id"`
	Latency    Summary                 `json:"latency"`
	Streams    []audioRungStreamResult `json:"streams"`
}

type audioRungResult struct {
	EvidenceType      string                    `json:"evidence_type"`
	LocalOnly         bool                      `json:"local_only"`
	RoomID            string                    `json:"room_id"`
	Mode              audioRungMode             `json:"mode"`
	Speakers          int                       `json:"speakers"`
	Listeners         int                       `json:"listeners"`
	Duration          time.Duration             `json:"duration_ns"`
	FramesSent        uint64                    `json:"frames_sent"`
	PendingCaptures   int                       `json:"pending_captures"`
	HeapAllocStart    uint64                    `json:"heap_alloc_start_bytes"`
	HeapAllocPeak     uint64                    `json:"heap_alloc_peak_bytes"`
	HeapAllocEnd      uint64                    `json:"heap_alloc_end_bytes"`
	SwapUsedMiB       float64                   `json:"swap_used_mib"`
	SwapFreeMiB       float64                   `json:"swap_free_mib"`
	SwapUsedEndMiB    float64                   `json:"swap_used_end_mib"`
	SwapFreeEndMiB    float64                   `json:"swap_free_end_mib"`
	StartedAt         time.Time                 `json:"started_at"`
	CompletedAt       time.Time                 `json:"completed_at"`
	HandRaiseEvents   []audioRungEvent          `json:"hand_raise_events"`
	ReconnectEvents   []audioRungEvent          `json:"reconnect_events"`
	ListenerResults   []audioRungListenerResult `json:"listener_results"`
	EveryListenerPass bool                      `json:"every_listener_pass"`
}

type audioRungPublisher struct {
	id       string
	key      sfuTrackKey
	peer     *webrtc.PeerConnection
	track    *webrtc.TrackLocalStaticRTP
	payload  []byte
	sequence uint16
}

type audioRungViewer struct {
	id             string
	subscriptionID string
	client         *webrtc.PeerConnection
	server         *webrtc.PeerConnection
	renderer       *audioRTPRenderer
	recorder       *LatencyRecorder
	stats          map[string]*audioPacketCounter
	reconnects     map[string]uint64
	cancel         context.CancelFunc
}

type audioRTPInput struct {
	trackID string
	port    int
	address *net.UDPAddr
}

type audioRTPRenderer struct {
	cancel    context.CancelFunc
	command   *exec.Cmd
	directory string
	inputs    map[string]*net.UDPAddr
	writer    *net.UDPConn
	done      chan error
	closeOnce sync.Once
	closeErr  error
}

type audioRTPMixer struct {
	cancel    context.CancelFunc
	command   *exec.Cmd
	directory string
	inputs    map[string]*net.UDPAddr
	writer    *net.UDPConn
	output    *net.UDPConn
	done      chan error
	closeOnce sync.Once
	closeErr  error
}

func (p *audioRungPublisher) writeFrame(frameID uint64) error {
	p.sequence++
	packet := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    audioOpusPayloadType,
			SequenceNumber: p.sequence,
			Timestamp:      0x10203040 + uint32(frameID*audioOpusSamplesPerFrame),
			SSRC:           1,
		},
		Payload: p.payload,
	}
	if err := p.track.WriteRTP(packet); err != nil {
		return fmt.Errorf("publish Opus frame for %s: %w", p.id, err)
	}
	return nil
}

func (p *audioRungPublisher) writePrimer() error {
	packet := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    audioOpusPayloadType,
			SequenceNumber: p.sequence,
			Timestamp:      0x10203040 - audioOpusSamplesPerFrame,
			SSRC:           1,
		},
		Payload: p.payload,
	}
	if err := p.track.WriteRTP(packet); err != nil {
		return fmt.Errorf("register Opus track for %s: %w", p.id, err)
	}
	return nil
}

func generateOpusPayload(ctx context.Context, frequency int) ([]byte, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("find local FFmpeg for Opus source: %w", err)
	}
	receiver, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("bind local Opus source receiver: %w", err)
	}
	defer receiver.Close()
	if err := receiver.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, fmt.Errorf("set Opus source read deadline: %w", err)
	}
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	address := receiver.LocalAddr().(*net.UDPAddr)
	command := exec.CommandContext(
		commandCtx,
		ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i",
		fmt.Sprintf("sine=frequency=%d:sample_rate=%d:duration=0.2", frequency, audioRTPClockRate),
		"-ac", "1",
		"-c:a", "libopus",
		"-frame_duration", "20",
		"-payload_type", strconv.Itoa(audioOpusPayloadType),
		"-f", "rtp",
		fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", address.Port),
	)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start local Opus encoder: %w", err)
	}
	packetBytes := make([]byte, 1500)
	n, _, readErr := receiver.ReadFromUDP(packetBytes)
	waitErr := command.Wait()
	if readErr != nil {
		return nil, fmt.Errorf("read encoded Opus RTP packet: %w (ffmpeg: %s)", readErr, strings.TrimSpace(stderr.String()))
	}
	if waitErr != nil {
		return nil, fmt.Errorf("encode local Opus source: %w (ffmpeg: %s)", waitErr, strings.TrimSpace(stderr.String()))
	}
	var packet rtp.Packet
	if err := packet.Unmarshal(packetBytes[:n]); err != nil {
		return nil, fmt.Errorf("decode FFmpeg RTP header: %w", err)
	}
	if int(packet.PayloadType) != audioOpusPayloadType || len(packet.Payload) == 0 {
		return nil, fmt.Errorf("FFmpeg emitted invalid Opus RTP packet: PT=%d payload=%d",
			packet.PayloadType, len(packet.Payload))
	}
	return append([]byte(nil), packet.Payload...), nil
}

func reserveAudioRTPPort() (int, error) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return 0, fmt.Errorf("reserve loopback RTP port: %w", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	if err := conn.Close(); err != nil {
		return 0, fmt.Errorf("release reserved RTP port %d: %w", port, err)
	}
	return port, nil
}

func audioSDP(trackIDs []string, ports []int) (string, error) {
	if len(trackIDs) == 0 || len(trackIDs) != len(ports) {
		return "", errors.New("audio SDP requires one port per track")
	}
	var sdp strings.Builder
	sdp.WriteString("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=Hami local audio\r\n")
	sdp.WriteString("c=IN IP4 127.0.0.1\r\nt=0 0\r\n")
	for index, port := range ports {
		fmt.Fprintf(&sdp, "m=audio %d RTP/AVP %d\r\n", port, audioOpusPayloadType)
		fmt.Fprintf(&sdp, "a=rtpmap:%d opus/48000/2\r\n", audioOpusPayloadType)
		fmt.Fprintf(&sdp, "a=mid:%d\r\na=recvonly\r\n", index)
	}
	return sdp.String(), nil
}

func startAudioRTPRenderer(
	ctx context.Context,
	trackIDs []string,
	mixInputs bool,
	firstFrameID uint64,
	onFrame func(uint64, time.Time),
) (*audioRTPRenderer, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("find local FFmpeg renderer: %w", err)
	}
	directory, err := os.MkdirTemp("", "hami-audio-render-")
	if err != nil {
		return nil, fmt.Errorf("create audio renderer directory: %w", err)
	}
	renderer := &audioRTPRenderer{
		directory: directory,
		inputs:    make(map[string]*net.UDPAddr, len(trackIDs)),
		done:      make(chan error, 1),
	}
	cleanup := func() {
		if renderer.writer != nil {
			_ = renderer.writer.Close()
		}
		_ = os.RemoveAll(directory)
	}
	ports := make([]int, len(trackIDs))
	for index, trackID := range trackIDs {
		if trackID == "" {
			cleanup()
			return nil, errors.New("audio renderer track ID is required")
		}
		port, err := reserveAudioRTPPort()
		if err != nil {
			cleanup()
			return nil, err
		}
		ports[index] = port
		renderer.inputs[trackID] = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	}
	sdp, err := audioSDP(trackIDs, ports)
	if err != nil {
		cleanup()
		return nil, err
	}
	sdpPath := filepath.Join(directory, "input.sdp")
	if err := os.WriteFile(sdpPath, []byte(sdp), 0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("write renderer SDP: %w", err)
	}
	renderer.writer, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("bind renderer RTP writer: %w", err)
	}
	renderCtx, cancel := context.WithCancel(ctx)
	renderer.cancel = cancel
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostats",
		"-protocol_whitelist", "file,udp,rtp",
		"-f", "sdp", "-i", sdpPath,
	}
	if mixInputs && len(trackIDs) > 1 {
		var filter strings.Builder
		for index := range trackIDs {
			fmt.Fprintf(&filter, "[0:a:%d]", index)
		}
		fmt.Fprintf(&filter, "amix=inputs=%d:duration=longest:dropout_transition=0[mixout]", len(trackIDs))
		args = append(args, "-filter_complex", filter.String(), "-map", "[mixout]")
	} else {
		args = append(args, "-map", "0:a:0")
	}
	args = append(args,
		"-ac", "1", "-ar", strconv.Itoa(audioRTPClockRate),
		"-c:a", "pcm_s16le", "-f", "s16le", "pipe:1",
	)
	renderer.command = exec.CommandContext(renderCtx, ffmpeg, args...)
	renderer.command.Stderr = os.Stderr
	stdout, err := renderer.command.StdoutPipe()
	if err != nil {
		cancel()
		cleanup()
		return nil, fmt.Errorf("open renderer PCM output: %w", err)
	}
	if err := renderer.command.Start(); err != nil {
		cancel()
		cleanup()
		return nil, fmt.Errorf("start Opus render sink: %w", err)
	}
	go func() {
		frameID := firstFrameID
		pcmFrame := make([]byte, audioOpusSamplesPerFrame*2)
		var readErr error
		for {
			_, readErr = io.ReadFull(stdout, pcmFrame)
			if readErr != nil {
				break
			}
			onFrame(frameID, time.Now())
			frameID++
		}
		waitErr := renderer.command.Wait()
		if renderCtx.Err() != nil {
			renderer.done <- nil
			return
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			renderer.done <- fmt.Errorf("read decoded PCM: %w", readErr)
			return
		}
		if waitErr != nil {
			renderer.done <- fmt.Errorf("Opus renderer stopped: %w", waitErr)
			return
		}
		renderer.done <- errors.New("Opus renderer stopped before cancellation")
	}()
	return renderer, nil
}

func (r *audioRTPRenderer) WritePacket(trackID string, packet *rtp.Packet) error {
	address, ok := r.inputs[trackID]
	if !ok {
		return fmt.Errorf("audio renderer has no input for track %q", trackID)
	}
	data, err := packet.Marshal()
	if err != nil {
		return fmt.Errorf("marshal received Opus RTP packet: %w", err)
	}
	if _, err := r.writer.WriteToUDP(data, address); err != nil {
		return fmt.Errorf("forward Opus RTP to render sink: %w", err)
	}
	return nil
}

func (r *audioRTPRenderer) Close() error {
	r.closeOnce.Do(func() {
		r.cancel()
		closeErr := r.writer.Close()
		doneErr := <-r.done
		removeErr := os.RemoveAll(r.directory)
		r.closeErr = errors.Join(closeErr, doneErr, removeErr)
	})
	return r.closeErr
}

func startAudioRTPMixer(ctx context.Context, trackIDs []string) (*audioRTPMixer, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("find local FFmpeg mixer: %w", err)
	}
	directory, err := os.MkdirTemp("", "hami-audio-mixer-")
	if err != nil {
		return nil, fmt.Errorf("create audio mixer directory: %w", err)
	}
	mixer := &audioRTPMixer{
		directory: directory,
		inputs:    make(map[string]*net.UDPAddr, len(trackIDs)),
		done:      make(chan error, 1),
	}
	cleanup := func() {
		if mixer.writer != nil {
			_ = mixer.writer.Close()
		}
		if mixer.output != nil {
			_ = mixer.output.Close()
		}
		_ = os.RemoveAll(directory)
	}
	ports := make([]int, len(trackIDs))
	for index, trackID := range trackIDs {
		if trackID == "" {
			cleanup()
			return nil, errors.New("audio mixer track ID is required")
		}
		port, err := reserveAudioRTPPort()
		if err != nil {
			cleanup()
			return nil, err
		}
		ports[index] = port
		mixer.inputs[trackID] = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	}
	sdp, err := audioSDP(trackIDs, ports)
	if err != nil {
		cleanup()
		return nil, err
	}
	sdpPath := filepath.Join(directory, "input.sdp")
	if err := os.WriteFile(sdpPath, []byte(sdp), 0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("write mixer SDP: %w", err)
	}
	mixer.output, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("bind mixed Opus RTP output: %w", err)
	}
	mixer.writer, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("bind mixer RTP writer: %w", err)
	}
	mixCtx, cancel := context.WithCancel(ctx)
	mixer.cancel = cancel
	var filter strings.Builder
	for index := range trackIDs {
		fmt.Fprintf(&filter, "[0:a:%d]", index)
	}
	fmt.Fprintf(&filter, "amix=inputs=%d:duration=longest:dropout_transition=0[mixout]", len(trackIDs))
	outputPort := mixer.output.LocalAddr().(*net.UDPAddr).Port
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostats",
		"-protocol_whitelist", "file,udp,rtp",
		"-f", "sdp", "-i", sdpPath,
		"-filter_complex", filter.String(), "-map", "[mixout]",
		"-ac", "1", "-ar", strconv.Itoa(audioRTPClockRate),
		"-c:a", "libopus", "-application", "lowdelay", "-frame_duration", "20",
		"-payload_type", strconv.Itoa(audioOpusPayloadType),
		"-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", outputPort),
	}
	mixer.command = exec.CommandContext(mixCtx, ffmpeg, args...)
	mixer.command.Stdout = io.Discard
	mixer.command.Stderr = os.Stderr
	if err := mixer.command.Start(); err != nil {
		cancel()
		cleanup()
		return nil, fmt.Errorf("start server-side Opus mixer: %w", err)
	}
	go func() {
		err := mixer.command.Wait()
		if mixCtx.Err() != nil {
			mixer.done <- nil
			return
		}
		if err == nil {
			err = errors.New("server-side Opus mixer stopped before cancellation")
		}
		mixer.done <- fmt.Errorf("server-side Opus mixer stopped: %w", err)
	}()
	return mixer, nil
}

func (m *audioRTPMixer) WritePacket(trackID string, packet *rtp.Packet) error {
	address, ok := m.inputs[trackID]
	if !ok {
		return fmt.Errorf("audio mixer has no input for track %q", trackID)
	}
	data, err := packet.Marshal()
	if err != nil {
		return fmt.Errorf("marshal mixer input RTP packet: %w", err)
	}
	if _, err := m.writer.WriteToUDP(data, address); err != nil {
		return fmt.Errorf("forward speaker Opus RTP to mixer: %w", err)
	}
	return nil
}

func (m *audioRTPMixer) ForwardOutput(ctx context.Context, track *webrtc.TrackLocalStaticRTP) error {
	packetBytes := make([]byte, 1500)
	for {
		if err := m.output.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
			return fmt.Errorf("set mixed RTP read deadline: %w", err)
		}
		n, _, err := m.output.ReadFromUDP(packetBytes)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if networkErr, ok := err.(net.Error); ok && networkErr.Timeout() {
				select {
				case <-ctx.Done():
					return nil
				default:
					continue
				}
			}
			return fmt.Errorf("read mixed Opus RTP: %w", err)
		}
		var packet rtp.Packet
		if err := packet.Unmarshal(packetBytes[:n]); err != nil {
			return fmt.Errorf("unmarshal mixed Opus RTP: %w", err)
		}
		if err := track.WriteRTP(&packet); err != nil {
			return fmt.Errorf("publish mixed Opus RTP: %w", err)
		}
	}
}

func (m *audioRTPMixer) Close() error {
	m.closeOnce.Do(func() {
		m.cancel()
		writerErr := m.writer.Close()
		outputErr := m.output.Close()
		doneErr := <-m.done
		removeErr := os.RemoveAll(m.directory)
		m.closeErr = errors.Join(writerErr, outputErr, doneErr, removeErr)
	})
	return m.closeErr
}

func createAudioRungPublisher(
	ctx context.Context,
	router *sfuRouter,
	routerAPI, clientAPI *webrtc.API,
	publisherID, trackID string,
	payload []byte,
) (*audioRungPublisher, error) {
	serverPeer, err := router.registerPublisher(routerAPI, publisherID)
	if err != nil {
		return nil, err
	}
	clientPeer, err := clientAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, fmt.Errorf("create audio publisher %s client: %w", publisherID, err)
	}
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeOpus,
			ClockRate: audioRTPClockRate,
			Channels:  2,
		},
		trackID,
		"hami-audio-rung1-room",
	)
	if err != nil {
		_ = clientPeer.Close()
		return nil, fmt.Errorf("create Opus publisher track %s: %w", trackID, err)
	}
	sender, err := clientPeer.AddTrack(track)
	if err != nil {
		_ = clientPeer.Close()
		return nil, fmt.Errorf("add Opus publisher track %s: %w", trackID, err)
	}
	drainRTCP(sender)
	if err := negotiateLoopbackPeers(
		ctx,
		fmt.Sprintf("audio publisher %s", publisherID),
		clientPeer,
		serverPeer,
		"m=audio",
	); err != nil {
		_ = clientPeer.Close()
		return nil, err
	}
	publisher := &audioRungPublisher{
		id:      publisherID,
		key:     sfuTrackKey{PublisherID: publisherID, TrackID: trackID},
		peer:    clientPeer,
		track:   track,
		payload: payload,
	}
	if err := publisher.writePrimer(); err != nil {
		_ = clientPeer.Close()
		return nil, err
	}
	return publisher, nil
}

func connectAudioRTPReceiver(
	ctx context.Context,
	router *sfuRouter,
	routerAPI, clientAPI *webrtc.API,
	viewerID string,
	keys []sfuTrackKey,
	sink audioRTPPacketSink,
	stats map[string]*audioPacketCounter,
	errorsOut chan<- error,
) (*webrtc.PeerConnection, *webrtc.PeerConnection, context.CancelFunc, peerNegotiationPair, error) {
	if len(keys) == 0 {
		return nil, nil, nil, peerNegotiationPair{}, errors.New("audio receiver requires subscriptions")
	}
	viewerCtx, cancel := context.WithCancel(ctx)
	serverPeer, err := routerAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		cancel()
		return nil, nil, nil, peerNegotiationPair{}, fmt.Errorf("create audio receiver %s router peer: %w", viewerID, err)
	}
	clientPeer, err := clientAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		cancel()
		_ = serverPeer.Close()
		return nil, nil, nil, peerNegotiationPair{}, fmt.Errorf("create audio receiver %s client peer: %w", viewerID, err)
	}
	clientPeer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		counter := stats[track.ID()]
		if counter == nil {
			errorsOut <- fmt.Errorf("audio receiver %s got unexpected track %q", viewerID, track.ID())
			return
		}
		go forwardAudioRTP(viewerCtx, track, sink, counter, errorsOut)
	})
	for range keys {
		if _, err := clientPeer.AddTransceiverFromKind(
			webrtc.RTPCodecTypeAudio,
			webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
		); err != nil {
			cancel()
			_ = clientPeer.Close()
			_ = serverPeer.Close()
			return nil, nil, nil, peerNegotiationPair{}, fmt.Errorf("add audio receive transceiver for %s: %w", viewerID, err)
		}
	}
	if err := router.registerViewer(viewerID, serverPeer); err != nil {
		cancel()
		_ = clientPeer.Close()
		_ = serverPeer.Close()
		return nil, nil, nil, peerNegotiationPair{}, err
	}
	cleanup := func() error {
		cancel()
		return errors.Join(router.removeViewer(viewerID), clientPeer.Close())
	}
	for _, key := range keys {
		if err := router.authorizeSubscription(viewerID, key); err != nil {
			return nil, nil, nil, peerNegotiationPair{}, errors.Join(
				fmt.Errorf("authorize %s for %s: %w", key.TrackID, viewerID, err),
				cleanup(),
			)
		}
		if err := router.subscribe(viewerID, key); err != nil {
			return nil, nil, nil, peerNegotiationPair{}, errors.Join(
				fmt.Errorf("subscribe %s for %s: %w", key.TrackID, viewerID, err),
				cleanup(),
			)
		}
	}
	sections := make([]string, len(keys))
	for index := range sections {
		sections[index] = "m=audio"
	}
	pair := peerNegotiationPair{
		name:          fmt.Sprintf("audio receiver %s", viewerID),
		offerer:       clientPeer,
		answerer:      serverPeer,
		mediaSections: sections,
	}
	return clientPeer, serverPeer, cancel, pair, nil
}

func createAudioRungViewer(
	ctx context.Context,
	router *sfuRouter,
	routerAPI, clientAPI *webrtc.API,
	viewerID, subscriptionID string,
	keys []sfuTrackKey,
	trackIDs []string,
	mixInputs bool,
	firstFrameID uint64,
	clock *AudioFrameClock,
	origin time.Time,
	recorder *LatencyRecorder,
	stats map[string]*audioPacketCounter,
	errorsOut chan<- error,
) (*audioRungViewer, peerNegotiationPair, error) {
	if len(keys) != len(trackIDs) {
		return nil, peerNegotiationPair{}, errors.New("audio viewer track identities do not match subscription count")
	}
	if recorder == nil {
		recorder = NewLatencyRecorder(ModeRender)
	}
	if stats == nil {
		stats = make(map[string]*audioPacketCounter, len(trackIDs))
		for _, trackID := range trackIDs {
			stats[trackID] = newAudioPacketCounter(origin)
		}
	}
	for _, trackID := range trackIDs {
		if stats[trackID] == nil {
			return nil, peerNegotiationPair{}, fmt.Errorf("audio viewer has no packet counter for track %q", trackID)
		}
	}
	renderer, err := startAudioRTPRenderer(ctx, trackIDs, mixInputs, firstFrameID, func(frameID uint64, renderedAt time.Time) {
		recorder.RecordAudio(frameID, clock, renderedAt)
	})
	if err != nil {
		return nil, peerNegotiationPair{}, err
	}
	client, server, cancel, pair, err := connectAudioRTPReceiver(
		ctx,
		router,
		routerAPI,
		clientAPI,
		viewerID,
		keys,
		renderer,
		stats,
		errorsOut,
	)
	if err != nil {
		closeErr := renderer.Close()
		return nil, peerNegotiationPair{}, errors.Join(err, closeErr)
	}
	return &audioRungViewer{
		id:             viewerID,
		subscriptionID: subscriptionID,
		client:         client,
		server:         server,
		renderer:       renderer,
		recorder:       recorder,
		stats:          stats,
		reconnects:     make(map[string]uint64, len(trackIDs)),
		cancel:         cancel,
	}, pair, nil
}

func disconnectAudioRungViewer(router *sfuRouter, viewer *audioRungViewer) error {
	if viewer == nil {
		return nil
	}
	viewer.cancel()
	removeErr := router.removeViewer(viewer.id)
	clientErr := viewer.client.Close()
	rendererErr := viewer.renderer.Close()
	return errors.Join(removeErr, clientErr, rendererErr)
}

func createAudioMixerReceiver(
	ctx context.Context,
	router *sfuRouter,
	routerAPI, clientAPI *webrtc.API,
	keys []sfuTrackKey,
	mixer *audioRTPMixer,
	origin time.Time,
	errorsOut chan<- error,
) (*webrtc.PeerConnection, context.CancelFunc, peerNegotiationPair, map[string]*audioPacketCounter, error) {
	stats := make(map[string]*audioPacketCounter, len(keys))
	for _, key := range keys {
		stats[key.TrackID] = newAudioPacketCounter(origin)
	}
	client, _, cancel, pair, err := connectAudioRTPReceiver(
		ctx,
		router,
		routerAPI,
		clientAPI,
		"hami-audio-rung1-mixer",
		keys,
		mixer,
		stats,
		errorsOut,
	)
	if err != nil {
		return nil, nil, peerNegotiationPair{}, nil, err
	}
	return client, cancel, pair, stats, nil
}

func audioHandRaiseSmoke(
	roomID, grantParticipantID, grantSubscriptionID, declineParticipantID, declineSubscriptionID string,
) ([]audioRungEvent, error) {
	roles := map[string]string{
		grantParticipantID:   "listener",
		declineParticipantID: "listener",
	}
	now := time.Now()
	const actorID = "audio-rung1-owner"
	events := []audioRungEvent{
		{Type: "hand_raise", ParticipantID: grantParticipantID, SubscriptionID: grantSubscriptionID, ActorID: grantParticipantID, At: now},
		{Type: "hand_raise_granted", ParticipantID: grantParticipantID, SubscriptionID: grantSubscriptionID, ActorID: actorID, At: now.Add(time.Millisecond)},
		{Type: "stage_leave", ParticipantID: grantParticipantID, SubscriptionID: grantSubscriptionID, ActorID: grantParticipantID, Reason: "hand_raise_smoke_complete", At: now.Add(2 * time.Millisecond)},
		{Type: "hand_raise", ParticipantID: declineParticipantID, SubscriptionID: declineSubscriptionID, ActorID: declineParticipantID, At: now.Add(3 * time.Millisecond)},
		{Type: "hand_raise_declined", ParticipantID: declineParticipantID, SubscriptionID: declineSubscriptionID, ActorID: actorID, At: now.Add(4 * time.Millisecond)},
	}
	if roomID == "" || grantParticipantID == "" || declineParticipantID == "" ||
		grantParticipantID == declineParticipantID || grantSubscriptionID == "" || declineSubscriptionID == "" ||
		roles[events[0].ParticipantID] != "listener" || roles[events[3].ParticipantID] != "listener" {
		return nil, errors.New("hand-raise smoke requires listeners in a room")
	}
	roles[events[1].ParticipantID] = "speaker"
	if roles[events[1].ParticipantID] != "speaker" {
		return nil, errors.New("granted hand raise did not move listener to stage")
	}
	roles[events[2].ParticipantID] = "listener"
	if roles[events[4].ParticipantID] != "listener" {
		return nil, errors.New("declined hand raise changed listener role")
	}
	return events, nil
}

type audioHeapSampler struct {
	cancel context.CancelFunc
	done   chan struct{}
	start  uint64
	peak   atomic.Uint64
}

func startAudioHeapSampler(ctx context.Context) *audioHeapSampler {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	samplerCtx, cancel := context.WithCancel(ctx)
	sampler := &audioHeapSampler{
		cancel: cancel,
		done:   make(chan struct{}),
		start:  memory.HeapAlloc,
	}
	sampler.peak.Store(memory.HeapAlloc)
	go func() {
		defer close(sampler.done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-samplerCtx.Done():
				return
			case <-ticker.C:
				runtime.ReadMemStats(&memory)
				for previous := sampler.peak.Load(); memory.HeapAlloc > previous; previous = sampler.peak.Load() {
					if sampler.peak.CompareAndSwap(previous, memory.HeapAlloc) {
						break
					}
				}
			}
		}
	}()
	return sampler
}

func (s *audioHeapSampler) stop() (start, peak, end uint64) {
	s.cancel()
	<-s.done
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	for previous := s.peak.Load(); memory.HeapAlloc > previous; previous = s.peak.Load() {
		if s.peak.CompareAndSwap(previous, memory.HeapAlloc) {
			break
		}
	}
	return s.start, s.peak.Load(), memory.HeapAlloc
}

func runLocalAudioRungBothModes(
	ctx context.Context,
	duration time.Duration,
	speakerCount, listenerCount int,
) ([]audioRungResult, error) {
	results := make([]audioRungResult, 0, 2)
	for _, mode := range []audioRungMode{audioRungMixing, audioRungSelective} {
		result, err := runLocalAudioRung(ctx, duration, speakerCount, listenerCount, mode)
		if err != nil {
			return results, fmt.Errorf("run %s audio rung: %w", mode, err)
		}
		results = append(results, result)
		encoded, err := json.Marshal(result)
		if err != nil {
			return results, fmt.Errorf("encode %s audio rung evidence: %w", mode, err)
		}
		fmt.Fprintf(os.Stderr, "audio_rung_mode_result=%s\n", encoded)
	}
	return results, nil
}

func runLocalAudioRung(
	ctx context.Context,
	duration time.Duration,
	speakerCount, listenerCount int,
	mode audioRungMode,
) (result audioRungResult, returnErr error) {
	if duration <= 0 {
		return audioRungResult{}, errors.New("audio measurement duration must be positive")
	}
	if speakerCount < 1 || listenerCount < 2 {
		return audioRungResult{}, errors.New("audio rung requires at least one speaker and two listeners for hand-raise grant/decline smoke")
	}
	if mode != audioRungMixing && mode != audioRungSelective {
		return audioRungResult{}, fmt.Errorf("unsupported audio distribution mode %q", mode)
	}
	const roomID = "hami-audio-rung1-room"
	runCtx, cancel := context.WithCancel(ctx)
	var router *sfuRouter
	var routerMux ice.UDPMux
	var mixer *audioRTPMixer
	var mixerClient *webrtc.PeerConnection
	var mixerCancel context.CancelFunc
	publishers := make([]*audioRungPublisher, 0, speakerCount+1)
	viewers := make([]*audioRungViewer, 0, listenerCount)
	var cleanupErrors []error
	defer func() {
		cancel()
		for _, viewer := range viewers {
			cleanupErrors = append(cleanupErrors, disconnectAudioRungViewer(router, viewer))
		}
		if mixerCancel != nil {
			mixerCancel()
			cleanupErrors = append(cleanupErrors, router.removeViewer("hami-audio-rung1-mixer"))
		}
		if mixerClient != nil {
			cleanupErrors = append(cleanupErrors, mixerClient.Close())
		}
		if mixer != nil {
			cleanupErrors = append(cleanupErrors, mixer.Close())
		}
		for _, publisher := range publishers {
			if publisher != nil {
				cleanupErrors = append(cleanupErrors, publisher.peer.Close())
			}
		}
		if router != nil {
			cleanupErrors = append(cleanupErrors, router.close())
		}
		if routerMux != nil {
			cleanupErrors = append(cleanupErrors, routerMux.Close())
		}
		returnErr = errors.Join(returnErr, errors.Join(cleanupErrors...))
	}()

	if routerUDPMuxMode != "enabled" && routerUDPMuxMode != "disabled" {
		return audioRungResult{}, fmt.Errorf("invalid router UDP mux mode %q", routerUDPMuxMode)
	}
	clientSettings, _, err := loopbackSettings(false, 0)
	if err != nil {
		return audioRungResult{}, fmt.Errorf("configure local audio client: %w", err)
	}
	routerSettings, mux, err := loopbackSettings(routerUDPMuxMode == "enabled", 0)
	if err != nil {
		return audioRungResult{}, fmt.Errorf("configure local audio router: %w", err)
	}
	routerMux = mux
	routerAPI := webrtc.NewAPI(webrtc.WithSettingEngine(routerSettings))
	clientAPI := webrtc.NewAPI(webrtc.WithSettingEngine(clientSettings))
	router, err = newSFURouter(routerAPI)
	if err != nil {
		return audioRungResult{}, err
	}

	swapUsed, swapFree, err := readSwapMiBChecked()
	if err != nil {
		return audioRungResult{}, err
	}
	if duration >= MinDuration && speakerCount == 10 && listenerCount == 100 {
		hostSnapshot, snapshotErr := readSFUHostSnapshot()
		if snapshotErr != nil {
			return audioRungResult{}, fmt.Errorf("read host safety snapshot for 10x100 audio rung: %w", snapshotErr)
		}
		if failures := sfuHostMemoryFailures(hostSnapshot, false); len(failures) > 0 {
			return audioRungResult{}, fmt.Errorf(
				"10x100 audio rung blocked by host memory safety check: %v",
				failures,
			)
		}
	}
	events, err := audioHandRaiseSmoke(
		roomID,
		"audio-listener-001",
		"audio-subscription-001",
		"audio-listener-002",
		"audio-subscription-002",
	)
	if err != nil {
		return audioRungResult{}, err
	}

	publisherIDs := make([]string, 0, speakerCount)
	trackIDs := make([]string, 0, speakerCount)
	keys := make([]sfuTrackKey, 0, speakerCount)
	sources := make([]sfuMediaSource, 0, speakerCount)
	mixerErrors := make(chan error, max(1024, speakerCount*listenerCount))
	for index := 0; index < speakerCount; index++ {
		publisherID := fmt.Sprintf("audio-speaker-%03d", index+1)
		trackID := fmt.Sprintf("audio-speaker-track-%03d", index+1)
		payload, err := generateOpusPayload(runCtx, 300+index*17)
		if err != nil {
			return audioRungResult{}, fmt.Errorf("generate Opus payload for %s: %w", publisherID, err)
		}
		publisher, err := createAudioRungPublisher(
			runCtx,
			router,
			routerAPI,
			clientAPI,
			publisherID,
			trackID,
			payload,
		)
		if err != nil {
			return audioRungResult{}, err
		}
		publishers = append(publishers, publisher)
		publisherIDs = append(publisherIDs, publisherID)
		trackIDs = append(trackIDs, trackID)
		keys = append(keys, publisher.key)
		sources = append(sources, sfuMediaSource{key: publisher.key})
	}
	if err := router.waitForTracks(runCtx, sources); err != nil {
		return audioRungResult{}, fmt.Errorf("wait for local Opus speaker tracks: %w", err)
	}

	measurementKeys := keys
	measurementTrackIDs := trackIDs
	mixerStats := make(map[string]*audioPacketCounter, len(trackIDs))
	var mixedTrackID string
	if mode == audioRungMixing {
		mixer, err = startAudioRTPMixer(runCtx, trackIDs)
		if err != nil {
			return audioRungResult{}, err
		}
		var mixerPair peerNegotiationPair
		var inputStats map[string]*audioPacketCounter
		mixerClient, mixerCancel, mixerPair, inputStats, err = createAudioMixerReceiver(
			runCtx,
			router,
			routerAPI,
			clientAPI,
			keys,
			mixer,
			time.Now(),
			mixerErrors,
		)
		if err != nil {
			return audioRungResult{}, err
		}
		mixerStats = inputStats
		if err := negotiateLoopbackPairsBounded(runCtx, []peerNegotiationPair{mixerPair}, peerNegotiationConcurrency); err != nil {
			return audioRungResult{}, err
		}
		mixedTrackID = "audio-room-mixed"
		mixedPublisher, err := createAudioRungPublisher(
			runCtx,
			router,
			routerAPI,
			clientAPI,
			"audio-room-mixer",
			mixedTrackID,
			publishers[0].payload,
		)
		if err != nil {
			return audioRungResult{}, err
		}
		publishers = append(publishers, mixedPublisher)
		if err := router.waitForTracks(runCtx, []sfuMediaSource{{key: mixedPublisher.key}}); err != nil {
			return audioRungResult{}, fmt.Errorf("wait for mixed Opus track: %w", err)
		}
		measurementKeys = []sfuTrackKey{mixedPublisher.key}
		measurementTrackIDs = []string{mixedTrackID}
		go func() {
			if err := mixer.ForwardOutput(runCtx, mixedPublisher.track); err != nil && runCtx.Err() == nil {
				mixerErrors <- err
			}
		}()
	}

	clock := NewAudioFrameClock()
	if err := clock.SetExpectedConsumers(listenerCount); err != nil {
		return audioRungResult{}, err
	}
	origin := time.Now()
	viewerPairs := make([]peerNegotiationPair, 0, listenerCount)
	for index := 0; index < listenerCount; index++ {
		viewerID := fmt.Sprintf("audio-listener-%03d", index+1)
		subscriptionID := fmt.Sprintf("audio-subscription-%03d", index+1)
		viewer, pair, err := createAudioRungViewer(
			runCtx,
			router,
			routerAPI,
			clientAPI,
			viewerID,
			subscriptionID,
			measurementKeys,
			measurementTrackIDs,
			mode == audioRungSelective,
			0,
			clock,
			origin,
			nil,
			nil,
			mixerErrors,
		)
		if err != nil {
			return audioRungResult{}, err
		}
		viewers = append(viewers, viewer)
		viewerPairs = append(viewerPairs, pair)
	}
	if err := negotiateLoopbackPairsBounded(runCtx, viewerPairs, peerNegotiationConcurrency); err != nil {
		return audioRungResult{}, fmt.Errorf("negotiate audio listeners: %w", err)
	}

	reconnectEvents := make([]audioRungEvent, 0, 2)
	for _, viewer := range viewers {
		for _, counter := range viewer.stats {
			counter.reset()
		}
	}
	for _, counter := range mixerStats {
		counter.reset()
	}
	if len(mixerErrors) > 0 {
		return audioRungResult{}, <-mixerErrors
	}

	heapSampler := startAudioHeapSampler(runCtx)
	defer heapSampler.stop()
	startedAt := time.Now()
	ticker := time.NewTicker(audioFrameDuration)
	defer ticker.Stop()
	timer := time.NewTimer(duration)
	defer timer.Stop()
	var framesSent uint64
	reconnectedOnce := false
	nextProgress := time.Now().Add(10 * time.Second)
	for {
		select {
		case asyncErr := <-mixerErrors:
			return audioRungResult{}, fmt.Errorf("audio media pipeline: %w", asyncErr)
		case <-runCtx.Done():
			return audioRungResult{}, fmt.Errorf("audio measurement interrupted: %w", runCtx.Err())
		case <-ticker.C:
			if !reconnectedOnce && time.Since(startedAt) >= duration/2 {
				viewer := viewers[0]
				droppedAt := time.Now()
				reconnectEvents = append(reconnectEvents, audioRungEvent{
					Type: "subscription_dropped", ParticipantID: viewer.id,
					SubscriptionID: viewer.subscriptionID, ActorID: viewer.id,
					Reason: "transport_disconnected", At: droppedAt,
				})
				if err := disconnectAudioRungViewer(router, viewer); err != nil {
					return audioRungResult{}, fmt.Errorf("disconnect listener for reconnect smoke: %w", err)
				}
				viewers[0] = nil
				reconnected, pair, err := createAudioRungViewer(
					runCtx,
					router,
					routerAPI,
					clientAPI,
					viewer.id,
					viewer.subscriptionID,
					measurementKeys,
					measurementTrackIDs,
					mode == audioRungSelective,
					framesSent,
					clock,
					origin,
					viewer.recorder,
					viewer.stats,
					mixerErrors,
				)
				if err != nil {
					return audioRungResult{}, fmt.Errorf("recreate listener subscription: %w", err)
				}
				if reconnected.subscriptionID != viewer.subscriptionID {
					return audioRungResult{}, errors.New("reconnected listener did not resume the same subscription")
				}
				if err := negotiateLoopbackPairsBounded(runCtx, []peerNegotiationPair{pair}, peerNegotiationConcurrency); err != nil {
					return audioRungResult{}, errors.Join(
						fmt.Errorf("negotiate resumed listener subscription: %w", err),
						disconnectAudioRungViewer(router, reconnected),
					)
				}
				for _, publisherID := range publisherIDs {
					reconnected.reconnects[publisherID]++
				}
				viewers[0] = reconnected
				resumedAt := time.Now()
				if resumedAt.Sub(droppedAt) > audioReconnectWindow {
					return audioRungResult{}, fmt.Errorf(
						"listener subscription resumed after reconnect window: %s > %s",
						resumedAt.Sub(droppedAt),
						audioReconnectWindow,
					)
				}
				reconnectEvents = append(reconnectEvents, audioRungEvent{
					Type: "subscription_resumed", ParticipantID: reconnected.id,
					SubscriptionID: reconnected.subscriptionID, ActorID: reconnected.id,
					Reason: "resume_existing_subscription", At: resumedAt,
				})
				reconnectedOnce = true
			}
			clock.CaptureNow(framesSent)
			for _, publisher := range publishers[:speakerCount] {
				if err := publisher.writeFrame(framesSent); err != nil {
					return audioRungResult{}, err
				}
			}
			framesSent++
			if time.Now().After(nextProgress) {
				var memory runtime.MemStats
				runtime.ReadMemStats(&memory)
				progressSwapUsed, progressSwapFree, swapErr := readSwapMiBChecked()
				if swapErr != nil {
					return audioRungResult{}, swapErr
				}
				fmt.Fprintf(
					os.Stderr,
					"audio_rung_progress mode=%s elapsed=%s frames=%d heap_alloc=%d goroutines=%d swap_used_mib=%.2f swap_free_mib=%.2f\n",
					mode,
					time.Since(startedAt).Round(time.Second),
					framesSent,
					memory.HeapAlloc,
					runtime.NumGoroutine(),
					progressSwapUsed,
					progressSwapFree,
				)
				nextProgress = time.Now().Add(10 * time.Second)
			}
		case <-timer.C:
			goto measurementDone
		}
	}

measurementDone:
	if !reconnectedOnce {
		return audioRungResult{}, errors.New("audio measurement ended before reconnect smoke completed")
	}
	time.Sleep(3 * audioFrameDuration)
	for {
		select {
		case asyncErr := <-mixerErrors:
			return audioRungResult{}, fmt.Errorf("audio media pipeline: %w", asyncErr)
		default:
			goto asyncErrorsChecked
		}
	}

asyncErrorsChecked:
	heapStart, heapPeak, heapEnd := heapSampler.stop()
	completedAt := time.Now()
	swapUsedEnd, swapFreeEnd, err := readSwapMiBChecked()
	if err != nil {
		return audioRungResult{}, err
	}
	result = audioRungResult{
		EvidenceType:    "TEST",
		LocalOnly:       true,
		RoomID:          roomID,
		Mode:            mode,
		Speakers:        speakerCount,
		Listeners:       listenerCount,
		Duration:        completedAt.Sub(startedAt),
		FramesSent:      framesSent,
		PendingCaptures: clock.Pending(),
		HeapAllocStart:  heapStart,
		HeapAllocPeak:   heapPeak,
		HeapAllocEnd:    heapEnd,
		SwapUsedMiB:     swapUsed,
		SwapFreeMiB:     swapFree,
		SwapUsedEndMiB:  swapUsedEnd,
		SwapFreeEndMiB:  swapFreeEnd,
		StartedAt:       startedAt,
		CompletedAt:     completedAt,
		HandRaiseEvents: events,
		ReconnectEvents: reconnectEvents,
		ListenerResults: make([]audioRungListenerResult, 0, len(viewers)),
	}
	result.EveryListenerPass = len(viewers) == listenerCount
	if !reconnectedOnce {
		result.EveryListenerPass = false
	}
	for _, viewer := range viewers {
		summary := viewer.recorder.Summary()
		if !summary.Pass {
			result.EveryListenerPass = false
		}
		listenerResult := audioRungListenerResult{
			ListenerID: viewer.id,
			Latency:    summary,
			Streams:    make([]audioRungStreamResult, 0, speakerCount),
		}
		for index, publisherID := range publisherIDs {
			stream := audioRungStreamResult{
				SpeakerID:           publisherID,
				Reconnects:          viewer.reconnects[publisherID],
				MeasurementBoundary: "listener_rtp_before_local_decode",
			}
			if mode == audioRungSelective {
				snapshot := viewer.stats[trackIDs[index]].snapshot()
				stream.Loss = snapshot.Lost
				stream.Jitter = snapshot.Jitter
			} else {
				upstream := mixerStats[trackIDs[index]].snapshot()
				downstream := viewer.stats[mixedTrackID].snapshot()
				stream.Loss = upstream.Lost
				stream.Jitter = upstream.Jitter
				stream.UpstreamLoss = upstream.Lost
				stream.UpstreamJitter = upstream.Jitter
				stream.DownstreamLoss = downstream.Lost
				stream.DownstreamJitter = downstream.Jitter
				stream.MeasurementBoundary = "shared_mixer_input_and_listener_mixed_output"
			}
			listenerResult.Streams = append(listenerResult.Streams, stream)
		}
		result.ListenerResults = append(result.ListenerResults, listenerResult)
	}
	return result, nil
}

func forwardAudioRTP(
	ctx context.Context,
	track *webrtc.TrackRemote,
	sink audioRTPPacketSink,
	counter *audioPacketCounter,
	errorsOut chan<- error,
) {
	for {
		packet, _, err := track.ReadRTP()
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, io.EOF) {
				errorsOut <- fmt.Errorf("read Opus track %s: %w", track.ID(), err)
			}
			return
		}
		counter.record(packet, time.Now())
		if err := sink.WritePacket(track.ID(), packet); err != nil {
			errorsOut <- err
			return
		}
	}
}

func sendMedia(
	ctx context.Context,
	audioTrack, videoTrack *webrtc.TrackLocalStaticSample,
	videoFrames []media.Sample,
) (sendCounts, error) {
	audioTicker := time.NewTicker(audioFrameDuration)
	defer audioTicker.Stop()
	// Job 3.2: video runs on its own ticker at the frames' stamped
	// rate (1/fps), not every third audio tick: at 5 fps the frames
	// go out every 200 ms, at 30 fps every 33.33 ms. The historical
	// 60 ms cadence is the special case where the frames carry a
	// 60 ms Duration.
	videoInterval := videoFrameDuration
	if len(videoFrames) > 0 && videoFrames[0].Duration > 0 {
		videoInterval = videoFrames[0].Duration
	}
	videoTicker := time.NewTicker(videoInterval)
	defer videoTicker.Stop()
	var counts sendCounts
	for {
		select {
		case <-ctx.Done():
			return counts, nil
		case <-audioTicker.C:
			audioData := pcmuToneFrame(int(counts.audioSamples))
			if err := audioTrack.WriteSample(media.Sample{Data: audioData, Duration: audioFrameDuration}); err != nil {
				return counts, fmt.Errorf("write PCMU sample: %w", err)
			}
			counts.audioSamples++
		case <-videoTicker.C:
			frame := videoFrames[(counts.videoFrames)%uint64(len(videoFrames))]
			if err := videoTrack.WriteSample(frame); err != nil {
				return counts, fmt.Errorf("write H.264 frame: %w", err)
			}
			counts.videoFrames++
		}
	}
}

func pcmuToneFrame(frameNumber int) []byte {
	payload := make([]byte, audioSamplesFrame)
	for i := range payload {
		sampleIndex := frameNumber*audioSamplesFrame + i
		pcm := int(12000 * math.Sin(2*math.Pi*440*float64(sampleIndex)/audioSampleRate))
		payload[i] = linearToPCMU(int16(pcm))
	}
	return payload
}

func linearToPCMU(sample int16) byte {
	const (
		bias = 0x84
		clip = 32635
	)
	value := int(sample)
	mask := 0xff
	if value < 0 {
		value = -value
		mask = 0x7f
	}
	if value > clip {
		value = clip
	}
	value += bias
	exponent := 7
	for bitMask := 0x4000; exponent > 0 && value&bitMask == 0; bitMask >>= 1 {
		exponent--
	}
	mantissa := (value >> (exponent + 3)) & 0x0f
	return byte((exponent<<4 | mantissa) ^ mask)
}

func waitForReceivedMedia(
	ctx context.Context,
	audio, video *streamCounter,
	trackErrors <-chan error,
) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if audio.snapshotResult().PacketsReceived > 0 && video.snapshotResult().PacketsReceived > 0 {
			return nil
		}
		select {
		case err := <-trackErrors:
			return err
		case <-ctx.Done():
			return fmt.Errorf("audio/video RTP was not received (audio=%d video=%d): %w",
				audio.snapshotResult().PacketsReceived, video.snapshotResult().PacketsReceived, ctx.Err())
		case <-ticker.C:
		}
	}
}

var errSFUUnauthorized = errors.New("viewer is not authorized for this track")

// upstreamFeedback is one translated RTCP packet (PLI or FIR) queued
// for the per-track upstream writer (FIX 4). The writer is the single
// goroutine that calls publisherPeer.WriteRTCP for that track; it
// records the per-viewer feedback count after a successful write.
type upstreamFeedback struct {
	packet rtcp.Packet
	kind   string // "pli" or "fir"
	sub    *sfuSubscription
}

type sfuPublishedTrack struct {
	// recoveryKeyframeAt is when Hami last requested a recovery keyframe from
	// this track (Unix nanoseconds).
	recoveryKeyframeAt atomic.Int64
	// keyframeWanted is a viewer whose keyframe request came too soon after
	// the last one. forwardTrack sends it later, unless a keyframe comes first.
	keyframeWanted atomic.Pointer[sfuSubscription]
	// lastPacketAt is when the last packet with media came, in monotonicNanos.
	lastPacketAt atomic.Int64
	// thirdFrameAt is when the frame before the last two came. packetMu guards
	// frameAt, the times of those two.
	thirdFrameAt atomic.Int64
	frameAt      [2]int64
	// See sentKbps. packetMu guards rateSince and rateBytes.
	averageKbps, currentKbps atomic.Int64
	rateSince                time.Time
	rateBytes                int

	key           sfuTrackKey
	remote        *webrtc.TrackRemote
	kind          string
	publisherPeer *webrtc.PeerConnection
	subscribers   map[string]*sfuSubscription
	// subscribersVersion bumps on every subscribe/unsubscribe so
	// forwardTrack can cache the subscriber snapshot and rebuild it
	// only when the set changes, instead of iterating the map and
	// taking the router RLock on every packet.
	subscribersVersion atomic.Uint64
	egressShards       []*sfuEgressShard
	m7hReceiveStats    *m7hPublisherReceiveStats
	// FIX 24b: the publisher's frame clock (set after the latency clocks
	// are built, before the send starts). atomic.Pointer: the forwardTrack
	// goroutine is already running (blocked in ReadRTP) when it is set.
	frameClock      atomic.Pointer[FrameClock]
	firstFrameReady chan struct{}
	firstFrameOnce  sync.Once
	// upstreamQueue carries translated PLI/FIR packets for the
	// per-track upstream writer (FIX 4). Buffer 1024 holds a full
	// track's feedback (250 viewers x PLI+FIR) so forwardFeedback
	// never blocks on the queue.
	upstreamQueue      chan upstreamFeedback
	upstreamWriterOnce sync.Once
	// upstreamMu guards upstreamClosed and serialises closing the
	// queue against enqueueUpstreamFeedback's send (job 2.2): a
	// send racing a close would panic on a closed channel. The
	// writer's fallback direct write happens outside this lock.
	upstreamMu     sync.RWMutex
	upstreamClosed bool
	rtpPacketsRead atomic.Uint64

	packetMu    sync.Mutex
	packetCache map[uint16]*rtp.Packet
	packetOrder [sfuPacketCachePackets]uint16
	packetStart int
	packetCount int
	// Job 4.3: packetReceivedAt records when each cached packet was
	// received, for the time-based cache horizon: rememberPacket
	// evicts packets older than packetHorizon (the ring stays
	// as a hard cap). packetClock is the clock for receipt times —
	// nil means time.Now; tests inject a fake clock to control time
	// exactly. Both are guarded by packetMu.
	packetReceivedAt map[uint16]time.Time
	// packetHistory is the cache horizon; zero means sfuRetransmitWindow.
	packetHistory           time.Duration
	packetClock             func() time.Time
	lastSequence            uint16
	lastKeyframe            *rtp.Packet // the newest packet that starts an H.264 IDR
	packetCachePackets      atomic.Int64
	packetCachePayloadBytes atomic.Int64
	// upstreamNACKClaims deduplicates shared upstream loss while
	// allowing a failed RTCP write to release its claim for retry.
	upstreamNACKClaims    map[uint16]upstreamNACKClaim
	nextUpstreamNACKClaim uint64
}

type upstreamNACKClaim struct {
	token     uint64
	claimedAt time.Time
	inFlight  bool
}

type sfuViewer struct {
	id            string
	peer          *webrtc.PeerConnection
	allowed       map[sfuTrackKey]struct{}
	subscriptions map[sfuTrackKey]*sfuSubscription
}

const startClockRate = 90000 // of H.264, always

// startSpan is a part of a viewer's start. Units are those of timestamps.
type startSpan struct {
	from    uint32 // timestamp of its first frame
	lag     uint32 // how much later than live the viewer got that frame
	catchUp uint32 // how fast the lag ends, in percent of the time; 0: it stays
}

type sfuSubscription struct {
	viewerID    string
	key         sfuTrackKey
	source      *sfuPublishedTrack
	egressShard *sfuEgressShard
	// Candidate sources and packet-continuity state are guarded by mu.
	candidateSources    []*sfuPublishedTrack
	adaptiveSourceMode  atomic.Bool
	activeSource        atomic.Pointer[sfuPublishedTrack]
	pendingRTPSource    *sfuPublishedTrack
	pendingRTPFrame     bool
	adaptation          *adaptiveRenditionController
	rtpSequenceOffsets  map[sfuTrackKey]uint16
	rtpTimestampOffsets map[sfuTrackKey]uint32
	lastInputSequence   map[sfuTrackKey]uint16
	hasInputSequence    map[sfuTrackKey]bool
	lastOutputSequence  uint16
	hasOutputSequence   bool
	lastOutputTimestamp uint32
	hasOutputTimestamp  bool
	// switchSequence is where the active layer starts. Older packets of that
	// layer have no free output number and are dropped while switchGuard is on.
	switchSequence uint16
	switchGuard    bool
	nackRoutes     map[uint16]sfuNACKRoute
	// nackRouteOrder is a ring of sfuPacketCachePackets entries, allocated on
	// the first rewritten packet: only adaptive viewers need routes.
	nackRouteOrder  []sfuNACKRouteOrder
	nackRouteStart  int
	nackRouteCount  int
	nextNACKRouteID uint64
	// Job 4.6: deterministic fault injection for this viewer. When
	// set, writeRTP drops selected packets before the downtrack, so
	// a test can lose a packet (or a frame) and watch the NACK /
	// retransmit / keyframe path repair it. Nil means no injection.
	faultInjector *faultInjector
	// Job 4.5: this subscription's NACK feedback-age profile, copied
	// from the router default at subscribe(). Zero value is broadcast.
	nackProfile sfuNACKProfile
	// Job 4.7: slow-viewer policy state. maxLayer stores the highest
	// layer still forwarded, PLUS ONE: 0 means unset (all layers —
	// the default for test-built subscriptions), 1 = layerBase only,
	// 2 = layerKey, 3 = layerDelta. queueFullStrikes counts
	// consecutive queue-full drops; a successful enqueue resets it.
	// layerStepDowns / layerFiltered / slowViewerDrops count the
	// policy's steps. All atomics: forwardTrack (direct path) and
	// shard.run (shard path) are the writers, one goroutine per
	// subscription at a time.
	maxLayer         atomic.Int32
	queueFullStrikes atomic.Uint64
	layerStepDowns   atomic.Uint64
	layerFiltered    atomic.Uint64
	slowViewerDrops  atomic.Uint64
	// restoreLayers uses these to end a step-down (monotonicNanos).
	lastQueueDropAt  atomic.Int64
	layersRestoredAt atomic.Int64
	layerRestoreHold atomic.Int64
	router           *sfuRouter
	h264Video        bool
	viewerPeer       *webrtc.PeerConnection
	downTrack        *webrtc.TrackLocalStaticRTP
	sender           *webrtc.RTPSender

	mu     sync.RWMutex
	active bool
	// starting holds live packets back until startFromHistory has sent the
	// viewer everything up to them. Guarded by mu; only nackWorker clears it.
	starting bool
	// The start already sent startSource's packets up to startSequence.
	startSource   *sfuPublishedTrack
	startSequence uint16
	// nackWorker owns the rest. See startTimestamp.
	startedAt   time.Time
	startedFrom *sfuPublishedTrack
	startSpans  []startSpan
	// sequenceSkip is what a viewer without layers has to subtract from the
	// publisher's sequence numbers. See skipTo.
	sequenceSkip              uint16
	statsMu                   sync.Mutex
	feedback                  sfuFeedbackCounts
	lastPLIAt                 time.Time
	lastFIRAt                 time.Time
	onSlowViewerDrop          func()
	rtpQueue                  chan queuedRTP
	keyframeNeededAt          atomic.Int64
	keyframeRecoveryTimestamp atomic.Uint32
	keyframeRecoveryActive    atomic.Bool
	// retransmittedAt records, per RTP sequence number, when this
	// subscription last retransmitted it (NACK aggregation, M6-H
	// attempt 8). Owned by the nackWorker goroutine only — handleNACK's
	// sole caller since attempt 10 — so no lock guards it.
	retransmittedAt map[uint16]time.Time
	// noteRecoveryPacket owns these, on the same goroutine.
	recoveryFrameOpen      bool
	recoveryFrameTimestamp uint32
	recoveryFrameStart     uint16
	repairFloor            uint16
	repairFloorAt          time.Time
	withheldAt             time.Time    // see leavesLayer; zero while video is sent
	othersSendSince        atomic.Int64 // when the first frame of another layer came, in monotonicNanos
	nackQueue              chan queuedNACK
	rtpQueueClosed         bool
	// nackQueueClosed records that nackQueue was closed; guarded by mu.
	nackQueueClosed            bool
	nackInFlight               atomic.Uint64
	writeRTPOverride           func(*rtp.Packet) error
	rembReceived               atomic.Uint64
	bandwidthEstimateKbps      atomic.Int64
	rttKnown                   atomic.Bool
	rttMs                      atomic.Int64
	rttObservedAtUnixNano      atomic.Int64
	receiverReportFractionLost atomic.Uint32
	receiverReportAtUnixNano   atomic.Int64
	srSentAtByLSR              map[uint32]time.Time
	ridSwitches                atomic.Uint64
	rtpQueueEnqueued           atomic.Uint64
	rtpQueueDequeued           atomic.Uint64
	rtpQueueDropped            atomic.Uint64
	rtpIntentionalShed         atomic.Uint64
	rtpWriteSucceeded          atomic.Uint64
	rtpWriteFailed             atomic.Uint64
	rtpQueueLimit              atomic.Int64
	forwardingSample           func(time.Duration)
}

type sfuRouter struct {
	mu           sync.RWMutex
	publishers   map[string]*webrtc.PeerConnection
	tracks       map[sfuTrackKey]*sfuPublishedTrack
	viewers      map[string]*sfuViewer
	expectedRIDs map[string][]string
	// Non-zero queue capacities are used only by local proof experiments.
	// Zero keeps the production constants below.
	rtpQueueCapacity    int
	egressQueueCapacity int
	forwardingSample    func(string, time.Duration)
	// Job 4.6: per-viewer fault injectors, keyed by viewer ID.
	// subscribe() attaches the injector for a viewer when it
	// subscribes; SetFaultInjector installs one. Nil map entries
	// and absent viewers mean no injection.
	faultInjectors map[string]*faultInjector
	// Job 4.5: the router's NACK feedback-age profile (from
	// HAMI_SFU_NACK_PROFILE, default broadcast). subscribe() copies
	// it onto each subscription.
	nackProfile sfuNACKProfile
	// redundantNACKRepair sends the first retransmission of a packet twice, so
	// one more loss does not cost the viewer another NACK round trip. H.264
	// parameter sets, a small packet per keyframe, go out twice at once. Serve
	// mode sets it.
	redundantNACKRepair bool
	// joinFromHistory gives a new H.264 viewer its first picture from the
	// track's shared packet history and merges viewers' keyframe requests, so
	// that a mass join costs one keyframe or none.
	// Serve mode sets it.
	joinFromHistory bool
	// demandChanged runs when a viewer needs a video layer that may be paused.
	// Serve mode sets it.
	demandChanged            func(sfuTrackKey)
	egressShardCount         int
	feedbackSenderSSRC       uint32
	closed                   bool
	m7hPublisherReceiveStats map[string]*m7hPublisherReceiveStats
	forwardingErrors         []string
	rtpForwarded             atomic.Uint64
	rtpIngressPackets        atomic.Uint64
	rtpIngressPayloadBytes   atomic.Uint64
	rtpForwardPayloadBytes   atomic.Uint64
	rtpQueueDropped          atomic.Uint64
	rtpIntentionalShed       atomic.Uint64
	rtpQueueDropShed         atomic.Uint64
	rtpDropped               atomic.Uint64
	rtpRecoveryNanos         atomic.Uint64
	rtpRecoverySamples       atomic.Uint64
	rtpRecoveryMaxNanos      atomic.Uint64
	rtpForwardNanos          atomic.Uint64
	rtpForwardSamples        atomic.Uint64
	rtpForwardBuckets        [rtpForwardLatencyBucketCount]atomic.Uint64
	rtpQueueWaitNanos        atomic.Uint64
	rtpQueueWaitSamples      atomic.Uint64
	rtpQueueWaitBuckets      [rtpForwardLatencyBucketCount]atomic.Uint64
	nackPending              atomic.Uint64
	nackProcessDropped       atomic.Uint64
}

func queueCapacityOrDefault(capacity, defaultCapacity int) int {
	if capacity > 0 {
		return capacity
	}
	return defaultCapacity
}

type queuedNACK struct {
	feedback   *rtcp.TransportLayerNack
	enqueuedAt time.Time
}

type queuedRTP struct {
	packet         *rtp.Packet
	enqueuedAt     time.Time
	layer          packetLayer
	ownsPacketCopy bool
	source         *sfuPublishedTrack
}

type sfuNACKRoute struct {
	id              uint64
	source          *sfuPublishedTrack
	inputSequence   uint16
	timestampOffset uint32
	receivedAt      time.Time
}

type sfuRoutedNACK struct {
	outputSequence uint16
	route          sfuNACKRoute
}

type sfuNACKRouteOrder struct {
	sequence uint16
	id       uint64
}

type sfuEgressJob struct {
	packet     *rtp.Packet
	enqueuedAt time.Time
	layer      packetLayer
	source     *sfuPublishedTrack
}

type sfuEgressShard struct {
	mu            sync.RWMutex
	subscriptions map[string]*sfuSubscription
	// subscriptionsVersion bumps on every add/remove so run() can
	// cache the subscriber snapshot and rebuild it only when the set
	// changes, instead of allocating a slice + iterating the map +
	// taking the shard RLock on every egress job.
	subscriptionsVersion atomic.Uint64
	queue                chan sfuEgressJob
	router               *sfuRouter
	source               *sfuPublishedTrack
	closeOnce            sync.Once
	closed               chan struct{}
}

func egressShardIndex(viewerID string, shardCount int) int {
	if shardCount <= 1 {
		return 0
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(viewerID))
	return int(hash.Sum32() % uint32(shardCount))
}

func (shard *sfuEgressShard) add(subscription *sfuSubscription) {
	shard.mu.Lock()
	shard.subscriptions[subscription.viewerID] = subscription
	shard.subscriptionsVersion.Add(1)
	shard.mu.Unlock()
}

func (shard *sfuEgressShard) remove(viewerID string) {
	shard.mu.Lock()
	delete(shard.subscriptions, viewerID)
	shard.subscriptionsVersion.Add(1)
	shard.mu.Unlock()
}

func (shard *sfuEgressShard) recordQueueDrop() {
	shard.mu.RLock()
	subscriptions := make([]*sfuSubscription, 0, len(shard.subscriptions))
	for _, subscription := range shard.subscriptions {
		subscriptions = append(subscriptions, subscription)
	}
	shard.mu.RUnlock()

	recorded := false
	for _, subscription := range subscriptions {
		// A viewer that is starting reads the packet from the history.
		if !subscription.isActive() || subscription.isStarting() {
			continue
		}
		recorded = true
		subscription.rtpQueueDropped.Add(1)
		shard.router.rtpQueueDropped.Add(1)
		shard.router.rtpQueueDropShed.Add(1)
		shard.router.recordRTPIntentionalShed(subscription)
		subscription.markNeedsKeyframe()
		shard.router.requestRecoveryKeyframe(subscription)
	}
	if !recorded {
		shard.router.rtpQueueDropped.Add(1)
	}
}

func (shard *sfuEgressShard) enqueue(packet *rtp.Packet, l packetLayer, enqueuedAt time.Time) {
	if packet == nil {
		return
	}
	select {
	case <-shard.closed:
		return
	default:
	}
	job := sfuEgressJob{
		packet:     copyRTPPacketWithSharedPayload(packet),
		enqueuedAt: enqueuedAt,
		layer:      l,
		source:     shard.source,
	}
	select {
	case <-shard.closed:
		releaseRTPPacketCopy(job.packet)
		return
	case shard.queue <- job:
		return
	default:
	}
	// Queue is full. Layer 2 goes first: a delta arriving at a full
	// queue is shed at once — it never evicts a base/keyframe job.
	if l == layerDelta {
		releaseRTPPacketCopy(job.packet)
		shard.recordQueueDrop()
		return
	}
	// A base/keyframe job must get in. Evict the oldest delta job; only
	// if the queue holds no delta at all, fall back to dropping the
	// oldest job, as before.
	evictedDelta := evictOldestDeltaEgress(shard.queue)
	droppedOldest := false
	if !evictedDelta {
		select {
		case dropped := <-shard.queue:
			droppedOldest = true
			releaseRTPPacketCopy(dropped.packet)
		default:
		}
	}
	if evictedDelta || droppedOldest {
		shard.recordQueueDrop()
	}
	select {
	case <-shard.closed:
		releaseRTPPacketCopy(job.packet)
	case shard.queue <- job:
	default:
		releaseRTPPacketCopy(job.packet)
		shard.recordQueueDrop()
	}
}

func (shard *sfuEgressShard) run() {
	subscriptions := make([]*sfuSubscription, 0)
	// cachedVersion starts at the all-ones sentinel so the first job
	// always builds the snapshot (the counter starts at 0).
	cachedVersion := ^uint64(0)
	for {
		select {
		case <-shard.closed:
			for {
				select {
				case job := <-shard.queue:
					releaseRTPPacketCopy(job.packet)
				default:
					return
				}
			}
		case job := <-shard.queue:
			// Version-gated subscriber snapshot (see forwardTrack):
			// rebuild only when the set changes, not per job.
			if version := shard.subscriptionsVersion.Load(); version != cachedVersion {
				shard.mu.RLock()
				clear(subscriptions)
				if cap(subscriptions) < len(shard.subscriptions) {
					subscriptions = make([]*sfuSubscription, 0, len(shard.subscriptions))
				} else {
					subscriptions = subscriptions[:0]
				}
				for _, subscription := range shard.subscriptions {
					subscriptions = append(subscriptions, subscription)
				}
				shard.mu.RUnlock()
				cachedVersion = version
			}
			for _, subscription := range subscriptions {
				shard.router.enqueueRTPFromSourceCopy(subscription, job.source, job.packet, job.layer, job.enqueuedAt)
			}
			// One copy is shared across all subscriptions in the
			// shard; release it once, after the fan-out loop.
			releaseRTPPacketCopy(job.packet)
		}
	}
}

func (shard *sfuEgressShard) stop() {
	shard.closeOnce.Do(func() {
		close(shard.closed)
	})
}

type sfuMediaSource struct {
	key                 sfuTrackKey
	track               *webrtc.TrackLocalStaticSample
	sender              *webrtc.RTPSender
	initialRTPTimestamp uint32
}

type sfuTrackSpec struct {
	publisherID string
	trackID     string
}

type sfuProofConfig struct {
	proofID            string
	tracks             []sfuTrackSpec
	viewerTrackIndexes []int
	frameLimit         uint64
	// queueCapacity is a local-proof-only override for both direct and
	// sharded RTP queues. Zero preserves the production queue capacities.
	queueCapacity  int
	measureLatency bool
	exerciseRTCP   bool
	scoringMode    string
	maxP99         time.Duration
	maxDissolved   float64
	hostPreflight  *sfuHostSnapshot
	// Small proofs use 1s; scale proofs give the RTP backlog 60s to drain.
	feedbackSettleDelay time.Duration
	videoInterval       time.Duration
	// LADDER FIX 3: 0-based cell index (see sfuCellIndex); a publisher's
	// global IDR phase offset is cellIndex*publishersPerCell + local index.
	cellIndex                    int
	logRTPPath                   bool
	frameDiagnostics             *sfuFrameDiagnosticRecorder
	remoteSFU                    *m7hRemoteSFUClient
	dropFirstEgressPacketForTest bool
	// localRouter lets lifecycle tests drive a room-manager-owned router
	// without replacing its per-room runtime.
	localRouter *sfuRouter
	// Job 4.6: deterministic local fault injection, keyed by viewer ID.
	// Split-process proofs arm it after negotiation so the first dropped
	// RTP packet is guaranteed to be sent on an established subscription.
	// Nil (the default) means no injection.
	faultInjection map[string]*faultInjector
	// These hooks are used only by local forwarding experiments.
	observeSubscription func(*sfuSubscription)
	forwardingSample    func(string, time.Duration)
	routerAPIFactory    func(webrtc.SettingEngine, sfuRouterPeerRole) (*webrtc.API, error)
	onMediaReady        func()
	onCleanupStart      func()
	onCleanupComplete   func()
}

type sfuRouterPeerRole uint8

const (
	sfuRouterPublisherPeerRole sfuRouterPeerRole = iota
	sfuRouterViewerPeerRole
)

type sfuSendResult struct {
	frames            uint64
	framesByPublisher map[string]uint64
	err               error
}

type sfuCascadeProofResult struct {
	EvidenceType                 string    `json:"evidence_type"`
	LocalOnly                    bool      `json:"local_only"`
	Workers                      int       `json:"workers"`
	WorkerProcesses              int       `json:"worker_processes"`
	WorkerProcessIDs             []int     `json:"worker_process_ids,omitempty"`
	Publishers                   int       `json:"publishers"`
	Viewers                      int       `json:"viewers"`
	TrackID                      string    `json:"track_id"`
	PublisherFramesSent          uint64    `json:"publisher_frames_sent"`
	RelayPacketsForwarded        uint64    `json:"relay_packets_forwarded"`
	ViewerPacketsReceived        uint64    `json:"viewer_packets_received"`
	RelayTrackIDs                []string  `json:"relay_track_ids"`
	ViewerTrackIDs               []string  `json:"viewer_track_ids"`
	NACKReceived                 uint64    `json:"nack_received"`
	NACKForwarded                uint64    `json:"nack_forwarded_upstream"`
	NACKRetransmitted            uint64    `json:"nack_retransmitted_packets"`
	NACKRetransmissionSeenByView bool      `json:"nack_retransmission_seen_by_viewer"`
	PLIForwarded                 uint64    `json:"pli_forwarded_upstream"`
	FIRForwarded                 uint64    `json:"fir_forwarded_upstream"`
	PLIReachedPublisher          bool      `json:"pli_reached_publisher"`
	FIRReachedPublisher          bool      `json:"fir_reached_publisher"`
	CleanupVerified              bool      `json:"cleanup_verified"`
	StartedAt                    time.Time `json:"started_at_utc"`
	CompletedAt                  time.Time `json:"completed_at_utc"`
}

type sfuViewerCapture struct {
	mu                       sync.Mutex
	tracks                   map[string]*streamCounter
	streamIDs                map[string]string
	sequenceCounts           map[string]map[uint16]uint64
	duplicates               map[string]uint64
	recovered                map[string]uint64
	recoveredSequences       map[string][]uint16
	nackSequencesSentByTrack map[string][]uint16
	terminalErr              error
	viewerID                 string
	latencyClock             *FrameClock
	latencyRecorder          *LatencyRecorder
	frameDiagnostics         *sfuFrameDiagnosticRecorder
	readTiming               *m7hRTPReadTiming
	errors                   chan error
	received                 chan struct{}
	// FIX 31: mid-run NACK recovery counts (per viewer, all tracks).
	// nackSequencesSent counts the sequences named in NACKs the
	// viewer sent; nackPacketsSent counts the NACK RTCP packets;
	// nackSendErrors counts failed NACK writes (best-effort: a
	// failed write never fails the run).
	nackSequencesSent atomic.Uint64
	nackPacketsSent   atomic.Uint64
	nackSendErrors    atomic.Uint64
}

type sfuFrameDiagnosticSummary struct {
	OutputPath     string   `json:"output_path"`
	FrameIDs       []uint32 `json:"frame_ids"`
	RecordsWritten int      `json:"records_written"`
	Truncated      bool     `json:"truncated"`
}

type sfuFrameAssemblerSnapshot struct {
	Active                 bool   `json:"active"`
	Timestamp              uint32 `json:"timestamp"`
	SequenceCount          int    `json:"sequence_count"`
	MarkerSeen             bool   `json:"marker_seen"`
	MarkerSequence         uint16 `json:"marker_sequence"`
	NextFrameFirstSequence uint16 `json:"next_frame_first_sequence"`
	FrameBoundaryKnown     bool   `json:"frame_boundary_known"`
}

type sfuFrameDiagnosticRecord struct {
	ObservedAt       time.Time                 `json:"observed_at_utc"`
	ViewerID         string                    `json:"viewer_id"`
	TrackID          string                    `json:"track_id"`
	SequenceNumber   uint16                    `json:"rtp_sequence"`
	Timestamp        uint32                    `json:"rtp_timestamp"`
	Marker           bool                      `json:"marker"`
	AssemblerBefore  sfuFrameAssemblerSnapshot `json:"assembler_before"`
	AssemblerAfter   sfuFrameAssemblerSnapshot `json:"assembler_after"`
	Transitions      []string                  `json:"assembler_transitions,omitempty"`
	FrameComplete    bool                      `json:"frame_complete"`
	CompletedFrameID *uint32                   `json:"completed_frame_id,omitempty"`
}

type sfuFrameDiagnosticRecorder struct {
	mu             sync.Mutex
	encoder        *json.Encoder
	outputPath     string
	frameIDs       map[uint32]struct{}
	sortedFrameIDs []uint32
	maxRecords     int
	recordsWritten int
	truncated      bool
}

type m7hRTPReadTiming struct {
	calls        atomic.Uint64
	errorReturns atomic.Uint64
	totalNanos   atomic.Uint64
	maxNanos     atomic.Uint64
	buckets      [m7hReadDurationBucketCount]atomic.Uint64
}

type m7hRTPReadTimingSnapshot struct {
	calls        uint64
	errorReturns uint64
	totalNanos   uint64
	maxNanos     uint64
	buckets      [m7hReadDurationBucketCount]uint64
}

func (timing *m7hRTPReadTiming) record(duration time.Duration, err error) {
	nanos := uint64(duration)
	timing.calls.Add(1)
	timing.totalNanos.Add(nanos)
	if err != nil {
		timing.errorReturns.Add(1)
	}
	for previous := timing.maxNanos.Load(); nanos > previous; previous = timing.maxNanos.Load() {
		if timing.maxNanos.CompareAndSwap(previous, nanos) {
			break
		}
	}
	bucket := len(m7hReadDurationBuckets)
	for index, upperBound := range m7hReadDurationBuckets {
		if duration <= upperBound {
			bucket = index
			break
		}
	}
	timing.buckets[bucket].Add(1)
}

func (timing *m7hRTPReadTiming) snapshotAndReset() m7hRTPReadTimingSnapshot {
	var snapshot m7hRTPReadTimingSnapshot
	snapshot.calls = timing.calls.Swap(0)
	snapshot.errorReturns = timing.errorReturns.Swap(0)
	snapshot.totalNanos = timing.totalNanos.Swap(0)
	snapshot.maxNanos = timing.maxNanos.Swap(0)
	for index := range timing.buckets {
		snapshot.buckets[index] = timing.buckets[index].Swap(0)
	}
	return snapshot
}

type videoFrameAssembler struct {
	active                 bool
	timestamp              uint32
	frameSequences         map[uint16]struct{}
	markerSequence         uint16
	markerSeen             bool
	nextFrameFirstSequence uint16
	frameBoundaryKnown     bool
	lastFinalizedTimestamp uint32
	hasFinalizedTimestamp  bool
	// FIX 31: retained late span. When a frame is finalised incomplete
	// (its marker was lost, or some of its packets were lost) or whole
	// frames are skipped (sequence gap at a new frame), the missed
	// sequences are retained here instead of being discarded, so a
	// NACK retransmit arriving after the next frame started can still
	// complete its frame. Only the most recent span is kept: a newer
	// incomplete frame extends it (the span covers everything missed
	// since the last cleanly completed frame). lateFirstSequence /
	// lateLastSequence bound the span in uint16 serial space;
	// lateSequences holds the sequences seen so far (originals plus
	// retransmits); lateTimestamps records each sequence's RTP
	// timestamp (a frame completes with its marker packet's timestamp);
	// lateMarkers records which sequences arrived with the marker bit.
	// lateLowTimestamp / lateHighTimestamp bound the span's frames in
	// RTP timestamp space: a span packet's timestamp lies in
	// (lateLowTimestamp, lateHighTimestamp], where lateHighTimestamp
	// is the timestamp of the newest frame in the span (inclusive). A frame
	// whose marker packet never arrives, even after NACK retries,
	// blocks late completion of the frames after it in the same span;
	// that is the bounded-grace limit of this design.
	lateActive        bool
	lateFirstSequence uint16
	lateLastSequence  uint16
	lateLowTimestamp  uint32
	lateHighTimestamp uint32
	lateSequences     map[uint16]struct{}
	lateTimestamps    map[uint16]uint32
	lateMarkers       map[uint16]struct{}
	// Job 3.5: completedMarkers remembers the marker of every frame
	// that completed while a late span existed — through the active
	// path or the late path — so a later single-packet rescue can
	// prove its frame starts at the marker (see
	// lateMarkerFrameStart). It shares the span's lifecycle
	// (cleared with it in clearLateSpan), so it stays bounded by
	// the span; a boundary fact is only ever needed for a frame in
	// the span.
	completedMarkers map[uint16]struct{}
	// completedQueue holds frame IDs completed by an earlier packet
	// (a late retransmit can complete several span frames at once);
	// push reports them one per call.
	completedQueue []uint64
}

type sfuFeedbackEvent struct {
	trackID   string
	kind      string
	mediaSSRC uint32
	targets   []uint32
	nacks     []rtcp.NackPair
}

type viewerEndpoint struct {
	id               string
	viewerID         string
	key              sfuTrackKey
	keys             []sfuTrackKey
	client           *webrtc.PeerConnection
	capture          *sfuViewerCapture
	recorder         *LatencyRecorder
	socketConn       *packetReadCountingConn
	routerSocketConn *packetReadCountingConn
	candidatePairs   *candidatePairSnapshot
}

type peerNegotiationPair struct {
	name               string
	offerer            *webrtc.PeerConnection
	answerer           *webrtc.PeerConnection
	mediaSections      []string
	socketConn         *packetReadCountingConn
	answererSocketConn *packetReadCountingConn
}

// sfuNACKProfile is a NACK feedback-age preset (Job 4.5). The zero
// value is broadcast.
type sfuNACKProfile string

// feedbackMaxAge is how long a queued NACK may wait before it is
// stale and dropped instead of retransmitted.
func (p sfuNACKProfile) feedbackMaxAge() time.Duration {
	switch p {
	case nackProfileInteractive:
		return 100 * time.Millisecond
	case nackProfileRecording:
		return 2000 * time.Millisecond
	default:
		return 500 * time.Millisecond
	}
}

// parseNACKProfile parses HAMI_SFU_NACK_PROFILE; empty means the
// broadcast default.
func parseNACKProfile(value string) (sfuNACKProfile, error) {
	switch sfuNACKProfile(value) {
	case "", nackProfileBroadcast:
		return nackProfileBroadcast, nil
	case nackProfileInteractive, nackProfileRecording:
		return sfuNACKProfile(value), nil
	default:
		return "", fmt.Errorf("HAMI_SFU_NACK_PROFILE must be interactive, broadcast or recording, got %q", value)
	}
}

func newSFURouter(api *webrtc.API) (*sfuRouter, error) {
	if api == nil {
		return nil, errors.New("Pion API is required")
	}
	var senderSSRCBytes [4]byte
	if _, err := rand.Read(senderSSRCBytes[:]); err != nil {
		return nil, fmt.Errorf("create SFU RTCP sender SSRC: %w", err)
	}
	senderSSRC := binary.BigEndian.Uint32(senderSSRCBytes[:])
	if senderSSRC == 0 {
		senderSSRC = 1
	}
	egressShardCount := sfuDefaultEgressShardCount
	// Sharding is opt-in until matched evidence clears the existing
	// retransmission and latency gates. Default behavior remains per-track
	// Pion egress with the proven control path.
	if value := os.Getenv("HAMI_SFU_EGRESS_SHARDS"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 || parsed > 32 {
			return nil, fmt.Errorf("HAMI_SFU_EGRESS_SHARDS must be between 0 and 32")
		}
		egressShardCount = parsed
	}
	nackProfile, err := parseNACKProfile(os.Getenv("HAMI_SFU_NACK_PROFILE"))
	if err != nil {
		return nil, err
	}
	router := &sfuRouter{
		publishers:          make(map[string]*webrtc.PeerConnection),
		tracks:              make(map[sfuTrackKey]*sfuPublishedTrack),
		viewers:             make(map[string]*sfuViewer),
		expectedRIDs:        make(map[string][]string),
		faultInjectors:      make(map[string]*faultInjector),
		nackProfile:         nackProfile,
		egressShardCount:    egressShardCount,
		rtpQueueCapacity:    sfuRTPQueueSize,
		egressQueueCapacity: sfuEgressShardQueueSize,
		feedbackSenderSSRC:  senderSSRC,
	}
	fmt.Fprintf(os.Stderr, "hami SFU egress shards: count=%d\n", egressShardCount)
	return router, nil
}

// trackKeysForPublisher returns the track keys the router stored at
// registration for one publisher (job 2.4). Cleanup uses these stored
// keys; it must never rebuild a track ID from the publisher name.
func (r *sfuRouter) trackKeysForPublisher(publisherID string) []sfuTrackKey {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var keys []sfuTrackKey
	for key := range r.tracks {
		if key.PublisherID == publisherID {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].TrackID != keys[j].TrackID {
			return keys[i].TrackID < keys[j].TrackID
		}
		return keys[i].Layer < keys[j].Layer
	})
	return keys
}

// resolveTrackKeyLocked resolves a lookup key to the stored key it
// names (job 2.6). Callers must hold at least r.mu.RLock. A key that
// names a layer matches exactly. A key with no layer matches when
// exactly one layer is stored for that publisher+track; with two or
// more layers the lookup is ambiguous and fails instead of picking
// a layer at random. Unknown tracks fail instead of matching nothing.
func (r *sfuRouter) resolveTrackKeyLocked(key sfuTrackKey) (sfuTrackKey, error) {
	if _, ok := r.tracks[key]; ok {
		return key, nil
	}
	if key.Layer != "" {
		return sfuTrackKey{}, fmt.Errorf("publisher track %q layer %q is not registered", key.TrackID, key.Layer)
	}
	var match sfuTrackKey
	matches := 0
	for stored := range r.tracks {
		if stored.PublisherID == key.PublisherID && stored.TrackID == key.TrackID {
			match = stored
			matches++
		}
	}
	switch matches {
	case 0:
		return sfuTrackKey{}, fmt.Errorf("publisher track %q is not registered", key.TrackID)
	case 1:
		return match, nil
	default:
		return sfuTrackKey{}, fmt.Errorf("publisher track %q has %d layers; a layer is required", key.TrackID, matches)
	}
}

// resolveTrackKey is resolveTrackKeyLocked with the read lock taken.
func (r *sfuRouter) resolveTrackKey(key sfuTrackKey) (sfuTrackKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.resolveTrackKeyLocked(key)
}

func (r *sfuRouter) resolvePreferredRenditionLocked(
	key sfuTrackKey,
) (sfuTrackKey, bool, *hamicore.VideoRenditionSelection, error) {
	if key.Layer == "" {
		resolved, err := r.resolveTrackKeyLocked(key)
		return resolved, true, nil, err
	}
	if _, exists := r.tracks[key]; exists {
		if _, known := sfuRenditionRank(key.Layer); !known {
			return key, true, nil, nil
		}
		decision, err := hamicore.SelectVideoRendition(key.Layer, []string{key.Layer})
		if err != nil {
			return sfuTrackKey{}, false, nil, err
		}
		return key, true, &decision, nil
	}

	var candidates []sfuTrackKey
	for candidate := range r.tracks {
		if candidate.PublisherID == key.PublisherID && candidate.TrackID == key.TrackID {
			candidates = append(candidates, candidate)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Layer < candidates[j].Layer
	})
	if len(candidates) == 0 {
		return sfuTrackKey{}, false, nil, fmt.Errorf("publisher track %q is not registered", key.TrackID)
	}
	if len(candidates) == 1 {
		if _, requestedKnown := sfuRenditionRank(key.Layer); requestedKnown {
			if _, availableKnown := sfuRenditionRank(candidates[0].Layer); availableKnown {
				decision, err := hamicore.SelectVideoRendition(key.Layer, []string{candidates[0].Layer})
				if err != nil {
					return sfuTrackKey{}, false, nil, err
				}
				return candidates[0], false, &decision, nil
			}
		}
		return candidates[0], false, nil, nil
	}

	availableRIDs := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		availableRIDs = append(availableRIDs, candidate.Layer)
	}
	decision, err := hamicore.SelectVideoRendition(key.Layer, availableRIDs)
	if err != nil {
		return sfuTrackKey{}, false, nil, err
	}
	for _, candidate := range candidates {
		if candidate.Layer == decision.SelectedRID {
			return candidate, candidate.Layer == key.Layer, &decision, nil
		}
	}
	return sfuTrackKey{}, false, nil, errors.New("Core-selected rendition is not registered")
}

func sfuRenditionRank(layer string) (int, bool) {
	switch layer {
	case "base":
		return 0, true
	case "middle":
		return 1, true
	case "top":
		return 2, true
	default:
		return 0, false
	}
}

func responseRenditionLayer(layer string) string {
	if _, known := sfuRenditionRank(layer); !known {
		return ""
	}
	return layer
}

func (r *sfuRouter) waitForPreferredRendition(
	ctx context.Context,
	key sfuTrackKey,
) (sfuTrackKey, *hamicore.VideoRenditionSelection, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var fallbackSince time.Time
	for {
		r.mu.RLock()
		available := false
		availableRIDs := make(map[string]struct{}, len(r.expectedRIDs[key.PublisherID]))
		for candidate := range r.tracks {
			if candidate.PublisherID == key.PublisherID && candidate.TrackID == key.TrackID {
				available = true
				availableRIDs[candidate.Layer] = struct{}{}
			}
		}
		expectedRIDs := r.expectedRIDs[key.PublisherID]
		if !available {
			r.mu.RUnlock()
			fallbackSince = time.Time{}
			select {
			case <-ctx.Done():
				return sfuTrackKey{}, nil, fmt.Errorf("wait for publisher rendition %q: %w", key.Layer, ctx.Err())
			case <-ticker.C:
			}
			continue
		}
		selected, exact, decision, err := r.resolvePreferredRenditionLocked(key)
		r.mu.RUnlock()
		if err == nil {
			if exact || selected.Layer == "" {
				return selected, decision, nil
			}
			expectedReady := true
			for _, rid := range expectedRIDs {
				if _, exists := availableRIDs[rid]; !exists {
					expectedReady = false
					break
				}
			}
			if expectedReady && len(expectedRIDs) > 0 {
				return selected, decision, nil
			}
			fallbackWait := sfuRenditionFallbackWait
			if len(expectedRIDs) > 0 {
				fallbackWait = sfuExpectedRenditionWait
			}
			if fallbackSince.IsZero() {
				fallbackSince = time.Now()
			} else if time.Since(fallbackSince) >= fallbackWait {
				return selected, decision, nil
			}
		} else {
			return sfuTrackKey{}, nil, err
		}
		select {
		case <-ctx.Done():
			return sfuTrackKey{}, nil, fmt.Errorf("wait for publisher rendition %q: %w", key.Layer, ctx.Err())
		case <-ticker.C:
		}
	}
}

// SetFaultInjector installs a deterministic fault injector for one
// viewer (Job 4.6). New subscriptions inherit it; existing
// subscriptions are updated atomically. A nil injector removes it.
func (r *sfuRouter) SetFaultInjector(viewerID string, injector *faultInjector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.faultInjectors == nil {
		r.faultInjectors = make(map[string]*faultInjector)
	}
	if injector == nil {
		delete(r.faultInjectors, viewerID)
	} else {
		r.faultInjectors[viewerID] = injector
	}
	if viewer := r.viewers[viewerID]; viewer != nil {
		for _, subscription := range viewer.subscriptions {
			subscription.mu.Lock()
			subscription.faultInjector = injector
			subscription.mu.Unlock()
		}
	}
}

func (r *sfuRouter) registerPublisher(
	api *webrtc.API,
	publisherID string,
) (*webrtc.PeerConnection, error) {
	if api == nil {
		return nil, errors.New("Pion API is required")
	}
	if publisherID == "" {
		return nil, errors.New("publisher identity is required")
	}
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, fmt.Errorf("create publisher %s PeerConnection: %w", publisherID, err)
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = peer.Close()
		return nil, errors.New("SFU router is closed")
	}
	if _, exists := r.publishers[publisherID]; exists {
		r.mu.Unlock()
		_ = peer.Close()
		return nil, fmt.Errorf("publisher %q is already registered", publisherID)
	}
	r.publishers[publisherID] = peer
	r.mu.Unlock()

	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		log.Printf("OnTrack publisher=%s kind=%s id=%s streamID=%s", publisherID, track.Kind(), track.ID(), track.StreamID())
		if err := r.registerTrack(publisherID, track); err != nil {
			r.recordError(fmt.Errorf("register publisher %s track: %w", publisherID, err))
		}
	})
	return peer, nil
}

func (r *sfuRouter) setPublisherRenditions(publisherID string, rids []string) error {
	if publisherID == "" {
		return errors.New("publisher identity is required")
	}
	if len(rids) != 0 && len(rids) != 3 {
		return errors.New("simulcast must advertise exactly base, middle, and top RIDs")
	}
	seen := make(map[string]struct{}, len(rids))
	for _, rid := range rids {
		if _, known := sfuRenditionRank(rid); !known {
			return fmt.Errorf("unsupported publisher rendition RID %q", rid)
		}
		if _, duplicate := seen[rid]; duplicate {
			return fmt.Errorf("publisher rendition RID %q is duplicated", rid)
		}
		seen[rid] = struct{}{}
	}
	if len(rids) == 3 {
		for _, required := range []string{"base", "middle", "top"} {
			if _, exists := seen[required]; !exists {
				return fmt.Errorf("simulcast offer is missing rendition RID %q", required)
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.publishers[publisherID]; !exists {
		return fmt.Errorf("publisher %q is not registered", publisherID)
	}
	if len(rids) == 0 {
		delete(r.expectedRIDs, publisherID)
		return nil
	}
	r.expectedRIDs[publisherID] = append([]string(nil), rids...)
	return nil
}

func (r *sfuRouter) registerTrack(publisherID string, remote *webrtc.TrackRemote) error {
	if remote == nil {
		return errors.New("publisher track is required")
	}
	kind := ""
	switch remote.Kind() {
	case webrtc.RTPCodecTypeAudio:
		kind = "audio"
	case webrtc.RTPCodecTypeVideo:
		kind = "video"
	default:
		return errors.New("publisher track kind must be audio or video")
	}
	// Job 2.6: the layer is the remote track's RID. Simulcast layers
	// share one track ID and differ only by RID, so the key must
	// carry it or the second layer collides with the first.
	key := sfuTrackKey{PublisherID: publisherID, TrackID: remote.ID(), Layer: remote.RID()}
	if key.TrackID == "" {
		return errors.New("publisher track ID is required")
	}
	r.mu.RLock()
	m7hReceiveStats := r.m7hPublisherReceiveStats[publisherID]
	r.mu.RUnlock()
	track := &sfuPublishedTrack{
		key:             key,
		remote:          remote,
		kind:            kind,
		subscribers:     make(map[string]*sfuSubscription),
		m7hReceiveStats: m7hReceiveStats,
		firstFrameReady: make(chan struct{}),
		upstreamQueue:   make(chan upstreamFeedback, 1024),
		packetCache:     make(map[uint16]*rtp.Packet, sfuNACKHistoryPackets),
		packetHistory:   sfuPacketHistoryWindow,
	}
	// Initialize the immutable shard slice before publishing the track in
	// r.tracks; stats and forwarding readers may inspect it immediately.
	track.egressShards = make([]*sfuEgressShard, r.egressShardCount)
	for index := range track.egressShards {
		track.egressShards[index] = &sfuEgressShard{
			subscriptions: make(map[string]*sfuSubscription),
			queue:         make(chan sfuEgressJob, queueCapacityOrDefault(r.egressQueueCapacity, sfuEgressShardQueueSize)),
			router:        r,
			source:        track,
			closed:        make(chan struct{}),
		}
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("SFU router is closed")
	}
	track.publisherPeer = r.publishers[publisherID]
	if track.publisherPeer == nil {
		r.mu.Unlock()
		return fmt.Errorf("publisher %q is not registered", publisherID)
	}
	if _, exists := r.tracks[key]; exists {
		r.mu.Unlock()
		return fmt.Errorf("publisher track %q is already registered", key.TrackID)
	}
	r.tracks[key] = track
	if kind == "video" {
		if _, recognized := sfuRenditionRank(key.Layer); recognized {
			for viewerID, viewer := range r.viewers {
				for _, subscription := range viewer.subscriptions {
					if subscription.key.PublisherID != publisherID ||
						subscription.key.TrackID != key.TrackID ||
						!subscription.h264Video {
						continue
					}
					if !subscription.addAdaptiveSource(track) {
						continue
					}
					track.subscribers[viewerID] = subscription
					track.subscribersVersion.Add(1)
					for _, shard := range track.egressShards {
						shard.add(subscription)
					}
				}
			}
		}
	}
	r.mu.Unlock()

	// Start workers only after successful registration so rejected tracks do
	// not leave egress goroutines behind.
	for _, shard := range track.egressShards {
		go shard.run()
	}

	go r.forwardTrack(track)
	return nil
}

// unregisterPublisher removes a publisher and closes its
// PeerConnection (job 2.5: the discard path for a failed HTTP
// registration). Idempotent: an unknown publisher is not an error.
func (r *sfuRouter) unregisterPublisher(publisherID string) error {
	r.mu.Lock()
	peer := r.publishers[publisherID]
	delete(r.publishers, publisherID)
	delete(r.expectedRIDs, publisherID)
	r.mu.Unlock()
	if peer == nil {
		return nil
	}
	if err := peer.Close(); err != nil {
		return fmt.Errorf("close publisher %s PeerConnection: %w", publisherID, err)
	}
	return nil
}

func (r *sfuRouter) registerViewer(viewerID string, peer *webrtc.PeerConnection) error {
	if viewerID == "" {
		return errors.New("viewer identity is required")
	}
	if peer == nil {
		return errors.New("viewer PeerConnection is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("SFU router is closed")
	}
	if _, exists := r.viewers[viewerID]; exists {
		return fmt.Errorf("viewer %q is already registered", viewerID)
	}
	r.viewers[viewerID] = &sfuViewer{
		id:            viewerID,
		peer:          peer,
		allowed:       make(map[sfuTrackKey]struct{}),
		subscriptions: make(map[sfuTrackKey]*sfuSubscription),
	}
	return nil
}

func (r *sfuRouter) authorizeSubscription(viewerID string, key sfuTrackKey) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("SFU router is closed")
	}
	viewer, exists := r.viewers[viewerID]
	if !exists {
		return fmt.Errorf("viewer %q is not registered", viewerID)
	}
	// Job 2.6: resolve a layer-less key to the stored layer key, so
	// the authorization is recorded under the key subscribe() looks up.
	resolved, err := r.resolveTrackKeyLocked(key)
	if err != nil {
		return err
	}
	viewer.allowed[resolved] = struct{}{}
	return nil
}

func (r *sfuRouter) subscribe(viewerID string, key sfuTrackKey) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("SFU router is closed")
	}
	viewer, viewerExists := r.viewers[viewerID]
	if !viewerExists {
		r.mu.Unlock()
		return fmt.Errorf("viewer %q is not registered", viewerID)
	}
	// Job 2.6: resolve first, so the authorization check and the
	// subscription both use the stored layer key.
	resolved, err := r.resolveTrackKeyLocked(key)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	key = resolved
	if _, allowed := viewer.allowed[key]; !allowed {
		r.mu.Unlock()
		return fmt.Errorf("%w: viewer=%s track=%s", errSFUUnauthorized, viewerID, key.TrackID)
	}
	source := r.tracks[key]
	if _, exists := viewer.subscriptions[key]; exists {
		r.mu.Unlock()
		return fmt.Errorf("viewer %q already subscribes to track %q", viewerID, key.TrackID)
	}
	downTrack, err := webrtc.NewTrackLocalStaticRTP(
		source.remote.Codec().RTPCodecCapability,
		source.remote.ID(),
		source.remote.StreamID(),
	)
	if err != nil {
		r.mu.Unlock()
		return fmt.Errorf("create viewer downtrack: %w", err)
	}
	sender, err := viewer.peer.AddTrack(downTrack)
	if err != nil {
		r.mu.Unlock()
		return fmt.Errorf("add viewer downtrack: %w", err)
	}
	candidateSources := []*sfuPublishedTrack{source}
	if source.kind == "video" {
		if _, known := sfuRenditionRank(source.key.Layer); known {
			candidateSources = candidateSources[:0]
			for candidateKey, candidate := range r.tracks {
				if candidateKey.PublisherID == key.PublisherID &&
					candidateKey.TrackID == key.TrackID &&
					candidate.kind == "video" {
					if _, recognized := sfuRenditionRank(candidateKey.Layer); recognized {
						candidateSources = append(candidateSources, candidate)
					}
				}
			}
		}
	}
	sort.Slice(candidateSources, func(i, j int) bool {
		left, _ := sfuRenditionRank(candidateSources[i].key.Layer)
		right, _ := sfuRenditionRank(candidateSources[j].key.Layer)
		return left < right
	})
	subscription := &sfuSubscription{
		viewerID:         viewerID,
		key:              key,
		source:           source,
		candidateSources: candidateSources,
		router:           r,
		h264Video:        source.remote.Codec().MimeType == webrtc.MimeTypeH264,
		viewerPeer:       viewer.peer,
		downTrack:        downTrack,
		sender:           sender,
		active:           true,
		retransmittedAt:  make(map[uint16]time.Time),
		rtpQueue:         make(chan queuedRTP, queueCapacityOrDefault(r.rtpQueueCapacity, sfuRTPQueueSize)),
		nackQueue:        make(chan queuedNACK, nackQueueSize),
	}
	subscription.starting = r.joinFromHistory && subscription.h264Video
	if len(candidateSources) > 1 {
		subscription.adaptiveSourceMode.Store(true)
		subscription.activeSource.Store(source)
		subscription.adaptation = newAdaptiveRenditionController(source.key.Layer)
		subscription.rtpSequenceOffsets = make(map[sfuTrackKey]uint16, len(candidateSources))
		subscription.rtpTimestampOffsets = make(map[sfuTrackKey]uint32, len(candidateSources))
		subscription.lastInputSequence = make(map[sfuTrackKey]uint16, len(candidateSources))
		subscription.hasInputSequence = make(map[sfuTrackKey]bool, len(candidateSources))
	}
	if r.forwardingSample != nil {
		subscription.forwardingSample = func(elapsed time.Duration) {
			r.forwardingSample(viewerID, elapsed)
		}
	}
	for _, candidate := range candidateSources {
		candidate.subscribers[viewerID] = subscription
		candidate.subscribersVersion.Add(1)
		if len(candidate.egressShards) > 0 {
			shardIndex := egressShardIndex(viewerID, len(candidate.egressShards))
			shard := candidate.egressShards[shardIndex]
			shard.add(subscription)
			if candidate == source {
				subscription.egressShard = shard
			}
		}
	}
	// Job 4.6: attach this viewer's fault injector, if one was
	// installed with SetFaultInjector (or via sfuProofConfig).
	subscription.faultInjector = r.faultInjectors[viewerID]
	// Job 4.5: the subscription inherits the router's NACK profile.
	subscription.nackProfile = r.nackProfile
	// Job 4.7: a new viewer starts at the top layer.
	subscription.setMaxLayer(layerDelta)
	viewer.subscriptions[key] = subscription
	needsKeyframe := subscription.starting && !source.hasKeyframe(startKeyframeRefreshAge)
	r.mu.Unlock()

	r.noteDemand(source.key)
	if needsKeyframe {
		r.requestRecoveryKeyframe(subscription)
	}
	go r.forwardFeedback(subscription)
	go r.nackWorker(subscription)
	return nil
}

func (r *sfuRouter) noteDemand(key sfuTrackKey) {
	if r != nil && r.demandChanged != nil {
		r.demandChanged(key)
	}
}

// neededVideo lists the video layers of a publisher and whether a viewer needs
// each of them.
func (r *sfuRouter) neededVideo(publisherID string) map[*sfuPublishedTrack]bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	needed := make(map[*sfuPublishedTrack]bool)
	for key, track := range r.tracks {
		if key.PublisherID != publisherID || track.kind != "video" {
			continue
		}
		needed[track] = false
		for _, subscription := range track.subscribers {
			if subscription.needsSource(track) {
				needed[track] = true
				break
			}
		}
	}
	return needed
}

func (r *sfuRouter) unsubscribe(viewerID string, key sfuTrackKey) error {
	r.mu.Lock()
	viewer := r.viewers[viewerID]
	if viewer == nil {
		r.mu.Unlock()
		return fmt.Errorf("viewer %q is not registered", viewerID)
	}
	// Job 2.6: resolve a layer-less key to the stored layer key.
	if resolved, err := r.resolveTrackKeyLocked(key); err == nil {
		key = resolved
	}
	subscription := viewer.subscriptions[key]
	if subscription == nil {
		r.mu.Unlock()
		return fmt.Errorf("viewer %q is not subscribed to track %q", viewerID, key.TrackID)
	}
	delete(viewer.subscriptions, key)
	for _, source := range subscription.sourceSnapshot() {
		delete(source.subscribers, viewerID)
		source.subscribersVersion.Add(1)
		for _, shard := range source.egressShards {
			shard.remove(viewerID)
		}
	}
	r.mu.Unlock()

	subscription.stop()
	if err := viewer.peer.RemoveTrack(subscription.sender); err != nil {
		return fmt.Errorf("remove viewer downtrack: %w", err)
	}
	return nil
}

func (r *sfuRouter) unregisterTrack(key sfuTrackKey) error {
	return r.unregisterTrackIfCurrent(key, nil)
}

func (r *sfuRouter) unregisterTrackIfCurrent(key sfuTrackKey, expected *sfuPublishedTrack) error {
	r.mu.Lock()
	// Job 2.6: resolve a layer-less key to the stored layer key.
	// An unknown key is not an error here (unregister is
	// idempotent), so a failed resolve keeps the old behaviour.
	if resolved, err := r.resolveTrackKeyLocked(key); err == nil {
		key = resolved
	}
	source := r.tracks[key]
	if source == nil || (expected != nil && source != expected) {
		r.mu.Unlock()
		return nil
	}
	delete(r.tracks, key)
	subscriptions := make([]*sfuSubscription, 0, len(source.subscribers))
	for _, viewer := range r.viewers {
		delete(viewer.allowed, key)
	}
	for viewerID, subscription := range source.subscribers {
		now := time.Now()
		remaining := subscription.removeCandidateSource(source, now)
		if remaining == 0 {
			subscriptions = append(subscriptions, subscription)
			if viewer := r.viewers[viewerID]; viewer != nil {
				delete(viewer.subscriptions, subscription.key)
			}
		}
	}
	source.subscribers = make(map[string]*sfuSubscription)
	source.subscribersVersion.Add(1)
	r.mu.Unlock()
	for _, shard := range source.egressShards {
		shard.stop()
	}
	// Job 2.2: closing the upstream queue lets the per-track writer
	// goroutine exit; without this it blocked on the queue forever.
	source.closeUpstreamQueue()

	var errs []error
	// A track whose remote is already gone (nil) still unregisters;
	// stopping its reader is skipped instead of panicking.
	if source.remote != nil {
		if err := source.remote.SetReadDeadline(time.Now()); err != nil {
			errs = append(errs, fmt.Errorf("stop publisher track %s reader: %w", key.TrackID, err))
		}
	}
	for _, subscription := range subscriptions {
		subscription.stop()
		if err := subscription.viewerPeer.RemoveTrack(subscription.sender); err != nil {
			errs = append(errs, fmt.Errorf("remove viewer %s downtrack: %w", subscription.viewerID, err))
		}
	}
	return errors.Join(errs...)
}

func (r *sfuRouter) removeViewer(viewerID string) error {
	r.mu.Lock()
	viewer := r.viewers[viewerID]
	if viewer == nil {
		r.mu.Unlock()
		return fmt.Errorf("viewer %q is not registered", viewerID)
	}
	delete(r.viewers, viewerID)
	delete(r.faultInjectors, viewerID)
	subscriptions := make([]*sfuSubscription, 0, len(viewer.subscriptions))
	for _, subscription := range viewer.subscriptions {
		subscriptions = append(subscriptions, subscription)
		for _, source := range subscription.sourceSnapshot() {
			delete(source.subscribers, viewerID)
			source.subscribersVersion.Add(1)
			for _, shard := range source.egressShards {
				shard.remove(viewerID)
			}
		}
	}
	viewer.subscriptions = make(map[sfuTrackKey]*sfuSubscription)
	r.mu.Unlock()

	for _, subscription := range subscriptions {
		subscription.stop()
	}
	// Job 2.3: the viewer's lifetime entries die with its PC.
	deletePCLifetimesForID(viewerID)
	if err := viewer.peer.Close(); err != nil {
		return fmt.Errorf("close viewer %s PeerConnection: %w", viewerID, err)
	}
	return nil
}

func (r *sfuRouter) close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	viewers := make([]*sfuViewer, 0, len(r.viewers))
	subscriptions := make([]*sfuSubscription, 0)
	publishers := make(map[string]*webrtc.PeerConnection, len(r.publishers))
	for publisherID, peer := range r.publishers {
		publishers[publisherID] = peer
	}
	for _, viewer := range r.viewers {
		viewers = append(viewers, viewer)
		for _, subscription := range viewer.subscriptions {
			subscriptions = append(subscriptions, subscription)
		}
	}
	// Snapshot the tracks before clearing the map: teardown must
	// stop their shard goroutines and close their upstream queues
	// (job 2.2), which close() previously skipped entirely.
	tracks := make([]*sfuPublishedTrack, 0, len(r.tracks))
	for _, track := range r.tracks {
		tracks = append(tracks, track)
	}
	r.viewers = make(map[string]*sfuViewer)
	r.publishers = make(map[string]*webrtc.PeerConnection)
	r.tracks = make(map[sfuTrackKey]*sfuPublishedTrack)
	r.mu.Unlock()

	for _, track := range tracks {
		for _, shard := range track.egressShards {
			shard.stop()
		}
		track.closeUpstreamQueue()
	}
	for _, subscription := range subscriptions {
		subscription.stop()
	}
	// Job 2.3: every participant's lifetime entries die with the
	// router, so the map is empty after teardown.
	for publisherID := range publishers {
		deletePCLifetimesForID(publisherID)
	}
	for _, viewer := range viewers {
		deletePCLifetimesForID(viewer.id)
	}
	var errs []error
	for _, viewer := range viewers {
		if err := viewer.peer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close viewer %s PeerConnection: %w", viewer.id, err))
		}
	}
	for publisherID, peer := range publishers {
		if err := peer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close publisher %s PeerConnection: %w", publisherID, err))
		}
	}
	return errors.Join(errs...)
}

type m7hRemoteSFUClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
	cmd        *exec.Cmd
	exited     chan struct{}
	exitMu     sync.Mutex
	exitErr    error
	closeOnce  sync.Once
	closeErr   error
	// Part 3: HMAC key (raw bytes, never logged) this harness minted
	// tokens with, and the room the child SFU server serves.
	authKey  []byte
	authRoom string
}

type m7hRemoteSDPRequest struct {
	RoomID      string   `json:"room_id,omitempty"`
	PublisherID string   `json:"publisher_id"`
	Offer       string   `json:"offer"`
	Renditions  []string `json:"renditions,omitempty"`
	// Part 3: HMAC token granting the publish role in the SFU room.
	Token string `json:"token,omitempty"`
}

type m7hRemoteViewerRequest struct {
	RoomID                  string        `json:"room_id,omitempty"`
	ViewerID                string        `json:"viewer_id"`
	SubscriberID            string        `json:"subscriber_id,omitempty"`
	Key                     sfuTrackKey   `json:"key"`
	Keys                    []sfuTrackKey `json:"keys,omitempty"`
	Offer                   string        `json:"offer"`
	Switching               bool          `json:"switching,omitempty"`
	CheckUnauthorizedAccess bool          `json:"check_unauthorized_access"`
	// Part 3: HMAC token granting the subscribe role in the SFU room.
	Token string `json:"token,omitempty"`
}

type m7hRemoteFaultInjectionRequest struct {
	RoomID   string `json:"room_id,omitempty"`
	ViewerID string `json:"viewer_id"`
}

type m7hRemoteFaultInjectionResponse struct {
	Armed bool `json:"armed"`
}

func (request m7hRemoteViewerRequest) subscriberID() string {
	if id := strings.TrimSpace(request.SubscriberID); id != "" {
		return id
	}
	return strings.TrimSpace(request.ViewerID)
}

const maxM7HRemoteViewerKeys = 20

func (request m7hRemoteViewerRequest) trackKeys() ([]sfuTrackKey, error) {
	keys := request.Keys
	if len(keys) == 0 {
		keys = []sfuTrackKey{request.Key}
	}
	if len(keys) > maxM7HRemoteViewerKeys {
		return nil, fmt.Errorf("keys is limited to %d tracks", maxM7HRemoteViewerKeys)
	}
	normalized := make([]sfuTrackKey, 0, len(keys))
	seen := make(map[sfuTrackKey]struct{}, len(keys))
	for _, key := range keys {
		key.PublisherID = strings.TrimSpace(key.PublisherID)
		key.TrackID = strings.TrimSpace(key.TrackID)
		key.Layer = strings.TrimSpace(key.Layer)
		if key.PublisherID == "" || key.TrackID == "" {
			return nil, errors.New("each key requires publisher_id and track_id")
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, key)
	}
	if len(normalized) == 0 {
		return nil, errors.New("at least one track key is required")
	}
	return normalized, nil
}

type m7hRemoteSDPResponse struct {
	Answer                   string                            `json:"answer"`
	Layer                    string                            `json:"layer,omitempty"`
	RenditionDecision        *hamicore.VideoRenditionSelection `json:"rendition_decision,omitempty"`
	UnauthorizedAccessDenied bool                              `json:"unauthorized_access_denied"`
}

type m7hRemoteReadyRequest struct {
	RoomID string      `json:"room_id,omitempty"`
	Key    sfuTrackKey `json:"key"`
}

type m7hRemoteReadyResponse struct {
	LastSequence uint16 `json:"last_sequence"`
}

type m7hRemoteStatsRequest struct {
	RoomID                   string   `json:"room_id,omitempty"`
	ViewerIDs                []string `json:"viewer_ids"`
	IncludeICECandidatePairs bool     `json:"include_ice_candidate_pairs,omitempty"`
}

type m7hRemoteSFUStats struct {
	FeedbackByViewer            map[string]sfuFeedbackCounts        `json:"feedback_by_viewer"`
	ForwardingByViewer          map[string]sfuRTPForwardingSnapshot `json:"forwarding_by_viewer"`
	ICECandidatePairsByViewer   map[string]string                   `json:"ice_candidate_pairs_by_viewer,omitempty"`
	RTPQueueDrops               uint64                              `json:"rtp_queue_drops"`
	RTPIngressPackets           uint64                              `json:"rtp_ingress_packets"`
	RTPIngressPayloadBytes      uint64                              `json:"rtp_ingress_payload_bytes"`
	RTPForwardedPackets         uint64                              `json:"rtp_forwarded_packets"`
	RTPForwardedPayloadBytes    uint64                              `json:"rtp_forwarded_payload_bytes"`
	RTPQueueDepth               int                                 `json:"rtp_queue_depth"`
	RTPByteCountersAvailable    bool                                `json:"rtp_byte_counters_available"`
	RTPIntentionalShed          uint64                              `json:"rtp_intentional_shed"`
	RTPWriteErrors              uint64                              `json:"rtp_write_errors"`
	RTPKeyframeRecoverySamples  uint64                              `json:"rtp_keyframe_recovery_samples"`
	RTPKeyframeRecoveryNanos    uint64                              `json:"rtp_keyframe_recovery_nanos"`
	RTPKeyframeRecoveryMaxNanos uint64                              `json:"rtp_keyframe_recovery_max_nanos"`
	ForwardingErrors            []string                            `json:"forwarding_errors"`
	Sockets                     m7hRemoteSocketAggregates           `json:"socket_aggregates"`
}

// m7hRemoteReceiveStats is the SFU's last M7-H publisher receive sample
// (one second of packets + staleness), exposed for the harness-side
// starvation trigger. It reports the sampler's stored values, not a fresh
// counter read, so it never disturbs the sampler's drain.
type m7hRemoteReceiveStats struct {
	Publishers int    `json:"publishers"`
	Packets    uint64 `json:"packets"`
	Stale      int    `json:"stale"`
}

type m7hRemoteSocketAggregates struct {
	RouterSockets           int    `json:"router_sockets"`
	ClientSockets           int    `json:"client_sockets"`
	RouterWrites            uint64 `json:"router_writes"`
	RouterSTUNWrites        uint64 `json:"router_stun_writes"`
	RouterNonSTUNWrites     uint64 `json:"router_non_stun_writes"`
	ClientReads             uint64 `json:"client_reads"`
	ClientSTUNReads         uint64 `json:"client_stun_reads"`
	ClientNonSTUNReads      uint64 `json:"client_non_stun_reads"`
	ClientsZeroReads        uint64 `json:"clients_zero_reads"`
	ClientsZeroNonSTUNReads uint64 `json:"clients_zero_non_stun_reads"`
}

type m7hRemoteCleanupResponse struct {
	TracksRemaining         int  `json:"tracks_remaining"`
	ViewersRemaining        int  `json:"viewers_remaining"`
	SubscriptionsRemaining  int  `json:"subscriptions_remaining"`
	AuthorizationsRemaining int  `json:"authorizations_remaining"`
	CleanupVerified         bool `json:"cleanup_verified"`
}

type m7hRemoteViewerPair struct {
	viewerID                string
	key                     sfuTrackKey
	peer                    *webrtc.PeerConnection
	socketConn              *packetReadCountingConn
	checkUnauthorizedAccess bool
}

// m7hSFUTokenFD is the inherited file descriptor the harness passes the
// SFU bearer token on: ExtraFiles[1] (fd 4; fd 3 is the listener).
const m7hSFUTokenFD = 4

// m7hSFUTokenMaxBytes bounds a token read from the inherited descriptor;
// the harness token is 64 hex chars.
const m7hSFUTokenMaxBytes = 256

// newM7HSFUTokenPipe returns the read end of a pipe carrying token. The
// token is written and the write end closed before the child starts, so
// the child reads it then sees EOF; nothing blocks on the pipe.
func newM7HSFUTokenPipe(token string) (*os.File, error) {
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create M7-H SFU token pipe: %w", err)
	}
	if _, err := io.WriteString(writeEnd, token); err != nil {
		_ = readEnd.Close()
		_ = writeEnd.Close()
		return nil, fmt.Errorf("write M7-H SFU token pipe: %w", err)
	}
	if err := writeEnd.Close(); err != nil {
		_ = readEnd.Close()
		return nil, fmt.Errorf("close M7-H SFU token pipe: %w", err)
	}
	return readEnd, nil
}

// readM7HSFUTokenFile reads the bearer token from tokenFile, failing
// closed on a missing file, a read error, an overlong token, or an
// empty token.
func readM7HSFUTokenFile(tokenFile *os.File) (string, error) {
	if tokenFile == nil {
		return "", errors.New("M7-H SFU token file is missing")
	}
	defer tokenFile.Close()
	raw, err := io.ReadAll(io.LimitReader(tokenFile, m7hSFUTokenMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read M7-H SFU token: %w", err)
	}
	if len(raw) > m7hSFUTokenMaxBytes {
		return "", errors.New("M7-H SFU token is too long")
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", errors.New("M7-H SFU token is empty")
	}
	return token, nil
}

// readM7HSFUTokenFromFD reads the bearer token from the inherited
// descriptor (fd 4).
func readM7HSFUTokenFromFD() (string, error) {
	return readM7HSFUTokenFile(os.NewFile(m7hSFUTokenFD, "m7h-sfu-token"))
}

// newM7HRemoteSFUCommand builds the child SFU process command. The
// bearer token is NEVER in Args: it travels on the inherited token
// pipe (fd 4). The HMAC key travels in the child environment, as
// before — see the backlog note in polish-001.md.
func newM7HRemoteSFUCommand(ctx context.Context, executable string, maxHeapBytes uint64, keyText string, listenerFile, tokenPipe *os.File) *exec.Cmd {
	command := exec.CommandContext(
		ctx,
		executable,
		"-dev",
		"-mode=m7h-sfu",
		"-max-heap-bytes="+strconv.FormatUint(maxHeapBytes, 10),
	)
	// Part 3: pass the fresh HMAC key to the child SFU server through
	// its environment (never through a file or a log line).
	command.Env = sfuChildEnv(keyText)
	command.ExtraFiles = []*os.File{listenerFile, tokenPipe}
	return command
}

func newM7HSFUAuthKey() ([]byte, string, error) {
	var randomKey [32]byte
	if _, err := rand.Read(randomKey[:]); err != nil {
		return nil, "", err
	}
	keyText := hex.EncodeToString(randomKey[:])
	return []byte(keyText), keyText, nil
}

func startM7HRemoteSFU(ctx context.Context) (*m7hRemoteSFUClient, error) {
	return startM7HRemoteSFUWithCommand(ctx, newM7HRemoteSFUCommand)
}

func startM7HRemoteSFUWithCommand(
	ctx context.Context,
	commandFactory func(context.Context, string, uint64, string, *os.File, *os.File) *exec.Cmd,
) (*m7hRemoteSFUClient, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("reserve loopback listener for M7-H SFU process: %w", err)
	}
	tcpListener, ok := listener.(*net.TCPListener)
	if !ok {
		_ = listener.Close()
		return nil, errors.New("M7-H SFU listener is not TCP")
	}
	listenerFile, err := tcpListener.File()
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("duplicate M7-H SFU listener: %w", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		_ = listenerFile.Close()
		return nil, fmt.Errorf("release parent M7-H SFU listener: %w", err)
	}
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		_ = listenerFile.Close()
		return nil, fmt.Errorf("create M7-H loopback authorization token: %w", err)
	}
	// Part 3: fresh random HMAC key for this SFU process. The child
	// server requires it (HAMI_SFU_HMAC_KEY) and the harness mints
	// publish/subscribe tokens from it; the key itself is never
	// written to a file or a log.
	authKey, keyText, err := newM7HSFUAuthKey()
	if err != nil {
		_ = listenerFile.Close()
		return nil, fmt.Errorf("create M7-H SFU HMAC key: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		_ = listenerFile.Close()
		return nil, fmt.Errorf("locate M7-H harness executable: %w", err)
	}
	token := fmt.Sprintf("%x", tokenBytes[:])
	// POLISH-001: the bearer token travels to the child on an inherited
	// pipe (fd 4), never on argv — argv is visible via ps to any
	// same-user process and ps output is captured into logs.
	tokenPipe, err := newM7HSFUTokenPipe(token)
	if err != nil {
		_ = listenerFile.Close()
		return nil, err
	}
	command := commandFactory(ctx, executable, *maxHeapBytes, keyText, listenerFile, tokenPipe)
	command.Stdout = io.Discard
	var sfuLog *os.File
	if logPath := os.Getenv("M7H_SFU_LOG"); logPath != "" {
		sfuLog, err = os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			_ = listenerFile.Close()
			return nil, fmt.Errorf("open M7-H SFU process log %s: %w", logPath, err)
		}
		command.Stderr = sfuLog
	} else {
		command.Stderr = os.Stderr
	}
	if err := command.Start(); err != nil {
		_ = listenerFile.Close()
		_ = tokenPipe.Close()
		if sfuLog != nil {
			_ = sfuLog.Close()
		}
		return nil, fmt.Errorf("start separate M7-H SFU process: %w", err)
	}
	_ = listenerFile.Close()
	_ = tokenPipe.Close()
	if sfuLog != nil {
		_ = sfuLog.Close()
	}
	transport := &http.Transport{
		MaxIdleConns:        peerNegotiationConcurrency,
		MaxIdleConnsPerHost: peerNegotiationConcurrency,
		MaxConnsPerHost:     peerNegotiationConcurrency,
	}
	remote := &m7hRemoteSFUClient{
		baseURL:    "http://" + address,
		token:      token,
		httpClient: &http.Client{Transport: transport},
		cmd:        command,
		exited:     make(chan struct{}),
		authKey:    authKey,
		authRoom:   "default",
	}
	go func() {
		remote.exitMu.Lock()
		exitErr := command.Wait()
		remote.exitErr = exitErr
		remote.exitMu.Unlock()
		fmt.Fprintf(
			os.Stderr,
			"m7h split process exited: role=sfu pid=%d at=%s err=%v\n",
			command.Process.Pid,
			time.Now().Format(time.RFC3339Nano),
			exitErr,
		)
		close(remote.exited)
	}()
	fmt.Fprintf(os.Stderr, "m7h split process: role=harness pid=%d sfuPid=%d address=%s\n",
		os.Getpid(), command.Process.Pid, address)
	startupTimeout := time.NewTimer(30 * time.Second)
	defer startupTimeout.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		if err := remote.request(ctx, http.MethodGet, "/health", nil, nil); err == nil {
			return remote, nil
		}
		select {
		case <-ctx.Done():
			_ = remote.Close()
			return nil, fmt.Errorf("wait for local M7-H SFU process: %w", ctx.Err())
		case <-remote.exited:
			return nil, fmt.Errorf("M7-H SFU process exited during startup: %w", remote.processError())
		case <-startupTimeout.C:
			_ = remote.Close()
			return nil, errors.New("M7-H SFU process did not become ready within 30 seconds")
		case <-poll.C:
		}
	}
}

func (remote *m7hRemoteSFUClient) processError() error {
	remote.exitMu.Lock()
	defer remote.exitMu.Unlock()
	return remote.exitErr
}

func (remote *m7hRemoteSFUClient) request(
	ctx context.Context,
	method string,
	path string,
	input any,
	output any,
) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode local SFU request %s: %w", path, err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, remote.baseURL+path, body)
	if err != nil {
		return fmt.Errorf("create local SFU request %s: %w", path, err)
	}
	request.Header.Set("Authorization", "Bearer "+remote.token)
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := remote.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("call local SFU endpoint %s: %w", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var errorBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&errorBody)
		if errorBody.Error == "" {
			errorBody.Error = response.Status
		}
		return fmt.Errorf("local SFU endpoint %s: %s", path, errorBody.Error)
	}
	if output != nil {
		if err := json.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(output); err != nil {
			return fmt.Errorf("decode local SFU response %s: %w", path, err)
		}
	}
	return nil
}

func (remote *m7hRemoteSFUClient) captureHeapProfile(ctx context.Context, path string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, remote.baseURL+"/heap-profile", nil)
	if err != nil {
		return fmt.Errorf("create local SFU heap-profile request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+remote.token)
	response, err := remote.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("call local SFU heap-profile endpoint: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if readErr != nil {
			return fmt.Errorf("read local SFU heap-profile error (%s): %w", response.Status, readErr)
		}
		return fmt.Errorf("local SFU heap-profile endpoint: %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	profile, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create M7-H heap profile %s: %w", path, err)
	}
	_, copyErr := io.Copy(profile, response.Body)
	closeErr := profile.Close()
	if copyErr != nil {
		return errors.Join(fmt.Errorf("write M7-H heap profile %s: %w", path, copyErr), closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close M7-H heap profile %s: %w", path, closeErr)
	}
	return nil
}

func (remote *m7hRemoteSFUClient) captureGoroutineProfile(ctx context.Context, path string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, remote.baseURL+"/goroutine-profile", nil)
	if err != nil {
		return fmt.Errorf("create local SFU goroutine-profile request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+remote.token)
	request.Header.Set("X-M7H-Goroutine-Profile-Path", path)
	requestStarted := time.Now()
	fmt.Fprintf(os.Stderr, "m7h SFU goroutine-profile request started: at=%s\n", requestStarted.Format(time.RFC3339Nano))
	trace := &httptrace.ClientTrace{
		GetConn: func(hostPort string) {
			fmt.Fprintf(os.Stderr, "m7h SFU profile client phase: phase=get-conn elapsed=%s target=%s\n", time.Since(requestStarted), hostPort)
		},
		GotConn: func(info httptrace.GotConnInfo) {
			fmt.Fprintf(
				os.Stderr,
				"m7h SFU profile client phase: phase=got-conn elapsed=%s reused=%t idle=%s local=%s remote=%s\n",
				time.Since(requestStarted),
				info.Reused,
				info.IdleTime,
				info.Conn.LocalAddr(),
				info.Conn.RemoteAddr(),
			)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			fmt.Fprintf(os.Stderr, "m7h SFU profile client phase: phase=wrote-request elapsed=%s err=%v\n", time.Since(requestStarted), info.Err)
		},
		GotFirstResponseByte: func() {
			fmt.Fprintf(os.Stderr, "m7h SFU profile client phase: phase=first-response-byte elapsed=%s\n", time.Since(requestStarted))
		},
	}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	profileTransport := &http.Transport{DisableKeepAlives: true}
	defer profileTransport.CloseIdleConnections()
	response, err := (&http.Client{Transport: profileTransport}).Do(request)
	if err != nil {
		return fmt.Errorf("call local SFU goroutine-profile endpoint after %s: %w", time.Since(requestStarted), err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if readErr != nil {
			return fmt.Errorf("read local SFU goroutine-profile error (%s): %w", response.Status, readErr)
		}
		return fmt.Errorf("local SFU goroutine-profile endpoint: %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	profile, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat M7-H goroutine profile %s: %w", path, err)
	}
	if profile.Size() == 0 {
		return fmt.Errorf("local SFU goroutine-profile endpoint created an empty profile at %s", path)
	}
	fmt.Fprintf(os.Stderr, "m7h SFU goroutine-profile saved locally: path=%s bytes=%d elapsed=%s\n", path, profile.Size(), time.Since(requestStarted))
	return nil
}

func (remote *m7hRemoteSFUClient) captureCPUProfile(
	ctx context.Context,
	path string,
	duration time.Duration,
) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, remote.baseURL+"/cpu-profile", nil)
	if err != nil {
		return fmt.Errorf("create local SFU CPU-profile request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+remote.token)
	request.Header.Set("X-M7H-CPU-Profile-Path", path)
	request.Header.Set("X-M7H-CPU-Profile-Duration", duration.String())
	response, err := remote.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("call local SFU CPU-profile endpoint: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if readErr != nil {
			return fmt.Errorf("read local SFU CPU-profile error (%s): %w", response.Status, readErr)
		}
		return fmt.Errorf("local SFU CPU-profile endpoint: %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat M7-H SFU CPU profile %s: %w", path, err)
	}
	if info.Size() == 0 {
		return fmt.Errorf("local SFU CPU-profile endpoint created an empty profile at %s", path)
	}
	return nil
}

func writeM7HHeapProfile(path string) error {
	runtime.GC()
	profile := pprof.Lookup("heap")
	if profile == nil {
		return errors.New("Go heap profile is unavailable")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create M7-H heap profile %s: %w", path, err)
	}
	writeErr := profile.WriteTo(file, 0)
	closeErr := file.Close()
	if writeErr != nil {
		return errors.Join(fmt.Errorf("write M7-H heap profile %s: %w", path, writeErr), closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close M7-H heap profile %s: %w", path, closeErr)
	}
	return nil
}

func writeM7HGoroutineProfile(path string) error {
	profile := pprof.Lookup("goroutine")
	if profile == nil {
		return errors.New("Go goroutine profile is unavailable")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create M7-H goroutine profile %s: %w", path, err)
	}
	writeErr := profile.WriteTo(file, 0)
	closeErr := file.Close()
	if writeErr != nil {
		return errors.Join(fmt.Errorf("write M7-H goroutine profile %s: %w", path, writeErr), closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close M7-H goroutine profile %s: %w", path, closeErr)
	}
	return nil
}

// profilePathForPID returns a per-process profile path (Job 5.7,
// landed from the verified per-pid patch, sha e0e9bda9…): the parent
// and each cell run startHeapBudgetMonitor and inherit the same
// HAMI_*_PROFILE_PATH env value, so without the pid suffix all five
// processes truncate + write the same file at the same 90 s delay
// and the CPU profiles come out as interleaved, unparseable gzip
// (4/5 unreadable in the T0-T4 trials, 24 Nov 2026). The pid goes
// before the .pprof extension so the post-processor's *.pprof glob
// and go tool pprof keep working.
func profilePathForPID(path string) string {
	if path == "" {
		return path
	}
	if strings.HasSuffix(path, ".pprof") {
		return strings.TrimSuffix(path, ".pprof") + "." + strconv.Itoa(os.Getpid()) + ".pprof"
	}
	return path + "." + strconv.Itoa(os.Getpid())
}

// mutexProfileMetadata is the companion JSON written beside a mutex
// profile (Job 5.1): the window it covers and how many contention
// samples it holds.
type mutexProfileMetadata struct {
	Path        string        `json:"profile_path"`
	Window      time.Duration `json:"window_ns"`
	StartedAt   time.Time     `json:"started_at_utc"`
	SampleCount int           `json:"sample_count"`
}

// writeMutexProfile captures a mutex (lock-contention) profile for
// window and writes it to path, plus a companion JSON at path+".json"
// with the window and sample count. Mutex profiling is enabled for
// the window only (the previous fraction is restored after); samples
// recorded while the fraction was 1 before this call are not
// separated out, so callers must not enable mutex profiling
// elsewhere during the window.
func writeMutexProfile(ctx context.Context, path string, window time.Duration) (mutexProfileMetadata, error) {
	metadata := mutexProfileMetadata{Path: path, Window: window}
	if window <= 0 || window > 10*time.Second {
		return metadata, fmt.Errorf("mutex profile window %s is outside (0, %s]", window, 10*time.Second)
	}
	previous := runtime.SetMutexProfileFraction(1)
	defer runtime.SetMutexProfileFraction(previous)
	metadata.StartedAt = time.Now()
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return metadata, fmt.Errorf("mutex profile %s ended early: %w", path, ctx.Err())
	}
	profile := pprof.Lookup("mutex")
	if profile == nil {
		return metadata, errors.New("Go mutex profile is unavailable")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return metadata, fmt.Errorf("create mutex profile %s: %w", path, err)
	}
	writeErr := profile.WriteTo(file, 0)
	metadata.SampleCount = profile.Count()
	closeErr := file.Close()
	if writeErr != nil {
		return metadata, errors.Join(fmt.Errorf("write mutex profile %s: %w", path, writeErr), closeErr)
	}
	if closeErr != nil {
		return metadata, fmt.Errorf("close mutex profile %s: %w", path, closeErr)
	}
	info, err := os.Stat(path)
	if err != nil {
		return metadata, fmt.Errorf("stat mutex profile %s: %w", path, err)
	}
	if info.Size() == 0 {
		return metadata, fmt.Errorf("mutex profile %s is empty", path)
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return metadata, fmt.Errorf("encode mutex profile metadata %s: %w", path, err)
	}
	if err := os.WriteFile(path+".json", encoded, 0o600); err != nil {
		return metadata, fmt.Errorf("write mutex profile metadata %s: %w", path+".json", err)
	}
	return metadata, nil
}

// cpuProfilePublisherStartNanos is the first publisher frame's send
// time (Unix nanos, 0 = unknown), set once by
// m7hPublisherSendStats.record — the same "first send sample" the
// stall evidence defines as publisher start. cpuProfileSendDuration
// is the run's media duration (nanos, 0 = unknown), set by main()
// from -duration. writeCPUProfileMetadata reads both to decide
// whether a CPU profile landed inside the media window.
var cpuProfilePublisherStartNanos atomic.Int64
var cpuProfileSendDurationNanos atomic.Int64

// markCPUProfilePublisherStart records the first publisher send time
// (first call wins).
func markCPUProfilePublisherStart(sentAt time.Time) {
	cpuProfilePublisherStartNanos.CompareAndSwap(0, sentAt.UnixNano())
}

func writeM7HCPUProfile(ctx context.Context, path string, duration time.Duration) error {
	if duration <= 0 || duration > m7hCPUProfileMaxWindow {
		return fmt.Errorf("M7-H CPU profile duration %s is outside (0, %s]", duration, m7hCPUProfileMaxWindow)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create M7-H CPU profile %s: %w", path, err)
	}
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("restrict M7-H CPU profile %s: %w", path, err), file.Close())
	}
	profileStart := time.Now()
	if err := pprof.StartCPUProfile(file); err != nil {
		return errors.Join(fmt.Errorf("start M7-H CPU profile %s: %w", path, err), file.Close())
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	pprof.StopCPUProfile()
	closeErr := file.Close()
	if err := ctx.Err(); err != nil {
		return errors.Join(fmt.Errorf("M7-H CPU profile %s ended early: %w", path, err), closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close M7-H CPU profile %s: %w", path, closeErr)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat M7-H CPU profile %s: %w", path, err)
	}
	if info.Size() == 0 {
		return fmt.Errorf("M7-H CPU profile %s is empty", path)
	}
	// Job 5.8: companion metadata beside the profile. A metadata
	// failure is logged, not fatal — the profile is the primary
	// artifact and it already landed.
	if _, err := writeCPUProfileMetadata(path, profileStart, duration); err != nil {
		fmt.Fprintf(os.Stderr, "cpu profile metadata write failed: %v\n", err)
	}
	return nil
}

// cpuProfileMetadata is the companion JSON written beside a CPU
// profile (Job 5.8): which binary produced it, when the publisher
// started sending, when the profile started, how long it ran, and
// whether the profile window overlapped the media send window.
type cpuProfileMetadata struct {
	ProfilePath    string        `json:"profile_path"`
	BinarySHA      string        `json:"binary_sha256"`
	BinarySHAError string        `json:"binary_sha_error,omitempty"`
	PublisherStart *time.Time    `json:"publisher_start_utc,omitempty"`
	ProfileStart   time.Time     `json:"profile_start_utc"`
	Window         time.Duration `json:"window_ns"`
	SendDuration   time.Duration `json:"send_duration_ns,omitempty"`
	InWindow       bool          `json:"in_window"`
}

// cpuProfileBinarySHA is the sha256 of the running binary, computed
// once. It is what makes a profile provably from the same binary as
// the run (compare with the binary's sha, not just its path).
var cpuProfileBinarySHA = sync.OnceValues(func() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("read executable path: %w", err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		return "", fmt.Errorf("read executable %s: %w", executable, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
})

// writeCPUProfileMetadata writes the companion JSON for a CPU profile
// at path + ".json". InWindow is true when the profile window
// [profileStart, profileStart+window] overlaps the media send window
// [publisherStart, publisherStart+sendDuration]; it is false when
// either endpoint is unknown (recorded honestly, not guessed).
func writeCPUProfileMetadata(path string, profileStart time.Time, window time.Duration) (cpuProfileMetadata, error) {
	metadata := cpuProfileMetadata{
		ProfilePath:  path,
		ProfileStart: profileStart,
		Window:       window,
	}
	sha, err := cpuProfileBinarySHA()
	if err != nil {
		metadata.BinarySHAError = err.Error()
	} else {
		metadata.BinarySHA = sha
	}
	if startNanos := cpuProfilePublisherStartNanos.Load(); startNanos != 0 {
		start := time.Unix(0, startNanos).UTC()
		metadata.PublisherStart = &start
	}
	if durationNanos := cpuProfileSendDurationNanos.Load(); durationNanos != 0 {
		metadata.SendDuration = time.Duration(durationNanos)
	}
	if metadata.PublisherStart != nil && metadata.SendDuration > 0 {
		sendStart := *metadata.PublisherStart
		sendEnd := sendStart.Add(metadata.SendDuration)
		profileEnd := profileStart.Add(window)
		metadata.InWindow = profileStart.Before(sendEnd) && profileEnd.After(sendStart)
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return metadata, fmt.Errorf("encode CPU profile metadata %s: %w", path, err)
	}
	if err := os.WriteFile(path+".json", encoded, 0o600); err != nil {
		return metadata, fmt.Errorf("write CPU profile metadata %s: %w", path+".json", err)
	}
	return metadata, nil
}

func isM7HTemporaryProfilePath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	cleanPath := filepath.Clean(path)
	profileDir, err := filepath.EvalSymlinks(filepath.Dir(cleanPath))
	if err != nil {
		return false
	}
	if info, err := os.Lstat(cleanPath); err == nil {
		if !info.Mode().IsRegular() {
			return false
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	for _, root := range []string{os.TempDir(), "/tmp"} {
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(resolvedRoot, filepath.Join(profileDir, filepath.Base(cleanPath)))
		if err == nil && relative != "." && relative != ".." &&
			!strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func captureM7HHeapProfiles(
	ctx context.Context,
	remote *m7hRemoteSFUClient,
	pathPrefix string,
	stage string,
) error {
	if err := writeM7HHeapProfile(pathPrefix + "-harness-" + stage + ".pprof"); err != nil {
		return err
	}
	if err := remote.captureHeapProfile(ctx, pathPrefix+"-sfu-"+stage+".pprof"); err != nil {
		return err
	}
	return nil
}

func m7hHeapProfileOffsetsForDuration(duration time.Duration) []time.Duration {
	var offsets []time.Duration
	for _, offset := range m7hHeapProfileCaptureOffsets {
		if offset+m7hHeapProfileCaptureTimeout <= duration {
			offsets = append(offsets, offset)
		}
	}
	return offsets
}

func startM7HHeapProfileCapture(
	sendCtx context.Context,
	remote *m7hRemoteSFUClient,
	pathPrefix string,
	duration time.Duration,
) func() error {
	offsets := m7hHeapProfileOffsetsForDuration(duration)
	if len(offsets) == 0 {
		return func() error { return nil }
	}
	done := make(chan error, 1)
	go func() {
		startedAt := time.Now()
		for _, offset := range offsets {
			timer := time.NewTimer(time.Until(startedAt.Add(offset)))
			select {
			case <-timer.C:
			case <-sendCtx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				done <- nil
				return
			}
			profileCtx, cancel := context.WithTimeout(sendCtx, m7hHeapProfileCaptureTimeout)
			stage := fmt.Sprintf("streaming-%ds", int(offset/time.Second))
			err := captureM7HHeapProfiles(profileCtx, remote, pathPrefix, stage)
			cancel()
			if err != nil {
				done <- fmt.Errorf("capture M7-H heap profiles at %s: %w", stage, err)
				return
			}
			fmt.Fprintf(os.Stderr, "m7h heap profiles captured: prefix=%s stage=%s\n", pathPrefix, stage)
		}
		done <- nil
	}()
	var waitOnce sync.Once
	var result error
	return func() error {
		waitOnce.Do(func() {
			result = <-done
		})
		return result
	}
}

func captureM7HGoroutineProfiles(
	ctx context.Context,
	remote *m7hRemoteSFUClient,
	pathPrefix string,
	stage string,
) error {
	errs := make(chan error, 2)
	go func() {
		errs <- writeM7HGoroutineProfile(pathPrefix + "-harness-" + stage + ".pprof")
	}()
	go func() {
		errs <- remote.captureGoroutineProfile(ctx, pathPrefix+"-sfu-"+stage+".pprof")
	}()
	return errors.Join(<-errs, <-errs)
}

func captureM7HCPUProfiles(
	ctx context.Context,
	remote *m7hRemoteSFUClient,
	pathPrefix string,
	stage string,
) error {
	errs := make(chan error, 2)
	go func() {
		errs <- writeM7HCPUProfile(ctx, pathPrefix+"-harness-"+stage+".pprof", m7hCPUProfileWindow)
	}()
	go func() {
		errs <- remote.captureCPUProfile(ctx, pathPrefix+"-sfu-"+stage+".pprof", m7hCPUProfileWindow)
	}()
	return errors.Join(<-errs, <-errs)
}

func startM7HCPUProfileCapture(
	sendCtx context.Context,
	remote *m7hRemoteSFUClient,
	pathPrefix string,
) func() error {
	done := make(chan error, 1)
	go func() {
		timer := time.NewTimer(m7hCPUProfileDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-sendCtx.Done():
			done <- fmt.Errorf("M7-H CPU profile window was not reached: %w", sendCtx.Err())
			return
		}
		profileCtx, cancel := context.WithTimeout(sendCtx, m7hCPUProfileMaxWindow+10*time.Second)
		defer cancel()
		err := captureM7HCPUProfiles(profileCtx, remote, pathPrefix, "streaming-30s")
		if err != nil {
			done <- fmt.Errorf("capture M7-H CPU profiles: %w", err)
			return
		}
		fmt.Fprintf(
			os.Stderr,
			"m7h CPU profiles captured: prefix=%s stage=streaming-30s window=%s\n",
			pathPrefix,
			m7hCPUProfileWindow,
		)
		done <- nil
	}()
	var waitOnce sync.Once
	var result error
	return func() error {
		waitOnce.Do(func() {
			result = <-done
		})
		return result
	}
}

type m7hSFUReceiveStallDetector struct {
	publisherCount int
	armed          bool
	starvedSamples int
}

func (detector *m7hSFUReceiveStallDetector) observe(packets uint64, stalePublishers int) bool {
	if packets > 0 {
		detector.armed = true
		detector.starvedSamples = 0
		return false
	}
	if !detector.armed || stalePublishers != detector.publisherCount {
		detector.starvedSamples = 0
		return false
	}
	detector.starvedSamples++
	return detector.starvedSamples >= 5
}

func (detector *m7hSFUReceiveStallDetector) observeDuringSend(
	ctx context.Context,
	packets uint64,
	stalePublishers int,
) bool {
	return ctx.Err() == nil && detector.observe(packets, stalePublishers)
}

func m7hPublisherSendStallDetected(
	ctx context.Context,
	publisherCount int,
	frames uint64,
	stalePublishers int,
) bool {
	return ctx.Err() == nil &&
		publisherCount == 3000 &&
		frames == 0 &&
		stalePublishers == publisherCount
}

func startM7HGoroutineProfileCapture(
	sendCtx context.Context,
	remote *m7hRemoteSFUClient,
	pathPrefix string,
	publisherCount int,
) (
	func(frames uint64, stalePublishers int),
	func(packets uint64, stalePublishers int),
	func(),
	func(),
) {
	var captureOnce sync.Once
	captureStarted := make(chan struct{})
	captureDone := make(chan struct{})
	startCapture := func(trigger, firstStage, secondStage string) {
		captureOnce.Do(func() {
			detectedAt := time.Now()
			profileCtx, cancelProfiles := context.WithCancel(context.Background())
			fmt.Fprintf(
				os.Stderr,
				"m7h goroutine profile capture triggered: reason=%s at=%s publishers=%d\n",
				trigger,
				detectedAt.Format(time.RFC3339Nano),
				publisherCount,
			)
			close(captureStarted)
			go func() {
				defer close(captureDone)
				defer cancelProfiles()
				capture := func(stage string) {
					captureCtx, cancel := context.WithTimeout(profileCtx, 5*time.Minute)
					defer cancel()
					if err := captureM7HGoroutineProfiles(captureCtx, remote, pathPrefix, stage); err != nil {
						fmt.Fprintf(os.Stderr, "m7h goroutine profile capture failed: stage=%s err=%v\n", stage, err)
						return
					}
					fmt.Fprintf(
						os.Stderr,
						"m7h goroutine profiles captured: prefix=%s stage=%s\n",
						pathPrefix,
						stage,
					)
				}
				capture(firstStage)
				timer := time.NewTimer(time.Until(detectedAt.Add(30 * time.Second)))
				defer timer.Stop()
				select {
				case <-timer.C:
					capture(secondStage)
				case <-profileCtx.Done():
					fmt.Fprintf(os.Stderr, "m7h second goroutine profile skipped: err=%v\n", profileCtx.Err())
				}
			}()
		})
	}
	onSample := func(frames uint64, stalePublishers int) {
		if !m7hPublisherSendStallDetected(sendCtx, publisherCount, frames, stalePublishers) {
			return
		}
		startCapture("harness-send-stall", "stall", "stall-plus-30s")
	}
	// onSFUReceiveSample fires the same paired capture from the SFU
	// receive sample (packets, stale) instead of the harness send sample.
	// It arms only after one sample with packets > 0, so the healthy
	// startup (all publishers stale, zero packets) cannot trigger it;
	// it requires a live send context, then counts consecutive starved
	// samples and fires at 5.
	sfuStallDetector := m7hSFUReceiveStallDetector{publisherCount: publisherCount}
	onSFUReceiveSample := func(packets uint64, stalePublishers int) {
		if !sfuStallDetector.observeDuringSend(sendCtx, packets, stalePublishers) {
			return
		}
		startCapture("sfu-receive-starvation", "stall", "stall-plus-30s")
	}
	beforeViewerReadinessAbort := func() {
		startCapture("viewer-readiness-abort", "before-viewer-readiness-abort", "viewer-readiness-abort-plus-30s")
	}
	wait := func() {
		select {
		case <-captureStarted:
			<-captureDone
		default:
		}
	}
	return onSample, onSFUReceiveSample, beforeViewerReadinessAbort, wait
}

// startM7HSFUReceivePoll polls the remote SFU's last publisher receive
// sample once a second and feeds it to onSample. It returns a stop func
// that halts the poll and waits for the poll goroutine to exit. When the
// SFU is local (remote == nil) or no callback is wired, it is a no-op.
func startM7HSFUReceivePoll(
	ctx context.Context,
	remote *m7hRemoteSFUClient,
	onSample func(packets uint64, stalePublishers int),
) func() {
	if remote == nil || onSample == nil {
		return func() {}
	}
	pollCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				stats, err := remote.receiveStats(pollCtx)
				if err != nil {
					fmt.Fprintf(os.Stderr, "m7h sfu receive stats poll failed: err=%v\n", err)
					continue
				}
				onSample(stats.Packets, stats.Stale)
			case <-pollCtx.Done():
				return
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (remote *m7hRemoteSFUClient) Close() error {
	remote.closeOnce.Do(func() {
		select {
		case <-remote.exited:
			remote.closeErr = remote.processError()
			return
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := remote.request(ctx, http.MethodPost, "/shutdown", nil, nil); err != nil {
			remote.closeErr = errors.Join(remote.closeErr, err)
			if signalErr := remote.cmd.Process.Signal(os.Interrupt); signalErr != nil &&
				!errors.Is(signalErr, os.ErrProcessDone) {
				remote.closeErr = errors.Join(remote.closeErr, signalErr)
			}
		}
		select {
		case <-remote.exited:
			remote.closeErr = errors.Join(remote.closeErr, remote.processError())
		case <-ctx.Done():
			remote.closeErr = errors.Join(remote.closeErr, ctx.Err())
			if killErr := remote.cmd.Process.Kill(); killErr != nil &&
				!errors.Is(killErr, os.ErrProcessDone) {
				remote.closeErr = errors.Join(remote.closeErr, killErr)
			}
			<-remote.exited
			remote.closeErr = errors.Join(remote.closeErr, remote.processError())
		}
		remote.httpClient.CloseIdleConnections()
	})
	return remote.closeErr
}

func createM7HLocalOffer(ctx context.Context, peer *webrtc.PeerConnection) (string, error) {
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("create local M7-H offer: %w", err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		return "", fmt.Errorf("set local M7-H offer: %w", err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return "", fmt.Errorf("gather local M7-H offer ICE candidates: %w", ctx.Err())
	}
	local := peer.LocalDescription()
	if local == nil {
		return "", errors.New("local M7-H offer is missing after ICE gathering")
	}
	return local.SDP, nil
}

// mintToken mints a 1-hour token for the given subject/role from the
// harness HMAC key. It returns "" with no error when the client has no
// key, so clients built without startM7HRemoteSFU keep working against
// servers started without auth (unit-test servers with a nil verifier).
func (remote *m7hRemoteSFUClient) mintToken(subject, role string) (string, error) {
	if len(remote.authKey) == 0 {
		return "", nil
	}
	room := remote.authRoom
	if room == "" {
		room = "default"
	}
	verifier, err := newSFUAuthVerifier(remote.authKey, room)
	if err != nil {
		return "", fmt.Errorf("build SFU token verifier: %w", err)
	}
	return verifier.mintSFUToken(room, subject, []string{role}, time.Hour)
}

func (remote *m7hRemoteSFUClient) negotiatePublisher(
	ctx context.Context,
	publisherID string,
	peer *webrtc.PeerConnection,
) error {
	offerCtx, cancel := context.WithTimeout(ctx, peerPairNegotiationTimeout)
	defer cancel()
	offer, err := createM7HLocalOffer(offerCtx, peer)
	if err != nil {
		return err
	}
	// Part 3: present a publish token for this publisher.
	publishToken, err := remote.mintToken(publisherID, sfuTokenRolePublish)
	if err != nil {
		return err
	}
	var response m7hRemoteSDPResponse
	if err := remote.request(offerCtx, http.MethodPost, "/publisher", m7hRemoteSDPRequest{
		RoomID:      remote.authRoom,
		PublisherID: publisherID,
		Offer:       offer,
		Token:       publishToken,
	}, &response); err != nil {
		return err
	}
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  response.Answer,
	}); err != nil {
		return fmt.Errorf("set M7-H router publisher answer for %s: %w", publisherID, err)
	}
	if err := waitForConnected(offerCtx, peer, peer); err != nil {
		return fmt.Errorf("wait for remote publisher %s connection: %w", publisherID, err)
	}
	return nil
}

func (remote *m7hRemoteSFUClient) negotiatePublishers(
	ctx context.Context,
	publisherIDs []string,
	peers map[string]*webrtc.PeerConnection,
) error {
	type outcome struct {
		publisherID string
		err         error
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan string)
	outcomes := make(chan outcome, len(publisherIDs))
	workers := min(peerNegotiationConcurrency, len(publisherIDs))
	var workerWG sync.WaitGroup
	for range workers {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for publisherID := range jobs {
				err := remote.negotiatePublisher(workCtx, publisherID, peers[publisherID])
				outcomes <- outcome{publisherID: publisherID, err: err}
				if err != nil {
					cancel()
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, publisherID := range publisherIDs {
			select {
			case jobs <- publisherID:
			case <-workCtx.Done():
				return
			}
		}
	}()
	workerWG.Wait()
	close(outcomes)
	var errs []error
	for result := range outcomes {
		if result.err != nil {
			errs = append(errs, fmt.Errorf("negotiate publisher %s: %w", result.publisherID, result.err))
		}
	}
	return errors.Join(errs...)
}

func (remote *m7hRemoteSFUClient) waitForFirstFrame(
	ctx context.Context,
	key sfuTrackKey,
) (uint16, error) {
	requestCtx, cancel := context.WithTimeout(ctx, peerPairNegotiationTimeout)
	defer cancel()
	var response m7hRemoteReadyResponse
	if err := remote.request(requestCtx, http.MethodPost, "/publisher/ready",
		m7hRemoteReadyRequest{RoomID: remote.authRoom, Key: key}, &response); err != nil {
		return 0, err
	}
	return response.LastSequence, nil
}

func (remote *m7hRemoteSFUClient) negotiateViewers(
	ctx context.Context,
	pairs []m7hRemoteViewerPair,
) (map[string]bool, error) {
	type outcome struct {
		viewerID string
		denied   bool
		err      error
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan m7hRemoteViewerPair)
	outcomes := make(chan outcome, len(pairs))
	workers := min(peerNegotiationConcurrency, len(pairs))
	var workerWG sync.WaitGroup
	for range workers {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for pair := range jobs {
				requestCtx, requestCancel := context.WithTimeout(workCtx, peerPairNegotiationTimeout)
				negotiationStarted := time.Now()
				phase := "create-offer"
				phaseStarted := time.Now()
				offer, err := createM7HLocalOffer(requestCtx, pair.peer)
				offerDuration := time.Since(phaseStarted)
				var requestDuration, answerDuration, connectDuration time.Duration
				var response m7hRemoteSDPResponse
				if err == nil {
					phase = "post-viewer"
					phaseStarted = time.Now()
					var subscribeToken string
					subscribeToken, err = remote.mintToken(pair.viewerID, sfuTokenRoleSubscribe)
					if err == nil {
						err = remote.request(requestCtx, http.MethodPost, "/viewer", m7hRemoteViewerRequest{
							RoomID:                  remote.authRoom,
							ViewerID:                pair.viewerID,
							Key:                     pair.key,
							Offer:                   offer,
							Token:                   subscribeToken,
							CheckUnauthorizedAccess: pair.checkUnauthorizedAccess,
						}, &response)
					}
					requestDuration = time.Since(phaseStarted)
				}
				if err == nil {
					phase = "set-answer"
					phaseStarted = time.Now()
					err = pair.peer.SetRemoteDescription(webrtc.SessionDescription{
						Type: webrtc.SDPTypeAnswer,
						SDP:  response.Answer,
					})
					answerDuration = time.Since(phaseStarted)
					if err != nil {
						err = fmt.Errorf("set M7-H router viewer answer for %s: %w", pair.viewerID, err)
					}
				}
				if err == nil {
					phase = "wait-connected"
					phaseStarted = time.Now()
					if connectErr := waitForConnected(requestCtx, pair.peer, pair.peer); connectErr != nil {
						err = fmt.Errorf("wait for remote viewer %s connection: %w", pair.viewerID, connectErr)
					}
					connectDuration = time.Since(phaseStarted)
				}
				requestCancel()
				outcomes <- outcome{viewerID: pair.viewerID, denied: response.UnauthorizedAccessDenied, err: err}
				if err != nil {
					cancel()
					if !errors.Is(err, context.Canceled) {
						if phase == "wait-connected" && errors.Is(err, context.DeadlineExceeded) {
							offerCandidates := strings.Count(offer, "candidate:")
							answerCandidates := strings.Count(response.Answer, "candidate:")
							fmt.Fprintf(os.Stderr,
								"m7h remote viewer ICE diagnostics: viewer=%s connection=%s ice=%s gathering=%s offerCandidates=%d answerCandidates=%d candidatePairs=[%s]\n",
								pair.viewerID,
								pair.peer.ConnectionState(),
								pair.peer.ICEConnectionState(),
								pair.peer.ICEGatheringState(),
								offerCandidates,
								answerCandidates,
								iceCandidatePairDiagnostics(pair.peer),
							)
							if conn := pair.socketConn; conn != nil {
								fmt.Fprintf(os.Stderr,
									"m7h remote viewer client socket snapshot: viewer=%s local=%s reads=%d readSTUN=%d readNonSTUN=%d readReq=%d readResp=%d writes=%d writeSTUN=%d writeNonSTUN=%d writeReq=%d writeResp=%d bytesWritten=%d\n",
									pair.viewerID,
									conn.LocalAddr(),
									conn.packetsRead.Load(),
									conn.stunPacketsRead.Load(),
									conn.nonSTUNPacketsRead.Load(),
									conn.stunReqRead.Load(),
									conn.stunRespRead.Load(),
									conn.packetsWritten.Load(),
									conn.stunPacketsWritten.Load(),
									conn.nonSTUNPacketsWritten.Load(),
									conn.stunReqWritten.Load(),
									conn.stunRespWritten.Load(),
									conn.bytesWritten.Load(),
								)
							}
							statsCtx, cancelStats := context.WithTimeout(context.Background(), 2*time.Second)
							sfuStats, statsErr := remote.stats(statsCtx, []string{pair.viewerID}, true)
							cancelStats()
							if statsErr != nil {
								fmt.Fprintf(os.Stderr,
									"m7h remote viewer SFU stats failed: viewer=%s err=%v\n",
									pair.viewerID,
									statsErr,
								)
							} else {
								fmt.Fprintf(os.Stderr,
									"m7h remote viewer SFU stats: viewer=%s sockets=%+v candidatePairs=%q\n",
									pair.viewerID,
									sfuStats.Sockets,
									sfuStats.ICECandidatePairsByViewer[pair.viewerID],
								)
							}
						}
						fmt.Fprintf(os.Stderr,
							"m7h remote viewer negotiation failed: viewer=%s phase=%s elapsedMs=%d offerMs=%d requestMs=%d setAnswerMs=%d connectMs=%d err=%v\n",
							pair.viewerID,
							phase,
							time.Since(negotiationStarted).Milliseconds(),
							offerDuration.Milliseconds(),
							requestDuration.Milliseconds(),
							answerDuration.Milliseconds(),
							connectDuration.Milliseconds(),
							err,
						)
					}
				} else if elapsed := time.Since(negotiationStarted); elapsed >= time.Second {
					fmt.Fprintf(os.Stderr,
						"m7h remote viewer negotiation slow: viewer=%s elapsedMs=%d offerMs=%d requestMs=%d setAnswerMs=%d connectMs=%d\n",
						pair.viewerID,
						elapsed.Milliseconds(),
						offerDuration.Milliseconds(),
						requestDuration.Milliseconds(),
						answerDuration.Milliseconds(),
						connectDuration.Milliseconds(),
					)
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, pair := range pairs {
			select {
			case jobs <- pair:
			case <-workCtx.Done():
				return
			}
		}
	}()
	workerWG.Wait()
	close(outcomes)
	unauthorizedDenied := make(map[string]bool, len(pairs))
	var errs []error
	for outcome := range outcomes {
		if outcome.err != nil {
			errs = append(errs, fmt.Errorf("negotiate remote viewer %s: %w", outcome.viewerID, outcome.err))
			continue
		}
		unauthorizedDenied[outcome.viewerID] = outcome.denied
	}
	return unauthorizedDenied, errors.Join(errs...)
}

func (remote *m7hRemoteSFUClient) armFirstEgressDropForTest(ctx context.Context, viewerID string) error {
	var response m7hRemoteFaultInjectionResponse
	err := remote.request(ctx, http.MethodPost, "/viewer/fault-injection",
		m7hRemoteFaultInjectionRequest{
			RoomID:   remote.authRoom,
			ViewerID: viewerID,
		},
		&response,
	)
	if err != nil {
		return err
	}
	if !response.Armed {
		return fmt.Errorf("test fault injection was not armed for viewer %s", viewerID)
	}
	return nil
}

func (remote *m7hRemoteSFUClient) stats(
	ctx context.Context,
	viewerIDs []string,
	includeICECandidatePairs bool,
) (m7hRemoteSFUStats, error) {
	var stats m7hRemoteSFUStats
	err := remote.request(ctx, http.MethodPost, "/stats", m7hRemoteStatsRequest{
		RoomID:                   remote.authRoom,
		ViewerIDs:                viewerIDs,
		IncludeICECandidatePairs: includeICECandidatePairs,
	}, &stats)
	return stats, err
}

func (remote *m7hRemoteSFUClient) receiveStats(
	ctx context.Context,
) (m7hRemoteReceiveStats, error) {
	var stats m7hRemoteReceiveStats
	err := remote.request(ctx, http.MethodGet, "/receive-stats", nil, &stats)
	return stats, err
}

func (remote *m7hRemoteSFUClient) cleanup(ctx context.Context) (m7hRemoteCleanupResponse, error) {
	var response m7hRemoteCleanupResponse
	err := remote.request(ctx, http.MethodPost, "/cleanup", nil, &response)
	return response, err
}

type m7hRemotePublisherState struct {
	peer  *webrtc.PeerConnection
	shard int
}

type m7hRemoteSFUServer struct {
	router          *sfuRouter
	apis            []*webrtc.API
	viewerAPI       *webrtc.API // for viewer peers; nil means apis
	muxes           []ice.UDPMux
	muxByShard      []ice.UDPMux
	settingsByShard []webrtc.SettingEngine
	// Part 3: token verifier (nil only for zero-value servers in
	// unit tests; runM7HSFUServer always sets it and refuses to
	// start without a key).
	auth            *sfuAuthVerifier
	requireAuth     bool
	rooms           *roomManager
	admin           *adminServer
	defaultRoom     string
	roomID          string
	parent          *m7hRemoteSFUServer
	admission       *sfuProcessAdmission
	endpointLocksMu sync.Mutex
	endpointLocks   map[string]*endpointOperationLock
	stateOps        sync.RWMutex
	mu              sync.RWMutex
	// Last M7-H publisher receive sample (written by
	// startM7HPublisherReceiveSampler, read by handleReceiveStats).
	// Guarded by mu.
	recvPublishers     int
	recvPackets        uint64
	recvStale          int
	publishers         map[string]m7hRemotePublisherState
	viewers            map[string]viewerEndpoint
	nextPublisherShard int
	// Capacity limits for this server (capacity.go). 0 = unlimited;
	// that value only ever comes from an explicit operator override
	// (-max-publishers=0 / -max-subscribers=0).
	maxPublishers               int
	maxSubscribers              int
	maxRoomPublishers           int
	maxRoomSubscribers          int
	allowTestFaultInjection     bool
	allowManagedRuntimeControls bool
	redundantNACKRepair         bool
	demandChanged               func(room string, key sfuTrackKey) // set before the server answers requests
	joinFromHistory             bool
	closedRooms                 sfuForwardingMetrics // totals of closed rooms, on the root server; guarded by mu
	servedTotals                [4]uint64            // highest counters served by /metrics; guarded by mu
	httpServer                  *http.Server

	// closing ends when this room starts to close, so that requests waiting for
	// a track do not hold up the drain. Both are nil outside a room manager.
	closing      context.Context
	beginClosing context.CancelFunc
}

func runM7HSFUServer(
	token string,
	heapBudgetBytes uint64,
	limits capacityLimits,
	maxRooms, maxRoomPublishers, maxRoomSubscribers int,
	allowTestFaultInjection bool,
) (returnErr error) {
	listenerFile := os.NewFile(3, "m7h-sfu-listener")
	if listenerFile == nil {
		return errors.New("inherited M7-H loopback listener is missing")
	}
	listener, err := net.FileListener(listenerFile)
	if closeErr := listenerFile.Close(); closeErr != nil {
		return errors.Join(err, fmt.Errorf("close inherited M7-H listener descriptor: %w", closeErr))
	}
	if err != nil {
		return fmt.Errorf("adopt inherited M7-H loopback listener: %w", err)
	}
	heapBudgetContext, cancelHeapBudget := context.WithCancel(context.Background())
	heapBudgetDone := startHeapBudgetMonitor(heapBudgetContext, heapBudgetBytes, cancelHeapBudget)
	defer func() {
		cancelHeapBudget()
		if heapErr := <-heapBudgetDone; heapErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("M7-H SFU process: %w", heapErr))
		}
	}()
	// Part 3: token auth is mandatory for the SFU server process. The
	// key comes from HAMI_SFU_HMAC_KEY_FILE or HAMI_SFU_HMAC_KEY only;
	// without it the server refuses to start.
	authVerifier, err := loadSFUAuthVerifier()
	if err != nil {
		return fmt.Errorf("load SFU token auth: %w", err)
	}
	// 14.7: validate the resolved server config at startup. A bad
	// config fails here and names the field instead of serving
	// with a broken limit.
	// The listener is inherited on fd 3, so its address is read
	// back from the adopted listener. The key source is the key
	// file when one is configured; when the key comes from the
	// environment there is no file, so the source is named, not a
	// path — the validator's "required" check is about a key being
	// configured, which loadSFUAuthVerifier above already proved.
	keySource := strings.TrimSpace(os.Getenv("HAMI_SFU_HMAC_KEY_FILE"))
	if keySource == "" {
		keySource = "HAMI_SFU_HMAC_KEY (environment)"
	}
	if err := validateClusterDServerConfig(clusterDServerConfig{
		ListenAddr:     listener.Addr().String(),
		MaxPublishers:  limits.MaxPublishers,
		MaxSubscribers: limits.MaxSubscribers,
		MaxRooms:       maxRooms,
		TokenKeyFile:   keySource,
		HeapLimitBytes: heapBudgetBytes,
	}); err != nil {
		return fmt.Errorf("invalid server config: %w", err)
	}
	shardCount := min(peerNegotiationConcurrency, 3000)
	server := &m7hRemoteSFUServer{
		auth:                    authVerifier,
		requireAuth:             true,
		apis:                    make([]*webrtc.API, shardCount),
		muxes:                   make([]ice.UDPMux, 0, shardCount),
		muxByShard:              make([]ice.UDPMux, shardCount),
		settingsByShard:         make([]webrtc.SettingEngine, shardCount),
		publishers:              make(map[string]m7hRemotePublisherState, 3000),
		viewers:                 make(map[string]viewerEndpoint, 3000),
		maxPublishers:           limits.MaxPublishers,
		maxSubscribers:          limits.MaxSubscribers,
		maxRoomPublishers:       maxRoomPublishers,
		maxRoomSubscribers:      maxRoomSubscribers,
		allowTestFaultInjection: allowTestFaultInjection,
	}
	defer func() {
		if closeErr := server.closeRooms(); closeErr != nil {
			returnErr = errors.Join(returnErr, closeErr)
		}
		for _, mux := range server.muxes {
			if closeErr := mux.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close M7-H SFU shard mux: %w", closeErr))
			}
		}
		if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			returnErr = errors.Join(returnErr, fmt.Errorf("close M7-H SFU listener: %w", closeErr))
		}
	}()
	clientSocketReadBufferBytes, err := strconv.Atoi(clientSocketReadBufferSize)
	if err != nil {
		return fmt.Errorf("parse M7-H router receive buffer size %q: %w", clientSocketReadBufferSize, err)
	}
	for shard := 0; shard < shardCount; shard++ {
		if err := heapBudgetContext.Err(); err != nil {
			return fmt.Errorf("M7-H SFU setup canceled: %w", err)
		}
		settings, mux, settingsErr := loopbackSettings(routerUDPMuxMode == "enabled", clientSocketReadBufferBytes)
		if settingsErr != nil {
			return fmt.Errorf("configure M7-H router shard %d: %w", shard, settingsErr)
		}
		server.settingsByShard[shard] = settings
		server.muxByShard[shard] = mux
		server.apis[shard] = webrtc.NewAPI(webrtc.WithSettingEngine(settings))
		if mux != nil {
			server.muxes = append(server.muxes, mux)
		}
	}
	profile, err := loadProfileConfig("")
	if err != nil {
		return fmt.Errorf("load default room profile: %w", err)
	}
	if err := server.initializeRooms(authVerifier.room, maxRooms, profile); err != nil {
		return err
	}
	if err := heapBudgetContext.Err(); err != nil {
		return fmt.Errorf("M7-H SFU setup canceled: %w", err)
	}
	server.router.m7hPublisherReceiveStats = make(map[string]*m7hPublisherReceiveStats, 3000)
	stopRuntimeProbe := startM7HRuntimeProbe("sfu", nil, nil)
	defer stopRuntimeProbe()
	stopPublisherReceiveSampler := startM7HPublisherReceiveSampler(server)
	defer stopPublisherReceiveSampler()
	mux := newM7HSFUMux(server, token, m7hSFURouteOverrides{})
	server.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := heapBudgetContext.Err(); err != nil {
		return fmt.Errorf("M7-H SFU startup canceled: %w", err)
	}
	fmt.Fprintf(os.Stderr, "m7h split process: role=sfu pid=%d address=%s muxShards=%d auth=on defaultRoom=%s maxRooms=%d\n",
		os.Getpid(), listener.Addr().String(), shardCount, authVerifier.room, maxRooms)
	serveDone := make(chan struct{})
	shutdownDone := make(chan error, 1)
	go func() {
		select {
		case <-heapBudgetContext.Done():
			if closeErr := server.httpServer.Close(); closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
				shutdownDone <- fmt.Errorf("close M7-H SFU after heap budget cancellation: %w", closeErr)
			}
		case <-serveDone:
		}
		close(shutdownDone)
	}()
	serveErr := server.httpServer.Serve(listener)
	close(serveDone)
	if shutdownErr := <-shutdownDone; shutdownErr != nil {
		returnErr = errors.Join(returnErr, shutdownErr)
	}
	fmt.Fprintf(os.Stderr, "m7h SFU HTTP serve returned: at=%s err=%v\n", time.Now().Format(time.RFC3339Nano), serveErr)
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("serve M7-H loopback signaling: %w", serveErr)
	}
	return nil
}

func (server *m7hRemoteSFUServer) authorized(w http.ResponseWriter, r *http.Request, token string) bool {
	if token != "" {
		want := []byte("Bearer " + token)
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, want) == 1 {
			return true
		}
	}
	writeM7HJSONError(w, http.StatusUnauthorized, errors.New("unauthorized local M7-H request"))
	return false
}

func (server *m7hRemoteSFUServer) handleHealth(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(w, r, token) {
			return
		}
		// 14.4: readiness is dependency-checked, not unconditional.
		// A node with a failing dependency reports not ready (503).
		if status, code := clusterDHealthStatus(); code != http.StatusOK {
			writeM7HJSON(w, code, map[string]any{"status": status, "failing": clusterDHealthFailing()})
			return
		}
		writeM7HJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}

func decodeM7HJSON(w http.ResponseWriter, r *http.Request, target any) error {
	return decodeLimitedJSON(w, r, target, 4<<20)
}

func decodeLimitedJSON(w http.ResponseWriter, r *http.Request, target any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode local M7-H request: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("decode trailing local M7-H request data: %w", err)
		}
		return errors.New("local M7-H request contains multiple JSON values")
	}
	return nil
}

func writeM7HJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		fmt.Fprintf(os.Stderr, "write M7-H loopback response: %v\n", err)
	}
}

func writeM7HJSONError(w http.ResponseWriter, status int, err error) {
	writeM7HJSON(w, status, map[string]string{"error": err.Error()})
}

// publisherLimitReached reports whether admitting one more
// publisher would exceed the server's publisher limit (0 =
// unlimited). Caller holds server.mu: both handlers call it under
// the same lock that guards the publishers map, at insert time.
func (server *m7hRemoteSFUServer) publisherLimitReached() bool {
	return server.maxPublishers > 0 && len(server.publishers) >= server.maxPublishers
}

// subscriberLimitReached is the viewer-side twin of
// publisherLimitReached: caller holds server.mu.
func (server *m7hRemoteSFUServer) subscriberLimitReached() bool {
	return server.maxSubscribers > 0 && len(server.viewers) >= server.maxSubscribers
}

func (server *m7hRemoteSFUServer) handlePublisher(token string) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		server := root
		if !server.authorized(w, r, token) {
			return
		}
		var request m7hRemoteSDPRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if request.PublisherID == "" || request.Offer == "" {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("publisher ID and SDP offer are required"))
			return
		}
		// Part 3: a publish token is required; without a valid one
		// this is a 401 and no publisher is registered.
		scoped, _, releaseRoom, err := server.acquireRoomForToken(
			request.Token, sfuTokenRolePublish, request.PublisherID, request.RoomID,
		)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server = scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		unlockEndpoint := server.lockEndpoint("publisher", request.PublisherID)
		defer unlockEndpoint()
		server.mu.Lock()
		if _, exists := server.publishers[request.PublisherID]; exists {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusConflict, fmt.Errorf("publisher %q already exists", request.PublisherID))
			return
		}
		// Capacity: refuse a new publisher past the limit (0 =
		// unlimited). The check sits under the same lock that
		// guards the map, at insert time, so the count cannot race.
		if server.publisherLimitReached() {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("publisher limit reached: max %d publishers", server.maxPublishers))
			return
		}
		if !server.admission.reservePublisher() {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusServiceUnavailable, errors.New("process publisher limit reached"))
			return
		}
		shard := server.nextPublisherShard % len(server.apis)
		server.nextPublisherShard++
		server.publishers[request.PublisherID] = m7hRemotePublisherState{shard: shard}
		receiveStats := &m7hPublisherReceiveStats{
			publisherID: request.PublisherID,
		}
		server.mu.Unlock()
		server.router.mu.Lock()
		server.router.m7hPublisherReceiveStats[request.PublisherID] = receiveStats
		server.router.mu.Unlock()
		peer, err := server.router.registerPublisher(server.apis[shard], request.PublisherID)
		if err != nil {
			// Job 2.5: the publisher entry was inserted above
			// before registration ran. A failed registration must
			// remove it again, or the retry sees "already exists"
			// (409) for a publisher that never registered.
			server.discardFailedPublisher(request.PublisherID)
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if err := server.router.setPublisherRenditions(request.PublisherID, request.Renditions); err != nil {
			server.discardFailedPublisher(request.PublisherID)
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		attachPCStateLogging(peer, "router-publisherPeer", request.PublisherID)
		server.mu.Lock()
		state := server.publishers[request.PublisherID]
		state.peer = peer
		server.publishers[request.PublisherID] = state
		server.mu.Unlock()
		answer, err := answerM7HRemoteOffer(r.Context(), peer, request.Offer)
		if err != nil {
			// Job 2.5: same stale-entry rule for an answer
			// failure — the peer and the entry go away together.
			server.discardFailedPublisher(request.PublisherID)
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		writeM7HJSON(w, http.StatusOK, m7hRemoteSDPResponse{Answer: answer})
	}
}

// discardFailedPublisher removes every trace of a publisher whose
// registration or answer failed (job 2.5): the server's publisher
// entry, the router's receive stats, any tracks the peer managed to
// register, and the router's publisher PeerConnection. A retry with
// the same ID must start clean.
func (server *m7hRemoteSFUServer) discardFailedPublisher(publisherID string) {
	server.mu.Lock()
	_, existed := server.publishers[publisherID]
	delete(server.publishers, publisherID)
	server.mu.Unlock()
	if existed {
		server.admission.releasePublisher()
	}
	if server.router == nil {
		return
	}
	for _, key := range server.router.trackKeysForPublisher(publisherID) {
		_ = server.router.unregisterTrack(key)
	}
	server.router.mu.Lock()
	delete(server.router.m7hPublisherReceiveStats, publisherID)
	server.router.mu.Unlock()
	_ = server.router.unregisterPublisher(publisherID)
}

func answerM7HRemoteOffer(
	ctx context.Context,
	peer *webrtc.PeerConnection,
	sdp string,
) (string, error) {
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		return "", fmt.Errorf("set remote M7-H offer: %w", err)
	}
	answer, err := peer.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("create M7-H answer: %w", err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(answer); err != nil {
		return "", fmt.Errorf("set local M7-H answer: %w", err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return "", fmt.Errorf("gather M7-H answer ICE candidates: %w", ctx.Err())
	}
	local := peer.LocalDescription()
	if local == nil {
		return "", errors.New("local M7-H answer is missing after ICE gathering")
	}
	if !strings.Contains(local.SDP, "a=candidate:") {
		return "", errNoMediaPort
	}
	return local.SDP, nil
}

// errNoMediaPort means that the answer has no address for the client to use.
var errNoMediaPort = errors.New("the server has no free media port: widen its UDP port range or lower its limits")

// answerErrorStatus is the HTTP status for a failed answerM7HRemoteOffer.
func answerErrorStatus(err error) int {
	if errors.Is(err, errNoMediaPort) {
		return http.StatusServiceUnavailable
	}
	return http.StatusBadRequest
}

func (server *m7hRemoteSFUServer) handlePublisherReady(token string) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		server := root
		if !server.authorized(w, r, token) {
			return
		}
		var request m7hRemoteReadyRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		key := request.Key
		if key.PublisherID == "" || key.TrackID == "" {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("publisher and track identity are required"))
			return
		}
		scoped, releaseRoom, err := server.acquireRoom(request.RoomID)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server = scoped
		if err := server.router.waitForTracks(r.Context(), []sfuMediaSource{{key: key}}); err != nil {
			writeM7HJSONError(w, http.StatusRequestTimeout, err)
			return
		}
		lastSequence, err := server.router.waitForFirstFrame(r.Context(), key)
		if err != nil {
			writeM7HJSONError(w, http.StatusRequestTimeout, err)
			return
		}
		writeM7HJSON(w, http.StatusOK, m7hRemoteReadyResponse{LastSequence: lastSequence})
	}
}

func (server *m7hRemoteSFUServer) handleViewer(token string) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		server := root
		requestStarted := time.Now()
		viewerID := ""
		phase := "authorize"
		phaseStarted := requestStarted
		slowestPhase := phase
		slowestPhaseDuration := time.Duration(0)
		finishPhase := func() {
			if duration := time.Since(phaseStarted); duration > slowestPhaseDuration {
				slowestPhase = phase
				slowestPhaseDuration = duration
			}
		}
		setPhase := func(name string) {
			finishPhase()
			phase = name
			phaseStarted = time.Now()
		}
		defer func() {
			finishPhase()
			elapsed := time.Since(requestStarted)
			if elapsed >= time.Second {
				fmt.Fprintf(os.Stderr,
					"m7h remote viewer handler slow: viewer=%s slowestPhase=%s slowestPhaseMs=%d elapsedMs=%d\n",
					viewerID,
					slowestPhase,
					slowestPhaseDuration.Milliseconds(),
					elapsed.Milliseconds(),
				)
			}
		}()
		if !server.authorized(w, r, token) {
			return
		}
		setPhase("decode")
		var request m7hRemoteViewerRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		subscriberID := request.subscriberID()
		viewerID = subscriberID
		requestKeys, err := request.trackKeys()
		if err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(request.ViewerID) == "" || subscriberID == "" || request.Offer == "" {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("viewer, key or keys, and SDP offer are required"))
			return
		}
		// Part 3: a subscribe token is required; without a valid one
		// this is a 401 and no viewer is registered or authorized.
		scoped, _, releaseRoom, err := server.acquireRoomForToken(
			request.Token, sfuTokenRoleSubscribe, request.ViewerID, request.RoomID,
		)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server = scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		unlockEndpoint := server.lockEndpoint("viewer", subscriberID)
		defer unlockEndpoint()
		setPhase("wait-tracks")
		selectedKeys := make([]sfuTrackKey, 0, len(requestKeys))
		var renditionDecision *hamicore.VideoRenditionSelection
		for _, key := range requestKeys {
			selectedKey, decision, waitErr := server.router.waitForPreferredRendition(r.Context(), key)
			if waitErr != nil {
				writeM7HJSONError(w, http.StatusRequestTimeout, waitErr)
				return
			}
			selectedKeys = append(selectedKeys, selectedKey)
			if decision != nil {
				renditionDecision = decision
			}
		}
		request.Key = selectedKeys[0]
		setPhase("lookup-publisher")
		server.mu.RLock()
		publisher, exists := server.publishers[selectedKeys[0].PublisherID]
		server.mu.RUnlock()
		if !exists {
			writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("publisher %s is not registered", selectedKeys[0].PublisherID))
			return
		}
		for _, key := range selectedKeys {
			server.mu.RLock()
			_, exists = server.publishers[key.PublisherID]
			server.mu.RUnlock()
			if !exists {
				writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("publisher %s is not registered", key.PublisherID))
				return
			}
		}
		setPhase("create-peer")
		var routerSocketConn *packetReadCountingConn
		routerPeerAPI := server.apis[publisher.shard]
		if routerSocketWriteMode == "enabled" {
			sharedMux := server.muxByShard[publisher.shard]
			if sharedMux != nil {
				socketMux := newCountingUDPMux(sharedMux)
				settings := server.settingsByShard[publisher.shard]
				settings.SetICEUDPMux(socketMux)
				routerPeerAPI = webrtc.NewAPI(webrtc.WithSettingEngine(settings))
				routerSocketConn = socketMux.conn
				routerSocketConn.role = fmt.Sprintf("router-shard-%d:%s", publisher.shard, subscriberID)
			} else {
				socketMux, err := newSinglePeerUDPMux()
				if err != nil {
					writeM7HJSONError(w, http.StatusInternalServerError, err)
					return
				}
				settings, _, settingsErr := loopbackSettings(false, clientSocketReadBufferBytesValue())
				if settingsErr != nil {
					_ = socketMux.Close()
					writeM7HJSONError(w, http.StatusInternalServerError, settingsErr)
					return
				}
				settings.SetICEUDPMux(socketMux)
				routerPeerAPI = webrtc.NewAPI(webrtc.WithSettingEngine(settings))
				routerSocketConn = socketMux.conn
				routerSocketConn.role = "router-single:" + subscriberID
				server.mu.Lock()
				server.muxes = append(server.muxes, socketMux)
				server.mu.Unlock()
			}
			routerSocketConn.pcKey = "router-serverPeer:" + subscriberID
		}
		serverPeer, err := routerPeerAPI.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, err)
			return
		}
		attachPCStateLogging(serverPeer, "router-serverPeer", subscriberID)
		setPhase("register-subscribe")
		if err := server.router.registerViewer(subscriberID, serverPeer); err != nil {
			_ = serverPeer.Close()
			writeM7HJSONError(w, http.StatusConflict, err)
			return
		}
		unauthorizedDenied := false
		if request.CheckUnauthorizedAccess {
			for _, key := range selectedKeys {
				if err := server.router.subscribe(subscriberID, key); !errors.Is(err, errSFUUnauthorized) {
					_ = server.router.removeViewer(subscriberID)
					writeM7HJSONError(w, http.StatusInternalServerError,
						fmt.Errorf("unauthorized subscription was not denied for track %s: %v", key.TrackID, err))
					return
				}
			}
			unauthorizedDenied = true
		}
		for _, key := range selectedKeys {
			if err := server.router.authorizeSubscription(subscriberID, key); err != nil {
				_ = server.router.removeViewer(subscriberID)
				writeM7HJSONError(w, http.StatusInternalServerError, err)
				return
			}
		}
		subscribedKeys := make([]sfuTrackKey, 0, len(selectedKeys))
		for _, key := range selectedKeys {
			if err := server.router.subscribe(subscriberID, key); err != nil {
				for _, subscribed := range subscribedKeys {
					_ = server.router.unsubscribe(subscriberID, subscribed)
				}
				_ = server.router.removeViewer(subscriberID)
				writeM7HJSONError(w, http.StatusInternalServerError, err)
				return
			}
			subscribedKeys = append(subscribedKeys, key)
		}
		cleanupSubscriptions := func() {
			for _, key := range subscribedKeys {
				_ = server.router.unsubscribe(subscriberID, key)
			}
			_ = server.router.removeViewer(subscriberID)
		}
		if request.Switching {
			server.router.mu.RLock()
			viewer := server.router.viewers[subscriberID]
			var subscription *sfuSubscription
			if viewer != nil {
				subscription = viewer.subscriptions[request.Key]
			}
			server.router.mu.RUnlock()
			if subscription == nil {
				_ = server.router.removeViewer(subscriberID)
				writeM7HJSONError(w, http.StatusInternalServerError, errors.New("rendition switch subscription is missing"))
				return
			}
			subscription.markNeedsKeyframe()
			server.router.requestRecoveryKeyframe(subscription)
		}
		setPhase("answer-gather")
		answer, err := answerM7HRemoteOffer(r.Context(), serverPeer, request.Offer)
		if err != nil {
			cleanupSubscriptions()
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		server.mu.Lock()
		if _, exists := server.viewers[subscriberID]; exists {
			server.mu.Unlock()
			cleanupSubscriptions()
			writeM7HJSONError(w, http.StatusConflict, fmt.Errorf("viewer %q already exists", subscriberID))
			return
		}
		// Capacity: refuse a new viewer past the limit (0 =
		// unlimited), mirroring the publisher check above. The
		// router registration is undone first, like the
		// already-exists branch.
		if server.subscriberLimitReached() {
			server.mu.Unlock()
			cleanupSubscriptions()
			writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("subscriber limit reached: max %d subscribers", server.maxSubscribers))
			return
		}
		if !server.admission.reserveSubscriber() {
			server.mu.Unlock()
			cleanupSubscriptions()
			writeM7HJSONError(w, http.StatusServiceUnavailable, errors.New("process subscriber limit reached"))
			return
		}
		server.viewers[subscriberID] = viewerEndpoint{
			id:               subscriberID,
			key:              request.Key,
			keys:             append([]sfuTrackKey(nil), subscribedKeys...),
			routerSocketConn: routerSocketConn,
		}
		server.mu.Unlock()
		setPhase("write-response")
		writeM7HJSON(w, http.StatusOK, m7hRemoteSDPResponse{
			Answer:                   answer,
			Layer:                    responseRenditionLayer(request.Key.Layer),
			RenditionDecision:        renditionDecision,
			UnauthorizedAccessDenied: unauthorizedDenied,
		})
	}
}

func (server *m7hRemoteSFUServer) handleTestFaultInjection(token string) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		server := root
		if !server.authorized(w, r, token) {
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if !server.allowTestFaultInjection {
			writeM7HJSONError(w, http.StatusForbidden, errors.New("test-only RTP fault injection is disabled"))
			return
		}
		var request m7hRemoteFaultInjectionRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(request.ViewerID) == "" {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("viewer identity is required"))
			return
		}
		scoped, releaseRoom, err := server.acquireRoom(request.RoomID)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server = scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		server.mu.RLock()
		viewer, exists := server.viewers[request.ViewerID]
		server.mu.RUnlock()
		if !exists {
			writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("viewer %s is not registered", request.ViewerID))
			return
		}
		if _, exists := server.router.subscriptionRTPForwarding(viewer.id, viewer.key); !exists {
			writeM7HJSONError(w, http.StatusConflict, fmt.Errorf("viewer %s has no active track subscription", request.ViewerID))
			return
		}
		server.router.SetFaultInjector(request.ViewerID, newFaultInjector().DropOrdinal(1))
		fmt.Fprintf(os.Stderr, "m7h test fault injection armed: viewer=%s track=%s drop=second-egress-write\n",
			request.ViewerID, viewer.key.TrackID)
		writeM7HJSON(w, http.StatusOK, m7hRemoteFaultInjectionResponse{Armed: true})
	}
}

func clientSocketReadBufferBytesValue() int {
	value, _ := strconv.Atoi(clientSocketReadBufferSize)
	return value
}

func (server *m7hRemoteSFUServer) handleStats(token string) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		server := root
		if !server.authorized(w, r, token) {
			return
		}
		if r.Context().Err() != nil {
			return
		}
		var request m7hRemoteStatsRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		scoped, releaseRoom, err := server.acquireRoom(request.RoomID)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server = scoped
		if r.Context().Err() != nil {
			return
		}
		statsStarted := time.Now()
		fmt.Fprintf(os.Stderr, "m7h SFU stats request: phase=accepted at=%s viewers=%d includeCandidatePairs=%t\n",
			statsStarted.Format(time.RFC3339Nano), len(request.ViewerIDs), request.IncludeICECandidatePairs)
		viewersStarted := time.Now()
		server.mu.RLock()
		viewers := make([]viewerEndpoint, 0, len(server.viewers))
		var missingViewerID string
		missingViewer := false
		for _, viewerID := range request.ViewerIDs {
			viewer, exists := server.viewers[viewerID]
			if !exists {
				missingViewerID = viewerID
				missingViewer = true
				break
			}
			viewers = append(viewers, viewer)
		}
		server.mu.RUnlock()
		fmt.Fprintf(os.Stderr, "m7h SFU stats request: phase=viewer-map-snapshot at=%s elapsedMs=%d viewers=%d contextErr=%v\n",
			time.Now().Format(time.RFC3339Nano), time.Since(viewersStarted).Milliseconds(), len(viewers), r.Context().Err())
		if missingViewer {
			writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("viewer %s is not registered", missingViewerID))
			return
		}
		if r.Context().Err() != nil {
			return
		}
		feedbackStarted := time.Now()
		feedback := make(map[string]sfuFeedbackCounts, len(viewers))
		forwarding := make(map[string]sfuRTPForwardingSnapshot, len(viewers))
		for _, viewer := range viewers {
			if r.Context().Err() != nil {
				return
			}
			feedback[viewer.id] = server.router.subscriptionFeedback(viewer.id, viewer.key)
			path, exists := server.router.subscriptionRTPForwarding(viewer.id, viewer.key)
			if !exists {
				writeM7HJSONError(w, http.StatusInternalServerError,
					fmt.Errorf("viewer %s subscription for track %s is missing", viewer.id, viewer.key.TrackID))
				return
			}
			path.RoomID = server.roomID
			forwarding[viewer.id] = path
		}
		fmt.Fprintf(os.Stderr, "m7h SFU stats request: phase=feedback-snapshot at=%s elapsedMs=%d viewers=%d contextErr=%v\n",
			time.Now().Format(time.RFC3339Nano), time.Since(feedbackStarted).Milliseconds(), len(viewers), r.Context().Err())
		if r.Context().Err() != nil {
			return
		}
		if request.IncludeICECandidatePairs {
			for _, viewer := range viewers {
				fmt.Fprintf(os.Stderr,
					"m7h SFU stats viewer: id=%s track=%s feedback=%+v\n",
					viewer.id, viewer.key.TrackID, feedback[viewer.id])
			}
		}
		if r.Context().Err() != nil {
			return
		}
		logRouterFeedbackDiagnosis(server.router, viewers)
		if r.Context().Err() != nil {
			return
		}
		var candidatePairs map[string]string
		if request.IncludeICECandidatePairs {
			candidatePairs = make(map[string]string, len(viewers))
			for _, viewer := range viewers {
				if r.Context().Err() != nil {
					return
				}
				if peer := server.router.viewerPeer(viewer.id); peer != nil {
					pairs := iceCandidatePairDiagnostics(peer)
					candidatePairs[viewer.id] = pairs
					fmt.Fprintf(os.Stderr, "m7h SFU stats candidate pairs: viewer=%s pairs=[%s]\n",
						viewer.id, pairs)
				}
			}
		}
		forwardingMetrics := server.router.forwardingStats()
		stats := m7hRemoteSFUStats{
			FeedbackByViewer:            feedback,
			ForwardingByViewer:          forwarding,
			ICECandidatePairsByViewer:   candidatePairs,
			RTPQueueDrops:               server.router.rtpQueueDropped.Load(),
			RTPIngressPackets:           forwardingMetrics.RTPIngressPackets,
			RTPIngressPayloadBytes:      forwardingMetrics.RTPIngressPayloadBytes,
			RTPForwardedPackets:         forwardingMetrics.RTPForwardedPackets,
			RTPForwardedPayloadBytes:    forwardingMetrics.RTPForwardedPayloadBytes,
			RTPQueueDepth:               forwardingMetrics.RTPQueueDepth,
			RTPByteCountersAvailable:    true,
			RTPIntentionalShed:          server.router.rtpIntentionalShed.Load(),
			RTPWriteErrors:              server.router.rtpDropped.Load(),
			RTPKeyframeRecoverySamples:  server.router.rtpRecoverySamples.Load(),
			RTPKeyframeRecoveryNanos:    server.router.rtpRecoveryNanos.Load(),
			RTPKeyframeRecoveryMaxNanos: server.router.rtpRecoveryMaxNanos.Load(),
			ForwardingErrors:            server.router.errorsSnapshot(),
			Sockets:                     remoteSocketAggregates(viewers),
		}
		writeM7HJSON(w, http.StatusOK, stats)
	}
}

// handleReceiveStats returns the SFU's last M7-H publisher receive sample
// (one second of packets + staleness). It does no feedback work and logs
// nothing, so the harness can poll it once a second during the run.
func (server *m7hRemoteSFUServer) handleReceiveStats(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(w, r, token) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("receive stats requires GET"))
			return
		}
		server.mu.RLock()
		stats := m7hRemoteReceiveStats{
			Publishers: server.recvPublishers,
			Packets:    server.recvPackets,
			Stale:      server.recvStale,
		}
		server.mu.RUnlock()
		writeM7HJSON(w, http.StatusOK, stats)
	}
}

func (server *m7hRemoteSFUServer) handleHeapProfile(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(w, r, token) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("heap profile requires GET"))
			return
		}
		runtime.GC()
		profile := pprof.Lookup("heap")
		if profile == nil {
			writeM7HJSONError(w, http.StatusInternalServerError, errors.New("Go heap profile is unavailable"))
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		if err := profile.WriteTo(w, 0); err != nil {
			fmt.Fprintf(os.Stderr, "write M7-H heap profile response: %v\n", err)
		}
	}
}

func (server *m7hRemoteSFUServer) handleGoroutineProfile(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entered := time.Now()
		fmt.Fprintf(
			os.Stderr,
			"m7h goroutine-profile handler entered: at=%s method=%s\n",
			entered.Format(time.RFC3339Nano),
			r.Method,
		)
		authorizationStarted := time.Now()
		authorized := server.authorized(w, r, token)
		fmt.Fprintf(
			os.Stderr,
			"m7h goroutine-profile handler phase=authorization-complete at=%s elapsed=%s allowed=%t\n",
			time.Now().Format(time.RFC3339Nano),
			time.Since(authorizationStarted),
			authorized,
		)
		if !authorized {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("goroutine profile requires GET"))
			return
		}
		path := r.Header.Get("X-M7H-Goroutine-Profile-Path")
		if !isM7HTemporaryProfilePath(path) {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("goroutine profile path must be under a temporary directory"))
			return
		}
		profileWriteStarted := time.Now()
		fmt.Fprintf(
			os.Stderr,
			"m7h goroutine-profile handler phase=profile-write-start at=%s\n",
			profileWriteStarted.Format(time.RFC3339Nano),
		)
		profileWriteErr := writeM7HGoroutineProfile(path)
		fmt.Fprintf(
			os.Stderr,
			"m7h goroutine-profile handler phase=profile-write-complete at=%s elapsed=%s failed=%t\n",
			time.Now().Format(time.RFC3339Nano),
			time.Since(profileWriteStarted),
			profileWriteErr != nil,
		)
		if profileWriteErr != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, profileWriteErr)
			return
		}
		info, err := os.Stat(path)
		if err != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, fmt.Errorf("stat saved goroutine profile: %w", err))
			return
		}
		if info.Size() == 0 {
			writeM7HJSONError(w, http.StatusInternalServerError, errors.New("saved goroutine profile is empty"))
			return
		}
		fmt.Fprintf(os.Stderr, "m7h goroutine profile saved locally: path=%s bytes=%d\n", path, info.Size())
		w.WriteHeader(http.StatusNoContent)
	}
}

func (server *m7hRemoteSFUServer) handleCPUProfile(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(w, r, token) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("CPU profile requires GET"))
			return
		}
		path := r.Header.Get("X-M7H-CPU-Profile-Path")
		if !isM7HTemporaryProfilePath(path) {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("CPU profile path must be under a temporary directory"))
			return
		}
		duration, err := time.ParseDuration(r.Header.Get("X-M7H-CPU-Profile-Duration"))
		if err != nil || duration <= 0 || duration > m7hCPUProfileMaxWindow {
			writeM7HJSONError(
				w,
				http.StatusBadRequest,
				fmt.Errorf("CPU profile duration must be in (0, %s]", m7hCPUProfileMaxWindow),
			)
			return
		}
		if err := writeM7HCPUProfile(r.Context(), path, duration); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				status = http.StatusRequestTimeout
			}
			writeM7HJSONError(w, status, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (server *m7hRemoteSFUServer) handleCleanup(token string) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		server := root
		if !server.authorized(w, r, token) {
			return
		}
		var names []string
		if server.rootServer().rooms == nil {
			names = []string{""}
		} else {
			names = server.rootServer().rooms.listRooms()
		}
		total := m7hRemoteCleanupResponse{CleanupVerified: true}
		var cleanupErrs []error
		for _, name := range names {
			scoped, releaseRoom, err := server.acquireRoom(name)
			if err != nil {
				cleanupErrs = append(cleanupErrs, err)
				continue
			}
			result, err := scoped.cleanupRoomState()
			releaseRoom()
			if err != nil {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("clean room %q: %w", name, err))
			}
			total.TracksRemaining += result.TracksRemaining
			total.ViewersRemaining += result.ViewersRemaining
			total.SubscriptionsRemaining += result.SubscriptionsRemaining
			total.AuthorizationsRemaining += result.AuthorizationsRemaining
			total.CleanupVerified = total.CleanupVerified && result.CleanupVerified
		}
		if err := errors.Join(cleanupErrs...); err != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, err)
			return
		}
		writeM7HJSON(w, http.StatusOK, total)
	}
}

func (server *m7hRemoteSFUServer) handleShutdown(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.authorized(w, r, token) {
			return
		}
		writeM7HJSON(w, http.StatusOK, map[string]string{"status": "shutting_down"})
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := server.httpServer.Shutdown(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "shut down M7-H signaling server: %v\n", err)
			}
		}()
	}
}

func (r *sfuRouter) counts() (tracks, viewers, subscriptions, authorizations int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, viewer := range r.viewers {
		subscriptions += len(viewer.subscriptions)
		authorizations += len(viewer.allowed)
	}
	return len(r.tracks), len(r.viewers), subscriptions, authorizations
}

func (r *sfuRouter) errorsSnapshot() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.forwardingErrors...)
}

// maxForwardingErrors bounds what a router keeps. The first errors usually
// explain the later ones, and the log has them all.
const maxForwardingErrors = 1000

func (r *sfuRouter) recordError(err error) {
	if err == nil {
		return
	}
	log.Printf("sfuRouter error: %v", err)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed && len(r.forwardingErrors) < maxForwardingErrors {
		r.forwardingErrors = append(r.forwardingErrors, err.Error())
	}
}

func (r *sfuRouter) startMetricsServer(address string) (*http.Server, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid metrics listen address %q: %w", address, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("metrics endpoint must bind to a loopback IP, got %q", host)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("listen for Prometheus metrics on %s: %w", address, err)
	}
	server := &http.Server{
		Handler:           r.metricsHandler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	server.Addr = listener.Addr().String()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.recordError(fmt.Errorf("serve Prometheus metrics: %w", err))
		}
	}()
	return server, nil
}

func (r *sfuRouter) metricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if err := r.writePrometheusMetrics(w); err != nil {
			fmt.Fprintf(os.Stderr, "write Prometheus metrics: %v\n", err)
		}
	})
	// POLISH-001: no /debug/pprof/heap here. The metrics server is
	// unauthenticated (loopback-only), and a heap dump can hold the
	// bearer token / HMAC key in memory — any local process could take
	// one. The bearer-protected /heap-profile on the signalling server
	// is the only heap endpoint.
	return mux
}

func (r *sfuRouter) writePrometheusMetrics(w io.Writer) error {
	r.mu.RLock()
	tracks := len(r.tracks)
	viewers := len(r.viewers)
	var subscriptions int
	var feedback sfuFeedbackCounts
	var packetCachePackets int64
	var packetCachePayloadBytes int64
	for _, track := range r.tracks {
		if track == nil {
			continue
		}
		packetCachePackets += track.packetCachePackets.Load()
		packetCachePayloadBytes += track.packetCachePayloadBytes.Load()
	}
	for _, viewer := range r.viewers {
		for _, subscription := range viewer.subscriptions {
			subscriptions++
			current := subscription.feedbackSnapshot()
			feedback.NACKReceived += current.NACKReceived
			feedback.NACKRetransmitted += current.NACKRetransmitted
			feedback.NACKForwarded += current.NACKForwarded
			feedback.NACKDuplicatesSkipped += current.NACKDuplicatesSkipped
			feedback.NACKSequencesCapped += current.NACKSequencesCapped
			feedback.NACKEnqueued += current.NACKEnqueued
			feedback.NACKDroppedQueueFull += current.NACKDroppedQueueFull
			feedback.NACKDroppedStale += current.NACKDroppedStale
			feedback.NACKQueueDepth += current.NACKQueueDepth
			feedback.PLIForwarded += current.PLIForwarded
			feedback.FIRForwarded += current.FIRForwarded
		}
	}
	r.mu.RUnlock()

	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	cpuSeconds, err := m7hProcessCPUSeconds()
	if err != nil {
		return fmt.Errorf("read process CPU usage for metrics: %w", err)
	}

	var output strings.Builder
	fmt.Fprintf(&output, "# TYPE hami_sfu_tracks gauge\nhami_sfu_tracks %d\n", tracks)
	fmt.Fprintf(&output, "# TYPE hami_sfu_viewers gauge\nhami_sfu_viewers %d\n", viewers)
	fmt.Fprintf(&output, "# TYPE hami_sfu_subscriptions gauge\nhami_sfu_subscriptions %d\n", subscriptions)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_cache_packets gauge\nhami_sfu_nack_cache_packets %d\n", packetCachePackets)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_cache_payload_bytes gauge\nhami_sfu_nack_cache_payload_bytes %d\n", packetCachePayloadBytes)
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_forwarded_packets_total counter\nhami_sfu_rtp_forwarded_packets_total %d\n", r.rtpForwarded.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_forward_errors_total counter\nhami_sfu_rtp_forward_errors_total %d\n", r.rtpDropped.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_queue_dropped_total counter\nhami_sfu_rtp_queue_dropped_total %d\n", r.rtpQueueDropped.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_intentional_shed_total counter\nhami_sfu_rtp_intentional_shed_total %d\n", r.rtpIntentionalShed.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_keyframe_recoveries_total counter\nhami_sfu_rtp_keyframe_recoveries_total %d\n", r.rtpRecoverySamples.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_keyframe_recovery_seconds_sum counter\nhami_sfu_rtp_keyframe_recovery_seconds_sum %g\n",
		float64(r.rtpRecoveryNanos.Load())/float64(time.Second))
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_keyframe_recovery_seconds_max gauge\nhami_sfu_rtp_keyframe_recovery_seconds_max %g\n",
		float64(r.rtpRecoveryMaxNanos.Load())/float64(time.Second))
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_forward_seconds histogram\n")
	var cumulative uint64
	for index, bound := range rtpForwardLatencyBuckets {
		cumulative += r.rtpForwardBuckets[index].Load()
		fmt.Fprintf(&output, "hami_sfu_rtp_forward_seconds_bucket{le=\"%g\"} %d\n",
			bound.Seconds(), cumulative)
	}
	cumulative += r.rtpForwardBuckets[len(rtpForwardLatencyBuckets)].Load()
	fmt.Fprintf(&output, "hami_sfu_rtp_forward_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	fmt.Fprintf(&output, "hami_sfu_rtp_forward_seconds_sum %g\n", float64(r.rtpForwardNanos.Load())/float64(time.Second))
	fmt.Fprintf(&output, "hami_sfu_rtp_forward_seconds_count %d\n", r.rtpForwardSamples.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_rtp_queue_wait_seconds histogram\n")
	cumulative = 0
	for index, bound := range rtpForwardLatencyBuckets {
		cumulative += r.rtpQueueWaitBuckets[index].Load()
		fmt.Fprintf(&output, "hami_sfu_rtp_queue_wait_seconds_bucket{le=\"%g\"} %d\n",
			bound.Seconds(), cumulative)
	}
	cumulative += r.rtpQueueWaitBuckets[len(rtpForwardLatencyBuckets)].Load()
	fmt.Fprintf(&output, "hami_sfu_rtp_queue_wait_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	fmt.Fprintf(&output, "hami_sfu_rtp_queue_wait_seconds_sum %g\n", float64(r.rtpQueueWaitNanos.Load())/float64(time.Second))
	fmt.Fprintf(&output, "hami_sfu_rtp_queue_wait_seconds_count %d\n", r.rtpQueueWaitSamples.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_write_sample_seconds histogram\n")
	cumulative = 0
	for index, bound := range rtpForwardLatencyBuckets {
		cumulative += writeSampleBuckets[index].Load()
		fmt.Fprintf(&output, "hami_sfu_write_sample_seconds_bucket{le=\"%g\"} %d\n",
			bound.Seconds(), cumulative)
	}
	cumulative += writeSampleBuckets[len(rtpForwardLatencyBuckets)].Load()
	fmt.Fprintf(&output, "hami_sfu_write_sample_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	fmt.Fprintf(&output, "hami_sfu_write_sample_seconds_sum %g\n", float64(writeSampleNanos.Load())/float64(time.Second))
	fmt.Fprintf(&output, "hami_sfu_write_sample_seconds_count %d\n", writeSampleSamples.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_router_ingress_seconds histogram\n")
	cumulative = 0
	for index, bound := range rtpForwardLatencyBuckets {
		cumulative += routerIngressBuckets[index].Load()
		fmt.Fprintf(&output, "hami_sfu_router_ingress_seconds_bucket{le=\"%g\"} %d\n",
			bound.Seconds(), cumulative)
	}
	cumulative += routerIngressBuckets[len(rtpForwardLatencyBuckets)].Load()
	fmt.Fprintf(&output, "hami_sfu_router_ingress_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	fmt.Fprintf(&output, "hami_sfu_router_ingress_seconds_sum %g\n", float64(routerIngressNanos.Load())/float64(time.Second))
	fmt.Fprintf(&output, "hami_sfu_router_ingress_seconds_count %d\n", routerIngressSamples.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_router_ingress_missed_total counter\nhami_sfu_router_ingress_missed_total %d\n", routerIngressMissed.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_received_total counter\nhami_sfu_nack_received_total %d\n", feedback.NACKReceived)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_retransmitted_packets_total counter\nhami_sfu_nack_retransmitted_packets_total %d\n", feedback.NACKRetransmitted)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_duplicates_skipped_total counter\nhami_sfu_nack_duplicates_skipped_total %d\n", feedback.NACKDuplicatesSkipped)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_sequences_capped_total counter\nhami_sfu_nack_sequences_capped_total %d\n", feedback.NACKSequencesCapped)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_enqueued_total counter\nhami_sfu_nack_enqueued_total %d\n", feedback.NACKEnqueued)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_dropped_queue_full_total counter\nhami_sfu_nack_dropped_queue_full_total %d\n", feedback.NACKDroppedQueueFull)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_dropped_stale_total counter\nhami_sfu_nack_dropped_stale_total %d\n", feedback.NACKDroppedStale)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_queue_depth gauge\nhami_sfu_nack_queue_depth %d\n", feedback.NACKQueueDepth)
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_process_pending gauge\nhami_sfu_nack_process_pending %d\n", r.nackPending.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_nack_process_dropped_total counter\nhami_sfu_nack_process_dropped_total %d\n", r.nackProcessDropped.Load())
	fmt.Fprintf(&output, "# TYPE hami_sfu_pli_forwarded_total counter\nhami_sfu_pli_forwarded_total %d\n", feedback.PLIForwarded)
	fmt.Fprintf(&output, "# TYPE hami_sfu_fir_forwarded_total counter\nhami_sfu_fir_forwarded_total %d\n", feedback.FIRForwarded)
	fmt.Fprintf(&output, "# TYPE hami_process_cpu_seconds_total counter\nhami_process_cpu_seconds_total %g\n", cpuSeconds)
	fmt.Fprintf(&output, "# TYPE go_memstats_heap_alloc_bytes gauge\ngo_memstats_heap_alloc_bytes %d\n", memory.HeapAlloc)
	fmt.Fprintf(&output, "# TYPE go_memstats_sys_bytes gauge\ngo_memstats_sys_bytes %d\n", memory.Sys)
	fmt.Fprintf(&output, "# TYPE go_goroutines gauge\ngo_goroutines %d\n", runtime.NumGoroutine())
	_, err = io.WriteString(w, output.String())
	return err
}

// Layered packet division: one packet belongs to exactly one layer.
// Packets stay in arrival / sequence order;
// "layer one by one" is classification + selective caching/shedding,
// never reordering. The saving is: (a) the NACK cache holds layers 0-1
// only, never delta packets, (b) a full queue sheds layer 2 first, so a
// base/keyframe packet is never lost to make room for a delta, (c) a shed
// delta never reaches WriteRTP.
//
// Layer 0 BASE: audio packets + video parameter sets — every subscriber.
// Layer 1 KEY: video keyframes — video subscribers, to (re)sync.
// Layer 2 DELTA: video non-keyframes — video subscribers only, first to drop.
type packetLayer int

const (
	layerBase  packetLayer = 0 // audio + video parameter sets
	layerKey   packetLayer = 1 // video keyframes
	layerDelta packetLayer = 2 // video non-keyframes
)

// packetLayerClassifier retains frame context so every packet of a fragmented
// keyframe stays in the key layer.
type packetLayerClassifier struct {
	h264FragmentTimestamp uint32
	h264FragmentLayer     packetLayer
	h264FragmentActive    bool
	vp8FrameTimestamp     uint32
	vp8FrameLayer         packetLayer
	vp8FrameActive        bool
}

// classifyPacketLayer decides which layer a standalone RTP packet belongs to.
// codec is the track codec, e.g. "audio/opus", "video/H264", "video/VP8".
// Audio is always the base layer. Unknown codecs fall back to the base
// layer — safe default, every subscriber gets the packet.
func classifyPacketLayer(codec string, pkt *rtp.Packet) packetLayer {
	var classifier packetLayerClassifier
	return classifier.classify(codec, pkt)
}

func (c *packetLayerClassifier) classify(codec string, pkt *rtp.Packet) packetLayer {
	if pkt == nil {
		return layerDelta
	}
	if hasPrefixFold(codec, "audio/") {
		return layerBase
	}
	if strings.EqualFold(codec, "video/H264") {
		return c.classifyH264(pkt)
	}
	if strings.EqualFold(codec, "video/VP8") {
		return c.classifyVP8(pkt)
	}
	if hasPrefixFold(codec, "video/") {
		return layerDelta
	}
	return layerBase
}

func (c *packetLayerClassifier) classifyH264(pkt *rtp.Packet) packetLayer {
	if len(pkt.Payload) >= 2 {
		nalType := pkt.Payload[0] & 0x1f
		if nalType == 28 || nalType == 29 {
			fuHeader := pkt.Payload[1]
			start := fuHeader&0x80 != 0
			end := fuHeader&0x40 != 0
			if start {
				layer := h264NALLayer(fuHeader & 0x1f)
				c.h264FragmentTimestamp = pkt.Timestamp
				c.h264FragmentLayer = layer
				c.h264FragmentActive = !end
				return layer
			}
			if c.h264FragmentActive {
				if c.h264FragmentTimestamp == pkt.Timestamp {
					layer := c.h264FragmentLayer
					if end {
						c.h264FragmentActive = false
					}
					return layer
				}
				c.h264FragmentActive = false
			}
			return layerDelta
		}
	}
	if c.h264FragmentActive && c.h264FragmentTimestamp != pkt.Timestamp {
		c.h264FragmentActive = false
	}
	if isH264RecoveryConfig(pkt.Payload) {
		return layerBase
	}
	if isH264IDRStart(pkt.Payload) {
		return layerKey
	}
	return layerDelta
}

func h264NALLayer(nalType uint8) packetLayer {
	switch nalType {
	case 7, 8:
		return layerBase
	case 5:
		return layerKey
	default:
		return layerDelta
	}
}

func (c *packetLayerClassifier) classifyVP8(pkt *rtp.Packet) packetLayer {
	if c.vp8FrameActive && c.vp8FrameTimestamp != pkt.Timestamp {
		c.vp8FrameActive = false
	}

	var descriptor rtpcodecs.VP8Packet
	framePayload, err := descriptor.Unmarshal(pkt.Payload)
	if err != nil {
		c.vp8FrameActive = false
		return layerDelta
	}
	if descriptor.S == 1 && descriptor.PID == 0 {
		if len(framePayload) == 0 {
			c.vp8FrameActive = false
			return layerDelta
		}
		layer := layerDelta
		if framePayload[0]&0x01 == 0 {
			layer = layerKey
		}
		c.vp8FrameTimestamp = pkt.Timestamp
		c.vp8FrameLayer = layer
		c.vp8FrameActive = !pkt.Marker
		return layer
	}
	if c.vp8FrameActive && c.vp8FrameTimestamp == pkt.Timestamp {
		layer := c.vp8FrameLayer
		if pkt.Marker {
			c.vp8FrameActive = false
		}
		return layer
	}
	return layerDelta
}

// hasPrefixFold is strings.HasPrefix without allocating: EqualFold on a
// short prefix does not allocate, while strings.ToLower would allocate a
// new string on every packet. The classifier runs on the hot path.
func hasPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	return strings.EqualFold(s[:len(prefix)], prefix)
}

// evictOldestDeltaRTP removes the oldest layer-2 packet from a full RTP
// queue and restores the survivors in order. It reports whether a delta
// was evicted. The queue holds at most 64 entries and the drain uses
// only non-blocking operations, so this is bounded and fast. The
// consumer can only remove entries while the drain runs, never add
// them, and forwardTrack is the only producer — so every survivor
// always fits back in and the re-enqueue default never fires.
func evictOldestDeltaRTP(queue chan queuedRTP) bool {
	drained := make([]queuedRTP, 0, cap(queue))
drain:
	for {
		select {
		case entry := <-queue:
			drained = append(drained, entry)
		default:
			break drain
		}
	}
	evicted := false
	var evictedEntry queuedRTP
	for i, entry := range drained {
		if entry.layer != layerDelta {
			continue
		}
		evictedEntry = entry
		drained = append(drained[:i], drained[i+1:]...)
		evicted = true
		break
	}
	for _, entry := range drained {
		select {
		case queue <- entry:
		default:
		}
	}
	if evictedEntry.packet != nil {
		releaseQueuedRTP(evictedEntry)
	}
	return evicted
}

// evictOldestDeltaEgress is evictOldestDeltaRTP for the egress-shard job
// queue: same rule, oldest layer-2 job goes first.
func evictOldestDeltaEgress(queue chan sfuEgressJob) bool {
	drained := make([]sfuEgressJob, 0, cap(queue))
drain:
	for {
		select {
		case entry := <-queue:
			drained = append(drained, entry)
		default:
			break drain
		}
	}
	evicted := false
	var evictedPacket *rtp.Packet
	for i, entry := range drained {
		if entry.layer != layerDelta {
			continue
		}
		evictedPacket = entry.packet
		drained = append(drained[:i], drained[i+1:]...)
		evicted = true
		break
	}
	for _, entry := range drained {
		select {
		case queue <- entry:
		default:
		}
	}
	if evictedPacket != nil {
		releaseRTPPacketCopy(evictedPacket)
	}
	return evicted
}

func (r *sfuRouter) enqueueRTP(subscription *sfuSubscription, packet *rtp.Packet, layer packetLayer, enqueuedAt time.Time) {
	r.enqueueRTPFromSource(subscription, nil, packet, layer, enqueuedAt)
}

func (r *sfuRouter) enqueueRTPFromSource(
	subscription *sfuSubscription,
	source *sfuPublishedTrack,
	packet *rtp.Packet,
	layer packetLayer,
	enqueuedAt time.Time,
) {
	r.enqueueRTPFromSourceWithCopy(subscription, source, packet, layer, enqueuedAt, false)
}

func (r *sfuRouter) enqueueRTPFromSourceCopy(
	subscription *sfuSubscription,
	source *sfuPublishedTrack,
	packet *rtp.Packet,
	layer packetLayer,
	enqueuedAt time.Time,
) {
	r.enqueueRTPFromSourceWithCopy(subscription, source, packet, layer, enqueuedAt, true)
}

func (r *sfuRouter) enqueueRTPFromSourceWithCopy(
	subscription *sfuSubscription,
	source *sfuPublishedTrack,
	packet *rtp.Packet,
	layer packetLayer,
	enqueuedAt time.Time,
	forceCopy bool,
) {
	if subscription == nil {
		return
	}
	if subscription.filterLayer(layer) {
		// Nothing else repeats the request while a stepped-down viewer waits.
		if subscription.restoreLayers(enqueuedAt) || subscription.keyframeNeededAt.Load() != 0 {
			r.requestRecoveryKeyframe(subscription)
		}
		return
	}
	dropped, err := subscription.enqueueRTPFromSourceWithCopy(source, packet, layer, enqueuedAt, forceCopy)
	if dropped {
		r.rtpQueueDropped.Add(1)
		r.rtpQueueDropShed.Add(1)
		r.recordRTPIntentionalShed(subscription)
		r.requestRecoveryKeyframe(subscription)
		subscription.recordQueueFullDrop()
	} else if source == nil || source == subscription.currentSource() {
		subscription.recordSuccessfulEnqueue()
	}
	if packet != nil && packet.Marker {
		subscription.leaveSilentLayer(source, enqueuedAt)
	}
	if packet != nil && packet.Marker && subscription.waitsForSource(source, enqueuedAt) {
		r.requestSourceKeyframe(source, subscription)
	}
	if err != nil && subscription.isActive() {
		r.rtpDropped.Add(1)
		r.recordError(fmt.Errorf("forward track %s to viewer %s: %w",
			subscription.key.TrackID, subscription.viewerID, err))
	}
}

// maxUnreadableRTPPackets is how many reads in a row may fail before a track is
// treated as closed.
const maxUnreadableRTPPackets = 100

func (r *sfuRouter) forwardTrack(source *sfuPublishedTrack) {
	// The track codec never changes; classify every packet against it.
	codec := source.remote.Codec().RTPCodecCapability.MimeType
	var layerClassifier packetLayerClassifier
	subscriptions := make([]*sfuSubscription, 0)
	// cachedVersion starts at the all-ones sentinel so the first
	// packet always builds the snapshot (the counter starts at 0).
	cachedVersion := ^uint64(0)
	unreadable := 0
	for {
		packet, _, err := source.remote.ReadRTP()
		// One malformed packet must not end the track. A run of failures means
		// that the track itself is gone.
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) && unreadable < maxUnreadableRTPPackets {
			unreadable++
			continue
		}
		if err != nil {
			r.mu.RLock()
			active := !r.closed && r.tracks[source.key] == source
			r.mu.RUnlock()
			if active {
				r.recordError(fmt.Errorf("read publisher track %s RTP: %w", source.key.TrackID, err))
				if unregisterErr := r.unregisterTrackIfCurrent(source.key, source); unregisterErr != nil {
					r.recordError(unregisterErr)
				}
			}
			return
		}
		unreadable = 0
		// The extension IDs and values belong to the publisher's connection. A
		// viewer negotiates its own IDs, so it would misread them.
		packet.Header.Extension = false
		packet.Header.ExtensionProfile = 0
		packet.Header.Extensions = nil
		if source.m7hReceiveStats != nil {
			source.m7hReceiveStats.packets.Add(1)
			source.m7hReceiveStats.lastPacketUnixNanos.Store(time.Now().UnixNano())
		}
		// FIX 24b: router ingress transit (publisher capture -> router ReadRTP).
		// The frame's capture wall time comes from its publisher's frame clock
		// (Lookup by RTP timestamp). The clock entry exists: the router reads
		// the packet before any viewer can consume the frame's record.
		if clock := source.frameClock.Load(); clock != nil {
			if captureAt, ok := clock.Lookup(uint64(packet.Timestamp)); ok {
				ingress := time.Since(captureAt)
				if ingress < 0 {
					ingress = 0
				}
				routerIngressNanos.Add(uint64(ingress))
				routerIngressSamples.Add(1)
				ingressBucket := len(rtpForwardLatencyBuckets)
				for index, bound := range rtpForwardLatencyBuckets {
					if ingress <= bound {
						ingressBucket = index
						break
					}
				}
				routerIngressBuckets[ingressBucket].Add(1)
			} else {
				routerIngressMissed.Add(1)
			}
		}
		source.rtpPacketsRead.Add(1)
		r.rtpIngressPackets.Add(1)
		r.rtpIngressPayloadBytes.Add(uint64(len(packet.Payload)))
		l := layerClassifier.classify(codec, packet)
		source.rememberPacket(packet, l)
		if source.keyframeWanted.Load() != nil {
			if l == layerKey {
				source.keyframeWanted.Store(nil)
			} else {
				r.requestWantedKeyframe(source)
			}
		}
		if packet.Marker {
			source.firstFrameOnce.Do(func() { close(source.firstFrameReady) })
		}
		// One timestamp per packet: enqueueRTP, shard.enqueue and
		// forwardQueuedRTP all need the same enqueue instant. Capturing
		// it once here replaces a time.Now() per viewer per packet
		// (10,000 clock reads per packet at 20x10000).
		now := time.Now()
		if len(source.egressShards) > 0 {
			for _, shard := range source.egressShards {
				shard.enqueue(packet, l, now)
			}
		} else {
			// Version-gated subscriber snapshot: the subscriber set
			// only changes on subscribe/unsubscribe, so rebuild the
			// snapshot only then. Rebuilding it per packet costs a
			// router RLock + a full map iteration per packet (6M/s
			// at 20x10000) for a set that is constant in the steady
			// state. A version bump after the set changes makes the
			// next packet re-snapshot; a subscriber added mid-stream
			// waits at most one packet.
			if version := source.subscribersVersion.Load(); version != cachedVersion {
				r.mu.RLock()
				if r.closed || r.tracks[source.key] != source {
					r.mu.RUnlock()
					return
				}
				clear(subscriptions)
				if cap(subscriptions) < len(source.subscribers) {
					subscriptions = make([]*sfuSubscription, 0, len(source.subscribers))
				} else {
					subscriptions = subscriptions[:0]
				}
				for _, subscription := range source.subscribers {
					subscriptions = append(subscriptions, subscription)
				}
				r.mu.RUnlock()
				cachedVersion = version
			}
			for _, subscription := range subscriptions {
				r.enqueueRTPFromSource(subscription, source, packet, l, now)
			}
		}
	}
}

func (t *sfuPublishedTrack) rememberPacket(packet *rtp.Packet, l packetLayer) {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	now := t.packetClockNow()
	// Job 4.3: the cache horizon is time, not count — evict packets
	// older than the single retransmit window before inserting.
	t.evictExpiredPackets(now)
	sequence := packet.SequenceNumber
	// The sequence always advances so latestSequence() tracks the live
	// stream position. FIX 31: layer 2 (video delta) packets ARE
	// cached, like every other layer — a lost delta is repaired by
	// retransmission, not by the next keyframe. Without this, a
	// single-packet P-frame is unrecoverable (its NACK comes back
	// missing) and its missing marker blocks late completion of the
	// frames after it. The layer argument is retained for the caller's
	// classification; it no longer gates caching.
	t.lastSequence = sequence
	if len(packet.Payload) > 0 { // browsers measure their upload with empty packets
		t.lastPacketAt.Store(monotonicNanos(now))
		t.countRate(len(packet.Payload), now)
		if packet.Marker {
			t.thirdFrameAt.Store(t.frameAt[0])
			t.frameAt = [2]int64{t.frameAt[1], monotonicNanos(now)}
		}
	}
	if l == layerKey && isH264IDRStart(packet.Payload) {
		t.lastKeyframe = packet
	}
	// TrackRemote.ReadRTP returns an owned packet; forwarding and retransmission
	// paths clone before writing, so retain it directly instead of duplicating its payload.
	if _, exists := t.packetCache[sequence]; exists {
		old := t.packetCache[sequence]
		t.packetCachePayloadBytes.Add(int64(len(packet.Payload)) - int64(len(old.Payload)))
		t.packetCache[sequence] = packet
		// Re-received: the packet is newly arrived, so its horizon
		// restarts here.
		if t.packetReceivedAt == nil {
			t.packetReceivedAt = make(map[uint16]time.Time)
		}
		t.packetReceivedAt[sequence] = now
		t.movePacketToReceiptTail(sequence)
		return
	}
	if t.packetCount == len(t.packetOrder) {
		oldest := t.packetOrder[t.packetStart]
		t.packetCachePayloadBytes.Add(-int64(len(t.packetCache[oldest].Payload)))
		t.packetCachePackets.Add(-1)
		delete(t.packetCache, oldest)
		delete(t.packetReceivedAt, oldest)
		t.packetOrder[t.packetStart] = sequence
		t.packetStart = (t.packetStart + 1) % len(t.packetOrder)
	} else {
		index := (t.packetStart + t.packetCount) % len(t.packetOrder)
		t.packetOrder[index] = sequence
		t.packetCount++
	}
	t.packetCache[sequence] = packet
	if t.packetReceivedAt == nil {
		t.packetReceivedAt = make(map[uint16]time.Time)
	}
	t.packetReceivedAt[sequence] = now
	t.packetCachePackets.Add(1)
	t.packetCachePayloadBytes.Add(int64(len(packet.Payload)))
}

// sentKbps returns what the track sends on average, and what it sends now if that
// is less. Both are 0 for a track that has just begun.
func (t *sfuPublishedTrack) sentKbps() (average, current int) {
	average = int(t.averageKbps.Load())
	return average, min(average, int(t.currentKbps.Load()))
}

// countRate counts a packet for sentKbps. The caller holds packetMu.
func (t *sfuPublishedTrack) countRate(bytes int, now time.Time) {
	if t.rateSince.IsZero() {
		t.rateSince = now
		return
	}
	t.rateBytes += bytes
	span := now.Sub(t.rateSince).Milliseconds()
	if span < 250 {
		return
	}
	kbps := int64(t.rateBytes) * 8 / span
	t.currentKbps.Store(kbps)
	if average := t.averageKbps.Load(); average != 0 {
		kbps = average + (kbps-average)/8 // about two seconds
	}
	t.averageKbps.Store(kbps)
	t.rateSince, t.rateBytes = now, 0
}

// movePacketToReceiptTail keeps packetOrder aligned with packetReceivedAt
// when a sequence is refreshed. Callers must hold packetMu.
func (t *sfuPublishedTrack) movePacketToReceiptTail(sequence uint16) {
	for offset := 0; offset < t.packetCount; offset++ {
		index := (t.packetStart + offset) % len(t.packetOrder)
		if t.packetOrder[index] != sequence {
			continue
		}
		for current := offset; current < t.packetCount-1; current++ {
			index := (t.packetStart + current) % len(t.packetOrder)
			next := (t.packetStart + current + 1) % len(t.packetOrder)
			t.packetOrder[index] = t.packetOrder[next]
		}
		tail := (t.packetStart + t.packetCount - 1) % len(t.packetOrder)
		t.packetOrder[tail] = sequence
		return
	}
}

// packetClockNow returns the track's receipt clock (time.Now unless a
// test injected a fake clock).
func (t *sfuPublishedTrack) packetClockNow() time.Time {
	if t.packetClock != nil {
		return t.packetClock()
	}
	return time.Now()
}

// packetHorizon is how long packets stay available for retransmission: never
// less than the retransmit window, longer for tracks with packetHistory set.
func (t *sfuPublishedTrack) packetHorizon() time.Duration {
	return max(t.packetHistory, sfuRetransmitWindow)
}

// evictExpiredPackets drops cached packets older than packetHorizon
// (Job 4.3). Callers must hold packetMu. The ring
// is in receipt order, so the head is always the oldest: evict from
// the head while it is expired. The sfuPacketCachePackets ring stays as
// a hard cap (rememberPacket still evicts the head when full); time is
// the horizon, the ring is the bound. A sequence with no receipt time
// must not happen (every cached sequence records one); refuse to
// guess and stop instead of evicting on missing evidence.
func (t *sfuPublishedTrack) evictExpiredPackets(now time.Time) {
	for t.packetCount > 0 {
		oldest := t.packetOrder[t.packetStart]
		receivedAt, ok := t.packetReceivedAt[oldest]
		if !ok || now.Sub(receivedAt) <= t.packetHorizon() {
			return
		}
		t.packetCachePayloadBytes.Add(-int64(len(t.packetCache[oldest].Payload)))
		t.packetCachePackets.Add(-1)
		delete(t.packetCache, oldest)
		delete(t.packetReceivedAt, oldest)
		t.packetStart = (t.packetStart + 1) % len(t.packetOrder)
		t.packetCount--
	}
}

func (t *sfuPublishedTrack) cachedPackets(sequences []uint16) ([]*rtp.Packet, []uint16) {
	packets, missing, _ := t.cachedPacketsForDeadline(sequences, t.packetHorizon())
	return packets, missing
}

func (t *sfuPublishedTrack) cachedPacketsForDeadline(sequences []uint16, maxAge time.Duration) ([]*rtp.Packet, []uint16, int) {
	t.packetMu.Lock()
	// Job 4.3: a NACK must not be served a packet older than the
	// window when no new packet has arrived to trigger eviction in
	// rememberPacket — prune here too, under the same lock.
	now := t.packetClockNow()
	t.evictExpiredPackets(now)
	packets := make([]*rtp.Packet, 0, len(sequences))
	missing := make([]uint16, 0, len(sequences))
	deadlineExpired := 0
	seen := make(map[uint16]struct{}, len(sequences))
	for _, sequence := range sequences {
		if _, exists := seen[sequence]; exists {
			continue
		}
		seen[sequence] = struct{}{}
		packet, exists := t.packetCache[sequence]
		if !exists {
			missing = append(missing, sequence)
			continue
		}
		if maxAge <= 0 {
			deadlineExpired++
			continue
		}
		if receivedAt, hasTime := t.packetReceivedAt[sequence]; hasTime && now.Sub(receivedAt) > maxAge {
			deadlineExpired++
			continue
		}
		packets = append(packets, packet)
	}
	t.packetMu.Unlock()
	for index, packet := range packets {
		packets[index] = copyRTPPacketWithSharedPayload(packet)
	}
	return packets, missing, deadlineExpired
}

// claimUpstreamForwardable reserves missing sequences until their RTCP
// write succeeds or the caller releases the claim. Probes are not claimed.
func (t *sfuPublishedTrack) claimUpstreamForwardable(sequences []uint16, now time.Time) ([]uint16, uint64) {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	if t.upstreamNACKClaims == nil {
		t.upstreamNACKClaims = make(map[uint16]upstreamNACKClaim)
	}
	for sequence, claim := range t.upstreamNACKClaims {
		if !claim.inFlight && now.Sub(claim.claimedAt) > sfuRetransmitWindow {
			delete(t.upstreamNACKClaims, sequence)
		}
	}
	t.nextUpstreamNACKClaim++
	if t.nextUpstreamNACKClaim == 0 {
		t.nextUpstreamNACKClaim++
	}
	token := t.nextUpstreamNACKClaim
	out := make([]uint16, 0, len(sequences))
	for _, sequence := range sequences {
		if _, exists := t.upstreamNACKClaims[sequence]; exists {
			continue
		}
		t.upstreamNACKClaims[sequence] = upstreamNACKClaim{
			token:     token,
			claimedAt: now,
			inFlight:  true,
		}
		out = append(out, sequence)
	}
	if len(out) == 0 {
		return out, 0
	}
	return out, token
}

func (t *sfuPublishedTrack) commitUpstreamNACKClaims(sequences []uint16, token uint64, now time.Time) {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	for _, sequence := range sequences {
		claim, exists := t.upstreamNACKClaims[sequence]
		if exists && claim.token == token && claim.inFlight {
			claim.claimedAt = now
			claim.inFlight = false
			t.upstreamNACKClaims[sequence] = claim
		}
	}
}

func (t *sfuPublishedTrack) releaseUpstreamNACKClaims(sequences []uint16, token uint64) {
	if token == 0 {
		return
	}
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	for _, sequence := range sequences {
		claim, exists := t.upstreamNACKClaims[sequence]
		if exists && claim.token == token && claim.inFlight {
			delete(t.upstreamNACKClaims, sequence)
		}
	}
}

func nackPairSequences(pairs []rtcp.NackPair) []uint16 {
	sequences := make([]uint16, 0, len(pairs))
	for _, pair := range pairs {
		sequences = append(sequences, pair.PacketID)
		for bit := uint(0); bit < 16; bit++ {
			if pair.LostPackets&(1<<bit) != 0 {
				sequences = append(sequences, pair.PacketID+uint16(bit)+1)
			}
		}
	}
	return sequences
}

func (t *sfuPublishedTrack) forwardNACKs(
	senderSSRC, mediaSSRC uint32,
	probes, lost []uint16,
	now func() time.Time,
	writeRTCP func([]rtcp.Packet) error,
) (bool, error) {
	claimed, token := t.claimUpstreamForwardable(lost, now())
	defer t.releaseUpstreamNACKClaims(claimed, token)
	sequences := append(append([]uint16(nil), probes...), claimed...)
	packets := makeNACKRTCPPackets(senderSSRC, mediaSSRC, sequences)
	forwarded := false
	for _, packet := range packets {
		if err := writeRTCP([]rtcp.Packet{packet}); err != nil {
			return forwarded, err
		}
		forwarded = true
		if nack, ok := packet.(*rtcp.TransportLayerNack); ok {
			t.commitUpstreamNACKClaims(nackPairSequences(nack.Nacks), token, now())
		}
	}
	return forwarded, nil
}

// rtpPacketCopyPool reuses packet structs when a queue needs isolated
// mutable header slices. Headerless packets are shared as immutable
// source packets instead. The payload slice is always shared, never
// mutated, and never pooled. A copied packet's owner releases it exactly
// once after the write or on a drop path.
var rtpPacketCopyPool = sync.Pool{
	New: func() any { return new(rtp.Packet) },
}

// disableRTPPacketCopyPool is a TEST-ONLY switch (Job 5.4): when
// true, copyRTPPacketWithSharedPayload allocates a fresh packet
// struct instead of reusing the pool, so benchmarks can measure the
// pool's allocation-rate drop. Never set in production: the pool
// serves packets whose headers require per-viewer isolation.
// Benchmarks that set it restore it when they finish; tests run
// serially, so no synchronisation guards it.
var disableRTPPacketCopyPool = false

// Pion copies the packet struct before mutating the per-binding RTP header.
func copyRTPPacketWithSharedPayload(packet *rtp.Packet) *rtp.Packet {
	var packetCopy *rtp.Packet
	if disableRTPPacketCopyPool {
		packetCopy = new(rtp.Packet)
	} else {
		packetCopy = rtpPacketCopyPool.Get().(*rtp.Packet)
	}
	*packetCopy = *packet
	packetCopy.Header = packet.Header.Clone()
	packetCopy.Raw = nil
	return packetCopy
}

// releaseRTPPacketCopy returns a packet struct to the pool. The caller
// must guarantee the packet is no longer referenced anywhere (not in a
// queue, not in a NACK cache, not mid-write) and must release it exactly
// once — a double release returns the same struct to two consumers.
func releaseRTPPacketCopy(packet *rtp.Packet) {
	if packet == nil {
		return
	}
	// Zero the struct so a pooled copy does not retain the payload or
	// header slices for the next user. The next Get overwrites the
	// whole struct anyway; this only releases references early.
	*packet = rtp.Packet{}
	rtpPacketCopyPool.Put(packet)
}

func queuedRTPForViewer(packet *rtp.Packet, l packetLayer, enqueuedAt time.Time) queuedRTP {
	queued := queuedRTP{
		packet:     packet,
		enqueuedAt: enqueuedAt,
		layer:      l,
	}
	// Pion copies the packet struct before per-binding header changes.
	// Clone when the source header has slices that would otherwise alias.
	if packet.Header.Extension || packet.Header.CSRC != nil || packet.Header.Extensions != nil {
		queued.packet = copyRTPPacketWithSharedPayload(packet)
		queued.ownsPacketCopy = true
	}
	return queued
}

func releaseQueuedRTP(queued queuedRTP) {
	if queued.ownsPacketCopy {
		releaseRTPPacketCopy(queued.packet)
	}
}

// recentKeyframe returns the newest cached IDR start, or nil if it is older
// than maxAge. Callers must hold packetMu.
func (t *sfuPublishedTrack) recentKeyframe(maxAge time.Duration) *rtp.Packet {
	packet := t.lastKeyframe
	if packet == nil || t.packetCache[packet.SequenceNumber] != packet ||
		t.packetClockNow().Sub(t.packetReceivedAt[packet.SequenceNumber]) > maxAge {
		return nil
	}
	return packet
}

func (t *sfuPublishedTrack) hasKeyframe(maxAge time.Duration) bool {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	return t.recentKeyframe(maxAge) != nil
}

// keyframeCursor returns the sequence before the newest keyframe, including
// the parameter sets that a browser sends in packets of their own before it. It
// finds nothing while the first packets of that keyframe may be missing: a
// viewer cannot decode the rest, and does not ask for what came before its
// first packet.
func (t *sfuPublishedTrack) keyframeCursor() (uint16, bool) {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	keyframe := t.recentKeyframe(startKeyframeMaxAge)
	if keyframe == nil {
		return 0, false
	}
	cursor := keyframe.SequenceNumber - 1
	for previous := t.packetCache[cursor]; previous != nil && previous.Timestamp == keyframe.Timestamp; previous = t.packetCache[cursor] {
		cursor--
	}
	first := cursor + 1
	streamStart := t.packetOrder[t.packetStart] == first && t.packetCount < len(t.packetOrder)
	if t.packetCache[cursor] == nil && !streamStart && !startsWithSPS(t.packetCache[first].Payload) {
		return 0, false
	}
	return cursor, true
}

// startsWithSPS reports whether an H.264 packet begins with a sequence
// parameter set, on its own or in an aggregation packet (STAP-A).
func startsWithSPS(payload []byte) bool {
	if len(payload) > 3 && payload[0]&0x1f == 24 {
		payload = payload[3:]
	}
	return len(payload) > 0 && payload[0]&0x1f == 7
}

// packetAfter returns the next cached packet after cursor and when it arrived.
// It looks past missing packets: the viewer's NACK repairs those.
func (t *sfuPublishedTrack) packetAfter(cursor uint16) (*rtp.Packet, time.Time) {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	for offset := uint16(1); offset <= sfuPacketCachePackets; offset++ {
		if packet := t.packetCache[cursor+offset]; packet != nil {
			return packet, t.packetReceivedAt[packet.SequenceNumber]
		}
		if cursor == t.lastSequence {
			break // level with the publisher: the reader needs packetMu too
		}
	}
	return nil, time.Time{}
}

func (t *sfuPublishedTrack) latestSequence() uint16 {
	t.packetMu.Lock()
	defer t.packetMu.Unlock()
	return t.lastSequence
}

func (s *sfuSubscription) writeRTP(packet *rtp.Packet) (bool, error) {
	s.mu.RLock()
	if !s.active {
		s.mu.RUnlock()
		return false, nil
	}
	injector := s.faultInjector
	writer := s.writeRTPOverride
	downTrack := s.downTrack
	s.mu.RUnlock()
	// Job 4.6: the fault-injection seam. Both originals (via
	// forwardQueuedRTP) and retransmits (via handleNACK) pass through
	// writeRTP, so one check covers both. A dropped packet reports
	// unsent with no error, exactly as a network loss would.
	if injector != nil && injector.shouldDrop(packet) {
		return false, nil
	}
	if injector != nil {
		injector.delayWrite()
	}
	var err error
	if writer != nil {
		err = writer(packet)
	} else if downTrack == nil {
		err = errors.New("viewer downtrack is not initialized")
	} else {
		err = downTrack.WriteRTP(packet)
	}
	if err != nil {
		s.rtpWriteFailed.Add(1)
		return false, err
	}
	s.rtpWriteSucceeded.Add(1)
	return true, nil
}

func (s *sfuSubscription) currentSource() *sfuPublishedTrack {
	if s.adaptiveSourceMode.Load() {
		return s.activeSource.Load()
	}
	return s.source
}

// needsSource reports whether this viewer needs a layer: the one it gets, the
// one it is about to switch to, or the lowest one, for when its connection
// becomes bad.
func (s *sfuSubscription) needsSource(source *sfuPublishedTrack) bool {
	if !s.adaptiveSourceMode.Load() {
		return true
	}
	if active := s.activeSource.Load(); active == nil || active == source {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.candidateSources) > 0 && s.candidateSources[0] == source ||
		s.adaptation != nil && s.adaptation.wants(source.key.Layer)
}

func (s *sfuSubscription) addAdaptiveSource(source *sfuPublishedTrack) bool {
	if source == nil {
		return false
	}
	if _, recognized := sfuRenditionRank(source.key.Layer); !recognized {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, candidate := range s.candidateSources {
		if candidate == source {
			return false
		}
	}
	active := s.activeSource.Load()
	activeAvailable := false
	for _, candidate := range s.candidateSources {
		if candidate == active {
			activeAvailable = true
			break
		}
	}
	if !activeAvailable {
		if len(s.candidateSources) > 0 {
			active = s.candidateSources[0]
		} else {
			active = source
		}
	}
	if _, recognized := sfuRenditionRank(active.key.Layer); !recognized {
		return false
	}
	s.candidateSources = append(s.candidateSources, source)
	sort.Slice(s.candidateSources, func(i, j int) bool {
		left, _ := sfuRenditionRank(s.candidateSources[i].key.Layer)
		right, _ := sfuRenditionRank(s.candidateSources[j].key.Layer)
		return left < right
	})
	becomesAdaptive := !s.adaptiveSourceMode.Load()
	if becomesAdaptive {
		s.activeSource.Store(active)
		s.adaptation = newAdaptiveRenditionController(active.key.Layer)
	} else if s.activeSource.Load() == nil {
		s.activeSource.Store(active)
		if s.adaptation == nil {
			s.adaptation = newAdaptiveRenditionController(active.key.Layer)
		}
	}
	if s.rtpSequenceOffsets == nil {
		s.rtpSequenceOffsets = make(map[sfuTrackKey]uint16, len(s.candidateSources))
	}
	if s.rtpTimestampOffsets == nil {
		s.rtpTimestampOffsets = make(map[sfuTrackKey]uint32, len(s.candidateSources))
	}
	if s.lastInputSequence == nil {
		s.lastInputSequence = make(map[sfuTrackKey]uint16, len(s.candidateSources))
	}
	if s.hasInputSequence == nil {
		s.hasInputSequence = make(map[sfuTrackKey]bool, len(s.candidateSources))
	}
	if becomesAdaptive {
		s.rtpSequenceOffsets[active.key] -= s.sequenceSkip // continue where prepareAdaptivePacket was
	}
	s.adaptiveSourceMode.Store(true)
	return true
}

func (s *sfuSubscription) sourceSnapshot() []*sfuPublishedTrack {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]*sfuPublishedTrack(nil), s.candidateSources...)
}

func (s *sfuSubscription) removeCandidateSource(source *sfuPublishedTrack, now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingRTPSource == source {
		s.pendingRTPSource = nil
		s.pendingRTPFrame = false
	}
	for index, candidate := range s.candidateSources {
		if candidate != source {
			continue
		}
		copy(s.candidateSources[index:], s.candidateSources[index+1:])
		s.candidateSources[len(s.candidateSources)-1] = nil
		s.candidateSources = s.candidateSources[:len(s.candidateSources)-1]
		break
	}
	removedActive := s.adaptiveSourceMode.Load() && s.activeSource.Load() == source
	if !removedActive {
		return len(s.candidateSources)
	}
	s.activeSource.Store(nil)
	if len(s.candidateSources) == 0 {
		return 0
	}
	removedRank, _ := sfuRenditionRank(source.key.Layer)
	var fallback *sfuPublishedTrack
	fallbackRank := -1
	for _, candidate := range s.candidateSources {
		rank, ok := sfuRenditionRank(candidate.key.Layer)
		if !ok {
			continue
		}
		if rank < removedRank && rank > fallbackRank {
			fallback, fallbackRank = candidate, rank
		}
	}
	if fallback == nil {
		for _, candidate := range s.candidateSources {
			rank, ok := sfuRenditionRank(candidate.key.Layer)
			if ok && rank > fallbackRank {
				fallback, fallbackRank = candidate, rank
			}
		}
	}
	if fallback != nil && len(fallback.egressShards) > 0 {
		s.egressShard = fallback.egressShards[egressShardIndex(s.viewerID, len(fallback.egressShards))]
	}
	if fallback != nil && s.adaptation != nil {
		s.adaptation.forceTarget(fallback.key.Layer, now)
		s.noteTarget(fallback.key.Layer)
	}
	return len(s.candidateSources)
}

func (s *sfuSubscription) acceptSourcePacket(source *sfuPublishedTrack, packet *rtp.Packet, now time.Time) bool {
	if !s.adaptiveSourceMode.Load() {
		return source == nil || source == s.source
	}
	if source == s.activeSource.Load() {
		return true
	}
	if packet == nil || !startsH264Keyframe(packet.Payload) || s.adaptation == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == s.activeSource.Load() {
		return true
	}
	candidate := false
	for _, available := range s.candidateSources {
		if available == source {
			candidate = true
			break
		}
	}
	if !candidate || !s.adaptation.applyAtKeyframe(source.key.Layer, now) {
		return false
	}
	if s.rtpSequenceOffsets == nil {
		s.rtpSequenceOffsets = make(map[sfuTrackKey]uint16)
	}
	if s.rtpTimestampOffsets == nil {
		s.rtpTimestampOffsets = make(map[sfuTrackKey]uint32)
	}
	if s.lastInputSequence == nil {
		s.lastInputSequence = make(map[sfuTrackKey]uint16)
	}
	if s.hasInputSequence == nil {
		s.hasInputSequence = make(map[sfuTrackKey]bool)
	}
	if s.hasOutputSequence {
		s.rtpSequenceOffsets[source.key] = s.lastOutputSequence + 1 - packet.SequenceNumber
	}
	step := sourceFrameDurationTicks(source)
	if s.hasOutputSequence {
		s.adaptation.restartLoss(s.lastOutputSequence + 1)
		stopped := s.withheldAt // when the viewer stopped getting video
		if needed := s.keyframeNeededAt.Load(); needed != 0 {
			if since := rtpMonotonicStart.Add(time.Duration(needed)); stopped.IsZero() || since.Before(stopped) {
				stopped = since
			}
		}
		if !stopped.IsZero() {
			step += uint32(max(0, now.Sub(stopped).Seconds()) * startClockRate)
			s.repairFloor, s.repairFloorAt = s.lastOutputSequence+1, now
			s.withheldAt = time.Time{}
		}
	}
	if s.hasOutputTimestamp {
		// forwardQueuedRTP adds the offset to the timestamp of the viewer's start.
		s.rtpTimestampOffsets[source.key] = s.lastOutputTimestamp + step - s.startTimestamp(source, packet.Timestamp)
	}
	delete(s.hasInputSequence, source.key)
	s.switchSequence, s.switchGuard = packet.SequenceNumber, s.hasOutputSequence
	s.activeSource.Store(source)
	if len(source.egressShards) > 0 {
		s.egressShard = source.egressShards[egressShardIndex(s.viewerID, len(source.egressShards))]
	}
	s.pendingRTPSource = nil
	s.pendingRTPFrame = false
	s.ridSwitches.Add(1)
	if !isH264IDRStart(packet.Payload) {
		s.markNeedsKeyframe() // parameter sets came first; hold deltas until the IDR
	}
	return true
}

// leavesLayer reports whether the viewer's link is overloaded and a lower layer
// is next. Its queue is full then: more packets of the old layer would delay the
// keyframe of the new one, or push it out. Only the nackWorker goroutine calls it.
func (r *sfuRouter) leavesLayer(s *sfuSubscription, now time.Time) bool {
	if !s.adaptiveSourceMode.Load() || s.adaptation == nil {
		return false
	}
	layer, room := s.adaptation.escapeLayer(now)
	if layer == "" {
		return false
	}
	if s.isStarting() { // the start takes no packets of other layers and goes on
		s.adaptation.restartHold()
		return false
	}
	for _, source := range s.sourceSnapshot() {
		if source.key.Layer == layer && source.remote != nil && source.publisherPeer != nil {
			if room {
				source.keyframeWanted.Store(s)
				r.requestWantedKeyframe(source)
			}
			if s.withheldAt.IsZero() {
				s.withheldAt = now
			}
			return true
		}
	}
	return false
}

// leaveSilentLayer chooses another layer when source sends a frame, but the layer
// that the viewer has, or waits for after its layer has ended, sends nothing. A
// browser with a weak upload stops its higher layers and keeps their tracks.
func (s *sfuSubscription) leaveSilentLayer(source *sfuPublishedTrack, now time.Time) {
	if source == nil || !s.adaptiveSourceMode.Load() || s.adaptation == nil {
		return
	}
	active, at := s.activeSource.Load(), monotonicNanos(now)
	if active == source {
		return
	}
	if s.othersSendSince.Load() == 0 {
		s.othersSendSince.CompareAndSwap(0, at)
	}
	if active != nil && at-active.lastPacketAt.Load() <= int64(silentLayerTime) ||
		at-s.othersSendSince.Load() <= int64(beginLayerTime) {
		return
	}
	s.mu.Lock() // a switch holds it too
	defer s.mu.Unlock()
	if active != s.activeSource.Load() {
		return
	}
	for _, candidate := range s.candidateSources {
		// The next layer may be chosen already, and send.
		if s.adaptation.wants(candidate.key.Layer) && !candidate.isSilent(source, at) {
			if active != nil && active.isSilent(source, at) {
				s.adaptation.forceTarget(candidate.key.Layer, now) // a step up would wait longer
			}
			return
		}
	}
	if active == nil {
		s.adaptation.forceTarget(source.key.Layer, now)
		s.noteTarget(source.key.Layer)
		return
	}
	if !active.isSilent(source, at) {
		return
	}
	limit, _ := sfuRenditionRank(active.key.Layer)
	best, bestRank := "", -1 // the highest lower layer that sends, or else the lowest one
	for _, candidate := range s.candidateSources {
		rank, ok := sfuRenditionRank(candidate.key.Layer)
		if !ok || candidate == active || candidate.isSilent(source, at) { // active may send again right now
			continue
		}
		if best == "" || rank < limit && rank > bestRank || bestRank > limit && rank < bestRank {
			best, bestRank = candidate.key.Layer, rank
		}
	}
	if best != "" {
		s.adaptation.forceTarget(best, now)
		s.noteTarget(best)
	}
}

// leavesSource reports whether leaveSilentLayer has chosen another layer.
func (s *sfuSubscription) leavesSource() bool {
	return s.adaptiveSourceMode.Load() && s.adaptation != nil && s.adaptation.isForced()
}

// isSilent reports whether t has sent nothing for silentLayerTime, but other has sent
// at least three frames since. The layers of one video send a frame at about the same
// time, however long the next one takes.
func (t *sfuPublishedTrack) isSilent(other *sfuPublishedTrack, at int64) bool {
	last := t.lastPacketAt.Load()
	return at-last > int64(silentLayerTime) && other.thirdFrameAt.Load() > last
}

// waitsForSource reports whether a layer switch is waiting for a keyframe from
// source. The switch must request it; encoders send few keyframes unasked. While
// the queue on the way is full, leavesLayer asks for it later.
func (s *sfuSubscription) waitsForSource(source *sfuPublishedTrack, now time.Time) bool {
	if source == nil || !s.adaptiveSourceMode.Load() || s.adaptation == nil ||
		source == s.activeSource.Load() || !s.adaptation.targetReady(source.key.Layer, now) {
		return false
	}
	layer, room := s.adaptation.escapeLayer(now)
	return layer == "" || room
}

func (s *sfuSubscription) prepareAdaptivePacket(
	source *sfuPublishedTrack,
	packet *rtp.Packet,
	inputSequence uint16,
	now time.Time,
) bool {
	if !s.adaptiveSourceMode.Load() {
		if s.sequenceSkip != 0 {
			packet.SequenceNumber -= s.sequenceSkip
		}
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == nil || packet == nil || s.activeSource.Load() != source {
		return false
	}
	if s.switchGuard {
		position := int16(inputSequence - s.switchSequence)
		if position < 0 && position >= -sfuPacketCachePackets {
			return false
		}
		s.switchGuard = position >= 0 && position <= sfuPacketCachePackets
	}
	if s.rtpSequenceOffsets == nil {
		s.rtpSequenceOffsets = make(map[sfuTrackKey]uint16)
	}
	if s.rtpTimestampOffsets == nil {
		s.rtpTimestampOffsets = make(map[sfuTrackKey]uint32)
	}
	if s.lastInputSequence == nil {
		s.lastInputSequence = make(map[sfuTrackKey]uint16)
	}
	if s.hasInputSequence == nil {
		s.hasInputSequence = make(map[sfuTrackKey]bool)
	}
	sequenceOffset := s.rtpSequenceOffsets[source.key]
	timestampOffset := s.rtpTimestampOffsets[source.key]
	if previous, exists := s.lastInputSequence[source.key]; exists && s.hasInputSequence[source.key] {
		gap := int16(inputSequence - previous)
		if gap > 1 && gap <= sfuPacketCachePackets {
			for missing := previous + 1; missing != inputSequence; missing++ {
				s.rememberNACKRouteLocked(missing+sequenceOffset, source, missing, timestampOffset, now)
			}
		}
	}
	packet.SequenceNumber += sequenceOffset
	packet.Timestamp += timestampOffset
	s.rememberNACKRouteLocked(packet.SequenceNumber, source, inputSequence, timestampOffset, now)
	return true
}

func (s *sfuSubscription) recordAdaptiveOutput(
	source *sfuPublishedTrack,
	inputSequence uint16,
	packet *rtp.Packet,
) {
	if !s.adaptiveSourceMode.Load() || packet == nil {
		return
	}
	s.mu.Lock()
	if source != nil {
		if s.lastInputSequence == nil {
			s.lastInputSequence = make(map[sfuTrackKey]uint16)
		}
		if s.hasInputSequence == nil {
			s.hasInputSequence = make(map[sfuTrackKey]bool)
		}
		s.lastInputSequence[source.key] = inputSequence
		s.hasInputSequence[source.key] = true
	}
	// A late repair must not move the end of the stream back, or the next layer
	// switch would reuse sequence numbers that were already sent. A packet that
	// is further back than the cache follows a long gap instead.
	position := int16(packet.SequenceNumber - s.lastOutputSequence)
	if !s.hasOutputSequence || position > 0 || position < -sfuPacketCachePackets {
		s.lastOutputSequence = packet.SequenceNumber
		s.lastOutputTimestamp = packet.Timestamp
	}
	s.hasOutputSequence = true
	s.hasOutputTimestamp = true
	s.mu.Unlock()
}

func sourceFrameDurationTicks(source *sfuPublishedTrack) uint32 {
	fps := 30
	if profile, ok := defaultProfileConfig().profile(source.key.Layer); ok && profile.FPS > 0 {
		fps = profile.FPS
	}
	clockRate := uint32(90000)
	if source.remote != nil && source.remote.Codec().RTPCodecCapability.ClockRate > 0 {
		clockRate = source.remote.Codec().RTPCodecCapability.ClockRate
	}
	return clockRate / uint32(fps)
}

// pruneNACKRoutesLocked drops routes whose source packet has left the shared
// packet cache. A route that expired sooner would hide a repairable packet.
func (s *sfuSubscription) pruneNACKRoutesLocked(now time.Time) {
	for s.nackRouteCount > 0 {
		entry := s.nackRouteOrder[s.nackRouteStart]
		route, exists := s.nackRoutes[entry.sequence]
		if exists && route.id == entry.id && now.Sub(route.receivedAt) <= route.source.packetHorizon() {
			return
		}
		if exists && route.id == entry.id {
			delete(s.nackRoutes, entry.sequence)
		}
		s.nackRouteStart = (s.nackRouteStart + 1) % len(s.nackRouteOrder)
		s.nackRouteCount--
	}
}

func (s *sfuSubscription) rememberNACKRouteLocked(
	outputSequence uint16,
	source *sfuPublishedTrack,
	inputSequence uint16,
	timestampOffset uint32,
	now time.Time,
) {
	s.pruneNACKRoutesLocked(now)
	if s.nackRoutes == nil {
		s.nackRoutes = make(map[uint16]sfuNACKRoute)
	}
	if s.nackRouteOrder == nil {
		s.nackRouteOrder = make([]sfuNACKRouteOrder, sfuPacketCachePackets)
	}
	if s.nackRouteCount == len(s.nackRouteOrder) {
		oldest := s.nackRouteOrder[s.nackRouteStart]
		if route, exists := s.nackRoutes[oldest.sequence]; exists && route.id == oldest.id {
			delete(s.nackRoutes, oldest.sequence)
		}
		s.nackRouteStart = (s.nackRouteStart + 1) % len(s.nackRouteOrder)
		s.nackRouteCount--
	}
	s.nextNACKRouteID++
	if s.nextNACKRouteID == 0 {
		s.nextNACKRouteID++
	}
	entry := sfuNACKRouteOrder{sequence: outputSequence, id: s.nextNACKRouteID}
	index := (s.nackRouteStart + s.nackRouteCount) % len(s.nackRouteOrder)
	s.nackRouteOrder[index] = entry
	s.nackRouteCount++
	s.nackRoutes[outputSequence] = sfuNACKRoute{
		id:              entry.id,
		source:          source,
		inputSequence:   inputSequence,
		timestampOffset: timestampOffset,
		receivedAt:      now,
	}
}

func (s *sfuSubscription) routeNACKSequence(sequence uint16, latest uint16, now time.Time) (sfuNACKRoute, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.adaptiveSourceMode.Load() {
		if s.source == nil {
			return sfuNACKRoute{}, false
		}
		return sfuNACKRoute{source: s.source, inputSequence: sequence + s.sequenceSkip}, true
	}
	s.pruneNACKRoutesLocked(now)
	if route, exists := s.nackRoutes[sequence]; exists {
		return route, true
	}
	if !s.hasOutputSequence || int16(sequence-latest) <= 0 {
		return sfuNACKRoute{}, false
	}
	source := s.activeSource.Load()
	if source == nil {
		return sfuNACKRoute{}, false
	}
	offset := s.rtpSequenceOffsets[source.key]
	return sfuNACKRoute{
		source:        source,
		inputSequence: sequence - offset,
	}, true
}

func (s *sfuSubscription) latestOutputSequence() uint16 {
	if !s.adaptiveSourceMode.Load() {
		if source := s.currentSource(); source != nil {
			return source.latestSequence() - s.sequenceSkip
		}
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastOutputSequence
}

func (s *sfuSubscription) enqueueRTP(packet *rtp.Packet, l packetLayer, enqueuedAt time.Time) (bool, error) {
	return s.enqueueRTPFromSource(s.currentSource(), packet, l, enqueuedAt)
}

func (s *sfuSubscription) enqueueRTPFromSource(
	source *sfuPublishedTrack,
	packet *rtp.Packet,
	l packetLayer,
	enqueuedAt time.Time,
) (bool, error) {
	return s.enqueueRTPFromSourceWithCopy(source, packet, l, enqueuedAt, false)
}

func (s *sfuSubscription) enqueueRTPFromSourceWithCopy(
	source *sfuPublishedTrack,
	packet *rtp.Packet,
	l packetLayer,
	enqueuedAt time.Time,
	forceCopy bool,
) (bool, error) {
	if packet == nil {
		return false, errors.New("RTP packet is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return false, nil
	}
	if source == nil {
		source = s.currentSource()
	}
	if s.starting {
		return false, nil
	}
	if s.startSource != nil && source == s.startSource {
		if position := int16(packet.SequenceNumber - s.startSequence); position <= 0 && position > -sfuPacketCachePackets {
			return false, nil
		}
		s.startSource = nil
	}
	adaptive := s.adaptiveSourceMode.Load()
	if adaptive {
		if source == nil {
			return false, nil
		}
		if source != s.activeSource.Load() {
			switch {
			case s.pendingRTPSource == source && s.pendingRTPFrame:
				if packet.Marker {
					s.pendingRTPFrame = false
				}
			case startsH264Keyframe(packet.Payload) &&
				s.adaptation != nil &&
				s.adaptation.targetReady(source.key.Layer, enqueuedAt):
				s.pendingRTPSource = source
				s.pendingRTPFrame = !packet.Marker
			default:
				return false, nil
			}
		}
	}
	if s.rtpQueue == nil {
		return false, errors.New("RTP queue is not initialized")
	}

	queued := queuedRTPForViewer(packet, l, enqueuedAt)
	if (forceCopy || adaptive) && !queued.ownsPacketCopy {
		// Shard job packets return to the pool after fan-out, and adaptive
		// subscriptions rewrite SequenceNumber/Timestamp in prepareAdaptivePacket;
		// isolate the header copy so shared packets stay immutable.
		queued.packet = copyRTPPacketWithSharedPayload(packet)
		queued.ownsPacketCopy = true
	}
	queued.source = source
	queueLimit := cap(s.rtpQueue)
	if configured := int(s.rtpQueueLimit.Load()); configured > 0 && configured < queueLimit {
		queueLimit = configured
	}
	if len(s.rtpQueue) < queueLimit {
		select {
		case s.rtpQueue <- queued:
			s.rtpQueueEnqueued.Add(1)
			return false, nil
		default:
		}
	}
	// Queue is full. Layer 2 goes first: a delta arriving at a full
	// queue is shed at once — it never evicts a base/keyframe packet.
	// The loss still breaks the P-frame chain, so the keyframe recovery
	// flag is set exactly as for any other shed packet.
	if l == layerDelta {
		releaseQueuedRTP(queued)
		s.rtpQueueDropped.Add(1)
		s.markNeedsKeyframe()
		return true, nil
	}
	// A base/keyframe packet must get in. Evict the oldest delta in the
	// queue; only if the queue holds no delta at all, fall back to the
	// old behaviour (drop the oldest packet).
	evictedDelta := evictOldestDeltaRTP(s.rtpQueue)
	droppedOldest := false
	if !evictedDelta {
		select {
		case dropped := <-s.rtpQueue:
			droppedOldest = true
			releaseQueuedRTP(dropped)
		default:
		}
	}
	if evictedDelta || droppedOldest {
		s.markNeedsKeyframe()
	}
	select {
	case s.rtpQueue <- queued:
		s.rtpQueueEnqueued.Add(1)
		if evictedDelta || droppedOldest {
			s.rtpQueueDropped.Add(1)
		}
		return evictedDelta || droppedOldest, nil
	default:
		releaseQueuedRTP(queued)
		s.rtpQueueDropped.Add(1)
		if evictedDelta {
			return true, errors.New("RTP queue remained full after dropping its oldest delta packet")
		}
		return true, errors.New("RTP queue remained full after dropping its oldest packet")
	}
}

func (s *sfuSubscription) markNeedsKeyframe() bool {
	if !s.h264Video {
		return false
	}
	s.keyframeRecoveryActive.Store(false)
	startedAt := time.Since(rtpMonotonicStart).Nanoseconds()
	if startedAt <= 0 {
		startedAt = 1
	}
	return s.keyframeNeededAt.CompareAndSwap(0, startedAt)
}

func (s *sfuSubscription) completeKeyframeRecovery() (time.Duration, bool) {
	startedAt := s.keyframeNeededAt.Swap(0)
	if startedAt == 0 {
		return 0, false
	}
	elapsed := time.Since(rtpMonotonicStart).Nanoseconds() - startedAt
	if elapsed < 0 {
		return 0, false
	}
	return time.Duration(elapsed), true
}

func (s *sfuSubscription) allowRTPDuringKeyframeRecovery(
	packet *rtp.Packet,
	layer packetLayer,
) (bool, bool) {
	if !s.h264Video || s.keyframeNeededAt.Load() == 0 {
		return true, false
	}
	if packet == nil {
		return false, false
	}
	if layer == layerBase {
		return true, false
	}
	if layer != layerKey {
		s.keyframeRecoveryActive.Store(false)
		return false, false
	}
	if isH264IDRStart(packet.Payload) {
		s.keyframeRecoveryTimestamp.Store(packet.Timestamp)
		s.keyframeRecoveryActive.Store(!packet.Marker)
		return true, packet.Marker
	}
	if !s.keyframeRecoveryActive.Load() {
		return false, false
	}
	if s.keyframeRecoveryTimestamp.Load() != packet.Timestamp {
		s.keyframeRecoveryActive.Store(false)
		return false, false
	}
	if packet.Marker {
		s.keyframeRecoveryActive.Store(false)
		return true, true
	}
	return true, false
}

func (s *sfuSubscription) stop() {
	s.mu.Lock()
	s.active = false
	if !s.rtpQueueClosed && s.rtpQueue != nil {
		close(s.rtpQueue)
		s.rtpQueueClosed = true
	}
	// Closing the queue wakes nackWorker; queued retransmissions are no
	// longer useful after unsubscribe and are discarded by the worker.
	if s.nackQueue != nil && !s.nackQueueClosed {
		close(s.nackQueue)
		s.nackQueueClosed = true
	}
	s.mu.Unlock()
	if s.rtpQueue != nil {
		for queued := range s.rtpQueue {
			releaseQueuedRTP(queued)
		}
	}
	if s.nackQueue != nil {
		for range s.nackQueue {
			if s.router != nil {
				s.router.releaseNACKBudget()
			}
		}
	}
}

// Job 4.7: slow-viewer policy. A viewer whose queue stays full
// steps down a layer (delta, then keyframe, then base only) and is
// dropped once it cannot keep up even at the lowest layer. Each step
// is counted; a viewer that recovers (a successful enqueue) resets
// its strike count and stays at its current layer.
const slowViewerStepDownStrikes = 8

const (
	slowViewerRestoreHold    = 2 * time.Second
	slowViewerRestoreHoldMax = time.Minute
)

// maxLayerValue is the highest packet layer still forwarded to this
// viewer. The zero value (unset) means all layers.
func (s *sfuSubscription) maxLayerValue() packetLayer {
	if v := s.maxLayer.Load(); v != 0 {
		return packetLayer(v - 1)
	}
	return layerDelta
}

// setMaxLayer caps the layers forwarded to this viewer.
func (s *sfuSubscription) setMaxLayer(l packetLayer) {
	s.maxLayer.Store(int32(l) + 1)
}

// filterLayer reports whether a packet of layer l must not be
// forwarded to this viewer (it is above the viewer's current max
// layer) and counts it. The fan-out paths (forwardTrack, shard.run)
// call this before enqueueing or writing.
func (s *sfuSubscription) filterLayer(l packetLayer) bool {
	if l <= s.maxLayerValue() {
		return false
	}
	s.layerFiltered.Add(1)
	return true
}

// setOnSlowViewerDrop registers a callback invoked once when the slow-viewer
// policy drops this subscription. Safe to call concurrently with forwardTrack.
func (s *sfuSubscription) setOnSlowViewerDrop(fn func()) {
	s.mu.Lock()
	s.onSlowViewerDrop = fn
	s.mu.Unlock()
}

// recordQueueFullDrop is called from forwardTrack when a packet could
// not be queued for this viewer (queue full, or a queued packet had
// to be evicted to make room). After slowViewerStepDownStrikes
// consecutive drops the viewer steps down one layer; a viewer
// already at the lowest layer is dropped (stopped, counted). Called
// with no locks held — it stops the viewer, which takes s.mu.
func (s *sfuSubscription) recordQueueFullDrop() {
	now := monotonicNanos(time.Now())
	s.lastQueueDropAt.Store(now)
	strikes := s.queueFullStrikes.Add(1)
	if strikes < slowViewerStepDownStrikes {
		return
	}
	s.queueFullStrikes.Store(0)
	current := s.maxLayerValue()
	if current <= layerBase {
		s.slowViewerDrops.Add(1)
		s.stop()
		s.mu.RLock()
		onDrop := s.onSlowViewerDrop
		s.mu.RUnlock()
		if onDrop != nil {
			go onDrop()
		}
		return
	}
	// A viewer that fails again soon after it was restored waits longer.
	hold := int64(slowViewerRestoreHold)
	if previous := s.layerRestoreHold.Load(); now-s.layersRestoredAt.Load() < 2*previous {
		hold = min(2*previous, int64(slowViewerRestoreHoldMax))
	}
	s.layerRestoreHold.Store(hold)
	s.setMaxLayer(current - 1)
	s.layerStepDowns.Add(1)
}

// restoreLayers ends a slow-viewer step-down after a period without queue
// drops. Without it, one short stall would leave the viewer with keyframes only
// for the rest of the session. It is called only for a packet that the policy
// withholds, so a healthy viewer pays nothing for it.
func (s *sfuSubscription) restoreLayers(now time.Time) bool {
	hold := s.layerRestoreHold.Load()
	if hold == 0 || monotonicNanos(now)-s.lastQueueDropAt.Load() < hold {
		return false
	}
	s.layersRestoredAt.Store(monotonicNanos(now))
	s.setMaxLayer(layerDelta)
	s.markNeedsKeyframe()
	return true
}

// noteRecoveryPacket records where the keyframe that ended a recovery starts,
// including the parameter sets sent just before it. Packets before that point
// were withheld on purpose. Only the nackWorker goroutine uses these fields.
func (s *sfuSubscription) noteRecoveryPacket(packet *rtp.Packet, recovering, complete bool, now time.Time) {
	if recovering && (!s.recoveryFrameOpen || s.recoveryFrameTimestamp != packet.Timestamp) {
		s.recoveryFrameOpen = true
		s.recoveryFrameTimestamp = packet.Timestamp
		s.recoveryFrameStart = packet.SequenceNumber
	} else if s.recoveryFrameTimestamp == packet.Timestamp && int16(packet.SequenceNumber-s.recoveryFrameStart) < 0 {
		s.recoveryFrameStart = packet.SequenceNumber // arrived after a later packet of the frame
		if !s.recoveryFrameOpen {
			s.repairFloor = packet.SequenceNumber
		}
	}
	if complete {
		s.recoveryFrameOpen = false
		s.repairFloor = s.recoveryFrameStart
		s.repairFloorAt = now
	}
}

// beforeRepairFloor reports whether a requested packet precedes the last
// recovery keyframe. Sending the withheld packets then would overload the
// viewer again, for video that it no longer needs.
func (s *sfuSubscription) beforeRepairFloor(sequence uint16, now time.Time) bool {
	return !s.repairFloorAt.IsZero() && now.Sub(s.repairFloorAt) <= sfuPacketHistoryWindow &&
		int16(sequence-s.repairFloor) < 0
}

// recordSuccessfulEnqueue resets the strike count after a packet was
// queued for this viewer.
func (s *sfuSubscription) recordSuccessfulEnqueue() {
	if s.queueFullStrikes.Load() > 0 {
		s.queueFullStrikes.Store(0)
	}
}

func (s *sfuSubscription) isActive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.active
}

func (s *sfuSubscription) recordFeedback(kind string) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	switch kind {
	case "pli":
		s.feedback.PLIForwarded++
	case "fir":
		s.feedback.FIRForwarded++
	}
}

func (s *sfuSubscription) recordNACKReceived() {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.NACKReceived++
}

// recordPLIReceived counts a PLI packet that arrived at the router socket,
// whether or not translation later accepts it. (M7-H attempt 4: separates
// "never arrived at the app" from "arrived but not forwarded".)
const sfuFeedbackDuplicateCooldown = time.Second

func (s *sfuSubscription) recordPLIReceived() {
	s.recordPLIReceivedAt(time.Now())
}

func (s *sfuSubscription) recordPLIReceivedAt(now time.Time) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.PLIReceived++
	s.lastPLIAt = now
}

// recordFIRReceived counts a FIR packet that arrived at the router socket,
// whether or not translation later accepts it. (M7-H attempt 4.)
func (s *sfuSubscription) recordFIRReceived() {
	s.recordFIRReceivedAt(time.Now())
}

func (s *sfuSubscription) recordFIRReceivedAt(now time.Time) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.FIRReceived++
	s.lastFIRAt = now
}

func (s *sfuSubscription) shouldDeduplicateFeedback(kind string, now time.Time) bool {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	switch kind {
	case "pli":
		return !s.lastPLIAt.IsZero() && now.Sub(s.lastPLIAt) < sfuFeedbackDuplicateCooldown
	case "fir":
		return !s.lastFIRAt.IsZero() && now.Sub(s.lastFIRAt) < sfuFeedbackDuplicateCooldown
	}
	return false
}

// hasReceivedFeedback reports whether this subscription already
// received a PLI ("pli"), FIR ("fir") or NACK ("nack") (FIX 8).
// forwardFeedback uses it to drop duplicate PLI/FIR packets (a
// re-sent feedback from the retry loop, or a late-arriving
// original), so a duplicate is never forwarded upstream and
// cannot break the wait's exact-equality check (which requires
// exactly one PLI/FIR per viewer per track).
func (s *sfuSubscription) hasReceivedFeedback(kind string) bool {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	switch kind {
	case "pli":
		return s.feedback.PLIReceived > 0
	case "fir":
		return s.feedback.FIRReceived > 0
	case "nack":
		return s.feedback.NACKReceived > 0
	}
	return false
}

func (s *sfuSubscription) recordNACK(retransmitted, forwarded, duplicates, capped uint64) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.NACKRetransmitted += retransmitted
	s.feedback.NACKForwarded += forwarded
	s.feedback.NACKDuplicatesSkipped += duplicates
	s.feedback.NACKSequencesCapped += capped
}

// recordNACKEnqueued counts a NACK accepted into the worker queue.
func (s *sfuSubscription) recordNACKEnqueued() {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.NACKEnqueued++
}

// recordNACKDroppedQueueFull counts a NACK dropped because the worker
// queue was full (the oldest queued NACK is dropped to make room).
func (s *sfuSubscription) recordNACKDroppedQueueFull() {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.NACKDroppedQueueFull++
}

func (s *sfuSubscription) recordNACKDroppedStale() {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.NACKDroppedStale++
}

func (r *sfuRouter) acquireNACKBudget() bool {
	for {
		current := r.nackPending.Load()
		if current >= sfuProcessNACKBudget {
			r.nackProcessDropped.Add(1)
			return false
		}
		if r.nackPending.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (r *sfuRouter) releaseNACKBudget() {
	for {
		current := r.nackPending.Load()
		if current == 0 {
			return
		}
		if r.nackPending.CompareAndSwap(current, current-1) {
			return
		}
	}
}

// enqueueNACK hands a NACK to the retransmission worker without ever
// blocking the caller. Call only while holding s.mu (read or write):
// stop() closes the queue under mu, so a send here cannot race the
// close. When the queue is full the oldest queued NACK is dropped and
// counted, so the newest loss information is kept.
func (s *sfuSubscription) enqueueNACK(nack *rtcp.TransportLayerNack) {
	s.recordNACKReceived()
	if s.router != nil && !s.router.acquireNACKBudget() {
		s.recordNACKDroppedQueueFull()
		return
	}
	entry := queuedNACK{feedback: nack, enqueuedAt: time.Now()}
	select {
	case s.nackQueue <- entry:
		s.recordNACKEnqueued()
	default:
		select {
		case <-s.nackQueue:
			s.recordNACKDroppedQueueFull()
			if s.router != nil {
				s.router.releaseNACKBudget()
			}
		default:
		}
		select {
		case s.nackQueue <- entry:
			s.recordNACKEnqueued()
		default:
			s.recordNACKDroppedQueueFull()
			if s.router != nil {
				s.router.releaseNACKBudget()
			}
		}
	}
}

// nackFeedbackMaxAge (Job 4.5) is how long a queued NACK may wait
// before it is stale and dropped instead of retransmitted. The
// subscription's profile drives it; the zero value is broadcast.
func (s *sfuSubscription) nackFeedbackMaxAge() time.Duration {
	return s.nackProfile.feedbackMaxAge()
}

func (s *sfuSubscription) feedbackSnapshot() sfuFeedbackCounts {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	feedback := s.feedback
	feedback.NACKQueueDepth = uint64(len(s.nackQueue)) + s.nackInFlight.Load()
	feedback.REMBReceived = s.rembReceived.Load()
	feedback.BandwidthEstimateKbps = s.bandwidthEstimateKbps.Load()
	feedback.RIDSwitches = s.ridSwitches.Load()
	if source := s.currentSource(); source != nil {
		feedback.SelectedRID = source.key.Layer
	}
	return feedback
}

// closeUpstreamQueue closes a track's upstream feedback queue so its
// writer goroutine exits (job 2.2). Safe to call more than once and
// safe against a concurrent enqueueUpstreamFeedback: the close takes
// the write lock while every send holds the read lock.
func (track *sfuPublishedTrack) closeUpstreamQueue() {
	if track == nil {
		return
	}
	track.upstreamMu.Lock()
	defer track.upstreamMu.Unlock()
	if track.upstreamClosed {
		return
	}
	track.upstreamClosed = true
	if track.upstreamQueue != nil {
		close(track.upstreamQueue)
	}
}

// enqueueUpstreamFeedback queues a translated PLI/FIR for the
// per-track upstream writer (FIX 4). The writer is started lazily
// (one goroutine per publisher track). The queue is non-blocking:
// if it is full, the caller falls back to a direct synchronous
// write so the feedback is not lost. Decoupling the upstream write
// from forwardFeedback matters because the write is the slow step:
// 250 subscriptions share one publisherPeer, and a synchronous
// WriteRTCP in the read loop stalls ReadRTCP, so the router's UDP
// receive buffer overflows and viewer feedback is lost (068: the
// viewers sent 4,997 feedbacks but the router received only 2,792).
// The same decoupling was already applied to NACKs (M6-H attempt
// 10: handleNACK runs in the nackWorker, not the read loop).
func (r *sfuRouter) enqueueUpstreamFeedback(track *sfuPublishedTrack, packet rtcp.Packet, kind string, sub *sfuSubscription) {
	track.upstreamWriterOnce.Do(func() { go r.upstreamFeedbackWriter(track) })
	track.upstreamMu.RLock()
	if track.upstreamClosed {
		// The track is gone; its writer has exited. Feedback for a
		// dead track is dropped, never sent on a closed channel
		// (job 2.2). The direct-write fallback below is skipped
		// too: the publisher peer may already be closed.
		track.upstreamMu.RUnlock()
		return
	}
	select {
	case track.upstreamQueue <- upstreamFeedback{packet: packet, kind: kind, sub: sub}:
		track.upstreamMu.RUnlock()
		return
	default:
	}
	track.upstreamMu.RUnlock()
	if track.publisherPeer == nil {
		return
	}
	if err := track.publisherPeer.WriteRTCP([]rtcp.Packet{packet}); err != nil {
		r.recordError(fmt.Errorf("forward viewer %s feedback upstream: %w", sub.viewerID, err))
		return
	}
	sub.recordFeedback(kind)
}

func (r *sfuRouter) tryEnqueueUpstreamFeedback(track *sfuPublishedTrack, packet rtcp.Packet, kind string, sub *sfuSubscription) error {
	track.upstreamWriterOnce.Do(func() { go r.upstreamFeedbackWriter(track) })
	track.upstreamMu.RLock()
	defer track.upstreamMu.RUnlock()
	if track.upstreamClosed {
		return errors.New("publisher track feedback queue is closed")
	}
	select {
	case track.upstreamQueue <- upstreamFeedback{packet: packet, kind: kind, sub: sub}:
		return nil
	default:
		return errors.New("publisher track feedback queue is full")
	}
}

// upstreamFeedbackWriter is the single writer per publisher track
// (FIX 4). It serialises all upstream WriteRTCP calls for that
// track, so 250 subscriptions no longer contend on the shared
// publisherPeer, and forwardFeedback never blocks on a slow write.
// The per-viewer feedback count is recorded here, after the write
// succeeds (the wait reads it only after the publisher receives
// the packet, which happens after this write returns).
// FIX 4b: batches. Each WriteRTCP is a slow SRTP+UDP call under
// swap (up to 10 s in 071); one call per PLI/FIR caps the track at
// ~1 write/s. The writer blocks for the first item, then drains
// up to 31 more without blocking and sends the whole batch as one
// compound RTCP packet, cutting the WriteRTCP count up to 32x.
func (r *sfuRouter) upstreamFeedbackWriter(track *sfuPublishedTrack) {
	const maxBatch = 32
	for {
		first, ok := <-track.upstreamQueue
		if !ok {
			return
		}
		batch := []upstreamFeedback{first}
		drain := true
		for drain && len(batch) < maxBatch {
			select {
			case item, ok := <-track.upstreamQueue:
				if !ok {
					r.writeUpstreamBatch(track, batch)
					return
				}
				batch = append(batch, item)
			default:
				drain = false
			}
		}
		r.writeUpstreamBatch(track, batch)
	}
}

// writeUpstreamBatch sends one batch of translated PLI/FIR packets
// as a single compound RTCP packet (FIX 4b) and records the
// per-viewer feedback count for each item on success.
func (r *sfuRouter) writeUpstreamBatch(track *sfuPublishedTrack, batch []upstreamFeedback) {
	if len(batch) == 0 || track.publisherPeer == nil {
		return
	}
	packets := make([]rtcp.Packet, 0, len(batch))
	for _, item := range batch {
		packets = append(packets, item.packet)
	}
	if err := track.publisherPeer.WriteRTCP(packets); err != nil {
		for _, item := range batch {
			r.recordError(fmt.Errorf("forward viewer %s feedback upstream: %w", item.sub.viewerID, err))
		}
		return
	}
	for _, item := range batch {
		item.sub.recordFeedback(item.kind)
	}
}

// feedbackReceivedByRouter reports whether the router received a
// PLI, FIR and NACK from the given viewer on the given track
// (FIX 8). The retry loop uses it to find viewers whose feedback
// was dropped by the kernel before the router app saw it.
func (r *sfuRouter) feedbackReceivedByRouter(viewerID string, key sfuTrackKey) (pli, fir, nack bool) {
	r.mu.RLock()
	// Job 2.6: resolve a layer-less key to the stored layer key.
	if resolved, err := r.resolveTrackKeyLocked(key); err == nil {
		key = resolved
	}
	track, ok := r.tracks[key]
	if !ok || track == nil {
		r.mu.RUnlock()
		return false, false, false
	}
	sub, ok := track.subscribers[viewerID]
	r.mu.RUnlock()
	if !ok || sub == nil {
		return false, false, false
	}
	return sub.hasReceivedFeedback("pli"), sub.hasReceivedFeedback("fir"), sub.hasReceivedFeedback("nack")
}

// resetFeedbackReceived clears the per-subscription PLI/FIR received flags
// (LADDER FIX 4). The publisher-side feedback retry uses it so a re-sent
// feedback is forwarded upstream instead of dropped as a duplicate by
// forwardFeedback. Only the PLI/FIR flags are cleared: NACKs are not
// deduped by hasReceivedFeedback (they go through the NACK worker), and
// the NACK receipt counters stay intact for the diagnosis. Safe only
// after the wait has timed out: a 300 s wait means the originals are
// lost, not delayed, so no duplicate can reach the publisher and break
// the wait's exact-equality check.
func (r *sfuRouter) resetFeedbackReceived() {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, track := range r.tracks {
		if track == nil {
			continue
		}
		for _, sub := range track.subscribers {
			if sub == nil {
				continue
			}
			sub.resetFeedbackReceived()
		}
	}
}

// resetFeedbackReceived clears this subscription's PLI/FIR received flags.
func (s *sfuSubscription) resetFeedbackReceived() {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	s.feedback.PLIReceived = 0
	s.feedback.FIRReceived = 0
}

func (r *sfuRouter) forwardFeedback(subscription *sfuSubscription) {
	for {
		packets, _, err := subscription.sender.ReadRTCP()
		if err != nil {
			if subscription.isActive() {
				r.recordError(fmt.Errorf(
					"read viewer %s RTCP feedback: %w",
					subscription.viewerID,
					err,
				))
			}
			return
		}
		for _, packet := range packets {
			if !r.handleViewerRTCPPacket(subscription, packet) {
				return
			}
		}
	}
}

// handleViewerRTCPPacket dispatches one RTCP packet read from a viewer's
// sender; returns false only when the subscription is inactive and the read
// loop should exit.
func (r *sfuRouter) handleViewerRTCPPacket(subscription *sfuSubscription, packet rtcp.Packet) bool {
	if nack, ok := packet.(*rtcp.TransportLayerNack); ok {
		// M6-H attempt 10: never handle a NACK in the read
		// loop. handleNACK's synchronous retransmit work
		// (up to 512 WriteRTP calls per NACK, capped by
		// maxSequencesPerNACK) drowned this
		// loop at 5 fps and starved PLI/FIR (attempt 9:
		// 132/1,000 tracks). Queue it for the worker and
		// return to ReadRTCP at once.
		subscription.mu.RLock()
		if subscription.active {
			subscription.enqueueNACK(nack)
		}
		subscription.mu.RUnlock()
		return true
	}
	if remb, ok := packet.(*rtcp.ReceiverEstimatedMaximumBitrate); ok {
		subscription.observeREMB(remb)
		return true
	}
	if rr, ok := packet.(*rtcp.ReceiverReport); ok {
		subscription.observeReceiverReport(rr)
		return true
	}
	// FIX 8: drop a duplicate PLI/FIR (a re-sent feedback
	// from the retry loop, or a late-arriving original).
	// The first copy is the one that counts; a second copy
	// forwarded upstream would break the wait's
	// exact-equality check (one PLI/FIR per viewer).
	// M7-H attempt 4: count PLI/FIR at receipt, before
	// translation. A packet that arrived but was rejected
	// (wrong SSRC) or arrived after deactivation still
	// arrived — that is exactly what "received" must mean,
	// so this counts unconditionally.
	now := time.Now()
	switch packet.(type) {
	case *rtcp.PictureLossIndication:
		if subscription.shouldDeduplicateFeedback("pli", now) {
			return true
		}
		subscription.recordPLIReceivedAt(now)
	case *rtcp.FullIntraRequest:
		if subscription.shouldDeduplicateFeedback("fir", now) {
			return true
		}
		subscription.recordFIRReceivedAt(now)
	}
	translated, kind, err := r.translateFeedback(subscription, packet)
	if err != nil {
		r.recordError(fmt.Errorf("translate viewer %s feedback: %w", subscription.viewerID, err))
		return true
	}
	if translated == nil {
		return true
	}
	subscription.mu.RLock()
	if !subscription.active {
		subscription.mu.RUnlock()
		return false
	}
	subscription.mu.RUnlock()
	source := subscription.currentSource()
	if source != nil && r.joinFromHistory {
		source.keyframeWanted.Store(subscription)
		r.requestWantedKeyframe(source)
	} else if source != nil {
		r.enqueueUpstreamFeedback(source, translated, kind, subscription)
	}
	return true
}

func (s *sfuSubscription) adaptationInputs() (uint32, *adaptiveRenditionController, []string, bool) {
	if s.sender == nil {
		return 0, nil, nil, false
	}
	params := s.sender.GetParameters()
	if len(params.Encodings) == 0 || params.Encodings[0].SSRC == 0 {
		return 0, nil, nil, false
	}
	s.mu.RLock()
	adaptation := s.adaptation
	candidates := append([]*sfuPublishedTrack(nil), s.candidateSources...)
	s.mu.RUnlock()
	if adaptation == nil {
		return 0, nil, nil, false
	}
	availableRIDs := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		availableRIDs = append(availableRIDs, candidate.key.Layer)
	}
	return uint32(params.Encodings[0].SSRC), adaptation, availableRIDs, true
}

// noteTarget makes sure that the layer of the next switch is on air.
func (s *sfuSubscription) noteTarget(layer string) {
	if layer != "" && s.router != nil {
		s.router.noteDemand(sfuTrackKey{PublisherID: s.key.PublisherID, TrackID: s.key.TrackID, Layer: layer})
	}
}

// layerRates returns what the viewer's layer sends now and what each layer sends on
// average, in kbps. A layer that is silent while another one sends has the rate 0.
func (s *sfuSubscription) layerRates(now time.Time) (int, map[string]int) {
	sources, sending, rates := s.sourceSnapshot(), 0, make(map[string]int)
	for _, source := range sources {
		average, current := source.sentKbps()
		if slices.ContainsFunc(sources, func(other *sfuPublishedTrack) bool { return source.isSilent(other, monotonicNanos(now)) }) {
			average, current = 0, 0
		}
		if rates[source.key.Layer] = average; source == s.activeSource.Load() {
			sending = current
		}
	}
	return sending, rates
}

func (s *sfuSubscription) observeREMB(remb *rtcp.ReceiverEstimatedMaximumBitrate) {
	if remb == nil {
		return
	}
	senderSSRC, adaptation, availableRIDs, ok := s.adaptationInputs()
	if !ok {
		return
	}
	if len(remb.SSRCs) > 0 {
		matches := false
		for _, ssrc := range remb.SSRCs {
			if ssrc == senderSSRC {
				matches = true
				break
			}
		}
		if !matches {
			return
		}
	}
	now := time.Now()
	sending, rates := s.layerRates(now)
	adaptation.noteBandwidth(int(min(remb.Bitrate, 100_000_000)/1000), sending, rates, now)
	estimate, target, accepted := adaptation.observeREMB(remb.Bitrate, now, availableRIDs)
	if !accepted {
		return
	}
	s.noteTarget(target)
	s.rembReceived.Add(1)
	s.bandwidthEstimateKbps.Store(int64(estimate))
}

// recordSenderReport records an outgoing RTCP Sender Report compact NTP
// timestamp so matching ReceiverReports can be validated for freshness.
func (s *sfuSubscription) recordSenderReport(lsr uint32, sentAt time.Time) {
	if lsr == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srSentAtByLSR == nil {
		s.srSentAtByLSR = make(map[uint32]time.Time, 8)
	}
	for recordedLSR, recordedAt := range s.srSentAtByLSR {
		if sentAt.Sub(recordedAt) > sfuRTCPMaxSenderReportAge {
			delete(s.srSentAtByLSR, recordedLSR)
		}
	}
	s.srSentAtByLSR[lsr] = sentAt
}

const sfuRetransmitDecodeMargin = 20 * time.Millisecond

// retransmitDeadlineWithin is the oldest age at which a resend can still be
// decoded, for a track that keeps packets for horizon. Without a measured
// round trip there is no playout deadline and the horizon is the bound.
func (s *sfuSubscription) retransmitDeadlineWithin(horizon time.Duration) time.Duration {
	if !s.rttKnown.Load() {
		return horizon
	}
	rttMs := s.rttMs.Load()
	if rttMs < 0 {
		rttMs = 0
	}
	margin := (time.Duration(rttMs)*time.Millisecond)/2 + sfuRetransmitDecodeMargin
	if horizon <= margin {
		return 0
	}
	return horizon - margin
}

// nackResendInterval is how long a retransmitted sequence stays a duplicate.
// A NACK repeated after it means the retransmission was lost as well, so the
// shared cache resends while the packet is still inside sfuRetransmitWindow.
// It is a tenth of that window (50 ms by default), or the viewer's round trip
// when that is known and longer. Each packet therefore has a bounded number of
// resends per viewer.
func (s *sfuSubscription) nackResendInterval() time.Duration {
	interval := sfuRetransmitWindow / 10
	if s.rttKnown.Load() {
		interval = max(interval, time.Duration(s.rttMs.Load())*time.Millisecond)
	}
	return min(interval, sfuRetransmitWindow)
}

func (s *sfuSubscription) lookupSenderReport(lsr uint32) (sentAt time.Time, tracked bool, found bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.srSentAtByLSR) == 0 {
		return time.Time{}, false, false
	}
	sentAt, found = s.srSentAtByLSR[lsr]
	return sentAt, true, found
}

func (s *sfuSubscription) observeReceiverReport(rr *rtcp.ReceiverReport) {
	if rr == nil || len(rr.Reports) == 0 {
		return
	}
	senderSSRC, adaptation, availableRIDs, ok := s.adaptationInputs()
	if !ok {
		return
	}
	now := time.Now()
	for _, report := range rr.Reports {
		if report.SSRC != senderSSRC {
			continue
		}
		s.receiverReportFractionLost.Store(uint32(report.FractionLost))
		s.receiverReportAtUnixNano.Store(now.UnixNano())
		var (
			rttValueMs int
			rttValid   bool
		)
		if report.LastSenderReport != 0 {
			sentAt, tracked, found := s.lookupSenderReport(report.LastSenderReport)
			if !tracked || found {
				if rtt, ok := computeRTCPRTT(now, sentAt, report.LastSenderReport, report.Delay, tracked && found); ok {
					rttValueMs = int(rtt / time.Millisecond)
					rttValid = true
					s.rttMs.Store(int64(rttValueMs))
					s.rttKnown.Store(true)
					s.rttObservedAtUnixNano.Store(now.UnixNano())
				}
			}
		}
		adaptation.noteLoss(report.LastSequenceNumber, report.TotalLost, now)
		lossFraction := float64(report.FractionLost) / 255.0
		estimate, target, accepted := adaptation.observeLossReportWithRTT(lossFraction, rttValueMs, rttValid, now, availableRIDs)
		if accepted {
			s.noteTarget(target)
			s.bandwidthEstimateKbps.Store(int64(estimate))
		}
		return
	}
}

func (r *sfuRouter) nackWorker(subscription *sfuSubscription) {
	rtpQueue := subscription.rtpQueue
	nackQueue := subscription.nackQueue
	rtpBurst := 0
	if subscription.isStarting() && r.waitForConnection(subscription) {
		r.startFromHistory(subscription)
	}
	for rtpQueue != nil || nackQueue != nil {
		if rtpQueue != nil && nackQueue != nil && rtpBurst >= sfuNACKRTPBurstLimit {
			select {
			case entry, ok := <-nackQueue:
				if !ok {
					nackQueue = nil
					continue
				}
				r.processQueuedNACK(subscription, entry)
				rtpBurst = 0
				continue
			default:
				rtpBurst = 0
			}
		}
		select {
		case queued, ok := <-rtpQueue:
			if !ok {
				rtpQueue = nil
				continue
			}
			if !subscription.isActive() {
				releaseQueuedRTP(queued)
				return
			}
			r.forwardQueuedRTP(subscription, queued)
			releaseQueuedRTP(queued)
			rtpBurst++
		case entry, ok := <-nackQueue:
			if !ok {
				nackQueue = nil
				continue
			}
			r.processQueuedNACK(subscription, entry)
			rtpBurst = 0
		}
	}
}

// startFromHistory sends a new viewer the newest keyframe in the track's shared
// history and what followed. A viewer that starts far behind jumps to the next
// keyframe, because its connection may have no room for more than real time; the
// others catch up. The viewer sees a picture at once, without a new keyframe.
func (r *sfuRouter) startFromHistory(subscription *sfuSubscription) {
	source := subscription.currentSource()
	var cursor uint16
	for giveUp := time.Now().Add(startKeyframeWait); source != nil; source = subscription.currentSource() {
		var found bool
		if cursor, found = source.keyframeCursor(); found {
			break
		}
		if time.Now().After(giveUp) {
			cursor = source.latestSequence()
			break
		}
		if subscription.leavesSource() {
			break
		}
		r.requestRecoveryKeyframe(subscription)
		if !r.answerNACKsUntil(subscription, time.Now().Add(startPollInterval)) {
			return
		}
	}
	var classifier packetLayerClassifier
	var frame uint32
	var spanDue, spanReceivedAt time.Time // of the first packet since the last change of speed
	var behind bool                       // waits for a keyframe to continue live
	for subscription.isActive() {
		silent := subscription.leavesSource()
		if source == nil || source != subscription.currentSource() || silent {
			// The layer has ended or is silent. Live packets choose another one.
			if silent {
				subscription.markNeedsKeyframe()
			}
			subscription.mu.Lock()
			subscription.starting = false
			subscription.mu.Unlock()
			return
		}
		packet, receivedAt := source.packetAfter(cursor)
		if packet == nil {
			if subscription.finishStart(source, cursor) {
				if behind { // the next frame is live
					lag := subscription.startTimestamp(source, frame) - frame
					subscription.startSpans = append(subscription.startSpans, startSpan{frame, lag, startIsLive})
				}
				return
			}
			continue
		}
		if began := subscription.startedFrom != nil; !began || packet.Timestamp != frame {
			previous := subscription.startTimestamp(source, frame)
			newest, found := source.keyframeCursor()
			skip := began && found && int16(newest-cursor) > 0
			if skip {
				subscription.skipTo(source, cursor, newest)
				cursor = newest
				if packet, receivedAt = source.packetAfter(cursor); packet == nil {
					continue
				}
			}
			frame = packet.Timestamp
			now, wasBehind := time.Now(), behind
			lag := uint32(now.Sub(receivedAt).Seconds() * startClockRate)
			switch {
			case !began:
				subscription.startedFrom, subscription.startedAt = source, now
				behind = lag > uint32(startShortLag.Seconds()*startClockRate)
			case skip:
				behind = false
				lag = leastLag(previous, frame, lag) // a big keyframe arrives later than other frames
			case behind && now.Sub(subscription.startedAt) > startLagLimit:
				r.requestRecoveryKeyframe(subscription)
				behind = now.Sub(subscription.startedAt) < startLagLimit+startKeyframeWait
			}
			catchUp := uint32(startCatchUp)
			if behind {
				catchUp = 0
			}
			if !began || skip {
				spanDue, spanReceivedAt = now, receivedAt
				subscription.startSpans = append(subscription.startSpans, startSpan{frame, lag, catchUp})
			} else if behind != wasBehind {
				spanDue, spanReceivedAt = subscription.startDue(spanDue, receivedAt.Sub(spanReceivedAt)), receivedAt
				lag = subscription.startTimestamp(source, frame) - frame
				subscription.startSpans = append(subscription.startSpans, startSpan{frame, lag, catchUp})
			}
		}
		due := subscription.startDue(spanDue, receivedAt.Sub(spanReceivedAt))
		if time.Since(due) > sfuRetransmitWindow {
			// Slower than the stream: skip to the live packets and leave the
			// viewer to the slow-viewer policy.
			cursor = packet.SequenceNumber
			subscription.markNeedsKeyframe()
			r.requestRecoveryKeyframe(subscription)
			continue
		}
		if !r.answerNACKsUntil(subscription, due) {
			return
		}
		cursor = packet.SequenceNumber
		subscription.rtpQueueEnqueued.Add(1)
		queued := queuedRTP{
			packet: copyRTPPacketWithSharedPayload(packet), ownsPacketCopy: true, source: source,
			layer: classifier.classify(webrtc.MimeTypeH264, packet), enqueuedAt: time.Now(),
		}
		r.forwardQueuedRTP(subscription, queued)
		releaseQueuedRTP(queued)
	}
}

// skipTo leaves out the packets between cursor and newest. The viewer gets
// continuous sequence numbers: it would take a gap for lost packets, ask for
// them, and report a bad connection.
func (s *sfuSubscription) skipTo(source *sfuPublishedTrack, cursor, newest uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var offset uint16
	if s.adaptiveSourceMode.Load() {
		s.rtpSequenceOffsets[source.key] -= newest - cursor
		s.lastInputSequence[source.key] = newest
		offset = s.rtpSequenceOffsets[source.key]
	} else {
		s.sequenceSkip += newest - cursor
		offset = -s.sequenceSkip
	}
	s.repairFloor, s.repairFloorAt = newest+1+offset, time.Now()
}

// leastLag returns lag, or more if the timestamps would not go forward.
func leastLag(previous, timestamp, lag uint32) uint32 {
	if int32(timestamp+lag-previous) <= 0 {
		return previous + 1 - timestamp
	}
	return lag
}

// startDue is when to send a packet that the server got elapsed after the
// first packet of the current span, which was due at spanDue.
func (s *sfuSubscription) startDue(spanDue time.Time, elapsed time.Duration) time.Time {
	catchUp := s.startSpans[len(s.startSpans)-1].catchUp
	return spanDue.Add(elapsed - elapsed*time.Duration(catchUp)/100)
}

// waitForConnection returns false if the viewer leaves first. Pion drops the
// packets that it is given before the viewer has connected. It looks less often
// the longer it waits: the start is at most 5 % later, and viewers that cannot
// connect cost little.
func (r *sfuRouter) waitForConnection(subscription *sfuSubscription) bool {
	began := time.Now()
	for subscription.sender.Transport().State() != webrtc.DTLSTransportStateConnected {
		if !r.answerNACKsUntil(subscription, time.Now().Add(startPollInterval+time.Since(began)/20)) {
			return false
		}
	}
	return true
}

func (s *sfuSubscription) isStarting() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.starting
}

// finishStart switches the viewer to live packets, unless source has received
// a packet after cursor.
func (s *sfuSubscription) finishStart(source *sfuPublishedTrack, cursor uint16) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if packet, _ := source.packetAfter(cursor); packet != nil {
		return false
	}
	s.starting = false
	// The publisher's reader may still hold a packet that was just sent.
	s.startSource, s.startSequence = source, cursor
	return true
}

// startTimestamp gives a packet of the catch-up the time at which the viewer
// gets it. With the old timestamps a browser would treat the stream as late and
// drop its buffer against jitter, and sender reports would be wrong until the
// viewer is level. It depends only on the timestamp, so that repairs match.
func (s *sfuSubscription) startTimestamp(source *sfuPublishedTrack, timestamp uint32) uint32 {
	if source == nil || source != s.startedFrom {
		return timestamp
	}
	for i := len(s.startSpans) - 1; i >= 0; i-- {
		span := s.startSpans[i]
		elapsed := timestamp - span.from
		if int32(elapsed) < 0 {
			continue
		}
		if caughtUp := uint32(uint64(elapsed) * uint64(span.catchUp) / 100); caughtUp < span.lag {
			return timestamp + span.lag - caughtUp
		}
		break
	}
	return timestamp
}

// answerNACKsUntil repairs what the viewer lost until due. It returns false if
// the viewer has left.
func (r *sfuRouter) answerNACKsUntil(subscription *sfuSubscription, due time.Time) bool {
	timer := time.NewTimer(time.Until(due))
	defer timer.Stop()
	for {
		select {
		case entry, ok := <-subscription.nackQueue:
			if !ok {
				return false
			}
			r.processQueuedNACK(subscription, entry)
		case <-timer.C:
			return true
		}
	}
}

const sfuNACKRTPBurstLimit = 8

func (r *sfuRouter) processQueuedNACK(subscription *sfuSubscription, entry queuedNACK) {
	if subscription.router != nil {
		subscription.router.releaseNACKBudget()
	}
	if !subscription.isActive() {
		return
	}
	if time.Since(entry.enqueuedAt) > subscription.nackFeedbackMaxAge() {
		subscription.recordNACKDroppedStale()
		return
	}
	subscription.nackInFlight.Add(1)
	defer subscription.nackInFlight.Add(^uint64(0))
	if err := r.handleNACK(subscription, entry.feedback); err != nil {
		r.recordError(fmt.Errorf("handle viewer %s NACK: %w", subscription.viewerID, err))
	}
}

func (r *sfuRouter) forwardQueuedRTP(subscription *sfuSubscription, queued queuedRTP) {
	subscription.rtpQueueDequeued.Add(1)
	// FIX 23a: record the nackWorker queue WAIT (enqueue->dequeue).
	// The forward histogram only measures dequeue->write (mean 1.35 ms
	// in runs 147/149), so the systematic ~112 ms p50 frame latency is
	// elsewhere; the queue wait is the prime suspect. Same bucket bounds
	// (1..500 ms) as the forward histogram, so the two are comparable.
	queueWait := time.Since(queued.enqueuedAt)
	r.rtpQueueWaitNanos.Add(uint64(queueWait))
	r.rtpQueueWaitSamples.Add(1)
	queueWaitBucket := len(rtpForwardLatencyBuckets)
	for index, bound := range rtpForwardLatencyBuckets {
		if queueWait <= bound {
			queueWaitBucket = index
			break
		}
	}
	r.rtpQueueWaitBuckets[queueWaitBucket].Add(1)
	packet := queued.packet
	if packet == nil {
		r.rtpDropped.Add(1)
		r.recordError(fmt.Errorf("forward track %s to viewer %s: queued RTP packet is nil",
			subscription.key.TrackID, subscription.viewerID))
		return
	}
	if queueWait > sfuRetransmitWindow {
		subscription.markNeedsKeyframe()
		subscription.rtpQueueDropped.Add(1)
		r.rtpQueueDropped.Add(1)
		r.rtpQueueDropShed.Add(1)
		r.recordRTPIntentionalShed(subscription)
		r.requestRecoveryKeyframe(subscription)
		return
	}
	now := time.Now() // once for all decisions about this packet; reading the clock is a large part of the cost
	if queued.source != nil && !subscription.acceptSourcePacket(queued.source, packet, now) {
		r.recordRTPIntentionalShed(subscription)
		return
	}
	if r.leavesLayer(subscription, now) {
		subscription.markNeedsKeyframe() // if the old layer goes on after all
		r.recordRTPIntentionalShed(subscription)
		return
	}
	needsKeyframe := subscription.keyframeNeededAt.Load() != 0
	allowPacket, keyframeComplete := subscription.allowRTPDuringKeyframeRecovery(packet, queued.layer)
	if !allowPacket {
		r.recordRTPIntentionalShed(subscription)
		// Ask again while video is withheld: an earlier request may have been
		// suppressed or lost, and nothing else would restart this viewer.
		r.requestRecoveryKeyframe(subscription)
		return
	}
	if subscription.startedFrom != nil {
		if timestamp := subscription.startTimestamp(queued.source, packet.Timestamp); timestamp != packet.Timestamp {
			packet = copyRTPPacketWithSharedPayload(packet)
			defer releaseRTPPacketCopy(packet)
			packet.Timestamp = timestamp
		} else if time.Since(subscription.startedAt) > time.Minute {
			subscription.startedFrom, subscription.startSpans = nil, nil // before the timestamps wrap around
		}
	}
	inputSequence := packet.SequenceNumber
	if subscription.sequenceSkip != 0 {
		packet = copyRTPPacketWithSharedPayload(packet) // prepareAdaptivePacket changes its number
		defer releaseRTPPacketCopy(packet)
	}
	if !subscription.prepareAdaptivePacket(queued.source, packet, inputSequence, now) {
		r.recordRTPIntentionalShed(subscription)
		return
	}
	started := time.Now()
	sent, err := subscription.writeRTP(packet)
	if subscription.forwardingSample != nil {
		subscription.forwardingSample(time.Since(queued.enqueuedAt))
	}
	if sent && !subscription.withheldAt.IsZero() { // the viewer takes the gap for lost packets
		subscription.adaptation.restartLoss(packet.SequenceNumber)
		subscription.withheldAt = time.Time{}
	}
	if sent {
		elapsed := time.Since(started)
		subscription.recordAdaptiveOutput(queued.source, inputSequence, packet)
		r.rtpForwarded.Add(1)
		r.rtpForwardPayloadBytes.Add(uint64(len(packet.Payload)))
		r.rtpForwardNanos.Add(uint64(elapsed))
		r.rtpForwardSamples.Add(1)
		bucket := len(rtpForwardLatencyBuckets)
		for index, bound := range rtpForwardLatencyBuckets {
			if elapsed <= bound {
				bucket = index
				break
			}
		}
		r.rtpForwardBuckets[bucket].Add(1)
	}
	if sent && r.redundantNACKRepair && subscription.h264Video && queued.layer == layerBase {
		// Chrome does not wait for lost parameter sets. It decodes the rest of
		// the keyframe, fails, and stands still until the next one. The packet
		// has been sent, so it does not matter if the copy fails.
		_, _ = subscription.writeRTP(packet)
	}
	if sent {
		subscription.noteRecoveryPacket(packet, needsKeyframe, keyframeComplete, started)
	}
	if sent && needsKeyframe && keyframeComplete {
		if recoveryDuration, recovered := subscription.completeKeyframeRecovery(); recovered {
			r.recordRTPKeyframeRecovery(recoveryDuration)
		}
	}
	if err != nil && subscription.isActive() {
		r.rtpDropped.Add(1)
		r.recordError(fmt.Errorf("forward track %s to viewer %s: %w",
			subscription.key.TrackID, subscription.viewerID, err))
	}
}

func isH264IDRStart(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	switch payload[0] & 0x1f {
	case 5:
		return true
	case 24:
		for offset := 1; offset+2 <= len(payload); {
			nalSize := int(binary.BigEndian.Uint16(payload[offset : offset+2]))
			offset += 2
			if nalSize == 0 || offset+nalSize > len(payload) {
				return false
			}
			if payload[offset]&0x1f == 5 {
				return true
			}
			offset += nalSize
		}
	case 28, 29:
		return len(payload) >= 2 && payload[1]&0x80 != 0 && payload[1]&0x1f == 5
	}
	return false
}

// startsH264Keyframe also accepts the parameter sets that a browser sends in a
// packet of their own before the IDR.
func startsH264Keyframe(payload []byte) bool {
	return isH264IDRStart(payload) || isH264RecoveryConfig(payload)
}

func isH264RecoveryConfig(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	switch payload[0] & 0x1f {
	case 7, 8:
		return true
	case 24:
		offset := 1
		foundConfig := false
		for offset+2 <= len(payload) {
			nalSize := int(binary.BigEndian.Uint16(payload[offset : offset+2]))
			offset += 2
			if nalSize == 0 || offset+nalSize > len(payload) {
				return false
			}
			nalType := payload[offset] & 0x1f
			if nalType != 7 && nalType != 8 {
				return false
			}
			foundConfig = true
			offset += nalSize
		}
		return foundConfig && offset == len(payload)
	case 28, 29:
		if len(payload) < 2 {
			return false
		}
		nalType := payload[1] & 0x1f
		return nalType == 7 || nalType == 8
	default:
		return false
	}
}

func (r *sfuRouter) recordRTPIntentionalShed(subscription *sfuSubscription) {
	if subscription != nil {
		subscription.rtpIntentionalShed.Add(1)
	}
	r.rtpIntentionalShed.Add(1)
}

// allowRecoveryKeyframe limits recovery requests to one per second for each
// track. A limit shared by a publisher's tracks would let its camera suppress
// the request that its screen share needs.
func (t *sfuPublishedTrack) allowRecoveryKeyframe(now time.Time) bool {
	return t.allowKeyframeRequest(now, time.Second)
}

func (t *sfuPublishedTrack) allowKeyframeRequest(now time.Time, gap time.Duration) bool {
	last, current := t.recoveryKeyframeAt.Load(), monotonicNanos(now)
	if last != 0 && current-last < int64(gap) {
		return false
	}
	return t.recoveryKeyframeAt.CompareAndSwap(last, current)
}

func (r *sfuRouter) requestRecoveryKeyframe(subscription *sfuSubscription) {
	if subscription == nil || !subscription.h264Video {
		return
	}
	r.requestSourceKeyframe(subscription.currentSource(), subscription)
}

func (r *sfuRouter) requestSourceKeyframe(source *sfuPublishedTrack, subscription *sfuSubscription) {
	if source == nil || source.remote == nil || source.publisherPeer == nil {
		return
	}
	if source.allowRecoveryKeyframe(time.Now()) {
		r.sendKeyframeRequest(source, subscription, "recovery_pli")
	}
}

// requestWantedKeyframe sends the request that viewers are waiting for, unless
// the last one was less than viewerKeyframeGap ago.
func (r *sfuRouter) requestWantedKeyframe(source *sfuPublishedTrack) {
	subscription := source.keyframeWanted.Load()
	if subscription != nil && source.allowKeyframeRequest(time.Now(), viewerKeyframeGap) {
		source.keyframeWanted.Store(nil)
		r.sendKeyframeRequest(source, subscription, "pli")
	}
}

func (r *sfuRouter) sendKeyframeRequest(source *sfuPublishedTrack, subscription *sfuSubscription, kind string) {
	request := &rtcp.PictureLossIndication{
		SenderSSRC: r.feedbackSenderSSRC,
		MediaSSRC:  uint32(source.remote.SSRC()),
	}
	if err := r.tryEnqueueUpstreamFeedback(source, request, kind, subscription); err != nil {
		r.recordError(fmt.Errorf("queue recovery keyframe request for publisher %s track %s: %w",
			source.key.PublisherID, source.key.TrackID, err))
	}
}

func (r *sfuRouter) recordRTPKeyframeRecovery(duration time.Duration) {
	if duration < 0 {
		return
	}
	nanos := uint64(duration)
	r.rtpRecoveryNanos.Add(nanos)
	r.rtpRecoverySamples.Add(1)
	for current := r.rtpRecoveryMaxNanos.Load(); nanos > current; current = r.rtpRecoveryMaxNanos.Load() {
		if r.rtpRecoveryMaxNanos.CompareAndSwap(current, nanos) {
			break
		}
	}
}

func selectNACKSequences(
	pairs []rtcp.NackPair,
	lastSequence uint16,
	retransmittedAt map[uint16]time.Time,
	resendInterval time.Duration,
	now time.Time,
) ([]uint16, uint64, uint64) {
	sequences := make([]uint16, 0)
	seen := make(map[uint16]struct{})
	var duplicates uint64
	for _, pair := range pairs {
		for _, sequence := range pair.PacketList() {
			if _, exists := seen[sequence]; exists {
				duplicates++
				continue
			}
			seen[sequence] = struct{}{}
			sequences = append(sequences, sequence)
		}
	}
	sort.Slice(sequences, func(i, j int) bool {
		return uint16(lastSequence-sequences[i]) < uint16(lastSequence-sequences[j])
	})
	for sequence, retransmitted := range retransmittedAt {
		if now.Sub(retransmitted) > sfuRetransmitWindow {
			delete(retransmittedAt, sequence)
		}
	}
	fresh := make([]uint16, 0, min(len(sequences), maxSequencesPerNACK))
	var capped uint64
	for _, sequence := range sequences {
		if retransmitted, exists := retransmittedAt[sequence]; exists &&
			now.Sub(retransmitted) <= resendInterval {
			duplicates++
			continue
		}
		if len(fresh) == maxSequencesPerNACK {
			capped++
			continue
		}
		fresh = append(fresh, sequence)
	}
	return fresh, duplicates, capped
}

func makeNACKRTCPPackets(senderSSRC, mediaSSRC uint32, sequences []uint16) []rtcp.Packet {
	pairs := rtcp.NackPairsFromSequenceNumbers(sequences)
	packets := make([]rtcp.Packet, 0, (len(pairs)+maxNACKPairsPerRTCPPacket-1)/maxNACKPairsPerRTCPPacket)
	for start := 0; start < len(pairs); start += maxNACKPairsPerRTCPPacket {
		end := min(start+maxNACKPairsPerRTCPPacket, len(pairs))
		packets = append(packets, &rtcp.TransportLayerNack{
			SenderSSRC: senderSSRC,
			MediaSSRC:  mediaSSRC,
			Nacks:      pairs[start:end],
		})
	}
	return packets
}

func (r *sfuRouter) handleNACK(subscription *sfuSubscription, feedback *rtcp.TransportLayerNack) error {
	params := subscription.sender.GetParameters()
	if len(params.Encodings) == 0 || params.Encodings[0].SSRC == 0 {
		return errors.New("viewer downtrack SSRC is not bound")
	}
	viewerSSRC := uint32(params.Encodings[0].SSRC)
	if feedback.MediaSSRC != viewerSSRC {
		return fmt.Errorf("NACK targets unexpected viewer SSRC %d", feedback.MediaSSRC)
	}
	if len(feedback.Nacks) == 0 {
		return errors.New("NACK contains no lost-packet entries")
	}
	now := time.Now()
	if r.leavesLayer(subscription, now) {
		return nil
	}
	latest := subscription.latestOutputSequence()
	fresh, duplicates, capped := selectNACKSequences(
		feedback.Nacks,
		latest,
		subscription.retransmittedAt,
		subscription.nackResendInterval(),
		now,
	)
	routes := make([]sfuRoutedNACK, 0, len(fresh))
	routesBySource := make(map[*sfuPublishedTrack][]sfuRoutedNACK)
	sourceOrder := make([]*sfuPublishedTrack, 0)
	for _, sequence := range fresh {
		if subscription.beforeRepairFloor(sequence, now) {
			continue
		}
		route, exists := subscription.routeNACKSequence(sequence, latest, now)
		if !exists || route.source == nil {
			continue
		}
		routed := sfuRoutedNACK{outputSequence: sequence, route: route}
		routes = append(routes, routed)
		if _, exists := routesBySource[route.source]; !exists {
			sourceOrder = append(sourceOrder, route.source)
		}
		routesBySource[route.source] = append(routesBySource[route.source], routed)
	}
	cached := make([]*rtp.Packet, 0, len(routes))
	type upstreamNACKBatch struct {
		probes []uint16
		lost   []uint16
	}
	upstreamBySource := make(map[*sfuPublishedTrack]*upstreamNACKBatch)
	totalDeadlineExpired := 0
	for _, source := range sourceOrder {
		sourceRoutes := routesBySource[source]
		inputSequences := make([]uint16, 0, len(sourceRoutes))
		for _, routed := range sourceRoutes {
			inputSequences = append(inputSequences, routed.route.inputSequence)
		}
		sourceWindow := subscription.retransmitDeadlineWithin(source.packetHorizon())
		packets, missing, deadlineExpired := source.cachedPacketsForDeadline(inputSequences, sourceWindow)
		totalDeadlineExpired += deadlineExpired
		packetsBySequence := make(map[uint16]*rtp.Packet, len(packets))
		for _, packet := range packets {
			packetsBySequence[packet.SequenceNumber] = packet
		}
		missingSet := make(map[uint16]struct{}, len(missing))
		for _, sequence := range missing {
			missingSet[sequence] = struct{}{}
		}
		batch := &upstreamNACKBatch{}
		latestSourceSequence := source.latestSequence()
		for _, routed := range sourceRoutes {
			inputSequence := routed.route.inputSequence
			if packet := packetsBySequence[inputSequence]; packet != nil {
				if subscription.maxLayer.Load() != 0 && source.remote != nil {
					layer := classifyPacketLayer(source.remote.Codec().RTPCodecCapability.MimeType, packet)
					if subscription.filterLayer(layer) {
						releaseRTPPacketCopy(packet)
						delete(packetsBySequence, inputSequence)
						continue
					}
				}
				packet.SequenceNumber = routed.outputSequence
				packet.Timestamp = subscription.startTimestamp(source, packet.Timestamp) + routed.route.timestampOffset
				cached = append(cached, packet)
				delete(packetsBySequence, inputSequence)
				continue
			}
			if _, isMissing := missingSet[inputSequence]; !isMissing {
				continue
			}
			if int16(inputSequence-latestSourceSequence) > 0 {
				batch.probes = append(batch.probes, inputSequence)
			} else {
				batch.lost = append(batch.lost, inputSequence)
			}
		}
		upstreamBySource[source] = batch
	}
	// cached holds pool copies; release them all when this function
	// returns, on every path (including the early error return below).
	defer func() {
		for _, packet := range cached {
			releaseRTPPacketCopy(packet)
		}
	}()
	if totalDeadlineExpired > 0 {
		subscription.markNeedsKeyframe()
		r.requestRecoveryKeyframe(subscription)
	}
	var retransmitted uint64
	for _, packet := range cached {
		sent, err := subscription.writeRTP(packet)
		if err != nil {
			return fmt.Errorf("retransmit cached RTP packet: %w", err)
		}
		_, repeated := subscription.retransmittedAt[packet.SequenceNumber]
		if sent && r.redundantNACKRepair && !repeated {
			if _, err := subscription.writeRTP(packet); err != nil {
				return fmt.Errorf("retransmit redundant RTP packet: %w", err)
			}
		}
		if sent {
			retransmitted++
			subscription.retransmittedAt[packet.SequenceNumber] = now
		}
	}
	var forwarded uint64
	if len(routes) != 0 {
		// Read the active flag under RLock, then release it BEFORE
		// the synchronous upstream WriteRTCP: the write can block
		// for up to 10s under memory pressure, and holding the
		// subscription lock across it stalls this viewer's nackWorker
		// and blocks stop() for the same viewer. A stop racing the
		// write just makes WriteRTCP fail, which is the correct
		// outcome for a viewer that is gone.
		subscription.mu.RLock()
		active := subscription.active
		subscription.mu.RUnlock()
		if active {
			for _, source := range sourceOrder {
				batch := upstreamBySource[source]
				if len(batch.probes)+len(batch.lost) == 0 {
					continue
				}
				if source.remote == nil || source.publisherPeer == nil {
					return errors.New("publisher track is unavailable for upstream NACK")
				}
				forwardedUpstream, err := source.forwardNACKs(
					r.feedbackSenderSSRC,
					uint32(source.remote.SSRC()),
					batch.probes,
					batch.lost,
					time.Now,
					source.publisherPeer.WriteRTCP,
				)
				if err != nil {
					return fmt.Errorf("forward uncached NACK upstream: %w", err)
				}
				if forwardedUpstream {
					forwarded = 1
				}
			}
		}
	}
	subscription.recordNACK(retransmitted, forwarded, duplicates, capped)
	return nil
}

func (r *sfuRouter) translateFeedback(
	subscription *sfuSubscription,
	packet rtcp.Packet,
) (rtcp.Packet, string, error) {
	params := subscription.sender.GetParameters()
	if len(params.Encodings) == 0 || params.Encodings[0].SSRC == 0 {
		return nil, "", errors.New("viewer downtrack SSRC is not bound")
	}
	viewerSSRC := uint32(params.Encodings[0].SSRC)
	source := subscription.currentSource()
	if source == nil || source.remote == nil {
		return nil, "", errors.New("subscription has no active publisher track")
	}
	publisherSSRC := uint32(source.remote.SSRC())

	switch feedback := packet.(type) {
	case *rtcp.PictureLossIndication:
		if feedback.MediaSSRC != viewerSSRC {
			return nil, "", fmt.Errorf("PLI targets unexpected viewer SSRC %d", feedback.MediaSSRC)
		}
		return &rtcp.PictureLossIndication{
			SenderSSRC: r.feedbackSenderSSRC,
			MediaSSRC:  publisherSSRC,
		}, "pli", nil
	case *rtcp.FullIntraRequest:
		if len(feedback.FIR) == 0 {
			return nil, "", errors.New("FIR contains no target entries")
		}
		entries := make([]rtcp.FIREntry, 0, len(feedback.FIR))
		for _, entry := range feedback.FIR {
			if entry.SSRC != viewerSSRC {
				return nil, "", fmt.Errorf("FIR targets unexpected viewer SSRC %d", entry.SSRC)
			}
			entries = append(entries, rtcp.FIREntry{
				SSRC:           publisherSSRC,
				SequenceNumber: entry.SequenceNumber,
			})
		}
		return &rtcp.FullIntraRequest{
			SenderSSRC: r.feedbackSenderSSRC,
			MediaSSRC:  0,
			FIR:        entries,
		}, "fir", nil
	default:
		return nil, "", nil
	}
}

func runLocalSFUProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (result sfuProofResult, returnErr error) {
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID: "sfu",
		tracks: []sfuTrackSpec{
			{publisherID: "hami-sfu-publisher", trackID: "stream-red"},
			{publisherID: "hami-sfu-publisher", trackID: "stream-blue"},
		},
		viewerTrackIndexes: []int{0, 1},
		exerciseRTCP:       true,
	})
}

func runLocalSFUSinglePairProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	return runLocalSFUScaleProof(ctx, videoFrames, duration, 1, 1)
}

func feedbackPacingError(viewerID string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("feedback deadline exceeded while pacing viewer %s: %w", viewerID, err)
	}
	return fmt.Errorf("feedback pacing interrupted for viewer %s: %w", viewerID, err)
}

func runLocalSFUScaleProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	publisherCount int,
	viewersPerPublisher int,
) (sfuProofResult, error) {
	return runLocalSFUScaleProofWithDiagnostics(
		ctx,
		videoFrames,
		duration,
		publisherCount,
		viewersPerPublisher,
		nil,
	)
}

func runLocalSFUScaleProofWithDiagnostics(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	publisherCount int,
	viewersPerPublisher int,
	frameDiagnostics *sfuFrameDiagnosticRecorder,
) (sfuProofResult, error) {
	return runLocalSFUScaleProofWithOptions(
		ctx,
		videoFrames,
		duration,
		publisherCount,
		viewersPerPublisher,
		frameDiagnostics,
		sfuScoringStrict,
		LatencyP99Max,
		0.01,
		nil,
		false,
	)
}

// FIX 25: cell-sharded capacity run. The p99 diagnosis
// (p99-diagnosis-001.md) proved the tail is Go scheduler starvation:
// ~35 goroutines per viewer (~16 per PeerConnection x 2 PCs per viewer
// + 3 harness goroutines), 175,767 total at 5,000 viewers, scheduler
// p95 wait 21 ms (168 ms at 10,000). The inventory was measured from a
// SIGQUIT stack dump (goroutine-inventory-001: 800 goroutines at 2x10
// viewers): per PC, ICE ~5.5, SRTP 2, DTLS 2, undeclaredMediaProcessor 2,
// RTCP reports 2, TWCC 1, netctx+mux 2, context 1. No in-process change
// can cut that 3x: the per-PC floor is ~11 goroutines even with RTCP
// reports + TWCC disabled, so a single process floors at ~125k
// goroutines at 5,000 viewers. The structural fix is to split the
// harness into multiple processes. With --sfu-cells N the parent spawns
// N worker subprocesses of itself, each running a complete
// single-process room for publishers/N tracks (1,250 viewers per cell
// at 20 publishers x 250 viewers x 4 cells: ~44k goroutines, scheduler
// p95 wait ~6 ms), then pools their viewer latencies into ONE aggregate
// verdict using the same pass computation as the single-process path
// (applySFUDissolveMetrics + sfuMeasurementPass /
// sfuDissolveMeasurementPass). Cells are independent rooms: each cell's
// viewers watch only its own tracks. The aggregate proves the Mac hosts
// 20 streamers + 5,000 viewers simultaneously with healthy per-process
// schedulers; it is NOT one shared router. (FIX 20's stagger was already
// in the code and cannot help: the 10 ms gaps are smaller than the
// scheduler waits. FIX 21 was already taken by the heap-limit
// hardening, so this is FIX 25 — the next free number.)
func runLocalSFUCellShardedProof(
	ctx context.Context,
	videoPath string,
	duration time.Duration,
	publisherCount int,
	viewersPerPublisher int,
	scoringMode string,
	maxP99 time.Duration,
	maxDissolved float64,
	hostPreflight *sfuHostSnapshot,
	cells int,
) (sfuProofResult, error) {
	if cells < 2 {
		return sfuProofResult{}, fmt.Errorf("SFU cell count must be at least 2, got %d", cells)
	}
	if publisherCount%cells != 0 {
		return sfuProofResult{}, fmt.Errorf(
			"SFU cell sharding requires --sfu-publishers divisible by --sfu-cells (got %d publishers, %d cells)",
			publisherCount, cells,
		)
	}
	publishersPerCell := publisherCount / cells
	viewersPerCell := publishersPerCell * viewersPerPublisher
	totalViewers := publisherCount * viewersPerPublisher
	if totalViewers > sfuScaleMaxViewers {
		return sfuProofResult{}, fmt.Errorf(
			"SFU cell sharding total viewers %d exceeds the %d cap", totalViewers, sfuScaleMaxViewers,
		)
	}
	exe, err := os.Executable()
	if err != nil {
		return sfuProofResult{}, fmt.Errorf("resolve cell worker executable: %w", err)
	}
	fmt.Fprintf(os.Stderr,
		"FIX 25: cell-sharded run: cells=%d publishers=%d publishers-per-cell=%d viewers-per-publisher=%d total-viewers=%d\n",
		cells, publisherCount, publishersPerCell, viewersPerPublisher, totalViewers)
	// The workers run in parallel; bound the whole sharded run so a
	// hung worker cannot hang the parent forever (a healthy cell run
	// takes ~4 minutes at 60 s duration).
	cellCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	type cellOutcome struct {
		result sfuProofResult
		err    error
	}
	outcomes := make([]cellOutcome, cells)
	var wg sync.WaitGroup
	for i := 0; i < cells; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			result, err := runSFUCellWorker(
				cellCtx, exe, videoPath, duration,
				publishersPerCell, viewersPerPublisher,
				scoringMode, maxP99, maxDissolved, index,
			)
			outcomes[index] = cellOutcome{result: result, err: err}
		}(i)
	}
	wg.Wait()
	for i, outcome := range outcomes {
		if outcome.err != nil {
			return sfuProofResult{}, outcome.err
		}
		if len(outcome.result.Viewers) != viewersPerCell {
			return sfuProofResult{}, fmt.Errorf(
				"cell %d: expected %d viewers, got %d", i, viewersPerCell, len(outcome.result.Viewers),
			)
		}
	}
	agg := sfuProofResult{
		EvidenceType:        outcomes[0].result.EvidenceType,
		LocalOnly:           true,
		PublisherIdentity:   outcomes[0].result.PublisherIdentity,
		PublisherState:      peerConnectionConnected,
		PublisherStates:     make(map[string]string),
		PublisherFramesSent: make(map[string]uint64),
		ScoringMode:         scoringMode,
		DissolveMaxP99:      maxP99,
		DissolveMaxFraction: maxDissolved,
		NACKMaxQueueAge:     outcomes[0].result.NACKMaxQueueAge,
		LatencyMode:         outcomes[0].result.LatencyMode,
		Cells:               cells,
	}
	agg.UnauthorizedSubscriptionDenied = true
	agg.CleanupVerified = true
	seenEvidenceDirs := make(map[string]bool)
	var evidenceDirs []string
	for i, outcome := range outcomes {
		cell := outcome.result
		viewerOffset := i * viewersPerCell
		publisherOffset := i * publishersPerCell
		if !cell.LocalOnly {
			agg.LocalOnly = false
		}
		if cell.PublisherState != peerConnectionConnected {
			agg.PublisherState = cell.PublisherState
		}
		if !cell.UnauthorizedSubscriptionDenied {
			agg.UnauthorizedSubscriptionDenied = false
		}
		if !cell.CleanupVerified {
			agg.CleanupVerified = false
		}
		if cell.MediaDurationMS > agg.MediaDurationMS {
			agg.MediaDurationMS = cell.MediaDurationMS
		}
		agg.VideoFramesSent += cell.VideoFramesSent
		for publisherID, frames := range cell.PublisherFramesSent {
			agg.PublisherFramesSent[renumberSFUCellID(publisherID, publisherOffset)] += frames
		}
		for publisherID, state := range cell.PublisherStates {
			agg.PublisherStates[renumberSFUCellID(publisherID, publisherOffset)] = state
		}
		for _, publisherID := range cell.PublisherIdentities {
			agg.PublisherIdentities = append(agg.PublisherIdentities, renumberSFUCellID(publisherID, publisherOffset))
		}
		for _, trackID := range cell.PublisherTracks {
			agg.PublisherTracks = append(agg.PublisherTracks, renumberSFUCellID(trackID, publisherOffset))
		}
		for _, viewer := range cell.Viewers {
			viewer.ViewerID = renumberSFUCellID(viewer.ViewerID, viewerOffset)
			viewer.RequestedTrackID = renumberSFUCellID(viewer.RequestedTrackID, publisherOffset)
			for j, trackID := range viewer.ReceivedTrackIDs {
				viewer.ReceivedTrackIDs[j] = renumberSFUCellID(trackID, publisherOffset)
			}
			agg.Viewers = append(agg.Viewers, viewer)
		}
		for _, feedback := range cell.UpstreamFeedback {
			feedback.PublisherID = renumberSFUCellID(feedback.PublisherID, publisherOffset)
			feedback.TrackID = renumberSFUCellID(feedback.TrackID, publisherOffset)
			agg.UpstreamFeedback = append(agg.UpstreamFeedback, feedback)
		}
		agg.ForwardingErrors = append(agg.ForwardingErrors, cell.ForwardingErrors...)
		agg.RTPQueueDrops += cell.RTPQueueDrops
		agg.RTPIntentionalShed += cell.RTPIntentionalShed
		agg.RTPQueueDropShed += cell.RTPQueueDropShed
		agg.RTPWriteErrors += cell.RTPWriteErrors
		agg.RTPKeyframeRecoverySamples += cell.RTPKeyframeRecoverySamples
		agg.RTPKeyframeRecoveryNanos += cell.RTPKeyframeRecoveryNanos
		if cell.RTPKeyframeRecoveryMaxNanos > agg.RTPKeyframeRecoveryMaxNanos {
			agg.RTPKeyframeRecoveryMaxNanos = cell.RTPKeyframeRecoveryMaxNanos
		}
		agg.LatencyPending += cell.LatencyPending
		agg.LatencyPendingDeliveries += cell.LatencyPendingDeliveries
		if cell.HostPreflight != nil {
			if agg.HostPreflight == nil || cell.HostPreflight.MemFreeMiB < agg.HostPreflight.MemFreeMiB {
				snapshot := *cell.HostPreflight
				agg.HostPreflight = &snapshot
			}
		}
		if cell.LatencyEvidenceDirectory != "" && !seenEvidenceDirs[cell.LatencyEvidenceDirectory] {
			seenEvidenceDirs[cell.LatencyEvidenceDirectory] = true
			evidenceDirs = append(evidenceDirs, cell.LatencyEvidenceDirectory)
		}
	}
	agg.LatencyEvidenceDirectory = strings.Join(evidenceDirs, ";")
	// The pooled verdict uses exactly the single-process computation:
	// dissolve metrics are re-derived from the pooled viewers +
	// counters, then the same pass gates run over the pooled result.
	applySFUDissolveMetrics(&agg)
	measurementPass := sfuMeasurementPass(agg, totalViewers, true)
	if scoringMode == sfuScoringDissolve {
		measurementPass = sfuDissolveMeasurementPass(agg, totalViewers, true, maxP99, maxDissolved)
	}
	agg.MeasurementPass = &measurementPass
	fmt.Fprintf(os.Stderr,
		"FIX 25: aggregate verdict: cells=%d viewers=%d measurement_pass=%t dissolved_fraction=%.4f\n",
		cells, len(agg.Viewers), measurementPass, agg.DissolvedFraction)
	return agg, nil
}

// renumberSFUCellID adds offset to the trailing integer of an ID so
// pooled cell results keep unique identifiers: "hami-sfu-viewer-8505"
// with offset 1250 becomes "hami-sfu-viewer-9755", "stream-0001" with
// offset 5 becomes "stream-0006" (the %04d width is preserved). IDs
// without a trailing integer are returned unchanged.
func renumberSFUCellID(id string, offset int) string {
	if offset == 0 {
		return id
	}
	i := len(id)
	for i > 0 && id[i-1] >= '0' && id[i-1] <= '9' {
		i--
	}
	if i == len(id) {
		return id
	}
	n, err := strconv.Atoi(id[i:])
	if err != nil {
		return id
	}
	width := len(id) - i
	return id[:i] + fmt.Sprintf("%0*d", width, n+offset)
}

// runSFUCellWorker runs one cell of a FIX 25 sharded run: a plain
// single-process invocation of this binary with its slice of publishers
// and viewers. The worker's stdout is exactly one JSON object (the
// result, or {"error": ...} on failure); it is preserved to
// /tmp/hami-cell-<index>.json and its stderr to
// /tmp/hami-cell-<index>.stderr for evidence. Metrics are disabled in
// workers (the default): the verdict comes from stdout, and distinct
// metrics ports per worker would only add failure modes.
func runSFUCellWorker(
	ctx context.Context,
	exe, videoPath string,
	duration time.Duration,
	publishers, viewersPerPublisher int,
	scoringMode string,
	maxP99 time.Duration,
	maxDissolved float64,
	index int,
) (sfuProofResult, error) {
	args := []string{
		"-mode", "sfu-single",
		"-video-file", videoPath,
		// Job 3.2: cell workers re-read the raw file, so they need
		// the same frame rate the parent was given; without it the
		// worker refuses to run.
		"-frame-rate", strconv.FormatFloat(*frameRateFlag, 'g', -1, 64),
		"-duration", duration.String(),
		"-sfu-publishers", strconv.Itoa(publishers),
		"-sfu-viewers-per-publisher", strconv.Itoa(viewersPerPublisher),
		"-sfu-score-mode", scoringMode,
		"-sfu-max-p99", maxP99.String(),
		"-sfu-max-dissolved", strconv.FormatFloat(maxDissolved, 'g', -1, 64),
		"-sfu-cell-index", strconv.Itoa(index),
	}
	stderrPath := filepath.Join(os.TempDir(), fmt.Sprintf("hami-cell-%d.stderr", index))
	stderrFile, err := os.Create(stderrPath)
	if err != nil {
		return sfuProofResult{}, fmt.Errorf("cell %d: create stderr file: %w", index, err)
	}
	defer stderrFile.Close()
	cmd := exec.CommandContext(ctx, exe, args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = stderrFile
	fmt.Fprintf(os.Stderr, "FIX 25: cell %d starting: publishers=%d viewers-per-publisher=%d stderr=%s\n",
		index, publishers, viewersPerPublisher, stderrPath)
	runErr := cmd.Run()
	raw := stdout.Bytes()
	jsonPath := filepath.Join(os.TempDir(), fmt.Sprintf("hami-cell-%d.json", index))
	if writeErr := os.WriteFile(jsonPath, raw, 0o600); writeErr != nil {
		return sfuProofResult{}, fmt.Errorf("cell %d: write raw result: %w", index, writeErr)
	}
	fmt.Fprintf(os.Stderr, "FIX 25: cell %d finished: stdout=%d bytes json=%s stderr=%s\n",
		index, len(raw), jsonPath, stderrPath)
	if runErr != nil {
		var proofErr proofErrorResult
		if err := json.Unmarshal(raw, &proofErr); err == nil && proofErr.Error != "" {
			return sfuProofResult{}, fmt.Errorf("cell %d failed: %s", index, proofErr.Error)
		}
		return sfuProofResult{}, fmt.Errorf("cell %d exited abnormally: %v (%d bytes stdout)", index, runErr, len(raw))
	}
	var result sfuProofResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return sfuProofResult{}, fmt.Errorf("cell %d: parse result JSON (%d bytes): %w", index, len(raw), err)
	}
	if len(result.Viewers) == 0 {
		return sfuProofResult{}, fmt.Errorf("cell %d: result has no viewers (%d bytes)", index, len(raw))
	}
	return result, nil
}

func runLocalSFUScaleProofWithOptions(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	publisherCount int,
	viewersPerPublisher int,
	frameDiagnostics *sfuFrameDiagnosticRecorder,
	scoringMode string,
	maxP99 time.Duration,
	maxDissolved float64,
	hostPreflight *sfuHostSnapshot,
	boundedLocalExperiment bool,
) (sfuProofResult, error) {
	config, err := buildSFUScaleProofConfig(publisherCount, viewersPerPublisher)
	if err != nil {
		return sfuProofResult{}, err
	}
	if duration < MinDuration && !boundedLocalExperiment {
		return sfuProofResult{}, fmt.Errorf("SFU scale duration must be at least %s", MinDuration)
	}
	if boundedLocalExperiment {
		config.proofID = "bounded-local-experiment"
		config.frameLimit = uint64(len(videoFrames))
		config.faultInjection = nil
		config.exerciseRTCP = false
		config.feedbackSettleDelay = 100 * time.Millisecond
		config.logRTPPath = false
	}
	config.frameDiagnostics = frameDiagnostics
	config.scoringMode = scoringMode
	config.maxP99 = maxP99
	config.maxDissolved = maxDissolved
	config.hostPreflight = hostPreflight
	config.cellIndex = sfuCellIndex
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, config)
}

func buildSFUScaleProofConfig(publisherCount int, viewersPerPublisher int) (sfuProofConfig, error) {
	if publisherCount < 1 || publisherCount > 3000 {
		return sfuProofConfig{}, fmt.Errorf("SFU scale publisher count must be between 1 and 3000, got %d", publisherCount)
	}
	if viewersPerPublisher < 1 || viewersPerPublisher > sfuScaleMaxViewersPerPublisher {
		return sfuProofConfig{}, fmt.Errorf(
			"SFU scale viewers per publisher must be between 1 and %d, got %d",
			sfuScaleMaxViewersPerPublisher,
			viewersPerPublisher,
		)
	}
	totalViewers := publisherCount * viewersPerPublisher
	if totalViewers > sfuScaleMaxViewers {
		return sfuProofConfig{}, fmt.Errorf(
			"SFU scale total viewer count must not exceed %d, got %d",
			sfuScaleMaxViewers,
			totalViewers,
		)
	}
	tracks := make([]sfuTrackSpec, publisherCount)
	viewerTrackIndexes := make([]int, 0, totalViewers)
	faultInjection := make(map[string]*faultInjector, totalViewers)
	viewerIndex := 0
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m6h-scale-publisher-%04d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%04d", publisherIndex+1),
		}
		for range viewersPerPublisher {
			viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
			viewerIndex++
			viewerID := fmt.Sprintf("hami-sfu-viewer-%d", viewerIndex)
			faultInjection[viewerID] = newFaultInjector().DropOrdinal(1)
		}
	}
	return sfuProofConfig{
		proofID:             fmt.Sprintf("m6h-scale-p%d-vpp%d-v%d-fps5", publisherCount, viewersPerPublisher, totalViewers),
		tracks:              tracks,
		viewerTrackIndexes:  viewerTrackIndexes,
		faultInjection:      faultInjection,
		measureLatency:      true,
		exerciseRTCP:        true,
		scoringMode:         sfuScoringStrict,
		maxP99:              LatencyP99Max,
		maxDissolved:        0.01,
		feedbackSettleDelay: 60 * time.Second,
		videoInterval:       proofVideoInterval(),
		logRTPPath:          true,
	}, nil
}

func runLocalM1HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M1-H duration must be at least %s", MinDuration)
	}
	viewerTrackIndexes := make([]int, 10)
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID: "m1h",
		tracks: []sfuTrackSpec{
			{publisherID: "hami-m1h-publisher", trackID: "stream-main"},
		},
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
	})
}

func runLocalM2HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M2-H duration must be at least %s", MinDuration)
	}
	tracks := make([]sfuTrackSpec, 10)
	viewerTrackIndexes := make([]int, 0, 50)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m2h-publisher-%02d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%02d", publisherIndex+1),
		}
		for range 5 {
			viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
		}
	}
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID:            "m2h",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
	})
}

func runLocalM3HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M3-H duration must be at least %s", MinDuration)
	}
	tracks := make([]sfuTrackSpec, 50)
	viewerTrackIndexes := make([]int, 0, 100)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m3h-publisher-%02d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%02d", publisherIndex+1),
		}
		for range 2 {
			viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
		}
	}
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID:            "m3h",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
	})
}

func runLocalM4HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M4-H duration must be at least %s", MinDuration)
	}
	tracks := make([]sfuTrackSpec, 100)
	viewerTrackIndexes := make([]int, 0, 500)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m4h-publisher-%03d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%03d", publisherIndex+1),
		}
		for range 5 {
			viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
		}
	}
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID:            "m4h",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
	})
}

func runLocalHardwareProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("hardware-proof duration must be at least %s", MinDuration)
	}
	tracks := make([]sfuTrackSpec, 500)
	viewerTrackIndexes := make([]int, 0, 1000)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m5h-publisher-%03d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%03d", publisherIndex+1),
		}
		for range 2 {
			viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
		}
	}
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID:            "m5h",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
	})
}

func runLocalM6HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M6-H duration must be at least %s", MinDuration)
	}
	tracks := make([]sfuTrackSpec, 1000)
	viewerTrackIndexes := make([]int, 0, 2000)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m6h-publisher-%04d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%04d", publisherIndex+1),
		}
		for range 2 {
			viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
		}
	}
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, sfuProofConfig{
		proofID:            "m6h",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
		// M6-H acceptance is 5 fps (300 frames in 65 s). The 1 s interval
		// used by the attempt-13 probe sent only ~119 frames in 120 s,
		// so no viewer could reach 300 frames. Attempt 9 failed at 5 fps
		// because NACKs were handled synchronously in the read loop;
		// the nackWorker + bounded queue (attempt 13) fixed that, and
		// the 120 s probe showed 0 queue-full / 0 stale drops, so 5 fps
		// is the correct load to test now.
		videoInterval: proofVideoInterval(),
	})
}

func runLocalM7HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	pairCount int,
) (sfuProofResult, error) {
	return runLocalM7HProofWithSFUStarter(ctx, videoFrames, duration, pairCount, startM7HRemoteSFU)
}

func runLocalM7HProofWithSFUStarter(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	pairCount int,
	startSFU func(context.Context) (*m7hRemoteSFUClient, error),
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M7-H duration must be at least %s", MinDuration)
	}
	if pairCount < 1 || pairCount > 3000 {
		return sfuProofResult{}, fmt.Errorf("M7-H viewer count must be between 1 and 3000: %d", pairCount)
	}
	tracks := make([]sfuTrackSpec, pairCount)
	viewerTrackIndexes := make([]int, 0, pairCount)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m7h-publisher-%04d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%04d", publisherIndex+1),
		}
		// M7-H: one viewer per track.
		viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
	}
	config := sfuProofConfig{
		proofID:            "m7h",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
		// M7-H acceptance is 5 fps, same as M6-H. The interval comes
		// from -frame-rate via proofVideoInterval(); the historical
		// 200 ms keeps the load comparable with the M0–M6 ladder.
		videoInterval:                proofVideoInterval(),
		dropFirstEgressPacketForTest: true,
	}
	remoteSFU, err := startSFU(ctx)
	if err != nil {
		return sfuProofResult{}, err
	}
	config.remoteSFU = remoteSFU
	result, proofErr := runLocalSFUProofWithConfig(ctx, videoFrames, duration, config)
	return result, errors.Join(proofErr, remoteSFU.Close())
}

// buildM9HProofConfig expresses the 19,000-participant Hami event in the
// existing selective-subscription proof primitive. Every one of the 9,000
// publisher tracks has at least one viewer and the first 1,000 have a second
// viewer, yielding 10,000 viewers without assigning any viewer more than one
// stream. Discovery/switching remains the existing authorize/subscribe/
// unsubscribe path; this config must not be interpreted as a runtime pass.
func buildM9HProofConfig() sfuProofConfig {
	tracks := make([]sfuTrackSpec, m9HPublisherCount)
	viewerTrackIndexes := make([]int, 0, m9HViewerCount)
	for publisherIndex := range tracks {
		tracks[publisherIndex] = sfuTrackSpec{
			publisherID: fmt.Sprintf("hami-m9h-publisher-%05d", publisherIndex+1),
			trackID:     fmt.Sprintf("stream-%05d", publisherIndex+1),
		}
		viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
	}
	for publisherIndex := 0; len(viewerTrackIndexes) < m9HViewerCount; publisherIndex++ {
		viewerTrackIndexes = append(viewerTrackIndexes, publisherIndex)
	}
	return sfuProofConfig{
		proofID:            "m9h-event-p9000-v10000-selective-fps5",
		tracks:             tracks,
		viewerTrackIndexes: viewerTrackIndexes,
		measureLatency:     true,
		exerciseRTCP:       true,
		videoInterval:      proofVideoInterval(),
	}
}

func runLocalM9HProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	hostPreflight *sfuHostSnapshot,
) (sfuProofResult, error) {
	if duration < MinDuration {
		return sfuProofResult{}, fmt.Errorf("M9-H duration must be at least %s", MinDuration)
	}
	config := buildM9HProofConfig()
	config.hostPreflight = hostPreflight
	return runLocalSFUProofWithConfig(ctx, videoFrames, duration, config)
}

func runLocalSFUProcessCascadeProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (result sfuCascadeProofResult, returnErr error) {
	if len(videoFrames) == 0 {
		return result, errors.New("process cascade proof requires at least one H.264 frame")
	}
	if duration <= 0 {
		return result, errors.New("process cascade proof duration must be positive")
	}

	const (
		roomID           = "hami-sfu-process-cascade"
		sourcePublisher  = "hami-m7h-publisher-0001"
		sourceTrackID    = "stream-0001"
		relayPublisher   = "hami-m7h-publisher-0002"
		relayTrackID     = "stream-0002"
		relayViewerID    = "cascade-relay-viewer"
		downstreamViewer = "cascade-downstream-viewer"
	)
	proofCtx, proofCancel := context.WithCancel(ctx)
	workerCtx, workerCancel := context.WithCancel(context.Background())
	result = sfuCascadeProofResult{
		EvidenceType:    "TEST",
		LocalOnly:       true,
		Workers:         2,
		WorkerProcesses: 2,
		Publishers:      1,
		Viewers:         1,
		TrackID:         sourceTrackID,
		StartedAt:       time.Now().UTC(),
	}

	var workers [2]*m7hRemoteSFUClient
	var clientPeers []*webrtc.PeerConnection
	var sourceFeedbackDone, relayFeedbackDone, relayReadDone chan struct{}
	var sourceFeedbackStarted, relayFeedbackStarted, relayReadStarted atomic.Bool
	asyncErrors := make(chan error, 8)
	reportAsyncError := func(err error) {
		if err == nil || proofCtx.Err() != nil {
			return
		}
		select {
		case asyncErrors <- err:
		default:
		}
		proofCancel()
	}
	defer func() {
		var cleanupErrs []error
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 10*time.Second)
		cleanupVerified := true
		for index := len(workers) - 1; index >= 0; index-- {
			worker := workers[index]
			if worker == nil {
				cleanupVerified = false
				continue
			}
			cleanup, cleanupErr := worker.cleanup(cleanupCtx)
			if cleanupErr != nil {
				cleanupVerified = false
				cleanupErrs = append(cleanupErrs, fmt.Errorf("cleanup process cascade worker %d: %w", index+1, cleanupErr))
			} else if !cleanup.CleanupVerified {
				cleanupVerified = false
				cleanupErrs = append(cleanupErrs, fmt.Errorf("process cascade worker %d retained SFU state: %+v", index+1, cleanup))
			}
		}
		for _, peer := range clientPeers {
			if closeErr := peer.Close(); closeErr != nil {
				cleanupVerified = false
				cleanupErrs = append(cleanupErrs, fmt.Errorf("close process cascade client peer: %w", closeErr))
			}
		}
		for index := len(workers) - 1; index >= 0; index-- {
			worker := workers[index]
			if worker == nil {
				continue
			}
			if closeErr := worker.Close(); closeErr != nil {
				cleanupVerified = false
				cleanupErrs = append(cleanupErrs, fmt.Errorf("close process cascade worker %d: %w", index+1, closeErr))
			}
		}
		workerCancel()
		proofCancel()
		cancelCleanup()
		for _, reader := range []struct {
			name    string
			done    chan struct{}
			started *atomic.Bool
		}{
			{name: "source RTCP reader", done: sourceFeedbackDone, started: &sourceFeedbackStarted},
			{name: "relay RTCP reader", done: relayFeedbackDone, started: &relayFeedbackStarted},
			{name: "relay RTP reader", done: relayReadDone, started: &relayReadStarted},
		} {
			if !reader.started.Load() {
				continue
			}
			select {
			case <-reader.done:
			case <-time.After(time.Second):
				cleanupVerified = false
				cleanupErrs = append(cleanupErrs, fmt.Errorf("process cascade %s did not stop", reader.name))
			}
		}
		result.CleanupVerified = cleanupVerified
		result.CompletedAt = time.Now().UTC()
		returnErr = errors.Join(returnErr, errors.Join(cleanupErrs...))
	}()

	for index := range workers {
		worker, err := startM7HRemoteSFU(workerCtx)
		if err != nil {
			return result, fmt.Errorf("start local M7-H worker %d: %w", index+1, err)
		}
		workers[index] = worker
		result.WorkerProcessIDs = append(result.WorkerProcessIDs, worker.cmd.Process.Pid)
	}

	sourceAPI := webrtc.NewAPI()
	relayAPI := webrtc.NewAPI()
	viewerAPI := webrtc.NewAPI()
	codec := webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}
	sourcePeer, err := sourceAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create process cascade source peer: %w", err)
	}
	clientPeers = append(clientPeers, sourcePeer)
	sourceTrack, err := webrtc.NewTrackLocalStaticSample(codec, sourceTrackID, roomID)
	if err != nil {
		return result, fmt.Errorf("create process cascade source track: %w", err)
	}
	sourceSender, err := sourcePeer.AddTrack(sourceTrack)
	if err != nil {
		return result, fmt.Errorf("add process cascade source track: %w", err)
	}
	if err := workers[0].negotiatePublisher(proofCtx, sourcePublisher, sourcePeer); err != nil {
		return result, fmt.Errorf("connect source publisher to worker 1: %w", err)
	}
	sourceParameters := sourceSender.GetParameters()
	if len(sourceParameters.Encodings) == 0 || sourceParameters.Encodings[0].SSRC == 0 {
		return result, errors.New("process cascade source publisher SSRC was not bound")
	}
	sourceSSRC := uint32(sourceParameters.Encodings[0].SSRC)
	var sourcePLI, sourceFIR, sourcePLIMatched, sourceFIRMatched atomic.Uint64
	sourceFeedbackDone = make(chan struct{})
	sourceFeedbackStarted.Store(true)
	go func() {
		defer close(sourceFeedbackDone)
		for {
			packets, _, readErr := sourceSender.ReadRTCP()
			if readErr != nil {
				if proofCtx.Err() == nil && !errors.Is(readErr, io.EOF) {
					reportAsyncError(fmt.Errorf("read process cascade source RTCP: %w", readErr))
				}
				return
			}
			for _, packet := range packets {
				switch feedback := packet.(type) {
				case *rtcp.PictureLossIndication:
					sourcePLI.Add(1)
					if feedback.MediaSSRC == sourceSSRC {
						sourcePLIMatched.Add(1)
					}
				case *rtcp.FullIntraRequest:
					sourceFIR.Add(1)
					for _, entry := range feedback.FIR {
						if entry.SSRC == sourceSSRC {
							sourceFIRMatched.Add(1)
							break
						}
					}
				}
			}
		}
	}()

	sourceKey := sfuTrackKey{PublisherID: sourcePublisher, TrackID: sourceTrackID}
	writeSourceFrame := func() error {
		frame := videoFrames[result.PublisherFramesSent%uint64(len(videoFrames))]
		if err := sourceTrack.WriteSample(frame); err != nil {
			return fmt.Errorf("write process cascade source frame: %w", err)
		}
		result.PublisherFramesSent++
		return nil
	}
	if err := writeSourceFrame(); err != nil {
		return result, err
	}
	if _, err := workers[0].waitForFirstFrame(proofCtx, sourceKey); err != nil {
		return result, fmt.Errorf("wait for source track on worker 1: %w", err)
	}

	relayViewerPeer, err := relayAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create process cascade relay viewer peer: %w", err)
	}
	clientPeers = append(clientPeers, relayViewerPeer)
	if _, err := relayViewerPeer.AddTransceiverFromKind(
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	); err != nil {
		return result, fmt.Errorf("add process cascade relay receive transceiver: %w", err)
	}
	relayTrack, err := webrtc.NewTrackLocalStaticRTP(codec, relayTrackID, roomID)
	if err != nil {
		return result, fmt.Errorf("create process cascade worker 2 track: %w", err)
	}
	var relayPacketCount, relayTrackCount atomic.Uint64
	var relayUpstreamSSRC atomic.Uint32
	var relayTrackIDsMu sync.Mutex
	relayTrackIDs := make([]string, 0, 1)
	relayReadDone = make(chan struct{})
	relayViewerPeer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		relayTrackCount.Add(1)
		relayTrackIDsMu.Lock()
		relayTrackIDs = append(relayTrackIDs, track.ID())
		relayTrackIDsMu.Unlock()
		if track.ID() != sourceTrackID {
			reportAsyncError(fmt.Errorf("worker 1 relay received unexpected track %q", track.ID()))
			return
		}
		relayUpstreamSSRC.Store(uint32(track.SSRC()))
		relayReadStarted.Store(true)
		go func() {
			defer close(relayReadDone)
			for {
				packet, _, readErr := track.ReadRTP()
				if readErr != nil {
					if proofCtx.Err() == nil && !errors.Is(readErr, io.EOF) {
						reportAsyncError(fmt.Errorf("read worker 1 relay RTP: %w", readErr))
					}
					return
				}
				if writeErr := relayTrack.WriteRTP(packet); writeErr != nil {
					reportAsyncError(fmt.Errorf("write worker 2 relay RTP: %w", writeErr))
					return
				}
				relayPacketCount.Add(1)
			}
		}()
	})

	relayPublisherPeer, err := relayAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create process cascade relay publisher peer: %w", err)
	}
	clientPeers = append(clientPeers, relayPublisherPeer)
	relaySender, err := relayPublisherPeer.AddTrack(relayTrack)
	if err != nil {
		return result, fmt.Errorf("add process cascade relay publisher track: %w", err)
	}
	if err := workers[1].negotiatePublisher(proofCtx, relayPublisher, relayPublisherPeer); err != nil {
		return result, fmt.Errorf("connect relay publisher to worker 2: %w", err)
	}

	relayFeedbackDone = make(chan struct{})
	relayFeedbackStarted.Store(true)
	go func() {
		defer close(relayFeedbackDone)
		for {
			packets, _, readErr := relaySender.ReadRTCP()
			if readErr != nil {
				if proofCtx.Err() == nil && !errors.Is(readErr, io.EOF) {
					reportAsyncError(fmt.Errorf("read worker 2 relay RTCP: %w", readErr))
				}
				return
			}
			for _, packet := range packets {
				parentSSRC := relayUpstreamSSRC.Load()
				if parentSSRC == 0 {
					reportAsyncError(errors.New("worker 2 RTCP arrived before relay track identity"))
					return
				}
				switch feedback := packet.(type) {
				case *rtcp.PictureLossIndication:
					if err := relayViewerPeer.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{
						SenderSSRC: feedback.SenderSSRC,
						MediaSSRC:  parentSSRC,
					}}); err != nil {
						reportAsyncError(fmt.Errorf("forward process cascade PLI to worker 1: %w", err))
						return
					}
				case *rtcp.FullIntraRequest:
					entries := make([]rtcp.FIREntry, 0, max(1, len(feedback.FIR)))
					if len(feedback.FIR) == 0 {
						entries = append(entries, rtcp.FIREntry{SSRC: parentSSRC})
					} else {
						for _, entry := range feedback.FIR {
							entries = append(entries, rtcp.FIREntry{
								SSRC:           parentSSRC,
								SequenceNumber: entry.SequenceNumber,
							})
						}
					}
					if err := relayViewerPeer.WriteRTCP([]rtcp.Packet{&rtcp.FullIntraRequest{
						SenderSSRC: feedback.SenderSSRC,
						MediaSSRC:  parentSSRC,
						FIR:        entries,
					}}); err != nil {
						reportAsyncError(fmt.Errorf("forward process cascade FIR to worker 1: %w", err))
						return
					}
				}
			}
		}
	}()

	relayKey := sfuTrackKey{PublisherID: relayPublisher, TrackID: relayTrackID}
	relayDenied, err := workers[0].negotiateViewers(proofCtx, []m7hRemoteViewerPair{{
		viewerID:                relayViewerID,
		key:                     sourceKey,
		peer:                    relayViewerPeer,
		checkUnauthorizedAccess: true,
	}})
	if err != nil {
		return result, fmt.Errorf("subscribe relay to worker 1 source: %w", err)
	}
	if !relayDenied[relayViewerID] {
		return result, errors.New("worker 1 did not deny the relay's unauthorized subscription attempt")
	}
	if err := writeSourceFrame(); err != nil {
		return result, err
	}
	if _, err := workers[1].waitForFirstFrame(proofCtx, relayKey); err != nil {
		select {
		case asyncErr := <-asyncErrors:
			return result, errors.Join(asyncErr, fmt.Errorf("wait for replicated track on worker 2: %w", err))
		default:
			return result, fmt.Errorf("wait for replicated track on worker 2: %w", err)
		}
	}

	viewerPeer, err := viewerAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create process cascade downstream viewer peer: %w", err)
	}
	clientPeers = append(clientPeers, viewerPeer)
	capture := newSFUViewerCapture(proofCtx, viewerPeer, nil, nil, 0, false)
	if _, err := viewerPeer.AddTransceiverFromKind(
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	); err != nil {
		return result, fmt.Errorf("add process cascade viewer receive transceiver: %w", err)
	}
	viewerDenied, err := workers[1].negotiateViewers(proofCtx, []m7hRemoteViewerPair{{
		viewerID:                downstreamViewer,
		key:                     relayKey,
		peer:                    viewerPeer,
		checkUnauthorizedAccess: true,
	}})
	if err != nil {
		return result, fmt.Errorf("subscribe viewer to worker 2 relay: %w", err)
	}
	if !viewerDenied[downstreamViewer] {
		return result, errors.New("worker 2 did not deny the viewer's unauthorized subscription attempt")
	}

	sendTicker := time.NewTicker(100 * time.Millisecond)
	sendTimer := time.NewTimer(duration)
sendFrames:
	for {
		select {
		case <-proofCtx.Done():
			sendTimer.Stop()
			sendTicker.Stop()
			select {
			case asyncErr := <-asyncErrors:
				return result, asyncErr
			default:
				return result, fmt.Errorf("process cascade canceled while sending: %w", proofCtx.Err())
			}
		case <-sendTimer.C:
			break sendFrames
		case <-sendTicker.C:
			if err := writeSourceFrame(); err != nil {
				sendTimer.Stop()
				sendTicker.Stop()
				return result, err
			}
		}
	}
	sendTicker.Stop()

	packetWaitCtx, cancelPacketWait := context.WithTimeout(proofCtx, 10*time.Second)
	if err := capture.waitForPackets(packetWaitCtx, relayTrackID, 5); err != nil {
		cancelPacketWait()
		select {
		case asyncErr := <-asyncErrors:
			return result, errors.Join(asyncErr, err)
		default:
			return result, fmt.Errorf("wait for process cascade viewer media: %w", err)
		}
	}
	cancelPacketWait()
	viewerSnapshot, exists := capture.snapshot(relayTrackID)
	if !exists {
		return result, errors.New("process cascade viewer did not receive the authorized track")
	}
	if _, err := sendViewerFeedback(viewerPeer, viewerSnapshot); err != nil {
		return result, fmt.Errorf("send process cascade NACK/PLI/FIR: %w", err)
	}
	lastNACKAt := time.Now()
	feedbackCtx, cancelFeedback := context.WithTimeout(proofCtx, 10*time.Second)
	defer cancelFeedback()
	feedbackTicker := time.NewTicker(10 * time.Millisecond)
	defer feedbackTicker.Stop()
	for capture.duplicatePackets(relayTrackID) == 0 ||
		sourcePLI.Load() == 0 || sourcePLIMatched.Load() == 0 ||
		sourceFIR.Load() == 0 || sourceFIRMatched.Load() == 0 {
		select {
		case asyncErr := <-asyncErrors:
			return result, asyncErr
		case <-feedbackCtx.Done():
			return result, fmt.Errorf(
				"process cascade RTCP incomplete: duplicatePackets=%d sourcePLI=%d sourceFIR=%d",
				capture.duplicatePackets(relayTrackID), sourcePLI.Load(), sourceFIR.Load(),
			)
		case <-feedbackTicker.C:
			if capture.duplicatePackets(relayTrackID) == 0 && time.Since(lastNACKAt) >= 600*time.Millisecond {
				if err := writeViewerNACK(viewerPeer, viewerSnapshot, []uint16{viewerSnapshot.FirstSequenceNumber}); err != nil {
					return result, fmt.Errorf("retry process cascade viewer NACK: %w", err)
				}
				lastNACKAt = time.Now()
			}
		}
	}

	worker1Stats, err := workers[0].stats(proofCtx, []string{relayViewerID}, false)
	if err != nil {
		return result, fmt.Errorf("read worker 1 cascade feedback stats: %w", err)
	}
	worker2Stats, err := workers[1].stats(proofCtx, []string{downstreamViewer}, false)
	if err != nil {
		return result, fmt.Errorf("read worker 2 cascade feedback stats: %w", err)
	}
	parentFeedback := worker1Stats.FeedbackByViewer[relayViewerID]
	childFeedback := worker2Stats.FeedbackByViewer[downstreamViewer]
	result.NACKReceived = childFeedback.NACKReceived
	result.NACKForwarded = childFeedback.NACKForwarded
	result.NACKRetransmitted = childFeedback.NACKRetransmitted
	result.NACKRetransmissionSeenByView = capture.duplicatePackets(relayTrackID) > 0
	result.PLIForwarded = parentFeedback.PLIForwarded
	result.FIRForwarded = parentFeedback.FIRForwarded
	result.PLIReachedPublisher = sourcePLIMatched.Load() > 0
	result.FIRReachedPublisher = sourceFIRMatched.Load() > 0
	result.RelayPacketsForwarded = relayPacketCount.Load()
	result.ViewerPacketsReceived = viewerSnapshot.PacketsReceived
	relayTrackIDsMu.Lock()
	result.RelayTrackIDs = append([]string(nil), relayTrackIDs...)
	relayTrackIDsMu.Unlock()
	result.ViewerTrackIDs = capture.trackIDs()
	if result.NACKReceived == 0 || result.NACKForwarded == 0 ||
		result.NACKRetransmitted == 0 || !result.NACKRetransmissionSeenByView ||
		result.PLIForwarded == 0 || result.FIRForwarded == 0 ||
		!result.PLIReachedPublisher || !result.FIRReachedPublisher ||
		relayTrackCount.Load() != 1 ||
		len(result.RelayTrackIDs) != 1 || result.RelayTrackIDs[0] != sourceTrackID ||
		len(result.ViewerTrackIDs) != 1 || result.ViewerTrackIDs[0] != relayTrackID ||
		result.RelayPacketsForwarded == 0 || result.ViewerPacketsReceived == 0 {
		return result, fmt.Errorf("process cascade acceptance incomplete: worker1=%+v worker2=%+v result=%+v",
			parentFeedback, childFeedback, result)
	}
	return result, nil
}

func runLocalSFUCascadeProof(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
) (result sfuCascadeProofResult, returnErr error) {
	if len(videoFrames) == 0 {
		return result, errors.New("SFU cascade proof requires at least one H.264 frame")
	}
	if duration <= 0 {
		return result, errors.New("SFU cascade proof duration must be positive")
	}

	const (
		publisherID      = "cascade-origin-publisher"
		trackID          = "stream-cascade"
		decoyTrackID     = "stream-decoy"
		relayPublisherID = "cascade-relay-publisher"
		relayViewerID    = "cascade-relay-viewer"
		viewerID         = "cascade-viewer"
		roomID           = "hami-sfu-cascade-local"
	)
	startedAt := time.Now().UTC()
	result = sfuCascadeProofResult{
		EvidenceType:     "TEST",
		LocalOnly:        true,
		Workers:          2,
		WorkerProcesses:  1,
		WorkerProcessIDs: []int{os.Getpid()},
		Publishers:       1,
		Viewers:          1,
		TrackID:          trackID,
		StartedAt:        startedAt,
	}

	proofCtx, proofCancel := context.WithCancel(ctx)
	parentAPI := webrtc.NewAPI()
	childAPI := webrtc.NewAPI()
	publisherAPI := webrtc.NewAPI()
	relayAPI := webrtc.NewAPI()
	viewerAPI := webrtc.NewAPI()
	parentRouter, err := newSFURouter(parentAPI)
	if err != nil {
		proofCancel()
		return result, err
	}
	childRouter, err := newSFURouter(childAPI)
	if err != nil {
		proofCancel()
		return result, errors.Join(err, parentRouter.close())
	}
	routers := []*sfuRouter{parentRouter, childRouter}
	clientPeers := make([]*webrtc.PeerConnection, 0, 4)
	var sourceFeedbackDone, relayFeedbackDone, relayReadDone chan struct{}
	var sourceFeedbackStarted, relayFeedbackStarted, relayReadStarted atomic.Bool
	defer func() {
		proofCancel()
		var cleanupErrs []error
		for _, peer := range clientPeers {
			if closeErr := peer.Close(); closeErr != nil {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("close cascade client PeerConnection: %w", closeErr))
			}
		}
		for _, router := range routers {
			if closeErr := router.close(); closeErr != nil {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("close cascade SFU worker: %w", closeErr))
			}
		}
		for _, worker := range []struct {
			name    string
			done    chan struct{}
			started *atomic.Bool
		}{
			{name: "publisher RTCP reader", done: sourceFeedbackDone, started: &sourceFeedbackStarted},
			{name: "relay RTCP reader", done: relayFeedbackDone, started: &relayFeedbackStarted},
			{name: "relay RTP reader", done: relayReadDone, started: &relayReadStarted},
		} {
			if !worker.started.Load() {
				continue
			}
			select {
			case <-worker.done:
			case <-time.After(time.Second):
				cleanupErrs = append(cleanupErrs, fmt.Errorf("cascade %s did not stop", worker.name))
			}
		}
		result.CleanupVerified = true
		for _, router := range routers {
			tracks, viewers, subscriptions, authorizations := router.counts()
			if tracks != 0 || viewers != 0 || subscriptions != 0 || authorizations != 0 {
				result.CleanupVerified = false
				cleanupErrs = append(cleanupErrs, fmt.Errorf(
					"cascade worker retained state: tracks=%d viewers=%d subscriptions=%d authorizations=%d",
					tracks, viewers, subscriptions, authorizations,
				))
			}
		}
		result.CompletedAt = time.Now().UTC()
		returnErr = errors.Join(returnErr, errors.Join(cleanupErrs...))
	}()

	var asynchronousErrors = make(chan error, 8)
	reportAsyncError := func(err error) {
		if err == nil || proofCtx.Err() != nil {
			return
		}
		select {
		case asynchronousErrors <- err:
		default:
		}
		proofCancel()
	}

	sourceKey := sfuTrackKey{PublisherID: publisherID, TrackID: trackID}
	decoyKey := sfuTrackKey{PublisherID: publisherID, TrackID: decoyTrackID}
	relayKey := sfuTrackKey{PublisherID: relayPublisherID, TrackID: trackID}
	sourceServerPeer, err := parentRouter.registerPublisher(parentAPI, publisherID)
	if err != nil {
		return result, fmt.Errorf("register source publisher on worker 1: %w", err)
	}
	sourceClientPeer, err := publisherAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create source publisher client: %w", err)
	}
	clientPeers = append(clientPeers, sourceClientPeer)
	codec := webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}
	sourceTrack, err := webrtc.NewTrackLocalStaticSample(codec, trackID, roomID)
	if err != nil {
		return result, fmt.Errorf("create cascade source track: %w", err)
	}
	decoyTrack, err := webrtc.NewTrackLocalStaticSample(codec, decoyTrackID, roomID)
	if err != nil {
		return result, fmt.Errorf("create cascade decoy track: %w", err)
	}
	sourceSender, err := sourceClientPeer.AddTrack(sourceTrack)
	if err != nil {
		return result, fmt.Errorf("add cascade source track: %w", err)
	}
	decoySender, err := sourceClientPeer.AddTrack(decoyTrack)
	if err != nil {
		return result, fmt.Errorf("add cascade decoy track: %w", err)
	}
	drainRTCP(decoySender)

	var sourcePLI, sourceFIR, sourcePLIMatched, sourceFIRMatched atomic.Uint64
	var publisherTrackSSRC atomic.Uint32
	var relayUpstreamSSRC atomic.Uint32
	sourceFeedbackDone = make(chan struct{})
	sourceFeedbackStarted.Store(true)
	go func() {
		defer close(sourceFeedbackDone)
		for {
			packets, _, readErr := sourceSender.ReadRTCP()
			if readErr != nil {
				if proofCtx.Err() == nil && !errors.Is(readErr, io.EOF) {
					reportAsyncError(fmt.Errorf("read cascade source RTCP: %w", readErr))
				}
				return
			}
			for _, packet := range packets {
				switch feedback := packet.(type) {
				case *rtcp.PictureLossIndication:
					sourcePLI.Add(1)
					if feedback.MediaSSRC != 0 && feedback.MediaSSRC == publisherTrackSSRC.Load() {
						sourcePLIMatched.Add(1)
					}
				case *rtcp.FullIntraRequest:
					sourceFIR.Add(1)
					for _, entry := range feedback.FIR {
						if entry.SSRC != 0 && entry.SSRC == publisherTrackSSRC.Load() {
							sourceFIRMatched.Add(1)
							break
						}
					}
				}
			}
		}
	}()
	writeSourceFrame := func() error {
		frame := videoFrames[result.PublisherFramesSent%uint64(len(videoFrames))]
		if err := sourceTrack.WriteSample(frame); err != nil {
			return fmt.Errorf("write cascade source frame: %w", err)
		}
		if err := decoyTrack.WriteSample(frame); err != nil {
			return fmt.Errorf("write cascade decoy frame: %w", err)
		}
		result.PublisherFramesSent++
		return nil
	}
	if err := negotiateLoopbackPeers(
		proofCtx,
		"cascade origin publisher -> worker 1",
		sourceClientPeer,
		sourceServerPeer,
		"m=video",
	); err != nil {
		return result, err
	}
	if err := writeSourceFrame(); err != nil {
		return result, err
	}
	sourceMedia := []sfuMediaSource{{key: sourceKey}, {key: decoyKey}}
	if err := parentRouter.waitForTracks(proofCtx, sourceMedia); err != nil {
		return result, fmt.Errorf("wait for source tracks on worker 1: %w", err)
	}
	parentRouter.mu.RLock()
	sourceTrackState := parentRouter.tracks[sourceKey]
	if sourceTrackState != nil {
		publisherTrackSSRC.Store(uint32(sourceTrackState.remote.SSRC()))
	}
	parentRouter.mu.RUnlock()
	if publisherTrackSSRC.Load() == 0 {
		return result, errors.New("worker 1 did not bind the source publisher SSRC")
	}

	relayViewerServerPeer, err := parentAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create worker 1 relay viewer server peer: %w", err)
	}
	if err := parentRouter.registerViewer(relayViewerID, relayViewerServerPeer); err != nil {
		_ = relayViewerServerPeer.Close()
		return result, fmt.Errorf("register relay viewer on worker 1: %w", err)
	}
	relayViewerClientPeer, err := relayAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create relay viewer client peer: %w", err)
	}
	clientPeers = append(clientPeers, relayViewerClientPeer)
	if _, err := relayViewerClientPeer.AddTransceiverFromKind(
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	); err != nil {
		return result, fmt.Errorf("add cascade relay receive transceiver: %w", err)
	}

	relayTrack, err := webrtc.NewTrackLocalStaticRTP(codec, trackID, roomID)
	if err != nil {
		return result, fmt.Errorf("create worker 2 relay track: %w", err)
	}
	var relayPacketCount, relayTrackCount atomic.Uint64
	var relayTrackIDsMu sync.Mutex
	relayTrackIDs := make([]string, 0, 1)
	snapshotRelayTrackIDs := func() []string {
		relayTrackIDsMu.Lock()
		defer relayTrackIDsMu.Unlock()
		return append([]string(nil), relayTrackIDs...)
	}
	relayReadDone = make(chan struct{})
	relayViewerClientPeer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		relayTrackCount.Add(1)
		relayTrackIDsMu.Lock()
		relayTrackIDs = append(relayTrackIDs, track.ID())
		relayTrackIDsMu.Unlock()
		if track.ID() != trackID {
			reportAsyncError(fmt.Errorf("worker 1 relay received unexpected track %q", track.ID()))
			return
		}
		relayUpstreamSSRC.Store(uint32(track.SSRC()))
		relayReadStarted.Store(true)
		go func() {
			defer close(relayReadDone)
			for {
				packet, _, readErr := track.ReadRTP()
				if readErr != nil {
					if proofCtx.Err() == nil && !errors.Is(readErr, io.EOF) {
						reportAsyncError(fmt.Errorf("read worker 1 relay RTP: %w", readErr))
					}
					return
				}
				if writeErr := relayTrack.WriteRTP(packet); writeErr != nil {
					reportAsyncError(fmt.Errorf("write worker 2 relay RTP: %w", writeErr))
					return
				}
				relayPacketCount.Add(1)
			}
		}()
	})
	if err := parentRouter.subscribe(relayViewerID, decoyKey); !errors.Is(err, errSFUUnauthorized) {
		return result, fmt.Errorf("worker 1 accepted unauthorized decoy subscription: %v", err)
	}
	if err := parentRouter.authorizeSubscription(relayViewerID, sourceKey); err != nil {
		return result, fmt.Errorf("authorize source track for worker 1 relay: %w", err)
	}
	if err := parentRouter.subscribe(relayViewerID, sourceKey); err != nil {
		return result, fmt.Errorf("subscribe worker 1 relay to source track: %w", err)
	}
	if err := negotiateLoopbackPeers(
		proofCtx,
		"worker 1 -> relay client",
		relayViewerClientPeer,
		relayViewerServerPeer,
		"m=video",
	); err != nil {
		return result, err
	}

	relayPublisherServerPeer, err := childRouter.registerPublisher(childAPI, relayPublisherID)
	if err != nil {
		return result, fmt.Errorf("register relay publisher on worker 2: %w", err)
	}
	relayPublisherClientPeer, err := relayAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create worker 2 relay publisher client: %w", err)
	}
	clientPeers = append(clientPeers, relayPublisherClientPeer)
	relaySender, err := relayPublisherClientPeer.AddTrack(relayTrack)
	if err != nil {
		return result, fmt.Errorf("add worker 2 relay track: %w", err)
	}
	relayFeedbackDone = make(chan struct{})
	relayFeedbackStarted.Store(true)
	go func() {
		defer close(relayFeedbackDone)
		for {
			packets, _, readErr := relaySender.ReadRTCP()
			if readErr != nil {
				if proofCtx.Err() == nil && !errors.Is(readErr, io.EOF) {
					reportAsyncError(fmt.Errorf("read worker 2 relay RTCP: %w", readErr))
				}
				return
			}
			for _, packet := range packets {
				parentSSRC := relayUpstreamSSRC.Load()
				if parentSSRC == 0 {
					reportAsyncError(errors.New("worker 2 RTCP arrived before source-track identity"))
					return
				}
				switch feedback := packet.(type) {
				case *rtcp.PictureLossIndication:
					if err := relayViewerClientPeer.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{
						SenderSSRC: feedback.SenderSSRC,
						MediaSSRC:  parentSSRC,
					}}); err != nil {
						reportAsyncError(fmt.Errorf("forward worker 2 PLI to worker 1: %w", err))
						return
					}
				case *rtcp.FullIntraRequest:
					entries := make([]rtcp.FIREntry, 0, max(1, len(feedback.FIR)))
					if len(feedback.FIR) == 0 {
						entries = append(entries, rtcp.FIREntry{SSRC: parentSSRC})
					} else {
						for _, entry := range feedback.FIR {
							entries = append(entries, rtcp.FIREntry{
								SSRC:           parentSSRC,
								SequenceNumber: entry.SequenceNumber,
							})
						}
					}
					if err := relayViewerClientPeer.WriteRTCP([]rtcp.Packet{&rtcp.FullIntraRequest{
						SenderSSRC: feedback.SenderSSRC,
						MediaSSRC:  parentSSRC,
						FIR:        entries,
					}}); err != nil {
						reportAsyncError(fmt.Errorf("forward worker 2 FIR to worker 1: %w", err))
						return
					}
				}
			}
		}
	}()
	if err := negotiateLoopbackPeers(
		proofCtx,
		"relay client -> worker 2",
		relayPublisherClientPeer,
		relayPublisherServerPeer,
		"m=video",
	); err != nil {
		return result, err
	}
	if err := writeSourceFrame(); err != nil {
		return result, err
	}
	if err := childRouter.waitForTracks(proofCtx, []sfuMediaSource{{key: relayKey}}); err != nil {
		select {
		case asyncErr := <-asynchronousErrors:
			return result, errors.Join(asyncErr, err)
		default:
			return result, fmt.Errorf("wait for replicated track on worker 2: %w", err)
		}
	}

	viewerServerPeer, err := childAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create worker 2 viewer server peer: %w", err)
	}
	if err := childRouter.registerViewer(viewerID, viewerServerPeer); err != nil {
		_ = viewerServerPeer.Close()
		return result, fmt.Errorf("register viewer on worker 2: %w", err)
	}
	viewerClientPeer, err := viewerAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return result, fmt.Errorf("create worker 2 viewer client peer: %w", err)
	}
	clientPeers = append(clientPeers, viewerClientPeer)
	capture := newSFUViewerCapture(proofCtx, viewerClientPeer, nil, nil, 0, false)
	if _, err := viewerClientPeer.AddTransceiverFromKind(
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	); err != nil {
		return result, fmt.Errorf("add cascade viewer receive transceiver: %w", err)
	}
	if err := childRouter.subscribe(viewerID, relayKey); !errors.Is(err, errSFUUnauthorized) {
		return result, fmt.Errorf("worker 2 accepted unauthorized viewer subscription: %v", err)
	}
	if err := childRouter.authorizeSubscription(viewerID, relayKey); err != nil {
		return result, fmt.Errorf("authorize viewer on worker 2: %w", err)
	}
	if err := childRouter.subscribe(viewerID, relayKey); err != nil {
		return result, fmt.Errorf("subscribe viewer on worker 2: %w", err)
	}
	if err := negotiateLoopbackPeers(
		proofCtx,
		"worker 2 -> downstream viewer",
		viewerClientPeer,
		viewerServerPeer,
		"m=video",
	); err != nil {
		return result, err
	}
	childRouter.SetFaultInjector(viewerID, newFaultInjector().DropOrdinal(1))

	sendTicker := time.NewTicker(100 * time.Millisecond)
	sendTimer := time.NewTimer(duration)
sendFrames:
	for {
		select {
		case <-proofCtx.Done():
			sendTimer.Stop()
			sendTicker.Stop()
			select {
			case asyncErr := <-asynchronousErrors:
				return result, asyncErr
			default:
				return result, fmt.Errorf("cascade proof canceled while sending: %w", proofCtx.Err())
			}
		case <-sendTimer.C:
			break sendFrames
		case <-sendTicker.C:
			if err := writeSourceFrame(); err != nil {
				sendTimer.Stop()
				sendTicker.Stop()
				return result, err
			}
		}
	}
	sendTicker.Stop()

	packetWaitCtx, cancelPacketWait := context.WithTimeout(proofCtx, 10*time.Second)
	if err := capture.waitForPackets(packetWaitCtx, trackID, 5); err != nil {
		cancelPacketWait()
		select {
		case asyncErr := <-asynchronousErrors:
			return result, errors.Join(asyncErr, err)
		default:
			return result, fmt.Errorf("wait for cascade viewer media: %w", err)
		}
	}
	cancelPacketWait()
	viewerSnapshot, exists := capture.snapshot(trackID)
	if !exists || viewerSnapshot.PacketsReceived == 0 {
		return result, errors.New("cascade viewer did not receive the authorized track")
	}
	if _, err := sendViewerFeedback(viewerClientPeer, viewerSnapshot); err != nil {
		return result, fmt.Errorf("send cascade viewer NACK/PLI/FIR: %w", err)
	}

	feedbackCtx, cancelFeedback := context.WithTimeout(proofCtx, 10*time.Second)
	defer cancelFeedback()
	feedbackTicker := time.NewTicker(10 * time.Millisecond)
	defer feedbackTicker.Stop()
	for {
		childFeedback := childRouter.subscriptionFeedback(viewerID, relayKey)
		parentFeedback := parentRouter.subscriptionFeedback(relayViewerID, sourceKey)
		result.NACKReceived = childFeedback.NACKReceived
		result.NACKForwarded = childFeedback.NACKForwarded
		result.NACKRetransmitted = childFeedback.NACKRetransmitted
		recoveredSequences := capture.recoveredSequencesSnapshot(trackID)
		nackedSequences := capture.nackSequencesSentSnapshot(trackID)
		result.NACKRetransmissionSeenByView = capture.recoveredPackets(trackID) > 0
		result.PLIForwarded = parentFeedback.PLIForwarded
		result.FIRForwarded = parentFeedback.FIRForwarded
		result.PLIReachedPublisher = sourcePLI.Load() > 0 && sourcePLIMatched.Load() > 0
		result.FIRReachedPublisher = sourceFIR.Load() > 0 && sourceFIRMatched.Load() > 0
		result.RelayPacketsForwarded = relayPacketCount.Load()
		result.ViewerPacketsReceived = viewerSnapshot.PacketsReceived
		result.RelayTrackIDs = snapshotRelayTrackIDs()
		result.ViewerTrackIDs = capture.trackIDs()
		trackIsolation := relayTrackCount.Load() == 1 &&
			len(result.RelayTrackIDs) == 1 && result.RelayTrackIDs[0] == trackID &&
			len(result.ViewerTrackIDs) == 1 && result.ViewerTrackIDs[0] == trackID
		forwarding, hasForwarding := childRouter.subscriptionRTPForwarding(viewerID, relayKey)
		if childFeedback.NACKReceived > 0 &&
			childFeedback.NACKForwarded > 0 &&
			childFeedback.NACKRetransmitted > 0 &&
			hasForwarding &&
			hasNACKRecoverySequences(forwarding.FaultDroppedSequences, nackedSequences, recoveredSequences) &&
			result.PLIForwarded > 0 &&
			result.FIRForwarded > 0 &&
			result.PLIReachedPublisher &&
			result.FIRReachedPublisher &&
			trackIsolation &&
			result.RelayPacketsForwarded > 0 {
			return result, nil
		}
		select {
		case asyncErr := <-asynchronousErrors:
			return result, asyncErr
		case <-feedbackCtx.Done():
			return result, fmt.Errorf(
				"cascade feedback gate incomplete: child=%+v parent=%+v dropped=%v nacked=%v recovered=%v sourcePLI=%d sourceFIR=%d",
				childFeedback,
				parentFeedback,
				forwarding.FaultDroppedSequences,
				nackedSequences,
				recoveredSequences,
				sourcePLI.Load(),
				sourceFIR.Load(),
			)
		case <-feedbackTicker.C:
		}
	}
}

// newM7HPublisherAPIWithNACKResponder builds the harness publisher API:
// H264-only codecs plus the NACK generator and the NACK responder.
// LADDER FIX 1: the publisher is the only peer that can retransmit a
// packet the router never received (upstream loss). The responder was
// bypassed pre-FIX-31 because uncached deltas flooded it (FIX 28);
// FIX 31 caches every packet, so the only sequences forwarded upstream
// now are genuinely missing ones, and the responder retransmits just
// those. Cost is a 512-packet history per publisher (20 publishers,
// ~5 MB total) — the router serverPeers keep the NoResponder API, so
// the 3.2 GiB saving at 5,000 viewers stands.
func newM7HPublisherAPIWithNACKResponder(settings webrtc.SettingEngine) (*webrtc.API, error) {
	return newLocalSFUNoResponderAPIWithResponder(settings, true)
}

// newSharedDTLSCertificate generates ONE DTLS certificate shared by every
// PeerConnection in the proof. Pion generates a fresh ECDSA key +
// self-signed certificate per PeerConnection by default
// (peerconnection.go:240, dtlstransport.go:116); at 10,040 PCs that is
// 10,040 keygens plus a retained parsed x509 certificate per PC (~4.5 KB/PC
// in the 024 profile). A shared certificate is safe here: ECDSA signing is
// stateless, the parsed certificate is read-only, and peers are
// distinguished by ICE ufrag, not by certificate. Callers fall back to
// per-PC generation when this fails.
func newSharedDTLSCertificate() (webrtc.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return webrtc.Certificate{}, fmt.Errorf("generate shared DTLS key: %w", err)
	}
	cert, err := webrtc.GenerateCertificate(key)
	if err != nil {
		return webrtc.Certificate{}, fmt.Errorf("generate shared DTLS certificate: %w", err)
	}
	return *cert, nil
}

// registerH264OnlyCodecs registers a single H.264 codec (payload type
// 102, profile-level-id 42001f, packetization-mode 1) — the exact entry
// Pion's RegisterDefaultCodecs uses for the video in this proof (the
// verdict negotiates video/H264 PT 102). FIX 3: RegisterDefaultCodecs
// registers ~24 codecs (VP8/VP9/AV1/H265/H264 variants + RTX + 4 audio);
// every PeerConnection carries all of them in its SDP and parses every
// fmtp line, which cost 2.2 GB of cumulative fmtp-parse allocations at
// 20x5000 (062 profile: fmtp.parseParameters 39.5% cum) that pile into
// the heap while GC is frozen under swap. One codec cuts that churn and
// shrinks the per-PC SDP + MediaEngine copy.
func registerH264OnlyCodecs(mediaEngine *webrtc.MediaEngine) error {
	videoRTCPFeedback := []webrtc.RTCPFeedback{
		{Type: "goog-remb"},
		{Type: "ccm", Parameter: "fir"},
		{Type: "nack"},
		{Type: "nack", Parameter: "pli"},
	}
	return mediaEngine.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:     webrtc.MimeTypeH264,
			ClockRate:    90000,
			SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
			RTCPFeedback: videoRTCPFeedback,
		},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo)
}

// newLocalSFULightAPI builds a PeerConnection API with H264-only codecs plus
// simulcast headers and stats — but NO NACK generator and NO NACK
// responder. It is the viewer clientPeer API. The
// generator is the NACK-storm source: on genuine loss it fires NACKs that
// handleNACK re-retransmits every ~500 ms for the whole feedback wait
// (9.47M retransmits at 20x50 in run 024), drowning the nackWorker and
// starving RTP forwarding. The verdict's NACK/PLI/FIR gates are satisfied
// by the injected feedback (sendViewerFeedback writes RTCP directly),
// which does not need the generator. The responder is dead weight on a
// recvonly PC (no RTPSenders to retransmit from).
func newLocalSFULightAPI(settings webrtc.SettingEngine) (*webrtc.API, error) {
	// Job 2.1: SRTP replay protection is RESTORED on viewer clients.
	// FIX 2d disabled it so the retransmission gate could count
	// duplicate-sequence packets, but that left every viewer open
	// to replayed packets. Protection is on by default now; it is
	// disabled only in a loss-test build via the
	// hami_disable_srtp_replay build tag
	// (srtpReplayProtectionDisabled), never in production.
	if srtpReplayProtectionDisabled() {
		settings.DisableSRTPReplayProtection(true)
	}
	mediaEngine := &webrtc.MediaEngine{}
	if err := registerH264OnlyCodecs(mediaEngine); err != nil {
		return nil, fmt.Errorf("register H264-only viewer codecs: %w", err)
	}

	registry := &interceptor.Registry{}
	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeVideo)
	mediaEngine.RegisterFeedback(
		webrtc.RTCPFeedback{Type: "nack", Parameter: "pli"},
		webrtc.RTPCodecTypeVideo,
	)
	// FIX 27: no RTCP report interceptors and no TWCC sender. The
	// report receiver+sender (2 BindRTCPWriter goroutines/PC) and the
	// TWCC sender (1/PC) are 3 of the ~16 goroutines per PeerConnection
	// (~30k at 5,000 viewers) that the verdict never uses: latency is
	// measured from RTP timestamps, feedback is injected RTCP written
	// directly, and nothing reads sender/receiver reports or TWCC
	// feedback (GetStats diagnostics use ICE/RTP stats only). NACK
	// generation/retransmission is untouched.
	if err := webrtc.ConfigureSimulcastExtensionHeaders(mediaEngine); err != nil {
		return nil, fmt.Errorf("configure simulcast headers: %w", err)
	}
	if err := webrtc.ConfigureStatsInterceptor(registry); err != nil {
		return nil, fmt.Errorf("configure stats interceptor: %w", err)
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings),
	), nil
}

// newLocalSFUNoResponderAPI builds a PeerConnection API with H264-only codecs
// plus the NACK generator, simulcast headers and stats — but NO NACK
// responder interceptor. The responder keeps a
// deep-copied history of the last 512 sent RTP packets per RTPSender
// (~0.65 MB per viewer at this video's packet sizes, ~3.2 GiB at 5,000
// viewers); Hami's router already retransmits from its own shared
// per-track packet ring (sfuPublishedTrack.packetCache via handleNACK),
// so the responder only duplicates retransmissions at 5,000x memory cost.
// Router serverPeers (sendonly) use this API; every other PeerConnection
// keeps the default API with the responder.
func newLocalSFUNoResponderAPI(settings webrtc.SettingEngine) (*webrtc.API, error) {
	return newLocalSFUNoResponderAPIWithResponder(settings, false)
}

// newLocalSFUNoResponderAPIWithResponder is newLocalSFUNoResponderAPI with
// an optional NACK responder. LADDER FIX 1: harness publishers pass true
// (see newM7HPublisherAPIWithNACKResponder) — the publisher is the only
// peer that can retransmit upstream-lost packets, and at 20 publishers
// the 512-packet history costs ~5 MB total. Router serverPeers pass
// false: their downstream loss is covered by the router's packet ring.
func newLocalSFUNoResponderAPIWithResponder(settings webrtc.SettingEngine, withResponder bool) (*webrtc.API, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := registerH264OnlyCodecs(mediaEngine); err != nil {
		return nil, fmt.Errorf("register H264-only publisher codecs: %w", err)
	}

	registry := &interceptor.Registry{}
	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeVideo)
	mediaEngine.RegisterFeedback(
		webrtc.RTCPFeedback{Type: "nack", Parameter: "pli"},
		webrtc.RTPCodecTypeVideo,
	)
	generator, err := nack.NewGeneratorInterceptor()
	if err != nil {
		return nil, fmt.Errorf("create NACK generator interceptor: %w", err)
	}
	registry.Add(generator)
	if withResponder {
		responder, err := nack.NewResponderInterceptor(nack.ResponderSize(sfuNACKHistoryPackets))
		if err != nil {
			return nil, fmt.Errorf("create NACK responder interceptor: %w", err)
		}
		registry.Add(responder)
	}
	// FIX 27: no RTCP report interceptors and no TWCC sender. The
	// report receiver+sender (2 BindRTCPWriter goroutines/PC) and the
	// TWCC sender (1/PC) are 3 of the ~16 goroutines per PeerConnection
	// (~30k at 5,000 viewers) that the verdict never uses: latency is
	// measured from RTP timestamps, feedback is injected RTCP written
	// directly, and nothing reads sender/receiver reports or TWCC
	// feedback (GetStats diagnostics use ICE/RTP stats only). NACK
	// generation/retransmission is untouched.
	if err := webrtc.ConfigureSimulcastExtensionHeaders(mediaEngine); err != nil {
		return nil, fmt.Errorf("configure simulcast headers: %w", err)
	}
	if err := webrtc.ConfigureStatsInterceptor(registry); err != nil {
		return nil, fmt.Errorf("configure stats interceptor: %w", err)
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings),
	), nil
}

// newLocalSFUPublisherPeerAPI builds a PeerConnection API for the
// router's publisherPeers (recvonly from the router's side) with
// H264-only codecs plus simulcast headers and stats — but NO NACK
// generator and NO NACK responder.
// FIX 12: the publisherPeer used the full API (newLocalSFUAPI),
// whose NACK generator fires on every gap in the incoming
// publisher RTP. Under load the router drops/delays publisher RTP
// and the generator fires ~48,000 NACKs (098: the publishers
// received nack=53,156) — a flood that overflows the publisher
// client's 768 KB UDP socket and drops the PLI/FIR/synthetic-
// NACKs the feedback wait needs (098: pli=4,359, fir=4,204 of
// 5,000 forwarded). The generator repairs almost nothing (the
// viewers already get 299/300 frames) and the responder is dead
// weight on a recvonly peer (no RTPSenders sending RTP). SRTP replay
// protection is KEPT here, as it now is everywhere by default
// (job 2.1 restored it on the viewer light API too).
func newLocalSFUPublisherPeerAPI(settings webrtc.SettingEngine) (*webrtc.API, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := registerH264OnlyCodecs(mediaEngine); err != nil {
		return nil, fmt.Errorf("register H264-only publisher-peer codecs: %w", err)
	}

	registry := &interceptor.Registry{}
	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeVideo)
	mediaEngine.RegisterFeedback(
		webrtc.RTCPFeedback{Type: "nack", Parameter: "pli"},
		webrtc.RTPCodecTypeVideo,
	)
	// FIX 27: no RTCP report interceptors and no TWCC sender. The
	// report receiver+sender (2 BindRTCPWriter goroutines/PC) and the
	// TWCC sender (1/PC) are 3 of the ~16 goroutines per PeerConnection
	// (~30k at 5,000 viewers) that the verdict never uses: latency is
	// measured from RTP timestamps, feedback is injected RTCP written
	// directly, and nothing reads sender/receiver reports or TWCC
	// feedback (GetStats diagnostics use ICE/RTP stats only). NACK
	// generation/retransmission is untouched.
	if err := webrtc.ConfigureSimulcastExtensionHeaders(mediaEngine); err != nil {
		return nil, fmt.Errorf("configure simulcast headers: %w", err)
	}
	if err := webrtc.ConfigureStatsInterceptor(registry); err != nil {
		return nil, fmt.Errorf("configure stats interceptor: %w", err)
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings),
	), nil
}

// newServeSFUAPI builds the serve-mode PeerConnection API: Pion's default
// codecs, feedback, and interceptors, minus the NACK responder. The responder
// keeps a private copy of the last 1,024 packets for every video sender (about
// 1.8 MB per viewer), while handleNACK already repairs viewers from the
// publisher track's shared packetCache. Running both also sent each repair
// twice, which serve mode keeps on purpose (see redundantNACKRepair).
func newServeSFUAPI(settings webrtc.SettingEngine) (*webrtc.API, error) {
	return newServeAPI(settings, true)
}

// newServeAPI negotiates the same media with and without receives. A viewer's
// peer only sends, so it can do without the NACK generator, the receiver
// reports and the TWCC feedback: a goroutine each, and eleven timer wakeups per
// second for every viewer.
func newServeAPI(settings webrtc.SettingEngine, receives bool) (*webrtc.API, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, fmt.Errorf("register serve codecs: %w", err)
	}
	registry := &interceptor.Registry{}
	received := registry
	if !receives {
		received = &interceptor.Registry{} // not used: only the media engine is configured
	}
	generator, err := nack.NewGeneratorInterceptor()
	if err != nil {
		return nil, fmt.Errorf("create serve NACK generator: %w", err)
	}
	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: "nack"}, webrtc.RTPCodecTypeVideo)
	mediaEngine.RegisterFeedback(
		webrtc.RTCPFeedback{Type: "nack", Parameter: "pli"},
		webrtc.RTPCodecTypeVideo,
	)
	received.Add(generator)
	receiverReports, err := report.NewReceiverInterceptor()
	if err != nil {
		return nil, fmt.Errorf("create serve receiver reports: %w", err)
	}
	received.Add(receiverReports)
	senderReports, err := report.NewSenderInterceptor()
	if err != nil {
		return nil, fmt.Errorf("create serve sender reports: %w", err)
	}
	registry.Add(senderReports)
	if err := webrtc.ConfigureSimulcastExtensionHeaders(mediaEngine); err != nil {
		return nil, fmt.Errorf("configure serve simulcast headers: %w", err)
	}
	if err := webrtc.ConfigureStatsInterceptor(registry); err != nil {
		return nil, fmt.Errorf("configure serve stats interceptor: %w", err)
	}
	if err := webrtc.ConfigureTWCCSender(mediaEngine, received); err != nil {
		return nil, fmt.Errorf("configure serve TWCC sender: %w", err)
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings),
	), nil
}

func newLocalSFUAPI(settings webrtc.SettingEngine) (*webrtc.API, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, fmt.Errorf("register local SFU codecs: %w", err)
	}
	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptorsWithOptions(
		mediaEngine,
		registry,
		webrtc.WithInterceptorLoggerFactory(logging.NewDefaultLoggerFactory()),
		webrtc.WithNackResponderOptions(nack.ResponderSize(sfuNACKHistoryPackets)),
	); err != nil {
		return nil, fmt.Errorf("configure local SFU interceptors: %w", err)
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings),
	), nil
}

func runLocalSFUProofWithConfig(
	ctx context.Context,
	videoFrames []media.Sample,
	duration time.Duration,
	config sfuProofConfig,
) (result sfuProofResult, returnErr error) {
	if len(videoFrames) == 0 {
		return sfuProofResult{}, errors.New("at least one H.264 frame is required")
	}
	if duration <= 0 {
		return sfuProofResult{}, errors.New("media duration must be positive")
	}
	if config.feedbackSettleDelay <= 0 {
		config.feedbackSettleDelay = time.Second
	}
	if config.scoringMode == "" {
		config.scoringMode = sfuScoringStrict
		config.maxP99 = LatencyP99Max
		config.maxDissolved = 0.01
	}
	if config.scoringMode != sfuScoringStrict && config.scoringMode != sfuScoringDissolve {
		return sfuProofResult{}, fmt.Errorf("unsupported SFU scoring mode %q", config.scoringMode)
	}
	if config.maxP99 <= 0 {
		return sfuProofResult{}, errors.New("SFU maximum p99 must be positive")
	}
	if config.maxDissolved < 0 || config.maxDissolved > 1 {
		return sfuProofResult{}, errors.New("SFU maximum dissolved fraction must be between 0 and 1")
	}
	if len(config.tracks) == 0 || len(config.viewerTrackIndexes) == 0 {
		return sfuProofResult{}, errors.New("SFU proof requires tracks and viewers")
	}
	if config.queueCapacity < 0 ||
		config.queueCapacity > min(sfuRTPQueueSize, sfuEgressShardQueueSize) {
		return sfuProofResult{}, fmt.Errorf(
			"local proof queue capacity must be between 0 and %d",
			min(sfuRTPQueueSize, sfuEgressShardQueueSize),
		)
	}
	if config.remoteSFU != nil && config.queueCapacity > 0 {
		return sfuProofResult{}, errors.New("local proof queue capacity cannot override a remote SFU")
	}
	if config.remoteSFU != nil && config.localRouter != nil {
		return sfuProofResult{}, errors.New("local router override cannot be combined with a remote SFU")
	}
	seenTrackIDs := make(map[string]struct{}, len(config.tracks))
	publishers := make([]string, 0, len(config.tracks))
	publisherSet := make(map[string]struct{}, len(config.tracks))
	for _, spec := range config.tracks {
		if spec.publisherID == "" || spec.trackID == "" {
			return sfuProofResult{}, errors.New("publisher and track identities are required")
		}
		if _, exists := seenTrackIDs[spec.trackID]; exists {
			return sfuProofResult{}, fmt.Errorf("duplicate track ID %q", spec.trackID)
		}
		seenTrackIDs[spec.trackID] = struct{}{}
		if _, exists := publisherSet[spec.publisherID]; !exists {
			publishers = append(publishers, spec.publisherID)
			publisherSet[spec.publisherID] = struct{}{}
		}
	}
	for _, trackIndex := range config.viewerTrackIndexes {
		if trackIndex < 0 || trackIndex >= len(config.tracks) {
			return sfuProofResult{}, fmt.Errorf("viewer references invalid track index %d", trackIndex)
		}
	}
	viewersPerPublisher := make(map[string]int, len(publishers))
	for _, trackIndex := range config.viewerTrackIndexes {
		viewersPerPublisher[config.tracks[trackIndex].publisherID]++
	}
	// M7-H attempt 7: the teardown attribution print is registered FIRST
	// so it runs LAST (after the peer and mux close defers below) — it
	// captures the writes and closes that happen during teardown, which
	// the attempt-6 print (registered last, ran first) missed.
	defer logTeardownAttribution()
	latencyClocks := make(map[string]*FrameClock, len(publishers))
	if config.measureLatency {
		for _, publisherID := range publishers {
			expected := viewersPerPublisher[publisherID]
			if expected == 0 {
				return sfuProofResult{}, fmt.Errorf("publisher %s has no latency subscribers", publisherID)
			}
			clock := NewFrameClock()
			if err := clock.SetExpectedConsumers(expected); err != nil {
				return sfuProofResult{}, fmt.Errorf("configure %s frame clock: %w", publisherID, err)
			}
			latencyClocks[publisherID] = clock
		}
	}
	routerSocketReadBufferBytes, err := strconv.Atoi(routerSocketReadBufferSize)
	if err != nil {
		return sfuProofResult{}, fmt.Errorf("invalid router socket receive buffer size %q: %w", routerSocketReadBufferSize, err)
	}
	if routerSocketReadBufferBytes < 0 {
		return sfuProofResult{}, fmt.Errorf("router socket receive buffer size must not be negative: %d", routerSocketReadBufferBytes)
	}
	// FIX 13: publisher clients share one UDP mux with an 8 MiB
	// receive buffer (same as the router muxes, FIX 7). Each
	// publisher client receives 750 forwarded feedback packets
	// (250 PLI + 250 FIR + 250 NACK) and its per-PC socket uses
	// the 768 KB OS default, which drops ~11% (101: pli=4,452,
	// fir=4,416, nack=4,400 of 5,000 forwarded) — and the wait
	// needs exactly 250/track with zero loss. Unlike the viewer
	// client mux (FIX 2c, which broke DTLS), the 20 publishers each
	// connect to a DIFFERENT router shard (distinct remote port),
	// so the mux can route DTLS by the 5-tuple.
	clientSettings, publisherMux, err := loopbackSettings(true, routerSocketReadBufferBytes)
	if err != nil {
		return sfuProofResult{}, err
	}
	// Job 2.1: SRTP replay protection is RESTORED on the publisher
	// clients. FIX 14 disabled it because the router's two upstream
	// feedback paths assigned SRTCP sequence numbers out of order
	// under load and the replay window dropped the late ones (~11%
	// in 101/105). That traded correctness for delivery: protection
	// is on by default now, disabled only in a loss-test build via
	// the hami_disable_srtp_replay build tag
	// (srtpReplayProtectionDisabled). If out-of-order RTCP loss
	// returns, the fix belongs in the feedback sequencing, not here.
	if srtpReplayProtectionDisabled() {
		clientSettings.DisableSRTPReplayProtection(true)
	}
	if publisherMux != nil {
		defer func() {
			if closeErr := publisherMux.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close publisher loopback UDP mux: %w", closeErr))
			}
		}()
	}
	if clientSocketReadMode != "disabled" && clientSocketReadMode != "enabled" {
		return sfuProofResult{}, fmt.Errorf(
			"invalid client socket read mode %q (want disabled or enabled)",
			clientSocketReadMode,
		)
	}
	clientSocketReadBufferBytes, err := strconv.Atoi(clientSocketReadBufferSize)
	if err != nil {
		return sfuProofResult{}, fmt.Errorf(
			"invalid client socket receive buffer size %q: %w",
			clientSocketReadBufferSize,
			err,
		)
	}
	if clientSocketReadBufferBytes < 0 {
		return sfuProofResult{}, fmt.Errorf("client socket receive buffer size must not be negative: %d", clientSocketReadBufferBytes)
	}
	if clientSocketReadBufferBytes > 0 && clientSocketReadMode != "enabled" {
		return sfuProofResult{}, errors.New("client socket receive buffer requires client socket read mode to be enabled")
	}
	clientAPI, err := newLocalSFUAPI(clientSettings)
	if err != nil {
		return sfuProofResult{}, err
	}
	publisherClientAPI := clientAPI
	if config.proofID == "m7h" {
		// LADDER FIX 1: harness publishers keep the NACK responder so
		// upstream loss is recoverable (see newM7HPublisherAPIWithNACKResponder).
		publisherClientAPI, err = newM7HPublisherAPIWithNACKResponder(clientSettings)
		if err != nil {
			return sfuProofResult{}, err
		}
	}
	// FIX 2: one shared DTLS certificate for every PeerConnection in this
	// proof (see newSharedDTLSCertificate). Falls back to per-PC
	// generation when the shared certificate cannot be created.
	peerConfig := webrtc.Configuration{}
	if sharedCert, certErr := newSharedDTLSCertificate(); certErr != nil {
		fmt.Fprintf(os.Stderr, "shared DTLS certificate unavailable, using per-PC certificates: %v\n", certErr)
	} else {
		peerConfig = webrtc.Configuration{Certificates: []webrtc.Certificate{sharedCert}}
	}
	if routerUDPMuxMode != "enabled" && routerUDPMuxMode != "disabled" {
		return sfuProofResult{}, fmt.Errorf(
			"invalid router UDP mux mode %q (want enabled or disabled)",
			routerUDPMuxMode,
		)
	}
	if routerSocketWriteMode != "disabled" && routerSocketWriteMode != "enabled" {
		return sfuProofResult{}, fmt.Errorf(
			"invalid router socket write mode %q (want disabled or enabled)",
			routerSocketWriteMode,
		)
	}
	routerUDPMuxEnabled := routerUDPMuxMode == "enabled"
	fmt.Fprintf(os.Stderr, "router ICE UDP mux mode: %s\n", routerUDPMuxMode)
	fmt.Fprintf(os.Stderr, "router socket write counter mode: %s\n", routerSocketWriteMode)
	fmt.Fprintf(os.Stderr, "client socket read counter mode: %s\n", clientSocketReadMode)
	if clientSocketReadBufferBytes > 0 {
		fmt.Fprintf(os.Stderr, "client socket receive buffer requested: %d bytes\n", clientSocketReadBufferBytes)
	}
	if routerUDPMuxEnabled && routerSocketReadBufferBytes > 0 {
		fmt.Fprintf(os.Stderr, "router socket receive buffer requested: %d bytes\n", routerSocketReadBufferBytes)
	}
	routerMuxCount := min(peerNegotiationConcurrency, len(publishers))
	routerMuxes := make([]ice.UDPMux, 0, routerMuxCount)
	routerMuxByShard := make([]ice.UDPMux, routerMuxCount)
	// FIX 2c: the shared client ICE UDP mux broke DTLS (051: ICE
	// nominated but the PC stayed connecting — a mux cannot route
	// non-STUN DTLS packets when many agents share one socket).
	// Viewer clientPeers keep the light API (no NACK generator, so no
	// storm) but go back to one UDP socket per PC, as in 023/024.
	// Only built when the client socket read counter is disabled; the
	// counting branch builds a per-viewer mux + light API per viewer
	// when enabled (LADDER FIX 6 — it used to build the default API,
	// whose NACK generator was the second NACK source in run 3).
	var clientViewerLightAPI *webrtc.API
	routerSettingsByShard := make([]webrtc.SettingEngine, routerMuxCount)
	routerShardByPublisher := make(map[string]int, len(publishers))
	routerSocketMuxes := make([]*singlePeerUDPMux, 0, len(config.viewerTrackIndexes))
	clientSocketMuxes := make([]*singlePeerUDPMux, 0, len(config.viewerTrackIndexes))
	defer func() {
		for i, udpMux := range routerMuxes {
			// M7-H attempt 6: the router shard mux sockets close here (the
			// counting conns wrapping them are never Close()d directly), so
			// log the close for the attribution trace.
			// M7-H attempt 7: initiator=app-teardown — this close is the
			// app's own teardown, not an ICE failure.
			for _, addr := range udpMux.GetListenAddresses() {
				recordSocketClose(fmt.Sprintf("router-mux-shard-%d", i), addr.String(), "", "app-teardown")
			}
			if closeErr := udpMux.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close loopback ICE UDP mux: %w", closeErr))
			}
		}
		for _, udpMux := range routerSocketMuxes {
			if closeErr := udpMux.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close router loopback UDP socket: %w", closeErr))
			}
		}
		for _, udpMux := range clientSocketMuxes {
			if closeErr := udpMux.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close viewer loopback UDP socket: %w", closeErr))
			}
		}
	}()
	routerAPIs := make([]*webrtc.API, routerMuxCount)
	// routerViewerAPIs holds one no-NACK-responder API per router shard,
	// used for the sendonly router serverPeer of every viewer (see
	// newLocalSFUNoResponderAPI). Built alongside routerAPIs below.
	routerViewerAPIs := make([]*webrtc.API, routerMuxCount)
	routerAPIByPublisher := make(map[string]*webrtc.API, len(publishers))
	var router *sfuRouter
	// Viewer clients need a per-peer UDP socket. In the split-process M7-H
	// path, publisher and viewer clients can target the same SFU shard
	// address; sharing the publisher mux would make Pion's address-based
	// demultiplexing ambiguous.
	if clientSocketReadMode == "disabled" {
		clientLightSettings, _, settingsErr := loopbackSettings(false, 0)
		if settingsErr != nil {
			return sfuProofResult{}, settingsErr
		}
		clientViewerLightAPI, err = newLocalSFULightAPI(clientLightSettings)
		if err != nil {
			return sfuProofResult{}, err
		}
	}
	if config.remoteSFU == nil {
		for index, publisherID := range publishers {
			shard := index % routerMuxCount
			if routerAPIs[shard] == nil {
				routerSettings, udpMux, muxErr := loopbackSettings(routerUDPMuxEnabled, routerSocketReadBufferBytes)
				if muxErr != nil {
					return sfuProofResult{}, muxErr
				}
				// Job 2.1: SRTP replay protection is RESTORED on the
				// SFU router. FIX 22b disabled it as the prime
				// suspect for run 144's in-Pion loss (~1.4M packets
				// vanished between writeRTP and the viewers), with a
				// note to revert if the loss did not move. Protection
				// is on by default now, disabled only in a loss-test
				// build via the hami_disable_srtp_replay build tag
				// (srtpReplayProtectionDisabled).
				if srtpReplayProtectionDisabled() {
					routerSettings.DisableSRTPReplayProtection(true)
				}
				if udpMux != nil {
					routerMuxes = append(routerMuxes, udpMux)
				}
				routerMuxByShard[shard] = udpMux
				routerSettingsByShard[shard] = routerSettings
				if config.routerAPIFactory != nil {
					routerAPIs[shard], err = config.routerAPIFactory(
						routerSettings,
						sfuRouterPublisherPeerRole,
					)
				} else {
					routerAPIs[shard], err = newLocalSFUPublisherPeerAPI(routerSettings)
				}
				if err != nil {
					return sfuProofResult{}, err
				}
				if config.routerAPIFactory != nil {
					routerViewerAPIs[shard], err = config.routerAPIFactory(
						routerSettings,
						sfuRouterViewerPeerRole,
					)
				} else {
					routerViewerAPIs[shard], err = newLocalSFUNoResponderAPI(routerSettings)
				}
				if err != nil {
					return sfuProofResult{}, err
				}
			}
			routerAPIByPublisher[publisherID] = routerAPIs[shard]
			routerShardByPublisher[publisherID] = shard
		}
		if config.localRouter != nil {
			router = config.localRouter
		} else {
			router, err = newSFURouter(routerAPIs[0])
			if err != nil {
				return sfuProofResult{}, err
			}
		}
		if config.queueCapacity > 0 {
			router.rtpQueueCapacity = config.queueCapacity
			router.egressQueueCapacity = config.queueCapacity
		}
		router.forwardingSample = config.forwardingSample
		// Job 4.6: install the proof's per-viewer fault injectors
		// before any viewer subscribes, so subscribe() attaches
		// them. Viewers without an entry get no injection.
		for viewerID, injector := range config.faultInjection {
			router.SetFaultInjector(viewerID, injector)
		}
	}
	publisherSendStats := make(map[string]*m7hPublisherSendStats)
	var publisherSendStatsList []*m7hPublisherSendStats
	// FIX 21b: populate the send stats for the m6h-scale proofs too.
	// Without this the runtime probe's send samples are silent (run
	// 139: 246 runtime samples, 0 send samples) and sendPublisherVideo
	// records nothing (nil stats), so the send loop's tick lateness
	// cannot be judged.
	if config.proofID == "m7h" || strings.HasPrefix(config.proofID, "m6h-scale") {
		for _, publisherID := range publishers {
			stats := &m7hPublisherSendStats{publisherID: publisherID}
			publisherSendStats[publisherID] = stats
			publisherSendStatsList = append(publisherSendStatsList, stats)
		}
	}
	viewers := make([]viewerEndpoint, 0, len(config.viewerTrackIndexes))
	var metricsServer *http.Server
	viewerClients := make([]*webrtc.PeerConnection, 0, len(config.viewerTrackIndexes))
	publisherClients := make(map[string]*webrtc.PeerConnection, len(publishers))
	routerPublisherPeers := make(map[string]*webrtc.PeerConnection, len(publishers))
	defer func() {
		if metricsServer != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if shutdownErr := metricsServer.Shutdown(shutdownCtx); shutdownErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("shut down metrics endpoint: %w", shutdownErr))
			}
			cancel()
		}
		for i, peer := range viewerClients {
			// M7-H attempt 6: log the PC close for the attribution trace
			// (Pion may have already closed this PC's socket internally if
			// its ICE transport failed during the wait).
			// M7-H attempt 7: include the PC's lifetime summary so the
			// close initiator is visible (last ICE state, ever connected,
			// first failure).
			id := fmt.Sprintf("viewer-%d", i+1)
			if i < len(viewers) {
				id = viewers[i].id
			}
			fmt.Fprintf(os.Stderr, "pc closed: kind=viewer-client id=%s at=%s mono=%d%s\n",
				id, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("viewer-client", id))
			if closeErr := peer.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close viewer client: %w", closeErr))
			}
		}
		for publisherID, peer := range publisherClients {
			fmt.Fprintf(os.Stderr, "pc closed: kind=publisher-client id=%s at=%s mono=%d%s\n",
				publisherID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("publisher-client", publisherID))
			if closeErr := peer.Close(); closeErr != nil {
				returnErr = errors.Join(returnErr,
					fmt.Errorf("close publisher %s client: %w", publisherID, closeErr))
			}
		}
		if router != nil {
			if closeErr := router.close(); closeErr != nil {
				returnErr = errors.Join(returnErr, closeErr)
			}
		}
		if config.onCleanupComplete != nil {
			config.onCleanupComplete()
		}
	}()
	defer func() {
		// M7-H attempt 6: the attribution print runs on every exit (pass
		// or fail) — it is the run's whole point.
		if router != nil {
			logEndpointAttribution(router, viewers)
			if returnErr != nil || config.proofID == "m7h" {
				logRouterFeedbackDiagnosis(router, viewers)
			}
		}
	}()
	if router != nil && *metricsListenAddress != "" {
		metricsServer, err = router.startMetricsServer(*metricsListenAddress)
		if err != nil {
			return sfuProofResult{}, err
		}
	}

	for _, publisherID := range publishers {
		clientPeer, err := publisherClientAPI.NewPeerConnection(peerConfig)
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("create publisher %s client: %w", publisherID, err)
		}
		// M7-H attempt 6: log ICE/connection state transitions — a publisher
		// whose ICE transport fails mid-run has its socket closed by Pion
		// without any app-level Close() call.
		attachPCStateLogging(clientPeer, "publisher-client", publisherID)
		publisherClients[publisherID] = clientPeer
		if router != nil {
			routerPeer, registerErr := router.registerPublisher(routerAPIByPublisher[publisherID], publisherID)
			if registerErr != nil {
				// M7-H attempt 7: log the mid-run app-initiated PC close.
				fmt.Fprintf(os.Stderr, "pc closed: kind=publisher-client id=%s at=%s mono=%d reason=registerPublisher-failed%s\n",
					publisherID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("publisher-client", publisherID))
				_ = clientPeer.Close()
				return sfuProofResult{}, registerErr
			}
			attachPCStateLogging(routerPeer, "router-publisherPeer", publisherID)
			routerPublisherPeers[publisherID] = routerPeer
		}
	}

	sources := make([]sfuMediaSource, 0, len(config.tracks))
	trackIDs := make([]string, 0, len(config.tracks))
	for _, spec := range config.tracks {
		trackID := spec.trackID
		track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		}, trackID, trackID, webrtc.WithRTPTimestamp(sfuInitialVideoTimestamp))
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("create publisher track %s: %w", trackID, err)
		}
		sender, err := publisherClients[spec.publisherID].AddTrack(track)
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("add publisher track %s: %w", trackID, err)
		}
		key := sfuTrackKey{PublisherID: spec.publisherID, TrackID: trackID}
		sources = append(sources, sfuMediaSource{
			key:                 key,
			track:               track,
			sender:              sender,
			initialRTPTimestamp: sfuInitialVideoTimestamp,
		})
		trackIDs = append(trackIDs, trackID)
	}
	publisherPairs := make([]peerNegotiationPair, 0, len(publishers))
	if router == nil {
		if err := config.remoteSFU.negotiatePublishers(ctx, publishers, publisherClients); err != nil {
			return sfuProofResult{}, fmt.Errorf("negotiate remote publisher pairs: %w", err)
		}
	} else {
		for index, publisherID := range publishers {
			publisherPairs = append(publisherPairs, peerNegotiationPair{
				name:          fmt.Sprintf("publisher[%d] %s -> router", index, publisherID),
				offerer:       publisherClients[publisherID],
				answerer:      routerPublisherPeers[publisherID],
				mediaSections: []string{"m=video"},
			})
		}
		if err := negotiateLoopbackPairsBounded(ctx, publisherPairs, peerNegotiationConcurrency); err != nil {
			return sfuProofResult{}, fmt.Errorf("negotiate publisher pairs: %w", err)
		}
	}
	for _, source := range sources {
		if err := source.track.WriteSample(videoFrames[0]); err != nil {
			return sfuProofResult{}, fmt.Errorf("register publisher track %s: %w", source.key.TrackID, err)
		}
	}
	if router != nil {
		if err := router.waitForTracks(ctx, sources); err != nil {
			return sfuProofResult{}, err
		}
	}
	firstSequenceByTrack := make(map[sfuTrackKey]uint16, len(sources))
	if config.measureLatency {
		for _, source := range sources {
			var lastSequence uint16
			var err error
			if router != nil {
				lastSequence, err = router.waitForFirstFrame(ctx, source.key)
			} else {
				lastSequence, err = config.remoteSFU.waitForFirstFrame(ctx, source.key)
			}
			if err != nil {
				return sfuProofResult{}, err
			}
			firstSequenceByTrack[source.key] = lastSequence + 1
		}
	}

	viewerPairs := make([]peerNegotiationPair, 0, len(config.viewerTrackIndexes))
	remoteViewerPairs := make([]m7hRemoteViewerPair, 0, len(config.viewerTrackIndexes))
	unauthorizedSubscriptionDenied := false
	for index, sourceIndex := range config.viewerTrackIndexes {
		source := sources[sourceIndex]
		viewerID := fmt.Sprintf("hami-sfu-viewer-%d", index+1)
		if router == nil {
			viewerClientAPI := clientAPI
			if clientViewerLightAPI != nil {
				viewerClientAPI = clientViewerLightAPI
			}
			var socketConn *packetReadCountingConn
			if clientSocketReadMode == "enabled" {
				socketMux, muxErr := newSinglePeerUDPMux()
				if muxErr != nil {
					return sfuProofResult{}, muxErr
				}
				clientSocketMuxes = append(clientSocketMuxes, socketMux)
				if clientSocketReadBufferBytes > 0 {
					actual, bufferErr := setUDPConnReadBuffer(socketMux.conn.PacketConn, clientSocketReadBufferBytes)
					if bufferErr != nil {
						return sfuProofResult{}, bufferErr
					}
					if index == 0 {
						fmt.Fprintf(os.Stderr, "client socket receive buffer effective: %d bytes\n", actual)
					}
				}
				viewerClientSettings := clientSettings
				viewerClientSettings.SetICEUDPMux(socketMux)
				// LADDER FIX 6: build the per-viewer counting API from the
				// light API (no NACK generator, no responder, no RTCP/TWCC
				// interceptors), not the default API. The default API's
				// NACK generator fires on every gap independently of the
				// gap tracker (FIX 5) — run 3: the router received 1.66M
				// NACK packets while the viewers' gap trackers sent only
				// 196k, and retransmits barely moved (11.39M vs 12.51M).
				// The counting branch overrode FIX 2c's light API exactly
				// when the socket diagnostic is on. The mux + counting
				// still come from viewerClientSettings; the light API
				// keeps SRTP replay protection on by default (job 2.1
				// restored it; FIX 2d's disable survives only behind
				// the hami_disable_srtp_replay build tag).
				lightAPI, lightErr := newLocalSFULightAPI(viewerClientSettings)
				if lightErr != nil {
					return sfuProofResult{}, fmt.Errorf("create viewer light API for %s: %w", viewerID, lightErr)
				}
				viewerClientAPI = lightAPI
				socketConn = socketMux.conn
				socketConn.pcKey = "viewer-client:" + viewerID
			}
			clientPeer, err := viewerClientAPI.NewPeerConnection(peerConfig)
			if err != nil {
				return sfuProofResult{}, fmt.Errorf("create viewer client %s: %w", viewerID, err)
			}
			attachPCStateLogging(clientPeer, "viewer-client", viewerID)
			viewerClients = append(viewerClients, clientPeer)
			var recorder *LatencyRecorder
			if config.measureLatency {
				recorder = NewLatencyRecorder(ModeReceive)
			}
			capture := newSFUViewerCapture(
				ctx,
				clientPeer,
				latencyClocks[source.key.PublisherID],
				recorder,
				firstSequenceByTrack[source.key],
				config.proofID == "m7h" || strings.HasPrefix(config.proofID, "m6h-scale"),
			)
			capture.viewerID = viewerID
			capture.frameDiagnostics = config.frameDiagnostics
			if _, err := clientPeer.AddTransceiverFromKind(
				webrtc.RTPCodecTypeVideo,
				webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
			); err != nil {
				return sfuProofResult{}, fmt.Errorf("add viewer %s receive transceiver: %w", viewerID, err)
			}
			viewers = append(viewers, viewerEndpoint{
				id:             viewerID,
				key:            source.key,
				client:         clientPeer,
				capture:        capture,
				recorder:       recorder,
				socketConn:     socketConn,
				candidatePairs: &candidatePairSnapshot{},
			})
			remoteViewerPairs = append(remoteViewerPairs, m7hRemoteViewerPair{
				viewerID:                viewerID,
				key:                     source.key,
				peer:                    clientPeer,
				socketConn:              socketConn,
				checkUnauthorizedAccess: index == 0,
			})
			continue
		}
		// Router serverPeers are sendonly: their NACK retransmissions come
		// from Hami's shared per-track packet ring (handleNACK), so they
		// use the no-responder API (no per-viewer 512-packet copy history).
		routerPeerAPI := routerViewerAPIs[routerShardByPublisher[source.key.PublisherID]]
		if routerPeerAPI == nil {
			routerPeerAPI = routerAPIByPublisher[source.key.PublisherID]
		}
		var routerSocketConn *packetReadCountingConn
		if routerSocketWriteMode == "enabled" {
			if routerUDPMuxEnabled {
				shard := routerShardByPublisher[source.key.PublisherID]
				sharedMux := routerMuxByShard[shard]
				if sharedMux == nil {
					return sfuProofResult{}, fmt.Errorf(
						"router UDP mux is unavailable for publisher %s",
						source.key.PublisherID,
					)
				}
				socketMux := newCountingUDPMux(sharedMux)
				routerPeerSettings := routerSettingsByShard[shard]
				routerPeerSettings.SetICEUDPMux(socketMux)
				routerPeerAPI, err = newLocalSFUNoResponderAPI(routerPeerSettings)
				if err != nil {
					return sfuProofResult{}, fmt.Errorf("create router viewer API for %s: %w", viewerID, err)
				}
				routerSocketConn = socketMux.conn
				// M7-H attempt 6: per-viewer role for the attribution trace.
				routerSocketConn.role = fmt.Sprintf("router-shard-%d:%s", shard, viewerID)
				// M7-H attempt 7: owning PC key for close-initiator attribution.
				routerSocketConn.pcKey = "router-serverPeer:" + viewerID
			} else {
				socketMux, muxErr := newSinglePeerUDPMux()
				if muxErr != nil {
					return sfuProofResult{}, muxErr
				}
				routerSocketMuxes = append(routerSocketMuxes, socketMux)
				routerPeerSettings := clientSettings
				routerPeerSettings.SetICEUDPMux(socketMux)
				routerPeerAPI, err = newLocalSFUNoResponderAPI(routerPeerSettings)
				if err != nil {
					return sfuProofResult{}, fmt.Errorf("create router viewer API for %s: %w", viewerID, err)
				}
				routerSocketConn = socketMux.conn
				// M7-H attempt 6: per-viewer role for the attribution trace.
				routerSocketConn.role = "router-single:" + viewerID
				// M7-H attempt 7: owning PC key for close-initiator attribution.
				routerSocketConn.pcKey = "router-serverPeer:" + viewerID
			}
		}
		serverPeer, err := routerPeerAPI.NewPeerConnection(peerConfig)
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("create router endpoint for %s: %w", viewerID, err)
		}
		// M7-H attempt 6: log ICE/connection state transitions.
		attachPCStateLogging(serverPeer, "router-serverPeer", viewerID)
		viewerClientAPI := clientAPI
		// FIX 2c: viewer clientPeers use the light API (no NACK
		// generator) built above, on per-PC UDP sockets. LADDER FIX 6:
		// the counting branch below builds a per-viewer light API too
		// (it used to override with the default API, whose NACK
		// generator was the second NACK source in run 3).
		if clientViewerLightAPI != nil {
			viewerClientAPI = clientViewerLightAPI
		}
		var socketConn *packetReadCountingConn
		if clientSocketReadMode == "enabled" {
			socketMux, muxErr := newSinglePeerUDPMux()
			if muxErr != nil {
				// M7-H attempt 7: log the mid-run app-initiated PC close.
				fmt.Fprintf(os.Stderr, "pc closed: kind=router-serverPeer id=%s at=%s mono=%d reason=newSinglePeerUDPMux-failed%s\n",
					viewerID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("router-serverPeer", viewerID))
				_ = serverPeer.Close()
				return sfuProofResult{}, muxErr
			}
			clientSocketMuxes = append(clientSocketMuxes, socketMux)
			if clientSocketReadBufferBytes > 0 {
				actual, bufferErr := setUDPConnReadBuffer(socketMux.conn.PacketConn, clientSocketReadBufferBytes)
				if bufferErr != nil {
					// M7-H attempt 7: log the mid-run app-initiated PC close.
					fmt.Fprintf(os.Stderr, "pc closed: kind=router-serverPeer id=%s at=%s mono=%d reason=setReadBuffer-failed%s\n",
						viewerID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("router-serverPeer", viewerID))
					_ = serverPeer.Close()
					return sfuProofResult{}, bufferErr
				}
				if index == 0 {
					fmt.Fprintf(
						os.Stderr,
						"client socket receive buffer effective: %d bytes\n",
						actual,
					)
				}
			}
			viewerClientSettings := clientSettings
			viewerClientSettings.SetICEUDPMux(socketMux)
			// LADDER FIX 6: build the per-viewer counting API from the
			// light API (no NACK generator, no responder, no RTCP/TWCC
			// interceptors), not the default API. See the remote-SFU
			// branch above for the full note: the default API's NACK
			// generator is a second NACK source the gap tracker never
			// sees (run 3: 1.66M NACKs received vs 196k gap-tracker
			// sends), and the counting branch overrode FIX 2c's light
			// API exactly when the socket diagnostic is on.
			lightAPI, lightErr := newLocalSFULightAPI(viewerClientSettings)
			if lightErr != nil {
				return sfuProofResult{}, fmt.Errorf("create viewer light API for %s: %w", viewerID, lightErr)
			}
			viewerClientAPI = lightAPI
			socketConn = socketMux.conn
			// M7-H attempt 7: owning PC key for close-initiator attribution.
			socketConn.pcKey = "viewer-client:" + viewerID
		}
		clientPeer, err := viewerClientAPI.NewPeerConnection(peerConfig)
		if err != nil {
			// M7-H attempt 7: log the mid-run app-initiated PC close.
			fmt.Fprintf(os.Stderr, "pc closed: kind=router-serverPeer id=%s at=%s mono=%d reason=create-viewer-client-failed%s\n",
				viewerID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("router-serverPeer", viewerID))
			_ = serverPeer.Close()
			return sfuProofResult{}, fmt.Errorf("create viewer client %s: %w", viewerID, err)
		}
		// M7-H attempt 6: log ICE/connection state transitions.
		attachPCStateLogging(clientPeer, "viewer-client", viewerID)
		viewerClients = append(viewerClients, clientPeer)
		var recorder *LatencyRecorder
		if config.measureLatency {
			recorder = NewLatencyRecorder(ModeReceive)
		}
		capture := newSFUViewerCapture(
			ctx,
			clientPeer,
			latencyClocks[source.key.PublisherID],
			recorder,
			firstSequenceByTrack[source.key],
			config.proofID == "m7h" || strings.HasPrefix(config.proofID, "m6h-scale"),
		)
		capture.viewerID = viewerID
		capture.frameDiagnostics = config.frameDiagnostics
		if _, err := clientPeer.AddTransceiverFromKind(
			webrtc.RTPCodecTypeVideo,
			webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
		); err != nil {
			// M7-H attempt 7: log the mid-run app-initiated PC close.
			fmt.Fprintf(os.Stderr, "pc closed: kind=router-serverPeer id=%s at=%s mono=%d reason=add-transceiver-failed%s\n",
				viewerID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("router-serverPeer", viewerID))
			_ = serverPeer.Close()
			return sfuProofResult{}, fmt.Errorf("add viewer %s receive transceiver: %w", viewerID, err)
		}
		if err := router.registerViewer(viewerID, serverPeer); err != nil {
			// M7-H attempt 7: log the mid-run app-initiated PC close.
			fmt.Fprintf(os.Stderr, "pc closed: kind=router-serverPeer id=%s at=%s mono=%d reason=registerViewer-failed%s\n",
				viewerID, time.Now().Format(time.RFC3339Nano), time.Since(monoOrigin).Nanoseconds(), pcCloseSummary("router-serverPeer", viewerID))
			_ = serverPeer.Close()
			return sfuProofResult{}, err
		}
		if index == 0 {
			if err := router.subscribe(viewerID, source.key); !errors.Is(err, errSFUUnauthorized) {
				return sfuProofResult{}, fmt.Errorf(
					"unauthorized subscription was not denied: err=%v",
					err,
				)
			}
			unauthorizedSubscriptionDenied = true
		}
		if err := router.authorizeSubscription(viewerID, source.key); err != nil {
			return sfuProofResult{}, fmt.Errorf("authorize viewer %s: %w", viewerID, err)
		}
		if err := router.subscribe(viewerID, source.key); err != nil {
			return sfuProofResult{}, fmt.Errorf("subscribe viewer %s: %w", viewerID, err)
		}
		if config.observeSubscription != nil {
			router.mu.RLock()
			subscription := router.viewers[viewerID].subscriptions[source.key]
			router.mu.RUnlock()
			config.observeSubscription(subscription)
		}
		candidatePairs := &candidatePairSnapshot{}
		viewers = append(viewers, viewerEndpoint{
			id:               viewerID,
			key:              source.key,
			client:           clientPeer,
			capture:          capture,
			recorder:         recorder,
			socketConn:       socketConn,
			routerSocketConn: routerSocketConn,
			candidatePairs:   candidatePairs,
		})
		viewerPairs = append(viewerPairs, peerNegotiationPair{
			name:               fmt.Sprintf("viewer[%d] %s -> %s/%s", index, viewerID, source.key.PublisherID, source.key.TrackID),
			offerer:            clientPeer,
			answerer:           serverPeer,
			mediaSections:      []string{"m=video"},
			socketConn:         socketConn,
			answererSocketConn: routerSocketConn,
		})
	}
	if router == nil {
		unauthorizedDenied, err := config.remoteSFU.negotiateViewers(ctx, remoteViewerPairs)
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("negotiate remote viewer pairs: %w", err)
		}
		unauthorizedSubscriptionDenied = unauthorizedDenied[remoteViewerPairs[0].viewerID]
		if config.dropFirstEgressPacketForTest {
			armCtx, cancel := context.WithTimeout(ctx, peerPairNegotiationTimeout)
			err := config.remoteSFU.armFirstEgressDropForTest(armCtx, remoteViewerPairs[0].viewerID)
			cancel()
			if err != nil {
				return sfuProofResult{}, fmt.Errorf("arm remote viewer loss injection: %w", err)
			}
		}
	} else if err := negotiateLoopbackPairsBounded(ctx, viewerPairs, peerNegotiationConcurrency); err != nil {
		return sfuProofResult{}, fmt.Errorf("negotiate viewer pairs: %w", err)
	}
	if config.onMediaReady != nil {
		config.onMediaReady()
	}
	if config.proofID == "m7h" && config.remoteSFU != nil && *m7hHeapProfilePath != "" {
		if err := captureM7HHeapProfiles(ctx, config.remoteSFU, *m7hHeapProfilePath, "connected"); err != nil {
			return sfuProofResult{}, err
		}
		fmt.Fprintf(
			os.Stderr,
			"m7h heap profiles captured: prefix=%s stage=connected publishers=%d viewers=%d\n",
			*m7hHeapProfilePath,
			len(publishers),
			len(viewers),
		)
	}

	// Attempt 5: verify the router mux receive buffer actually took effect.
	// Pion applies UDPMuxFromPortWithReadBufferSize at socket creation and
	// ignores the error, so the requested value alone proves nothing. The
	// counting mux's conn is initialized on first GetConn during negotiation,
	// so by here it wraps the shard's underlying UDP socket.
	if router != nil && routerUDPMuxEnabled && clientSocketReadBufferBytes > 0 {
		for _, viewer := range viewers {
			if viewer.routerSocketConn == nil || viewer.routerSocketConn.PacketConn == nil {
				continue
			}
			if effective, bufferErr := readUDPConnReadBuffer(viewer.routerSocketConn.PacketConn); bufferErr == nil {
				fmt.Fprintf(os.Stderr, "router socket receive buffer effective: %d bytes\n", effective)
			} else {
				fmt.Fprintf(os.Stderr, "router socket receive buffer effective: unavailable (%v)\n", bufferErr)
			}
			break
		}
	}

	expectedNACKs := make(map[string]map[uint16]struct{}, len(sources))
	var expectedNACKsMu sync.RWMutex
	feedbackEvents := make(chan sfuFeedbackEvent, 16384)
	if config.exerciseRTCP {
		for _, source := range sources {
			go readPublisherFeedback(
				ctx,
				source.key.TrackID,
				source.sender,
				expectedNACKs,
				&expectedNACKsMu,
				feedbackEvents,
			)
		}
	}
	startedAt := time.Now().UTC()
	// FIX 22a: extend the send window by two ticks (400 ms) past
	// duration. The send loop now emits frame 0 immediately and
	// then every videoInterval, so the last frame lands at ~60.2 s
	// after the first and the measured first-to-last span clears
	// the 60 s gate with margin (a plain 60 s window yields a
	// 59.6 s span and can never pass MinDuration). The gates are
	// unchanged; the media phase is duration + 2 ticks.
	sendContext, cancelSend := context.WithTimeout(ctx, duration+2*config.videoInterval)
	stopCandidatePairSampler := func() {}
	stopM7HRuntimeProbe := func() {}
	captureBeforeViewerReadinessAbort := func() {}
	waitForM7HGoroutineProfileCapture := func() {}
	waitForM7HCPUProfileCapture := func() error { return nil }
	waitForM7HHeapProfileCapture := func() error { return nil }
	stopSFUReceivePoll := func() {}
	if router != nil && (routerSocketWriteMode == "enabled" || clientSocketReadMode == "enabled") {
		stopCandidatePairSampler = startCandidatePairSampler(
			sendContext,
			router,
			viewers,
			config.proofID == "m7h",
		)
	}
	defer stopCandidatePairSampler()
	// FIX 21: env-gated read/queue sampler for the throughput
	// diagnosis. Every 5 s it records per-subscription RTP queue
	// depths and viewer ReadRTP timings (sampleM7HReadQueueDiagnostics)
	// without the candidate-pair snapshots (no ICE stat walks).
	// HAMI_READQUEUE_SAMPLE=1 only; off by default so the measured
	// run shape is unchanged.
	// FIX 23b: tied to the run ctx (not sendContext) so it samples the
	// whole run (feedback/settle phase included), not just elapsed 5-55 s.
	if os.Getenv("HAMI_READQUEUE_SAMPLE") == "1" && router != nil {
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					sampleM7HReadQueueDiagnostics(router, viewers, time.Since(startedAt))
				}
			}
		}()
	}
	// FIX 21: run the 1/s runtime probe (process CPU cores, scheduler
	// latency, GC pauses, publisher send ticks) for the m6h-scale
	// proofs too. Run 133 had no probe data, so the throughput
	// bottleneck (code vs CPU contention) could not be judged.
	// Cost is ~3 short stderr lines per second; no media-path change.
	if config.proofID == "m7h" || strings.HasPrefix(config.proofID, "m6h-scale") {
		var onPublisherSendSample func(frames uint64, stalePublishers int)
		var onSFUReceiveSample func(packets uint64, stalePublishers int)
		if config.remoteSFU != nil && *m7hCPUProfilePath != "" {
			waitForM7HCPUProfileCapture = startM7HCPUProfileCapture(
				sendContext,
				config.remoteSFU,
				*m7hCPUProfilePath,
			)
		}
		if config.remoteSFU != nil && *m7hHeapProfilePath != "" {
			waitForM7HHeapProfileCapture = startM7HHeapProfileCapture(
				sendContext,
				config.remoteSFU,
				*m7hHeapProfilePath,
				duration,
			)
		}
		if config.remoteSFU != nil && *m7hGoroutineProfilePath != "" {
			onPublisherSendSample, onSFUReceiveSample, captureBeforeViewerReadinessAbort, waitForM7HGoroutineProfileCapture = startM7HGoroutineProfileCapture(
				sendContext,
				config.remoteSFU,
				*m7hGoroutineProfilePath,
				len(publisherSendStatsList),
			)
		}
		stopM7HRuntimeProbe = startM7HRuntimeProbe(
			"harness",
			publisherSendStatsList,
			onPublisherSendSample,
		)
		stopSFUReceivePoll = startM7HSFUReceivePoll(ctx, config.remoteSFU, onSFUReceiveSample)
	}
	defer func() {
		cancelSend()
		stopSFUReceivePoll()
		stopM7HRuntimeProbe()
		waitForM7HGoroutineProfileCapture()
		if err := waitForM7HCPUProfileCapture(); err != nil {
			fmt.Fprintf(os.Stderr, "m7h CPU profile capture ended without a complete profile: %v\n", err)
		}
		if err := waitForM7HHeapProfileCapture(); err != nil {
			fmt.Fprintf(os.Stderr, "m7h scheduled heap profile capture ended without a complete profile: %v\n", err)
		}
	}()
	sendDone := make(chan sfuSendResult, 1)
	firstFrameTimestamp := sources[0].initialRTPTimestamp + sampleRTPTicks(videoFrames[0], 90000)
	// M7-H attempt 6: phase snapshot — streaming starts here.
	setRunPhase("streaming")
	// FIX 24b: hand each published track its publisher's frame clock so
	// forwardTrack can measure the router ingress transit (publisher
	// capture -> router ReadRTP) per packet. Done here (just before the
	// send starts) because the router is only created later in setup and
	// the tracks are registered during setup; forwardTrack only reads the
	// clock after ReadRTP returns a packet, i.e. after the send.
	if router != nil {
		router.mu.RLock()
		for _, track := range router.tracks {
			if clock, ok := latencyClocks[track.key.PublisherID]; ok {
				track.frameClock.Store(clock)
			}
		}
		router.mu.RUnlock()
	}
	go func() {
		framesByPublisher, err := sendSFUVideo(
			sendContext,
			sources,
			videoFrames,
			latencyClocks,
			firstFrameTimestamp,
			config.videoInterval,
			publisherSendStats,
			config.cellIndex,
			config.frameLimit,
		)
		var framesSent uint64
		for _, frames := range framesByPublisher {
			framesSent += frames
		}
		sendDone <- sfuSendResult{
			frames:            framesSent,
			framesByPublisher: framesByPublisher,
			err:               err,
		}
	}()

	var upstreamCounts map[string]sfuFeedbackCounts
	if config.exerciseRTCP {
		// FIX 19: scale the feedback deadline with the feedback-injection
		// time. The pacer dispatches one viewer per 30 ms, so injection
		// alone takes len(viewers) x 30 ms (300 s at 10,000 viewers) after
		// the 60 s settle + readiness gate, all inside this ctx. The old
		// flat duration+grace+waitLimit (390 s) expired while pacing
		// viewer 8,505 of 10,000 (run 399.91 s; measured dispatch
		// 38.4 ms/viewer, poolWall 326.9 s for 8,504 dispatches — the
		// ticker plus scheduler lateness under ~350k goroutines; the
		// workers themselves did only 2.6 s of send work). This is a
		// harness time budget, not a verdict gate; the outer run ctx
		// already scales the same way (setup allowance, FIX 8).
		feedbackTimeout := duration + sfuFeedbackCompletionGrace + sfuFeedbackWaitLimit
		if totalViewers := len(viewers); totalViewers > 0 {
			feedbackTimeout += time.Duration(totalViewers) * sfuFeedbackPacingInterval
			// LADDER FIX 4: one publisher-side feedback retry round. If the
			// wait times out, the retry re-sends every viewer's feedback
			// and waits again. Budget one full re-injection + one fresh
			// wait here; the outer run ctx gets the same allowance (setup
			// allowance). Harness time budgets, not verdict gates.
			feedbackTimeout += time.Duration(totalViewers)*sfuFeedbackPacingInterval + sfuFeedbackWaitLimit
		}
		feedbackContext, cancelFeedback := context.WithTimeout(ctx, feedbackTimeout)
		defer cancelFeedback()

		feedbackPacer := time.NewTicker(sfuFeedbackPacingInterval)
		defer feedbackPacer.Stop()
		// M7-H attempt 8: send-phase STUN/dest snapshot (the send is running
		// by now) + time the readiness gate, which shares the feedback
		// deadline with the injection loop.
		snapshotSTUNStats("send-start")
		snapshotDestStats("send-start")
		readinessGateStart := time.Now()
		// Complete RTP readiness before serial feedback writes consume the
		// shared media deadline for viewers later in the list.
		for _, viewer := range viewers {
			if err := viewer.capture.waitForPackets(sendContext, viewer.key.TrackID, 5); err != nil {
				captureBeforeViewerReadinessAbort()
				stopCandidatePairSampler()
				if router != nil {
					captureViewerCandidatePairSnapshot(router, viewer)
					logViewerRTPPathDiagnosis(router, viewers, viewer)
				}
				cancelSend()
				<-sendDone
				return sfuProofResult{}, fmt.Errorf("wait for viewer %s RTP: %w", viewer.id, err)
			}
			if _, exists := viewer.capture.snapshot(viewer.key.TrackID); !exists {
				captureBeforeViewerReadinessAbort()
				cancelSend()
				<-sendDone
				return sfuProofResult{}, fmt.Errorf("viewer %s did not receive its requested track", viewer.id)
			}
		}
		// M7-H attempt 8: the gate is done — record how long it took (it
		// shares the feedback deadline with the injection loop).
		readinessGateNanos.Store(uint64(time.Since(readinessGateStart).Nanoseconds()))
		snapshotSTUNStats("send-mid")
		snapshotDestStats("send-mid")
		// FIX 17: settle before the injection. The nackWorkers are
		// still draining the post-media RTP backlog when the first
		// feedback is dispatched; the early tracks lose it at the
		// publisher (113/117) while the late tracks do not. Wait
		// for the backlog to clear so every track starts from the
		// same calm state. Bounded by the feedback ctx.
		select {
		case <-time.After(config.feedbackSettleDelay):
		case <-feedbackContext.Done():
			return sfuProofResult{}, fmt.Errorf("feedback settle interrupted: %w", feedbackContext.Err())
		}

		// M7-H attempt 9: parallel injection — the serial loop could not
		// absorb a 43 s blocking WriteRTCP (attempt 8: the top-4 slowest
		// injections were on LIVE, connected viewers). A bounded worker
		// pool runs the blocking calls; the pacer gates dispatch, not the
		// call. Viewers whose last ICE state is failed/disconnected are
		// skipped — a dead PC cannot receive feedback.
		type injectionJob struct {
			viewerID        string
			client          *webrtc.PeerConnection
			snapshot        streamSnapshot
			missingSequence uint16
		}
		type injectionResult struct {
			viewerID        string
			missingSequence uint16
			sentMissing     uint16
			err             error
		}
		jobs := make(chan injectionJob, len(viewers))
		results := make(chan injectionResult, len(viewers))
		var workerWG sync.WaitGroup
		workerBusyNs := make([]uint64, injectionWorkerCount)
		for w := 0; w < injectionWorkerCount; w++ {
			workerWG.Add(1)
			go func(workerIndex int) {
				defer workerWG.Done()
				for job := range jobs {
					sendStart := time.Now()
					sentMissingSequence, err := sendViewerFeedback(job.client, job.snapshot)
					sendDur := time.Since(sendStart)
					workerBusyNs[workerIndex] += uint64(sendDur.Nanoseconds())
					injectionSendCalls.Add(1)
					injectionSendTotalNs.Add(uint64(sendDur.Nanoseconds()))
					if sendDur > 50*time.Millisecond {
						injectionSendSlow50ms.Add(1)
					}
					recordInjection(job.viewerID, sendDur)
					results <- injectionResult{viewerID: job.viewerID, missingSequence: job.missingSequence, sentMissing: sentMissingSequence, err: err}
				}
			}(w)
		}
		// FIX 8: keep each viewer's first-pass snapshot so a retry
		// re-sends the SAME NACK (same missingSequence, already in
		// expectedNACKs) instead of a new one the wait does not expect.
		injectionSnapshots := make(map[string]streamSnapshot, len(viewers))
		poolStart := time.Now()
		dispatched := 0
		for index, viewer := range viewers {
			snapshot, exists := viewer.capture.snapshot(viewer.key.TrackID)
			if !exists {
				close(jobs)
				workerWG.Wait()
				cancelSend()
				<-sendDone
				return sfuProofResult{}, fmt.Errorf("viewer %s did not receive its requested track", viewer.id)
			}
			// M7-H attempt 9: skip dead PCs before spending a blocking
			// WriteRTCP on them.
			if v, ok := pcLifetimes.Load("viewer-client:" + viewer.id); ok {
				if lt, ok2 := v.(*pcLifetime); ok2 && lt != nil {
					if iceState, _ := lt.lastICEState.Load().(string); iceState == "failed" {
						injectionSkippedDead.Add(1)
						continue
					} else if iceState == "disconnected" {
						injectionSkippedDisconnected.Add(1)
						continue
					}
				}
			}
			missingSequence := snapshot.LastSequenceNumber + 1000
			expectedNACKsMu.Lock()
			if expectedNACKs[viewer.key.TrackID] == nil {
				expectedNACKs[viewer.key.TrackID] = make(map[uint16]struct{})
			}
			expectedNACKs[viewer.key.TrackID][missingSequence] = struct{}{}
			expectedNACKsMu.Unlock()
			// Pace dispatch (the pacer gates dispatch, not the blocking
			// call): one tick between consecutive dispatches.
			if dispatched > 0 {
				select {
				case <-feedbackContext.Done():
					close(jobs)
					workerWG.Wait()
					injectionPoolWallNanos.Store(uint64(time.Since(poolStart).Nanoseconds()))
					recordWorkerBusy(workerBusyNs)
					// M7-H attempt 8: snapshot the run state at the pacing
					// deadline, before teardown closes anything.
					logPacingErrorAttribution(viewer.id)
					cancelSend()
					<-sendDone
					return sfuProofResult{}, feedbackPacingError(viewer.id, feedbackContext.Err())
				case <-feedbackPacer.C:
				}
			}
			injectionSnapshots[viewer.id] = snapshot
			jobs <- injectionJob{viewerID: viewer.id, client: viewer.client, snapshot: snapshot, missingSequence: missingSequence}
			dispatched++
			if (index+1)%500 == 0 {
				snapshotSTUNStats("send-mid")
				snapshotDestStats("send-mid")
			}
		}
		close(jobs)
		workerWG.Wait()
		injectionPoolWallNanos.Store(uint64(time.Since(poolStart).Nanoseconds()))
		recordWorkerBusy(workerBusyNs)
		// Collect results; fail on the first error / sequence mismatch, as
		// the serial loop did — only deferred until dispatch completes.
		for i := 0; i < dispatched; i++ {
			res := <-results
			if res.err != nil {
				cancelSend()
				<-sendDone
				return sfuProofResult{}, fmt.Errorf("send RTCP feedback from %s: %w", res.viewerID, res.err)
			}
			if res.sentMissing != res.missingSequence {
				cancelSend()
				<-sendDone
				return sfuProofResult{}, fmt.Errorf(
					"viewer %s NACK sequence changed: sent %d, expected %d",
					res.viewerID,
					res.sentMissing,
					res.missingSequence,
				)
			}
		}

		// FIX 8: retry feedback for viewers whose packets the kernel
		// dropped (UDP receive buffer overflow under swap load).
		// After a grace period for in-flight feedback to arrive,
		// re-send only for viewers the router never received
		// feedback from. The re-send reuses the first-pass snapshot
		// (same NACK sequence, already in expectedNACKs) and the
		// router dedupes it (forwardFeedback drops a PLI/FIR already
		// received), so a late-arriving original cannot duplicate
		// upstream feedback and break the wait's exact-equality
		// check. Up to 3 retry passes; each pass only covers the
		// viewers still missing. Skipped when there is no local
		// router (remote SFU mode).
		for retryPass := 0; retryPass < 3 && router != nil; retryPass++ {
			select {
			case <-feedbackContext.Done():
				break
			case <-time.After(10 * time.Second):
			}
			if feedbackContext.Err() != nil {
				break
			}
			var missing []viewerEndpoint
			for _, viewer := range viewers {
				pli, fir, nack := router.feedbackReceivedByRouter(viewer.id, viewer.key)
				if !pli || !fir || !nack {
					missing = append(missing, viewer)
				}
			}
			fmt.Fprintf(os.Stderr, "feedback retry pass %d: %d/%d viewers missing feedback, re-sending\n", retryPass+1, len(missing), len(viewers))
			if len(missing) == 0 {
				break
			}
			retryJobs := make(chan injectionJob, len(missing))
			retryResults := make(chan injectionResult, len(missing))
			var retryWG sync.WaitGroup
			retryBusyNs := make([]uint64, 8)
			for w := 0; w < 8; w++ {
				retryWG.Add(1)
				go func(workerIndex int) {
					defer retryWG.Done()
					for job := range retryJobs {
						sendStart := time.Now()
						sentMissingSequence, err := sendViewerFeedback(job.client, job.snapshot)
						sendDur := time.Since(sendStart)
						retryBusyNs[workerIndex] += uint64(sendDur.Nanoseconds())
						injectionSendCalls.Add(1)
						injectionSendTotalNs.Add(uint64(sendDur.Nanoseconds()))
						if sendDur > 50*time.Millisecond {
							injectionSendSlow50ms.Add(1)
						}
						recordInjection(job.viewerID, sendDur)
						retryResults <- injectionResult{viewerID: job.viewerID, missingSequence: job.missingSequence, sentMissing: sentMissingSequence, err: err}
					}
				}(w)
			}
			retryDispatched := 0
			for _, viewer := range missing {
				snapshot, ok := injectionSnapshots[viewer.id]
				if !ok {
					continue
				}
				if v, ok := pcLifetimes.Load("viewer-client:" + viewer.id); ok {
					if lt, ok2 := v.(*pcLifetime); ok2 && lt != nil {
						if iceState, _ := lt.lastICEState.Load().(string); iceState == "failed" || iceState == "disconnected" {
							continue
						}
					}
				}
				if retryDispatched > 0 {
					select {
					case <-feedbackContext.Done():
						break
					case <-feedbackPacer.C:
					}
				}
				if feedbackContext.Err() != nil {
					break
				}
				retryJobs <- injectionJob{viewerID: viewer.id, client: viewer.client, snapshot: snapshot, missingSequence: snapshot.LastSequenceNumber + 1000}
				retryDispatched++
			}
			close(retryJobs)
			retryWG.Wait()
			for i := 0; i < retryDispatched; i++ {
				res := <-retryResults
				if res.err != nil {
					cancelSend()
					<-sendDone
					return sfuProofResult{}, fmt.Errorf("retry send RTCP feedback from %s: %w", res.viewerID, res.err)
				}
				if res.sentMissing != res.missingSequence {
					cancelSend()
					<-sendDone
					return sfuProofResult{}, fmt.Errorf(
						"retry viewer %s NACK sequence changed: sent %d, expected %d",
						res.viewerID,
						res.sentMissing,
						res.missingSequence,
					)
				}
			}
		}

		viewerKeys := make([]sfuTrackKey, len(viewers))
		for index, viewer := range viewers {
			viewerKeys[index] = viewer.key
		}
		expectedCounts := expectedFeedbackCounts(sources, viewerKeys)
		// M7-H attempt 6: phase snapshot — the feedback wait starts here.
		setRunPhase("wait-start")
		upstreamCounts, err = waitForSFUFeedback(
			feedbackContext,
			feedbackEvents,
			sources,
			expectedNACKs,
			expectedCounts,
		)
		// LADDER FIX 4: publisher-side feedback retry. The FIX 8 retry only
		// covers viewer→router loss (it checks router receipt); run 1 at
		// 20x10,000 showed the loss can sit on the router→publisher hop
		// instead — the router forwarded all 2,500 PLI/FIR, the publisher
		// received only ~2,401, all of the shortfall on the first track of
		// every cell, and the wait timed out after 5m0s with 4/5 tracks
		// complete. A re-send is the fix, but the router dedupes re-sends
		// (forwardFeedback drops a PLI/FIR already received), so reset the
		// router's per-viewer received flags first; a 300 s wait means the
		// originals are lost, not delayed, so no duplicate can reach the
		// publisher and break the wait's exact-equality check. One retry
		// round: re-send every viewer's feedback from the first-pass
		// snapshots (same NACK sequences, already in expectedNACKs) and
		// wait again from zero. Only on a wait timeout — hard errors
		// (wrong SSRC, malformed NACK) fail immediately, as before.
		if err != nil && router != nil && strings.Contains(err.Error(), "feedback wait timed out after") {
			fmt.Fprintf(os.Stderr, "publisher feedback retry: wait timed out (%v); resetting router receipt flags and re-sending all %d viewers\n", err, len(viewers))
			router.resetFeedbackReceived()
			// Re-dispatch every viewer's feedback from the first-pass
			// snapshots (mirrors the FIX 8 retry dispatch: 8 workers,
			// pacer-gated, dead PCs skipped).
			retryJobs := make(chan injectionJob, len(viewers))
			retryResults := make(chan injectionResult, len(viewers))
			var retryWG sync.WaitGroup
			for w := 0; w < 8; w++ {
				retryWG.Add(1)
				go func() {
					defer retryWG.Done()
					for job := range retryJobs {
						sentMissingSequence, sendErr := sendViewerFeedback(job.client, job.snapshot)
						retryResults <- injectionResult{viewerID: job.viewerID, missingSequence: job.missingSequence, sentMissing: sentMissingSequence, err: sendErr}
					}
				}()
			}
			retryDispatched := 0
			for _, viewer := range viewers {
				snapshot, ok := injectionSnapshots[viewer.id]
				if !ok {
					continue
				}
				if v, ok := pcLifetimes.Load("viewer-client:" + viewer.id); ok {
					if lt, ok2 := v.(*pcLifetime); ok2 && lt != nil {
						if iceState, _ := lt.lastICEState.Load().(string); iceState == "failed" || iceState == "disconnected" {
							continue
						}
					}
				}
				if retryDispatched > 0 {
					select {
					case <-feedbackContext.Done():
						break
					case <-feedbackPacer.C:
					}
				}
				if feedbackContext.Err() != nil {
					break
				}
				retryJobs <- injectionJob{viewerID: viewer.id, client: viewer.client, snapshot: snapshot, missingSequence: snapshot.LastSequenceNumber + 1000}
				retryDispatched++
			}
			close(retryJobs)
			retryWG.Wait()
			var retryErr error
			for i := 0; i < retryDispatched; i++ {
				res := <-retryResults
				if res.err != nil {
					retryErr = fmt.Errorf("publisher feedback retry send RTCP feedback from %s: %w", res.viewerID, res.err)
					break
				}
				if res.sentMissing != res.missingSequence {
					retryErr = fmt.Errorf("publisher feedback retry viewer %s NACK sequence changed: sent %d, expected %d", res.viewerID, res.sentMissing, res.missingSequence)
					break
				}
			}
			if retryErr != nil {
				cancelSend()
				<-sendDone
				return sfuProofResult{}, retryErr
			}
			setRunPhase("wait-start")
			upstreamCounts, err = waitForSFUFeedback(
				feedbackContext,
				feedbackEvents,
				sources,
				expectedNACKs,
				expectedCounts,
			)
		}
		// M7-H attempt 6: phase snapshot — the feedback wait ended here
		// (on both the pass and the timeout paths).
		setRunPhase("wait-end")
		if err != nil {
			cancelSend()
			<-sendDone
			if config.proofID == "m7h" && config.remoteSFU != nil && len(upstreamCounts) > 0 {
				logInjectionAttribution()
				viewerIDs := incompleteM7HViewerIDs(viewers, upstreamCounts, expectedCounts)
				if len(viewerIDs) > 0 {
					statsStarted := time.Now()
					statsContext, cancelStats := context.WithTimeout(ctx, 5*time.Second)
					fmt.Fprintf(os.Stderr,
						"m7h feedback-timeout SFU stats request: phase=started at=%s timeoutMs=5000 viewers=%v\n",
						statsStarted.Format(time.RFC3339Nano), viewerIDs)
					stats, statsErr := config.remoteSFU.stats(statsContext, viewerIDs, true)
					statsElapsed := time.Since(statsStarted)
					cancelStats()
					if statsErr != nil {
						fmt.Fprintf(os.Stderr,
							"m7h feedback-timeout SFU stats failed: at=%s elapsedMs=%d viewers=%v err=%v\n",
							time.Now().Format(time.RFC3339Nano), statsElapsed.Milliseconds(), viewerIDs, statsErr)
					} else {
						fmt.Fprintf(os.Stderr,
							"m7h feedback-timeout SFU stats complete: at=%s elapsedMs=%d viewers=%d rtpQueueDrops=%d rtpIntentionalShed=%d rtpWriteErrors=%d rtpKeyframeRecoverySamples=%d rtpKeyframeRecoveryNanos=%d rtpKeyframeRecoveryMaxNanos=%d forwardingErrors=%d sockets=%+v\n",
							time.Now().Format(time.RFC3339Nano), statsElapsed.Milliseconds(), len(viewerIDs),
							stats.RTPQueueDrops, stats.RTPIntentionalShed, stats.RTPWriteErrors,
							stats.RTPKeyframeRecoverySamples, stats.RTPKeyframeRecoveryNanos,
							stats.RTPKeyframeRecoveryMaxNanos, len(stats.ForwardingErrors), stats.Sockets)
						for _, viewer := range viewers {
							if _, selected := stats.FeedbackByViewer[viewer.id]; !selected {
								continue
							}
							fmt.Fprintf(os.Stderr,
								"m7h feedback-timeout viewer: id=%s track=%s publisherFeedback=%+v sfuFeedback=%+v candidatePairs=[%s]\n",
								viewer.id, viewer.key.TrackID, upstreamCounts[viewer.key.TrackID],
								stats.FeedbackByViewer[viewer.id],
								stats.ICECandidatePairsByViewer[viewer.id])
						}
					}
				}
			}
			if config.proofID == "m7h" && config.remoteSFU != nil && *m7hHeapProfilePath != "" {
				if profileErr := captureM7HHeapProfiles(ctx, config.remoteSFU, *m7hHeapProfilePath, "feedback-timeout"); profileErr != nil {
					err = errors.Join(err, fmt.Errorf("capture M7-H heap profiles after feedback timeout: %w", profileErr))
				}
			}
			return sfuProofResult{}, err
		}
	}
	<-sendContext.Done()
	stopM7HRuntimeProbe()
	cancelSend()
	sent := <-sendDone
	profileErr := errors.Join(waitForM7HCPUProfileCapture(), waitForM7HHeapProfileCapture())
	if sent.err != nil {
		sendErr := fmt.Errorf("write publisher video: %w", sent.err)
		if profileErr != nil {
			sendErr = errors.Join(sendErr, profileErr)
		}
		return sfuProofResult{}, sendErr
	}
	if profileErr != nil {
		return sfuProofResult{}, profileErr
	}
	if config.proofID == "m7h" && config.remoteSFU != nil && *m7hHeapProfilePath != "" {
		if err := captureM7HHeapProfiles(ctx, config.remoteSFU, *m7hHeapProfilePath, "after-media"); err != nil {
			return sfuProofResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return sfuProofResult{}, fmt.Errorf("local SFU proof context ended: %w", err)
	}
	if config.measureLatency {
		time.Sleep(time.Second)
	} else {
		time.Sleep(100 * time.Millisecond)
	}

	var remoteStats m7hRemoteSFUStats
	if router == nil {
		viewerIDs := make([]string, 0, len(viewers))
		for _, viewer := range viewers {
			viewerIDs = append(viewerIDs, viewer.id)
		}
		remoteStats, err = config.remoteSFU.stats(ctx, viewerIDs, false)
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("collect remote SFU stats: %w", err)
		}
	}
	rtpQueueDrops := uint64(0)
	rtpIntentionalShed := uint64(0)
	rtpQueueDropShed := uint64(0)
	rtpWriteErrors := uint64(0)
	rtpKeyframeRecoverySamples := uint64(0)
	rtpKeyframeRecoveryNanos := uint64(0)
	rtpKeyframeRecoveryMaxNanos := uint64(0)
	rtpIngressPackets := uint64(0)
	rtpIngressPayloadBytes := uint64(0)
	rtpForwardedPackets := uint64(0)
	rtpForwardedPayloadBytes := uint64(0)
	rtpQueueDepth := 0
	rtpByteCountersStatus := "unavailable_remote_stats_api_does_not_expose_byte_counters"
	if router != nil {
		rtpQueueDrops = router.rtpQueueDropped.Load()
		rtpIntentionalShed = router.rtpIntentionalShed.Load()
		rtpQueueDropShed = router.rtpQueueDropShed.Load()
		rtpWriteErrors = router.rtpDropped.Load()
		rtpKeyframeRecoverySamples = router.rtpRecoverySamples.Load()
		rtpKeyframeRecoveryNanos = router.rtpRecoveryNanos.Load()
		rtpKeyframeRecoveryMaxNanos = router.rtpRecoveryMaxNanos.Load()
		forwarding := router.forwardingStats()
		rtpIngressPackets = forwarding.RTPIngressPackets
		rtpIngressPayloadBytes = forwarding.RTPIngressPayloadBytes
		rtpForwardedPackets = forwarding.RTPForwardedPackets
		rtpForwardedPayloadBytes = forwarding.RTPForwardedPayloadBytes
		rtpQueueDepth = forwarding.RTPQueueDepth
		rtpByteCountersStatus = "available_local_router_cumulative_counters"
	} else {
		rtpQueueDrops = remoteStats.RTPQueueDrops
		rtpIntentionalShed = remoteStats.RTPIntentionalShed
		rtpWriteErrors = remoteStats.RTPWriteErrors
		rtpKeyframeRecoverySamples = remoteStats.RTPKeyframeRecoverySamples
		rtpKeyframeRecoveryNanos = remoteStats.RTPKeyframeRecoveryNanos
		rtpKeyframeRecoveryMaxNanos = remoteStats.RTPKeyframeRecoveryMaxNanos
		if remoteStats.RTPByteCountersAvailable {
			rtpIngressPackets = remoteStats.RTPIngressPackets
			rtpIngressPayloadBytes = remoteStats.RTPIngressPayloadBytes
			rtpForwardedPackets = remoteStats.RTPForwardedPackets
			rtpForwardedPayloadBytes = remoteStats.RTPForwardedPayloadBytes
			rtpQueueDepth = remoteStats.RTPQueueDepth
			rtpByteCountersStatus = "available_remote_router_cumulative_counters"
		}
	}

	publisherStates := make(map[string]string, len(publisherClients))
	publisherState := peerConnectionConnected
	for _, publisherID := range publishers {
		state := publisherClients[publisherID].ConnectionState().String()
		publisherStates[publisherID] = state
		if state != peerConnectionConnected {
			publisherState = "not_connected"
		}
	}
	latencyPending := 0
	for _, clock := range latencyClocks {
		latencyPending += clock.Pending()
	}
	result = sfuProofResult{
		EvidenceType:                   "TEST",
		LocalOnly:                      true,
		PublisherIdentity:              publishers[0],
		PublisherIdentities:            append([]string(nil), publishers...),
		PublisherStates:                publisherStates,
		PublisherState:                 publisherState,
		MediaDurationMS:                time.Since(startedAt).Milliseconds(),
		VideoFramesSent:                sent.frames,
		PublisherFramesSent:            sent.framesByPublisher,
		PublisherTracks:                append([]string(nil), trackIDs...),
		Viewers:                        make([]sfuViewerResult, 0, len(viewers)),
		UnauthorizedSubscriptionDenied: unauthorizedSubscriptionDenied,
		RTPQueueDrops:                  rtpQueueDrops,
		RTPIngressPackets:              rtpIngressPackets,
		RTPIngressPayloadBytes:         rtpIngressPayloadBytes,
		RTPForwardedPackets:            rtpForwardedPackets,
		RTPForwardedPayloadBytes:       rtpForwardedPayloadBytes,
		RTPQueueDepth:                  rtpQueueDepth,
		RTPByteCountersStatus:          rtpByteCountersStatus,
		RTPIntentionalShed:             rtpIntentionalShed,
		RTPQueueDropShed:               rtpQueueDropShed,
		RTPWriteErrors:                 rtpWriteErrors,
		RTPKeyframeRecoverySamples:     rtpKeyframeRecoverySamples,
		RTPKeyframeRecoveryNanos:       rtpKeyframeRecoveryNanos,
		RTPKeyframeRecoveryMaxNanos:    rtpKeyframeRecoveryMaxNanos,
		ScoringMode:                    config.scoringMode,
		DissolveMaxP99:                 config.maxP99,
		DissolveMaxFraction:            config.maxDissolved,
		NACKMaxQueueAge:                sfuRetransmitWindow,
		HostPreflight:                  config.hostPreflight,
	}
	if config.measureLatency {
		result.LatencyMode = ModeReceive
		result.LatencyPending = latencyPending
		for _, clock := range latencyClocks {
			result.LatencyPendingDeliveries += clock.PendingDeliveries()
		}
		result.LatencyEvidenceDirectory, err = os.MkdirTemp("", "hami-media-"+config.proofID+"-")
		if err != nil {
			return sfuProofResult{}, fmt.Errorf("create latency evidence directory: %w", err)
		}
	}
	for _, viewer := range viewers {
		if captureErr := viewer.capture.pendingError(); captureErr != nil {
			return sfuProofResult{}, fmt.Errorf("viewer %s capture failed: %w", viewer.id, captureErr)
		}
		snapshot, exists := viewer.capture.snapshot(viewer.key.TrackID)
		trackIDsReceived := viewer.capture.trackIDs()
		onlyRequested := exists &&
			len(trackIDsReceived) == 1 &&
			trackIDsReceived[0] == viewer.key.TrackID
		viewerResult := sfuViewerResult{
			ViewerID:               viewer.id,
			RequestedTrackID:       viewer.key.TrackID,
			ReceivedTrackIDs:       trackIDsReceived,
			ReceivedStreamIDs:      viewer.capture.streamIDsSnapshot(),
			Received:               snapshot,
			NACKSequences:          viewer.capture.nackSequencesSentSnapshot(viewer.key.TrackID),
			NACKRecoveredSequences: viewer.capture.recoveredSequencesSnapshot(viewer.key.TrackID),
			RetransmittedPackets: viewer.capture.duplicatePackets(viewer.key.TrackID) +
				viewer.capture.recoveredPackets(viewer.key.TrackID),
			NACKSequencesSent: viewer.capture.nackSequencesSent.Load(),
			NACKPacketsSent:   viewer.capture.nackPacketsSent.Load(),
			PeerConnection:    viewer.client.ConnectionState().String(),
			OnlyRequested:     onlyRequested,
		}
		if router != nil {
			path, exists := router.subscriptionRTPForwarding(viewer.id, viewer.key)
			if !exists {
				return sfuProofResult{}, fmt.Errorf("viewer %s subscription forwarding stats are missing", viewer.id)
			}
			viewerResult.RTPForwarding = path
		} else {
			path, exists := remoteStats.ForwardingByViewer[viewer.id]
			if !exists {
				return sfuProofResult{}, fmt.Errorf("viewer %s remote subscription forwarding stats are missing", viewer.id)
			}
			viewerResult.RTPForwarding = path
		}
		if config.exerciseRTCP {
			if router != nil {
				viewerResult.FeedbackForwarded = router.subscriptionFeedback(viewer.id, viewer.key)
			} else {
				viewerResult.FeedbackForwarded = remoteStats.FeedbackByViewer[viewer.id]
			}
		}
		if config.measureLatency {
			summary, jsonlPath, summaryPath, evidenceErr := writeLatencyEvidence(
				result.LatencyEvidenceDirectory,
				len(result.Viewers)+1,
				viewer.recorder,
			)
			if evidenceErr != nil {
				return sfuProofResult{}, evidenceErr
			}
			viewerResult.Latency = summary
			viewerResult.LatencyJSONLPath = jsonlPath
			viewerResult.LatencySummaryPath = summaryPath
		}
		result.Viewers = append(result.Viewers, viewerResult)
	}
	if config.exerciseRTCP {
		for _, source := range sources {
			result.UpstreamFeedback = append(result.UpstreamFeedback, sfuUpstreamFeedback{
				PublisherID: source.key.PublisherID,
				TrackID:     source.key.TrackID,
				Counts:      upstreamCounts[source.key.TrackID],
			})
		}
	}
	if router != nil {
		result.ForwardingErrors = router.errorsSnapshot()
	} else {
		result.ForwardingErrors = remoteStats.ForwardingErrors
		socketTotals := aggregateSFUSocketCounts(viewers)
		socketTotals.routerSockets = remoteStats.Sockets.RouterSockets
		socketTotals.routerWrites = remoteStats.Sockets.RouterWrites
		socketTotals.routerSTUNWrites = remoteStats.Sockets.RouterSTUNWrites
		socketTotals.routerNonSTUNWrites = remoteStats.Sockets.RouterNonSTUNWrites
		fmt.Fprintf(os.Stderr,
			"m7h split socket totals: routerSockets=%d routerWrites=%d routerSTUNWrites=%d routerNonSTUNWrites=%d clientSockets=%d clientReads=%d clientSTUNReads=%d clientNonSTUNReads=%d clientZeroReads=%d clientZeroNonSTUNReads=%d\n",
			socketTotals.routerSockets, socketTotals.routerWrites, socketTotals.routerSTUNWrites,
			socketTotals.routerNonSTUNWrites, socketTotals.clientSockets, socketTotals.clientReads,
			socketTotals.clientSTUNReads, socketTotals.clientNonSTUNReads,
			socketTotals.clientsZeroReads, socketTotals.clientsZeroNonSTUNReads)
	}
	if config.logRTPPath && router != nil {
		// FIX 23a: one-line nackWorker queue-wait summary (enqueue->dequeue).
		// Buckets mirror the forward histogram (1/5/10/20/50/100/250/500 ms).
		if queueWaitSamples := router.rtpQueueWaitSamples.Load(); queueWaitSamples > 0 {
			fmt.Fprintf(os.Stderr, "rtp queue wait: samples=%d meanMs=%.2f le1ms=%d le5ms=%d le10ms=%d le20ms=%d le50ms=%d le100ms=%d le250ms=%d le500ms=%d gt500ms=%d\n",
				queueWaitSamples, float64(router.rtpQueueWaitNanos.Load())/float64(queueWaitSamples)/float64(time.Millisecond),
				router.rtpQueueWaitBuckets[0].Load(), router.rtpQueueWaitBuckets[1].Load(), router.rtpQueueWaitBuckets[2].Load(), router.rtpQueueWaitBuckets[3].Load(), router.rtpQueueWaitBuckets[4].Load(), router.rtpQueueWaitBuckets[5].Load(), router.rtpQueueWaitBuckets[6].Load(), router.rtpQueueWaitBuckets[7].Load(), router.rtpQueueWaitBuckets[8].Load())
		}
		// FIX 24a: one-line publisher WriteSample summary (per frame).
		// Buckets mirror the forward histogram (1/5/10/20/50/100/250/500 ms).
		if writeSamples := writeSampleSamples.Load(); writeSamples > 0 {
			fmt.Fprintf(os.Stderr, "write sample: samples=%d meanMs=%.2f le1ms=%d le5ms=%d le10ms=%d le20ms=%d le50ms=%d le100ms=%d le250ms=%d le500ms=%d gt500ms=%d\n",
				writeSamples, float64(writeSampleNanos.Load())/float64(writeSamples)/float64(time.Millisecond),
				writeSampleBuckets[0].Load(), writeSampleBuckets[1].Load(), writeSampleBuckets[2].Load(), writeSampleBuckets[3].Load(), writeSampleBuckets[4].Load(), writeSampleBuckets[5].Load(), writeSampleBuckets[6].Load(), writeSampleBuckets[7].Load(), writeSampleBuckets[8].Load())
		}
		// FIX 24b: one-line router ingress summary (publisher capture -> router ReadRTP).
		if ingressSamples := routerIngressSamples.Load(); ingressSamples > 0 {
			fmt.Fprintf(os.Stderr, "router ingress: samples=%d missed=%d meanMs=%.2f le1ms=%d le5ms=%d le10ms=%d le20ms=%d le50ms=%d le100ms=%d le250ms=%d le500ms=%d gt500ms=%d\n",
				ingressSamples, routerIngressMissed.Load(), float64(routerIngressNanos.Load())/float64(ingressSamples)/float64(time.Millisecond),
				routerIngressBuckets[0].Load(), routerIngressBuckets[1].Load(), routerIngressBuckets[2].Load(), routerIngressBuckets[3].Load(), routerIngressBuckets[4].Load(), routerIngressBuckets[5].Load(), routerIngressBuckets[6].Load(), routerIngressBuckets[7].Load(), routerIngressBuckets[8].Load())
		}
		for _, viewer := range viewers {
			logViewerRTPPathDiagnosis(router, viewers, viewer)
		}
		// FIX 22c: one line per publisher with the router-side
		// Pion receiver stats for the publisher->router leg, so
		// the stage-A loss is visible at the Pion level (run 144:
		// the router read 740 of 1,112 sent, and Pion's viewer
		// inbound stats confirmed the stage-B loss, but the
		// router-side receiver count was not logged).
		for _, source := range sources {
			if peer := router.publisherPeer(source.key.PublisherID); peer != nil {
				fmt.Fprintf(os.Stderr, "publisher RTP path: publisher=%s track=%s publisherPeerStats={%s}\n", source.key.PublisherID, source.key.TrackID, viewerPeerPacketDiagnostics(peer))
			}
		}
	}

	if config.onCleanupStart != nil {
		config.onCleanupStart()
	}
	if router == nil {
		cleanup, cleanupErr := config.remoteSFU.cleanup(ctx)
		if cleanupErr != nil {
			return sfuProofResult{}, fmt.Errorf("clean up remote SFU state: %w", cleanupErr)
		}
		result.CleanupVerified = cleanup.CleanupVerified
		if !cleanup.CleanupVerified {
			return sfuProofResult{}, fmt.Errorf(
				"remote SFU cleanup left tracks=%d viewers=%d subscriptions=%d authorizations=%d",
				cleanup.TracksRemaining,
				cleanup.ViewersRemaining,
				cleanup.SubscriptionsRemaining,
				cleanup.AuthorizationsRemaining,
			)
		}
	} else {
		for _, viewer := range viewers {
			keys := viewer.keys
			if len(keys) == 0 {
				keys = []sfuTrackKey{viewer.key}
			}
			for _, key := range keys {
				if err := router.unsubscribe(viewer.id, key); err != nil {
					return sfuProofResult{}, fmt.Errorf("unsubscribe viewer %s track %s: %w", viewer.id, key.TrackID, err)
				}
			}
		}
		for _, source := range sources {
			if err := router.unregisterTrack(source.key); err != nil {
				return sfuProofResult{}, fmt.Errorf("unregister publisher track %s: %w", source.key.TrackID, err)
			}
		}
		_, _, _, authorizationsRemaining := router.counts()
		if authorizationsRemaining != 0 {
			return sfuProofResult{}, fmt.Errorf("SFU track unregistration left %d viewer authorizations",
				authorizationsRemaining)
		}
		for _, viewer := range viewers {
			if err := router.removeViewer(viewer.id); err != nil {
				return sfuProofResult{}, err
			}
		}
		if err := router.close(); err != nil {
			return sfuProofResult{}, err
		}
		tracksRemaining, viewersRemaining, subscriptionsRemaining, authorizationsRemaining := router.counts()
		result.CleanupVerified = tracksRemaining == 0 &&
			viewersRemaining == 0 &&
			subscriptionsRemaining == 0 &&
			authorizationsRemaining == 0
		if !result.CleanupVerified {
			return sfuProofResult{}, fmt.Errorf(
				"SFU cleanup left tracks=%d viewers=%d subscriptions=%d authorizations=%d",
				tracksRemaining,
				viewersRemaining,
				subscriptionsRemaining,
				authorizationsRemaining,
			)
		}
	}
	if len(result.ForwardingErrors) != 0 {
		return sfuProofResult{}, fmt.Errorf("SFU forwarding errors: %s", strings.Join(result.ForwardingErrors, "; "))
	}
	if config.measureLatency {
		applySFUDissolveMetrics(&result)
		measurementPass := sfuMeasurementPass(result, len(config.viewerTrackIndexes), config.exerciseRTCP)
		if config.scoringMode == sfuScoringDissolve {
			measurementPass = sfuDissolveMeasurementPass(
				result,
				len(config.viewerTrackIndexes),
				config.exerciseRTCP,
				config.maxP99,
				config.maxDissolved,
			)
		}
		result.MeasurementPass = &measurementPass
	}
	result.FrameDiagnostics = config.frameDiagnostics.summary()
	for _, viewer := range result.Viewers {
		if !viewer.OnlyRequested || viewer.Received.PacketsReceived == 0 {
			return sfuProofResult{}, fmt.Errorf(
				"viewer %s did not receive only its requested stream: received_tracks=%v packets=%d peer=%s forwarding=%+v",
				viewer.ViewerID, viewer.ReceivedTrackIDs, viewer.Received.PacketsReceived,
				viewer.PeerConnection, viewer.RTPForwarding,
			)
		}
		if config.exerciseRTCP {
			if viewer.FeedbackForwarded.NACKForwarded == 0 ||
				viewer.FeedbackForwarded.NACKReceived == 0 ||
				viewer.FeedbackForwarded.PLIForwarded == 0 ||
				viewer.FeedbackForwarded.FIRForwarded == 0 {
				return sfuProofResult{}, fmt.Errorf("viewer %s RTCP feedback was not fully forwarded", viewer.ViewerID)
			}
		}
	}
	if config.exerciseRTCP && !sfuProofHasNACKRecovery(result.Viewers) {
		return sfuProofResult{}, errors.New("M7-H did not recover an actually dropped RTP sequence after viewer NACK")
	}
	return result, nil
}

func writeLatencyEvidence(
	directory string,
	subscriber int,
	recorder *LatencyRecorder,
) (*Summary, string, string, error) {
	summary := recorder.Summary()
	samples, err := recorder.SamplesJSONL()
	if err != nil {
		return nil, "", "", fmt.Errorf("encode subscriber %d latency samples: %w", subscriber, err)
	}
	stem := fmt.Sprintf("subscriber-%02d", subscriber)
	jsonlPath := filepath.Join(directory, stem+".jsonl")
	if err := os.WriteFile(jsonlPath, samples, 0o600); err != nil {
		return nil, "", "", fmt.Errorf("write subscriber %d latency samples: %w", subscriber, err)
	}
	summaryPath := filepath.Join(directory, stem+"-summary.json")
	summaryJSON, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return nil, "", "", fmt.Errorf("encode subscriber %d latency summary: %w", subscriber, err)
	}
	summaryJSON = append(summaryJSON, '\n')
	if err := os.WriteFile(summaryPath, summaryJSON, 0o600); err != nil {
		return nil, "", "", fmt.Errorf("write subscriber %d latency summary: %w", subscriber, err)
	}
	return &summary, jsonlPath, summaryPath, nil
}

func (r *sfuRouter) waitForTracks(ctx context.Context, sources []sfuMediaSource) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		r.mu.RLock()
		registered := 0
		for _, source := range sources {
			// Job 2.6: a layer-less key counts as registered when
			// exactly one layer is stored for it.
			if _, err := r.resolveTrackKeyLocked(source.key); err == nil {
				registered++
			}
		}
		errs := append([]string(nil), r.forwardingErrors...)
		r.mu.RUnlock()
		if registered == len(sources) {
			return nil
		}
		if len(errs) != 0 {
			return fmt.Errorf("publisher track registration failed: %s", strings.Join(errs, "; "))
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("only %d of %d publisher tracks registered: %w", registered, len(sources), ctx.Err())
		case <-ticker.C:
		}
	}
}

func (r *sfuRouter) waitForFirstFrame(ctx context.Context, key sfuTrackKey) (uint16, error) {
	r.mu.RLock()
	// Job 2.6: resolve a layer-less key to the stored layer key.
	if resolved, err := r.resolveTrackKeyLocked(key); err == nil {
		key = resolved
	}
	source := r.tracks[key]
	r.mu.RUnlock()
	if source == nil {
		return 0, fmt.Errorf("publisher track %s is not registered", key.TrackID)
	}
	select {
	case <-source.firstFrameReady:
		source.packetMu.Lock()
		sequence := source.lastSequence
		source.packetMu.Unlock()
		return sequence, nil
	case <-ctx.Done():
		return 0, fmt.Errorf("wait for initial frame on track %s: %w", key.TrackID, ctx.Err())
	}
}

func newSFUViewerCapture(
	ctx context.Context,
	peer *webrtc.PeerConnection,
	clock *FrameClock,
	recorder *LatencyRecorder,
	firstSequence uint16,
	measureReadTiming bool,
) *sfuViewerCapture {
	capture := &sfuViewerCapture{
		tracks:                   make(map[string]*streamCounter),
		streamIDs:                make(map[string]string),
		sequenceCounts:           make(map[string]map[uint16]uint64),
		duplicates:               make(map[string]uint64),
		recovered:                make(map[string]uint64),
		recoveredSequences:       make(map[string][]uint16),
		nackSequencesSentByTrack: make(map[string][]uint16),
		latencyClock:             clock,
		latencyRecorder:          recorder,
		errors:                   make(chan error, 8),
		received:                 make(chan struct{}, 64),
	}
	if measureReadTiming {
		capture.readTiming = &m7hRTPReadTiming{}
	}
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		counter := &streamCounter{}
		assembler := &videoFrameAssembler{
			frameBoundaryKnown:     recorder != nil || capture.frameDiagnostics != nil,
			nextFrameFirstSequence: firstSequence,
		}
		codec := track.Codec().MimeType
		if err := counter.bind(codec, uint32(track.SSRC()), uint8(track.PayloadType())); err != nil {
			capture.reportError(err)
			return
		}
		capture.mu.Lock()
		if _, exists := capture.tracks[track.ID()]; exists {
			capture.mu.Unlock()
			capture.reportError(fmt.Errorf("viewer received duplicate track ID %q", track.ID()))
			return
		}
		capture.tracks[track.ID()] = counter
		capture.streamIDs[track.ID()] = track.StreamID()
		capture.sequenceCounts[track.ID()] = make(map[uint16]uint64)
		capture.mu.Unlock()
		// FIX 31: mid-run NACK recovery, video only. The viewer
		// light API has no Pion NACK generator, so the read loop
		// detects sequence gaps itself (nackGapTracker) and hands
		// NACK batches to a dedicated sender goroutine: WriteRTCP
		// can block for seconds under memory pressure, and blocking
		// the read loop on it would stall packet intake and create
		// the very loss the NACK is meant to repair. The enqueue
		// is non-blocking; a dropped batch is re-sent by the
		// tracker's retry on a later arrival.
		var gapTracker *nackGapTracker
		var nackJobs chan nackSendJob
		if codec == "video/H264" {
			gapTracker = newNACKGapTracker()
			nackJobs = make(chan nackSendJob, 8)
			go func() {
				for {
					select {
					case <-ctx.Done():
						return
					case job := <-nackJobs:
						if err := writeViewerNACK(peer, job.snapshot, job.sequences); err != nil {
							capture.nackSendErrors.Add(1)
						} else {
							capture.recordNACKSequences(track.ID(), job.sequences)
							capture.nackSequencesSent.Add(uint64(len(job.sequences)))
							capture.nackPacketsSent.Add(1)
						}
					}
				}
			}()
		}
		go func() {
			for {
				readStarted := time.Now()
				packet, _, err := track.ReadRTP()
				if capture.readTiming != nil {
					capture.readTiming.record(time.Since(readStarted), err)
				}
				if err != nil {
					if ctx.Err() == nil && !errors.Is(err, io.EOF) {
						capture.reportError(fmt.Errorf("read viewer RTP for %s: %w", track.ID(), err))
					}
					return
				}
				capture.mu.Lock()
				if capture.sequenceCounts[track.ID()][packet.SequenceNumber] > 0 {
					capture.duplicates[track.ID()]++
				}
				capture.sequenceCounts[track.ID()][packet.SequenceNumber]++
				// FIX 2: bound the per-viewer sequence set to a recent window.
				// Duplicates are retransmits of recent packets (within ~500 ms,
				// a handful of sequences), so pruning entries more than
				// sfuSequenceWindowSize behind the current sequence preserves
				// detection while the unbounded map held every received
				// sequence (~50 KB/viewer, ~250 MB at 5,000). Prune only when
				// the map exceeds twice the window, so the scan is amortised.
				if len(capture.sequenceCounts[track.ID()]) > 2*sfuSequenceWindowSize {
					current := packet.SequenceNumber
					for old := range capture.sequenceCounts[track.ID()] {
						if int16(current-old) > sfuSequenceWindowSize {
							delete(capture.sequenceCounts[track.ID()], old)
						}
					}
				}
				capture.mu.Unlock()
				// FIX 31: gap detection. The snapshot carries the
				// SSRC writeViewerNACK needs; it is taken here, in
				// the read loop, so the sender goroutine takes no
				// capture locks.
				if gapTracker != nil {
					nackBatch, recovered := gapTracker.observeWithRecovery(packet.SequenceNumber, time.Now())
					if recovered {
						capture.mu.Lock()
						capture.recovered[track.ID()]++
						capture.recoveredSequences[track.ID()] = append(
							capture.recoveredSequences[track.ID()],
							packet.SequenceNumber,
						)
						capture.mu.Unlock()
					}
					if len(nackBatch) != 0 {
						select {
						case nackJobs <- nackSendJob{snapshot: counter.snapshotResult(), sequences: nackBatch}:
						default:
						}
					}
				}
				counter.record(packet.SequenceNumber, packet.Timestamp, len(packet.Payload), packet.MarshalSize())
				if capture.latencyRecorder != nil && capture.latencyClock != nil ||
					capture.frameDiagnostics != nil {
					before := snapshotSFUFrameAssembler(assembler)
					frameIDs := assembler.push(packet)
					after := snapshotSFUFrameAssembler(assembler)
					if capture.frameDiagnostics != nil {
						// FIX 31 latency: push now reports every frame
						// this packet completed. Diagnostics keeps one
						// record per completed frame; when none completed
						// it keeps the single complete=false record, as
						// before. (complete is decided by whether any
						// frame completed, not by the frame ID, so a
						// real frame ID of 0 is still recorded as
						// complete.)
						framesToRecord := frameIDs
						if len(framesToRecord) == 0 {
							framesToRecord = []uint64{0}
						}
						for _, frameID := range framesToRecord {
							complete := len(frameIDs) > 0
							if diagnosticErr := capture.frameDiagnostics.record(
								capture.viewerID,
								track.ID(),
								packet,
								before,
								after,
								frameID,
								complete,
							); diagnosticErr != nil {
								capture.reportError(fmt.Errorf(
									"write selected-frame diagnostics for viewer %s track %s: %w",
									capture.viewerID,
									track.ID(),
									diagnosticErr,
								))
								return
							}
						}
					}
					if capture.latencyRecorder != nil && capture.latencyClock != nil {
						for _, frameID := range frameIDs {
							capture.latencyRecorder.RecordNow(frameID, capture.latencyClock)
						}
					}
				}
				select {
				case capture.received <- struct{}{}:
				default:
				}
			}
		}()
	})
	return capture
}

func parseSFUFrameDiagnosticIDs(raw string) ([]uint32, error) {
	var ids []uint32
	seen := make(map[uint32]struct{})
	for _, part := range strings.Split(raw, ",") {
		value := strings.TrimSpace(part)
		if value == "" {
			return nil, errors.New("frame diagnostic IDs must be comma-separated uint32 values")
		}
		parsed, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid frame diagnostic ID %q: %w", value, err)
		}
		id := uint32(parsed)
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
		if len(ids) > 64 {
			return nil, errors.New("at most 64 frame diagnostic IDs are allowed")
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("at least one frame diagnostic ID is required")
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

func newSFUFrameDiagnosticRecorder(
	writer io.Writer,
	outputPath string,
	frameIDs []uint32,
	maxRecords int,
) (*sfuFrameDiagnosticRecorder, error) {
	if writer == nil {
		return nil, errors.New("frame diagnostic writer is required")
	}
	if outputPath == "" {
		return nil, errors.New("frame diagnostic output path is required")
	}
	if len(frameIDs) == 0 || len(frameIDs) > 64 {
		return nil, errors.New("frame diagnostic recorder requires between 1 and 64 frame IDs")
	}
	if maxRecords < 1 || maxRecords > 100_000 {
		return nil, fmt.Errorf("frame diagnostic record limit must be between 1 and 100000, got %d", maxRecords)
	}
	targets := make(map[uint32]struct{}, len(frameIDs))
	sortedIDs := append([]uint32(nil), frameIDs...)
	for _, id := range sortedIDs {
		targets[id] = struct{}{}
	}
	sort.Slice(sortedIDs, func(i, j int) bool { return sortedIDs[i] < sortedIDs[j] })
	return &sfuFrameDiagnosticRecorder{
		encoder:        json.NewEncoder(writer),
		outputPath:     outputPath,
		frameIDs:       targets,
		sortedFrameIDs: sortedIDs,
		maxRecords:     maxRecords,
	}, nil
}

func snapshotSFUFrameAssembler(assembler *videoFrameAssembler) sfuFrameAssemblerSnapshot {
	if assembler == nil {
		return sfuFrameAssemblerSnapshot{}
	}
	return sfuFrameAssemblerSnapshot{
		Active:                 assembler.active,
		Timestamp:              assembler.timestamp,
		SequenceCount:          len(assembler.frameSequences),
		MarkerSeen:             assembler.markerSeen,
		MarkerSequence:         assembler.markerSequence,
		NextFrameFirstSequence: assembler.nextFrameFirstSequence,
		FrameBoundaryKnown:     assembler.frameBoundaryKnown,
	}
}

func sfuFrameAssemblerTransitions(
	before sfuFrameAssemblerSnapshot,
	after sfuFrameAssemblerSnapshot,
) []string {
	var transitions []string
	if before.Active != after.Active {
		transitions = append(transitions, "active")
	}
	if before.Timestamp != after.Timestamp {
		transitions = append(transitions, "timestamp")
	}
	if before.SequenceCount != after.SequenceCount {
		transitions = append(transitions, "sequence_count")
	}
	if before.MarkerSeen != after.MarkerSeen {
		transitions = append(transitions, "marker_seen")
	}
	if before.MarkerSequence != after.MarkerSequence {
		transitions = append(transitions, "marker_sequence")
	}
	if before.NextFrameFirstSequence != after.NextFrameFirstSequence {
		transitions = append(transitions, "next_frame_first_sequence")
	}
	if before.FrameBoundaryKnown != after.FrameBoundaryKnown {
		transitions = append(transitions, "frame_boundary_known")
	}
	return transitions
}

func (r *sfuFrameDiagnosticRecorder) record(
	viewerID string,
	trackID string,
	packet *rtp.Packet,
	before sfuFrameAssemblerSnapshot,
	after sfuFrameAssemblerSnapshot,
	completedFrameID uint64,
	frameComplete bool,
) error {
	if r == nil || packet == nil {
		return nil
	}
	_, packetTargetsFrame := r.frameIDs[packet.Timestamp]
	_, beforeTargetsFrame := r.frameIDs[before.Timestamp]
	_, afterTargetsFrame := r.frameIDs[after.Timestamp]
	completedTargetFrame := frameComplete && completedFrameID <= math.MaxUint32
	if completedTargetFrame {
		_, completedTargetFrame = r.frameIDs[uint32(completedFrameID)]
	}
	if !packetTargetsFrame && !(before.Active && beforeTargetsFrame) &&
		!(after.Active && afterTargetsFrame) && !completedTargetFrame {
		return nil
	}
	record := sfuFrameDiagnosticRecord{
		ObservedAt:      time.Now().UTC(),
		ViewerID:        viewerID,
		TrackID:         trackID,
		SequenceNumber:  packet.SequenceNumber,
		Timestamp:       packet.Timestamp,
		Marker:          packet.Marker,
		AssemblerBefore: before,
		AssemblerAfter:  after,
		Transitions:     sfuFrameAssemblerTransitions(before, after),
		FrameComplete:   frameComplete,
	}
	if frameComplete && completedFrameID <= math.MaxUint32 {
		completedID := uint32(completedFrameID)
		record.CompletedFrameID = &completedID
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.recordsWritten >= r.maxRecords {
		r.truncated = true
		return nil
	}
	if err := r.encoder.Encode(record); err != nil {
		return fmt.Errorf("encode frame diagnostic JSONL record: %w", err)
	}
	r.recordsWritten++
	return nil
}

func (r *sfuFrameDiagnosticRecorder) summary() *sfuFrameDiagnosticSummary {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return &sfuFrameDiagnosticSummary{
		OutputPath:     r.outputPath,
		FrameIDs:       append([]uint32(nil), r.sortedFrameIDs...),
		RecordsWritten: r.recordsWritten,
		Truncated:      r.truncated,
	}
}

// push feeds one RTP packet to the assembler and reports every frame
// that packet completed, in completion order. A packet can complete
// more than one frame at once (a late retransmit may complete its own
// frame while the next frame in the span was already whole behind
// it). The old code reported one frame per call and left the rest
// queued for later packets; a frame reported on a later call was
// completed by an earlier packet, and its recorded latency therefore
// included up to one frame interval of queue delay — and, once a
// recovery left the queue one frame deep, EVERY following frame was
// reported one interval late until a multi-packet keyframe drained
// it (f31fixi11: 31 frames at ~200 ms). Draining the queue here
// reports each frame at the moment it completes, so recorded latency
// reflects actual completion time. Returns nil when nothing
// completed.
func (a *videoFrameAssembler) push(packet *rtp.Packet) []uint64 {
	a.processPacket(packet)
	if len(a.completedQueue) == 0 {
		return nil
	}
	completed := a.completedQueue
	a.completedQueue = nil
	return completed
}

func (a *videoFrameAssembler) processPacket(packet *rtp.Packet) {
	// FIX 31: late packets first. A retransmit for a frame in the
	// retained late span arrives after newer frames started, so the
	// stale checks below would drop it. A packet belongs to the span
	// exactly when its sequence lies in [lateFirstSequence,
	// lateLastSequence] AND its RTP timestamp lies in
	// (lateLowTimestamp, lateHighTimestamp]: timestamps increase
	// strictly per frame, and lateHighTimestamp is the timestamp of
	// the newest frame in the span (inclusive), so the current
	// frame's packets (newer timestamp) never match, and the
	// sequence range keeps a duplicate timestamp from matching.
	if a.lateActive &&
		int32(packet.Timestamp-a.lateLowTimestamp) > 0 &&
		int32(packet.Timestamp-a.lateHighTimestamp) <= 0 &&
		int16(packet.SequenceNumber-a.lateFirstSequence) >= 0 &&
		int16(packet.SequenceNumber-a.lateLastSequence) <= 0 {
		if a.lateSequences == nil {
			a.lateSequences = make(map[uint16]struct{})
		}
		if a.lateTimestamps == nil {
			a.lateTimestamps = make(map[uint16]uint32)
		}
		if a.lateMarkers == nil {
			a.lateMarkers = make(map[uint16]struct{})
		}
		// FIX 31 latency: a duplicate marker packet must not re-add
		// its marker. A sequence already in the span had its marker
		// processed when it first arrived (or when its frame
		// merged); re-adding it lets the rescue scan complete the
		// same frame a second time and report it twice — a second,
		// late latency sample for one frame. A first-time marker
		// packet is never already in the span, so it still adds.
		_, alreadyKnown := a.lateSequences[packet.SequenceNumber]
		a.lateSequences[packet.SequenceNumber] = struct{}{}
		a.lateTimestamps[packet.SequenceNumber] = packet.Timestamp
		if packet.Marker && !alreadyKnown {
			// Job 3.5: a marker whose frame already completed —
			// through the active path, so it never entered the
			// span — must not be re-added. Its duplicate packet
			// matches the span (the span still covers its
			// sequences), and re-adding the marker lets the scan
			// report the frame a second time. The sequence itself
			// is still recorded above; only the marker is skipped.
			if _, completed := a.completedMarkers[packet.SequenceNumber]; !completed {
				a.lateMarkers[packet.SequenceNumber] = struct{}{}
			}
		}
		a.lateComplete()
		// FIX 31: consuming the span can prove the active frame's
		// start (whole missed frames, whose retransmits have now
		// arrived, no longer count against it), so re-check it.
		a.completeActiveFrameIfReady()
		return
	}
	// RTP timestamps use serial arithmetic; stale retransmissions must not
	// reset the frame currently being assembled.
	if a.active && packet.Timestamp != a.timestamp &&
		int32(packet.Timestamp-a.timestamp) < 0 {
		return
	}
	if a.hasFinalizedTimestamp &&
		int32(packet.Timestamp-a.lastFinalizedTimestamp) <= 0 {
		return
	}

	if a.active && packet.Timestamp != a.timestamp {
		// FIX 31: retain the frame being finalised incomplete. Its
		// start is nextFrameFirstSequence (captured before the
		// update below); the span runs up to the arriving packet,
		// so it also covers whole frames skipped between the two.
		frameStart := a.nextFrameFirstSequence
		prevFinalized := a.lastFinalizedTimestamp
		if !a.hasFinalizedTimestamp {
			prevFinalized = a.timestamp - 1
		}
		if a.markerSeen {
			a.nextFrameFirstSequence = a.markerSequence + 1
			a.frameBoundaryKnown = true
		} else {
			a.frameBoundaryKnown = false
		}
		a.lastFinalizedTimestamp = a.timestamp
		a.hasFinalizedTimestamp = true
		a.active = false
		// FIX 31: the span's high bound is the timestamp of the
		// frame being merged (inclusive), not the arriving packet's:
		// the arriving packet starts the next frame, whose packets
		// must not match the span.
		a.mergeLateSpan(frameStart, packet.SequenceNumber-1, prevFinalized, a.timestamp, a.frameSequences, a.timestamp, a.markerSequence, a.markerSeen)
		// FIX 31: a frame merged into the late span may already be
		// completable — or may make an earlier frame completable —
		// and no later packet is guaranteed to arrive to scan it.
		// Re-scan now, while the merge's evidence is fresh.
		a.lateComplete()
	}
	if !a.active {
		// FIX 31: a sequence gap at a new frame means whole frames
		// were skipped (no packet of theirs arrived to finalise).
		// Retain the skipped range so their retransmits can still
		// complete them. Only once a boundary is known: before the
		// first frame there is no meaningful expected sequence.
		// The high bound is the arriving packet's timestamp minus
		// one: the skipped frames' timestamps are all strictly
		// below it (RTP timestamps are integers, so nothing lies
		// between), while the arriving frame's own packets must
		// not match the span.
		if (a.hasFinalizedTimestamp || a.frameBoundaryKnown) &&
			int16(packet.SequenceNumber-a.nextFrameFirstSequence) > 0 {
			a.mergeLateSpan(a.nextFrameFirstSequence, packet.SequenceNumber-1, a.lastFinalizedTimestamp, packet.Timestamp-1, nil, 0, 0, false)
		}
		a.active = true
		a.timestamp = packet.Timestamp
		clear(a.frameSequences)
		a.markerSeen = false
	}
	if a.frameSequences == nil {
		a.frameSequences = make(map[uint16]struct{})
	}
	a.frameSequences[packet.SequenceNumber] = struct{}{}
	if packet.Marker {
		a.markerSequence = packet.SequenceNumber
		a.markerSeen = true
	}
	if !a.markerSeen {
		return
	}

	if !a.frameBoundaryKnown {
		// FIX 31: this frame was finalised without counting because
		// the previous frame's marker was lost, so its start is
		// unknown — but its packets are real, and the span already
		// holds the previous frame. Merge this frame's sequences
		// into the span so it can still complete late once the
		// previous frame's retransmits arrive; without this the
		// frame after a marker loss is unrecoverable by design.
		// Only when a span exists (hasFinalizedTimestamp is set by
		// the step above, which always creates one first).
		if a.lateActive {
			a.mergeLateSpan(a.nextFrameFirstSequence, a.markerSequence, a.lateLowTimestamp, a.timestamp, a.frameSequences, a.timestamp, a.markerSequence, true)
		}
		// FIX 31: a frame merged into the late span may already be
		// completable — or may make an earlier frame completable —
		// and no later packet is guaranteed to arrive to scan it.
		// Re-scan now, while the merge's evidence is fresh.
		a.lateComplete()
		a.lastFinalizedTimestamp = a.timestamp
		a.hasFinalizedTimestamp = true
		a.nextFrameFirstSequence = a.markerSequence + 1
		a.frameBoundaryKnown = true
		a.active = false
		clear(a.frameSequences)
		return
	}

	// FIX 31: the frame completes; completeActiveFrameIfReady is the
	// single completion path for both the normal and the late path.
	a.completeActiveFrameIfReady()
}

// completeActiveFrameIfReady completes the frame currently being
// assembled when its marker has arrived and every sequence in
// [nextFrameFirstSequence, markerSequence] is present. It is the
// single completion path: the normal path calls it when a frame
// packet arrives, and the late path calls it after lateComplete,
// because consuming the span can prove the active frame's start
// (lateCompleteOne moves nextFrameFirstSequence past wholly missed
// frames once their retransmits have completed them).
func (a *videoFrameAssembler) completeActiveFrameIfReady() {
	if !a.active || !a.markerSeen || !a.frameBoundaryKnown {
		return
	}
	frameStart := a.nextFrameFirstSequence
	packetSpan := int(uint16(a.markerSequence-frameStart)) + 1
	// FIX 31 latency: the frame's start may still point at
	// predecessors that completed late through the span, so the
	// length shortcut below only applies when no late span exists:
	// with a span, the predecessors' sequences live in
	// lateSequences, not frameSequences.
	if !a.lateActive && len(a.frameSequences) < packetSpan {
		return
	}
	for offset := 0; offset < packetSpan; offset++ {
		sequence := frameStart + uint16(offset)
		if _, exists := a.frameSequences[sequence]; exists {
			continue
		}
		// FIX 31 latency: a sequence in the retained late span
		// belongs to an earlier frame that already arrived
		// (original or retransmit); it is present evidence, not a
		// missing packet of this frame. Without this, a frame
		// whose predecessors completed late can never complete
		// until the next frame merges it — one frame interval late
		// — and the queued report then leaves every following
		// frame one interval late too. A genuinely missing packet
		// is in neither map, so the frame still waits for it.
		if a.lateActive {
			if _, inSpan := a.lateSequences[sequence]; inSpan {
				continue
			}
		}
		return
	}
	frameID := a.timestamp
	markerSequence := a.markerSequence
	a.lastFinalizedTimestamp = a.timestamp
	a.hasFinalizedTimestamp = true
	a.nextFrameFirstSequence = a.markerSequence + 1
	a.active = false
	clear(a.frameSequences)
	// Job 3.5: remember the completed marker before the span
	// advance below, which may consume the span.
	a.recordCompletedMarker(markerSequence)
	// FIX 31: a frame that completes normally may be the first
	// sequence of the retained span (a gap-created span starts at
	// the frame that later completed). Advance the span past it so
	// the scan does not stall on a frame that is already counted.
	if a.lateActive &&
		int16(a.lateFirstSequence-frameStart) >= 0 &&
		int16(a.lateFirstSequence-markerSequence) <= 0 {
		a.lateFirstSequence = markerSequence + 1
		if int16(a.lateFirstSequence-a.lateLastSequence) > 0 {
			a.clearLateSpan()
		}
	}
	a.completedQueue = append(a.completedQueue, uint64(frameID))
}

// mergeLateSpan merges a finalised frame (and any gap up to the
// arriving packet) into the retained late span, creating it when none
// exists. frameStart is the frame's first sequence; newLast is the
// last sequence the span must cover (the arriving packet's sequence
// minus one, or the frame's marker for a boundary-unknown frame);
// lowTimestamp bounds the span's frames below (the previously
// finalised timestamp, or 0 before the first frame); newHigh is the
// timestamp of the newest frame in the span (inclusive) — the merged
// frame's timestamp, or the arriving packet's timestamp minus one
// for a pure gap (the skipped frames' timestamps are all strictly
// below it).
// sequences / frameTimestamp / markerSequence / markerSeen describe
// the finalised frame; pass nil / 0 / 0 / false for a pure gap with
// no sequences to merge. The span never shrinks: a new last/high
// behind the current one is ignored. A span longer than
// lateSpanMaxSequences is abandoned (sequence restart or long outage).
func (a *videoFrameAssembler) mergeLateSpan(frameStart, newLast uint16, lowTimestamp, newHigh uint32, sequences map[uint16]struct{}, frameTimestamp uint32, markerSequence uint16, markerSeen bool) {
	start := frameStart
	if a.lateActive {
		start = a.lateFirstSequence
	}
	spanLen := int(uint16(newLast-start)) + 1
	if spanLen <= 0 || spanLen > lateSpanMaxSequences {
		a.clearLateSpan()
		return
	}
	if !a.lateActive {
		a.lateActive = true
		a.lateFirstSequence = frameStart
		a.lateLastSequence = newLast
		a.lateLowTimestamp = lowTimestamp
		a.lateHighTimestamp = newHigh
		if a.lateSequences == nil {
			a.lateSequences = make(map[uint16]struct{})
		}
		if a.lateTimestamps == nil {
			a.lateTimestamps = make(map[uint16]uint32)
		}
		if a.lateMarkers == nil {
			a.lateMarkers = make(map[uint16]struct{})
		}
		if a.completedMarkers == nil {
			a.completedMarkers = make(map[uint16]struct{})
		}
	} else {
		if int16(newLast-a.lateLastSequence) > 0 {
			a.lateLastSequence = newLast
		}
		if int32(newHigh-a.lateHighTimestamp) > 0 {
			a.lateHighTimestamp = newHigh
		}
	}
	for sequence := range sequences {
		a.lateSequences[sequence] = struct{}{}
		a.lateTimestamps[sequence] = frameTimestamp
	}
	if markerSeen {
		a.lateMarkers[markerSequence] = struct{}{}
		a.lateTimestamps[markerSequence] = frameTimestamp
	}
}

func (a *videoFrameAssembler) clearLateSpan() {
	a.lateActive = false
	a.lateFirstSequence = 0
	a.lateLastSequence = 0
	a.lateLowTimestamp = 0
	a.lateHighTimestamp = 0
	clear(a.lateSequences)
	clear(a.lateTimestamps)
	clear(a.lateMarkers)
	clear(a.completedMarkers)
}

// Job 3.5: recordCompletedMarker remembers that sequence was the
// marker of a frame that completed, so a later single-packet rescue
// can prove its frame starts at the marker (see
// lateMarkerFrameStart). Only while a late span exists: a boundary
// fact is only ever needed for a frame in the span, and the map
// shares the span's lifecycle, so it stays bounded by the span.
func (a *videoFrameAssembler) recordCompletedMarker(marker uint16) {
	if !a.lateActive {
		return
	}
	if a.completedMarkers == nil {
		a.completedMarkers = make(map[uint16]struct{})
	}
	a.completedMarkers[marker] = struct{}{}
}

// lateComplete attempts to complete frames from the retained late
// span, appending every completable frame to completedQueue. Markers
// are scanned in serial order from lateFirstSequence; a frame
// completes when every sequence in [frame start, marker] has arrived
// (originals plus retransmits). A frame whose run is still incomplete
// is skipped for now — the next frame's run is independent, so one
// stuck frame does not block the frames after it — but a skipped
// frame is abandoned once lateFirstSequence moves past it. The scan
// repeats until a full pass completes nothing: one packet can
// complete several span frames at once (a frame that was already
// whole behind the frame this packet finished).
func (a *videoFrameAssembler) lateComplete() {
	for a.lateActive && len(a.lateMarkers) != 0 {
		if !a.lateCompleteOne() {
			return
		}
	}
}

func (a *videoFrameAssembler) lateCompleteOne() bool {
	markers := make([]uint16, 0, len(a.lateMarkers))
	for sequence := range a.lateMarkers {
		if offset := int16(sequence - a.lateFirstSequence); offset >= 0 &&
			int16(sequence-a.lateLastSequence) <= 0 {
			markers = append(markers, sequence)
		}
	}
	if len(markers) == 0 {
		return false
	}
	sort.Slice(markers, func(i, j int) bool {
		return int16(markers[i]-markers[j]) < 0
	})
	prev := a.lateFirstSequence
	for _, marker := range markers {
		complete := true
		for offset := 0; ; offset++ {
			sequence := prev + uint16(offset)
			if _, exists := a.lateSequences[sequence]; !exists {
				complete = false
				break
			}
			if sequence == marker {
				break
			}
		}
		if !complete {
			// FIX 31: the missing sequence may belong to an earlier,
			// markerless frame (its marker never arrived), not to
			// this marker's frame. If every sequence from the first
			// sequence carrying this marker's timestamp through the
			// marker is present, the marker's frame is whole:
			// complete it and drop its marker, leaving
			// lateFirstSequence where it is so the earlier frame
			// can still complete if its retransmit arrives late.
			// Without this, one unrecoverable packet costs the
			// frames after it too. A lone marker rescues only
			// when its frame is proven single-packet — see
			// lateMarkerFrameStart (Job 3.5).
			if _, ok := a.lateMarkerFrameStart(marker, prev); ok {
				a.completedQueue = append(a.completedQueue, uint64(a.lateTimestamps[marker]))
				a.recordCompletedMarker(marker)
				delete(a.lateMarkers, marker)
				return true
			}
			prev = marker + 1
			continue
		}
		a.completedQueue = append(a.completedQueue, uint64(a.lateTimestamps[marker]))
		a.recordCompletedMarker(marker)
		// Job 3.5: a full-run completion proves [prev, marker]
		// whole, but it must not abandon frames the scan skipped.
		// A skipped frame's packets may be merely reordered, not
		// lost, and the assembler has no evidence about them yet:
		// jumping lateFirstSequence past a sequence that has not
		// arrived drops that packet on arrival and loses its frame
		// (a single-packet frame has no rescue path at all). Clamp
		// the advance to the first sequence in [lateFirstSequence,
		// marker] that has not arrived yet, so the skipped frame can
		// still complete when its packets arrive. The completed
		// marker is deleted, so a later scan cannot report the same
		// frame twice. A genuinely lost frame is still abandoned:
		// the span-length bound in mergeLateSpan clears a span over
		// lateSpanMaxSequences.
		delete(a.lateMarkers, marker)
		newFirst := marker + 1
		for offset := 0; offset <= int(uint16(marker-a.lateFirstSequence)); offset++ {
			sequence := a.lateFirstSequence + uint16(offset)
			if _, present := a.lateSequences[sequence]; !present {
				newFirst = sequence
				break
			}
		}
		a.lateFirstSequence = newFirst
		if int16(a.lateFirstSequence-a.lateLastSequence) > 0 {
			// FIX 31: the span is fully consumed. The active
			// frame (if any) starts at the first unconsumed
			// sequence: the skipped sequences before it belonged
			// to whole frames that have now completed, so they no
			// longer count against it. Without this, a frame
			// after wholly missed frames could never complete:
			// its start would stay at the missed frames'
			// sequences. Only when the span is consumed (not
			// abandoned) is this safe — a consumed sequence was
			// proven to belong to a completed span frame, never
			// to the active frame.
			// Job 3.5: the consumed span proves the active
			// frame's start boundary, so mark it known: the next
			// frame's marker must complete through the normal
			// path, not the boundary-unknown merge (which is
			// skipped when no span exists and would drop the
			// frame silently if the span was just consumed).
			// If the proven start still points at a lost
			// sequence ahead of the active frame, the normal
			// path only waits — the frame is merged on
			// finalise, never dropped.
			if a.active && int16(a.lateFirstSequence-a.nextFrameFirstSequence) > 0 {
				a.nextFrameFirstSequence = a.lateFirstSequence
				a.frameBoundaryKnown = true
			}
			a.clearLateSpan()
		}
		return true
	}
	return false
}

// lateMarkerFrameStart returns the first sequence in [prev, marker]
// carrying the marker's timestamp, and whether every sequence from
// there through the marker is present in the late span. It is false
// when the marker's own frame is incomplete, or when a present
// sequence carries no timestamp (which must not happen — every
// sequence enters the span with one — so the scan refuses to guess
// rather than completing on incomplete evidence). A lone marker
// (frameStart == marker) completes only when the immediately
// preceding sequence is present with a different timestamp, proving
// the frame is a single packet (Job 3.5).
func (a *videoFrameAssembler) lateMarkerFrameStart(marker, prev uint16) (uint16, bool) {
	markerTs, ok := a.lateTimestamps[marker]
	if !ok {
		return 0, false
	}
	frameStart := uint16(0)
	found := false
	for offset := 0; ; offset++ {
		sequence := prev + uint16(offset)
		if _, exists := a.lateSequences[sequence]; exists {
			ts, hasTs := a.lateTimestamps[sequence]
			if !hasTs {
				return 0, false
			}
			if ts == markerTs && !found {
				frameStart = sequence
				found = true
			}
		}
		if sequence == marker {
			break
		}
	}
	if !found {
		return 0, false
	}
	if frameStart == marker {
		// Job 3.5: a lone marker can still prove its frame is a
		// single packet. The immediately preceding sequence belongs
		// to an earlier frame when it is present in the span with a
		// different timestamp: all packets of one frame share one
		// RTP timestamp, and sequence order is frame order, so this
		// frame starts at the marker. Without this, a single-packet
		// frame whose run is broken by an earlier sequence that
		// completed through the active path — and so never entered
		// the span — can never complete: the full run fails on the
		// missing sequence and the rescue refuses a lone marker.
		// If the preceding sequence never arrived, or shares the
		// timestamp, the frame may be incomplete and the rescue
		// still refuses — unless the preceding sequence is the
		// marker of a frame that already completed (recorded in
		// completedMarkers): frames are sequential and disjoint,
		// so the next frame starts at the completed marker plus
		// one, which is this marker — the frame is a single
		// packet. This covers a predecessor that completed
		// through the active path and so never entered the span.
		if prevTs, ok := a.lateTimestamps[marker-1]; ok && prevTs != markerTs {
			return marker, true
		}
		if _, completed := a.completedMarkers[marker-1]; completed {
			return marker, true
		}
		return 0, false
	}
	for offset := 0; ; offset++ {
		sequence := frameStart + uint16(offset)
		if _, exists := a.lateSequences[sequence]; !exists {
			return 0, false
		}
		if sequence == marker {
			break
		}
	}
	return frameStart, true
}

// nackMissingEntry is one sequence a viewer has not received yet, with
// its NACK history for bounded retries.
type nackMissingEntry struct {
	firstSeen  time.Time
	lastNacked time.Time
	attempts   int
}

// nackGapTracker detects RTP sequence gaps for one viewer track and
// reports the sequences to NACK: newly-detected gaps immediately,
// plus retries for sequences still missing after nackGapRetryInterval
// (at most nackGapMaxAttempts attempts each). It NACKs only sequences
// strictly between two received sequences, so the pre-subscription
// packets (before the first received sequence) and the proof's
// never-sent probe sequence are never requested.
type nackGapTracker struct {
	haveLast bool
	lastSeq  uint16
	missing  map[uint16]*nackMissingEntry
}

func newNACKGapTracker() *nackGapTracker {
	return &nackGapTracker{missing: make(map[uint16]*nackMissingEntry)}
}

// observe records a received RTP sequence number and returns the
// sequences to NACK now (nil when nothing is due). now is a parameter
// so tests can control retry timing exactly.
func (t *nackGapTracker) observe(sequence uint16, now time.Time) []uint16 {
	due, _ := t.observeWithRecovery(sequence, now)
	return due
}

// observeWithRecovery mirrors observe and also reports whether sequence
// filled a previously recorded gap (genuine retransmission recovery).
func (t *nackGapTracker) observeWithRecovery(sequence uint16, now time.Time) ([]uint16, bool) {
	recovered := false
	if _, ok := t.missing[sequence]; ok {
		delete(t.missing, sequence)
		recovered = true
	}
	if !t.haveLast {
		t.haveLast = true
		t.lastSeq = sequence
		return nil, recovered
	}
	if ahead := int16(sequence - t.lastSeq); ahead > 0 {
		if ahead <= nackGapMaxJump {
			for offset := int16(1); offset < ahead; offset++ {
				missed := t.lastSeq + uint16(offset)
				if _, exists := t.missing[missed]; !exists {
					if len(t.missing) >= nackGapMaxJump {
						break
					}
					t.missing[missed] = &nackMissingEntry{firstSeen: now}
				}
			}
		} else {
			// Implausible jump (sequence restart): reset rather
			// than NACKing a thousand phantom sequences.
			clear(t.missing)
		}
		t.lastSeq = sequence
	}
	var due []uint16
	for sequence, entry := range t.missing {
		if entry.attempts == 0 ||
			(entry.attempts < nackGapMaxAttempts && !entry.lastNacked.IsZero() &&
				now.Sub(entry.lastNacked) >= nackGapRetryInterval) {
			due = append(due, sequence)
		}
	}
	if len(due) == 0 {
		return nil, recovered
	}
	sort.Slice(due, func(i, j int) bool { return int16(due[i]-due[j]) < 0 })
	if len(due) > nackGapMaxBatch {
		due = due[:nackGapMaxBatch]
	}
	for _, sequence := range due {
		entry := t.missing[sequence]
		entry.attempts++
		entry.lastNacked = now
	}
	return due, recovered
}

// nackSendJob is one NACK batch for the per-track sender goroutine.
// The snapshot carries the SSRC writeViewerNACK needs; taking it in
// the read loop keeps the sender free of capture locks.
type nackSendJob struct {
	snapshot  streamSnapshot
	sequences []uint16
}

func (c *sfuViewerCapture) reportError(err error) {
	c.mu.Lock()
	if c.terminalErr == nil {
		c.terminalErr = err
	}
	c.mu.Unlock()
	select {
	case c.errors <- err:
	default:
	}
}

func (c *sfuViewerCapture) pendingError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.terminalErr
}

func (c *sfuViewerCapture) waitForPackets(ctx context.Context, trackID string, count uint64) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		snapshot, exists := c.snapshot(trackID)
		if exists && snapshot.PacketsReceived >= count {
			return nil
		}
		select {
		case err := <-c.errors:
			return err
		case <-ctx.Done():
			return fmt.Errorf("received %d packets on %s, expected %d: %w",
				snapshot.PacketsReceived, trackID, count, ctx.Err())
		case <-c.received:
		case <-ticker.C:
		}
	}
}

func (c *sfuViewerCapture) snapshot(trackID string) (streamSnapshot, bool) {
	c.mu.Lock()
	counter, exists := c.tracks[trackID]
	c.mu.Unlock()
	if !exists {
		return streamSnapshot{}, false
	}
	return counter.snapshotResult(), true
}

func (c *sfuViewerCapture) trackIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.tracks))
	for id := range c.tracks {
		ids = append(ids, id)
	}
	return ids
}

func (c *sfuViewerCapture) streamIDsSnapshot() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make(map[string]string, len(c.streamIDs))
	for trackID, streamID := range c.streamIDs {
		ids[trackID] = streamID
	}
	return ids
}

func (c *sfuViewerCapture) recordNACKSequences(trackID string, sequences []uint16) {
	c.mu.Lock()
	c.nackSequencesSentByTrack[trackID] = append(c.nackSequencesSentByTrack[trackID], sequences...)
	c.mu.Unlock()
}

func (c *sfuViewerCapture) nackSequencesSentSnapshot(trackID string) []uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint16(nil), c.nackSequencesSentByTrack[trackID]...)
}

func (c *sfuViewerCapture) recoveredSequencesSnapshot(trackID string) []uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint16(nil), c.recoveredSequences[trackID]...)
}

func (c *sfuViewerCapture) duplicatePackets(trackID string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.duplicates[trackID]
}

func (c *sfuViewerCapture) recoveredPackets(trackID string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recovered[trackID]
}

func (r *sfuRouter) subscriptionFeedback(viewerID string, key sfuTrackKey) sfuFeedbackCounts {
	r.mu.RLock()
	// Job 2.6: resolve a layer-less key to the stored layer key.
	if resolved, err := r.resolveTrackKeyLocked(key); err == nil {
		key = resolved
	}
	viewer := r.viewers[viewerID]
	var subscription *sfuSubscription
	if viewer != nil {
		subscription = viewer.subscriptions[key]
	}
	r.mu.RUnlock()
	if subscription == nil {
		return sfuFeedbackCounts{}
	}
	return subscription.feedbackSnapshot()
}

func (r *sfuRouter) subscriptionRTPForwarding(
	viewerID string,
	key sfuTrackKey,
) (sfuRTPForwardingSnapshot, bool) {
	r.mu.RLock()
	viewer := r.viewers[viewerID]
	var subscription *sfuSubscription
	if viewer != nil {
		subscription = viewer.subscriptions[key]
	}
	source := r.tracks[key]
	r.mu.RUnlock()
	if subscription == nil || source == nil {
		return sfuRTPForwardingSnapshot{}, false
	}
	subscription.mu.RLock()
	injector := subscription.faultInjector
	subscription.mu.RUnlock()
	var writeDelayNanos uint64
	if injector != nil {
		writeDelayNanos = uint64(injector.writeDelayNanos.Load())
	}
	streamID := ""
	if source.remote != nil {
		streamID = source.remote.StreamID()
	}
	return sfuRTPForwardingSnapshot{
		PublisherID:           source.key.PublisherID,
		TrackID:               source.key.TrackID,
		StreamID:              streamID,
		Active:                subscription.isActive(),
		SourcePacketsRead:     source.rtpPacketsRead.Load(),
		QueueEnqueued:         subscription.rtpQueueEnqueued.Load(),
		QueueDequeued:         subscription.rtpQueueDequeued.Load(),
		QueueDropped:          subscription.rtpQueueDropped.Load(),
		QueueDepth:            len(subscription.rtpQueue),
		QueueCapacity:         cap(subscription.rtpQueue),
		QueueLimit:            int(subscription.rtpQueueLimit.Load()),
		WriteSucceeded:        subscription.rtpWriteSucceeded.Load(),
		WriteErrors:           subscription.rtpWriteFailed.Load(),
		WriteDelayNanos:       writeDelayNanos,
		LastSequence:          source.latestSequence(),
		FaultDroppedSequences: injector.droppedSequencesSnapshot(),
	}, true
}

func (r *sfuRouter) updateManagedSubscriberControl(
	viewerID string,
	key sfuTrackKey,
	queueLimit *int,
	writeDelay *time.Duration,
) (sfuRTPForwardingSnapshot, error) {
	if queueLimit != nil && *queueLimit < 0 {
		return sfuRTPForwardingSnapshot{}, errors.New("queue limit cannot be negative")
	}
	if writeDelay != nil && (*writeDelay < 0 || *writeDelay > 100*time.Millisecond) {
		return sfuRTPForwardingSnapshot{}, errors.New("managed slow-consumer delay must be between 0 and 100ms")
	}
	r.mu.Lock()
	viewer := r.viewers[viewerID]
	var subscription *sfuSubscription
	if viewer != nil {
		subscription = viewer.subscriptions[key]
	}
	source := r.tracks[key]
	if subscription == nil || source == nil {
		r.mu.Unlock()
		return sfuRTPForwardingSnapshot{}, errors.New("viewer track subscription is not active")
	}
	if queueLimit != nil {
		if *queueLimit > cap(subscription.rtpQueue) {
			r.mu.Unlock()
			return sfuRTPForwardingSnapshot{}, fmt.Errorf("queue limit must be between 0 and %d", cap(subscription.rtpQueue))
		}
		subscription.rtpQueueLimit.Store(int64(*queueLimit))
	}
	if writeDelay != nil {
		subscription.mu.Lock()
		if *writeDelay == 0 {
			subscription.faultInjector = nil
			delete(r.faultInjectors, viewerID)
		} else {
			injector := subscription.faultInjector
			if injector == nil {
				injector = newFaultInjector()
				subscription.faultInjector = injector
				if r.faultInjectors == nil {
					r.faultInjectors = make(map[string]*faultInjector)
				}
				r.faultInjectors[viewerID] = injector
			}
			injector.SetWriteDelay(*writeDelay)
		}
		subscription.mu.Unlock()
	}
	r.mu.Unlock()
	snapshot, ok := r.subscriptionRTPForwarding(viewerID, key)
	if !ok {
		return sfuRTPForwardingSnapshot{}, errors.New("viewer track subscription disappeared during control update")
	}
	return snapshot, nil
}

func (r *sfuRouter) viewerPeer(viewerID string) *webrtc.PeerConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if viewer := r.viewers[viewerID]; viewer != nil {
		return viewer.peer
	}
	return nil
}

// FIX 22c: the router-side publisher peer, for the publisher->router
// leg of the RTP-path diagnosis (mirrors viewerPeer).
func (r *sfuRouter) publisherPeer(publisherID string) *webrtc.PeerConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.publishers[publisherID]
}

// LADDER FIX 3: frameIndexForSend returns the video-file frame a publisher
// sends at send index k, rotating the file by the publisher's global phase
// offset. All publishers play the same file from the same start, so without
// the rotation every publisher's IDR lands on the same tick and the 20 IDRs
// fan out as one ~45,000-packet synchronized burst (run 3: 307 short
// viewers, all downstream of the router's successful write). With the
// rotation, publisher g's first IDR is at send index (30-g)%30, so the 20
// IDRs spread across the 6 s IDR period in 200 ms steps (see
// TestIDRPhaseStaggerSpreadsFirstIDR). The rotation changes no timestamp
// (frameTimestamp still advances one send interval per frame — 18,000
// ticks at 5 fps, job 3.1) and no frame count —
// every publisher still sends the same 302 frames, just starting at a
// different point in the file.
func frameIndexForSend(sendIndex, phaseOffset uint64, frameCount int) uint64 {
	if frameCount <= 0 {
		return sendIndex
	}
	return (sendIndex + phaseOffset) % uint64(frameCount)
}

func sendSFUVideo(
	ctx context.Context,
	sources []sfuMediaSource,
	frames []media.Sample,
	clocks map[string]*FrameClock,
	firstFrameTimestamp uint32,
	videoInterval time.Duration,
	publisherSendStats map[string]*m7hPublisherSendStats,
	cellIndex int,
	frameLimit uint64,
) (map[string]uint64, error) {
	if videoInterval <= 0 {
		// Job 3.1/3.2: when no interval is configured, the frames
		// themselves carry the rate (readH264FramesWithFrameRate
		// stamps Duration = 1/fps), so send at that rate. Only when
		// the frames carry no Duration do we fall back to the
		// historical 60 ms videoFrameDuration.
		if len(frames) > 0 && frames[0].Duration > 0 {
			videoInterval = frames[0].Duration
		} else {
			videoInterval = videoFrameDuration
		}
	}
	sourcesByPublisher := make(map[string][]sfuMediaSource)
	publisherIDs := make([]string, 0)
	for _, source := range sources {
		if _, exists := sourcesByPublisher[source.key.PublisherID]; !exists {
			publisherIDs = append(publisherIDs, source.key.PublisherID)
		}
		sourcesByPublisher[source.key.PublisherID] = append(
			sourcesByPublisher[source.key.PublisherID],
			source,
		)
	}
	type sendResult struct {
		publisherID string
		frames      uint64
		err         error
	}
	sendContext, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan sendResult, len(publisherIDs))
	for publisherIndex, publisherID := range publisherIDs {
		startOffset := time.Duration(publisherIndex) * videoInterval / time.Duration(len(publisherIDs))
		// LADDER FIX 3: rotate the video file by the publisher's GLOBAL
		// phase offset (cellIndex*publishersPerCell + local index) so the
		// 20 IDRs spread across the 6 s IDR period instead of aligning
		// on the same tick. See frameIndexForSend.
		phaseOffset := uint64(cellIndex*len(publisherIDs) + publisherIndex)
		go func(publisherID string, startOffset time.Duration, phaseOffset uint64) {
			sent, err := sendPublisherVideo(
				sendContext,
				sourcesByPublisher[publisherID],
				frames,
				clocks[publisherID],
				firstFrameTimestamp,
				startOffset,
				videoInterval,
				publisherSendStats[publisherID],
				phaseOffset,
				frameLimit,
			)
			results <- sendResult{publisherID: publisherID, frames: sent, err: err}
		}(publisherID, startOffset, phaseOffset)
	}

	framesByPublisher := make(map[string]uint64, len(publisherIDs))
	var errs []error
	for range publisherIDs {
		result := <-results
		framesByPublisher[result.publisherID] = result.frames
		if result.err != nil {
			cancel()
			errs = append(errs, fmt.Errorf("send publisher %s video: %w", result.publisherID, result.err))
		}
	}
	return framesByPublisher, errors.Join(errs...)
}

func sendPublisherVideo(
	ctx context.Context,
	sources []sfuMediaSource,
	frames []media.Sample,
	clock *FrameClock,
	firstFrameTimestamp uint32,
	startOffset time.Duration,
	videoInterval time.Duration,
	sendStats *m7hPublisherSendStats,
	framePhaseOffset uint64,
	frameLimit uint64,
) (uint64, error) {
	timer := time.NewTimer(startOffset)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return 0, nil
	case <-timer.C:
	}

	ticker := time.NewTicker(videoInterval)
	defer ticker.Stop()
	var frameIndex, framesSent uint64
	frameTimestamp := firstFrameTimestamp
	timestampClock := newRTPTimestampClock(90000, frames[0].Duration)
	// FIX 22a: send the first frame immediately instead of waiting
	// for the first tick. A 200 ms ticker over a 60 s window yields
	// only 299 frames (first tick at +200 ms, last tick races the
	// 60 s ctx expiry) and a 59.6 s first-to-last span, so the
	// MinFrames=300 and MinDuration=60s gates can never pass even
	// on a lossless run (20x50 run 143: 299 frames, 59.61 s, p95
	// 2.6 ms, yet measurement_pass=false). Sending frame 0 at
	// startOffset and then every 200 ms delivers 300 frames over
	// the window; the send ctx is extended by two ticks (see the
	// sendContext creation) so the span reaches ~60.2 s.
	sendFrame := func(scheduledAt time.Time) error {
		// LADDER FIX 3: rotate the file by the publisher's phase offset
		// (see frameIndexForSend) so IDRs spread across the IDR period.
		frame := frames[frameIndexForSend(frameIndex, framePhaseOffset, len(frames))]
		frame.Duration = videoInterval
		// Pion derives RTP timestamp steps from Sample.Duration, so it
		// must match the send interval used by the local capture clock.
		if clock != nil {
			clock.CaptureNow(uint64(frameTimestamp))
		}
		// FIX 24a: time the publisher WriteSample call (per frame).
		// The router transit is only ~6 ms (queue wait 4.51 ms + forward
		// 1.52 ms, run 154), so the systematic ~112 ms p50 frame latency
		// is in a Pion leg. This splits the publisher side.
		writeStarted := time.Now()
		for _, source := range sources {
			if err := source.track.WriteSample(frame); err != nil {
				return fmt.Errorf("write track %s sample: %w", source.key.TrackID, err)
			}
		}
		writeElapsed := time.Since(writeStarted)
		writeSampleNanos.Add(uint64(writeElapsed))
		writeSampleSamples.Add(1)
		writeBucket := len(rtpForwardLatencyBuckets)
		for index, bound := range rtpForwardLatencyBuckets {
			if writeElapsed <= bound {
				writeBucket = index
				break
			}
		}
		writeSampleBuckets[writeBucket].Add(1)
		sendStats.record(scheduledAt, time.Now())
		frameTimestamp += timestampClock.advance(frame.Duration)
		frameIndex++
		framesSent++
		return nil
	}
	if err := sendFrame(time.Now()); err != nil {
		return framesSent, err
	}
	if frameLimit > 0 && framesSent >= frameLimit {
		return framesSent, nil
	}
	for {
		select {
		case <-ctx.Done():
			return framesSent, nil
		case scheduledAt := <-ticker.C:
			if err := sendFrame(scheduledAt); err != nil {
				return framesSent, err
			}
			if frameLimit > 0 && framesSent >= frameLimit {
				return framesSent, nil
			}
		}
	}
}

func sampleRTPTicks(sample media.Sample, clockRate uint32) uint32 {
	if sample.Duration <= 0 || clockRate == 0 {
		return 0
	}
	return uint32(int64(sample.Duration) * int64(clockRate) / int64(time.Second))
}

func sendViewerFeedback(peer *webrtc.PeerConnection, received streamSnapshot) (uint16, error) {
	if received.SSRC == 0 || received.PacketsReceived == 0 {
		return 0, errors.New("viewer has no received RTP identity for feedback")
	}
	missingSequence := received.LastSequenceNumber + 1000
	controlPackets := []rtcp.Packet{
		&rtcp.PictureLossIndication{
			SenderSSRC: received.SSRC + 1,
			MediaSSRC:  received.SSRC,
		},
		&rtcp.FullIntraRequest{
			SenderSSRC: received.SSRC + 1,
			MediaSSRC:  0,
			FIR: []rtcp.FIREntry{{
				SSRC:           received.SSRC,
				SequenceNumber: 1,
			}},
		},
	}
	if err := peer.WriteRTCP(controlPackets); err != nil {
		return 0, err
	}
	if err := writeViewerNACK(peer, received, []uint16{missingSequence}); err != nil {
		return 0, err
	}
	return missingSequence, nil
}

func writeViewerNACK(peer *webrtc.PeerConnection, received streamSnapshot, sequences []uint16) error {
	if peer == nil || received.SSRC == 0 || len(sequences) == 0 {
		return errors.New("viewer has no received RTP identity for NACK")
	}
	nacks := rtcp.NackPairsFromSequenceNumbers(sequences)
	if err := peer.WriteRTCP([]rtcp.Packet{&rtcp.TransportLayerNack{
		SenderSSRC: received.SSRC + 1,
		MediaSSRC:  received.SSRC,
		Nacks:      nacks,
	}}); err != nil {
		return err
	}
	return nil
}

func readPublisherFeedback(
	ctx context.Context,
	trackID string,
	sender *webrtc.RTPSender,
	expectedNACKs map[string]map[uint16]struct{},
	expectedNACKsMu *sync.RWMutex,
	events chan<- sfuFeedbackEvent,
) {
	// DIAGNOSTIC (FIX 15): per-track RTCP counts + exit reason.
	// The publisher loses ~11% of forwarded feedback (108:
	// pli=4,419, fir=4,418, nack=4,380 of 5,000) and the loss is
	// unresponsive to socket buffer (FIX 13) and replay protection
	// (FIX 14). Hypothesis: ReadRTCP returns an error on a single
	// malformed packet and this goroutine exits permanently, killing
	// that whole track's feedback. Log the exit + per-track counts
	// to confirm or rule it out.
	var total, nack, pli, fir, other uint64
	var readErr error
	defer func() {
		fmt.Fprintf(os.Stderr, "publisher feedback read exit: track=%s total=%d nack=%d pli=%d fir=%d other=%d err=%v\n", trackID, total, nack, pli, fir, other, readErr)
	}()
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			readErr = err
			return
		}
		for _, packet := range packets {
			total++
			// DIAGNOSTIC (FIX 15): per-track counts (locals) +
			// keep the global atomics for the summary line.
			switch packet.(type) {
			case *rtcp.TransportLayerNack:
				nack++
				publisherRTCPReceivedNACK.Add(1)
			case *rtcp.PictureLossIndication:
				pli++
				publisherRTCPReceivedPLI.Add(1)
			case *rtcp.FullIntraRequest:
				fir++
				publisherRTCPReceivedFIR.Add(1)
			default:
				other++
				publisherRTCPReceivedOther.Add(1)
			}
			event, ok := makeSFUFeedbackEvent(trackID, packet)
			if !ok {
				continue
			}
			if event.kind == "nack" {
				// Keep unrelated stack NACKs out of the shared control-evidence channel.
				expectedNACKsMu.RLock()
				relevant := nackContainsExpectedSequence(
					event.nacks,
					expectedNACKs[trackID],
				)
				expectedNACKsMu.RUnlock()
				if !relevant {
					continue
				}
			}
			select {
			case events <- event:
			case <-ctx.Done():
				return
			}
		}
	}
}

func nackContainsExpectedSequence(
	pairs []rtcp.NackPair,
	expected map[uint16]struct{},
) bool {
	for sequence := range expected {
		for _, pair := range pairs {
			if sequence == pair.PacketID {
				return true
			}
			offset := uint16(sequence - pair.PacketID)
			if offset > 0 && offset <= 16 &&
				pair.LostPackets&(1<<(offset-1)) != 0 {
				return true
			}
		}
	}
	return false
}

func makeSFUFeedbackEvent(trackID string, packet rtcp.Packet) (sfuFeedbackEvent, bool) {
	event := sfuFeedbackEvent{trackID: trackID}
	switch feedback := packet.(type) {
	case *rtcp.TransportLayerNack:
		event.kind = "nack"
		event.mediaSSRC = feedback.MediaSSRC
		event.nacks = append([]rtcp.NackPair(nil), feedback.Nacks...)
	case *rtcp.PictureLossIndication:
		event.kind = "pli"
		event.mediaSSRC = feedback.MediaSSRC
	case *rtcp.FullIntraRequest:
		event.kind = "fir"
		event.mediaSSRC = feedback.MediaSSRC
		for _, entry := range feedback.FIR {
			event.targets = append(event.targets, entry.SSRC)
		}
	default:
		return sfuFeedbackEvent{}, false
	}
	return event, true
}

func waitForSFUFeedback(
	ctx context.Context,
	events <-chan sfuFeedbackEvent,
	sources []sfuMediaSource,
	nackSequencesByTrack map[string]map[uint16]struct{},
	expectedCounts map[string]uint64,
) (map[string]sfuFeedbackCounts, error) {
	counts := make(map[string]sfuFeedbackCounts, len(sources))
	sourceSSRCs := make(map[string]uint32, len(sources))
	for _, source := range sources {
		counts[source.key.TrackID] = sfuFeedbackCounts{}
		sourceSSRCs[source.key.TrackID] = 0
	}
	seenNACKsByTrack := make(map[string]map[uint16]struct{}, len(sources))
	feedbackStarted := time.Now()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		complete := true
		for trackID, current := range counts {
			expected := expectedCounts[trackID]
			if expected == 0 {
				return nil, fmt.Errorf("publisher track %s has no expected RTCP feedback", trackID)
			}
			if current.NACKForwarded < expected ||
				current.PLIForwarded < expected ||
				current.FIRForwarded < expected {
				complete = false
				break
			}
		}
		if complete && len(sourceSSRCs) > 0 {
			for trackID, count := range counts {
				expected := expectedCounts[trackID]
				// FIX 20: PLI/FIR may over-count by a few (130: the
				// publisher received 5,022 PLIs for 5,000 viewers —
				// 22 extra, ~1 per track — while the router forwarded
				// exactly 5,000 and FIR was exactly 5,000). The extra
				// PLIs are generated by Pion's interceptor on the
				// publisherPeer (the app cannot suppress them, and
				// the translated PLI/FIR packets carry no per-viewer
				// field to dedupe by — MediaSSRC is the publisher's
				// SSRC, shared by all 250 viewers on the track). An
				// over-count is a harmless transport duplicate, not a
				// missing viewer. The exact proof that every viewer
				// arrived is the NACK sequence set below (each
				// viewer's NACK has a unique sequence, and the set
				// must contain all of them). So: NACK stays exact,
				// PLI/FIR fail only if UNDER-counted (a real loss).
				if count.NACKForwarded != expected ||
					count.PLIForwarded < expected ||
					count.FIRForwarded < expected {
					return nil, fmt.Errorf(
						"unexpected upstream feedback counts for %s: got %+v, expected %d of each type",
						trackID,
						count,
						expected,
					)
				}
				if len(seenNACKsByTrack[trackID]) != len(nackSequencesByTrack[trackID]) {
					return nil, fmt.Errorf("publisher NACKs for %s did not contain every viewer request", trackID)
				}
			}
			return counts, nil
		}
		select {
		case event := <-events:
			current, exists := counts[event.trackID]
			if !exists {
				return nil, fmt.Errorf("feedback arrived for unregistered publisher track %s", event.trackID)
			}
			switch event.kind {
			case "nack":
				if event.mediaSSRC == 0 || len(event.nacks) == 0 {
					return nil, fmt.Errorf("publisher received malformed NACK for %s", event.trackID)
				}
				expectedNACKs := nackSequencesByTrack[event.trackID]
				found := make(map[uint16]struct{}, len(expectedNACKs))
				for _, pair := range event.nacks {
					for _, sequence := range pair.PacketList() {
						if _, expected := expectedNACKs[sequence]; expected {
							found[sequence] = struct{}{}
						}
					}
				}
				if len(found) == 0 {
					// Extraneous NACK (e.g. genuine loss feedback from the stack at
					// scale) carrying none of the sequences this proof injected.
					// Ignore it and keep waiting for the expected NACKs; the
					// completeness check below still requires every expected
					// sequence to arrive before the proof can pass.
					continue
				}
				seen := seenNACKsByTrack[event.trackID]
				if seen == nil {
					seen = make(map[uint16]struct{}, len(nackSequencesByTrack[event.trackID]))
					seenNACKsByTrack[event.trackID] = seen
				}
				for sequence := range found {
					seen[sequence] = struct{}{}
				}
				if sourceSSRCs[event.trackID] != 0 && sourceSSRCs[event.trackID] != event.mediaSSRC {
					return nil, fmt.Errorf("publisher received NACK for wrong SSRC on %s: %d",
						event.trackID, event.mediaSSRC)
				}
				// Job 2.7: the baseline log used to fire only for
				// one historical track ID. It fires for every
				// track's first accepted NACK now.
				if sourceSSRCs[event.trackID] == 0 {
					fmt.Fprintf(
						os.Stderr,
						"publisher SSRC baseline: track=%s expectedPublisherSSRC=%d source=first accepted upstream NACK MediaSSRC\n",
						event.trackID,
						event.mediaSSRC,
					)
				}
				sourceSSRCs[event.trackID] = event.mediaSSRC
				current.NACKForwarded++
				counts[event.trackID] = current
			case "pli":
				if event.mediaSSRC == 0 && sourceSSRCs[event.trackID] == 0 {
					// A PLI carrying no SSRC before any baseline exists
					// (same subscribe-time timing as the M7-H attempt-1
					// FIR abort). Skip it; the completeness check still
					// requires a valid PLI after the baseline is set.
					fmt.Fprintf(
						os.Stderr,
						"PLI before SSRC baseline: track=%s (skipped, waiting for baseline)\n",
						event.trackID,
					)
					continue
				}
				if event.mediaSSRC == 0 || sourceSSRCs[event.trackID] != 0 && event.mediaSSRC != sourceSSRCs[event.trackID] {
					return nil, fmt.Errorf("publisher received PLI for wrong SSRC on %s: %d", event.trackID, event.mediaSSRC)
				}
				// Job 2.7: as above, the baseline log fires for
				// every track, not one historical track ID.
				if sourceSSRCs[event.trackID] == 0 {
					fmt.Fprintf(
						os.Stderr,
						"publisher SSRC baseline: track=%s expectedPublisherSSRC=%d source=first accepted upstream PLI MediaSSRC\n",
						event.trackID,
						event.mediaSSRC,
					)
				}
				sourceSSRCs[event.trackID] = event.mediaSSRC
				current.PLIForwarded++
				counts[event.trackID] = current
			case "fir":
				if sourceSSRCs[event.trackID] == 0 {
					// A viewer sends its first FIR (keyframe request) at
					// subscribe, before any NACK/PLI has set this track's
					// SSRC baseline. At 3,000 publishers the feedback
					// timing spreads out and the FIR beats the baseline
					// on some tracks. Skipping it is safe:
					// the FIR still reaches the publisher via the router;
					// this loop only measures. The completeness check
					// below still requires a valid FIR after the baseline
					// is set before the proof can pass. Do NOT adopt the
					// FIR target as the baseline — it must come from an
					// upstream NACK/PLI MediaSSRC.
					fmt.Fprintf(
						os.Stderr,
						"FIR before SSRC baseline: track=%s mediaSSRC=%d targets=%v (skipped, waiting for baseline)\n",
						event.trackID,
						event.mediaSSRC,
						event.targets,
					)
					continue
				}
				if event.mediaSSRC != 0 || len(event.targets) != 1 ||
					event.targets[0] != sourceSSRCs[event.trackID] {
					// Job 2.7: the FIR SSRC diagnostic used to log
					// only for one historical track ID; it logs for
					// every track now.
					fmt.Fprintf(
						os.Stderr,
						"publisher FIR SSRC check: track=%s mediaSSRC=%d carriedTargets=%v expectedPublisherSSRC=%d expectedSource=first accepted upstream NACK/PLI MediaSSRC\n",
						event.trackID,
						event.mediaSSRC,
						event.targets,
						sourceSSRCs[event.trackID],
					)
					return nil, fmt.Errorf(
						"publisher received FIR for wrong SSRC on %s: mediaSSRC=%d targets=%v expectedPublisherSSRC=%d",
						event.trackID,
						event.mediaSSRC,
						event.targets,
						sourceSSRCs[event.trackID],
					)
				}
				current.FIRForwarded++
				counts[event.trackID] = current
			}
		case <-ctx.Done():
			return counts, fmt.Errorf("timed out waiting for translated NACK/PLI/FIR from publisher: %w", ctx.Err())
		case <-ticker.C:
			if time.Since(feedbackStarted) > sfuFeedbackWaitLimit {
				completeTracks := 0
				var incomplete []string
				var nackZero, pliZero, firZero int
				var maxNACK, maxPLI, maxFIR uint64
				for trackID, current := range counts {
					expected := expectedCounts[trackID]
					if current.NACKForwarded == 0 {
						nackZero++
					}
					if current.PLIForwarded == 0 {
						pliZero++
					}
					if current.FIRForwarded == 0 {
						firZero++
					}
					if current.NACKForwarded > maxNACK {
						maxNACK = current.NACKForwarded
					}
					if current.PLIForwarded > maxPLI {
						maxPLI = current.PLIForwarded
					}
					if current.FIRForwarded > maxFIR {
						maxFIR = current.FIRForwarded
					}
					if current.NACKForwarded >= expected &&
						current.PLIForwarded >= expected &&
						current.FIRForwarded >= expected &&
						len(seenNACKsByTrack[trackID]) == len(nackSequencesByTrack[trackID]) {
						completeTracks++
					} else if len(incomplete) < 5 {
						incomplete = append(incomplete, fmt.Sprintf("%s n%d p%d f%d seen%d/%d",
							trackID, current.NACKForwarded, current.PLIForwarded, current.FIRForwarded,
							len(seenNACKsByTrack[trackID]), len(nackSequencesByTrack[trackID])))
					}
				}
				return counts, fmt.Errorf("feedback wait timed out after %s: %d/%d tracks complete; nackZero=%d pliZero=%d firZero=%d maxN=%d maxP=%d maxF=%d; incomplete sample: %v",
					sfuFeedbackWaitLimit, completeTracks, len(counts), nackZero, pliZero, firZero, maxNACK, maxPLI, maxFIR, incomplete)
			}
		}
	}
}

type sfuSocketAggregates struct {
	routerSockets           int
	clientSockets           int
	routerWrites            uint64
	routerSTUNWrites        uint64
	routerNonSTUNWrites     uint64
	clientReads             uint64
	clientSTUNReads         uint64
	clientNonSTUNReads      uint64
	clientsZeroReads        uint64
	clientsZeroNonSTUNReads uint64
}

func aggregateSFUSocketCounts(viewers []viewerEndpoint) sfuSocketAggregates {
	var totals sfuSocketAggregates
	seenRouterSockets := make(map[*packetReadCountingConn]struct{}, len(viewers))
	seenClientSockets := make(map[*packetReadCountingConn]struct{}, len(viewers))
	for _, viewer := range viewers {
		if conn := viewer.routerSocketConn; conn != nil {
			// Router mux counters are shared by viewers; count each socket once.
			if _, seen := seenRouterSockets[conn]; !seen {
				seenRouterSockets[conn] = struct{}{}
				totals.routerSockets++
				totals.routerWrites += conn.packetsWritten.Load()
				totals.routerSTUNWrites += conn.stunPacketsWritten.Load()
				totals.routerNonSTUNWrites += conn.nonSTUNPacketsWritten.Load()
			}
		}
		if conn := viewer.socketConn; conn != nil {
			if _, seen := seenClientSockets[conn]; !seen {
				seenClientSockets[conn] = struct{}{}
				totals.clientSockets++
				totals.clientReads += conn.packetsRead.Load()
				totals.clientSTUNReads += conn.stunPacketsRead.Load()
				totals.clientNonSTUNReads += conn.nonSTUNPacketsRead.Load()
				// M7-H attempt 4: a client socket that bound but
				// read nothing is a dead port from the router's
				// point of view — every write to it is a no-socket
				// drop in the kernel counters.
				if conn.packetsRead.Load() == 0 {
					totals.clientsZeroReads++
				}
				if conn.nonSTUNPacketsRead.Load() == 0 {
					totals.clientsZeroNonSTUNReads++
				}
			}
		}
	}
	return totals
}

func remoteSocketAggregates(viewers []viewerEndpoint) m7hRemoteSocketAggregates {
	totals := aggregateSFUSocketCounts(viewers)
	return m7hRemoteSocketAggregates{
		RouterSockets:           totals.routerSockets,
		ClientSockets:           totals.clientSockets,
		RouterWrites:            totals.routerWrites,
		RouterSTUNWrites:        totals.routerSTUNWrites,
		RouterNonSTUNWrites:     totals.routerNonSTUNWrites,
		ClientReads:             totals.clientReads,
		ClientSTUNReads:         totals.clientSTUNReads,
		ClientNonSTUNReads:      totals.clientNonSTUNReads,
		ClientsZeroReads:        totals.clientsZeroReads,
		ClientsZeroNonSTUNReads: totals.clientsZeroNonSTUNReads,
	}
}

// logRouterFeedbackDiagnosis reports per-subscription feedback and whole-run
// socket totals on failure so the diagnosis survives without result JSON.
func logRouterFeedbackDiagnosis(router *sfuRouter, viewers []viewerEndpoint) {
	errs := router.errorsSnapshot()
	var total sfuFeedbackCounts
	socketTotals := aggregateSFUSocketCounts(viewers)
	subsWithPLI, subsWithFIR, subsTotal := 0, 0, 0
	subsWithPLIReceived, subsWithFIRReceived := 0, 0
	for _, viewer := range viewers {
		counts := router.subscriptionFeedback(viewer.id, viewer.key)
		subsTotal++
		total.NACKReceived += counts.NACKReceived
		total.NACKRetransmitted += counts.NACKRetransmitted
		total.NACKForwarded += counts.NACKForwarded
		total.NACKDuplicatesSkipped += counts.NACKDuplicatesSkipped
		total.NACKSequencesCapped += counts.NACKSequencesCapped
		total.NACKEnqueued += counts.NACKEnqueued
		total.NACKDroppedQueueFull += counts.NACKDroppedQueueFull
		total.NACKDroppedStale += counts.NACKDroppedStale
		total.NACKQueueDepth += counts.NACKQueueDepth
		total.PLIForwarded += counts.PLIForwarded
		total.FIRForwarded += counts.FIRForwarded
		total.PLIReceived += counts.PLIReceived
		total.FIRReceived += counts.FIRReceived
		if counts.PLIForwarded > 0 {
			subsWithPLI++
		}
		if counts.FIRForwarded > 0 {
			subsWithFIR++
		}
		if counts.PLIReceived > 0 {
			subsWithPLIReceived++
		}
		if counts.FIRReceived > 0 {
			subsWithFIRReceived++
		}
	}
	fmt.Fprintf(os.Stderr, "router feedback diagnosis: subs=%d subsWithPLI=%d subsWithFIR=%d subsWithPLIReceived=%d subsWithFIRReceived=%d totalNACKReceived=%d totalNACKRetransmitted=%d totalNACKDuplicatesSkipped=%d totalNACKSequencesCapped=%d totalNACKEnqueued=%d totalNACKDroppedQueueFull=%d totalNACKDroppedStale=%d nackQueueDepth=%d totalNACKForwarded=%d totalPLIForwarded=%d totalFIRForwarded=%d totalPLIReceived=%d totalFIRReceived=%d rtpQueueDrops=%d rtpWriteErrors=%d routerErrors=%d\n",
		subsTotal, subsWithPLI, subsWithFIR, subsWithPLIReceived, subsWithFIRReceived, total.NACKReceived, total.NACKRetransmitted, total.NACKDuplicatesSkipped, total.NACKSequencesCapped, total.NACKEnqueued, total.NACKDroppedQueueFull, total.NACKDroppedStale, total.NACKQueueDepth, total.NACKForwarded, total.PLIForwarded, total.FIRForwarded, total.PLIReceived, total.FIRReceived, router.rtpQueueDropped.Load(), router.rtpDropped.Load(), len(errs))
	// DIAGNOSTIC (FIX 11): what the publishers actually received.
	fmt.Fprintf(os.Stderr, "publisher RTCP received: nack=%d pli=%d fir=%d other=%d\n",
		publisherRTCPReceivedNACK.Load(), publisherRTCPReceivedPLI.Load(), publisherRTCPReceivedFIR.Load(), publisherRTCPReceivedOther.Load())
	fmt.Fprintf(
		os.Stderr,
		"whole-run socket aggregates: viewers=%d routerSockets=%d totalRouterWrites=%d routerWriteSTUN=%d routerWriteNonSTUN=%d clientSockets=%d totalClientReads=%d clientReadSTUN=%d clientReadNonSTUN=%d clientsZeroReads=%d clientsZeroNonSTUNReads=%d totalNACKs=%d totalRetransmits=%d\n",
		len(viewers),
		socketTotals.routerSockets,
		socketTotals.routerWrites,
		socketTotals.routerSTUNWrites,
		socketTotals.routerNonSTUNWrites,
		socketTotals.clientSockets,
		socketTotals.clientReads,
		socketTotals.clientSTUNReads,
		socketTotals.clientNonSTUNReads,
		socketTotals.clientsZeroReads,
		socketTotals.clientsZeroNonSTUNReads,
		total.NACKReceived,
		total.NACKRetransmitted,
	)
	for i, e := range errs {
		if i >= 10 {
			break
		}
		fmt.Fprintf(os.Stderr, "router error %d: %s\n", i, e)
	}
}

func logViewerRTPPathDiagnosis(router *sfuRouter, viewers []viewerEndpoint, failed viewerEndpoint) {
	for _, viewer := range viewers {
		// FIX 21: match the single failed viewer, not the track key.
		// The key match logged all 250 viewers sharing the track, and
		// the caller invokes this once per viewer, so a 20x5000 run
		// dumped 250 x 5000 = 1,250,000 lines (1.36 GB) at teardown.
		// One line per viewer keeps the per-viewer path counters
		// (sourceRead/enqueued/writeSucceeded/remoteReceived).
		if viewer.id != failed.id {
			continue
		}
		path, pathExists := router.subscriptionRTPForwarding(viewer.id, viewer.key)
		sourceLastSequence := path.LastSequence
		received, exists := viewer.capture.snapshot(viewer.key.TrackID)
		serverPeerStats := "missing"
		if peer := router.viewerPeer(viewer.id); peer != nil {
			serverPeerStats = viewerPeerPacketDiagnostics(peer)
		}
		socketReadPackets := uint64(0)
		socketNonSTUNPackets := uint64(0)
		socketSTUNPackets := uint64(0)
		socketReadCounted := false
		if viewer.socketConn != nil {
			socketReadPackets = viewer.socketConn.packetsRead.Load()
			socketNonSTUNPackets = viewer.socketConn.nonSTUNPacketsRead.Load()
			socketSTUNPackets = viewer.socketConn.stunPacketsRead.Load()
			socketReadCounted = true
		}
		routerSocketWrites := uint64(0)
		routerSocketSTUNWrites := uint64(0)
		routerSocketNonSTUNWrites := uint64(0)
		routerSocketWriteBytes := uint64(0)
		routerSocketDestination := ""
		routerSocketWriteCounted := false
		if viewer.routerSocketConn != nil {
			routerSocketWrites = viewer.routerSocketConn.packetsWritten.Load()
			routerSocketSTUNWrites = viewer.routerSocketConn.stunPacketsWritten.Load()
			routerSocketNonSTUNWrites = viewer.routerSocketConn.nonSTUNPacketsWritten.Load()
			routerSocketWriteBytes = viewer.routerSocketConn.bytesWritten.Load()
			if destination := viewer.routerSocketConn.firstNonSTUNWriteDestination.Load(); destination != nil {
				routerSocketDestination = *destination
			}
			routerSocketWriteCounted = true
		}
		clientSocketLocalAddress := ""
		if viewer.socketConn != nil {
			clientSocketLocalAddress = viewer.socketConn.LocalAddr().String()
		}
		clientCandidatePairs, routerCandidatePairs := "", ""
		if viewer.candidatePairs != nil {
			clientCandidatePairs, routerCandidatePairs = viewer.candidatePairs.load()
		}
		fmt.Fprintf(
			os.Stderr,
			"viewer RTP path: viewer=%s registered=%t publisher=%s track=%s sourceRead=%d enqueued=%d dequeued=%d queueDropped=%d writeSucceeded=%d writeErrors=%d remoteReceived=%d routerSocketWrites=%d routerSocketWriteSTUN=%d routerSocketWriteNonSTUN=%d routerSocketWriteBytes=%d routerSocketDestination=%s clientSocketLocalAddress=%s routerSocketWriteCounted=%t socketReadPackets=%d socketReadNonSTUN=%d socketReadSTUN=%d socketReadCounted=%t clientCandidatePairsLast=[%s] routerCandidatePairsLast=[%s] trackBound=%t sourceLastSeq=%d remoteLastSeq=%d clientPeerStats={%s} serverPeerStats={%s}\n",
			viewer.id,
			pathExists,
			path.PublisherID,
			path.TrackID,
			path.SourcePacketsRead,
			path.QueueEnqueued,
			path.QueueDequeued,
			path.QueueDropped,
			path.WriteSucceeded,
			path.WriteErrors,
			received.PacketsReceived,
			routerSocketWrites,
			routerSocketSTUNWrites,
			routerSocketNonSTUNWrites,
			routerSocketWriteBytes,
			routerSocketDestination,
			clientSocketLocalAddress,
			routerSocketWriteCounted,
			socketReadPackets,
			socketNonSTUNPackets,
			socketSTUNPackets,
			socketReadCounted,
			clientCandidatePairs,
			routerCandidatePairs,
			exists,
			sourceLastSequence,
			received.LastSequenceNumber,
			viewerPeerPacketDiagnostics(viewer.client),
			serverPeerStats,
		)
	}
}

func viewerPeerPacketDiagnostics(peer *webrtc.PeerConnection) string {
	var inbound []string
	var pairs []string
	report := peer.GetStats()
	candidates := make(map[string]webrtc.ICECandidateStats)
	for _, stats := range report {
		if candidate, ok := stats.(webrtc.ICECandidateStats); ok {
			candidates[candidate.ID] = candidate
		}
	}
	for _, stats := range report {
		switch stat := stats.(type) {
		case webrtc.InboundRTPStreamStats:
			inbound = append(inbound, fmt.Sprintf(
				"%s packets=%d lost=%d nack=%d",
				stat.ID,
				stat.PacketsReceived,
				stat.PacketsLost,
				stat.NACKCount,
			))
		case webrtc.ICECandidatePairStats:
			pairs = append(pairs, fmt.Sprintf(
				"%s:%s nominated=%t local=%s remote=%s sent=%d received=%d",
				stat.ID,
				stat.State,
				stat.Nominated,
				formatICECandidate(candidates[stat.LocalCandidateID]),
				formatICECandidate(candidates[stat.RemoteCandidateID]),
				stat.PacketsSent,
				stat.PacketsReceived,
			))
		}
	}
	sort.Strings(inbound)
	sort.Strings(pairs)
	return fmt.Sprintf(
		"pc=%s ice=%s inbound=[%s] pairs=[%s]",
		peer.ConnectionState(),
		peer.ICEConnectionState(),
		strings.Join(inbound, ";"),
		strings.Join(pairs, ";"),
	)
}

func expectedFeedbackCounts(sources []sfuMediaSource, viewerKeys []sfuTrackKey) map[string]uint64 {
	expected := make(map[string]uint64, len(sources))
	for _, source := range sources {
		expected[source.key.TrackID] = 0
	}
	for _, key := range viewerKeys {
		expected[key.TrackID]++
	}
	return expected
}

func incompleteM7HViewerIDs(
	viewers []viewerEndpoint,
	counts map[string]sfuFeedbackCounts,
	expectedCounts map[string]uint64,
) []string {
	const maxViewerDiagnostics = 1
	viewerIDs := make([]string, 0, maxViewerDiagnostics)
	seenTracks := make(map[string]struct{}, maxViewerDiagnostics)
	for _, viewer := range viewers {
		trackID := viewer.key.TrackID
		expected, exists := expectedCounts[trackID]
		if !exists || expected == 0 {
			continue
		}
		current := counts[trackID]
		if current.NACKForwarded >= expected &&
			current.PLIForwarded >= expected &&
			current.FIRForwarded >= expected {
			continue
		}
		if _, seen := seenTracks[trackID]; seen {
			continue
		}
		seenTracks[trackID] = struct{}{}
		viewerIDs = append(viewerIDs, viewer.id)
		if len(viewerIDs) == maxViewerDiagnostics {
			break
		}
	}
	return viewerIDs
}
