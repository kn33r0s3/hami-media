//go:build unix

package main

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"
)

// testClip builds pictures of two slices each, with a keyframe every third one.
func testClip(t *testing.T, pictures int) *clip {
	t.Helper()
	var raw []byte
	add := func(nal ...byte) { raw = append(append(raw, 0, 0, 0, 1), nal...) }
	for picture := range pictures {
		kind := byte(0x41)
		if picture%3 == 0 {
			kind = 0x65
			add(0x67, 0x42, 0xe0, 0x1f)
			add(0x68, 0xce, 0x3c, 0x80)
		}
		// Both slices end in the same bytes, so their second packets are identical.
		body := bytes.Repeat([]byte{byte(picture + 1)}, 2000)
		add(append([]byte{kind, 0x80}, body...)...) // first_mb_in_slice = 0
		add(append([]byte{kind, 0x40}, body...)...) // first_mb_in_slice > 0
	}
	source, err := loadClip(raw)
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func TestLoadClipKeepsMultiSlicePicturesWhole(t *testing.T) {
	source := testClip(t, 6)
	if len(source.frames) != 6 {
		t.Fatalf("pictures = %d, want 6", len(source.frames))
	}
	for index, key := range source.keyframe {
		if key != (index%3 == 0) {
			t.Fatalf("picture %d keyframe = %t", index, key)
		}
	}
}

func TestQualityStopsAtALostPacketUntilTheNextKeyframe(t *testing.T) {
	source := testClip(t, 6)
	const total = 12 // the clip twice
	sent := &sendLog{sentAt: make([]atomic.Int64, total)}
	v := &viewer{frames: make(map[int]*frameState)}
	base := time.Now()
	const offset = uint32(1<<32 - 5*ticksPerFrame) // timestamps wrap during the test
	for number := range total {
		at := base.Add(time.Duration(number) * time.Second / framesPerSecond)
		sent.sentAt[number].Store(at.UnixNano())
		sent.last.Store(int64(number))
		for index, payload := range source.frames[number%6] {
			if number == 4 && index == 3 {
				continue // lost for good, so frames 4 and 5 cannot be decoded
			}
			packet := waitingPacket{payload, offset + uint32(number)*ticksPerFrame, at.Add(10 * time.Millisecond), true}
			v.receive(source, sent, packet)
			if number == 6 && index == 0 {
				v.receive(source, sent, packet) // a repeated parameter set
			}
		}
	}
	v.receive(source, sent, waitingPacket{[]byte("not from the clip"), offset, base, true})
	score := v.quality(source, sent, 0, total)
	if score.complete != total-1 || score.decodable != total-2 {
		t.Fatalf("complete = %d, decodable = %d, want %d and %d", score.complete, score.decodable, total-1, total-2)
	}
	if want := 100 * time.Millisecond; score.longestGap.Round(time.Millisecond) != want || score.freezes != 0 {
		t.Fatalf("longest gap = %v with %d freezes, want %v and 0", score.longestGap, score.freezes, want)
	}
	if latency := percentile(score.latencies, .5); latency < 9.9 || latency > 10.1 {
		t.Fatalf("latency = %.2f ms, want 10", latency)
	}
	if v.unknown != 1 || v.duplicates != 1 {
		t.Fatalf("unknown = %d, duplicates = %d, want 1 and 1", v.unknown, v.duplicates)
	}
}

func TestProtoFieldsReadsWhatTheWritersProduce(t *testing.T) {
	message := append(protoVarint(3, 300), protoBytes(requestOffer, sessionDescription("offer", "v=0"))...)
	fields := protoFields(message)
	if string(fields[3]) != "300" || string(protoFields(fields[requestOffer])[2]) != "v=0" {
		t.Fatalf("unexpected fields: %v", fields)
	}
	for size := range message { // truncated input must not panic
		protoFields(message[:size])
	}
}
