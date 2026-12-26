# TURN

Some viewers sit behind routers that block direct UDP. For them, the server relays video through TURN. Without it, those viewers cannot connect at all.

## Run the TURN server

```sh
export HAMI_SFU_TURN_USERNAME=relay
export HAMI_SFU_TURN_PASSWORD_FILE=/path/to/turn-password.txt
./hami-media -mode turn-server
```

It listens until you stop it. Default listen address is `127.0.0.1:3478`. Change it with `-turn-listen` or `HAMI_SFU_TURN_LISTEN`.

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `HAMI_SFU_TURN_URL` | `turn:127.0.0.1:3478` | The TURN URL clients use. |
| `HAMI_SFU_TURN_USERNAME` | — | TURN username. Required. |
| `HAMI_SFU_TURN_PASSWORD` | — | TURN password. |
| `HAMI_SFU_TURN_PASSWORD_FILE` | — | Path to a file holding the TURN password. Preferred. |
| `HAMI_SFU_TURN_REALM` | `hami` | TURN realm. |
| `HAMI_SFU_TURN_LISTEN` | `127.0.0.1:3478` | Where the server listens. |
| `HAMI_SFU_TURN_TCP_LISTEN` | — | Optional TCP TURN listener address. |
| `HAMI_SFU_TURN_TLS_LISTEN` | — | Optional TLS TURN listener address; requires the certificate and key below. |
| `HAMI_SFU_TURN_TLS_CERT_FILE` | — | Certificate file for the optional TLS listener. |
| `HAMI_SFU_TURN_TLS_KEY_FILE` | — | Private key file for the optional TLS listener. |

Set the password in exactly one place: file or environment, not both. The server refuses to start without a username and a password.

## How clients use it

With `HAMI_SFU_TURN_REST_SECRET_FILE`, a credential is short-lived. Its expiry is the last moment to open a relay connection. A connection that is already open may run up to 24 hours longer, because a browser cannot change the credential of a running connection. `HAMI_SFU_TURN_SFU_ONLY=true` limits the relay to the SFU's address and media ports. One person may hold 40 relay connections at a time.

Clients get the TURN URL as an ICE server in their WebRTC setup. The server hands out the URL from `HAMI_SFU_TURN_URL`. A client behind a strict NAT connects through the relay and receives frames. A client that can connect directly does not need it.

## Public-network requirements

The default listener is loopback-only and cannot serve another machine. A
remote relay needs a publicly routed host, an externally reachable TURN URL,
and matching firewall/NAT rules. In REST mode, configure the same
`HAMI_SFU_TURN_REST_SECRET_FILE` for the SFU and relay processes, set
`HAMI_SFU_TURN_URL` and `HAMI_SFU_TURN_RELAY_IP`, and configure the SFU's
public ICE address and UDP range. See the [configuration reference](configuration.md#turn-flags-mode-turn-server)
for the complete settings.

The standalone `turn-server` mode listens for TURN over UDP by default and can
also bind optional TCP and TLS listeners with the settings above. Allow
inbound traffic on each configured listener, the UDP relay allocation range
(49152–59152), and the SFU's configured UDP range. The TLS listener requires
both certificate and key files. The code wires these listeners into the
standalone server, but test evidence is limited: local UDP and TCP relay-media
tests exist, while the TLS test proves only a listener handshake. TURN/TLS
media and public/external reachability have not been verified. An HTTPS tunnel
for the web page does not expose the SFU or TURN media ports.

## What is proven, what is not

- `TestSFUTURNRelayCarriesMedia` and `TestSFUTURNTCPCarriesMedia` cover local
  UDP and TCP relay media. A prior local run recorded both as passing.
  `TestClusterCTURNTCPAndTLSListeners` covers TCP listener dialing and a
  TLS 1.2+ handshake; it does not prove TURN/TLS allocation or media.
- A client behind a real NAT, with direct UDP unavailable, using a remote
  relay and receiving media requires a second machine on a real network.
  Loopback does not count. Public/external TURN reachability and that gate
  remain unverified.
