# Run a local load test

`scripts/load-test.py` is the friendly entry point for an H.264 SFU load
test. It builds the current checkout when needed, supplies the raw input frame
rate, checks the repository's hard caps, preserves a failed run, and writes a
`run.json` manifest with the exact command and links to every log.

## Prerequisites

- Go installed (`go version`).
- A raw Annex-B H.264 video file.
- For a large run, a machine with enough CPU, memory, disk, and working UDP.

Raw H.264 does not contain reliable frame-rate timing metadata. The runner
defaults to 30 fps; set `--frame-rate` to match your file. It does not silently
substitute a generated clip for your input.

If your source is a regular video file rather than raw H.264, convert it once
with FFmpeg. This example creates a 1280×720, 30 fps Annex-B file:

```sh
ffmpeg -i input.mp4 \
  -vf "scale=1280:720:force_original_aspect_ratio=decrease,pad=1280:720:(ow-iw)/2:(oh-ih)/2" \
  -r 30 -an -c:v libx264 -preset veryfast -tune zerolatency \
  -pix_fmt yuv420p -f h264 stream-720p30.h264
```

For an original raw `.h264` input, use that file directly and pass its actual
frame rate; do not convert it merely to satisfy the runner.

## First use

From the repository root, try one publisher and one viewer first:

```sh
python3 scripts/load-test.py --video /path/to/video.h264
```

The binary is built into that run's evidence folder, so a missing or stale
`./hami-media` is not a prerequisite. To reproduce the earlier 10-publisher
test, run:

```sh
python3 scripts/load-test.py \
  --video /path/to/original-1280x720-30fps.h264 \
  --frame-rate 30 \
  --publishers 10 \
  --viewers-per-publisher 500 \
  --duration 60s \
  --yes
```

The `--yes` flag explicitly confirms a run of 1,000 or more simulated viewers.
The host health preflight and heap safety stop remain enabled. Do not bypass
them or raise the heap budget just to make a run pass.

There is a hard limit of 500 viewers per publisher and 10,000 total viewers.
Therefore 10 publishers can represent at most 5,000 viewers; 10,000 simulated
viewers requires at least 20 publishers. These are local simulated peers, not
real devices or proof of internet-scale capacity.

## Evidence and failed attempts

Every invocation gets a unique directory under `results/load-tests/` by
default. `run.json` records the source commit/hash, input hash, configuration,
exact invocation, exit code, and status. `result.json`, `stderr.log`, and
`build.log` are retained even when setup or the run fails. The runner refuses
to overwrite an existing output directory.

Use `--out results/my-run` to choose a directory. Use `--binary ./hami-media`
only when you intentionally want to test a binary you built yourself; the
default always builds from the current source.

Inspect a completed run:

```sh
cat results/load-tests/<run-id>/run.json
cat results/load-tests/<run-id>/result.json
tail -n 80 results/load-tests/<run-id>/stderr.log
```

Do not treat a setup failure (missing input, build failure, or blocked UDP) as
a capacity verdict. Mac and Codespaces results are development evidence, not
the reference-machine proof required by the guidebook.

## Linux server CPU: Hami and LiveKit

**Status: BLOCKED, never run.** It needs a Linux host that nobody has provided
yet. A Linux PC on the same LAN is enough for this test, but not for T09. This is an exploratory T05 test. It is not the frozen T09 comparison,
which uses LiveKit v1.13.11 and the rules in `docs/livekit-comparison-oss.md`.
Its results must not be quoted as T09 results or as capacity.

`scripts/linux-cpu-experiment.py` runs on the load-generator machine. It starts
one server at a time on the Linux host over your existing SSH access, sends the
same clip through the same viewer code, and stops the server after each run.

### What you need

- A dedicated Linux host for the servers, with at least 512 MiB free memory,
  10 GiB free disk and no more than 512 MiB swap in use. `python3` and SSH key
  access are required. `perf` is needed only for profiles.
- A second machine for the load generator, with Go and this checkout.
- A LiveKit server binary already on the Linux host. The script never downloads
  one.
- Network access from the generator to TCP 8190 and UDP 50000-60000 on the host.
  Limit it to the generator's address: signaling is plain HTTP, and each run
  uses a new random key.
- One fixed IPv4 address for the Linux host. A LAN address works: the script then
  turns on `HAMI_SFU_ICE_PRIVATE_NETWORK` for Hami. If a public address is not on
  the host's own interface, add `--bind 0.0.0.0`.
- A wired gigabit link between the two machines. At 150 viewers the generator
  receives about 190 Mbps of video plus overhead, which Wi-Fi may not sustain.

### Run it

Make the clip once and keep the file, so that every run uses the same bytes:

```sh
ffmpeg -f lavfi -i testsrc2=size=1280x720:rate=30 -t 10 -c:v libx264 \
  -preset veryfast -tune zerolatency -profile:v baseline \
  -b:v 1200k -maxrate 1200k -bufsize 1200k -g 30 -pix_fmt yuv420p \
  -f h264 stream-720p30.h264
```

```sh
python3 scripts/linux-cpu-experiment.py \
  --server-ssh <ssh-host> --server-ip <address-of-the-linux-host> \
  --livekit-bin <path-on-the-linux-host> --clip stream-720p30.h264 --profile
```

The defaults are 10, 50 and 150 viewers, three runs each and a 60-second window.
That takes about 30 minutes.

### What it records

- **Setup:** CPU, memory, kernel, Go version, Hami commit, a hash of all
  uncommitted work, the LiveKit version, and hashes of both binaries and the clip.
- **Server:** CPU and memory from `/proc`, CPU time per UDP datagram sent, and
  CPU per delivered Mbps. The window is timed by the server's own clock.
- **Viewers:** delivered packets, complete frames, decodable frames, freezes over
  200 ms, frame delay and join time. Viewers check every payload against the
  clip but do not decode it. Real-browser decoding is a separate test (V8).
- **Profiles:** one extra `perf` run per server, kept out of the results.

The server that runs first alternates. A run is marked invalid, kept in
`runs.jsonl` and left out of the medians when the generator used more than 70% of
its CPU, sent a frame more than 20 ms late, or saw unknown payloads, or when other
work used more than 10% of the Linux host. The script refuses to call a run
evidence when the server is not Linux or both roles are on one machine.

Read the profiles before proposing any change to the send path. Neither a thread
cap nor a send limiter may ship without a gain in these runs and a regression
test. This does not close V7, which needs 500 and 1,000 viewers.

### Try the kit without a Linux host

```sh
python3 scripts/linux-cpu-experiment.py --smoke --clip stream-720p30.h264 \
  --viewers 3 --runs 1 --seconds 8
```

A smoke test only proves that the kit runs. It records no server CPU on macOS and
labels its output `NONE`. Unit tests: `python3 scripts/test_linux_cpu_experiment.py`
and `go test ./scripts/linuxcpu`.

## Linux send path experiment (prepared, not run)

**Status: BLOCKED on a Linux host.** No code exists for it, on purpose.

**Question:** does sending all packets of one frame for one viewer with one UDP GSO
call lower the CPU time per delivered Mbps, without more loss, delay or memory?

1. **Profile first.** Run the kit above with `--profile` at 50 and 150 viewers.
   Stop if the UDP send system call uses less than 30 % of the server's CPU time.
2. **Check the bound.** Count packets per frame in the clip. At 1.2 Mbps and 30 fps
   it is about five, so at most four of five send calls can disappear.
3. **Micro-benchmark.** One goroutine sends the recorded packet sizes to a
   connected socket on the second machine, with plain calls and with GSO. All
   segments in one call have the same size, except the last, which may be smaller.
   Three runs of each.
4. **Prototype in the sender owner** (`nackWorker` and the media socket) only if
   step 3 saves at least 30 % of the send CPU time. Keep one queue per viewer. Never
   wait for more packets: send what is already queued. Fall back to plain calls when
   the kernel answers `EIO` or `EINVAL`.
5. **Compare** with the kit above, three runs per viewer count, order alternating.

**Accept** only if CPU per delivered Mbps falls by at least 15 % at 150 viewers in
every run, p99 frame delay grows by less than 1 ms, loss and memory per viewer do not
grow, and a stopped viewer still does not delay another one.

**What can go wrong:** SRTP adds bytes to every packet and packet sizes differ, so
few packets of a frame may share one size; some virtual network cards drop GSO
packets; and Pion's ICE layer writes one packet at a time, so the batch has to pass
through it without a second media path.
