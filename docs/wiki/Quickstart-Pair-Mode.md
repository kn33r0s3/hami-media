# Quickstart: pair mode

[← Back to wiki home](Home.md)

`-mode pair` is the shortest documented local media check: build hami-media, generate a small H.264 test clip, and run one publisher and one viewer on your own machine. This does not test a remote browser or public TURN/ICE path.

## What you need

- Go 1.26 or newer.
- FFmpeg with the `libx264` encoder for the sample-video command below. An existing small H.264 clip can be used instead.
- A terminal and a clone of the repository.

Check the installed tools with `go version` and `ffmpeg -version`.

## Build and run

Clone the repository and build the binary:

```sh
git clone https://github.com/kn33r0s3/hami-media.git
cd hami-media
go build -o hami-media .
```

Generate a short test pattern in Annex-B H.264 format:

```sh
ffmpeg -f lavfi -i testsrc=duration=3:size=640x360:rate=5 \
  -c:v libx264 -f h264 test.h264
```

Run one publisher and one viewer locally:

```sh
./hami-media -mode pair -video-file test.h264 -duration 3s
```

A successful run prints a short report indicating that frames arrived. The exact report output is not reproduced here.

## Run the Go tests

From the repository root:

```sh
go test ./...
```

The setup guide notes that the unit tests do not need a video file or network access. Some separate proof tests use UDP loopback and may be blocked by restricted environments; see [Troubleshooting](../troubleshooting.md).

## If setup fails

- If `go build` reports a toolchain or module error, check `go version` and the Go version required by `go.mod`.
- If the sample-video command cannot find `ffmpeg`, install FFmpeg for your operating system.
- If FFmpeg reports that `libx264` is unavailable, use an FFmpeg build that includes that encoder or provide an existing H.264 input clip.
- If pair mode prints an error, retain and review the complete command output; consult [Troubleshooting](../troubleshooting.md) before drawing conclusions about media or network behavior.

## Next steps

> The wiki pages linked below are planned and may not exist yet.

- [Running sfu-single locally](Running-SFU-Single.md)
- [Modes and what they do](Modes.md)
- [Capacity detector](Capacity-Detector.md)
- [Try it in GitHub Codespaces](../../README.md#try-it-in-a-browser-github-codespaces)

For a real browser publisher/viewer flow, see the repository
[browser quickstart](../../README.md#quickstart-real-browser-stream-on-this-machine)
and [setup guide](../setup.md).

---

*This page follows the README and `docs/setup.md`; those repository documents are canonical if instructions differ.*
