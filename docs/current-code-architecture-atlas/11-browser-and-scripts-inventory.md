## Appendix C — Browser JavaScript and HTML function inventory

These assets are embedded by `serve.go` or used by the standalone sample/test harness. The browser SDK is packaged as `hami-media-client` (`package.json` v0.5.0) with CommonJS, ESM, and TypeScript entrypoints. HamiClient's SFU path is the primary browser integration. Opt-in bounded media and event-stream reconnect has focused SDK tests and real Chromium proofs for natural UDP interruption, application-supplied token refresh, and full process restart through the production browser-serving handlers. Real same-host runs pass for those three cases; remote-network recovery and a full browser matrix remain unverified. Direct-peer/state/tree helpers remain experimental.

| File | Declared functions / methods | Responsibility |
|---|---|---|
| `sdk/web/hami.js` | Top-level: `simulcastEncodingParameters`, `HamiError`, `scrubDetail`, `withOpusDTX`, `setH264CodecPreference`, `HamiClient`, `iceConfigFromToken`, `decodeTokenClaims`, `hasCandidate`, `withTimeout`, `untilClosed`, `closePeer`, `ignore`, `isFrom`, `matchTracks`. `HamiClient` methods: `_post`, `_tokenRequirement`, `_tokenIsValid`, `_ensureToken`, `_get`, `_attachMediaPeerListeners`, `_syncMediaPeerDisconnectGrace`, `_handleMediaPeerState`, `_beginMediaReconnect`, `_startMediaRecovery`, `_refreshSelectedTracks`, `_recoverMediaPeer`, `_reconnectDelay`, `_cancelReconnectDelay`, `publish`, `_publishStream`, `replaceVideoTrack`, `subscribe`, `_resubscribeAfterRejoin`, `join`, `muteAudio`, `muteVideo`, `shareScreen`, `stopScreenShare`, `stopPublishing`, `connectEvents`, `_openEventSource`, `_rehydrateEventMembers`, `_noteEventMember`, `_rejoinedUnseen`, `_handleEventStreamFailure`, `sendPeerSignal`, `hasRole`, `getRTCConfiguration`, `sendChat`, `getMembers`, `getPeers`, `switchLayer`, `_switchLayer`, `getState`, `leave`. | Browser WebRTC client; token-aware publish/viewer peer negotiation; optional application-supplied token refresh with room/subject/role/expiry validation and concurrent deduplication; optional simulcast; opt-in bounded media reconnect after terminal state or 16-second grace while either ICE or aggregate PeerConnection state is disconnected; bounded event-stream reconnect and room-member rehydration; H.264 codec preference; track replace/screen share/mute; SSE members/chat/peer events; explicit leave and cancellation. |
| `sdk/web/hami-direct.js` | Top-level: `HamiDirectPeer`, local `cleanup`, `waitForIceGatheringComplete`, `check`. `HamiDirectPeer` methods: `_ensureEvents`, `waitForSignalingReady`, `_newPeerConnection`, `_newSignalID`, `_bindStateChannel`, `_wirePeer`, `offer`, `_acceptOffer`, `handleSignal`, `sendState`, `close`, `closeAll`. | Separate direct WebRTC peer connections and replaceable LiveState channel; incoming offers are explicitly authorized by the caller callback; direct media does not traverse the SFU router. |
| `sdk/web/livestate.js` | `fail`, `toUint64`, `toInt64`, `asBytes`, `validate`, `encode`, `decode`, `Receiver`, `copyState`, `createReplaceableStateChannel`, `sendState`, `bindStateReceiver`; `Receiver.apply`, `Receiver.getState`. | Binary state frame format, field/payload validation, encoding/decoding, epoch and sequence handling, snapshots/replace operations and unreliable unordered DataChannel setup. |
| `sdk/web/peertree.js` | `planFanout`. | Deterministic bounded-child peer-tree topology planner; a topology helper, not a server-side SFU subscription scheduler. |
| `sdk/web/README.md`, `sdk/web/index.cjs`, `sdk/web/index.mjs`, `sdk/web/index.d.ts`, `sdk/web/index.d.mts`, `sdk/web/index.test.js`, `sdk/web/index.types.test.ts`, `sdk/web/index.types.test.mts` | Package integration guide, CommonJS/ESM entrypoints, TypeScript API declarations, and runtime/type-import tests for `hami-media-client`. Package metadata and `HamiClient.VERSION` are aligned at 0.5.0; the TypeScript package-import test uses pinned TypeScript 7.0.2. No full supported-browser matrix is established. |
| `sdk/web/hami.test.js` | Test doubles/helpers discovered: `fakePeerConnection`, `newClient`; WebRTC fake methods include `addTransceiver`, `createOffer`, `setLocalDescription`, `setRemoteDescription`, `close`, `getUserMedia`, `pcFactory`. | Browser SDK tests, including stale publisher/viewer callback suppression after PeerConnection replacement and aggregate-only disconnect grace/recovery when ICE stays connected, and legacy single-track viewer recovery retaining its selected key, requested layer, identities, and transceiver layout after one unsuccessful best-effort roster lookup. |
| `sdk/web/hami-direct.test.js` | `FakeDataChannel`, `FakePeerConnection`, `fakeClient`; fake peer methods include `constructor`, `send`, `close`, `addTrack`, `createDataChannel`, `createOffer`, `createAnswer`, `setLocalDescription`, `setRemoteDescription`, `getRTCConfiguration`, `hasRole`, `_pcFactory`, `sendPeerSignal`, `authorizeIncomingOffer`, `signalingWaiter`. | Direct peer signaling, role and state-channel tests. |
| `sdk/web/livestate.test.js` | DataChannel test helpers include `createDataChannel`, `onState`. | LiveState encode/decode/receiver/DataChannel tests. |
| `sdk/web/peertree.test.js` | No named function declaration at top level detected. | Peer-tree planner tests. |
| `examples/browser-token.js` | `parseHamiServerURI`, `inspectHamiToken`, `checkHamiServer`, `requestBrowserToken`. | Example-only URL validation, token claim inspection, health check and local browser token request. |
| `examples/browser-effects.js` | `isColorPreset`, `isDeepAREffect`, `isValidEffect`, `getEffectLabel`, `populateEffectSelect`, `createVideoEffectPipeline`. | Shared browser canvas color-look and on-demand DeepAR Web 5.6.22 effect pipeline for standalone HTML publishing examples (`streamer.html`, `direct-peer.html`, `relay-tree.html`). |
| `examples/android/hami-live/` | Page (`web/js/`): `main` (routes), `api`, `feed` (event stream), `viewer` (`Viewer`), `publisher` (`Publisher`), `stage`, `chat`, `card`, `ui`, `native` and `screens/{discover,watch,studio,account,admin,room}`. Server (`demo-server/`): `server` (settings, commands), `app` (rules and routes), `store` (SQLite, migrations, import of the old JSON file), `broadcasts` (life of a broadcast, reconciler), `feed`, `media` (rooms, tokens, signaling proxy), `http`, `testing`. Android: `MainActivity`. Tests: `demo-server/server.test.mjs`, `web/test/`, `test/e2e.test.mjs` with `test/browser.mjs`; `scripts/check-frontend.mjs`, `scripts/dev.mjs`. | Independent application on top of the SDK and the HTTP interface. An app room is permanent; each broadcast gets its own media room. No second WebRTC client, no SFU, no signing secret in the page or the app. The admin-only verification view shows requirement IDs, components, narrowly scoped live probes, timestamps and application-server environment; gates lacking version-bound evidence remain unverified. State per feature: `CAPABILITIES.md` there. |
| `examples/feed.html` | Vertical-feed integration example using the packaged browser client. |
| `examples/relay-tree.html` | Experimental peer relay-tree UI/planning example with optional color-look and DeepAR camera effects via `examples/browser-effects.js`; not a production relay scheduler. |
| `examples/direct-peer.html` | `log`, `setStatus`, `waitForOpen`, `opened`, `closed`, `cleanup`, `makeRTCConfiguration`, `installDirectPeer`, `refreshStats`. | Direct peer demo page with optional color-look and DeepAR camera effects via `examples/browser-effects.js`; direct WebRTC session lifecycle and diagnostics. |
| `examples/streamer.html` | `isDeepAREffect`, `getFilterLabel`, `setStatus`, `setServerCheck`, `explainStreamerError`, `createCameraSourceVideo`, `changeLiveFilter`, `appendChat`. | Streamer demo; camera/microphone capture, optional color-look and DeepAR filter pipeline via `examples/browser-effects.js`, publish controls, UI state and chat. |
| `examples/viewer.html` | `setStatus`, `setServerCheck`, `explainViewerError`, `appendChat`, `addParticipantTile`, `removeParticipantTile`, `subscribeToMember`, `focusTile`, `unfocusTile`. | Viewer demo; subscription tiles, status, participant UI and chat. |
| `sample-apps/web/index.html` | `$`, `log`. | Minimal independent sample page. |
| `test/browser_e2e.mjs` | Browser/CDP orchestration, synthetic publisher/viewer media, UDP impairment and native-peer diagnostics, server restart, token refresh, host/loopback counters, JSON telemetry and evidence output. | Browser E2E orchestration for same-host Chromium recovery and equivalence/control scenarios; it does not certify remote-network or mobile media. |
| `test/get_default_offer_sdp.mjs`, `test/get_offer_sdp.mjs` | `run` in each file. | Offer/SDP diagnostic helpers. |
| `test/playout-test.mjs` | `countPlayoutStalls`. | Browser playout-stall sampling. |
| `test/test_codec_capabilities.html` | `run`. | Browser codec capability inspection. |
| `test/web-sdk-test.mjs` | `FakeTrack`, `FakeStream`, `FakePeerConnection`, `fakeFetch`. | Browser SDK fake environment test. |
| `test/chrome-path.mjs` | `findChrome`. | Shared Chromium lookup for every browser script: `HAMI_E2E_CHROME`, then the newest Playwright-cached build. |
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
| `scripts/leak-scan.py` | `main` | Scan every file that Git sees for local paths, credentials, private keys and private file names. |
| `scripts/linux-cpu-experiment.py` | `ExperimentError`, `Host`, `schedule`, `server_usage`, `invalid_reasons`, `summarize`, `livekit_config`, `start_server`, `one_run`, `tree_state`, `build`, `check_hosts`, `parse_args`, `main` | Exploratory T05 Linux CPU test of Hami and LiveKit from a separate load-generator machine; never run on Linux yet. |
| `scripts/load-test.py` | `sha256_file`, `utc_now`, `parse_args`, `validate`, `write_manifest`, `main` | Load-test manifest, input validation, run metadata and execution entry point. |
| `scripts/source-manifest.py` | `is_generated_artifact`, `tracked_source_paths`, `build_manifest`, `main` | Deterministic tracked-source manifest and check/write mode. |
| `scripts/test_atlas_coverage.py` | `create_repository`, `AtlasCoverageTest`, `run_checker`, `test_warns_for_stale_pin_without_failing_coverage`, `test_fails_when_a_local_atlas_link_is_missing`, `test_fails_when_a_linked_chapter_is_missing`, `test_fails_when_a_go_test_declaration_is_missing_from_atlas` | Four focused regression cases for stale pins, missing links/chapters and unlisted Go test declarations. |
| `scripts/test_delivery_economics.py` | `DeliveryEconomicsRunnerTests` | Delivery-economics runner tests. |
| `scripts/test_leak_scan.py` | `LeakScan` | Leak-scan tests. |
| `scripts/test_linux_cpu_experiment.py` | `LinuxCPUExperimentTests` | Linux CPU experiment tests: run order, `/proc` arithmetic, validity gates, remote start and secret handling. |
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
| `scripts/public-host.mjs` | Cross-platform (macOS, Linux, Windows) one-command host launcher for Hami Live or standalone HTML examples with LAN, HTTPS tunnel, public ICE, or TURN configuration (`scripts/public-host.test.mjs`). |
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



### Hami Live — 26 December 2026

The app was rebuilt; the routes and the JSON store described here before no longer
exist. The interface is in `demo-server/app.mjs`, the rules in the README. The old page
`app/src/main/assets/index.html` and its seed `demo-server/demo-database.json` are
unused leftovers: an older demo process on the owner's computer still reads them.

The application administrator page includes Release verification. Its admin-authorized
`GET /api/admin/verification` endpoint performs a database read and the existing authenticated
SFU control/token check, with timestamps. Other gates have no automatic proof and remain
NOT VERIFIED. This is an application diagnostic, not an SFU release certification.

The dedicated `.github/workflows/hami-live-preview-apk.yml` workflow builds the
Android example with an operator-selected HTTPS `HAMI_LIVE_API_ORIGIN` embedded
in `BuildConfig`. It runs on relevant pushes to `main` and supports manual
`workflow_dispatch`; a separate generic APK build remains part of ordinary CI.
