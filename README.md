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

**How work lands here:** VM first — every change runs and passes in
the VM before it is synced anywhere else. See [docs/change-log.md](docs/change-log.md)
and [docs/stop-rules.md](docs/stop-rules.md).

## What it does

- One room, many viewers. A publisher sends one video stream. The server copies it to every viewer.
- It speaks WebRTC. Viewers watch in a normal browser. No plug-in is needed.
- It recovers lost frames. If a video packet is lost on the way, the server asks for it again.
- It checks who you are. Publishers and viewers need a short-lived token. No token, no stream.
- It works behind a home router too. A built-in TURN server relays video when a direct connection is blocked.
- It measures itself. Every run reports how many frames arrived and how late they were.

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

## Run it in 5 minutes

You need Go 1.24 or newer. macOS, Linux, and Windows all work.

```sh
git clone https://github.com/kn33r0s3/hami-media.git
cd hami-media
go build -o hami-media .
```

Make a short test video (needs `ffmpeg`, any small clip works):

```sh
ffmpeg -f lavfi -i testsrc=duration=3:size=640x360:rate=5 \
  -c:v libx264 -f h264 test.h264
```

Run one publisher and one viewer on your own machine:

```sh
./hami-media -mode pair -video-file test.h264 -duration 3s
```

If it works, you will see a short report that says the frames arrived. That is the whole proof: video went in one side and came out the other.

Run the tests:

```sh
go test ./...
```

## The auto capacity detector

hami-media looks at your machine before it runs a big stream. It reads memory pressure, used swap, free memory, and free disk. If the machine is not healthy enough, it refuses to start the run instead of failing halfway through. While a run is going, a watchdog keeps watching and stops the run if the machine runs out of room.

At server startup the detector also sets the limits for you. It takes the biggest audience ever measured (20 publishers, 8,000 viewers, six strict passes — T0, T1, T4, FINAL, verify-s005, stall-capture; REPORT.md §2.7) and scales it down for weaker machines by one rule: the smaller of cores/10 and RAM GiB/24. A stronger machine never gets more than the measured maximum — the coded maxima are still 20 publishers / 7,500 viewers until the derivation is re-run with the new 8,000 anchor. See what your machine gets with `./hami-media capacity`. You can always override it. See [docs/capacity.md](docs/capacity.md).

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

Hard caps in the code: 500 viewers per publisher, 10,000 viewers total, and a delivered-frame p99 latency of 150 ms. See [docs/configuration.md](docs/configuration.md) for every flag and setting.

## Use it in your own code

Today hami-media is a program you run, not a library you import. That is deliberate for this first release: the server core still lives in one `package main` (see [Known limits](#known-limits)). You use it in three ways:

1. **Run the binary.** Build it and run the modes above. This is the supported path.
2. **Talk to its HTTP API.** The server has endpoints for health, publish, view, stats, and shutdown. They all need a Bearer token plus a per-client token. See [docs/api-auth.md](docs/api-auth.md).
3. **Run its TURN server.** `./hami-media -mode turn-server` relays video for viewers behind strict routers. See [docs/turn.md](docs/turn.md).

Client SDKs (JavaScript/TypeScript, Kotlin/Java, Swift, Dart,
React Native) are planned, not built. The API contract they will
target is documented in [docs/integration.md](docs/integration.md)
from the actual endpoints in the code — the hami-media serve
path and the hami-sfu `/api/publish`, `/api/subscribe`,
`/api/rooms` endpoints.

Splitting the server core into an importable Go package is planned work. It is listed under [Known limits](#known-limits).

## What it is built on

- Go, standard library first.
- [Pion WebRTC](https://github.com/pion/webrtc) v4.2.26 for the media path.
- No cloud service. No account. Your machine is the server.

## Docs

- [Setup](docs/setup.md) — install, build, first run.
- [Share the browser demo](docs/share-demo.md) — create temporary streamer and viewer links.
- [Free large-audience live stream](docs/free-live-stream.md) — send one OBS feed to YouTube Live for viewer delivery.
- [Run a load test](docs/load-test.md) — build, run, and keep evidence with one command.
- [Configuration](docs/configuration.md) — every flag and setting.
- [Capacity](docs/capacity.md) — measured limits, and the detector.
- [API and auth](docs/api-auth.md) — endpoints and tokens.
- [TURN](docs/turn.md) — relaying for viewers behind strict routers.
- [Troubleshooting](docs/troubleshooting.md) — common failures.
- [Measurement harness notes](docs/integration.md) — how latency is measured.
- [Auth and TURN design notes](docs/auth-turn.md) — why auth works this way.

## Known limits

- **No library package yet.** The server core is one `package main`. A split into an importable package with a thin command is the next structural job. It was left out of this release on purpose: a second change to the same files is landing now, and the split must be done against the finished files, not a snapshot.
- **The detector only knows what was measured.** Its recommendation comes from the anchor table (20 x 5,000, 20 x 6,000, 20 x 7,000, 20 x 7,200, 20 x 7,500 and 20 x 8,000 passed; 20 x 10,000 failed at the Mac loopback wall). A pending 10 x 6,000 row is not used until its measurement lands. See [docs/capacity.md](docs/capacity.md).
- **One room per server process.** That is the design, not a bug.
- **10,000 viewers is a measured wall on one Mac.** At 20 publishers x 10,000 viewers the macOS loopback path itself runs out, not this code. See [docs/capacity.md](docs/capacity.md).

## Where to get help

Open an issue at <https://github.com/kn33r0s3/hami-media/issues>. Say what you ran, what you expected, and paste the last lines of output. If a run failed, include the full report line: it prints the numbers that matter.

## License

Apache 2.0. See [LICENSE](LICENSE). You can use this code in your own project, for free, including in commercial work. Keep the license file with it.
