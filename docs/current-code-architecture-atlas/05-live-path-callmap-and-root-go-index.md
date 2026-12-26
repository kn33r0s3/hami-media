## 21. Current live data-path call map (named source functions)

The functions below are current implementation symbols, not a proposed call order. Calls happen concurrently and recur for every packet or event.

```mermaid
flowchart TD
  PREG[registerPublisher / registerTrack] --> PREAD[TrackRemote RTP reader]
  PREAD --> FT[forwardTrack]
  FT --> REM[rememberPacket]
  FT --> SNAP[sourceSnapshot / track membership snapshot]
  SNAP --> ENQ[enqueueRTPFromSourceWithCopy]
  ENQ --> QWORK[nackWorker + RTP queue worker]
  REM --> START[startFromHistory, new serve viewers only]
  START --> W
  QWORK --> FQ[forwardQueuedRTP]
  FQ --> W[subscription.writeRTP]
  W --> PION[TrackLocalStaticRTP / TrackLocalWriter]
  RTCP[viewer RTCP reader] --> FB[forwardFeedback / translateFeedback]
  FB --> NACK[enqueueNACK / nackWorker]
  NACK --> PROC[processQueuedNACK]
  PROC --> HN[handleNACK]
  HN --> CACHE[cachedPackets / packet cache]
  CACHE --> ENQ
  FB --> REMB[observeREMB / adaptation]
  REMB --> LAYER[select layer / apply at keyframe]
  LAYER --> ENQ
```

**Interpretation:** registration mutates state and subscription snapshots; ingress packet reads feed the recurring forward path; cache inserts and fan-out occur on ingress; each viewer worker independently consumes its queue; feedback can independently enqueue recovery/retransmission/keyframe/layer operations. A reader, NACK worker, viewer writer and room-close goroutine can overlap, so lifecycle state and lock ownership are first-class parts of the architecture.

### Which media features `serve` reaches

Checked in the source on 25 December 2026. "Other modes" means `m7h-sfu`, proof modes
or tests only; do not describe such code as a feature of the server.

| Feature | Reached by `serve` | Where |
|---|---|---|
| Forwarding, one shared payload, one bounded queue per viewer | Yes | `forwardTrack`, `enqueueRTPFromSourceWithCopy`, `nackWorker` |
| Retransmission from the shared history | Yes | `processQueuedNACK`, `handleNACK` |
| Viewer start from history, merged keyframe requests | Yes; `joinFromHistory` is set in `setServeAPIs` | `startFromHistory`, `requestWantedKeyframe` |
| Telling a publisher which video nobody needs | Only for a publisher that asks (`demand=1`) | `neededVideo`, `demandGate`, `demandFeed` |
| Fewer frames for a slow viewer, then disconnect | Yes | `enqueueRTPFromSourceWithCopy`, `recordQueueFullDrop` |
| Layer choice from REMB and loss | Only for a publisher with `simulcast: true` | `observeREMB`, `layerRates`, `observeReceiverReport`, `leavesLayer`, `leaveSilentLayer`, `adaptation.go` |
| Rate change for a viewer with one rendition | No | REMB and receiver reports are read and not used |
| Round-trip time from sender reports | No | `recordSenderReport` is called by tests only |
| Send-side bandwidth estimation | No | Not implemented |
| Egress shards | Only with `HAMI_SFU_EGRESS_SHARDS`; 0 is the default | `sfuEgressShard` |
| Cells, send limiter | No | Cells are `m7h-sfu` flags; the limiter is not in the repository |
| Cascade between servers | No | In-process prototype |
| `/metrics` forwarding counters, `/health` | Yes | `browserMetricsHandler` |
| Keyframe recovery time metrics | No | `m7h-sfu` only |

## 22. Current file/function index

The appendices inventory the executable declarations and tests by source file. Private functions are included because these internal functions define current behavior just as much as exported APIs. Receiver method names may repeat across different receiver types; the source file/type context disambiguates them.

### Appendix A — Go production declaration inventory

This is a symbol index of the non-`_test.go` Go source files at the pinned commit. It is intentionally dense: the prose architecture above explains the graph; this index prevents private implementation files/functions from disappearing from the repository-wide map. Build-tag variants are listed separately. `main.go` is split into functional groups for readability, but all extracted function names are retained.

#### A1. Root package: control, auth, rooms, transport

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `auth.go` | `sfuTokenClaims`, `browserSFUTokenClaims`, `sfuAuthVerifier` | `mintBrowserSFUToken`, `mintBrowserSFUTokenWithRoles`, `mintBrowserSFUTokenForRoom`, `mintBrowserSFUTokenWithRolesForRoom`, `verifyBrowserSFUToken`, `verifyBrowserSFUTokenForRoom`, `validSFURole`, `newSFUAuthVerifier`, `readSFUKeyFile`, `loadSFUAuthKey`, `sfuAuthRoom`, `loadSFUAuthVerifier`, `sfuChildEnv`, `signSFUPayload`, `mint`, `mintSFUToken`, `verify`, `verifyForRoom`, `runMintBrowserToken`, `runMintToken`, `authorizeToken` |
| `admin.go` | `adminServer` | `newAdminServer`, `adminAuth`, `requireAdmin`, `roomManagementOnly`, `decodeAdminJSON`, `writeAdminJSON`, `handleCreateRoom`, `handleListRooms`, `handleDeleteRoom` | Production admin surface is room create/list/delete only; moderation and webhook simulations are test-only. |
| `limits.go` | `rateLimiter`, `joinRateLimits` | `validateSDPSize`, `validateCandidateCount`, `validateTracksPerParticipant`, `validateRoomsPerNode`, `newRateLimiter`, `allow`, `newJoinRateLimits`, `allowJoin`, `allowSignal` |
| `peer_signal.go` | `servePeerSignalRequest`, `servePeerSignalEvent` | `serveHandlePeerSignal`, `serveHandlePeerList`, `sseEventVisibleToSubject` |
| `room_runtime.go` | `sfuProcessAdmission`, `endpointOperationLock`, `sfuForwardingMetrics`, `sfuRoomStats`, `sfuServerStats` | `lockEndpoint`, `reservePublisher`, `releasePublisher`, `reserveSubscriber`, `releaseSubscriber`, `counts`, `rootServer`, `createRoomRuntime`, `initializeRooms`, `acquireRoom`, `acquireRoomForToken`, `acquireRoomForBrowserToken`, `verifyBrowserToken`, `closeRoom`, `cleanupRoomState`, `closeRooms`, `metricsHandler`, `add`, `finish`, `forwardingStats`, `statsSnapshot`, `roomAdminHandler`, `writeRoomScopeError` |
| `rooms.go` | `room`, `roomManager` | `newRoomManager`, `newRoomManagerWithRuntime`, `createRoom`, `getRoom`, `listRooms`, `deleteRoom`, `closeAll`, `acquireRuntime`, `acquireExistingRuntime`, `runtimeRelease`, `beginClose`, `shutdown` | Lazy room runtime creation and lifecycle; participant/track/metadata state and fake resume/message models are test-only in `room_state_helpers_test.go`. |
| `room_state_helpers_test.go` | Test-only participant, track, metadata, resume and message-bus models | `authorizeLayerSwitch`, `join`, `leave`, `setParticipantMuted`, `setParticipantPermissions`, `publishTrack`, `subscribe`, `subscriberCount`, `participantCount`, `setMetadata`, `subscribersOf`, `newResumeStore`, `drop`, `resume`, `newMessageBus`, `register`, `send`, `inbox` |
| `serve.go` | `sseEvent`, `sseBroker`, `serveState`, `serveMemberKey`, `servePeerPresence`, `servePeerSummary`, `serveMember`, `serveMediaTrack`, `demandFeed`, `serveDemandEvent`, `servePausedLayer`, `serveChatMessage`, `serveICEConfig`, `managedSubscriberControlRequest`, `serveViewerLeaveRequest` | `newSSEBroker`, `subscribe`, `unsubscribe`, `close`, `publish`, `publishTo`, `publisherMediaTracks`, `newServeState`, `remoteClientIP`, `broker`, `subscribeRoom`, `openRoom`, `closeRoom`, `addDemandFeed`, `noteDemand`, `next`, `addPeerPresence`, `removePeerPresence`, `hasPeerPresence`, `listPeerPresence`, `deliverPeerSignal`, `addMember`, `removeMember`, `listMembers`, `addChat`, `recentChat`, `validateServeICEConfig`, `loadServeICEConfig`, `serveBoolEnv`, `privateICEInterfaceFilter`, `isIPv4SubnetEdge`, `serveICEPeerNetworkType`, `serveICEPeerSettings`, `runServeMode`, `newBrowserServeMux`, `isLoopbackListenAddress`, `handleManagedSubscriberControl`, `isLoopbackListener`, `browserTokenMintHandler`, `browserTokenMintHandlerForServer`, `isLoopbackRemoteAddr`, `isLoopbackSameOriginRequest`, `browserStatsHandler`, `browserMetricsHandler`, `corsMiddleware`, `acquireRateLimitedBrowserRoom`, `serveHandlePublisher`, `serveHandlePublisherLeave`, `serveHandleViewer`, `serveHandleViewerLeave`, `watchServePeerLifecycle`, `cleanupServePublisherPeer`, `cleanupServeViewerPeer`, `serveSSE`, `serveHandleChat` |
| `sfu_mux.go` | `m7hSFURouteOverrides` | `newM7HSFUMux` |
| `signaling.go` | `signalingMessage` | `parseSignalingMessage`, `signalingError` |
| `security.go` | — | `readOwnerOnlySecretFile`, `requireSecret`, `signalingTLSConfig`, `startSignalingTLSListener`, `serveSignalingOverTLS`, `srtpProtectUnprotectRoundTrip` |

#### A2. Root package: media routing, adaptation, timing, audio

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `adaptation.go` | `simulcastLayerState`, `simulcastTracker`, `bandwidthEstimator`, `adaptiveRenditionController`, `demandGate`, `keyframeRequestTracker` | `keyframeDue`, `h264NALType`, `ensureParameterSets`, `frameHasParameterSets`, `newSimulcastTracker`, `registerLayer`, `recordPacket`, `layerCount`, `state`, `newBandwidthEstimator`, `update`, `estimate`, `newAdaptiveRenditionController`, `observeREMB`, `selectAvailableLayerForBandwidth`, `targetReady`, `applyAtKeyframe`, `noteBandwidth`, `noteLoss`, `overloadLocked`, `overloadedLocked`, `restartLoss`, `restartHold`, `escapeLayer`, `forceTarget`, `current`, `estimateKbps`, `clearDesiredLocked`, `isForced`, `wants`, `newDemandGate`, `noteNeed`, `pausedKeys`, `request`, `keyframe`, `stats` |
| `codecs.go` | — | `codecForRoom`, `isSupportedCodec` |
| `profiles.go` | `simulcastProfile`, `profileConfig`, `layerSwitch`, `bitrateController` | `defaultProfileConfig`, `loadProfileConfig`, `validate`, `byName`, `profile`, `sortedByBitrate`, `negotiateProfileLevelID`, `parseProfileLevelID`, `selectLayerForBandwidth`, `requestLayerSwitch`, `applyAtKeyframe`, `switchGapOK`, `newBitrateController`, `allow`, `sent`, `onCongestion`, `onCleanInterval`, `targetKbps` |
| `stallgate.go` | — | `evaluateStallGate`, `stallGateP99Median`, `sfuProofP99Median` |
| `timing.go` | `rtpTimestampClock`, `rtpJitterEstimator` | `newRTPTimestampClock`, `advance`, `rtpTicksForDuration`, `videoIntervalForFrameRate`, `readH264FramesWithFrameRate`, `readH264FramesWithDuration`, `proofVideoInterval`, `resolveVideoFrameRate`, `newRTPJitterEstimator`, `observe`, `jitterTicks`, `jitterDuration`, `packetsSeen` |

#### A3. Root package: network and platform support

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `ice.go` | `iceRestartState`, `iceRestartTracker`, `lateCandidateBuffer` | `stunICEConfiguration`, `classifyICECandidateType`, `isServerReflexive`, `stunBindingRequest`, `startSFUTURNTCPServer`, `startSFUTURNTLSServer`, `startSFUTURNServerOnListener`, `mintTURNTimeLimitedUsername`, `turnCredentialExpired`, `newICERestartTracker`, `networkChanged`, `recovered`, `recoveryDuration`, `newLateCandidateBuffer`, `add`, `applyAll`, `pending`, `appliedCount` |
| `turn.go` | `sfuTURNConfig`, `sfuTURNServer` | `loadSFUTURNRESTSecret`, `generateSFUTURNRESTCredentials`, `loadSFUTURNPassword`, `sfuTURNConfigFromEnv`, `sfuTURNICEConfiguration`, `startSFUTURNServer`, `startSFUTURNRESTServer`, `sfuTURNAllocationEventHandler`, `startSFUTURNServerWithAuth`, `startSFUTURNServerWithListeners`, `sfuTURNPeerFilter`, `sfuOnlyRelayGenerator`, `sfuTURNQuota`, `sfuTURNRESTAuthHandler`, `URL`, `Addr`, `Close`, `runTURNServer`, `sfuRelayPairTypes` |
| `platform_darwin.go` (root) | — | `readDeviceProfilePlatform`, `parseSysctlUint64`, `readSFUHostSnapshot`, `readSFUHostSnapshotLive`, `readAudioSwapMiB`, `readProcessRSSBytes`, `readMeminfoKiB` |
| `platform_linux.go` (root) | — | `readAudioSwapMiB`, `readDeviceProfilePlatform`, `linuxCPUModel`, `readProcSysUint64`, `readSFUHostSnapshot`, `readSFUHostSnapshotLive`, `readMeminfoKiB`, `readVMStatCounter`, `readProcessRSSBytes` |
| `platform_unix.go` | — | `readSocketReceiveBuffer`, `m7hProcessCPUSeconds` |
| `platform_windows.go` | — | `readDeviceProfilePlatform`, `readSFUHostSnapshot`, `readSFUHostSnapshotLive`, `readAudioSwapMiB`, `readSocketReceiveBuffer`, `m7hProcessCPUSeconds`, `readProcessRSSBytes`, `readMeminfoKiB` |
| `srtp_replay.go` | — | `srtpRemoteReplayOptions` |
| `srtp_replay_default.go` | — | `srtpReplayProtectionDisabled` (ordinary build default) |
| `srtp_replay_disable.go` | — | `srtpReplayProtectionDisabled` (explicit test-only build-tag variant) |

#### A4. Root package: capacity, runtime support and prototypes

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `capacity.go` | `capacityAnchorResult`, `capacityAnchor`, `deviceNIC`, `deviceProfile`, `capacityLimits` | `capacityAnchorMaxPublishers`, `capacityAnchorMaxViewers`, `detectDeviceProfile`, `deriveCapacityLimits`, `deriveCapacityNotes`, `resolveCapacityLimits`, `resolveCapacityLimitsWithDetectionFailure`, `capacityLimitString`, `writeCapacityReport`, `runCapacityCommand` |
| `faultinject.go` | `faultInjector`, `faultInjectorStats` | `newFaultInjector`, `DropSequence`, `DropOrdinal`, `DropFrame`, `DropRetransmits`, `SetWriteDelay`, `delayWrite`, `shouldDrop`, `droppedSequencesSnapshot`, `Stats` |
| `impairment.go` | `impairmentSettings`, `impairmentResult`, `impairmentPipe`, `impairmentDelivery` | `newImpairmentPipe`, `send`, `flush`, `runImpairmentMatrix`, `runImpairmentCell`, `describeImpairmentCell` |
| `latency.go` | `captureClockState`, `FrameClock`, `AudioFrameClock`, `Sample`, `LatencyRecorder`, `Summary` | `newCaptureClockState`, `NewFrameClock`, `NewAudioFrameClock`, `SetExpectedConsumers`, `Capture`, `CaptureNow`, `Lookup`, `Forget`, `consume`, `Pending`, `PendingDeliveries`, `NewLatencyRecorder`, `Mode`, `Record`, `RecordAudio`, `record`, `RecordNow`, `RecordAudioNow`, `Percentile`, `Summary`, `SamplesJSONL`, `String` |
| `resources.go` | `runtimeResourcesSample` | `sampleRuntimeResources`, `logRuntimeResourcesSample` |

#### A5. Command and deployment entry points

| File | Functions | Role |
|---|---|---|
| `cmd/hami-core/main.go` | `main` | Thin Hami Core command entry point. |
| `cmd/hami-packager/main.go` | `main`, `maxSegmentDuration` | Offline packager CLI. |
| `deploy/launch/main.go` | `main` | Deployment launch helper. |

#### A6. Root `main.go` — central CLI, proof engine and SFU implementation


#### A7. Root package: test-only helpers and prototype fixtures

These declarations are compiled only by `go test`. They are listed separately so the production declaration inventory above remains an accurate map of code included in ordinary builds.

| Test-only file | Lines | Declared types / key state | Functions and methods | Boundary |
|---|---:|---|---|---|
| `audio_ext_prototype_test.go` | 273 | `clusterDOpusListener`, `clusterDOpusForwarder`, `clusterDActiveSpeaker`, `clusterDActiveSpeakerEvent`, `clusterDDTXGate` | `newClusterDOpusForwarder`, `addListener`, `forward`, `count`, `payloadsEqual`, `newClusterDActiveSpeaker`, `reportLevel`, `events`, `currentSpeaker`, `newClusterDDTXGate`, `isDTXFrame`, `send`, `avSyncOffset`, `avSyncWithinTolerance`, `checkAVSync` | Synthetic/test helpers; not wired as a room audio feature |
| `client_errors_test.go` | 75 | `clusterDClientErrorReport`, `clientErrorCodePattern` | `validateClientErrorReport`, `scrubClientDetail` | Validation fixture only; no production client-error endpoint |
| `latency_measure_test.go` | 94 | `clusterDLatencySample`, `clusterDLatencyReport`, `clusterDGlassToGlass` | `summarizeLatency`, `measureFrame`, `hlsStartTime`, `hlsSegmentLatency`, `formatLatencyReport` | Test/report fixture; not a live runtime latency API |
| `cdn_sim_test.go` | 117 | `clusterDEdgeSimulator`, `clusterDCDNMeasurement` | `newClusterDEdgeSimulator`, `putOrigin`, `fetch`, `hitRatio`, `measureCDN` | Synthetic CDN simulator; not deployed edge infrastructure |
| `clusterd_test_helpers_test.go` | 31 | — | `runFFmpegTestClip`, `probeMP4Plays` | FFmpeg/ffprobe fixture helpers |
| `multinode_prototype_test.go` | 389 | `clusterDNodeState`, `clusterDNode`, `clusterDNodeRegistry`, `clusterDRoomRecovery`, `clusterDWorker`, `clusterDRelayPacket`, `clusterDCascade` | `newClusterDNodeRegistry`, `register`, `heartbeat`, `health`, `drain`, `addRoom`, `roomsOf`, `placeRoom`, `reconcileNodeState`, `recoverDeadNode`, `newClusterDWorker`, `ownRoom`, `relay`, `drainRoom`, `newClusterDCascade`, `addWorker`, `publish` | In-memory/in-process prototype; no cross-host media plane |
| `recording_prototype_test.go` | 227 | `clusterDConsent`, `clusterDConsentStore`, `clusterDRecording`, `clusterDRecorder` | `newClusterDConsentStore`, `record`, `has`, `newClusterDRecorder`, `validateRecordingID`, `startRecording`, `addSegment`, `finishMP4`, `deleteRecording`, `expired` | Recording prototype; not connected to live room RTP |
| `session_resume_helpers_test.go` | 63 | `clusterDReconnectClient` | `reconnect` | Fake bounded reconnect loop; not browser SDK or live PeerConnection recovery |
| `whip_prototype_test.go` | 112 | `whipIngestHandler` | `offerCount`, `newWHIPIngestHandler`, `ServeHTTP`, `handleOffer` | Standalone WHIP handler; not room-integrated ingest |

| `admin_test_helpers_test.go` | 245 | `adminTestServer`, `webhookEvent`, `webhookDispatcher`, `webhookDelivery` | `ServeHTTP`, `roomAndParticipant`, `handleKick`, `handleMute`, `handlePermissions`, `newWebhookDispatcher`, `signWebhook`, `verifyWebhookSignature`, `dispatch`, `record`, `deliveriesCopy` | Test-only moderation/webhook harness; never mounted by the live server |
| `room_state_helpers_test.go` | 349 | `resumeState`, `resumeStore`, `roomMessage`, `messageBus`, `roomParticipant`, `roomTrack`, `roomModelState`, `metadataUpdate` | `newResumeStore`, `drop`, `resume`, `newMessageBus`, `register`, `send`, `inbox`, `authorizeLayerSwitch`, `roomModelStateFor`, `join`, `leave`, `setParticipantMuted`, `setParticipantPermissions`, `publishTrack`, `subscribe`, `subscriberCount`, `participantCount`, `setMetadata`, `subscribersOf` | Test-only domain model; not live room participant state, reconnect, or Pion DataChannel |
| `observability_prototype_test.go` | 358 | `clusterDMetricKey`, `clusterDMetrics`, `clusterDLogEntry`, `clusterDLogger`, `clusterDAlertRule`, `clusterDAlert`, `clusterDDependency`, `clusterDReadiness`, `clusterDShutdown`, `clusterDServerConfig` | `newClusterDMetrics`, `inc`, `get`, `prometheusText`, `newClusterDLogger`, `log`, `info`, `warn`, `error`, `leakScanLogText`, `evaluateAlert`, `clusterDAlertRules`, `newClusterDReadiness`, `register`, `failing`, `ready`, `clusterDHealthStatus`, `clusterDHealthFailing`, `clusterDResetReadiness`, `newClusterDShutdown`, `begin`, `drainRoom`, `finish`, `leakedGoroutines`, `drainedRooms`, `validateClusterDServerConfig` | Test-only observability model; not wired to live serve path |
