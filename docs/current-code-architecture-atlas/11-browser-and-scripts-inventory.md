## Appendix C — Browser JavaScript and HTML function inventory

These assets are embedded by `serve.go` or used by the standalone sample/test harness. The browser SDK is packaged as `hami-media-client` (`package.json` v0.5.0) with CommonJS, ESM, and TypeScript entrypoints. HamiClient's SFU path is the primary browser integration. Opt-in bounded media and event-stream reconnect has focused SDK tests and real Chromium proofs for natural UDP interruption, application-supplied token refresh, and full process restart through the production browser-serving handlers. Real same-host runs pass for those three cases; remote-network recovery and a full browser matrix remain unverified. Direct-peer/state/tree helpers remain experimental.

| File | Declared functions / methods | Responsibility |
|---|---|---|
| `sdk/web/hami.js` | Top-level: `simulcastEncodingParameters`, `HamiError`, `scrubDetail`, `setH264CodecPreference`, `HamiClient`, `iceConfigFromToken`, `decodeTokenClaims`. `HamiClient` methods: `_post`, `_tokenRequirement`, `_tokenIsValid`, `_ensureToken`, `_get`, `_attachMediaPeerListeners`, `_syncMediaPeerDisconnectGrace`, `_handleMediaPeerState`, `_beginMediaReconnect`, `_recoverMediaPeer`, `_reconnectDelay`, `_cancelReconnectDelay`, `publish`, `replaceVideoTrack`, `subscribe`, `join`, `muteAudio`, `muteVideo`, `shareScreen`, `stopScreenShare`, `stopPublishing`, `connectEvents`, `_openEventSource`, `_rehydrateEventMembers`, `_handleEventStreamFailure`, `sendPeerSignal`, `hasRole`, `getRTCConfiguration`, `sendChat`, `getMembers`, `getPeers`, `switchLayer`, `getState`, `leave`. | Browser WebRTC client; token-aware publish/viewer peer negotiation; optional application-supplied token refresh with room/subject/role/expiry validation and concurrent deduplication; optional simulcast; opt-in bounded media reconnect after terminal state or 16-second grace while either ICE or aggregate PeerConnection state is disconnected; bounded event-stream reconnect and room-member rehydration; H.264 codec preference; track replace/screen share/mute; SSE members/chat/peer events; explicit leave and cancellation. |
| `sdk/web/hami-direct.js` | Top-level: `HamiDirectPeer`, local `cleanup`, `onOpen`, `waitForIceGatheringComplete`, `check`. `HamiDirectPeer` methods: `_ensureEvents`, `waitForSignalingReady`, `_newPeerConnection`, `_newSignalID`, `_bindStateChannel`, `_wirePeer`, `offer`, `_acceptOffer`, `handleSignal`, `sendState`, `close`, `closeAll`. | Separate direct WebRTC peer connections and replaceable LiveState channel; incoming offers are explicitly authorized by the caller callback; direct media does not traverse the SFU router. |
| `sdk/web/livestate.js` | `fail`, `toUint64`, `toInt64`, `asBytes`, `validate`, `encode`, `decode`, `Receiver`, `copyState`, `createReplaceableStateChannel`, `sendState`, `bindStateReceiver`; `Receiver.apply`, `Receiver.getState`. | Binary state frame format, field/payload validation, encoding/decoding, epoch and sequence handling, snapshots/replace operations and unreliable unordered DataChannel setup. |
| `sdk/web/peertree.js` | `planFanout`. | Deterministic bounded-child peer-tree topology planner; a topology helper, not a server-side SFU subscription scheduler. |
| `sdk/web/README.md`, `sdk/web/index.cjs`, `sdk/web/index.mjs`, `sdk/web/index.d.ts`, `sdk/web/index.test.js`, `sdk/web/index.types.test.ts` | Package integration guide, CommonJS/ESM entrypoints, TypeScript API declarations, and runtime/type-import tests for `hami-media-client`. Package metadata and `HamiClient.VERSION` are aligned at 0.5.0; the TypeScript package-import test uses pinned TypeScript 7.0.2. No full supported-browser matrix is established. |
| `sdk/web/hami.test.js` | Test doubles/helpers discovered: `fakePeerConnection`, `newClient`; WebRTC fake methods include `addTransceiver`, `createOffer`, `setLocalDescription`, `setRemoteDescription`, `close`, `getUserMedia`, `pcFactory`. | Browser SDK tests, including stale publisher/viewer callback suppression after PeerConnection replacement and aggregate-only disconnect grace/recovery when ICE stays connected, and legacy single-track subscription reconnect preserving its two-transceiver layout, selected key, identity, and requested layer without a roster lookup. |
| `sdk/web/hami-direct.test.js` | `FakeDataChannel`, `FakePeerConnection`, `fakeClient`; fake peer methods include `constructor`, `send`, `close`, `addTrack`, `createDataChannel`, `createOffer`, `createAnswer`, `setLocalDescription`, `setRemoteDescription`, `getRTCConfiguration`, `hasRole`, `_pcFactory`, `sendPeerSignal`, `authorizeIncomingOffer`, `signalingWaiter`. | Direct peer signaling, role and state-channel tests. |
| `sdk/web/livestate.test.js` | DataChannel test helpers include `createDataChannel`, `onState`. | LiveState encode/decode/receiver/DataChannel tests. |
| `sdk/web/peertree.test.js` | No named function declaration at top level detected. | Peer-tree planner tests. |
| `examples/browser-token.js` | `parseHamiServerURI`, `inspectHamiToken`, `checkHamiServer`, `requestBrowserToken`. | Example-only URL validation, token claim inspection, health check and local browser token request. |
| examples/android/hami-live/ | MainActivity reads a build-time HTTPS app-backend origin, hosts the Android WebView and gates camera/microphone permissions; hami-live-entry.js imports HamiClient from the root hami-media-client package; index.html owns email/password sign-up/sign-in, guest entry, app-room discovery, publishing, viewing, chat, mute and leave through that SDK; demo-server/server.mjs owns application users, salted scrypt password hashes, guest/account sessions, app-room catalogue/membership, one-server media placement, token issuance orchestration (dual publish+subscribe for hosts, subscribe-only for viewers), a route-allowlisted same-origin Hami client proxy and SSE forwarding; demo-server/demo-database.json is the sample seed; demo-server/server.test.mjs exercises app identity, room provisioning, authorization, proxy and account behavior; Gradle bundles the root package into generated WebView assets. | Independent app/backend built around Hami Media only; no second WebRTC client, embedded Go SFU, external media provider, or app-owned signaling. JSON account DB and in-memory sessions are demo-only; account verification/recovery and production persistence are absent. The local app suite passes 19/19 backend tests plus the frontend/package-boundary check; a public HTTP smoke test confirmed app signup, room provisioning, scoped token minting and member proxy. External-network AV and device install remain unverified. |
| `examples/feed.html` | Vertical-feed integration example using the packaged browser client. |
| `examples/relay-tree.html` | Experimental peer relay-tree UI/planning example; not a production relay scheduler. |
| `examples/direct-peer.html` | `log`, `setStatus`, `waitForOpen`, `opened`, `closed`, `cleanup`, `makeRTCConfiguration`, `installDirectPeer`, `refreshStats`. | Direct peer demo page; direct WebRTC session lifecycle and diagnostics. |
| `examples/streamer.html` | `isDeepAREffect`, `getFilterLabel`, `setStatus`, `setServerCheck`, `explainStreamerError`, `createCameraSourceVideo`, `cleanup`, `checkReady`, `stopFilterPipeline`, `drawFilterFrame`, `startFilterPipeline`, `loadDeepARSDK`, `startDeepARPipeline`, `stopDeepARPipeline`, `restoreDeepARCameraConstraints`, `changeLiveFilter`, `appendChat`. | Streamer demo; camera/microphone capture, optional DeepAR filter pipeline, publish controls, UI state and chat. |
| `examples/viewer.html` | `setStatus`, `setServerCheck`, `explainViewerError`, `appendChat`, `addParticipantTile`, `removeParticipantTile`, `subscribeToMember`, `focusTile`, `unfocusTile`. | Viewer demo; subscription tiles, status, participant UI and chat. |
| `sample-apps/web/index.html` | `$`, `log`. | Minimal independent sample page. |
| `test/browser_e2e.mjs` | Browser/CDP orchestration, synthetic publisher/viewer media, UDP impairment and native-peer diagnostics, server restart, token refresh, host/loopback counters, JSON telemetry and evidence output. | Browser E2E orchestration for same-host Chromium recovery and equivalence/control scenarios; it does not certify remote-network or mobile media. |
| `test/get_default_offer_sdp.mjs`, `test/get_offer_sdp.mjs` | `run` in each file. | Offer/SDP diagnostic helpers. |
| `test/playout-test.mjs` | `countPlayoutStalls`. | Browser playout-stall sampling. |
| `test/test_codec_capabilities.html` | `run`. | Browser codec capability inspection. |
| `test/web-sdk-test.mjs` | `FakeTrack`, `FakeStream`, `FakePeerConnection`, `fakeFetch`. | Browser SDK fake environment test. |
| `test/run_chrome_codec_test.mjs`, `test/test_cdp.mjs`, `test/test_suite_s4_s11.mjs`, `test/web-sdk-replace-video-test.mjs` | No top-level function declarations detected by the declaration scan. | Codec/Chrome/CDP suite, scenario runner and replace-video test. |

## Appendix D — Python and shell tool inventory

### Python declarations

| File | Functions / classes | Responsibility |
|---|---|---|
| `scripts/atlas-coverage.py` | `main`, `_link_target`, `_local_link_path`, `_check_chapter_index`, `_check_local_links`, `_check_test_inventory`, `_source_pin` | Validates the 13-chapter atlas index, linked chapter files, local Markdown targets, Go test inventory and source snapshot pin. |
| `scripts/baseline-json.py` | `read_statuses`, `main` | Construct baseline JSON from test/status inputs. |
| `scripts/compare-livekit.py` | `load`, `main` | Compare recorded Hami/LiveKit results. |
| `scripts/delivery-economics.py` | `sha256_file`, `parse_viewer_steps`, `validate_load_confirmation`, `parse_args`, `git_value`, `host_identity`, `record_host_observation`, `host_network_delta`, `summarize_trial_result`, `invoke_load_trial`, `main` | Controlled delivery/load trial orchestration and evidence/economics reporting. |
| `scripts/generate-counts-table.py` | `med`, `trial_stats`, `parse_report_table`, `main` | Generate summarized counts/statistics from reports. |
| `scripts/leak-scan.py` | `main` | Scan tracked source for sensitive local-path/credential patterns. |
| `scripts/load-test.py` | `sha256_file`, `utc_now`, `parse_args`, `validate`, `write_manifest`, `main` | Load-test manifest, input validation, run metadata and execution entry point. |
| `scripts/source-manifest.py` | `is_generated_artifact`, `tracked_source_paths`, `build_manifest`, `main` | Deterministic tracked-source manifest and check/write mode. |
| `scripts/test_atlas_coverage.py` | `create_repository`, `AtlasCoverageTest`, `run_checker`, `test_warns_for_stale_pin_without_failing_coverage`, `test_fails_when_a_local_atlas_link_is_missing`, `test_fails_when_a_linked_chapter_is_missing`, `test_fails_when_a_go_test_declaration_is_missing_from_atlas` | Four focused regression cases for stale pins, missing links/chapters and unlisted Go test declarations. |
| `scripts/test_delivery_economics.py` | `DeliveryEconomicsRunnerTests` | Delivery-economics runner tests. |
| `scripts/test_load_test.py` | `LoadTestRunnerTests` | Load-test runner tests. |
| `scripts/test_source_manifest.py` | `SourceManifestTest` | Source-manifest tests. |
| `scripts/test_verify_numbers.py` | `fixtures`, `VerifyNumbersTests` | Numeric result verifier tests and fixtures. |
| `scripts/test_write_test_summary.py` | `WriteTestSummaryTest` | Test-summary writer tests. |
| `scripts/validate-result.py` | `validate`, `main` | Validate structured benchmark result artifacts. |
| `scripts/verify-numbers.py` | `VerificationError`, `require`, `decimal`, `unit_info`, `close_enough`, `load_json`, `index_trials`, `verify_percentiles`, `verify_arithmetic`, `verify_trial_counts`, `median`, `verify_repeat_stats`, `verify`, `verify_report`, `main` | Check arithmetic, percentile summaries, repeated trials and result/report consistency. |
| `scripts/write-test-summary.py` | `sha256`, `main` | Summarize test result artifacts with hashes. |

### Shell scripts and operational roles

| File | Role |
|---|---|
| `scripts/benchmark-runner.sh` | Benchmark command/run wrapper. |
| `scripts/build-reproducible.sh` | Reproducible build helper. |
| `scripts/fuzz-smoke.sh` | Bounded parser fuzz smoke invocation. |
| `scripts/host-preflight.sh` | Host readiness and safety checks before a load/scale run. |
| `scripts/leak-scan.sh` | Shell wrapper for source leak scanning. |
| `scripts/nightly-scale.sh` | Nightly scale-run wrapper. |
| `scripts/record-hardware.sh` | Capture hardware/host metadata alongside evidence. |
| `scripts/release-check.sh` | Release validation wrapper. |
| `scripts/share-demo.sh` | Share/demo setup helper. |
| `scripts/soak.sh` | Soak-run wrapper. |
| `scripts/test-all.sh` | Local test/quality suite orchestration. |
| `scripts/verify-os-tuning.sh` | OS tuning/verification checks. |
| `scripts/vm-linux-baseline.sh` | Linux VM baseline runner. |
| `scripts/vuln-scan.sh` | Vulnerability scanning wrapper. |

### Shell/Python composition graph

```mermaid
flowchart TB
  USER[Operator] --> PRE[host-preflight.sh]
  PRE --> RUN[benchmark-runner.sh / load-test.py]
  RUN --> HARD[record-hardware.sh]
  RUN --> RAW[raw result artifacts]
  RAW --> VAL[validate-result.py]
  RAW --> NUM[verify-numbers.py]
  RAW --> SUM[write-test-summary.py]
  SUM --> COUNTS[generate-counts-table.py]
  USER --> ALL[test-all.sh]
  ALL --> LEAK[leak-scan.py]
  ALL --> GO[Go format / vet / test / race / fuzz]
  ALL --> JS[Node SDK tests]
  ALL --> MAN[source-manifest.py]
  RELEASE[release-check.sh] --> BUILD[build-reproducible.sh]
  RELEASE --> LEAK
```



### Current Hami Live named-room owner/co-host integration — 14 December 2026

examples/android/hami-live/app/src/main/assets/index.html and
examples/android/hami-live/demo-server/server.mjs implement the T06
example-app room experience on top of the existing HamiClient/SFU route:

- POST /api/rooms creates one app-named room and gives its creator the
  permanent owner/first-host seat.
- POST /api/rooms/{room}/host-requests records a viewer's request to join
  the stage. Only the room owner can read
  GET /api/rooms/{room}/host-requests or approve/decline a user through
  POST /api/rooms/{room}/host-requests/{user}/approve|decline.
- GET /api/rooms/{room}/host-status exposes only the signed-in user's
  owner/host/request/viewer state. DELETE /api/rooms/{room}/host-seat
  releases a co-host seat only for that co-host, after their HamiClient leave
  is confirmed.
- The app backend authorizes publisher tokens only for the owner or an
  approved host membership. Every publisher token is bound to that
  participant's own subject and the same app room's Hami media-room ID.
- MAX_ROOM_PUBLISHERS=10 limits approved seats including the owner; the
  actual Hami serve process must also be started with
  -max-room-publishers=10 for the active SFU admission ceiling. The process
  subscriber ceiling remains separate and is not evidence of 5,000 viewers.

The application JSON store is single-process demo storage. Unit tests cover
owner checks, non-owner denial, approval, decline, idempotent requests,
concurrent ten-seat admission, sample-room rejection, same-room token scope,
and voluntary seat release. None of this demonstrates public ICE/UDP, TURN,
remote-device media, production identity storage, or capacity certification.


The dedicated `.github/workflows/hami-live-preview-apk.yml` workflow builds the
Android example with an operator-selected HTTPS `HAMI_LIVE_API_ORIGIN` embedded
in `BuildConfig`. It runs on relevant pushes to `main` and supports manual
`workflow_dispatch`; a separate generic APK build remains part of ordinary CI.
