package main

import (
	"context"
	"encoding/json"
	"net/http"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestSFUHTTPViewerReceivesAudioAndVideoOnOnePeerConnection(t *testing.T) {
	server, verifier := testSFUHTTPServer(t)
	viewerToken, err := verifier.mintSFUToken("default", "viewer-1", []string{sfuTokenRoleSubscribe}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	type sourceTracks struct {
		video *webrtc.TrackLocalStaticSample
		audio *webrtc.TrackLocalStaticSample
	}
	sources := make([]sourceTracks, 0, 10)
	var status int
	var body string
	for publisherIndex := 1; publisherIndex <= 10; publisherIndex++ {
		publisherID := fmt.Sprintf("publisher-%d", publisherIndex)
		publisherToken, err := verifier.mintSFUToken("default", publisherID, []string{sfuTokenRolePublish}, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		publisher, err := webrtc.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = publisher.Close() })
		videoTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeVP8,
			ClockRate: 90000,
		}, publisherID+"-video", publisherID)
		if err != nil {
			t.Fatal(err)
		}
		audioTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypePCMU,
			ClockRate: audioSampleRate,
			Channels:  1,
		}, publisherID+"-audio", publisherID)
		if err != nil {
			t.Fatal(err)
		}
		videoSender, err := publisher.AddTrack(videoTrack)
		if err != nil {
			t.Fatal(err)
		}
		audioSender, err := publisher.AddTrack(audioTrack)
		if err != nil {
			t.Fatal(err)
		}
		drainRTCP(videoSender)
		drainRTCP(audioSender)

		publisherOffer, err := publisher.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := publisher.SetLocalDescription(publisherOffer); err != nil {
			t.Fatal(err)
		}
		if err := waitICEGathering(publisher); err != nil {
			t.Fatal(err)
		}
		status, body = testSFUPostJSON(t, server.URL+"/publisher", "test-bearer", m7hRemoteSDPRequest{
			PublisherID: publisherID,
			Offer:       publisher.LocalDescription().SDP,
			Token:       publisherToken,
		})
		if status != http.StatusOK {
			t.Fatalf("publish %s status = %d, want 200: %s", publisherID, status, body)
		}
		var publisherAnswer m7hRemoteSDPResponse
		if err := json.Unmarshal([]byte(body), &publisherAnswer); err != nil {
			t.Fatal(err)
		}
		if err := publisher.SetRemoteDescription(webrtc.SessionDescription{
			Type: webrtc.SDPTypeAnswer,
			SDP:  publisherAnswer.Answer,
		}); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, sourceTracks{video: videoTrack, audio: audioTrack})
	}

	sendCtx, stopSending := context.WithCancel(context.Background())
	defer stopSending()
	senderDone := make(chan struct{})
	go func() {
		defer close(senderDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-sendCtx.Done():
				return
			case <-ticker.C:
				for _, tracks := range sources {
					_ = tracks.video.WriteSample(media.Sample{
						Data:     []byte{0x10, 0x00, 0x00, 0x01, 0x9d, 0x01, 0x2a},
						Duration: 20 * time.Millisecond,
					})
					_ = tracks.audio.WriteSample(media.Sample{
						Data:     make([]byte, 160),
						Duration: 20 * time.Millisecond,
					})
				}
			}
		}
	}()
	defer func() {
		stopSending()
		<-senderDone
	}()

	viewer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = viewer.Close() })
	receivedTracks := make(chan string, 24)
	viewer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		trackName := track.StreamID() + "/" + track.ID()
		go func() {
			reported := false
			for {
				if _, _, readErr := track.ReadRTP(); readErr != nil {
					return
				}
				if !reported {
					receivedTracks <- trackName
					reported = true
				}
			}
		}()
	})
	trackKeys := make([]sfuTrackKey, 0, 20)
	for publisherIndex := 1; publisherIndex <= 10; publisherIndex++ {
		publisherID := fmt.Sprintf("publisher-%d", publisherIndex)
		trackKeys = append(trackKeys,
			sfuTrackKey{PublisherID: publisherID, TrackID: publisherID + "-video"},
			sfuTrackKey{PublisherID: publisherID, TrackID: publisherID + "-audio"},
		)
	}
	for _, key := range trackKeys {
		kind := webrtc.RTPCodecTypeVideo
		if strings.HasSuffix(key.TrackID, "-audio") {
			kind = webrtc.RTPCodecTypeAudio
		}
		if _, err := viewer.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{
			Direction: webrtc.RTPTransceiverDirectionRecvonly,
		}); err != nil {
			t.Fatalf("add %s transceiver: %v", kind, err)
		}
	}
	viewerOffer, err := viewer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := viewer.SetLocalDescription(viewerOffer); err != nil {
		t.Fatal(err)
	}
	if err := waitICEGathering(viewer); err != nil {
		t.Fatal(err)
	}
	status, body = testSFUPostJSON(t, server.URL+"/viewer", "test-bearer", m7hRemoteViewerRequest{
		ViewerID:     "viewer-1",
		SubscriberID: "viewer-1-av",
		Keys:         trackKeys,
		Offer:        viewer.LocalDescription().SDP,
		Token:        viewerToken,
	})
	if status != http.StatusOK {
		t.Fatalf("multi-track viewer status = %d, want 200: %s", status, body)
	}
	var viewerAnswer m7hRemoteSDPResponse
	if err := json.Unmarshal([]byte(body), &viewerAnswer); err != nil {
		t.Fatal(err)
	}
	if err := viewer.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  viewerAnswer.Answer,
	}); err != nil {
		t.Fatal(err)
	}

	received := make(map[string]bool, len(trackKeys))
	deadline := time.After(8 * time.Second)
	for len(received) < len(trackKeys) {
		select {
		case trackName := <-receivedTracks:
			received[trackName] = true
		case <-deadline:
			t.Fatalf("one PeerConnection did not receive every authorized publisher track: received=%v", received)
		}
	}
	stopSending()
	<-senderDone
	status, body = testSFUPostJSON(t, server.URL+"/cleanup", "test-bearer", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("cleanup status = %d, want 200: %s", status, body)
	}
	var cleanup m7hRemoteCleanupResponse
	if err := json.Unmarshal([]byte(body), &cleanup); err != nil {
		t.Fatal(err)
	}
	if !cleanup.CleanupVerified {
		t.Fatalf("cleanup did not verify: %+v", cleanup)
	}
}
