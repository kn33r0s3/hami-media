package livestate

import (
	"bytes"
	"errors"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	want := Frame{Epoch: 7, Sequence: 42, CapturedAtUnixNano: 123456789, Kind: KindSnapshot, Payload: []byte("scene-state")}
	wire, err := want.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalBinary(wire)
	if err != nil {
		t.Fatal(err)
	}
	if got.Epoch != want.Epoch || got.Sequence != want.Sequence || got.CapturedAtUnixNano != want.CapturedAtUnixNano || got.Kind != want.Kind || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("round trip mismatch: got %+v, want %+v", got, want)
	}
	wire[len(wire)-1] ^= 0xff
	if bytes.Equal(got.Payload, wire[HeaderSize:]) {
		t.Fatal("decoded payload aliases the wire buffer")
	}
}

func TestReceiverRequiresSnapshotAndRejectsReplay(t *testing.T) {
	r := &Receiver{}
	result, err := r.Apply(Frame{Epoch: 1, Sequence: 1, Kind: KindReplace, Payload: []byte("not-a-snapshot")})
	if err != nil || result != ApplyNeedSnapshot {
		t.Fatalf("replace before snapshot = %v, %v; want NeedSnapshot", result, err)
	}
	result, err = r.Apply(Frame{Epoch: 2, Sequence: 4, Kind: KindSnapshot, Payload: []byte("state-4")})
	if err != nil || result != ApplyAccepted {
		t.Fatalf("snapshot = %v, %v", result, err)
	}
	result, err = r.Apply(Frame{Epoch: 2, Sequence: 9, Kind: KindReplace, Payload: []byte("state-9")})
	if err != nil || result != ApplyAccepted {
		t.Fatalf("newer replace = %v, %v", result, err)
	}
	for _, stale := range []Frame{
		{Epoch: 2, Sequence: 8, Kind: KindReplace, Payload: []byte("old-state")},
		{Epoch: 2, Sequence: 4, Kind: KindSnapshot, Payload: []byte("replayed-snapshot")},
		{Epoch: 1, Sequence: 100, Kind: KindSnapshot, Payload: []byte("old-epoch")},
	} {
		result, err = r.Apply(stale)
		if err != nil || result != ApplyIgnoredStale {
			t.Fatalf("stale frame %+v = %v, %v", stale, result, err)
		}
	}
	state, ok := r.Current()
	if !ok || state.Epoch != 2 || state.Sequence != 9 || string(state.Payload) != "state-9" {
		t.Fatalf("receiver rolled back: %+v, ready=%v", state, ok)
	}
}

func TestReceiverEpochTransitionRequiresSnapshot(t *testing.T) {
	r := &Receiver{}
	_, _ = r.Apply(Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: []byte("epoch-1")})
	result, err := r.Apply(Frame{Epoch: 2, Sequence: 1, Kind: KindReplace, Payload: []byte("invalid-new-epoch")})
	if err != nil || result != ApplyNeedSnapshot {
		t.Fatalf("new epoch replace = %v, %v; want NeedSnapshot", result, err)
	}
	result, err = r.Apply(Frame{Epoch: 2, Sequence: 1, Kind: KindSnapshot, Payload: []byte("epoch-2")})
	if err != nil || result != ApplyAccepted {
		t.Fatalf("new epoch snapshot = %v, %v", result, err)
	}
	result, err = r.Apply(Frame{Epoch: 1, Sequence: 999, Kind: KindSnapshot, Payload: []byte("old-epoch-replay")})
	if err != nil || result != ApplyIgnoredStale {
		t.Fatalf("old epoch replay = %v, %v", result, err)
	}
}

func TestCurrentReturnsDefensiveCopy(t *testing.T) {
	r := &Receiver{}
	_, err := r.Apply(Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: []byte("safe")})
	if err != nil {
		t.Fatal(err)
	}
	state, _ := r.Current()
	state.Payload[0] = 'X'
	again, _ := r.Current()
	if string(again.Payload) != "safe" {
		t.Fatalf("caller mutated receiver state: %q", again.Payload)
	}
}

func TestMalformedFramesRejected(t *testing.T) {
	valid, err := (Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: []byte("x")}).MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
		want error
	}{
		{name: "truncated", data: valid[:HeaderSize-1], want: ErrMalformedFrame},
		{name: "bad magic", data: append([]byte("NOPE"), valid[4:]...), want: ErrMalformedFrame},
		{name: "unsupported version", data: func() []byte { b := append([]byte(nil), valid...); b[4]++; return b }(), want: ErrUnsupportedVersion},
		{name: "reserved bits", data: func() []byte { b := append([]byte(nil), valid...); b[6] = 1; return b }(), want: ErrMalformedFrame},
		{name: "trailing byte", data: append(append([]byte(nil), valid...), 0), want: ErrMalformedFrame},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := UnmarshalBinary(tc.data)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestOversizeAndInvalidFieldsRejected(t *testing.T) {
	if _, err := (Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: make([]byte, MaxPayloadBytes+1)}).MarshalBinary(); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversize error = %v", err)
	}
	invalid := []Frame{
		{Sequence: 1, Kind: KindSnapshot},
		{Epoch: 1, Kind: KindSnapshot},
		{Epoch: 1, Sequence: 1, Kind: 99},
	}
	for _, frame := range invalid {
		if _, err := frame.MarshalBinary(); !errors.Is(err, ErrInvalidFrame) {
			t.Fatalf("frame %+v error = %v, want ErrInvalidFrame", frame, err)
		}
	}
}

func TestSequenceGapsAreAllowedForCompleteReplaceableState(t *testing.T) {
	r := &Receiver{}
	_, err := r.Apply(Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: []byte("initial")})
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.Apply(Frame{Epoch: 1, Sequence: 50, Kind: KindReplace, Payload: []byte("current")})
	if err != nil || result != ApplyAccepted {
		t.Fatalf("sequence gap = %v, %v", result, err)
	}
	state, _ := r.Current()
	if state.Sequence != 50 || string(state.Payload) != "current" {
		t.Fatalf("unexpected state after sequence gap: %+v", state)
	}
}

func TestReceiverConcurrentUpdatesNeverRollBack(t *testing.T) {
	r := &Receiver{}
	if result, err := r.Apply(Frame{Epoch: 3, Sequence: 1, Kind: KindSnapshot, Payload: []byte("initial")}); err != nil || result != ApplyAccepted {
		t.Fatalf("initial snapshot = %v, %v", result, err)
	}
	const updates = 128
	start := make(chan struct{})
	done := make(chan struct{}, updates)
	for sequence := uint64(2); sequence <= updates+1; sequence++ {
		sequence := sequence
		go func() {
			<-start
			_, _ = r.Apply(Frame{Epoch: 3, Sequence: sequence, Kind: KindReplace, Payload: []byte{byte(sequence)}})
			done <- struct{}{}
		}()
	}
	close(start)
	for i := 0; i < updates; i++ {
		<-done
	}
	state, ok := r.Current()
	if !ok || state.Sequence != updates+1 {
		t.Fatalf("concurrent updates ended at sequence %d, ready=%v; want %d", state.Sequence, ok, updates+1)
	}
}

func FuzzUnmarshalBinary(f *testing.F) {
	seed, err := (Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: []byte("seed")}).MarshalBinary()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte("not-a-frame"))
	f.Add(make([]byte, HeaderSize))
	f.Fuzz(func(t *testing.T, data []byte) {
		frame, err := UnmarshalBinary(data)
		if err == nil {
			if validateErr := frame.Validate(); validateErr != nil {
				t.Fatalf("decoder returned invalid frame: %v", validateErr)
			}
			if len(frame.Payload) > MaxPayloadBytes {
				t.Fatalf("decoder returned oversize payload: %d", len(frame.Payload))
			}
		}
	})
}
