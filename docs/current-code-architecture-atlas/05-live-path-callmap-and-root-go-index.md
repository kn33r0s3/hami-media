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

## 22. Current file/function index

The appendices inventory the executable declarations and tests by source file. Private functions are included because these internal functions define current behavior just as much as exported APIs. Receiver method names may repeat across different receiver types; the source file/type context disambiguates them.

### Appendix A — Go production declaration inventory

This is a symbol index of the non-`_test.go` Go source files at the pinned commit. It is intentionally dense: the prose architecture above explains the graph; this index prevents private implementation files/functions from disappearing from the repository-wide map. Build-tag variants are listed separately. `main.go` is split into functional groups for readability, but all extracted function names are retained.

#### A1. Root package: control, auth, rooms, transport

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `auth.go` | `sfuTokenClaims`, `browserSFUTokenClaims`, `sfuAuthVerifier` | `mintBrowserSFUToken`, `mintBrowserSFUTokenWithRoles`, `mintBrowserSFUTokenForRoom`, `mintBrowserSFUTokenWithRolesForRoom`, `verifyBrowserSFUToken`, `verifyBrowserSFUTokenForRoom`, `validSFURole`, `newSFUAuthVerifier`, `readSFUKeyFile`, `loadSFUAuthKey`, `sfuAuthRoom`, `loadSFUAuthVerifier`, `sfuChildEnv`, `signSFUPayload`, `mint`, `mintSFUToken`, `verify`, `verifyForRoom`, `runMintBrowserToken`, `runMintToken`, `authorizeToken` |
| `admin.go` | `adminServer`, `webhookEvent`, `webhookDispatcher`, `webhookDelivery` | `newAdminServer`, `adminAuth`, `requireAdmin`, `ServeHTTP`, `roomManagementOnly`, `decodeAdminJSON`, `writeAdminJSON`, `handleCreateRoom`, `handleListRooms`, `handleDeleteRoom`, `roomAndParticipant`, `handleKick`, `handleMute`, `handlePermissions`, `newWebhookDispatcher`, `signWebhook`, `verifyWebhookSignature`, `dispatch`, `record`, `deliveriesCopy` |
| `client_errors.go` | `clusterDClientErrorReport` | `validateClientErrorReport`, `scrubClientDetail` |
| `limits.go` | `rateLimiter`, `joinRateLimits` | `validateSDPSize`, `validateCandidateCount`, `validateTracksPerParticipant`, `validateRoomsPerNode`, `newRateLimiter`, `allow`, `newJoinRateLimits`, `allowJoin`, `allowSignal` |
| `peer_signal.go` | `servePeerSignalRequest`, `servePeerSignalEvent` | `serveHandlePeerSignal`, `serveHandlePeerList`, `sseEventVisibleToSubject` |
| `room_runtime.go` | `sfuProcessAdmission`, `endpointOperationLock`, `sfuForwardingMetrics`, `sfuRoomStats`, `sfuServerStats` | `lockEndpoint`, `reservePublisher`, `releasePublisher`, `reserveSubscriber`, `releaseSubscriber`, `counts`, `rootServer`, `createRoomRuntime`, `initializeRooms`, `acquireRoom`, `acquireRoomForToken`, `acquireRoomForBrowserToken`, `closeRoom`, `cleanupRoomState`, `closeRooms`, `metricsHandler`, `add`, `finish`, `forwardingStats`, `statsSnapshot`, `roomAdminHandler`, `writeRoomScopeError` |
| `rooms.go` | `roomParticipant`, `roomTrack`, `room`, `roomManager`, `metadataUpdate`, `resumeState`, `resumeStore`, `roomMessage`, `messageBus` | `authorizeLayerSwitch`, `newRoomManager`, `newRoomManagerWithRuntime`, `createRoom`, `getRoom`, `listRooms`, `deleteRoom`, `closeAll`, `acquireRuntime`, `beginClose`, `shutdown`, `join`, `leave`, `setParticipantMuted`, `setParticipantPermissions`, `publishTrack`, `subscribe`, `subscriberCount`, `participantCount`, `setMetadata`, `subscribersOf`, `newResumeStore`, `drop`, `resume`, `newMessageBus`, `register`, `send`, `inbox` |
| `serve.go` | `sseEvent`, `sseBroker`, `serveState`, `serveMemberKey`, `servePeerPresence`, `servePeerSummary`, `serveMember`, `serveMediaTrack`, `serveChatMessage`, `serveICEConfig`, `managedSubscriberControlRequest`, `serveViewerLeaveRequest` | `newSSEBroker`, `subscribe`, `unsubscribe`, `close`, `publish`, `publishTo`, `publisherMediaTracks`, `newServeState`, `broker`, `subscribeRoom`, `openRoom`, `closeRoom`, `addPeerPresence`, `removePeerPresence`, `hasPeerPresence`, `listPeerPresence`, `deliverPeerSignal`, `addMember`, `removeMember`, `listMembers`, `addChat`, `recentChat`, `validateServeICEConfig`, `loadServeICEConfig`, `serveICEPeerNetworkType`, `serveICEPeerSettings`, `runServeMode`, `newBrowserServeMux`, `isLoopbackListenAddress`, `handleManagedSubscriberControl`, `isLoopbackListener`, `browserTokenMintHandler`, `browserTokenMintHandlerForServer`, `isLoopbackRemoteAddr`, `isLoopbackSameOriginRequest`, `browserStatsHandler`, `corsMiddleware`, `serveHandlePublisher`, `serveHandlePublisherLeave`, `serveHandleViewer`, `serveHandleViewerLeave`, `watchServePeerLifecycle`, `cleanupServePublisherPeer`, `cleanupServeViewerPeer`, `serveSSE`, `serveHandleChat` |
| `session_resume_helpers_test.go` | `clusterDReconnectClient` | `reconnect` | Test-only bounded loop fixture; not wired to browser SDK or live PeerConnection recovery. |
| `sfu_mux.go` | `m7hSFURouteOverrides` | `newM7HSFUMux` |
| `signaling.go` | `signalingMessage` | `parseSignalingMessage`, `signalingError` |
| `security.go` | — | `readOwnerOnlySecretFile`, `requireSecret`, `signalingTLSConfig`, `startSignalingTLSListener`, `serveSignalingOverTLS`, `srtpProtectUnprotectRoundTrip` |
| `whip_prototype_test.go` | `whipIngestHandler` | `offerCount`, `newWHIPIngestHandler`, `ServeHTTP`, `handleOffer` |

#### A2. Root package: media routing, adaptation, timing, audio

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `adaptation.go` | `simulcastLayerState`, `simulcastTracker`, `bandwidthEstimator`, `adaptiveRenditionController`, `dynacastGate`, `keyframeRequestTracker` | `keyframeDue`, `h264NALType`, `ensureParameterSets`, `frameHasParameterSets`, `newSimulcastTracker`, `registerLayer`, `recordPacket`, `layerCount`, `state`, `newBandwidthEstimator`, `update`, `estimate`, `newAdaptiveRenditionController`, `observeREMB`, `selectAvailableLayerForBandwidth`, `targetReady`, `applyAtKeyframe`, `forceTarget`, `current`, `estimateKbps`, `clearDesiredLocked`, `newDynacastGate`, `subscribe`, `unsubscribe`, `send`, `counts`, `request`, `keyframe`, `stats` |
| `audio_ext.go` | `clusterDOpusListener`, `clusterDOpusForwarder`, `clusterDActiveSpeaker`, `clusterDActiveSpeakerEvent`, `clusterDDTXGate` | `newClusterDOpusForwarder`, `addListener`, `forward`, `count`, `payloadsEqual`, `newClusterDActiveSpeaker`, `reportLevel`, `events`, `currentSpeaker`, `newClusterDDTXGate`, `isDTXFrame`, `send`, `avSyncOffset`, `avSyncWithinTolerance`, `checkAVSync` |
| `codecs.go` | — | `codecForRoom`, `isSupportedCodec` |
| `profiles.go` | `simulcastProfile`, `profileConfig`, `layerSwitch`, `bitrateController` | `defaultProfileConfig`, `loadProfileConfig`, `validate`, `byName`, `profile`, `sortedByBitrate`, `negotiateProfileLevelID`, `parseProfileLevelID`, `selectLayerForBandwidth`, `requestLayerSwitch`, `applyAtKeyframe`, `switchGapOK`, `newBitrateController`, `allow`, `sent`, `onCongestion`, `onCleanInterval`, `targetKbps` |
| `stallgate.go` | — | `evaluateStallGate`, `stallGateP99Median`, `sfuProofP99Median` |
| `timing.go` | `rtpTimestampClock`, `rtpJitterEstimator` | `newRTPTimestampClock`, `advance`, `rtpTicksForDuration`, `videoIntervalForFrameRate`, `readH264FramesWithFrameRate`, `readH264FramesWithDuration`, `proofVideoInterval`, `resolveVideoFrameRate`, `newRTPJitterEstimator`, `observe`, `jitterTicks`, `jitterDuration`, `packetsSeen` |

#### A3. Root package: network and platform support

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `ice.go` | `iceRestartState`, `iceRestartTracker`, `lateCandidateBuffer` | `stunICEConfiguration`, `classifyICECandidateType`, `isServerReflexive`, `stunBindingRequest`, `startSFUTURNTCPServer`, `startSFUTURNTLSServer`, `startSFUTURNServerOnListener`, `mintTURNTimeLimitedUsername`, `turnCredentialExpired`, `newICERestartTracker`, `networkChanged`, `recovered`, `recoveryDuration`, `newLateCandidateBuffer`, `add`, `applyAll`, `pending`, `appliedCount` |
| `turn.go` | `sfuTURNConfig`, `sfuTURNServer` | `loadSFUTURNRESTSecret`, `generateSFUTURNRESTCredentials`, `loadSFUTURNPassword`, `sfuTURNConfigFromEnv`, `sfuTURNICEConfiguration`, `startSFUTURNServer`, `startSFUTURNRESTServer`, `sfuTURNAllocationEventHandler`, `startSFUTURNServerWithAuth`, `URL`, `Addr`, `Close`, `runTURNServer`, `sfuRelayPairTypes` |
| `platform_darwin.go` (root) | — | `readDeviceProfilePlatform`, `parseSysctlUint64`, `readSFUHostSnapshot`, `readSFUHostSnapshotLive`, `readAudioSwapMiB`, `readProcessRSSBytes`, `readMeminfoKiB` |
| `platform_linux.go` (root) | — | `readAudioSwapMiB`, `readDeviceProfilePlatform`, `linuxCPUModel`, `readProcSysUint64`, `readSFUHostSnapshot`, `readSFUHostSnapshotLive`, `readMeminfoKiB`, `readVMStatCounter`, `readProcessRSSBytes` |
| `platform_unix.go` | — | `readSocketReceiveBuffer`, `m7hProcessCPUSeconds` |
| `platform_windows.go` | — | `readDeviceProfilePlatform`, `readSFUHostSnapshot`, `readSFUHostSnapshotLive`, `readAudioSwapMiB`, `readSocketReceiveBuffer`, `m7hProcessCPUSeconds`, `readProcessRSSBytes`, `readMeminfoKiB` |
| `srtp_replay.go` | — | `srtpRemoteReplayOptions` |
| `srtp_replay_default.go` | — | `srtpReplayProtectionDisabled` (ordinary build default) |
| `srtp_replay_disable.go` | — | `srtpReplayProtectionDisabled` (explicit test-only build-tag variant) |

#### A4. Root package: capacity, observability, experiments and prototypes

| File | Declared types / key state | Functions and methods |
|---|---|---|
| `capacity.go` | `capacityAnchorResult`, `capacityAnchor`, `deviceNIC`, `deviceProfile`, `capacityLimits` | `capacityAnchorMaxPublishers`, `capacityAnchorMaxViewers`, `detectDeviceProfile`, `deriveCapacityLimits`, `deriveCapacityNotes`, `resolveCapacityLimits`, `resolveCapacityLimitsWithDetectionFailure`, `capacityLimitString`, `writeCapacityReport`, `runCapacityCommand` |
| `cdn_sim_test.go` | `clusterDEdgeSimulator`, `clusterDCDNMeasurement` | `newClusterDEdgeSimulator`, `putOrigin`, `fetch`, `hitRatio`, `measureCDN` |
| `faultinject.go` | `faultInjector`, `faultInjectorStats` | `newFaultInjector`, `DropSequence`, `DropOrdinal`, `DropFrame`, `DropRetransmits`, `SetWriteDelay`, `delayWrite`, `shouldDrop`, `droppedSequencesSnapshot`, `Stats` |
| `impairment.go` | `impairmentSettings`, `impairmentResult`, `impairmentPipe`, `impairmentDelivery` | `newImpairmentPipe`, `send`, `flush`, `runImpairmentMatrix`, `runImpairmentCell`, `describeImpairmentCell` |
| `latency.go` | `captureClockState`, `FrameClock`, `AudioFrameClock`, `Sample`, `LatencyRecorder`, `Summary` | `newCaptureClockState`, `NewFrameClock`, `NewAudioFrameClock`, `SetExpectedConsumers`, `Capture`, `CaptureNow`, `Lookup`, `Forget`, `consume`, `Pending`, `PendingDeliveries`, `NewLatencyRecorder`, `Mode`, `Record`, `RecordAudio`, `record`, `RecordNow`, `RecordAudioNow`, `Percentile`, `Summary`, `SamplesJSONL`, `String` |
| `latency_measure.go` | `clusterDLatencySample`, `clusterDLatencyReport`, `clusterDGlassToGlass` | `summarizeLatency`, `measureFrame`, `hlsStartTime`, `hlsSegmentLatency`, `formatLatencyReport` |
| `multinode_prototype_test.go` | `clusterDNodeState`, `clusterDNode`, `clusterDNodeRegistry`, `clusterDRoomRecovery`, `clusterDWorker`, `clusterDRelayPacket`, `clusterDCascade` | `newClusterDNodeRegistry`, `register`, `heartbeat`, `health`, `drain`, `addRoom`, `roomsOf`, `placeRoom`, `reconcileNodeState`, `recoverDeadNode`, `newClusterDWorker`, `ownRoom`, `relay`, `drainRoom`, `newClusterDCascade`, `addWorker`, `placeRoom`, `publish` |
| `observability.go` | `clusterDMetricKey`, `clusterDMetrics`, `clusterDLogEntry`, `clusterDLogger`, `clusterDAlertRule`, `clusterDAlert`, `clusterDDependency`, `clusterDReadiness`, `clusterDShutdown`, `clusterDServerConfig` | `newClusterDMetrics`, `inc`, `get`, `prometheusText`, `newClusterDLogger`, `log`, `info`, `warn`, `error`, `leakScanLogText`, `evaluateAlert`, `clusterDAlertRules`, `newClusterDReadiness`, `register`, `failing`, `ready`, `clusterDHealthStatus`, `clusterDHealthFailing`, `clusterDResetReadiness`, `newClusterDShutdown`, `begin`, `drainRoom`, `finish`, `leakedGoroutines`, `drainedRooms`, `validateClusterDServerConfig` |
| `recording_prototype_test.go` | `clusterDConsent`, `clusterDConsentStore`, `clusterDRecording`, `clusterDRecorder` | `newClusterDConsentStore`, `record`, `has`, `newClusterDRecorder`, `validateRecordingID`, `startRecording`, `addSegment`, `finishMP4`, `deleteRecording`, `expired` |
| `resources.go` | `runtimeResourcesSample` | `sampleRuntimeResources`, `logRuntimeResourcesSample` |

#### A5. Root package: test helper and command entry points

| File | Functions | Role |
|---|---|---|
| `clusterd_test_helpers_test.go` | `runFFmpegTestClip`, `probeMP4Plays` | Test-only FFmpeg/MP4 helper despite its filename not ending `_test.go`; not used as a production service. |
| `cmd/hami-core/main.go` | `main` | Thin Hami Core command entry point. |
| `cmd/hami-packager/main.go` | `main`, `maxSegmentDuration` | Offline packager CLI. |
| `deploy/launch/main.go` | `main` | Deployment launch helper. |

#### A6. Root `main.go` — central CLI, proof engine and SFU implementation
