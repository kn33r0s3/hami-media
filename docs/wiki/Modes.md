[← Back to wiki home](Home.md)

# Modes and what they do

The `-mode` flag selects an operation in the hami-media binary. Check the current source help with `go run . -h`; the repository’s [configuration guide](../configuration.md) is the detailed flag and environment-variable reference.

## Modes

| Mode | Documented purpose | Further reading |
|---|---|---|
| `pair` | Runs one publisher and one viewer on the same machine; this is the README’s short local proof. | [Quickstart: pair mode](Quickstart-Pair-Mode.md) |
| `sfu` | Local SFU proof run. | — |
| `sfu-single` | Runs the scale proof with publishers and viewers in one room; options control counts, scoring, and optional worker cells. | [Configuration guide](../configuration.md#scale-flags-mode-sfu-single) |
| `sfu-cascade` | SFU proof across worker processes. | — |
| `turn-server` | Runs the standalone TURN relay until stopped. Configuration supports static username/password or TURN REST credentials. | [TURN guide](../turn.md), [TURN and auth notes](../auth-turn.md) |
| `mint-token` | Mints an HMAC token for the configured room, subject, roles, and TTL. | [API and authentication](../api-auth.md) |
| `mint-browser-token` | Mints a short-lived token for a browser identity and role; when TURN REST is configured, the token includes derived short-lived TURN credentials. | [Configuration guide](../configuration.md#browser-token-flags-mode-mint-browser-token) |
| `serve` | Runs the browser-facing HTTP SFU server. Public ICE candidate configuration is available, but remote media delivery remains unverified (G2 is open). | [Configuration guide](../configuration.md#serve-flags-mode-serve), [status and comparison draft](../livekit-comparison-oss.md#9-next-gate) |

Internal proof and server modes (`m1h`–`m7h`, `m9h`, `audio-rung1`, and the harness-only `m7h-sfu`) are hidden by default. Pass `-dev` to use them. They are intended for local development and benchmarking, not normal operation.

The behavior descriptions above follow the repository README and configuration guide. For implementation details, consult the referenced source; this page does not infer undocumented behavior.

## Choosing a starting point

- **Try the smallest local media path:** use `pair` and follow the [pair-mode quickstart](Quickstart-Pair-Mode.md).
- **Run a local one-room scale proof:** read the `sfu-single` flag table in the [configuration guide](../configuration.md#scale-flags-mode-sfu-single) and follow its safety requirements.
- **Develop against the browser-facing HTTP server:** `serve` is available, but it is not verified for remote viewer delivery. Keep the [G2 status](../livekit-comparison-oss.md#9-next-gate) in view.
- **Run a TURN relay:** use `turn-server`; see [TURN configuration](../turn.md) before exposing it to a network.
- **Issue a browser token:** use `mint-browser-token` with the configured HMAC key. Protect the token output as a credential.

`capacity` is a separate subcommand, not a `-mode` value. From the repository root, `go run . capacity` reports detected capacity information without starting a server.

## Scope and limits

Modes are not interchangeable deployment profiles. Local proof modes, token-minting commands, the standalone TURN server, and the browser-facing `serve` process have different inputs and effects. Consult the per-mode docs and flags rather than assuming they share authentication, networking, or host-safety behavior.

Remote media through public SFU and TURN addresses has not been verified end to end. G2 remains open until a viewer on another network receives media and the corresponding TURN relay allocation is observed.

---

*This page summarizes the README, current mode help, and repository docs. If the source and this page disagree, the source and canonical repository docs win; please [open an issue](https://github.com/kn33r0s3/hami-media/issues).*
