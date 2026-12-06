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
simulated `pair` mode. From the repository root, build the binary and start a
local-only server (macOS/Linux shell):

```sh
go build -trimpath -o hami-media .
HAMI_SFU_HMAC_KEY="$(openssl rand -hex 32)" HAMI_SFU_ROOM=demo \
  ./hami-media -mode serve -serve-listen 127.0.0.1:8080
```

In the same machine's browser, open
`http://127.0.0.1:8080/examples/streamer.html` and
`http://127.0.0.1:8080/examples/viewer.html`. Use room `demo`; choose distinct
publisher and viewer IDs. Click **Go Live** and allow camera/microphone access,
then click **Watch Room**. The pages request short-lived role-scoped tokens
from the loopback-only `/browser-token` endpoint. Stop the server with Ctrl-C.

This is a real browser-to-browser WebRTC path over loopback. It does not prove
remote reachability, NAT/TURN behavior, sustained multi-room isolation, or
production capacity. The example pages are not a supported SDK; see
[SDK status](sdk.md). For remote clients, use HTTPS for the page/signaling and
configure a reachable ICE address and UDP port range; an HTTPS tunnel alone
does not carry media. See [configuration](configuration.md) and
[share-demo limitations](share-demo.md).

## Go backend integration quickstart

The initial Go backend client can provision a room and issue browser-compatible
tokens without exposing the server's admin or HMAC keys to the browser. In
terminal 1, use private values of at least 32 bytes and keep them to reuse in
terminal 2:

```sh
export HAMI_SFU_HMAC_KEY='replace-with-a-private-random-value-of-32-bytes-or-more'
export HAMI_ADMIN_KEY='replace-with-a-different-private-random-value-of-32-bytes-or-more'
HAMI_SFU_ROOM=demo ./hami-media -mode serve -serve-listen 127.0.0.1:8080
```

In terminal 2, export the same two values, then run:

```sh
go run ./examples/go-sdk-quickstart
```

The example prints a loopback dashboard URL. Open the publisher first, grant
camera/microphone permission, then open the viewer. The tokens are short-lived
and carried only in URL fragments; the example deletes its temporary room on
shutdown. This is a local integration example, not a public token service or
proof of remote ICE/TURN reachability. See the
[Go client contract](../sdk/go/README.md) and
[SDK status](sdk.md).

The server uses both secrets; the Go example uses the admin key to manage
rooms and the HMAC key to sign the browser tokens. Keep both secrets out of
browser configuration and logs.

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
