package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

func TestSFUTURNConfigRejectsNonPublicRelayIP(t *testing.T) {
	t.Setenv("HAMI_SFU_TURN_REST_SECRET_FILE", "")
	t.Setenv("HAMI_SFU_TURN_REST_SECRET", "rest-secret-test-value-long-enough-123456")
	t.Setenv("HAMI_SFU_TURN_USERNAME", "")
	t.Setenv("HAMI_SFU_TURN_PASSWORD", "")
	t.Setenv("HAMI_SFU_TURN_PASSWORD_FILE", "")
	t.Setenv("HAMI_SFU_TURN_URL", "turn:turn.example.invalid:3478")
	t.Setenv("HAMI_SFU_TURN_LISTEN", "0.0.0.0:3478")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.1.1.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "41000")

	for _, address := range []string{"10.0.0.1", "172.16.0.1", "192.168.1.1", "127.0.0.1", "169.254.1.1", "0.0.0.0", "fd00::1", "fe80::1", "::1"} {
		t.Run(address, func(t *testing.T) {
			t.Setenv("HAMI_SFU_TURN_RELAY_IP", address)
			_, _, err := sfuTURNConfigFromEnv()
			if err == nil || !strings.Contains(err.Error(), "globally reachable unicast address") {
				t.Fatalf("TURN REST config accepted non-public relay IP %q: %v", address, err)
			}
		})
	}
}

func TestValidatePublicSFUTURNURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "public TURN UDP hostname", url: "turn:turn.example.invalid:3478?transport=udp"},
		{name: "public TURN TLS hostname", url: "turns:turn.example.invalid:5349?transport=tcp"},
		{name: "public IPv4", url: "turn:8.8.8.8:3478"},
		{name: "public IPv6", url: "turn:[2606:4700:4700::1111]:3478"},
		{name: "loopback IPv4", url: "turn:127.0.0.1:3478", wantErr: true},
		{name: "localhost", url: "turn:localhost:3478", wantErr: true},
		{name: "localhost subdomain", url: "turn:turn.localhost:3478", wantErr: true},
		{name: "private IPv4", url: "turn:10.0.0.4:3478", wantErr: true},
		{name: "private IPv6", url: "turn:[fd00::4]:3478", wantErr: true},
		{name: "loopback IPv6", url: "turn:[::1]:3478", wantErr: true},
		{name: "link local IPv4", url: "turn:169.254.1.2:3478", wantErr: true},
		{name: "wrong scheme", url: "https://turn.example.invalid:3478", wantErr: true},
		{name: "malformed port", url: "turn:turn.example.invalid:bad", wantErr: true},
		{name: "embedded credentials", url: "turn:user@turn.example.invalid:3478", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validatePublicSFUTURNURL(test.url)
			if test.wantErr && err == nil {
				t.Fatalf("validatePublicSFUTURNURL(%q) unexpectedly succeeded", test.url)
			}
			if !test.wantErr && err != nil {
				t.Fatalf("validatePublicSFUTURNURL(%q): %v", test.url, err)
			}
		})
	}
}

func TestSFUTURNRESTConfigRejectsLoopbackClientURL(t *testing.T) {
	t.Setenv("HAMI_SFU_TURN_REST_SECRET_FILE", "")
	t.Setenv("HAMI_SFU_TURN_REST_SECRET", "rest-secret-test-value-long-enough-123456")
	t.Setenv("HAMI_SFU_TURN_USERNAME", "")
	t.Setenv("HAMI_SFU_TURN_PASSWORD", "")
	t.Setenv("HAMI_SFU_TURN_PASSWORD_FILE", "")
	t.Setenv("HAMI_SFU_TURN_URL", "turn:127.0.0.1:3478")
	t.Setenv("HAMI_SFU_TURN_LISTEN", "0.0.0.0:3478")
	t.Setenv("HAMI_SFU_TURN_RELAY_IP", "8.8.8.8")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.0.0.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "41000")

	_, _, err := sfuTURNConfigFromEnv()
	if err == nil || !strings.Contains(err.Error(), "publicly reachable HAMI_SFU_TURN_URL") {
		t.Fatalf("TURN REST config must reject a loopback client URL; got %v", err)
	}
}

func TestSFUTURNConfigFromEnv(t *testing.T) {
	t.Setenv("HAMI_SFU_TURN_URL", "turn:127.0.0.1:3478")
	t.Setenv("HAMI_SFU_TURN_USERNAME", "alice")
	t.Setenv("HAMI_SFU_TURN_PASSWORD", "s3cret-turn-password")
	t.Setenv("HAMI_SFU_TURN_REALM", "hami-test")
	t.Setenv("HAMI_SFU_TURN_PASSWORD_FILE", "")
	config, configured, err := sfuTURNConfigFromEnv()
	if err != nil {
		t.Fatalf("sfuTURNConfigFromEnv: %v", err)
	}
	if !configured {
		t.Fatal("TURN config reported not configured with username+password set")
	}
	if config.URL != "turn:127.0.0.1:3478" || config.Username != "alice" || config.Realm != "hami-test" {
		t.Fatalf("TURN config mismatch: %+v", config)
	}
	iceConfig := sfuTURNICEConfiguration(config, true)
	if len(iceConfig.ICEServers) != 1 || iceConfig.ICEServers[0].URLs[0] != "turn:127.0.0.1:3478" {
		t.Fatalf("ICE config mismatch: %+v", iceConfig)
	}
	if iceConfig.ICETransportPolicy != webrtc.ICETransportPolicyRelay {
		t.Fatalf("ICE transport policy = %v, want relay", iceConfig.ICETransportPolicy)
	}

	t.Setenv("HAMI_SFU_TURN_USERNAME", "")
	if _, configured, err := sfuTURNConfigFromEnv(); err != nil {
		t.Fatalf("sfuTURNConfigFromEnv without username: %v", err)
	} else if configured {
		t.Fatal("TURN config reported configured without a username")
	}
}

func TestSFUTURNAllocationEventsLogSubjectAndAddressesWithoutCredential(t *testing.T) {
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	events := sfuTURNAllocationEventHandler(logger)
	fullCredential := "1760000000:phone-viewer:derived-password-must-not-appear"
	if events.OnAllocationCreated == nil || events.OnAllocationDeleted == nil {
		t.Fatal("allocation lifecycle callbacks are not configured")
	}
	events.OnAllocationCreated(
		&net.UDPAddr{IP: net.ParseIP("203.0.113.25"), Port: 51000},
		&net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 3478},
		"udp", "phone-viewer", "hami",
		&net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 49152}, 0,
	)
	events.OnAllocationDeleted(
		&net.UDPAddr{IP: net.ParseIP("203.0.113.25"), Port: 51000},
		&net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 3478},
		"udp", "phone-viewer", "hami",
	)
	logged := output.String()
	for _, expected := range []string{"turn allocation created", "turn allocation deleted", "phone-viewer", "203.0.113.25:51000", "203.0.113.10:49152"} {
		if !strings.Contains(logged, expected) {
			t.Errorf("allocation log missing %q: %s", expected, logged)
		}
	}
	if strings.Contains(logged, fullCredential) || strings.Contains(logged, "derived-password") {
		t.Fatalf("allocation logs exposed full credential: %s", logged)
	}
}

func TestSFUTURNRESTConfigRequiresPublicRelayAndICE(t *testing.T) {
	t.Setenv("HAMI_SFU_TURN_REST_SECRET_FILE", "")
	t.Setenv("HAMI_SFU_TURN_REST_SECRET", "rest-secret-test-value-long-enough-123456")
	t.Setenv("HAMI_SFU_TURN_USERNAME", "")
	t.Setenv("HAMI_SFU_TURN_PASSWORD", "")
	t.Setenv("HAMI_SFU_TURN_PASSWORD_FILE", "")
	t.Setenv("HAMI_SFU_TURN_URL", "turn:turn.example.invalid:3478")
	t.Setenv("HAMI_SFU_TURN_LISTEN", "0.0.0.0:3478")
	t.Setenv("HAMI_SFU_TURN_RELAY_IP", "8.8.8.8")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.1.1.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "45000")

	config, configured, err := sfuTURNConfigFromEnv()
	if err != nil {
		t.Fatalf("valid TURN REST config: %v", err)
	}
	if !configured || config.RESTSecret == "" || config.RelayIP == nil {
		t.Fatalf("TURN REST config not enabled: %+v configured=%t", config, configured)
	}

	t.Setenv("HAMI_SFU_TURN_RELAY_IP", "")
	if _, _, err := sfuTURNConfigFromEnv(); err == nil {
		t.Fatal("TURN REST config accepted without relay IP")
	}
	t.Setenv("HAMI_SFU_TURN_RELAY_IP", "8.8.8.8")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	if _, _, err := sfuTURNConfigFromEnv(); err == nil {
		t.Fatal("TURN REST config accepted without SFU public ICE IP")
	}
}

func TestSFUTURNRESTCredentialGeneratorUsesTimestampUsername(t *testing.T) {
	secret := "rest-secret-test-value-long-enough-123456"
	username, password, err := generateSFUTURNRESTCredentials(secret, "viewer-1", time.Minute)
	if err != nil {
		t.Fatalf("generate TURN REST credentials: %v", err)
	}
	if !strings.HasSuffix(username, ":viewer-1") || password == "" {
		t.Fatalf("unexpected TURN REST credential shape: username=%q password_present=%t", username, password != "")
	}
	if _, _, err := generateSFUTURNRESTCredentials(secret, "viewer:1", time.Minute); err == nil {
		t.Fatal("username with colon accepted")
	}
	if _, _, err := generateSFUTURNRESTCredentials(secret, "viewer-1", 11*time.Minute); err == nil {
		t.Fatal("TURN REST credential lifetime above configured max accepted")
	}
}

func TestLoadSFUTURNPasswordRejectsGroupReadableFile(t *testing.T) {
	// POLISH-001: the TURN password file must be readable only by its
	// owner. A 0600 file is accepted; a 0644 file is refused.
	dir := t.TempDir()
	good := filepath.Join(dir, "turn-password-0600")
	if err := os.WriteFile(good, []byte("s3cret-turn-password\n"), 0o600); err != nil {
		t.Fatalf("write 0600 password file: %v", err)
	}
	if err := os.Chmod(good, 0o600); err != nil {
		t.Fatalf("chmod 0600 password file: %v", err)
	}
	t.Setenv("HAMI_SFU_TURN_PASSWORD_FILE", good)
	t.Setenv("HAMI_SFU_TURN_PASSWORD", "")
	password, err := loadSFUTURNPassword()
	if err != nil {
		t.Fatalf("loadSFUTURNPassword from 0600 file: %v", err)
	}
	if password != "s3cret-turn-password" {
		t.Fatalf("password = %q, want %q", password, "s3cret-turn-password")
	}
	bad := filepath.Join(dir, "turn-password-0644")
	if err := os.WriteFile(bad, []byte("s3cret-turn-password\n"), 0o644); err != nil {
		t.Fatalf("write 0644 password file: %v", err)
	}
	if err := os.Chmod(bad, 0o644); err != nil {
		t.Fatalf("chmod 0644 password file: %v", err)
	}
	t.Setenv("HAMI_SFU_TURN_PASSWORD_FILE", bad)
	if _, err := loadSFUTURNPassword(); err == nil {
		t.Fatal("loadSFUTURNPassword accepted a group-readable password file")
	}
}

func TestSFUTURNWrongCredentialsRejected(t *testing.T) {
	// A TURN server must reject an unknown user / wrong password at
	// allocation time. The client side of that is a relay-only peer
	// that can never gather a relay candidate; here we prove the
	// server side directly by attempting an allocation with the
	// wrong password through a relay-only peer and asserting no
	// relay candidate appears (gathering completes with none).
	turnServer, username, _ := testSFUTURNServer(t, "hami-test")
	defer func() { _ = turnServer.Close() }()

	api := webrtc.NewAPI()
	peer, err := api.NewPeerConnection(sfuTURNICEConfiguration(sfuTURNConfig{
		URL:      turnServer.URL(),
		Username: username,
		Password: "definitely-the-wrong-password",
		Realm:    "hami-test",
	}, true))
	if err != nil {
		t.Fatalf("create peer: %v", err)
	}
	defer func() { _ = peer.Close() }()
	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatalf("add transceiver: %v", err)
	}
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal("gathering did not complete with wrong TURN credentials")
	}
	// With wrong credentials the peer must have no relay candidate.
	report := peer.GetStats()
	for _, stats := range report {
		if candidate, ok := stats.(webrtc.ICECandidateStats); ok {
			if candidate.CandidateType == webrtc.ICECandidateTypeRelay {
				t.Fatalf("peer gathered a relay candidate with wrong TURN credentials: %+v", candidate)
			}
		}
	}
}

// testSFUTURNServer starts a TURN server on an ephemeral loopback port
// with one random-password user. It returns the server, the username,
// and the (test-only) password.
func testSFUTURNServer(t *testing.T, realm string) (*sfuTURNServer, string, string) {
	t.Helper()
	var passwordBytes [16]byte
	if _, err := rand.Read(passwordBytes[:]); err != nil {
		t.Fatalf("random TURN password: %v", err)
	}
	password := hex.EncodeToString(passwordBytes[:])
	username := "part3-turn-user"
	server, err := startSFUTURNServer("127.0.0.1:0", realm, map[string]string{username: password})
	if err != nil {
		t.Fatalf("start TURN server: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server, username, password
}

// TestSFUTURNRelayCarriesMedia is the Part 3 relay proof: a relay-only
// publisher and a relay-only viewer connect through the TURN server,
// the nominated pair on both client PeerConnections is a relay pair,
// and H.264 frames flow publisher -> router -> viewer.
func TestSFUTURNRelayCarriesMedia(t *testing.T) {
	turnServer, username, password := testSFUTURNServer(t, "hami-test")
	relayConfig := sfuTURNICEConfiguration(sfuTURNConfig{
		URL:      turnServer.URL(),
		Username: username,
		Password: password,
		Realm:    "hami-test",
	}, true)
	t.Logf("part3 TURN server: url=%s realm=hami-test", turnServer.URL())
	verifySFUTURNRelayMedia(t, relayConfig)
}

func TestSFUTURNTCPCarriesMedia(t *testing.T) {
	password := "turn-tcp-secret-password"
	username := "turn-tcp-user"
	turnServer, err := startSFUTURNServerWithListeners(
		"", "127.0.0.1:0", "", nil, "hami-test", nil,
		func(ra *turn.RequestAttributes) (string, []byte, bool) {
			if ra.Username != username {
				return "", nil, false
			}
			return ra.Username, turn.GenerateAuthKey(ra.Username, ra.Realm, password), true
		},
	)
	if err != nil {
		t.Fatalf("startSFUTURNServerWithListeners TCP: %v", err)
	}
	defer func() { _ = turnServer.Close() }()
	tcpURL := "turn:" + turnServer.tcpAddr.String() + "?transport=tcp"
	relayConfig := sfuTURNICEConfiguration(sfuTURNConfig{
		URL:      tcpURL,
		Username: username,
		Password: password,
		Realm:    "hami-test",
	}, true)
	t.Logf("part3 TURN TCP server: url=%s realm=hami-test", tcpURL)
	verifySFUTURNRelayMedia(t, relayConfig)
}

func verifySFUTURNRelayMedia(t *testing.T, relayConfig webrtc.Configuration) {
	t.Helper()
	fixture, err := base64.StdEncoding.DecodeString(testH264AccessUnit)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := readH264Frames(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("read embedded H.264 test frame: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Router side: loopback API + mux, as in the other SFU proofs.
	routerSettings, routerMux, err := loopbackSettings(true, 0)
	if err != nil {
		t.Fatalf("router loopback settings: %v", err)
	}
	defer func() {
		if closeErr := routerMux.Close(); closeErr != nil {
			t.Logf("close router mux: %v", closeErr)
		}
	}()
	routerAPI := webrtc.NewAPI(webrtc.WithSettingEngine(routerSettings))
	router, err := newSFURouter(routerAPI)
	if err != nil {
		t.Fatalf("newSFURouter: %v", err)
	}
	defer func() { _ = router.close() }()

	// Publisher client: plain API, relay-only via TURN.
	publisherAPI := webrtc.NewAPI()
	publisherClient, err := publisherAPI.NewPeerConnection(relayConfig)
	if err != nil {
		t.Fatalf("create publisher client: %v", err)
	}
	defer func() { _ = publisherClient.Close() }()
	videoTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}, "hami-video", "hami-turn-relay")
	if err != nil {
		t.Fatalf("create publisher video track: %v", err)
	}
	audioTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypePCMU,
		ClockRate: audioSampleRate,
		Channels:  1,
	}, "hami-audio", "hami-turn-relay")
	if err != nil {
		t.Fatalf("create publisher audio track: %v", err)
	}
	videoSender, err := publisherClient.AddTrack(videoTrack)
	if err != nil {
		t.Fatalf("add publisher video track: %v", err)
	}
	audioSender, err := publisherClient.AddTrack(audioTrack)
	if err != nil {
		t.Fatalf("add publisher audio track: %v", err)
	}
	drainRTCP(videoSender)
	drainRTCP(audioSender)

	routerPublisherPeer, err := router.registerPublisher(routerAPI, "turn-relay-publisher")
	if err != nil {
		t.Fatalf("register publisher: %v", err)
	}
	if err := negotiateLoopbackPeers(ctx, "turn-relay publisher", publisherClient, routerPublisherPeer, "m=audio", "m=video"); err != nil {
		t.Fatalf("negotiate publisher pair: %v", err)
	}
	key := sfuTrackKey{PublisherID: "turn-relay-publisher", TrackID: "hami-video"}
	source := sfuMediaSource{key: key, track: videoTrack}
	if err := videoTrack.WriteSample(frames[0]); err != nil {
		t.Fatalf("register publisher track: %v", err)
	}
	if err := router.waitForTracks(ctx, []sfuMediaSource{source}); err != nil {
		t.Fatalf("wait for publisher track: %v", err)
	}

	// Viewer client: plain API, relay-only via TURN, recvonly video.
	viewerAPI := webrtc.NewAPI()
	viewerClient, err := viewerAPI.NewPeerConnection(relayConfig)
	if err != nil {
		t.Fatalf("create viewer client: %v", err)
	}
	defer func() { _ = viewerClient.Close() }()
	var receivedAudio, receivedVideo streamCounter
	trackErrors := make(chan error, 2)
	viewerClient.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		counter := &receivedVideo
		if strings.EqualFold(track.Codec().MimeType, webrtc.MimeTypePCMU) {
			counter = &receivedAudio
		}
		if err := counter.bind(track.Codec().MimeType, uint32(track.SSRC()), uint8(track.PayloadType())); err != nil {
			select {
			case trackErrors <- err:
			default:
			}
			return
		}
		go func() {
			for {
				packet, _, err := track.ReadRTP()
				if err != nil {
					if ctx.Err() == nil && !errors.Is(err, io.EOF) {
						select {
						case trackErrors <- fmt.Errorf("read viewer RTP: %w", err):
						default:
						}
					}
					return
				}
				counter.record(packet.SequenceNumber, packet.Timestamp, len(packet.Payload))
			}
		}()
	})
	if _, err := viewerClient.AddTransceiverFromKind(
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	); err != nil {
		t.Fatalf("add viewer receive transceiver: %v", err)
	}
	routerViewerPeer, err := routerAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create router viewer peer: %v", err)
	}
	if err := router.registerViewer("turn-relay-viewer", routerViewerPeer); err != nil {
		t.Fatalf("register viewer: %v", err)
	}
	if err := router.authorizeSubscription("turn-relay-viewer", key); err != nil {
		t.Fatalf("authorize viewer: %v", err)
	}
	if err := router.subscribe("turn-relay-viewer", key); err != nil {
		t.Fatalf("subscribe viewer: %v", err)
	}
	if err := negotiateLoopbackPeers(ctx, "turn-relay viewer", viewerClient, routerViewerPeer, "m=video"); err != nil {
		t.Fatalf("negotiate viewer pair: %v", err)
	}

	// Send media for 2s. The viewer is video-only (one recvonly
	// video transceiver, subscribed to the video track), so wait for
	// video RTP only — audio is published but never subscribed to,
	// and waitForReceivedMedia would wait forever for audio packets
	// that can never arrive.
	sendContext, cancelSend := context.WithTimeout(ctx, 2*time.Second)
	sendDone := make(chan sendResult, 1)
	go func() {
		counts, sendErr := sendMedia(sendContext, audioTrack, videoTrack, frames)
		sendDone <- sendResult{counts: counts, err: sendErr}
	}()
	<-sendContext.Done()
	cancelSend()
	sent := <-sendDone
	if sent.err != nil {
		t.Fatalf("write publisher media: %v", sent.err)
	}
	videoReceived := uint64(0)
	mediaDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(mediaDeadline) {
		videoReceived = receivedVideo.snapshotResult().PacketsReceived
		if videoReceived > 0 {
			break
		}
		select {
		case err := <-trackErrors:
			t.Fatalf("viewer track error: %v", err)
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			t.Fatalf("viewer media wait canceled: %v", ctx.Err())
		}
	}
	videoSnapshot := receivedVideo.snapshotResult()
	if videoSnapshot.PacketsReceived == 0 {
		t.Fatal("viewer received no video RTP through the TURN relay")
	}

	// Relay proof: the nominated pair on BOTH client PCs must be relay.
	for name, peer := range map[string]*webrtc.PeerConnection{
		"publisher": publisherClient,
		"viewer":    viewerClient,
	} {
		localType, remoteType, diagnostics, ok := sfuRelayPairTypes(peer)
		t.Logf("part3 TURN relay pair: %s %s", name, diagnostics)
		fmt.Fprintf(os.Stderr, "part3 TURN relay pair: %s %s\n", name, diagnostics)
		if !ok {
			t.Fatalf("%s client has no nominated succeeded ICE pair", name)
		}
		if localType != webrtc.ICECandidateTypeRelay {
			t.Fatalf("%s client local candidate type = %s, want relay (%s)", name, localType, diagnostics)
		}
		if remoteType != webrtc.ICECandidateTypeHost {
			t.Fatalf("%s client remote candidate type = %s, want host (%s)", name, remoteType, diagnostics)
		}
	}
	t.Logf("part3 TURN relay proof: video frames sent=%d video packets received=%d",
		sent.counts.videoFrames, videoSnapshot.PacketsReceived)
}

func TestSFUTURNTCPAndTLSConfigFromEnv(t *testing.T) {
	t.Setenv("HAMI_SFU_TURN_USERNAME", "alice")
	t.Setenv("HAMI_SFU_TURN_PASSWORD", "turn-secret")
	t.Setenv("HAMI_SFU_TURN_TCP_LISTEN", "127.0.0.1:3478")
	t.Setenv("HAMI_SFU_TURN_TLS_LISTEN", "127.0.0.1:5349")

	// Missing cert/key must fail closed.
	if _, _, err := sfuTURNConfigFromEnv(); err == nil {
		t.Fatal("expected HAMI_SFU_TURN_TLS_LISTEN without cert/key to fail")
	}

	t.Setenv("HAMI_SFU_TURN_TLS_CERT_FILE", "/tmp/cert.pem")
	t.Setenv("HAMI_SFU_TURN_TLS_KEY_FILE", "/tmp/key.pem")
	cfg, configured, err := sfuTURNConfigFromEnv()
	if err != nil {
		t.Fatalf("sfuTURNConfigFromEnv with TCP/TLS: %v", err)
	}
	if !configured {
		t.Fatal("expected configured=true")
	}
	if cfg.TCPListenAddr != "127.0.0.1:3478" || cfg.TLSListenAddr != "127.0.0.1:5349" {
		t.Fatalf("unexpected TCP/TLS listen addrs: %+v", cfg)
	}
}
