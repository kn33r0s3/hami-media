[← Back to wiki home](Home.md)

# Configuration reference

Use `go run . -h` from the repository root for the current flag descriptions and defaults. The repository’s [configuration guide](../configuration.md) is canonical for behavior and safety details; this page is a navigable summary, not a replacement for that guide.

`-mode` selects the operation. `capacity` is a separate subcommand (`go run . capacity`), not a `-mode` value. The help summary lists public modes; internal proof/server modes require `-dev` where supported.

## General and media-input flags

| Flag | Current help default / constraint | Purpose |
|---|---|---|
| `-mode` | `pair` | Selects `pair`, `sfu`, `sfu-single`, `sfu-cascade`, `turn-server`, `mint-token`, `mint-browser-token`, or `serve`. |
| `-dev` | `false` | Enables internal proof and server modes. |
| `-video-file` | unset | Local Annex-B H.264 input; required by video proof modes. |
| `-frame-rate` | required with `--video-file` in help; 1–120 fps | Frame rate for the raw H.264 source where the selected proof uses it. |
| `-duration` | `3s` | Local media-send duration; must be positive. |
| `-metrics-listen` | unset | Optional loopback-only Prometheus endpoint. |
| `-audio-speakers` | `10` | Speaker count for the internal `audio-rung1` mode. |
| `-audio-listeners` | `100` | Listener count for the internal `audio-rung1` mode. |

## Local proof and scale flags

| Flag | Current help default / constraint | Purpose |
|---|---|---|
| `-sfu-publishers` | `1`; 1–3000 | Publisher count for `sfu-single`. |
| `-sfu-viewers-per-publisher` | `1`; 1–500; total capped at 10000 | Viewer count per publisher for `sfu-single`. |
| `-sfu-cells` | `1` | Split `sfu-single` work across worker processes; values above one are supported only in `sfu-single`. |
| `-sfu-cell-index` | `0` | Zero-based worker index used by the cell-sharded run. |
| `-sfu-score-mode` | `strict` | `strict` or `dissolve`; dissolve scoring is only for `sfu-single`. |
| `-sfu-max-p99` | `150ms` | Maximum delivered-frame p99 latency for dissolve scoring. |
| `-sfu-max-dissolved` | `0.01`; 0–1 | Maximum dissolved fraction for dissolve scoring. |
| `-allow-unsafe-host` | `false` | Explicitly bypasses the scale-proof host preflight/watchdog. Do not use to bypass a failed safety gate. |
| `-max-heap-bytes` | `0` | Heap-allocation safety budget; mode-specific defaults may be derived when unset. Zero disables this budget guard. It is not a total RSS cap. |
| `-nack-max-queue-age` | `500ms` | Maximum retransmit queue age and related retransmit/cache windows. |
| `-sfu-frame-diagnostic-output` | unset | Exclusive-created JSONL output for selected-frame diagnostics in `sfu-single`. |
| `-sfu-frame-diagnostic-ids` | built-in list | RTP timestamps to trace when frame diagnostics are enabled; maximum 64. |
| `-sfu-frame-diagnostic-max-records` | `50000`; 1–100000 | Maximum JSONL records for selected-frame diagnostics. |
| `-m7h-viewers` | `3000`; 1–3000 | Pair count for internal M7-H mode. |
| `-m7h-cpu-profile` | unset | Prefix/path for a bounded M7-H CPU profile. |
| `-m7h-goroutine-profile` | unset | Path prefix for M7-H goroutine profiles. |
| `-m7h-heap-profile` | unset | Path prefix for M7-H heap profiles. |

The scale proof has hard limits of 500 viewers per publisher and 10,000 viewers total. These are not raised by supplying flags. The safety preflight and watchdog remain in force unless explicitly bypassed; do not bypass them to force a run.

## Capacity/service flags

These flags are primarily for the internal `m7h-sfu` service process, which is started by the harness. See the [configuration guide](../configuration.md#server-flags-mode-m7h-sfu) and [capacity guide](../capacity.md).

| Flag | Current help default / constraint | Purpose |
|---|---|---|
| `-auto-capacity` | `true` | Detect device capability for default publisher/subscriber limits. |
| `-max-publishers` | `0` | Maximum publishers; zero means use the detected or measured limit unless explicitly supplied as zero, which means unlimited. |
| `-max-subscribers` | `0` | Maximum subscribers/viewers; same zero semantics as `-max-publishers`. |
| `-m7h-sfu-token` | unset | Private token for the local M7-H router process. Avoid exposing tokens in shared command histories or logs. |

## Token-minting flags

### `mint-token`

| Flag | Current help default | Purpose |
|---|---|---|
| `-token-room` | `HAMI_SFU_ROOM` or `default` | Room for the token. |
| `-token-roles` | `publish,subscribe` | Comma-separated token roles. |
| `-token-subject` | unset | Required subject identity. |
| `-token-ttl` | `1h` | Token lifetime. |

### `mint-browser-token`

| Flag | Current help default | Purpose |
|---|---|---|
| `-browser-token-role` | unset | Required role: `publish` or `subscribe`. |
| `-browser-token-subject` | unset | Required browser identity. |
| `-browser-token-ttl` | `10m` | Requested lifetime; when TURN REST is configured, token lifetime is limited by the TURN credential lifetime. |

Both minting modes require the HMAC key. Browser-token output can include short-lived TURN credentials when TURN REST is configured; protect the token as a credential. The TURN REST shared secret itself stays server-side.

## `serve` and TURN listener flags

| Flag | Current help default | Purpose |
|---|---|---|
| `-serve-listen` | `127.0.0.1:8080` | HTTP listen address for `serve`. |
| `-serve-public-ip` | unset | Explicit public ICE candidate IP for `serve`; configure the ICE UDP range and firewall separately. |
| `-turn-listen` | `HAMI_SFU_TURN_LISTEN` or `127.0.0.1:3478` | TURN server listen address. |

Public ICE settings are opt-in and require `HAMI_SFU_ICE_PUBLIC_IP`, `HAMI_SFU_ICE_PORT_MIN`, and `HAMI_SFU_ICE_PORT_MAX` together. `serve` plus configured public ICE is not evidence of remote reachability: G2 remains open pending a different-network viewer receiving media and a corresponding TURN relay allocation.

## Environment variables

Set environment variables in the process environment or a service `EnvironmentFile`. Do not bake secrets into a binary or image, and do not put secrets in shared logs or command history.

### Authentication and room

| Variable | Purpose |
|---|---|
| `HAMI_SFU_HMAC_KEY_FILE` | Preferred file source for the HMAC key. The file must be owner-only readable. |
| `HAMI_SFU_HMAC_KEY` | Direct HMAC key value. Set instead of, not together with, the file variable. |
| `HAMI_SFU_ROOM` | Room served or used by token minting; defaults to `default`. |

The enforced HMAC-key minimum is **32 bytes** (`auth.go`). The key is required for authenticated server and token-minting paths.

### TURN and ICE

| Variable | Purpose / constraint |
|---|---|
| `HAMI_SFU_TURN_URL` | Client-facing TURN URL; default `turn:127.0.0.1:3478`. Required explicitly in TURN REST mode. |
| `HAMI_SFU_TURN_USERNAME` | Static TURN username. |
| `HAMI_SFU_TURN_PASSWORD` | Static TURN password; alternative to the password file. |
| `HAMI_SFU_TURN_PASSWORD_FILE` | File containing the static TURN password. |
| `HAMI_SFU_TURN_REALM` | TURN realm; default `hami`. |
| `HAMI_SFU_TURN_LISTEN` | TURN listener default for `-turn-listen`; default `127.0.0.1:3478`. |
| `HAMI_SFU_TURN_REST_SECRET` | Server-side TURN REST shared secret. Minimum 32 bytes; use instead of the secret file. |
| `HAMI_SFU_TURN_REST_SECRET_FILE` | Owner-only file containing the TURN REST shared secret. |
| `HAMI_SFU_TURN_RELAY_IP` | Explicit non-loopback relay address required by TURN REST server mode. |
| `HAMI_SFU_ICE_PUBLIC_IP` | Non-loopback public ICE address for `serve`. |
| `HAMI_SFU_ICE_PORT_MIN` | First UDP port for the `serve` ICE candidate range; must be set with the IP and max port. |
| `HAMI_SFU_ICE_PORT_MAX` | Last UDP port for the `serve` ICE candidate range; must be at least the min port. |

The TURN relay allocation range is hard-coded to **49152–59152** in `turn.go`; there is no environment variable for it. This is distinct from the configurable `serve` ICE media port range.

TURN REST mode requires `HAMI_SFU_TURN_URL`, `HAMI_SFU_TURN_LISTEN`, `HAMI_SFU_TURN_RELAY_IP`, a REST secret, and all three public ICE settings. Static username/password settings cannot be combined with REST mode.

### Runtime and diagnostics

| Variable | Purpose |
|---|---|
| `GOGC` | Go runtime garbage-collection target percentage. The Go runtime default applies when unset. |
| `GOMEMLIMIT` | Go runtime memory limit. Without it, the binary applies its built-in default; internal M7-H service mode derives a limit from its heap budget. |
| `GOGC` | Go runtime garbage-collection target percentage. Go runtime default applies when unset. |
| `HAMI_SFU_EGRESS_SHARDS` | Optional egress shard count, 0–32; default behavior remains unsharded unless configured. |
| `HAMI_SFU_NACK_PROFILE` | NACK profile selector: `broadcast` (default), `interactive`, or `recording`. |
| `HAMI_READQUEUE_SAMPLE` | Set to `1` to enable read-queue sampling diagnostics. |
| `HAMI_HEAP_PROFILE_PATH` | Heap-profile output path. |
| `HAMI_HEAP_PROFILE_AT_BYTES` | Heap-allocation threshold for the one-shot heap profile; built-in default is 512 MiB. |
| `HAMI_CPU_PROFILE_PATH` | CPU-profile output path. |
| `HAMI_CPU_PROFILE_DELAY` | CPU-profile start delay; built-in default is 90s. |
| `HAMI_CPU_PROFILE_WINDOW` | CPU-profile capture window; built-in default is 10s and maximum is 10s. |
| `HAMI_MUTEX_PROFILE_PATH`, `HAMI_MUTEX_PROFILE_DELAY`, `HAMI_MUTEX_PROFILE_WINDOW` | Optional mutex-profile settings; see source comments for capture behavior. |

## Safe examples

Build with the repository’s source-trimming option, generate the README sample input, and run the documented local pair proof:

```sh
go build -trimpath -o hami-media .
ffmpeg -f lavfi -i testsrc=duration=3:size=640x360:rate=5 \
  -c:v libx264 -f h264 test.h264
./hami-media -mode pair -video-file test.h264 -duration 3s
```

For the supported `sfu-single` flags and mandatory safety preflight, use the [scale configuration](../configuration.md#scale-flags-mode-sfu-single) and [capacity guide](../capacity.md). This reference intentionally does not provide a public-deployment recipe while G2 remains unverified.

---

*This page summarizes the current `-h` output and canonical repository docs. If they disagree, the source and repository docs win; please [open an issue](https://github.com/kn33r0s3/hami-media/issues).*
