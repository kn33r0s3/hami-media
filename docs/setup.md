# Setup

## What you need

- Go 1.26 or newer. Check with `go version`.
- A Mac, Linux PC, or Windows PC.
- `ffmpeg` only if you want to make a test video. Any H.264 file works.

## Get the code

```sh
git clone https://github.com/kn33r0s3/hami-media.git
cd hami-media
```

## Build it

```sh
go build -trimpath -o hami-media .
```

The build downloads its dependencies once (Pion WebRTC and friends). After that it works offline.

`-trimpath` matters: without it the binary embeds the builder's home-directory paths. Never ship a binary built without it, and never commit the binary itself (see `.gitignore`).

## Make a test video

Any Annex-B H.264 file works. With `ffmpeg`:

```sh
ffmpeg -f lavfi -i testsrc=duration=3:size=640x360:rate=5 \
  -c:v libx264 -f h264 test.h264
```

## First run

One publisher, one viewer, on your own machine:

```sh
./hami-media -mode pair -video-file test.h264 -duration 3s
```

You should see a short report saying the frames arrived. If it prints an error instead, see [troubleshooting.md](troubleshooting.md).

## First browser stream (loopback)

The built-in browser pages exercise the browser `serve` mode, not the
simulated `pair` mode. Follow the
[README browser-stream quickstart](../README.md#quickstart-real-browser-stream-on-this-machine)
for the exact loopback launch procedure. It uses `go run .` on the current
checkout and a private temporary key file, so it does not depend on an old
binary or put the HMAC secret in shell history or output.

In the same machine's browser, open
`http://127.0.0.1:8080/examples/streamer.html` and
`http://127.0.0.1:8080/examples/viewer.html`. Use room `demo`; choose distinct
publisher and viewer IDs. Click **Go Live** and allow camera/microphone access,
then click **Watch Room**. The pages request short-lived role-scoped tokens
from the loopback-only `/browser-token` endpoint. Stop the server with Ctrl-C.
For a presentation without a DeepAR license, keep the streamer filter on
**None** or a built-in color look; avoid **Aviators (DeepAR sample)**.

### One-command hosting on your own PC (macOS, Linux, Windows)

Use `scripts/public-host.mjs` to build/start Hami Live (`--app live`, default) or
the standalone HTML examples (`--app examples`) from any OS:

```sh
# Public HTTPS tunnel + external TURN relay (works across NAT/CGNAT):
node scripts/public-host.mjs --turn-url turn:relay.example:3478 --turn-username USER --turn-password PASS

# Standalone HTML examples (streamer, viewer, direct-peer, relay-tree, feed) on LAN:
node scripts/public-host.mjs --app examples --lan

# Public HTTPS tunnel + direct public IP / port-forwarded UDP range:
node scripts/public-host.mjs --public-ip auto --port-min 30000 --port-max 30100
```

Without a TURN relay or forwarded public UDP ports (`HAMI_SFU_ICE_PUBLIC_IP` +
`HAMI_SFU_ICE_PORT_MIN`/`MAX`), an HTTPS tunnel exposes only the web UI and
signaling—remote WebRTC media still requires reachable UDP or TURN.

### DeepAR Web effects across examples

All camera-publishing examples support browser-rendered color looks (`none`,
`natural`, `warm`, `cool`, `vivid`, `soft`, `mono`, `sepia`, `vintage`) and the
on-demand DeepAR Web SDK (`5.6.22`, **Aviators (DeepAR sample)**):

- **Standalone HTML examples** (`examples/streamer.html`, `examples/direct-peer.html`,
  and `examples/relay-tree.html`) share `examples/browser-effects.js`.
- **Hami Live (Web + Android WebView)** (`examples/android/hami-live`) uses
  `web/js/effects.js`, `web/js/screens/studio.js`, and matching CSP allowlists in
  `demo-server/server.mjs` and `MainActivity.java`.
- **Receive-only examples** (`examples/viewer.html` and `examples/feed.html`) do not
  capture or publish camera video, so DeepAR camera filters do not apply there.

DeepAR requires a DeepAR Web license key authorized for the exact browser origin
(for example `localhost` / `127.0.0.1` or your HTTPS domain). Keys are entered in
the UI, never persisted by the server, and additional `.deepar` effects require
supplying your own licensed effect files.

This is a real browser-to-browser WebRTC path over loopback. It does not prove
remote reachability, NAT/TURN behavior, sustained multi-room isolation, or
production capacity. The example pages are not a supported SDK; see
[SDK status](sdk.md). For remote clients, use HTTPS for the page/signaling and
configure a reachable ICE address and UDP port range; an HTTPS tunnel alone
does not carry media. See [configuration](configuration.md) and
[share-demo limitations](share-demo.md).

## Run the tests

```sh
go test ./...
```

This runs the unit tests: about 100 test functions plus 2 benchmarks. They do not need a network. They do not need a video file.

For a local simulated SFU load test, use the runner instead of manually
building a binary and assembling flags. It records the command and preserves
setup failures as evidence:

```sh
python3 scripts/load-test.py --video /path/to/video.h264
```

See [load-test.md](load-test.md) for larger runs, safety confirmation, and
the evidence format.

Some tests need UDP loopback. They are the proof modes (`-mode sfu-single` and friends), not `go test`. On a locked-down sandbox, UDP may be blocked and those runs will fail with a permission error. That is the sandbox, not the code. See [troubleshooting.md](troubleshooting.md).

## Check the formatting and the vet

```sh
gofmt -l .
go vet ./...
```

Both should print nothing. If `gofmt -l` names a file, run `gofmt -w` on it.

## What runs where

- macOS: full support. This is where the big runs were measured.
- Linux: full support. Unit tests pass on Linux. UDP loopback tests need a real machine, not a blocked sandbox.
- Windows: builds and runs. The host health checks are simpler there: Windows has no macOS memory-pressure reading, so that one check is skipped.
