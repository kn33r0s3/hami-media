# Changelog

All notable changes to hami-media. Format: Keep a Changelog
(`## [x.y.z] - YYYY-MM-DD`, `Added` / `Changed` / `Fixed` /
`Security`). Versioning: semantic versioning (`docs/versioning-17.7.md`).
Every tag gets an entry here before the tag is created (job 17.8).

## [Unreleased]

### Security

- The server program contains only the example pages and the browser SDK. Before,
  `go:embed` took whole folders, with every file in them at build time: also
  ignored ones, such as an example's settings or database, which `serve` then
  handed to anybody.
- `HAMI_SFU_TURN_SFU_ONLY=true` limits the TURN server to the SFU's address and media
  ports. With REST credentials, one person may hold 40 relay connections at a time.

- `serve` limits a signaling body to 128 KiB. Before, one unauthenticated 4 MiB
  request could make the server allocate more than 800 MiB on Go 1.27.4.
- `serve` gives a client 15 seconds to send a request and closes unused
  connections after 3 minutes. Before, a client could hold them open forever.
- A viewer can no longer replace another viewer's connection by sending its
  `subscriber_id`; `serve` answers 403.
- `/browser-token` is refused for requests that came through a proxy, and when
  the server has an advertised address or a trusted proxy.
- The TURN server refuses to relay to loopback and private addresses. Before, a
  viewer's credentials could reach services on the TURN host.
- One token subject may hold 16 event streams in a room. A further stream
  replaces the oldest one if that is at least 30 seconds old, and otherwise gets
  429. A stream that does not read is closed. `display_name` may be at most 256 bytes.
- `X-Forwarded-For` spread over several header lines is now read completely.
- `serve` refuses to start with the placeholder secrets from `deploy/`.
- `scripts/release-check.sh` now runs the vulnerability scan and tolerates no
  failing test. It is BLOCKED on Go 1.27.4, which has known vulnerabilities.

### Added

- Hami Live 1.0.0-rc.1 (`examples/android/hami-live`): accounts, rooms, broadcasts,
  chat and moderation on an SQLite store, one page for the web and Android. What it
  can do, and what is not proven, is in its `CAPABILITIES.md`.

- In `serve`, a new H.264 viewer starts from the newest keyframe in the publisher's
  packet history and jumps to live video at the next keyframe. It no longer waits for
  a new keyframe. Keyframe requests from several viewers are merged.
- SDK option `pauseUnwatched`: a publisher stops sending video, or single simulcast
  layers, that no viewer needs. Off by default. The server sends `publisher-demand`
  events on `/rooms/{room}/events?demand=1`.
- SDK option `maxRepairDelayMs` (250 by default): on a connection that loses packets,
  a viewer delays its video long enough for lost packets to be sent again.
- `serve` sends the packets that hold a keyframe's parameter sets twice. Chromium
  froze for about half a second when one was lost.
- With simulcast, `serve` compares each viewer's bandwidth report with what the layers
  really send. A viewer on a slow link leaves its layer before packets are lost, and
  returns to a higher one when the link allows it. The lower layer's keyframe is asked
  for when the full queue on the way has room again. Random loss alone no longer lowers
  the quality. A viewer also leaves a layer that stops while others go on, as browsers
  with a weak upload do; joining such a stream took six to eight seconds before.
- SDK option `opusDTX`: almost no audio packets while the microphone is silent.
- SDK error `CONNECTION_FAILED` when media cannot connect. Reconnection waits longer
  after each failed try and stops with `RECONNECT_FAILED` after 12.
- `serve` answers 503 when no UDP media port is free, and warns at startup when the
  port range is smaller than its limits.
- `serve` metrics: packets received, forwarded and dropped, and bytes forwarded. The
  totals do not fall when a room closes.
- Opt-in private network mode for `serve` (`HAMI_SFU_ICE_PRIVATE_NETWORK`).
  It lets an operator advertise an RFC 1918 or IPv6 unique local address on a
  trusted LAN. The default is unchanged, and the mode is not a firewall.
- Exploratory T05 Linux CPU test kit for Hami and LiveKit
  (`scripts/linux-cpu-experiment.py`, `scripts/linuxcpu`). It has not run on
  Linux; that confirmation is BLOCKED until a Linux host is provided.
- LiveKit capability comparison in `docs/capability-status.md`. WHIP, recording
  and multi-node are now described as test-only prototypes.
- T02 real-browser terminal ICE-failure harness using the existing test-only
  UDP impairment owner and a bounded HamiClient retry-exhaustion SDK
  regression. Physical Chromium recovery remains unverified on this machine.
- Agent-oriented repository contract (AGENTS.md, llms.txt), application integration guide, and OpenAPI 3.1 serve-mode schema.
- CommonJS/ESM/TypeScript package exports for HamiDirectPeer, HamiLiveState, and HamiPeerTree; peer relay helpers remain experimental.
- T03 local regression coverage for public ICE environment validation and generated candidate address/UDP-port mapping; this is loopback TEST evidence, not public-network proof.

- Benchmark preregistration (16.1) and win bar (16.2) — frozen before
  the first comparison run (`docs/benchmark-preregistration.json`).
- One benchmark runner with host preflight and R4-schema JSON output
  (`scripts/benchmark-runner.sh`, job 15.5).
- Result schema validator (`scripts/validate-result.py`, job 15.6).
- Counts-table generator from raw files with a REPORT.md §4.5 match
  check (`scripts/generate-counts-table.py`, job 15.7).
- LiveKit comparison generator (`scripts/compare-livekit.py`, job 16.6).
- Hardware record script (`scripts/record-hardware.sh`, job 16.5).
- Uniform host preflight wrapper (`scripts/host-preflight.sh`, job 18.1).
- Deterministic-seed tests (`determinism_test.go`, job 15.2).
- ABORTED-BY-HOST watchdog test and heap-cap test
  (`host_safety_test.go`, jobs 18.4, 18.5).
- Dockerfile (pinned bases, non-root user) + Trivy scans (job 17.1).
- systemd socket + service + Go launcher (job 17.2).
- Architecture, operator, API and SDK docs (job 17.3).
- Known-limitations document (job 17.4).
- Third-party license audit + NOTICE (job 17.5).
- Name and trademark check (job 17.6).
- LiveKit forwarder comparison at v1.13.11 (job 19.1).
- Build/contribute/adopt decision framework (job 19.2).
- Fail-before/pass-after register (job 15.1, partial — most records owed).

### Changed

- Viewer connections in `serve` no longer run the workers for received media, and
  a host that owns its public address opens no mDNS sockets: 15.5 goroutines and one
  UDP socket per viewer in a local test, from 23.6 and 4.
- The alert rules and the dashboard use only metrics that `serve` exports. Before,
  some alerts could never fire.
- The SDK examples subscribe to video and audio. Before, they had no sound.
- `POST /viewer` answers 404 instead of 408 when a track does not appear, and
  waits at most 10 seconds. `/members` and `/events` answer 404 for a room that
  does not exist.
- The SFU no longer forwards the publisher's RTP header extensions, which belong
  to the publisher's connection. This also removes a header copy per viewer: in
  a local benchmark, one packet for one viewer costs 362 ns and no allocation,
  instead of 459 ns and 4 allocations. Reading the clock once per packet makes it
  about 320 ns. Encryption and sending are not included.
- Dependency bump: `golang.org/x/crypto` v0.48.0 -> v0.59.0,
  `golang.org/x/net` v0.50.0 -> v0.63.0, `golang.org/x/sys` v0.41.0
  -> v0.50.0; `go` directive 1.24.0 -> 1.26.0 (required by the fixed
  deps). Clears 17 HIGH Trivy findings (0 HIGH, 0 CRITICAL after).

### Fixed

- TURN REST credentials: relayed media no longer stops a few minutes after a join.
  The expiry now limits only the opening of a relay connection. A running one was cut
  as soon as its permissions had to be renewed after the expiry.
- SDK: picture and sound of a publisher reach viewers as one stream, so browsers keep
  them in step, and `streams[0]` holds both.

- SDK: a viewer client without simulcast can subscribe again after it gave up. Before,
  it refused with `INVALID_LAYER`.
- The list of forwarding errors that a room keeps is limited to 1,000.
- Stopping `serve` now answers requests in progress. Before, the process ended
  at once and dropped them. A second signal ends a slow stop.
- A `/viewer` request that waits for a track no longer holds a subscriber slot
  or blocks room deletion and shutdown.
- Frozen video: a viewer whose video is withheld asks for a keyframe every
  second until it arrives. Before, one shared limit per publisher could drop the
  only request.
- A viewer that stalled once gets full video back. Before, it received keyframes
  only until it rejoined.
- A viewer with simulcast enabled is now also stepped down when it stalls.
- Changing the system clock no longer delays keyframe requests.
- One malformed RTP packet no longer removes a publisher's track.
- Video withheld from a slow viewer is no longer sent twice once it recovers.
- Simulcast: a layer switch now includes the new layer's parameter sets, asks
  that layer for a keyframe only when it can use one, and never repeats sequence
  numbers.
- Browser SDK: a viewer recovers when one of its hosts has left, follows new
  track IDs, and joins hosts again when they return, also when several return
  together or while the event stream is down.
- Browser SDK: `switchLayer()` and automatic recovery no longer interrupt each
  other, and `leave()` during a switch does not bring the viewer back.
- Browser SDK: a layer switch that the server refuses, for example because a host
  is rejoining, no longer ends a viewer that uses `autoReconnect`.
- Browser SDK: `publish()`, `subscribe()` and `join()` now reject when they are
  cancelled. Before, they could stay pending forever in Chromium.
- Browser SDK: a cancelled `publish()` no longer removes the next one, and a
  cancelled `join()` or direct offer sends no request.
- Browser SDK: a TURN server that does not answer delays a join instead of
  preventing it.
- Browser SDK: a `tokenProvider` that throws or hangs no longer ends
  reconnection.
- Browser SDK: `leave()` and `stopPublishing()` stop sending media at once
  instead of after the server's answer.
- Browser SDK: `onMemberLeft` reports members that left while the event stream
  was down, and `onError` reports a stream that cannot start.
- Browser SDK: a screen chosen after publishing stopped is no longer captured.
- `HamiDirectPeer.waitForSignalingReady()` works with a real `HamiClient`.
- `import HamiClient from 'hami-media-client'` compiles with TypeScript's
  `nodenext` resolution.
- The example viewer and streamer pages can join again without a new invite link.
- Serve mode no longer keeps a private copy of the last 1,024 video packets for
  every viewer. Viewers are repaired from the publisher track's shared packet
  cache, which now keeps up to 2 seconds (at most 1,024 packets) per track.
- A retransmission that is itself lost is now resent from the shared cache;
  previously the router ignored repeated NACKs for 500 ms.
- Simulcast viewers on long round trips are repaired from the whole shared
  packet history. Routes to source packets and the playout deadline were
  limited to 500 ms, so late repairs were skipped.
- Browser `serve` chat now limits each signed subject to 120 messages/minute
  per room. Previously only the shared 6,000/minute IP ceiling applied, so one
  participant could flood a room. `docs/api.md` now states the real limits.
- Browser E2E harness drains Chromium's output (a full pipe froze
  `getUserMedia` on macOS), isolates each participant in its own browser
  context, and counts only its own browser in the host memory guard.
- Browser SDK: the room event stream no longer stops for good after 12 drops
  in total; the limit now counts consecutive failures.
- Browser SDK: `subscribe()` viewers now follow a publisher that rejoins with
  new track IDs, and multi-track viewers keep each watched track.
- Browser SDK: a publisher reconnect keeps the shared screen or replaced
  camera instead of reverting to the original camera.
- Browser SDK: a failed `switchLayer()` leave request no longer disables
  automatic reconnect for the subscription that is still live.
- Browser test scripts find the installed Playwright Chromium instead of one
  hardcoded build, and S4-S8 wait for state instead of fixed sleeps.
- Corrected the self-hosted deploy guide to require an owner-only `0600`
  HMAC key and documented upgrade/rollback verification; clarified browser
  `serve` `/health` versus bearer-protected M7-H readiness.
- Added the missing `sync` import used by the concurrent profile bitrate
  controller worktree change.
- Aligned `HamiClient.VERSION` with the v0.5.0 browser package contract and
  added a regression assertion for the exported runtime version.
- Removed duplicate named exports from the TypeScript declaration entrypoint
  and added a package-import type regression using pinned TypeScript 7.0.2.
- Heap-budget monitor now cancels the proof context before publishing the
  exceeded-budget error, so observing the error also observes cancellation.
- Browser `serve` metrics now require the admin bearer key; publisher/viewer
  joins and peer signaling now enforce the existing per-IP/per-subject rate
  policies before room acquisition.
- HamiClient reconnect now releases the old publisher/viewer endpoint before
  replacement. A test-only UDP-mux wrapper and real Chromium proof cover
  natural ICE interruption and recovery on one host without `CAP_NET_ADMIN`.
- HamiClient now supports application-supplied token refresh for expired
  publisher/viewer credentials. Replacement tokens are validated for room,
  subject, role, and expiry; concurrent refreshes share one provider result.
- HamiClient now reconnects room-event streams and rehydrates membership after
  a server process restart. A real Chromium/loopback proof covers publisher,
  viewer, decoded media, identity, endpoint, and cleanup recovery.
- Other bug fixes in §§2-4 are clusters A/B's work; their records land in
  `docs/fail-before-pass-after-register.md`.

## [0.1.0] - 2026-11-25

Initial versioned baseline. The tree at `main.go` sha
`9b253fafc2a73a251101fd4435c98ec2c6e17b0f07d94594b6d918b2294fd19a`
is the first tagged baseline; everything before it is unversioned
working history. Measured anchors carried into this release:
20x7,500 strict x3, 20x8,000 strict x6 (REPORT.md §4.5).
