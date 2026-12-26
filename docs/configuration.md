# Configuration

Run `go run . -h` for the full flag list from the current source tree. This page covers the flags and settings you will actually touch.

## Modes

One binary, several public modes. `-mode` picks the job.

| Mode | What it does |
|---|---|
| `pair` (default) | One publisher, one viewer, on this machine. The smoke test. |
| `sfu` | Local SFU proof run. |
| `sfu-single` | The scale proof: N publishers, M viewers each, one room. |
| `sfu-cascade` | SFU proof across worker processes. |
| `serve` | Browser-facing HTTP/WebRTC server with a room registry and built-in example pages. |
| `mint-token` | Print one client token and exit. |
| `mint-browser-token` | Print one short-lived browser token and exit. |
| `turn-server` | Run the standalone TURN relay until stopped. |

Internal proof and server modes are hidden by default. Pass `-dev` to
use `m1h`–`m7h`, `m9h`, `audio-rung1`, or the harness-only `m7h-sfu`
server process. These modes are intended for local development and
benchmarking, not normal operation.

## Scale flags (`-mode sfu-single`)

| Flag | Default | Meaning |
|---|---|---|
| `-sfu-publishers` | 1 | Publisher count (1–3000). |
| `-sfu-viewers-per-publisher` | 1 | Viewers per publisher (1–500). |
| `-sfu-cells` | 1 | Split the run across N worker processes. 1 is one process. |
| `-sfu-cell-index` | 0 | Which worker this process is (set by the parent). |
| `-sfu-score-mode` | `strict` | `strict` or `dissolve`. Dissolve allows a small fraction of late frames. |
| `-sfu-max-p99` | 150 ms | Worst allowed p99 frame latency for dissolve scoring. |
| `-sfu-max-dissolved` | 0.01 | Worst allowed fraction of dissolved (late) frames. |
| `-allow-unsafe-host` | false | Skip the host health check. Only for runs you fully control. |
| `-max-heap-bytes` | 0 | Stop the run when Go heap use passes this many bytes. 0 turns it off. |
| `-nack-max-queue-age` | (built in) | Drop RTP older than this from the retransmit queue. |
| `-video-file` | — | H.264 source file. Required for video modes. |
| `-duration` | 3 s | How long to send media. |
| `-metrics-listen` | — | Optional loopback-only Prometheus endpoint, e.g. `127.0.0.1:9464`. |

Hard caps in the code: 500 viewers per publisher, 10,000 viewers total. A run above those is refused.

## Server flags (`-mode m7h-sfu`)

The server process is started by the harness, not by hand. It inherits its listening socket on file descriptor 3 and takes its Bearer token from `-m7h-sfu-token` (or from file descriptor 4). Do not put the token on the command line in shared logs: any process on the same machine can read it from `ps`.

### Capacity flags (`-mode m7h-sfu`)

| Flag | Default | Meaning |
|---|---|---|
| `-auto-capacity` | true | Detect the device at startup and use it for the default limits. If CPU/RAM detection fails, use a 1-publisher / 1-viewer starter cap rather than assuming a high-end machine. `false` uses the highest measured anchor instead. |
| `-max-publishers` | 0 | Maximum concurrent publishers. 0 means use the auto-detected limit. An explicit number is never lowered. An explicit 0 means unlimited. |
| `-max-subscribers` | 0 | Maximum concurrent viewers. Same rules as `-max-publishers`. |
| `-max-rooms` | 5000 | Maximum concurrently managed room identities (software ceiling, not a measured scale guarantee). |
| `-max-room-publishers` | 0 | Per-room publisher limit; 0 inherits the process limit. |
| `-max-room-subscribers` | 0 | Per-room subscriber limit; 0 inherits the process limit. |
| `-max-heap-bytes` | derived | M7-H service mode derives a heap guard from its viewer limit. An explicit value overrides it; 0 disables the heap guard. |

Check the detector's answer without starting a server: `go run . capacity`. It prints the device, the recommended limits, the scale factor, and the anchors. It takes no arguments.

The default room is created at startup. In `serve` mode, set
`HAMI_ADMIN_KEY` to a secret of at least 32 bytes to enable authenticated
`POST /admin/rooms`, `GET /admin/rooms`, and `DELETE /admin/rooms/{room}`.
The same key protects `GET /metrics` on the browser-facing serve listener.
Keep it server-side; metrics access fails closed when the key is unavailable.
These controls do not imply that the room ceiling has been benchmarked;
consult the current multi-room verification status before production sizing.

## Browser token flags (`-mode mint-browser-token`)

| Flag | Default | Meaning |
|---|---|---|
| `-browser-token-room` | `HAMI_SFU_ROOM` or `default` | Room for the short-lived browser token. |
| `-browser-token-subject` | — | Identity for the browser token. Required. |
| `-browser-token-role` | — | `publish`, `subscribe`, or `relay`. Required. Relay is for the experimental direct-peer path. |
| `-browser-token-ttl` | 10 min | Requested token lifetime; TURN REST mode caps it at the TURN credential lifetime. |

The command uses the selected room and configured HMAC key. Run it on a
trusted host and protect its stdout: the token contains short-lived TURN
credentials when TURN REST mode is enabled. `-token-room` and
`-browser-token-room` can name any active room hosted by the process.

Browser publisher tokens include both `publish` and `subscribe` roles so the
streamer page can use room events and chat. Viewer tokens grant `subscribe`
only.
Relay tokens include `relay` and `subscribe`; use them only for the
experimental direct-peer path.

## Serve flags (`-mode serve`)

| Flag | Default | Meaning |
|---|---|---|
| `-serve-listen` | `127.0.0.1:8080` | HTTP listen address. |
| `-serve-public-ip` | — | Explicit public ICE candidate address (IPv4 or IPv6); equivalent to `HAMI_SFU_ICE_PUBLIC_IP`. Configure the matching UDP port range and firewall separately. A private address also needs `HAMI_SFU_ICE_PRIVATE_NETWORK=true`. |
| `-max-publishers` | 100 | Process-wide publisher admission cap. |
| `-max-subscribers` | 500 | Process-wide subscriber admission cap. |
| `-max-rooms` | 5000 | Maximum room identity count. This is a software ceiling, not a measured safe capacity or active-media-room guarantee. |
| `-max-room-publishers` | inherit | Optional per-room publisher cap. |
| `-max-room-subscribers` | inherit | Optional per-room subscriber cap. |

These are admission limits, not capacity claims. `serve` remains
loopback-only for media unless a globally routable ICE address and both UDP
port bounds are configured. The operator must also route the entire UDP range
to the server. `-mode=serve` does not provide TLS termination; put its HTTP
listener behind a trusted HTTPS reverse proxy before using remote browsers.
The automatic `/browser-token` endpoint is available only when the server
listens on loopback; remote clients need operator-minted tokens.

## Token flags (`-mode mint-token`)

| Flag | Default | Meaning |
|---|---|---|
| `-token-room` | `HAMI_SFU_ROOM` or `default` | The room the token is for. |
| `-token-roles` | `publish,subscribe` | Roles in the token. |
| `-token-subject` | — | Who the token is for. Required. |
| `-token-ttl` | 1 h | How long the token lives. |

## TURN flags (`-mode turn-server`)

| Flag | Default | Meaning |
|---|---|---|
| `-turn-listen` | `HAMI_SFU_TURN_LISTEN` or `127.0.0.1:3478` | Where the TURN server listens. |

Optional TCP and TLS listeners are configured with the environment variables
below. TLS requires both a certificate and private key file. These settings
do not establish remote reachability or TLS media support.

## Environment variables

| Variable | Meaning |
|---|---|
| `HAMI_SFU_HMAC_KEY_FILE` | Path to a file holding the HMAC key. Preferred. File should be `0600`. |
| `HAMI_SFU_HMAC_KEY` | The HMAC key itself. Set only one of this and the file. |
| `HAMI_SFU_ROOM` | Default room created at startup. Default `default`. |
| `HAMI_ADMIN_KEY` | Optional bearer secret for room-management APIs and browser serve `/metrics`; minimum 32 bytes. The server refuses to start with the published `REPLACE_WITH…` placeholder. The same applies to the HMAC key and the TURN REST secret. |
| `HAMI_SFU_TURN_URL` | TURN URL clients use. Default `turn:127.0.0.1:3478`. |
| `HAMI_SFU_TURN_USERNAME` | TURN username. |
| `HAMI_SFU_TURN_PASSWORD` | TURN password. |
| `HAMI_SFU_TURN_PASSWORD_FILE` | Path to a file holding the TURN password. Preferred. |
| `HAMI_SFU_TURN_REALM` | TURN realm. Default `hami`. |
| `HAMI_SFU_TURN_LISTEN` | Where `-mode turn-server` listens. Default `127.0.0.1:3478`. |
| `HAMI_SFU_TURN_TCP_LISTEN` | Optional TCP TURN listener address; unset disables it. |
| `HAMI_SFU_TURN_TLS_LISTEN` | Optional TLS TURN listener address; requires the TLS certificate and key variables. |
| `HAMI_SFU_TURN_TLS_CERT_FILE` | Certificate file for the optional TLS TURN listener. |
| `HAMI_SFU_TURN_TLS_KEY_FILE` | Private key file for the optional TLS TURN listener. |
| `HAMI_SFU_TURN_REST_SECRET` | TURN REST shared secret. Keep it server-side; do not place it in browser configuration. |
| `HAMI_SFU_TURN_REST_SECRET_FILE` | Owner-only file containing the TURN REST shared secret; set instead of the direct secret variable. |
| `HAMI_SFU_TURN_RELAY_IP` | Explicit routable relay address required for TURN REST mode. |
| `HAMI_SFU_TURN_SFU_ONLY` | Boolean, default off. The TURN server then relays only over UDP and only to `HAMI_SFU_ICE_PUBLIC_IP`, ports `HAMI_SFU_ICE_PORT_MIN` to `HAMI_SFU_ICE_PORT_MAX`. Needs TURN REST mode. Do not use it with direct peer connections (`HamiDirectPeer`), which need other addresses. |
| `HAMI_TRUSTED_PROXY_CIDRS` | Comma-separated proxy IPs/CIDRs. `X-Forwarded-For` is used only when the request's TCP peer matches one of these trusted proxies. |
| `HAMI_SFU_ICE_PUBLIC_IP` | Public ICE candidate address for `serve`; IPv4 or IPv6. The ICE network type (UDP4 or UDP6) is selected from the address family. Required with both ICE port bounds. Must be globally routable (rejects loopback, link-local, RFC 1918, and IPv6 ULA) unless `HAMI_SFU_ICE_PRIVATE_NETWORK` is on. |
| `HAMI_SFU_ICE_PRIVATE_NETWORK` | Boolean, default off. For trusted local networks: `HAMI_SFU_ICE_PUBLIC_IP` must then be an RFC 1918 or IPv6 unique local address, and media sockets never listen on a public address. It is not a firewall, and name lookup sockets still listen on every interface. Cannot be combined with `HAMI_SFU_REQUIRE_PUBLIC_ICE=true` or TURN REST credentials. See [private network deployment](public-media-deployment.md#private-network-deployment). |
| `HAMI_SFU_ICE_PORT_MIN` | Lowest UDP port in the public ICE range. |
| `HAMI_SFU_ICE_PORT_MAX` | Highest UDP port in the public ICE range. |
| `HAMI_SFU_EGRESS_SHARDS` | Egress shard count, 0–32. 0 is the default. |
| `GOMEMLIMIT` | Go heap limit. If unset, the binary sets a 4 GiB default; M7-H service mode lowers it to the derived heap budget when that budget is smaller. |
| `GOGC` | Go GC target percentage. Default 100. Lower values collect more often (less heap, more CPU); aggressive values cost frames — GOGC 20 lost frames on 3 of 20 tracks at 20 x 8,000, GOGC 50 lost frames on 1 track, default lost none. |
| `HAMI_HEAP_PROFILE_PATH` | Write a heap profile when heap use passes `HAMI_HEAP_PROFILE_AT_BYTES` (default 512 MiB). |
| `HAMI_CPU_PROFILE_PATH` | Write a CPU profile, starting after `HAMI_CPU_PROFILE_DELAY` (default 90 s) for `HAMI_CPU_PROFILE_WINDOW`. |
| `HAMI_READQUEUE_SAMPLE` | Set to `1` to sample the read queue (diagnostics only). |

The HMAC key must be at least 32 characters. The server refuses to start without it. The key is never printed or logged.

## Heap and memory

- The binary sets a 4 GiB Go heap limit when `GOMEMLIMIT` is unset. M7-H service mode lowers that target to its viewer-based heap budget when smaller. A bare run cannot grow without limit.
- `-mode sfu-single` and `-mode m9h` pick a heap budget from the viewer count unless you pass `-max-heap-bytes`. M7-H SFU service mode also derives a default heap budget from its effective viewer limit. These are protective estimates, not measured low-end capacity guarantees. The process stops cleanly when the heap budget is hit.
- The host health check wants used swap at most 512 MiB when the machine holds a swap pool, or 8 GiB of free memory when it has no swap pool at all (as after a reboot), and 10 GiB of free disk. See [capacity.md](capacity.md). One edge case is open: a swap total reading 0 twice is treated as unknown and fails closed (never healthy), so no-swap protection is unverified in that edge case until the zero-reading glitch is identified.
- Tuned configs measured at 20 x 8,000 (strict): the default env (GOMEMLIMIT 10 GiB, default GC) passed 3 times at p99 24–26 ms, peak RSS 4.69–5.67 GiB; GOMEMLIMIT 6 GiB + GOGC 50 passed once at p99 24.39 ms, peak RSS 5.115 GiB. Run-to-run RSS spread is ~1 GiB, so neither config is proven better on memory — the default env wins on frame-cleanliness (2/2 strict passes with zero short frames). See REPORT.md §4.5.
