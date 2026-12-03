package hamicore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/h264reader"
	"golang.org/x/net/ipv4"
	"golang.org/x/sys/unix"
)

const directMediaMaxPackets = 200_000

func currentDirectMediaWorkerContract() directMediaWorkerContract {
	return directMediaWorkerContract{
		Schema:                  "hami-media-direct-media-worker/v1",
		Commands:                []string{"direct-media-publish", "direct-media-receive"},
		ReceiverSelfTestCommand: "--self-test",
	}
}

func runDirectMediaWorkerContract(args []string) error {
	return writeDirectMediaWorkerContract(args, os.Stdout)
}

func writeDirectMediaWorkerContract(args []string, output io.Writer) error {
	if len(args) != 0 {
		return errors.New("direct-media-contract takes no arguments")
	}
	return json.NewEncoder(output).Encode(currentDirectMediaWorkerContract())
}

type directMediaPacketRecord struct {
	SequenceNumber uint16 `json:"sequence_number"`
	RTPTimestamp   uint32 `json:"rtp_timestamp"`
	Marker         bool   `json:"marker"`
	DatagramBytes  int    `json:"datagram_bytes"`
	PayloadBytes   int    `json:"payload_bytes"`
	AtUnixNano     int64  `json:"at_unix_nano"`
}

// ProcessUsage is the process-local CPU and peak RSS measurement returned by worker commands.
type ProcessUsage struct {
	PID         int     `json:"pid"`
	UserCPUMS   float64 `json:"user_cpu_ms"`
	SystemCPUMS float64 `json:"system_cpu_ms"`
	MaxRSSBytes uint64  `json:"max_rss_bytes"`
}

type directMediaPublisherResult struct {
	Role                  string                    `json:"role"`
	StartedAt             time.Time                 `json:"started_at_utc"`
	CompletedAt           time.Time                 `json:"completed_at_utc"`
	SourceSHA256          string                    `json:"source_sha256"`
	EncodedStreamSHA256   string                    `json:"encoded_stream_sha256"`
	Frames                uint64                    `json:"frames"`
	Packets               uint64                    `json:"packets"`
	PayloadBytes          uint64                    `json:"payload_bytes"`
	DatagramBytes         uint64                    `json:"datagram_bytes"`
	TransmissionErrors    []string                  `json:"transmission_errors,omitempty"`
	PacketRecords         []directMediaPacketRecord `json:"packet_records"`
	Usage                 ProcessUsage              `json:"process_usage"`
	Interface             string                    `json:"interface"`
	MulticastGroup        string                    `json:"multicast_group"`
	Port                  int                       `json:"port"`
	TTL                   int                       `json:"ttl"`
	PacketizationIdentity string                    `json:"packetization_identity"`
}

type directMediaReceiverResult struct {
	Role                string                    `json:"role"`
	StartedAt           time.Time                 `json:"started_at_utc"`
	CompletedAt         time.Time                 `json:"completed_at_utc"`
	ReceiverID          string                    `json:"receiver_id"`
	Interface           string                    `json:"interface"`
	MulticastGroup      string                    `json:"multicast_group"`
	Port                int                       `json:"port"`
	Packets             uint64                    `json:"packets"`
	PayloadBytes        uint64                    `json:"payload_bytes"`
	DatagramBytes       uint64                    `json:"datagram_bytes"`
	Frames              uint64                    `json:"frames"`
	ReconstructedNals   uint64                    `json:"reconstructed_nals"`
	ReconstructedSHA256 string                    `json:"reconstructed_sha256"`
	ReceiveErrors       []string                  `json:"receive_errors,omitempty"`
	PacketRecords       []directMediaPacketRecord `json:"packet_records"`
	Usage               ProcessUsage              `json:"process_usage"`
}

type directMediaTrackContext struct {
	writer *directMulticastRTPWriter
	codec  webrtc.RTPCodecParameters
}

func (c *directMediaTrackContext) CodecParameters() []webrtc.RTPCodecParameters {
	return []webrtc.RTPCodecParameters{c.codec}
}

func (*directMediaTrackContext) HeaderExtensions() []webrtc.RTPHeaderExtensionParameter {
	return nil
}

func (*directMediaTrackContext) SSRC() webrtc.SSRC { return 0x48414d49 }

func (*directMediaTrackContext) SSRCRetransmission() webrtc.SSRC { return 0 }

func (*directMediaTrackContext) SSRCForwardErrorCorrection() webrtc.SSRC { return 0 }

func (c *directMediaTrackContext) WriteStream() webrtc.TrackLocalWriter { return c.writer }

func (*directMediaTrackContext) ID() string { return "hami-direct-multicast" }

func (*directMediaTrackContext) RTCPReader() interceptor.RTCPReader { return nil }

type directMulticastRTPWriter struct {
	conn   directMulticastPacketConn
	group  *net.UDPAddr
	mu     sync.Mutex
	result directMediaPublisherResult
}

type directMulticastPacketConn interface {
	WriteTo([]byte, *ipv4.ControlMessage, net.Addr) (int, error)
}

func (w *directMulticastRTPWriter) Write(b []byte) (int, error) {
	packet := &rtp.Packet{}
	if err := packet.Unmarshal(b); err != nil {
		return 0, fmt.Errorf("decode outbound RTP: %w", err)
	}
	return w.writeDatagram(b, packet)
}

func (w *directMulticastRTPWriter) WriteRTP(header *rtp.Header, payload []byte) (int, error) {
	packet := &rtp.Packet{Header: *header, Payload: payload}
	return w.writePacket(packet)
}

func (w *directMulticastRTPWriter) writePacket(packet *rtp.Packet) (int, error) {
	raw, err := packet.Marshal()
	if err != nil {
		return 0, fmt.Errorf("marshal outbound RTP: %w", err)
	}
	return w.writeDatagram(raw, packet)
}

func (w *directMulticastRTPWriter) writeDatagram(raw []byte, packet *rtp.Packet) (int, error) {
	at := time.Now().UTC()
	n, err := w.conn.WriteTo(raw, nil, w.group)
	if err != nil {
		w.recordError(err)
		return n, fmt.Errorf("write multicast RTP datagram: %w", err)
	}
	if n != len(raw) {
		shortErr := io.ErrShortWrite
		w.recordError(shortErr)
		return n, shortErr
	}
	w.mu.Lock()
	w.result.Packets++
	w.result.PayloadBytes += uint64(len(packet.Payload))
	w.result.DatagramBytes += uint64(n)
	w.result.PacketRecords = append(w.result.PacketRecords, directMediaPacketRecord{
		SequenceNumber: packet.SequenceNumber,
		RTPTimestamp:   packet.Timestamp,
		Marker:         packet.Marker,
		DatagramBytes:  n,
		PayloadBytes:   len(packet.Payload),
		AtUnixNano:     at.UnixNano(),
	})
	w.mu.Unlock()
	return n, nil
}

func (w *directMulticastRTPWriter) recordError(err error) {
	w.mu.Lock()
	w.result.TransmissionErrors = append(w.result.TransmissionErrors, err.Error())
	w.mu.Unlock()
}

var directMediaWorkerCommandRegistry = map[string]func([]string) error{
	"direct-media-contract": runDirectMediaWorkerContract,
	"direct-media-publish":  runDirectMediaPublisher,
	"direct-media-receive":  runDirectMediaReceiver,
}

// IsDirectMediaWorkerCommand checks the shared worker registry used by Run and the root executable.
func IsDirectMediaWorkerCommand(command string) bool {
	_, ok := directMediaWorkerCommandRegistry[command]
	return ok
}

func runDirectMediaWorkerCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("missing direct-media worker command")
	}
	handler, ok := directMediaWorkerCommandRegistry[args[0]]
	if !ok {
		return fmt.Errorf("unknown direct-media worker command %q", args[0])
	}
	return handler(args[1:])
}

func runDirectMediaPublisher(args []string) error {
	fs := flag.NewFlagSet("direct-media-publish", flag.ContinueOnError)
	source := fs.String("source", "", "raw Annex-B H.264 input")
	frameRate := fs.Float64("frame-rate", 0, "input frames per second")
	ifaceName := fs.String("interface", "", "explicit outbound interface name")
	groupText := fs.String("group", "", "explicit IPv4 multicast group in 239.0.0.0/8")
	port := fs.Int("port", 0, "multicast UDP destination port")
	ttl := fs.Int("ttl", -1, "multicast TTL (must be 1)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("direct-media-publish takes no positional arguments")
	}
	if *source == "" || *frameRate <= 0 || *ifaceName == "" || *groupText == "" || *port < 1024 || *port > 65535 || *ttl != 1 {
		return errors.New("source, positive frame-rate, interface, 239/8 group, port 1024..65535, and TTL 1 are required")
	}
	iface, err := directMulticastInterface(*ifaceName)
	if err != nil {
		return err
	}
	group, err := directMulticastGroup(*groupText, *port)
	if err != nil {
		return err
	}
	sourceBytes, err := os.ReadFile(*source)
	if err != nil {
		return fmt.Errorf("read H.264 source: %w", err)
	}
	sourceHash := sha256.Sum256(sourceBytes)
	frames, err := ReadH264FramesWithFrameRate(bytes.NewReader(sourceBytes), *frameRate)
	if err != nil {
		return fmt.Errorf("parse H.264 source with Hami frame reader: %w", err)
	}
	encodedHash, err := directMediaEncodedStreamHash(frames)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: directInterfaceIPv4(iface), Port: 0})
	if err != nil {
		return fmt.Errorf("open multicast publisher socket on %s: %w", iface.Name, err)
	}
	defer conn.Close()
	packetConn := ipv4.NewPacketConn(conn)
	if err := packetConn.SetMulticastInterface(iface); err != nil {
		return fmt.Errorf("select multicast interface %s: %w", iface.Name, err)
	}
	if err := packetConn.SetMulticastTTL(*ttl); err != nil {
		return fmt.Errorf("set multicast TTL %d: %w", *ttl, err)
	}
	if err := packetConn.SetMulticastLoopback(true); err != nil {
		return fmt.Errorf("enable local multicast loopback: %w", err)
	}
	result := directMediaPublisherResult{
		Role:                  "publisher",
		StartedAt:             time.Now().UTC(),
		SourceSHA256:          hex.EncodeToString(sourceHash[:]),
		EncodedStreamSHA256:   encodedHash,
		Frames:                uint64(len(frames)),
		Interface:             iface.Name,
		MulticastGroup:        group.IP.String(),
		Port:                  *port,
		TTL:                   *ttl,
		PacketizationIdentity: "Pion TrackLocalStaticSample.WriteSample (same H.264 sample packetizer and duration-based RTP timestamp clock as Hami SFU)",
	}
	writer := &directMulticastRTPWriter{
		conn:   packetConn,
		group:  group,
		result: result,
	}
	codec := webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		},
		PayloadType: 96,
	}
	track, err := webrtc.NewTrackLocalStaticSample(codec.RTPCodecCapability, "hami-video", "hami-direct-multicast")
	if err != nil {
		return fmt.Errorf("create H.264 sample track: %w", err)
	}
	if _, err := track.Bind(&directMediaTrackContext{writer: writer, codec: codec}); err != nil {
		return fmt.Errorf("bind H.264 sample track: %w", err)
	}
	defer track.Unbind(&directMediaTrackContext{writer: writer, codec: codec})
	for _, frame := range frames {
		if err := track.WriteSample(frame); err != nil {
			return fmt.Errorf("packetize/transmit H.264 sample: %w", err)
		}
		if err := sleepUntilNextDirectFrame(frame.Duration); err != nil {
			return err
		}
	}
	var usage ProcessUsage
	if err := CollectProcessUsage(&usage); err != nil {
		return err
	}
	writer.mu.Lock()
	result = writer.result
	writer.mu.Unlock()
	result.Usage = usage
	result.CompletedAt = time.Now().UTC()
	if len(result.PacketRecords) > directMediaMaxPackets {
		return fmt.Errorf("publisher packet count %d exceeds evidence bound %d", len(result.PacketRecords), directMediaMaxPackets)
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func runDirectMediaReceiver(args []string) error {
	fs := flag.NewFlagSet("direct-media-receive", flag.ContinueOnError)
	ifaceName := fs.String("interface", "", "explicit multicast interface name")
	groupText := fs.String("group", "", "explicit IPv4 multicast group in 239.0.0.0/8")
	port := fs.Int("port", 0, "multicast UDP destination port")
	receiverID := fs.String("receiver-id", "", "receiver identity")
	recoveredPath := fs.String("recovered", "", "exclusive-created Annex-B output path")
	selfTest := fs.Bool("self-test", false, "validate receiver command dispatch without opening a socket")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("direct-media-receive takes no positional arguments")
	}
	if *selfTest {
		if *ifaceName != "" || *groupText != "" || *port != 0 || *receiverID != "" || *recoveredPath != "" {
			return errors.New("--self-test cannot be combined with network or receiver options")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ready": true, "self_test": true, "command": "direct-media-receive", "network_started": false,
		})
	}
	if *ifaceName == "" || *groupText == "" || *port < 1024 || *port > 65535 || *receiverID == "" || *recoveredPath == "" {
		return errors.New("interface, 239/8 group, port 1024..65535, receiver-id, and recovered output path are required")
	}
	iface, err := directMulticastInterface(*ifaceName)
	if err != nil {
		return err
	}
	group, err := directMulticastGroup(*groupText, *port)
	if err != nil {
		return err
	}
	conn, err := net.ListenMulticastUDP("udp4", iface, group)
	if err != nil {
		return fmt.Errorf("join multicast group %s on %s: %w", group, iface.Name, err)
	}
	if err := conn.SetReadBuffer(4 << 20); err != nil {
		_ = conn.Close()
		return fmt.Errorf("set receiver socket buffer: %w", err)
	}
	defer conn.Close()
	output, err := os.OpenFile(*recoveredPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create recovered Annex-B output: %w", err)
	}
	defer output.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startedAt := time.Now().UTC()
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"ready": true, "receiver_id": *receiverID, "interface": iface.Name, "group": group.IP.String(), "port": *port,
	}); err != nil {
		return fmt.Errorf("announce multicast receiver readiness: %w", err)
	}
	result := directMediaReceiverResult{
		Role:           "receiver",
		StartedAt:      startedAt,
		ReceiverID:     *receiverID,
		Interface:      iface.Name,
		MulticastGroup: group.IP.String(),
		Port:           *port,
	}
	streamHash := sha256.New()
	var writer io.Writer = io.MultiWriter(output, streamHash)
	buf := make([]byte, 65535)
	var fuBuffer []byte
	fuActive := false
	lastSequence := uint16(0)
	haveSequence := false
	for {
		if err := conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
			return fmt.Errorf("set receiver read deadline: %w", err)
		}
		n, _, readErr := conn.ReadFromUDP(buf)
		if readErr != nil {
			if timeout, ok := readErr.(net.Error); ok && timeout.Timeout() {
				if ctx.Err() != nil {
					break
				}
				continue
			}
			if ctx.Err() != nil {
				break
			}
			return fmt.Errorf("read multicast RTP: %w", readErr)
		}
		packet := &rtp.Packet{}
		if err := packet.Unmarshal(buf[:n]); err != nil {
			result.ReceiveErrors = append(result.ReceiveErrors, "invalid RTP datagram: "+err.Error())
			continue
		}
		if len(result.PacketRecords) >= directMediaMaxPackets {
			return fmt.Errorf("receiver packet count exceeds evidence bound %d", directMediaMaxPackets)
		}
		now := time.Now().UTC()
		result.Packets++
		result.PayloadBytes += uint64(len(packet.Payload))
		result.DatagramBytes += uint64(n)
		result.PacketRecords = append(result.PacketRecords, directMediaPacketRecord{
			SequenceNumber: packet.SequenceNumber,
			RTPTimestamp:   packet.Timestamp,
			Marker:         packet.Marker,
			DatagramBytes:  n,
			PayloadBytes:   len(packet.Payload),
			AtUnixNano:     now.UnixNano(),
		})
		if packet.Marker {
			result.Frames++
		}
		if haveSequence && packet.SequenceNumber != lastSequence+1 {
			fuActive = false
			fuBuffer = nil
		}
		lastSequence = packet.SequenceNumber
		haveSequence = true
		if err := writeDirectH264Payload(writer, packet.Payload, &fuBuffer, &fuActive, &result.ReconstructedNals); err != nil {
			result.ReceiveErrors = append(result.ReceiveErrors, err.Error())
		}
	}
	if err := output.Sync(); err != nil {
		return fmt.Errorf("sync reconstructed H.264: %w", err)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("close reconstructed H.264: %w", err)
	}
	if err := CollectProcessUsage(&result.Usage); err != nil {
		return err
	}
	result.CompletedAt = time.Now().UTC()
	if streamHash != nil {
		result.ReconstructedSHA256 = hex.EncodeToString(streamHash.Sum(nil))
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func writeDirectH264Payload(
	dst io.Writer,
	payload []byte,
	fuBuffer *[]byte,
	fuActive *bool,
	nalCount *uint64,
) error {
	if len(payload) == 0 {
		return errors.New("empty H.264 RTP payload")
	}
	nalType := payload[0] & 0x1f
	switch {
	case nalType >= 1 && nalType <= 23:
		*fuActive = false
		if err := writeDirectNAL(dst, payload, nalCount); err != nil {
			return err
		}
	case nalType == 24:
		*fuActive = false
		for offset := 1; offset+2 <= len(payload); {
			size := int(payload[offset])<<8 | int(payload[offset+1])
			offset += 2
			if size == 0 || offset+size > len(payload) {
				return errors.New("malformed H.264 STAP-A payload")
			}
			if err := writeDirectNAL(dst, payload[offset:offset+size], nalCount); err != nil {
				return err
			}
			offset += size
		}
	case nalType == 28:
		if len(payload) < 3 {
			return errors.New("short H.264 FU-A payload")
		}
		fuHeader := payload[1]
		start := fuHeader&0x80 != 0
		end := fuHeader&0x40 != 0
		if start {
			*fuBuffer = []byte{payload[0]&0xe0 | fuHeader&0x1f}
			*fuBuffer = append(*fuBuffer, payload[2:]...)
			*fuActive = true
		} else if *fuActive {
			*fuBuffer = append(*fuBuffer, payload[2:]...)
		} else {
			return errors.New("H.264 FU-A continuation without start fragment")
		}
		if end && *fuActive {
			if err := writeDirectNAL(dst, *fuBuffer, nalCount); err != nil {
				return err
			}
			*fuBuffer = nil
			*fuActive = false
		}
	default:
		return fmt.Errorf("unsupported H.264 RTP packetization type %d", nalType)
	}
	return nil
}

func writeDirectNAL(dst io.Writer, nal []byte, count *uint64) error {
	if len(nal) == 0 {
		return errors.New("empty H.264 NAL unit")
	}
	if _, err := dst.Write([]byte{0, 0, 0, 1}); err != nil {
		return fmt.Errorf("write Annex-B start code: %w", err)
	}
	if _, err := dst.Write(nal); err != nil {
		return fmt.Errorf("write reconstructed H.264 NAL: %w", err)
	}
	(*count)++
	return nil
}

func directMediaEncodedStreamHash(frames []media.Sample) (string, error) {
	digest := sha256.New()
	for frameIndex, frame := range frames {
		reader, err := h264reader.NewReader(bytes.NewReader(frame.Data))
		if err != nil {
			return "", fmt.Errorf("create H.264 reader for frame %d: %w", frameIndex, err)
		}
		for {
			nal, nextErr := reader.NextNAL()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			if nextErr != nil {
				return "", fmt.Errorf("read H.264 NAL in frame %d: %w", frameIndex, nextErr)
			}
			if _, err := digest.Write([]byte{0, 0, 0, 1}); err != nil {
				return "", err
			}
			if _, err := digest.Write(nal.Data); err != nil {
				return "", err
			}
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func sleepUntilNextDirectFrame(duration time.Duration) error {
	if duration <= 0 {
		return errors.New("H.264 sample has non-positive frame duration")
	}
	time.Sleep(duration)
	return nil
}

func directMulticastInterface(name string) (*net.Interface, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, fmt.Errorf("resolve multicast interface %q: %w", name, err)
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
		return nil, fmt.Errorf("interface %s must be up and advertise multicast support", name)
	}
	if len(directInterfaceIPv4(iface)) == 0 {
		return nil, fmt.Errorf("interface %s has no IPv4 address", name)
	}
	return iface, nil
}

func directInterfaceIPv4(iface *net.Interface) net.IP {
	addresses, err := iface.Addrs()
	if err != nil {
		return nil
	}
	for _, address := range addresses {
		ipNet, ok := address.(*net.IPNet)
		if ok && ipNet.IP.To4() != nil {
			return ipNet.IP.To4()
		}
	}
	return nil
}

func directMulticastGroup(group string, port int) (*net.UDPAddr, error) {
	ip := net.ParseIP(group).To4()
	if ip == nil || !ip.IsMulticast() || ip[0] != 239 {
		return nil, fmt.Errorf("multicast group %q must be an IPv4 administratively scoped address in 239.0.0.0/8", group)
	}
	if port < 1024 || port > 65535 {
		return nil, fmt.Errorf("multicast port %d must be in 1024..65535", port)
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}

// CollectProcessUsage fills process-local resource counters for a media worker or SFU proof.
func CollectProcessUsage(usage *ProcessUsage) error {
	var rusage unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &rusage); err != nil {
		return fmt.Errorf("read process resource usage: %w", err)
	}
	usage.PID = os.Getpid()
	usage.UserCPUMS = float64(rusage.Utime.Sec)*1000 + float64(rusage.Utime.Usec)/1000
	usage.SystemCPUMS = float64(rusage.Stime.Sec)*1000 + float64(rusage.Stime.Usec)/1000
	maxRSS := uint64(rusage.Maxrss)
	if runtime.GOOS != "darwin" {
		maxRSS *= 1024
	}
	usage.MaxRSSBytes = maxRSS
	return nil
}
