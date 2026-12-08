package outputs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

var testValidSPS = []byte{0x67, 0x42, 0x00, 0x1f, 0xac, 0xd9, 0x40, 0x78, 0x02, 0x27, 0xe5, 0x84}

func buildSTAPA(nals ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteByte(24) // STAP-A header (NRI=0, Type=24)
	for _, nal := range nals {
		var lenBuf [2]byte
		binary.BigEndian.PutUint16(lenBuf[:], uint16(len(nal)))
		b.Write(lenBuf[:])
		b.Write(nal)
	}
	return b.Bytes()
}

func TestLiveHLSPackagerHandlesSTAPAAndFUA(t *testing.T) {
	p, err := NewLiveHLSPackager(LiveHLSConfig{
		TargetSegmentDuration: 500 * time.Millisecond,
		MaxSegments:           3,
		Width:                 640,
		Height:                360,
	})
	if err != nil {
		t.Fatal(err)
	}

	payloader := &codecs.H264Payloader{}
	seq := uint16(100)
	ts := uint32(90000)

	// Send 3 leading delta frames before first IDR — must be skipped.
	for i := 0; i < 3; i++ {
		delta := []byte{0x41, 0x9a, byte(i), 0x01}
		if err := p.PushRTP(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: true},
			Payload: delta,
		}); err != nil {
			t.Fatal(err)
		}
		seq++
		ts += 3000
	}

	// Send 4 GOPs (each 20 frames = 0.67s > 500ms target), with large IDR fragmented via FU-A.
	largeIDR := make([]byte, 3200)
	largeIDR[0] = 0x65
	for i := 1; i < len(largeIDR); i++ {
		largeIDR[i] = byte(i)
	}

	for gop := 0; gop < 4; gop++ {
		// Packet 1 of IDR frame: STAP-A with SPS + PPS.
		if err := p.PushRTP(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: false},
			Payload: buildSTAPA(testValidSPS, syntheticPPS),
		}); err != nil {
			t.Fatal(err)
		}
		seq++

		// Packet 2..k of IDR frame: FU-A fragments of largeIDR.
		frags := payloader.Payload(1100, largeIDR)
		if len(frags) < 2 {
			t.Fatalf("expected FU-A fragmentation, got %d packets", len(frags))
		}
		for idx, frag := range frags {
			if err := p.PushRTP(&rtp.Packet{
				Header: rtp.Header{
					SequenceNumber: seq,
					Timestamp:      ts,
					Marker:         idx == len(frags)-1,
				},
				Payload: frag,
			}); err != nil {
				t.Fatal(err)
			}
			seq++
		}
		ts += 3000

		for f := 1; f < 20; f++ {
			delta := []byte{0x41, 0x9a, byte(f), byte(gop)}
			if err := p.PushRTP(&rtp.Packet{
				Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: true},
				Payload: delta,
			}); err != nil {
				t.Fatal(err)
			}
			seq++
			ts += 3000
		}
	}

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	stats := p.Stats()
	if !stats.InitReady {
		t.Fatal("expected init segment ready")
	}
	if stats.DroppedBeforeIDR != 3 {
		t.Fatalf("expected 3 pre-IDR frames dropped, got %d", stats.DroppedBeforeIDR)
	}
	if stats.SegmentsEmitted != 4 {
		t.Fatalf("expected 4 segments emitted, got %d", stats.SegmentsEmitted)
	}
	if stats.ActiveSegments != 3 {
		t.Fatalf("expected 3 active segments in sliding window, got %d", stats.ActiveSegments)
	}

	initSeg, ok := p.Init()
	if !ok || string(initSeg[4:8]) != "ftyp" {
		t.Fatalf("invalid init segment")
	}
	if _, ok := p.Segment("seg-1.m4s"); ok {
		t.Fatal("seg-1.m4s should have been evicted from MaxSegments=3 window")
	}
	for _, name := range []string{"seg-2.m4s", "seg-3.m4s", "seg-4.m4s"} {
		seg, ok := p.Segment(name)
		if !ok || len(seg) == 0 || string(seg[4:8]) != "moof" {
			t.Fatalf("missing or malformed segment %s", name)
		}
	}
	pl, ok := p.Playlist()
	if !ok {
		t.Fatal("expected playlist")
	}
	if !strings.Contains(pl, "#EXT-X-MEDIA-SEQUENCE:1") {
		t.Fatalf("expected media sequence 1 after eviction, got:\n%s", pl)
	}
	if !strings.Contains(pl, "#EXT-X-ENDLIST") {
		t.Fatalf("expected ENDLIST after Close(), got:\n%s", pl)
	}
}

func TestLiveHLSPackagerDiscardsBrokenFUAWithoutCrashing(t *testing.T) {
	asm := NewRTPToH264Assembler()
	payloader := &codecs.H264Payloader{}
	big := make([]byte, 3000)
	big[0] = 0x65
	frags := payloader.Payload(1000, big)
	if len(frags) < 3 {
		t.Fatalf("expected >= 3 fragments, got %d", len(frags))
	}
	// Push fragment 0 (seq 10) and skip fragment 1 (seq 11) -> gap at seq 12.
	asm.Push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 10, Timestamp: 9000}, Payload: frags[0]})
	asm.Push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 12, Timestamp: 9000, Marker: true}, Payload: frags[2]})
	if asm.DroppedCorruptNALs == 0 {
		t.Fatal("expected DroppedCorruptNALs > 0 on FU-A sequence gap")
	}
	// Following complete frame must still assemble cleanly.
	frames := asm.Push(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 13, Timestamp: 12000, Marker: true},
		Payload: []byte{0x65, 0x88, 0x84, 0x01},
	})
	if len(frames) != 1 || !frames[0].KeyFrame {
		t.Fatalf("expected clean recovery on next frame, got %+v", frames)
	}
}

func TestLiveHLSPackagerReturnedBytesAreIsolated(t *testing.T) {
	p, err := NewLiveHLSPackager(LiveHLSConfig{TargetSegmentDuration: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	seq, ts := uint16(1), uint32(90_000)
	for _, payload := range [][]byte{
		buildSTAPA(testValidSPS, syntheticPPS),
		{0x65, 0x88, 0x84, 0x00},
		{0x41, 0x9a, 0x00, 0x01},
		{0x65, 0x88, 0x84, 0x02},
	} {
		if err := p.PushRTP(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: true},
			Payload: payload,
		}); err != nil {
			t.Fatal(err)
		}
		seq++
		ts += defaultHLSFrameTicks
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	init, ok := p.Init()
	if !ok || len(init) == 0 {
		t.Fatal("missing init segment")
	}
	init[0] ^= 0xff
	freshInit, ok := p.Init()
	if !ok || freshInit[0] == init[0] {
		t.Fatal("mutating Init result corrupted the packager")
	}

	segment, ok := p.Segment("seg-1.m4s")
	if !ok || len(segment) == 0 {
		t.Fatal("missing first segment")
	}
	segment[0] ^= 0xff
	freshSegment, ok := p.Segment("seg-1.m4s")
	if !ok || freshSegment[0] == segment[0] {
		t.Fatal("mutating Segment result corrupted the packager")
	}
}

func TestLiveHLSPackagerRejectsSegmentOverMemoryBudget(t *testing.T) {
	p, err := NewLiveHLSPackager(LiveHLSConfig{
		TargetSegmentDuration:   time.Millisecond,
		MaxRetainedSegmentBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	seq, ts := uint16(1), uint32(90_000)
	for _, payload := range [][]byte{
		buildSTAPA(testValidSPS, syntheticPPS),
		{0x65, 0x88, 0x84, 0x00},
		{0x65, 0x88, 0x84, 0x01},
	} {
		err = p.PushRTP(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: true},
			Payload: payload,
		})
		seq++
		ts += defaultHLSFrameTicks
	}
	if err == nil || !strings.Contains(err.Error(), "retained-segment budget") {
		t.Fatalf("PushRTP error = %v, want retained-segment budget rejection", err)
	}
	if got := p.Stats().RetainedSegmentBytes; got != 0 {
		t.Fatalf("retained segment bytes = %d, want 0 after rejection", got)
	}
}

func TestLiveHLSPackagerDecodesWithFFmpeg(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	dir := t.TempDir()
	h264Path := filepath.Join(dir, "input.h264")
	// 4 seconds at 30fps, 640x360, IDR every 1s (30 frames), baseline profile.
	gen := exec.Command(ffmpegPath,
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=4:size=640x360:rate=30",
		"-pix_fmt", "yuv420p",
		"-c:v", "libx264", "-profile:v", "baseline", "-preset", "ultrafast",
		"-g", "30", "-keyint_min", "30", "-sc_threshold", "0",
		"-f", "h264", h264Path,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate h264: %v: %s", err, string(out))
	}
	raw, err := os.ReadFile(h264Path)
	if err != nil {
		t.Fatal(err)
	}
	frames, _, _, err := ParseAnnexB(raw)
	if err != nil {
		t.Fatal(err)
	}

	packager, err := NewLiveHLSPackager(LiveHLSConfig{
		TargetSegmentDuration: 1 * time.Second,
		MaxSegments:           10,
		Width:                 640,
		Height:                360,
	})
	if err != nil {
		t.Fatal(err)
	}

	payloader := &codecs.H264Payloader{}
	seq := uint16(1)
	for _, fr := range frames {
		for nIdx, nal := range fr.NALs {
			pkts := payloader.Payload(1200, nal)
			for pIdx, payload := range pkts {
				marker := nIdx == len(fr.NALs)-1 && pIdx == len(pkts)-1
				if err := packager.PushRTP(&rtp.Packet{
					Header: rtp.Header{
						Version:        2,
						PayloadType:    102,
						SequenceNumber: seq,
						Timestamp:      fr.Timestamp,
						SSRC:           0x12345678,
						Marker:         marker,
					},
					Payload: payload,
				}); err != nil {
					t.Fatal(err)
				}
				seq++
			}
		}
	}
	if err := packager.Close(); err != nil {
		t.Fatal(err)
	}

	hlsDir := filepath.Join(dir, "hls")
	if err := os.MkdirAll(hlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initSeg, ok := packager.Init()
	if !ok {
		t.Fatal("missing init segment")
	}
	if err := os.WriteFile(filepath.Join(hlsDir, "init.mp4"), initSeg, 0o644); err != nil {
		t.Fatal(err)
	}
	pl, ok := packager.Playlist()
	if !ok {
		t.Fatal("missing playlist")
	}
	if err := os.WriteFile(filepath.Join(hlsDir, "live.m3u8"), []byte(pl), 0o644); err != nil {
		t.Fatal(err)
	}
	stats := packager.Stats()
	if stats.SegmentsEmitted < 2 {
		t.Fatalf("expected >= 2 segments, got %d", stats.SegmentsEmitted)
	}
	for i := uint32(1); i <= uint32(stats.SegmentsEmitted); i++ {
		name := fmt.Sprintf("seg-%d.m4s", i)
		seg, ok := packager.Segment(name)
		if !ok {
			t.Fatalf("missing segment %s", name)
		}
		if err := os.WriteFile(filepath.Join(hlsDir, name), seg, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	decode := exec.Command(ffmpegPath, "-v", "error", "-i", filepath.Join(hlsDir, "live.m3u8"), "-f", "null", "-")
	if out, err := decode.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg decode live HLS failed: %v: %s\nplaylist:\n%s", err, string(out), pl)
	} else if len(bytes.TrimSpace(out)) != 0 {
		t.Fatalf("ffmpeg reported decode errors: %s", string(out))
	}
}

func BenchmarkLiveHLSPackager720p30(b *testing.B) {
	// Simulate 1.2 Mbps 720p30 H.264 stream (~125 RTP packets/sec, ~1200 B/pkt,
	// IDR every 60 frames / 2s). Measure per-packet in-process CMAF packaging cost.
	payloader := &codecs.H264Payloader{}
	idr := make([]byte, 16000)
	idr[0] = 0x65
	delta := make([]byte, 4000)
	delta[0] = 0x41

	var stream []*rtp.Packet
	seq := uint16(1)
	ts := uint32(90000)
	for f := 0; f < 120; f++ {
		if f%60 == 0 {
			stream = append(stream, &rtp.Packet{
				Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: false},
				Payload: buildSTAPA(testValidSPS, syntheticPPS),
			})
			seq++
			frags := payloader.Payload(1200, idr)
			for i, frag := range frags {
				stream = append(stream, &rtp.Packet{
					Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: i == len(frags)-1},
					Payload: frag,
				})
				seq++
			}
		} else {
			frags := payloader.Payload(1200, delta)
			for i, frag := range frags {
				stream = append(stream, &rtp.Packet{
					Header:  rtp.Header{SequenceNumber: seq, Timestamp: ts, Marker: i == len(frags)-1},
					Payload: frag,
				})
				seq++
			}
		}
		ts += 3000
	}

	packager, err := NewLiveHLSPackager(LiveHLSConfig{
		TargetSegmentDuration: 2 * time.Second,
		MaxSegments:           6,
		Width:                 1280,
		Height:                720,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = packager.Close() })

	var totalBytes int64
	for _, pkt := range stream {
		totalBytes += int64(len(pkt.Payload))
	}
	b.SetBytes(totalBytes / int64(len(stream)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pkt := stream[i%len(stream)]
		if err := packager.PushRTP(pkt); err != nil {
			b.Fatal(err)
		}
	}
}
