package outputs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
)

const (
	defaultHLSTimescale       = 90000
	defaultHLSFrameTicks      = 3000 // 30 fps at 90 kHz
	defaultHLSSegmentDuration = 2 * time.Second
	defaultHLSMaxSegments     = 6
	// defaultHLSMaxRetainedSegmentBytes bounds the in-memory CMAF window.
	// Segment count alone is not a memory bound: a malformed or unusually
	// high-bitrate publisher could make each two-second segment arbitrarily
	// large and force the host into compression or swap.
	defaultHLSMaxRetainedSegmentBytes uint64 = 64 << 20
	defaultHLSMaxPendingFrames               = 600 // safety cap if a publisher stops sending IDRs
	defaultHLSWidth                          = 1280
	defaultHLSHeight                         = 720
)

// LiveHLSConfig configures an in-process RTP-to-CMAF/HLS packager.
type LiveHLSConfig struct {
	TargetSegmentDuration time.Duration
	MaxSegments           int
	// MaxRetainedSegmentBytes caps the aggregate bytes retained for the
	// sliding CMAF media-segment window. Zero selects the conservative
	// default; no configuration disables this bound.
	MaxRetainedSegmentBytes uint64
	Width                   uint16
	Height                  uint16
}

// LiveHLSStats summarizes live in-process packaging activity.
type LiveHLSStats struct {
	PacketsIn            uint64 `json:"packets_in"`
	FramesPackaged       uint64 `json:"frames_packaged"`
	SegmentsEmitted      uint64 `json:"segments_emitted"`
	BytesPackaged        uint64 `json:"bytes_packaged"`
	RetainedSegmentBytes uint64 `json:"retained_segment_bytes"`
	DroppedBeforeIDR     uint64 `json:"dropped_frames_before_idr"`
	DroppedCorruptNALs   uint64 `json:"dropped_corrupt_nals"`
	ActiveSegments       int    `json:"active_segments"`
	InitReady            bool   `json:"init_ready"`
	Closed               bool   `json:"closed"`
}

// RTPToH264Assembler depacketizes RFC 6184 H.264 RTP packets (Single NAL,
// STAP-A, FU-A) into access-unit H264Frames without transcoding.
type RTPToH264Assembler struct {
	hasFrameTS  bool
	frameTS     uint32
	frameNALs   [][]byte
	frameKey    bool
	hasPrevTS   bool
	prevFrameTS uint32

	fuActive  bool
	fuNextSeq uint16
	fuBuf     bytes.Buffer

	sps []byte
	pps []byte

	DroppedCorruptNALs uint64
}

// NewRTPToH264Assembler returns a fresh RFC 6184 H.264 RTP depacketizer.
func NewRTPToH264Assembler() *RTPToH264Assembler {
	return &RTPToH264Assembler{}
}

// Push feeds one RTP packet and returns any completed H264Frame(s).
// A frame completes when a new RTP timestamp begins or when the packet has
// the RTP Marker bit set.
func (a *RTPToH264Assembler) Push(pkt *rtp.Packet) []H264Frame {
	if pkt == nil || len(pkt.Payload) == 0 {
		return nil
	}
	var out []H264Frame
	if a.hasFrameTS && pkt.Timestamp != a.frameTS {
		if frame, ok := a.flushFrame(); ok {
			out = append(out, frame)
		}
		a.resetFU()
	}
	a.hasFrameTS = true
	a.frameTS = pkt.Timestamp

	a.ingestPayload(pkt.SequenceNumber, pkt.Payload)

	if pkt.Marker {
		a.resetFU()
		if frame, ok := a.flushFrame(); ok {
			out = append(out, frame)
		}
	}
	return out
}

// Flush emits any buffered frame at stream end.
func (a *RTPToH264Assembler) Flush() (H264Frame, bool) {
	a.resetFU()
	return a.flushFrame()
}

// ParameterSets returns copies of the latest captured SPS and PPS NAL units.
func (a *RTPToH264Assembler) ParameterSets() (sps, pps []byte) {
	if len(a.sps) > 0 {
		sps = append([]byte(nil), a.sps...)
	}
	if len(a.pps) > 0 {
		pps = append([]byte(nil), a.pps...)
	}
	return sps, pps
}

func (a *RTPToH264Assembler) resetFU() {
	a.fuActive = false
	a.fuBuf.Reset()
}

func (a *RTPToH264Assembler) ingestPayload(seq uint16, payload []byte) {
	nalType := payload[0] & 0x1f
	switch {
	case nalType >= 1 && nalType <= 23:
		a.resetFU()
		a.appendNAL(append([]byte(nil), payload...))
	case nalType == 24: // STAP-A
		a.resetFU()
		off := 1
		for off+2 <= len(payload) {
			size := int(binary.BigEndian.Uint16(payload[off : off+2]))
			off += 2
			if size == 0 || off+size > len(payload) {
				a.DroppedCorruptNALs++
				return
			}
			a.appendNAL(append([]byte(nil), payload[off:off+size]...))
			off += size
		}
		if off != len(payload) {
			a.DroppedCorruptNALs++
		}
	case nalType == 28: // FU-A
		if len(payload) < 2 {
			a.resetFU()
			a.DroppedCorruptNALs++
			return
		}
		fuIndicator := payload[0]
		fuHeader := payload[1]
		start := (fuHeader & 0x80) != 0
		end := (fuHeader & 0x40) != 0
		if start {
			a.resetFU()
			a.fuActive = true
			a.fuNextSeq = seq + 1
			rebuiltHeader := (fuIndicator & 0xe0) | (fuHeader & 0x1f)
			a.fuBuf.WriteByte(rebuiltHeader)
			a.fuBuf.Write(payload[2:])
		} else {
			if !a.fuActive || seq != a.fuNextSeq {
				a.resetFU()
				a.DroppedCorruptNALs++
				return
			}
			a.fuNextSeq = seq + 1
			a.fuBuf.Write(payload[2:])
		}
		if end && a.fuActive {
			nal := append([]byte(nil), a.fuBuf.Bytes()...)
			a.resetFU()
			a.appendNAL(nal)
		}
	default:
		a.resetFU()
		a.DroppedCorruptNALs++
	}
}

func (a *RTPToH264Assembler) appendNAL(nal []byte) {
	if len(nal) == 0 {
		return
	}
	t := NALType(nal)
	switch t {
	case 7:
		a.sps = append([]byte(nil), nal...)
	case 8:
		a.pps = append([]byte(nil), nal...)
	case 5:
		a.frameKey = true
	}
	a.frameNALs = append(a.frameNALs, nal)
}

func (a *RTPToH264Assembler) flushFrame() (H264Frame, bool) {
	if len(a.frameNALs) == 0 {
		a.hasFrameTS = false
		return H264Frame{}, false
	}
	hasSlice := false
	for _, nal := range a.frameNALs {
		t := NALType(nal)
		if t == 1 || t == 5 {
			hasSlice = true
			break
		}
	}
	if !hasSlice {
		// Parameter-set-only packet: keep SPS/PPS cached and wait for slice data
		// with the next timestamp, without emitting an empty video sample.
		a.frameNALs = nil
		a.frameKey = false
		a.hasFrameTS = false
		return H264Frame{}, false
	}

	duration := uint32(defaultHLSFrameTicks)
	if a.hasPrevTS {
		delta := a.frameTS - a.prevFrameTS
		if delta > 0 && delta <= defaultHLSTimescale {
			duration = delta
		}
	}
	a.prevFrameTS = a.frameTS
	a.hasPrevTS = true

	frame := H264Frame{
		NALs:      a.frameNALs,
		KeyFrame:  a.frameKey,
		Timestamp: a.frameTS,
		Duration:  duration,
	}
	a.frameNALs = nil
	a.frameKey = false
	a.hasFrameTS = false
	return frame, true
}

type liveSegmentEntry struct {
	info SegmentInfo
	data []byte
}

// LiveHLSPackager converts a live H.264 RTP stream into a sliding window of
// keyframe-aligned fMP4/CMAF segments and an HLS v7 media playlist in memory.
type LiveHLSPackager struct {
	mu                      sync.RWMutex
	assembler               *RTPToH264Assembler
	targetTicks             uint64
	maxSegments             int
	maxRetainedSegmentBytes uint64
	width                   uint16
	height                  uint16

	initSegment []byte
	initSPS     []byte
	initPPS     []byte

	pendingFrames  []H264Frame
	pendingTicks   uint64
	baseDecodeTime uint64
	nextSeqNumber  uint32
	mediaSequence  uint64

	segments             []liveSegmentEntry
	segmentIndex         map[string][]byte
	retainedSegmentBytes uint64
	playlist             string
	closed               bool

	packetsIn       uint64
	framesPackaged  uint64
	segmentsEmitted uint64
	bytesPackaged   uint64
	droppedPreIDR   uint64
}

// NewLiveHLSPackager creates a live RTP-to-CMAF/HLS packager.
func NewLiveHLSPackager(cfg LiveHLSConfig) (*LiveHLSPackager, error) {
	segDur := cfg.TargetSegmentDuration
	if segDur <= 0 {
		segDur = defaultHLSSegmentDuration
	}
	maxSegs := cfg.MaxSegments
	if maxSegs <= 0 {
		maxSegs = defaultHLSMaxSegments
	}
	maxRetainedSegmentBytes := cfg.MaxRetainedSegmentBytes
	if maxRetainedSegmentBytes == 0 {
		maxRetainedSegmentBytes = defaultHLSMaxRetainedSegmentBytes
	}
	width, height := cfg.Width, cfg.Height
	if width == 0 {
		width = defaultHLSWidth
	}
	if height == 0 {
		height = defaultHLSHeight
	}
	targetTicks := uint64(segDur.Seconds() * defaultHLSTimescale)
	if targetTicks == 0 {
		targetTicks = defaultHLSFrameTicks
	}
	return &LiveHLSPackager{
		assembler:               NewRTPToH264Assembler(),
		targetTicks:             targetTicks,
		maxSegments:             maxSegs,
		maxRetainedSegmentBytes: maxRetainedSegmentBytes,
		width:                   width,
		height:                  height,
		nextSeqNumber:           1,
		segmentIndex:            make(map[string][]byte, maxSegs),
	}, nil
}

// PushRTP feeds one incoming RTP packet into the live packager.
func (p *LiveHLSPackager) PushRTP(pkt *rtp.Packet) error {
	if pkt == nil {
		return errors.New("live hls: RTP packet is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("live hls: packager is closed")
	}
	p.packetsIn++
	frames := p.assembler.Push(pkt)
	for _, fr := range frames {
		if err := p.ingestFrameLocked(fr); err != nil {
			return err
		}
	}
	return nil
}

// Close flushes any remaining buffered frame and finalizes the playlist with
// #EXT-X-ENDLIST.
func (p *LiveHLSPackager) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if fr, ok := p.assembler.Flush(); ok {
		if err := p.ingestFrameLocked(fr); err != nil {
			p.closed = true
			return err
		}
	}
	if len(p.pendingFrames) > 0 && len(p.initSegment) > 0 {
		if err := p.sealSegmentLocked(); err != nil {
			p.closed = true
			return err
		}
	}
	p.closed = true
	p.rebuildPlaylistLocked()
	return nil
}

// Init returns the fMP4 initialization segment (init.mp4).
func (p *LiveHLSPackager) Init() ([]byte, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.initSegment) == 0 {
		return nil, false
	}
	// Callers include HTTP response writers, which must never retain or
	// mutate packager-owned bytes after this read lock is released. The
	// packager keeps this initialization segment for every later playlist,
	// so return a snapshot rather than exposing its backing array.
	return append([]byte(nil), p.initSegment...), true
}

// Playlist returns the live HLS media playlist (live.m3u8).
func (p *LiveHLSPackager) Playlist() (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.initSegment) == 0 || len(p.segments) == 0 {
		return "", false
	}
	return p.playlist, true
}

// Segment returns the bytes of a named CMAF segment (e.g. "seg-1.m4s").
func (p *LiveHLSPackager) Segment(name string) ([]byte, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	data, ok := p.segmentIndex[name]
	if !ok {
		return nil, false
	}
	// Segment bytes are retained for the whole sliding window. As with the
	// init segment, a consumer must get its own immutable-in-practice
	// snapshot so it cannot corrupt the next consumer's CMAF response.
	return append([]byte(nil), data...), true
}

// Stats returns a snapshot of live packaging counters.
func (p *LiveHLSPackager) Stats() LiveHLSStats {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return LiveHLSStats{
		PacketsIn:            p.packetsIn,
		FramesPackaged:       p.framesPackaged,
		SegmentsEmitted:      p.segmentsEmitted,
		BytesPackaged:        p.bytesPackaged,
		RetainedSegmentBytes: p.retainedSegmentBytes,
		DroppedBeforeIDR:     p.droppedPreIDR,
		DroppedCorruptNALs:   p.assembler.DroppedCorruptNALs,
		ActiveSegments:       len(p.segments),
		InitReady:            len(p.initSegment) > 0,
		Closed:               p.closed,
	}
}

func (p *LiveHLSPackager) ingestFrameLocked(fr H264Frame) error {
	if err := p.ensureInitLocked(); err != nil {
		return err
	}
	if len(p.initSegment) == 0 {
		p.droppedPreIDR++
		return nil
	}
	if len(p.pendingFrames) == 0 && !fr.KeyFrame {
		p.droppedPreIDR++
		return nil
	}
	if len(p.pendingFrames) > 0 && fr.KeyFrame && p.pendingTicks >= p.targetTicks {
		if err := p.sealSegmentLocked(); err != nil {
			return err
		}
	}
	if len(p.pendingFrames) >= defaultHLSMaxPendingFrames {
		// Prevent unbounded buffering if a publisher violates IDR cadence.
		if fr.KeyFrame {
			if err := p.sealSegmentLocked(); err != nil {
				return err
			}
		} else {
			p.pendingFrames = nil
			p.pendingTicks = 0
			p.droppedPreIDR++
			return nil
		}
	}
	p.pendingFrames = append(p.pendingFrames, fr)
	p.pendingTicks += uint64(fr.Duration)
	p.framesPackaged++
	return nil
}

func (p *LiveHLSPackager) ensureInitLocked() error {
	sps, pps := p.assembler.ParameterSets()
	if len(sps) < 4 || len(pps) == 0 {
		return nil
	}
	if bytes.Equal(sps, p.initSPS) && bytes.Equal(pps, p.initPPS) && len(p.initSegment) > 0 {
		return nil
	}
	initSeg, err := InitSegment(sps, pps, p.width, p.height, defaultHLSTimescale)
	if err != nil {
		return err
	}
	p.initSPS = sps
	p.initPPS = pps
	p.initSegment = initSeg
	p.bytesPackaged += uint64(len(initSeg))
	return nil
}

func (p *LiveHLSPackager) sealSegmentLocked() error {
	if len(p.pendingFrames) == 0 {
		return nil
	}
	seq := p.nextSeqNumber
	raw, err := MediaSegment(p.pendingFrames, seq, p.baseDecodeTime)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("seg-%d.m4s", seq)
	durSecs := float64(p.pendingTicks) / float64(defaultHLSTimescale)
	entry := liveSegmentEntry{
		info: SegmentInfo{
			Filename:     name,
			DurationSecs: durSecs,
			KeyFrame:     p.pendingFrames[0].KeyFrame,
			Frames:       len(p.pendingFrames),
		},
		data: raw,
	}
	segmentBytes := uint64(len(raw))
	if segmentBytes > p.maxRetainedSegmentBytes {
		return fmt.Errorf("live hls: segment %s is %d bytes, above retained-segment budget %d bytes", name, segmentBytes, p.maxRetainedSegmentBytes)
	}
	for len(p.segments) > 0 && p.retainedSegmentBytes+segmentBytes > p.maxRetainedSegmentBytes {
		p.evictOldestSegmentLocked()
	}
	p.baseDecodeTime += p.pendingTicks
	p.nextSeqNumber++
	p.pendingFrames = nil
	p.pendingTicks = 0
	p.segmentsEmitted++
	p.bytesPackaged += uint64(len(raw))

	p.segments = append(p.segments, entry)
	p.segmentIndex[name] = raw
	p.retainedSegmentBytes += segmentBytes
	for len(p.segments) > p.maxSegments {
		p.evictOldestSegmentLocked()
	}
	p.rebuildPlaylistLocked()
	return nil
}

func (p *LiveHLSPackager) evictOldestSegmentLocked() {
	if len(p.segments) == 0 {
		return
	}
	evicted := p.segments[0]
	p.segments[0] = liveSegmentEntry{}
	p.segments = p.segments[1:]
	delete(p.segmentIndex, evicted.info.Filename)
	p.retainedSegmentBytes -= uint64(len(evicted.data))
	p.mediaSequence++
}

func (p *LiveHLSPackager) rebuildPlaylistLocked() {
	if len(p.initSegment) == 0 || len(p.segments) == 0 {
		p.playlist = ""
		return
	}
	maxDur := 0.0
	for _, seg := range p.segments {
		if seg.info.DurationSecs > maxDur {
			maxDur = seg.info.DurationSecs
		}
	}
	targetDur := int(maxDur + 0.999)
	if targetDur < 1 {
		targetDur = 1
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", targetDur)
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", p.mediaSequence)
	b.WriteString("#EXT-X-MAP:URI=\"init.mp4\"\n")
	for _, seg := range p.segments {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%s\n", seg.info.DurationSecs, seg.info.Filename)
	}
	if p.closed {
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	p.playlist = b.String()
}
