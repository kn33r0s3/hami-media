package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kn33r0s3/hami-media/internal/hamicore"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const testH264AccessUnit = "AAAAASdCAAyrgoPyAAAAASjOPIAAAAABJbggH/xx/nigACBHqovX1FcSaPqNPn1Gmn1Gmn1Gnz6jTT6jTT6jT59R" +
	"pp9Rpp9Rp8+o00+o00+o0+fUaafUabwD4Q+eKDrWL140AAQYY4Bn2DGnz4uNNPxpv//5YvX1F6xgChINCSRJzjsS" +
	"Sv4klXslTkq5OSrzkq9kqclXslTkq5OSr2SpyVeyVEuDUBoBgAoSDRyfHYklfzkq///8LxesXrEg0JBoSSLvKTEk" +
	"2lJlJlJlJlJlJlJlJlJlJlJlJiXC4ABFAJBoSDQklXlJiSbf//wvF6xesSNCQaKSTiSdSkqUmyVZKslWSrJVkqyV" +
	"OSr2SrJVkqJcGoBoBI0JBopKsmUlf//wvVReqi8YAoSDRSVOSvTkr1k2SLsmyRdk2SLsmyRdk2SLsmyRcS4XAAIo" +
	"BgChINFJslWSv//6rF69YvriQaEg0UlWTKSrJVkqyVZKslSkykqUmyVKTKSrJUS4NQDQCQaEg0yZSZSf//5axfXW" +
	"LxI0JBopKsmyVZKslWSrJVkqUmJJtZKiSbykykxJOolxIABHiRoSDTJUpKslf//wvWL1i8YAoSGhJN7JslSk2SrJ" +
	"VkqyVZKslTkq9kqyVKTZKiXBqAaAYAoSGjkq9kqyV///UUAAQPdesXr6jAABA+QkAAQUEdSEEaadVGmnVRp86qNN" +
	"OqjTTqo0+dVGmnVRpp1jT51Fxpp1jTTqLjT51jTTqLjTTrGn4wD4D8g+KDrW9eGAEK+GABgABoPPg98Hvjz4ti2L" +
	"YtnWCQ+dVGmnVRpv//5YvX1F6xgChINCSRQ+Ozkr+yVZKnJV5yVcnJV5yVeyVZKnJV7JU5KuTkq85KvEuFwAFAMB" +
	"QkGjki47HZyV/OSv///4Xi9YvWJBoSDRSRTZKslWSrJVkqyVZKslWSrJVkqyVOSr2SolwagaASDQkGjk/ykqyf//" +
	"4Xi9YvWJGhIaEkim85K1ZMSSrykqyVOSr2SrJVkqyVZKslWSrJUS4XAAJoBIaEg0cm9ki5ydf//wvVReqi8YAoSD" +
	"QklXnJ9Ekr0pKsmUmUmUmUmUmUmUmUmUmUmJcLgAEUAwBQkGhJK/WSrJX//9Vi9esX1xINCQaEkq9k2Sokm1kqyV" +
	"ZKslWSrJVkykqyYklXsmJcGoDQCQ0JBo5N5SVOSvf//y1i+usXiRoSDRSZybSk2SpyVeyVZKslWSrJVkqyVZKslT" +
	"krUS4XAAUAkNCQ0cleO2SrJW"

func TestLocalPairReceivesAudioAndVideoRTP(t *testing.T) {
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}

	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	result, err := runLocalPair(ctx, frames, 800*time.Millisecond)
	if err != nil {
		t.Fatalf("run local Pion pair: %v", err)
	}
	if result.EvidenceType != "TEST" || !result.LocalOnly {
		t.Fatalf("result did not identify a local TEST: %+v", result)
	}
	if result.PublisherState != webrtcConnected || result.SubscriberState != webrtcConnected {
		t.Fatalf("PeerConnections not connected: publisher=%s subscriber=%s",
			result.PublisherState, result.SubscriberState)
	}
	if result.Audio.Codec != "audio/PCMU" || result.Audio.PacketsReceived < 10 {
		t.Fatalf("audio RTP not received: %+v", result.Audio)
	}
	if result.Video.Codec != "video/H264" || result.Video.PacketsReceived == 0 {
		t.Fatalf("video RTP not received: %+v", result.Video)
	}
	if result.Audio.FirstTimestamp == result.Audio.LastTimestamp {
		t.Fatalf("audio RTP timestamp did not advance: %+v", result.Audio)
	}
	if result.Video.FirstTimestamp == result.Video.LastTimestamp {
		t.Fatalf("video RTP timestamp did not advance: %+v", result.Video)
	}
}

func TestRootDirectMediaCommandsUseSharedCoreRegistry(t *testing.T) {
	for _, command := range []string{
		"direct-media-contract", "direct-media-publish", "direct-media-receive",
	} {
		if !hamicore.IsDirectMediaWorkerCommand(command) {
			t.Errorf("shared worker registry does not recognize %q", command)
		}
	}
	handled, err := runHamiCoreSubcommand([]string{"direct-media-contract", "--unexpected"})
	if !handled || err == nil {
		t.Fatalf("root executable did not delegate to the shared worker dispatcher: handled %t, err %v", handled, err)
	}
	if hamicore.IsDirectMediaWorkerCommand("observe") {
		t.Fatal("worker registry unexpectedly owns a Core observation command")
	}
}

func TestReadH264FramesPreservesNonIDRSlices(t *testing.T) {
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	idrFrames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded IDR fixture: %v", err)
	}

	withPFrame := append(append([]byte(nil), fixture...), 0, 0, 0, 1, 0x41, 0x80)
	frames, err := readH264Frames(bytes.NewReader(withPFrame))
	if err != nil {
		t.Fatalf("read H.264 fixture with a non-IDR slice: %v", err)
	}
	if len(frames) != len(idrFrames)+1 {
		t.Fatalf("parsed %d frames, want original %d plus one non-IDR slice",
			len(frames), len(idrFrames))
	}
	if !bytes.HasSuffix(frames[len(frames)-1].Data, []byte{0, 0, 0, 1, 0x41, 0x80}) {
		t.Fatal("last media sample does not retain the non-IDR slice")
	}
}

type stubUDPMuxForTest struct {
	conn       net.PacketConn
	closeCalls int
}

func (m *stubUDPMuxForTest) GetConn(string, net.Addr) (net.PacketConn, error) {
	return m.conn, nil
}

func (m *stubUDPMuxForTest) RemoveConnByUfrag(string) {}

func (m *stubUDPMuxForTest) GetListenAddresses() []net.Addr {
	return []net.Addr{m.conn.LocalAddr()}
}

func (m *stubUDPMuxForTest) Close() error {
	m.closeCalls++
	return nil
}

func TestCountingUDPMuxCountsPeerWritesWithoutClosingSharedMux(t *testing.T) {
	sharedSocket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	effectiveReadBuffer, err := setUDPConnReadBuffer(sharedSocket, 64*1024)
	if err != nil {
		t.Fatal(err)
	}
	if effectiveReadBuffer <= 0 {
		t.Fatalf("effective UDP receive buffer = %d, want positive size", effectiveReadBuffer)
	}
	t.Cleanup(func() {
		if err := sharedSocket.Close(); err != nil {
			t.Errorf("close shared UDP socket: %v", err)
		}
	})
	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := receiver.Close(); err != nil {
			t.Errorf("close receiver UDP socket: %v", err)
		}
	})

	underlying := &stubUDPMuxForTest{conn: sharedSocket}
	mux := newCountingUDPMux(underlying)
	conn, err := mux.GetConn("viewer", receiver.LocalAddr())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := conn.WriteTo([]byte{1}, receiver.LocalAddr()); err != nil || n != 1 {
		t.Fatalf("write through counting mux: n=%d err=%v", n, err)
	}
	if err := receiver.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 1)
	if n, _, err := receiver.ReadFrom(buffer); err != nil || n != 1 {
		t.Fatalf("read through shared socket: n=%d err=%v", n, err)
	}
	if got := mux.conn.nonSTUNPacketsWritten.Load(); got != 1 {
		t.Fatalf("nonSTUNPacketsWritten = %d, want 1", got)
	}
	if err := mux.Close(); err != nil {
		t.Fatal(err)
	}
	if underlying.closeCalls != 0 {
		t.Fatalf("shared mux close calls = %d, want 0", underlying.closeCalls)
	}
}

func TestPacketReadCountingConnCountsDatagrams(t *testing.T) {
	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	counted := &packetReadCountingConn{PacketConn: receiver}
	t.Cleanup(func() {
		if err := counted.Close(); err != nil {
			t.Errorf("close counted UDP socket: %v", err)
		}
	})

	sender, err := net.DialUDP("udp4", nil, receiver.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sender.Close(); err != nil {
			t.Errorf("close sender UDP socket: %v", err)
		}
	})
	if _, err := sender.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := counted.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 1)
	if n, _, err := counted.ReadFrom(buffer); err != nil || n != 1 {
		t.Fatalf("read datagram: n=%d err=%v", n, err)
	}
	if got := counted.packetsRead.Load(); got != 1 {
		t.Fatalf("packetsRead = %d, want 1", got)
	}
	if got := counted.nonSTUNPacketsRead.Load(); got != 1 {
		t.Fatalf("nonSTUNPacketsRead = %d, want 1", got)
	}
	if got := counted.stunPacketsRead.Load(); got != 0 {
		t.Fatalf("stunPacketsRead = %d, want 0", got)
	}
	if n, err := counted.WriteTo([]byte{2}, sender.LocalAddr()); err != nil || n != 1 {
		t.Fatalf("write datagram: n=%d err=%v", n, err)
	}
	if got := counted.packetsWritten.Load(); got != 1 {
		t.Fatalf("packetsWritten = %d, want 1", got)
	}
	if got := counted.bytesWritten.Load(); got != 1 {
		t.Fatalf("bytesWritten = %d, want 1", got)
	}
	if got := counted.nonSTUNPacketsWritten.Load(); got != 1 {
		t.Fatalf("nonSTUNPacketsWritten = %d, want 1", got)
	}
	if got := counted.stunPacketsWritten.Load(); got != 0 {
		t.Fatalf("stunPacketsWritten = %d, want 0", got)
	}
	if err := sender.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	nonSTUNBuffer := make([]byte, 1)
	if n, err := sender.Read(nonSTUNBuffer); err != nil || n != 1 {
		t.Fatalf("read non-STUN datagram: n=%d err=%v", n, err)
	}

	stunPacket := []byte{
		0x00, 0x01, 0x00, 0x00, 0x21, 0x12, 0xa4, 0x42,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	if n, err := counted.WriteTo(stunPacket, sender.LocalAddr()); err != nil || n != len(stunPacket) {
		t.Fatalf("write STUN datagram: n=%d err=%v", n, err)
	}
	if err := sender.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	stunBuffer := make([]byte, len(stunPacket))
	if n, err := sender.Read(stunBuffer); err != nil || n != len(stunPacket) {
		t.Fatalf("read STUN datagram: n=%d err=%v", n, err)
	}
	if got := counted.packetsWritten.Load(); got != 2 {
		t.Fatalf("packetsWritten = %d, want 2", got)
	}
	if got := counted.stunPacketsWritten.Load(); got != 1 {
		t.Fatalf("stunPacketsWritten = %d, want 1", got)
	}
	destination := counted.firstNonSTUNWriteDestination.Load()
	if destination == nil || *destination != sender.LocalAddr().String() {
		t.Fatalf("first non-STUN destination = %v, want %s", destination, sender.LocalAddr())
	}
}

func TestAggregateSFUSocketCountsDeduplicatesSharedRouterSocket(t *testing.T) {
	sharedRouterSocket := &packetReadCountingConn{}
	sharedRouterSocket.packetsWritten.Store(10)
	sharedRouterSocket.stunPacketsWritten.Store(3)
	sharedRouterSocket.nonSTUNPacketsWritten.Store(7)
	otherRouterSocket := &packetReadCountingConn{}
	otherRouterSocket.packetsWritten.Store(5)
	otherRouterSocket.stunPacketsWritten.Store(1)
	otherRouterSocket.nonSTUNPacketsWritten.Store(4)

	clientSockets := []*packetReadCountingConn{
		{},
		{},
		{},
	}
	for index, conn := range clientSockets {
		conn.packetsRead.Store(uint64(index + 2))
		conn.stunPacketsRead.Store(uint64(index + 1))
		conn.nonSTUNPacketsRead.Store(uint64(index + 1))
	}

	totals := aggregateSFUSocketCounts([]viewerEndpoint{
		{routerSocketConn: sharedRouterSocket, socketConn: clientSockets[0]},
		{routerSocketConn: sharedRouterSocket, socketConn: clientSockets[1]},
		{routerSocketConn: otherRouterSocket, socketConn: clientSockets[2]},
	})
	if totals.routerSockets != 2 || totals.routerWrites != 15 ||
		totals.routerSTUNWrites != 4 || totals.routerNonSTUNWrites != 11 {
		t.Fatalf("unexpected router socket aggregates: %+v", totals)
	}
	if totals.clientSockets != 3 || totals.clientReads != 9 ||
		totals.clientSTUNReads != 6 || totals.clientNonSTUNReads != 6 {
		t.Fatalf("unexpected client socket aggregates: %+v", totals)
	}
}

func TestLocalSFURoutesAuthorizedStreamsAndRTCP(t *testing.T) {
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	faultInjectors := map[string]*faultInjector{
		"hami-sfu-viewer-1": newFaultInjector().DropOrdinal(1),
		"hami-sfu-viewer-2": newFaultInjector().DropOrdinal(1),
	}
	result, err := runLocalSFUProofWithConfig(ctx, frames, 1500*time.Millisecond, sfuProofConfig{
		proofID: "sfu",
		tracks: []sfuTrackSpec{
			{publisherID: "hami-sfu-publisher", trackID: "stream-red"},
			{publisherID: "hami-sfu-publisher", trackID: "stream-blue"},
		},
		viewerTrackIndexes: []int{0, 1},
		measureLatency:     true,
		exerciseRTCP:       true,
		faultInjection:     faultInjectors,
	})
	if err != nil {
		t.Fatalf("run local SFU proof: %v", err)
	}
	if result.EvidenceType != "TEST" || !result.LocalOnly {
		t.Fatalf("result did not identify a local TEST: %+v", result)
	}
	if result.PublisherState != webrtcConnected {
		t.Fatalf("publisher PeerConnection not connected: %s", result.PublisherState)
	}
	if !result.UnauthorizedSubscriptionDenied {
		t.Fatal("router accepted a viewer subscription without authorization")
	}
	if !result.CleanupVerified {
		t.Fatal("router retained tracks, viewers, or subscriptions after cleanup")
	}
	if len(result.ForwardingErrors) != 0 {
		t.Fatalf("router reported forwarding errors: %v", result.ForwardingErrors)
	}
	if len(result.Viewers) != 2 || len(result.UpstreamFeedback) != 2 {
		t.Fatalf("expected two viewers and two upstream feedback records: %+v", result)
	}
	expectedTracks := []string{"stream-red", "stream-blue"}
	seenSSRCs := make(map[uint32]struct{}, len(result.Viewers))
	for index, viewer := range result.Viewers {
		if viewer.RequestedTrackID != expectedTracks[index] ||
			len(viewer.ReceivedTrackIDs) != 1 ||
			viewer.ReceivedTrackIDs[0] != viewer.RequestedTrackID ||
			!viewer.OnlyRequested {
			t.Fatalf("viewer %s received an unrequested stream: %+v", viewer.ViewerID, viewer)
		}
		if viewer.PeerConnection != webrtcConnected || viewer.Received.PacketsReceived == 0 {
			t.Fatalf("viewer %s did not receive RTP over a connected PeerConnection: %+v",
				viewer.ViewerID, viewer)
		}
		if viewer.Latency == nil || viewer.Latency.Frames == 0 || viewer.Latency.Unmatched != 0 {
			t.Fatalf("viewer %s had unmatched frame timestamps: %+v, received RTP timestamps %d..%d",
				viewer.ViewerID, viewer.Latency, viewer.Received.FirstTimestamp, viewer.Received.LastTimestamp)
		}
		if viewer.Received.SSRC == 0 {
			t.Fatalf("viewer %s received zero SSRC: %+v", viewer.ViewerID, viewer)
		}
		if _, exists := seenSSRCs[viewer.Received.SSRC]; exists {
			t.Fatalf("viewers share an egress SSRC: %+v", result.Viewers)
		}
		seenSSRCs[viewer.Received.SSRC] = struct{}{}
		injector, ok := faultInjectors[viewer.ViewerID]
		if !ok {
			t.Fatalf("viewer %s had no configured fault injector", viewer.ViewerID)
		}
		if got := injector.Stats().DroppedTotal; got != 1 {
			t.Fatalf("viewer %s injected drops = %d, want 1", viewer.ViewerID, got)
		}
		if viewer.RetransmittedPackets == 0 ||
			viewer.FeedbackForwarded.NACKReceived == 0 ||
			viewer.FeedbackForwarded.NACKRetransmitted == 0 ||
			viewer.FeedbackForwarded.NACKForwarded == 0 ||
			viewer.FeedbackForwarded.PLIForwarded != 1 ||
			viewer.FeedbackForwarded.FIRForwarded != 1 {
			t.Fatalf("viewer %s RTCP feedback/retransmission was incomplete: %+v",
				viewer.ViewerID, viewer)
		}
	}
	for index, feedback := range result.UpstreamFeedback {
		if feedback.TrackID != expectedTracks[index] ||
			feedback.Counts.NACKForwarded != 1 ||
			feedback.Counts.PLIForwarded != 1 ||
			feedback.Counts.FIRForwarded != 1 {
			t.Fatalf("publisher did not receive track-mapped NACK/PLI/FIR: %+v", feedback)
		}
	}
}

func TestM7HRemoteSFUChildProcess(t *testing.T) {
	if os.Getenv("HAMI_M7H_SFU_TEST_PROCESS") != "1" {
		return
	}
	token, err := readM7HSFUTokenFromFD()
	if err != nil {
		t.Fatalf("read M7-H SFU child token: %v", err)
	}
	limits := capacityLimits{MaxPublishers: 20, MaxSubscribers: 20}
	if err := runM7HSFUServer(token, defaultGoMemoryLimitBytes, limits, 1, 20, 20, true); err != nil {
		t.Fatalf("run M7-H SFU child process: %v", err)
	}
}

func newM7HRemoteSFUTestCommand(
	ctx context.Context,
	executable string,
	_ uint64,
	keyText string,
	listenerFile, tokenPipe *os.File,
) *exec.Cmd {
	command := exec.CommandContext(ctx, executable, "-test.run=^TestM7HRemoteSFUChildProcess$")
	command.Env = append(sfuChildEnv(keyText), "HAMI_M7H_SFU_TEST_PROCESS=1")
	command.ExtraFiles = []*os.File{listenerFile, tokenPipe}
	return command
}

func TestSplitM7HPublisherViewerScaleReceivesRTP(t *testing.T) {
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	remoteSFU, err := startM7HRemoteSFUWithCommand(ctx, newM7HRemoteSFUTestCommand)
	if err != nil {
		t.Fatalf("start split-process M7-H SFU: %v", err)
	}
	defer func() {
		if err := remoteSFU.Close(); err != nil {
			t.Errorf("close split-process M7-H SFU: %v", err)
		}
	}()

	for _, pairCount := range []int{1, 2, 5, 10} {
		t.Run(fmt.Sprintf("%d-publisher-viewer-pairs", pairCount), func(t *testing.T) {
			tracks := make([]sfuTrackSpec, pairCount)
			viewerTrackIndexes := make([]int, pairCount)
			publisherByTrack := make(map[string]string, pairCount)
			for index := range tracks {
				tracks[index] = sfuTrackSpec{
					publisherID: fmt.Sprintf("hami-m7h-regression-publisher-%02d-%02d", pairCount, index+1),
					trackID:     fmt.Sprintf("stream-regression-%02d-%02d", pairCount, index+1),
				}
				publisherByTrack[tracks[index].trackID] = tracks[index].publisherID
				viewerTrackIndexes[index] = index
			}
			result, err := runLocalSFUProofWithConfig(ctx, frames, 20*time.Second, sfuProofConfig{
				proofID:            "m7h",
				tracks:             tracks,
				viewerTrackIndexes: viewerTrackIndexes,
				measureLatency:     true,
				videoInterval:      200 * time.Millisecond,
				remoteSFU:          remoteSFU,
			})
			if err != nil {
				t.Fatalf("run split-process M7-H proof: %v", err)
			}
			if !result.CleanupVerified {
				t.Fatal("split-process M7-H proof did not verify cleanup")
			}
			if len(result.Viewers) != pairCount {
				t.Fatalf("got %d viewers, want %d", len(result.Viewers), pairCount)
			}
			var totalPackets, totalBytes, totalFrames uint64
			var totalSourceRead, totalEnqueued, totalDequeued, totalWritten uint64
			for _, viewer := range result.Viewers {
				if viewer.Received.PacketsReceived == 0 || !viewer.OnlyRequested {
					t.Fatalf("viewer %s did not receive its requested RTP stream: %+v", viewer.ViewerID, viewer)
				}
				path := viewer.RTPForwarding
				if path.RoomID != "default" ||
					path.PublisherID != publisherByTrack[viewer.RequestedTrackID] ||
					path.TrackID != viewer.RequestedTrackID ||
					path.StreamID != viewer.RequestedTrackID ||
					len(viewer.ReceivedStreamIDs) != 1 ||
					viewer.ReceivedStreamIDs[viewer.RequestedTrackID] != path.StreamID {
					t.Fatalf("viewer %s forwarding identity mismatch: requested=%s path=%+v receivedStreamIDs=%v",
						viewer.ViewerID, viewer.RequestedTrackID, path, viewer.ReceivedStreamIDs)
				}
				if path.SourcePacketsRead == 0 || path.QueueEnqueued == 0 ||
					path.QueueDequeued == 0 || path.WriteSucceeded == 0 {
					t.Fatalf("viewer %s did not traverse every RTP forwarding boundary: %+v",
						viewer.ViewerID, path)
				}
				if path.QueueDropped != 0 || path.WriteErrors != 0 {
					t.Fatalf("viewer %s forwarding reported drops or write errors: %+v",
						viewer.ViewerID, path)
				}
				t.Logf("forwarding path: room=%s publisher=%s track=%s stream=%s sourceRead=%d enqueued=%d dequeued=%d writesSucceeded=%d received=%d",
					path.RoomID,
					path.PublisherID,
					path.TrackID,
					path.StreamID,
					path.SourcePacketsRead,
					path.QueueEnqueued,
					path.QueueDequeued,
					path.WriteSucceeded,
					viewer.Received.PacketsReceived,
				)
				totalPackets += viewer.Received.PacketsReceived
				totalBytes += viewer.Received.BytesReceived
				totalSourceRead += path.SourcePacketsRead
				totalEnqueued += path.QueueEnqueued
				totalDequeued += path.QueueDequeued
				totalWritten += path.WriteSucceeded
				if viewer.Latency != nil {
					totalFrames += uint64(viewer.Latency.Frames)
				}
			}
			t.Logf("split-process delivery: pairs=%d rtpPackets=%d rtpBytes=%d receivedFrames=%d sourceRead=%d enqueued=%d dequeued=%d writesSucceeded=%d",
				pairCount, totalPackets, totalBytes, totalFrames, totalSourceRead, totalEnqueued, totalDequeued, totalWritten)
		})
	}
}

func TestSplitM7HM7HProofRecoversActualLossAndNoLossControlStaysQuiet(t *testing.T) {
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	startTestSFU := func(ctx context.Context) (*m7hRemoteSFUClient, error) {
		return startM7HRemoteSFUWithCommand(ctx, newM7HRemoteSFUTestCommand)
	}
	controlCtx, cancelControl := context.WithTimeout(context.Background(), 30*time.Second)
	controlSFU, err := startTestSFU(controlCtx)
	if err != nil {
		cancelControl()
		t.Fatalf("start split-process no-loss control SFU: %v", err)
	}
	control, err := runLocalSFUProofWithConfig(controlCtx, frames, 5*time.Second, sfuProofConfig{
		proofID: "m7h",
		tracks: []sfuTrackSpec{{
			publisherID: "hami-m7h-control-publisher",
			trackID:     "stream-m7h-control",
		}},
		viewerTrackIndexes: []int{0},
		measureLatency:     true,
		videoInterval:      200 * time.Millisecond,
		remoteSFU:          controlSFU,
	})
	if err != nil {
		cancelControl()
		t.Fatalf("run split-process no-loss control: %v", err)
	}
	if err := controlSFU.Close(); err != nil {
		cancelControl()
		t.Fatalf("close split-process no-loss control SFU: %v", err)
	}
	cancelControl()
	if len(control.Viewers) != 1 {
		t.Fatalf("no-loss control viewers = %d, want 1", len(control.Viewers))
	}
	controlViewer := control.Viewers[0]
	if controlViewer.Received.PacketsReceived == 0 ||
		len(controlViewer.RTPForwarding.FaultDroppedSequences) != 0 ||
		len(controlViewer.NACKSequences) != 0 ||
		len(controlViewer.NACKRecoveredSequences) != 0 ||
		controlViewer.NACKPacketsSent != 0 {
		t.Fatalf("no-loss control triggered loss recovery: %+v", controlViewer)
	}

	proofCtx, cancelProof := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancelProof()
	result, err := runLocalM7HProofWithSFUStarter(
		proofCtx,
		frames,
		MinDuration,
		1,
		startTestSFU,
	)
	if err != nil {
		t.Fatalf("run 60-second split-process M7-H proof with deterministic loss: %v", err)
	}
	if len(result.Viewers) != 1 {
		t.Fatalf("M7-H viewers = %d, want 1", len(result.Viewers))
	}
	viewer := result.Viewers[0]
	if !sfuProofHasNACKRecovery(result.Viewers) {
		t.Fatalf("M7-H proof did not NACK and recover its injected packet: %+v", viewer)
	}
	if len(viewer.RTPForwarding.FaultDroppedSequences) != 1 ||
		len(viewer.NACKRecoveredSequences) != 1 ||
		viewer.NACKPacketsSent == 0 ||
		viewer.FeedbackForwarded.NACKReceived == 0 ||
		viewer.FeedbackForwarded.NACKRetransmitted == 0 {
		t.Fatalf("M7-H genuine-loss evidence incomplete: %+v", viewer)
	}
	if got, want := viewer.RTPForwarding.FaultDroppedSequences[0], viewer.NACKRecoveredSequences[0]; got != want {
		t.Fatalf("recovered RTP sequence = %d, injected dropped sequence = %d", want, got)
	}
	t.Logf("split-process M7-H genuine-loss recovery: duration=%dms droppedAndRecoveredSequence=%d viewerRTP=%d NACKsSent=%d SFURetransmitted=%d",
		result.MediaDurationMS,
		viewer.NACKRecoveredSequences[0],
		viewer.Received.PacketsReceived,
		viewer.NACKPacketsSent,
		viewer.FeedbackForwarded.NACKRetransmitted,
	)
}

func TestLocalSFUCascadeRoutesRTCPAcrossWorkers(t *testing.T) {
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := runLocalSFUCascadeProof(ctx, frames, 1500*time.Millisecond)
	if err != nil {
		t.Fatalf("run local two-worker SFU cascade proof: %v", err)
	}
	if result.EvidenceType != "TEST" || !result.LocalOnly {
		t.Fatalf("cascade result did not identify a local TEST: %+v", result)
	}
	if result.Workers != 2 || result.Publishers != 1 || result.Viewers != 1 {
		t.Fatalf("unexpected cascade topology: %+v", result)
	}
	if result.RelayPacketsForwarded == 0 || result.ViewerPacketsReceived == 0 {
		t.Fatalf("cascade did not deliver media through both workers: %+v", result)
	}
	if !reflect.DeepEqual(result.RelayTrackIDs, []string{result.TrackID}) ||
		!reflect.DeepEqual(result.ViewerTrackIDs, []string{result.TrackID}) {
		t.Fatalf("cascade leaked or changed track identity: %+v", result)
	}
	if result.NACKReceived == 0 || result.NACKForwarded == 0 ||
		result.NACKRetransmitted == 0 ||
		!result.PLIReachedPublisher ||
		!result.FIRReachedPublisher || result.PLIForwarded == 0 || result.FIRForwarded == 0 {
		t.Fatalf("cascade RTCP/retransmission gate incomplete: %+v", result)
	}
	if !result.CleanupVerified {
		t.Fatalf("cascade left router state after cleanup: %+v", result)
	}
}

const webrtcConnected = "connected"

func TestProcessNACKBudgetIsBoundedAndReleases(t *testing.T) {
	router := &sfuRouter{}
	acquired := 0
	for acquired < sfuProcessNACKBudget {
		if !router.acquireNACKBudget() {
			t.Fatalf("budget rejected at %d of %d", acquired, sfuProcessNACKBudget)
		}
		acquired++
	}
	if router.acquireNACKBudget() {
		t.Fatal("process NACK budget admitted work beyond its limit")
	}
	if got := router.nackPending.Load(); got != sfuProcessNACKBudget {
		t.Fatalf("pending NACKs = %d, want %d", got, sfuProcessNACKBudget)
	}
	if got := router.nackProcessDropped.Load(); got == 0 {
		t.Fatal("process NACK overflow did not record a drop")
	}
	for router.nackPending.Load() > 0 {
		router.releaseNACKBudget()
	}
	if got := router.nackPending.Load(); got != 0 {
		t.Fatalf("pending NACKs after release = %d, want 0", got)
	}
}

func TestEgressShardDistributionIsStableAndBounded(t *testing.T) {
	for _, count := range []int{1, 4, 32} {
		indexes := make([]int, 0, 5000)
		for viewer := 1; viewer <= 5000; viewer++ {
			indexes = append(indexes, egressShardIndex(
				fmt.Sprintf("hami-sfu-viewer-%04d", viewer),
				count,
			))
		}
		first := indexes
		for viewer := 1; viewer <= 5000; viewer++ {
			got := egressShardIndex(
				fmt.Sprintf("hami-sfu-viewer-%04d", viewer),
				count,
			)
			if got != first[viewer-1] {
				t.Fatalf("shard assignment changed for viewer %d: got %d want %d", viewer, got, first[viewer-1])
			}
			if got < 0 || got >= count {
				t.Fatalf("shard assignment out of range: got %d count %d", got, count)
			}
		}
	}

	shard := &sfuEgressShard{
		subscriptions: make(map[string]*sfuSubscription),
		queue:         make(chan sfuEgressJob, sfuEgressShardQueueSize),
		router:        &sfuRouter{},
		closed:        make(chan struct{}),
	}
	packet := &rtp.Packet{Header: rtp.Header{SequenceNumber: 42, Timestamp: 99}}
	shard.enqueue(packet, layerBase, time.Now())
	job := <-shard.queue
	if job.packet.SequenceNumber != packet.SequenceNumber {
		t.Fatalf("egress queue changed sequence: got %d want %d", job.packet.SequenceNumber, packet.SequenceNumber)
	}
	if job.packet == packet {
		t.Fatal("egress queue stored the ingress packet pointer")
	}

	subscription := &sfuSubscription{
		viewerID:    "viewer-test",
		router:      shard.router,
		egressShard: shard,
		nackQueue:   make(chan queuedNACK, 8),
	}
	feedback := &rtcp.TransportLayerNack{SenderSSRC: 1, MediaSSRC: 2}
	subscription.enqueueNACK(feedback)
	nackJob := <-subscription.nackQueue
	shard.router.releaseNACKBudget()
	if nackJob.feedback != feedback {
		t.Fatal("subscription NACK queue changed the recovery target")
	}
	if got := subscription.feedbackSnapshot().NACKQueueDepth; got != 0 {
		t.Fatalf("NACK depth after dequeue = %d, want 0", got)
	}
}

func TestVideoFrameAssemblerRequiresCompleteContiguousFrame(t *testing.T) {
	assembler := &videoFrameAssembler{}
	push := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		return assembler.push(&rtp.Packet{Header: rtp.Header{
			SequenceNumber: sequence,
			Timestamp:      timestamp,
			Marker:         marker,
		}})
	}

	if ids := push(100, 10, false); len(ids) != 0 {
		t.Fatal("first frame has no known start boundary and must not be recorded")
	}
	if ids := push(101, 10, true); len(ids) != 0 {
		t.Fatal("first frame has no known start boundary and must not be recorded")
	}
	if ids := push(102, 20, false); len(ids) != 0 {
		t.Fatal("frame should not be recorded before its marker packet")
	}
	if ids := push(103, 20, true); len(ids) != 1 || ids[0] != 20 {
		t.Fatalf("complete frame = %v, want [20]", ids)
	}

	if ids := push(104, 30, false); len(ids) != 0 {
		t.Fatal("frame should not be recorded before its marker packet")
	}
	if ids := push(106, 30, true); len(ids) != 0 {
		t.Fatal("frame with a sequence gap must not be recorded")
	}
	if ids := push(107, 40, true); len(ids) != 1 || ids[0] != 40 {
		t.Fatalf("contiguous frame after gap recovery = %v, want [40]", ids)
	}
	if ids := push(107, 40, true); len(ids) != 0 {
		t.Fatal("duplicate packet from the completed frame must not create another sample")
	}

	primed := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 500,
	}
	if ids := primed.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 500,
		Timestamp:      50,
	}}); len(ids) != 0 {
		t.Fatal("frame should not be recorded before its marker packet")
	}
	if ids := primed.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 501,
		Timestamp:      50,
		Marker:         true,
	}}); len(ids) != 1 || ids[0] != 50 {
		t.Fatalf("frame with a verified initial sequence = %v, want [50]", ids)
	}

	reordered := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 600,
	}
	if ids := reordered.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 601,
		Timestamp:      60,
		Marker:         true,
	}}); len(ids) != 0 {
		t.Fatal("marker arriving before an earlier fragment must wait for that fragment")
	}
	if ids := reordered.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 600,
		Timestamp:      60,
	}}); len(ids) != 1 || ids[0] != 60 {
		t.Fatalf("reordered complete frame = %v, want [60]", ids)
	}

	wrapped := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 65535,
	}
	if ids := wrapped.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 0,
		Timestamp:      70,
		Marker:         true,
	}}); len(ids) != 0 {
		t.Fatal("wrapped marker arriving first must wait for the initial fragment")
	}
	if ids := wrapped.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 65535,
		Timestamp:      70,
	}}); len(ids) != 1 || ids[0] != 70 {
		t.Fatalf("wrapped reordered frame = %v, want [70]", ids)
	}

	lateRetransmission := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 800,
	}
	if ids := lateRetransmission.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 800,
		Timestamp:      80,
		Marker:         true,
	}}); len(ids) != 1 || ids[0] != 80 {
		t.Fatalf("first frame before late retransmission = %v, want [80]", ids)
	}
	if ids := lateRetransmission.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 801,
		Timestamp:      90,
	}}); len(ids) != 0 {
		t.Fatal("next frame should wait for its marker")
	}
	if ids := lateRetransmission.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 800,
		Timestamp:      80,
		Marker:         true,
	}}); len(ids) != 0 {
		t.Fatal("late packet from an older frame must be ignored")
	}
	if ids := lateRetransmission.push(&rtp.Packet{Header: rtp.Header{
		SequenceNumber: 802,
		Timestamp:      90,
		Marker:         true,
	}}); len(ids) != 1 || ids[0] != 90 {
		t.Fatalf("frame after late retransmission = %v, want [90]", ids)
	}
}

// FIX 31: marker loss. Frame 150 (8 packets, seqs 1002-1009, ts 100)
// loses its marker and five packets; frame 151 (one packet, seq
// 1010, ts 110) arrives but is finalised without counting (unknown
// boundary); frame 152 completes normally. The retransmits must
// complete 150 and 151 late on the same call (one packet can
// complete two span frames, and push reports both at once).
func TestVideoFrameAssemblerLateCompletionRecoversMarkerLoss(t *testing.T) {
	assembler := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 1000,
	}
	push := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		return assembler.push(&rtp.Packet{Header: rtp.Header{
			SequenceNumber: sequence,
			Timestamp:      timestamp,
			Marker:         marker,
		}})
	}
	// Frame 149 (ts 90, seqs 1000-1001): complete, primes the boundary.
	if ids := push(1000, 90, false); len(ids) != 0 {
		t.Fatal("frame 149 should wait for its marker")
	}
	if ids := push(1001, 90, true); len(ids) != 1 || ids[0] != 90 {
		t.Fatalf("frame 149 = %v, want [90]", ids)
	}
	// Frame 150 (ts 100): only 1002-1003 arrive; marker 1009 and
	// 1004-1008 are lost.
	if ids := push(1002, 100, false); len(ids) != 0 {
		t.Fatal("frame 150 should wait for its marker")
	}
	if ids := push(1003, 100, false); len(ids) != 0 {
		t.Fatal("frame 150 should wait for its marker")
	}
	// Frame 151 (ts 110, seq 1010, marker): arrives, finalised
	// without counting (unknown boundary).
	if ids := push(1010, 110, true); len(ids) != 0 {
		t.Fatal("frame 151 must not count while frame 150's boundary is unknown")
	}
	// Frame 152 (ts 120, seqs 1011-1012): complete normally.
	if ids := push(1011, 120, false); len(ids) != 0 {
		t.Fatal("frame 152 should wait for its marker")
	}
	if ids := push(1012, 120, true); len(ids) != 1 || ids[0] != 120 {
		t.Fatalf("frame 152 = %v, want [120]", ids)
	}
	// Retransmits for frame 150 arrive late, out of order.
	for _, sequence := range []uint16{1005, 1002, 1003, 1004, 1006, 1007, 1008} {
		if ids := push(sequence, 100, false); len(ids) != 0 {
			t.Fatalf("frame 150 should still be missing its marker after %d", sequence)
		}
	}
	// With the queue drained on every push, the marker call reports
	// both late frames at once: 150 completes from the span and 151,
	// already whole behind it, is released in the same call.
	if ids := push(1009, 100, true); len(ids) != 2 || ids[0] != 100 || ids[1] != 110 {
		t.Fatalf("late frames 150+151 = %v, want [100 110]", ids)
	}
	// Frame 151 was already reported on the marker call above; the
	// queue is empty, so a duplicate of its own packet reports
	// nothing new.
	if ids := push(1010, 110, true); len(ids) != 0 {
		t.Fatalf("duplicate must report nothing, got %v", ids)
	}
	// No further frames are queued.
	if ids := push(1011, 120, false); len(ids) != 0 {
		t.Fatalf("unexpected queued completion %v", ids)
	}
}

// FIX 31: fully-missed frames. Frames 150-152 (ts 100, 110, 120) never
// arrive at all; frame 153 (ts 130, seqs 1005-1006) waits for the
// span to be consumed. Their retransmits must complete all four
// late: 150-152 from the span, 153 from the re-check once the span
// is consumed.
func TestVideoFrameAssemblerLateCompletionRecoversMissedFrames(t *testing.T) {
	assembler := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 1000,
	}
	push := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		return assembler.push(&rtp.Packet{Header: rtp.Header{
			SequenceNumber: sequence,
			Timestamp:      timestamp,
			Marker:         marker,
		}})
	}
	// Frame 149 (ts 90, seqs 1000-1001): complete.
	if ids := push(1000, 90, false); len(ids) != 0 {
		t.Fatal("frame 149 should wait for its marker")
	}
	if ids := push(1001, 90, true); len(ids) != 1 || ids[0] != 90 {
		t.Fatalf("frame 149 = %v, want [90]", ids)
	}
	// Frames 150 (ts 100, seq 1002, marker), 151 (ts 110, seq 1003,
	// marker) and 152 (ts 120, seq 1004, marker) never arrive.
	// Frame 153 (ts 130, seqs 1005-1006) cannot complete yet: its
	// start is unproven while the missed frames' sequences are
	// still unconsumed in the span. It completes late, once the
	// retransmits consume the span.
	if ids := push(1005, 130, false); len(ids) != 0 {
		t.Fatal("frame 153 should wait for its marker")
	}
	if ids := push(1006, 130, true); len(ids) != 0 {
		t.Fatal("frame 153 must wait for the missed frames' retransmits")
	}
	// Retransmits for the missed frames arrive late.
	if ids := push(1002, 100, true); len(ids) != 1 || ids[0] != 100 {
		t.Fatalf("late frame 150 = %v, want [100]", ids)
	}
	if ids := push(1003, 110, true); len(ids) != 1 || ids[0] != 110 {
		t.Fatalf("late frame 151 = %v, want [110]", ids)
	}
	// With the queue drained on every push, this call reports both
	// 152 (from the span) and 153 (re-checked once the span is
	// consumed) at once.
	if ids := push(1004, 120, true); len(ids) != 2 || ids[0] != 120 || ids[1] != 130 {
		t.Fatalf("late frames 152+153 = %v, want [120 130]", ids)
	}
	// Frame 153 was already reported on the call above; the queue
	// is empty, so a duplicate of 152's packet reports nothing new.
	if ids := push(1004, 120, true); len(ids) != 0 {
		t.Fatalf("duplicate must report nothing, got %v", ids)
	}
}

// FIX 31: the gap tracker NACKs exactly the sequences between two
// received sequences, retries them after the retry interval, and
// never NACKs a sequence that arrived or a pre-subscription sequence.
// TestNACKGapTrackerSingleAttemptNoRetry pins LADDER FIX 5: a missing
// sequence is NACKed once, never retried. The retry (600 ms after the
// first NACK) was designed to honour a genuinely lost retransmit, but
// a frame dissolves ~400 ms after its first packet, so a retry
// retransmit can never complete its frame — at 20x10,000 the retries
// were the storm (run 2: 7.55M NACK sequences, 12.5M retransmits,
// 77% kernel/receive loss, delivery 22.6%). One attempt only.
func TestNACKGapTrackerSingleAttemptNoRetry(t *testing.T) {
	tracker := newNACKGapTracker()
	now := time.Unix(0, 0)
	// Pre-subscription sequences are never NACKed: the first observed
	// sequence anchors the tracker without naming anything before it.
	if batch := tracker.observe(100, now); len(batch) != 0 {
		t.Fatalf("first observe = %v, want empty", batch)
	}
	if batch := tracker.observe(101, now); len(batch) != 0 {
		t.Fatalf("contiguous observe = %v, want empty", batch)
	}
	// A gap of 102-104 is NACKed immediately on 105.
	if batch := tracker.observe(105, now); len(batch) != 3 || batch[0] != 102 || batch[2] != 104 {
		t.Fatalf("gap observe = %v, want [102 103 104]", batch)
	}
	// No retry before the interval, even on a later arrival.
	if batch := tracker.observe(106, now.Add(599*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("early retry = %v, want empty", batch)
	}
	// No retry at the interval either: the single attempt is spent, and
	// the gap is abandoned (a retry retransmit could not complete its
	// frame anyway — it dissolves ~400 ms after its first packet).
	if batch := tracker.observe(107, now.Add(600*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("retry observe = %v, want empty", batch)
	}
	// A retransmit of 103 removes it from the missing set; the next
	// retry names only 102 and 104.
	if batch := tracker.observe(103, now.Add(600*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("retransmit observe = %v, want empty", batch)
	}
	if batch := tracker.observe(108, now.Add(1200*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("second retry = %v, want empty", batch)
	}
	// After the single attempt the gap is abandoned (no retry at all).
	if batch := tracker.observe(109, now.Add(1800*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("abandoned retry = %v, want empty", batch)
	}
	// A jump over 1024 sequences is a reset, not a 1000+ gap.
	if batch := tracker.observe(2000, now.Add(1800*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("reset observe = %v, want empty", batch)
	}
	if batch := tracker.observe(2001, now.Add(1800*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("post-reset observe = %v, want empty", batch)
	}
	// A duplicate of an already-seen sequence names nothing.
	if batch := tracker.observe(2001, now.Add(1800*time.Millisecond)); len(batch) != 0 {
		t.Fatalf("duplicate observe = %v, want empty", batch)
	}
}

func TestParseSFUFrameDiagnosticIDsDeduplicatesAndSorts(t *testing.T) {
	ids, err := parseSFUFrameDiagnosticIDs(" 20,10,20 ")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []uint32{10, 20}) {
		t.Fatalf("unexpected frame IDs: %v", ids)
	}
	for _, invalid := range []string{"", "1,", "-1", "4294967296"} {
		if _, err := parseSFUFrameDiagnosticIDs(invalid); err == nil {
			t.Errorf("expected %q to be rejected", invalid)
		}
	}
}

func TestSFUFrameDiagnosticRecorderFiltersAndBoundsJSONL(t *testing.T) {
	var output bytes.Buffer
	recorder, err := newSFUFrameDiagnosticRecorder(&output, "selected.jsonl", []uint32{20}, 1)
	if err != nil {
		t.Fatal(err)
	}

	packet := &rtp.Packet{
		Header: rtp.Header{SequenceNumber: 10, Timestamp: 20, Marker: true},
	}
	assembler := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 10,
	}
	before := snapshotSFUFrameAssembler(assembler)
	ids := assembler.push(packet)
	after := snapshotSFUFrameAssembler(assembler)
	if len(ids) != 1 || ids[0] != 20 {
		t.Fatalf("expected complete frame 20, got %v", ids)
	}
	if err := recorder.record("viewer-1", "track-1", packet, before, after, ids[0], true); err != nil {
		t.Fatal(err)
	}
	unrelated := &rtp.Packet{Header: rtp.Header{SequenceNumber: 11, Timestamp: 21}}
	if err := recorder.record("viewer-1", "track-1", unrelated, after, after, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := recorder.record("viewer-1", "track-1", packet, before, after, ids[0], true); err != nil {
		t.Fatal(err)
	}
	outputText := output.String()

	var record sfuFrameDiagnosticRecord
	if err := json.NewDecoder(&output).Decode(&record); err != nil {
		t.Fatal(err)
	}
	if record.ViewerID != "viewer-1" || record.TrackID != "track-1" ||
		record.SequenceNumber != 10 || record.Timestamp != 20 || !record.Marker ||
		!record.FrameComplete || record.CompletedFrameID == nil || *record.CompletedFrameID != 20 {
		t.Fatalf("unexpected diagnostic record: %+v", record)
	}
	if !reflect.DeepEqual(record.Transitions, []string{
		"timestamp", "marker_seen", "marker_sequence", "next_frame_first_sequence",
	}) {
		t.Fatalf("unexpected assembler transitions: %v", record.Transitions)
	}
	if summary := recorder.summary(); summary == nil || summary.RecordsWritten != 1 || !summary.Truncated {
		t.Fatalf("unexpected diagnostic summary: %+v", summary)
	}
	if strings.Count(outputText, "\n") != 1 {
		t.Fatalf("diagnostic output exceeded its record cap: %q", outputText)
	}
}

func TestNACKQueueDropsOldestAtCapacity(t *testing.T) {
	subscription := &sfuSubscription{
		nackQueue: make(chan queuedNACK, nackQueueSize),
	}
	for sequence := 1; sequence <= nackQueueSize+1; sequence++ {
		subscription.enqueueNACK(&rtcp.TransportLayerNack{SenderSSRC: uint32(sequence)})
	}

	if got := len(subscription.nackQueue); got != nackQueueSize {
		t.Fatalf("NACK queue depth = %d, want %d", got, nackQueueSize)
	}
	oldest := <-subscription.nackQueue
	if got := oldest.feedback.SenderSSRC; got != 2 {
		t.Fatalf("oldest retained NACK has sequence marker %d, want 2", got)
	}
	counts := subscription.feedbackSnapshot()
	if counts.NACKReceived != uint64(nackQueueSize+1) ||
		counts.NACKEnqueued != uint64(nackQueueSize+1) ||
		counts.NACKDroppedQueueFull != 1 ||
		counts.NACKQueueDepth != uint64(nackQueueSize-1) {
		t.Fatalf("unexpected NACK queue counters after overflow: %+v", counts)
	}
}

func TestRTPQueueDropsOldestPacketWithoutBlocking(t *testing.T) {
	queue := make(chan queuedRTP, 2)
	subscription := &sfuSubscription{active: true, rtpQueue: queue}
	for sequence := uint16(1); sequence <= 3; sequence++ {
		dropped, err := subscription.enqueueRTP(&rtp.Packet{
			Header: rtp.Header{SequenceNumber: sequence},
		}, layerBase, time.Now())
		if err != nil {
			t.Fatalf("enqueue RTP sequence %d: %v", sequence, err)
		}
		if dropped != (sequence == 3) {
			t.Fatalf("sequence %d dropped=%v, want %v", sequence, dropped, sequence == 3)
		}
	}
	if got := len(queue); got != cap(queue) {
		t.Fatalf("RTP queue depth = %d, want capacity %d", got, cap(queue))
	}
	if got := subscription.rtpQueueEnqueued.Load(); got != 3 {
		t.Fatalf("RTP enqueued count = %d, want 3", got)
	}
	if got := subscription.rtpQueueDropped.Load(); got != 1 {
		t.Fatalf("RTP queue drop count = %d, want 1", got)
	}
	for _, want := range []uint16{2, 3} {
		entry := <-queue
		if entry.enqueuedAt.IsZero() {
			t.Fatal("queued RTP entry has no enqueue timestamp")
		}
		if got := entry.packet.SequenceNumber; got != want {
			t.Fatalf("queued sequence = %d, want %d", got, want)
		}
	}
}

func TestRTPQueueSharesPayloadAndCopiesMutableHeader(t *testing.T) {
	packet := &rtp.Packet{
		Header: rtp.Header{
			SSRC:           11,
			SequenceNumber: 7,
			CSRC:           []uint32{22},
		},
		Payload: []byte{1, 2, 3},
	}
	if err := packet.Header.SetExtension(1, []byte{4, 5}); err != nil {
		t.Fatalf("set input header extension: %v", err)
	}

	subscriptions := []*sfuSubscription{
		{active: true, rtpQueue: make(chan queuedRTP, 1)},
		{active: true, rtpQueue: make(chan queuedRTP, 1)},
	}
	entries := make([]queuedRTP, len(subscriptions))
	queued := make([]*rtp.Packet, len(subscriptions))
	for index, subscription := range subscriptions {
		if _, err := subscription.enqueueRTP(packet, layerBase, time.Now()); err != nil {
			t.Fatalf("enqueue packet for subscription %d: %v", index, err)
		}
		entries[index] = <-subscription.rtpQueue
		if !entries[index].ownsPacketCopy {
			t.Fatalf("subscription %d did not isolate mutable header data", index)
		}
		queued[index] = entries[index].packet
	}

	if &queued[0].Payload[0] != &packet.Payload[0] ||
		&queued[1].Payload[0] != &packet.Payload[0] ||
		&queued[0].Payload[0] != &queued[1].Payload[0] {
		t.Fatal("queued subscriptions must share the source payload")
	}

	for index, copy := range queued {
		if &copy.Header.CSRC[0] == &packet.Header.CSRC[0] {
			t.Fatalf("subscription %d shares mutable CSRC storage", index)
		}
		copy.Header.SSRC = uint32(index + 30)
		copy.Header.CSRC[0] = uint32(index + 40)
		if err := copy.Header.SetExtension(1, []byte{byte(index + 60)}); err != nil {
			t.Fatalf("set subscription %d header extension: %v", index, err)
		}
	}
	if packet.Header.SSRC != 11 || packet.Header.CSRC[0] != 22 ||
		!bytes.Equal(packet.Header.GetExtension(1), []byte{4, 5}) {
		t.Fatal("mutating a queued header changed the source header")
	}
	if queued[0].Header.SSRC == queued[1].Header.SSRC ||
		queued[0].Header.CSRC[0] == queued[1].Header.CSRC[0] ||
		bytes.Equal(queued[0].Header.GetExtension(1), queued[1].Header.GetExtension(1)) {
		t.Fatal("subscription headers must be independent")
	}
	for _, entry := range entries {
		releaseQueuedRTP(entry)
	}
}

func TestRTPQueueSharesHeaderlessPacketAcrossPionWriters(t *testing.T) {
	source := &rtp.Packet{
		Header:  rtp.Header{Version: 2, SSRC: 11, PayloadType: 96, SequenceNumber: 7},
		Payload: []byte{1, 2, 3},
	}
	subscription := &sfuSubscription{active: true, rtpQueue: make(chan queuedRTP, 1)}
	if _, err := subscription.enqueueRTP(source, layerBase, time.Now()); err != nil {
		t.Fatalf("enqueue packet: %v", err)
	}
	queued := <-subscription.rtpQueue
	if queued.packet != source || queued.ownsPacketCopy {
		t.Fatal("headerless source packet should be queued without a per-viewer packet copy")
	}

	writers := []*packetOwnershipTestWriter{
		{extensionID: 1, extensionValue: []byte{31}},
		{extensionID: 1, extensionValue: []byte{47}},
	}
	for index, writer := range writers {
		track, err := webrtc.NewTrackLocalStaticRTP(
			webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000},
			"video",
			fmt.Sprintf("stream-%d", index),
		)
		if err != nil {
			t.Fatalf("create track %d: %v", index, err)
		}
		context := packetOwnershipTestTrackContext{
			id:     fmt.Sprintf("track-%d", index),
			ssrc:   webrtc.SSRC(30 + index),
			writer: writer,
		}
		if _, err := track.Bind(context); err != nil {
			t.Fatalf("bind track %d: %v", index, err)
		}
		if err := track.WriteRTP(queued.packet); err != nil {
			t.Fatalf("write packet to track %d: %v", index, err)
		}
		if got := writer.header.SSRC; got != uint32(30+index) {
			t.Fatalf("track %d SSRC = %d, want %d", index, got, 30+index)
		}
		if got := writer.header.GetExtension(1); !bytes.Equal(got, writer.extensionValue) {
			t.Fatalf("track %d extension = %v, want %v", index, got, writer.extensionValue)
		}
		if !bytes.Equal(writer.payload, source.Payload) {
			t.Fatalf("track %d payload = %v, want %v", index, writer.payload, source.Payload)
		}
	}
	if source.Header.SSRC != 11 || source.Header.Extensions != nil ||
		source.Header.CSRC != nil || source.Header.Extension ||
		!bytes.Equal(source.Payload, []byte{1, 2, 3}) {
		t.Fatal("Pion per-track header writes mutated the shared source packet")
	}
	releaseQueuedRTP(queued)
}

type packetOwnershipTestWriter struct {
	extensionID    uint8
	extensionValue []byte
	header         rtp.Header
	payload        []byte
}

func (w *packetOwnershipTestWriter) WriteRTP(header *rtp.Header, payload []byte) (int, error) {
	if err := header.SetExtension(w.extensionID, w.extensionValue); err != nil {
		return 0, err
	}
	w.header = header.Clone()
	w.payload = append(w.payload[:0], payload...)
	return len(payload), nil
}

func (*packetOwnershipTestWriter) Write(packet []byte) (int, error) {
	return len(packet), nil
}

type packetOwnershipTestTrackContext struct {
	id     string
	ssrc   webrtc.SSRC
	writer webrtc.TrackLocalWriter
}

func (c packetOwnershipTestTrackContext) ID() string                    { return c.id }
func (packetOwnershipTestTrackContext) SSRCRetransmission() webrtc.SSRC { return 0 }
func (packetOwnershipTestTrackContext) SSRCForwardErrorCorrection() webrtc.SSRC {
	return 0
}
func (c packetOwnershipTestTrackContext) SSRC() webrtc.SSRC { return c.ssrc }
func (c packetOwnershipTestTrackContext) WriteStream() webrtc.TrackLocalWriter {
	return c.writer
}
func (packetOwnershipTestTrackContext) HeaderExtensions() []webrtc.RTPHeaderExtensionParameter {
	return nil
}
func (packetOwnershipTestTrackContext) RTCPReader() interceptor.RTCPReader { return nil }
func (packetOwnershipTestTrackContext) CodecParameters() []webrtc.RTPCodecParameters {
	return []webrtc.RTPCodecParameters{{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeVP8,
			ClockRate: 90000,
		},
		PayloadType: 96,
	}}
}

func TestH264IDRDetectionSupportsSingleNALAggregationAndFUStart(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{name: "IDR single NAL", payload: []byte{0x65, 0x88}, want: true},
		{name: "non-IDR single NAL", payload: []byte{0x41, 0x80}},
		{name: "IDR STAP-A", payload: []byte{0x78, 0, 2, 0x67, 1, 0, 2, 0x65, 2}, want: true},
		{name: "IDR FU-A start", payload: []byte{0x7c, 0x85}, want: true},
		{name: "IDR FU-A continuation", payload: []byte{0x7c, 0x45}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isH264IDRStart(test.payload); got != test.want {
				t.Fatalf("isH264IDRStart(%x) = %v, want %v", test.payload, got, test.want)
			}
		})
	}
}

func TestKeyframeRecoverySkipsInterFramesButAllowsParameterSetsAndIDR(t *testing.T) {
	subscription := &sfuSubscription{h264Video: true}
	subscription.keyframeNeededAt.Store(1)
	tests := []struct {
		name         string
		payload      []byte
		layer        packetLayer
		marker       bool
		wantAllowed  bool
		wantComplete bool
	}{
		{name: "non-IDR slice", payload: []byte{0x41, 0x80}, layer: layerDelta},
		{name: "SPS", payload: []byte{0x67, 1}, layer: layerBase, wantAllowed: true},
		{name: "PPS", payload: []byte{0x68, 1}, layer: layerBase, wantAllowed: true},
		{name: "SPS FU-A continuation", payload: []byte{0x7c, 0x07}, layer: layerBase, wantAllowed: true},
		{name: "IDR single NAL", payload: []byte{0x65, 0x88}, layer: layerKey, marker: true, wantAllowed: true, wantComplete: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			allowed, complete := subscription.allowRTPDuringKeyframeRecovery(
				&rtp.Packet{Header: rtp.Header{Marker: test.marker}, Payload: test.payload},
				test.layer,
			)
			if allowed != test.wantAllowed || complete != test.wantComplete {
				t.Fatalf("recovery decision = (%v, %v), want (%v, %v)",
					allowed, complete, test.wantAllowed, test.wantComplete)
			}
		})
	}
}

func TestKeyframeRecoveryForFragmentedIDRCompletesAtMarker(t *testing.T) {
	subscription := &sfuSubscription{h264Video: true}
	if !subscription.markNeedsKeyframe() {
		t.Fatal("keyframe recovery was not started")
	}

	packets := []struct {
		name         string
		timestamp    uint32
		payload      []byte
		marker       bool
		wantAllowed  bool
		wantComplete bool
	}{
		{name: "orphan continuation", timestamp: 41, payload: []byte{0x7c, 0x45}},
		{name: "IDR start", timestamp: 42, payload: []byte{0x7c, 0x85}, wantAllowed: true},
		{name: "IDR continuation", timestamp: 42, payload: []byte{0x7c, 0x05}, wantAllowed: true},
		{name: "IDR end", timestamp: 42, payload: []byte{0x7c, 0x45}, marker: true, wantAllowed: true, wantComplete: true},
	}
	for _, test := range packets {
		t.Run(test.name, func(t *testing.T) {
			allowed, complete := subscription.allowRTPDuringKeyframeRecovery(
				&rtp.Packet{
					Header:  rtp.Header{Timestamp: test.timestamp, Marker: test.marker},
					Payload: test.payload,
				},
				layerKey,
			)
			if allowed != test.wantAllowed || complete != test.wantComplete {
				t.Fatalf("recovery decision = (%v, %v), want (%v, %v)",
					allowed, complete, test.wantAllowed, test.wantComplete)
			}
		})
	}
	if _, recovered := subscription.completeKeyframeRecovery(); !recovered {
		t.Fatal("completed IDR frame did not clear keyframe recovery")
	}
}

func TestStaleRTPIsIntentionallyShedAndMarksKeyframeRecovery(t *testing.T) {
	router := &sfuRouter{}
	subscription := &sfuSubscription{active: true, h264Video: true}
	router.forwardQueuedRTP(subscription, queuedRTP{
		packet:     &rtp.Packet{Payload: []byte{0x41, 0x80}},
		enqueuedAt: time.Now().Add(-sfuRetransmitWindow - time.Second),
	})
	if subscription.keyframeNeededAt.Load() == 0 {
		t.Fatal("stale H.264 packet did not mark the subscription as needing a keyframe")
	}
	if router.rtpQueueDropped.Load() != 1 || router.rtpIntentionalShed.Load() != 1 {
		t.Fatalf("stale RTP counters: queueDrops=%d intentionalShed=%d, want 1 each",
			router.rtpQueueDropped.Load(), router.rtpIntentionalShed.Load())
	}
	if router.rtpDropped.Load() != 0 || len(router.errorsSnapshot()) != 0 {
		t.Fatalf("intentional stale shed was recorded as an error: dropped=%d errors=%v",
			router.rtpDropped.Load(), router.errorsSnapshot())
	}
}

func TestKeyframeRecoveryDurationIsRecordedAfterRecovery(t *testing.T) {
	subscription := &sfuSubscription{h264Video: true}
	if !subscription.markNeedsKeyframe() {
		t.Fatal("first keyframe-needed transition was not recorded")
	}
	if subscription.markNeedsKeyframe() {
		t.Fatal("duplicate keyframe-needed transition replaced the recovery start")
	}
	duration, recovered := subscription.completeKeyframeRecovery()
	if !recovered || duration < 0 {
		t.Fatalf("keyframe recovery duration = %s, recovered=%v", duration, recovered)
	}
	router := &sfuRouter{}
	router.recordRTPKeyframeRecovery(duration)
	if router.rtpRecoverySamples.Load() != 1 || router.rtpRecoveryNanos.Load() != uint64(duration) ||
		router.rtpRecoveryMaxNanos.Load() != uint64(duration) {
		t.Fatalf("recovery counters samples=%d totalNs=%d maxNs=%d, duration=%d",
			router.rtpRecoverySamples.Load(), router.rtpRecoveryNanos.Load(),
			router.rtpRecoveryMaxNanos.Load(), duration)
	}
}

func TestRecoveryKeyframeRequestsAreLimitedPerTrack(t *testing.T) {
	camera, screen := &sfuPublishedTrack{}, &sfuPublishedTrack{}
	start := time.Now()
	if !camera.allowRecoveryKeyframe(start) {
		t.Fatal("first keyframe request for a track was suppressed")
	}
	if camera.allowRecoveryKeyframe(start.Add(time.Second - time.Nanosecond)) {
		t.Fatal("second request inside one second was allowed")
	}
	if !camera.allowRecoveryKeyframe(start.Add(time.Second)) {
		t.Fatal("request at the one-second boundary was suppressed")
	}
	if !screen.allowRecoveryKeyframe(start.Add(time.Millisecond)) {
		t.Fatal("another track of the same publisher was suppressed")
	}
	// A corrected system clock must not stop requests until it catches up.
	if clock := camera.recoveryKeyframeAt.Load(); clock > int64(time.Since(rtpMonotonicStart)+time.Minute) {
		t.Fatalf("the limit stores wall clock time %d, want time since start", clock)
	}
}

func TestMeasurementPassAllowsIntentionalRTPSheddingButRejectsWriteErrors(t *testing.T) {
	result := sfuProofResult{
		PublisherState:                 peerConnectionConnected,
		UnauthorizedSubscriptionDenied: true,
		CleanupVerified:                true,
		RTPQueueDrops:                  2,
		RTPIntentionalShed:             2,
		Viewers: []sfuViewerResult{{
			Latency:        &Summary{Pass: true},
			OnlyRequested:  true,
			PeerConnection: peerConnectionConnected,
			FeedbackForwarded: sfuFeedbackCounts{
				NACKReceived:      1,
				NACKRetransmitted: 1,
				NACKForwarded:     1,
				PLIForwarded:      1,
				FIRForwarded:      1,
			},
			NACKSequences:          []uint16{7},
			NACKRecoveredSequences: []uint16{7},
			RTPForwarding:          sfuRTPForwardingSnapshot{FaultDroppedSequences: []uint16{7}},
		}},
	}
	if !sfuMeasurementPass(result, 1, true) {
		t.Fatal("measurement pass rejected intentional RTP shedding")
	}
	result.RTPWriteErrors = 1
	if sfuMeasurementPass(result, 1, true) {
		t.Fatal("measurement pass accepted an RTP write error")
	}
}

func TestSFUDissolveScoringUsesSyntheticDeliveredLatencyAndConfiguredLimits(t *testing.T) {
	clock := NewFrameClock()
	recorder := NewLatencyRecorder(ModeReceive)
	start := time.Unix(1, 0)
	for frameID := uint64(1); frameID <= 100; frameID++ {
		capturedAt := start.Add(time.Duration(frameID) * 200 * time.Millisecond)
		clock.Capture(frameID, capturedAt)
		if !recorder.Record(frameID, clock, capturedAt.Add(120*time.Millisecond)) {
			t.Fatalf("record synthetic frame %d", frameID)
		}
	}
	summary := recorder.Summary()
	if summary.P99 != 120*time.Millisecond || summary.Pass {
		t.Fatalf("synthetic latency summary = p99 %s, pass %t; want 120ms and strict failure",
			summary.P99, summary.Pass)
	}

	result := sfuProofResult{
		PublisherState:                 peerConnectionConnected,
		UnauthorizedSubscriptionDenied: true,
		CleanupVerified:                true,
		LatencyPendingDeliveries:       1,
		Viewers: []sfuViewerResult{{
			Latency:        &summary,
			OnlyRequested:  true,
			PeerConnection: peerConnectionConnected,
			FeedbackForwarded: sfuFeedbackCounts{
				NACKReceived:      1,
				NACKRetransmitted: 1,
				NACKForwarded:     1,
				PLIForwarded:      1,
				FIRForwarded:      1,
			},
			NACKSequences:          []uint16{7},
			NACKRecoveredSequences: []uint16{7},
			RTPForwarding:          sfuRTPForwardingSnapshot{FaultDroppedSequences: []uint16{7}},
		}},
	}
	applySFUDissolveMetrics(&result)
	if result.DissolvedFraction > 0.01 {
		t.Fatalf("dissolved fraction = %g, want at most 1%%", result.DissolvedFraction)
	}
	if !sfuDissolveMeasurementPass(result, 1, true, 150*time.Millisecond, 0.01) {
		t.Fatal("dissolve scoring rejected synthetic p99=120ms and loss below 1%")
	}
	if sfuDissolveMeasurementPass(result, 1, true, 100*time.Millisecond, 0.01) {
		t.Fatal("dissolve scoring accepted p99 above the configured limit")
	}

	result.LatencyPendingDeliveries = 2
	applySFUDissolveMetrics(&result)
	if sfuDissolveMeasurementPass(result, 1, true, 150*time.Millisecond, 0.01) {
		t.Fatal("dissolve scoring accepted a dissolved fraction above 1%")
	}
}

func TestSFUDissolveMetricsCountQueueDropsOnce(t *testing.T) {
	result := sfuProofResult{
		LatencyPendingDeliveries: 1,
		RTPQueueDrops:            2,
		RTPIntentionalShed:       5,
		RTPQueueDropShed:         2,
		Viewers:                  []sfuViewerResult{{Latency: &Summary{Frames: 99, Unmatched: 1}}},
	}
	applySFUDissolveMetrics(&result)
	if result.DeliveredFrames != 99 ||
		result.DissolvedUnmatched != 2 ||
		result.DissolvedShedPackets != 3 ||
		result.DissolvedQueueDropPackets != 2 ||
		result.DissolvedCount != 7 {
		t.Fatalf("dissolve components delivered=%d unmatched=%d shed=%d queue=%d total=%d",
			result.DeliveredFrames, result.DissolvedUnmatched, result.DissolvedShedPackets,
			result.DissolvedQueueDropPackets, result.DissolvedCount)
	}
	if want := float64(7) / 106; result.DissolvedFraction != want {
		t.Fatalf("dissolved fraction = %.8f, want %.8f", result.DissolvedFraction, want)
	}
}

func TestSFUHostPreflightParsesCountersAndEnforcesStops(t *testing.T) {
	vmStat := "Pages free: 10.\nPageouts: 1234.\nSwapouts: 5.\n"
	if got, err := parseVMStatCounter(vmStat, "Pageouts"); err != nil || got != 1234 {
		t.Fatalf("Pageouts = %d, err=%v; want 1234", got, err)
	}
	if got, err := parseVMStatCounter(vmStat, "Swapouts"); err != nil || got != 5 {
		t.Fatalf("Swapouts = %d, err=%v; want 5", got, err)
	}
	dfOutput := "Filesystem 1024-blocks Used Available Capacity iused ifree %iused Mounted on\n/dev/disk3s1 100000 50000 50000 50% 1 2 1% /\n"
	if got, err := parseDFAvailableBytes(dfOutput); err != nil || got != 50_000*1024 {
		t.Fatalf("available disk = %d, err=%v; want %d", got, err, 50_000*1024)
	}

	// Safe fixture is the real post-clean state (24 Nov 2026 swap
	// clean: pool 2,048, used 365.88, free 1,682.12 MiB).
	safe := sfuHostSnapshot{
		PressureLevel: sfuHostNormalPressureLevel,
		SwapUsedMiB:   365.88,
		SwapFreeMiB:   1682.12,
		SwapTotalMiB:  2048,
		FreeDiskBytes: sfuHostMinFreeDiskBytes,
	}
	if failures := sfuHostPreflightFailures(safe); len(failures) != 0 {
		t.Fatalf("safe host sample failed preflight: %v", failures)
	}
	safe.PressureLevel++
	safe.SwapUsedMiB = sfuHostMaxUsedSwapMiB + 1
	safe.FreeDiskBytes--
	// Pressure has no reading on platforms without hostPressureSupported
	// (Linux/Windows), so only swap and disk fail there; on darwin all
	// three fail.
	wantUnsafeFailures := 3
	if !hostPressureSupported {
		wantUnsafeFailures = 2
	}
	if failures := sfuHostPreflightFailures(safe); len(failures) != wantUnsafeFailures {
		t.Fatalf("unsafe host sample failures = %v, want %d failures (pressure/swap/disk where supported)", failures, wantUnsafeFailures)
	}
	// The rule change (24 Nov 2026): the pre-clean state must FAIL and
	// the post-clean state must PASS. Values are the real samples from
	// the swap-clean log (logs/swap-clean-20261124-231941.log).
	oldState := sfuHostSnapshot{
		PressureLevel: sfuHostNormalPressureLevel,
		SwapUsedMiB:   1917.625,
		SwapFreeMiB:   1154.375,
		SwapTotalMiB:  3072,
		FreeDiskBytes: sfuHostMinFreeDiskBytes,
	}
	if failures := sfuHostPreflightFailures(oldState); len(failures) != 1 {
		t.Fatalf("pre-clean host sample failures = %v, want exactly the used-swap failure", failures)
	}
	newState := sfuHostSnapshot{
		PressureLevel: sfuHostNormalPressureLevel,
		SwapUsedMiB:   365.88,
		SwapFreeMiB:   1682.12,
		SwapTotalMiB:  2048,
		FreeDiskBytes: sfuHostMinFreeDiskBytes,
	}
	if failures := sfuHostPreflightFailures(newState); len(failures) != 0 {
		t.Fatalf("post-clean host sample failed preflight: %v", failures)
	}
	// Boundary: used swap exactly at the cap passes; 1 MiB over fails.
	atCap := newState
	atCap.SwapUsedMiB = sfuHostMaxUsedSwapMiB
	if failures := sfuHostPreflightFailures(atCap); len(failures) != 0 {
		t.Fatalf("host sample at the used-swap cap failed preflight: %v", failures)
	}
	atCap.SwapUsedMiB = sfuHostMaxUsedSwapMiB + 1
	if failures := sfuHostPreflightFailures(atCap); len(failures) != 1 {
		t.Fatalf("host sample 1 MiB over the used-swap cap failures = %v, want exactly the used-swap failure", failures)
	}
	// No swap pool (total 0, as after a reboot): free swap is always 0
	// and can never pass, so the preflight uses free memory instead.
	noPool := sfuHostSnapshot{
		PressureLevel: sfuHostNormalPressureLevel,
		SwapTotalMiB:  0,
		MemFreeMiB:    sfuHostMinFreeMemNoSwapMiB,
		FreeDiskBytes: sfuHostMinFreeDiskBytes,
	}
	if failures := sfuHostPreflightFailures(noPool); len(failures) != 0 {
		t.Fatalf("no-pool host sample with enough free memory failed preflight: %v", failures)
	}
	noPool.MemFreeMiB--
	if failures := sfuHostPreflightFailures(noPool); len(failures) != 1 {
		t.Fatalf("no-pool host sample low on memory failures = %v, want one memory failure", failures)
	}
	// The watchdog must NOT fail a no-pool run for low free memory:
	// the run itself consumes RAM, so free memory falls as the test
	// allocates; pressure level is the during-run signal.
	if failures := sfuHostWatchdogFailures(noPool); len(failures) != 0 {
		t.Fatalf("no-pool host sample failed the watchdog on free memory: %v", failures)
	}
	noPool.PressureLevel++
	// The pressure failure fires only where the platform reports a
	// pressure level (darwin); elsewhere the watchdog has no pressure
	// signal to fail on.
	wantWatchdogFailures := 1
	if !hostPressureSupported {
		wantWatchdogFailures = 0
	}
	if failures := sfuHostWatchdogFailures(noPool); len(failures) != wantWatchdogFailures {
		t.Fatalf("no-pool host sample under pressure failures = %v, want %d pressure failure(s)", failures, wantWatchdogFailures)
	}
}

func TestBoundedLocalExperimentAdmissionIsSeparateFromProtectedSwapGate(t *testing.T) {
	if !hostPressureSupported {
		t.Skip("bounded local admission requires native memory-pressure telemetry")
	}
	snapshot := sfuHostSnapshot{
		PressureLevel: sfuHostNormalPressureLevel,
		SwapUsedMiB:   sfuHostMaxUsedSwapMiB + 1,
		MemFreeMiB:    sfuHostLocalExperimentMinFreeMemMiB,
		FreeDiskBytes: sfuHostMinFreeDiskBytes,
	}
	if failures := sfuHostPreflightFailures(snapshot); len(failures) == 0 {
		t.Fatal("strict production preflight unexpectedly allowed swap above the protected limit")
	}
	if failures := sfuHostLocalExperimentPreflightFailures(snapshot); len(failures) != 0 {
		t.Fatalf("bounded local policy rejected normal pressure, sufficient reclaimable memory, and disk despite historical swap: %v", failures)
	}
	if failures := sfuHostLocalExperimentWatchdogFailures(snapshot); len(failures) != 0 {
		t.Fatalf("bounded local watchdog treated historical swap occupancy as active pressure: %v", failures)
	}

	snapshot.PressureLevel++
	snapshot.MemFreeMiB--
	snapshot.FreeDiskBytes--
	if failures := sfuHostLocalExperimentPreflightFailures(snapshot); len(failures) != 3 {
		t.Fatalf("bounded local policy failures = %v, want pressure, memory, and disk stops", failures)
	}
	if failures := sfuHostLocalExperimentWatchdogFailures(snapshot); len(failures) != 2 {
		t.Fatalf("bounded local watchdog failures = %v, want pressure and disk stops", failures)
	}
}

func TestBoundedLocalExperimentLimitsAreFailClosed(t *testing.T) {
	const heapLimit = 256 << 20
	if err := validateBoundedLocalExperiment("darwin", "sfu-single", 1, 2, 1, 3*time.Second, heapLimit, false); err != nil {
		t.Fatalf("valid bounded local experiment rejected: %v", err)
	}
	for _, test := range []struct {
		name        string
		goos        string
		mode        string
		publishers  int
		viewers     int
		cells       int
		duration    time.Duration
		heapBytes   uint64
		allowUnsafe bool
	}{
		{name: "non-darwin", goos: "linux", mode: "sfu-single", publishers: 1, viewers: 1, cells: 1, duration: time.Second, heapBytes: heapLimit},
		{name: "other-mode", goos: "darwin", mode: "m9h", publishers: 1, viewers: 1, cells: 1, duration: time.Second, heapBytes: heapLimit},
		{name: "too-many-viewers", goos: "darwin", mode: "sfu-single", publishers: 1, viewers: 3, cells: 1, duration: time.Second, heapBytes: heapLimit},
		{name: "long-duration", goos: "darwin", mode: "sfu-single", publishers: 1, viewers: 1, cells: 1, duration: 7 * time.Second, heapBytes: heapLimit},
		{name: "large-heap", goos: "darwin", mode: "sfu-single", publishers: 1, viewers: 1, cells: 1, duration: time.Second, heapBytes: heapLimit + 1},
		{name: "unbounded-heap", goos: "darwin", mode: "sfu-single", publishers: 1, viewers: 1, cells: 1, duration: time.Second, heapBytes: 0},
		{name: "unsafe-override", goos: "darwin", mode: "sfu-single", publishers: 1, viewers: 1, cells: 1, duration: time.Second, heapBytes: heapLimit, allowUnsafe: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateBoundedLocalExperiment(
				test.goos, test.mode, test.publishers, test.viewers, test.cells,
				test.duration, test.heapBytes, test.allowUnsafe,
			)
			if err == nil {
				t.Fatal("invalid bounded local experiment arguments were accepted")
			}
		})
	}
}

// TestReadSwapMiBCheckedZeroTotalFailsClosed: a zero swap total is a
// glitch, never healthy. The shared reader re-reads once; a twice-zero
// total returns an error (fail closed), a zero-then-live re-read
// recovers, and a healthy first read never re-reads. (25 Nov 2026.)
func TestReadSwapMiBCheckedZeroTotalFailsClosed(t *testing.T) {
	orig := swapUsageReader
	defer func() { swapUsageReader = orig }()

	// Glitched read, twice: must error, never return (0, 0) as healthy.
	calls := 0
	swapUsageReader = func() (float64, float64, error) {
		calls++
		return 0, 0, nil
	}
	if used, free, err := readSwapMiBChecked(); err == nil {
		t.Fatalf("zero-total swap read returned used=%.2f free=%.2f, err=nil; want an error (fail closed)", used, free)
	}
	if calls != 2 {
		t.Fatalf("zero-total read made %d underlying reads, want 2 (first + one re-read)", calls)
	}

	// Zero first, live on the re-read: recovers with the live values.
	calls = 0
	swapUsageReader = func() (float64, float64, error) {
		calls++
		if calls == 1 {
			return 0, 0, nil
		}
		return 128.00, 896.00, nil
	}
	if used, free, err := readSwapMiBChecked(); err != nil || used != 128.00 || free != 896.00 {
		t.Fatalf("zero-then-live read = used=%.2f free=%.2f err=%v; want 128.00/896.00, nil", used, free, err)
	}
	if calls != 2 {
		t.Fatalf("zero-then-live read made %d underlying reads, want 2", calls)
	}

	// Healthy first read: returned as-is, no re-read.
	calls = 0
	swapUsageReader = func() (float64, float64, error) {
		calls++
		return 365.88, 1682.12, nil
	}
	if used, free, err := readSwapMiBChecked(); err != nil || used != 365.88 || free != 1682.12 || calls != 1 {
		t.Fatalf("healthy read = used=%.2f free=%.2f err=%v calls=%d; want 365.88/1682.12, nil, 1", used, free, err, calls)
	}

	// An underlying read error propagates (already fail-closed).
	swapUsageReader = func() (float64, float64, error) {
		return 0, 0, errors.New("boom")
	}
	if _, _, err := readSwapMiBChecked(); err == nil {
		t.Fatalf("underlying read error returned err=nil; want the error propagated")
	}
}

func TestParseVMStatFreeMiBUsesHeaderPageSize(t *testing.T) {
	// Apple Silicon vm_stat: 16384-byte pages. A hardcoded 4096
	// under-reports free memory 4x and fails the no-pool gate.
	vmStat := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 467112.\nPages inactive: 292595.\nPages speculative: 26336.\n"
	got, err := parseVMStatFreeMiB(vmStat)
	if err != nil {
		t.Fatalf("parseVMStatFreeMiB: %v", err)
	}
	want := float64(467112+292595+26336) * 16384 / (1024 * 1024)
	if got != want {
		t.Fatalf("parseVMStatFreeMiB = %v, want %v", got, want)
	}
}

func TestDefaultSFUHeapBudgetUsesViewerEstimateWithSmallRunFloor(t *testing.T) {
	if got, want := defaultSFUHeapBudget(20, 50), uint64(1_000_000_000); got != want {
		t.Fatalf("20x50 heap budget = %d, want %d", got, want)
	}
	if got, want := defaultSFUHeapBudget(1, 1), uint64(256<<20); got != want {
		t.Fatalf("1x1 heap budget = %d, want minimum %d", got, want)
	}
	if got := defaultSFUHeapBudget(0, 1); got != 0 {
		t.Fatalf("invalid shape heap budget = %d, want 0", got)
	}
}

func TestDefaultM7HHeapBudgetTracksViewerLimit(t *testing.T) {
	if got, want := defaultM7HHeapBudget(1000), uint64(1_000_000_000); got != want {
		t.Fatalf("1,000-viewer M7-H heap budget = %d, want %d", got, want)
	}
	if got, want := defaultM7HHeapBudget(1), uint64(256<<20); got != want {
		t.Fatalf("1-viewer M7-H heap budget = %d, want minimum %d", got, want)
	}
	if got, want := defaultM7HHeapBudget(0), uint64(7_500_000_000); got != want {
		t.Fatalf("unlimited-viewer M7-H heap budget = %d, want anchor-sized fallback %d", got, want)
	}
	if got, want := m7HGoMemoryLimit(1_000_000_000), uint64(1_000_000_000); got != want {
		t.Fatalf("small M7-H Go memory limit = %d, want to track heap budget %d", got, want)
	}
	if got, want := m7HGoMemoryLimit(8_000_000_000), defaultGoMemoryLimitBytes; got != want {
		t.Fatalf("large M7-H Go memory limit = %d, want default %d", got, want)
	}
	if got, want := m7HGoMemoryLimit(0), defaultGoMemoryLimitBytes; got != want {
		t.Fatalf("disabled-guard M7-H Go memory limit = %d, want default %d", got, want)
	}
}

func TestCachedPacketsSharePayloadAndCopyMutableHeader(t *testing.T) {
	stored := &rtp.Packet{
		Header: rtp.Header{
			SSRC:           11,
			SequenceNumber: 42,
			CSRC:           []uint32{22},
		},
		Payload: []byte{1, 2, 3},
	}
	if err := stored.Header.SetExtension(1, []byte{4, 5}); err != nil {
		t.Fatalf("set stored header extension: %v", err)
	}
	track := &sfuPublishedTrack{
		packetCache: map[uint16]*rtp.Packet{42: stored},
	}

	packets, missing := track.cachedPackets([]uint16{42, 43, 42})
	if len(packets) != 1 || len(missing) != 1 || missing[0] != 43 {
		t.Fatalf("cached packets=%v, missing=%v; want one packet and missing sequence 43",
			packets, missing)
	}
	if packets[0] == stored {
		t.Fatal("cached packet header was not copied")
	}
	if &packets[0].Payload[0] != &stored.Payload[0] {
		t.Fatal("cached retransmission payload was copied")
	}
	if &packets[0].Header.CSRC[0] == &stored.Header.CSRC[0] {
		t.Fatal("cached retransmission shares mutable CSRC storage")
	}
	packets[0].Header.SSRC = 33
	packets[0].Header.CSRC[0] = 44
	if err := packets[0].Header.SetExtension(1, []byte{6, 7}); err != nil {
		t.Fatalf("set returned header extension: %v", err)
	}
	if stored.Header.SSRC != 11 || stored.Header.CSRC[0] != 22 ||
		!bytes.Equal(stored.Header.GetExtension(1), []byte{4, 5}) {
		t.Fatal("mutating a returned header changed the cached packet")
	}
	if !bytes.Equal(packets[0].Payload, []byte{1, 2, 3}) {
		t.Fatalf("cached payload changed: %v", packets[0].Payload)
	}
}

func TestBuildSFUScaleProofConfigSupportsTwentyByFiveHundred(t *testing.T) {
	config, err := buildSFUScaleProofConfig(20, 500)
	if err != nil {
		t.Fatalf("build 20-publisher/500-viewer config: %v", err)
	}
	if got, want := config.proofID, "m6h-scale-p20-vpp500-v10000-fps5"; got != want {
		t.Fatalf("proof ID = %q, want %q", got, want)
	}
	if len(config.tracks) != 20 || len(config.viewerTrackIndexes) != 10000 {
		t.Fatalf("scale config has %d publishers and %d viewers, want 20 and 10000",
			len(config.tracks), len(config.viewerTrackIndexes))
	}
	if len(config.faultInjection) != 10000 {
		t.Fatalf("scale config has %d viewer fault injectors, want 10000", len(config.faultInjection))
	}
	seenInjectors := make(map[*faultInjector]struct{}, len(config.faultInjection))
	for viewerIndex := 1; viewerIndex <= 10000; viewerIndex++ {
		viewerID := fmt.Sprintf("hami-sfu-viewer-%d", viewerIndex)
		injector := config.faultInjection[viewerID]
		if injector == nil {
			t.Fatalf("scale config has no fault injector for %s", viewerID)
		}
		if _, exists := seenInjectors[injector]; exists {
			t.Fatalf("scale config reuses a fault injector for %s", viewerID)
		}
		seenInjectors[injector] = struct{}{}
	}
	if config.videoInterval != 200*time.Millisecond {
		t.Fatalf("video interval = %s, want 200ms (5 fps)", config.videoInterval)
	}
	if config.feedbackSettleDelay != 60*time.Second {
		t.Fatalf("feedback settle delay = %s, want 60s for scale proofs", config.feedbackSettleDelay)
	}
	if config.scoringMode != sfuScoringStrict ||
		config.maxP99 != LatencyP99Max ||
		config.maxDissolved != 0.01 {
		t.Fatalf("default scoring = %q, p99 %s, dissolved %g; want strict, 150ms, 1%%",
			config.scoringMode, config.maxP99, config.maxDissolved)
	}
	viewersPerTrack := make([]int, len(config.tracks))
	for _, trackIndex := range config.viewerTrackIndexes {
		viewersPerTrack[trackIndex]++
	}
	for index, viewers := range viewersPerTrack {
		if viewers != 500 {
			t.Fatalf("track %d has %d viewers, want 500", index, viewers)
		}
	}
}

func TestBuildSFUScaleProofConfigSupportsTwentyByFourHundred(t *testing.T) {
	const (
		publishers          = 20
		viewersPerPublisher = 400
		totalViewers        = publishers * viewersPerPublisher
	)

	config, err := buildSFUScaleProofConfig(publishers, viewersPerPublisher)
	if err != nil {
		t.Fatalf("build 20-publisher/400-viewer config: %v", err)
	}
	if got, want := config.proofID, "m6h-scale-p20-vpp400-v8000-fps5"; got != want {
		t.Fatalf("proof ID = %q, want %q", got, want)
	}
	if len(config.tracks) != publishers || len(config.viewerTrackIndexes) != totalViewers {
		t.Fatalf("scale config has %d publishers and %d viewers, want %d and %d",
			len(config.tracks), len(config.viewerTrackIndexes), publishers, totalViewers)
	}
	if len(config.faultInjection) != totalViewers {
		t.Fatalf("scale config has %d viewer fault injectors, want %d",
			len(config.faultInjection), totalViewers)
	}

	seenInjectors := make(map[*faultInjector]struct{}, totalViewers)
	for viewerIndex := 1; viewerIndex <= totalViewers; viewerIndex++ {
		viewerID := fmt.Sprintf("hami-sfu-viewer-%d", viewerIndex)
		injector := config.faultInjection[viewerID]
		if injector == nil {
			t.Fatalf("scale config has no fault injector for %s", viewerID)
		}
		if _, exists := seenInjectors[injector]; exists {
			t.Fatalf("scale config reuses a fault injector for %s", viewerID)
		}
		seenInjectors[injector] = struct{}{}
	}
	if config.videoInterval != 200*time.Millisecond {
		t.Fatalf("video interval = %s, want 200ms (5 fps)", config.videoInterval)
	}
	if config.feedbackSettleDelay != 60*time.Second {
		t.Fatalf("feedback settle delay = %s, want 60s for scale proofs", config.feedbackSettleDelay)
	}
	if !config.measureLatency || !config.exerciseRTCP ||
		config.scoringMode != sfuScoringStrict ||
		config.maxP99 != LatencyP99Max ||
		config.maxDissolved != 0.01 {
		t.Fatalf("proof gates = latency %t, RTCP %t, scoring %q, p99 %s, dissolved %g",
			config.measureLatency, config.exerciseRTCP, config.scoringMode,
			config.maxP99, config.maxDissolved)
	}

	viewersPerTrack := make([]int, len(config.tracks))
	for _, trackIndex := range config.viewerTrackIndexes {
		viewersPerTrack[trackIndex]++
	}
	for trackIndex, viewers := range viewersPerTrack {
		if viewers != viewersPerPublisher {
			t.Fatalf("track %d has %d viewers, want %d", trackIndex, viewers, viewersPerPublisher)
		}
	}
}

func TestBuildSFUScaleProofConfigEnforcesTotalViewerLimit(t *testing.T) {
	if _, err := buildSFUScaleProofConfig(21, 500); err == nil {
		t.Fatal("scale config accepted more than 10000 total viewers")
	}
}

func TestValidateModeGatesInternalModes(t *testing.T) {
	for _, mode := range []string{"pair", "sfu", "sfu-single", "sfu-cascade", "turn-server", "mint-token"} {
		if err := validateMode(mode, false); err != nil {
			t.Errorf("public mode %q rejected: %v", mode, err)
		}
	}

	for _, mode := range []string{"m1h", "m2h", "m3h", "m4h", "m5h", "m6h", "m7h", "m9h", "audio-rung1", "m7h-sfu"} {
		err := validateMode(mode, false)
		if err == nil || !strings.Contains(err.Error(), "(want "+publicModeList+")") {
			t.Errorf("internal mode %q should be hidden without -dev; error = %v", mode, err)
		}
		if err := validateMode(mode, true); err != nil {
			t.Errorf("internal mode %q rejected with -dev: %v", mode, err)
		}
	}

	if err := validateMode("bogus", true); err == nil || !strings.Contains(err.Error(), publicModeList) {
		t.Errorf("unknown mode should list only public modes; error = %v", err)
	}
}

func TestBuildM9HProofConfigModelsSelectiveNineteenThousandParticipantEvent(t *testing.T) {
	config := buildM9HProofConfig()
	if config.proofID != "m9h-event-p9000-v10000-selective-fps5" {
		t.Fatalf("proof ID = %q", config.proofID)
	}
	if len(config.tracks) != m9HPublisherCount || len(config.viewerTrackIndexes) != m9HViewerCount {
		t.Fatalf("M9-H config has %d publishers and %d viewers, want %d and %d",
			len(config.tracks), len(config.viewerTrackIndexes), m9HPublisherCount, m9HViewerCount)
	}
	if config.videoInterval != 200*time.Millisecond || !config.measureLatency || !config.exerciseRTCP {
		t.Fatalf("M9-H proof settings = interval %s, latency %t, RTCP %t; want 200ms/true/true",
			config.videoInterval, config.measureLatency, config.exerciseRTCP)
	}

	viewersPerTrack := make([]int, len(config.tracks))
	for viewer, trackIndex := range config.viewerTrackIndexes {
		if trackIndex < 0 || trackIndex >= len(config.tracks) {
			t.Fatalf("viewer %d references invalid track %d", viewer, trackIndex)
		}
		viewersPerTrack[trackIndex]++
	}
	for trackIndex, viewers := range viewersPerTrack {
		want := 1
		if trackIndex < m9HViewerCount-m9HPublisherCount {
			want = 2
		}
		if viewers != want {
			t.Fatalf("track %d has %d viewers, want %d", trackIndex, viewers, want)
		}
	}
}

func BenchmarkCachedPackets(b *testing.B) {
	track := &sfuPublishedTrack{
		packetCache: map[uint16]*rtp.Packet{
			42: {
				Header:  rtp.Header{SequenceNumber: 42},
				Payload: make([]byte, 1200),
			},
		},
	}
	sequences := []uint16{42}
	b.ReportAllocs()
	b.SetBytes(int64(len(track.packetCache[42].Payload)))
	for i := 0; i < b.N; i++ {
		packets, missing := track.cachedPackets(sequences)
		if len(packets) != 1 || len(missing) != 0 {
			b.Fatal("cached packet lookup returned an unexpected result")
		}
	}
}

func TestProofFailureIsWrittenAsJSON(t *testing.T) {
	const wantError = "feedback wait timed out"
	var output bytes.Buffer
	if err := writeProofError(&output, errors.New(wantError)); err != nil {
		t.Fatalf("encode proof error: %v", err)
	}

	var got proofErrorResult
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatalf("decode proof error JSON: %v", err)
	}
	if got.Error != wantError {
		t.Fatalf("proof error = %q, want %q", got.Error, wantError)
	}
}

func TestHeapBudgetMonitorCancelsProofWhenLimitIsReached(t *testing.T) {
	ctx, cancelContext := context.WithCancel(context.Background())
	defer cancelContext()

	cancelStarted := make(chan struct{})
	releaseCancel := make(chan struct{})
	var releaseOnce sync.Once
	allowCancel := func() {
		releaseOnce.Do(func() { close(releaseCancel) })
	}
	cancel := func() {
		close(cancelStarted)
		<-releaseCancel
		cancelContext()
	}
	done := startHeapBudgetMonitor(ctx, 1, cancel)
	defer allowCancel()
	select {
	case <-cancelStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("heap budget monitor did not begin canceling the proof")
	}
	select {
	case err := <-done:
		t.Fatalf("heap budget monitor reported %v before cancellation completed", err)
	default:
	}
	allowCancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "Go heap budget exceeded") {
			t.Fatalf("heap budget result = %v, want explicit budget error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("heap budget monitor did not abort at the exceeded limit")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("proof context error = %v, want context cancellation", ctx.Err())
	}
}

func TestHeapBudgetCanBeDisabled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := startHeapBudgetMonitor(ctx, 0, cancel)
	if err, ok := <-done; ok || err != nil {
		t.Fatalf("disabled monitor result = %v, open=%t; want closed without error", err, ok)
	}
	if ctx.Err() != nil {
		t.Fatalf("disabled monitor canceled proof context: %v", ctx.Err())
	}
}

func TestM7HHeapProfileOffsetsFitRunDuration(t *testing.T) {
	tests := []struct {
		name     string
		duration time.Duration
		want     []time.Duration
	}{
		{
			name:     "short run omits scheduled captures",
			duration: 89 * time.Second,
			want:     nil,
		},
		{
			name:     "one capture with time to complete",
			duration: 90 * time.Second,
			want:     []time.Duration{60 * time.Second},
		},
		{
			name:     "all captures with time to complete",
			duration: 150 * time.Second,
			want:     []time.Duration{60 * time.Second, 90 * time.Second, 120 * time.Second},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := m7hHeapProfileOffsetsForDuration(tt.duration); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("profile offsets for %s = %v, want %v", tt.duration, got, tt.want)
			}
		})
	}
}

func TestWaitForSFUFeedbackReturnsPartialCountsOnContextTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	counts, err := waitForSFUFeedback(
		ctx,
		make(chan sfuFeedbackEvent),
		[]sfuMediaSource{{key: sfuTrackKey{TrackID: "track-1"}}},
		nil,
		map[string]uint64{"track-1": 1},
	)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for translated") {
		t.Fatalf("wait error = %v, want context timeout", err)
	}
	if got := counts["track-1"]; got != (sfuFeedbackCounts{}) {
		t.Fatalf("partial feedback counts = %+v, want the observed zero counts", got)
	}
}

func TestFeedbackPacingErrorDistinguishesDeadlineFromCancellation(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantText string
	}{
		{
			name:     "deadline",
			err:      context.DeadlineExceeded,
			wantText: "feedback deadline exceeded while pacing viewer viewer-1",
		},
		{
			name:     "parent cancellation",
			err:      context.Canceled,
			wantText: "feedback pacing interrupted for viewer viewer-1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := feedbackPacingError("viewer-1", tt.err)
			if !errors.Is(got, tt.err) {
				t.Fatalf("feedback pacing error = %v, want to wrap %v", got, tt.err)
			}
			if !strings.Contains(got.Error(), tt.wantText) {
				t.Fatalf("feedback pacing error = %q, want text %q", got, tt.wantText)
			}
		})
	}
}

func TestIncompleteM7HViewerIDsSelectsOneUnmetTrack(t *testing.T) {
	viewers := []viewerEndpoint{
		{id: "viewer-1", key: sfuTrackKey{TrackID: "track-1"}},
		{id: "viewer-1-duplicate", key: sfuTrackKey{TrackID: "track-1"}},
		{id: "viewer-2", key: sfuTrackKey{TrackID: "track-2"}},
		{id: "viewer-3", key: sfuTrackKey{TrackID: "track-3"}},
		{id: "viewer-4", key: sfuTrackKey{TrackID: "track-4"}},
		{id: "viewer-5", key: sfuTrackKey{TrackID: "track-5"}},
		{id: "viewer-6", key: sfuTrackKey{TrackID: "track-6"}},
		{id: "viewer-complete", key: sfuTrackKey{TrackID: "track-complete"}},
	}
	expected := map[string]uint64{
		"track-1": 1, "track-2": 1, "track-3": 1, "track-4": 1,
		"track-5": 1, "track-6": 1, "track-complete": 1,
	}
	counts := map[string]sfuFeedbackCounts{
		"track-complete": {NACKForwarded: 1, PLIForwarded: 1, FIRForwarded: 1},
	}

	got := incompleteM7HViewerIDs(viewers, counts, expected)
	want := []string{"viewer-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incomplete viewers = %v, want %v", got, want)
	}
}

func TestM7HStatsHandlerStopsAfterRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(
		http.MethodPost,
		"/stats",
		strings.NewReader(`{"viewer_ids":["viewer-1"],"include_ice_candidate_pairs":true}`),
	).WithContext(ctx)
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()

	router := &sfuRouter{}
	router.mu.Lock()
	server := &m7hRemoteSFUServer{
		router: router,
		viewers: map[string]viewerEndpoint{
			"viewer-1": {id: "viewer-1", key: sfuTrackKey{TrackID: "track-1"}},
		},
	}
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		close(started)
		server.handleStats("test-token")(response, request)
		close(done)
	}()
	<-started
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		router.mu.Unlock()
		<-done
		t.Fatal("canceled stats request waited for a router feedback snapshot")
	}
	router.mu.Unlock()
	if response.Body.Len() != 0 {
		t.Fatalf("canceled stats response body = %q, want no response", response.Body.String())
	}
}

func TestM7HStatsHandlerExposesRouterDeliveryByteCounters(t *testing.T) {
	router := &sfuRouter{}
	router.rtpIngressPackets.Store(12)
	router.rtpIngressPayloadBytes.Store(1200)
	router.rtpForwarded.Store(36)
	router.rtpForwardPayloadBytes.Store(3600)
	router.rtpQueueDropped.Store(2)
	request := httptest.NewRequest(http.MethodPost, "/stats", strings.NewReader(`{"viewer_ids":[]}`))
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()
	server := &m7hRemoteSFUServer{router: router}

	server.handleStats("test-token")(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("stats status = %d, body=%s", response.Code, response.Body.String())
	}
	var stats m7hRemoteSFUStats
	if err := json.Unmarshal(response.Body.Bytes(), &stats); err != nil {
		t.Fatalf("decode stats response: %v", err)
	}
	if !stats.RTPByteCountersAvailable ||
		stats.RTPIngressPackets != 12 || stats.RTPIngressPayloadBytes != 1200 ||
		stats.RTPForwardedPackets != 36 || stats.RTPForwardedPayloadBytes != 3600 ||
		stats.RTPQueueDrops != 2 {
		t.Fatalf("router delivery counters = %+v", stats)
	}

	zeroResponse := httptest.NewRecorder()
	zeroRequest := httptest.NewRequest(http.MethodPost, "/stats", strings.NewReader(`{"viewer_ids":[]}`))
	zeroRequest.Header.Set("Authorization", "Bearer test-token")
	zeroServer := &m7hRemoteSFUServer{router: &sfuRouter{}}
	zeroServer.handleStats("test-token")(zeroResponse, zeroRequest)
	if zeroResponse.Code != http.StatusOK {
		t.Fatalf("zero-counter stats status = %d, body=%s", zeroResponse.Code, zeroResponse.Body.String())
	}
	var zeroFields map[string]json.RawMessage
	if err := json.Unmarshal(zeroResponse.Body.Bytes(), &zeroFields); err != nil {
		t.Fatalf("decode zero-counter stats response: %v", err)
	}
	for _, field := range []string{
		"rtp_ingress_packets", "rtp_ingress_payload_bytes",
		"rtp_forwarded_packets", "rtp_forwarded_payload_bytes", "rtp_queue_depth",
	} {
		if value, ok := zeroFields[field]; !ok || string(value) != "0" {
			t.Errorf("available zero counter %q = %s (present=%t), want 0", field, value, ok)
		}
	}
}

func TestNACKWorkerStopsAfterSubscriptionCloses(t *testing.T) {
	subscription := &sfuSubscription{
		active:    true,
		nackQueue: make(chan queuedNACK, 2),
	}
	subscription.nackQueue <- queuedNACK{feedback: &rtcp.TransportLayerNack{}}
	subscription.nackQueue <- queuedNACK{feedback: &rtcp.TransportLayerNack{}}
	subscription.stop()

	router := &sfuRouter{}
	router.nackWorker(subscription)
	if got := len(subscription.nackQueue); got != 0 {
		t.Fatalf("queued NACKs remaining after stop = %d, want 0", got)
	}
}

func TestSubscriptionNACKDepthAndShutdownAccounting(t *testing.T) {
	router := &sfuRouter{}
	subscription := &sfuSubscription{
		active:      true,
		router:      router,
		egressShard: &sfuEgressShard{},
		nackQueue:   make(chan queuedNACK, 2),
	}
	subscription.enqueueNACK(&rtcp.TransportLayerNack{SenderSSRC: 1})
	subscription.enqueueNACK(&rtcp.TransportLayerNack{SenderSSRC: 2})
	if got := subscription.feedbackSnapshot().NACKQueueDepth; got != 2 {
		t.Fatalf("per-subscription NACK depth = %d, want 2", got)
	}
	if got := router.nackPending.Load(); got != 2 {
		t.Fatalf("global queued NACK budget = %d, want 2", got)
	}

	subscription.stop()
	if got := subscription.feedbackSnapshot().NACKQueueDepth; got != 0 {
		t.Fatalf("NACK depth after shutdown = %d, want 0", got)
	}
	if got := router.nackPending.Load(); got != 0 {
		t.Fatalf("global queued NACK budget after shutdown = %d, want 0", got)
	}
}

func TestNACKWorkerServicesRecoveryDuringContinuousRTP(t *testing.T) {
	router := &sfuRouter{}
	subscription := &sfuSubscription{
		active:    true,
		router:    router,
		rtpQueue:  make(chan queuedRTP, 1),
		nackQueue: make(chan queuedNACK, 1),
	}
	subscription.rtpQueue <- queuedRTP{
		packet:     &rtp.Packet{Header: rtp.Header{SequenceNumber: 1}, Payload: []byte{1}},
		enqueuedAt: time.Now(),
		layer:      layerBase,
	}
	firstWrite := make(chan struct{}, 1)
	continueWrite := make(chan struct{}, 1)
	releaseWrite := make(chan struct{})
	subscription.writeRTPOverride = func(*rtp.Packet) error {
		firstWrite <- struct{}{}
		select {
		case <-continueWrite:
			return nil
		case <-releaseWrite:
			return nil
		}
	}

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		router.nackWorker(subscription)
	}()
	select {
	case <-firstWrite:
	case <-time.After(time.Second):
		t.Fatal("RTP worker did not start")
	}
	if !router.acquireNACKBudget() {
		t.Fatal("could not reserve NACK budget")
	}
	subscription.nackQueue <- queuedNACK{
		feedback:   &rtcp.TransportLayerNack{},
		enqueuedAt: time.Now().Add(-time.Hour),
	}
	subscription.rtpQueue <- queuedRTP{
		packet:     &rtp.Packet{Header: rtp.Header{SequenceNumber: 2}, Payload: []byte{1}},
		enqueuedAt: time.Now(),
		layer:      layerBase,
	}

	stopProducer := make(chan struct{})
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		sequence := uint16(3)
		for {
			select {
			case <-stopProducer:
				return
			case <-firstWrite:
			}
			select {
			case <-stopProducer:
				return
			case subscription.rtpQueue <- queuedRTP{
				packet:     &rtp.Packet{Header: rtp.Header{SequenceNumber: sequence}, Payload: []byte{1}},
				enqueuedAt: time.Now(),
				layer:      layerBase,
			}:
				sequence++
			}
			select {
			case <-stopProducer:
				return
			case continueWrite <- struct{}{}:
			}
		}
	}()
	continueWrite <- struct{}{}

	deadline := time.Now().Add(time.Second)
	for subscription.feedbackSnapshot().NACKDroppedStale == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := subscription.feedbackSnapshot().NACKDroppedStale; got != 1 {
		close(stopProducer)
		close(releaseWrite)
		<-producerDone
		subscription.stop()
		<-workerDone
		t.Fatalf("stale recovery NACKs serviced = %d, want 1 under continuous RTP", got)
	}
	close(stopProducer)
	close(releaseWrite)
	<-producerDone
	subscription.stop()
	<-workerDone
	if got := router.nackPending.Load(); got != 0 {
		t.Fatalf("NACK budget after worker shutdown = %d, want 0", got)
	}
}

func TestBlockedViewerWriterDoesNotBlockOtherShardViewers(t *testing.T) {
	router := &sfuRouter{}
	blockedStarted := make(chan struct{})
	releaseBlocked := make(chan struct{})
	healthyWritten := make(chan struct{}, 1)
	newSubscription := func(viewerID string, writer func(*rtp.Packet) error) *sfuSubscription {
		return &sfuSubscription{
			viewerID:         viewerID,
			router:           router,
			active:           true,
			rtpQueue:         make(chan queuedRTP, 4),
			nackQueue:        make(chan queuedNACK, 2),
			retransmittedAt:  make(map[uint16]time.Time),
			writeRTPOverride: writer,
		}
	}
	blocked := newSubscription("blocked", func(*rtp.Packet) error {
		close(blockedStarted)
		<-releaseBlocked
		return nil
	})
	healthy := newSubscription("healthy", func(*rtp.Packet) error {
		healthyWritten <- struct{}{}
		return nil
	})
	shard := &sfuEgressShard{
		subscriptions: map[string]*sfuSubscription{
			blocked.viewerID: blocked,
			healthy.viewerID: healthy,
		},
		queue:  make(chan sfuEgressJob, 4),
		router: router,
		closed: make(chan struct{}),
	}
	go shard.run()
	blockedDone := make(chan struct{})
	healthyDone := make(chan struct{})
	go func() {
		defer close(blockedDone)
		router.nackWorker(blocked)
	}()
	go func() {
		defer close(healthyDone)
		router.nackWorker(healthy)
	}()
	shard.enqueue(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 1},
		Payload: []byte{0x41},
	}, layerBase, time.Now())
	select {
	case <-blockedStarted:
	case <-time.After(time.Second):
		t.Fatal("blocked viewer writer did not start")
	}
	select {
	case <-healthyWritten:
	case <-time.After(time.Second):
		close(releaseBlocked)
		blocked.stop()
		healthy.stop()
		shard.stop()
		<-blockedDone
		<-healthyDone
		t.Fatal("blocked viewer prevented healthy shard viewer write")
	}
	close(releaseBlocked)
	blocked.stop()
	healthy.stop()
	shard.stop()
	<-blockedDone
	<-healthyDone
}

func TestAdaptiveSubscriptionSwitchesLayersWithContinuousRTP(t *testing.T) {
	now := time.Now()
	middle := &sfuPublishedTrack{key: sfuTrackKey{PublisherID: "publisher", TrackID: "camera", Layer: "middle"}}
	top := &sfuPublishedTrack{key: sfuTrackKey{PublisherID: "publisher", TrackID: "camera", Layer: "top"}}
	var written []rtp.Packet
	subscription := &sfuSubscription{
		key:              middle.key,
		source:           middle,
		candidateSources: []*sfuPublishedTrack{middle},
		active:           true,
		h264Video:        true,
		rtpQueue:         make(chan queuedRTP, 4),
		nackQueue:        make(chan queuedNACK, 1),
		writeRTPOverride: func(packet *rtp.Packet) error {
			written = append(written, *packet)
			return nil
		},
	}
	if !subscription.addAdaptiveSource(top) {
		t.Fatal("late top-layer registration was not added to the subscription")
	}
	subscription.adaptiveSourceMode.Store(true)
	subscription.activeSource.Store(middle)
	subscription.adaptation = newAdaptiveRenditionController("middle")
	subscription.adaptation.forceTarget("top", now)
	router := &sfuRouter{}

	enqueueAndForward := func(source *sfuPublishedTrack, packet *rtp.Packet, layer packetLayer) {
		t.Helper()
		if _, err := subscription.enqueueRTPFromSource(source, packet, layer, now); err != nil {
			t.Fatalf("enqueue %s packet %d: %v", source.key.Layer, packet.SequenceNumber, err)
		}
		select {
		case queued := <-subscription.rtpQueue:
			router.forwardQueuedRTP(subscription, queued)
			releaseQueuedRTP(queued)
		default:
			t.Fatalf("%s packet %d was not queued", source.key.Layer, packet.SequenceNumber)
		}
	}
	enqueueAndForward(middle, &rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 100, Timestamp: 90000, Marker: true},
		Payload: []byte{0x41},
	}, layerDelta)
	enqueueAndForward(top, &rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 500, Timestamp: 450000},
		Payload: []byte{0x65},
	}, layerKey)
	enqueueAndForward(top, &rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 501, Timestamp: 450000, Marker: true},
		Payload: []byte{0x41},
	}, layerDelta)

	if len(written) != 3 {
		t.Fatalf("written packets = %d, want 3", len(written))
	}
	wantSequences := []uint16{100, 101, 102}
	for index, want := range wantSequences {
		if written[index].SequenceNumber != want {
			t.Errorf("written packet %d sequence = %d, want %d", index, written[index].SequenceNumber, want)
		}
	}
	if written[1].Timestamp != written[0].Timestamp+sourceFrameDurationTicks(top) ||
		written[2].Timestamp != written[1].Timestamp {
		t.Fatalf("timestamps after switch = [%d %d %d], want continuous frame timing",
			written[0].Timestamp, written[1].Timestamp, written[2].Timestamp)
	}
	if got := subscription.currentSource(); got != top {
		t.Fatalf("active RID = %v, want top", got)
	}
	if got := subscription.ridSwitches.Load(); got != 1 {
		t.Fatalf("RID switches = %d, want 1", got)
	}
}

func TestNACKSelectionDeduplicatesCapsAndPrioritizesRecentSequence(t *testing.T) {
	now := time.Now()
	sequences := make([]uint16, maxSequencesPerNACK+2)
	for index := range sequences {
		sequences[index] = uint16(100 + index)
	}
	pairs := rtcp.NackPairsFromSequenceNumbers(sequences)
	lastSequence := uint16(100 + len(sequences))
	pairs = append(pairs, rtcp.NackPair{PacketID: sequences[len(sequences)-1]})
	retransmittedAt := map[uint16]time.Time{
		lastSequence - 2: now.Add(-100 * time.Millisecond),
		lastSequence - 3: now.Add(-time.Second),
	}

	fresh, duplicates, capped := selectNACKSequences(pairs, lastSequence, retransmittedAt, sfuRetransmitWindow, now)
	if len(fresh) != maxSequencesPerNACK {
		t.Fatalf("selected %d sequences, want %d", len(fresh), maxSequencesPerNACK)
	}
	if duplicates != 2 || capped != 1 {
		t.Fatalf("selection counters duplicates=%d capped=%d, want 2 and 1", duplicates, capped)
	}
	if fresh[0] != lastSequence-1 || fresh[1] != lastSequence-3 {
		t.Fatalf("fresh sequences start %v, want newest then expired-history sequence", fresh[:2])
	}
	if _, exists := retransmittedAt[lastSequence-3]; exists {
		t.Fatal("expired retransmission history was not pruned")
	}
}

func TestUpstreamNACKFailedWriteCanBeRetried(t *testing.T) {
	origWindow := sfuRetransmitWindow
	defer func() { sfuRetransmitWindow = origWindow }()
	sfuRetransmitWindow = 500 * time.Millisecond

	track := &sfuPublishedTrack{}
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	writeErr := errors.New("publisher RTCP write failed")
	if _, err := track.forwardNACKs(1, 2, nil, []uint16{100}, clock, func([]rtcp.Packet) error {
		return writeErr
	}); !errors.Is(err, writeErr) {
		t.Fatalf("failed write error = %v, want %v", err, writeErr)
	}

	var forwarded []uint16
	didForward, err := track.forwardNACKs(1, 2, nil, []uint16{100}, clock, func(packets []rtcp.Packet) error {
		for _, packet := range packets {
			nack, ok := packet.(*rtcp.TransportLayerNack)
			if !ok {
				t.Fatalf("forwarded packet type = %T, want TransportLayerNack", packet)
			}
			forwarded = append(forwarded, nackPairSequences(nack.Nacks)...)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry after failed write: %v", err)
	}
	if !didForward || len(forwarded) != 1 || forwarded[0] != 100 {
		t.Fatalf("retry forwarded=%v didForward=%t, want [100] and true", forwarded, didForward)
	}

	didForward, err = track.forwardNACKs(1, 2, nil, []uint16{100}, clock, func([]rtcp.Packet) error {
		t.Fatal("duplicate sequence was written during the deduplication window")
		return nil
	})
	if err != nil || didForward {
		t.Fatalf("duplicate within window: forwarded=%t err=%v, want false and nil", didForward, err)
	}

	now = now.Add(sfuRetransmitWindow + time.Millisecond)
	didForward, err = track.forwardNACKs(1, 2, nil, []uint16{100}, clock, func([]rtcp.Packet) error {
		return nil
	})
	if err != nil || !didForward {
		t.Fatalf("forward after window: forwarded=%t err=%v, want true and nil", didForward, err)
	}
}

func TestUpstreamNACKClaimsDeduplicateConcurrentViewers(t *testing.T) {
	track := &sfuPublishedTrack{}
	now := time.Now()
	const viewers = 32
	start := make(chan struct{})
	type claimResult struct {
		sequences []uint16
		token     uint64
	}
	results := make(chan claimResult, viewers)
	var wait sync.WaitGroup
	for range viewers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			claimed, token := track.claimUpstreamForwardable([]uint16{222}, now)
			results <- claimResult{sequences: claimed, token: token}
		}()
	}
	close(start)
	wait.Wait()
	close(results)

	winners := 0
	var winningToken uint64
	for result := range results {
		if len(result.sequences) == 1 && result.sequences[0] == 222 {
			winners++
			winningToken = result.token
		}
	}
	track.releaseUpstreamNACKClaims([]uint16{222}, winningToken)
	if winners != 1 {
		t.Fatalf("concurrent claim winners = %d, want 1", winners)
	}
}

// LADDER FIX 3: the 20 global phase offsets (0..19) must put each
// publisher's first IDR on a different send index mod 30, so no two
// publishers' IDRs align. IDR file positions for the ladder video are
// 0, 30, ..., 270 in a 300-frame file.
func TestIDRPhaseStaggerSpreadsFirstIDR(t *testing.T) {
	const frameCount = 300
	idrPositions := map[int]bool{0: true, 30: true, 60: true, 90: true, 120: true, 150: true, 180: true, 210: true, 240: true, 270: true}
	seen := make(map[int]int)
	for global := 0; global < 20; global++ {
		firstIDR := -1
		for k := 0; k < 30; k++ {
			if idrPositions[int(frameIndexForSend(uint64(k), uint64(global), frameCount))] {
				firstIDR = k
				break
			}
		}
		if firstIDR < 0 {
			t.Fatalf("publisher %d: no IDR in first 30 send indexes", global)
		}
		if prev, dup := seen[firstIDR]; dup {
			t.Fatalf("publishers %d and %d share first-IDR send index %d", prev, global, firstIDR)
		}
		seen[firstIDR] = global
	}
	// Sanity: the rotation preserves the frame multiset — 302 sends cover
	// every file frame at least once.
	covered := make(map[uint64]bool)
	for k := 0; k < 302; k++ {
		covered[frameIndexForSend(uint64(k), 7, frameCount)] = true
	}
	if len(covered) != frameCount {
		t.Fatalf("phase offset 7 covers %d of %d frames in 302 sends", len(covered), frameCount)
	}
}

// TestResetFeedbackReceivedClearsPLIFIRDedup pins LADDER FIX 4: the
// publisher-side feedback retry resets the router's per-viewer received
// flags so a re-sent PLI/FIR is forwarded upstream instead of dropped as
// a duplicate by forwardFeedback. NACK receipt is not deduped by
// hasReceivedFeedback, so its counter stays intact for the diagnosis.
func TestResetFeedbackReceivedClearsPLIFIRDedup(t *testing.T) {
	subscription := &sfuSubscription{viewerID: "viewer-test"}
	subscription.recordPLIReceived()
	subscription.recordFIRReceived()
	subscription.recordNACKReceived()
	if !subscription.hasReceivedFeedback("pli") || !subscription.hasReceivedFeedback("fir") || !subscription.hasReceivedFeedback("nack") {
		t.Fatal("setup: subscription must report all three feedback kinds received")
	}
	subscription.resetFeedbackReceived()
	if subscription.hasReceivedFeedback("pli") {
		t.Fatal("PLI flag must clear after reset (re-send must forward)")
	}
	if subscription.hasReceivedFeedback("fir") {
		t.Fatal("FIR flag must clear after reset (re-send must forward)")
	}
	if !subscription.hasReceivedFeedback("nack") {
		t.Fatal("NACK receipt counter must survive the reset (diagnosis)")
	}
}

func TestNACKExpectedSequenceFilterPreservesOnlyProofRequests(t *testing.T) {
	expected := map[uint16]struct{}{
		0:  {},
		20: {},
	}
	pairs := rtcp.NackPairsFromSequenceNumbers([]uint16{65535, 0, 20, 100})
	if !nackContainsExpectedSequence(pairs, expected) {
		t.Fatal("NACK pair list did not retain expected wrapped and direct sequences")
	}
	if nackContainsExpectedSequence(pairs, map[uint16]struct{}{101: {}}) {
		t.Fatal("NACK pair list matched an unrequested sequence")
	}
	if nackContainsExpectedSequence(pairs, nil) {
		t.Fatal("NACK pair list matched an empty expectation set")
	}
}

func TestNACKRTCPPacketsSplitAtReportLimitWithoutLosingSequences(t *testing.T) {
	sequences := make([]uint16, maxSequencesPerNACK)
	for index := range sequences {
		sequences[index] = uint16(index * 17)
	}

	packets := makeNACKRTCPPackets(1, 2, sequences)
	if len(packets) != 3 {
		t.Fatalf("got %d NACK packets, want 3", len(packets))
	}

	var forwarded []uint16
	compoundSize := 0
	for index, packet := range packets {
		nack, ok := packet.(*rtcp.TransportLayerNack)
		if !ok {
			t.Fatalf("packet %d has type %T, want *rtcp.TransportLayerNack", index, packet)
		}
		if len(nack.Nacks) > maxNACKPairsPerRTCPPacket {
			t.Fatalf("packet %d has %d NACK pairs, limit is %d",
				index, len(nack.Nacks), maxNACKPairsPerRTCPPacket)
		}
		for _, pair := range nack.Nacks {
			forwarded = append(forwarded, pair.PacketList()...)
		}
		raw, err := rtcp.Marshal([]rtcp.Packet{packet})
		if err != nil {
			t.Fatalf("marshal NACK packet %d: %v", index, err)
		}
		if len(raw) >= 1500 {
			t.Fatalf("NACK packet %d is %d bytes, exceeds Pion's 1500-byte read buffer",
				index, len(raw))
		}
		compoundSize += len(raw)
	}
	if len(forwarded) != len(sequences) {
		t.Fatalf("forwarded %d sequences, want %d", len(forwarded), len(sequences))
	}
	for index, sequence := range sequences {
		if forwarded[index] != sequence {
			t.Fatalf("forwarded sequence %d = %d, want %d", index, forwarded[index], sequence)
		}
	}
	if compoundSize <= 1500 {
		t.Fatalf("combined RTCP size = %d bytes, want more than Pion's 1500-byte receive buffer", compoundSize)
	}
}

func TestPrometheusMetricsExposeForwardingAndResourceSignals(t *testing.T) {
	subscription := &sfuSubscription{
		nackQueue: make(chan queuedNACK, nackQueueSize),
		feedback: sfuFeedbackCounts{
			NACKReceived:         3,
			NACKDroppedQueueFull: 1,
		},
	}
	subscription.nackQueue <- queuedNACK{feedback: &rtcp.TransportLayerNack{}}
	key := sfuTrackKey{PublisherID: "publisher", TrackID: "track"}
	source := &sfuPublishedTrack{packetCache: make(map[uint16]*rtp.Packet)}
	source.rememberPacket(&rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 42},
		Payload: []byte{1, 2, 3},
	}, layerBase)
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{key: source},
		viewers: map[string]*sfuViewer{
			"viewer": {subscriptions: map[sfuTrackKey]*sfuSubscription{key: subscription}},
		},
	}
	router.rtpForwarded.Store(12)
	router.rtpQueueDropped.Store(4)
	router.rtpIntentionalShed.Store(6)
	router.rtpDropped.Store(2)
	router.rtpRecoverySamples.Store(2)
	router.rtpRecoveryNanos.Store(uint64(500 * time.Millisecond))
	router.rtpRecoveryMaxNanos.Store(uint64(300 * time.Millisecond))
	router.rtpForwardNanos.Store(uint64(25 * time.Millisecond))
	router.rtpForwardSamples.Store(12)

	cpuBefore, err := m7hProcessCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU before metrics: %v", err)
	}
	var output strings.Builder
	if err := router.writePrometheusMetrics(&output); err != nil {
		t.Fatalf("write Prometheus metrics: %v", err)
	}
	cpuAfter, err := m7hProcessCPUSeconds()
	if err != nil {
		t.Fatalf("read process CPU after metrics: %v", err)
	}
	var reportedCPU float64
	foundCPU := false
	for _, line := range strings.Split(output.String(), "\n") {
		if strings.HasPrefix(line, "hami_process_cpu_seconds_total ") {
			if _, err := fmt.Sscanf(line, "hami_process_cpu_seconds_total %f", &reportedCPU); err != nil {
				t.Fatalf("parse process CPU metric %q: %v", line, err)
			}
			foundCPU = true
			break
		}
	}
	if !foundCPU {
		t.Fatal("Prometheus output omitted process CPU metric")
	}
	if reportedCPU < cpuBefore || reportedCPU > cpuAfter {
		t.Fatalf("Prometheus process CPU seconds = %f, want within [%f, %f]",
			reportedCPU, cpuBefore, cpuAfter)
	}
	for _, metric := range []string{
		"hami_sfu_rtp_forward_seconds_sum",
		"hami_sfu_nack_cache_packets 1",
		"hami_sfu_nack_cache_payload_bytes 3",
		"hami_sfu_rtp_forward_errors_total 2",
		"hami_sfu_rtp_queue_dropped_total 4",
		"hami_sfu_rtp_intentional_shed_total 6",
		"hami_sfu_rtp_keyframe_recoveries_total 2",
		"hami_sfu_rtp_keyframe_recovery_seconds_sum 0.5",
		"hami_sfu_rtp_keyframe_recovery_seconds_max 0.3",
		"hami_sfu_nack_queue_depth 1",
		"hami_sfu_nack_dropped_queue_full_total 1",
		"hami_process_cpu_seconds_total",
		"go_memstats_heap_alloc_bytes",
		"go_memstats_sys_bytes",
	} {
		if !strings.Contains(output.String(), metric) {
			t.Errorf("Prometheus output missing %q", metric)
		}
	}
}

func TestPublishedTrackPacketCacheAccountingHandlesReplacementAndEviction(t *testing.T) {
	track := &sfuPublishedTrack{packetCache: make(map[uint16]*rtp.Packet)}
	remember := func(sequence uint16, payloadSize int) {
		track.rememberPacket(&rtp.Packet{
			Header:  rtp.Header{SequenceNumber: sequence},
			Payload: make([]byte, payloadSize),
		}, layerBase)
	}

	remember(0, 3)
	remember(0, 2)
	for sequence := 1; sequence < sfuPacketCachePackets; sequence++ {
		remember(uint16(sequence), 1)
	}
	remember(sfuPacketCachePackets, 4)

	if got, want := track.packetCachePackets.Load(), int64(sfuPacketCachePackets); got != want {
		t.Errorf("cached packet count = %d, want %d", got, want)
	}
	if got, want := track.packetCachePayloadBytes.Load(), int64(sfuPacketCachePackets+3); got != want {
		t.Errorf("cached payload bytes = %d, want %d", got, want)
	}
	if _, exists := track.packetCache[0]; exists {
		t.Error("oldest packet remains after cache eviction")
	}
	if _, exists := track.packetCache[sfuPacketCachePackets]; !exists {
		t.Error("newest packet is missing after cache eviction")
	}
}

func TestMetricsEndpointIsLoopbackOnlyAndServesPrometheus(t *testing.T) {
	router := &sfuRouter{}
	if _, err := router.startMetricsServer("0.0.0.0:0"); err == nil {
		t.Fatal("metrics endpoint accepted a non-loopback bind")
	}
	server, err := router.startMetricsServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start loopback metrics endpoint: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Errorf("shut down metrics endpoint: %v", err)
		}
	})
	response, err := http.Get("http://" + server.Addr + "/metrics")
	if err != nil {
		t.Fatalf("scrape local metrics endpoint: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read metrics response: %v", err)
	}
	if response.StatusCode != http.StatusOK ||
		!strings.Contains(string(body), "hami_sfu_nack_queue_depth 0") {
		t.Fatalf("metrics response status=%d body=%q", response.StatusCode, body)
	}

	// POLISH-001: the metrics server no longer serves an unauthenticated
	// heap profile — a heap dump can hold the bearer token / HMAC key in
	// memory. The bearer-protected /heap-profile on the signalling server
	// is the only heap endpoint.
	profileResponse, err := http.Get("http://" + server.Addr + "/debug/pprof/heap?gc=1")
	if err != nil {
		t.Fatalf("capture local heap profile: %v", err)
	}
	_ = profileResponse.Body.Close()
	if profileResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("unauthenticated heap profile response status=%d, want 404", profileResponse.StatusCode)
	}
}

func TestM7HSFUTokenPipeRoundTrip(t *testing.T) {
	// POLISH-001: the token pipe carries the token to the child without
	// it ever appearing in argv.
	const token = "test token for pipe round trip"
	readEnd, err := newM7HSFUTokenPipe(token)
	if err != nil {
		t.Fatalf("newM7HSFUTokenPipe: %v", err)
	}
	defer readEnd.Close()
	raw, err := io.ReadAll(readEnd)
	if err != nil {
		t.Fatalf("read token pipe: %v", err)
	}
	if string(raw) != token {
		t.Fatalf("token pipe read = %q, want %q", string(raw), token)
	}
}

func TestReadM7HSFUTokenFile(t *testing.T) {
	// POLISH-001: the fd reader trims whitespace, and fails closed on
	// an empty or overlong token.
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}
	if _, err := io.WriteString(writeEnd, "tok-123\n"); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	if err := writeEnd.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	got, err := readM7HSFUTokenFile(readEnd)
	if err != nil {
		t.Fatalf("readM7HSFUTokenFile: %v", err)
	}
	if got != "tok-123" {
		t.Fatalf("token = %q, want %q", got, "tok-123")
	}
	emptyRead, emptyWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("create empty pipe: %v", err)
	}
	if err := emptyWrite.Close(); err != nil {
		t.Fatalf("close empty pipe: %v", err)
	}
	if _, err := readM7HSFUTokenFile(emptyRead); err == nil {
		t.Fatal("readM7HSFUTokenFile accepted an empty token")
	}
	longRead, longWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("create long pipe: %v", err)
	}
	if _, err := io.WriteString(longWrite, strings.Repeat("x", m7hSFUTokenMaxBytes+1)); err != nil {
		t.Fatalf("write long pipe: %v", err)
	}
	if err := longWrite.Close(); err != nil {
		t.Fatalf("close long pipe: %v", err)
	}
	if _, err := readM7HSFUTokenFile(longRead); err == nil {
		t.Fatal("readM7HSFUTokenFile accepted an overlong token")
	}
}

func TestM7HRemoteSFUCommandHasNoTokenInArgs(t *testing.T) {
	// POLISH-001: the child argv must never contain the bearer token.
	const token = "test token must not appear in argv"
	pipe, err := newM7HSFUTokenPipe(token)
	if err != nil {
		t.Fatalf("newM7HSFUTokenPipe: %v", err)
	}
	defer pipe.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	listenerFile, err := listener.(*net.TCPListener).File()
	if err != nil {
		t.Fatalf("duplicate listener: %v", err)
	}
	defer listenerFile.Close()
	cmd := newM7HRemoteSFUCommand(context.Background(), "/bin/true", 1<<30, "00", listenerFile, pipe)
	for _, arg := range cmd.Args {
		if strings.Contains(arg, token) {
			t.Fatalf("SFU child argv contains the bearer token: %q", arg)
		}
	}
	if len(cmd.ExtraFiles) != 2 {
		t.Fatalf("ExtraFiles = %d files, want 2 (listener + token pipe)", len(cmd.ExtraFiles))
	}
}

func TestPairNegotiationTimeoutNamesPairAndStates(t *testing.T) {
	offerer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create offerer: %v", err)
	}
	answerer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		_ = offerer.Close()
		t.Fatalf("create answerer: %v", err)
	}
	defer offerer.Close()
	defer answerer.Close()

	err = negotiateLoopbackPeersWithTimeout(
		context.Background(),
		"viewer[17] hami-sfu-viewer-18",
		0,
		offerer,
		answerer,
		"m=video",
	)
	if err == nil {
		t.Fatal("negotiation unexpectedly succeeded with an expired per-pair deadline")
	}
	for _, expected := range []string{
		"viewer[17] hami-sfu-viewer-18",
		"per-pair timeout",
		"offerer=",
		"answerer=",
	} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("negotiation error %q does not include %q", err, expected)
		}
	}
}

func TestM7HSFUReceiveStallDetectorRequiresArmedConsecutiveSamples(t *testing.T) {
	detector := m7hSFUReceiveStallDetector{publisherCount: 3000}
	sendCtx := context.Background()

	for sample := 1; sample <= 10; sample++ {
		if detector.observeDuringSend(sendCtx, 0, 3000) {
			t.Fatalf("startup zero-packet sample %d triggered a stall", sample)
		}
	}
	if detector.observeDuringSend(sendCtx, 1, 3000) {
		t.Fatal("packet-bearing sample triggered a stall")
	}
	if detector.observeDuringSend(sendCtx, 0, 2999) {
		t.Fatal("partially stale sample triggered a stall")
	}
	for sample := 1; sample < 5; sample++ {
		if detector.observeDuringSend(sendCtx, 0, 3000) {
			t.Fatalf("starved sample %d triggered before the fifth consecutive sample", sample)
		}
	}
	if !detector.observeDuringSend(sendCtx, 0, 3000) {
		t.Fatal("fifth consecutive zero-packet all-stale sample did not trigger")
	}
}

func TestM7HSFUReceiveStallIgnoresExpiredSendContext(t *testing.T) {
	sendCtx, cancel := context.WithCancel(context.Background())
	detector := m7hSFUReceiveStallDetector{publisherCount: 3000}
	if detector.observeDuringSend(sendCtx, 1, 3000) {
		t.Fatal("packet-bearing sample triggered a stall")
	}
	cancel()

	for sample := 1; sample <= 10; sample++ {
		if detector.observeDuringSend(sendCtx, 0, 3000) {
			t.Fatalf("expired send context triggered on sample %d", sample)
		}
	}
}

func TestM7HPublisherSendStallRequiresActiveSendContext(t *testing.T) {
	sendCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if !m7hPublisherSendStallDetected(sendCtx, 3000, 0, 3000) {
		t.Fatal("active all-stale publisher sample did not trigger")
	}
	if m7hPublisherSendStallDetected(sendCtx, 3000, 1, 3000) {
		t.Fatal("publisher sample with active sends triggered a stall")
	}
	if m7hPublisherSendStallDetected(sendCtx, 3000, 0, 2999) {
		t.Fatal("partially stale publisher sample triggered a stall")
	}

	cancel()
	if m7hPublisherSendStallDetected(sendCtx, 3000, 0, 3000) {
		t.Fatal("normal send-context expiry triggered a stall")
	}
}

func m7hProfileTestPath(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.TempDir(), "hami-m7h-profile-test-")
	if err != nil {
		t.Fatalf("create profile test directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove profile test directory: %v", err)
		}
	})
	return filepath.Join(dir, name)
}

func TestM7HRemoteSFUGoroutineProfileWritesLocalFile(t *testing.T) {
	path := m7hProfileTestPath(t, "goroutine.pprof")
	request := httptest.NewRequest(http.MethodGet, "/goroutine-profile", nil)
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-M7H-Goroutine-Profile-Path", path)
	response := httptest.NewRecorder()

	(&m7hRemoteSFUServer{}).handleGoroutineProfile("test-token")(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("profile endpoint status = %d, body = %q", response.Code, response.Body.String())
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat local goroutine profile: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("local goroutine profile is empty")
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("local goroutine profile permissions = %04o, want 0600", got)
	}
}

func TestM7HRemoteSFUGoroutineProfileRejectsNonTemporaryPath(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/goroutine-profile", nil)
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-M7H-Goroutine-Profile-Path", "/etc/hami-goroutine.pprof")
	response := httptest.NewRecorder()

	(&m7hRemoteSFUServer{}).handleGoroutineProfile("test-token")(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("profile endpoint status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestM7HRemoteSFUCPUProfileWritesPrivateLocalFile(t *testing.T) {
	path := m7hProfileTestPath(t, "cpu.pprof")
	request := httptest.NewRequest(http.MethodGet, "/cpu-profile", nil)
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-M7H-CPU-Profile-Path", path)
	request.Header.Set("X-M7H-CPU-Profile-Duration", "100ms")
	response := httptest.NewRecorder()

	(&m7hRemoteSFUServer{}).handleCPUProfile("test-token")(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("profile endpoint status = %d, body = %q", response.Code, response.Body.String())
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat local CPU profile: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("local CPU profile is empty")
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("local CPU profile permissions = %04o, want 0600", got)
	}
}

func TestM7HRemoteSFUCPUProfileRejectsDurationOverLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cpu.pprof")
	request := httptest.NewRequest(http.MethodGet, "/cpu-profile", nil)
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-M7H-CPU-Profile-Path", path)
	request.Header.Set("X-M7H-CPU-Profile-Duration", (m7hCPUProfileMaxWindow + time.Second).String())
	response := httptest.NewRecorder()

	(&m7hRemoteSFUServer{}).handleCPUProfile("test-token")(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("profile endpoint status = %d, want %d", response.Code, http.StatusBadRequest)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid duration created a profile: stat error = %v", err)
	}
}

// FIX 31: partial retransmit, late delivery. The 7-packet IDR (seqs
// 1002-1008, ts 100) and the 1-packet P-frame (seq 1009, ts 110) are
// lost. The 1-packet frame's packet is a layerDelta packet: it is
// never cached by the router (main.go rememberPacket), so it is never
// retransmitted — its NACK comes back missing. Frames 152 and 153
// arrive and 153 completes normally, THEN the IDR's retransmits arrive
// late. The retransmits must complete the IDR late AND release 152: a
// single unrecoverable packet must not cost three frames.
// NOTE: the frame numbers here follow the diagnosis-001 labels
// ("150" = IDR, "151" = P-frame). The video parse (diagnosis-002 §3)
// shows reality is swapped (real 150 = 1-packet P, real 151 = IDR);
// the packet pattern — and therefore the bug — is identical.
// FAILS on the current fix: the IDR completes late, but 152 stays stuck
// behind the missing packet (299 frames, not 300).
func TestVideoFrameAssemblerLateRetransmitAfterNewerFramesStarted(t *testing.T) {
	assembler := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 1000,
	}
	push := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		return assembler.push(&rtp.Packet{Header: rtp.Header{
			SequenceNumber: sequence,
			Timestamp:      timestamp,
			Marker:         marker,
		}})
	}
	completed := map[uint64]bool{}
	record := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		ids := push(sequence, timestamp, marker)
		for _, frameID := range ids {
			completed[frameID] = true
		}
		return ids
	}
	// Frame 149 (ts 90, seqs 1000-1001): complete, primes the boundary.
	record(1000, 90, false)
	record(1001, 90, true)
	if !completed[90] {
		t.Fatal("frame 149 should complete")
	}
	// Frames 150 (ts 100, seqs 1002-1008) and 151 (ts 110, seq 1009)
	// never arrive.
	// Frame 152 (ts 120, seqs 1010-1011): arrives, waits behind 151.
	record(1010, 120, false)
	record(1011, 120, true)
	if completed[120] {
		t.Fatal("frame 152 must wait while 151 is missing")
	}
	// Frame 153 (ts 130, seqs 1012-1013): completes normally.
	record(1012, 130, false)
	record(1013, 130, true)
	if !completed[130] {
		t.Fatalf("frame 153 should complete normally; completed: %v", completed)
	}
	// Frame 150's retransmits arrive LATE, after 153 completed.
	// Frame 151's retransmit never arrives (uncached delta).
	for _, sequence := range []uint16{1005, 1002, 1003, 1004, 1006, 1007} {
		record(sequence, 100, false)
	}
	record(1008, 100, true)
	if !completed[100] {
		t.Fatalf("frame 150 should complete late; completed: %v", completed)
	}
	// Frame 152 was already reported when 153's first packet
	// arrived (rescue); with the queue drained on every push, no
	// drive packet is needed, and a duplicate reports nothing new.
	if !completed[120] {
		t.Fatalf("frame 152 should complete after the late retransmit; completed: %v", completed)
	}
	if ids := record(1011, 120, true); len(ids) != 0 {
		t.Fatalf("duplicate must report nothing, got %v", ids)
	}
	for _, want := range []uint64{90, 100, 120, 130} {
		if !completed[want] {
			t.Fatalf("completed = %v, want it to contain %d", completed, want)
		}
	}
	if len(completed) != 4 {
		t.Fatalf("completed = %v, want exactly {90 100 120 130}", completed)
	}
}

// FIX 31: runtime-order retransmit. Same packet pattern as
// TestVideoFrameAssemblerLateRetransmitAfterNewerFramesStarted, but the
// IDR's retransmits arrive BEFORE frame 153's first packet — the order
// the event run (diagnosis-002) measured at runtime (~124 ms before
// 153). The retransmits complete the IDR late, but 152 is not yet
// merged into the late span when the scans run, and no scan ever runs
// after 153 merges it — so on the current fix 152 sits orphaned and
// never completes, even though it is completable. The fix must re-scan
// the span when a frame is merged into it.
// FAILS on the current fix: 152 never completes (299 frames, not 300).
func TestVideoFrameAssemblerLateRetransmitBeforeNextFrameMerges(t *testing.T) {
	assembler := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 1000,
	}
	push := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		return assembler.push(&rtp.Packet{Header: rtp.Header{
			SequenceNumber: sequence,
			Timestamp:      timestamp,
			Marker:         marker,
		}})
	}
	completed := map[uint64]bool{}
	record := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		ids := push(sequence, timestamp, marker)
		for _, frameID := range ids {
			completed[frameID] = true
		}
		return ids
	}
	// Frame 149 (ts 90, seqs 1000-1001): complete, primes the boundary.
	record(1000, 90, false)
	record(1001, 90, true)
	if !completed[90] {
		t.Fatal("frame 149 should complete")
	}
	// Frames 150 (ts 100, seqs 1002-1008) and 151 (ts 110, seq 1009)
	// never arrive.
	// Frame 152 (ts 120, seqs 1010-1011): arrives, waits behind 151.
	record(1010, 120, false)
	record(1011, 120, true)
	if completed[120] {
		t.Fatal("frame 152 must wait while 151 is missing")
	}
	// The IDR's retransmits arrive NOW, before 153 — runtime order.
	// Frame 151's retransmit never arrives (uncached delta).
	for _, sequence := range []uint16{1005, 1002, 1003, 1004, 1006, 1007} {
		record(sequence, 100, false)
	}
	record(1008, 100, true)
	if !completed[100] {
		t.Fatalf("frame 150 should complete late; completed: %v", completed)
	}
	if completed[120] {
		t.Fatal("frame 152 must not complete before 153 merges it")
	}
	// Frame 153 (ts 130, seqs 1012-1013): completes normally. Merging
	// 152 into the span must re-scan it: 152 is whole and completable.
	record(1012, 130, false)
	record(1013, 130, true)
	if !completed[130] {
		t.Fatalf("frame 153 should complete normally; completed: %v", completed)
	}
	if !completed[120] {
		t.Fatalf("frame 152 should complete when 153 merges it; completed: %v", completed)
	}
	for _, want := range []uint64{90, 100, 120, 130} {
		if !completed[want] {
			t.Fatalf("completed = %v, want it to contain %d", completed, want)
		}
	}
	if len(completed) != 4 {
		t.Fatalf("completed = %v, want exactly {90 100 120 130}", completed)
	}
}

// FIX 31 latency: complete on retransmit arrival, drain the queue.
// Runtime packet pattern (diagnosis-002 corrected assignment): frame
// 150 is a 1-packet P-frame (seq 1002, ts 100), frame 151 is a 7-packet
// IDR (seqs 1003-1009, ts 110), frame 152 is a 1-packet P-frame
// (seq 1010, ts 120), frame 153 is a 1-packet P-frame (seq 1011,
// ts 130). 150's and 151's packets are dropped, 152 arrives and waits.
// Their retransmits arrive (marker first, as the event run measured)
// BEFORE 153. The retransmits must complete 150 and 151 late AND
// release 152 at once — 152's own packet is already here, only its
// predecessors were missing — and 153, a 1-packet frame, must be
// reported by its own push call, not queued behind 152: one packet
// can complete two frames, and the second used to wait a whole frame
// interval for the next packet to report it. That queued report is
// what left every frame after the recovery one interval late until
// the next IDR (f31fixi11: 31 frames at ~200 ms).
// FAILS on commit 61e3480: 152 does not complete on the retransmits,
// and 153 is not reported by its own call.
func TestVideoFrameAssemblerLateRetransmitCompletesOnRetransmitArrival(t *testing.T) {
	assembler := &videoFrameAssembler{
		frameBoundaryKnown:     true,
		nextFrameFirstSequence: 1000,
	}
	push := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		return assembler.push(&rtp.Packet{Header: rtp.Header{
			SequenceNumber: sequence,
			Timestamp:      timestamp,
			Marker:         marker,
		}})
	}
	completed := map[uint64]bool{}
	record := func(sequence uint16, timestamp uint32, marker bool) []uint64 {
		t.Helper()
		ids := push(sequence, timestamp, marker)
		for _, frameID := range ids {
			completed[frameID] = true
		}
		return ids
	}
	// Frame 149 (ts 90, seqs 1000-1001): complete, primes the boundary.
	record(1000, 90, false)
	if ids := record(1001, 90, true); len(ids) != 1 || ids[0] != 90 {
		t.Fatalf("frame 149 = %v, want [90]", ids)
	}
	// Frames 150 (ts 100, seq 1002) and 151 (ts 110, seqs 1003-1009)
	// never arrive. Frame 152 (ts 120, seq 1010): arrives, waits.
	if ids := record(1010, 120, true); len(ids) != 0 {
		t.Fatalf("frame 152 must wait while 150/151 are missing, got %v", ids)
	}
	// The retransmits arrive now, marker first, before 153.
	for _, sequence := range []uint16{1009, 1008, 1007, 1006, 1005, 1004, 1003} {
		record(sequence, 110, sequence == 1009)
	}
	if completed[120] {
		t.Fatal("frame 152 must wait while 150's packet is missing")
	}
	// 150's single packet arrives last: 150 and 151 complete, and
	// 152 — already whole behind them — must complete on this same
	// call, not when 153 merges it.
	if ids := record(1002, 100, true); !completed[100] || !completed[110] || !completed[120] {
		t.Fatalf("retransmits must complete 150, 151 and 152 at once; completed: %v (last call: %v)", completed, ids)
	}
	// Frame 153 (ts 130, seq 1011): a 1-packet frame. It must be
	// reported by its own push call — on the old code it queued
	// behind 152 and was reported one frame interval late.
	if ids := record(1011, 130, true); len(ids) != 1 || ids[0] != 130 {
		t.Fatalf("frame 153 = %v, want [130] on its own call", ids)
	}
	for _, want := range []uint64{90, 100, 110, 120, 130} {
		if !completed[want] {
			t.Fatalf("completed = %v, want it to contain %d", completed, want)
		}
	}
	if len(completed) != 5 {
		t.Fatalf("completed = %v, want exactly {90 100 110 120 130}", completed)
	}
}

func TestHamiMediaCoreSubcommandDispatch(t *testing.T) {
	handled, err := runHamiCoreSubcommand([]string{"core", "help"})
	if !handled {
		t.Fatal("core subcommand was not handled")
	}
	if err != nil {
		t.Fatalf("core help returned an error: %v", err)
	}
}

func TestHamiMediaCoreSubcommandLeavesOtherCommandsUntouched(t *testing.T) {
	handled, err := runHamiCoreSubcommand([]string{"capacity"})
	if handled || err != nil {
		t.Fatalf("non-core command was intercepted: handled=%t err=%v", handled, err)
	}
}
