# Fail-before / pass-after register (15.1)

Job 15.1: every item in sections 2, 3 and 4 has both records — a test
that fails on the broken build and passes on the fixed build.

Status: **PARTIAL — register created 25 Nov 2026; merge 25 Nov 2026
added the 2.1, 2.9, 3.5, 4.1-control and 5.6 records below.**
The fix work in sections 2, 3 and 4 belongs to clusters A and B;
this register is the place their records land. What is recorded
here is what exists in the tree or in the working notes today — not
what is hoped for.

## Records present (verified against the tree / working notes)

| Job | Fail-before | Pass-after | Note |
|---|---|---|---|
| 4.1 cache delta packets | FIX 31 fault-injection diagnosis (`cap20x5000-f31-diagnosis-001.md`, `cap20x5000-f31-diagnosis-002.md`) shows delta packets uncached before the fix | `TestRememberPacketCachesDeltaLayer` (`layers_test.go:140`); code `rememberPacket` (`main.go:8939-8976`) caches every layer incl. delta | Router-level control (cluster B, `docs/archive/joblist/cluster-b/fault-injection-4-1-001.md`): `TestFaultInjectionLostPFramePacketRetransmitted` (`faultinject_test.go:572`) — a dropped P-frame packet is retransmitted and the frame completes. End-to-end fault-injection run in hami-media still owed (Stage 3's 300/300 is a different server and does not count) |
| 4.2 abandon frame at deadline | FIX 31 late-retransmit repro (`cap20x5000-f31-repro-result-001.md`): missing frame blocks later frames | Assembler late-retransmit tests x3 (`main_test.go:2368,2448,2533`); result note `cap20x5000-fix31-result-001.md` | End-to-end proof in a hami-media run still owed; re-verify the FIX 31 note against the current tree |
| 2.1 SRTP replay protection | Historical fail-before used `TestSRTPReplayProtectionDropsDuplicate` on the replay-disabled build: "replay packet delivered (16 bytes); replay protection is off" (`log sha256 eb85e7f06364`, retained outside repo). | Current-tree `TestSRTPReplayProtectionAllowsLateMissingPacketAndRejectsDuplicate` (`cluster_a_section2_test.go:110`) passes: accepts an unseen late packet in the replay window and rejects its duplicate. Current verification log: `hami-current-precondition-actual-2026-12-05.log`, SHA-256 `a83c238b376755badd137a48dbcbf048fff84b5964c6fcbbba739a660c48f7e5` (outside repo). | Historical fail-before and current pass-after are recorded; test name and implementation differ from the historical record. |
| 2.9 H.264 frames by picture | `TestReadH264FramesGroupsMultiSlicePictures` (`cluster_a_section2_test.go:724`) FAILS on the slice-counting build (`log sha256 46de68e8d2a8`, retained outside repo). | Current-tree test passes. `readH264NALs` groups slices into one Sample per picture via `h264FirstMBInSlice`. Current verification log: `hami-current-precondition-actual-2026-12-05.log`, SHA-256 `a83c238b376755badd137a48dbcbf048fff84b5964c6fcbbba739a660c48f7e5` (outside repo). | Historical fail-before and current pass-after are recorded. |

## Records still incomplete (as of 5 Dec 2026)

- A focused current-tree pass-after run covered jobs 2.2–2.10:
  `hami-job2-2-10-pass-after-2026-12-05.log`, SHA-256
  `348dc4c14a130c52c2dee2eeb2cb35530acf375bc00f9fa6cf65cdf77573d305`
  (outside repo). Tests for 2.2–2.7, 2.9 and 2.10 passed. The 2.8
  Linux-only test was skipped on macOS. No fail-before runs were performed
  for these jobs, so none of these records is complete; 2.8 also needs a
  Linux pass-after run.
- 3.1 RTP timestamp step; 3.2 frame-rate flag; 3.3 before/after timing
  run; 3.4 wraparound tests; 3.6 jitter against a known clock.
  (3.5 recorded above.)
- 4.3 deadlines in milliseconds; 4.4 drop-and-recover end to end;
  4.5 NACK feedback age per profile; 4.6 deterministic fault-injection
  suite; 4.7 slow-viewer policy.

Rule for every future fix: the failing test lands FIRST (the fix is
not started until the test fails on the current tree), and the record
is appended here with the test name, the two run logs and the code
sha of each side. A fix without both records is not done, even if
the code looks right.

## Test results recorded 2026-12-06

| Job | Test names and result | Log file and SHA-256 |
|---|---|---|
| 2.1 | PASS: `TestSRTPReplayProtectionAllowsLateMissingPacketAndRejectsDuplicate` on the default build and with the removed `hami_disable_srtp_replay` tag. The historical selector `TestSRTPReplayProtectionDropsDuplicate` matched no tests; that run is not fail-before evidence. | `job-2.1-current-test.log` `299f82286711a119990d0256d4bceed5f145582664e60fdfc90846096fc5f762`; `job-2.1-tag-current-test.log` `84bbde30d284aca252d59e3335bdc3ea3410b47ffd837a2b213f11ffaf4e537d`; `job-2.1-fail-before.log` `63f9cb47c7880caf5356d4c096439676bc8c6069a8924879e31d3098dbe3050e` |
| 2.2 | PASS: `TestUpstreamQueueClosesOnUnregister`, `TestUpstreamQueueSendAfterCloseDoesNotPanic` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.3 | PASS: `TestPCLifetimesDeletedOnRouterClose`, `TestPCLifetimesBoundedThroughChurn` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.4 | PASS: `TestRouterTrackKeysForPublisher`, `TestCleanupUsesStoredTrackKeysForNonPatternPublisher` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.5 | PASS: `TestFailedPublisherRegistrationRetrySucceeds` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.6 | PASS: `TestSimulcastTrackKeysDistinctByLayer`, `TestResolveTrackKey` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.7 | PASS: `TestNoHardcodedTrackIDInFeedbackDebug` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.8 | SKIP: `TestAudioSwapCheckRunsOnLinux` is Linux-only and was skipped on Darwin; not verified or marked fixed. | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |
| 2.9 | PASS: `TestReadH264FramesGroupsMultiSlicePictures` | `jobs-2.1-2.9-pass.log` `c9ae841adc6a693c6f9316855b1f8a50522754d142cf2ff2903b2afc797d336c` |
| 2.10 | PASS: `TestEgressShardStopsWhenStopped`, `TestEgressShardFanoutCopiesPacketBeforeReleasingJob`, `TestRegisterTrackErrorStartsNoShardGoroutines`, `TestShardEnqueueFullQueueCountsDropAndRequestsKeyframe`, `TestShardEnqueueDropsDeltaFirst`, `TestEgressShardDistributionIsStableAndBounded` | `jobs-2.2-2.10.log` `6cd173d3a7a2f7936d9ac8ce61135da5e4cb02ed6a2d92c9663d8966236ce5af` |

`go vet ./...` and `go test ./... -count=1` passed; `go-test-all.log` SHA-256 `34ef8c91c145bcf05cb922e8b2405c947cd7d1e3ae3fa61b324cd952569c260c`.

logs kept outside the repo in ~/hami-evidence/audit-20261206/
