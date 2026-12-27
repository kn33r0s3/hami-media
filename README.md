# hami-media

> hami-media is a WebRTC SFU: publishers send video to the server, which forwards it to viewers. You can run the server on your own computer, but its network must carry the outgoing media. For a no-extra-CDN-bill public broadcast, see the separate [YouTube Live workflow](docs/free-live-stream.md).

## Scope

**In scope:** the hami-media forwarding core (the SFU router, its
packet/frame handling, loss recovery, and layered forwarding), its
test harness and benchmarks, and the work that decides whether it is
a measured alternative to LiveKit OSS — including its HLS/CMAF
packager, TURN relay, signed join tokens, and observability, as
tracked in the archived job records (`docs/archive/joblist/`).

**Out of scope:** the pilot model, the gateway, the live site,
teaching, SFT, and any other product. Those are separate tracks; no
change in this repo touches them. Field tests on real phones, a real
CDN, codec licensing, an external penetration test, the swap-zero
mechanism investigation, and the first target product / latency
budget each need owner approval first (see
[docs/approval-register.md](docs/approval-register.md)).

Hami Core is a separate experimental host-observation and discovery tool. It
does not participate in the SFU media path or set production defaults.

**How work lands here:** VM first — every change runs and passes in
the VM before it is synced anywhere else. See [docs/change-log.md](docs/change-log.md)
and [docs/stop-rules.md](docs/stop-rules.md).


## Repository map

| Area | What belongs here |
|---|---|
| Root Go files | The current Hami SFU executable, browser-serving handlers, shared package code, and the Go tests for that same root package. They are co-located because they currently build as one Go package; moving them is a package/API refactor, not a folder-only cleanup. |
| `sdk/web/` | The importable JavaScript/TypeScript client package (`hami-media-client`), its public ESM/CommonJS/type entrypoints, and SDK tests. It connects to a separately deployed Hami SFU. |
| `examples/` and `sample-apps/` | Browser demos and small consuming applications. `examples/android/hami-live/` is Hami Live, a complete live-broadcast app for the web and Android on top of the SDK; it contains no other SFU or WebRTC implementation. |
| `internal/hamicore/` and `internal/livestate/` | Adjacent internal packages. Hami Core is an experimental observer/operator tool; neither package is a replacement for the default SFU forwarding path. |
| `cmd/` and `outputs/` | Separate command entrypoints and optional media-output/packaging code. |
| `deploy/` and `observability/` | Operator-facing service, proxy, dashboard, and alert configuration. |
| `scripts/` and `test/` | Build, verification, measurement, browser harnesses, and reproducible test support. |
| `docs/` | The single master track, developer/operator contracts, capability evidence, and the numbered source/function/test architecture atlas. |
| `results/` | Retained run evidence. These files are records, not runtime inputs. |

**Source of truth:** [the master track](docs/MASTER-TRACK.md) defines the only execution order; [the architecture atlas](docs/current-code-architecture-atlas/README.md) maps source files, functions, tests, scripts, and evidence; [the source manifest](docs/source-manifest.json) hashes the tracked source/documentation set. A prototype or test fixture is not a production capability merely because it is present in the repository.

## What it does

- One room, many viewers. A publisher sends one video stream. The server copies it to every viewer.
- It speaks WebRTC. Viewers watch in a normal browser. No plug-in is needed.
- One server process can host multiple isolated rooms. Multi-room browser
  media has synthetic-device coverage; sustained noisy-neighbour capacity is
  not established.
- It recovers lost frames. If a video packet is lost on the way, the server asks for it again.
- It checks who you are. Publishers and viewers need a short-lived token. No token, no stream.
- It includes optional public ICE and standalone TURN components. Real NAT/TURN
  deployment has not passed an end-to-end test.
- It provides telemetry. Proof modes report frame delivery and latency; the
  browser server exposes RTP and resource metrics.

## Try it in a browser (GitHub Codespaces)

Start a Linux development environment in your browser:

[![Open in GitHub Codespaces](https://github.com/codespaces/badge.svg)](https://codespaces.new/kn33r0s3/hami-media)

The devcontainer installs FFmpeg and downloads Go modules after creation. The image tracks the current Go devcontainer release; the module declares Go 1.26.0, so verify the selected toolchain with `go version` if a build reports a toolchain error.

Inside the Codespace terminal:

```sh
go build -o hami-media .
ffmpeg -f lavfi -i testsrc=duration=3:size=640x360:rate=5 \
  -c:v libx264 -f h264 test.h264
./hami-media -mode pair -video-file test.h264 -duration 3s
```

This exercises a local simulated publisher/viewer path and prints its run report when the environment permits the required networking. It is not a real-browser or remote-media test.

### Suitable uses

- Build the project and run Go tests or vet.
- Try short local proof runs, subject to Codespaces networking and the unchanged host-safety preflight.
- Build and review contributions.

### Limitations

- This is not proof that a phone or other remote viewer can receive media. Codespaces port forwarding does not establish Hami's public UDP/WebRTC media path; G2 remains open.
- Do not use Codespaces results as comparable capacity benchmarks for the reference machine.
- Codespaces availability, quotas, and prebuild configuration depend on GitHub account and repository settings; check GitHub's current Codespaces documentation for applicable limits.

## Quickstart: real browser stream on this machine

You need Go 1.26 or newer and OpenSSL. From the repository root, run this
loopback-only launcher:

```sh
set -eu
umask 077
key_file="$(mktemp)"
trap 'rm -f "$key_file"' EXIT
chmod 600 "$key_file"
openssl rand -hex 32 > "$key_file"
HAMI_SFU_HMAC_KEY_FILE="$key_file" HAMI_SFU_ROOM=demo \
  go run . -mode serve -serve-listen 127.0.0.1:8080
```

`go run .` builds and runs the current checkout; no old binary is reused. The
HMAC secret is written only to a private temporary file, never printed, and
removed when the server exits. Do not enable shell tracing for this command.

Open these pages in the same machine's browser:

```sh
http://127.0.0.1:8080/examples/streamer.html
http://127.0.0.1:8080/examples/viewer.html
```

Use room `demo`, click **Go Live** on the streamer page, allow camera/mic
access, then click **Watch Room** on the viewer page. Both pages mint
short-lived local tokens automatically. Press Ctrl-C in the terminal to stop
the server. Keep the streamer's filter on **None** or a built-in color look;
**Aviators (DeepAR sample)** requires a valid DeepAR key for this origin and
shows a filter error if none is entered. All camera-publishing examples
(`examples/streamer.html`, `examples/direct-peer.html`, `examples/relay-tree.html`
via `examples/browser-effects.js`, plus `examples/android/hami-live`) share this
on-demand DeepAR Web 5.6.22 + color-look setup; `examples/viewer.html` and
`examples/feed.html` are receive-only viewers. For one-command cross-platform
PC hosting (Hami Live or all standalone examples, with optional LAN, HTTPS
tunnel, public ICE, or TURN credentials), use `node scripts/public-host.mjs`
(see [Setup](docs/setup.md)). This verifies a real browser media
path on loopback; it does not verify remote networking, NAT traversal, or
production capacity. For the simulated Pion smoke test and more setup notes,
see [Setup](docs/setup.md).

Run the tests:

```sh
go test ./...
```

## Capacity and safety limits

Scale-proof modes check host health before a large run and stop if resource
budgets are exceeded. Their auto-capacity detector uses measured proof anchors;
that recommendation is not a production deployment capacity guarantee.

The browser-facing `serve` mode currently defaults to 100 process-wide
publishers, 500 subscribers, and 5,000 room identities; per-room participant
limits inherit the process limits unless configured. Room media runtimes are
created lazily. These are admission ceilings, not measured safe capacity, and
the room-identity ceiling is not a claim about active media rooms. See
[docs/configuration.md](docs/configuration.md) and [docs/capacity.md](docs/capacity.md).

## How to override limits

Flags beat the detector. The main ones:

```sh
# 20 publishers, 500 viewers each (10,000 viewers total)
./hami-media -mode sfu-single -video-file test.h264 \
  -sfu-publishers 20 -sfu-viewers-per-publisher 500 -duration 65s

# Skip the host health check (only if you know what you are doing)
./hami-media -mode sfu-single -video-file test.h264 \
  -sfu-publishers 20 -sfu-viewers-per-publisher 500 \
  -allow-unsafe-host -duration 65s

# Cap the heap; the run stops instead of growing without limit
./hami-media -mode sfu-single -video-file test.h264 \
  -sfu-publishers 20 -sfu-viewers-per-publisher 500 \
  -max-heap-bytes 4000000000 -duration 65s
```

The scale-proof harness has separate limits, including a 500-viewer-per-
publisher cap, 10,000 total viewers, and a 150 ms delivered-frame p99 gate.
They do not describe the browser `serve` defaults. See
[docs/configuration.md](docs/configuration.md) for every flag and setting.

## Integrate into your application

The self-hosted SFU runs as a Go server process. Your web application imports
the **browser client SDK** and connects to that server:

```sh
npm install github:kn33r0s3/hami-media#main
```

```ts
import HamiClient from 'hami-media-client';

const viewer = new HamiClient({
  serverUrl: 'https://media.example.com',
  token: viewerToken, // issued by your authenticated backend
  room: 'live',
  viewerID: currentUser.id,
  subscriberID: currentUser.id + ':' + publisherID,
  onTrack: (track, streams) => {
    video.srcObject = streams[0] ?? new MediaStream([track]);
  }
});

const { members } = await viewer.getMembers();
const publisher = members.find(member => member.id === publisherID);
if (!publisher?.tracks.length) throw new Error('The publisher is not live yet');
// Camera and microphone are separate tracks: subscribe to both, or there is no sound.
await viewer.subscribeTracks(publisher.tracks.map(track => (
  { publisherID: publisher.id, trackID: track.id, kind: track.kind }
)));

// Always release the server-side subscription when leaving the feed item.
await viewer.leave();
```

The SDK supports publisher sessions, subscriptions, simulcast requests, track replacement,
mute controls, room events and chat. Its root package also exports HamiDirectPeer,
HamiLiveState, and HamiPeerTree for experimental direct-peer/state/topology use.
See the [developer integration guide](docs/developer-integration.md),
[AI-agent integration contract](docs/agent-integration.md), and [SDK reference](docs/sdk.md).
A vertical-feed example is available at
`/examples/feed.html` when the Hami `serve` endpoint is running.

**Platform boundary:** this is an official browser JavaScript integration
surface for web apps and browser views. React Native, Swift, Android-native and
Flutter SDKs are not implemented. The SFU server itself is still a separately
self-hosted executable; it is not an importable Go library.


## What it is built on

- Go, standard library first.
- [Pion WebRTC](https://github.com/pion/webrtc) v4.2.26 for the media path.
- No cloud service. No account. Your machine is the server.

## Docs

- [Master track](docs/MASTER-TRACK.md) — the single mission, fixed ordered subtracks, current status, and success gates.
- [Current-code architecture atlas](docs/current-code-architecture-atlas/README.md) — source, function, test, SDK, script, deployment, and evidence map.

- [Capability status](docs/capability-status.md) — implemented vs locally tested vs remote-tested vs production-ready.
- [Setup](docs/setup.md) — install, build, first run.
- [Share the browser demo](docs/share-demo.md) — create temporary streamer and viewer links.
- [Free large-audience live stream](docs/free-live-stream.md) — send one OBS feed to YouTube Live for viewer delivery.
- [Run a load test](docs/load-test.md) — build, run, and keep evidence with one command.
- [Configuration](docs/configuration.md) — every flag and setting.
- [Capacity](docs/capacity.md) — measured limits, and the detector.
- [Cost comparison](docs/cost-comparison.md) — an explicit LiveKit Cloud
  scenario and why Hami's cost advantage is not yet measurable.
- [API and auth](docs/api-auth.md) — endpoints and tokens.
- [OpenAPI contract](openapi.yaml) — machine-readable serve-mode HTTP schema.
- [AI-agent integration](docs/agent-integration.md) — instructions for developers and coding agents.
- [Repository agent map](llms.txt) and [AGENTS.md](AGENTS.md) — project entry points and coding rules.
- [Developer integration](docs/developer-integration.md) — install the SDK, issue tokens from your backend, deploy the SFU, and build a live feed.
- [TURN](docs/turn.md) — relaying for viewers behind strict routers.
- [Troubleshooting](docs/troubleshooting.md) — common failures.
- [Measurement harness notes](docs/integration.md) — how latency is measured.
- [Auth and TURN design notes](docs/auth-turn.md) — why auth works this way.
- [Hami Core v0](docs/hami-core-v0.md) — bounded host observation and local experiments.
- [Hami Core Evolution V2](docs/hami-evolution-v2.md) — discovery, evidence, and authorization limits.

## Known limits

- **No importable Go SFU library yet.** The `hami-media-client` package is importable by browser JavaScript/TypeScript apps, but the SFU itself remains a separately hosted Go executable (`package main`). Embedding the SFU directly inside another Go process is not supported.
- **The detector only knows what was measured.** Its recommendation comes from the anchor table (20 x 5,000, 20 x 6,000, 20 x 7,000, 20 x 7,200, 20 x 7,500 and 20 x 8,000 passed; 20 x 10,000 failed at the Mac loopback wall). A pending 10 x 6,000 row is not used until its measurement lands. See [docs/capacity.md](docs/capacity.md).
- **Production multi-room capacity is unknown.** Room isolation has
  synthetic-browser coverage and one bounded local Pion overload test, but
  sustained remote-network noisy-neighbour load and production-safe room
  limits have not been measured.
- **10,000 viewers is a measured wall on one Mac.** At 20 publishers x 10,000 viewers the macOS loopback path itself runs out, not this code. See [docs/capacity.md](docs/capacity.md).

## Where to get help

Open an issue at <https://github.com/kn33r0s3/hami-media/issues>. Say what you ran, what you expected, and paste the last lines of output. If a run failed, include the full report line: it prints the numbers that matter.

## License

Apache 2.0. See [LICENSE](LICENSE). You can use this code in your own project, for free, including in commercial work. Keep the license file with it.
