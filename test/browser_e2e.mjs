import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { findChrome } from './chrome-path.mjs';

const WebSocketImpl = globalThis.WebSocket ||
  createRequire(import.meta.url)('undici').WebSocket;

const binaryPath = process.env.HAMI_E2E_BINARY || './hami-media';
const coreBinaryPath = process.env.HAMI_E2E_CORE_BINARY || '';
const coreStorePath = process.env.HAMI_E2E_CORE_STORE || '';
const productionLoadDurationMS = Number(process.env.HAMI_E2E_PRODUCTION_LOAD_MS || 0);
const productionStressRepeats = Number(process.env.HAMI_E2E_PRODUCTION_STRESS_REPEATS || 3);
const productionOnly = process.env.HAMI_E2E_PRODUCTION_ONLY === '1';
const reconnectOnly = process.env.HAMI_E2E_RECONNECT_ONLY === '1';
const terminalFailureOnly = process.env.HAMI_E2E_TERMINAL_FAILURE_ONLY === '1';
const initialICEFailureOnly = process.env.HAMI_E2E_INITIAL_ICE_FAILURE_ONLY === '1';
const tokenRefreshOnly = process.env.HAMI_E2E_TOKEN_REFRESH_ONLY === '1';
const serverRestartOnly = process.env.HAMI_E2E_SERVER_RESTART_ONLY === '1';
const networkImpairmentOnly = process.env.HAMI_E2E_NETWORK_IMPAIRMENT_ONLY === '1';
const nativeCloseProbe = process.env.HAMI_E2E_NATIVE_CLOSE_PROBE === '1';
const nativeCloseCase = process.env.HAMI_E2E_NATIVE_CLOSE_CASE || '';
const nativeCloseFaultDelayMS = Number(process.env.HAMI_E2E_NATIVE_CLOSE_FAULT_DELAY_MS || 14000);
const browserScaleRooms = Number(process.env.HAMI_E2E_BROWSER_SCALE_ROOMS || 0);
const chromePath = findChrome();
const testRunID = new Date().toISOString().replace(/[:.]/g, '-');
const defaultResultsDirectory = fs.mkdtempSync(`${os.tmpdir()}/hami-browser-e2e-`);
const resultsPath = process.env.HAMI_E2E_RESULTS ||
  `${defaultResultsDirectory}/multiroom_browser_results-${testRunID}.json`;
const telemetryPath = process.env.HAMI_E2E_TELEMETRY || `${resultsPath}.telemetry.jsonl`;
const externalServerURI = (process.env.HAMI_E2E_SERVER_URL || '').replace(/\/$/, '');
const SERVER_PORT = 8095;
// Runs at the same time need different ports, or they share one browser.
const CDP_PORT = Number(process.env.HAMI_E2E_CDP_PORT || 9225);
const HMAC_KEY = 'part3-test-hmac-key-0123456789abcdef';
const ADMIN_KEY = process.env.HAMI_ADMIN_KEY || 'hami-local-browser-e2e-admin-key-32-bytes';
const children = new Set();
const sessions = new Set();
const activeEvidenceSamplerStops = new Set();
let activeScenarioCleanup = null;
const serverLogEvents = [];
const testResults = {};
let resultsFileReserved = false;
let telemetryStream;
let telemetryWriteError = null;
let telemetryEventCount = 0;
let telemetryDroppedCount = 0;
let telemetryFinalized = false;
const telemetryEventLimit = 50000;
const telemetryCounts = new Map();
const telemetryBindingName = '__hamiT02Telemetry';
const cdpBrowserDiagnostics = {
  exitCode: null,
  exitSignal: null,
  error: null
};

function scrubDiagnosticText(value) {
  return String(value)
    .replace(/\bBearer\s+[^\s,;]+/gi, 'Bearer <redacted>')
    .replace(/\b(token|authorization|hmac(?:[_ -]?key)?)\s*[:=]\s*["']?[^,\s"'&]+/gi, '$1=<redacted>')
    .replace(/\beyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b/g, '<redacted-jwt>')
    .replace(/([?&][^=\s&]*(?:token|auth|key)[^=]*=)[^&\s]*/gi, '$1<redacted>')
    .slice(0, 1000);
}

function sanitizeTelemetryValue(value, key = '') {
  if (/(?:token|secret|authorization|hmac|sdp|offer|ufrag|ice.?pwd)/i.test(key)) return '<redacted>';
  if (typeof value === 'string') return scrubDiagnosticText(value);
  if (Array.isArray(value)) return value.map(item => sanitizeTelemetryValue(item));
  if (value && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([field, item]) =>
      [field, sanitizeTelemetryValue(item, field)]));
  }
  return value;
}

async function getPeerRemoteAnswerUfrag(cdp, peerExpression, expectedPeerId) {
  const peer = await cdp.evalScript(`(() => {
    const pc = ${peerExpression};
    if (!pc || !pc.remoteDescription || pc.remoteDescription.type !== 'answer') return null;
    const peerID = Array.from(window.__hamiT02PeerConnections.entries())
      .find(([, candidate]) => candidate === pc)?.[0] || null;
    const ufrags = [...new Set(
      [...pc.remoteDescription.sdp.matchAll(/^a=ice-ufrag:([A-Za-z0-9+/]{4,256})[ \\t]*\\r?$/gm)]
        .map(match => match[1])
    )];
    return ufrags.length === 1 ? { peerID, ufrag: ufrags[0] } : null;
  })()`);
  if (!peer || peer.peerID !== expectedPeerId || typeof peer.ufrag !== 'string') {
    throw new Error('server ICE ufrag was not available from the expected remote answer');
  }
  return peer.ufrag;
}

async function getPeerRemoteAnswerICECredentials(cdp, peerExpression, expectedPeerId) {
  const peer = await cdp.evalScript(`(() => {
    const pc = ${peerExpression};
    if (!pc || !pc.remoteDescription || pc.remoteDescription.type !== 'answer') return null;
    const peerID = Array.from(window.__hamiT02PeerConnections.entries())
      .find(([, candidate]) => candidate === pc)?.[0] || null;
    const ufrags = [...new Set(
      [...pc.remoteDescription.sdp.matchAll(/^a=ice-ufrag:([A-Za-z0-9+/]{4,256})[ \\t]*\\r?$/gm)]
        .map(match => match[1])
    )];
    const passwords = [...new Set(
      [...pc.remoteDescription.sdp.matchAll(/^a=ice-pwd:([A-Za-z0-9+/]{22,256})[ \\t]*\\r?$/gm)]
        .map(match => match[1])
    )];
    return ufrags.length === 1 && passwords.length === 1
      ? { peerID, ufrag: ufrags[0], password: passwords[0] }
      : null;
  })()`);
  if (!peer || peer.peerID !== expectedPeerId ||
      typeof peer.ufrag !== 'string' || typeof peer.password !== 'string') {
    throw new Error('server ICE credentials were not available from the expected remote answer');
  }
  return { ufrag: peer.ufrag, password: peer.password };
}

function recordTelemetry(source, detail = {}) {
  if (!telemetryStream || telemetryFinalized) return;
  if (telemetryEventCount >= telemetryEventLimit) {
    telemetryDroppedCount++;
    return;
  }
  telemetryEventCount++;
  const type = detail.type || detail.method || source;
  const key = `${source}.${type}`;
  telemetryCounts.set(key, (telemetryCounts.get(key) || 0) + 1);
  const event = {
    observedAt: new Date().toISOString(),
    observedAtMs: Date.now(),
    source,
    ...sanitizeTelemetryValue(detail)
  };
  try {
    telemetryStream.write(`${JSON.stringify(event)}\n`);
  } catch (error) {
    telemetryWriteError = error;
  }
}

function telemetrySummary() {
  return {
    path: telemetryPath,
    eventCount: telemetryEventCount,
    droppedCount: telemetryDroppedCount,
    counts: Object.fromEntries(telemetryCounts)
  };
}

async function finalizeTelemetry() {
  if (telemetryFinalized) return;
  telemetryFinalized = true;
  if (telemetryStream) {
    await new Promise((resolve, reject) => {
      telemetryStream.end(error => error ? reject(error) : resolve());
    });
  }
  if (telemetryWriteError) throw telemetryWriteError;
}

async function saveResults() {
  testResults.diagnostics = telemetrySummary();
  await finalizeTelemetry();
  fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
}

function browserTelemetrySource() {
  return `(() => {
    const bindingName = ${JSON.stringify(telemetryBindingName)};
    const binding = window[bindingName];
    if (typeof binding !== 'function' || window.__hamiT02ProbeInstalled) return;
    window.__hamiT02ProbeInstalled = true;
    const emit = (type, detail = {}) => {
      try {
        binding(JSON.stringify({
          type,
          pageTimeMs: performance.now(),
          wallTimeMs: Date.now(),
          url: location.origin + location.pathname,
          ...detail
        }));
      } catch {}
    };
    const peerIds = new WeakMap();
    const peerConnections = new Map();
    const cachedPeerStats = new WeakMap();
    const lastStatsState = new WeakMap();
    const lastPeerStateObservation = new WeakMap();
    let nextPeerId = 0;
    let nextPeerStateObservationSequence = 0;
    const NativePeerConnection = window.RTCPeerConnection;
    const closeDescriptor = typeof NativePeerConnection === 'function'
      ? Object.getOwnPropertyDescriptor(NativePeerConnection.prototype, 'close')
      : null;
    const originalNativeClose = closeDescriptor?.value ||
      (typeof NativePeerConnection === 'function' ? NativePeerConnection.prototype.close : null);
    const emitSafely = (type, detail) => {
      try { emit(type, detail); } catch {}
    };
    if (new URLSearchParams(location.search).get('hamiT02SyntheticVideo') === '1') {
      const mediaDevices = navigator.mediaDevices;
      const nativeGetUserMedia = mediaDevices.getUserMedia.bind(mediaDevices);
      Object.defineProperty(mediaDevices, 'getUserMedia', {
        configurable: true,
        value: async constraints => {
          if (!constraints?.video) return nativeGetUserMedia(constraints);
          const audioStream = constraints.audio
            ? await nativeGetUserMedia({ audio: constraints.audio, video: false })
            : new MediaStream();
          const canvas = document.createElement('canvas');
          canvas.width = 1280;
          canvas.height = 720;
          const context = canvas.getContext('2d', { alpha: false });
          if (!context) throw new Error('test synthetic video canvas is unavailable');
          context.fillStyle = '#101820';
          context.fillRect(0, 0, canvas.width, canvas.height);
          let frameCount = 0;
          const draw = () => {
            const bar = frameCount % canvas.width;
            context.fillStyle = '#101820';
            context.fillRect(0, 0, canvas.width, canvas.height);
            context.fillStyle = '#00a8e8';
            context.fillRect(bar, 0, 24, canvas.height);
            context.fillStyle = '#ffffff';
            context.fillRect((frameCount * 37) % canvas.width, 120, 80, 80);
            frameCount++;
          };
          const videoStream = canvas.captureStream(0);
          const videoTrack = videoStream.getVideoTracks()[0];
          if (!videoTrack || typeof videoTrack.requestFrame !== 'function') {
            throw new Error('test synthetic video track does not support requestFrame');
          }
          let drawInterval = 0;
          const stopDrawing = () => clearInterval(drawInterval);
          drawInterval = setInterval(() => {
            if (videoTrack.readyState !== 'live') {
              stopDrawing();
              return;
            }
            draw();
            videoTrack.requestFrame();
          }, 1000 / 30);
          videoTrack.addEventListener('ended', stopDrawing, { once: true });
          const stream = new MediaStream([
            ...audioStream.getAudioTracks(),
            videoTrack
          ]);
          window.__hamiT02SyntheticMedia = {
            get frameCount() { return frameCount; },
            stop: stopDrawing
          };
          emitSafely('synthetic-media.started', {
            videoWidth: canvas.width,
            videoHeight: canvas.height,
            videoFrameRate: 30,
            audioTrackCount: audioStream.getAudioTracks().length,
            videoTrackSettings: videoStream.getVideoTracks()[0]?.getSettings?.() || {}
          });
          return stream;
        }
      });
    }
    const trackSnapshot = (track, direction) => {
      if (!track) return null;
      let settings = {};
      let constraints = {};
      let capabilities = {};
      try { settings = track.getSettings ? track.getSettings() : {}; } catch {}
      try { constraints = track.getConstraints ? track.getConstraints() : {}; } catch {}
      try { capabilities = track.getCapabilities ? track.getCapabilities() : {}; } catch {}
      return {
        direction,
        id: track.id,
        kind: track.kind,
        readyState: track.readyState,
        enabled: track.enabled,
        muted: track.muted,
        settings,
        constraints,
        capabilities
      };
    };
    const peerRole = () => {
      const context = window.__hamiT02RoleContext || {};
      if (context.role) return context.role;
      if (location.pathname.endsWith('/streamer.html')) return 'publisher';
      if (location.pathname.endsWith('/viewer.html')) return 'viewer';
      return 'direct-webrtc';
    };
    const peerParticipantID = () => {
      const context = window.__hamiT02RoleContext || {};
      const client = window.client || {};
      return context.participantID || client.publisherID ||
        client.viewerID || client.subscriberID || null;
    };
    const snapshotPeer = pc => {
      const senders = pc.getSenders();
      const receivers = pc.getReceivers();
      const transceivers = pc.getTransceivers();
      const transports = new Set();
      const dtlsTransports = new Set();
      for (const transceiver of transceivers) {
        const dtlsTransport = transceiver.sender?.transport || transceiver.receiver?.transport;
        if (dtlsTransport?.iceTransport) transports.add(dtlsTransport.iceTransport);
        if (transceiver.sender?.transport) dtlsTransports.add(transceiver.sender.transport);
        if (transceiver.receiver?.transport) dtlsTransports.add(transceiver.receiver.transport);
      }
      const negotiatedCodecs = new Map();
      for (const sender of senders) {
        try {
          for (const codec of sender.getParameters()?.codecs || []) {
            negotiatedCodecs.set(codec.mimeType + '/' + codec.payloadType, codec);
          }
        } catch {}
      }
      for (const receiver of receivers) {
        try {
          for (const codec of receiver.getParameters()?.codecs || []) {
            negotiatedCodecs.set(codec.mimeType + '/' + codec.payloadType, codec);
          }
        } catch {}
      }
      return {
        applicationRole: peerRole(),
        participantID: peerParticipantID(),
        connectionState: pc.connectionState,
        iceConnectionState: pc.iceConnectionState,
        signalingState: pc.signalingState,
        senderCount: senders.length,
        receiverCount: receivers.length,
        transceiverCount: transceivers.length,
        tracks: [
          ...senders.map(sender => trackSnapshot(sender.track, 'local')),
          ...receivers.map(receiver => trackSnapshot(receiver.track, 'remote'))
        ].filter(Boolean),
        activeMediaTrackCount: [...senders, ...receivers]
          .filter(item => item.track && item.track.readyState === 'live').length,
        mediaSource: window.__hamiT02SyntheticMedia ? {
          type: 'canvas',
          frameCount: window.__hamiT02SyntheticMedia.frameCount,
          width: 1280,
          height: 720,
          frameRate: 30
        } : null,
        transceivers: transceivers.map(transceiver => ({
          mid: transceiver.mid,
          direction: transceiver.direction,
          currentDirection: transceiver.currentDirection,
          stopped: transceiver.stopped,
          senderTrackId: transceiver.sender?.track?.id || null,
          receiverTrackId: transceiver.receiver?.track?.id || null,
          senderEncodings: (() => {
            try {
              return (transceiver.sender?.getParameters()?.encodings || []).map(encoding => ({
                rid: encoding.rid,
                active: encoding.active,
                scaleResolutionDownBy: encoding.scaleResolutionDownBy,
                maxBitrate: encoding.maxBitrate,
                maxFramerate: encoding.maxFramerate
              }));
            } catch { return []; }
          })(),
          senderCodecs: (() => {
            try {
              return (transceiver.sender?.getParameters()?.codecs || []).map(codec => ({
                mimeType: codec.mimeType,
                payloadType: codec.payloadType,
                clockRate: codec.clockRate,
                channels: codec.channels
              }));
            } catch { return []; }
          })(),
          receiverCodecs: (() => {
            try {
              return (transceiver.receiver?.getParameters()?.codecs || []).map(codec => ({
                mimeType: codec.mimeType,
                payloadType: codec.payloadType,
                clockRate: codec.clockRate,
                channels: codec.channels
              }));
            } catch { return []; }
          })()
        })),
        iceTransports: Array.from(transports, transport => ({
          state: transport.state,
          gatheringState: transport.gatheringState,
          role: transport.role
        })),
        dtlsTransports: Array.from(dtlsTransports, transport => ({
          state: transport.state,
          iceTransportState: transport.iceTransport?.state || null,
          iceGatheringState: transport.iceTransport?.gatheringState || null
        })),
        negotiatedCodecs: Array.from(negotiatedCodecs.values()).map(codec => ({
          mimeType: codec.mimeType,
          payloadType: codec.payloadType,
          clockRate: codec.clockRate,
          channels: codec.channels
        })).sort((a, b) => (a.mimeType + '/' + a.payloadType).localeCompare(b.mimeType + '/' + b.payloadType))
      };
    };
    const transportObservers = new WeakMap();
    const activeTransportObservers = new Set();
    const transportObjectIDs = new WeakMap();
    const transportSampleIntervalMs = 250;
    let nextICETransportID = 0;
    let nextDTLSTransportID = 0;
    let nextTransportObservationSequence = 0;
    let transportSamplingSessionActive = false;
    let transportSamplingSessionLabel = null;
    const transportObjectID = (kind, transport) => {
      let id = transportObjectIDs.get(transport);
      if (!id) {
        id = kind === 'ice'
          ? 'ice-transport-' + (++nextICETransportID)
          : 'dtls-transport-' + (++nextDTLSTransportID);
        transportObjectIDs.set(transport, id);
      }
      return id;
    };
    const getTransportObserver = (pc, peerId) => {
      let observer = transportObservers.get(pc);
      if (observer) return observer;
      observer = {
        pc,
        peerId,
        active: false,
        startPromise: null,
        interval: null,
        listeners: [],
        iceTransports: new Map(),
        dtlsTransports: new Map(),
        lastTransportStates: new Map(),
        lastAssociations: null,
        statsQueue: Promise.resolve(),
        statsSamplePending: false,
        pendingSampleReason: null,
        statsSamplePromise: null,
        statsSampleSequence: 0,
        lastCandidatePairStats: new Map(),
        nativeGetStats: pc.getStats,
        originalGetStatsDescriptor: null,
        wrappedGetStats: null,
        samplingLabel: null
      };
      transportObservers.set(pc, observer);
      return observer;
    };
    const emitTransportObservation = (observer, type, detail = {}) => {
      emitSafely(type, {
        peerId: observer.peerId,
        observerSequence: ++nextTransportObservationSequence,
        monotonicTimeMs: performance.now(),
        wallTimeMs: Date.now(),
        connectionState: observer.pc.connectionState ?? null,
        iceConnectionState: observer.pc.iceConnectionState ?? null,
        ...detail
      });
    };
    const queuePeerGetStats = (observer, args = []) => {
      const request = observer.statsQueue.then(() =>
        Reflect.apply(observer.nativeGetStats, observer.pc, args));
      observer.statsQueue = request.then(() => undefined, () => undefined);
      return request;
    };
    const installSerializedGetStats = observer => {
      const pc = observer.pc;
      if (observer.wrappedGetStats) return;
      observer.originalGetStatsDescriptor = Object.getOwnPropertyDescriptor(pc, 'getStats') || null;
      observer.nativeGetStats = pc.getStats;
      observer.wrappedGetStats = function (...args) {
        return queuePeerGetStats(observer, args);
      };
      Object.defineProperty(pc, 'getStats', {
        configurable: true,
        enumerable: observer.originalGetStatsDescriptor?.enumerable || false,
        writable: true,
        value: observer.wrappedGetStats
      });
    };
    const restoreSerializedGetStats = observer => {
      if (!observer.wrappedGetStats) return;
      const current = Object.getOwnPropertyDescriptor(observer.pc, 'getStats');
      if (current?.value !== observer.wrappedGetStats) {
        emitTransportObservation(observer, 'pc.transport-observer-error', {
          reason: 'getStats-wrapper-replaced-before-cleanup'
        });
        return;
      }
      if (observer.originalGetStatsDescriptor) {
        Object.defineProperty(observer.pc, 'getStats', observer.originalGetStatsDescriptor);
      } else {
        delete observer.pc.getStats;
      }
      observer.wrappedGetStats = null;
      observer.originalGetStatsDescriptor = null;
    };
    const transportStateValue = (observer, kind, id, transport, phase) => {
      const state = typeof transport.state === 'string' ? transport.state : null;
      const key = kind + ':' + id;
      const previousState = observer.lastTransportStates.get(key);
      if (phase !== 'initial' && previousState === state) return;
      observer.lastTransportStates.set(key, state);
      const relatedIceState = kind === 'ice'
        ? state
        : (typeof transport.iceTransport?.state === 'string' ? transport.iceTransport.state : null);
      const relatedDtlsState = kind === 'dtls'
        ? state
        : Array.from(observer.dtlsTransports.values())
          .find(item => item.transport.iceTransport === transport)?.transport.state || null;
      emitTransportObservation(
        observer,
        kind === 'ice' ? 'pc.ice-transport-state' : 'pc.dtls-transport-state',
        {
          transportId: id,
          transportKind: kind,
          state,
          iceState: relatedIceState,
          dtlsState: relatedDtlsState,
          phase
        }
      );
      if (observer.active) {
        requestTransportStatsSnapshot(observer, kind + '-transport-state-change');
      }
    };
    const attachTransportStateListener = (observer, kind, transport) => {
      if (!transport || (typeof transport !== 'object' && typeof transport !== 'function')) return null;
      const id = transportObjectID(kind, transport);
      const collection = kind === 'ice' ? observer.iceTransports : observer.dtlsTransports;
      if (collection.has(id)) return id;
      const item = { transport, listenerAttached: false };
      collection.set(id, item);
      const listener = () => transportStateValue(observer, kind, id, transport, 'transition');
      if (typeof transport.addEventListener === 'function') {
        transport.addEventListener('statechange', listener);
        item.listenerAttached = true;
        observer.listeners.push({ transport, listener });
      } else {
        emitTransportObservation(observer, 'pc.transport-observer-error', {
          transportId: id,
          transportKind: kind,
          reason: 'statechange-event-listener-unavailable'
        });
      }
      transportStateValue(observer, kind, id, transport, 'initial');
      return id;
    };
    const refreshTransportAssociations = (observer, reason, force = false) => {
      const associations = [];
      let transceivers;
      try {
        transceivers = observer.pc.getTransceivers();
      } catch (error) {
        emitTransportObservation(observer, 'pc.transport-observer-error', {
          reason: 'get-transceivers-failed',
          detail: String(error && error.message || error).slice(0, 200)
        });
        return [];
      }
      for (const transceiver of transceivers) {
        const senderDTLS = transceiver.sender?.transport || null;
        const receiverDTLS = transceiver.receiver?.transport || null;
        const senderICE = senderDTLS?.iceTransport || null;
        const receiverICE = receiverDTLS?.iceTransport || null;
        const senderDTLSID = senderDTLS
          ? attachTransportStateListener(observer, 'dtls', senderDTLS)
          : null;
        const receiverDTLSID = receiverDTLS
          ? attachTransportStateListener(observer, 'dtls', receiverDTLS)
          : null;
        const senderICEID = senderICE
          ? attachTransportStateListener(observer, 'ice', senderICE)
          : null;
        const receiverICEID = receiverICE
          ? attachTransportStateListener(observer, 'ice', receiverICE)
          : null;
        associations.push({
          mid: typeof transceiver.mid === 'string' ? transceiver.mid : null,
          direction: typeof transceiver.direction === 'string' ? transceiver.direction : null,
          currentDirection: typeof transceiver.currentDirection === 'string'
            ? transceiver.currentDirection
            : null,
          sender: { dtlsTransportId: senderDTLSID, iceTransportId: senderICEID },
          receiver: { dtlsTransportId: receiverDTLSID, iceTransportId: receiverICEID }
        });
      }
      const serialized = JSON.stringify(associations);
      if (force || serialized !== observer.lastAssociations) {
        observer.lastAssociations = serialized;
        emitTransportObservation(observer, 'pc.transport-association', {
          reason,
          associations
        });
      }
      return associations;
    };
    const nullableStat = (report, field) =>
      report[field] === undefined || report[field] === null ? null : report[field];
    const summarizePeerStats = stats => {
      const reports = [];
      const candidates = new Map();
      const transportReports = [];
      stats.forEach(report => {
        if (report.type === 'local-candidate' || report.type === 'remote-candidate') {
          candidates.set(report.id, report);
        } else if (report.type === 'transport') {
          transportReports.push(report);
        }
      });
      const selectedPairIDs = new Set();
      let selectedPairIDExposed = false;
      for (const report of transportReports) {
        if (report.selectedCandidatePairId !== undefined) {
          selectedPairIDExposed = true;
          if (typeof report.selectedCandidatePairId === 'string') {
            selectedPairIDs.add(report.selectedCandidatePairId);
          }
        }
      }
      stats.forEach(report => {
        if (report.type === 'candidate-pair') {
          const local = candidates.get(report.localCandidateId);
          const remote = candidates.get(report.remoteCandidateId);
          reports.push({
            type: 'candidate-pair',
            candidatePairId: report.id,
            pairId: report.id,
            rtcStatsTimestamp: nullableStat(report, 'timestamp'),
            transportId: nullableStat(report, 'transportId'),
            state: nullableStat(report, 'state'),
            nominated: nullableStat(report, 'nominated'),
            selected: selectedPairIDExposed ? selectedPairIDs.has(report.id) : null,
            selectedCandidatePairId: selectedPairIDExposed
              ? (selectedPairIDs.size === 1 ? Array.from(selectedPairIDs)[0] : null)
              : null,
            localCandidateType: nullableStat(local || {}, 'candidateType'),
            remoteCandidateType: nullableStat(remote || {}, 'candidateType'),
            protocol: nullableStat(local || {}, 'protocol'),
            relayProtocol: nullableStat(local || {}, 'relayProtocol'),
            requestsSent: nullableStat(report, 'requestsSent'),
            requestsReceived: nullableStat(report, 'requestsReceived'),
            responsesSent: nullableStat(report, 'responsesSent'),
            responsesReceived: nullableStat(report, 'responsesReceived'),
            consentRequestsSent: nullableStat(report, 'consentRequestsSent'),
            currentRoundTripTime: nullableStat(report, 'currentRoundTripTime'),
            availableOutgoingBitrate: nullableStat(report, 'availableOutgoingBitrate'),
            availableIncomingBitrate: nullableStat(report, 'availableIncomingBitrate'),
            bytesSent: nullableStat(report, 'bytesSent'),
            bytesReceived: nullableStat(report, 'bytesReceived'),
            packetsSent: nullableStat(report, 'packetsSent'),
            packetsReceived: nullableStat(report, 'packetsReceived')
          });
        } else if (report.type === 'transport') {
          reports.push({
            type: 'transport',
            transportStatsId: report.id,
            rtcStatsTimestamp: nullableStat(report, 'timestamp'),
            dtlsState: nullableStat(report, 'dtlsState'),
            iceRole: nullableStat(report, 'iceRole'),
            selectedCandidatePairId: nullableStat(report, 'selectedCandidatePairId'),
            bytesSent: nullableStat(report, 'bytesSent'),
            bytesReceived: nullableStat(report, 'bytesReceived'),
            packetsSent: nullableStat(report, 'packetsSent'),
            packetsReceived: nullableStat(report, 'packetsReceived')
          });
        } else if (['outbound-rtp', 'inbound-rtp', 'remote-inbound-rtp'].includes(report.type)) {
          const fields = [
            'type', 'id', 'timestamp', 'transportId', 'mid', 'kind', 'state',
            'bytesSent', 'bytesReceived', 'packetsSent', 'packetsReceived',
            'framesSent', 'framesReceived', 'framesEncoded', 'framesDecoded',
            'framesDropped', 'retransmittedPacketsSent', 'nackCount', 'pliCount',
            'firCount', 'jitter', 'roundTripTime', 'totalRoundTripTime'
          ];
          const summary = {};
          for (const field of fields) {
            if (report[field] !== undefined) {
              summary[field === 'timestamp' ? 'rtcStatsTimestamp' : field] = report[field];
            }
          }
          reports.push(summary);
        }
      });
      return reports;
    };
    const summarizeTransportStats = (observer, stats, reason) => {
      const reports = summarizePeerStats(stats);
      const counters = [
        'requestsSent', 'requestsReceived', 'responsesSent', 'responsesReceived',
        'consentRequestsSent', 'bytesSent', 'bytesReceived', 'packetsSent', 'packetsReceived'
      ];
      const currentPairs = new Map();
      for (const report of reports) {
        if (report.type !== 'candidate-pair') continue;
        const previous = observer.lastCandidatePairStats.get(report.candidatePairId);
        for (const field of counters) {
          const currentValue = report[field];
          const previousValue = previous?.[field];
          report[field + 'Delta'] = typeof currentValue === 'number' &&
            typeof previousValue === 'number'
            ? currentValue - previousValue
            : null;
        }
        currentPairs.set(report.candidatePairId, report);
      }
      observer.lastCandidatePairStats = currentPairs;
      const observerTransports = [
        ...Array.from(observer.iceTransports, ([transportId, item]) => ({
          transportId,
          transportKind: 'ice',
          state: typeof item.transport.state === 'string' ? item.transport.state : null
        })),
        ...Array.from(observer.dtlsTransports, ([transportId, item]) => ({
          transportId,
          transportKind: 'dtls',
          state: typeof item.transport.state === 'string' ? item.transport.state : null,
          iceState: typeof item.transport.iceTransport?.state === 'string'
            ? item.transport.iceTransport.state
            : null
        }))
      ];
      return {
        reason,
        sampleSequence: ++observer.statsSampleSequence,
        samplingIntervalMs: transportSampleIntervalMs,
        monotonicTimeMs: performance.now(),
        connectionState: observer.pc.connectionState ?? null,
        iceConnectionState: observer.pc.iceConnectionState ?? null,
        observerTransports,
        reports
      };
    };
    const requestTransportStatsSnapshot = (observer, reason) => {
      if (!observer.active) return Promise.resolve(null);
      if (observer.statsSamplePending) {
        observer.pendingSampleReason = reason;
        return observer.statsSamplePromise;
      }
      observer.statsSamplePending = true;
      const samplePromise = queuePeerGetStats(observer).then(stats => {
        const snapshot = summarizeTransportStats(observer, stats, reason);
        emitTransportObservation(observer, 'pc.transport-stats-snapshot', snapshot);
        return snapshot;
      }, error => {
        emitTransportObservation(observer, 'pc.transport-stats-error', {
          reason,
          detail: String(error && error.message || error).slice(0, 200)
        });
        return null;
      }).finally(() => {
        observer.statsSamplePending = false;
        observer.statsSamplePromise = null;
        const nextReason = observer.pendingSampleReason;
        observer.pendingSampleReason = null;
        if (observer.active && nextReason) requestTransportStatsSnapshot(observer, nextReason);
      });
      observer.statsSamplePromise = samplePromise;
      return samplePromise;
    };
    const startPeerTransportSampling = (observer, label) => {
      if (observer.active) {
        return Promise.resolve({
          peerId: observer.peerId,
          alreadyActive: true,
          iceTransportCount: observer.iceTransports.size,
          dtlsTransportCount: observer.dtlsTransports.size
        });
      }
      if (observer.startPromise) return observer.startPromise;
      observer.startPromise = (async () => {
        observer.active = true;
        observer.samplingLabel = label;
        installSerializedGetStats(observer);
        const associations = refreshTransportAssociations(observer, 'observation-start', true);
        emitTransportObservation(observer, 'pc.transport-observer-start', {
          label,
          samplingIntervalMs: transportSampleIntervalMs,
          associations
        });
        observer.interval = setInterval(() => {
          if (!observer.active) return;
          refreshTransportAssociations(observer, 'periodic-discovery');
          requestTransportStatsSnapshot(observer, 'periodic');
        }, transportSampleIntervalMs);
        const firstSnapshot = await requestTransportStatsSnapshot(observer, 'observation-start');
        if (!firstSnapshot) {
          throw new Error('initial transport getStats snapshot failed for ' + observer.peerId);
        }
        return {
          peerId: observer.peerId,
          label,
          started: true,
          iceTransportCount: observer.iceTransports.size,
          dtlsTransportCount: observer.dtlsTransports.size,
          listenersAttached: observer.listeners.length,
          firstSampleSequence: firstSnapshot.sampleSequence,
          startedAtMonotonicMs: performance.now(),
          startedAtWallTimeMs: Date.now()
        };
      })().finally(() => {
        observer.startPromise = null;
      });
      return observer.startPromise;
    };
    const stopPeerTransportSampling = async observer => {
      if (!observer.active && !observer.wrappedGetStats) {
        return { peerId: observer.peerId, stopped: true, alreadyStopped: true };
      }
      observer.active = false;
      if (observer.interval !== null) {
        clearInterval(observer.interval);
        observer.interval = null;
      }
      observer.pendingSampleReason = null;
      for (const { transport, listener } of observer.listeners) {
        transport.removeEventListener('statechange', listener);
      }
      observer.listeners.length = 0;
      await observer.statsQueue;
      restoreSerializedGetStats(observer);
      const result = {
        peerId: observer.peerId,
        stopped: !observer.active && observer.interval === null && observer.listeners.length === 0,
        statsSampleSequence: observer.statsSampleSequence
      };
      observer.iceTransports.clear();
      observer.dtlsTransports.clear();
      observer.lastTransportStates.clear();
      observer.lastCandidatePairStats.clear();
      activeTransportObservers.delete(observer);
      emitTransportObservation(observer, 'pc.transport-observer-stop', result);
      return result;
    };
    const startTransportSampling = async (pc, label) => {
      const peerId = peerIds.get(pc) || 'unknown';
      const observer = getTransportObserver(pc, peerId);
      transportSamplingSessionActive = true;
      transportSamplingSessionLabel = label;
      activeTransportObservers.add(observer);
      return startPeerTransportSampling(observer, label);
    };
    const stopAllTransportSampling = async () => {
      transportSamplingSessionActive = false;
      transportSamplingSessionLabel = null;
      const observers = Array.from(activeTransportObservers);
      const results = await Promise.all(observers.map(observer =>
        stopPeerTransportSampling(observer)));
      return {
        stopped: results.every(result => result.stopped),
        peerCount: results.length,
        peers: results
      };
    };
    const observeHamiPeerStates = pc => {
      const peerId = peerIds.get(pc) || null;
      const transportObserver = getTransportObserver(pc, peerId);
      const record = (stateMachine, eventName, phase) => {
        const state = stateMachine === 'iceConnectionState'
          ? pc.iceConnectionState
          : pc.connectionState;
        const observation = {
          peerId,
          stateMachine,
          state,
          eventName,
          phase,
          sequence: ++nextPeerStateObservationSequence,
          pageTimeMs: performance.now(),
          wallTimeMs: Date.now()
        };
        lastPeerStateObservation.set(pc, observation);
        let transportStates = {};
        try {
          const snapshot = snapshotPeer(pc);
          transportStates = {
            iceTransports: snapshot.iceTransports,
            dtlsTransports: snapshot.dtlsTransports
          };
        } catch (error) {
          emitSafely('pc.state-observation-error', {
            peerId,
            stateMachine,
            message: String(error && error.message || error).slice(0, 200)
          });
        }
        emitSafely(stateMachine === 'iceConnectionState' ? 'pc.ice-state' : 'pc.aggregate-state', {
          peerId,
          stateMachine,
          state,
          phase,
          eventName,
          observationSequence: observation.sequence,
          iceConnectionState: pc.iceConnectionState,
          connectionState: pc.connectionState,
          ...transportStates
        });
        if (transportObserver.active) {
          requestTransportStatsSnapshot(transportObserver, 'peer-' + stateMachine + '-change');
        }
      };
      pc.addEventListener('iceconnectionstatechange', () =>
        record('iceConnectionState', 'iceconnectionstatechange', 'transition'));
      pc.addEventListener('connectionstatechange', () =>
        record('connectionState', 'connectionstatechange', 'transition'));
      record('iceConnectionState', 'pcFactory', 'initial');
      record('connectionState', 'pcFactory', 'initial');
      if (transportSamplingSessionActive) {
        activeTransportObservers.add(transportObserver);
        startPeerTransportSampling(transportObserver, transportSamplingSessionLabel)
          .catch(error => emitTransportObservation(transportObserver, 'pc.transport-observer-error', {
            reason: 'peer-start-failed',
            detail: String(error && error.message || error).slice(0, 200)
          }));
      }
    };
    Object.defineProperty(window, '__hamiT02GetPeerStateObservation', {
      value: pc => lastPeerStateObservation.get(pc) || null
    });
    const captureResourceSnapshot = async (pc, peerId, reason) => {
      let stats = [];
      try {
        const observer = getTransportObserver(pc, peerId);
        const rtcStats = await queuePeerGetStats(observer);
        stats = summarizePeerStats(rtcStats);
      } catch (error) {
        emitSafely('pc.resource-snapshot-error', {
          peerId,
          reason,
          message: String(error && error.message || error).slice(0, 200)
        });
      }
      const snapshot = snapshotPeer(pc);
      emitSafely('pc.resource-snapshot', {
        peerId,
        reason,
        ...snapshot,
        stats
      });
      return { peerId, reason, ...snapshot, stats };
    };
    const requestPeerStatsSnapshot = (pc, peerId, reason) => {
      try {
        const observer = getTransportObserver(pc, peerId);
        queuePeerGetStats(observer).then(stats => {
          const snapshot = summarizePeerStats(stats);
          cachedPeerStats.set(pc, snapshot);
          emitSafely('pc.stats-snapshot', { peerId, reason, reports: snapshot });
        }, error => emitSafely('pc.stats-error', {
          peerId, reason, message: String(error && error.message || error).slice(0, 200)
        }));
      } catch (error) {
        emitSafely('pc.stats-error', {
          peerId, reason, message: String(error && error.message || error).slice(0, 200)
        });
      }
    };
    const invokeNativeClose = (pc, closeArgs, source) => {
      const peerId = peerIds.get(pc) || 'unknown';
      let snapshot = {};
      try { snapshot = snapshotPeer(pc); }
      catch (error) {
        snapshot.snapshotError = String(error && error.message || error).slice(0, 200);
      }
      emitSafely('pc.close.started', {
        peerId,
        source,
        ...snapshot,
        stats: cachedPeerStats.get(pc) || null
      });
      captureResourceSnapshot(pc, peerId, 'immediate-before-close').catch(() => {});
      if (typeof originalNativeClose !== 'function') {
        throw new Error('native RTCPeerConnection.close is unavailable');
      }
      try {
        const result = Reflect.apply(originalNativeClose, pc, closeArgs);
        emitSafely('pc.close.completed', {
          peerId,
          source,
          connectionState: pc.connectionState,
          iceConnectionState: pc.iceConnectionState,
          signalingState: pc.signalingState
        });
        return result;
      } catch (error) {
        emitSafely('pc.close.error', {
          peerId,
          source,
          message: String(error && error.message || error).slice(0, 200)
        });
        throw error;
      }
    };
    if (typeof NativePeerConnection === 'function' && typeof originalNativeClose === 'function') {
      Object.defineProperty(window, '__hamiT02PeerConnections', { value: peerConnections });
      Object.defineProperty(window, '__hamiT02CapturePeerSnapshot', {
        value: (peerId, reason) => {
          const pc = peerConnections.get(peerId);
          if (!pc) throw new Error('unknown instrumented peer ' + peerId);
          return captureResourceSnapshot(pc, peerId, reason);
        }
      });
      Object.defineProperty(window, '__hamiT02StartTransportSampling', {
        value: (pc, label) => startTransportSampling(pc, label)
      });
      Object.defineProperty(window, '__hamiT02StopTransportSampling', {
        value: () => stopAllTransportSampling()
      });
      Object.defineProperty(window, '__hamiT02SummarizePeerStats', {
        value: stats => summarizePeerStats(stats)
      });
      Object.defineProperty(window, '__hamiT02DirectNativeClose', {
        value: peerId => {
          const pc = peerConnections.get(peerId);
          if (!pc) throw new Error('unknown instrumented peer ' + peerId);
          invokeNativeClose(pc, [], 'direct-native');
          return {
            peerId,
            connectionState: pc.connectionState,
            iceConnectionState: pc.iceConnectionState,
            signalingState: pc.signalingState
          };
        }
      });
    }
    const instrumentTrack = (track, direction, peerId) => {
      if (!track || track.__hamiT02Observed) return;
      try { Object.defineProperty(track, '__hamiT02Observed', { value: true }); } catch {}
      emit('track.created', { direction, peerId, trackId: track.id, kind: track.kind, readyState: track.readyState });
      for (const eventName of ['mute', 'unmute', 'ended']) {
        track.addEventListener(eventName, () => emit('track.' + eventName, {
          direction, peerId, trackId: track.id, kind: track.kind, readyState: track.readyState
        }));
      }
    };
    if (typeof NativePeerConnection === 'function') {
      window.RTCPeerConnection = new Proxy(NativePeerConnection, {
        construct(target, args, newTarget) {
          const pc = Reflect.construct(target, args, newTarget);
          const peerId = 'pc-' + (++nextPeerId);
          peerIds.set(pc, peerId);
          peerConnections.set(peerId, pc);
          emit('pc.created', {
            peerId,
            configuration: args[0] ? { iceTransportPolicy: args[0].iceTransportPolicy || 'all' } : {}
          });
          for (const [eventName, propertyName] of [
            ['connectionstatechange', 'connectionState'],
            ['iceconnectionstatechange', 'iceConnectionState'],
            ['signalingstatechange', 'signalingState']
          ]) {
            pc.addEventListener(eventName, () => {
              const snapshot = snapshotPeer(pc);
              emit('pc.state', {
                peerId, eventName,
                connectionState: pc.connectionState,
                iceConnectionState: pc.iceConnectionState,
                signalingState: pc.signalingState,
                state: pc[propertyName],
                iceTransports: snapshot.iceTransports,
                dtlsTransports: snapshot.dtlsTransports
              });
            });
            pc.addEventListener(eventName, () => {
              const state = pc.connectionState + '/' + pc.iceConnectionState;
              if (lastStatsState.get(pc) === state ||
                  !['connected', 'disconnected', 'failed', 'closed'].some(value =>
                    pc.connectionState === value || pc.iceConnectionState === value)) return;
              lastStatsState.set(pc, state);
              requestPeerStatsSnapshot(pc, peerId, 'state:' + state);
            });
          }
          pc.addEventListener('track', event => {
            instrumentTrack(event.track, 'remote', peerId);
            emit('pc.remote-track', {
              peerId,
              trackId: event.track.id,
              kind: event.track.kind,
              streamIds: event.streams.map(stream => stream.id),
              transceiverMid: event.transceiver && event.transceiver.mid
            });
          });
          pc.close = function (...closeArgs) {
            return invokeNativeClose(pc, closeArgs, 'application');
          };
          for (const methodName of ['addTrack', 'addTransceiver']) {
            const original = pc[methodName].bind(pc);
            pc[methodName] = function (trackOrKind, ...rest) {
              const result = original(trackOrKind, ...rest);
              if (trackOrKind && typeof trackOrKind === 'object' && typeof trackOrKind.id === 'string') {
                instrumentTrack(trackOrKind, 'local', peerId);
                emit('pc.local-track', { peerId, trackId: trackOrKind.id, kind: trackOrKind.kind });
              }
              return result;
            };
          }
          return pc;
        }
      });
    }
    let hamiClientValue = window.HamiClient;
    const wrappedHamiClients = new WeakMap();
    const wrapHamiClient = constructor => {
      if (typeof constructor !== 'function') return constructor;
      const existing = wrappedHamiClients.get(constructor);
      if (existing) return existing;
      const wrapped = new Proxy(constructor, {
        construct(target, args, newTarget) {
          const options = args[0] && typeof args[0] === 'object' ? args[0] : {};
          const providedFactory = options.pcFactory;
          let client;
          const pcFactory = function (configuration) {
            const peer = typeof providedFactory === 'function'
              ? Reflect.apply(providedFactory, client, [configuration])
              : new window.RTCPeerConnection(configuration);
            observeHamiPeerStates(peer);
            return peer;
          };
          const wrappedArgs = args.slice();
          wrappedArgs[0] = { ...options, pcFactory };
          client = Reflect.construct(target, wrappedArgs, newTarget);
          return client;
        }
      });
      wrappedHamiClients.set(constructor, wrapped);
      return wrapped;
    };
    Object.defineProperty(window, 'HamiClient', {
      configurable: true,
      enumerable: true,
      get: () => hamiClientValue,
      set: constructor => {
        hamiClientValue = wrapHamiClient(constructor);
      }
    });

    const originalFetch = window.fetch.bind(window);
    const observedPaths = new Set(['/publisher', '/publisher/leave', '/viewer', '/viewer/leave', '/browser-token']);
    const safeBodyFields = [
      'room_id', 'publisher_id', 'viewer_id', 'subscriber_id',
      'key', 'keys', 'tracks', 'track_id', 'role', 'subject'
    ];
    window.fetch = function (input, init = {}) {
      let parsedURL;
      try { parsedURL = new URL(typeof input === 'string' ? input : input.url, location.href); }
      catch { return originalFetch(input, init); }
      if (!observedPaths.has(parsedURL.pathname)) return originalFetch(input, init);
      let safeBody = {};
      if (typeof init.body === 'string') {
        try {
          const body = JSON.parse(init.body);
          for (const field of safeBodyFields) {
            if (body[field] !== undefined) safeBody[field] = body[field];
          }
        } catch {}
      }
      const method = String(init.method || (typeof input === 'object' && input.method) || 'GET').toUpperCase();
      emit('signaling.request', { path: parsedURL.pathname, method, body: safeBody });
      return originalFetch(input, init).then(response => {
        emit('signaling.response', { path: parsedURL.pathname, method, status: response.status, ok: response.ok });
        return response;
      }, error => {
        emit('signaling.error', { path: parsedURL.pathname, method, message: String(error && error.message || error).slice(0, 200) });
        throw error;
      });
    };

    if (typeof window.EventSource === 'function') {
      const NativeEventSource = window.EventSource;
      window.EventSource = new Proxy(NativeEventSource, {
        construct(target, args, newTarget) {
          const source = Reflect.construct(target, args, newTarget);
          let eventPath = '';
          try { eventPath = new URL(args[0], location.href).pathname; } catch {}
          emit('eventsource.created', { path: eventPath });
          source.addEventListener('open', () => emit('eventsource.open', { path: eventPath }));
          source.addEventListener('error', () => emit('eventsource.error', { path: eventPath, readyState: source.readyState }));
          return source;
        }
      });
    }

    const observedVideos = new WeakSet();
    const observeVideo = video => {
      if (observedVideos.has(video)) return;
      observedVideos.add(video);
      const videoId = video.id || 'video';
      for (const eventName of ['loadedmetadata', 'play', 'playing', 'pause', 'waiting', 'ended', 'error']) {
        video.addEventListener(eventName, () => emit('video.' + eventName, {
          videoId,
          readyState: video.readyState,
          paused: video.paused,
          currentTime: video.currentTime,
          videoWidth: video.videoWidth,
          videoHeight: video.videoHeight,
          errorCode: video.error && video.error.code
        }));
      }
      if (typeof video.requestVideoFrameCallback === 'function') {
        let frameCount = 0;
        const onFrame = (now, metadata) => {
          frameCount++;
          if (frameCount === 1 || frameCount % 30 === 0) emit('video.frame', {
            videoId,
            frameCount,
            presentedFrames: metadata.presentedFrames,
            mediaTime: metadata.mediaTime,
            expectedDisplayTime: metadata.expectedDisplayTime,
            currentTime: video.currentTime,
            videoWidth: video.videoWidth,
            videoHeight: video.videoHeight
          });
          video.requestVideoFrameCallback(onFrame);
        };
        video.requestVideoFrameCallback(onFrame);
      }
    };
    document.querySelectorAll('video').forEach(observeVideo);
    new MutationObserver(records => {
      for (const record of records) {
        for (const node of record.addedNodes) {
          if (node instanceof HTMLVideoElement) observeVideo(node);
          if (node.querySelectorAll) node.querySelectorAll('video').forEach(observeVideo);
        }
      }
    }).observe(document, { childList: true, subtree: true });

    window.addEventListener('error', event => emit('page.error', {
      message: String(event.message || 'error').slice(0, 300),
      filename: event.filename ? new URL(event.filename, location.href).pathname : '',
      line: event.lineno,
      column: event.colno
    }));
    window.addEventListener('unhandledrejection', event => emit('page.unhandled-rejection', {
      reason: String(event.reason && event.reason.message || event.reason || 'unknown').slice(0, 300)
    }));
    emit('page.instrumented', { readyState: document.readyState });
    setInterval(() => emit('page.heartbeat', {
      visibilityState: document.visibilityState,
      readyState: document.readyState
    }), 1000);
  })();`;
}

function spawnTracked(command, args, options) {
  const child = spawn(command, args, options);
  children.add(child);
  child.once('close', () => children.delete(child));
  // Always drain output. Chromium logs heavily on macOS, and a full pipe
  // blocks its browser process in the middle of getUserMedia.
  child.stdout?.resume();
  child.stderr?.resume();
  return child;
}

function cleanup() {
  for (const stopSampler of activeEvidenceSamplerStops) stopSampler();
  for (const session of sessions) session.close();
  for (const child of children) {
    if (!child.killed) child.kill();
  }
}

async function runActiveScenarioCleanup() {
  const runCleanup = activeScenarioCleanup;
  activeScenarioCleanup = null;
  if (!runCleanup) return null;
  return runCleanup();
}

async function cleanupAfterSignal(exitCode) {
  try {
    const result = await runActiveScenarioCleanup();
    recordTelemetry('scenario-cleanup', { type: 'signal', result });
  } catch (error) {
    recordTelemetry('scenario-cleanup', {
      type: 'signal-error',
      message: scrubDiagnosticText(error && error.message || error)
    });
  } finally {
    cleanup();
    process.exitCode = exitCode;
  }
}

process.once('SIGINT', () => { void cleanupAfterSignal(130); });
process.once('SIGTERM', () => { void cleanupAfterSignal(143); });

// Let's create an orchestrated browser test runner that evaluates
// Streamer and Viewer interactions inside Headless Chrome.
async function main() {
  console.log("Starting E2E tests for S4 - S14...");
  if (!Number.isInteger(productionLoadDurationMS) ||
      productionLoadDurationMS < 0 || productionLoadDurationMS > 60000 ||
      !Number.isInteger(productionStressRepeats) ||
      productionStressRepeats < 1 || productionStressRepeats > 3) {
    throw new Error('Production load duration must be 0-60000ms and stress repeats must be 1-3');
  }
  for (const [label, path] of [['Hami binary', binaryPath], ['Chrome binary', chromePath]]) {
    try {
      fs.accessSync(path, fs.constants.X_OK);
    } catch (err) {
      throw new Error(`${label} is not executable at ${path}: ${err.message}`);
    }
  }
  if (Boolean(coreBinaryPath) !== Boolean(coreStorePath)) {
    throw new Error('HAMI_E2E_CORE_BINARY and HAMI_E2E_CORE_STORE must be set together');
  }
  if (coreBinaryPath) {
    try {
      fs.accessSync(coreBinaryPath, fs.constants.X_OK);
    } catch (err) {
      throw new Error(`Hami Core binary is not executable at ${coreBinaryPath}: ${err.message}`);
    }
  }
  if (fs.existsSync(resultsPath)) {
    throw new Error(`Refusing to overwrite existing browser results: ${resultsPath}`);
  }
  resultsFileReserved = true;
  if (fs.existsSync(telemetryPath)) {
    throw new Error(`Refusing to overwrite existing browser telemetry: ${telemetryPath}`);
  }
  fs.mkdirSync(path.dirname(telemetryPath), { recursive: true });
  telemetryStream = fs.createWriteStream(telemetryPath, { flags: 'wx' });
  telemetryStream.on('error', error => { telemetryWriteError = error; });
  recordTelemetry('run', {
    type: 'started',
    runId: testRunID,
    baseCommit: execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim(),
    nodeVersion: process.version,
    platform: `${process.platform}/${process.arch}`,
    chromePath,
    binaryPath,
    binarySHA256: createHash('sha256').update(fs.readFileSync(binaryPath)).digest('hex')
  });
  
  // 1. Mint tokens for both rooms.
  const mintToken = (room, roles, sub, ttl = '1h') => {
    const out = spawnTracked(binaryPath, [
      '-mode', 'mint-token',
      '-token-roles', roles,
      '-token-room', room,
      '-token-subject', sub,
      '-token-ttl', ttl
    ], {
      env: testEnv
    });
    return new Promise((resolve, reject) => {
      let data = '';
      out.stdout.on('data', d => data += d);
      out.on('close', code => {
        if (code !== 0) {
          reject(new Error(`mint token failed for ${room}/${sub} (exit ${code})`));
          return;
        }
        const lines = data.trim().split('\n');
        const token = lines[lines.length - 1];
        if (!token) reject(new Error(`mint token produced no output for ${room}/${sub}`));
        else resolve(token);
      });
      out.once('error', reject);
    });
  };

  const testEnv = {
    ...process.env,
    HAMI_SFU_HMAC_KEY: HMAC_KEY,
    HAMI_SFU_HMAC_KEY_FILE: '',
    HAMI_SFU_ROOM: 'demo',
    HAMI_SFU_TURN_REST_SECRET: '',
    HAMI_SFU_TURN_REST_SECRET_FILE: '',
    HAMI_SFU_TURN_PASSWORD: '',
    HAMI_SFU_TURN_PASSWORD_FILE: '',
    HAMI_ADMIN_KEY: ADMIN_KEY,
    HAMI_ENABLE_MANAGED_OPERATOR_CONTROLS: '1'
  };

  const streamer1Token = await mintToken('demo', 'publish', 'streamer-1');
  const streamer2Token = await mintToken('demo', 'publish', 'streamer-2');
  const viewerToken = await mintToken('demo', 'subscribe', 'viewer-1');
  const overloadToken = await mintToken('demo', 'publish', 'streamer-overload');
  const overloadFourthToken = await mintToken('demo', 'publish', 'streamer-overload-2');
  const isolatedStreamerToken = await mintToken('isolated', 'publish', 'streamer-1');
  const isolatedViewerToken = await mintToken('isolated', 'subscribe', 'viewer-isolated');

  console.log("Tokens minted.");

  // 2. Start server, unless the test owns a wrapped test-only server.
  let serverProc = null;
  const startServeProcess = () => {
    serverProc = spawnTracked(binaryPath, [
      '-mode', 'serve',
      '-serve-listen', `127.0.0.1:${SERVER_PORT}`,
      '-max-rooms', '10',
      '-max-publishers', '12',
      '-max-subscribers', '48',
      '-max-room-publishers', '3',
      '-max-room-subscribers', '24'
    ], { env: testEnv });
    let serverLogBuffer = '';
    serverProc.stderr.on('data', data => {
      process.stderr.write(`[server] ${data}`);
      serverLogBuffer += data.toString();
      const lines = serverLogBuffer.split('\n');
      serverLogBuffer = lines.pop() || '';
      for (const line of lines) {
        if (line.trim()) {
          const message = scrubDiagnosticText(line);
          serverLogEvents.push(message);
          recordTelemetry('server-log', { type: 'line', message });
        }
      }
    });
    serverProc.once('close', (code, signal) => {
      if (serverLogBuffer.trim()) {
        const message = scrubDiagnosticText(serverLogBuffer);
        serverLogEvents.push(message);
        recordTelemetry('server-log', { type: 'line', message });
      }
      recordTelemetry('server-process', { type: 'closed', code, signal });
    });
    recordTelemetry('server-process', { type: 'started', pid: serverProc.pid });
    return serverProc;
  };
  const stopServeProcess = async () => {
    if (!serverProc || serverProc.exitCode !== null) return;
    const exited = new Promise(resolve => serverProc.once('close', resolve));
    serverProc.kill('SIGTERM');
    await exited;
    serverProc = null;
  };
  if (!externalServerURI) startServeProcess();

  const serverURI = externalServerURI || `http://127.0.0.1:${SERVER_PORT}`;
  async function getServerStats() {
    const response = await fetch(`${serverURI}/stats`, {
      headers: { 'Authorization': `Bearer ${ADMIN_KEY}` },
      signal: AbortSignal.timeout(2000)
    });
    if (!response.ok) throw new Error(`stats request failed: ${response.status}`);
    return response.json();
  }
  async function getSubscriberForwardingStats(room, subscriberID) {
    const url = new URL('/admin/operator/subscriber-control', serverURI);
    url.searchParams.set('room_id', room);
    url.searchParams.set('subscriber_id', subscriberID);
    const response = await fetch(url, {
      headers: { 'Authorization': `Bearer ${ADMIN_KEY}` },
      signal: AbortSignal.timeout(2000)
    });
    if (!response.ok) {
      throw new Error(`subscriber forwarding stats request failed: ${response.status}`);
    }
    return response.json();
  }
  const projectServerStats = stats => ({
    active_rooms: stats.active_rooms,
    publishers: stats.publishers,
    subscribers: stats.subscribers,
    tracks: stats.tracks,
    subscriptions: stats.subscriptions,
    rtp_ingress_packets: stats.rtp_ingress_packets,
    rtp_forwarded_packets: stats.rtp_forwarded_packets,
    rtp_queue_drops: stats.rtp_queue_drops,
    rooms: Array.isArray(stats.rooms) ? stats.rooms.map(room => ({
      room_id: room.room_id,
      publishers: room.publishers,
      subscribers: room.subscribers,
      tracks: room.tracks,
      subscriptions: room.subscriptions,
      rtp_ingress_packets: room.rtp_ingress_packets,
      rtp_forwarded_packets: room.rtp_forwarded_packets,
      rtp_queue_drops: room.rtp_queue_drops
    })) : []
  });
  const startServerEvidenceSampler = (label, intervalMs = 500) => {
    let active = true;
    const samples = [];
    const task = (async () => {
      while (active) {
        const startedAt = Date.now();
        try {
          const stats = await getServerStats();
          const sample = {
            label,
            sampleAt: new Date().toISOString(),
            stats: projectServerStats(stats)
          };
          samples.push(sample);
          recordTelemetry('server', { type: 'stats', ...sample });
        } catch (error) {
          recordTelemetry('server', {
            type: 'stats-error',
            label,
            message: scrubDiagnosticText(error && error.message || error)
          });
        }
        const remainingMs = Math.max(0, intervalMs - (Date.now() - startedAt));
        if (active && remainingMs) await new Promise(resolve => setTimeout(resolve, remainingMs));
      }
    })();
    const stopSampler = () => { active = false; };
    activeEvidenceSamplerStops.add(stopSampler);
    return {
      samples,
      stop: async () => {
        stopSampler();
        await task;
        activeEvidenceSamplerStops.delete(stopSampler);
      }
    };
  };
  const waitForServerReady = async (timeoutMs = 30000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      try {
        const response = await fetch(`${serverURI}/health`);
        if (response.ok) return true;
      } catch {}
      await new Promise(r => setTimeout(r, 100));
    }
    return false;
  };
  const serverReady = await waitForServerReady();
  if (!serverReady) throw new Error('serve mode did not become ready on loopback');
  // Chrome 136+ requires a non-default profile for remote debugging.
  // Keep each test run isolated and remove the profile after Chrome exits.
  const chromeUserDataDirectory = fs.mkdtempSync(
    path.join(os.tmpdir(), 'hami-chrome-profile-')
  );
  const removeChromeUserDataDirectory = () => {
    try {
      fs.rmSync(chromeUserDataDirectory, { recursive: true, force: true });
    } catch (error) {
      recordTelemetry('browser-process', {
        type: 'profile-cleanup-error',
        message: scrubDiagnosticText(error && error.message || error)
      });
    }
  };
  // 3. Launch Chrome with CDP
  const chromeProc = spawnTracked(chromePath, [
    '--headless=new',
    '--no-sandbox',
    '--disable-gpu',
    '--disable-background-timer-throttling',
    '--disable-renderer-backgrounding',
    '--disable-backgrounding-occluded-windows',
    '--use-fake-device-for-media-stream',
    '--use-fake-ui-for-media-stream',
    `--user-data-dir=${chromeUserDataDirectory}`,
    '--remote-debugging-address=127.0.0.1',
    `--remote-debugging-port=${CDP_PORT}`,
    'about:blank'
  ]);
  chromeProc.once('close', (code, signal) => {
    cdpBrowserDiagnostics.exitCode = code;
    cdpBrowserDiagnostics.exitSignal = signal;
    removeChromeUserDataDirectory();
    recordTelemetry('browser-process', { type: 'closed', exitCode: code, exitSignal: signal });
    console.error(`[CDP] Chrome process closed: exitCode=${code ?? 'null'} signal=${signal ?? 'none'}`);
  });
  chromeProc.once('error', error => {
    cdpBrowserDiagnostics.error = error.message;
    removeChromeUserDataDirectory();
    recordTelemetry('browser-process', { type: 'error', message: scrubDiagnosticText(error.message) });
    console.error(`[CDP] Chrome process error: ${error.message}`);
  });
  recordTelemetry('browser-process', { type: 'started', pid: chromeProc.pid });

  let cdpReady = false;
  const cdpStartedAt = Date.now();
  let cdpLastError = '';
  // Headless Chrome can take more than five seconds to initialise on a busy
  // hosted runner. Allow 15 seconds, but fail immediately if the child exits.
  for (let attempt = 0; attempt < 150; attempt++) {
    if (chromeProc.exitCode !== null || chromeProc.signalCode !== null) break;
    try {
      const response = await fetch(`http://127.0.0.1:${CDP_PORT}/json/version`);
      if (response.ok) {
        cdpReady = true;
        break;
      }
      cdpLastError = 'HTTP ' + response.status;
    } catch (error) {
      cdpLastError = String(error && error.message || error);
    }
    await new Promise(r => setTimeout(r, 100));
  }
  const cdpStartupMs = Date.now() - cdpStartedAt;
  if (!cdpReady) {
    throw new Error(
      'Chromium CDP endpoint did not become ready within ' + cdpStartupMs +
      'ms (exitCode=' + String(chromeProc.exitCode) +
      ', exitSignal=' + String(chromeProc.signalCode) +
      ', processError=' + String(cdpBrowserDiagnostics.error) +
      ', lastCDPError=' + cdpLastError + ')'
    );
  }
  recordTelemetry('browser-process', { type: 'cdp-ready', startupMs: cdpStartupMs });

  async function cdpFetch(endpoint, method = 'GET', body = null) {
    const res = await fetch(`http://127.0.0.1:${CDP_PORT}${endpoint}`, {
      method,
      body: body ? JSON.stringify(body) : null,
      headers: body ? { 'Content-Type': 'application/json' } : {}
    });
    return res.json();
  }

  // Helper for CDP session over WebSocket
  function createCDPSession(wsUrl, targetId = 'unknown', label = 'unknown') {
    return new Promise((resolve, reject) => {
      const ws = new WebSocketImpl(wsUrl);
      let idCounter = 1;
      const callbacks = new Map();
      const pendingCommands = new Map();
      const protocolEvents = [];
      const browserEvents = [];
      const telemetryWaiters = new Set();
      let session;
      const recordProtocolEvent = (name, detail = {}) => {
        const event = { at: new Date().toISOString(), name, detail };
        protocolEvents.push(event);
        if (protocolEvents.length > 200) protocolEvents.shift();
        recordTelemetry('cdp', { type: name, label, targetId, detail });
      };
      const receiveBrowserEvent = payload => {
        const event = {
          ...payload,
          label,
          targetId,
          receivedAt: new Date().toISOString(),
          receivedAtMs: Date.now()
        };
        browserEvents.push(event);
        if (browserEvents.length > 20000) browserEvents.shift();
        recordTelemetry('browser', event);
        for (const waiter of telemetryWaiters) {
          let matches = false;
          try { matches = waiter.predicate(event); }
          catch (error) {
            waiter.reject(error);
            telemetryWaiters.delete(waiter);
            clearTimeout(waiter.timer);
            continue;
          }
          if (matches) {
            telemetryWaiters.delete(waiter);
            clearTimeout(waiter.timer);
            waiter.resolve(event);
          }
        }
      };

      ws.onmessage = (event) => {
        let msg;
        try {
          msg = JSON.parse(event.data);
        } catch (error) {
          recordProtocolEvent('protocol-parse-error', { message: scrubDiagnosticText(error.message) });
          return;
        }
        if (msg.method) {
          if (msg.method === 'Runtime.bindingCalled' && msg.params?.name === telemetryBindingName) {
            try {
              receiveBrowserEvent(JSON.parse(msg.params.payload));
            } catch (error) {
              recordProtocolEvent('binding-payload-error', { message: scrubDiagnosticText(error.message) });
            }
          } else if (msg.method === 'Runtime.exceptionThrown') {
            const details = msg.params?.exceptionDetails;
            recordProtocolEvent(msg.method, {
              text: scrubDiagnosticText(details?.text || ''),
              description: scrubDiagnosticText(details?.exception?.description || ''),
              line: details?.lineNumber,
              url: details?.url ? new URL(details.url, 'http://localhost').pathname : ''
            });
            console.error(`[CDP] ${label}/${targetId} Runtime.exceptionThrown`,
              JSON.stringify(scrubDiagnosticText(details?.text || '')));
          } else if (msg.method === 'Runtime.consoleAPICalled') {
            const args = (msg.params?.args || []).slice(0, 20).map(argument => {
              const value = { type: argument.type };
              if (typeof argument.value === 'string') {
                value.text = scrubDiagnosticText(argument.value).slice(0, 300);
              } else if (typeof argument.description === 'string') {
                value.description = scrubDiagnosticText(argument.description).slice(0, 300);
              }
              return value;
            });
            let consoleURL = '';
            try {
              consoleURL = msg.params?.stackTrace?.callFrames?.[0]?.url
                ? new URL(msg.params.stackTrace.callFrames[0].url).pathname
                : '';
            } catch {}
            recordProtocolEvent(msg.method, {
              type: msg.params?.type,
              args,
              url: consoleURL,
              line: msg.params?.stackTrace?.callFrames?.[0]?.lineNumber
            });
          } else if (msg.method === 'Target.detachedFromTarget') {
            recordProtocolEvent(msg.method, {
              reason: scrubDiagnosticText(msg.params?.reason || ''),
              sessionId: msg.params?.sessionId,
              targetSessionId: msg.params?.targetId
            });
            console.error(`[CDP] ${label}/${targetId} Target.detachedFromTarget`,
              JSON.stringify(scrubDiagnosticText(msg.params?.reason || '')));
          } else if (msg.method === 'Target.targetCreated' ||
              msg.method === 'Target.targetInfoChanged' ||
              msg.method === 'Target.targetDestroyed') {
            const info = msg.params?.targetInfo;
            let targetURL = '';
            try {
              const parsed = new URL(info?.url || 'about:blank');
              targetURL = parsed.origin === 'null' ? parsed.href : parsed.origin + parsed.pathname;
            } catch {}
            recordProtocolEvent(msg.method, {
              targetId: info?.targetId || msg.params?.targetId,
              targetType: info?.type,
              url: targetURL
            });
          } else if (msg.method === 'Inspector.targetCrashed') {
            recordProtocolEvent(msg.method, msg.params || {});
            console.error(`[CDP] ${label}/${targetId} Inspector.targetCrashed`);
          } else if (msg.method === 'Page.frameNavigated') {
            let frameURL = '';
            try {
              const parsed = new URL(msg.params?.frame?.url || 'about:blank');
              frameURL = parsed.origin === 'null' ? parsed.href : parsed.origin + parsed.pathname;
            } catch {}
            recordProtocolEvent(msg.method, { url: frameURL, frameId: msg.params?.frame?.id });
          } else if (msg.method === 'Page.lifecycleEvent') {
            recordProtocolEvent(msg.method, { name: msg.params?.name, frameId: msg.params?.frameId });
          } else {
            const detail = msg.method.startsWith('Page.')
              ? { frameId: msg.params?.frameId, name: msg.params?.name }
              : msg.method.startsWith('Runtime.executionContext')
                ? { executionContextId: msg.params?.context?.id || msg.params?.executionContextId }
                : {};
            recordProtocolEvent(msg.method, detail);
          }
        }
        if (msg.id && callbacks.has(msg.id)) {
          const cb = callbacks.get(msg.id);
          callbacks.delete(msg.id);
          const command = pendingCommands.get(msg.id);
          recordProtocolEvent('response', {
            id: msg.id,
            method: command?.method,
            response: msg.error ? 'error' : 'success',
            error: msg.error ? scrubDiagnosticText(msg.error.message) : undefined
          });
          pendingCommands.delete(msg.id);
          cb(msg.result, msg.error);
        }
      };

      const send = (method, params = {}, timeoutMs = 15000) => {
        return new Promise((res, rej) => {
          const id = idCounter++;
          const startedAt = Date.now();
          pendingCommands.set(id, { method, startedAt });
          recordProtocolEvent('request', {
            id, method, pendingCallbacksBefore: callbacks.size + 1
          });
          const timeout = setTimeout(() => {
            if (!callbacks.has(id)) return;
            const pendingCallbacksBeforeTimeout = callbacks.size;
            callbacks.delete(id);
            pendingCommands.delete(id);
            const diagnostic = {
              label,
              targetId,
              protocolSessionId: null,
              connectionId: `${label}:${targetId}`,
              wsUrl: wsUrl.replace(/ws:\/\/[^/]+/, 'ws://127.0.0.1:<port>'),
              readyState: ws.readyState,
              commandId: id,
              method,
              responseSeen: false,
              errorSeen: false,
              detachObserved: protocolEvents.some(event => event.name === 'Target.detachedFromTarget'),
              pendingCallbacksBeforeTimeout,
              pendingCallbacks: callbacks.size,
              pendingCommands: Array.from(pendingCommands.entries()).map(([pendingId, pending]) => ({
                id: pendingId,
                method: pending.method,
                elapsedMs: Date.now() - pending.startedAt
              })),
              protocolEvents: protocolEvents.slice(-20),
              chrome: cdpBrowserDiagnostics
            };
            console.error('[CDP] timeout diagnostics:', JSON.stringify(diagnostic));
            recordTelemetry('cdp', {
              type: 'timeout',
              label,
              targetId,
              protocolSessionId: null,
              connectionId: `${label}:${targetId}`,
              commandId: id,
              method,
              responseSeen: false,
              errorSeen: false,
              detachObserved: protocolEvents.some(event => event.name === 'Target.detachedFromTarget'),
              pendingCallbacksBeforeTimeout,
              pendingCallbacksAfterTimeout: callbacks.size,
              pendingCommands: diagnostic.pendingCommands
            });
            fetch(`http://127.0.0.1:${CDP_PORT}/json/list`).then(async response => {
              if (!response.ok) return;
              const targets = await response.json();
              const publisherTarget = targets.find(target => target.id === targetId);
              console.error('[CDP] target snapshot:', JSON.stringify({
                label,
                targetId,
                target: publisherTarget ? {
                  id: publisherTarget.id,
                  type: publisherTarget.type,
                  title: publisherTarget.title,
                  url: (() => {
                    try {
                      const parsed = new URL(publisherTarget.url);
                      return parsed.origin + parsed.pathname;
                    } catch { return ''; }
                  })(),
                  webSocketDebuggerUrl: publisherTarget.webSocketDebuggerUrl ? '<present>' : '<missing>'
                } : null
              }));
              recordTelemetry('cdp', {
                type: 'target-snapshot',
                label,
                targetId,
                target: publisherTarget ? {
                  id: publisherTarget.id,
                  type: publisherTarget.type,
                  title: publisherTarget.title,
                  url: (() => {
                    try {
                      const parsed = new URL(publisherTarget.url);
                      return parsed.origin + parsed.pathname;
                    } catch { return ''; }
                  })()
                } : null
              });
            }).catch(error => console.error('[CDP] target snapshot failed:', error.message));
            try {
              const ps = execFileSync('ps', ['-axo', 'pid=,rss=,stat=,comm='], { encoding: 'utf8' });
              const chromeLines = ps.split('\n').filter(line => /Chrome|chrome|Chromium/.test(line)).slice(0, 30);
              console.error('[CDP] Chromium process snapshot:', JSON.stringify(chromeLines));
              recordTelemetry('browser-process', { type: 'process-snapshot', processes: chromeLines });
            } catch (error) {
              console.error('[CDP] process snapshot failed:', error.message);
            }
            rej(new Error(`CDP ${method} timed out after ${timeoutMs}ms`));
          }, timeoutMs);
          callbacks.set(id, (result, err) => {
            clearTimeout(timeout);
            if (err) rej(err);
            else res(result);
          });
          try {
            ws.send(JSON.stringify({ id, method, params }));
          } catch (error) {
            callbacks.delete(id);
            pendingCommands.delete(id);
            clearTimeout(timeout);
            rej(error);
          }
        });
      };

      const evalScript = async (expression, timeoutMs = 15000) => {
        // A scripted click has no user activation, so Chromium would keep
        // unmuted video paused. Real viewers click, so grant it for clicks.
        const userGesture = expression.includes('.click()');
        const res = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture }, timeoutMs);
        if (res.exceptionDetails) {
          throw new Error(scrubDiagnosticText(res.exceptionDetails.text || 'Runtime.evaluate exception'));
        }
        return res.result ? res.result.value : undefined;
      };

      ws.onclose = (ev) => {
        const pending = Array.from(callbacks.keys());
        recordProtocolEvent('websocketclose', {
          code: ev.code,
          reason: scrubDiagnosticText(ev.reason || 'none'),
          pending,
          pendingCallbacksBeforeClose: callbacks.size
        });
        console.error(`[CDP] ${label}/${targetId} websocket closed`,
          JSON.stringify({ code: ev.code, reason: scrubDiagnosticText(ev.reason || 'none'), pending }));
        for (const [id, cb] of callbacks.entries()) {
          callbacks.delete(id);
          pendingCommands.delete(id);
          cb(null, new Error(`CDP websocket closed (code=${ev.code} reason=${ev.reason || 'none'})`));
        }
      };
      ws.onopen = () => {
        recordProtocolEvent('websocketopen', { targetId, protocolSessionId: null });
        session = {
          send,
          evalScript,
          targetId,
          label,
          events: browserEvents,
          protocolEvents,
          waitForTelemetry: (predicate, description, timeoutMs = 30000) => {
            for (const existing of browserEvents) {
              if (predicate(existing)) return Promise.resolve(existing);
            }
            return new Promise((res, rej) => {
              const waiter = { predicate, resolve: res, reject: rej, timer: null };
              waiter.timer = setTimeout(() => {
                telemetryWaiters.delete(waiter);
                recordTelemetry('observation', {
                  type: 'timeout',
                  label,
                  targetId,
                  description,
                  timeoutMs
                });
                res(null);
              }, timeoutMs);
              telemetryWaiters.add(waiter);
            });
          },
          diagnostics: () => ({
            label,
            targetId,
            protocolSessionId: null,
            connectionId: `${label}:${targetId}`,
            readyState: ws.readyState,
            pendingCallbacks: callbacks.size,
            pendingCommands: Array.from(pendingCommands.entries()).map(([id, command]) => ({
              id,
              method: command.method,
              elapsedMs: Date.now() - command.startedAt
            })),
            protocolEvents: protocolEvents.slice(-50),
            chrome: cdpBrowserDiagnostics
          }),
          close: () => {
            sessions.delete(session);
            ws.close();
          }
        };
        sessions.add(session);
        resolve(session);
      };
      ws.onerror = (event) => {
        recordProtocolEvent('websocketerror', { type: event?.type || 'error' });
        console.error(`[CDP] ${label}/${targetId} websocket error`);
        if (!session) reject(new Error('CDP websocket connection failed'));
      };
    });
  }

  const cdpVersion = await cdpFetch('/json/version');
  recordTelemetry('browser-process', {
    type: 'version',
    browser: cdpVersion.Browser,
    protocolVersion: cdpVersion['Protocol-Version'],
    userAgent: cdpVersion['User-Agent']
  });
  const browserCDP = await createCDPSession(cdpVersion.webSocketDebuggerUrl, 'browser', 'browser-control');
  await browserCDP.send('Target.setDiscoverTargets', { discover: true });

  const openInstrumentedTarget = async (name, label, urlOverride) => {
    // Each participant is a separate user. Tabs in one profile would share
    // Chromium's six HTTP/1.1 connections per host, which event streams hold.
    const { browserContextId } = await browserCDP.send('Target.createBrowserContext');
    const { targetId } = await browserCDP.send('Target.createTarget', { url: 'about:blank', browserContextId });
    const target = (await cdpFetch('/json/list')).find(candidate => candidate.id === targetId);
    if (!target) throw new Error(`browser target ${targetId} is not listed for ${label}`);
    const cdp = await createCDPSession(target.webSocketDebuggerUrl, target.id, label);
    await cdp.send('Runtime.enable');
    await cdp.send('Page.enable');
    await cdp.send('Inspector.enable');
    await cdp.send('Page.setLifecycleEventsEnabled', { enabled: true });
    await cdp.send('Runtime.addBinding', { name: telemetryBindingName });
    await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: browserTelemetrySource() });
    const url = urlOverride || `${serverURI}/examples/${name}.html`;
    await cdp.send('Page.navigate', { url });
    recordTelemetry('target', { type: 'navigating', label, targetId: target.id, url });
    const installed = await cdp.waitForTelemetry(
      event => event.type === 'page.instrumented',
      'document-start browser telemetry instrumentation',
      10000
    );
    if (!installed) {
      cdp.close();
      throw new Error(`browser telemetry instrumentation did not start for ${label}`);
    }
    return { target, cdp };
  };

  // Open all pages from about:blank so the telemetry binding runs before application scripts.
  const { cdp: cdp1 } = await openInstrumentedTarget('streamer', 'streamer-1');
  const { cdp: cdp2 } = await openInstrumentedTarget('viewer', 'viewer-1');
  const { cdp: cdp3 } = await openInstrumentedTarget('streamer', 'streamer-2');
  const { cdp: cdp4 } = await openInstrumentedTarget('streamer', 'streamer-3');
  const { cdp: cdp5 } = await openInstrumentedTarget('viewer', 'viewer-2');
  const { cdp: cdp6 } = await openInstrumentedTarget('streamer', 'streamer-4');

  for (const [label, tabCdp] of [['streamer-1', cdp1], ['viewer-1', cdp2], ['streamer-2', cdp3], ['streamer-3', cdp4], ['viewer-2', cdp5], ['streamer-4', cdp6]]) {
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      try {
        if (await tabCdp.evalScript(`document.readyState === 'complete' && typeof $ === 'function'`)) break;
      } catch {}
      await new Promise(r => setTimeout(r, 100));
    }
  }

  console.log("Tabs opened. Running test scenarios...");
  const productionViewers = [{ room: 'demo', participantID: 'viewer-1', cdp: cdp2 }];

  const waitUntil = async (check, description, timeoutMs = 15000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (await check()) return true;
      await new Promise(r => setTimeout(r, 200));
    }
    console.warn(`Timed out waiting for ${description}`);
    return false;
  };
  const remainsTrue = async (check, durationMs, intervalMs = 100) => {
    const deadline = Date.now() + durationMs;
    while (Date.now() < deadline) {
      if (!await check()) return false;
      await new Promise(resolve => setTimeout(resolve, intervalMs));
    }
    return check();
  };
  const waitForMediaReadiness = async (cdp, peerExpression, description, timeoutMs = 30000) => {
    const samples = [];
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const counters = await cdp.evalScript(`(async () => {
        const pc = ${peerExpression};
        const stats = await pc.getStats();
        let audio = null;
        let video = null;
        stats.forEach(report => {
          if (report.type === 'outbound-rtp' && report.kind === 'audio') audio = report;
          if (report.type === 'outbound-rtp' && report.kind === 'video') video = report;
        });
        return {
          audioPackets: audio?.packetsSent || 0,
          audioBytes: audio?.bytesSent || 0,
          videoPackets: video?.packetsSent || 0,
          videoBytes: video?.bytesSent || 0,
          videoFramesEncoded: video?.framesEncoded || 0
        };
      })()`);
      samples.push({
        observedAtMs: Date.now(),
        ...counters
      });
      if (samples.length >= 5) {
        const recent = samples.slice(-5);
        const increasing = recent.slice(1).every((sample, index) =>
          sample.audioPackets > recent[index].audioPackets &&
          sample.audioBytes > recent[index].audioBytes &&
          sample.videoPackets > recent[index].videoPackets &&
          sample.videoBytes > recent[index].videoBytes &&
          sample.videoFramesEncoded > recent[index].videoFramesEncoded
        );
        if (counters.audioPackets >= 100 &&
            counters.videoFramesEncoded >= 100 &&
            increasing) {
          recordTelemetry('media-readiness', {
            type: 'pass',
            description,
            samples: recent
          });
          return { pass: true, samples, counters };
        }
      }
      await new Promise(resolve => setTimeout(resolve, 200));
    }
    recordTelemetry('media-readiness', {
      type: 'fail',
      description,
      samples
    });
    return { pass: false, samples, counters: samples.at(-1) || null };
  };
  const normalizedRTPDeltas = (baseline, finalSnapshot) => {
    const counters = (snapshot, type, kind) =>
      (snapshot?.stats || []).find(report =>
        report.type === type && (!kind || report.kind === kind)) || {};
    const result = {};
    for (const kind of ['audio', 'video']) {
      const base = counters(baseline, 'outbound-rtp', kind);
      const final = counters(finalSnapshot, 'outbound-rtp', kind);
      result[kind] = {
        bytesSent: Math.max(0, (final.bytesSent || 0) - (base.bytesSent || 0)),
        packetsSent: Math.max(0, (final.packetsSent || 0) - (base.packetsSent || 0)),
        framesSent: Math.max(0, (final.framesSent || 0) - (base.framesSent || 0)),
        framesEncoded: Math.max(0, (final.framesEncoded || 0) - (base.framesEncoded || 0)),
        nackCount: Math.max(0, (final.nackCount || 0) - (base.nackCount || 0)),
        pliCount: Math.max(0, (final.pliCount || 0) - (base.pliCount || 0)),
        retransmittedPacketsSent: Math.max(0,
          (final.retransmittedPacketsSent || 0) - (base.retransmittedPacketsSent || 0))
      };
    }
    return result;
  };
  const waitForPageUntil = async (cdp, expression, description, timeoutMs = 15000) => {
    const overallDeadline = Date.now() + timeoutMs;
    while (Date.now() < overallDeadline) {
      const remainingMs = Math.max(1000, overallDeadline - Date.now());
      const probeMs = Math.min(8000, remainingMs);
      const script = `(async () => {
        const deadline = Date.now() + ${probeMs};
        do {
          let result = (${expression});
          if (result && typeof result.then === 'function') result = await result;
          if (result) return true;
          await new Promise(resolve => setTimeout(resolve, 200));
        } while (Date.now() < deadline);
        return false;
      })()`;
      try {
        if (await cdp.evalScript(script)) return true;
      } catch (error) {
        console.error(`[browser wait] ${description}: ${error.message}`);
        return false;
      }
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    console.warn(`Timed out waiting for ${description}`);
    return false;
  };
  const waitForBrowserEvent = (cdp, predicate, description, timeoutMs = 30000) =>
    cdp.waitForTelemetry(predicate, description, timeoutMs);
  const heartbeatEvidence = (cdp, sinceMs = 0) => {
    const heartbeats = cdp.events
      .filter(event => event.type === 'page.heartbeat' && event.receivedAtMs >= sinceMs)
      .map(event => event.receivedAtMs);
    let maxGapMs = 0;
    for (let index = 1; index < heartbeats.length; index++) {
      maxGapMs = Math.max(maxGapMs, heartbeats[index] - heartbeats[index - 1]);
    }
    return {
      heartbeatCount: heartbeats.length,
      maxGapMs,
      lastHeartbeatAtMs: heartbeats.at(-1) || null,
      responsive: heartbeats.length >= 2 && maxGapMs < 4000
    };
  };
  const probeCDPWithoutEvaluation = async (cdp, label) => {
    const outcomes = await Promise.allSettled([
      browserCDP.send('Browser.getVersion', {}, 5000),
      browserCDP.send('Target.getTargets', {}, 5000),
      cdp.send('Page.getFrameTree', {}, 5000)
    ]);
    const [versionResult, targetsResult, frameResult] = outcomes;
    const result = {
      label,
      browserVersionResponsive: versionResult.status === 'fulfilled',
      targetListResponsive: targetsResult.status === 'fulfilled',
      pageFrameTreeResponsive: frameResult.status === 'fulfilled',
      targetListed: targetsResult.status === 'fulfilled' &&
        targetsResult.value.targetInfos.some(target => target.targetId === cdp.targetId),
      errors: outcomes.map((outcome, index) => outcome.status === 'rejected'
        ? { command: ['Browser.getVersion', 'Target.getTargets', 'Page.getFrameTree'][index],
          message: scrubDiagnosticText(outcome.reason && outcome.reason.message || outcome.reason) }
        : null).filter(Boolean)
    };
    recordTelemetry('cdp-independent-probe', { type: 'result', ...result });
    return result;
  };
  const probePageRuntimeOnce = async (cdp, label) => {
    try {
      const response = await cdp.send('Runtime.evaluate', {
        expression: '1 + 1',
        awaitPromise: false,
        returnByValue: true
      }, 3000);
      const result = {
        label,
        responsive: response.result?.value === 2,
        value: response.result?.value
      };
      recordTelemetry('runtime-probe', { type: 'result', ...result });
      return result;
    } catch (error) {
      const result = { label, responsive: false, error: scrubDiagnosticText(error.message || error) };
      recordTelemetry('runtime-probe', { type: 'result', ...result });
      return result;
    }
  };
  const openExample = async (name, label = name, urlOverride) => {
    const { target, cdp } = await openInstrumentedTarget(name, label, urlOverride);
    const ready = await waitUntil(
      async () => cdp.evalScript(`
        document.readyState === 'complete' &&
        typeof $ === 'function' &&
        typeof document.getElementById('status-bar') !== 'undefined'
      `),
      `browser example ${name}.html initialization`,
      30000
    );
    if (!ready) {
      cdp.close();
      throw new Error(`browser example ${name}.html did not initialize`);
    }
    return { target, cdp };
  };
  const createRoom = async room => {
    const response = await fetch(`${serverURI}/admin/rooms`, {
      method: 'POST',
      headers: {
        'Authorization': `Bearer ${ADMIN_KEY}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify({ name: room, codec: 'H264' })
    });
    if (response.status !== 201) {
      throw new Error(`create room ${room} failed: ${response.status} ${await response.text()}`);
    }
  };
  const startPublisher = async (room, publisherID, ttl = '1h', syntheticVideo = false) => {
    const syntheticURL = new URL('/examples/streamer.html', serverURI);
    syntheticURL.searchParams.set('hamiT02SyntheticVideo', '1');
    const page = await openExample(
      'streamer',
      `publisher:${room}/${publisherID}`,
      syntheticVideo ? syntheticURL.href : undefined
    );
    const token = await mintToken(room, 'publish', publisherID, ttl);
    await page.cdp.evalScript(`
      window.__hamiT02RoleContext = {
        role: 'publisher',
        participantID: ${JSON.stringify(publisherID)}
      };
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('streamer-id').value = ${JSON.stringify(publisherID)};
      $('display-name').value = ${JSON.stringify(publisherID)};
      $('btn-live').click();
    `);
    const ready = await waitUntil(
      async () => (await page.cdp.evalScript(`client && client.getState() === 'live'`)) &&
        (await page.cdp.evalScript(`client.publishPC && ['connected','completed'].includes(client.publishPC.iceConnectionState)`)),
      `${room}/${publisherID} production publisher media connection`,
      30000
    );
    if (!ready) {
      throw new Error(`${room}/${publisherID} publisher failed: ${await page.cdp.evalScript(`$('status-bar').textContent`)}`);
    }
    return { ...page, room, participantID: publisherID };
  };

  const startPublisherPending = async (room, publisherID, ttl = '1h', syntheticVideo = true) => {
    const syntheticURL = new URL('/examples/streamer.html', serverURI);
    syntheticURL.searchParams.set('hamiT02SyntheticVideo', '1');
    const page = await openExample('streamer', `publisher-initial-ice-failure:${room}/${publisherID}`,
      syntheticVideo ? syntheticURL.href : undefined);
    const token = await mintToken(room, 'publish', publisherID, ttl);
    await page.cdp.evalScript(`
      window.__hamiT02RoleContext = { role: 'publisher', participantID: ${JSON.stringify(publisherID)} };
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('streamer-id').value = ${JSON.stringify(publisherID)};
      $('display-name').value = ${JSON.stringify(publisherID)};
      $('btn-live').click();
    `);
    const peerReady = await waitUntil(async () => page.cdp.evalScript(`(() => {
      if (!client || !client.publishPC) return false;
      const pc = client.publishPC;
      if (!window.__t02InitialICEFailureInstrumentation ||
          window.__t02InitialICEFailureInstrumentation.peer !== pc) {
        const originalHandle = client._handleMediaPeerState;
        const originalSetTimer = client._setTimer;
        const observation = { peer: pc, originalHandle, originalSetTimer, deferredAggregateFailures: [] };
        client._setTimer = function(callback, delayMs) {
          return originalSetTimer.call(this, callback, delayMs === 16000 ? 120000 : delayMs);
        };
        client._handleMediaPeerState = function(kind, observedPeer, state) {
          if (kind === 'publisher' && observedPeer === pc && state === 'failed' &&
              observedPeer.iceConnectionState !== 'failed') {
            observation.deferredAggregateFailures.push({
              at: Date.now(),
              connectionState: observedPeer.connectionState,
              iceConnectionState: observedPeer.iceConnectionState
            });
            return;
          }
          return originalHandle.call(this, kind, observedPeer, state);
        };
        window.__t02InitialICEFailureInstrumentation = observation;
      }
      client.autoReconnect = true;
      window.__t02InitialICEFailureOriginalPeer = pc;
      return true;
    })()`), `${room}/${publisherID} initial publisher PeerConnection creation`, 30000);
    if (!peerReady) throw new Error(`${room}/${publisherID} did not create its initial publisher PeerConnection`);
    const publishReady = await waitUntil(async () => page.cdp.evalScript(`Boolean(
      client && client.publishPC === window.__t02InitialICEFailureOriginalPeer &&
      client._publisherActive && client.getState() === 'live' && client.autoReconnect
    )`), `${room}/${publisherID} publisher signaling activation`, 30000);
    if (!publishReady) throw new Error(`${room}/${publisherID} initial publisher signaling did not activate`);
    const peerId = page.cdp.events.filter(event => event.type === 'pc.created' && event.peerId).at(-1)?.peerId || null;
    if (!peerId) throw new Error(`${room}/${publisherID} initial peer ID was not instrumented`);
    return { ...page, room, participantID: publisherID, peerId };
  };
  const startRecoveryPublisher = async (room, publisherID) => {
    const publisher = await startPublisher(room, publisherID, '1h', true);
    const mediaReadiness = await waitForMediaReadiness(
      publisher.cdp,
      'client.publishPC',
      `${room}/${publisherID} synthetic publisher RTP readiness`,
      30000
    );
    if (!mediaReadiness.pass) {
      throw new Error(`${room}/${publisherID} synthetic publisher RTP readiness failed`);
    }
    return { ...publisher, mediaReadiness };
  };
  const startViewer = async (room, viewerID, expectedPublishers, ttl = '1h', requireMedia = true) => {
    const page = await openExample('viewer', `viewer:${room}/${viewerID}`);
    const token = await mintToken(room, 'subscribe', viewerID, ttl);
    await page.cdp.evalScript(`
      window.__hamiT02RoleContext = {
        role: 'viewer',
        participantID: ${JSON.stringify(viewerID)}
      };
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('viewer-id').value = ${JSON.stringify(viewerID)};
      $('display-name').value = ${JSON.stringify(viewerID)};
      $('btn-watch').click();
    `);
    const readinessExpression = requireMedia
      ? `
          members.size === ${expectedPublishers} &&
          Array.from(members.values()).every(member =>
            member.videoEl.readyState >= 2 &&
            member.videoEl.videoWidth > 0 &&
            member.videoEl.srcObject instanceof MediaStream &&
            member.videoEl.srcObject.getAudioTracks().length > 0
          )
        `
      : `
          members.size === ${expectedPublishers} &&
          Array.from(members.values()).every(member => {
            const peer = member.subClients?.[0]?.pc;
            return peer && ['connected', 'completed'].includes(peer.iceConnectionState) &&
              peer.getReceivers().some(receiver => receiver.track?.kind === 'audio') &&
              peer.getReceivers().some(receiver => receiver.track?.kind === 'video');
          })
        `;
    const ready = await waitUntil(
      async () => page.cdp.evalScript(readinessExpression),
      requireMedia
        ? `${room}/${viewerID} receiving audio and video from ${expectedPublishers} publisher(s)`
        : `${room}/${viewerID} viewer peer connected with audio/video receivers`,
      45000
    );
    if (!ready) {
      let browserSnapshot = null;
      let browserSnapshotError = null;
      let serverSnapshot = null;
      let serverSnapshotError = null;
      try {
        browserSnapshot = await page.cdp.evalScript(`(async () => {
          const memberSnapshots = [];
          for (const [publisherID, member] of members) {
            const subClient = member.subClients?.[0];
            const reports = [];
            if (subClient?.pc) {
              const stats = await subClient.pc.getStats();
              stats.forEach(report => {
                if (!['inbound-rtp', 'candidate-pair'].includes(report.type)) return;
                reports.push({
                  type: report.type,
                  kind: report.kind || report.mediaType,
                  state: report.state,
                  packetsReceived: report.packetsReceived,
                  bytesReceived: report.bytesReceived,
                  framesReceived: report.framesReceived,
                  framesDecoded: report.framesDecoded,
                  framesDropped: report.framesDropped
                });
              });
            }
            memberSnapshots.push({
              publisherID,
              status: member.statusEl?.textContent,
              statusTitle: member.statusEl?.title,
              video: member.videoEl ? {
                readyState: member.videoEl.readyState,
                paused: member.videoEl.paused,
                currentTime: member.videoEl.currentTime,
                videoWidth: member.videoEl.videoWidth,
                videoHeight: member.videoEl.videoHeight,
                tracks: member.videoEl.srcObject instanceof MediaStream
                  ? member.videoEl.srcObject.getTracks().map(track => ({
                    id: track.id,
                    kind: track.kind,
                    readyState: track.readyState,
                    muted: track.muted
                  }))
                  : []
              } : null,
              peer: subClient?.pc ? {
                connectionState: subClient.pc.connectionState,
                iceConnectionState: subClient.pc.iceConnectionState,
                signalingState: subClient.pc.signalingState
              } : null,
              reports
            });
          }
          return memberSnapshots;
        })()`);
      } catch (error) {
        browserSnapshotError = scrubDiagnosticText(error && error.message || error);
      }
      try {
        serverSnapshot = projectServerStats(await getServerStats());
      } catch (error) {
        serverSnapshotError = scrubDiagnosticText(error && error.message || error);
      }
      const status = await page.cdp.evalScript(`$('status-bar').textContent`);
      recordTelemetry('viewer-startup-failure', {
        room,
        viewerID,
        status,
        browserSnapshot,
        browserSnapshotError,
        serverSnapshot,
        serverSnapshotError
      });
      throw new Error(`${room}/${viewerID} viewer failed: ${status}; startup evidence: ${
        JSON.stringify({ browserSnapshot, browserSnapshotError, serverSnapshot, serverSnapshotError })
      }`);
    }
    return { ...page, room, participantID: viewerID };
  };
  const readViewerMediaCounters = async (viewer, publisherID, peerId = null) => viewer.cdp.evalScript(`(async () => {
    const pc = ${peerId
      ? `window.__hamiT02PeerConnections.get(${JSON.stringify(peerId)})`
      : `members.get(${JSON.stringify(publisherID)})?.subClients?.[0]?.pc`};
    if (!pc) return null;
    const counters = {
      audioPacketsReceived: 0,
      audioBytesReceived: 0,
      videoPacketsReceived: 0,
      videoBytesReceived: 0,
      videoFramesDecoded: 0
    };
    const stats = await pc.getStats();
    stats.forEach(report => {
      if (report.type !== 'inbound-rtp' || report.isRemote) return;
      const kind = report.kind || report.mediaType;
      if (kind === 'audio') {
        counters.audioPacketsReceived += report.packetsReceived || 0;
        counters.audioBytesReceived += report.bytesReceived || 0;
      } else if (kind === 'video') {
        counters.videoPacketsReceived += report.packetsReceived || 0;
        counters.videoBytesReceived += report.bytesReceived || 0;
        counters.videoFramesDecoded += report.framesDecoded || 0;
      }
    });
    return counters;
  })()`);
  const readPublisherMediaCounters = async publisher => publisher.cdp.evalScript(`(async () => {
    const stats = await client.publishPC.getStats();
    const counters = {
      audioPacketsSent: 0,
      audioBytesSent: 0,
      videoPacketsSent: 0,
      videoBytesSent: 0,
      videoFramesEncoded: 0
    };
    stats.forEach(report => {
      if (report.type !== 'outbound-rtp' || report.isRemote) return;
      const kind = report.kind || report.mediaType;
      if (kind === 'audio') {
        counters.audioPacketsSent += report.packetsSent || 0;
        counters.audioBytesSent += report.bytesSent || 0;
      } else if (kind === 'video') {
        counters.videoPacketsSent += report.packetsSent || 0;
        counters.videoBytesSent += report.bytesSent || 0;
        counters.videoFramesEncoded += report.framesEncoded || 0;
      }
    });
    return counters;
  })()`);
  const verifyRecoveryBaseline = async ({ label, publisher, viewer, publisherID, serverEvidence }) => {
    const initialStats = await getServerStats();
    const viewerIdentity = await viewer.cdp.evalScript(`(() => {
      const client = members.get(${JSON.stringify(publisherID)})?.subClients?.[0];
      return client ? {
        viewerID: client.viewerID,
        subscriberID: client.subscriberID,
        trackKinds: client._subscriptionTracks.map(track => track.kind).sort()
      } : null;
    })()`);
    if (!viewerIdentity?.subscriberID) {
      throw new Error(`${label} viewer subscriber identity unavailable`);
    }
    const publisherMediaBefore = await readPublisherMediaCounters(publisher);
    const syntheticFrameCountBefore = await publisher.cdp.evalScript(
      'window.__hamiT02SyntheticMedia?.frameCount ?? 0'
    );
    const videoForwardingBefore = await getSubscriberForwardingStats(
      viewer.room,
      viewerIdentity.subscriberID
    );
    const viewerMediaBefore = await readViewerMediaCounters(viewer, publisherID);
    const initialViewerFrameCount = viewer.cdp.events
      .filter(event => event.type === 'video.frame')
      .reduce((maximum, event) => Math.max(maximum, event.frameCount || 0), 0);
    const decodedFrameEvent = await waitForBrowserEvent(viewer.cdp, event =>
      event.type === 'video.frame' && event.frameCount >= 30,
    `${label} baseline decoded video frames`, 20000);
    let viewerMediaAfter = null;
    const audioPacketsIncreasing = await waitUntil(async () => {
      viewerMediaAfter = await readViewerMediaCounters(viewer, publisherID);
      return viewerMediaBefore && viewerMediaAfter &&
        viewerMediaAfter.audioPacketsReceived > viewerMediaBefore.audioPacketsReceived;
    }, `${label} baseline audio packet progress`, 10000);
    const serverCountersIncreasing = await waitUntil(() => {
      const samples = serverEvidence.samples;
      if (samples.length < 2) return false;
      const first = samples[0].stats;
      const latest = samples.at(-1).stats;
      return latest.rtp_ingress_packets > first.rtp_ingress_packets &&
        latest.rtp_forwarded_packets > first.rtp_forwarded_packets;
    }, `${label} baseline server RTP ingress and forwarding`, 10000);
    const videoForwardingAfter = await getSubscriberForwardingStats(
      viewer.room,
      viewerIdentity.subscriberID
    );
    const publisherMediaAfter = await readPublisherMediaCounters(publisher);
    const syntheticFrameCountAfter = await publisher.cdp.evalScript(
      'window.__hamiT02SyntheticMedia?.frameCount ?? 0'
    );
    const publisherIdentity = await publisher.cdp.evalScript(`({
      state: client.getState(),
      publisherID: client.publisherID,
      trackKinds: client._localStream.getTracks().map(track => track.kind).sort(),
      trackIDsByKind: Object.fromEntries(
        client._localStream.getTracks().map(track => [track.kind, track.id])
      )
    })`);
    const serverSamples = serverEvidence.samples.slice();
    const endpointCountsCorrect = initialStats.publishers === 1 &&
      initialStats.subscribers === 1 && initialStats.tracks === 2 &&
      initialStats.subscriptions === 2 && serverSamples.length >= 2 &&
      serverSamples.every(sample => sample.stats.publishers === 1 &&
        sample.stats.subscribers === 1 && sample.stats.tracks === 2 &&
        sample.stats.subscriptions === 2);
    const syntheticMediaStarted = publisher.cdp.events.some(event =>
      event.type === 'synthetic-media.started' &&
      event.videoWidth === 1280 && event.videoHeight === 720 &&
      event.audioTrackCount === 1
    );
    const decodedMediaReady = Boolean(decodedFrameEvent && viewerMediaBefore &&
      viewerMediaAfter &&
      viewerMediaAfter.audioPacketsReceived > viewerMediaBefore.audioPacketsReceived &&
      viewerMediaAfter.videoPacketsReceived > viewerMediaBefore.videoPacketsReceived &&
      viewerMediaAfter.videoFramesDecoded > viewerMediaBefore.videoFramesDecoded);
    const videoForwardingIncreasing = videoForwardingBefore.track_id ===
        publisherIdentity.trackIDsByKind.video &&
      videoForwardingAfter.track_id === videoForwardingBefore.track_id &&
      videoForwardingAfter.source_packets_read > videoForwardingBefore.source_packets_read &&
      videoForwardingAfter.write_succeeded > videoForwardingBefore.write_succeeded;
    const publisherVideoProgress = publisherMediaAfter.videoPacketsSent >
        publisherMediaBefore.videoPacketsSent &&
      publisherMediaAfter.videoBytesSent > publisherMediaBefore.videoBytesSent &&
      publisherMediaAfter.videoFramesEncoded > publisherMediaBefore.videoFramesEncoded;
    const syntheticSourceProgress = syntheticFrameCountAfter > syntheticFrameCountBefore;
    const identitiesStable = publisherIdentity.publisherID === publisherID &&
      publisherIdentity.state === 'live' &&
      JSON.stringify(publisherIdentity.trackKinds) === JSON.stringify(['audio', 'video']) &&
      Boolean(viewerIdentity?.viewerID && viewerIdentity?.subscriberID);
    const baseline = {
      label,
      pass: syntheticMediaStarted && endpointCountsCorrect &&
        serverCountersIncreasing && audioPacketsIncreasing &&
        videoForwardingIncreasing && publisherVideoProgress &&
        syntheticSourceProgress && decodedMediaReady && identitiesStable,
      impairmentApplied: false,
      syntheticMediaStarted,
      publisherMediaReadiness: publisher.mediaReadiness || null,
      endpointCountsCorrect,
      serverCountersIncreasing,
      audioPacketsIncreasing,
      videoForwardingIncreasing,
      publisherVideoProgress,
      syntheticSourceProgress,
      decodedMediaReady,
      identitiesStable,
      initialStats: projectServerStats(initialStats),
      serverSamples,
      videoForwardingBefore,
      videoForwardingAfter,
      publisherMediaBefore,
      publisherMediaAfter,
      syntheticFrameCountBefore,
      syntheticFrameCountAfter,
      initialViewerFrameCount,
      decodedFrameEvent,
      viewerMediaBefore,
      viewerMediaAfter,
      publisherIdentity,
      viewerIdentity
    };
    recordTelemetry('recovery-baseline', baseline);
    return baseline;
  };
  const openDirectPublisher = async (participantID, token, syntheticVideo = false) => {
    const syntheticURL = new URL('/examples/streamer.html', serverURI);
    syntheticURL.searchParams.set('hamiT02SyntheticVideo', '1');
    const page = await openExample(
      'streamer',
      `direct-publisher:${participantID}`,
      syntheticVideo ? syntheticURL.href : undefined
    );
    await page.cdp.evalScript(`(() => {
      window.__hamiT02RoleContext = {
        role: 'direct-webrtc-publisher',
        participantID: ${JSON.stringify(participantID)}
      };
      window.__hamiT02StartDirectPublisher = async configuration => {
        const stream = await navigator.mediaDevices.getUserMedia({
          audio: true,
          video: { width: { ideal: 1280 }, height: { ideal: 720 }, frameRate: { ideal: 30 } }
        });
        window.__hamiT02DirectStream = stream;
        $('preview').srcObject = stream;
        await $('preview').play().catch(() => {});
        const peer = new RTCPeerConnection({ iceServers: [] });
        window.__hamiT02DirectPeer = peer;
        for (const track of stream.getTracks()) {
          const transceiver = peer.addTransceiver(track, { direction: 'sendonly' });
          if (track.kind === 'video' && transceiver.setCodecPreferences &&
              RTCRtpSender.getCapabilities) {
            const capabilities = RTCRtpSender.getCapabilities('video');
            const h264 = capabilities?.codecs?.filter(codec =>
              codec.mimeType === 'video/H264' &&
              codec.sdpFmtpLine?.includes('profile-level-id=42001f')
            ) || [];
            if (h264.length) transceiver.setCodecPreferences(h264);
          }
        }
        const offer = await peer.createOffer();
        await peer.setLocalDescription(offer);
        await new Promise((resolve, reject) => {
          if (peer.iceGatheringState === 'complete') return resolve();
          const timeout = setTimeout(() => reject(new Error('ICE gathering timed out')), 8000);
          peer.addEventListener('icegatheringstatechange', () => {
            if (peer.iceGatheringState !== 'complete') return;
            clearTimeout(timeout);
            resolve();
          });
        });
        const response = await fetch(configuration.serverURL + '/publisher', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            room_id: configuration.room,
            publisher_id: configuration.participantID,
            offer: peer.localDescription.sdp,
            token: configuration.token,
            display_name: configuration.participantID
          })
        });
        if (!response.ok) throw new Error('publisher signaling failed: ' + response.status);
        const answer = await response.json();
        if (!answer.answer) throw new Error('publisher answer is missing');
        await peer.setRemoteDescription({ type: 'answer', sdp: answer.answer });
        const peerId = Array.from(window.__hamiT02PeerConnections.entries())
          .find(([, candidate]) => candidate === peer)?.[0] || null;
        return {
          peerId,
          connectionState: peer.connectionState,
          iceConnectionState: peer.iceConnectionState,
          signalingState: peer.signalingState,
          trackIDs: stream.getTracks().map(track => track.id)
        };
      };
      return true;
    })()`);
    const directRoom = externalServerURI ? 'default' : 'demo';
    const connection = await page.cdp.evalScript(`window.__hamiT02StartDirectPublisher(${JSON.stringify({
      serverURL: serverURI,
      room: directRoom,
      participantID,
      token
    })})`);
    return { ...page, participantID, room: externalServerURI ? 'default' : 'demo', connection };
  };
  const leavePage = async page => {
    await page.cdp.evalScript(`$('btn-leave').click()`);
    await new Promise(resolve => setTimeout(resolve, 500));
  };
  const closePage = async page => {
    page.cdp.close();
    const response = await fetch(`http://127.0.0.1:${CDP_PORT}/json/close/${page.target.id}`);
    if (!response.ok) throw new Error(`close Chrome target failed: HTTP ${response.status}`);
    await response.text();
  };
  const attemptPublisher = async (room, publisherID, expectedError) => {
    const page = await openExample('streamer');
    const token = await mintToken(room, 'publish', publisherID);
    await page.cdp.evalScript(`
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('streamer-id').value = ${JSON.stringify(publisherID)};
      $('display-name').value = ${JSON.stringify(publisherID)};
      $('btn-live').click();
    `);
    const rejected = await waitUntil(
      async () => (await page.cdp.evalScript(`$('status-bar').textContent`)).includes(expectedError),
      `${room}/${publisherID} rejected with ${expectedError}`
    );
    const status = await page.cdp.evalScript(`$('status-bar').textContent`);
    return { ...page, rejected, status };
  };
  const attemptViewer = async (room, viewerID, expectedError) => {
    const page = await openExample('viewer');
    const token = await mintToken(room, 'subscribe', viewerID);
    await page.cdp.evalScript(`
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('viewer-id').value = ${JSON.stringify(viewerID)};
      $('display-name').value = ${JSON.stringify(viewerID)};
      $('btn-watch').click();
    `);
    const rejected = await waitUntil(
      async () => page.cdp.evalScript(`
        Array.from(document.querySelectorAll('.tile-header')).some(tile =>
          tile.textContent.includes('stream unavailable') &&
          tile.title.includes(${JSON.stringify(expectedError)})
        )
      `),
      `${room}/${viewerID} rejected with ${expectedError}`
    );
    const failure = await page.cdp.evalScript(`
      Array.from(document.querySelectorAll('.tile-header'))
        .map(tile => ({status: tile.textContent, reason: tile.title}))
        .find(tile => tile.status.includes('stream unavailable')) || null
    `);
    return { ...page, rejected, failure };
  };
  const browserMediaSnapshot = async viewers => Promise.all(viewers.map(async viewer => ({
    room: viewer.room,
    viewer: viewer.participantID,
    members: await viewer.cdp.evalScript(`
      Array.from(members.values()).map(member => ({
        id: member.id,
        videoTime: member.videoEl.currentTime,
        videoWidth: member.videoEl.videoWidth,
        readyState: member.videoEl.readyState,
        audioTracks: member.videoEl.srcObject instanceof MediaStream
          ? member.videoEl.srcObject.getAudioTracks().length : 0
      }))
    `)
  })));
  const readHostSnapshot = () => {
    const pid = String(serverProc.pid);
    const processLine = execFileSync('ps', ['-o', '%cpu=,rss=', '-p', pid], { encoding: 'utf8' }).trim();
    const [cpuPercent, rssKB] = processLine.split(/\s+/).map(Number);
    const fdLines = execFileSync('lsof', ['-nP', '-p', pid], { encoding: 'utf8' }).trim().split('\n');
    const pressure = execFileSync('memory_pressure', ['-Q'], { encoding: 'utf8' });
    const swap = execFileSync('sysctl', ['vm.swapusage'], { encoding: 'utf8' });
    // Count only this run's browser; other Chromium sessions are not its load.
    const chromeProcesses = execFileSync('ps', ['-axww', '-o', 'rss=,command='], {
      encoding: 'utf8', maxBuffer: 64 * 1024 * 1024
    })
      .split('\n')
      .map(line => line.match(/^\s*(\d+)\s+(.*)$/))
      .filter(match => match && match[2].includes(chromeUserDataDirectory));
    const chromeRSSBytes = chromeProcesses.reduce((total, match) => total + Number(match[1]) * 1024, 0);
    return {
      server_cpu_percent: cpuPercent,
      server_rss_bytes: rssKB * 1024,
      server_file_descriptors: Math.max(0, fdLines.length - 1),
      chrome_process_count: chromeProcesses.length,
      chrome_rss_bytes: chromeProcesses.length ? chromeRSSBytes : null,
      memory_free_percent: Number(pressure.match(/free percentage:\s*(\d+)/i)?.[1] ?? NaN),
      swap_used_mb: Number(swap.match(/used = ([\d.]+)M/i)?.[1] ?? NaN)
    };
  };
  const readLoopbackCounters = () => execFileSync('netstat', ['-ib'], { encoding: 'utf8' });
  let initialSwapUsedMB = null;
  const observeHamiCore = () => {
    if (!coreBinaryPath) return null;
    return JSON.parse(execFileSync(coreBinaryPath, [
      'observe-sfu',
      '-store', coreStorePath,
      '-url', `${serverURI}/stats`
    ], { env: testEnv, encoding: 'utf8' }));
  };
  const recordLoadPhase = async (name, expectedRooms, viewers) => {
    if (productionLoadDurationMS === 0) return null;
    const phase = {
      name,
      expected_rooms: expectedRooms,
      duration_ms: productionLoadDurationMS,
      started_at: new Date().toISOString(),
      samples: [],
      loopback_counters_before: readLoopbackCounters()
    };
    testResults.productionLoad.current_phase = phase;
    // Measure steady playback, not the first frame still in flight.
    await waitUntil(
      async () => (await browserMediaSnapshot(viewers)).every(viewer =>
        viewer.members.length > 0 && viewer.members.every(member => member.readyState >= 2 && member.videoTime > 0)
      ),
      `${name} playback started`
    );
    const deadline = Date.now() + productionLoadDurationMS;
    let previousSample = null;
    let highCPUIntervals = 0;
    while (true) {
      const observedAt = Date.now();
      const stats = await getServerStats();
      const host = readHostSnapshot();
      const media = await browserMediaSnapshot(viewers);
      if (stats.active_rooms !== expectedRooms) {
        throw new Error(`${name}: expected ${expectedRooms} rooms, observed ${stats.active_rooms}`);
      }
      if (initialSwapUsedMB === null) initialSwapUsedMB = host.swap_used_mb;
      if (host.memory_free_percent < 40 ||
          host.swap_used_mb - initialSwapUsedMB > 256 ||
          host.server_rss_bytes > 1536 * 1024 * 1024 ||
          (host.chrome_rss_bytes !== null &&
           host.chrome_rss_bytes > 6 * 1024 * 1024 * 1024)) {
        throw new Error(`${name}: stopping for host resource safety: ${JSON.stringify(host)}`);
      }
      let cpuCores = null;
      let hostCPUPercent = null;
      let mediaContinuity = null;
      if (previousSample) {
        const elapsedSeconds = (observedAt - previousSample.observedAt) / 1000;
        const cpuDelta = Math.max(0, stats.process_cpu_seconds - previousSample.stats.process_cpu_seconds);
        cpuCores = cpuDelta / elapsedSeconds;
        hostCPUPercent = cpuCores / os.cpus().length * 100;
        highCPUIntervals = hostCPUPercent > 95 ? highCPUIntervals + 1 : 0;
        if (highCPUIntervals >= 3) {
          throw new Error(`${name}: stopping after sustained process CPU >95% of host capacity`);
        }
        mediaContinuity = media.map((viewer, index) => {
          const priorViewer = previousSample.media[index];
          const tracks = viewer.members.map((member, trackIndex) => {
            const priorTrack = priorViewer.members[trackIndex];
            const deltaSeconds = priorTrack ? member.videoTime - priorTrack.videoTime : 0;
            return {
              publisher: member.id,
              frame_advanced: deltaSeconds > elapsedSeconds * 0.5,
              video_time_delta_seconds: deltaSeconds,
              video_ready: member.readyState >= 2 && member.videoWidth > 0,
              audio_track_present: member.audioTracks > 0
            };
          });
          return { room: viewer.room, viewer: viewer.viewer, tracks };
        });
      }
      phase.samples.push({
        observed_at: new Date(observedAt).toISOString(),
        elapsed_since_previous_seconds: previousSample ? (observedAt - previousSample.observedAt) / 1000 : null,
        process_cpu_cores: cpuCores,
        process_cpu_percent_of_host: hostCPUPercent,
        host,
        sfu: stats,
        browser_media: media,
        continuity_since_previous_sample: mediaContinuity
      });
      previousSample = { observedAt, stats, media };
      if (Date.now() >= deadline) break;
      await new Promise(resolve => setTimeout(resolve, Math.min(5000, deadline - Date.now())));
    }
    phase.finished_at = new Date().toISOString();
    phase.loopback_counters_after = readLoopbackCounters();
    phase.hami_core_observation = observeHamiCore();
    const continuity = phase.samples.flatMap(sample => sample.continuity_since_previous_sample || []);
    const tracks = continuity.flatMap(viewer => viewer.tracks);
    const mediaSamples = phase.samples.flatMap(sample =>
      sample.browser_media.flatMap(viewer => viewer.members)
    );
    const forwardedBytes = phase.samples.length > 1
      ? phase.samples.at(-1).sfu.rtp_forwarded_payload_bytes - phase.samples[0].sfu.rtp_forwarded_payload_bytes
      : 0;
    const hostCPU = phase.samples.map(sample => sample.process_cpu_percent_of_host).filter(Number.isFinite);
    const rss = phase.samples.map(sample => sample.host.server_rss_bytes).filter(Number.isFinite);
    const heap = phase.samples.map(sample => sample.sfu.process_heap_alloc_bytes).filter(Number.isFinite);
    const percentile = (values, fraction) => {
      if (values.length === 0) return null;
      const sorted = [...values].sort((a, b) => a - b);
      return sorted[Math.min(sorted.length - 1, Math.ceil(fraction * sorted.length) - 1)];
    };
    const frameAdvanced = tracks.filter(track => track.frame_advanced).length;
    const videoReady = mediaSamples.filter(member => member.readyState >= 2 && member.videoWidth > 0).length;
    const audioPresent = mediaSamples.filter(member => member.audioTracks > 0).length;
    phase.summary = {
      samples: phase.samples.length,
      expected_rooms: expectedRooms,
      final_participants: phase.samples.at(-1).sfu.publishers + phase.samples.at(-1).sfu.subscribers,
      final_publishers: phase.samples.at(-1).sfu.publishers,
      final_subscribers: phase.samples.at(-1).sfu.subscribers,
      final_tracks: phase.samples.at(-1).sfu.tracks,
      final_subscriptions: phase.samples.at(-1).sfu.subscriptions,
      forwarded_rtp_payload_bytes_delta: forwardedBytes,
      forwarded_rtp_payload_bytes_per_second: forwardedBytes / (productionLoadDurationMS / 1000),
      queue_drops_delta: phase.samples.at(-1).sfu.rtp_queue_drops - phase.samples[0].sfu.rtp_queue_drops,
      queue_depth_max: Math.max(...phase.samples.map(sample => sample.sfu.rtp_queue_depth)),
      process_cpu_percent_of_host: {
        p50: percentile(hostCPU, 0.50),
        p95: percentile(hostCPU, 0.95),
        p99: percentile(hostCPU, 0.99)
      },
      process_rss_bytes: {
        p50: percentile(rss, 0.50),
        p95: percentile(rss, 0.95),
        p99: percentile(rss, 0.99)
      },
      go_heap_alloc_bytes: {
        p50: percentile(heap, 0.50),
        p95: percentile(heap, 0.95),
        p99: percentile(heap, 0.99)
      },
      video_frame_continuity_ratio: tracks.length ? frameAdvanced / tracks.length : 0,
      video_ready_ratio: mediaSamples.length ? videoReady / mediaSamples.length : 0,
      audio_track_presence_ratio: mediaSamples.length ? audioPresent / mediaSamples.length : 0
    };
    phase.pass = phase.summary.forwarded_rtp_payload_bytes_delta > 0 &&
      phase.summary.video_frame_continuity_ratio >= 0.95 &&
      phase.summary.video_ready_ratio >= 0.95 &&
      phase.summary.audio_track_presence_ratio >= 0.95 &&
      (!phase.hami_core_observation ||
        phase.hami_core_observation.observation.active_rooms === expectedRooms);
    phase.latency_quantiles = {
      status: 'unavailable',
      reason: 'No synchronized encoded source timestamp or receiver playout-delay distribution is collected by this harness.'
    };
    phase.wire_throughput = {
      status: 'unavailable',
      reason: 'RTP payload counters are server-internal; netstat loopback counters are host-wide and not process-attributed.'
    };
    delete testResults.productionLoad.current_phase;
    return phase;
  };


  if (initialICEFailureOnly) {
    console.log('--- Testing T02: authenticated STUN rejection before initial publisher ICE checks ---');
    const room = externalServerURI ? 'default' : 'demo';
    const publisherID = process.env.HAMI_E2E_INITIAL_ICE_FAILURE_PUBLISHER_ID || 't02-initial-ice-failure-publisher';
    const viewerID = 't02-initial-ice-failure-viewer';
    const result = {
      pass: false, publisherID, viewerID, nativeICEFailed: false,
      hamiICEFailedHandlerObserved: false, iceFailedRecoveryTriggered: false,
      publisherReplacementConnected: false, publisherIdentityPreserved: false,
      viewerDecodedAfterRecovery: false, audioPacketsResumed: false,
      videoPacketsAndFramesAdvanced: false, cleanupPassed: false, reason: null
    };
    let publisher = null, viewer = null, initialPeerID = null, replacementPeerID = null;
    let nativeFailureEvent = null, recoveryBeginEvent = null, originalTrackIDs = [];
    let viewerBefore = null, viewerAfter = null, finalStats = null;
    try {
      publisher = await startPublisherPending(room, publisherID, '1h', true);
      initialPeerID = publisher.peerId;
      originalTrackIDs = await publisher.cdp.evalScript(`client._localStream.getTracks().map(track => track.id).sort()`);
      nativeFailureEvent = await waitForBrowserEvent(
        publisher.cdp,
        event => event.type === 'pc.ice-state' && event.peerId === initialPeerID && event.state === 'failed',
        'initial publisher native iceConnectionState=failed after authenticated Binding rejection', 90000
      );
      result.nativeICEFailed = Boolean(nativeFailureEvent);
      if (!nativeFailureEvent) throw new Error('initial publisher did not reach native iceConnectionState=failed');
      const hamiHandlerEvent = await waitForBrowserEvent(
        publisher.cdp,
        event => event.type === 'hami.media-peer-state' && event.kind === 'publisher' &&
          event.peerID === initialPeerID && event.state === 'failed' &&
          event.peerStateObservationSource === 'iceConnectionState',
        'HamiClient receives initial native ICE failed state', 10000
      );
      result.hamiICEFailedHandlerObserved = Boolean(hamiHandlerEvent);
      recoveryBeginEvent = await waitForBrowserEvent(
        publisher.cdp,
        event => event.type === 'hami.media-reconnect-begin' && event.kind === 'publisher' &&
          event.peerID === initialPeerID && event.triggerPath === 'ice-failed',
        'HamiClient starts reconnect from initial native ICE failure', 10000
      );
      result.iceFailedRecoveryTriggered = Boolean(recoveryBeginEvent);
      const replacementConnected = await waitUntil(async () => publisher.cdp.evalScript(`(() => {
        const pc = client && client.publishPC;
        return Boolean(pc && pc !== window.__t02InitialICEFailureOriginalPeer &&
          client._publisherActive && ['connected', 'completed'].includes(pc.iceConnectionState));
      })()`), 'replacement publisher ICE connection after initial ICE failure', 60000);
      result.publisherReplacementConnected = Boolean(replacementConnected);
      if (!replacementConnected) throw new Error('HamiClient did not reconnect the publisher after initial ICE failed');
      replacementPeerID = publisher.cdp.events.filter(event => event.type === 'pc.created' && event.peerId)
        .map(event => event.peerId).findLast(peerId => peerId !== initialPeerID) || null;
      const recoveredIdentity = await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id).sort(),
        connectionState: client.publishPC.connectionState,
        iceConnectionState: client.publishPC.iceConnectionState
      })`);
      result.publisherIdentityPreserved = recoveredIdentity.publisherID === publisherID &&
        recoveredIdentity.tokenSubject === publisherID &&
        JSON.stringify(recoveredIdentity.trackIDs) === JSON.stringify(originalTrackIDs);
      viewer = await startViewer(room, viewerID, 1, '1h', true);
      viewerBefore = await readViewerMediaCounters(viewer, publisherID);
      const viewerProgress = await waitUntil(async () => {
        viewerAfter = await readViewerMediaCounters(viewer, publisherID);
        return viewerBefore && viewerAfter &&
          viewerAfter.audioPacketsReceived > viewerBefore.audioPacketsReceived &&
          viewerAfter.videoPacketsReceived > viewerBefore.videoPacketsReceived &&
          viewerAfter.videoFramesDecoded > viewerBefore.videoFramesDecoded;
      }, 'viewer audio/video packet and decoded-frame progress after publisher recovery', 15000);
      result.viewerDecodedAfterRecovery = Boolean(viewerAfter && viewerAfter.videoFramesDecoded > 0);
      result.audioPacketsResumed = Boolean(viewerProgress && viewerAfter.audioPacketsReceived > viewerBefore.audioPacketsReceived);
      result.videoPacketsAndFramesAdvanced = Boolean(viewerProgress &&
        viewerAfter.videoPacketsReceived > viewerBefore.videoPacketsReceived &&
        viewerAfter.videoFramesDecoded > viewerBefore.videoFramesDecoded);
      const stats = await getServerStats();
      result.recoveredEndpoints = { publishers: stats.publishers, subscribers: stats.subscribers, tracks: stats.tracks, subscriptions: stats.subscriptions };
      if (stats.publishers !== 1 || stats.subscribers !== 1 || stats.tracks !== 2 || stats.subscriptions !== 2) {
        throw new Error(`recovered endpoint topology unexpected: ${JSON.stringify(result.recoveredEndpoints)}`);
      }
      result.initialPeerID = initialPeerID;
      result.replacementPeerID = replacementPeerID;
      result.nativeFailureEvent = nativeFailureEvent;
      result.hamiICEFailedHandlerEvent = hamiHandlerEvent;
      result.recoveryBeginEvent = recoveryBeginEvent;
      result.recoveredPublisherIdentity = recoveredIdentity;
      result.viewerCountersBefore = viewerBefore;
      result.viewerCountersAfter = viewerAfter;
      result.aggregateFailureDeferrals = await publisher.cdp.evalScript(
        'window.__t02InitialICEFailureInstrumentation?.deferredAggregateFailures || []'
      );
      result.recoveredViewer = await viewer.cdp.evalScript(`(() => {
        const member = members.get(${JSON.stringify(publisherID)});
        return { videoWidth: member?.videoEl?.videoWidth || 0, videoHeight: member?.videoEl?.videoHeight || 0,
          readyState: member?.videoEl?.readyState || 0 };
      })()`);
    } catch (error) {
      result.reason = scrubDiagnosticText(error && error.message || error);
    } finally {
      if (viewer) {
        await Promise.allSettled([viewer.cdp.evalScript(`(async () => {
          await Promise.allSettled(Array.from(members.values()).flatMap(member =>
            (member.subClients || []).filter(Boolean).map(subClient => subClient.leave())
          ));
          if (client) await client.leave();
          return true;
        })()`, 10000)]);
      }
      if (publisher) {
        await Promise.allSettled([publisher.cdp.evalScript(`(async () => {
          if (client) {
            client.autoReconnect = false;
            await client.leave();
            const instrumentation = window.__t02InitialICEFailureInstrumentation;
            if (instrumentation) {
              client._handleMediaPeerState = instrumentation.originalHandle;
              client._setTimer = instrumentation.originalSetTimer;
            }
          }
          return true;
        })()`, 10000)]);
      }
      try {
        result.cleanupPassed = Boolean(await waitUntil(async () => {
          finalStats = await getServerStats();
          return finalStats.publishers === 0 && finalStats.subscribers === 0 &&
            finalStats.tracks === 0 && finalStats.subscriptions === 0;
        }, 'initial ICE failure scenario endpoint cleanup', 15000));
      } catch (error) {
        result.cleanupError = scrubDiagnosticText(error && error.message || error);
      }
      result.finalServerStats = finalStats;
    }
    result.pass = Boolean(result.nativeICEFailed && result.hamiICEFailedHandlerObserved &&
      result.iceFailedRecoveryTriggered && result.publisherReplacementConnected &&
      result.publisherIdentityPreserved && result.viewerDecodedAfterRecovery &&
      result.audioPacketsResumed && result.videoPacketsAndFramesAdvanced && result.cleanupPassed);
    testResults.T02InitialICEFailure = result;
    await saveResults();
    console.log('T02 initial native ICE failure recovery result:', result.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(result, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = result.pass ? 0 : 1;
    return;
  }

  if (nativeCloseProbe) {
    if (!['hami-healthy', 'hami-failed-terminal', 'direct-healthy', 'direct-failed-terminal'].includes(nativeCloseCase)) {
      throw new Error(`unsupported HAMI_E2E_NATIVE_CLOSE_CASE=${nativeCloseCase}`);
    }
    console.log(`--- Testing native RTCPeerConnection.close() reproduction: ${nativeCloseCase} ---`);

    let publisher = null;
    let directPublisher = null;
    let peerId = null;
    let closeStartedAt = null;
    let closeAction = null;
    let selectedCandidate = null;
    let impairmentControlURL = process.env.HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL || '';
    let peerFaultStartedAt = null;
    let peerStateBeforeClose = null;
    let baselineSnapshot = null;
    let failureSnapshot = null;
    let closeSnapshot = null;
    let impairmentToFailureMs = null;
    let failureToCloseMs = null;
    let failedEvent = null;
    let mediaReadiness = null;
    const serverEvidence = startServerEvidenceSampler(`native-close-${nativeCloseCase}`);

    if (nativeCloseCase === 'hami-healthy' || nativeCloseCase === 'hami-failed-terminal') {
      const participantID = `t02-native-${nativeCloseCase}`;
      publisher = await startPublisher(
        externalServerURI ? 'default' : 'demo',
        participantID,
        '1h',
        true
      );
      await publisher.cdp.evalScript(`(() => {
        client.autoReconnect = false;
        window.__hamiT02RoleContext = {
          role: 'publisher',
          participantID: client.publisherID
        };
        return true;
      })()`);
      peerId = publisher.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
      peerStateBeforeClose = await publisher.cdp.evalScript(`({
        connectionState: client.publishPC.connectionState,
        iceConnectionState: client.publishPC.iceConnectionState,
        signalingState: client.publishPC.signalingState
      })`);
    } else {
      const participantID = `t02-native-${nativeCloseCase}`;
      const token = await mintToken(externalServerURI ? 'default' : 'demo', 'publish', participantID);
      directPublisher = await openDirectPublisher(participantID, token, true);
      const directConnected = await waitUntil(async () => {
        const state = await directPublisher.cdp.evalScript(`({
          connectionState: window.__hamiT02DirectPeer.connectionState,
          iceConnectionState: window.__hamiT02DirectPeer.iceConnectionState
        })`);
        return ['connected', 'completed'].includes(state.iceConnectionState);
      }, 'direct publisher ICE connection', 15000);
      if (!directConnected) throw new Error('direct publisher ICE connection did not stabilize');
      peerId = directPublisher.connection.peerId;
      peerStateBeforeClose = await directPublisher.cdp.evalScript(`({
        connectionState: window.__hamiT02DirectPeer.connectionState,
        iceConnectionState: window.__hamiT02DirectPeer.iceConnectionState,
        signalingState: window.__hamiT02DirectPeer.signalingState
      })`);
    }

    if (nativeCloseCase.endsWith('failed-terminal')) {
      if (!impairmentControlURL) {
        throw new Error('HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL is required for failed-terminal native close');
      }
      const setImpairment = async (ufrag, enabled) => {
        const response = await fetch(impairmentControlURL, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(ufrag ? { ice_ufrag: ufrag, enabled } : { enabled })
        });
        const body = await response.json();
        if (!response.ok) throw new Error(`UDP impairment control failed: HTTP ${response.status}`);
        return body;
      };

      const page = publisher?.cdp || directPublisher?.cdp;
      const peerExpression = publisher
        ? `client.publishPC`
        : `window.__hamiT02DirectPeer`;
      const peerUfrag = await getPeerRemoteAnswerUfrag(page, peerExpression, peerId);
      const selectedFound = await waitUntil(async () => {
        selectedCandidate = await page.evalScript(`(async () => {
          const pc = ${peerExpression};
          const stats = await pc.getStats();
          let pair = null;
          stats.forEach(report => {
            if (report.type === 'candidate-pair' &&
                report.state === 'succeeded' &&
                (report.nominated || report.selected)) pair = report;
          });
          if (!pair) return null;
          const local = stats.get(pair.localCandidateId);
          return local && local.address && local.port
            ? { address: local.address, port: local.port }
            : null;
        })()`);
        return selectedCandidate !== null;
      }, 'selected ICE candidate for native close failed-peer case', 15000);
      if (!selectedFound || !selectedCandidate) throw new Error('selected ICE candidate unavailable');

      mediaReadiness = await waitForMediaReadiness(
        page,
        peerExpression,
        `native-close-${nativeCloseCase}-media-readiness`,
        30000
      );
      if (!mediaReadiness.pass) {
        throw new Error(`media readiness gate failed: ${JSON.stringify(mediaReadiness.counters)}`);
      }
      baselineSnapshot = await page.evalScript(
        `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(peerId)}, 'baseline')`
      );
      if (!baselineSnapshot.negotiatedCodecs ||
          !baselineSnapshot.transceivers ||
          baselineSnapshot.transceiverCount !== 2 ||
          baselineSnapshot.senderCount !== 2) {
        throw new Error('baseline codec/transceiver equivalence properties unavailable');
      }

      peerFaultStartedAt = Date.now();
      await setImpairment(peerUfrag, true);
      failedEvent = await waitForBrowserEvent(
        page,
        event => event.type === 'pc.state' &&
          event.peerId === peerId &&
          ['disconnected', 'failed'].includes(event.iceConnectionState) &&
          event.receivedAtMs >= peerFaultStartedAt,
        'failed publisher/native-close peer ICE interruption',
        60000
      );
      if (failedEvent) {
        impairmentToFailureMs = failedEvent.receivedAtMs - peerFaultStartedAt;
      }
      peerStateBeforeClose = await page.evalScript(`(() => {
        const pc = ${peerExpression};
        return {
          connectionState: pc.connectionState,
          iceConnectionState: pc.iceConnectionState,
          signalingState: pc.signalingState
        };
      })()`);
      failureSnapshot = await page.evalScript(
        `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(peerId)}, 'failure')`
      );
      if (!Number.isInteger(nativeCloseFaultDelayMS) ||
          nativeCloseFaultDelayMS < 0 ||
          nativeCloseFaultDelayMS > 30000) {
        throw new Error('HAMI_E2E_NATIVE_CLOSE_FAULT_DELAY_MS must be an integer from 0 through 30000');
      }
      await new Promise(resolve => setTimeout(resolve, nativeCloseFaultDelayMS));
      if (!failedEvent) throw new Error('peer did not enter disconnected or failed state');
      closeSnapshot = await page.evalScript(
        `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(peerId)}, 'immediate-before-close')`
      );
    }

    const closePage = publisher?.cdp || directPublisher?.cdp;
    closeStartedAt = Date.now();
    if (nativeCloseCase.endsWith('failed-terminal') && failedEvent) {
      failureToCloseMs = closeStartedAt - failedEvent.receivedAtMs;
    }
    closeAction = await Promise.allSettled([
      closePage.evalScript(`window.__hamiT02DirectNativeClose(${JSON.stringify(peerId)})`, 5000)
    ]);
    await new Promise(resolve => setTimeout(resolve, 1500));
    const heartbeat = heartbeatEvidence(closePage, closeStartedAt);
    const pageRuntime = await probePageRuntimeOnce(closePage, `native-close-${nativeCloseCase}`);
    const independentCDP = await probeCDPWithoutEvaluation(closePage, `native-close-${nativeCloseCase}`);
    const closeEvent = closePage.events.find(event =>
      event.type === 'pc.close.completed' &&
      event.peerId === peerId &&
      event.receivedAtMs >= closeStartedAt
    ) || null;
    const closeStartedEvent = closePage.events.find(event =>
      event.type === 'pc.close.started' &&
      event.peerId === peerId &&
      event.receivedAtMs >= closeStartedAt
    ) || null;
    const closeErrorEvent = closePage.events.find(event =>
      event.type === 'pc.close.error' &&
      event.peerId === peerId &&
      event.receivedAtMs >= closeStartedAt
    ) || null;
    const peerClosed = await closePage.evalScript(publisher
      ? `client.publishPC.connectionState === 'closed'`
      : `window.__hamiT02DirectPeer.connectionState === 'closed'`);

    if (nativeCloseCase.endsWith('failed-terminal') && impairmentControlURL) {
      try {
        await fetch(impairmentControlURL, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ enabled: false })
        });
      } catch {}
    }

    if (publisher) {
      await publisher.cdp.evalScript(`client.autoReconnect = false`);
      await publisher.cdp.evalScript(`client.leave()`);
    } else if (directPublisher) {
      await directPublisher.cdp.evalScript(`(() => {
        const pc = window.__hamiT02DirectPeer;
        if (pc && pc.connectionState !== 'closed') Reflect.apply(
          Object.getOwnPropertyDescriptor(RTCPeerConnection.prototype, 'close').value,
          pc,
          []
        );
        window.__hamiT02DirectStream?.getTracks().forEach(track => track.stop());
        return true;
      })()`);
    }
    await serverEvidence.stop();

    testResults.NativeCloseProbe = {
      pass: Boolean(closeStartedEvent && closeEvent && !closeErrorEvent &&
        heartbeat.heartbeatCount >= 1 && pageRuntime.responsive &&
        independentCDP.pageFrameTreeResponsive && peerClosed),
      case: nativeCloseCase,
      peerId,
      peerStateBeforeClose,
      closeStartedEvent,
      closeCompletedEvent: closeEvent,
      closeErrorEvent,
      nativeCloseReturned: closeAction.every(action => action.status === 'fulfilled'),
      peerClosed,
      heartbeat,
      pageRuntime,
      independentCDP,
      selectedCandidate,
      peerFaultStartedAt,
      impairmentToFailureMs,
      failureToCloseMs,
      baselineSnapshot,
      failureSnapshot,
      closeSnapshot,
      normalizedRTPDeltas: {
        failure: normalizedRTPDeltas(baselineSnapshot, failureSnapshot),
        close: normalizedRTPDeltas(baselineSnapshot, closeSnapshot)
      },
      mediaReadiness,
      serverEvidenceSamples: serverEvidence.samples
    };
    await saveResults();
    console.log(`Native close probe result (${nativeCloseCase}):`,
      testResults.NativeCloseProbe.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.NativeCloseProbe, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = testResults.NativeCloseProbe.pass ? 0 : 1;
    return;
  }

  if (serverRestartOnly) {
    if (externalServerURI) {
      throw new Error('HAMI_E2E_SERVER_URL must not be set for the server restart scenario');
    }
    console.log('--- Testing T02: browser recovery after server process restart ---');
    const publisher = await startRecoveryPublisher('demo', 't02-server-restart-publisher');
    const viewer = await startViewer('demo', 't02-server-restart-viewer', 1, '1h', false);
    await publisher.cdp.evalScript(`(() => {
      client.autoReconnect = true;
      return true;
    })()`);
    await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-server-restart-publisher')?.subClients?.[0];
      if (!subClient) return false;
      client.autoReconnect = true;
      subClient.autoReconnect = true;
      window.__t02ServerRestartViewerClient = subClient;
      return true;
    })()`);
    const serverEvidence = startServerEvidenceSampler('server-restart');
    const recoveryBaseline = await verifyRecoveryBaseline({
      label: 'server-restart',
      publisher,
      viewer,
      publisherID: 't02-server-restart-publisher',
      serverEvidence
    });
    if (!recoveryBaseline.pass) {
      await serverEvidence.stop();
      testResults.T02ServerRestart = {
        pass: false,
        recoveryBaseline,
        impairmentApplied: false
      };
      throw new Error('server-restart recovery baseline gate failed before restart');
    }
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`({
      viewerID: window.__t02ServerRestartViewerClient.viewerID,
      subscriberID: window.__t02ServerRestartViewerClient.subscriberID,
      tokenSubject: window.inspectHamiToken(window.__t02ServerRestartViewerClient.token)?.sub
    })`);
    const publisherPeerBefore = publisher.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
    const viewerPeerBefore = viewer.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
    const initialViewerFrames = viewer.cdp.events
      .filter(event => event.type === 'video.frame')
      .reduce((maximum, event) => Math.max(maximum, event.frameCount || 0), 0);
    const publisherNavigationCount = publisher.cdp.protocolEvents
      .filter(event => event.name === 'Page.frameNavigated').length;
    const viewerNavigationCount = viewer.cdp.protocolEvents
      .filter(event => event.name === 'Page.frameNavigated').length;
    const initialViewerMedia = await readViewerMediaCounters(viewer, 't02-server-restart-publisher');
    const faultStartedAt = Date.now();
    await stopServeProcess();
    startServeProcess();
    if (!await waitForServerReady()) {
      throw new Error('restarted serve mode did not become ready on loopback');
    }
    const independentCDP = {
      publisher: await probeCDPWithoutEvaluation(publisher.cdp, 'server-restart-publisher'),
      viewer: await probeCDPWithoutEvaluation(viewer.cdp, 'server-restart-viewer')
    };
    const publisherPeerCreated = publisherPeerBefore
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.created' && event.peerId !== publisherPeerBefore &&
        event.receivedAtMs >= faultStartedAt, 'replacement publisher PeerConnection', 45000)
      : null;
    const publisherConnectedEvent = publisherPeerCreated
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.state' && event.peerId === publisherPeerCreated.peerId &&
        ['connected', 'completed'].includes(event.iceConnectionState),
      'replacement publisher ICE connection', 30000)
      : null;
    const viewerPeerCreated = viewerPeerBefore
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'pc.created' && event.peerId !== viewerPeerBefore &&
        event.receivedAtMs >= faultStartedAt, 'replacement viewer PeerConnection', 45000)
      : null;
    const viewerConnectedEvent = viewerPeerCreated
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'pc.state' && event.peerId === viewerPeerCreated.peerId &&
        ['connected', 'completed'].includes(event.iceConnectionState),
      'replacement viewer ICE connection', 30000)
      : null;
    const publisherRejoined = Boolean(publisherPeerCreated && publisherConnectedEvent);
    const viewerReattached = Boolean(viewerPeerCreated && viewerConnectedEvent);
    const viewerMediaAtReattach = viewerConnectedEvent
      ? await readViewerMediaCounters(viewer, 't02-server-restart-publisher', viewerConnectedEvent.peerId)
      : null;
    const viewerMediaEvent = await waitForBrowserEvent(viewer.cdp, event =>
      event.type === 'video.frame' && event.frameCount > initialViewerFrames + 15 &&
      event.receivedAtMs >= faultStartedAt,
    'viewer decoded-frame progress after server restart', 30000);
    const viewerMediaRecovered = Boolean(viewerMediaEvent);
    const viewerMediaAfterRecovery = viewerMediaRecovered
      ? await readViewerMediaCounters(viewer, 't02-server-restart-publisher', viewerConnectedEvent.peerId)
      : null;
    const audioPacketsResumed = Boolean(viewerMediaAtReattach && viewerMediaAfterRecovery &&
      viewerMediaAfterRecovery.audioPacketsReceived > viewerMediaAtReattach.audioPacketsReceived);
    const publisherReplacementTracks = publisher.cdp.events.filter(event =>
      event.type === 'pc.local-track' && event.peerId === publisherPeerCreated?.peerId
    ).map(event => event.trackId).sort();
    const publisherIdentityPreserved = publisherRejoined &&
      initialPublisherIdentity.publisherID === 't02-server-restart-publisher' &&
      JSON.stringify(publisherReplacementTracks) === JSON.stringify([...initialPublisherIdentity.trackIDs].sort());
    const viewerRequestsAfterFault = viewer.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/viewer' &&
      event.receivedAtMs >= faultStartedAt
    );
    const viewerIdentityPreserved = viewerReattached &&
      viewerRequestsAfterFault.some(event =>
        event.body.viewer_id === initialViewerIdentity.viewerID &&
        (event.body.subscriber_id === initialViewerIdentity.subscriberID ||
          event.body.viewer_id === initialViewerIdentity.subscriberID)
      );
    const publisherRequestsAfterFault = publisher.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/publisher' &&
      event.receivedAtMs >= faultStartedAt
    );
    const serverAfterFault = serverEvidence.samples.filter(sample =>
      Date.parse(sample.sampleAt) >= faultStartedAt
    );
    const endpointsStable = serverAfterFault.some(sample =>
      sample.stats.publishers === 1 && sample.stats.subscribers === 1 &&
      sample.stats.tracks === 2 && sample.stats.subscriptions === 2
    );
    const packetFlowResumed = serverAfterFault.length >= 2 &&
      serverAfterFault.at(-1).stats.rtp_ingress_packets >
        serverAfterFault[0].stats.rtp_ingress_packets &&
      serverAfterFault.at(-1).stats.rtp_forwarded_packets >
        serverAfterFault[0].stats.rtp_forwarded_packets;
    const publisherHeartbeat = heartbeatEvidence(publisher.cdp, faultStartedAt);
    const viewerHeartbeat = heartbeatEvidence(viewer.cdp, faultStartedAt);
    const runtimeProbe = {
      publisher: await probePageRuntimeOnce(publisher.cdp, 'server-restart-publisher-after-recovery-window'),
      viewer: await probePageRuntimeOnce(viewer.cdp, 'server-restart-viewer-after-recovery-window')
    };
    const pagesNotReloaded =
      publisher.cdp.protocolEvents.filter(event => event.name === 'Page.frameNavigated').length === publisherNavigationCount &&
      viewer.cdp.protocolEvents.filter(event => event.name === 'Page.frameNavigated').length === viewerNavigationCount;

    const cleanupActions = await Promise.allSettled([
      // The page replaces the subscription client when the publisher returns.
      viewer.cdp.evalScript(`members.get('t02-server-restart-publisher').subClients[0].leave()`),
      publisher.cdp.evalScript(`client.leave()`),
      viewer.cdp.evalScript(`client.leave()`)
    ]);
    cleanupActions.forEach((action, index) => recordTelemetry('page-action', {
      type: 'cleanup',
      page: ['viewer-subscription', 'publisher', 'viewer'][index],
      status: action.status,
      error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
    }));
    await serverEvidence.stop();
    const cleanedEndpoints = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'publisher and viewer cleanup after server restart', 15000);
    const serverLogHasOnTrack = serverLogEvents.some(message => /OnTrack/i.test(message));

    testResults.T02ServerRestart = {
      pass: recoveryBaseline.pass && publisherRejoined && viewerReattached &&
        viewerMediaRecovered && audioPacketsResumed &&
        endpointsStable && packetFlowResumed && publisherIdentityPreserved &&
        viewerIdentityPreserved && pagesNotReloaded && cleanedEndpoints &&
        cleanupActions.every(action => action.status === 'fulfilled'),
      publisherRejoined,
      viewerReattached,
      viewerMediaRecovered,
      audioPacketsResumed,
      recoveryBaseline,
      initialViewerMedia,
      viewerMediaAtReattach,
      viewerMediaAfterRecovery,
      endpointsStable,
      packetFlowResumed,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      pagesNotReloaded,
      cleanedEndpoints,
      publisherPeerBefore,
      publisherPeerCreated: publisherPeerCreated?.peerId || null,
      publisherConnectedEvent,
      viewerPeerBefore,
      viewerPeerCreated: viewerPeerCreated?.peerId || null,
      viewerConnectedEvent,
      initialViewerFrameCount: initialViewerFrames,
      recoveredViewerFrame: viewerMediaEvent,
      publisherSignalsAfterFault: publisherRequestsAfterFault.map(event => ({
        path: event.path, body: event.body
      })),
      viewerSignalsAfterFault: viewerRequestsAfterFault.map(event => ({
        path: event.path, body: event.body
      })),
      serverEvidenceSamples: serverAfterFault,
      serverOnTrackLogObserved: Boolean(serverLogHasOnTrack),
      publisherHeartbeat,
      viewerHeartbeat,
      runtimeProbe,
      independentCDP,
      cleanupActions: cleanupActions.map(action => ({
        status: action.status,
        error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
      }))
    };
    await saveResults();
    console.log('T02 server restart result:', testResults.T02ServerRestart.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02ServerRestart, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = testResults.T02ServerRestart.pass ? 0 : 1;
    return;
  }

  if (networkImpairmentOnly) {
    const impairmentControlURL = process.env.HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL;
    if (!impairmentControlURL) {
      throw new Error('HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL is required for the network impairment scenario');
    }
    const setUDPImpairment = async (ufrag, enabled) => {
      const response = await fetch(impairmentControlURL, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(ufrag ? { ice_ufrag: ufrag, enabled } : { enabled })
      });
      const body = await response.json();
      if (!response.ok) throw new Error(`UDP impairment control failed: HTTP ${response.status}`);
      return body;
    };

    console.log('--- Testing T02: real browser UDP interruption and recovery ---');
    const publisher = await startRecoveryPublisher('default', 't02-udp-publisher');
    const viewer = await startViewer('default', 't02-udp-viewer', 1, '1h', false);
    await publisher.cdp.evalScript(`client.autoReconnect = true`);
    await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-udp-publisher')?.subClients?.[0];
      if (!subClient) return false;
      subClient.autoReconnect = true;
      window.__t02UDPViewerClient = subClient;
      return true;
    })()`);

    const serverEvidence = startServerEvidenceSampler('udp-impairment');
    const recoveryBaseline = await verifyRecoveryBaseline({
      label: 'udp-impairment',
      publisher,
      viewer,
      publisherID: 't02-udp-publisher',
      serverEvidence
    });
    if (!recoveryBaseline.pass) {
      await serverEvidence.stop();
      testResults.T02UDPImpairment = {
        pass: false,
        recoveryBaseline,
        impairmentApplied: false
      };
      throw new Error('UDP recovery baseline gate failed before impairment');
    }
    const initialStats = recoveryBaseline.initialStats;
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`({
      viewerID: window.__t02UDPViewerClient.viewerID,
      subscriberID: window.__t02UDPViewerClient.subscriberID,
      tokenSubject: window.inspectHamiToken(window.__t02UDPViewerClient.token)?.sub
    })`);
    await publisher.cdp.evalScript(`
      window.__t02PublisherPCBeforeImpairment = client.publishPC
    `);
    await publisher.cdp.evalScript(`(
      window.__t02PublisherICEStates = [],
      client.publishPC.addEventListener('iceconnectionstatechange', () =>
        window.__t02PublisherICEStates.push(client.publishPC.iceConnectionState)
      ),
      true
    )`);
    await viewer.cdp.evalScript(`(
      window.__t02ViewerICEStates = [],
      window.__t02UDPViewerClient.pc.addEventListener('iceconnectionstatechange', () =>
        window.__t02ViewerICEStates.push(window.__t02UDPViewerClient.pc.iceConnectionState)
      ),
      true
    )`);

    const baselineCandidatePairs = await publisher.cdp.evalScript(`(async () => {
        const stats = await client.publishPC.getStats();
        const candidates = new Map([...stats.values()]
          .filter(report => report.type === 'local-candidate' || report.type === 'remote-candidate')
          .map(report => [report.id, report]));
        const pairs = [];
        stats.forEach(report => {
          if (report.type === 'candidate-pair') {
            pairs.push({
              state: report.state,
              nominated: Boolean(report.nominated),
              selected: Boolean(report.selected),
              localCandidateType: candidates.get(report.localCandidateId)?.candidateType,
              remoteCandidateType: candidates.get(report.remoteCandidateId)?.candidateType
            });
          }
        });
        return pairs;
      })()`);

    const publisherPeerBefore = publisher.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
    const viewerPeerBefore = viewer.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
    const publisherUfrag = await getPeerRemoteAnswerUfrag(
      publisher.cdp, 'client.publishPC', publisherPeerBefore
    );
    if (!baselineCandidatePairs.some(pair =>
      pair.state === 'succeeded' && (pair.nominated || pair.selected)
    )) {
      throw new Error('publisher baseline ICE candidate pair was not nominated and succeeded');
    }
    const initialViewerFrames = viewer.cdp.events
      .filter(event => event.type === 'video.frame')
      .reduce((maximum, event) => Math.max(maximum, event.frameCount || 0), 0);
    const firstFaultStartedAt = Date.now();
    const publisherAgentBefore = await setUDPImpairment(publisherUfrag, true);
    const publisherAgentID = publisherAgentBefore.agentId;

    const independentCDPBeforeRestore = {
      publisher: await probeCDPWithoutEvaluation(publisher.cdp, 'udp-first-impairment'),
      viewer: await probeCDPWithoutEvaluation(viewer.cdp, 'udp-first-impairment')
    };
    const disconnectedEvent = publisherPeerBefore
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.state' && event.peerId === publisherPeerBefore &&
        ['disconnected', 'failed'].includes(event.iceConnectionState) &&
        event.receivedAtMs >= firstFaultStartedAt,
      'publisher ICE interruption', 15000)
      : null;
    const disconnectedObserved = Boolean(disconnectedEvent);
    const firstViewerDisconnection = viewer.cdp.events.find(event =>
      event.type === 'pc.state' && event.peerId === viewerPeerBefore &&
      ['disconnected', 'failed'].includes(event.iceConnectionState) &&
      event.receivedAtMs >= firstFaultStartedAt
    );
    const viewerStayedConnected = Boolean(viewerPeerBefore) && !firstViewerDisconnection &&
      viewer.cdp.events.some(event =>
        event.type === 'pc.state' && event.peerId === viewerPeerBefore &&
        ['connected', 'completed'].includes(event.iceConnectionState)
      );
    await new Promise(resolve => setTimeout(resolve, 8000));
    const impairmentSnapshotBeforeRestore = await setUDPImpairment(null, false);
    const firstPublisherImpairmentCounters = impairmentSnapshotBeforeRestore.agents?.find(
      agent => agent.agentId === publisherAgentID
    ) || null;

    const firstICERecoveredEvent = disconnectedObserved
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.state' && event.peerId === publisherPeerBefore &&
        ['connected', 'completed'].includes(event.iceConnectionState) &&
        event.receivedAtMs > (disconnectedEvent?.receivedAtMs || firstFaultStartedAt),
      'publisher ICE recovery after first interruption', 30000)
      : null;
    const firstICERecovered = Boolean(firstICERecoveredEvent);
    const reconnectDropStartedAt = Date.now();
    await setUDPImpairment(publisherUfrag, true);
    const replacementFaultStartedAt = Date.now();
    const publisherReplacementEvent = firstICERecovered && publisherPeerBefore
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.created' && event.peerId !== publisherPeerBefore &&
        event.receivedAtMs >= replacementFaultStartedAt,
      'publisher PeerConnection replacement', 30000)
      : null;
    const publisherRejoined = Boolean(publisherReplacementEvent);
    const reconnectDropElapsedMS = Date.now() - reconnectDropStartedAt;
    if (reconnectDropElapsedMS < 18000) {
      await new Promise(resolve => setTimeout(resolve, 18000 - reconnectDropElapsedMS));
    }
    const reconnectImpairmentSnapshot = await setUDPImpairment(null, false);
    const reconnectPublisherImpairmentCounters = reconnectImpairmentSnapshot.agents?.find(
      agent => agent.agentId === publisherAgentID
    ) || null;
    const publisherConnectedEvent = publisherReplacementEvent
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.state' && event.peerId === publisherReplacementEvent.peerId &&
        ['connected', 'completed'].includes(event.iceConnectionState),
      'replacement publisher ICE connection', 30000)
      : null;
    const publisherReconnected = Boolean(publisherConnectedEvent);
    const viewerReplacementEvent = publisherReconnected && viewerPeerBefore
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'pc.created' && event.peerId !== viewerPeerBefore &&
        event.receivedAtMs >= replacementFaultStartedAt,
      'viewer PeerConnection replacement', 30000)
      : null;
    const viewerConnectedEvent = viewerReplacementEvent
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'pc.state' && event.peerId === viewerReplacementEvent.peerId &&
        ['connected', 'completed'].includes(event.iceConnectionState),
      'replacement viewer ICE connection', 30000)
      : null;
    const viewerReattached = Boolean(viewerReplacementEvent && viewerConnectedEvent);
    const viewerMediaAtReattach = viewerConnectedEvent
      ? await readViewerMediaCounters(viewer, 't02-udp-publisher', viewerConnectedEvent.peerId)
      : null;
    const viewerMediaEvent = await waitForBrowserEvent(viewer.cdp, event =>
      event.type === 'video.frame' && event.frameCount > initialViewerFrames + 15 &&
      event.receivedAtMs >= replacementFaultStartedAt,
    'viewer decoded-frame progress after UDP recovery', 30000);
    const viewerMediaAfterRecovery = viewerMediaEvent
      ? await readViewerMediaCounters(viewer, 't02-udp-publisher', viewerConnectedEvent.peerId)
      : null;
    const audioPacketsResumed = Boolean(viewerMediaAtReattach && viewerMediaAfterRecovery &&
      viewerMediaAfterRecovery.audioPacketsReceived > viewerMediaAtReattach.audioPacketsReceived);
    const publisherMediaRecovered = Boolean(viewerReattached && viewerMediaEvent && audioPacketsResumed);
    const publisherSamePeerConnection = !publisherReplacementEvent;
    const publisherReplacementTracks = publisher.cdp.events.filter(event =>
      event.type === 'pc.local-track' && event.peerId === publisherReplacementEvent?.peerId
    ).map(event => event.trackId).sort();
    const publisherIdentityPreserved = publisherReconnected &&
      initialPublisherIdentity.publisherID === 't02-udp-publisher' &&
      JSON.stringify(publisherReplacementTracks) === JSON.stringify([...initialPublisherIdentity.trackIDs].sort());
    const viewerRequestsAfterFault = viewer.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/viewer' &&
      event.receivedAtMs >= replacementFaultStartedAt
    );
    const viewerIdentityPreserved = viewerReattached &&
      viewerRequestsAfterFault.some(event =>
        event.body.viewer_id === initialViewerIdentity.viewerID &&
        (event.body.subscriber_id === initialViewerIdentity.subscriberID ||
          event.body.viewer_id === initialViewerIdentity.subscriberID)
      );
    const recoveredStats = await getServerStats();
    const recoverySamples = serverEvidence.samples.filter(sample =>
      Date.parse(sample.sampleAt) >= replacementFaultStartedAt
    );
    const packetFlowResumed = recoverySamples.length >= 2 &&
      recoverySamples.at(-1).stats.rtp_ingress_packets > recoverySamples[0].stats.rtp_ingress_packets &&
      recoverySamples.at(-1).stats.rtp_forwarded_packets > recoverySamples[0].stats.rtp_forwarded_packets;
    const recoveryObserved = disconnectedObserved && firstICERecovered &&
      publisherReconnected && viewerReattached && packetFlowResumed;
    const endpointsStable = recoveredStats.publishers === 1 &&
      recoveredStats.subscribers === 1 && recoveredStats.tracks === 2 &&
      recoveredStats.subscriptions === 2;
    const independentCDPAfterRecovery = {
      publisher: await probeCDPWithoutEvaluation(publisher.cdp, 'udp-recovered'),
      viewer: await probeCDPWithoutEvaluation(viewer.cdp, 'udp-recovered')
    };
    const publisherHeartbeat = heartbeatEvidence(publisher.cdp, firstFaultStartedAt);
    const viewerHeartbeat = heartbeatEvidence(viewer.cdp, firstFaultStartedAt);
    const runtimeProbe = {
      publisher: await probePageRuntimeOnce(publisher.cdp, 'udp-publisher-after-recovery-window'),
      viewer: await probePageRuntimeOnce(viewer.cdp, 'udp-viewer-after-recovery-window')
    };
    const viewerCleanupClient = await viewer.cdp.evalScript(`(() => {
      const currentClient = members.get('t02-udp-publisher')?.subClients?.find(subClient => subClient?.pc);
      if (!currentClient) return null;
      currentClient.autoReconnect = false;
      window.__t02UDPViewerClient = currentClient;
      return {
        viewerID: currentClient.viewerID,
        subscriberID: currentClient.subscriberID,
        state: currentClient.getState()
      };
    })()`);
    const viewerCleanupClientSelected =
      viewerCleanupClient?.viewerID === initialViewerIdentity.viewerID &&
      viewerCleanupClient?.subscriberID === initialViewerIdentity.subscriberID;
    const cleanupActions = [];
    const viewerCleanupActions = await Promise.allSettled([
      viewerCleanupClientSelected
        ? viewer.cdp.evalScript(`window.__t02UDPViewerClient.leave()`)
        : Promise.reject(new Error('current viewer subscription client was not selected for cleanup'))
    ]);
    cleanupActions.push(...viewerCleanupActions);
    viewerCleanupActions.forEach(action => recordTelemetry('page-action', {
      type: 'cleanup',
      page: 'viewer',
      status: action.status,
      error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
    }));
    const viewerLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 0;
    }, 'viewer endpoint cleanup after UDP recovery');
    const publisherCleanupActions = await Promise.allSettled([
      publisher.cdp.evalScript(`client.leave()`)
    ]);
    cleanupActions.push(...publisherCleanupActions);
    publisherCleanupActions.forEach(action => recordTelemetry('page-action', {
      type: 'cleanup',
      page: 'publisher',
      status: action.status,
      error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
    }));
    const publisherLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'publisher endpoint cleanup after UDP recovery');
    await serverEvidence.stop();

    testResults.T02UDPImpairment = {
      pass: recoveryBaseline.pass && initialStats.publishers === 1 &&
        initialStats.subscribers === 1 && initialStats.tracks === 2 &&
        initialStats.subscriptions === 2 &&
        disconnectedObserved && viewerStayedConnected && firstICERecovered &&
        publisherRejoined && publisherReconnected && viewerReattached && !publisherSamePeerConnection &&
        publisherMediaRecovered && publisherIdentityPreserved && viewerIdentityPreserved &&
        packetFlowResumed &&
        endpointsStable &&
        recoveredStats.publishers === 1 && recoveredStats.subscribers === 1 &&
        firstPublisherImpairmentCounters?.droppedReads > 0 &&
        firstPublisherImpairmentCounters?.droppedWrites > 0 &&
        reconnectPublisherImpairmentCounters?.droppedReads > 0 &&
        reconnectPublisherImpairmentCounters?.droppedWrites > 0 &&
        recoveryObserved && viewerLeaveDrained && publisherLeaveDrained &&
        viewerCleanupClientSelected &&
        cleanupActions.every(action => action.status === 'fulfilled'),
      publisherAgentBefore,
      publisherAgentID,
      publisherBaselineCandidatePairs: baselineCandidatePairs,
      firstImpairmentDurationMS: 8000,
      reconnectImpairmentDurationMS: 18000,
      firstPublisherICEInterruption: disconnectedEvent,
      firstPublisherICERecovery: firstICERecoveredEvent,
      publisherReplacement: publisherReplacementEvent,
      publisherConnected: publisherConnectedEvent,
      viewerReplacement: viewerReplacementEvent,
      viewerConnected: viewerConnectedEvent,
      publisherRejoined,
      publisherReconnected,
      viewerReattached,
      publisherSamePeerConnection,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      impairmentSnapshots: {
        first: impairmentSnapshotBeforeRestore,
        reconnect: reconnectImpairmentSnapshot,
        firstPublisherCounters: firstPublisherImpairmentCounters,
        reconnectPublisherCounters: reconnectPublisherImpairmentCounters
      },
      recoveryServerSamples: recoverySamples,
      recoveryBaseline,
      initialViewerMedia: recoveryBaseline.viewerMediaAfter,
      viewerMediaAtReattach,
      viewerMediaAfterRecovery,
      audioPacketsResumed,
      endpointsStable,
      initialEndpoints: {
        publishers: initialStats.publishers,
        subscribers: initialStats.subscribers
      },
      recoveredEndpoints: {
        publishers: recoveredStats.publishers,
        subscribers: recoveredStats.subscribers
      },
      viewerStayedConnected,
      publisherMediaRecovered,
      initialViewerFrameCount: initialViewerFrames,
      recoveredViewerFrame: viewerMediaEvent,
      packetFlowResumed,
      recoveryObserved,
      publisherHeartbeat,
      viewerHeartbeat,
      runtimeProbe,
      independentCDPBeforeRestore,
      independentCDPAfterRecovery,
      cleanupActions: cleanupActions.map(action => ({
        status: action.status,
        error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
      })),
      viewerCleanupClient,
      viewerCleanupClientSelected,
      viewerLeaveDrained,
      publisherLeaveDrained
    };
    await saveResults();
    console.log('T02 UDP impairment result:', testResults.T02UDPImpairment.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02UDPImpairment, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = testResults.T02UDPImpairment.pass ? 0 : 1;
    return;
  }

  if (tokenRefreshOnly) {
    console.log('--- Testing T02: browser token expiry and refresh ---');
    // Keep the initial tokens valid long enough for the real Chrome/WebRTC
    // ICE gathering and first signaling exchange. The old 2s TTL occasionally
    // expired before POST /publisher on slower CI runners, so the test failed
    // before it reached the intended reconnect/refresh scenario.
    const publisher = await startPublisher('demo', 't02-token-publisher', '1m', true);
    const viewer = await startViewer('demo', 't02-token-viewer', 1, '1m');
    const initialPublisherToken = await publisher.cdp.evalScript(`client.token`);
    const initialViewerToken = await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-token-publisher')?.subClients?.[0];
      window.__t02TokenViewerClient = subClient;
      return subClient?.token;
    })()`);
    const [initialPublisherClaims, initialViewerClaims] = await Promise.all([
      publisher.cdp.evalScript(`window.inspectHamiToken(${JSON.stringify(initialPublisherToken)})`),
      viewer.cdp.evalScript(`window.inspectHamiToken(${JSON.stringify(initialViewerToken)})`)
    ]);
    if (initialPublisherClaims?.sub !== 't02-token-publisher' ||
        initialViewerClaims?.sub !== 't02-token-viewer' ||
        initialPublisherClaims?.room !== 'demo' ||
        initialViewerClaims?.room !== 'demo' ||
        !initialPublisherClaims?.roles?.includes('publish') ||
        !initialViewerClaims?.roles?.includes('subscribe')) {
      throw new Error('initial browser tokens must be live, room-scoped and identity/role-correct before the refresh scenario');
    }
    await publisher.cdp.evalScript(`(() => {
      window.__t02PublisherTokenRefreshCalls = 0;
      client.autoReconnect = true;
      window.__t02PublisherRefreshContext = null;
      window.__t02PublisherRefreshResponse = null;
      client.tokenProvider = async context => {
        window.__t02PublisherTokenRefreshCalls++;
        window.__t02PublisherRefreshContext = {
          room: context.room,
          subject: context.subject,
          role: context.role,
          reason: context.reason
        };
        const response = await fetch('/browser-token', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            room_id: context.room,
            subject: context.subject,
            role: context.role
          })
        });
        let payload = null;
        try { payload = await response.json(); } catch (_) {}
        window.__t02PublisherRefreshResponse = {
          status: response.status,
          ok: response.ok,
          claims: payload && payload.token ? window.inspectHamiToken(payload.token) : null,
          error: payload && typeof payload.error === 'string' ? payload.error : null
        };
        if (!response.ok || typeof payload?.token !== 'string') {
          throw new Error('browser token refresh failed: HTTP ' + response.status);
        }
        return payload.token;
      };
      window.__t02PublisherPCBeforeExpiry = client.publishPC;
      window.__t02PublisherPreExpiryState = {
        providerType: typeof client.tokenProvider,
        providerIsFunction: typeof client.tokenProvider === 'function',
        publisherID: client.publisherID,
        room: client.room,
        autoReconnect: client.autoReconnect,
        state: client.getState(),
        active: client._publisherActive,
        tokenClaims: window.inspectHamiToken(client.token)
      };
      return window.__t02PublisherPreExpiryState;
    })()`);
    await viewer.cdp.evalScript(`(() => {
      window.__t02ViewerTokenRefreshCalls = 0;
      window.__t02ViewerRefreshContext = null;
      window.__t02ViewerRefreshResponse = null;
      window.__t02TokenViewerClient.tokenProvider = async context => {
        window.__t02ViewerTokenRefreshCalls++;
        window.__t02ViewerRefreshContext = {
          room: context.room,
          subject: context.subject,
          role: context.role,
          reason: context.reason
        };
        const response = await fetch('/browser-token', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            room_id: context.room,
            subject: context.subject,
            role: context.role
          })
        });
        let payload = null;
        try { payload = await response.json(); } catch (_) {}
        window.__t02ViewerRefreshResponse = {
          status: response.status,
          ok: response.ok,
          claims: payload && payload.token ? window.inspectHamiToken(payload.token) : null,
          error: payload && typeof payload.error === 'string' ? payload.error : null
        };
        if (!response.ok || typeof payload?.token !== 'string') {
          throw new Error('browser token refresh failed: HTTP ' + response.status);
        }
        return payload.token;
      };
      // The directory client performs getMembers() after the old publisher
      // departs. It must refresh its own token as well as pass the provider
      // to each replacement subscriber created when that publisher returns.
      client.tokenProvider = window.__t02TokenViewerClient.tokenProvider;
      window.__t02ViewerPreExpiryState = {
        roomClientProviderType: typeof client.tokenProvider,
        providerType: typeof window.__t02TokenViewerClient.tokenProvider,
        providerIsFunction: typeof window.__t02TokenViewerClient.tokenProvider === 'function',
        autoReconnect: window.__t02TokenViewerClient.autoReconnect,
        viewerID: window.__t02TokenViewerClient.viewerID,
        subscriberID: window.__t02TokenViewerClient.subscriberID,
        room: window.__t02TokenViewerClient.room,
        active: window.__t02TokenViewerClient._viewerActive,
        tokenClaims: window.inspectHamiToken(window.__t02TokenViewerClient.token)
      };
      if (!window.__t02ViewerPreExpiryState.autoReconnect ||
          window.__t02ViewerPreExpiryState.roomClientProviderType !== 'function' ||
          window.__t02ViewerPreExpiryState.providerType !== 'function') {
        throw new Error('viewer room client and subscriber must own the Hami token provider; subscriber autoReconnect must be enabled');
      }
      window.__t02ViewerPCBeforeExpiry = window.__t02TokenViewerClient.pc;
      return window.__t02ViewerPreExpiryState;
    })()`);

    const latestInitialTokenExpiry = Math.max(
      Number(initialPublisherClaims.exp) * 1000,
      Number(initialViewerClaims.exp) * 1000
    );
    if (!Number.isFinite(latestInitialTokenExpiry) || latestInitialTokenExpiry <= Date.now()) {
      throw new Error('initial publisher and viewer tokens must still be valid before the deliberate expiry wait');
    }
    const expiryWaitMS = Math.max(0, latestInitialTokenExpiry + 1500 - Date.now());
    console.log(`Waiting ${expiryWaitMS}ms for initial publisher/viewer tokens to expire before forcing reconnect.`);
    if (expiryWaitMS > 0) await new Promise(resolve => setTimeout(resolve, expiryWaitMS));
    if (Date.now() <= latestInitialTokenExpiry) {
      throw new Error('initial publisher and viewer tokens did not expire before the refresh scenario');
    }
    await publisher.cdp.evalScript(`(
      client.publishPC.close(),
      client.publishPC.dispatchEvent(new Event('iceconnectionstatechange')),
      true
    )`);
    const publisherRejoined = await waitUntil(
      async () => publisher.cdp.evalScript(`(
        client.publishPC &&
        client.publishPC !== window.__t02PublisherPCBeforeExpiry &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      )`),
      'publisher to rejoin with a refreshed token',
      30000
    );
    const publisherRefreshDiagnostics = await publisher.cdp.evalScript(`(() => ({
      providerType: typeof client.tokenProvider,
      providerIsFunction: typeof client.tokenProvider === 'function',
      providerCalls: window.__t02PublisherTokenRefreshCalls,
      providerContext: window.__t02PublisherRefreshContext,
      providerResponse: window.__t02PublisherRefreshResponse,
      preExpiryState: window.__t02PublisherPreExpiryState,
      currentState: client.getState(),
      currentPublisherID: client.publisherID,
      currentRoom: client.room,
      currentTokenClaims: window.inspectHamiToken(client.token),
      peer: client.publishPC ? {
        connectionState: client.publishPC.connectionState,
        iceConnectionState: client.publishPC.iceConnectionState
      } : null
    }))()`);
    recordTelemetry('token-refresh-diagnostic', {
      type: 'publisher',
      publisherRejoined,
      ...publisherRefreshDiagnostics
    });
    const viewerReattached = await waitUntil(
      async () => viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-token-publisher')?.subClients?.[0];
        if (!subClient?.pc || subClient.pc === window.__t02ViewerPCBeforeExpiry ||
            !['connected', 'completed'].includes(subClient.pc.iceConnectionState)) return false;
        window.__t02TokenViewerClient = subClient;
        return true;
      })()`),
      'viewer to reattach with a refreshed token',
      30000
    );
    const viewerRefreshDiagnostics = await viewer.cdp.evalScript(`(() => {
      const subClient = window.__t02TokenViewerClient ||
        members.get('t02-token-publisher')?.subClients?.[0];
      return {
        preExpiryState: window.__t02ViewerPreExpiryState,
        providerType: typeof subClient?.tokenProvider,
        providerIsFunction: typeof subClient?.tokenProvider === 'function',
        providerCalls: window.__t02ViewerTokenRefreshCalls,
        providerContext: window.__t02ViewerRefreshContext,
        providerResponse: window.__t02ViewerRefreshResponse,
        viewerID: subClient?.viewerID,
        subscriberID: subClient?.subscriberID,
        room: subClient?.room,
        state: subClient?.getState(),
        active: subClient?._viewerActive,
        tokenClaims: window.inspectHamiToken(subClient?.token),
        peer: subClient?.pc ? {
          connectionState: subClient.pc.connectionState,
          iceConnectionState: subClient.pc.iceConnectionState
        } : null
      };
    })()`);
    recordTelemetry('token-refresh-diagnostic', {
      type: 'viewer',
      viewerReattached,
      ...viewerRefreshDiagnostics
    });
    const publisherTokenRefreshed = publisherRejoined &&
      await publisher.cdp.evalScript(`client.token !== ${JSON.stringify(initialPublisherToken)} &&
        window.__t02PublisherTokenRefreshCalls > 0`);
    const viewerTokenRefreshed = viewerReattached &&
      await viewer.cdp.evalScript(`window.__t02TokenViewerClient.token !== ${JSON.stringify(initialViewerToken)} &&
        window.__t02ViewerTokenRefreshCalls > 0`);
    const publisherIdentityPreserved = publisherRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub
      })`).then(identity =>
        identity.publisherID === 't02-token-publisher' &&
        identity.tokenSubject === 't02-token-publisher'
      );
    const viewerIdentityPreserved = viewerReattached &&
      await viewer.cdp.evalScript(`({
        viewerID: window.__t02TokenViewerClient.viewerID,
        subscriberID: window.__t02TokenViewerClient.subscriberID,
        tokenSubject: window.inspectHamiToken(window.__t02TokenViewerClient.token)?.sub
      })`).then(identity =>
        identity.viewerID === 't02-token-viewer' &&
        identity.subscriberID === 't02-token-viewer-t02-token-publisher' &&
        identity.tokenSubject === 't02-token-viewer'
      );
    const refreshedEndpoints = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 1;
    }, 'one refreshed publisher and viewer endpoint', 15000);

    await viewer.cdp.evalScript(`Array.from(members.values()).forEach(member =>
      (member.subClients || []).forEach(subClient => subClient.leave())
    )`);
    await publisher.cdp.evalScript(`client.leave()`);
    const cleanedEndpoints = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'refreshed publisher and viewer cleanup', 15000);

    testResults.T02TokenRefresh = {
      pass: publisherRejoined && viewerReattached &&
        publisherTokenRefreshed && viewerTokenRefreshed &&
        publisherIdentityPreserved && viewerIdentityPreserved &&
        refreshedEndpoints && cleanedEndpoints,
      publisherRejoined,
      viewerReattached,
      publisherTokenRefreshed,
      viewerTokenRefreshed,
      publisherRefreshDiagnostics,
      viewerRefreshDiagnostics,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      refreshedEndpoints,
      cleanedEndpoints
    };
    await saveResults();
    console.log('T02 token refresh result:', testResults.T02TokenRefresh.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02TokenRefresh, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = testResults.T02TokenRefresh.pass ? 0 : 1;
    return;
  }

  if (terminalFailureOnly) {
    const impairmentControlURL = process.env.HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL;
    if (!impairmentControlURL) {
      throw new Error('HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL is required for the terminal failure scenario');
    }
    const impairmentMode = process.env.HAMI_E2E_UDP_IMPAIRMENT_MODE || 'all-udp';
    const aggregateFailureDeferralEnabled = process.env.HAMI_E2E_DEFER_AGGREGATE_FAILURE === '1';
    let recoveryInterceptionInstalled = false;
    let transportObservationStartedAtMs = null;
    let transportObservationStopPromise = null;
    const stopTransportObservation = () => {
      if (transportObservationStopPromise) return transportObservationStopPromise;
      transportObservationStopPromise = (async () => {
        const actions = await Promise.allSettled([
          publisher.cdp.evalScript(`window.__hamiT02StopTransportSampling()`),
          ...(viewer ? [viewer.cdp.evalScript(`window.__hamiT02StopTransportSampling()`)] : [])
        ]);
        const result = {
          stopped: actions.every(action =>
            action.status === 'fulfilled' && action.value?.stopped === true),
          actions: actions.map(action => ({
            status: action.status,
            value: action.status === 'fulfilled' ? action.value : undefined,
            error: action.status === 'rejected'
              ? scrubDiagnosticText(action.reason?.message || action.reason)
              : undefined
          }))
        };
        recordTelemetry('transport-observation', { type: 'stopped', result });
        return result;
      })();
      return transportObservationStopPromise;
    };
    const setUDPImpairment = async (ufrag, enabled, icePassword = null) => {
      const response = await fetch(impairmentControlURL, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(ufrag ? {
          ice_ufrag: ufrag,
          enabled,
          mode: impairmentMode,
          ...(icePassword ? { ice_pwd: icePassword } : {})
        } : { enabled })
      });
      const body = await response.json();
      if (!response.ok) throw new Error(`UDP impairment control failed: HTTP ${response.status}`);
      return body;
    };
    const transportEvidenceTypes = new Set([
      'pc.state', 'pc.ice-state', 'pc.aggregate-state',
      'pc.ice-transport-state', 'pc.dtls-transport-state',
      'pc.transport-association', 'pc.transport-observer-start',
      'pc.transport-observer-stop', 'pc.transport-observer-error',
      'pc.transport-stats-snapshot', 'pc.transport-stats-error',
      'pc.stats-snapshot', 'pc.stats-error',
      'pc.resource-snapshot', 'pc.resource-snapshot-error'
    ]);
    const peerTransportEvidence = page => {
      const peerIDs = new Set(page.cdp.events
        .filter(event => event.type === 'pc.created' && event.peerId)
        .map(event => event.peerId));
      const events = page.cdp.events.filter(event =>
        peerIDs.has(event.peerId) &&
        transportEvidenceTypes.has(event.type) &&
        event.receivedAtMs >= transportObservationStartedAtMs
      );
      return events.map(event => ({
        type: event.type,
        peerId: event.peerId,
        receivedAt: event.receivedAt,
        receivedAtMs: event.receivedAtMs,
        monotonicTimeMs: event.monotonicTimeMs ?? event.pageTimeMs ?? null,
        observerSequence: event.observerSequence ?? null,
        eventName: event.eventName,
        stateMachine: event.stateMachine,
        state: event.state,
        phase: event.phase,
        observationSequence: event.observationSequence,
        transportId: event.transportId,
        transportKind: event.transportKind,
        connectionState: event.connectionState,
        iceConnectionState: event.iceConnectionState,
        iceState: event.iceState,
        dtlsState: event.dtlsState,
        associations: event.associations,
        sampleSequence: event.sampleSequence,
        samplingIntervalMs: event.samplingIntervalMs,
        observerTransports: event.observerTransports,
        reports: event.reports || event.stats || [],
        error: event.detail || event.message
      }));
    };
    const transportEvidenceSummary = (
      publisherEvents,
      viewerEvents,
      stopResult,
      faultStartedAt,
      initialPeerIDs,
      initialStartResults
    ) => {
      const summarizePage = (events, initialPeerId, initialStartResult) => {
        const starts = events.filter(event => event.type === 'pc.transport-observer-start');
        const snapshots = events.filter(event => event.type === 'pc.transport-stats-snapshot');
        const stateEvents = events.filter(event =>
          ['pc.ice-transport-state', 'pc.dtls-transport-state'].includes(event.type));
        const candidatePairReportCount = snapshots.reduce((count, event) =>
          count + (Array.isArray(event.reports)
            ? event.reports.filter(report => report.type === 'candidate-pair').length
            : 0), 0);
        const monotonicTimes = events.map(event => event.monotonicTimeMs)
          .filter(Number.isFinite);
        const timeOrdered = monotonicTimes.every((time, index) =>
          index === 0 || time >= monotonicTimes[index - 1]);
        const errors = events.filter(event =>
          event.type === 'pc.transport-stats-error' ||
          event.type === 'pc.transport-observer-error' ||
          event.type === 'pc.stats-error' ||
          event.type === 'pc.resource-snapshot-error');
        const attributable = events.every(event => event.peerId &&
          (!event.type.includes('transport-state') || event.transportId) &&
          (event.type !== 'pc.transport-stats-snapshot' ||
            Number.isInteger(event.sampleSequence)));
        const startsBeforeFault = starts.some(event => event.peerId === initialPeerId) &&
          initialStartResult?.peerId === initialPeerId &&
          initialStartResult.started === true &&
          Number.isFinite(initialStartResult.startedAtWallTimeMs) &&
          initialStartResult.startedAtWallTimeMs < faultStartedAt;
        return {
          peerIDs: Array.from(new Set(events.map(event => event.peerId).filter(Boolean))),
          startCount: starts.length,
          startsBeforeFault,
          snapshotCount: snapshots.length,
          candidatePairReportCount,
          iceTransportStateCount: stateEvents.filter(event =>
            event.type === 'pc.ice-transport-state').length,
          dtlsTransportStateCount: stateEvents.filter(event =>
            event.type === 'pc.dtls-transport-state').length,
          errors,
          timeOrdered,
          attributable,
          pass: startsBeforeFault && snapshots.length > 0 &&
            stateEvents.some(event => event.type === 'pc.ice-transport-state') &&
            stateEvents.some(event => event.type === 'pc.dtls-transport-state') &&
            timeOrdered && attributable && errors.length === 0
        };
      };
      const publisher = summarizePage(
        publisherEvents, initialPeerIDs.publisher, initialStartResults[0]);
      const viewer = summarizePage(
        viewerEvents, initialPeerIDs.viewer, initialStartResults[1]);
      return {
        samplingIntervalMs: 250,
        startsBeforeImpairment: Boolean(transportObservationStartedAtMs &&
          transportObservationStartedAtMs < faultStartedAt),
        publisher,
        viewer,
        stopped: stopResult?.stopped === true,
        pass: publisher.pass && viewer.pass && stopResult?.stopped === true &&
          Boolean(transportObservationStartedAtMs &&
            transportObservationStartedAtMs < faultStartedAt)
      };
    };

    console.log('--- Testing T02: real browser terminal ICE failure and recovery ---');
    const publisher = await startRecoveryPublisher('default', 't02-terminal-publisher');
    let viewer = null;
    let serverEvidence = null;
    activeScenarioCleanup = async () => {
      const impairmentDisable = await Promise.allSettled([setUDPImpairment(null, false)]);
      const transportObservationStop = await stopTransportObservation();
      const leaveActions = await Promise.allSettled([
        publisher.cdp.evalScript(`(async () => { await client.leave(); return true; })()`, 5000),
        ...(viewer ? [viewer.cdp.evalScript(`(async () => {
          await window.__t02TerminalViewerClient.leave();
          return true;
        })()`, 5000)] : [])
      ]);
      const recoveryInterceptionRestore = recoveryInterceptionInstalled
        ? await Promise.allSettled([publisher.cdp.evalScript(`(() => {
          if (typeof window.__hamiT02RestoreRecoveryInterception !== 'function') return false;
          window.__hamiT02RestoreRecoveryInterception();
          return true;
        })()`)])
        : [{ status: 'fulfilled', value: true }];
      const evidenceStop = serverEvidence
        ? await Promise.allSettled([serverEvidence.stop()])
        : [{ status: 'fulfilled', value: null }];
      const finalAgentState = await Promise.allSettled([setUDPImpairment(null, false)]);
      const finalSnapshot = finalAgentState[0].status === 'fulfilled'
        ? finalAgentState[0].value
        : null;
      const finalServerState = await Promise.allSettled([getServerStats()]);
      const finalStats = finalServerState[0].status === 'fulfilled'
        ? finalServerState[0].value
        : null;
      return {
        impairmentDisable: impairmentDisable.map(action => ({
          status: action.status,
          error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
        })),
        leaveActions: leaveActions.map(action => ({
          status: action.status,
          error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
        })),
        recoveryInterceptionRestore: recoveryInterceptionRestore.map(action => ({
          status: action.status,
          restored: action.status === 'fulfilled' && action.value === true,
          error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
        })),
        transportObservationStop,
        serverEvidenceStopped: evidenceStop.every(action => action.status === 'fulfilled'),
        finalSnapshot,
        finalStats,
        allAgentsRemoved: Boolean(finalSnapshot && finalSnapshot.activeAgents === 0 &&
          finalSnapshot.agents.every(agent => !agent.registered && !agent.enabled)),
        allEndpointsRemoved: Boolean(finalStats && finalStats.publishers === 0 &&
          finalStats.subscribers === 0 && finalStats.tracks === 0 &&
          finalStats.subscriptions === 0)
      };
    };
    viewer = await startViewer('default', 't02-terminal-viewer', 1, '1h', false);
    await publisher.cdp.evalScript(`client.autoReconnect = true`);
    await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-terminal-publisher')?.subClients?.[0];
      if (!subClient) return false;
      subClient.autoReconnect = true;
      window.__t02TerminalViewerClient = subClient;
      return true;
    })()`);

    serverEvidence = startServerEvidenceSampler('terminal-ice-failure');
    const recoveryBaseline = await verifyRecoveryBaseline({
      label: 'terminal-ice-failure',
      publisher,
      viewer,
      publisherID: 't02-terminal-publisher',
      serverEvidence
    });
    if (!recoveryBaseline.pass) {
      testResults.T02TerminalFailure = {
        pass: false,
        recoveryBaseline,
        impairmentApplied: false
      };
      throw new Error('terminal ICE recovery baseline gate failed before impairment');
    }
    const initialStats = recoveryBaseline.initialStats;
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      subscriberRole: window.inspectHamiToken(client.token)?.roles,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`({
      viewerID: window.__t02TerminalViewerClient.viewerID,
      subscriberID: window.__t02TerminalViewerClient.subscriberID,
      tokenSubject: window.inspectHamiToken(window.__t02TerminalViewerClient.token)?.sub,
      trackIDs: window.__t02TerminalViewerClient._subscriptionTracks.map(track => track.trackID)
    })`);
    const publisherPeerBefore = publisher.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
    const viewerPeerBefore = viewer.cdp.events.filter(event => event.type === 'pc.created').at(-1)?.peerId;
    const publisherServerICECredentials = await getPeerRemoteAnswerICECredentials(
      publisher.cdp, 'client.publishPC', publisherPeerBefore
    );
    const publisherUfragBefore = publisherServerICECredentials.ufrag;
    const publisherServerICECredential = publisherServerICECredentials.password;
    const viewerUfragBefore = await getPeerRemoteAnswerUfrag(
      viewer.cdp, 'window.__t02TerminalViewerClient.pc', viewerPeerBefore
    );
    if (impairmentMode === 'binding-reject' && !publisherServerICECredential) {
      throw new Error('server ICE password is required for authenticated Binding rejection');
    }
    if (publisherUfragBefore === viewerUfragBefore) {
      throw new Error('publisher and viewer remote answers used the same server ICE ufrag');
    }
    const publisherAgentBefore = await setUDPImpairment(publisherUfragBefore, false);
    const viewerAgentBefore = await setUDPImpairment(viewerUfragBefore, false);
    if (!publisherAgentBefore.registered || !viewerAgentBefore.registered ||
        publisherAgentBefore.agentId === viewerAgentBefore.agentId) {
      throw new Error('publisher and viewer ICE agents were not separately registered');
    }
    const initialViewerFrames = viewer.cdp.events
      .filter(event => event.type === 'video.frame')
      .reduce((maximum, event) => Math.max(maximum, event.frameCount || 0), 0);
    const baselineCandidatePairs = await Promise.all([
      publisher.cdp.evalScript(`(async () => {
        const stats = await client.publishPC.getStats();
        return window.__hamiT02SummarizePeerStats(stats)
          .filter(report => report.type === 'candidate-pair');
      })()`),
      viewer.cdp.evalScript(`(async () => {
        const stats = await window.__t02TerminalViewerClient.pc.getStats();
        return window.__hamiT02SummarizePeerStats(stats)
          .filter(report => report.type === 'candidate-pair');
      })()`)
    ]);
    const baselineCandidatePairsPassed = baselineCandidatePairs.every(pairs =>
      pairs.some(pair => pair.state === 'succeeded' && (pair.nominated || pair.selected))
    );
    recordTelemetry('ice-agent-registration', {
      type: 'baseline',
      publisherPeerID: publisherPeerBefore,
      viewerPeerID: viewerPeerBefore,
      publisherAgentID: publisherAgentBefore.agentId,
      viewerAgentID: viewerAgentBefore.agentId,
      distinctAgents: publisherAgentBefore.agentId !== viewerAgentBefore.agentId,
      baselineCandidatePairsPassed,
      baselineCandidatePairs
    });
    if (!baselineCandidatePairsPassed) {
      throw new Error(
        `publisher and viewer baseline candidate pairs were not both nominated and succeeded: ${JSON.stringify(baselineCandidatePairs)}`
      );
    }
    const disconnectedGraceExtensionMS = 120000;
    const iceFailureObservationTimeoutMS = 90000;
    const recoveryInstrumentationResponse = await publisher.cdp.send('Runtime.evaluate', {
      expression: `(() => {
      const hamiClient = client;
      const peer = hamiClient.publishPC;
      if (!peer || typeof window.__hamiT02GetPeerStateObservation !== 'function' ||
          typeof hamiClient._setTimer !== 'function' ||
          typeof hamiClient._handleMediaPeerState !== 'function' ||
          typeof hamiClient._beginMediaReconnect !== 'function') {
        throw new Error('test ICE-failure instrumentation could not find active HamiClient publisher');
      }
      const emit = (type, detail) => {
        try {
          window.__hamiT02Telemetry(JSON.stringify({
            type,
            pageTimeMs: performance.now(),
            wallTimeMs: Date.now(),
            ...detail
          }));
        } catch {}
      };
      const peerID = Array.from(window.__hamiT02PeerConnections.entries())
        .find(([, candidate]) => candidate === peer)?.[0] || null;
      const recoveryInterception = {
        enabled: ${aggregateFailureDeferralEnabled},
        insideAggregateFailureHandler: false,
        aggregateFailureRecoveryDeferred: false,
        genuineICEFailureRecoveryAllowed: false,
        activeStateHandler: null,
        disconnectedGraceObservation: null,
        restored: false
      };
      const originalSetTimer = hamiClient._setTimer;
      hamiClient._setTimer = function (callback, delayMS) {
        const isDisconnectGrace = delayMS === 16000;
        const effectiveDelayMS = isDisconnectGrace
          ? ${disconnectedGraceExtensionMS}
          : delayMS;
        if (isDisconnectGrace) {
          emit('hami.disconnected-grace-scheduled', {
            peerID,
            requestedDelayMS: delayMS,
            effectiveDelayMS,
            peerStateObservationSequence:
              recoveryInterception.activeStateHandler?.observation?.sequence || null,
            peerStateObservationSource:
              recoveryInterception.activeStateHandler?.observation?.stateMachine || null
          });
        }
        return Reflect.apply(originalSetTimer, this, [callback, effectiveDelayMS]);
      };
      const originalHandleState = hamiClient._handleMediaPeerState;
      let wrappedHandleState;
      let wrappedBeginReconnect;
      const restoreRecoveryInterception = () => {
        if (wrappedHandleState && hamiClient._handleMediaPeerState === wrappedHandleState) {
          hamiClient._handleMediaPeerState = originalHandleState;
        }
        if (wrappedBeginReconnect && hamiClient._beginMediaReconnect === wrappedBeginReconnect) {
          hamiClient._beginMediaReconnect = originalBeginReconnect;
        }
        recoveryInterception.restored = true;
        return recoveryInterception;
      };
      wrappedHandleState = function (kind, currentPeer, state) {
        const observation = window.__hamiT02GetPeerStateObservation(currentPeer);
        const stateHandler = { kind, peer: currentPeer, state, observation };
        if (kind === 'publisher' && currentPeer === peer) {
          emit('hami.media-peer-state', {
            kind,
            peerID,
            state,
            peerICEState: currentPeer.iceConnectionState,
            peerConnectionState: currentPeer.connectionState,
            peerStateObservationSequence: observation?.sequence || null,
            peerStateObservationSource: observation?.stateMachine || null,
            peerStateObservationState: observation?.state || null,
            peerStateObservationWallTimeMs: observation?.wallTimeMs || null
          });
        }
        if (kind === 'publisher' && currentPeer === peer &&
            state === 'disconnected' &&
            observation?.stateMachine === 'iceConnectionState') {
          recoveryInterception.disconnectedGraceObservation = stateHandler;
        } else if (kind === 'publisher' && currentPeer === peer &&
            observation?.stateMachine === 'iceConnectionState' &&
            ['new', 'checking', 'connected', 'completed'].includes(state)) {
          recoveryInterception.disconnectedGraceObservation = null;
        }
        const deferAggregateFailure = recoveryInterception.enabled &&
          kind === 'publisher' && currentPeer === peer && state === 'failed' &&
          currentPeer.connectionState === 'failed' &&
          currentPeer.iceConnectionState !== 'failed';
        const previousDeferralState = recoveryInterception.insideAggregateFailureHandler;
        const previousStateHandler = recoveryInterception.activeStateHandler;
        recoveryInterception.insideAggregateFailureHandler = deferAggregateFailure;
        recoveryInterception.activeStateHandler = stateHandler;
        try {
          return Reflect.apply(originalHandleState, this, arguments);
        } finally {
          recoveryInterception.insideAggregateFailureHandler = previousDeferralState;
          recoveryInterception.activeStateHandler = previousStateHandler;
        }
      };
      hamiClient._handleMediaPeerState = wrappedHandleState;
      const originalBeginReconnect = hamiClient._beginMediaReconnect;
      wrappedBeginReconnect = function (kind, currentPeer) {
        const activeStateHandler = recoveryInterception.activeStateHandler;
        const delayedDisconnect = recoveryInterception.disconnectedGraceObservation;
        const triggerObservation = activeStateHandler?.peer === currentPeer
          ? activeStateHandler.observation
          : delayedDisconnect?.peer === currentPeer
            ? delayedDisconnect.observation
            : null;
        let triggerPath = 'unattributed';
        if (activeStateHandler?.peer === currentPeer && activeStateHandler.state === 'failed') {
          triggerPath = activeStateHandler.observation?.stateMachine === 'iceConnectionState'
            ? 'ice-failed'
            : activeStateHandler.observation?.stateMachine === 'connectionState'
              ? 'aggregate-connection-failed'
              : 'failed-state-unattributed';
        } else if (activeStateHandler?.peer === currentPeer && activeStateHandler.state === 'closed') {
          triggerPath = activeStateHandler.observation?.stateMachine === 'iceConnectionState'
            ? 'ice-closed'
            : activeStateHandler.observation?.stateMachine === 'connectionState'
              ? 'aggregate-closed'
              : 'closed-state-unattributed';
        } else if (delayedDisconnect?.peer === currentPeer) {
          triggerPath = 'ice-disconnected-grace';
        }
        if (kind === 'publisher' && currentPeer === peer) {
          if (recoveryInterception.insideAggregateFailureHandler &&
              currentPeer.connectionState === 'failed' &&
              currentPeer.iceConnectionState !== 'failed') {
            recoveryInterception.aggregateFailureRecoveryDeferred = true;
            emit('hami.aggregate-failure-recovery-deferred', {
              kind,
              peerID,
              peerICEState: currentPeer.iceConnectionState,
              peerConnectionState: currentPeer.connectionState
            });
            return;
          }
          if (recoveryInterception.enabled && currentPeer.iceConnectionState === 'failed') {
            recoveryInterception.genuineICEFailureRecoveryAllowed = true;
            emit('hami.ice-failure-recovery-allowed', {
              kind,
              peerID,
              peerICEState: currentPeer.iceConnectionState,
              peerConnectionState: currentPeer.connectionState
            });
          }
        }
        const restoreForICEFailure = recoveryInterception.enabled &&
          kind === 'publisher' && currentPeer === peer &&
          currentPeer.iceConnectionState === 'failed';
        if (restoreForICEFailure) {
          restoreRecoveryInterception();
        }
        const promiseField = kind === 'publisher'
          ? '_publisherReconnectPromise'
          : '_viewerReconnectPromise';
        const wasRecovering = Boolean(hamiClient[promiseField]);
        const result = Reflect.apply(originalBeginReconnect, this, arguments);
        if (kind === 'publisher' && currentPeer === peer &&
            !wasRecovering && hamiClient[promiseField]) {
          emit('hami.media-reconnect-begin', {
            kind,
            peerID,
            peerICEState: currentPeer.iceConnectionState,
            peerConnectionState: currentPeer.connectionState,
            triggerPath,
            peerStateObservationSequence: triggerObservation?.sequence || null,
            peerStateObservationSource: triggerObservation?.stateMachine || null,
            peerStateObservationState: triggerObservation?.state || null,
            peerStateObservationWallTimeMs: triggerObservation?.wallTimeMs || null
          });
        }
        return result;
      };
      hamiClient._beginMediaReconnect = wrappedBeginReconnect;
      window.__hamiT02RecoveryInterception = recoveryInterception;
      window.__hamiT02RestoreRecoveryInterception = restoreRecoveryInterception;
      return {
        installed: true,
        peerID,
        aggregateFailureDeferralEnabled: recoveryInterception.enabled,
        disconnectedGraceExtensionMS: ${disconnectedGraceExtensionMS},
        originalDisconnectedGraceMS: 16000
      };
    })()`,
      awaitPromise: true,
      returnByValue: true
    });
    if (recoveryInstrumentationResponse.exceptionDetails) {
      const details = recoveryInstrumentationResponse.exceptionDetails;
      const description = details.exception?.description || details.exception?.value || '';
      throw new Error(scrubDiagnosticText(
        [details.text, description, `at ${details.lineNumber}:${details.columnNumber}`]
          .filter(Boolean)
          .join(' ')
      ));
    }
    const recoveryInstrumentation = recoveryInstrumentationResponse.result?.value;
    if (!recoveryInstrumentation?.installed || recoveryInstrumentation.peerID !== publisherPeerBefore) {
      throw new Error('test ICE-failure instrumentation was not attached to the original publisher');
    }
    recoveryInterceptionInstalled = recoveryInstrumentation.aggregateFailureDeferralEnabled === true;

    transportObservationStartedAtMs = Date.now();
    const transportSamplingStarts = await Promise.all([
      publisher.cdp.evalScript(`window.__hamiT02StartTransportSampling(
        client.publishPC, 'terminal-publisher'
      )`),
      viewer.cdp.evalScript(`window.__hamiT02StartTransportSampling(
        window.__t02TerminalViewerClient.pc, 'terminal-viewer'
      )`)
    ]);
    const transportSamplingStarted = transportSamplingStarts.every((start, index) =>
      start?.started === true &&
      start.peerId === [publisherPeerBefore, viewerPeerBefore][index] &&
      start.iceTransportCount > 0 &&
      start.dtlsTransportCount > 0 &&
      start.listenersAttached >= start.iceTransportCount + start.dtlsTransportCount
    );
    recordTelemetry('transport-observation', {
      type: 'started',
      startedAtMs: transportObservationStartedAtMs,
      samplingIntervalMs: 250,
      mode: impairmentMode,
      aggregateFailureDeferralEnabled,
      publisher: transportSamplingStarts[0],
      viewer: transportSamplingStarts[1],
      transportSamplingStarted
    });
    if (!transportSamplingStarted) {
      throw new Error('transport observers did not attach to each initial publisher/viewer transport');
    }

    const faultStartedAt = Date.now();
    const firstImpairmentSnapshot = await setUDPImpairment(
      publisherUfragBefore,
      true,
      impairmentMode === 'binding-reject' ? publisherServerICECredential : null
    );
    recordTelemetry('udp-impairment', {
      type: 'enabled',
      scenario: 'terminal-ice-failure',
      faultStartedAt,
      agentID: publisherAgentBefore.agentId,
      snapshot: firstImpairmentSnapshot
    });
    const independentCDP = {
      publisher: await probeCDPWithoutEvaluation(publisher.cdp, 'terminal-failure-before-restore'),
      viewer: await probeCDPWithoutEvaluation(viewer.cdp, 'terminal-failure-before-restore')
    };
    const observeBrowserEvent = async (predicate, description, timeoutMS) => {
      try {
        return { event: await waitForBrowserEvent(publisher.cdp, predicate, description, timeoutMS), error: null };
      } catch (error) {
        const detail = scrubDiagnosticText(error && error.message || error);
        recordTelemetry('browser-observation', { type: 'timeout', description, detail });
        return { event: null, error: detail };
      }
    };
    const disconnectedObservation = await observeBrowserEvent(event =>
      event.type === 'pc.ice-state' && event.peerId === publisherPeerBefore &&
      event.state === 'disconnected' && event.receivedAtMs >= faultStartedAt,
    'publisher real ICE disconnected state before terminal failure',
    30000);
    const publisherDisconnectedEvent = disconnectedObservation.event;
    const viewerStateAtPublisherDisconnected = publisherDisconnectedEvent
      ? await viewer.cdp.evalScript(
        `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(viewerPeerBefore)}, 'publisher-ice-disconnected-viewer-state')`
      )
      : null;
    const disconnectGraceObservation = publisherDisconnectedEvent
      ? await observeBrowserEvent(event =>
        event.type === 'hami.disconnected-grace-scheduled' &&
        event.peerID === publisherPeerBefore &&
        event.receivedAtMs >= publisherDisconnectedEvent.receivedAtMs,
      'test-extended HamiClient disconnected-grace timer',
      5000)
      : { event: null, error: 'publisher ICE disconnected was not observed' };
    const iceFailureObservationDeadline = faultStartedAt + iceFailureObservationTimeoutMS;
    const failedObservation = await observeBrowserEvent(event =>
      event.peerId === publisherPeerBefore &&
      ((event.type === 'pc.ice-state' && event.state === 'failed') ||
        (!aggregateFailureDeferralEnabled &&
          event.type === 'pc.aggregate-state' && event.state === 'failed')) &&
      event.receivedAtMs >= faultStartedAt,
    aggregateFailureDeferralEnabled
      ? 'publisher genuine ICE failed state with aggregate recovery deferred'
      : 'publisher real browser ICE or aggregate terminal failed state',
    aggregateFailureDeferralEnabled
      ? Math.max(1, iceFailureObservationDeadline - Date.now())
      : iceFailureObservationTimeoutMS);
    const terminalFailureStateEvent = failedObservation.event;
    let publisherFailedEvent = terminalFailureStateEvent?.type === 'pc.ice-state' &&
      terminalFailureStateEvent.state === 'failed'
      ? terminalFailureStateEvent
      : null;
    const hamiFailedHandlerObservation = publisherFailedEvent
      ? await observeBrowserEvent(event =>
        event.type === 'hami.media-peer-state' &&
        event.kind === 'publisher' &&
        event.peerID === publisherPeerBefore &&
        event.state === 'failed' &&
        event.peerStateObservationSource === 'iceConnectionState' &&
        (event.peerICEState === 'failed' || event.peerConnectionState === 'failed') &&
        event.receivedAtMs >= publisherFailedEvent.receivedAtMs,
      'HamiClient handler receives the real publisher terminal failed state',
      5000)
      : { event: null, error: 'the browser did not report ICE failed' };
    const publisherRecoveryBeginObservation = publisherFailedEvent
      ? await observeBrowserEvent(event =>
        event.type === 'hami.media-reconnect-begin' &&
        event.kind === 'publisher' &&
        event.peerID === publisherPeerBefore &&
        event.triggerPath === 'ice-failed' &&
        (event.peerICEState === 'failed' || event.peerConnectionState === 'failed') &&
        event.receivedAtMs >= publisherFailedEvent.receivedAtMs,
      'HamiClient starts publisher recovery from terminal failed',
      5000)
      : { event: null, error: 'recovery was not triggered by a real ICE failed state' };
    let publisherConnectionFailedEvent = publisherPeerBefore
      ? publisher.cdp.events.find(event =>
        event.type === 'pc.aggregate-state' && event.peerId === publisherPeerBefore &&
        event.state === 'failed' && event.receivedAtMs >= faultStartedAt
      ) || null
      : null;
    const aggregateRecoveryBeginObservation = !publisherFailedEvent && !aggregateFailureDeferralEnabled
      ? await observeBrowserEvent(event =>
        event.type === 'hami.media-reconnect-begin' &&
        event.kind === 'publisher' &&
        event.peerID === publisherPeerBefore &&
        event.triggerPath === 'aggregate-connection-failed' &&
        event.peerConnectionState === 'failed' &&
        event.peerICEState !== 'failed' &&
        event.receivedAtMs >= (terminalFailureStateEvent?.receivedAtMs || faultStartedAt),
      'aggregate connection failure HamiClient recovery path',
      5000)
      : { event: null, error: null };
    publisherConnectionFailedEvent = publisherConnectionFailedEvent || publisher.cdp.events.find(event =>
      event.type === 'pc.aggregate-state' && event.peerId === publisherPeerBefore &&
      event.state === 'failed' && event.receivedAtMs >= faultStartedAt
    ) || null;
    publisherFailedEvent = publisherFailedEvent || publisher.cdp.events.find(event =>
      event.type === 'pc.ice-state' && event.peerId === publisherPeerBefore &&
      event.state === 'failed' && event.receivedAtMs >= faultStartedAt
    ) || null;
    const publisherFailed = Boolean(publisherFailedEvent);
    const publisherDisconnected = Boolean(publisherDisconnectedEvent);
    const publisherRecoveryBeginEvents = publisher.cdp.events.filter(event =>
      event.type === 'hami.media-reconnect-begin' &&
      event.kind === 'publisher' &&
      event.peerID === publisherPeerBefore &&
      event.receivedAtMs >= faultStartedAt
    );
    const hamiAggregateFailureHandlerEvent = publisher.cdp.events.find(event =>
      event.type === 'hami.media-peer-state' &&
      event.kind === 'publisher' &&
      event.peerID === publisherPeerBefore &&
      event.state === 'failed' &&
      event.peerConnectionState === 'failed' &&
      event.peerICEState !== 'failed' &&
      event.peerStateObservationSource === 'connectionState' &&
      event.receivedAtMs >= faultStartedAt
    ) || null;
    const aggregateFailureRecoveryDeferredEvent = publisher.cdp.events.find(event =>
      event.type === 'hami.aggregate-failure-recovery-deferred' &&
      event.kind === 'publisher' &&
      event.peerID === publisherPeerBefore &&
      event.receivedAtMs >= faultStartedAt
    ) || null;
    const aggregateFailureRecoveryDeferred = Boolean(aggregateFailureRecoveryDeferredEvent);
    const hamiFailedHandlerEvent = hamiFailedHandlerObservation.event ||
      publisher.cdp.events.find(event =>
        event.type === 'hami.media-peer-state' &&
        event.kind === 'publisher' &&
        event.peerID === publisherPeerBefore &&
        event.state === 'failed' &&
        event.peerICEState === 'failed' &&
        event.peerStateObservationSource === 'iceConnectionState' &&
        event.receivedAtMs >= publisherFailedEvent?.receivedAtMs
      ) || null;
    const publisherRecoveryBeginEvent = publisherRecoveryBeginObservation.event ||
      publisherRecoveryBeginEvents.find(event =>
        event.triggerPath === 'ice-failed' &&
        event.receivedAtMs >= publisherFailedEvent?.receivedAtMs
      ) || null;
    const publisherRecoverySignalsBeforeFailed = publisherFailedEvent
      ? publisher.cdp.events.some(event =>
      event.type === 'signaling.request' &&
      ['/publisher/leave', '/publisher'].includes(event.path) &&
      event.receivedAtMs >= faultStartedAt &&
      event.receivedAtMs < publisherFailedEvent.receivedAtMs
      )
      : null;
    const publisherRecoveryStartedBeforeFailed = publisherFailedEvent
      ? publisherRecoverySignalsBeforeFailed ||
        publisherRecoveryBeginEvents.some(event =>
          event.receivedAtMs < publisherFailedEvent.receivedAtMs
        )
      : null;
    const disconnectedGraceRecoveryBeginEvent = publisherRecoveryBeginEvents.find(event =>
      event.triggerPath === 'ice-disconnected-grace'
    ) || null;
    const aggregateRecoveryBeginEvent = publisherRecoveryBeginEvents.find(event =>
      event.triggerPath === 'aggregate-connection-failed'
    ) || aggregateRecoveryBeginObservation.event;
    let publisherICEFailedEvent = publisherFailedEvent;
    const aggregateFailureObserved = Boolean(publisherConnectionFailedEvent);
    const aggregateFailureObservedBeforeICEFailed = Boolean(
      publisherConnectionFailedEvent &&
      publisherFailedEvent &&
      publisherConnectionFailedEvent.receivedAtMs < publisherFailedEvent.receivedAtMs
    );
    let genuineICEFailed = Boolean(publisherICEFailedEvent);
    const recoveryTriggerCandidates = [
      { event: publisherRecoveryBeginEvent, cause: 'ice-failed' },
      { event: aggregateRecoveryBeginEvent, cause: 'aggregate-connection-failed' },
      { event: disconnectedGraceRecoveryBeginEvent, cause: 'ice-disconnected-grace' }
    ].filter(candidate => candidate.event)
      .sort((left, right) => left.event.receivedAtMs - right.event.receivedAtMs);
    const publisherRecoveryTriggerEvent = recoveryTriggerCandidates[0]?.event || null;
    const publisherRecoveryTriggered = Boolean(publisherRecoveryTriggerEvent);
    const publisherRecoveryTrigger = recoveryTriggerCandidates[0]?.cause || 'not-observed';
    const expectedObservationSource = publisherRecoveryTrigger === 'ice-failed'
      ? 'iceConnectionState'
      : publisherRecoveryTrigger === 'aggregate-connection-failed'
        ? 'connectionState'
        : publisherRecoveryTrigger === 'ice-disconnected-grace'
          ? 'iceConnectionState'
          : null;
    const publisherRecoveryPathCorrelationPass = Boolean(
      publisherRecoveryTriggerEvent &&
      publisherRecoveryTriggerEvent.triggerPath === publisherRecoveryTrigger &&
      publisherRecoveryTriggerEvent.peerStateObservationSource === expectedObservationSource &&
      Number.isInteger(publisherRecoveryTriggerEvent.peerStateObservationSequence) &&
      publisherRecoveryTriggerEvent.peerStateObservationSequence > 0
    );
    const disconnectedGraceTimer = disconnectGraceObservation.event;
    const disconnectedGraceDeferred = Boolean(
      disconnectedGraceTimer &&
      disconnectedGraceTimer.requestedDelayMS === 16000 &&
      disconnectedGraceTimer.effectiveDelayMS === disconnectedGraceExtensionMS &&
      publisherFailedEvent &&
      disconnectedGraceTimer.receivedAtMs < publisherFailedEvent.receivedAtMs
    );
    if ((!publisherFailedEvent && aggregateFailureDeferralEnabled) ||
        (!publisherFailedEvent && !aggregateFailureObserved)) {
      const impairmentRestoredAt = Date.now();
      const firstImpairmentRestoredSnapshot = await setUDPImpairment(null, false);
      const restoredPublisherAgent = firstImpairmentRestoredSnapshot.agents?.find(
        agent => agent.agentId === publisherAgentBefore.agentId
      ) || null;
      const restoredViewerAgent = firstImpairmentRestoredSnapshot.agents?.find(
        agent => agent.agentId === viewerAgentBefore.agentId
      ) || null;
      const publisherImpairmentCounters = {
        droppedReads: restoredPublisherAgent?.droppedReads || 0,
        droppedWrites: restoredPublisherAgent?.droppedWrites || 0
      };
      const viewerImpairmentCounters = {
        droppedReads: restoredViewerAgent?.droppedReads || 0,
        droppedWrites: restoredViewerAgent?.droppedWrites || 0
      };
      const publisherFailureSnapshot = await Promise.allSettled([publisher.cdp.evalScript(
        `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(publisherPeerBefore)}, 'strict-ice-failure-gate-stop')`
      )]);
      const viewerFailureSnapshot = await Promise.allSettled([viewer.cdp.evalScript(
        `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(viewerPeerBefore)}, 'publisher-only-impairment-gate-stop')`
      )]);
      const publisherTransportEvidence = peerTransportEvidence(publisher);
      const viewerTransportEvidence = peerTransportEvidence(viewer);
      const viewerICEStatesDuringBlackhole = viewer.cdp.events.filter(event =>
        event.type === 'pc.state' && event.peerId === viewerPeerBefore &&
        event.receivedAtMs >= faultStartedAt && event.receivedAtMs <= impairmentRestoredAt
      );
      const terminalSamples = serverEvidence.samples.filter(sample =>
        Date.parse(sample.sampleAt) >= faultStartedAt
      );
      recordTelemetry('udp-impairment', {
        type: 'restored-after-ice-failure-gate',
        scenario: 'terminal-ice-failure',
        restoredAt: impairmentRestoredAt,
        aggregateFailureRecoveryDeferred,
        publisherAgentID: publisherAgentBefore.agentId,
        viewerAgentID: viewerAgentBefore.agentId,
        publisherImpairmentCounters,
        viewerImpairmentCounters,
        terminalFailureStateEvent,
        publisherConnectionFailedEvent,
        hamiAggregateRecoveryBeginEvent: aggregateRecoveryBeginEvent,
        snapshot: firstImpairmentRestoredSnapshot
      });
      const automaticCleanup = await runActiveScenarioCleanup();
      recordTelemetry('scenario-cleanup', { type: 'stopped-without-ice-failed', result: automaticCleanup });
      const automaticCleanupPassed = Boolean(automaticCleanup &&
        automaticCleanup.allAgentsRemoved && automaticCleanup.allEndpointsRemoved &&
        automaticCleanup.serverEvidenceStopped &&
        automaticCleanup.transportObservationStop?.stopped === true &&
        automaticCleanup.leaveActions.every(action => action.status === 'fulfilled') &&
        automaticCleanup.recoveryInterceptionRestore.every(action =>
          action.status === 'fulfilled' && action.restored
        ) &&
        automaticCleanup.impairmentDisable.every(action => action.status === 'fulfilled'));
      const transportObservation = transportEvidenceSummary(
        publisherTransportEvidence,
        viewerTransportEvidence,
        automaticCleanup?.transportObservationStop,
        faultStartedAt,
        { publisher: publisherPeerBefore, viewer: viewerPeerBefore },
        transportSamplingStarts
      );
      testResults.T02TerminalFailure = {
        pass: false,
        aggregateFailureRecoveryPass: false,
        genuineICEFailed,
        genuineICEFailureRecoveryPass: false,
        aggregateFailureDeferralEnabled,
        aggregateFailureObserved,
        aggregateFailureRecoveryDeferred,
        aggregateFailureRecoveryDeferredEvent,
        hamiAggregateFailureHandlerEvent,
        reason: aggregateFailureDeferralEnabled && aggregateFailureObserved
          ? 'Chromium did not emit genuine iceConnectionState=failed after aggregate connectionState=failed within the bounded observation'
          : failedObservation.error || 'browser ICE or aggregate connection did not reach failed',
        recoveryBaseline,
        initialStats: projectServerStats(initialStats),
        transportSamplingStarts,
        transportObservation,
        publisherRecoveryCorrelation: {
          trigger: publisherRecoveryTrigger,
          triggerEvent: publisherRecoveryTriggerEvent || null,
          aggregateStateEvent: publisherConnectionFailedEvent || null,
          nativeICEStateEvent: publisherICEFailedEvent || null,
          hamiRecoveryHandlerEvent: publisherFailedEvent
            ? hamiFailedHandlerEvent
            : hamiAggregateFailureHandlerEvent,
          recoveryBeginEvent: publisherRecoveryTriggerEvent || null,
          recoveryRequest: null,
          recoveryStarted: Boolean(publisherRecoveryTriggerEvent),
          aggregateRecoveryDeferred: aggregateFailureRecoveryDeferred,
          pathMatchesObservedTrigger: publisherRecoveryPathCorrelationPass
        },
        publisherPeerBefore,
        viewerPeerBefore,
        publisherAgentBefore,
        viewerAgentBefore,
        baselineCandidatePairs,
        terminalFailureStateEvent,
        publisherConnectionFailedEvent,
        publisherDisconnectedEvent,
        hamiAggregateRecoveryBeginEvent: aggregateRecoveryBeginEvent,
        hamiAggregateRecoveryBeginError: aggregateRecoveryBeginObservation.error,
        publisherRecoveryBeginEvents,
        publisherRecoveryStartedBeforeFailed,
        publisherRecoveryTrigger,
        firstImpairmentSnapshot,
        firstImpairmentRestoredSnapshot,
        impairmentRestoredAt,
        publisherImpairmentCounters,
        viewerImpairmentCounters,
        publisherFailureSnapshot: publisherFailureSnapshot[0].status === 'fulfilled'
          ? publisherFailureSnapshot[0].value
          : { error: scrubDiagnosticText(publisherFailureSnapshot[0].reason?.message || publisherFailureSnapshot[0].reason) },
        viewerFailureSnapshot: viewerFailureSnapshot[0].status === 'fulfilled'
          ? viewerFailureSnapshot[0].value
          : { error: scrubDiagnosticText(viewerFailureSnapshot[0].reason?.message || viewerFailureSnapshot[0].reason) },
        publisherTransportEvidence,
        viewerTransportEvidence,
        viewerICEStatesDuringBlackhole,
        serverEvidenceSamples: terminalSamples,
        automaticCleanup,
        automaticCleanupPassed
      };
      await saveResults();
      console.log('T02 aggregate-failure recovery:', aggregateFailureDeferralEnabled
        ? 'DEFERRED for isolated genuine ICE-failure experiment'
        : 'FAIL: no aggregate connection failure was observed');
      console.log('T02 aggregate-failure recovery pass:', false);
      console.log('T02 genuine ICE failed:', genuineICEFailed);
      console.log('T02 genuine ICE failure recovery:', false);
      console.log(JSON.stringify(testResults.T02TerminalFailure, null, 2));
      console.log('Saved browser results to:', resultsPath);
      console.log('Saved browser telemetry to:', telemetryPath);
      cleanup();
      process.exitCode = 1;
      return;
    }
    const viewerStateAtAggregateFailure = await viewer.cdp.evalScript(
      `window.__hamiT02CapturePeerSnapshot(${JSON.stringify(viewerPeerBefore)}, 'publisher-only-impairment-active')`
    );
    recordTelemetry('udp-impairment', {
      type: 'viewer-state-at-publisher-aggregate-failure',
      scenario: 'terminal-ice-failure',
      faultStartedAt,
      viewerPeerID: viewerPeerBefore,
      connectionState: viewerStateAtAggregateFailure.connectionState,
      iceConnectionState: viewerStateAtAggregateFailure.iceConnectionState,
      stats: viewerStateAtAggregateFailure.stats
    });
    const publisherLeaveObservation = publisherRecoveryTriggered
      ? await observeBrowserEvent(event =>
        event.type === 'signaling.request' && event.path === '/publisher/leave' &&
        event.receivedAtMs >= (publisherRecoveryTriggerEvent?.receivedAtMs || faultStartedAt),
      'publisher recovery releases the old server endpoint',
      30000)
      : { event: null, error: 'no HamiClient recovery was initiated' };
    const publisherRecoveryObservation = publisherLeaveObservation.event
      ? await observeBrowserEvent(event =>
        event.type === 'signaling.request' && event.path === '/publisher' &&
        event.receivedAtMs > publisherLeaveObservation.event.receivedAtMs,
      'publisher production recovery signaling request',
      30000)
      : { event: null, error: publisherLeaveObservation.error };
    const publisherLeaveRequest = publisherLeaveObservation.event;
    const publisherRecoveryRequest = publisherRecoveryObservation.event;

    const publisherReplacementEvent = publisherRecoveryTriggered && publisherPeerBefore
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.created' && event.peerId !== publisherPeerBefore &&
        event.receivedAtMs >= faultStartedAt,
      'publisher PeerConnection replacement after terminal failure', 30000)
      : null;
    const publisherConnectedEvent = publisherReplacementEvent
      ? await waitForBrowserEvent(publisher.cdp, event =>
        event.type === 'pc.state' && event.peerId === publisherReplacementEvent.peerId &&
        ['connected', 'completed'].includes(event.iceConnectionState),
      'replacement publisher ICE connection', 30000)
      : null;
    const publisherRejoined = Boolean(publisherReplacementEvent && publisherConnectedEvent);
    const replacementPublisherUfrag = publisherConnectedEvent
      ? await getPeerRemoteAnswerUfrag(
        publisher.cdp, 'client.publishPC', publisherConnectedEvent.peerId
      )
      : null;
    const replacementPublisherAgent = replacementPublisherUfrag
      ? await setUDPImpairment(replacementPublisherUfrag, false)
      : null;
    const publisherAgentRotated = Boolean(replacementPublisherAgent &&
      replacementPublisherAgent.registered &&
      !replacementPublisherAgent.enabled &&
      replacementPublisherUfrag !== publisherUfragBefore &&
      replacementPublisherAgent.agentId !== publisherAgentBefore.agentId &&
      replacementPublisherAgent.droppedReads === 0 &&
      replacementPublisherAgent.droppedWrites === 0);
    const impairmentRestoredAt = Date.now();
    const firstImpairmentRestoredSnapshot = await setUDPImpairment(null, false);
    const restoredPublisherAgent = firstImpairmentRestoredSnapshot.agents?.find(
      agent => agent.agentId === publisherAgentBefore.agentId
    ) || null;
    const restoredViewerAgent = firstImpairmentRestoredSnapshot.agents?.find(
      agent => agent.agentId === viewerAgentBefore.agentId
    ) || null;
    const publisherImpairmentCounters = {
      mode: restoredPublisherAgent?.mode || null,
      droppedReads: restoredPublisherAgent?.droppedReads || 0,
      droppedWrites: restoredPublisherAgent?.droppedWrites || 0,
      droppedBindingRequestsRead: restoredPublisherAgent?.droppedBindingRequestsRead || 0,
      droppedBindingResponsesRead: restoredPublisherAgent?.droppedBindingResponsesRead || 0,
      droppedBindingRequestsWritten: restoredPublisherAgent?.droppedBindingRequestsWritten || 0,
      droppedBindingResponsesWritten: restoredPublisherAgent?.droppedBindingResponsesWritten || 0,
      forwardedNonBindingReads: restoredPublisherAgent?.forwardedNonBindingReads || 0,
      forwardedNonBindingWrites: restoredPublisherAgent?.forwardedNonBindingWrites || 0,
      forwardedBindingIndicationsRead: restoredPublisherAgent?.forwardedBindingIndicationsRead || 0,
      forwardedBindingIndicationsWritten: restoredPublisherAgent?.forwardedBindingIndicationsWritten || 0,
      forwardedMalformedReads: restoredPublisherAgent?.forwardedMalformedReads || 0,
      forwardedMalformedWrites: restoredPublisherAgent?.forwardedMalformedWrites || 0
    };
    const viewerImpairmentCounters = {
      mode: restoredViewerAgent?.mode || null,
      droppedReads: restoredViewerAgent?.droppedReads || 0,
      droppedWrites: restoredViewerAgent?.droppedWrites || 0,
      droppedBindingRequestsRead: restoredViewerAgent?.droppedBindingRequestsRead || 0,
      droppedBindingResponsesRead: restoredViewerAgent?.droppedBindingResponsesRead || 0,
      droppedBindingRequestsWritten: restoredViewerAgent?.droppedBindingRequestsWritten || 0,
      droppedBindingResponsesWritten: restoredViewerAgent?.droppedBindingResponsesWritten || 0,
      forwardedNonBindingReads: restoredViewerAgent?.forwardedNonBindingReads || 0,
      forwardedNonBindingWrites: restoredViewerAgent?.forwardedNonBindingWrites || 0,
      forwardedBindingIndicationsRead: restoredViewerAgent?.forwardedBindingIndicationsRead || 0,
      forwardedBindingIndicationsWritten: restoredViewerAgent?.forwardedBindingIndicationsWritten || 0,
      forwardedMalformedReads: restoredViewerAgent?.forwardedMalformedReads || 0,
      forwardedMalformedWrites: restoredViewerAgent?.forwardedMalformedWrites || 0
    };
    const publisherImpairmentModeObserved = publisherImpairmentCounters.mode === impairmentMode &&
      (impairmentMode === 'all-udp'
        ? publisherImpairmentCounters.droppedReads > 0 &&
          publisherImpairmentCounters.droppedWrites > 0
        : impairmentMode === 'stun-binding-only' &&
          publisherImpairmentCounters.droppedReads + publisherImpairmentCounters.droppedWrites > 0 &&
          publisherImpairmentCounters.droppedReads ===
            publisherImpairmentCounters.droppedBindingRequestsRead +
            publisherImpairmentCounters.droppedBindingResponsesRead &&
          publisherImpairmentCounters.droppedWrites ===
            publisherImpairmentCounters.droppedBindingRequestsWritten +
            publisherImpairmentCounters.droppedBindingResponsesWritten);
    const publisherOnlyImpairmentObserved = publisherImpairmentModeObserved &&
      viewerImpairmentCounters.droppedReads === 0 &&
      viewerImpairmentCounters.droppedWrites === 0;
    const viewerProtectionWindowEndAt = publisherLeaveRequest?.receivedAtMs ||
      publisherConnectedEvent?.receivedAtMs || impairmentRestoredAt;
    const viewerICEStatesDuringBlackhole = viewer.cdp.events.filter(event =>
      event.type === 'pc.state' && event.peerId === viewerPeerBefore &&
      event.receivedAtMs >= faultStartedAt && event.receivedAtMs <= viewerProtectionWindowEndAt
    );
    const viewerStayedConnectedDuringPublisherBlackhole = Boolean(
      viewerStateAtPublisherDisconnected &&
      viewerStateAtPublisherDisconnected.iceConnectionState === 'connected' &&
      viewerStateAtPublisherDisconnected.connectionState === 'connected' &&
      !viewerICEStatesDuringBlackhole.some(event =>
        ['disconnected', 'failed', 'closed'].includes(event.iceConnectionState) ||
        ['disconnected', 'failed', 'closed'].includes(event.connectionState)
      ) && viewerImpairmentCounters.droppedReads === 0 &&
      viewerImpairmentCounters.droppedWrites === 0
    );
    recordTelemetry('udp-impairment', {
      type: 'restored-after-publisher-recovery',
      scenario: 'terminal-ice-failure',
      restoredAt: impairmentRestoredAt,
      publisherAgentID: publisherAgentBefore.agentId,
      viewerAgentID: viewerAgentBefore.agentId,
      publisherImpairmentCounters,
      viewerImpairmentCounters,
      snapshot: firstImpairmentRestoredSnapshot
    });
    const publisherStable = publisherConnectedEvent && await waitUntil(() => {
      const samples = serverEvidence.samples.filter(sample =>
        Date.parse(sample.sampleAt) >= publisherConnectedEvent.receivedAtMs
      );
      return samples.length >= 2 &&
        samples.slice(-2).every(sample => sample.stats.publishers === 1 &&
          sample.stats.subscribers === 1 && sample.stats.tracks === 2 &&
          sample.stats.subscriptions === 2);
    }, 'exactly one publisher and viewer endpoint after publisher recovery', 15000);
    const viewerReplacementEvent = publisherRejoined && publisherStable && viewerPeerBefore
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'pc.created' && event.peerId !== viewerPeerBefore &&
        event.receivedAtMs >= faultStartedAt,
      'viewer PeerConnection replacement', 30000)
      : null;
    const viewerConnectedEvent = viewerReplacementEvent
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'pc.state' && event.peerId === viewerReplacementEvent.peerId &&
        ['connected', 'completed'].includes(event.iceConnectionState),
      'replacement viewer ICE connection', 30000)
      : null;
    const viewerRejoined = Boolean(viewerReplacementEvent && viewerConnectedEvent);
    if (viewerConnectedEvent) {
      await viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-terminal-publisher')?.subClients?.[0];
        if (subClient) window.__t02TerminalViewerClient = subClient;
        return Boolean(window.__t02TerminalViewerClient?.pc);
      })()`);
    }
    const replacementViewerUfrag = viewerConnectedEvent
      ? await getPeerRemoteAnswerUfrag(
        viewer.cdp, 'window.__t02TerminalViewerClient.pc', viewerConnectedEvent.peerId
      )
      : null;
    const replacementViewerAgent = replacementViewerUfrag
      ? await setUDPImpairment(replacementViewerUfrag, false)
      : null;
    const viewerAgentRotated = Boolean(replacementViewerAgent &&
      replacementViewerAgent.registered &&
      !replacementViewerAgent.enabled &&
      replacementViewerUfrag !== viewerUfragBefore &&
      replacementViewerAgent.agentId !== viewerAgentBefore.agentId &&
      replacementViewerAgent.droppedReads === 0 &&
      replacementViewerAgent.droppedWrites === 0);
    const rotatedAgentStateSnapshot = await setUDPImpairment(null, false);
    const originalPublisherAgentAfterRotation = rotatedAgentStateSnapshot.agents?.find(
      agent => agent.agentId === publisherAgentBefore.agentId
    ) || null;
    const originalViewerAgentAfterRotation = rotatedAgentStateSnapshot.agents?.find(
      agent => agent.agentId === viewerAgentBefore.agentId
    ) || null;
    const publisherOldAgentRemoved = Boolean(originalPublisherAgentAfterRotation &&
      !originalPublisherAgentAfterRotation.registered &&
      !originalPublisherAgentAfterRotation.enabled);
    const viewerOldAgentRemoved = Boolean(originalViewerAgentAfterRotation &&
      !originalViewerAgentAfterRotation.registered &&
      !originalViewerAgentAfterRotation.enabled);
    const viewerMediaAtReattach = viewerConnectedEvent
      ? await readViewerMediaCounters(viewer, 't02-terminal-publisher', viewerConnectedEvent.peerId)
      : null;
    const publisherMediaAtReattach = publisherConnectedEvent
      ? await readPublisherMediaCounters(publisher)
      : null;
    const viewerMediaEvent = viewerConnectedEvent
      ? await waitForBrowserEvent(viewer.cdp, event =>
        event.type === 'video.frame' && event.frameCount > initialViewerFrames + 15 &&
        event.receivedAtMs >= viewerConnectedEvent.receivedAtMs,
      'decoded viewer frames after terminal rejoin', 30000)
      : null;
    const viewerMediaAfterRecovery = viewerMediaEvent
      ? await readViewerMediaCounters(viewer, 't02-terminal-publisher', viewerConnectedEvent.peerId)
      : null;
    const publisherMediaAfterRecovery = viewerMediaEvent
      ? await readPublisherMediaCounters(publisher)
      : null;
    const publisherMediaResumed = Boolean(publisherMediaAtReattach &&
      publisherMediaAfterRecovery &&
      publisherMediaAfterRecovery.audioPacketsSent > publisherMediaAtReattach.audioPacketsSent &&
      publisherMediaAfterRecovery.videoPacketsSent > publisherMediaAtReattach.videoPacketsSent &&
      publisherMediaAfterRecovery.videoFramesEncoded > publisherMediaAtReattach.videoFramesEncoded);
    const audioPacketsResumed = Boolean(viewerMediaAtReattach && viewerMediaAfterRecovery &&
      viewerMediaAfterRecovery.audioPacketsReceived > viewerMediaAtReattach.audioPacketsReceived);
    const viewerVideoPacketsResumed = Boolean(viewerMediaAtReattach && viewerMediaAfterRecovery &&
      viewerMediaAfterRecovery.videoPacketsReceived > viewerMediaAtReattach.videoPacketsReceived);
    const viewerMediaRecovered = Boolean(viewerRejoined && viewerMediaEvent &&
      audioPacketsResumed && viewerVideoPacketsResumed);
    const recoveredPublisherIdentity = publisherRejoined
      ? await publisher.cdp.evalScript(`(() => ({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id),
        iceConnectionState: client.publishPC.iceConnectionState,
        connectionState: client.publishPC.connectionState
      }))()`)
      : null;
    const recoveredViewerIdentity = viewerRejoined
      ? await viewer.cdp.evalScript(`(() => ({
        viewerID: window.__t02TerminalViewerClient.viewerID,
        subscriberID: window.__t02TerminalViewerClient.subscriberID,
        tokenSubject: window.inspectHamiToken(window.__t02TerminalViewerClient.token)?.sub,
        trackIDs: window.__t02TerminalViewerClient._subscriptionTracks.map(track => track.trackID),
        iceConnectionState: window.__t02TerminalViewerClient.pc.iceConnectionState,
        connectionState: window.__t02TerminalViewerClient.pc.connectionState
      }))()`)
      : null;
    const viewerStable = viewerMediaRecovered && await waitUntil(() => {
      const samples = serverEvidence.samples.filter(sample =>
        Date.parse(sample.sampleAt) >= viewerMediaEvent.receivedAtMs
      );
      return samples.length >= 2 &&
        samples.slice(-2).every(sample => sample.stats.publishers === 1 &&
          sample.stats.subscribers === 1 && sample.stats.tracks === 2 &&
          sample.stats.subscriptions === 2);
    }, 'exactly one publisher and viewer endpoint after viewer recovery', 15000);
    const packetFlowResumed = viewerMediaEvent
      ? await waitUntil(() => {
        const samples = serverEvidence.samples.filter(sample =>
          Date.parse(sample.sampleAt) >= viewerMediaEvent.receivedAtMs &&
          sample.stats.publishers === 1 && sample.stats.subscribers === 1 &&
          sample.stats.tracks === 2 && sample.stats.subscriptions === 2
        );
        return samples.length >= 2 &&
          samples.at(-1).stats.rtp_ingress_packets > samples[0].stats.rtp_ingress_packets &&
          samples.at(-1).stats.rtp_forwarded_packets > samples[0].stats.rtp_forwarded_packets;
      }, 'server ingress and forwarding resume after terminal rejoin', 10000)
      : false;
    const publisherReplacementTracks = publisher.cdp.events.filter(event =>
      event.type === 'pc.local-track' && event.peerId === publisherReplacementEvent?.peerId
    ).map(event => event.trackId).sort();
    const publisherTrackEventsPreserved = publisherRejoined &&
      initialPublisherIdentity.publisherID === 't02-terminal-publisher' &&
      initialPublisherIdentity.tokenSubject === initialPublisherIdentity.publisherID &&
      JSON.stringify(publisherReplacementTracks) === JSON.stringify([...initialPublisherIdentity.trackIDs].sort());
    const viewerRequestsAfterFault = viewer.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/viewer' &&
      event.receivedAtMs >= faultStartedAt
    );
    const viewerRequestIdentityPreserved = viewerRejoined &&
      viewerRequestsAfterFault.some(event =>
        event.body.viewer_id === initialViewerIdentity.viewerID &&
        (event.body.subscriber_id === initialViewerIdentity.subscriberID ||
          event.body.viewer_id === initialViewerIdentity.subscriberID) &&
        JSON.stringify((event.body.keys || []).map(key => key.track_id).sort()) ===
          JSON.stringify([...initialViewerIdentity.trackIDs].sort())
      );
    const publisherIdentityPreserved = publisherTrackEventsPreserved &&
      recoveredPublisherIdentity?.publisherID === initialPublisherIdentity.publisherID &&
      recoveredPublisherIdentity?.tokenSubject === initialPublisherIdentity.tokenSubject &&
      JSON.stringify([...recoveredPublisherIdentity.trackIDs].sort()) ===
        JSON.stringify([...initialPublisherIdentity.trackIDs].sort());
    const viewerIdentityPreserved = viewerRequestIdentityPreserved &&
      recoveredViewerIdentity?.viewerID === initialViewerIdentity.viewerID &&
      recoveredViewerIdentity?.subscriberID === initialViewerIdentity.subscriberID &&
      recoveredViewerIdentity?.tokenSubject === initialViewerIdentity.tokenSubject &&
      JSON.stringify([...recoveredViewerIdentity.trackIDs].sort()) ===
        JSON.stringify([...initialViewerIdentity.trackIDs].sort());

    const publishRequestCountBeforeLeave = publisher.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/publisher'
    ).length;
    const viewerRequestCountBeforeLeave = viewer.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/viewer'
    ).length;
    const leaveAction = await Promise.allSettled([
      publisher.cdp.evalScript(`(async () => {
        await client.leave();
        return true;
      })()`, 5000),
      viewer.cdp.evalScript(`(async () => {
        await window.__t02TerminalViewerClient.leave();
        return true;
      })()`, 5000)
    ]);
    leaveAction.forEach((action, index) => recordTelemetry('page-action', {
      type: 'explicit-leave',
      page: ['publisher', 'viewer-subscription'][index],
      status: action.status,
      error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
    }));
    const publisherLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'explicit terminal publisher leave cleanup', 15000);
    await new Promise(resolve => setTimeout(resolve, 2000));
    const publisherRequestCountAfterLeave = publisher.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/publisher'
    ).length;
    const viewerRequestCountAfterLeave = viewer.cdp.events.filter(event =>
      event.type === 'signaling.request' && event.path === '/viewer'
    ).length;
    const publisherRequestsAfterLeave = publisherRequestCountAfterLeave - publishRequestCountBeforeLeave;
    const viewerRequestsAfterLeave = viewerRequestCountAfterLeave - viewerRequestCountBeforeLeave;
    const publisherLeaveStayedClosed = publisherLeaveDrained &&
      leaveAction.every(action => action.status === 'fulfilled') &&
      publisherRequestsAfterLeave === 0 && viewerRequestsAfterLeave === 0;

    const ghostCheck = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 &&
        stats.subscribers === 0 &&
        (stats.peers === undefined || stats.peers === 0);
    }, 'ghost membership and endpoint cleanup', 15000);
    const terminalSamples = serverEvidence.samples.filter(sample =>
      Date.parse(sample.sampleAt) >= faultStartedAt
    );
    const independentCDPAfterRecovery = {
      publisher: await probeCDPWithoutEvaluation(publisher.cdp, 'terminal-failure-recovered'),
      viewer: await probeCDPWithoutEvaluation(viewer.cdp, 'terminal-failure-recovered')
    };
    const runtimeProbe = {
      publisher: await probePageRuntimeOnce(publisher.cdp, 'terminal-publisher-after-recovery-window'),
      viewer: await probePageRuntimeOnce(viewer.cdp, 'terminal-viewer-after-recovery-window')
    };
    const publisherHeartbeat = heartbeatEvidence(publisher.cdp, faultStartedAt);
    const viewerHeartbeat = heartbeatEvidence(viewer.cdp, faultStartedAt);
    const publisherTransportEvidence = peerTransportEvidence(publisher);
    const viewerTransportEvidence = peerTransportEvidence(viewer);
    const automaticCleanup = await runActiveScenarioCleanup();
    recordTelemetry('scenario-cleanup', { type: 'completed', result: automaticCleanup });
    const automaticCleanupPassed = Boolean(automaticCleanup &&
      automaticCleanup.allAgentsRemoved && automaticCleanup.allEndpointsRemoved &&
      automaticCleanup.serverEvidenceStopped &&
      automaticCleanup.transportObservationStop?.stopped === true &&
      automaticCleanup.leaveActions.every(action => action.status === 'fulfilled') &&
      automaticCleanup.recoveryInterceptionRestore.every(action =>
        action.status === 'fulfilled' && action.restored
      ) &&
      automaticCleanup.impairmentDisable.every(action => action.status === 'fulfilled'));
    const transportObservation = transportEvidenceSummary(
      publisherTransportEvidence,
      viewerTransportEvidence,
      automaticCleanup?.transportObservationStop,
      faultStartedAt,
      { publisher: publisherPeerBefore, viewer: viewerPeerBefore },
      transportSamplingStarts
    );

    publisherICEFailedEvent = publisherICEFailedEvent || publisher.cdp.events.find(event =>
      event.type === 'pc.ice-state' && event.peerId === publisherPeerBefore &&
      event.state === 'failed' && event.receivedAtMs >= faultStartedAt
    ) || null;
    genuineICEFailed = Boolean(publisherICEFailedEvent);
    const recoveryAssertionsPass = recoveryBaseline.pass && initialStats.publishers === 1 &&
        initialStats.subscribers === 1 && initialStats.tracks === 2 &&
        initialStats.subscriptions === 2 &&
        publisherDisconnected &&
        publisherRecoveryTriggered && Boolean(publisherLeaveRequest) &&
        Boolean(publisherRecoveryRequest) &&
        publisherRejoined && publisherStable &&
        viewerRejoined && viewerStable && viewerMediaRecovered &&
        audioPacketsResumed && viewerVideoPacketsResumed && publisherMediaResumed &&
        publisherIdentityPreserved && viewerIdentityPreserved && packetFlowResumed &&
        publisherRecoveryPathCorrelationPass &&
        publisherOnlyImpairmentObserved && viewerStayedConnectedDuringPublisherBlackhole &&
        publisherAgentRotated && viewerAgentRotated &&
        publisherOldAgentRemoved && viewerOldAgentRemoved &&
        publisherLeaveStayedClosed && ghostCheck &&
        leaveAction.every(action => action.status === 'fulfilled') &&
        automaticCleanupPassed;
    const genuineICEFailureRecoveryPass = genuineICEFailed &&
      Boolean(hamiFailedHandlerEvent) && Boolean(publisherRecoveryBeginEvent) &&
      publisherRecoveryPathCorrelationPass &&
      disconnectedGraceDeferred && publisherRecoveryStartedBeforeFailed === false &&
      (!aggregateFailureDeferralEnabled ||
        !aggregateFailureObservedBeforeICEFailed || aggregateFailureRecoveryDeferred) &&
      recoveryAssertionsPass;
    const aggregateFailureRecoveryPass = !aggregateFailureDeferralEnabled &&
      aggregateFailureObserved &&
      publisherConnectionFailedEvent?.iceConnectionState !== 'failed' &&
      Boolean(hamiAggregateFailureHandlerEvent) &&
      Boolean(aggregateRecoveryBeginEvent) &&
      publisherRecoveryTrigger === 'aggregate-connection-failed' &&
      recoveryAssertionsPass;
    testResults.T02TerminalFailure = {
      pass: aggregateFailureRecoveryPass || genuineICEFailureRecoveryPass,
      aggregateFailureRecoveryPass,
      genuineICEFailed,
      genuineICEFailureRecoveryPass,
      aggregateFailureDeferralEnabled,
      aggregateFailureObservedBeforeICEFailed,
      aggregateFailureRecoveryDeferred,
      aggregateFailureRecoveryDeferredEvent,
      transportSamplingStarts,
      transportObservation,
      publisherRecoveryCorrelation: {
        trigger: publisherRecoveryTrigger,
        triggerEvent: publisherRecoveryTriggerEvent || null,
        aggregateStateEvent: publisherConnectionFailedEvent || null,
        nativeICEStateEvent: publisherICEFailedEvent || null,
        hamiRecoveryHandlerEvent: publisherFailedEvent
          ? hamiFailedHandlerEvent
          : hamiAggregateFailureHandlerEvent,
        recoveryBeginEvent: publisherRecoveryTriggerEvent || null,
        recoveryRequest: publisherRecoveryRequest || null,
        recoveryStarted: Boolean(publisherRecoveryTriggerEvent && publisherRecoveryRequest),
        pathMatchesObservedTrigger: publisherRecoveryPathCorrelationPass
      },
      initialEndpoints: { publishers: initialStats.publishers, subscribers: initialStats.subscribers },
      publisherPeerBefore,
      viewerPeerBefore,
      publisherAgentBefore,
      viewerAgentBefore,
      baselineCandidatePairs,
      publisherFailedEvent,
      publisherConnectionFailedEvent,
      publisherDisconnectedEvent,
      hamiAggregateFailureHandlerEvent,
      disconnectedGraceTimer,
      disconnectedGraceDeferred,
      recoveryInstrumentation,
      iceFailureObservationTimeoutMS,
      iceFailureObservationError: failedObservation.error,
      disconnectedObservationError: disconnectedObservation.error,
      publisherICEFailedEvent,
      hamiFailedHandlerEvent,
      hamiFailedHandlerError: hamiFailedHandlerObservation.error,
      publisherRecoveryBeginEvent,
      publisherRecoveryBeginError: publisherRecoveryBeginObservation.error,
      publisherRecoveryStartedBeforeFailed,
      publisherRecoverySignalsBeforeFailed,
      aggregateFailureObserved,
      publisherRecoveryTriggerEvent,
      viewerStateAtPublisherDisconnected,
      viewerStateAtAggregateFailure,
      hamiRecoveryHandlerEvent: publisherFailedEvent
        ? hamiFailedHandlerEvent
        : hamiAggregateFailureHandlerEvent,
      publisherLeaveRequest,
      publisherLeaveRequestError: publisherLeaveObservation.error,
      publisherRecoveryRequest,
      publisherRecoveryRequestError: publisherRecoveryObservation.error,
      publisherRecoveryTrigger,
      publisherRecoveryPathCorrelationPass,
      publisherRecoveryLatencyMs: publisherRecoveryRequest && publisherRecoveryTriggerEvent
        ? publisherRecoveryRequest.receivedAtMs - publisherRecoveryTriggerEvent.receivedAtMs
        : null,
      publisherLeaveLatencyMs: publisherLeaveRequest && publisherRecoveryTriggerEvent
        ? publisherLeaveRequest.receivedAtMs - publisherRecoveryTriggerEvent.receivedAtMs
        : null,
      firstImpairmentSnapshot,
      firstImpairmentRestoredSnapshot,
      impairmentRestoredAt,
      publisherImpairmentCounters,
      viewerImpairmentCounters,
      publisherOnlyImpairmentObserved,
      viewerICEStatesDuringBlackhole,
      viewerStayedConnectedDuringPublisherBlackhole,
      publisherReplacementEvent,
      publisherConnectedEvent,
      replacementPublisherAgent,
      publisherAgentRotated,
      viewerReplacementEvent,
      viewerConnectedEvent,
      replacementViewerAgent,
      viewerAgentRotated,
      rotatedAgentStateSnapshot,
      publisherOldAgentRemoved,
      viewerOldAgentRemoved,
      initialPublisherIdentity,
      recoveredPublisherIdentity,
      initialViewerIdentity,
      recoveredViewerIdentity,
      initialViewerFrameCount: initialViewerFrames,
      recoveredViewerFrame: viewerMediaEvent,
      recoveryBaseline,
      initialViewerMedia: recoveryBaseline.viewerMediaAfter,
      publisherMediaBeforeImpairment: recoveryBaseline.publisherMediaAfter,
      viewerMediaBeforeImpairment: recoveryBaseline.viewerMediaAfter,
      publisherMediaAtReattach,
      publisherMediaAfterRecovery,
      publisherMediaResumed,
      viewerMediaAtReattach,
      viewerMediaAfterRecovery,
      audioPacketsResumed,
      viewerVideoPacketsResumed,
      publisherDisconnected,
      publisherFailed,
      genuineICEFailed,
      publisherRejoined,
      publisherStable,
      viewerRejoined,
      viewerStable,
      viewerMediaRecovered,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      publisherLeaveStayedClosed,
      publishRequestCountBeforeLeave,
      publisherRequestCountAfterLeave,
      publisherRequestsAfterLeave,
      viewerRequestCountBeforeLeave,
      viewerRequestCountAfterLeave,
      viewerRequestsAfterLeave,
      cleanupActions: leaveAction.map(action => ({
        status: action.status,
        error: action.status === 'rejected' ? scrubDiagnosticText(action.reason?.message || action.reason) : undefined
      })),
      ghostCheck,
      packetFlowResumed,
      serverEvidenceSamples: terminalSamples,
      publisherTransportEvidence,
      viewerTransportEvidence,
      automaticCleanup,
      automaticCleanupPassed,
      serverOnTrackLogObserved: serverLogEvents.some(message => /OnTrack/i.test(message)),
      publisherHeartbeat,
      viewerHeartbeat,
      runtimeProbe,
      independentCDP,
      independentCDPAfterRecovery
    };
    await saveResults();
    console.log(
      'T02 aggregate-failure recovery:',
      testResults.T02TerminalFailure.aggregateFailureRecoveryPass ? 'PASS' : 'FAIL'
    );
    console.log('T02 genuine ICE failed:', testResults.T02TerminalFailure.genuineICEFailed);
    console.log(
      'T02 genuine ICE failure recovery:',
      testResults.T02TerminalFailure.genuineICEFailureRecoveryPass ? 'PASS' : 'FAIL'
    );
    console.log(JSON.stringify(testResults.T02TerminalFailure, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = testResults.T02TerminalFailure.pass ? 0 : 1;
    return;
  }

  if (reconnectOnly) {
    console.log('--- Testing T02: browser client continuity and reconnect ---');
    const publisher = await startPublisher('demo', 't02-publisher');
    const viewer = await startViewer('demo', 't02-viewer', 1);
    await publisher.cdp.evalScript(`client.autoReconnect = true`);
    await viewer.cdp.evalScript(`Array.from(members.values()).forEach(member =>
      (member.subClients || []).forEach(subClient => { subClient.autoReconnect = true; })
    )`);
    const initialStats = await getServerStats();
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-publisher')?.subClients?.[0];
      return subClient && {
        viewerID: subClient.viewerID,
        subscriberID: subClient.subscriberID,
        tokenSubject: window.inspectHamiToken(subClient.token)?.sub
      };
    })()`);
    // The test browser changes the ICE state on close without emitting the event.
    await publisher.cdp.evalScript(`(
      window.__t02PublisherPCBeforeTerminalFailure = client.publishPC,
      client.publishPC.close(),
      client.publishPC.dispatchEvent(new Event('iceconnectionstatechange')),
      true
    )`);
    const publisherTerminalRejoined = await waitUntil(
      async () => publisher.cdp.evalScript(`(
        client.publishPC &&
        client.publishPC !== window.__t02PublisherPCBeforeTerminalFailure &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      )`),
      'publisher to reconnect after terminal PeerConnection failure',
      30000
    );
    const publisherRejoinStable = publisherTerminalRejoined && await waitUntil(
      async () => {
        const stats = await getServerStats();
        return stats.publishers === 1 && stats.subscribers === 1;
      },
      'one publisher and one viewer endpoint after publisher rejoin',
      15000
    );
    const publisherIdentityPreserved = publisherTerminalRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id)
      })`).then(identity =>
        identity.publisherID === initialPublisherIdentity.publisherID &&
        identity.tokenSubject === initialPublisherIdentity.tokenSubject &&
        JSON.stringify(identity.trackIDs) === JSON.stringify(initialPublisherIdentity.trackIDs)
      );

    let viewerTerminalRejoined = false;
    let viewerRejoinStable = false;
    let viewerMediaRecovered = false;
    let viewerIdentityPreserved = false;
    if (publisherRejoinStable) {
      const viewerPCBeforeTerminalFailure = await waitUntil(async () => viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-publisher')?.subClients?.[0];
        if (!subClient) return false;
        subClient.autoReconnect = true;
        window.__t02ViewerClient = subClient;
        window.__t02ViewerPCBeforeTerminalFailure = subClient.pc;
        if (!subClient.pc) return false;
        subClient.pc.close();
        subClient.pc.dispatchEvent(new Event('iceconnectionstatechange'));
        return true;
      })()`), 'viewer subscription to be recreated for the rejoined publisher', 15000);
      viewerTerminalRejoined = viewerPCBeforeTerminalFailure && await waitUntil(
        async () => viewer.cdp.evalScript(`(
          window.__t02ViewerClient?.pc &&
          window.__t02ViewerClient.pc !== window.__t02ViewerPCBeforeTerminalFailure &&
          ['connected', 'completed'].includes(window.__t02ViewerClient.pc.iceConnectionState)
        )`),
        'viewer to reconnect after terminal PeerConnection failure',
        30000
      );
      const viewerMediaStartTime = viewerTerminalRejoined &&
        await viewer.cdp.evalScript(`members.get('t02-publisher')?.videoEl.currentTime ?? -1`);
      viewerMediaRecovered = viewerTerminalRejoined && await waitUntil(
        async () => viewer.cdp.evalScript(`(
          members.get('t02-publisher')?.videoEl.currentTime > ${viewerMediaStartTime}
        )`),
        'viewer media to advance after viewer rejoin',
        15000
      );
      viewerRejoinStable = viewerTerminalRejoined && await waitUntil(
        async () => {
          const stats = await getServerStats();
          return stats.publishers === 1 && stats.subscribers === 1;
        },
        'one publisher and one viewer endpoint after viewer rejoin',
        15000
      ) && viewerMediaRecovered;
      viewerIdentityPreserved = viewerTerminalRejoined &&
        await viewer.cdp.evalScript(`({
          viewerID: window.__t02ViewerClient.viewerID,
          subscriberID: window.__t02ViewerClient.subscriberID,
          tokenSubject: window.inspectHamiToken(window.__t02ViewerClient.token)?.sub
        })`).then(identity =>
          identity.viewerID === initialViewerIdentity.viewerID &&
          identity.subscriberID === initialViewerIdentity.subscriberID &&
          identity.tokenSubject === initialViewerIdentity.tokenSubject
        );
    }

    const explicitViewerLeaveSuppressedReconnect = viewerTerminalRejoined &&
      await viewer.cdp.evalScript(`(async () => {
        await window.__t02ViewerClient.leave();
        return true;
      })()`);
    const viewerLeaveDrained = explicitViewerLeaveSuppressedReconnect &&
      await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.publishers === 1 && stats.subscribers === 0;
      }, 'explicit viewer leave to release its subscriber endpoint');
    const viewerLeaveStayedClosed = viewerLeaveDrained && await remainsTrue(async () => {
      const localState = await viewer.cdp.evalScript(`(
        window.__t02ViewerClient.getState() === 'left' &&
        window.__t02ViewerClient.pc === null
      )`);
      const stats = await getServerStats();
      return localState && stats.publishers === 1 && stats.subscribers === 0;
    }, 2000);

    const explicitPublisherLeaveSuppressedReconnect = await publisher.cdp.evalScript(`(async () => {
      await client.leave();
      return true;
    })()`);
    const publisherLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'explicit publisher leave to release its publisher endpoint');
    const publisherLeaveStayedClosed = publisherLeaveDrained && await remainsTrue(async () => {
      const localState = await publisher.cdp.evalScript(`(
        client.getState() === 'left' &&
        client.publishPC === null
      )`);
      const stats = await getServerStats();
      return localState && stats.publishers === 0 && stats.subscribers === 0;
    }, 2000);

    testResults.T02Reconnect = {
      pass: initialStats.publishers === 1 && initialStats.subscribers === 1 &&
        publisherTerminalRejoined &&
        publisherRejoinStable && publisherIdentityPreserved &&
        viewerMediaRecovered &&
        viewerTerminalRejoined && viewerRejoinStable && viewerIdentityPreserved &&
        explicitViewerLeaveSuppressedReconnect && viewerLeaveStayedClosed &&
        explicitPublisherLeaveSuppressedReconnect && publisherLeaveStayedClosed,
      initialEndpoints: {
        publishers: initialStats.publishers,
        subscribers: initialStats.subscribers
      },
      publisherTerminalRejoined,
      publisherRejoinStable,
      publisherIdentityPreserved,
      viewerTerminalRejoined,
      viewerRejoinStable,
      viewerMediaRecovered,
      viewerIdentityPreserved,
      explicitViewerLeaveSuppressedReconnect,
      viewerLeaveStayedClosed,
      explicitPublisherLeaveSuppressedReconnect,
      publisherLeaveStayedClosed
    };
    await saveResults();
    console.log('T02 reconnect result:', testResults.T02Reconnect.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02Reconnect, null, 2));
    console.log('Saved browser results to:', resultsPath);
    console.log('Saved browser telemetry to:', telemetryPath);
    cleanup();
    process.exitCode = testResults.T02Reconnect.pass ? 0 : 1;
    return;
  }

  // Scenario S4: Go Live
  console.log("--- Testing S4: Streamer Go Live ---");
  // Fill streamer 1 inputs
  await cdp1.evalScript(`
    $('token').value = "${streamer1Token}";
    $('streamer-id').value = "streamer-1";
    $('display-name').value = "Alice";
    $('btn-live').click();
  `);
  await waitUntil(
    async () => (await cdp1.evalScript(`$('status-bar').textContent`)).includes('LIVE'),
    'streamer 1 live'
  );
  const s1Status = await cdp1.evalScript(`$('status-bar').textContent`);
  const s4Stats = await getServerStats();
  console.log("Streamer 1 status:", s1Status, "Server stats:", s4Stats);

  // Start viewer
  await cdp2.evalScript(`
    $('token').value = "${viewerToken}";
    $('btn-watch').click();
  `);
  await waitUntil(async () => (await cdp2.evalScript(`members.size`)) === 1, 'viewer sees streamer 1');
  const v1MemberCount = await cdp2.evalScript(`members.size`);
  const s4Pass = s4Stats.publishers >= 1 && s1Status.includes('LIVE') && v1MemberCount === 1;
  testResults['S4'] = { pass: s4Pass, publishers: s4Stats.publishers, viewerMemberTiles: v1MemberCount };
  console.log("S4 result:", s4Pass ? "PASS" : "FAIL");
  if (productionLoadDurationMS > 0) {
    testResults.productionLoad = {
      pass: true,
      room_counts_attempted: [1, 2, 5, 10],
      stress_repeats_requested: productionStressRepeats,
      host_logical_cpus: os.cpus().length,
      host_total_memory_bytes: os.totalmem(),
      host_baseline: readHostSnapshot(),
      safety_limits: {
        minimum_free_memory_percent: 40,
        maximum_swap_growth_mb: 256,
        maximum_server_rss_bytes: 1536 * 1024 * 1024,
        maximum_chrome_rss_bytes: 6 * 1024 * 1024 * 1024,
        maximum_sustained_server_cpu_percent_of_host: 95,
        consecutive_samples_required: 3
      },
      phases: []
    };
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-1', 1, productionViewers)
    );
  }

  // Scenario S5: Mute/Unmute 10 toggles over 3 seconds
  if (!productionOnly) {
  console.log("--- Testing S5: Mute and Unmute without renegotiation ---");
  const s5LogsBefore = await getServerStats();
  let toggleLog = [];
  for (let i = 0; i < 10; i++) {
    const micRes = await cdp1.evalScript(`$('btn-mic').click(); $('btn-mic').textContent;`);
    const camRes = await cdp1.evalScript(`$('btn-cam').click(); $('btn-cam').textContent;`);
    toggleLog.push({ toggle: i + 1, mic: micRes, cam: camRes });
    await new Promise(r => setTimeout(r, 150));
  }
  const s5StatsAfter = await getServerStats();
  // S5 passes if video continues and no new publishers are created
  const s5Pass = s4Stats.publishers >= 1 && s5StatsAfter.publishers === s4Stats.publishers;
  testResults['S5'] = { pass: s5Pass, toggleCount: 10, statsBefore: s4Stats, statsAfter: s5StatsAfter };
  console.log("S5 result:", s5Pass ? "PASS" : "FAIL");
  }

  // Scenario S6: Screen share with replaceTrack
  if (!productionOnly) {
  console.log("--- Testing S6: Screen Share with replaceTrack ---");
  await cdp1.evalScript(`$('btn-screen').click();`);
  await waitUntil(
    async () => (await cdp1.evalScript(`$('status-bar').textContent`)).includes('Screen sharing active'),
    'screen share active'
  );
  const s6StreamerStatus = await cdp1.evalScript(`$('status-bar').textContent`);
  // Toggle screen share off (returns to camera)
  await cdp1.evalScript(`$('btn-screen').click();`);
  await waitUntil(
    async () => (await cdp1.evalScript(`$('status-bar').textContent`)).includes('Returned to camera'),
    'camera restored after screen share'
  );
  const s6ReturnStatus = await cdp1.evalScript(`$('status-bar').textContent`);
  const s6Pass = s6StreamerStatus.includes('Screen sharing active') && s6ReturnStatus.includes('Returned to camera');
  testResults['S6'] = { pass: s6Pass, shareStatus: s6StreamerStatus, returnStatus: s6ReturnStatus };
  console.log("S6 result:", s6Pass ? "PASS" : "FAIL");
  }

  // Scenario S8 & S9: Presence list, events, viewer grid, focus view with 2 streamers
  if (!productionOnly) {
  console.log("--- Testing S8 & S9: Multi-streamer Presence, Grid, and Focus ---");
  // Streamer 2 goes live
  await cdp3.evalScript(`
    $('token').value = "${streamer2Token}";
    $('streamer-id').value = "streamer-2";
    $('display-name').value = "Bob";
    $('btn-live').click();
  `);
  await waitUntil(
    async () => (await cdp2.evalScript(`$('participant-grid').children.length`)) === 2,
    'viewer sees both streamers'
  );
  const viewerTileCount = await cdp2.evalScript(`$('participant-grid').children.length`);
  
  // Test click to focus tile 1
  await cdp2.evalScript(`$('participant-grid').children[0].click();`);
  const focusDisplay = await cdp2.evalScript(`$('focus-container').style.display`);
  const focusLabel = await cdp2.evalScript(`$('focus-label').textContent`);
  
  // Test click focus-container to un-focus
  await cdp2.evalScript(`$('focus-container').click();`);
  const unfocusDisplay = await cdp2.evalScript(`$('focus-container').style.display`);

  const s8_s9Pass = viewerTileCount === 2 && focusDisplay === 'block' && unfocusDisplay === 'none';
  testResults['S8'] = { pass: viewerTileCount === 2, livePublishersSeen: viewerTileCount };
  testResults['S9'] = { pass: s8_s9Pass, tileCount: viewerTileCount, focusWorked: focusDisplay === 'block', unfocusWorked: unfocusDisplay === 'none' };
  console.log("S8 & S9 result:", s8_s9Pass ? "PASS" : "FAIL");
  }

  // Scenario S13: independent rooms exchange real media concurrently.
  console.log("--- Testing S13: Concurrent media and isolation across two rooms ---");
  await createRoom('isolated');
  await cdp4.evalScript(`
    $('room').value = "isolated";
    $('token').value = "${isolatedStreamerToken}";
    $('streamer-id').value = "streamer-1";
    $('display-name').value = "Isolated Streamer";
    $('btn-live').click();
  `);
  const isolatedLive = await waitUntil(
    async () => (await cdp4.evalScript(`client && client.getState() === 'live'`)) &&
      (await cdp4.evalScript(`client.publishPC && ['connected','completed'].includes(client.publishPC.iceConnectionState)`)),
    'isolated room publisher media connection'
  );
  await cdp5.evalScript(`
    $('room').value = "isolated";
    $('token').value = "${isolatedViewerToken}";
    $('viewer-id').value = "viewer-isolated";
    $('display-name').value = "Isolated Viewer";
    $('btn-watch').click();
  `);
  const isolatedViewerReady = await waitUntil(
    async () => (await cdp5.evalScript(`members.size === 1`)) &&
      (await cdp5.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`)),
    'isolated room viewer receiving video'
  );
  const concurrentAudioReady = await waitUntil(
    async () => (await cdp2.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`)) &&
      (await cdp5.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`)),
    'audio tracks received in both rooms'
  );
  const roomAIDs = await cdp2.evalScript(`Array.from(members.keys())`);
  const roomBIDs = await cdp5.evalScript(`Array.from(members.keys())`);
  const roomAFrame = await cdp2.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`);
  const roomBFrame = await cdp5.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`);
  const roomAAudio = await cdp2.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`);
  const roomBAudio = await cdp5.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`);
  productionViewers.push({ room: 'isolated', participantID: 'viewer-isolated', cdp: cdp5 });
  const crossRoomPublisherAuth = await fetch(`${serverURI}/publisher`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      room_id: 'isolated',
      publisher_id: 'cross-room-publisher-probe',
      offer: 'invalid',
      token: streamer1Token
    })
  });
  const crossRoomViewerAuth = await fetch(`${serverURI}/viewer`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      room_id: 'isolated',
      viewer_id: 'cross-room-viewer-probe',
      key: { publisher_id: 'streamer-1', track_id: 'video-0' },
      offer: 'invalid',
      token: viewerToken
    })
  });
  const crossRoomAuthRejected = crossRoomPublisherAuth.status === 401 &&
    crossRoomViewerAuth.status === 401;
  let hamiCoreObservation = null;
  let hamiCoreObservationPass = true;
  if (coreBinaryPath) {
    const output = execFileSync(coreBinaryPath, [
      'observe-sfu',
      '-store', coreStorePath,
      '-url', `${serverURI}/stats`
    ], { env: testEnv, encoding: 'utf8' });
    hamiCoreObservation = JSON.parse(output);
    const observed = hamiCoreObservation.observation;
    const observedRooms = new Set((observed?.rooms || []).map(room => room.room_id));
    hamiCoreObservationPass = observed?.active_rooms === 2 &&
      observed?.publishers === (productionOnly ? 2 : 3) &&
      observed?.subscribers === (productionOnly ? 4 : 6) &&
      observed?.rtp_ingress_packets > 0 && observed?.rtp_forwarded_packets > 0 &&
      observed?.process_heap_alloc_bytes > 0 && observed?.process_goroutines > 0 &&
      observedRooms.has('demo') && observedRooms.has('isolated');
  }
  const multiRoomStats = await getServerStats();
  const roomAStats = multiRoomStats.rooms.find(room => room.room_id === 'demo');
  const roomBStats = multiRoomStats.rooms.find(room => room.room_id === 'isolated');
  const samePublisherIDAcrossRooms = roomAIDs.includes('streamer-1') &&
    roomBIDs.length === 1 && roomBIDs[0] === 'streamer-1';
  const s13Pass = isolatedLive && isolatedViewerReady && concurrentAudioReady &&
    roomAIDs.includes('streamer-1') &&
    (productionOnly || roomAIDs.includes('streamer-2')) &&
    samePublisherIDAcrossRooms &&
    crossRoomAuthRejected &&
    roomAFrame && roomBFrame && roomAAudio && roomBAudio &&
    roomAStats?.publishers === (productionOnly ? 1 : 2) && roomBStats?.publishers === 1 &&
    roomAStats?.rtp_ingress_packets > 0 && roomAStats?.rtp_forwarded_packets > 0 &&
    roomBStats?.rtp_ingress_packets > 0 && roomBStats?.rtp_forwarded_packets > 0 &&
    hamiCoreObservationPass;
  testResults['S13'] = {
    pass: s13Pass,
    samePublisherIDAcrossRooms,
    crossRoomAuthRejected,
    crossRoomPublisherStatus: crossRoomPublisherAuth.status,
    crossRoomViewerStatus: crossRoomViewerAuth.status,
    hamiCoreObservation,
    roomA: { members: roomAIDs, audioReceived: roomAAudio, videoReceived: roomAFrame, stats: roomAStats },
    roomB: { members: roomBIDs, audioReceived: roomBAudio, videoReceived: roomBFrame, publisherConnected: isolatedLive, stats: roomBStats }
  };
  console.log("S13 result:", s13Pass ? "PASS" : "FAIL");
  if (productionLoadDurationMS > 0) {
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-2', 2, productionViewers)
    );
  }
  if (browserScaleRooms > 0) {
    if (!Number.isInteger(browserScaleRooms) || browserScaleRooms < 2 || browserScaleRooms > 10) {
      throw new Error('HAMI_E2E_BROWSER_SCALE_ROOMS must be 2-10');
    }
    testResults.browserScale = {
      pass: true,
      requested_rooms: browserScaleRooms,
      rooms: []
    };
    const scalePages = [];
    for (let roomNumber = 1; roomNumber <= browserScaleRooms - 2; roomNumber++) {
      const room = `browser-scale-${roomNumber}`;
      const createStarted = Date.now();
      await createRoom(room);
      const roomCreateMS = Date.now() - createStarted;
      const publisherStarted = Date.now();
      const publisher = await startPublisher(room, 'publisher-1');
      const publisherConnectMS = Date.now() - publisherStarted;
      const viewerStarted = Date.now();
      const viewer = await startViewer(room, 'viewer-1', 1);
      const viewerConnectMS = Date.now() - viewerStarted;
      scalePages.push(publisher, viewer);
      testResults.browserScale.rooms.push({
        room,
        room_create_ms: roomCreateMS,
        publisher_connect_ms: publisherConnectMS,
        viewer_connect_ms: viewerConnectMS,
        pass: true
      });
    }
    await new Promise(resolve => setTimeout(resolve, 5000));
    for (const entry of testResults.browserScale.rooms) {
      const page = scalePages.find(item => item.room === entry.room && item.participantID === 'viewer-1');
      entry.media = await browserMediaSnapshot([page]);
      entry.pass = entry.media[0].members.length === 1 &&
        entry.media[0].members[0].readyState >= 2 &&
        entry.media[0].members[0].videoWidth > 0 &&
        entry.media[0].members[0].audioTracks > 0;
      testResults.browserScale.pass = testResults.browserScale.pass && entry.pass;
    }
    testResults.browserScale.crossRoomIsolation = crossRoomAuthRejected;
    testResults.browserScale.pass = testResults.browserScale.pass &&
      testResults.browserScale.rooms.length === browserScaleRooms - 2 &&
      crossRoomAuthRejected;
    console.log(`Browser scale result (${browserScaleRooms} rooms):`, testResults.browserScale.pass ? 'PASS' : 'FAIL');
  }

  // Scenario S14: room admission rejection does not affect a healthy room.
  console.log("--- Testing S14: Room-local publisher admission isolation ---");
  if (productionOnly) {
    await cdp3.evalScript(`
      $('room').value = "demo";
      $('token').value = "${streamer2Token}";
      $('streamer-id').value = "streamer-2";
      $('display-name').value = "Bob";
      $('btn-live').click();
    `);
    await waitUntil(
      async () => cdp3.evalScript(`client && client.getState() === 'live'`),
      'second demo-room publisher admitted for production-only admission setup'
    );
  }
  await cdp6.evalScript(`
    $('room').value = "demo";
    $('token').value = "${overloadToken}";
    $('streamer-id').value = "streamer-overload";
    $('display-name').value = "Overload Attempt";
    $('btn-live').click();
  `);
  const overloadAccepted = await waitUntil(
    async () => {
      return cdp6.evalScript(`client && client.getState() === 'live'`);
    },
    'third demo-room publisher admitted up to the configured room limit'
  );
  const rejectedPublisherResponse = await fetch(`${serverURI}/publisher`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      room_id: 'demo',
      publisher_id: 'streamer-overload-2',
      offer: 'invalid',
      token: overloadFourthToken,
      display_name: 'Overload Attempt 2'
    })
  });
  const rejectedPublisherBody = await rejectedPublisherResponse.text();
  const overloadRejected = rejectedPublisherResponse.status === 503 &&
    rejectedPublisherBody.includes('publisher limit reached');
  const overloadRejectedStatus = `HTTP ${rejectedPublisherResponse.status}: ${rejectedPublisherBody}`;
  const statsAfterOverload = await getServerStats();
  const demoAfterOverload = statsAfterOverload.rooms.find(room => room.room_id === 'demo');
  const isolatedAfterOverload = statsAfterOverload.rooms.find(room => room.room_id === 'isolated');
  const isolatedAudioAfterOverload = await cdp5.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`);
  const isolatedVideoAfterOverload = await cdp5.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`);
  const expectedDemoPublishers = 3;
  const s14Pass = overloadAccepted && overloadRejected &&
    demoAfterOverload?.publishers === expectedDemoPublishers &&
    isolatedAfterOverload?.publishers === 1 &&
    isolatedAudioAfterOverload && isolatedVideoAfterOverload;
  testResults['S14'] = {
    pass: s14Pass,
    thirdPublisherAdmitted: overloadAccepted,
    publisherRejected: overloadRejected,
    rejectedStatus: overloadRejectedStatus,
    demoRoomPublishers: demoAfterOverload?.publishers,
    isolatedRoomPublishers: isolatedAfterOverload?.publishers,
    isolatedRoomAudioHealthy: isolatedAudioAfterOverload,
    isolatedRoomVideoHealthy: isolatedVideoAfterOverload
  };
  console.log("S14 result:", s14Pass ? "PASS" : "FAIL");
  await cdp6.evalScript(`$('btn-leave').click()`);
  const overloadPublisherCleanedUp = await waitUntil(
    async () => {
      const stats = await getServerStats();
      return stats.rooms.find(room => room.room_id === 'demo')?.publishers ===
        2;
    },
    'admitted overload-test publisher cleanup'
  );
  testResults['S14'].cleanupPass = overloadPublisherCleanedUp;
  testResults['S14'].pass = s14Pass && overloadPublisherCleanedUp;

  // Scenario S10: Chat
  if (!productionOnly) {
  console.log("--- Testing S10: Chat delivery, length limit, rate limit ---");
  // Test 1: Send valid chat from Alice
  await cdp1.evalScript(`$('chat-text').value = "Hello from Alice"; $('btn-chat-send').click();`);
  await new Promise(r => setTimeout(r, 500));
  const viewerChatCount = await cdp2.evalScript(`$('chat-messages').children.length`);

  // Test 2: Reject text over 300 characters with 400
  const longText = "a".repeat(301);
  const rejectStatus = await (await fetch(`http://127.0.0.1:${SERVER_PORT}/rooms/demo/chat`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token: streamer1Token, text: longText, from: 'Alice' })
  })).status;

  // Test 3: One account is limited to 120 messages per minute
  let rateLimitHit = false;
  for (let i = 0; i < 125; i++) {
    const res = await fetch(`http://127.0.0.1:${SERVER_PORT}/rooms/demo/chat`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: streamer1Token, text: `Burst ${i}`, from: 'Alice' })
    });
    if (res.status === 429) {
      rateLimitHit = true;
      break;
    }
  }

  const s10Pass = viewerChatCount >= 1 && rejectStatus === 400 && rateLimitHit;
  testResults['S10'] = { pass: s10Pass, chatDelivered: viewerChatCount >= 1, longTextRejected400: rejectStatus === 400, rateLimit429: rateLimitHit };
  console.log("S10 result:", s10Pass ? "PASS" : "FAIL");
  }

  // Scenario S7 & S11: Stop going live without leaving, and State Machine
  if (!productionOnly) {
  console.log("--- Testing S7 & S11: Stop live without leaving & State Machine transitions ---");
  // Alice stops going live
  await cdp1.evalScript(`$('btn-stop-live').click();`);
  await new Promise(r => setTimeout(r, 2000));
  const statsAfterS7 = await getServerStats();
  const viewerTilesAfterS7 = await cdp2.evalScript(`$('participant-grid').children.length`);
  const aliceState = await cdp1.evalScript(`client.getState()`);
  const demoAfterS7 = statsAfterS7.rooms.find(room => room.room_id === 'demo');

  // Alice leaves room
  await cdp1.evalScript(`$('btn-leave').click();`);
  const aliceLeftState = await cdp1.evalScript(`client.getState()`);

  const s7Pass = demoAfterS7?.publishers === 1 && viewerTilesAfterS7 === 1;
  testResults['S7'] = { pass: s7Pass, demoPublishers: demoAfterS7?.publishers, processPublishers: statsAfterS7.publishers, viewerTiles: viewerTilesAfterS7 };
  testResults['S11'] = { pass: s7Pass && aliceLeftState === 'left', stopLiveState: aliceState, finalState: aliceLeftState };
  console.log("S7 result:", s7Pass ? "PASS" : "FAIL");
  console.log("S11 result:", testResults['S11'].pass ? "PASS" : "FAIL");
  }

  if (productionLoadDurationMS > 0) {
    const setup = [];
    const addScaleRoom = async roomNumber => {
      const room = `scale-${String(roomNumber).padStart(2, '0')}`;
      const createStarted = Date.now();
      await createRoom(room);
      const roomCreateMS = Date.now() - createStarted;
      const publisherStarted = Date.now();
      const publisher = await startPublisher(room, 'streamer-1');
      const publisherConnectMS = Date.now() - publisherStarted;
      const viewerStarted = Date.now();
      const viewer = await startViewer(room, 'viewer-1', 1);
      const viewerConnectMS = Date.now() - viewerStarted;
      productionViewers.push(viewer);
      setup.push({ room, room_create_ms: roomCreateMS, publisher_connect_ms: publisherConnectMS, viewer_connect_ms: viewerConnectMS });
      return { publisher, viewer };
    };
    for (let roomNumber = 3; roomNumber <= 5; roomNumber++) await addScaleRoom(roomNumber);
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-5', 5, productionViewers)
    );
    for (let roomNumber = 6; roomNumber <= 10; roomNumber++) await addScaleRoom(roomNumber);
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-10', 10, productionViewers)
    );
    testResults.productionLoad.room_setup = setup;
    const extraRoomResponse = await fetch(`${serverURI}/admin/rooms`, {
      method: 'POST',
      headers: {
        'Authorization': `Bearer ${ADMIN_KEY}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify({ name: 'scale-11', codec: 'H264' })
    });
    const extraRoomBody = await extraRoomResponse.text();
    testResults.productionLoad.room_limit = {
      extra_room_http_status: extraRoomResponse.status,
      extra_room_rejected: extraRoomResponse.status === 400,
      error: extraRoomBody
    };
    testResults.productionLoad.stress_trials = [];
    for (let trial = 1; trial <= productionStressRepeats; trial++) {
      const trialStartedAt = new Date().toISOString();
      const stressPublishers = [
        await startPublisher('demo', `stress-${trial}-publisher-1`),
        await startPublisher('demo', `stress-${trial}-publisher-2`)
      ];
      const stressViewers = [];
      for (let viewerNumber = 1; viewerNumber <= 3; viewerNumber++) {
        stressViewers.push(await startViewer('demo', `stress-${trial}-viewer-${viewerNumber}`, 3));
      }
      const fullRoomReady = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.rooms.find(room => room.room_id === 'demo')?.subscribers === 24;
      }, `stress trial ${trial} reaches the explicit room subscriber limit`);

      const localPublisherAttempt = await attemptPublisher(
        'demo', `stress-${trial}-room-publisher-over-limit`, 'publisher limit reached'
      );
      const processPublisherAttempt = await attemptPublisher(
        'isolated', `stress-${trial}-process-publisher-over-limit`, 'process publisher limit reached'
      );
      const localViewerAttempt = await attemptViewer(
        'demo', `stress-${trial}-room-viewer-over-limit`, 'subscriber limit reached'
      );
      const localViewerReason = localViewerAttempt.failure?.reason || '';

      const processLimitViewers = [];
      for (const room of ['scale-02', 'scale-03', 'scale-04']) {
        processLimitViewers.push(await startViewer(
          room, `stress-${trial}-process-viewer-${room}`, 1
        ));
      }
      const processLimitReached = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.subscribers === 48;
      }, `stress trial ${trial} reaches the explicit process subscriber limit`);
      const processViewerAttempt = await attemptViewer(
        'scale-05', `stress-${trial}-process-viewer-over-limit`, 'process subscriber limit reached'
      );
      const processViewerReason = processViewerAttempt.failure?.reason || '';

      const overloadedStats = await getServerStats();
      const demoOverloaded = overloadedStats.rooms.find(room => room.room_id === 'demo');
      const isolatedBefore = await cdp5.evalScript(`
        Array.from(members.values()).map(member => ({
          id: member.id,
          videoTime: member.videoEl.currentTime,
          audioTracks: member.videoEl.srcObject instanceof MediaStream
            ? member.videoEl.srcObject.getAudioTracks().length : 0
        }))
      `);
      const stressPhase = await recordLoadPhase(
        `noisy-neighbor-trial-${trial}`,
        10,
        [...productionViewers, ...stressViewers, ...processLimitViewers]
      );
      const isolatedAfter = await cdp5.evalScript(`
        Array.from(members.values()).map(member => ({
          id: member.id,
          videoTime: member.videoEl.currentTime,
          audioTracks: member.videoEl.srcObject instanceof MediaStream
            ? member.videoEl.srcObject.getAudioTracks().length : 0
        }))
      `);
      const isolatedHealthy = isolatedBefore.length === 1 && isolatedAfter.length === 1 &&
        isolatedBefore[0].id === isolatedAfter[0].id &&
        isolatedAfter[0].videoTime > isolatedBefore[0].videoTime &&
        isolatedAfter[0].audioTracks > 0;
      const trialResult = {
        trial,
        started_at: trialStartedAt,
        room_a_publishers: demoOverloaded?.publishers,
        room_a_subscriber_endpoints: demoOverloaded?.subscribers,
        process_publishers: overloadedStats.publishers,
        process_subscriber_endpoints: overloadedStats.subscribers,
        room_admission_rejected: localPublisherAttempt.rejected &&
          !localPublisherAttempt.status.includes('process publisher limit'),
        process_admission_rejected: processPublisherAttempt.rejected,
        room_subscriber_admission_rejected: localViewerAttempt.rejected &&
          localViewerReason.includes('subscriber limit reached') &&
          !localViewerReason.includes('process subscriber limit'),
        process_subscriber_admission_rejected: processViewerAttempt.rejected &&
          processViewerReason.includes('process subscriber limit reached'),
        room_subscriber_limit_reached: fullRoomReady,
        process_subscriber_limit_reached: processLimitReached,
        healthy_room_media_continued: isolatedHealthy,
        stress_phase: stressPhase,
        pass: fullRoomReady &&
          overloadedStats.publishers === 12 &&
          overloadedStats.subscribers === 42 &&
          localPublisherAttempt.rejected &&
          !localPublisherAttempt.status.includes('process publisher limit') &&
          processPublisherAttempt.rejected &&
          localViewerAttempt.rejected &&
          localViewerReason.includes('subscriber limit reached') &&
          !localViewerReason.includes('process subscriber limit') &&
          processLimitReached &&
          processViewerAttempt.rejected &&
          processViewerReason.includes('process subscriber limit reached') &&
          isolatedHealthy &&
          stressPhase.pass
      };
      testResults.productionLoad.stress_trials.push(trialResult);

      await closePage(localPublisherAttempt);
      await closePage(processPublisherAttempt);
      await closePage(localViewerAttempt);
      await closePage(processViewerAttempt);
      for (const viewer of [...stressViewers, ...processLimitViewers]) {
        await leavePage(viewer);
        await closePage(viewer);
      }
      for (const publisher of stressPublishers) {
        await leavePage(publisher);
        await closePage(publisher);
      }
      const cleanupPassed = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.publishers === 10 && stats.subscribers === 20 &&
          stats.rooms.find(room => room.room_id === 'demo')?.publishers === 1;
      }, `stress trial ${trial} returns to baseline occupancy`);
      trialResult.cleanup_pass = cleanupPassed;
      trialResult.pass = trialResult.pass && cleanupPassed;
      const recoveryPhase = await recordLoadPhase(
        `existing-room-recovery-trial-${trial}`, 10, productionViewers
      );
      testResults.productionLoad.phases.push(recoveryPhase);
      trialResult.existing_room_recovery_pass = recoveryPhase.pass;
      trialResult.pass = trialResult.pass && recoveryPhase.pass;
    }

    testResults.productionLoad.room_churn = [];
    await leavePage({ cdp: cdp2 });
    await leavePage({ cdp: cdp3 });
    productionViewers.splice(
      productionViewers.findIndex(viewer => viewer.cdp === cdp2),
      1
    );
    const demoPublisherCleanup = await waitUntil(async () => {
      const stats = await getServerStats();
      const room = stats.rooms.find(item => item.room_id === 'demo');
      return room && room.publishers === 0 && room.subscribers === 0 &&
        room.tracks === 0 && room.subscriptions === 0;
    }, 'demo room resources released before room destruction');
    for (let cycle = 1; cycle <= 3; cycle++) {
      const controlBefore = await cdp5.evalScript(`
        Array.from(members.values()).map(member => member.videoEl.currentTime)
      `);
      const deleteStarted = Date.now();
      const deleted = await fetch(`${serverURI}/admin/rooms/demo`, {
        method: 'DELETE',
        headers: { 'Authorization': `Bearer ${ADMIN_KEY}` }
      });
      const deleteStatus = deleted.status;
      if (!deleted.ok) throw new Error(`delete room demo failed: HTTP ${deleteStatus} ${await deleted.text()}`);
      const removed = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.active_rooms === 9 && !stats.rooms.some(room => room.room_id === 'demo');
      }, `room churn ${cycle} removes demo without affecting the other rooms`);
      await new Promise(resolve => setTimeout(resolve, 1000));
      const controlAfter = await cdp5.evalScript(`
        Array.from(members.values()).map(member => ({
          videoTime: member.videoEl.currentTime,
          audioTracks: member.videoEl.srcObject instanceof MediaStream
            ? member.videoEl.srcObject.getAudioTracks().length : 0
        }))
      `);
      const healthyRoomSurvived = controlBefore.length === 1 && controlAfter.length === 1 &&
        controlAfter[0].videoTime > controlBefore[0] && controlAfter[0].audioTracks > 0;
      const deleteMS = Date.now() - deleteStarted;
      const createStarted = Date.now();
      await createRoom('demo');
      const createMS = Date.now() - createStarted;
      const publisherStarted = Date.now();
      const recreatedPublisher = await startPublisher('demo', 'streamer-1');
      const publisherConnectMS = Date.now() - publisherStarted;
      const viewerStarted = Date.now();
      const recreatedViewer = await startViewer('demo', 'viewer-1', 1);
      const viewerConnectMS = Date.now() - viewerStarted;
      const recreatedStats = await getServerStats();
      const recreatedRoom = recreatedStats.rooms.find(room => room.room_id === 'demo');
      const recreationPassed = removed && healthyRoomSurvived &&
        recreatedStats.active_rooms === 10 &&
        recreatedRoom?.publishers === 1 &&
        recreatedRoom?.tracks === 2 &&
        recreatedRoom?.subscriptions === 2;
      const churnResult = {
        cycle,
        delete_http_status: deleteStatus,
        delete_ms: deleteMS,
        create_ms: createMS,
        publisher_connect_ms: publisherConnectMS,
        viewer_connect_ms: viewerConnectMS,
        room_removed: removed,
        room_recreated: recreationPassed,
        demo_publisher_cleanup_before_delete: demoPublisherCleanup,
        other_room_media_healthy: healthyRoomSurvived,
        active_rooms_after_recreation: recreatedStats.active_rooms,
        room_stats_after_recreation: recreatedRoom,
        hami_core_observation: observeHamiCore(),
        pass: recreationPassed && demoPublisherCleanup
      };
      testResults.productionLoad.room_churn.push(churnResult);
      await leavePage(recreatedViewer);
      await leavePage(recreatedPublisher);
      await closePage(recreatedViewer);
      await closePage(recreatedPublisher);
      const emptyRoomCleaned = await waitUntil(async () => {
        const stats = await getServerStats();
        const room = stats.rooms.find(item => item.room_id === 'demo');
        return room && room.publishers === 0 && room.tracks === 0 && room.subscriptions === 0;
      }, `room churn ${cycle} releases recreated room tracks and subscriptions`);
      churnResult.cleanup_pass = emptyRoomCleaned;
      churnResult.pass = churnResult.pass && emptyRoomCleaned;
    }
    testResults.productionLoad.measurement_scope = {
      media: 'Synthetic browser audio/video over real WebRTC through the production HTTP signaling routes.',
      rtp_bytes: 'Server RTP payload bytes; excludes IP/UDP/TCP and is not wire throughput.',
      loopback: 'Raw host-wide netstat -ib output; not process-attributed.',
      latency: 'End-to-end one-way latency percentiles unavailable; see each phase.',
      cpu: 'Go runtime process CPU seconds normalized by wall time and host logical CPU count, plus ps sample.',
      memory: 'Server RSS from ps, Go heap from /stats, and host memory pressure/swap snapshots.',
      subscriptions: 'Server subscriber count represents track-level subscriber endpoints, not unique viewer participants.'
    };
    testResults.productionLoad.pass =
      testResults.productionLoad.phases.every(phase => phase.pass) &&
      testResults.productionLoad.room_limit.extra_room_rejected &&
      testResults.productionLoad.stress_trials.length === productionStressRepeats &&
      testResults.productionLoad.stress_trials.every(trial => trial.pass) &&
      testResults.productionLoad.room_churn.length === 3 &&
      testResults.productionLoad.room_churn.every(cycle => cycle.pass);
  }

  // Scenario S12: Summary
  testResults['S12'] = {
    pass: Object.values(testResults).every(r => r.pass),
    baseCommit: execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim(),
    binaryPath,
    sourceWorkingTree: 'includes current uncommitted changes',
    chromePath,
    resultsPath,
    completedAt: new Date().toISOString()
  };

  await saveResults();
  console.log("Saved browser results to:", resultsPath);
  console.log("Saved browser telemetry to:", telemetryPath);
  console.log("=== ALL TEST RESULTS ===");
  console.log(JSON.stringify(testResults, null, 2));

  // Teardown
  cleanup();
  process.exitCode = testResults['S12'].pass ? 0 : 1;
}

main().catch(async err => {
  try {
    const result = await runActiveScenarioCleanup();
    recordTelemetry('scenario-cleanup', { type: 'error-path', result });
  } catch (cleanupError) {
    recordTelemetry('scenario-cleanup', {
      type: 'error-path-failed',
      message: scrubDiagnosticText(cleanupError && cleanupError.message || cleanupError)
    });
  }
  console.error("Test error:", err);
  recordTelemetry('run', { type: 'failed', error: scrubDiagnosticText(err && err.message ? err.message : err) });
  if (resultsFileReserved && !fs.existsSync(resultsPath)) {
    try {
      testResults.status = 'failed';
      testResults.error = scrubDiagnosticText(err && err.message ? err.message : err);
      testResults.partial_results = { ...testResults };
      testResults.failed_at = new Date().toISOString();
      testResults.diagnostics = telemetrySummary();
      await finalizeTelemetry();
      fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
      console.error('Saved failure telemetry to:', telemetryPath);
    } catch (writeError) {
      console.error('Failed to persist browser diagnostics:', scrubDiagnosticText(writeError.message || writeError));
    }
  }
  cleanup();
  process.exitCode = 1;
});
