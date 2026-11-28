[← Back to wiki home](Home.md)

# Configuration reference

**This page does not duplicate the configuration guide.** It points at it, and then gives you the shortest orientation possible.

**Canonical, always current:** [`docs/configuration.md`](../configuration.md) — every flag, every environment variable, every default, with the measurement context behind the GC and heap settings.

**Canonical flag existence check:** `go run . -h` from the repository root.

If the two disagree, `-h` wins on *existence* and `docs/configuration.md` wins on *meaning*.

---

## Quick orientation

**Modes** are selected with `-mode`. See [Modes and what they do](Modes.md) for the full list and purpose of each mode.

**The flags most people touch first:**

| Flag | What it’s for |
|---|---|
| `-video-file` | H.264 input for video proof modes. |
| `-duration` | How long a local media run lasts before reporting. |
| `-mode` | Selects the operation for this process. |
| `-serve-listen` | HTTP listen address for `serve` mode. |
| `-serve-public-ip` | Public ICE candidate address for `serve`; configure the ICE port range and firewall separately. |
| `-browser-token-role` / `-browser-token-subject` | Role and identity for a minted browser token. |
| `-turn-listen` | TURN server listen address. |

**Environment variables commonly used when configuring TURN and public ICE:**

| Variable | What it’s for |
|---|---|
| `HAMI_SFU_HMAC_KEY_FILE` | Path to the HMAC signing key; preferred over a direct environment value. |
| `HAMI_SFU_TURN_REST_SECRET` | Server-held secret used for TURN REST credentials. |
| `HAMI_SFU_TURN_RELAY_IP` | Explicit relay address required in TURN REST mode. |
| `HAMI_SFU_ICE_PUBLIC_IP` | Public ICE candidate address. |
| `HAMI_SFU_ICE_PORT_MIN` / `HAMI_SFU_ICE_PORT_MAX` | UDP media port range for public ICE candidates. |

For the full list, defaults, constraints, and explanations, read [`docs/configuration.md`](../configuration.md). That document is canonical; this wiki page is an index, not a duplicate.

---

## Why the wiki doesn’t duplicate the guide

Two sources of truth for the same flags invite drift. The repository configuration guide is maintained alongside the code. The wiki’s job is to point and orient; the guide’s job is to explain.

If `docs/configuration.md` appears incorrect or out of date, report the specific mismatch as an issue so the canonical document can be corrected.
