// Package livestate implements bounded, replaceable state updates for Hami media.
//
// It is deliberately not a video codec. It is intended for complete, compact
// states such as object transforms, cursor positions, poses, and scene metadata
// that receivers can render locally. Structural events and arbitrary camera
// pixels require separate reliable/event or media paths.
package livestate

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
)

const (
	ProtocolVersion uint8 = 1
	HeaderSize            = 36
	MaxPayloadBytes       = 60 * 1024
)

var (
	ErrInvalidFrame       = errors.New("livestate: invalid frame")
	ErrMalformedFrame     = errors.New("livestate: malformed frame")
	ErrUnsupportedVersion = errors.New("livestate: unsupported protocol version")
	ErrPayloadTooLarge    = errors.New("livestate: payload too large")
)

var magic = [4]byte{'H', 'L', 'S', '1'}

// Kind identifies the semantic role of a complete state payload.
type Kind uint8

const (
	// KindSnapshot establishes a state for a new epoch or repairs a receiver.
	KindSnapshot Kind = 1
	// KindReplace replaces the receiver's entire volatile state. It does not
	// depend on any previous update, so stale or missing updates can be skipped.
	KindReplace Kind = 2
)

// Frame carries a complete state, not a patch against the previous frame.
// Sequence is monotonic within Epoch. CapturedAtUnixNano is informational and
// must not be used as an ordering key across machines.
type Frame struct {
	Epoch              uint64
	Sequence           uint64
	CapturedAtUnixNano int64
	Kind               Kind
	Payload            []byte
}

func (f Frame) Validate() error {
	if f.Epoch == 0 || f.Sequence == 0 {
		return ErrInvalidFrame
	}
	if f.Kind != KindSnapshot && f.Kind != KindReplace {
		return ErrInvalidFrame
	}
	if len(f.Payload) > MaxPayloadBytes {
		return ErrPayloadTooLarge
	}
	return nil
}

// MarshalBinary encodes a frame with a fixed 36-byte header. Transport
// authentication and encryption are provided by the secure transport (for
// example, WebRTC DTLS/SCTP), not by this framing format.
func (f Frame) MarshalBinary() ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	out := make([]byte, HeaderSize+len(f.Payload))
	copy(out[:4], magic[:])
	out[4] = ProtocolVersion
	out[5] = byte(f.Kind)
	// Bytes 6..7 are reserved and remain zero.
	binary.BigEndian.PutUint64(out[8:16], f.Epoch)
	binary.BigEndian.PutUint64(out[16:24], f.Sequence)
	binary.BigEndian.PutUint64(out[24:32], uint64(f.CapturedAtUnixNano))
	binary.BigEndian.PutUint32(out[32:36], uint32(len(f.Payload)))
	copy(out[HeaderSize:], f.Payload)
	return out, nil
}

// UnmarshalBinary decodes one complete frame and rejects trailing or truncated
// bytes before allocating a payload-sized buffer.
func UnmarshalBinary(data []byte) (Frame, error) {
	if len(data) < HeaderSize {
		return Frame{}, ErrMalformedFrame
	}
	if string(data[:4]) != string(magic[:]) {
		return Frame{}, ErrMalformedFrame
	}
	if data[4] != ProtocolVersion {
		return Frame{}, ErrUnsupportedVersion
	}
	if data[6] != 0 || data[7] != 0 {
		return Frame{}, ErrMalformedFrame
	}
	payloadLen := binary.BigEndian.Uint32(data[32:36])
	if payloadLen > MaxPayloadBytes {
		return Frame{}, ErrPayloadTooLarge
	}
	if uint64(len(data)) != uint64(HeaderSize)+uint64(payloadLen) {
		return Frame{}, ErrMalformedFrame
	}
	f := Frame{
		Epoch:              binary.BigEndian.Uint64(data[8:16]),
		Sequence:           binary.BigEndian.Uint64(data[16:24]),
		CapturedAtUnixNano: int64(binary.BigEndian.Uint64(data[24:32])),
		Kind:               Kind(data[5]),
		Payload:            append([]byte(nil), data[HeaderSize:]...),
	}
	if err := f.Validate(); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrMalformedFrame, err)
	}
	return f, nil
}

// ApplyResult describes how a receiver handled a frame.
type ApplyResult uint8

const (
	ApplyAccepted ApplyResult = iota + 1
	ApplyIgnoredStale
	ApplyNeedSnapshot
)

// State is a defensive copy of the receiver's current state.
type State struct {
	Epoch              uint64
	Sequence           uint64
	CapturedAtUnixNano int64
	Payload            []byte
}

// Receiver applies complete state replacements. It is safe for concurrent use.
type Receiver struct {
	mu      sync.RWMutex
	ready   bool
	current State
}

// Apply accepts a new snapshot or a newer complete replacement. A newer epoch
// can only begin with a snapshot. Old epochs and stale sequence numbers are
// ignored, preventing authenticated replay from rolling state backwards.
func (r *Receiver) Apply(frame Frame) (ApplyResult, error) {
	if err := frame.Validate(); err != nil {
		return 0, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.ready {
		if frame.Kind != KindSnapshot {
			return ApplyNeedSnapshot, nil
		}
		r.store(frame)
		return ApplyAccepted, nil
	}

	if frame.Epoch < r.current.Epoch {
		return ApplyIgnoredStale, nil
	}
	if frame.Epoch > r.current.Epoch {
		if frame.Kind != KindSnapshot {
			return ApplyNeedSnapshot, nil
		}
		r.store(frame)
		return ApplyAccepted, nil
	}
	if frame.Sequence <= r.current.Sequence {
		return ApplyIgnoredStale, nil
	}

	// Snapshot and replace both carry full state. A same-epoch snapshot is a
	// valid repair if it is newer than the state already applied.
	r.store(frame)
	return ApplyAccepted, nil
}

func (r *Receiver) store(frame Frame) {
	r.current = State{
		Epoch:              frame.Epoch,
		Sequence:           frame.Sequence,
		CapturedAtUnixNano: frame.CapturedAtUnixNano,
		Payload:            append([]byte(nil), frame.Payload...),
	}
	r.ready = true
}

// Current returns the current state and whether a snapshot has been applied.
func (r *Receiver) Current() (State, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.ready {
		return State{}, false
	}
	state := r.current
	state.Payload = append([]byte(nil), state.Payload...)
	return state, true
}
