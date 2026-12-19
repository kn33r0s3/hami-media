// Part 4: standalone browser-facing SFU server for streamers and viewers.
//
// -mode=serve starts the SFU on a user-specified TCP address (default
// 127.0.0.1:8080) with token auth from the environment (HAMI_SFU_HMAC_KEY
// or HAMI_SFU_HMAC_KEY_FILE). The browser sends its HMAC token (not the
// process bearer token) in the request body for /publisher and /viewer.
//
// This reuses the same mux, router, and handler code that runM7HSFUServer
// uses, except the listener is opened by this process instead of inherited
// from a parent harness.
//
// New routes added here:
//   POST /publisher/leave   – publisher stops without closing the room
//   POST /browser-token     – loopback-only short-lived browser token minting
//   GET  /rooms/{room}/members – live member list (JSON)
//   GET  /rooms/{room}/events  – Server-Sent Events (publisher-joined, publisher-left, chat)
//   POST /rooms/{room}/chat    – send a chat message (broadcast via SSE)
//   GET  /                     – serves static files from examples/ and sdk/web/

package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kn33r0s3/hami-media/internal/hamicore"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

//go:embed examples sdk/web
var browserAssets embed.FS

const servePeerConnectTimeout = 30 * time.Second
const servePeerDisconnectGrace = 15 * time.Second

// watchServePeerLifecycle removes a browser media endpoint when connection
// establishment stalls, after a terminal PeerConnection state, or after a
// disconnected grace window. A peer that remains New/Connecting cannot hold
// room admission forever; Connected cancels the establishment deadline.
func watchServePeerLifecycle(peer *webrtc.PeerConnection, cleanup func()) {
	watchServePeerLifecycleWithTimeout(peer, servePeerConnectTimeout, servePeerDisconnectGrace, cleanup)
}

// watchServePeerLifecycleWithTimeout keeps the lifecycle policy independently
// testable with short deadlines. Re-entering Connecting after a disconnect
// starts a fresh establishment deadline; Connected cancels both timers.
func watchServePeerLifecycleWithTimeout(
	peer *webrtc.PeerConnection,
	connectTimeout, disconnectGrace time.Duration,
	cleanup func(),
) {
	if peer == nil || cleanup == nil {
		return
	}
	var timerMu sync.Mutex
	var connectTimer, disconnectTimer *time.Timer
	var cleanupOnce sync.Once
	triggerCleanup := func() {
		cleanupOnce.Do(func() {
			go cleanup()
		})
	}
	stopTimer := func(timer **time.Timer) {
		if *timer != nil {
			(*timer).Stop()
			*timer = nil
		}
	}
	startConnectTimer := func() {
		if connectTimeout <= 0 || connectTimer != nil {
			return
		}
		connectTimer = time.AfterFunc(connectTimeout, func() {
			timerMu.Lock()
			connectTimer = nil
			state := peer.ConnectionState()
			timerMu.Unlock()
			if state == webrtc.PeerConnectionStateNew || state == webrtc.PeerConnectionStateConnecting {
				triggerCleanup()
			}
		})
	}
	handleState := func(state webrtc.PeerConnectionState) {
		terminal := false
		timerMu.Lock()
		switch state {
		case webrtc.PeerConnectionStateNew, webrtc.PeerConnectionStateConnecting:
			stopTimer(&disconnectTimer)
			startConnectTimer()
		case webrtc.PeerConnectionStateConnected:
			stopTimer(&connectTimer)
			stopTimer(&disconnectTimer)
		case webrtc.PeerConnectionStateDisconnected:
			stopTimer(&connectTimer)
			if disconnectGrace > 0 && disconnectTimer == nil {
				disconnectTimer = time.AfterFunc(disconnectGrace, func() {
					timerMu.Lock()
					disconnectTimer = nil
					stillDisconnected := peer.ConnectionState() == webrtc.PeerConnectionStateDisconnected
					timerMu.Unlock()
					if stillDisconnected {
						triggerCleanup()
					}
				})
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			stopTimer(&connectTimer)
			stopTimer(&disconnectTimer)
			terminal = true
		}
		timerMu.Unlock()
		if terminal {
			triggerCleanup()
		}
	}
	peer.OnConnectionStateChange(handleState)
	// Cover a state transition that happened immediately before the callback
	// was installed, including a peer already stuck in New/Connecting.
	handleState(peer.ConnectionState())
}

// cleanupServePublisherPeer releases the exact publisher connection that
// failed. The endpoint lock and pointer comparison prevent a delayed callback
// from deleting a newer connection that reused the same publisher identity.
func cleanupServePublisherPeer(
	server *m7hRemoteSFUServer,
	state *serveState,
	roomID, publisherID string,
	peer *webrtc.PeerConnection,
) {
	if server == nil || peer == nil {
		return
	}
	unlockEndpoint := server.lockEndpoint("publisher", publisherID)
	defer unlockEndpoint()
	server.stateOps.RLock()
	defer server.stateOps.RUnlock()

	server.mu.RLock()
	current, exists := server.publishers[publisherID]
	server.mu.RUnlock()
	if !exists || current.peer != peer {
		return
	}
	server.discardFailedPublisher(publisherID)
	if state != nil {
		state.removeMember(roomID, publisherID)
	}
}

// cleanupServeViewerPeer releases one failed subscriber connection and its
// router queues. It checks the router's PeerConnection identity before
// deleting state so a stale callback cannot remove a replacement viewer.
func cleanupServeViewerPeer(
	server *m7hRemoteSFUServer,
	subscriberID string,
	peer *webrtc.PeerConnection,
) {
	if server == nil || server.router == nil || peer == nil {
		return
	}
	unlockEndpoint := server.lockEndpoint("viewer", subscriberID)
	defer unlockEndpoint()
	server.stateOps.RLock()
	defer server.stateOps.RUnlock()

	server.router.mu.RLock()
	current := server.router.viewers[subscriberID]
	matches := current != nil && current.peer == peer
	server.router.mu.RUnlock()
	if !matches {
		return
	}

	server.mu.Lock()
	_, exists := server.viewers[subscriberID]
	if exists {
		delete(server.viewers, subscriberID)
	}
	server.mu.Unlock()
	if !exists {
		return
	}

	// removeViewer also stops per-viewer queues and closes the PeerConnection.
	// Its error may report that Close raced with the remote failure; registry
	// cleanup and admission release are still required.
	_ = server.router.removeViewer(subscriberID)
	if server.admission != nil {
		server.admission.releaseSubscriber()
	}
}

// sseEvent is one event pushed to connected SSE clients.
type sseEvent struct {
	Type string `json:"type"` // publisher-joined, publisher-left, chat
	Data any    `json:"data"`
}

// sseBroker fans out events to connected SSE clients for a room.
type sseBroker struct {
	mu      sync.RWMutex
	clients map[chan sseEvent]struct{}
}

func newSSEBroker() *sseBroker {
	return &sseBroker{clients: make(map[chan sseEvent]struct{})}
}

func (b *sseBroker) subscribe() chan sseEvent {
	ch := make(chan sseEvent, 64)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *sseBroker) unsubscribe(ch chan sseEvent) {
	b.mu.Lock()
	_, exists := b.clients[ch]
	if exists {
		delete(b.clients, ch)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *sseBroker) close() {
	b.mu.Lock()
	for ch := range b.clients {
		delete(b.clients, ch)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *sseBroker) publish(ev sseEvent) {
	// A full per-client queue means the client can no longer be trusted to
	// observe the room event sequence. Evict and close it so EventSource
	// reconnects; serveSSE then replays the room's bounded recent chat and
	// rehydrates current members. Silently dropping a chat event on an open
	// stream would create a permanent gap with no resync signal.
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.clients {
		select {
		case ch <- ev:
		default:
			delete(b.clients, ch)
			close(ch)
		}
	}
}

// publishTo sends only to one currently subscribed SSE client. Holding the
// broker read lock prevents unsubscribe/close from closing the channel while
// an event is being enqueued.
func (b *sseBroker) publishTo(target chan sseEvent, ev sseEvent) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if _, exists := b.clients[target]; !exists {
		return false
	}
	select {
	case target <- ev:
		return true
	default:
		return false
	}
}

// serveState holds per-room state for the browser-facing server.
type serveState struct {
	mu           sync.Mutex
	members      map[serveMemberKey]*serveMember
	brokers      map[string]*sseBroker         // room -> broker
	chat         map[string][]serveChatMessage // room -> last 50 messages
	closedRooms  map[string]bool
	peerPresence map[serveMemberKey]map[chan sseEvent]servePeerPresence
	chatLimiter  *rateLimiter
	joinLimits   *joinRateLimits
	sessions     map[serveMemberKey]string
}

type serveMemberKey struct {
	room string
	id   string
}

type servePeerPresence struct{ canRelay bool }

type servePeerSummary struct {
	ID       string `json:"id"`
	CanRelay bool   `json:"can_relay"`
}

type serveMember struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Room     string            `json:"room"`
	JoinedAt time.Time         `json:"joined_at"`
	Tracks   []serveMediaTrack `json:"tracks"`
}

type serveMediaTrack struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

func publisherMediaTracks(router *sfuRouter, publisherID string) []serveMediaTrack {
	router.mu.RLock()
	defer router.mu.RUnlock()

	byID := make(map[string]serveMediaTrack)
	for key, track := range router.tracks {
		if key.PublisherID != publisherID || track == nil {
			continue
		}
		if track.kind == "audio" || track.kind == "video" {
			byID[key.TrackID] = serveMediaTrack{ID: key.TrackID, Kind: track.kind}
		}
	}

	tracks := make([]serveMediaTrack, 0, len(byID))
	for _, track := range byID {
		tracks = append(tracks, track)
	}
	sort.Slice(tracks, func(i, j int) bool {
		if tracks[i].Kind != tracks[j].Kind {
			return tracks[i].Kind < tracks[j].Kind
		}
		return tracks[i].ID < tracks[j].ID
	})
	return tracks
}

const (
	maxServeChatMessageIDBytes = 256
	maxServeChatDisplayBytes   = 128
)

type serveChatMessage struct {
	ID   string    `json:"id"`
	From string    `json:"from"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

func newServeState() *serveState {
	return &serveState{
		members:      make(map[serveMemberKey]*serveMember),
		brokers:      make(map[string]*sseBroker),
		chat:         make(map[string][]serveChatMessage),
		closedRooms:  make(map[string]bool),
		peerPresence: make(map[serveMemberKey]map[chan sseEvent]servePeerPresence),
		chatLimiter:  newRateLimiter(chatLimitPerIPPerMin, time.Minute),
		joinLimits:   newJoinRateLimits(),
		sessions:     make(map[serveMemberKey]string),
	}
}

func remoteClientIP(remoteAddr string) (string, error) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return "", fmt.Errorf("split remote client address: %w", err)
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return "", fmt.Errorf("parse remote client IP: %w", err)
	}
	return address.WithZone("").Unmap().String(), nil
}

func trustedProxyPrefixes() []netip.Prefix {
	raw := strings.TrimSpace(os.Getenv("HAMI_TRUSTED_PROXY_CIDRS"))
	if raw == "" {
		return nil
	}
	var prefixes []netip.Prefix
	for _, entry := range strings.Split(raw, ",") {
		part := strings.TrimSpace(entry)
		if part == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(part); err == nil {
			prefixes = append(prefixes, prefix)
			continue
		}
		if addr, err := netip.ParseAddr(part); err == nil {
			addr = addr.WithZone("").Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return prefixes
}

func isTrustedProxyAddr(addr netip.Addr, prefixes []netip.Prefix) bool {
	addr = addr.WithZone("").Unmap()
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func remoteClientIPFromRequest(r *http.Request) (string, error) {
	if r == nil {
		return "", errors.New("request is required")
	}
	peerIP, err := remoteClientIP(r.RemoteAddr)
	if err != nil {
		return "", err
	}
	prefixes := trustedProxyPrefixes()
	if len(prefixes) == 0 {
		return peerIP, nil
	}
	peerAddr, err := netip.ParseAddr(peerIP)
	if err != nil || !isTrustedProxyAddr(peerAddr, prefixes) {
		return peerIP, nil
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return peerIP, nil
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		if candidate == "" {
			continue
		}
		addr, err := netip.ParseAddr(candidate)
		if err != nil {
			return peerIP, nil
		}
		addr = addr.WithZone("").Unmap()
		if !isTrustedProxyAddr(addr, prefixes) {
			return addr.String(), nil
		}
	}
	return peerIP, nil
}

func (s *serveState) broker(room string) *sseBroker {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closedRooms[room] {
		return nil
	}
	b, ok := s.brokers[room]
	if !ok {
		b = newSSEBroker()
		s.brokers[room] = b
	}
	return b
}

func (s *serveState) subscribeRoom(room string) (*sseBroker, chan sseEvent, bool) {
	broker, channel, _, ok := s.subscribeRoomWithChat(room)
	return broker, channel, ok
}

// subscribeRoomWithChat snapshots replay history and registers the live
// channel under the same state lock. A chat event therefore belongs to one
// side of the boundary: replay history or the live queue, never both.
func (s *serveState) subscribeRoomWithChat(room string) (*sseBroker, chan sseEvent, []serveChatMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closedRooms[room] {
		return nil, nil, nil, false
	}
	broker := s.brokers[room]
	if broker == nil {
		broker = newSSEBroker()
		s.brokers[room] = broker
	}
	channel := broker.subscribe()
	replay := append([]serveChatMessage(nil), s.chat[room]...)
	return broker, channel, replay, true
}

func (s *serveState) openRoom(room string) {
	s.mu.Lock()
	delete(s.closedRooms, room)
	delete(s.chat, room)
	for key := range s.members {
		if key.room == room {
			delete(s.members, key)
		}
	}
	for key := range s.peerPresence {
		if key.room == room {
			delete(s.peerPresence, key)
		}
	}
	s.mu.Unlock()
}

func (s *serveState) closeRoom(room string) {
	s.mu.Lock()
	s.closedRooms[room] = true
	delete(s.chat, room)
	for key := range s.members {
		if key.room == room {
			delete(s.members, key)
		}
	}
	for key := range s.peerPresence {
		if key.room == room {
			delete(s.peerPresence, key)
		}
	}
	broker := s.brokers[room]
	delete(s.brokers, room)
	s.mu.Unlock()
	if broker != nil {
		broker.close()
	}
}

func (s *serveState) addPeerPresence(room, identity string, channel chan sseEvent, roles []string) {
	if identity == "" || channel == nil {
		return
	}
	canRelay := false
	for _, role := range roles {
		if role == sfuTokenRoleRelay {
			canRelay = true
			break
		}
	}
	s.mu.Lock()
	key := serveMemberKey{room: room, id: identity}
	channels := s.peerPresence[key]
	if channels == nil {
		channels = make(map[chan sseEvent]servePeerPresence)
		s.peerPresence[key] = channels
	}
	channels[channel] = servePeerPresence{canRelay: canRelay}
	s.mu.Unlock()
}

func (s *serveState) removePeerPresence(room, identity string, channel chan sseEvent) {
	if identity == "" || channel == nil {
		return
	}
	s.mu.Lock()
	key := serveMemberKey{room: room, id: identity}
	if channels := s.peerPresence[key]; channels != nil {
		delete(channels, channel)
		if len(channels) == 0 {
			delete(s.peerPresence, key)
		}
	}
	s.mu.Unlock()
}

func (s *serveState) hasPeerPresence(room, identity string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.peerPresence[serveMemberKey{room: room, id: identity}]) > 0
}

func (s *serveState) listPeerPresence(room string) []servePeerSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	peers := make([]servePeerSummary, 0)
	for key, connections := range s.peerPresence {
		if key.room != room || len(connections) == 0 {
			continue
		}
		peer := servePeerSummary{ID: key.id}
		for _, connection := range connections {
			if connection.canRelay {
				peer.CanRelay = true
				break
			}
		}
		peers = append(peers, peer)
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].ID < peers[j].ID })
	return peers
}

// deliverPeerSignal enqueues a signal only on the intended participant's live
// SSE streams. It returns false when the target is offline or every target
// queue is full; callers must not report acceptance in that case.
func (s *serveState) deliverPeerSignal(room, identity string, event sseEvent) bool {
	s.mu.Lock()
	broker := s.brokers[room]
	channels := s.peerPresence[serveMemberKey{room: room, id: identity}]
	clients := make([]chan sseEvent, 0, len(channels))
	for channel := range channels {
		clients = append(clients, channel)
	}
	s.mu.Unlock()

	if broker == nil {
		return false
	}
	for _, channel := range clients {
		if broker.publishTo(channel, event) {
			return true
		}
	}
	return false
}

func (s *serveState) addMember(m *serveMember) {
	s.mu.Lock()
	s.members[serveMemberKey{room: m.Room, id: m.ID}] = m
	s.mu.Unlock()
	if broker := s.broker(m.Room); broker != nil {
		broker.publish(sseEvent{Type: "publisher-joined", Data: m})
	}
}

func (s *serveState) removeMember(room, id string) {
	s.mu.Lock()
	key := serveMemberKey{room: room, id: id}
	m, ok := s.members[key]
	if ok {
		delete(s.members, key)
	}
	s.mu.Unlock()
	if ok {
		if broker := s.broker(m.Room); broker != nil {
			broker.publish(sseEvent{Type: "publisher-left", Data: map[string]string{"id": id}})
		}
	}
}

func (s *serveState) listMembers(room string) []*serveMember {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*serveMember
	for key, m := range s.members {
		if key.room == room {
			out = append(out, m)
		}
	}
	return out
}

func (s *serveState) addChat(room string, msg serveChatMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closedRooms[room] {
		return
	}
	msgs := append(s.chat[room], msg)
	if len(msgs) > 50 {
		msgs = msgs[len(msgs)-50:]
	}
	s.chat[room] = msgs
	if broker := s.brokers[room]; broker != nil {
		// Keep state mutation and queue publication within the same lock used
		// by subscribeRoomWithChat so replay and live delivery cannot overlap.
		broker.publish(sseEvent{Type: "chat", Data: msg})
	}
}

func (s *serveState) recentChat(room string) []serveChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]serveChatMessage(nil), s.chat[room]...)
}

// serveICEConfig is opt-in public ICE configuration for browser serve mode.
// The default stays loopback-only. Public mode requires an advertised
// address and bounded UDP port range so remote peers never receive 127/8.
type serveICEConfig struct {
	advertisedIP net.IP
	portMin      uint16
	portMax      uint16
}

func validateServeICEConfig(config serveICEConfig) error {
	if config.advertisedIP == nil {
		if config.portMin != 0 || config.portMax != 0 {
			return errors.New("public ICE port range requires HAMI_SFU_ICE_PUBLIC_IP")
		}
		return nil
	}
	// IsGlobalUnicast accepts IPv4 private (10/8, 172.16/12, 192.168/16)
	// and IPv6 ULA (fc00::/7) per RFC 4193 by design. Neither is reachable
	// from the public internet, so reject them explicitly alongside loopback
	// and link-local. This becomes load-bearing once IPv6 is supported:
	// fc00::/7 and fe80::/10 would otherwise pass as "public" and silently
	// produce unreachable candidates.
	if !config.advertisedIP.IsGlobalUnicast() ||
		config.advertisedIP.IsLoopback() ||
		config.advertisedIP.IsLinkLocalUnicast() ||
		config.advertisedIP.IsPrivate() {
		return errors.New("public ICE advertised IP must be a globally routable unicast address")
	}
	if config.portMin == 0 || config.portMax < config.portMin {
		return errors.New("public ICE UDP port range is invalid")
	}
	return nil
}

func loadServeICEConfig() (serveICEConfig, error) {
	return loadServeICEConfigForListenAddress("127.0.0.1:8080")
}

// loadServeICEConfigForListenAddress prevents an externally reachable signaling
// listener from silently advertising loopback-only ICE candidates. Public
// listeners must provide the advertised address and bounded UDP media range;
// local loopback development keeps the safe same-machine default.
func loadServeICEConfigForListenAddress(listenAddr string) (serveICEConfig, error) {
	requirePublicICE := !isLoopbackListenAddress(listenAddr)
	if value := strings.TrimSpace(os.Getenv("HAMI_SFU_REQUIRE_PUBLIC_ICE")); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return serveICEConfig{}, fmt.Errorf("HAMI_SFU_REQUIRE_PUBLIC_ICE must be a boolean: %w", err)
		}
		requirePublicICE = requirePublicICE || parsed
	}
	ipText := strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PUBLIC_IP"))
	minText := strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PORT_MIN"))
	maxText := strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PORT_MAX"))
	if ipText == "" && minText == "" && maxText == "" {
		if requirePublicICE {
			return serveICEConfig{}, errors.New("public ICE is required: set HAMI_SFU_ICE_PUBLIC_IP, HAMI_SFU_ICE_PORT_MIN, and HAMI_SFU_ICE_PORT_MAX; loopback-only ICE cannot serve remote clients")
		}
		return serveICEConfig{}, nil
	}
	if ipText == "" || minText == "" || maxText == "" {
		return serveICEConfig{}, errors.New("public ICE needs HAMI_SFU_ICE_PUBLIC_IP, HAMI_SFU_ICE_PORT_MIN, and HAMI_SFU_ICE_PORT_MAX together")
	}
	ip := net.ParseIP(ipText)
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsLoopback() {
		return serveICEConfig{}, errors.New("HAMI_SFU_ICE_PUBLIC_IP must be a valid non-loopback unicast address")
	}
	minPort, err := strconv.ParseUint(minText, 10, 16)
	if err != nil || minPort == 0 {
		return serveICEConfig{}, errors.New("HAMI_SFU_ICE_PORT_MIN must be between 1 and 65535")
	}
	maxPort, err := strconv.ParseUint(maxText, 10, 16)
	if err != nil || maxPort < minPort {
		return serveICEConfig{}, errors.New("HAMI_SFU_ICE_PORT_MAX must be >= HAMI_SFU_ICE_PORT_MIN and <= 65535")
	}
	config := serveICEConfig{advertisedIP: ip, portMin: uint16(minPort), portMax: uint16(maxPort)}
	if err := validateServeICEConfig(config); err != nil {
		return serveICEConfig{}, err
	}
	return config, nil
}

func serveICEPeerNetworkType(advertisedIP net.IP) webrtc.NetworkType {
	// Pick the network type from the advertised address family.
	// IPv4-mapped IPv6 (::ffff:1.2.3.4) parses as 16 bytes but To4()
	// returns non-nil, so it belongs to the IPv4 branch.
	if advertisedIP.To4() == nil {
		return webrtc.NetworkTypeUDP6
	}
	return webrtc.NetworkTypeUDP4
}

func serveICEPeerSettings(config serveICEConfig) (webrtc.SettingEngine, ice.UDPMux, error) {
	if config.advertisedIP == nil {
		return loopbackSettings(false, 0)
	}
	networkType := serveICEPeerNetworkType(config.advertisedIP)
	settings := webrtc.SettingEngine{}
	// Browser peers may signal privacy-preserving mDNS host candidates.
	// QueryOnly resolves remote mDNS candidates while keeping this server's
	// own host candidates as IP addresses.
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)
	settings.SetNetworkTypes([]webrtc.NetworkType{networkType})
	if err := settings.SetEphemeralUDPPortRange(config.portMin, config.portMax); err != nil {
		return webrtc.SettingEngine{}, nil, fmt.Errorf("set public ICE UDP port range: %w", err)
	}
	if err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
		External:        []string{config.advertisedIP.String()},
		AsCandidateType: webrtc.ICECandidateTypeHost,
		Mode:            webrtc.ICEAddressRewriteReplace,
		Networks:        []webrtc.NetworkType{networkType},
	}); err != nil {
		return webrtc.SettingEngine{}, nil, fmt.Errorf("set public ICE address rewrite: %w", err)
	}
	return settings, nil, nil
}

// runServeMode starts the browser-facing SFU on listenAddr.
func runServeMode(
	listenAddr string,
	maxRooms int,
	limits capacityLimits,
	maxRoomPublishers, maxRoomSubscribers int,
) error {
	managedRuntimeControls := os.Getenv("HAMI_ENABLE_MANAGED_OPERATOR_CONTROLS") == "1"
	if value := os.Getenv("HAMI_ENABLE_MANAGED_OPERATOR_CONTROLS"); value != "" && value != "1" {
		return errors.New("HAMI_ENABLE_MANAGED_OPERATOR_CONTROLS must be unset or 1")
	}
	if managedRuntimeControls && !isLoopbackListenAddress(listenAddr) {
		return errors.New("managed runtime controls require an explicit loopback listen address")
	}
	authVerifier, err := loadSFUAuthVerifier()
	if err != nil {
		return fmt.Errorf("load token auth: %w", err)
	}

	shardCount := 1
	server := &m7hRemoteSFUServer{
		auth:                        authVerifier,
		requireAuth:                 true,
		apis:                        make([]*webrtc.API, shardCount),
		muxes:                       make([]ice.UDPMux, 0, shardCount),
		muxByShard:                  make([]ice.UDPMux, shardCount),
		settingsByShard:             make([]webrtc.SettingEngine, shardCount),
		publishers:                  make(map[string]m7hRemotePublisherState, 64),
		viewers:                     make(map[string]viewerEndpoint, 64),
		maxPublishers:               limits.MaxPublishers,
		maxSubscribers:              limits.MaxSubscribers,
		maxRoomPublishers:           maxRoomPublishers,
		maxRoomSubscribers:          maxRoomSubscribers,
		allowManagedRuntimeControls: managedRuntimeControls,
	}

	iceConfig, err := loadServeICEConfigForListenAddress(listenAddr)
	if err != nil {
		return fmt.Errorf("load serve ICE config: %w", err)
	}
	settings, mux, settingsErr := serveICEPeerSettings(iceConfig)
	if settingsErr != nil {
		return fmt.Errorf("configure serve ICE: %w", settingsErr)
	}
	server.settingsByShard[0] = settings
	server.muxByShard[0] = mux
	server.apis[0] = webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	if mux != nil {
		server.muxes = append(server.muxes, mux)
	}

	profile, err := loadProfileConfig("")
	if err != nil {
		return fmt.Errorf("load default room profile: %w", err)
	}
	state := newServeState()
	if err := server.initializeRooms(authVerifier.room, maxRooms, profile); err != nil {
		return fmt.Errorf("initialize room manager: %w", err)
	}
	if server.rooms == nil {
		return errors.New("room manager was not initialized")
	}
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom
	state.openRoom(authVerifier.room)
	defer func() {
		_ = server.closeRooms()
		for _, m := range server.muxes {
			_ = m.Close()
		}
	}()

	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", listenAddr, err)
	}
	defer listener.Close()
	if managedRuntimeControls && !isLoopbackListener(listener.Addr()) {
		return errors.New("managed runtime controls require a loopback listener")
	}

	httpMux := newBrowserServeMux(server, state, authVerifier, isLoopbackListener(listener.Addr()))

	// Add CORS middleware
	handler := corsMiddleware(httpMux)

	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Graceful shutdown on SIGINT/SIGTERM.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Fprintf(os.Stderr, "serve: shutting down...\n")
		_ = shutdownServeHTTP(httpServer, server, 5*time.Second)
	}()

	fmt.Fprintf(os.Stderr, "serve: listening on %s, defaultRoom=%s maxRooms=%d auth=on\n",
		listener.Addr().String(), authVerifier.room, maxRooms)
	if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func shutdownServeHTTP(httpServer *http.Server, server *m7hRemoteSFUServer, timeout time.Duration) error {
	var closeErr error
	if server != nil {
		// Close rooms and SSE brokers first so long-lived event streams return
		// promptly instead of blocking http.Server.Shutdown until timeout.
		closeErr = server.closeRooms()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return errors.Join(closeErr, httpServer.Shutdown(ctx))
}

// newBrowserServeMux extends the one shared SFU route table with browser-only
// endpoints and overrides authentication/signaling where the browser contract differs.
func newBrowserServeMux(server *m7hRemoteSFUServer, state *serveState, authVerifier *sfuAuthVerifier, allowLoopbackBrowserTokens bool) *http.ServeMux {
	handlers := map[string]http.Handler{
		"/": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body><h1>Hami Media Server</h1><ul><li><a href="/examples/streamer.html">Streamer</a></li><li><a href="/examples/viewer.html">Viewer</a></li><li><a href="/health">Health</a></li><li><a href="/stats">Stats</a></li></ul></body></html>`)
		}),
		"/health": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status, code := clusterDHealthStatus(); code != http.StatusOK {
				writeM7HJSON(w, code, map[string]any{"status": status, "failing": clusterDHealthFailing()})
				return
			}
			writeM7HJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		}),
		"/publisher":       serveHandlePublisher(server, state),
		"/publisher/leave": serveHandlePublisherLeave(server, state),
		"/viewer":          serveHandleViewer(server, state),
		"/viewer/leave":    serveHandleViewerLeave(server),
		"/stats":           browserStatsHandler(server),
	}
	return newM7HSFUMux(server, "", m7hSFURouteOverrides{
		handlers: handlers,
		metrics:  browserMetricsHandler(server),
		register: func(mux *http.ServeMux) {
			mux.Handle("/publisher/leave", serveHandlePublisherLeave(server, state))
			mux.Handle("/viewer/leave", serveHandleViewerLeave(server))
			mux.Handle("/browser-token", browserTokenMintHandlerForServer(server, authVerifier, allowLoopbackBrowserTokens))
			if server.allowManagedRuntimeControls {
				mux.Handle("/admin/operator/subscriber-control", server.handleManagedSubscriberControl())
			}
			mux.HandleFunc("/rooms/", func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/rooms/")
				parts := strings.SplitN(path, "/", 2)
				if len(parts) < 2 {
					writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("unknown route"))
					return
				}
				room, action := parts[0], parts[1]
				switch {
				case action == "members" && r.Method == http.MethodGet:
					token := r.URL.Query().Get("token")
					runtime, _, release, err := server.acquireRoomForBrowserToken(token, sfuTokenRoleSubscribe, "", room)
					if err != nil {
						writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired token"))
						return
					}
					defer release()
					present := state.listMembers(room)
					members := make([]*serveMember, 0, len(present))
					for _, member := range present {
						withTracks := *member
						withTracks.Tracks = publisherMediaTracks(runtime.router, member.ID)
						members = append(members, &withTracks)
					}
					writeM7HJSON(w, http.StatusOK, map[string]any{"members": members})
				case action == "peers" && r.Method == http.MethodGet:
					serveHandlePeerList(w, r, server, state, room)
				case action == "events" && r.Method == http.MethodGet:
					token := r.URL.Query().Get("token")
					runtime, _, release, err := server.acquireRoomForBrowserToken(token, sfuTokenRoleSubscribe, "", room)
					if err != nil {
						writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired token"))
						return
					}
					claims, claimsErr := verifyBrowserSFUToken(runtime.auth, token, sfuTokenRoleSubscribe, "")
					release()
					if claimsErr != nil {
						writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired token"))
						return
					}
					serveSSE(w, r, state, room, claims.Subject, claims.Roles)
				case action == "peer-signal" && r.Method == http.MethodPost:
					serveHandlePeerSignal(w, r, server, state, room)
				case action == "chat" && r.Method == http.MethodPost:
					serveHandleChat(w, r, server, state, room)
				default:
					writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("unknown route"))
				}
			})
			assetServer := http.FileServer(http.FS(browserAssets))
			mux.Handle("/examples/", assetServer)
			mux.Handle("/sdk/web/", assetServer)
		},
	})
}

type managedSubscriberControlRequest struct {
	RoomID       string `json:"room_id"`
	SubscriberID string `json:"subscriber_id"`
	QueueLimit   *int   `json:"queue_limit,omitempty"`
	WriteDelayMS *int   `json:"write_delay_ms,omitempty"`
}

func isLoopbackListenAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (server *m7hRemoteSFUServer) handleManagedSubscriberControl() http.HandlerFunc {
	root := server.rootServer()
	return func(w http.ResponseWriter, r *http.Request) {
		if root.admin == nil {
			writeM7HJSONError(w, http.StatusServiceUnavailable, errors.New("managed admin authorization is unavailable"))
			return
		}
		if !root.admin.requireAdmin(w, r) {
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if err != nil || ip == nil || !ip.IsLoopback() {
			writeM7HJSONError(w, http.StatusForbidden, errors.New("managed subscriber controls accept loopback clients only"))
			return
		}
		var request managedSubscriberControlRequest
		switch r.Method {
		case http.MethodGet:
			request.RoomID = r.URL.Query().Get("room_id")
			request.SubscriberID = r.URL.Query().Get("subscriber_id")
		case http.MethodPost:
			if err := decodeM7HJSON(w, r, &request); err != nil {
				writeM7HJSONError(w, http.StatusBadRequest, err)
				return
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("GET or POST required"))
			return
		}
		if strings.TrimSpace(request.RoomID) == "" || strings.TrimSpace(request.SubscriberID) == "" {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("room_id and subscriber_id are required"))
			return
		}
		if request.WriteDelayMS != nil && (*request.WriteDelayMS < 0 || *request.WriteDelayMS > 100) {
			writeM7HJSONError(w, http.StatusBadRequest, errors.New("write_delay_ms must be between 0 and 100"))
			return
		}
		scoped, releaseRoom, err := root.acquireRoom(request.RoomID)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		scoped.stateOps.RLock()
		defer scoped.stateOps.RUnlock()
		scoped.mu.RLock()
		viewer, exists := scoped.viewers[request.SubscriberID]
		scoped.mu.RUnlock()
		if !exists {
			writeM7HJSONError(w, http.StatusNotFound, errors.New("subscriber is not registered"))
			return
		}
		var snapshot sfuRTPForwardingSnapshot
		if request.QueueLimit == nil && request.WriteDelayMS == nil {
			var ok bool
			snapshot, ok = scoped.router.subscriptionRTPForwarding(request.SubscriberID, viewer.key)
			if !ok {
				writeM7HJSONError(w, http.StatusConflict, errors.New("viewer track subscription is not active"))
				return
			}
		} else {
			var delay *time.Duration
			if request.WriteDelayMS != nil {
				value := time.Duration(*request.WriteDelayMS) * time.Millisecond
				delay = &value
			}
			snapshot, err = scoped.router.updateManagedSubscriberControl(request.SubscriberID, viewer.key, request.QueueLimit, delay)
			if err != nil {
				writeM7HJSONError(w, http.StatusBadRequest, err)
				return
			}
		}
		writeM7HJSON(w, http.StatusOK, snapshot)
	}
}

const browserTokenDefaultTTL = 10 * time.Minute

func isLoopbackListener(addr net.Addr) bool {
	tcpAddr, ok := addr.(*net.TCPAddr)
	return ok && tcpAddr.IP.IsLoopback()
}

func browserTokenMintHandler(verifier *sfuAuthVerifier, allowLoopback bool) http.HandlerFunc {
	return browserTokenMintHandlerForServer(nil, verifier, allowLoopback)
}

func browserTokenMintHandlerForServer(server *m7hRemoteSFUServer, verifier *sfuAuthVerifier, allowLoopback bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
			return
		}
		if !allowLoopback || !isLoopbackRemoteAddr(r.RemoteAddr) || !isLoopbackSameOriginRequest(r) {
			writeM7HJSONError(w, http.StatusForbidden, fmt.Errorf("browser tokens can only be minted from this loopback server"))
			return
		}
		if verifier == nil {
			writeM7HJSONError(w, http.StatusServiceUnavailable, errSFUAuthNoKey)
			return
		}

		var request struct {
			RoomID  string `json:"room_id,omitempty"`
			Role    string `json:"role"`
			Subject string `json:"subject"`
		}
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		request.Subject = strings.TrimSpace(request.Subject)
		if request.Subject == "" || len(request.Subject) > 128 {
			writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("subject must be between 1 and 128 characters"))
			return
		}
		if !validSFURole(request.Role) {
			writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("role must be publish or subscribe"))
			return
		}
		if request.RoomID == "" {
			request.RoomID = verifier.room
		}
		if server != nil {
			_, releaseRoom, err := server.acquireRoom(request.RoomID)
			if err != nil {
				writeRoomScopeError(w, err)
				return
			}
			releaseRoom()
		} else if request.RoomID != verifier.room {
			writeM7HJSONError(w, http.StatusNotFound, errSFURoomNotFound)
			return
		}
		token, err := mintBrowserSFUTokenForRoom(verifier, request.RoomID, request.Subject, request.Role, browserTokenDefaultTTL)
		if err != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, fmt.Errorf("mint browser token: %w", err))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeM7HJSON(w, http.StatusOK, map[string]string{"token": token})
	}
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackSameOriginRequest(r *http.Request) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil ||
		(origin.Scheme != "http" && origin.Scheme != "https") ||
		origin.Host == "" ||
		!strings.EqualFold(origin.Host, r.Host) ||
		origin.User != nil ||
		origin.Path != "" ||
		origin.RawQuery != "" ||
		origin.Fragment != "" {
		return false
	}
	host := origin.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func browserStatsHandler(server *m7hRemoteSFUServer) http.HandlerFunc {
	root := server.rootServer()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeM7HJSONError(w, http.StatusMethodNotAllowed, errors.New("GET required"))
			return
		}
		stats := root.statsSnapshot()
		if root.admin == nil || !root.admin.adminAuth(r) {
			stats.Rooms = nil
			stats.ReceiverFeedback = nil
		}
		writeM7HJSON(w, http.StatusOK, stats)
	}
}

func browserMetricsHandler(server *m7hRemoteSFUServer) http.Handler {
	root := server.rootServer()
	metrics := root.metricsHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if root.admin == nil {
			writeM7HJSONError(w, http.StatusServiceUnavailable, errors.New("admin authentication is unavailable"))
			return
		}
		if !root.admin.requireAdmin(w, r) {
			return
		}
		metrics.ServeHTTP(w, r)
	})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func acquireRateLimitedBrowserRoom(
	w http.ResponseWriter,
	r *http.Request,
	server *m7hRemoteSFUServer,
	state *serveState,
	token, role, identity, requestedRoom string,
) (*m7hRemoteSFUServer, string, func(), bool) {
	claims, err := server.verifyBrowserToken(token, role, identity, requestedRoom)
	if err != nil {
		writeRoomScopeError(w, err)
		return nil, "", nil, false
	}
	if claims == nil {
		writeRoomScopeError(w, errSFUAuthNoKey)
		return nil, "", nil, false
	}
	ip, err := remoteClientIPFromRequest(r)
	if err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, errors.New("invalid remote client address"))
		return nil, "", nil, false
	}
	if err := state.joinLimits.allowJoin(ip, claims.Subject, time.Now()); err != nil {
		writeM7HJSONError(w, http.StatusTooManyRequests, err)
		return nil, "", nil, false
	}
	scoped, release, err := server.acquireRoom(claims.Room)
	if err != nil {
		writeRoomScopeError(w, err)
		return nil, "", nil, false
	}
	return scoped, claims.Room, release, true
}

// serveHandlePublisher handles POST /publisher for browser clients.
// Auth is via HMAC token in the JSON body (not bearer header).
func serveHandlePublisher(server *m7hRemoteSFUServer, state *serveState) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
			return
		}
		var request struct {
			RoomID      string   `json:"room_id,omitempty"`
			PublisherID string   `json:"publisher_id"`
			Offer       string   `json:"offer"`
			Renditions  []string `json:"renditions,omitempty"`
			Token       string   `json:"token"`
			DisplayName string   `json:"display_name"`
			SessionID   string   `json:"session_id,omitempty"`
		}
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if request.PublisherID == "" || request.Offer == "" {
			writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("publisher_id and offer are required"))
			return
		}
		if err := validateSDPSize(request.Offer); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		scoped, roomID, releaseRoom, ok := acquireRateLimitedBrowserRoom(
			w, r, root, state, request.Token, sfuTokenRolePublish, request.PublisherID, request.RoomID,
		)
		if !ok {
			return
		}
		defer releaseRoom()
		server := scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		unlockEndpoint := server.lockEndpoint("publisher", request.PublisherID)
		defer unlockEndpoint()
		// Replace-fencing: the same authenticated identity publishing again
		// (second device, reconnect after a stale session) evicts the old
		// connection instead of trapping the human behind a 409. Pointer
		// checks in cleanupServePublisherPeer fence the old peer's delayed
		// callbacks from deleting this replacement.
		server.mu.RLock()
		_, publisherExists := server.publishers[request.PublisherID]
		server.mu.RUnlock()
		if publisherExists {
			for _, key := range server.router.trackKeysForPublisher(request.PublisherID) {
				_ = server.router.unregisterTrack(key)
			}
			_ = server.router.unregisterPublisher(request.PublisherID)
			server.mu.Lock()
			if old, exists := server.publishers[request.PublisherID]; exists {
				if old.peer != nil {
					_ = old.peer.Close()
				}
				delete(server.publishers, request.PublisherID)
				server.admission.releasePublisher()
			}
			server.router.mu.Lock()
			delete(server.router.m7hPublisherReceiveStats, request.PublisherID)
			server.router.mu.Unlock()
			server.mu.Unlock()
			state.removeMember(roomID, request.PublisherID)
		}
		server.mu.Lock()
		if server.publisherLimitReached() {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("publisher limit reached"))
			return
		}
		if !server.admission.reservePublisher() {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("process publisher limit reached"))
			return
		}
		shard := server.nextPublisherShard % len(server.apis)
		server.nextPublisherShard++
		server.publishers[request.PublisherID] = m7hRemotePublisherState{shard: shard}
		receiveStats := &m7hPublisherReceiveStats{publisherID: request.PublisherID}
		server.mu.Unlock()
		server.router.mu.Lock()
		server.router.m7hPublisherReceiveStats[request.PublisherID] = receiveStats
		server.router.mu.Unlock()
		peer, err := server.router.registerPublisher(server.apis[shard], request.PublisherID)
		if err != nil {
			server.discardFailedPublisher(request.PublisherID)
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if err := server.router.setPublisherRenditions(request.PublisherID, request.Renditions); err != nil {
			server.discardFailedPublisher(request.PublisherID)
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		server.mu.Lock()
		ps := server.publishers[request.PublisherID]
		ps.peer = peer
		server.publishers[request.PublisherID] = ps
		server.mu.Unlock()
		answer, err := answerM7HRemoteOffer(r.Context(), peer, request.Offer)
		if err != nil {
			server.discardFailedPublisher(request.PublisherID)
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		// Add member to presence list.
		name := request.DisplayName
		if name == "" {
			name = request.PublisherID
		}
		state.addMember(&serveMember{
			ID:       request.PublisherID,
			Name:     name,
			Room:     roomID,
			JoinedAt: time.Now(),
			Tracks:   []serveMediaTrack{},
		})
		if request.SessionID != "" {
			state.mu.Lock()
			state.sessions[serveMemberKey{room: roomID, id: request.PublisherID}] = request.SessionID
			state.mu.Unlock()
		}
		watchServePeerLifecycle(peer, func() {
			cleanupServePublisherPeer(server, state, roomID, request.PublisherID, peer)
		})
		writeM7HJSON(w, http.StatusOK, m7hRemoteSDPResponse{Answer: answer})
	}
}

// serveHandlePublisherLeave handles POST /publisher/leave for browser clients (S7).
func serveHandlePublisherLeave(server *m7hRemoteSFUServer, state *serveState) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
			return
		}
		var request struct {
			RoomID      string `json:"room_id,omitempty"`
			PublisherID string `json:"publisher_id"`
			Token       string `json:"token"`
			SessionID   string `json:"session_id,omitempty"`
		}
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if request.PublisherID == "" {
			writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("publisher_id is required"))
			return
		}
		scoped, roomID, releaseRoom, err := root.acquireRoomForBrowserToken(
			request.Token, sfuTokenRolePublish, request.PublisherID, request.RoomID,
		)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server := scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		unlockEndpoint := server.lockEndpoint("publisher", request.PublisherID)
		defer unlockEndpoint()
		// Session fencing: a displaced old session's leave must not evict
		// the replacement publisher with the same identity.
		if request.SessionID != "" {
			state.mu.Lock()
			current := state.sessions[serveMemberKey{room: roomID, id: request.PublisherID}]
			state.mu.Unlock()
			if current != "" && current != request.SessionID {
				writeM7HJSON(w, http.StatusOK, map[string]string{"left": request.PublisherID, "fenced": "stale-session"})
				return
			}
		}
		// Remove publisher tracks from all viewers.
		for _, key := range server.router.trackKeysForPublisher(request.PublisherID) {
			_ = server.router.unregisterTrack(key)
		}
		_ = server.router.unregisterPublisher(request.PublisherID)
		server.mu.Lock()
		pstate, exists := server.publishers[request.PublisherID]
		if exists {
			if pstate.peer != nil {
				_ = pstate.peer.Close()
			}
			delete(server.publishers, request.PublisherID)
		}
		server.router.mu.Lock()
		delete(server.router.m7hPublisherReceiveStats, request.PublisherID)
		server.router.mu.Unlock()
		server.mu.Unlock()
		if exists {
			server.admission.releasePublisher()
		}
		state.removeMember(roomID, request.PublisherID)
		writeM7HJSON(w, http.StatusOK, map[string]string{"left": request.PublisherID})
	}
}

// serveHandleViewer handles POST /viewer for browser clients.
func serveHandleViewer(server *m7hRemoteSFUServer, state *serveState) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
			return
		}
		var request m7hRemoteViewerRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		subscriberID := request.subscriberID()
		requestKeys, err := request.trackKeys()
		if err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(request.ViewerID) == "" || subscriberID == "" || request.Offer == "" {
			writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("viewer_id, key or keys (publisher_id, track_id), and offer are required"))
			return
		}
		if err := validateSDPSize(request.Offer); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		scoped, _, releaseRoom, ok := acquireRateLimitedBrowserRoom(
			w, r, root, state, request.Token, sfuTokenRoleSubscribe, request.ViewerID, request.RoomID,
		)
		if !ok {
			return
		}
		defer releaseRoom()
		server := scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		unlockEndpoint := server.lockEndpoint("viewer", subscriberID)
		defer unlockEndpoint()
		// Replace-fencing for viewers, same human rule as publishers:
		// a reconnecting viewer evicts its stale subscription.
		server.mu.RLock()
		_, viewerExists := server.viewers[subscriberID]
		server.mu.RUnlock()
		if viewerExists {
			server.mu.Lock()
			if _, exists := server.viewers[subscriberID]; exists {
				delete(server.viewers, subscriberID)
				server.admission.releaseSubscriber()
			}
			server.mu.Unlock()
			_ = server.router.removeViewer(subscriberID)
		}
		server.mu.Lock()
		if server.subscriberLimitReached() {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("subscriber limit reached"))
			return
		}
		if !server.admission.reserveSubscriber() {
			server.mu.Unlock()
			writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("process subscriber limit reached"))
			return
		}
		server.viewers[subscriberID] = viewerEndpoint{
			id:       subscriberID,
			viewerID: request.ViewerID,
		}
		server.mu.Unlock()
		committed := false
		defer func() {
			if committed {
				return
			}
			server.mu.Lock()
			delete(server.viewers, subscriberID)
			server.mu.Unlock()
			server.admission.releaseSubscriber()
		}()
		selectedKeys := make([]sfuTrackKey, 0, len(requestKeys))
		var renditionDecision *hamicore.VideoRenditionSelection
		for _, key := range requestKeys {
			selectedKey, decision, waitErr := server.router.waitForPreferredRendition(r.Context(), key)
			if waitErr != nil {
				writeM7HJSONError(w, http.StatusRequestTimeout, waitErr)
				return
			}
			selectedKeys = append(selectedKeys, selectedKey)
			if decision != nil {
				renditionDecision = decision
			}
		}
		request.Key = preferredViewerResponseTrackKey(server.router, selectedKeys)
		server.mu.RLock()
		publisher, exists := server.publishers[selectedKeys[0].PublisherID]
		server.mu.RUnlock()
		if !exists {
			writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("publisher %s is not registered", request.Key.PublisherID))
			return
		}
		for _, key := range selectedKeys {
			server.mu.RLock()
			_, exists = server.publishers[key.PublisherID]
			server.mu.RUnlock()
			if !exists {
				writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("publisher %s is not registered", key.PublisherID))
				return
			}
		}
		routerPeerAPI := server.apis[publisher.shard]
		serverPeer, err := routerPeerAPI.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, err)
			return
		}
		if err := server.router.registerViewer(subscriberID, serverPeer); err != nil {
			_ = serverPeer.Close()
			writeM7HJSONError(w, http.StatusConflict, err)
			return
		}
		for _, key := range selectedKeys {
			if err := server.router.authorizeSubscription(subscriberID, key); err != nil {
				_ = server.router.removeViewer(subscriberID)
				writeM7HJSONError(w, http.StatusInternalServerError, err)
				return
			}
		}
		subscribedKeys := make([]sfuTrackKey, 0, len(selectedKeys))
		for _, key := range selectedKeys {
			if err := server.router.subscribe(subscriberID, key); err != nil {
				for _, subscribed := range subscribedKeys {
					_ = server.router.unsubscribe(subscriberID, subscribed)
				}
				_ = server.router.removeViewer(subscriberID)
				writeM7HJSONError(w, http.StatusInternalServerError, err)
				return
			}
			subscribedKeys = append(subscribedKeys, key)
		}
		cleanupSubscriptions := func() {
			for _, key := range subscribedKeys {
				_ = server.router.unsubscribe(subscriberID, key)
			}
			_ = server.router.removeViewer(subscriberID)
		}
		if request.Switching {
			if err := server.router.requestViewerRenditionRecovery(subscriberID, selectedKeys); err != nil {
				cleanupSubscriptions()
				writeM7HJSONError(w, http.StatusInternalServerError, err)
				return
			}
		}
		answer, err := answerM7HRemoteOffer(r.Context(), serverPeer, request.Offer)
		if err != nil {
			cleanupSubscriptions()
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		server.mu.Lock()
		server.viewers[subscriberID] = viewerEndpoint{
			id:       subscriberID,
			viewerID: request.ViewerID,
			key:      request.Key,
			keys:     append([]sfuTrackKey(nil), subscribedKeys...),
		}
		server.mu.Unlock()
		committed = true
		server.router.mu.RLock()
		if viewer := server.router.viewers[subscriberID]; viewer != nil {
			for _, subscription := range viewer.subscriptions {
				subscription.setOnSlowViewerDrop(func() {
					cleanupServeViewerPeer(server, subscriberID, serverPeer)
				})
			}
		}
		server.router.mu.RUnlock()
		watchServePeerLifecycle(serverPeer, func() {
			cleanupServeViewerPeer(server, subscriberID, serverPeer)
		})
		writeM7HJSON(w, http.StatusOK, m7hRemoteSDPResponse{
			Answer:            answer,
			Layer:             responseRenditionLayer(request.Key.Layer),
			RenditionDecision: renditionDecision,
		})
	}
}

func preferredViewerResponseTrackKey(router *sfuRouter, keys []sfuTrackKey) sfuTrackKey {
	if len(keys) == 0 {
		return sfuTrackKey{}
	}
	router.mu.RLock()
	defer router.mu.RUnlock()
	for _, key := range keys {
		if source := router.tracks[key]; source != nil && source.kind == "video" {
			return key
		}
	}
	return keys[0]
}

func (r *sfuRouter) requestViewerRenditionRecovery(subscriberID string, keys []sfuTrackKey) error {
	r.mu.RLock()
	viewer := r.viewers[subscriberID]
	if viewer == nil {
		r.mu.RUnlock()
		return errors.New("rendition switch viewer is missing")
	}
	subscriptions := make([]*sfuSubscription, 0, len(keys))
	for _, key := range keys {
		subscription := viewer.subscriptions[key]
		if subscription == nil {
			r.mu.RUnlock()
			return errors.New("rendition switch subscription is missing")
		}
		subscriptions = append(subscriptions, subscription)
	}
	r.mu.RUnlock()

	for _, subscription := range subscriptions {
		subscription.markNeedsKeyframe()
		r.requestRecoveryKeyframe(subscription)
	}
	return nil
}

type serveViewerLeaveRequest struct {
	RoomID       string `json:"room_id,omitempty"`
	ViewerID     string `json:"viewer_id"`
	SubscriberID string `json:"subscriber_id"`
	Token        string `json:"token"`
}

func serveHandleViewerLeave(server *m7hRemoteSFUServer) http.HandlerFunc {
	root := server
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
			return
		}
		var request serveViewerLeaveRequest
		if err := decodeM7HJSON(w, r, &request); err != nil {
			writeM7HJSONError(w, http.StatusBadRequest, err)
			return
		}
		request.ViewerID = strings.TrimSpace(request.ViewerID)
		request.SubscriberID = strings.TrimSpace(request.SubscriberID)
		if request.SubscriberID == "" {
			request.SubscriberID = request.ViewerID
		}
		if request.ViewerID == "" || request.SubscriberID == "" {
			writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("viewer_id and subscriber_id are required"))
			return
		}
		scoped, _, releaseRoom, err := root.acquireRoomForBrowserToken(
			request.Token, sfuTokenRoleSubscribe, request.ViewerID, request.RoomID,
		)
		if err != nil {
			writeRoomScopeError(w, err)
			return
		}
		defer releaseRoom()
		server := scoped
		server.stateOps.RLock()
		defer server.stateOps.RUnlock()
		unlockEndpoint := server.lockEndpoint("viewer", request.SubscriberID)
		defer unlockEndpoint()

		server.mu.RLock()
		viewer, exists := server.viewers[request.SubscriberID]
		server.mu.RUnlock()
		if !exists {
			writeM7HJSON(w, http.StatusOK, map[string]bool{"left": false})
			return
		}
		if viewer.viewerID != request.ViewerID {
			writeM7HJSONError(w, http.StatusForbidden, fmt.Errorf("viewer does not own subscriber %q", request.SubscriberID))
			return
		}
		if err := server.router.removeViewer(request.SubscriberID); err != nil {
			writeM7HJSONError(w, http.StatusInternalServerError, fmt.Errorf("remove viewer subscription: %w", err))
			return
		}
		server.mu.Lock()
		removed := false
		if current, exists := server.viewers[request.SubscriberID]; exists && current.viewerID == request.ViewerID {
			delete(server.viewers, request.SubscriberID)
			removed = true
		}
		server.mu.Unlock()
		if removed {
			server.admission.releaseSubscriber()
		}
		writeM7HJSON(w, http.StatusOK, map[string]bool{"left": true})
	}
}

// serveSSE streams Server-Sent Events for a room.
func serveSSE(w http.ResponseWriter, r *http.Request, state *serveState, room, subject string, roles []string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeM7HJSONError(w, http.StatusInternalServerError, fmt.Errorf("streaming unsupported"))
		return
	}
	broker, ch, replay, ok := state.subscribeRoomWithChat(room)
	if !ok {
		writeM7HJSONError(w, http.StatusNotFound, fmt.Errorf("room %q does not exist", room))
		return
	}
	defer broker.unsubscribe(ch)
	state.addPeerPresence(room, subject, ch, roles)
	defer state.removePeerPresence(room, subject, ch)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Replay is captured atomically with the live subscription above.
	for _, msg := range replay {
		data, _ := json.Marshal(msg)
		fmt.Fprintf(w, "event: chat\ndata: %s\n\n", data)
	}
	flusher.Flush()

	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !sseEventVisibleToSubject(ev, subject) {
				continue
			}
			data, _ := json.Marshal(ev.Data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// serveHandleChat handles POST /rooms/{room}/chat.
func serveHandleChat(w http.ResponseWriter, r *http.Request, server *m7hRemoteSFUServer, state *serveState, room string) {
	if r.Method != http.MethodPost {
		writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
		return
	}
	var request struct {
		ID    string `json:"id"`
		Token string `json:"token"`
		Text  string `json:"text"`
		From  string `json:"from"`
	}
	if err := decodeM7HJSON(w, r, &request); err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, err)
		return
	}

	// Either publish or subscribe token is acceptable for chat. The sender
	// label is display text, not the token identity.
	_, _, release, err := server.acquireRoomForBrowserToken(request.Token, sfuTokenRolePublish, "", room)
	allowedRole := sfuTokenRolePublish
	if err != nil {
		var subscribeErr error
		_, _, release, subscribeErr = server.acquireRoomForBrowserToken(request.Token, sfuTokenRoleSubscribe, "", room)
		if subscribeErr != nil {
			writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired token"))
			return
		}
		allowedRole = sfuTokenRoleSubscribe
	}
	defer release()

	request.ID = strings.TrimSpace(request.ID)
	request.From = strings.TrimSpace(request.From)
	if len(request.ID) > maxServeChatMessageIDBytes {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("message id exceeds %d bytes", maxServeChatMessageIDBytes))
		return
	}
	if len(request.From) > maxServeChatDisplayBytes {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("sender display label exceeds %d bytes", maxServeChatDisplayBytes))
		return
	}
	if len(request.Text) > 300 {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("text exceeds 300 bytes"))
		return
	}
	if strings.TrimSpace(request.Text) == "" {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("text is required"))
		return
	}

	// Rate limit by client IP (respecting trusted proxy CIDRs if configured).
	ip, err := remoteClientIPFromRequest(r)
	if err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, errors.New("invalid remote client address"))
		return
	}
	if !state.chatLimiter.allow(ip, time.Now()) {
		writeM7HJSONError(w, http.StatusTooManyRequests, fmt.Errorf("rate limit exceeded"))
		return
	}

	from := request.From
	if from == "" && server.auth != nil {
		expectedRoom := server.auth.room
		if server.rootServer().rooms != nil {
			expectedRoom = ""
		}
		claims, err := verifyBrowserSFUTokenForRoom(server.auth, request.Token, allowedRole, "", expectedRoom)
		if err != nil {
			writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired token"))
			return
		}
		from = claims.Subject
	}
	if from == "" {
		from = "anonymous"
	}
	msg := serveChatMessage{
		ID:   strings.TrimSpace(request.ID),
		From: from,
		Text: request.Text,
		At:   time.Now(),
	}
	if msg.ID == "" {
		randomID := make([]byte, 16)
		if _, err := rand.Read(randomID); err == nil {
			msg.ID = fmt.Sprintf("chat-%x", randomID)
		} else {
			msg.ID = fmt.Sprintf("chat-%d", time.Now().UnixNano())
		}
	}
	state.addChat(room, msg)
	writeM7HJSON(w, http.StatusOK, map[string]string{"sent": "ok"})
}

// viewerEndpointServe is a minimal version of viewerEndpoint for serve mode.
// (The full viewerEndpoint is in main.go; this comment clarifies the serve
// mode reuses it.)
