//go:build unix

// Command linuxcpu is the load generator for scripts/linux-cpu-experiment.py.
//
// It publishes one H.264 clip and subscribes N viewers against either a Hami
// serve process or a LiveKit server. Both servers get the same clip, pacing,
// packetization and viewer code; only signaling differs. Viewers are Pion
// receivers: they verify every payload byte against the source and report
// complete and decodable frames, but they do not decode or render.
//
// The signing secret is read from stdin so that it never appears in a process
// list. Progress markers and one JSON result line go to stdout.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"math/bits"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

const (
	framesPerSecond  = 30
	clockRate        = 90000
	ticksPerFrame    = clockRate / framesPerSecond
	packetMTU        = 1200
	maxFramePackets  = 256
	freezeThreshold  = 200 * time.Millisecond
	settleTime       = 6 * time.Second
	lateFrameGrace   = time.Second
	viewerJoinPacing = 50 * time.Millisecond
	connectTimeout   = 15 * time.Second
	h264Fmtp         = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"
)

// packetPosition says which clip frame and packet a payload belongs to.
type packetPosition struct{ frame, packet int }

// clip is the looped source, packetized once so that payloads repeat exactly.
type clip struct {
	frames   [][][]byte // frame -> packet payloads
	keyframe []bool
	// positions lists every place a payload occurs. Parameter sets and short
	// slice tails repeat, so those also need the RTP timestamp to be placed.
	positions map[uint64][]packetPosition
	bytes     int
}

func payloadHash(payload []byte) uint64 {
	hash := fnv.New64a()
	_, _ = hash.Write(payload)
	return hash.Sum64()
}

// splitPictures groups Annex-B NAL units into pictures. A slice whose
// first_mb_in_slice is 0 starts a picture, so multi-slice pictures stay whole.
func splitPictures(raw []byte) [][][]byte {
	var starts []int
	for i := 0; i+3 < len(raw); i++ {
		if raw[i] == 0 && raw[i+1] == 0 && raw[i+2] == 1 {
			starts = append(starts, i+3)
			i += 2
		}
	}
	var pictures [][][]byte
	var current [][]byte
	hasSlice := false
	for index, start := range starts {
		end := len(raw)
		if index+1 < len(starts) {
			end = starts[index+1] - 3
			for end > start && raw[end-1] == 0 {
				end--
			}
		}
		nal := raw[start:end]
		if len(nal) < 2 {
			continue
		}
		kind := nal[0] & 0x1f
		isSlice := kind == 1 || kind == 5
		if hasSlice && (!isSlice || nal[1]&0x80 != 0) {
			pictures = append(pictures, current)
			current, hasSlice = nil, false
		}
		current = append(current, nal)
		hasSlice = hasSlice || isSlice
	}
	if hasSlice {
		pictures = append(pictures, current)
	}
	return pictures
}

func loadClip(raw []byte) (*clip, error) {
	pictures := splitPictures(raw)
	if len(pictures) == 0 {
		return nil, errors.New("clip has no H.264 pictures")
	}
	source := &clip{positions: make(map[uint64][]packetPosition)}
	payloader := &codecs.H264Payloader{}
	for index, picture := range pictures {
		var accessUnit []byte
		key := false
		for _, nal := range picture {
			accessUnit = append(accessUnit, 0, 0, 0, 1)
			accessUnit = append(accessUnit, nal...)
			key = key || nal[0]&0x1f == 5
		}
		payloads := payloader.Payload(packetMTU-12, accessUnit)
		if len(payloads) == 0 || len(payloads) > maxFramePackets {
			return nil, fmt.Errorf("picture %d has %d packets, want 1-%d", index, len(payloads), maxFramePackets)
		}
		for packet, payload := range payloads {
			hash := payloadHash(payload)
			source.positions[hash] = append(source.positions[hash], packetPosition{frame: index, packet: packet})
			source.bytes += len(payload)
		}
		source.frames = append(source.frames, payloads)
		source.keyframe = append(source.keyframe, key)
	}
	if !source.keyframe[0] {
		return nil, errors.New("clip must start with a keyframe")
	}
	return source, nil
}

// sendLog records when each frame of the endless stream was sent.
type sendLog struct {
	sentAt []atomic.Int64
	last   atomic.Int64
}

// frameNumber maps a clip frame to the most recently sent stream frame.
func (l *sendLog) frameNumber(clipFrame, clipLength int) (int, bool) {
	last := int(l.last.Load())
	number := last - ((last-clipFrame)%clipLength+clipLength)%clipLength
	return number, number >= 0
}

type frameState struct {
	received [maxFramePackets / 64]uint64
	complete int64 // completion time, 0 while incomplete
}

// waitingPacket arrived before the viewer knew how its timestamps map to frames.
type waitingPacket struct {
	payload   []byte
	timestamp uint32
	at        time.Time
	counting  bool
}

type viewer struct {
	mu         sync.Mutex
	aligned    bool
	offset     uint32 // RTP timestamp of stream frame 0, as rewritten by the server
	waiting    []waitingPacket
	peer       *webrtc.PeerConnection
	joinedAt   time.Time
	firstFrame time.Duration
	frames     map[int]*frameState
	bytes      uint64
	packets    uint64
	duplicates uint64
	unknown    uint64
}

func (v *viewer) receive(source *clip, sent *sendLog, packet waitingPacket) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(packet.payload) == 0 {
		return
	}
	places := source.positions[payloadHash(packet.payload)]
	if len(places) == 0 {
		if packet.counting {
			v.unknown++
		}
		return
	}
	if len(places) == 1 { // a payload that occurs once also tells the timestamp offset
		number, ok := sent.frameNumber(places[0].frame, len(source.frames))
		if !ok {
			return
		}
		v.offset, v.aligned = packet.timestamp-uint32(number)*ticksPerFrame, true
	}
	if !v.aligned {
		v.waiting = append(v.waiting, packet)
		return
	}
	for _, earlier := range v.waiting {
		v.place(source, sent, earlier)
	}
	v.waiting = nil
	v.place(source, sent, packet)
}

// place records one packet in the frame that its timestamp names.
func (v *viewer) place(source *clip, sent *sendLog, packet waitingPacket) {
	number := int(int32(packet.timestamp-v.offset)) / ticksPerFrame
	state := v.frames[number]
	found, repeat := false, false
	for _, position := range source.positions[payloadHash(packet.payload)] {
		if number < 0 || number > int(sent.last.Load()) || number%len(source.frames) != position.frame {
			continue
		}
		if state == nil {
			state = &frameState{}
			v.frames[number] = state
		}
		word, bit := position.packet/64, uint64(1)<<(position.packet%64)
		if repeat = state.received[word]&bit != 0; !repeat {
			state.received[word] |= bit
			found = true
			break
		}
	}
	switch {
	case found && packet.counting:
		v.packets++
		v.bytes += uint64(len(packet.payload))
	case repeat && packet.counting:
		v.duplicates++
	case !found && !repeat && packet.counting:
		v.unknown++
	}
	if !found {
		return
	}
	count := 0
	for _, value := range state.received {
		count += bits.OnesCount64(value)
	}
	if clipFrame := number % len(source.frames); count == len(source.frames[clipFrame]) {
		state.complete = packet.at.UnixNano()
		if v.firstFrame == 0 && source.keyframe[clipFrame] {
			v.firstFrame = packet.at.Sub(v.joinedAt)
		}
	}
}

func (v *viewer) read(source *clip, sent *sendLog, track *webrtc.TrackRemote, counting *atomic.Bool) {
	go func() {
		for range 5 {
			_ = v.peer.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(track.SSRC())}})
			time.Sleep(time.Second)
			v.mu.Lock()
			ready := v.firstFrame > 0
			v.mu.Unlock()
			if ready {
				return
			}
		}
	}()
	for {
		packet, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		v.receive(source, sent, waitingPacket{packet.Payload, packet.Timestamp, time.Now(), counting.Load()})
	}
}

type viewerQuality struct {
	complete, decodable, freezes int
	longestGap                   time.Duration
	latencies                    []float64
}

// quality scores stream frames [first, last). A frame is decodable when it and
// every frame back to the previous keyframe arrived complete.
func (v *viewer) quality(source *clip, sent *sendLog, first, last int) viewerQuality {
	v.mu.Lock()
	defer v.mu.Unlock()
	var result viewerQuality
	keyframe := func(number int) bool { return source.keyframe[number%len(source.frames)] }
	arrived := func(number int) bool { return v.frames[number] != nil && v.frames[number].complete != 0 }
	start := first
	for start > 0 && !keyframe(start) {
		start--
	}
	chain := false
	var shownAt int64
	for number := start; number < last; number++ {
		if keyframe(number) {
			chain = true
		}
		chain = chain && arrived(number)
		if number < first {
			continue
		}
		if arrived(number) {
			result.complete++
			result.latencies = append(result.latencies, float64(v.frames[number].complete-sent.sentAt[number].Load())/1e6)
		}
		if !chain {
			continue
		}
		result.decodable++
		at := max(v.frames[number].complete, shownAt)
		if shownAt != 0 {
			gap := time.Duration(at - shownAt)
			result.longestGap = max(result.longestGap, gap)
			if gap > freezeThreshold {
				result.freezes++
			}
		}
		shownAt = at
	}
	return result
}

func percentile(sorted []float64, fraction float64) float64 {
	if len(sorted) == 0 {
		return -1
	}
	return sorted[int(fraction*float64(len(sorted)-1))]
}

func processCPU() time.Duration {
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) != nil {
		return 0
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

func newAPI(loopback bool) (*webrtc.API, error) {
	media := &webrtc.MediaEngine{}
	if err := media.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: clockRate, SDPFmtpLine: h264Fmtp,
			RTCPFeedback: []webrtc.RTCPFeedback{
				{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}, {Type: "goog-remb"},
			},
		},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	registry := &interceptor.Registry{}
	if err := webrtc.ConfigureNack(media, registry); err != nil {
		return nil, err
	}
	if err := webrtc.ConfigureRTCPReports(registry); err != nil {
		return nil, err
	}
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	if loopback {
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(media), webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settings)), nil
}

// publishLoop sends the clip forever at 30 fps and returns the worst pacing slip.
func publishLoop(source *clip, sent *sendLog, track *webrtc.TrackLocalStaticRTP, slip *atomic.Int64, stop <-chan struct{}) {
	started := time.Now()
	sequence := uint16(1)
	for number := 0; number < len(sent.sentAt); number++ {
		due := started.Add(time.Duration(number) * time.Second / framesPerSecond)
		select {
		case <-stop:
			return
		case <-time.After(time.Until(due)):
		}
		now := time.Now()
		if late := int64(now.Sub(due)); late > slip.Load() {
			slip.Store(late)
		}
		payloads := source.frames[number%len(source.frames)]
		sent.sentAt[number].Store(now.UnixNano())
		sent.last.Store(int64(number))
		for index, payload := range payloads {
			_ = track.WriteRTP(&rtp.Packet{
				Header: rtp.Header{
					Version: 2, PayloadType: 102, SequenceNumber: sequence,
					Timestamp: uint32(number) * ticksPerFrame, Marker: index == len(payloads)-1,
				},
				Payload: payload,
			})
			sequence++
		}
	}
}

type options struct {
	server, address, clipPath string
	viewers, seconds          int
	loopback                  bool
}

func run(opts options, secret string) (map[string]any, error) {
	raw, err := os.ReadFile(opts.clipPath)
	if err != nil {
		return nil, err
	}
	source, err := loadClip(raw)
	if err != nil {
		return nil, err
	}
	api, err := newAPI(opts.loopback)
	if err != nil {
		return nil, err
	}
	sent := &sendLog{sentAt: make([]atomic.Int64, framesPerSecond*(opts.seconds+opts.viewers+600))}
	sent.last.Store(-1)
	var counting atomic.Bool
	var slip atomic.Int64
	onTrack := func(v *viewer) func(*webrtc.TrackRemote, *webrtc.RTPReceiver) {
		return func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { v.read(source, sent, track, &counting) }
	}
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: clockRate}, "clip", "linuxcpu")
	if err != nil {
		return nil, err
	}
	var client signaling
	if opts.server == "hami" {
		client = &hamiSignaling{api: api, base: "http://" + opts.address, secret: secret}
	} else {
		client = &liveKitSignaling{api: api, address: opts.address, secret: secret}
	}
	defer client.close()
	if err := client.publish(track); err != nil {
		return nil, fmt.Errorf("publish: %w", err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go publishLoop(source, sent, track, &slip, stop)
	time.Sleep(time.Second)
	viewers := make([]*viewer, opts.viewers)
	joinErrors := make([]error, opts.viewers)
	var joins sync.WaitGroup
	for index := range viewers {
		v := &viewer{frames: make(map[int]*frameState), joinedAt: time.Now()}
		viewers[index] = v
		joins.Go(func() { joinErrors[index] = client.subscribe(fmt.Sprintf("viewer-%d", index), v, onTrack(v)) })
		time.Sleep(viewerJoinPacing)
	}
	joins.Wait()
	if err := errors.Join(joinErrors...); err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	time.Sleep(settleTime)

	slip.Store(0)
	first := int(sent.last.Load()) + 1
	counting.Store(true)
	cpuBefore, startedAt := processCPU(), time.Now()
	fmt.Println("WINDOW_START")
	time.Sleep(time.Duration(opts.seconds) * time.Second)
	counting.Store(false)
	fmt.Println("WINDOW_END")
	elapsed := time.Since(startedAt).Seconds()
	generatorCPU := (processCPU() - cpuBefore).Seconds() / elapsed * 100
	last := first + opts.seconds*framesPerSecond
	time.Sleep(lateFrameGrace)

	result := summarize(source, sent, viewers, first, last, elapsed)
	result["server"], result["viewers"], result["seconds"] = opts.server, opts.viewers, opts.seconds
	result["generator_cpu_pct_core"] = generatorCPU
	result["pacing_slip_ms_max"] = float64(slip.Load()) / 1e6
	for _, v := range viewers {
		if v.peer != nil {
			_ = v.peer.Close()
		}
	}
	return result, nil
}

func summarize(source *clip, sent *sendLog, viewers []*viewer, first, last int, elapsed float64) map[string]any {
	expected := last - first
	minComplete, minDecodable := expected, expected
	complete, decodable, freezes, silent := 0, 0, 0, 0
	var bytes, packets, duplicates, unknown uint64
	var longest time.Duration
	var latencies, joins []float64
	for _, v := range viewers {
		score := v.quality(source, sent, first, last)
		complete, decodable, freezes = complete+score.complete, decodable+score.decodable, freezes+score.freezes
		minComplete, minDecodable = min(minComplete, score.complete), min(minDecodable, score.decodable)
		longest = max(longest, score.longestGap)
		latencies = append(latencies, score.latencies...)
		if score.complete == 0 {
			silent++
		}
		v.mu.Lock()
		bytes, packets, duplicates, unknown = bytes+v.bytes, packets+v.packets, duplicates+v.duplicates, unknown+v.unknown
		if v.firstFrame > 0 {
			joins = append(joins, float64(v.firstFrame.Milliseconds()))
		}
		v.mu.Unlock()
	}
	sort.Float64s(latencies)
	sort.Float64s(joins)
	total := float64(expected * len(viewers))
	return map[string]any{
		"frames_expected_per_viewer": expected, "frames_complete_min": minComplete, "frames_decodable_min": minDecodable,
		"frames_complete_pct": 100 * float64(complete) / total, "frames_decodable_pct": 100 * float64(decodable) / total,
		"silent_viewers": silent, "freezes": freezes, "longest_frame_gap_ms": float64(longest) / 1e6,
		"frame_latency_ms_p50": percentile(latencies, .5), "frame_latency_ms_p95": percentile(latencies, .95),
		"frame_latency_ms_p99":          percentile(latencies, .99),
		"join_to_first_keyframe_ms_p50": percentile(joins, .5), "join_to_first_keyframe_ms_max": percentile(joins, 1),
		"delivered_mbps": float64(bytes) * 8 / elapsed / 1e6, "delivered_packets": packets,
		"duplicate_packets": duplicates, "unknown_payloads": unknown,
		"clip_frames": len(source.frames), "clip_mbps": float64(source.bytes) * 8 * framesPerSecond / float64(len(source.frames)) / 1e6,
	}
}

func main() {
	var opts options
	flag.StringVar(&opts.server, "server", "", "hami or livekit")
	flag.StringVar(&opts.address, "addr", "127.0.0.1:8190", "server signaling host:port")
	flag.StringVar(&opts.clipPath, "clip", "", "raw Annex-B H.264 clip, 30 fps")
	flag.IntVar(&opts.viewers, "viewers", 10, "viewer count")
	flag.IntVar(&opts.seconds, "seconds", 60, "measurement window")
	flag.BoolVar(&opts.loopback, "loopback", false, "use loopback ICE candidates only")
	flag.Parse()
	if (opts.server != "hami" && opts.server != "livekit") || opts.viewers < 1 || opts.seconds < 1 || opts.clipPath == "" {
		flag.Usage()
		os.Exit(2)
	}
	secret, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if secret = strings.TrimSpace(secret); secret == "" {
		fmt.Fprintln(os.Stderr, "linuxcpu: signing secret expected on stdin:", err)
		os.Exit(2)
	}
	result, err := run(opts, secret)
	if err != nil {
		fmt.Fprintln(os.Stderr, "linuxcpu:", err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, "linuxcpu:", err)
		os.Exit(1)
	}
}
