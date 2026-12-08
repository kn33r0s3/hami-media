package main

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestSFUPreservesEncodedH264AndOpusPayloads(t *testing.T) {
	server, verifier := testSFUHTTPServer(t)
	publisherToken, err := verifier.mintSFUToken("default", "publisher-encoded", []string{sfuTokenRolePublish}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewerToken, err := verifier.mintSFUToken("default", "viewer-encoded", []string{sfuTokenRoleSubscribe}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	h264NALs := decodeHexPayloads(t, []string{
		"6742c00adc96c0440000030004000003000a3c489e",
		"68ce0fc8",
		"6588843a2628000902c9d75e",
	})
	opusPayload, err := base64.StdEncoding.DecodeString("eIF7xhF29HUAAAeOymnbu8xI3Ba9m9NYJ3iTvDdEXs8tlwBpgBGALAM4q0Vh/Ym3fg0XvyClK7XqK17Tp0jRGPILXAFPX6GWIa7e4FMA1mVlPx+my7l3v5diwRLPjcJ9/QCA//rGiLbeELhPxiNr6ofJBQ==")
	if err != nil {
		t.Fatalf("decode Opus frame: %v", err)
	}

	publisher, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = publisher.Close() })
	videoTrack, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}, "video-h264", "publisher-encoded")
	if err != nil {
		t.Fatal(err)
	}
	audioTrack, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypeOpus,
		ClockRate: 48000,
		Channels:  2,
	}, "audio-opus", "publisher-encoded")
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
	status, body := testSFUPostJSON(t, server.URL+"/publisher", "test-bearer", m7hRemoteSDPRequest{
		PublisherID: "publisher-encoded",
		Offer:       publisher.LocalDescription().SDP,
		Token:       publisherToken,
	})
	if status != http.StatusOK {
		t.Fatalf("publisher status = %d, want 200: %s", status, body)
	}
	var publisherAnswer m7hRemoteSDPResponse
	if err := json.Unmarshal([]byte(body), &publisherAnswer); err != nil {
		t.Fatal(err)
	}
	if err := publisher.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: publisherAnswer.Answer}); err != nil {
		t.Fatal(err)
	}

	stopSending := make(chan struct{})
	senderDone := make(chan error, 1)
	var stopSenderOnce sync.Once
	stopSender := func() {
		stopSenderOnce.Do(func() {
			close(stopSending)
			if err := <-senderDone; err != nil {
				t.Errorf("encoded media sender: %v", err)
			}
		})
	}
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		videoSequence, audioSequence := uint16(1), uint16(1)
		videoTimestamp, audioTimestamp := uint32(90000), uint32(96000)
		for {
			select {
			case <-stopSending:
				senderDone <- nil
				return
			case <-ticker.C:
				for index, nal := range h264NALs {
					if err := videoTrack.WriteRTP(&rtp.Packet{
						Header: rtp.Header{
							Version: 2, PayloadType: 96, SequenceNumber: videoSequence,
							Timestamp: videoTimestamp, Marker: index == len(h264NALs)-1,
						},
						Payload: nal,
					}); err != nil {
						senderDone <- fmt.Errorf("write H.264 RTP: %w", err)
						return
					}
					videoSequence++
				}
				if err := audioTrack.WriteRTP(&rtp.Packet{
					Header: rtp.Header{
						Version: 2, PayloadType: 111, SequenceNumber: audioSequence,
						Timestamp: audioTimestamp, Marker: true,
					},
					Payload: opusPayload,
				}); err != nil {
					senderDone <- fmt.Errorf("write Opus RTP: %w", err)
					return
				}
				audioSequence++
				videoTimestamp += 3000
				audioTimestamp += 960
			}
		}
	}()
	defer stopSender()

	viewer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = viewer.Close() })
	receivedPayloads := make(chan string, 256)
	viewer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		go func() {
			for {
				packet, _, readErr := track.ReadRTP()
				if readErr != nil {
					return
				}
				if packet != nil {
					receivedPayloads <- fmt.Sprintf("%s/%x", track.Kind(), packet.Payload)
				}
			}
		}()
	})
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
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
		ViewerID:     "viewer-encoded",
		SubscriberID: "viewer-encoded-av",
		Keys: []sfuTrackKey{
			{PublisherID: "publisher-encoded", TrackID: "video-h264"},
			{PublisherID: "publisher-encoded", TrackID: "audio-opus"},
		},
		Offer: viewer.LocalDescription().SDP,
		Token: viewerToken,
	})
	if status != http.StatusOK {
		t.Fatalf("viewer status = %d, want 200: %s", status, body)
	}
	var viewerAnswer m7hRemoteSDPResponse
	if err := json.Unmarshal([]byte(body), &viewerAnswer); err != nil {
		t.Fatal(err)
	}
	if err := viewer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: viewerAnswer.Answer}); err != nil {
		t.Fatal(err)
	}

	expected := make(map[string]struct{}, len(h264NALs)+1)
	for _, nal := range h264NALs {
		expected[fmt.Sprintf("video/%x", nal)] = struct{}{}
	}
	expected[fmt.Sprintf("audio/%x", opusPayload)] = struct{}{}

	received := make(map[string]struct{}, len(expected))
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	for len(received) < len(expected) {
		select {
		case payload := <-receivedPayloads:
			if _, isExpected := expected[payload]; isExpected {
				received[payload] = struct{}{}
			}
		case <-deadline.C:
			t.Fatalf("viewer did not receive all original encoded payloads: received=%d/%d", len(received), len(expected))
		}
	}
	stopSender()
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

func decodeHexPayloads(t *testing.T, values []string) [][]byte {
	t.Helper()
	payloads := make([][]byte, 0, len(values))
	for _, value := range values {
		payload, err := hex.DecodeString(value)
		if err != nil {
			t.Fatalf("decode encoded payload: %v", err)
		}
		payloads = append(payloads, payload)
	}
	return payloads
}
