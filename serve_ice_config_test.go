package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

func TestLoadServeICEConfigDefaultsToLoopbackForLocalDevelopment(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	config, err := loadServeICEConfig()
	if err != nil {
		t.Fatalf("loadServeICEConfig: %v", err)
	}
	if config.advertisedIP != nil || config.portMin != 0 || config.portMax != 0 {
		t.Fatalf("expected loopback-only local config, got %+v", config)
	}
}

func TestLoadServeICEConfigFailsClosedWhenPublicICEIsRequired(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "true")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	_, err := loadServeICEConfig()
	if err == nil || !strings.Contains(err.Error(), "loopback-only ICE cannot serve remote clients") {
		t.Fatalf("expected explicit public ICE configuration error, got %v", err)
	}
}

func TestLoadServeICEConfigAcceptsPublicUDPRangeWhenRequired(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "true")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.1.1.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "41000")

	config, err := loadServeICEConfig()
	if err != nil {
		t.Fatalf("loadServeICEConfig: %v", err)
	}
	if config.advertisedIP == nil || config.advertisedIP.String() != "1.1.1.1" || config.portMin != 40000 || config.portMax != 41000 {
		t.Fatalf("unexpected public ICE config: %+v", config)
	}
}

func TestLoadServeICEConfigRejectsInvalidPublicICERequirement(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "sometimes")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	_, err := loadServeICEConfig()
	if err == nil || !strings.Contains(err.Error(), "HAMI_SFU_REQUIRE_PUBLIC_ICE must be a boolean") {
		t.Fatalf("expected invalid boolean error, got %v", err)
	}
}

func TestPublicServeListenerRequiresPublicICEConfiguration(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	for _, address := range []string{"0.0.0.0:8080", ":8080", "[::]:8080", "192.0.2.10:8080"} {
		t.Run(address, func(t *testing.T) {
			_, err := loadServeICEConfigForListenAddress(address)
			if err == nil || !strings.Contains(err.Error(), "loopback-only ICE cannot serve remote clients") {
				t.Fatalf("public listener %q must fail closed without public ICE settings; got %v", address, err)
			}
		})
	}
}

func TestLoopbackServeListenerKeepsLocalDevelopmentDefaults(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	for _, address := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		t.Run(address, func(t *testing.T) {
			config, err := loadServeICEConfigForListenAddress(address)
			if err != nil {
				t.Fatalf("loopback listener should allow local ICE defaults: %v", err)
			}
			if config.advertisedIP != nil || config.portMin != 0 || config.portMax != 0 {
				t.Fatalf("expected local default ICE config, got %+v", config)
			}
		})
	}
}

func TestPublicServeListenerAcceptsCompletePublicICEConfiguration(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.1.1.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "41000")

	config, err := loadServeICEConfigForListenAddress("0.0.0.0:8080")
	if err != nil {
		t.Fatalf("public listener with public ICE config: %v", err)
	}
	if config.advertisedIP == nil || config.advertisedIP.String() != "1.1.1.1" || config.portMin != 40000 || config.portMax != 41000 {
		t.Fatalf("unexpected public ICE config: %+v", config)
	}
}

func TestPublicServeListenerCannotDisablePublicICERequirement(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "false")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	_, err := loadServeICEConfigForListenAddress("0.0.0.0:8080")
	if err == nil || !strings.Contains(err.Error(), "loopback-only ICE cannot serve remote clients") {
		t.Fatalf("explicit false must not disable the public-listener safety requirement; got %v", err)
	}
}

// setServeICEEnv sets every serve ICE variable, so no test inherits one.
func setServeICEEnv(t *testing.T, privateNetwork, ip, portMin, portMax string) {
	t.Helper()
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PRIVATE_NETWORK", privateNetwork)
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", ip)
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", portMin)
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", portMax)
}

// hostPrivateIPv4 returns a private address of this machine, or skips.
func hostPrivateIPv4(t *testing.T) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("list interface addresses: %v", err)
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && network.IP.IsPrivate() {
			return network.IP.String()
		}
	}
	t.Skip("this machine has no private IPv4 address")
	return ""
}

func TestServePrivateNetworkNeedsExplicitOptIn(t *testing.T) {
	for _, address := range []string{
		"10.0.0.5", "172.16.0.5", "172.31.255.1", "192.168.1.10", "::ffff:192.168.1.10", "fd12:3456:789a:1::1",
	} {
		for _, optIn := range []string{"", "false", "0", "true", "1"} {
			for _, listen := range []string{"127.0.0.1:8080", "0.0.0.0:8080", net.JoinHostPort(address, "8080")} {
				setServeICEEnv(t, optIn, address, "40000", "40100")
				config, err := loadServeICEConfigForListenAddress(listen)
				if optIn != "true" && optIn != "1" {
					if err == nil {
						t.Fatalf("opt-in %q accepted private address %s on listener %s", optIn, address, listen)
					}
					continue
				}
				if err != nil {
					t.Fatalf("opt-in %q rejected private address %s on listener %s: %v", optIn, address, listen, err)
				}
				if !config.advertisedIP.Equal(net.ParseIP(address)) || config.portMin != 40000 || config.portMax != 40100 {
					t.Fatalf("config = %+v, want %s with ports 40000-40100", config, address)
				}
			}
		}
	}
}

func TestServePrivateNetworkRejectsEveryOtherAddress(t *testing.T) {
	for name, address := range map[string]string{
		"IPv4 loopback":            "127.0.0.1",
		"mapped IPv4 loopback":     "::ffff:127.0.0.1",
		"IPv6 loopback":            "::1",
		"IPv4 unspecified":         "0.0.0.0",
		"IPv6 unspecified":         "::",
		"IPv4 link-local":          "169.254.1.1",
		"IPv6 link-local":          "fe80::1",
		"IPv4 multicast":           "224.0.0.1",
		"organization multicast":   "239.255.0.1",
		"IPv6 multicast":           "ff02::1",
		"IPv4 broadcast":           "255.255.255.255",
		"mapped IPv4 broadcast":    "::ffff:255.255.255.255",
		"public IPv4":              "8.8.8.8",
		"public IPv6":              "2001:4860:4860::8888",
		"carrier-grade NAT":        "100.64.0.1",
		"below 172.16.0.0/12":      "172.15.255.255",
		"above 172.16.0.0/12":      "172.32.0.1",
		"deprecated IPv6 site":     "fec0::1",
		"address with prefix":      "192.168.1.10/24",
		"address with zone":        "fd12::1%en0",
		"host name":                "media.lan",
		"several addresses":        "192.168.1.10,192.168.1.11",
		"IPv4 with leading zeroes": "192.168.001.010",
	} {
		t.Run(name, func(t *testing.T) {
			setServeICEEnv(t, "true", address, "40000", "40100")
			if config, err := loadServeICEConfigForListenAddress("0.0.0.0:8080"); err == nil {
				t.Fatalf("private network mode accepted %s: %+v", address, config)
			}
		})
	}
}

func TestServePrivateNetworkFailsClosedOnUnclearConfiguration(t *testing.T) {
	const address = "192.168.1.10"
	for _, tc := range []struct{ name, optIn, ip, portMin, portMax, requirePublic, want string }{
		{"no address", "true", "", "", "", "", "HAMI_SFU_ICE_PRIVATE_NETWORK"},
		{"no address with ports", "true", "", "40000", "40100", "", "HAMI_SFU_ICE_PUBLIC_IP"},
		{"no ports", "true", address, "", "", "", "HAMI_SFU_ICE_PORT_MIN"},
		{"reversed ports", "true", address, "40100", "40000", "", "HAMI_SFU_ICE_PORT_MAX"},
		{"unreadable opt-in", "lan", address, "40000", "40100", "", "HAMI_SFU_ICE_PRIVATE_NETWORK must be a boolean"},
		{"public ICE required", "true", address, "40000", "40100", "true", "HAMI_SFU_REQUIRE_PUBLIC_ICE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setServeICEEnv(t, tc.optIn, tc.ip, tc.portMin, tc.portMax)
			t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", tc.requirePublic)
			_, err := loadServeICEConfigForListenAddress("127.0.0.1:8080")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one that names %s", err, tc.want)
			}
		})
	}
}

func TestServePrivateNetworkLeavesPublicAddressesUnchanged(t *testing.T) {
	for _, address := range []string{"8.8.8.8", "203.0.113.10", "100.64.0.1", "2001:4860:4860::8888"} {
		for _, optOut := range []string{"", "false"} {
			setServeICEEnv(t, optOut, address, "40000", "40100")
			config, err := loadServeICEConfigForListenAddress("0.0.0.0:8080")
			if err != nil || !config.advertisedIP.Equal(net.ParseIP(address)) {
				t.Fatalf("public address %s with opt-in %q: config %+v, error %v", address, optOut, config, err)
			}
		}
	}
}

func TestServePrivateNetworkKeepsMediaOffPublicInterfaces(t *testing.T) {
	interfaces := func(cidrs ...string) (list []net.Addr) {
		for _, cidr := range cidrs {
			ip, network, err := net.ParseCIDR(cidr)
			if err != nil {
				t.Fatal(err)
			}
			list = append(list, &net.IPNet{IP: ip, Mask: network.Mask})
		}
		return list
	}
	host := []string{"127.0.0.1/8", "8.8.8.8/24", "192.168.1.10/24", "172.17.0.1/16", "2001:db8::1/64", "fd12::1/64", "fe80::1/64"}
	for _, tc := range []struct {
		name, advertised string
		interfaces, want []string // want nil: startup must fail
	}{
		{"own IPv4 address", "192.168.1.10", host, []string{"192.168.1.10"}},
		{"own IPv6 address", "fd12::1", host, []string{"fd12::1"}},
		{"address mapped by a router or container", "10.9.9.9", host, []string{"192.168.1.10", "172.17.0.1", "fd12::1"}},
		{"point-to-point address", "10.8.0.0", []string{"10.8.0.0/31", "8.8.8.8/24"}, []string{"10.8.0.0"}},
		{"subnet broadcast address", "192.168.1.255", host, nil},
		{"subnet network address", "192.168.1.0", host, nil},
		{"only public interfaces", "192.168.1.10", []string{"127.0.0.1/8", "8.8.8.8/24"}, nil},
		{"no private interface of that family", "fd12::1", []string{"192.168.1.10/24"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := interfaces(tc.interfaces...)
			filter, err := privateICEInterfaceFilter(net.ParseIP(tc.advertised), local)
			if (err != nil) != (tc.want == nil) {
				t.Fatalf("error = %v, want failure %t", err, tc.want == nil)
			}
			if err != nil {
				return
			}
			var used []string
			for _, address := range local {
				if ip := address.(*net.IPNet).IP; filter(ip) {
					used = append(used, ip.String())
				}
			}
			if strings.Join(used, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("media interfaces = %v, want %v", used, tc.want)
			}
		})
	}
}

// TestServePrivateNetworkChecksThisHostsSubnets proves that server setup itself
// applies the interface rules to the real interfaces of this machine.
func TestServePrivateNetworkChecksThisHostsSubnets(t *testing.T) {
	private := net.ParseIP(hostPrivateIPv4(t)).To4()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		network, ok := address.(*net.IPNet)
		if !ok || !network.IP.Equal(private) {
			continue
		}
		if ones, _ := network.Mask.Size(); ones > 30 {
			t.Skip("the private address is point-to-point")
		}
		broadcast := make(net.IP, net.IPv4len)
		for i := range broadcast {
			broadcast[i] = private[i] | ^network.Mask[i]
		}
		config := serveICEConfig{advertisedIP: broadcast, portMin: 42000, portMax: 42100, privateNetwork: true}
		if _, _, err := serveICEPeerSettings(config); err == nil {
			t.Fatal("server setup accepted this subnet's broadcast address")
		}
		config.advertisedIP = private
		if _, _, err := serveICEPeerSettings(config); err != nil {
			t.Fatalf("server setup rejected this machine's private address: %v", err)
		}
		return
	}
	t.Fatal("private interface address disappeared")
}

// TestServePrivateNetworkDeliversMedia runs the real signaling handlers and
// sends RTP from a publisher to a viewer through this machine's private address.
func TestServePrivateNetworkDeliversMedia(t *testing.T) {
	const adminKey = "hami-private-network-media-admin-key-32-bytes"
	private := hostPrivateIPv4(t)
	setServeICEEnv(t, "true", private, "42000", "42100")
	config, err := loadServeICEConfigForListenAddress("127.0.0.1:0")
	if err != nil {
		t.Fatalf("load private network config: %v", err)
	}
	settings, _, err := serveICEPeerSettings(config)
	if err != nil {
		t.Fatalf("serveICEPeerSettings: %v", err)
	}
	api, err := newServeSFUAPI(settings)
	if err != nil {
		t.Fatalf("newServeSFUAPI: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, adminKey, api)
	state := newServeState()
	state.openRoom(verifier.room)
	httpServer := httptest.NewServer(corsMiddleware(newBrowserServeMux(server, state, verifier, true)))
	t.Cleanup(httpServer.Close)
	client := &http.Client{Timeout: 10 * time.Second}

	const publisherID, viewerID, marker = "lan-publisher", "lan-viewer", byte(0x5a)
	publishToken, err := mintProductionToken(ctx, client, httpServer.URL, httpServer.URL, verifier.room, sfuTokenRolePublish, publisherID, "")
	if err != nil {
		t.Fatalf("mint publisher token: %v", err)
	}
	viewToken, err := mintProductionToken(ctx, client, httpServer.URL, httpServer.URL, verifier.room, sfuTokenRoleSubscribe, viewerID, "")
	if err != nil {
		t.Fatalf("mint viewer token: %v", err)
	}
	if _, _, err := startProductionPublisher(ctx, client, httpServer.URL, "", "", verifier.room, publisherID, viewToken); err == nil {
		t.Fatal("a viewer token could publish in private network mode")
	}
	publisher, track, err := startProductionPublisher(ctx, client, httpServer.URL, "", "", verifier.room, publisherID, publishToken)
	if err != nil {
		t.Fatalf("start publisher: %v", err)
	}
	t.Cleanup(publisher.close)
	feeder := startServeIsolationRTPFeeder(track, marker)
	t.Cleanup(func() { feeder.stopAndWait(t) })
	packets := make(chan productionRTPPacket, 4096)
	viewer, err := startProductionViewerObserving(ctx, client, httpServer.URL, verifier.room, viewerID, viewerID, publisherID, viewToken,
		func(packet productionRTPPacket) { packets <- packet })
	if err != nil {
		t.Fatalf("start viewer: %v", err)
	}
	t.Cleanup(viewer.close)
	assertServeRoomMedia(t, packets, marker, 10)

	for name, endpoint := range map[string]*productionPionClient{"publisher": publisher, "viewer": viewer} {
		candidates := 0
		for _, line := range strings.Split(endpoint.peer.RemoteDescription().SDP, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 8 || !strings.HasPrefix(fields[0], "a=candidate:") {
				continue
			}
			candidates++
			port, err := strconv.Atoi(fields[5])
			if err != nil || fields[4] != private || port < 42000 || port > 42100 {
				t.Fatalf("%s received candidate %q, want only the configured address and ports", name, line)
			}
		}
		if candidates == 0 {
			t.Fatalf("%s received no media candidate", name)
		}
	}
}

// TestServePrivateNetworkIgnoresClientCandidates sends an offer that tries to
// make the server open or reveal other addresses. The answer may hold only the
// configured address, and each media socket must listen on this machine's
// private address, never on a wildcard address.
func TestServePrivateNetworkIgnoresClientCandidates(t *testing.T) {
	private := hostPrivateIPv4(t)
	client, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.CreateDataChannel("audit", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := client.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	hostile := offer.SDP + strings.Join([]string{
		"a=candidate:1 1 tcp 2105458943 127.0.0.1 9 typ host tcptype passive",
		"a=candidate:2 1 tcp 2105458942 " + private + " 9 typ host tcptype passive",
		"a=candidate:3 1 tcp 2105458941 ::1 9 typ host tcptype passive",
		"a=candidate:4 1 udp 2130706431 127.0.0.1 9 typ host",
		"a=candidate:5 1 udp 16777215 127.0.0.1 9 typ relay raddr 127.0.0.1 rport 9",
	}, "\r\n") + "\r\n"
	for name, advertised := range map[string]string{"own address": private, "mapped address": "10.254.253.9"} {
		t.Run(name, func(t *testing.T) {
			settings, _, err := serveICEPeerSettings(serveICEConfig{
				advertisedIP: net.ParseIP(advertised), portMin: 42400, portMax: 42500, privateNetwork: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			api, err := newServeSFUAPI(settings)
			if err != nil {
				t.Fatal(err)
			}
			peer, err := api.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, err := answerM7HRemoteOffer(ctx, peer, hostile); err != nil {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Millisecond) // let the library act on every client candidate
			candidates := 0
			for _, line := range strings.Split(peer.LocalDescription().SDP, "\n") {
				fields := strings.Fields(line)
				if len(fields) < 8 || !strings.HasPrefix(fields[0], "a=candidate:") {
					continue
				}
				candidates++
				port, err := strconv.Atoi(fields[5])
				if err != nil || fields[2] != "udp" || fields[4] != advertised || port < 42400 || port > 42500 {
					t.Fatalf("server advertises %q, want only %s on the configured UDP ports", line, advertised)
				}
				loopback, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
				if err != nil {
					t.Fatalf("media port %d is also taken on 127.0.0.1, so its socket is a wildcard: %v", port, err)
				}
				_ = loopback.Close()
			}
			if candidates == 0 {
				t.Fatal("server advertises no media address")
			}
		})
	}
}

// TestServePrivateNetworkKeepsListenAddress starts serve mode in a child
// process: a private media address must not move or widen the HTTP listener.
func TestServePrivateNetworkKeepsListenAddress(t *testing.T) {
	if os.Getenv("HAMI_TEST_SERVE_CHILD") == "1" {
		if err := runServeMode("127.0.0.1:0", 4, capacityLimits{MaxPublishers: 1, MaxSubscribers: 1}, 1, 1); err != nil {
			t.Fatal(err)
		}
		return
	}
	private := hostPrivateIPv4(t)
	setServeICEEnv(t, "true", private, "42200", "42300")
	t.Setenv("HAMI_TEST_SERVE_CHILD", "1")
	t.Setenv("HAMI_SFU_HMAC_KEY", strings.Repeat("test-only-", 4))
	child := exec.Command(os.Args[0], "-test.run=^TestServePrivateNetworkKeepsListenAddress$")
	stderr, err := child.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill() })
	time.AfterFunc(20*time.Second, func() { _ = child.Process.Kill() })
	listen, output := "", ""
	for scanner := bufio.NewScanner(stderr); listen == "" && scanner.Scan(); {
		output += scanner.Text() + "\n"
		if _, rest, ok := strings.Cut(scanner.Text(), "serve: listening on "); ok {
			listen, _, _ = strings.Cut(rest, ",")
		}
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("HTTP listener = %q, want 127.0.0.1; output:\n%s", listen, output)
	}
	response, err := http.Get("http://" + listen + "/health")
	if err != nil {
		t.Fatalf("health check on the configured listener: %v", err)
	}
	_ = response.Body.Close()
	if connection, err := net.DialTimeout("tcp", net.JoinHostPort(private, port), 2*time.Second); err == nil {
		_ = connection.Close()
		t.Fatalf("HTTP listener is also reachable on %s", private)
	}
	if err := child.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, stderr)
	if err := child.Wait(); err != nil {
		t.Fatalf("serve did not stop cleanly: %v", err)
	}
}

// Every connection needs a UDP port. When none is free, a join used to succeed
// with an answer that holds no address, so the client waited for media that
// could not come and the slot stayed taken.
func TestServeRefusesJoinWithoutFreeMediaPort(t *testing.T) {
	taken, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := uint16(taken.LocalAddr().(*net.UDPAddr).Port)
	api := func(settings webrtc.SettingEngine) *webrtc.API {
		api, err := newServeSFUAPI(settings)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	settings, _, err := loopbackSettings(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	full := settings
	if err := full.SetEphemeralUDPPortRange(port, port); err != nil {
		t.Fatal(err)
	}
	server, verifier, _ := newBrowserServeTestServerWithAPI(t, "hami-no-free-port-admin-key-32-bytes!", api(settings))
	state := newServeState()
	state.openRoom(verifier.room)
	httpServer := httptest.NewServer(newBrowserServeMux(server, state, verifier, false))
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	token := func(id, role string) string {
		token, err := mintBrowserSFUTokenForRoom(verifier, verifier.room, id, role, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	publish := func(id string) (*productionPionClient, error) {
		client, _, err := startProductionPublisher(ctx, http.DefaultClient, httpServer.URL, "", "", verifier.room, id, token(id, sfuTokenRolePublish))
		return client, err
	}
	runtime, release, err := server.acquireRoom(verifier.room)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	host, track, err := startProductionPublisher(ctx, http.DefaultClient, httpServer.URL, "", "", verifier.room, "host", token("host", sfuTokenRolePublish))
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	feeder := startServeIsolationRTPFeeder(track, 1)
	defer feeder.stopAndWait(t)
	if err := runtime.router.waitForTracks(ctx, []sfuMediaSource{{key: sfuTrackKey{PublisherID: "host", TrackID: "video-0"}}}); err != nil {
		t.Fatal(err)
	}

	runtime.apis[0] = api(full)
	if _, err := publish("late-host"); err == nil || !strings.Contains(err.Error(), "HTTP 503") || !strings.Contains(err.Error(), "no free media port") {
		t.Fatalf("publish without a free port: %v, want HTTP 503 and the reason", err)
	}
	if _, err := startProductionViewer(ctx, http.DefaultClient, httpServer.URL, verifier.room, "viewer", "viewer", "host", token("viewer", sfuTokenRoleSubscribe)); err == nil ||
		!strings.Contains(err.Error(), "HTTP 503") || !strings.Contains(err.Error(), "no free media port") {
		t.Fatalf("subscribe without a free port: %v, want HTTP 503 and the reason", err)
	}
	if stats := server.statsSnapshot(); stats.Publishers != 1 || stats.Subscribers != 0 {
		t.Fatalf("%d publishers and %d subscribers after the refused joins, want 1 and 0", stats.Publishers, stats.Subscribers)
	}
	if publishers, subscribers := server.admission.counts(); publishers != 1 || subscribers != 0 {
		t.Fatalf("admission holds %d publishers and %d subscribers, want 1 and 0", publishers, subscribers)
	}
	runtime.router.mu.RLock()
	defer runtime.router.mu.RUnlock()
	if viewers, publishers := len(runtime.router.viewers), len(runtime.router.publishers); viewers != 0 || publishers != 1 {
		t.Fatalf("the router holds %d viewers and %d publishers, want 0 and 1", viewers, publishers)
	}
}

func TestServeWarnsWhenPortRangeIsSmallerThanItsLimits(t *testing.T) {
	config := serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10"), portMin: 40000, portMax: 40599}
	for _, test := range []struct {
		name                    string
		publishers, subscribers int
		warn                    bool
	}{
		{"exactly enough", 100, 500, false},
		{"one port short", 100, 501, true},
		{"unlimited viewers", 100, 0, true},
	} {
		got := config.portRangeWarning(capacityLimits{MaxPublishers: test.publishers, MaxSubscribers: test.subscribers})
		if (got != "") != test.warn || test.warn && !strings.Contains(got, "600 UDP ports") {
			t.Errorf("%s: warning %q", test.name, got)
		}
	}
	if got := (serveICEConfig{}).portRangeWarning(capacityLimits{MaxSubscribers: 1 << 20}); got != "" {
		t.Errorf("loopback mode, which has no port range, warns: %q", got)
	}
}

func TestServeLooksUpLocalNamesOnlyWhereItHelps(t *testing.T) {
	_, own, _ := net.ParseCIDR("203.0.113.0/24")
	own.IP = net.ParseIP("203.0.113.10")
	_, lan, _ := net.ParseCIDR("192.168.1.0/24")
	lan.IP = net.ParseIP("192.168.1.10")
	interfaces := []net.Addr{lan, own}
	for _, test := range []struct {
		name       string
		advertised string
		private    bool
		want       ice.MulticastDNSMode
	}{
		{"public address of this host", "203.0.113.10", false, ice.MulticastDNSModeDisabled},
		{"public address mapped by a router", "203.0.113.20", false, ice.MulticastDNSModeQueryOnly},
		{"private network", "192.168.1.10", true, ice.MulticastDNSModeQueryOnly},
	} {
		config := serveICEConfig{advertisedIP: net.ParseIP(test.advertised), portMin: 40000, portMax: 40100, privateNetwork: test.private}
		if got := serveMDNSMode(config, interfaces); got != test.want {
			t.Errorf("%s: mode %v, want %v", test.name, got, test.want)
		}
	}

	// The connections must get that mode. An address of this computer stands in
	// for the public address of a server.
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		ip := address.(*net.IPNet).IP.To4()
		if ip == nil || ip.IsLoopback() {
			continue
		}
		settings, _, err := serveICEPeerSettings(serveICEConfig{advertisedIP: ip, portMin: 40000, portMax: 40100})
		if err != nil {
			t.Fatal(err)
		}
		mode := reflect.ValueOf(settings).FieldByName("candidates").FieldByName("MulticastDNSMode")
		if got := ice.MulticastDNSMode(mode.Uint()); got != ice.MulticastDNSModeDisabled {
			t.Fatalf("connections use mode %v, want %v", got, ice.MulticastDNSModeDisabled)
		}
		return
	}
	t.Log("no address of this computer to check the connection settings with")
}
