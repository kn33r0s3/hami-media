package livestate

import (
	"context"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestPionDataChannelCarriesReplaceableState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	publisher, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	viewer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()

	remoteChannel := make(chan *webrtc.DataChannel, 1)
	viewer.OnDataChannel(func(dc *webrtc.DataChannel) {
		remoteChannel <- dc
	})
	publisherChannel, err := CreateReplaceableStateChannel(publisher, "hami-state")
	if err != nil {
		t.Fatal(err)
	}

	offer, err := publisher.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	offerGathered := webrtc.GatheringCompletePromise(publisher)
	if err := publisher.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-offerGathered:
	case <-ctx.Done():
		t.Fatal("timed out gathering publisher ICE candidates")
	}
	if err := viewer.SetRemoteDescription(*publisher.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	answer, err := viewer.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	answerGathered := webrtc.GatheringCompletePromise(viewer)
	if err := viewer.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-answerGathered:
	case <-ctx.Done():
		t.Fatal("timed out gathering viewer ICE candidates")
	}
	if err := publisher.SetRemoteDescription(*viewer.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	var viewerChannel *webrtc.DataChannel
	select {
	case viewerChannel = <-remoteChannel:
	case <-ctx.Done():
		t.Fatal("timed out receiving remote data channel")
	}

	states := make(chan State, 2)
	if err := BindStateReceiver(viewerChannel, &Receiver{}, Handlers{
		OnState: func(state State) { states <- state },
	}); err != nil {
		t.Fatal(err)
	}
	waitOpen := func(dc *webrtc.DataChannel) {
		t.Helper()
		if dc.ReadyState() == webrtc.DataChannelStateOpen {
			return
		}
		opened := make(chan struct{})
		dc.OnOpen(func() { close(opened) })
		if dc.ReadyState() == webrtc.DataChannelStateOpen {
			return
		}
		select {
		case <-opened:
		case <-ctx.Done():
			t.Fatal("timed out opening data channel")
		}
	}
	waitOpen(publisherChannel)
	waitOpen(viewerChannel)

	if err := SendState(publisherChannel, Frame{Epoch: 1, Sequence: 1, Kind: KindSnapshot, Payload: []byte("initial")}); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-states:
		if state.Sequence != 1 || string(state.Payload) != "initial" {
			t.Fatalf("unexpected snapshot: %+v", state)
		}
	case <-ctx.Done():
		t.Fatal("timed out receiving initial state")
	}

	if err := SendState(publisherChannel, Frame{Epoch: 1, Sequence: 7, Kind: KindReplace, Payload: []byte("latest")}); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-states:
		if state.Sequence != 7 || string(state.Payload) != "latest" {
			t.Fatalf("unexpected replacement: %+v", state)
		}
	case <-ctx.Done():
		t.Fatal("timed out receiving replacement state")
	}
}
