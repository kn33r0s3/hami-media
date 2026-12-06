package livestate

import (
	"errors"
	"fmt"

	"github.com/pion/webrtc/v4"
)

var (
	ErrNilPeerConnection = errors.New("livestate: nil peer connection")
	ErrNilDataChannel    = errors.New("livestate: nil data channel")
	ErrDataChannelClosed = errors.New("livestate: data channel is not open")
)

// Handlers receives the current state or asks the application to obtain a
// fresh snapshot. The callbacks run from Pion's data-channel callback path and
// should return quickly; expensive rendering should be scheduled elsewhere.
type Handlers struct {
	OnState           func(State)
	OnSnapshotRequest func(epoch, sequence uint64)
	OnProtocolError   func(error)
}

// CreateReplaceableStateChannel creates an unordered, zero-retransmission
// channel. This is appropriate only because every message contains the entire
// current volatile state. Applications must provide periodic refreshes or a
// separate reliable control path for snapshots and durable structural events.
func CreateReplaceableStateChannel(pc *webrtc.PeerConnection, label string) (*webrtc.DataChannel, error) {
	if pc == nil {
		return nil, ErrNilPeerConnection
	}
	ordered := false
	maxRetransmits := uint16(0)
	return pc.CreateDataChannel(label, &webrtc.DataChannelInit{
		Ordered:        &ordered,
		MaxRetransmits: &maxRetransmits,
	})
}

// SendState sends one complete state update over an open Pion data channel.
func SendState(dc *webrtc.DataChannel, frame Frame) error {
	if dc == nil {
		return ErrNilDataChannel
	}
	if dc.ReadyState() != webrtc.DataChannelStateOpen {
		return ErrDataChannelClosed
	}
	data, err := frame.MarshalBinary()
	if err != nil {
		return err
	}
	if err := dc.Send(data); err != nil {
		return fmt.Errorf("livestate: send data-channel state: %w", err)
	}
	return nil
}

// BindStateReceiver validates incoming messages and applies only newer complete
// states. The enclosing WebRTC connection supplies DTLS protection; it does
// not authenticate an application identity by itself. The caller must bind the
// connection to an authorized participant through its signaling/token layer.
func BindStateReceiver(dc *webrtc.DataChannel, receiver *Receiver, handlers Handlers) error {
	if dc == nil {
		return ErrNilDataChannel
	}
	if receiver == nil {
		return errors.New("livestate: nil receiver")
	}
	dc.OnMessage(func(message webrtc.DataChannelMessage) {
		frame, err := UnmarshalBinary(message.Data)
		if err != nil {
			if handlers.OnProtocolError != nil {
				handlers.OnProtocolError(err)
			}
			return
		}
		result, err := receiver.Apply(frame)
		if err != nil {
			if handlers.OnProtocolError != nil {
				handlers.OnProtocolError(err)
			}
			return
		}
		switch result {
		case ApplyAccepted:
			if state, ok := receiver.Current(); ok && handlers.OnState != nil {
				handlers.OnState(state)
			}
		case ApplyNeedSnapshot:
			if handlers.OnSnapshotRequest != nil {
				handlers.OnSnapshotRequest(frame.Epoch, frame.Sequence)
			}
		case ApplyIgnoredStale:
			// Expected under an unordered transport; no work is required.
		default:
			if handlers.OnProtocolError != nil {
				handlers.OnProtocolError(errors.New("livestate: unknown receiver result"))
			}
		}
	})
	return nil
}
