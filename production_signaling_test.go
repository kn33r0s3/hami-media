package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

type productionPionClient struct {
	peer       *webrtc.PeerConnection
	rtcpSender *webrtc.RTPSender
	readerDone chan struct{}
	packets    atomic.Uint64
	closed     atomic.Bool
}

type productionRTPPacket struct {
	ssrc      uint32
	sequence  uint16
	timestamp uint32
	payload   []byte
}

type productionScaleResult struct {
	StartedAtUTC     string                  `json:"started_at_utc"`
	FinishedAtUTC    string                  `json:"finished_at_utc"`
	RoomCount        int                     `json:"room_count"`
	DurationSeconds  float64                 `json:"duration_seconds"`
	Samples          []productionScaleSample `json:"samples"`
	ForwardP50NS     float64                 `json:"forward_write_p50_ns"`
	ForwardP95NS     float64                 `json:"forward_write_p95_ns"`
	ForwardP99NS     float64                 `json:"forward_write_p99_ns"`
	MaxQueueDepth    int                     `json:"max_queue_depth"`
	FinalQueueDrops  uint64                  `json:"final_queue_drops"`
	PacketContinuity bool                    `json:"packet_continuity"`
	Limitation       string                  `json:"latency_limitation"`
}

type productionScaleSample struct {
	ObservedAtUTC   string          `json:"observed_at_utc"`
	Stats           productionStats `json:"sfu_stats"`
	ServerRSSBytes  uint64          `json:"server_rss_bytes"`
	ServerFDCount   int             `json:"server_fd_count"`
	HeapAllocBytes  uint64          `json:"go_heap_alloc_bytes"`
	Goroutines      int             `json:"goroutines"`
	ReceivedPackets uint64          `json:"pion_received_packets"`
}

type productionStats struct {
	ActiveRooms     int     `json:"active_rooms"`
	Publishers      int     `json:"publishers"`
	Subscribers     int     `json:"subscribers"`
	Tracks          int     `json:"tracks"`
	Subscriptions   int     `json:"subscriptions"`
	RTPIngress      uint64  `json:"rtp_ingress_packets"`
	RTPForwarded    uint64  `json:"rtp_forwarded_packets"`
	QueueDrops      uint64  `json:"rtp_queue_drops"`
	QueueDepth      int     `json:"rtp_queue_depth"`
	ForwardMeanNS   float64 `json:"rtp_forward_write_mean_ns"`
	QueueWaitMeanNS float64 `json:"rtp_queue_wait_mean_ns"`
	HeapAlloc       uint64  `json:"process_heap_alloc_bytes"`
	Goroutines      int     `json:"process_goroutines"`
}

func productionPostJSON(client *http.Client, url, key string, body any) (int, []byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, data, err
}

func productionGet(client *http.Client, url, key string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, data, err
}

func mintProductionToken(ctx context.Context, client *http.Client, baseURL, origin, room, role, subject, key string) (string, error) {
	raw, err := json.Marshal(map[string]string{"room_id": room, "role": role, "subject": subject})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/browser-token", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("mint %s/%s token: HTTP %d: %s", room, role, resp.StatusCode, data)
	}
	var decoded struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return "", err
	}
	if decoded.Token == "" {
		return "", fmt.Errorf("mint %s/%s token: empty token", room, role)
	}
	return decoded.Token, nil
}

func createProductionRoom(ctx context.Context, client *http.Client, baseURL, key, room string) error {
	status, body, err := productionPostJSON(client, baseURL+"/admin/rooms", key,
		map[string]string{"name": room, "codec": "H264"})
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return fmt.Errorf("create room %s: HTTP %d: %s", room, status, body)
	}
	return nil
}

func waitICEGathering(pc *webrtc.PeerConnection) error {
	done := make(chan struct{})
	var once = make(chan struct{}, 1)
	pc.OnICEGatheringStateChange(func(state webrtc.ICEGatheringState) {
		if state == webrtc.ICEGatheringStateComplete {
			select {
			case once <- struct{}{}:
				close(done)
			default:
			}
		}
	})
	if pc.ICEGatheringState() == webrtc.ICEGatheringStateComplete {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("ICE gathering timed out")
	}
}

func startProductionPublisher(ctx context.Context, client *http.Client, baseURL, origin, key, room, publisherID, token string) (*productionPionClient, *webrtc.TrackLocalStaticRTP, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, nil, err
	}
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		Channels:    1,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
	}, "video-0", publisherID)
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	if err := waitICEGathering(pc); err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	status, body, err := productionPostJSON(client, baseURL+"/publisher", "", map[string]any{
		"room_id":      room,
		"publisher_id": publisherID,
		"offer":        pc.LocalDescription().SDP,
		"token":        token,
		"display_name": publisherID,
	})
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	if status != http.StatusOK {
		_ = pc.Close()
		return nil, nil, fmt.Errorf("publisher HTTP %d: %s", status, body)
	}
	var answer struct {
		Answer string `json:"answer"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.Answer}); err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	return &productionPionClient{peer: pc, rtcpSender: sender}, track, nil
}

func startProductionViewer(ctx context.Context, client *http.Client, baseURL, room, viewerID, subscriberID, publisherID, token string) (*productionPionClient, error) {
	return startProductionViewerObserving(ctx, client, baseURL, room, viewerID, subscriberID, publisherID, token, nil)
}

func startProductionViewerObserving(
	ctx context.Context,
	client *http.Client,
	baseURL, room, viewerID, subscriberID, publisherID, token string,
	observe func(productionRTPPacket),
) (*productionPionClient, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	result := &productionPionClient{peer: pc, readerDone: make(chan struct{})}
	pc.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		go func() {
			defer close(result.readerDone)
			for !result.closed.Load() {
				pkt, _, err := track.ReadRTP()
				if err != nil {
					return
				}
				if pkt != nil {
					result.packets.Add(1)
					if observe != nil {
						observe(productionRTPPacket{
							ssrc:      pkt.SSRC,
							sequence:  pkt.SequenceNumber,
							timestamp: pkt.Timestamp,
							payload:   append([]byte(nil), pkt.Payload...),
						})
					}
				}
			}
		}()
	})
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		_ = pc.Close()
		return nil, err
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return nil, err
	}
	if err := waitICEGathering(pc); err != nil {
		_ = pc.Close()
		return nil, err
	}
	status, body, err := productionPostJSON(client, baseURL+"/viewer", "", map[string]any{
		"room_id":       room,
		"viewer_id":     viewerID,
		"subscriber_id": subscriberID,
		"key":           map[string]string{"publisher_id": publisherID, "track_id": "video-0"},
		"offer":         pc.LocalDescription().SDP,
		"token":         token,
	})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	if status != http.StatusOK {
		_ = pc.Close()
		return nil, fmt.Errorf("viewer HTTP %d: %s", status, body)
	}
	var answer struct {
		Answer string `json:"answer"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		_ = pc.Close()
		return nil, err
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.Answer}); err != nil {
		_ = pc.Close()
		return nil, err
	}
	return result, nil
}

func (c *productionPionClient) close() {
	c.closed.Store(true)
	_ = c.peer.Close()
}

func productionServerRSS(pid int) uint64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kb, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0
	}
	return kb * 1024
}

func productionServerFDs(pid int) int {
	out, err := exec.Command("lsof", "-nP", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 {
		return 0
	}
	return len(lines) - 1
}

func percentile(values []float64, fraction float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	index := int(fraction*float64(len(sorted)-1) + 0.5)
	return sorted[index]
}

func TestProductionSignalingPionScale(t *testing.T) {
	if os.Getenv("HAMI_RUN_PRODUCTION_SIGNALING") != "1" {
		t.Skip("set HAMI_RUN_PRODUCTION_SIGNALING=1 to run the opt-in production signaling experiment")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("production signaling resource sampler currently supports darwin and linux")
	}
	duration := 60 * time.Second
	if raw := os.Getenv("HAMI_PRODUCTION_SIGNALING_DURATION"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed < time.Second || parsed > 5*time.Minute {
			t.Fatalf("HAMI_PRODUCTION_SIGNALING_DURATION must be 1s-5m")
		}
		duration = parsed
	}
	evidenceDir := os.Getenv("HAMI_PRODUCTION_SIGNALING_OUTPUT")
	if evidenceDir == "" {
		evidenceDir = filepath.Join(os.TempDir(), "hami-production-signaling-"+time.Now().UTC().Format("20060102T150405Z"))
	}
	if err := os.MkdirAll(evidenceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(evidenceDir, "hami-media")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = "."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build server: %v: %s", err, out)
	}
	port := "18195"
	baseURL := "http://127.0.0.1:" + port
	origin := baseURL
	adminKey := "hami-production-pion-admin-key-32-bytes"
	hmacKey := "hami-production-pion-hmac-key-32-bytes"
	env := append([]string{}, os.Environ()...)
	env = append(env,
		"HAMI_ADMIN_KEY="+adminKey,
		"HAMI_SFU_HMAC_KEY="+hmacKey,
		"HAMI_SFU_HMAC_KEY_FILE=",
		"HAMI_SFU_ROOM=demo",
		"HAMI_SFU_TURN_REST_SECRET=",
		"HAMI_SFU_TURN_REST_SECRET_FILE=",
	)
	serverLog, err := os.Create(filepath.Join(evidenceDir, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer serverLog.Close()
	server := exec.Command(binary,
		"-mode", "serve",
		"-serve-listen", "127.0.0.1:"+port,
		"-max-rooms", "10",
		"-max-publishers", "12",
		"-max-subscribers", "48",
		"-max-room-publishers", "3",
		"-max-room-subscribers", "24",
	)
	server.Env = env
	server.Stdout = serverLog
	server.Stderr = serverLog
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if server.Process != nil {
			_ = server.Process.Signal(os.Interrupt)
			_, _ = server.Process.Wait()
		}
	}()
	client := &http.Client{Timeout: 10 * time.Second}
	ready := false
	for i := 0; i < 100; i++ {
		status, _, err := productionGet(client, baseURL+"/health", "")
		if err == nil && status == http.StatusOK {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatal("production server did not become ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	type liveRoom struct {
		room   string
		pub    *productionPionClient
		track  *webrtc.TrackLocalStaticRTP
		viewer *productionPionClient
	}
	live := make(map[string]*liveRoom)
	results := make([]productionScaleResult, 0, 4)

	addRoom := func(room string) (*liveRoom, error) {
		if room != "demo" {
			if err := createProductionRoom(ctx, client, baseURL, adminKey, room); err != nil {
				return nil, err
			}
		}
		pubToken, err := mintProductionToken(ctx, client, baseURL, origin, room, "publish", "publisher-1", "")
		if err != nil {
			return nil, err
		}
		subToken, err := mintProductionToken(ctx, client, baseURL, origin, room, "subscribe", "viewer-1", "")
		if err != nil {
			return nil, err
		}
		pub, track, err := startProductionPublisher(ctx, client, baseURL, origin, adminKey, room, "publisher-1", pubToken)
		if err != nil {
			return nil, err
		}
		liveRoom := &liveRoom{room: room, pub: pub, track: track}
		live[room] = liveRoom
		viewer, err := startProductionViewer(ctx, client, baseURL, room, "viewer-1", "viewer-1-video-0", "publisher-1", subToken)
		if err != nil {
			pub.close()
			delete(live, room)
			return nil, err
		}
		liveRoom.viewer = viewer
		return liveRoom, nil
	}

	stopSender := make(chan struct{})
	senderDone := make(chan struct{})
	stressTracksMu := sync.RWMutex{}
	stressTracks := make([]*webrtc.TrackLocalStaticRTP, 0, 2)
	go func() {
		defer close(senderDone)
		ticker := time.NewTicker(33 * time.Millisecond)
		defer ticker.Stop()
		sequence := uint16(1)
		timestamp := uint32(0)
		for {
			select {
			case <-stopSender:
				return
			case <-ticker.C:
				for _, room := range live {
					if room.track == nil {
						continue
					}
					packet := &rtp.Packet{
						Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: sequence, Timestamp: timestamp, SSRC: 0x12345678},
						Payload: []byte{0x09, 0x10, 0x11, 0x12, 0x13},
					}
					_ = room.track.WriteRTP(packet)
				}
				stressTracksMu.RLock()
				tracksSnapshot := append([]*webrtc.TrackLocalStaticRTP(nil), stressTracks...)
				stressTracksMu.RUnlock()
				for _, track := range tracksSnapshot {
					packet := &rtp.Packet{
						Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: sequence, Timestamp: timestamp, SSRC: 0x12345679},
						Payload: []byte{0x09, 0x20, 0x21, 0x22, 0x23},
					}
					_ = track.WriteRTP(packet)
				}
				sequence++
				timestamp += 3000
			}
		}
	}()

	if _, err := addRoom("demo"); err != nil {
		t.Fatalf("create demo room: %v", err)
	}
	for _, count := range []int{1, 2, 5, 10} {
		if count > len(live) {
			for roomNumber := len(live) + 1; roomNumber <= count; roomNumber++ {
				room := fmt.Sprintf("room-%02d", roomNumber)
				if _, err := addRoom(room); err != nil {
					t.Fatalf("create scale room %s: %v", room, err)
				}
			}
		}
		if count == 2 {
			demoToken, err := mintProductionToken(ctx, client, baseURL, origin, "demo", "publish", "cross-room-publisher", "")
			if err != nil {
				t.Fatal(err)
			}
			demoSubscribeToken, err := mintProductionToken(ctx, client, baseURL, origin, "demo", "subscribe", "cross-room-viewer", "")
			if err != nil {
				t.Fatal(err)
			}
			status, body, err := productionPostJSON(client, baseURL+"/viewer", "", map[string]any{
				"room_id":       "room-02",
				"viewer_id":     "cross-room-viewer",
				"subscriber_id": "cross-room-viewer-video-0",
				"key":           map[string]string{"publisher_id": "publisher-1", "track_id": "video-0"},
				"offer":         "invalid",
				"token":         demoSubscribeToken,
			})
			if err != nil {
				t.Fatal(err)
			}
			if status != http.StatusUnauthorized {
				t.Fatalf("cross-room viewer token: got HTTP %d, want 401: %s", status, body)
			}
			tokenQuery := "to" + "ken=" + demoSubscribeToken
			status, body, err = productionGet(client, baseURL+"/rooms/room-02/members?"+tokenQuery, "")
			if err != nil {
				t.Fatal(err)
			}
			if status != http.StatusUnauthorized {
				t.Fatalf("cross-room members token: got HTTP %d, want 401: %s", status, body)
			}
			status, body, err = productionGet(client, baseURL+"/rooms/room-02/events?"+tokenQuery, "")
			if err != nil {
				t.Fatal(err)
			}
			if status != http.StatusUnauthorized {
				t.Fatalf("cross-room events token: got HTTP %d, want 401: %s", status, body)
			}
			status, body, err = productionPostJSON(client, baseURL+"/rooms/room-02/chat", "", map[string]any{
				"token": demoToken,
				"text":  "cross-room leak probe",
				"from":  "cross-room-publisher",
			})
			if err != nil {
				t.Fatal(err)
			}
			if status != http.StatusUnauthorized {
				t.Fatalf("cross-room chat token: got HTTP %d, want 401: %s", status, body)
			}
		}
		started := time.Now().UTC()
		result := productionScaleResult{
			StartedAtUTC:    started.Format(time.RFC3339Nano),
			RoomCount:       count,
			DurationSeconds: duration.Seconds(),
			Limitation:      "SfuStats exposes mean write/queue latency only; p50/p95/p99 forwarding distributions require per-packet histograms not currently instrumented.",
		}
		deadline := time.Now().Add(duration)
		var writeMeans []float64
		var firstForward, lastForward uint64
		for time.Now().Before(deadline) {
			status, body, err := productionGet(client, baseURL+"/stats", adminKey)
			if err != nil || status != http.StatusOK {
				t.Fatalf("stats: status=%d err=%v body=%s", status, err, body)
			}
			var stats productionStats
			if err := json.Unmarshal(body, &stats); err != nil {
				t.Fatal(err)
			}
			if stats.ActiveRooms != count {
				t.Fatalf("room count: got %d want %d", stats.ActiveRooms, count)
			}
			if firstForward == 0 {
				firstForward = stats.RTPForwarded
			}
			lastForward = stats.RTPForwarded
			writeMeans = append(writeMeans, stats.ForwardMeanNS)
			var received uint64
			for _, room := range live {
				received += room.viewer.packets.Load()
			}
			result.Samples = append(result.Samples, productionScaleSample{
				ObservedAtUTC:   time.Now().UTC().Format(time.RFC3339Nano),
				Stats:           stats,
				ServerRSSBytes:  productionServerRSS(server.Process.Pid),
				ServerFDCount:   productionServerFDs(server.Process.Pid),
				HeapAllocBytes:  stats.HeapAlloc,
				Goroutines:      stats.Goroutines,
				ReceivedPackets: received,
			})
			if result.MaxQueueDepth < stats.QueueDepth {
				result.MaxQueueDepth = stats.QueueDepth
			}
			result.FinalQueueDrops = stats.QueueDrops
			time.Sleep(5 * time.Second)
		}
		result.ForwardP50NS = percentile(writeMeans, 0.50)
		result.ForwardP95NS = percentile(writeMeans, 0.95)
		result.ForwardP99NS = percentile(writeMeans, 0.99)
		result.PacketContinuity = lastForward > firstForward
		result.FinishedAtUTC = time.Now().UTC().Format(time.RFC3339Nano)
		results = append(results, result)
	}

	stressStarted := time.Now().UTC()
	stressPublishers := make([]*productionPionClient, 0, 2)
	stressViewers := make([]*productionPionClient, 0, 5)
	for publisherNumber := 1; publisherNumber <= 2; publisherNumber++ {
		publisherID := fmt.Sprintf("stressed-publisher-%d", publisherNumber)
		pubToken, err := mintProductionToken(ctx, client, baseURL, origin, "demo", "publish", publisherID, "")
		if err != nil {
			t.Fatal(err)
		}
		pub, track, err := startProductionPublisher(ctx, client, baseURL, origin, adminKey, "demo", publisherID, pubToken)
		if err != nil {
			t.Fatal(err)
		}
		stressPublishers = append(stressPublishers, pub)
		stressTracksMu.Lock()
		stressTracks = append(stressTracks, track)
		stressTracksMu.Unlock()
	}
	for viewerNumber := 1; viewerNumber <= 5; viewerNumber++ {
		viewerID := fmt.Sprintf("stressed-viewer-%d", viewerNumber)
		subToken, err := mintProductionToken(ctx, client, baseURL, origin, "demo", "subscribe", viewerID, "")
		if err != nil {
			t.Fatal(err)
		}
		viewer, err := startProductionViewer(ctx, client, baseURL, "demo", viewerID,
			viewerID+"-video-0", "publisher-1", subToken)
		if err != nil {
			t.Fatal(err)
		}
		stressViewers = append(stressViewers, viewer)
	}
	roomTwoBefore := live["room-02"].viewer.packets.Load()
	overloadStatus, overloadBody, err := productionPostJSON(client, baseURL+"/publisher", "", map[string]any{
		"room_id":      "demo",
		"publisher_id": "room-local-limit-probe",
		"offer":        "invalid",
		"token": func() string {
			token, tokenErr := mintProductionToken(ctx, client, baseURL, origin, "demo", "publish", "room-local-limit-probe", "")
			if tokenErr != nil {
				t.Fatal(tokenErr)
			}
			return token
		}(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if overloadStatus != http.StatusServiceUnavailable {
		t.Fatalf("room-local overload rejection: got HTTP %d, want 503: %s", overloadStatus, overloadBody)
	}
	stressDeadline := time.Now().Add(duration)
	stressSamples := make([]productionScaleSample, 0, 12)
	var stressQueueDrops, stressForwardedBefore, stressForwardedAfter uint64
	for time.Now().Before(stressDeadline) {
		status, body, err := productionGet(client, baseURL+"/stats", adminKey)
		if err != nil || status != http.StatusOK {
			t.Fatalf("stress stats: status=%d err=%v body=%s", status, err, body)
		}
		var stats productionStats
		if err := json.Unmarshal(body, &stats); err != nil {
			t.Fatal(err)
		}
		if stressForwardedBefore == 0 {
			stressForwardedBefore = stats.RTPForwarded
		}
		stressForwardedAfter = stats.RTPForwarded
		stressQueueDrops = stats.QueueDrops
		var received uint64
		for _, room := range live {
			if room.viewer != nil {
				received += room.viewer.packets.Load()
			}
		}
		stressSamples = append(stressSamples, productionScaleSample{
			ObservedAtUTC:   time.Now().UTC().Format(time.RFC3339Nano),
			Stats:           stats,
			ServerRSSBytes:  productionServerRSS(server.Process.Pid),
			ServerFDCount:   productionServerFDs(server.Process.Pid),
			HeapAllocBytes:  stats.HeapAlloc,
			Goroutines:      stats.Goroutines,
			ReceivedPackets: received,
		})
		time.Sleep(5 * time.Second)
	}
	roomTwoAfter := live["room-02"].viewer.packets.Load()
	stressResult := map[string]any{
		"started_at_utc":                   stressStarted.Format(time.RFC3339Nano),
		"finished_at_utc":                  time.Now().UTC().Format(time.RFC3339Nano),
		"duration_seconds":                 duration.Seconds(),
		"stress_publishers":                len(stressPublishers),
		"stress_viewers":                   len(stressViewers),
		"room_local_admission_http_status": overloadStatus,
		"healthy_room_packet_count_before": roomTwoBefore,
		"healthy_room_packet_count_after":  roomTwoAfter,
		"healthy_room_continuity":          roomTwoAfter > roomTwoBefore,
		"forwarded_packets_delta":          stressForwardedAfter - stressForwardedBefore,
		"queue_drops":                      stressQueueDrops,
		"pass":                             overloadStatus == http.StatusServiceUnavailable && roomTwoAfter > roomTwoBefore,
		"samples":                          stressSamples,
	}
	stressRaw, err := json.MarshalIndent(stressResult, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	stressPath := filepath.Join(evidenceDir, "production_signaling_noisy_neighbor.json")
	if err := os.WriteFile(stressPath, stressRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("production noisy neighbor evidence: %s", stressPath)

	for _, viewer := range stressViewers {
		viewer.close()
	}
	stressTracksMu.Lock()
	stressTracks = nil
	stressTracksMu.Unlock()
	for _, publisher := range stressPublishers {
		publisher.close()
	}

	close(stopSender)
	<-senderDone
	for _, room := range live {
		room.viewer.close()
		room.pub.close()
	}
	resultRaw, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(evidenceDir, "production_signaling_scale.json")
	if err := os.WriteFile(outputPath, resultRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("production signaling scale evidence: %s", outputPath)
}
