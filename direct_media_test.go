package main

import (
	"testing"
)

func TestStreamCounterTracksRTPDatagramBytesSeparately(t *testing.T) {
	var counter streamCounter
	if err := counter.bind("video/H264", 7, 96); err != nil {
		t.Fatal(err)
	}
	counter.record(1, 90_000, 20, 36)
	counter.record(2, 93_000, 24, 40)
	got := counter.snapshotResult()
	if got.BytesReceived != 44 || got.RTPDatagramBytesReceived != 76 || got.PacketsReceived != 2 {
		t.Fatalf("unexpected RTP byte counters: %+v", got)
	}
}
