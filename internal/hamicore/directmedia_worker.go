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
	"strconv"
	"strings"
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
		Transports:              []string{"multicast", "unicast"},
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

type directMediaStringList []string

func (values *directMediaStringList) String() string {
	return strings.Join(*values, ",")
}

func (values *directMediaStringList) Set(value string) error {
	*values = append(*values, value)
	return nil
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
	Transport             string                    `json:"transport"`
	SourceSHA256          string                    `json:"source_sha256"`
	SourceBytes           uint64                    `json:"source_bytes"`
	EncodedStreamSHA256   string                    `json:"encoded_stream_sha256"`
	Frames                uint64                    `json:"frames"`
	FrameRate             float64                   `json:"frame_rate"`
	Packets               uint64                    `json:"packets"`
	PayloadBytes          uint64                    `json:"payload_bytes"`
	DatagramBytes         uint64                    `json:"datagram_bytes"`
	EgressPackets         uint64                    `json:"egress_packets"`
	EgressPayloadBytes    uint64                    `json:"egress_payload_bytes"`
	Destinations          []string                  `json:"destinations,omitempty"`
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
	Transport           string                    `json:"transport"`
	ReceiverID          string                    `json:"receiver_id"`
	Interface           string                    `json:"interface"`
	MulticastGroup      string                    `json:"multicast_group"`
	Port                int                       `json:"port"`
	LocalAddress        string                    `json:"local_address"`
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

func (*directMediaTrackContext) ID() string { return "hami-direct-media" }

func (*directMediaTrackContext) RTCPReader() interceptor.RTCPReader { return nil }

type directMulticastRTPWriter struct {
	conn         directMulticastPacketConn
	group        *net.UDPAddr
	destinations []*net.UDPAddr
	control      *ipv4.ControlMessage
	mu           sync.Mutex
	result       directMediaPublisherResult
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
	destinations := w.destinations
	if len(destinations) == 0 && w.group != nil {
		destinations = []*net.UDPAddr{w.group}
	}
	if len(destinations) == 0 {
		err := errors.New("RTP writer has no destination")
		w.recordError(err)
		return 0, err
	}
	w.mu.Lock()
	w.result.Packets++
	w.result.PayloadBytes += uint64(len(packet.Payload))
	w.result.PacketRecords = append(w.result.PacketRecords, directMediaPacketRecord{
		SequenceNumber: packet.SequenceNumber,
		RTPTimestamp:   packet.Timestamp,
		Marker:         packet.Marker,
		DatagramBytes:  len(raw),
		PayloadBytes:   len(packet.Payload),
		AtUnixNano:     at.UnixNano(),
	})
	w.mu.Unlock()
	for _, destination := range destinations {
		n, err := w.conn.WriteTo(raw, w.control, destination)
		if err != nil {
			if n > 0 {
				w.mu.Lock()
				w.result.DatagramBytes += uint64(n)
				w.mu.Unlock()
			}
			w.recordError(err)
			return n, fmt.Errorf("write RTP datagram to %s: %w", destination, err)
		}
		if n != len(raw) {
			if n > 0 {
				w.mu.Lock()
				w.result.DatagramBytes += uint64(n)
				w.mu.Unlock()
			}
			shortErr := io.ErrShortWrite
			w.recordError(shortErr)
			return n, shortErr
		}
		w.mu.Lock()
		w.result.DatagramBytes += uint64(n)
		w.result.EgressPackets++
		w.result.EgressPayloadBytes += uint64(len(packet.Payload))
		w.mu.Unlock()
	}
	return len(raw), nil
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
	transport := fs.String("transport", "multicast", "delivery transport: multicast or unicast")
	groupText := fs.String("group", "", "explicit IPv4 multicast group in 239.0.0.0/8")
	port := fs.Int("port", 0, "multicast UDP destination port")
	ttl := fs.Int("ttl", -1, "multicast TTL (must be 1)")
	var destinationTexts directMediaStringList
	fs.Var(&destinationTexts, "destination", "private IPv4 unicast receiver IP:port (repeat once per receiver)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("direct-media-publish takes no positional arguments")
	}
	if *source == "" || *frameRate <= 0 || *ifaceName == "" {
		return errors.New("source, positive frame-rate, and interface are required")
	}
	if *transport != "multicast" && *transport != "unicast" {
		return errors.New("transport must be multicast or unicast")
	}
	var (
		iface        *net.Interface
		group        *net.UDPAddr
		destinations []*net.UDPAddr
		err          error
	)
	if *transport == "multicast" {
		if *groupText == "" || *port < 1024 || *port > 65535 || *ttl != 1 || len(destinationTexts) != 0 {
			return errors.New("multicast requires a 239/8 group, port 1024..65535, TTL 1, and no unicast destinations")
		}
		iface, err = directMulticastInterface(*ifaceName)
		if err != nil {
			return err
		}
		group, err = directMulticastGroup(*groupText, *port)
		if err != nil {
			return err
		}
		destinations = []*net.UDPAddr{group}
	} else {
		if *groupText != "" || *port != 0 || *ttl != -1 || len(destinationTexts) == 0 {
			return errors.New("unicast requires one or more --destination IP:port values and does not accept group, port, or TTL")
		}
		if len(destinationTexts) > 10 {
			return errors.New("unicast supports at most 10 destinations per bounded experiment")
		}
		iface, err = directMediaInterface(*ifaceName, false)
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(destinationTexts))
		for _, destinationText := range destinationTexts {
			destination, destinationErr := directMediaUnicastDestination(destinationText)
			if destinationErr != nil {
				return destinationErr
			}
			if !directMediaIPv4SubnetContains(directInterfaceIPv4Net(iface), destination.IP) {
				return fmt.Errorf("unicast destination %s is not on interface %s IPv4 subnet", destination, iface.Name)
			}
			if seen[destination.String()] {
				return fmt.Errorf("duplicate unicast destination %s", destination)
			}
			seen[destination.String()] = true
			if *port == 0 {
				*port = destination.Port
			} else if destination.Port != *port {
				return errors.New("all unicast destinations must use the same UDP port")
			}
			destinations = append(destinations, destination)
		}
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
		return fmt.Errorf("open %s publisher socket on %s: %w", *transport, iface.Name, err)
	}
	defer conn.Close()
	packetConn := ipv4.NewPacketConn(conn)
	if *transport == "multicast" {
		if err := packetConn.SetMulticastInterface(iface); err != nil {
			return fmt.Errorf("select multicast interface %s: %w", iface.Name, err)
		}
		if err := packetConn.SetMulticastTTL(*ttl); err != nil {
			return fmt.Errorf("set multicast TTL %d: %w", *ttl, err)
		}
		if err := packetConn.SetMulticastLoopback(true); err != nil {
			return fmt.Errorf("enable local multicast loopback: %w", err)
		}
	}
	var control *ipv4.ControlMessage
	if *transport == "unicast" {
		control = &ipv4.ControlMessage{IfIndex: iface.Index}
	}
	destinationLabels := make([]string, len(destinations))
	for index, destination := range destinations {
		destinationLabels[index] = destination.String()
	}
	result := directMediaPublisherResult{
		Role:                  "publisher",
		StartedAt:             time.Now().UTC(),
		Transport:             *transport,
		SourceSHA256:          hex.EncodeToString(sourceHash[:]),
		SourceBytes:           uint64(len(sourceBytes)),
		EncodedStreamSHA256:   encodedHash,
		Frames:                uint64(len(frames)),
		FrameRate:             *frameRate,
		Interface:             iface.Name,
		Destinations:          destinationLabels,
		Port:                  *port,
		PacketizationIdentity: "Pion TrackLocalStaticSample.WriteSample (same H.264 sample packetizer and duration-based RTP timestamp clock as Hami SFU)",
	}
	if group != nil {
		result.MulticastGroup = group.IP.String()
		result.TTL = *ttl
	}
	writer := &directMulticastRTPWriter{
		conn:         packetConn,
		group:        group,
		destinations: destinations,
		control:      control,
		result:       result,
	}
	codec := webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		},
		PayloadType: 96,
	}
	track, err := webrtc.NewTrackLocalStaticSample(codec.RTPCodecCapability, "hami-video", "hami-direct-media")
	if err != nil {
		return fmt.Errorf("create H.264 sample track: %w", err)
	}
	if _, err := track.Bind(&directMediaTrackContext{writer: writer, codec: codec}); err != nil {
		return fmt.Errorf("bind H.264 sample track: %w", err)
	}
	defer track.Unbind(&directMediaTrackContext{writer: writer, codec: codec})
	var publishErr error
	for _, frame := range frames {
		if err := track.WriteSample(frame); err != nil {
			publishErr = fmt.Errorf("packetize/transmit H.264 sample: %w", err)
			break
		}
		if err := sleepUntilNextDirectFrame(frame.Duration); err != nil {
			publishErr = err
			break
		}
	}
	var usage ProcessUsage
	if err := CollectProcessUsage(&usage); err != nil {
		publishErr = errors.Join(publishErr, err)
	}
	writer.mu.Lock()
	result = writer.result
	writer.mu.Unlock()
	result.Usage = usage
	result.CompletedAt = time.Now().UTC()
	if len(result.PacketRecords) > directMediaMaxPackets {
		publishErr = errors.Join(publishErr,
			fmt.Errorf("publisher packet count %d exceeds evidence bound %d", len(result.PacketRecords), directMediaMaxPackets))
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return errors.Join(publishErr, err)
	}
	return publishErr
}

func runDirectMediaReceiver(args []string) error {
	fs := flag.NewFlagSet("direct-media-receive", flag.ContinueOnError)
	ifaceName := fs.String("interface", "", "explicit network interface name")
	transport := fs.String("transport", "multicast", "delivery transport: multicast or unicast")
	groupText := fs.String("group", "", "explicit IPv4 multicast group in 239.0.0.0/8")
	port := fs.Int("port", 0, "UDP destination/listen port")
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
		if *transport != "multicast" || *ifaceName != "" || *groupText != "" || *port != 0 ||
			*receiverID != "" || *recoveredPath != "" {
			return errors.New("--self-test cannot be combined with network or receiver options")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ready": true, "self_test": true, "command": "direct-media-receive", "network_started": false,
		})
	}
	if *ifaceName == "" || *port < 1024 || *port > 65535 || *receiverID == "" || *recoveredPath == "" {
		return errors.New("interface, port 1024..65535, receiver-id, and recovered output path are required")
	}
	if *transport != "multicast" && *transport != "unicast" {
		return errors.New("transport must be multicast or unicast")
	}
	var (
		iface *net.Interface
		group *net.UDPAddr
		conn  *net.UDPConn
		err   error
	)
	if *transport == "multicast" {
		if *groupText == "" {
			return errors.New("multicast requires a 239/8 group")
		}
		iface, err = directMulticastInterface(*ifaceName)
		if err != nil {
			return err
		}
		group, err = directMulticastGroup(*groupText, *port)
		if err != nil {
			return err
		}
		conn, err = net.ListenMulticastUDP("udp4", iface, group)
		if err != nil {
			return fmt.Errorf("join multicast group %s on %s: %w", group, iface.Name, err)
		}
	} else {
		if *groupText != "" {
			return errors.New("unicast does not accept a multicast group")
		}
		iface, err = directMediaInterface(*ifaceName, false)
		if err != nil {
			return err
		}
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: directInterfaceIPv4(iface), Port: *port})
		if err != nil {
			return fmt.Errorf("listen for unicast RTP on %s:%d: %w", iface.Name, *port, err)
		}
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
	localAddress := conn.LocalAddr().String()
	readiness := map[string]any{
		"ready": true, "receiver_id": *receiverID, "transport": *transport,
		"interface": iface.Name, "local_address": localAddress, "port": *port,
	}
	if group != nil {
		readiness["group"] = group.IP.String()
	}
	if err := json.NewEncoder(os.Stdout).Encode(readiness); err != nil {
		return fmt.Errorf("announce %s receiver readiness: %w", *transport, err)
	}
	result := directMediaReceiverResult{
		Role:         "receiver",
		StartedAt:    startedAt,
		Transport:    *transport,
		ReceiverID:   *receiverID,
		Interface:    iface.Name,
		LocalAddress: localAddress,
		Port:         *port,
	}
	if group != nil {
		result.MulticastGroup = group.IP.String()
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
			return fmt.Errorf("read %s RTP: %w", *transport, readErr)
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
	return directMediaInterface(name, true)
}

func directMediaInterface(name string, requireMulticast bool) (*net.Interface, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, fmt.Errorf("resolve network interface %q: %w", name, err)
	}
	if iface.Flags&net.FlagUp == 0 {
		return nil, fmt.Errorf("interface %s must be up", name)
	}
	if requireMulticast && iface.Flags&net.FlagMulticast == 0 {
		return nil, fmt.Errorf("interface %s must advertise multicast support", name)
	}
	if len(directInterfaceIPv4(iface)) == 0 {
		return nil, fmt.Errorf("interface %s has no IPv4 address", name)
	}
	return iface, nil
}

func directInterfaceIPv4(iface *net.Interface) net.IP {
	ipNet := directInterfaceIPv4Net(iface)
	if ipNet == nil {
		return nil
	}
	return ipNet.IP.To4()
}

func directInterfaceIPv4Net(iface *net.Interface) *net.IPNet {
	addresses, err := iface.Addrs()
	if err != nil {
		return nil
	}
	for _, address := range addresses {
		ipNet, ok := address.(*net.IPNet)
		if ok && ipNet.IP.To4() != nil {
			return &net.IPNet{IP: ipNet.IP.To4(), Mask: ipNet.Mask}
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

func directMediaUnicastDestination(value string) (*net.UDPAddr, error) {
	host, portText, err := net.SplitHostPort(value)
	if err != nil {
		return nil, fmt.Errorf("unicast destination %q must be an IPv4 IP:port: %w", value, err)
	}
	ip := net.ParseIP(host).To4()
	if strings.Contains(host, ":") || ip == nil ||
		(!ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()) {
		return nil, fmt.Errorf("unicast destination %q must use a private, loopback, or link-local IPv4 address", value)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1024 || port > 65535 {
		return nil, fmt.Errorf("unicast destination %q must use a UDP port in 1024..65535", value)
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}

func directMediaIPv4SubnetContains(subnet *net.IPNet, address net.IP) bool {
	if subnet == nil || !subnet.Contains(address) {
		return false
	}
	network := append(net.IP(nil), subnet.IP.To4()...)
	mask := subnet.Mask
	if len(network) != net.IPv4len || len(mask) != net.IPv4len {
		return false
	}
	broadcast := make(net.IP, net.IPv4len)
	for index := range broadcast {
		network[index] &= mask[index]
		broadcast[index] = network[index] | ^mask[index]
	}
	return !address.Equal(network) && !address.Equal(broadcast)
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
