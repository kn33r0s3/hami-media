# Welcome to the hami-media wiki

**hami-media is a self-hosted WebRTC SFU: publishers send video to the server, which forwards it to viewers. The project records its capacity measurements and keeps unverified claims distinct from measured results.**

One binary. No cloud control plane, account, or Redis is required to run the server yourself.

---

## What this wiki is for

The [README](../../README.md) introduces hami-media. This wiki connects the repository’s setup, operation, and verification guidance while making clear what is implemented and what remains unverified.

The repository documentation is the source of truth. If you find drift in a flag, measurement, or procedure, please [open an issue](https://github.com/kn33r0s3/hami-media/issues).

---

## Current status

| Capability | State |
|---|---|
| Local pair mode (`-mode pair`) | Implemented; local use is documented. |
| Local SFU proof (`-mode sfu-single`) | Implemented; local use is documented. |
| TURN server with static credentials | Implemented; tests cover the local server path. |
| TURN REST credentials and browser-token claims | Implemented in the current source; local tests pass. |
| Public ICE configuration for `serve` | Implemented in the current source; local tests pass. |
| Remote viewer receiving media end-to-end | **Not verified**; G2 remains open. |
| Capacity test on the reference Mac | **Blocked** by the unchanged swap preflight gate. |
| Browser SDK | Present, but experimental; real remote WebRTC operation is unverified. |

Treat `serve` as a development path until a viewer on another network is verified receiving media through the advertised SFU/TURN addresses. Local tests do not establish that result.

---

## Where to start

**See a local media proof:** [Quickstart: pair mode](Quickstart-Pair-Mode.md) — build the binary and run a simulated publisher/viewer pair on one machine.

**Start a browser development environment:** [Try it in a Codespace](../../README.md#try-it-in-a-browser-github-codespaces) — build and run local checks. It does not verify remote UDP media delivery.

**Run a local SFU proof:** [Running sfu-single locally](Running-SFU-Single.md) — use one room and local simulated peers; this is not a remote-viewer test.

**Understand the design:** [Architecture overview](Architecture.md) — modes, routing, and capacity detection.

**Review the measurements:** [Measurement and capacity](Measurement-and-Capacity.md) — what the recorded results establish and how they are reproduced.

**Evaluate the comparison:** [Comparison with LiveKit OSS](Comparison-LiveKit-OSS.md) — read alongside the preregistration and its open G2 gate.

---

## Wiki contents (planned)

> Pages marked as linked but not yet written will be added as time and verified content allow. A dead link is a planned page, not a claim that the page already exists.

### Getting started
- [Quickstart: pair mode](Quickstart-Pair-Mode.md)
- [Building from source](Building-From-Source.md)
- [Configuration reference](Configuration-Reference.md)

### Operating
- [Modes and what they do](Modes.md)
- [The capacity detector](Capacity-Detector.md)
- [Host safety gates](Host-Safety-Gates.md)
- [TURN: static vs REST auth](TURN-Authentication.md)
- [systemd deployment](systemd-Deployment.md) — checked-in units are localhost-oriented and are not the verified public deployment path.

### Understanding
- [Architecture overview](Architecture.md)
- [Historical one-room baseline](../livekit-comparison-19.1.md) — not a measurement of the current multi-room implementation.
- [Why no Redis](Why-No-Redis.md)
- [What the browser SDK does today](Browser-SDK.md)

### Measuring
- [Measurement and capacity](Measurement-and-Capacity.md)
- [Reproducing the published numbers](Reproducing-Numbers.md)
- [Reading test evidence](Reading-Test-Evidence.md)

### Contributing
- [Building and testing](Building-and-Testing.md)
- [Test harness overview](Test-Harness.md)
- [Change log discipline](Change-Log-Discipline.md)
- [Approval register](Approval-Register.md)

Pages will be added when there is verified content to say, not merely to fill this list.

---

## What hami-media is not

- **Not a full LiveKit replacement.** It does not provide LiveKit’s broader SDK and product surface; see the [LiveKit OSS comparison draft](../livekit-comparison-oss.md), which remains preregistered and unbenchmarked side by side.
- **Not a hosted cloud service.** You operate the server and its network capacity.
- **Multi-room verification is in progress.** One process now has independent room runtimes, but concurrent real-media, noisy-neighbor, and scale evidence is still required.
- **Not yet verified for remote public viewers.** G2 remains open until remote media receipt and the corresponding TURN relay allocation are observed.

The project is investigating the single-host, one-broadcast-room workload. Its comparative capacity claims remain subject to the documented benchmark protocol and verification gates.

---

## Documentation map

The repository documentation is canonical; this wiki summarizes and connects it.

| Topic | Repository document | Wiki page |
|---|---|---|
| Setup | [Setup](../setup.md) | [Building from source](Building-From-Source.md) |
| Configuration | [Configuration](../configuration.md) | [Configuration reference](Configuration-Reference.md) |
| Capacity | [Capacity](../capacity.md) | [Measurement and capacity](Measurement-and-Capacity.md) |
| TURN | [TURN](../turn.md), [Auth and TURN](../auth-turn.md) | [TURN authentication](TURN-Authentication.md) |
| Operator guidance | [Operator guide](../operator.md) | [Operating](Operating.md) |
| Known limitations | [Known limitations](../known-limitations.md) | See “What hami-media is not” |
| Troubleshooting | [Troubleshooting](../troubleshooting.md) | [Troubleshooting](Troubleshooting.md) |
| Architecture | [Architecture](../architecture.md) | [Architecture overview](Architecture.md) |
| LiveKit comparison | [Comparison draft](../livekit-comparison-oss.md) | [Comparison with LiveKit OSS](Comparison-LiveKit-OSS.md) |

If a wiki page and repository document disagree, the repository document wins; report the mismatch as an issue.

---

## Project working rules

- Preserve existing behavior and safety gates unless a demonstrated failure requires a change.
- Prefer maintenance and verification over speculative expansion.
- Keep changes scoped and tied to a concrete test or documented need.
- Treat capacity claims as claims only when the evidence and protocol can be reviewed and reproduced.

See [Change log discipline](Change-Log-Discipline.md), [stop rules](../stop-rules.md), and the [approval register](../approval-register.md).

---

## Where to get help

- Bugs, questions, or feature requests: [open an issue](https://github.com/kn33r0s3/hami-media/issues).
- Security issues: see [SECURITY.md](../../SECURITY.md).
- Commercial or sensitive matters: use the contact listed in `SECURITY.md`.

---

## License

Apache 2.0. See [LICENSE](../../LICENSE).

---

*This wiki is maintained alongside the code. If a page is out of date, report it as a documentation issue.*
