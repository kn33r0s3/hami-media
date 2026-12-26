// Hami SFU TURN support (Part 3).
//
// coturn is not installed on the test machine (checked 22 Nov 2026: no
// turnserver binary, not in Homebrew), so the SFU uses pion/turn
// (already a dependency of this module: github.com/pion/turn/v5) for a
// local UDP relay proof with long-term credentials (RFC 8656). This
// implementation is not production-deployment evidence.
//
// Two ways to run it:
//
//  1. In-process (tests and the harness): startSFUTURNServer.
//  2. Standalone: `hami-media -mode=turn-server` (see main.go). It
//     listens on HAMI_SFU_TURN_LISTEN (default 127.0.0.1:3478) until
//     killed and serves the single configured user.
//
// Credentials come from the environment or a file ONLY — never
// hardcoded, never printed, and secrets/passwords are never logged. Allocation
// lifecycle logs include the authenticated user ID and network endpoints, but
// not the TURN REST password or shared secret.
//
//	HAMI_SFU_TURN_URL            turn: URL clients use (default turn:127.0.0.1:3478)
//	HAMI_SFU_TURN_USERNAME       TURN username
//	HAMI_SFU_TURN_PASSWORD       TURN password (or HAMI_SFU_TURN_PASSWORD_FILE)
//	HAMI_SFU_TURN_PASSWORD_FILE  path to a file holding the password
//	HAMI_SFU_TURN_REALM          TURN realm (default "hami")
//	HAMI_SFU_TURN_SFU_ONLY       relay only to HAMI_SFU_ICE_PUBLIC_IP (REST mode)
//	HAMI_SFU_TURN_LISTEN         listen address for -mode=turn-server
//
// How clients use it: a client behind NAT builds its PeerConnection
// with sfuTURNICEConfiguration(cfg, true) — ICEServers pointing at the
// TURN URL with the username/credential above and
// ICETransportPolicyRelay, so every candidate is a relay candidate and
// all media flows through the TURN server. The SFU side keeps its
// loopback host candidates; the relayed client candidate pairs with
// the SFU host candidate, so no SFU-side TURN config is needed for
// the relay path to work.
//
// Proof (TestSFUTURNRelayCarriesMedia in turn_test.go): a relay-only
// publisher and a relay-only viewer connect through the TURN server;
// the test asserts the nominated pair's local candidate type is
// "relay" on both client PeerConnections and that RTP frames flow
// publisher -> router -> viewer.

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" // the TURN REST convention
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

// sfuTURNDefaultURL is the TURN URL used when HAMI_SFU_TURN_URL is unset.
const sfuTURNDefaultURL = "turn:127.0.0.1:3478"

// sfuTURNDefaultRealm is the TURN realm used when HAMI_SFU_TURN_REALM is unset.
const sfuTURNDefaultRealm = "hami"

// sfuTURNDefaultListen is the listen address for -mode=turn-server.
const sfuTURNDefaultListen = "127.0.0.1:3478"

// Browser TURN credentials are deliberately much shorter-lived than the
// maximum Hami token lifetime. Clients receive only derived credentials;
// the TURN REST shared secret never leaves the server.
const sfuTURNRESTCredentialTTL = 10 * time.Minute

// turnSFUOnlyEnv makes the TURN server relay only to HAMI_SFU_ICE_PUBLIC_IP. It
// is off by default because direct peer connections need other addresses too.
const turnSFUOnlyEnv = "HAMI_SFU_TURN_SFU_ONLY"

// sfuTURNConnectionsPerUser is how many relay connections one person may hold.
// A browser opens one for each peer connection, relay URL and network interface.
const sfuTURNConnectionsPerUser = 40

// sfuTURNRelayMinPort / sfuTURNRelayMaxPort bound relay allocations.
// 10,000 ports (49152-59152): one relay port per concurrent
// TURN-relayed client, so the 20x10000 target is not capped at 1,000
// relayed clients by the port range.
const (
	sfuTURNRelayMinPort = 49152
	sfuTURNRelayMaxPort = 59152
)

type sfuTURNConfig struct {
	URL           string
	Username      string
	Password      string
	Realm         string
	RESTSecret    string
	ListenAddr    string
	TCPListenAddr string
	TLSListenAddr string
	TLSCertFile   string
	TLSKeyFile    string
	RelayIP       net.IP
	OnlyPeer      *sfuTURNPeer // if set, the relay reaches nothing else
}

// sfuTURNPeer is the SFU as a relay sees it: its address and media ports.
type sfuTURNPeer struct {
	IP               net.IP
	PortMin, PortMax int
}

// sfuTURNLimits restricts what a relay does for its users. The zero value does not.
type sfuTURNLimits struct {
	OnlyPeer *sfuTURNPeer
	PerUser  int // relay connections; only where each person has a name of their own
}

// loadSFUTURNRESTSecret returns the optional TURN REST shared secret. The
// secret stays server-side; only timestamped credentials derived from it are
// placed in expiring Hami client tokens.
func loadSFUTURNRESTSecret() (string, bool, error) {
	file := strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_REST_SECRET_FILE"))
	value := strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_REST_SECRET"))
	if file != "" && value != "" {
		return "", false, errors.New("set only one of HAMI_SFU_TURN_REST_SECRET_FILE and HAMI_SFU_TURN_REST_SECRET")
	}
	if file != "" {
		raw, err := readOwnerOnlySecretFile(file, "TURN REST shared-secret file")
		if err != nil {
			return "", false, err
		}
		value = string(raw)
	}
	if value == "" {
		return "", false, nil
	}
	if len(value) < sfuTokenMinKeyBytes {
		return "", false, fmt.Errorf("TURN REST shared secret is %d bytes, want at least %d", len(value), sfuTokenMinKeyBytes)
	}
	if err := rejectPlaceholderSecret("the TURN REST shared secret", value); err != nil {
		return "", false, err
	}
	return value, true, nil
}

func generateSFUTURNRESTCredentials(sharedSecret, user string, ttl time.Duration) (username, password string, err error) {
	if strings.TrimSpace(sharedSecret) == "" {
		return "", "", errors.New("TURN REST shared secret is required")
	}
	if strings.TrimSpace(user) == "" || strings.Contains(user, ":") {
		return "", "", errors.New("TURN REST user must be non-empty and cannot contain ':'")
	}
	if ttl <= 0 || ttl > sfuTURNRESTCredentialTTL {
		return "", "", fmt.Errorf("TURN REST credential TTL must be > 0 and <= %s", sfuTURNRESTCredentialTTL)
	}
	return turn.GenerateLongTermTURNRESTCredentials(sharedSecret, user, ttl)
}

// loadSFUTURNPassword reads the TURN password from
// HAMI_SFU_TURN_PASSWORD_FILE (preferred) or HAMI_SFU_TURN_PASSWORD.
func loadSFUTURNPassword() (string, error) {
	if path := strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_PASSWORD_FILE")); path != "" {
		raw, err := readOwnerOnlySecretFile(path, "TURN password file")
		if err != nil {
			return "", err
		}
		password := string(raw)
		if password == "" {
			return "", errors.New("TURN password file is empty")
		}
		return password, nil
	}
	if password := strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_PASSWORD")); password != "" {
		return password, nil
	}
	return "", errors.New("no TURN password configured: set HAMI_SFU_TURN_PASSWORD_FILE or HAMI_SFU_TURN_PASSWORD")
}

// validatePublicSFUTURNURL rejects TURN endpoints that remote clients cannot
// reach. REST credentials are issued to browsers, so localhost, private,
// loopback, link-local, and unspecified endpoints are never valid in REST
// mode. Classic static credentials remain available for local development.
func validatePublicSFUTURNURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid TURN client URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "turn" && scheme != "turns" {
		return errors.New("TURN client URL must use turn: or turns:")
	}

	address := parsed.Host
	if address == "" {
		address = parsed.Opaque
	}
	address = strings.TrimPrefix(address, "//")
	address = strings.SplitN(address, "?", 2)[0]
	if address == "" || parsed.User != nil || parsed.Path != "" {
		return errors.New("TURN client URL must contain a host and must not contain userinfo or a path")
	}

	host := parsed.Hostname()
	if splitHost, port, splitErr := net.SplitHostPort(address); splitErr == nil {
		host = splitHost
		parsedPort, portErr := strconv.ParseUint(port, 10, 16)
		if portErr != nil || parsedPort == 0 {
			return errors.New("TURN client URL has an invalid port")
		}
	} else if host == "" {
		if strings.HasPrefix(address, "[") {
			if end := strings.IndexByte(address, ']'); end > 1 {
				host = address[1:end]
			} else {
				return errors.New("TURN client URL has an invalid host")
			}
		} else if ip := net.ParseIP(address); ip != nil {
			host = address
		} else if strings.Contains(address, ":") {
			return errors.New("TURN client URL has an invalid host or port")
		} else {
			host = address
		}
	}
	host = strings.Trim(host, "[]")
	if host == "" || strings.ContainsAny(host, " \t\r\n/@") {
		return errors.New("TURN client URL has an invalid host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsPrivate() || ip.IsUnspecified() {
			return errors.New("TURN client URL must use a globally reachable address")
		}
		return nil
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errors.New("TURN client URL must not point to localhost")
	}
	return nil
}

// sfuTURNConfigFromEnv builds the TURN config from the environment. It
// reports configured=false when no username/password is set, so callers
// can run without TURN. The URL and realm always have defaults.
func sfuTURNConfigFromEnv() (sfuTURNConfig, bool, error) {
	config := sfuTURNConfig{
		URL:           strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_URL")),
		Realm:         strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_REALM")),
		ListenAddr:    strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_LISTEN")),
		TCPListenAddr: strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_TCP_LISTEN")),
		TLSListenAddr: strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_TLS_LISTEN")),
		TLSCertFile:   strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_TLS_CERT_FILE")),
		TLSKeyFile:    strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_TLS_KEY_FILE")),
	}
	if config.TLSListenAddr != "" && (config.TLSCertFile == "" || config.TLSKeyFile == "") {
		return config, false, errors.New("HAMI_SFU_TURN_TLS_LISTEN requires HAMI_SFU_TURN_TLS_CERT_FILE and HAMI_SFU_TURN_TLS_KEY_FILE")
	}
	if config.URL == "" {
		config.URL = sfuTURNDefaultURL
	}
	if config.Realm == "" {
		config.Realm = sfuTURNDefaultRealm
	}
	if relayIP := strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_RELAY_IP")); relayIP != "" {
		config.RelayIP = net.ParseIP(relayIP)
		if config.RelayIP == nil || !config.RelayIP.IsGlobalUnicast() ||
			config.RelayIP.IsLoopback() || config.RelayIP.IsLinkLocalUnicast() ||
			config.RelayIP.IsPrivate() || config.RelayIP.IsUnspecified() {
			return config, false, errors.New("HAMI_SFU_TURN_RELAY_IP must be a globally reachable unicast address")
		}
	}
	var err error
	config.RESTSecret, _, err = loadSFUTURNRESTSecret()
	if err != nil {
		return config, false, err
	}
	config.Username = strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_USERNAME"))
	if config.RESTSecret != "" {
		if config.Username != "" || strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_PASSWORD")) != "" ||
			strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_PASSWORD_FILE")) != "" {
			return config, false, errors.New("TURN REST mode cannot be combined with static TURN username/password")
		}
		if strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_URL")) == "" {
			return config, false, errors.New("HAMI_SFU_TURN_URL is required in TURN REST mode")
		}
		if err := validatePublicSFUTURNURL(config.URL); err != nil {
			return config, false, fmt.Errorf("TURN REST mode requires a publicly reachable HAMI_SFU_TURN_URL: %w", err)
		}
		if config.ListenAddr == "" {
			return config, false, errors.New("HAMI_SFU_TURN_LISTEN is required in TURN REST mode")
		}
		if config.RelayIP == nil {
			return config, false, errors.New("HAMI_SFU_TURN_RELAY_IP is required in TURN REST mode")
		}
		if strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PUBLIC_IP")) == "" ||
			strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PORT_MIN")) == "" ||
			strings.TrimSpace(os.Getenv("HAMI_SFU_ICE_PORT_MAX")) == "" {
			return config, false, errors.New("TURN REST mode also requires public HAMI_SFU_ICE_PUBLIC_IP and HAMI_SFU_ICE_PORT_MIN/MAX for SFU candidates")
		}
		if privateNetwork, err := serveBoolEnv(privateNetworkICEEnv); err != nil {
			return config, false, err
		} else if privateNetwork {
			return config, false, errors.New("TURN REST mode requires a public SFU address; it cannot be used with HAMI_SFU_ICE_PRIVATE_NETWORK")
		}
		if only, err := serveBoolEnv(turnSFUOnlyEnv); err != nil {
			return config, false, err
		} else if only {
			sfu, err := loadServeICEConfig()
			if err != nil {
				return config, false, fmt.Errorf("%s: %w", turnSFUOnlyEnv, err)
			}
			config.OnlyPeer = &sfuTURNPeer{IP: sfu.advertisedIP, PortMin: int(sfu.portMin), PortMax: int(sfu.portMax)}
		}
		return config, true, nil
	}
	if config.Username == "" {
		return config, false, nil
	}
	config.Password, err = loadSFUTURNPassword()
	if err != nil {
		return config, false, err
	}
	return config, true, nil
}

// sfuTURNICEConfiguration returns the WebRTC configuration a client
// uses with this TURN server. With relayOnly=true the client gathers
// relay candidates only, so all media flows through the TURN server.
func sfuTURNICEConfiguration(config sfuTURNConfig, relayOnly bool) webrtc.Configuration {
	iceConfig := webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{
			{
				URLs:       []string{config.URL},
				Username:   config.Username,
				Credential: config.Password,
			},
		},
	}
	if relayOnly {
		iceConfig.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	return iceConfig
}

// sfuTURNServer is a running pion/turn server.
type sfuTURNServer struct {
	server  *turn.Server
	conn    net.PacketConn
	addr    net.Addr
	tcpAddr net.Addr
	tlsAddr net.Addr
	realm   string
}

// startSFUTURNServer starts a UDP TURN server on addr (use
// "127.0.0.1:0" for an ephemeral test port) serving realm with the
// given username->password map. Relay allocations are confined to
// sfuTURNRelayMinPort..sfuTURNRelayMaxPort on the listen IP.
func startSFUTURNServer(addr, realm string, users map[string]string) (*sfuTURNServer, error) {
	if len(users) == 0 {
		return nil, errors.New("TURN server needs at least one user")
	}
	return startSFUTURNServerWithAuth(addr, realm, nil, func(ra *turn.RequestAttributes) (string, []byte, bool) {
		password, exists := users[ra.Username]
		if !exists {
			return "", nil, false
		}
		return ra.Username, turn.GenerateAuthKey(ra.Username, ra.Realm, password), true
	})
}

func startSFUTURNRESTServer(addr, realm string, sharedSecret string, relayIP net.IP) (*sfuTURNServer, error) {
	if len(sharedSecret) < sfuTokenMinKeyBytes {
		return nil, fmt.Errorf("TURN REST shared secret is %d bytes, want at least %d", len(sharedSecret), sfuTokenMinKeyBytes)
	}
	if relayIP == nil || !relayIP.IsGlobalUnicast() || relayIP.IsLoopback() {
		return nil, errors.New("TURN REST server requires an explicit routable HAMI_SFU_TURN_RELAY_IP")
	}
	return startSFUTURNServerWithAuth(addr, realm, relayIP, sfuTURNRESTAuthHandler(sharedSecret))
}

func sfuTURNAllocationEventHandler(logger *log.Logger) turn.EventHandler {
	if logger == nil {
		logger = log.Default()
	}
	return turn.EventHandler{
		OnAllocationCreated: func(clientAddr, _ net.Addr, protocol, userID, realm string, relayAddr net.Addr, requestedPort int) {
			logger.Printf("turn allocation created: user=%q client=%s relay=%s protocol=%s realm=%q requested_port=%d",
				userID, clientAddr, relayAddr, protocol, realm, requestedPort)
		},
		OnAllocationDeleted: func(clientAddr, _ net.Addr, protocol, userID, realm string) {
			logger.Printf("turn allocation deleted: user=%q client=%s protocol=%s realm=%q",
				userID, clientAddr, protocol, realm)
		},
	}
}

// startSFUTURNServerWithAuth starts a TURN server with the supplied auth
// handler and logs allocation lifecycle events without credentials.
func startSFUTURNServerWithAuth(addr, realm string, relayIP net.IP, authHandler turn.AuthHandler) (*sfuTURNServer, error) {
	return startSFUTURNServerWithListeners(addr, "", "", nil, realm, relayIP, sfuTURNLimits{}, authHandler)
}

func startSFUTURNServerWithListeners(
	udpAddr, tcpAddr, tlsAddr string,
	tlsConfig *tls.Config,
	realm string,
	relayIP net.IP,
	limits sfuTURNLimits,
	authHandler turn.AuthHandler,
) (*sfuTURNServer, error) {
	if realm == "" {
		return nil, errors.New("TURN realm is required")
	}
	if authHandler == nil {
		return nil, errors.New("TURN auth handler is required")
	}
	if udpAddr == "" && tcpAddr == "" && tlsAddr == "" {
		return nil, errors.New("at least one TURN listener address is required")
	}
	var (
		conn       net.PacketConn
		tcpLn      net.Listener
		tlsLn      net.Listener
		primary    net.Addr
		tcpOutAddr net.Addr
		tlsOutAddr net.Addr
		err        error
	)
	closeListeners := func() {
		if conn != nil {
			_ = conn.Close()
		}
		if tcpLn != nil {
			_ = tcpLn.Close()
		}
		if tlsLn != nil {
			_ = tlsLn.Close()
		}
	}
	if udpAddr != "" {
		conn, err = net.ListenPacket("udp", udpAddr)
		if err != nil {
			return nil, fmt.Errorf("listen TURN UDP %s: %w", udpAddr, err)
		}
		listenAddr, ok := conn.LocalAddr().(*net.UDPAddr)
		if !ok {
			closeListeners()
			return nil, fmt.Errorf("TURN listen address %s is not UDP", conn.LocalAddr())
		}
		primary = conn.LocalAddr()
		if relayIP == nil {
			relayIP = listenAddr.IP
		}
	}
	if tcpAddr != "" {
		tcpLn, err = net.Listen("tcp", tcpAddr)
		if err != nil {
			closeListeners()
			return nil, fmt.Errorf("listen TURN TCP %s: %w", tcpAddr, err)
		}
		tcpOutAddr = tcpLn.Addr()
		if primary == nil {
			primary = tcpOutAddr
		}
		if relayIP == nil {
			if tcpA, ok := tcpOutAddr.(*net.TCPAddr); ok {
				relayIP = tcpA.IP
			}
		}
	}
	if tlsAddr != "" {
		if tlsConfig == nil {
			closeListeners()
			return nil, errors.New("TURN over TLS needs a TLS config with a certificate")
		}
		cfg := tlsConfig.Clone()
		if cfg.MinVersion < tls.VersionTLS12 {
			cfg.MinVersion = tls.VersionTLS12
		}
		tlsLn, err = tls.Listen("tcp", tlsAddr, cfg)
		if err != nil {
			closeListeners()
			return nil, fmt.Errorf("listen TURN TLS %s: %w", tlsAddr, err)
		}
		tlsOutAddr = tlsLn.Addr()
		if primary == nil {
			primary = tlsOutAddr
		}
		if relayIP == nil {
			if tlsA, ok := tlsOutAddr.(*net.TCPAddr); ok {
				relayIP = tlsA.IP
			}
		}
	}
	if relayIP == nil || relayIP.IsUnspecified() {
		relayIP = net.ParseIP("127.0.0.1")
	}
	var relayGen turn.RelayAddressGenerator = &turn.RelayAddressGeneratorPortRange{
		RelayAddress: relayIP,
		Address:      "0.0.0.0",
		MinPort:      sfuTURNRelayMinPort,
		MaxPort:      sfuTURNRelayMaxPort,
	}
	var onlyIP net.IP
	if limits.OnlyPeer != nil {
		onlyIP = limits.OnlyPeer.IP
		relayGen = &sfuOnlyRelayGenerator{RelayAddressGenerator: relayGen, peer: *limits.OnlyPeer}
	}
	peerFilter := sfuTURNPeerFilter(relayIP, onlyIP)
	events := sfuTURNAllocationEventHandler(nil)
	var quota turn.QuotaHandler
	if limits.PerUser > 0 {
		quota, events = sfuTURNQuota(limits.PerUser, events)
	}
	var packetConfigs []turn.PacketConnConfig
	if conn != nil {
		packetConfigs = append(packetConfigs, turn.PacketConnConfig{
			PacketConn:            conn,
			RelayAddressGenerator: relayGen,
			PermissionHandler:     peerFilter,
		})
	}
	var listenerConfigs []turn.ListenerConfig
	if tcpLn != nil {
		listenerConfigs = append(listenerConfigs, turn.ListenerConfig{
			Listener:              tcpLn,
			RelayAddressGenerator: relayGen,
			PermissionHandler:     peerFilter,
		})
	}
	if tlsLn != nil {
		listenerConfigs = append(listenerConfigs, turn.ListenerConfig{
			Listener:              tlsLn,
			RelayAddressGenerator: relayGen,
			PermissionHandler:     peerFilter,
		})
	}
	server, err := turn.NewServer(turn.ServerConfig{
		Realm:             realm,
		AuthHandler:       authHandler,
		EventHandler:      events,
		QuotaHandler:      quota,
		PacketConnConfigs: packetConfigs,
		ListenerConfigs:   listenerConfigs,
	})
	if err != nil {
		closeListeners()
		return nil, fmt.Errorf("start TURN server: %w", err)
	}
	return &sfuTURNServer{
		server:  server,
		conn:    conn,
		addr:    primary,
		tcpAddr: tcpOutAddr,
		tlsAddr: tlsOutAddr,
		realm:   realm,
	}, nil
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10") // RFC 6598

// sfuTURNPeerFilter decides which addresses a client may reach through the
// relay. Without it, every participant with a TURN credential could contact
// services that only this host or its private network can reach, such as a
// loopback admin port or a cloud metadata address. With onlyPeer, it reaches only
// that address. Clients of an SFU need no other, and a credential is then no key
// to a relay for anything else.
func sfuTURNPeerFilter(relayIP, onlyPeer net.IP) turn.PermissionHandler {
	internal := func(ip net.IP) bool {
		addr, ok := netip.AddrFromSlice(ip)
		return ok && (addr.Unmap().IsPrivate() || sharedAddressSpace.Contains(addr.Unmap()))
	}
	return func(_ net.Addr, peer net.IP) bool {
		switch {
		case onlyPeer != nil:
			return peer.Equal(onlyPeer)
		case peer.IsLoopback():
			return relayIP.IsLoopback() // local development
		case !peer.IsGlobalUnicast():
			return false // unspecified, link-local, multicast and broadcast
		case internal(peer):
			return internal(relayIP) || relayIP.IsLoopback()
		default:
			return true
		}
	}
}

// sfuOnlyRelayGenerator makes relay connections that send only to the SFU's media
// ports. The permission handler sees no ports, and the SFU's host has others that
// a relay on the same host could reach past the firewall. The SFU takes media
// over UDP, so TCP to peers is refused.
type sfuOnlyRelayGenerator struct {
	turn.RelayAddressGenerator
	peer sfuTURNPeer
}

var errSFUTURNOnlyUDP = errors.New("this relay passes only UDP to the SFU")

func (g *sfuOnlyRelayGenerator) AllocatePacketConn(config turn.AllocateListenerConfig) (net.PacketConn, net.Addr, error) {
	conn, addr, err := g.RelayAddressGenerator.AllocatePacketConn(config)
	if err != nil {
		return nil, nil, err
	}
	return &sfuOnlyRelayConn{PacketConn: conn, peer: g.peer}, addr, nil
}

func (g *sfuOnlyRelayGenerator) AllocateListener(turn.AllocateListenerConfig) (net.Listener, net.Addr, error) {
	return nil, nil, errSFUTURNOnlyUDP
}

func (g *sfuOnlyRelayGenerator) AllocateConn(turn.AllocateConnConfig) (net.Conn, error) {
	return nil, errSFUTURNOnlyUDP
}

type sfuOnlyRelayConn struct {
	net.PacketConn
	peer sfuTURNPeer
}

// WriteTo drops what is not for the SFU, as a firewall would.
func (c *sfuOnlyRelayConn) WriteTo(packet []byte, to net.Addr) (int, error) {
	addr, ok := to.(*net.UDPAddr)
	if !ok || !addr.IP.Equal(c.peer.IP) || addr.Port < c.peer.PortMin || addr.Port > c.peer.PortMax {
		return len(packet), nil
	}
	return c.PacketConn.WriteTo(packet, to)
}

// sfuTURNQuota refuses a person's further relay connections when they hold limit.
// It counts with the events, which it passes on.
func sfuTURNQuota(limit int, events turn.EventHandler) (turn.QuotaHandler, turn.EventHandler) {
	var mu sync.Mutex
	held := map[string]int{}
	created, deleted := events.OnAllocationCreated, events.OnAllocationDeleted
	events.OnAllocationCreated = func(client, server net.Addr, protocol, user, realm string, relay net.Addr, port int) {
		mu.Lock()
		held[user]++
		mu.Unlock()
		created(client, server, protocol, user, realm, relay, port)
	}
	events.OnAllocationDeleted = func(client, server net.Addr, protocol, user, realm string) {
		mu.Lock()
		if held[user]--; held[user] <= 0 {
			delete(held, user)
		}
		mu.Unlock()
		deleted(client, server, protocol, user, realm)
	}
	return func(user, _ string, _ net.Addr) bool {
		mu.Lock()
		defer mu.Unlock()
		return held[user] < limit
	}, events
}

// sfuTURNRESTAuthHandler checks credentials of the form "expiry:user". The
// expiry is the last moment to open a relay connection. A connection that runs
// may be kept for up to a day longer: a browser cannot change the credential of
// a running connection, so refusing it would cut the relayed media a few minutes
// after a join. Pion accepts the methods other than Allocate only for a
// connection that the same user opened from the same address.
func sfuTURNRESTAuthHandler(sharedSecret string) turn.AuthHandler {
	return func(ra *turn.RequestAttributes) (string, []byte, bool) {
		expiry, user, found := strings.Cut(ra.Username, ":")
		seconds, err := strconv.ParseInt(expiry, 10, 64)
		if !found || user == "" || err != nil {
			return "", nil, false
		}
		limit := time.Unix(seconds, 0)
		if ra.Method != stun.MethodAllocate {
			limit = limit.Add(sfuTokenMaxTTL)
		}
		if time.Now().After(limit) {
			return "", nil, false
		}
		mac := hmac.New(sha1.New, []byte(sharedSecret))
		mac.Write([]byte(ra.Username))
		password := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		return user, turn.GenerateAuthKey(ra.Username, ra.Realm, password), true
	}
}

// URL returns the turn: URL clients use for this server.
func (s *sfuTURNServer) URL() string {
	return "turn:" + s.addr.String()
}

// Addr returns the server's listen address.
func (s *sfuTURNServer) Addr() string {
	return s.addr.String()
}

// Close stops the TURN server. turn.Server.Close also closes the
// listener PacketConn, so there is nothing else to close.
func (s *sfuTURNServer) Close() error {
	return s.server.Close()
}

// runTURNServer implements -mode=turn-server: run a standalone TURN
// server on HAMI_SFU_TURN_LISTEN until the process is killed. It logs
// only the listen address and realm — never credentials.
func runTURNServer(listenAddr string) (returnErr error) {
	config, configured, err := sfuTURNConfigFromEnv()
	if err != nil {
		return err
	}
	if !configured {
		return errors.New("TURN server needs static username/password or a configured TURN REST shared secret")
	}
	if config.RESTSecret != "" && listenAddr != "" && listenAddr != config.ListenAddr {
		return errors.New("TURN REST mode uses HAMI_SFU_TURN_LISTEN; do not override with -turn-listen")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var tlsCfg *tls.Config
	if config.TLSListenAddr != "" {
		tlsCfg, err = signalingTLSConfig(config.TLSCertFile, config.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("load TURN TLS config: %w", err)
		}
	}
	var server *sfuTURNServer
	if config.RESTSecret != "" {
		if len(config.RESTSecret) < sfuTokenMinKeyBytes {
			return fmt.Errorf("TURN REST shared secret is %d bytes, want at least %d", len(config.RESTSecret), sfuTokenMinKeyBytes)
		}
		if config.RelayIP == nil || !config.RelayIP.IsGlobalUnicast() || config.RelayIP.IsLoopback() {
			return errors.New("TURN REST server requires an explicit routable HAMI_SFU_TURN_RELAY_IP")
		}
		server, err = startSFUTURNServerWithListeners(
			config.ListenAddr, config.TCPListenAddr, config.TLSListenAddr, tlsCfg,
			config.Realm, config.RelayIP, sfuTURNLimits{config.OnlyPeer, sfuTURNConnectionsPerUser},
			sfuTURNRESTAuthHandler(config.RESTSecret),
		)
	} else {
		if listenAddr == "" {
			listenAddr = config.ListenAddr
		}
		if listenAddr == "" {
			listenAddr = sfuTURNDefaultListen
		}
		server, err = startSFUTURNServerWithListeners(
			listenAddr, config.TCPListenAddr, config.TLSListenAddr, tlsCfg,
			config.Realm, config.RelayIP, sfuTURNLimits{}, func(ra *turn.RequestAttributes) (string, []byte, bool) {
				if ra.Username != config.Username {
					return "", nil, false
				}
				return ra.Username, turn.GenerateAuthKey(ra.Username, ra.Realm, config.Password), true
			},
		)
	}
	if err != nil {
		return err
	}
	defer func() {
		if err := server.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close TURN server: %w", err))
		}
	}()
	if config.RESTSecret != "" {
		fmt.Fprintf(os.Stderr, "hami TURN REST server: listening=%s advertised_relay_ip=%s realm=%s credentials=short-lived\n", server.Addr(), config.RelayIP, config.Realm)
	} else {
		fmt.Fprintf(os.Stderr, "hami TURN server: listening=%s realm=%s url=%s\n", server.Addr(), config.Realm, server.URL())
	}
	<-ctx.Done()
	return nil
}

// sfuRelayPairTypes inspects a PeerConnection's stats and returns the
// local/remote candidate types of its nominated, succeeded ICE pair
// (e.g. webrtc.ICECandidateTypeRelay / webrtc.ICECandidateTypeHost),
// plus the human-readable diagnostics. It reports ok=false when no
// nominated succeeded pair exists yet.
func sfuRelayPairTypes(peer *webrtc.PeerConnection) (localType, remoteType webrtc.ICECandidateType, diagnostics string, ok bool) {
	report := peer.GetStats()
	candidates := make(map[string]webrtc.ICECandidateStats)
	for _, stats := range report {
		if candidate, is := stats.(webrtc.ICECandidateStats); is {
			candidates[candidate.ID] = candidate
		}
	}
	for _, stats := range report {
		pair, is := stats.(webrtc.ICECandidatePairStats)
		if !is || !pair.Nominated {
			continue
		}
		if pair.State != webrtc.StatsICECandidatePairStateSucceeded {
			continue
		}
		local := candidates[pair.LocalCandidateID]
		remote := candidates[pair.RemoteCandidateID]
		diagnostics = fmt.Sprintf("pair=%s state=%s local=%s remote=%s",
			pair.ID, pair.State,
			formatICECandidate(local), formatICECandidate(remote))
		return local.CandidateType, remote.CandidateType, diagnostics, true
	}
	return webrtc.ICECandidateTypeUnknown, webrtc.ICECandidateTypeUnknown, "", false
}
