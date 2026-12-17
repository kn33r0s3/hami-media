# Public media deployment requirements

Hami's HTTP signaling endpoint and its WebRTC media transport are separate network paths. A reverse proxy or HTTPS tunnel can make signaling reachable, but it does not make the SFU's UDP media sockets reachable.

## Required SFU configuration

For a public deployment, set the following on the Hami SFU process:

```sh
HAMI_SFU_REQUIRE_PUBLIC_ICE=true
HAMI_SFU_ICE_PUBLIC_IP=<public-ip-of-this-sfu>
HAMI_SFU_ICE_PORT_MIN=40000
HAMI_SFU_ICE_PORT_MAX=49151
```

The example SFU range is UDP 40000-49151 (9,152 ports). In browser serve mode, Pion allocates ICE UDP sockets from this range; no shared UDP mux is configured. Size the range for the expected concurrent publisher and subscriber PeerConnections, with headroom for the host's local interfaces. Keep it separate from the built-in TURN relay range (UDP 49152-59152). Open the entire configured range inbound in the host firewall, cloud security group, and any upstream NAT. The advertised IP must actually route to this host. Configuration does not open firewall ports or create NAT mappings.

Any serve listener other than an explicit numeric loopback address automatically requires public ICE configuration. That includes wildcard binds such as `0.0.0.0`, `::`, an empty host, and hostname binds. Startup fails when the advertised address/range is absent or incomplete, even when `HAMI_SFU_REQUIRE_PUBLIC_ICE` is unset or set to `false`. `HAMI_SFU_REQUIRE_PUBLIC_ICE=true` also enables this requirement for loopback listeners, which is useful for deployment checks. This prevents a public signaling deployment from silently using the development default, which is loopback-only and cannot connect clients on other devices.

The `-serve-public-ip` flag sets the advertised IP, but the UDP port range still must be configured and reachable. Do not set a guessed address: use the actual public address assigned or routed to the SFU host.

## Hami Live room admission

The Hami Live application grants a maximum of ten host seats per room. The
included Linux systemd unit enforces that same media-plane limit with
`-max-room-publishers=10`; do not remove it while deploying the Hami Live
example. Serve mode also has a process-wide default of 100 publishers and
500 subscribers, shared across all rooms. These numbers are admission
ceilings, not a capacity benchmark. The default deployment therefore does
not support 5,000 concurrent viewers. Raising the process subscriber cap
requires matched-load testing, measured egress, CPU/RAM headroom and a
sustained multi-room soak on the target server.

## TURN fallback

When clients may be behind networks that block direct UDP, configure a separately reachable TURN service and provide Hami with the TURN URL and REST shared secret. For example:

~~~sh
HAMI_SFU_TURN_URL=turn:turn.example.com:3478?transport=udp
HAMI_SFU_TURN_REST_SECRET_FILE=/run/secrets/hami-turn-rest
HAMI_SFU_TURN_LISTEN=0.0.0.0:3478
HAMI_SFU_TURN_RELAY_IP=<public-ip-of-turn-host>
~~~

Use the same REST shared-secret file on both the Hami SFU and TURN-server processes. The URL clients receive must be externally reachable; REST mode rejects loopback, localhost, private, link-local, unspecified, and malformed TURN endpoints. Hami issues short-lived TURN credentials from the server-side secret; the secret itself must never be sent to clients. Open inbound UDP 3478 and the TURN relay allocation range UDP 49152-59152 on the TURN host. The Hami -mode=turn-server process is a separate service and is not automatically exposed by an HTTP reverse proxy.

A TURN URL in a token is not proof that relay works. Verify an actual TURN allocation, a nominated `relay` candidate on both endpoints, and media packets flowing through the relay.

## Verification requirements

A deployment is not media-ready merely because the web page, token endpoint, or room signaling works. Verify from two devices on distinct networks:

1. Both peers complete ICE and DTLS, with a nominated candidate pair whose remote address is reachable.
2. The SFU records publisher RTP ingress and subscriber RTP forwarding.
3. The remote viewer receives and plays real audio/video.
4. For TURN fallback, force relay-only ICE and verify relay allocations and forwarded media.

The managed HTTPS preview sandbox used for UI checks exposes its HTTP route only; it does not expose the SFU's raw UDP media port range. It is therefore suitable for signaling/UI and local regression checks, not for proving cross-device WebRTC media. A public UDP-capable host or a reachable external TURN relay is required for that proof.
