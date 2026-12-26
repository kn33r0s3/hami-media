# CI (15.3) — loopback integration tests

Job 15.3: CI runs the loopback integration tests on every change.

Status: **PARTIAL — job content written 25 Nov 2026; the workflow
file itself belongs to cluster A** (`.github/workflows/ci.yml` is
theirs). This file is the loopback-integration job they include. It
is also saved as `docs/ci/loopback-job.yml` so it can be dropped into
`ci.yml` verbatim.

## The job (see docs/ci/loopback-job.yml)

- Runs on every push and pull request, on `ubuntu-latest` with Go
  1.24+ (pinned in the workflow).
- Steps: checkout, set up Go, `go vet ./...`, `gofmt -l` (must be
  empty), `scripts/leak-scan.sh .`, then the full test suite
  `go test ./...`.
- The loopback integration tests are the in-process WebRTC tests:
  `TestLocalPairReceivesAudioAndVideoRTP`,
  `TestLocalSFURoutesAuthorizedStreamsAndRTCP`,
  `TestLocalSFUCascadeRoutesRTCPAcrossWorkers`,
  `TestSFUTURNRelayCarriesMedia`, plus the UDP-mux counting tests.
  They exercise real Pion peer connections over loopback UDP.

## Known runner difference (stated, not hidden)

In this VM sandbox those six tests FAIL — the sandbox blocks
unconnected UDP sends, and Pion only ever sends unconnected, so no
ICE packet can leave either side. All six pass on a real runner (and
on the reference machine). `TestLocalSFURoutesAuthorizedStreamsAndRTCP`
now injects a one-shot egress packet loss for each viewer and verifies
recovery through the normal NACK path with SRTP replay protection
enabled (see `docs/nack-retransmission-test.md`). The test runs in the
default suite; no replay-disabling tag is used. The CI job therefore
must run on a real runner; sandbox execution fails for environment
constraints, not because of this test.
The release gate (`scripts/release-check.sh`) runs the full Go suite with and
without race detection, the browser SDK tests, and the vulnerability, leak,
manifest, atlas and deployment checks. It accepts no failure, so it needs a
machine on which UDP works and `govulncheck` is installed.

## What is owed

- Cluster A wires this job into `.github/workflows/ci.yml`.
- The first green CI run is recorded here with its run URL and sha.
