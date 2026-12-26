# Public media deployment requirements

Hami's HTTP signaling endpoint and its WebRTC media transport are separate network paths. A reverse proxy or HTTPS tunnel can make signaling reachable, but it does not make the SFU's UDP media sockets reachable.

## Choose a profile

| Profile | Settings | Status |
|---|---|---|
| Local development | Default: `-serve-listen 127.0.0.1:8080`. `/browser-token` issues tokens to this machine | Tested locally |
| Private network | `HAMI_SFU_ICE_PRIVATE_NETWORK=true`; see [private network deployment](#private-network-deployment) | Tested on one machine; no test between two devices has passed |
| One public server | The settings below, an HTTPS reverse proxy, and TURN for restrictive networks | Local tests only; no public test has passed |
| Several servers | None | Not implemented |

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

Each publisher and each viewer connection uses one UDP port, so the range needs at least as many ports as `-max-publishers` plus `-max-subscribers`. `serve` warns at startup when it is smaller, and a join that finds no free port gets HTTP 503.

The `-serve-public-ip` flag sets the advertised IP, but the UDP port range still must be configured and reachable. Do not set a guessed address: use the actual public address assigned or routed to the SFU host.

## Private network deployment

By default `serve` refuses to advertise a private address, because clients on the internet cannot reach it. To serve only a trusted local network, opt in and name the address:

```sh
HAMI_SFU_ICE_PRIVATE_NETWORK=true
HAMI_SFU_ICE_PUBLIC_IP=192.168.1.10
HAMI_SFU_ICE_PORT_MIN=40000
HAMI_SFU_ICE_PORT_MAX=49151
```

Start the server with `-serve-listen 192.168.1.10:8080`, so that signaling also stays on that network. The advertised address never changes the listen address.

- **Accepted addresses:** `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` and IPv6 `fc00::/7` only. Public, shared (`100.64.0.0/10`), loopback, link-local, multicast, unspecified and broadcast addresses are rejected, and so is the network or broadcast address of a subnet on this host.
- **Media sockets:** if this host owns the address, media listens only on that address. If a container or router maps it, media listens on each of this host's private addresses of the same IP family, and never on a public one. Startup fails when there is none. Other UDP sockets listen more widely; see [advertised and listening addresses](#advertised-and-listening-addresses).
- **Conflicts:** startup fails with `HAMI_SFU_REQUIRE_PUBLIC_ICE=true` or with TURN REST credentials, which both require a public address.
- **Address changes:** give the server a fixed address. It must be restarted when the address changes.
- **Browsers:** they allow camera and microphone capture only on HTTPS pages or `localhost`, so publishing from another device still needs HTTPS.

### This is not a firewall

Private network mode is for trusted networks. It chooses the address that clients receive and keeps media sockets off this host's public addresses. It does not close the wildcard name lookup sockets listed below. It does not check which network a client comes from, and it does not limit the HTTP listener.

- Restrict TCP signaling and the UDP range to the intended network with your own firewall, and block all other inbound traffic. Hami does not change firewall rules.
- Do not rely on the listening address alone. A socket on a private address is not tied to one network card: some systems, including Linux by default, can accept a packet for that address through another card.
- Do not publish the signaling endpoint through a port forward, a tunnel or a public reverse proxy. A client that joins with a valid token receives the private address in the connection answer. This reveals part of your internal network, even when the client cannot reach it.
- Other devices, VPN users and guests on the same network can reach the server unless you block them. Tokens, roles and room checks work as before and are still required.

## Advertised and listening addresses

The advertised address is what clients are told to connect to. It does not decide where `serve` listens. In every mode, the connection answer contains only the advertised address, whatever candidates the client sends. `serve` uses no STUN or TURN server for its own side, so it never discovers or advertises another address.

| Socket | Local default | Public address | Private network mode |
|---|---|---|---|
| Signaling (TCP) | `-serve-listen` | `-serve-listen` | `-serve-listen` |
| Media (UDP) | `127.0.0.1`, random port | Every non-loopback address of the same IP family, configured ports | The advertised address, or this host's private addresses if it is mapped, configured ports |
| Name lookup (UDP 5353) | None | None if this host has the public address on an interface. If the address is mapped (NAT), wildcard: `0.0.0.0`, or `::` with an IPv6 address | Wildcard, as for a mapped address |
| Name lookup replies (UDP) | None | The same rule; wildcard: `0.0.0.0` and `::`, two random ports | Two random ports |

Media and name lookup sockets are opened for each connected publisher and viewer, and closed when they leave. No media socket listens on a wildcard address.

**Name lookup** resolves the `.local` names that browsers send in place of their own local addresses. These sockets carry no media and answer no queries, but they are reachable on every interface, and the two reply ports are outside the configured UDP range. `serve` opens them only where a client can be on the same local network: behind a mapped address and in private network mode. No setting changes this. Do not open these ports in a firewall. Hami may then fail to look up a `.local` name, but in a local test a client whose name could not be resolved still connected, because it contacts the server first.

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

## HTTP/2 for browser signaling

Each joined browser tab holds one server-sent event stream open. Over plain
HTTP/1.1, browsers allow about six connections per host for one profile, so a
person with six or more Hami tabs open can see new joins time out after 15
seconds. Separate users are not affected. Serve browsers through a reverse
proxy that speaks HTTP/2 to avoid this.

## TURN fallback

When clients may be behind networks that block direct UDP, configure a separately reachable TURN service and provide Hami with the TURN URL and REST shared secret. For example:

~~~sh
HAMI_SFU_TURN_URL=turn:turn.example.com:3478?transport=udp
HAMI_SFU_TURN_REST_SECRET_FILE=/run/secrets/hami-turn-rest
HAMI_SFU_TURN_LISTEN=0.0.0.0:3478
HAMI_SFU_TURN_RELAY_IP=<public-ip-of-turn-host>
~~~

Use the same REST shared-secret file on both the Hami SFU and TURN-server processes. The URL clients receive must be externally reachable; REST mode rejects loopback, localhost, private, link-local, unspecified, and malformed TURN endpoints. Hami issues short-lived TURN credentials from the server-side secret; the secret itself must never be sent to clients. Open inbound UDP 3478 and the TURN relay allocation range UDP 49152-59152 on the TURN host. The Hami -mode=turn-server process is a separate service and is not automatically exposed by an HTTP reverse proxy.

The TURN server refuses to relay to loopback, link-local, multicast and private addresses, including `100.64.0.0/10`, so that a viewer cannot use it to reach internal services. If its own relay address is private, private peers are allowed. The SFU must therefore advertise a public address to clients that use a public TURN server.

A REST credential's expiry limits only the opening of a relay connection; a running one may be kept up to 24 hours longer. If your clients use only the SFU, set `HAMI_SFU_TURN_SFU_ONLY=true` on the TURN host. The relay then reaches the media ports of `HAMI_SFU_ICE_PUBLIC_IP` and nothing else, also when both run on one host, so a viewer's credential is no use for other traffic.

A TURN URL in a token is not proof that relay works. Verify an actual TURN allocation, a nominated `relay` candidate on both endpoints, and media packets flowing through the relay.

## Verification requirements

A deployment is not media-ready merely because the web page, token endpoint, or room signaling works. Verify from two devices on distinct networks:

1. Both peers complete ICE and DTLS, with a nominated candidate pair whose remote address is reachable.
2. The SFU records publisher RTP ingress and subscriber RTP forwarding.
3. The remote viewer receives and plays real audio/video.
4. For TURN fallback, force relay-only ICE and verify relay allocations and forwarded media.

The managed HTTPS preview sandbox used for UI checks exposes its HTTP route only; it does not expose the SFU's raw UDP media port range. It is therefore suitable for signaling/UI and local regression checks, not for proving cross-device WebRTC media. A public UDP-capable host or a reachable external TURN relay is required for that proof.
