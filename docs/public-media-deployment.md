# Public media deployment requirements

Hami's HTTP signaling endpoint and its WebRTC media transport are separate network paths. A reverse proxy or HTTPS tunnel can make signaling reachable, but it does not make the SFU's UDP media sockets reachable.

## Required SFU configuration

For a public deployment, set the following on the Hami SFU process:

```sh
HAMI_SFU_REQUIRE_PUBLIC_ICE=true
HAMI_SFU_ICE_PUBLIC_IP=<public-ip-of-this-sfu>
HAMI_SFU_ICE_PORT_MIN=40000
HAMI_SFU_ICE_PORT_MAX=41000
```

The UDP range is an example; choose a range sized for the deployment and open the entire configured range inbound in the host firewall, cloud security group, and any upstream NAT. The advertised IP must actually route to this host. The server uses the configured address and range for ICE host candidates; configuration does not open firewall ports or create NAT mappings.

`HAMI_SFU_REQUIRE_PUBLIC_ICE=true` makes startup fail when public ICE address/range settings are absent or incomplete. This prevents a public signaling deployment from silently using the development default, which is loopback-only and cannot connect clients on other devices. Leave the flag unset only for local same-machine development and tests.

The `-serve-public-ip` flag sets the advertised IP, but the UDP port range still must be configured and reachable. Do not set a guessed address: use the actual public address assigned or routed to the SFU host.

## TURN fallback

When clients may be behind networks that block direct UDP, configure a separately reachable TURN service and provide Hami with the TURN URL and REST shared secret. Hami issues short-lived TURN credentials from the server-side secret; the secret itself must never be sent to clients. The TURN listener and relay UDP port range must be exposed on the TURN host. The Hami `-mode=turn-server` process is a separate service and is not automatically exposed by an HTTP reverse proxy.

A TURN URL in a token is not proof that relay works. Verify an actual TURN allocation, a nominated `relay` candidate on both endpoints, and media packets flowing through the relay.

## Verification requirements

A deployment is not media-ready merely because the web page, token endpoint, or room signaling works. Verify from two devices on distinct networks:

1. Both peers complete ICE and DTLS, with a nominated candidate pair whose remote address is reachable.
2. The SFU records publisher RTP ingress and subscriber RTP forwarding.
3. The remote viewer receives and plays real audio/video.
4. For TURN fallback, force relay-only ICE and verify relay allocations and forwarded media.

The managed HTTPS preview sandbox used for UI checks exposes its HTTP route only; it does not expose the SFU's raw UDP media port range. It is therefore suitable for signaling/UI and local regression checks, not for proving cross-device WebRTC media. A public UDP-capable host or a reachable external TURN relay is required for that proof.
