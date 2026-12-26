[← Back to wiki home](Home.md)

# Configuration reference

**This page does not duplicate the configuration guide.** It points
at it, and then gives you the shortest orientation possible.

**Canonical, always current:** [`docs/configuration.md`](../configuration.md)
— every flag, every env var, every default, with the measurement
context behind the GC and heap settings.

**Canonical flag existence check:** `go run . -h` from the repo root.

If the two disagree, `-h` wins on *existence* and
`docs/configuration.md` wins on *meaning*.

---

## Quick orientation

**Modes** are selected with `-mode`. See [Modes and what they do](Modes.md)
for the full list and what each one is for.

**The flags most people touch first:**

| Flag | What it's for |
|---|---|
| `-video-file` | H.264 input for video modes (pair, sfu, sfu-single) |
| `-duration` | How long to run before reporting |
| `-mode` | Which role the process plays |
| `-serve-listen` | HTTP listen address for `serve` mode |
| `-serve-public-ip` | Public ICE candidate address for `serve` (equivalent to `HAMI_SFU_ICE_PUBLIC_IP`) |
| `-browser-token-role` / `-browser-token-subject` | Identity attached to a minted browser token |
| `-turn-listen` | TURN listen address |

**The env vars most deployments need:**

| Variable | What it's for |
|---|---|
| `HAMI_SFU_HMAC_KEY_FILE` | Path to the HMAC signing key (preferred over `HAMI_SFU_HMAC_KEY`) |
| `HAMI_SFU_TURN_REST_SECRET` | Server-held secret for TURN REST credentials |
| `HAMI_SFU_TURN_RELAY_IP` | Public relay address TURN advertises (required for REST mode) |
| `HAMI_SFU_TURN_SFU_ONLY` | `true`: TURN relays only to the media ports of `HAMI_SFU_ICE_PUBLIC_IP` |
| `HAMI_SFU_ICE_PUBLIC_IP` | Public ICE candidate address |
| `HAMI_SFU_ICE_PRIVATE_NETWORK` | Opt-in for a private address on a trusted local network |
| `HAMI_SFU_ICE_PORT_MIN` / `HAMI_SFU_ICE_PORT_MAX` | UDP media port range |

For the full list, with defaults, constraints, and the *why* behind
each one, **read [`docs/configuration.md`](../configuration.md)**.
It is not a duplicate — it is the canonical document.

---

## Why the wiki doesn't duplicate the doc

Two sources of truth for the same flags is worse than one. The repo
doc is maintained as the code changes. A wiki copy would drift, and
then a reader would have to figure out which one is right.

The wiki's job here is: **point, orient, link.** The doc's job is:
**explain.** Keep them separate.

If `docs/configuration.md` is wrong, open an issue — the doc is the
source of truth, and a bug in it is worth knowing about.
