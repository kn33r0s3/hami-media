// Hami browser SDK — Part 4: browser streamer.
//
// Browser WebRTC APIs only: RTCPeerConnection, getUserMedia,
// RTCRtpSender.replaceTrack / setParameters for layer switching.
// No dependencies, no build step.
//
// S2: Sets codec preferences to H.264 profile 42001f before createOffer.
// S3: Points at /publisher and /viewer (not /api/publish or /api/subscribe).
// S3: Removes reportError (D12: its endpoint does not exist).

(function (global) {
  'use strict';
  var VERSION = '0.5.0';
  var LAYERS = ['base', 'middle', 'top']; // 180p15, 360p30, 720p30
  var RECONNECT_MAX_ATTEMPTS = 12;
  var RECONNECT_GRACE_MS = 16000;
  var EVENTS_RECONNECT_MAX_ATTEMPTS = 12;
  var REJOIN_MAX_CHECKS = 24; // from every half second to every 4 seconds: about a minute
  var REPAIR_MARGIN_MS = 30; // to notice a loss, and for jitter
  var REPAIR_KEEP_MS = 30000;
  var SIMULCAST_ENCODINGS = [
    { rid: 'base', scaleResolutionDownBy: 4, maxBitrate: 180000, maxFramerate: 15 },
    { rid: 'middle', scaleResolutionDownBy: 2, maxBitrate: 500000, maxFramerate: 30 },
    { rid: 'top', scaleResolutionDownBy: 1, maxBitrate: 1500000, maxFramerate: 30 }
  ];

  function simulcastEncodingParameters() {
    return SIMULCAST_ENCODINGS.map(function (encoding) {
      return Object.assign({}, encoding);
    });
  }

  function HamiError(code, message) {
    var e = new Error(message);
    e.name = 'HamiError';
    e.code = code;
    return e;
  }

  function scrubDetail(detail) {
    return String(detail || '')
      .replace(/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g, '[email]')
      .replace(/bearer\s+[A-Za-z0-9._-]+/gi, '[token-redacted]')
      .replace(/\/home\/[^\s]*/g, '[home]')
      .replace(/\/Users\/[^\s]*/g, '[home]');
  }

  function hasCandidate(pc) {
    var sdp = pc.localDescription && pc.localDescription.sdp;
    return typeof sdp === 'string' && sdp.indexOf('a=candidate:') >= 0;
  }

  function withTimeout(promise, timeoutMs, message) {
    var timer;
    return Promise.race([promise, new Promise(function (_, reject) {
      timer = global.setTimeout(function () { reject(HamiError('REQUEST_TIMEOUT', message)); }, timeoutMs);
    })]).finally(function () { global.clearTimeout(timer); });
  }

  // Browsers never settle an operation that is in progress when close() is
  // called, so closePeer() rejects what untilClosed() is waiting for.
  var connectedPeers = new WeakSet(); // peers whose media has connected at least once
  var failedPeers = new WeakSet(); // peers whose failure was reported
  var peerCancels = new WeakMap();
  function untilClosed(peer, operation) {
    return Promise.race([operation, new Promise(function (_, reject) {
      peerCancels.set(peer, function () { reject(HamiError('CLIENT_LEFT', 'the connection was closed')); });
    })]);
  }
  function closePeer(peer) {
    try { peer.close(); } catch (_) { /* already closed */ }
    if (peerCancels.has(peer)) peerCancels.get(peer)();
  }

  function ignore() {}

  // A lost packet reaches a viewer again about one round trip later. Browsers
  // plan their playout delay from jitter alone, so the picture stops until the
  // repair is there. waitForRepairs lets video wait that long. It starts after
  // the first picture, which it would delay, and ends on a connection without
  // loss. It leaves a receiver alone if the application sets its delay.
  function waitForRepairs(client, peer) {
    if (!client.maxRepairDelayMs || !peer.getStats || !peer.getReceivers) return;
    var videos = peer.getReceivers().filter(function (receiver) {
      return receiver.track && receiver.track.kind === 'video' && 'jitterBufferTarget' in receiver;
    });
    if (videos.length === 0) return;
    var delays = new Map();
    var roundTrip = null;
    var requests = 0;
    var interval = 100; // before this check
    var elapsed = 0;
    var quiet = 0; // time since the last lost packet

    function check() {
      if (peer.iceConnectionState === 'closed') return;
      peer.getStats().then(function (stats) {
        var playing = new Set();
        var requested = 0;
        stats.forEach(function (report) {
          if (report.type === 'candidate-pair' && report.nominated && report.currentRoundTripTime >= 0) {
            var measured = report.currentRoundTripTime * 1000;
            roundTrip = roundTrip === null ? measured : roundTrip + (measured - roundTrip) / 4;
          } else if (report.type === 'inbound-rtp' && report.kind === 'video') {
            if (report.framesDecoded > 0) playing.add(report.trackIdentifier);
            requested += report.nackCount || 0;
          }
        });
        elapsed += interval;
        quiet = requested > requests ? 0 : quiet + interval;
        requests = requested;
        var wanted = roundTrip === null || quiet > REPAIR_KEEP_MS ? 0 : Math.round(roundTrip) + REPAIR_MARGIN_MS;
        // Browsers wait about this long by themselves.
        wanted = wanted < 50 ? 0 : Math.min(wanted, client.maxRepairDelayMs);
        var soon = false;
        videos.forEach(function (receiver) {
          var delay = delays.get(receiver) || 0;
          if (!playing.has(receiver.track.id)) { soon = soon || elapsed < 5000; return; }
          if (receiver.jitterBufferTarget !== (delay || null)) return;
          // Small steps change the speed of the video a little instead of stopping it.
          if (wanted > delay + 10) delay = Math.min(delay + 50, wanted);
          else if (wanted < delay - 30 || wanted === 0) delay = Math.max(delay - 20, wanted, 0);
          soon = soon || wanted > delay + 10;
          delays.set(receiver, delay);
          receiver.jitterBufferTarget = delay || null;
        });
        interval = soon ? 100 : 1000;
        client._setTimer(check, interval);
      }).catch(ignore);
    }
    client._setTimer(check, 100);
  }

  function isFrom(publisherID) {
    return function (track) { return track.publisherID === publisherID; };
  }

  // Match each selected track to what its publisher sends now. A publisher that
  // rejoined can have new track IDs, and one that left has no tracks.
  function matchTracks(selected, members) {
    var unclaimed = new Map(members.map(function (member) {
      return [member.id, (member.tracks || []).slice()];
    }));
    function claim(entry, matches) {
      var tracks = unclaimed.get(entry.publisherID) || [];
      var index = tracks.findIndex(matches);
      return index < 0 ? null : tracks.splice(index, 1)[0];
    }
    // Unchanged track IDs keep their identity; only the remainder is matched
    // by kind, and no track is used twice.
    var unchanged = selected.map(function (entry) {
      return claim(entry, function (track) { return track.id === entry.trackID; });
    });
    var result = { available: [], missing: [], incomplete: false };
    selected.forEach(function (entry, index) {
      var track = unchanged[index] || claim(entry, function (candidate) {
        // subscribe() does not record a kind; it historically means video.
        return candidate.kind === (entry.kind || 'video');
      });
      if (track) {
        result.available.push({ publisherID: entry.publisherID, trackID: track.id, kind: entry.kind });
      } else {
        result.missing.push(entry);
        if (unclaimed.has(entry.publisherID)) result.incomplete = true;
      }
    });
    return result;
  }

  // Single-offer signaling does not trickle ICE candidates. Wait until the
  // candidate gathering phase completes and send localDescription.sdp.
  function waitForIceGatheringComplete(pc, timeoutMs) {
    if (!pc || pc.iceGatheringState === 'complete') return Promise.resolve();
    var timeout = Number.isFinite(timeoutMs) && timeoutMs > 0 ? timeoutMs : 8000;
    return new Promise(function (resolve, reject) {
      var previousHandler = pc.onicegatheringstatechange;
      var timer = global.setTimeout(function () {
        cleanup();
        // A STUN or TURN server that does not answer keeps gathering open.
        // The candidates found so far can still connect.
        if (hasCandidate(pc)) resolve();
        else reject(HamiError('ICE_GATHERING_TIMEOUT', 'ICE candidate gathering did not complete before timeout'));
      }, timeout);
      function cleanup() {
        global.clearTimeout(timer);
        if (pc.removeEventListener) pc.removeEventListener('icegatheringstatechange', check);
        else if (pc.onicegatheringstatechange === handleStateChange) pc.onicegatheringstatechange = previousHandler || null;
      }
      function check() {
        if (pc.iceGatheringState === 'complete') { cleanup(); resolve(); }
      }
      function handleStateChange(event) {
        if (typeof previousHandler === 'function') previousHandler.call(pc, event);
        check();
      }
      if (pc.addEventListener) pc.addEventListener('icegatheringstatechange', check);
      else pc.onicegatheringstatechange = handleStateChange;
      check();
    });
  }

  // withOpusDTX lets the browser's Opus encoder send almost nothing during
  // silence. The encoder follows the format parameters in the answer.
  function withOpusDTX(sdp) {
    return sdp.replace(/^a=rtpmap:(\d+) opus\/.*$/gim, function (line, payloadType) {
      return new RegExp('^a=fmtp:' + payloadType + ' ', 'm').test(sdp) ? line : line + '\r\na=fmtp:' + payloadType + ' usedtx=1';
    }).replace(/^a=fmtp:(\d+) .*$/gm, function (line, payloadType) {
      var opus = new RegExp('^a=rtpmap:' + payloadType + ' opus/', 'im').test(sdp);
      return opus && !/usedtx=/.test(line) ? line + ';usedtx=1' : line;
    });
  }

  // syncPausedLayers turns the video layers of a sender off, and on again. It
  // turns on only what it turned off, so the application's own choice stays.
  // setParameters() takes one change at a time, so changes wait for each other.
  async function syncPausedLayers(video) {
    if (video.busy) return;
    video.busy = true;
    for (var delay = 50; video.peer.iceConnectionState !== 'closed'; delay = Math.min(delay * 2, 2000)) {
      var resuming = false;
      try {
        var parameters = video.sender.getParameters();
        var changes = (parameters.encodings || []).filter(function (encoding) {
          var layer = encoding.rid || '';
          if (!video.paused.has(layer)) return video.off.has(layer);
          return encoding.active !== false && !video.off.has(layer);
        });
        if (changes.length === 0) break;
        changes.forEach(function (encoding) {
          encoding.active = !video.paused.has(encoding.rid || '');
          resuming = resuming || encoding.active;
        });
        await video.sender.setParameters(parameters);
        changes.forEach(function (encoding) {
          if (encoding.active) video.off.delete(encoding.rid || '');
          else video.off.add(encoding.rid || '');
        });
        delay = 25;
      } catch (_) {
        // The application may have changed the parameters at the same time. A
        // pause can wait for the server's next message; a resume cannot.
        if (!resuming) break;
        await new Promise(function (resolve) { global.setTimeout(resolve, delay); });
      }
    }
    video.busy = false;
  }

  // setH264CodecPreference sets codec preferences to H.264 profile 42001f
  // on the video transceiver before createOffer (S2, D13).
  function setH264CodecPreference(transceiver) {
    if (!transceiver || !transceiver.setCodecPreferences) return;
    var senderAPI = global.RTCRtpSender;
    if (!senderAPI || !senderAPI.getCapabilities) return;
    var caps = senderAPI.getCapabilities('video');
    if (!caps || !caps.codecs) return;
    var h264Codecs = caps.codecs.filter(function (c) {
      return c.mimeType === 'video/H264' &&
             c.sdpFmtpLine &&
             c.sdpFmtpLine.indexOf('profile-level-id=42001f') >= 0;
    });
    if (h264Codecs.length === 0) {
      console.warn('HamiSDK: No H.264 42001f codec found in browser capabilities');
      return;
    }
    try {
      transceiver.setCodecPreferences(h264Codecs);
    } catch (e) {
      console.warn('HamiSDK: setCodecPreferences failed:', e.message);
    }
  }

  // HamiClient joins a room, publishes local media and subscribes to
  // remote tracks.
  function HamiClient(opts) {
    opts = opts || {};
    if (!opts.serverUrl) {
      throw HamiError('INVALID_CONFIG', 'serverUrl must be a complete http(s) URI');
    }
    if (!opts.token) {
      throw HamiError('INVALID_CONFIG', 'token is required');
    }
    if (opts.tokenProvider !== undefined && typeof opts.tokenProvider !== 'function') {
      throw HamiError('INVALID_CONFIG', 'tokenProvider must be a function');
    }
    if (!opts.room) throw HamiError('INVALID_CONFIG', 'room is required');
    var parsedServerURL;
    try {
      parsedServerURL = new URL(opts.serverUrl);
    } catch (e) {
      throw HamiError('INVALID_CONFIG', 'serverUrl must be a complete http(s) URI; bracket IPv6 addresses, e.g. http://[2001:db8::1]:8080');
    }
    if (parsedServerURL.protocol !== 'http:' && parsedServerURL.protocol !== 'https:') {
      throw HamiError('INVALID_CONFIG', 'serverUrl must use http:// or https://');
    }
    this.serverUrl = opts.serverUrl.replace(/\/$/, '');
    this.token = opts.token;
    this.tokenProvider = opts.tokenProvider || null;
    this.room = opts.room;
    this.publisherID = opts.publisherID || '';
    this.viewerID = opts.viewerID || '';
    this.subscriberID = opts.subscriberID || this.viewerID;
    this.viewerLeavePath = opts.viewerLeavePath === undefined ? '/viewer/leave' : opts.viewerLeavePath;
    this.iceGatheringTimeoutMs = Number.isFinite(opts.iceGatheringTimeoutMs) && opts.iceGatheringTimeoutMs > 0 ? opts.iceGatheringTimeoutMs : 8000;
    this.requestTimeoutMs = Number.isFinite(opts.requestTimeoutMs) && opts.requestTimeoutMs > 0 ? Math.min(opts.requestTimeoutMs, 60000) : 15000;
    this.rtcConfiguration = opts.rtcConfiguration || null;
    this.displayName = opts.displayName || '';
    this.simulcast = opts.simulcast === true;
    this.opusDTX = opts.opusDTX === true;
    this.maxRepairDelayMs = Number.isFinite(opts.maxRepairDelayMs) && opts.maxRepairDelayMs >= 0 ? Math.min(opts.maxRepairDelayMs, 1000) : 250;
    this._sessionID = 'sess-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 10);
    this.pc = null;
    this.publishPC = null; // separate PC for publishing
    this._subscriptionTracks = null;
    this._missingTracks = []; // selected, but their publisher is away
    this._subscriptionUsesLegacyTransceivers = false;
    this.layer = 'top';
    this.renditionDecision = null;
    this.onTrack = opts.onTrack || null;
    this.onConnectionState = opts.onConnectionState || null;
    this.onError = opts.onError || null;
    this.onMemberJoined = opts.onMemberJoined || null;
    this.onMemberLeft = opts.onMemberLeft || null;
    this.onChat = opts.onChat || null;
    this.onPeerSignal = opts.onPeerSignal || null;
    this.autoReconnect = opts.autoReconnect === true;
    this._chatSeenIDs = new Set();
    this._chatSeenOrder = [];
    this._chatSequence = 0;
    this._pcFactory = opts.pcFactory || function (config) {
      if (typeof global.RTCPeerConnection !== 'function') throw HamiError('UNSUPPORTED_PLATFORM', 'RTCPeerConnection is not available in this runtime');
      return new global.RTCPeerConnection(config);
    };
    this._fetch = opts.fetchImpl || (typeof global.fetch === 'function' ? global.fetch.bind(global) : null);
    this._getUserMedia = opts.getUserMedia || (global.navigator && global.navigator.mediaDevices && global.navigator.mediaDevices.getUserMedia.bind(global.navigator.mediaDevices));
    this._eventSourceFactory = opts.eventSourceFactory || null;
    this._eventSource = null;
    this._eventsRoom = null;
    this._eventsReconnectGeneration = 0;
    this._eventsReconnectTimer = null;
    this._eventsReconnectAttempt = 0;
    this._eventMembers = new Map(); // member ID -> order and time of its last join
    this._eventMemberOrder = 0;
    this._departedMembers = null; // who left while the member list was loading
    this._rejoining = new Map(); // publisher to subscribe to again -> state of the checks
    this._resubscribing = false;
    this.pauseUnwatched = opts.pauseUnwatched === true;
    this._sentVideos = new Map(); // track ID on the server -> sender and its layers
    this._pauseTimer = null;
    this._eventsDemand = false; // the event stream was opened to hear what nobody watches
    this._localStream = null;
    this._cameraTrack = null;
    this._screenStream = null;
    this._screenTrack = null;
    this._publisherActive = false;
    this._viewerActive = false;
    this._legacyViewerJoin = false;
    this._subscriptionLayer = 'top';
    this._publisherReconnectGeneration = 0;
    this._viewerReconnectGeneration = 0;
    this._publishTask = null;
    this._publisherReconnectPromise = null;
    this._viewerReconnectPromise = null;
    this._publisherDisconnectTimer = null;
    this._viewerDisconnectTimer = null;
    this._publisherRetryCancel = null;
    this._viewerRetryCancel = null;
    this._failedConnections = { publisher: 0, viewer: 0 }; // in a row, without ever connecting
    this._tokenRefreshPromise = null;
    this._setTimer = global.setTimeout.bind(global);
    this._clearTimer = global.clearTimeout.bind(global);
    this._audioMuted = false;
    this._videoMuted = false;
    this._state = 'idle'; // idle, watching, live, left
  }

  HamiClient.prototype._attachMediaPeerListeners = function (kind, peer) {
    if (!peer) return;
    var self = this;
    peer.oniceconnectionstatechange = function () {
      // Older browsers have no connectionState.
      if (peer.connectionState === undefined && peer.iceConnectionState === 'connected') connectedPeers.add(peer);
      self._handleMediaPeerState(kind, peer, peer.iceConnectionState);
    };
    peer.onconnectionstatechange = function () {
      var connState = peer.connectionState;
      if (connState === 'connected') {
        if (kind === 'viewer' && !connectedPeers.has(peer)) waitForRepairs(self, peer);
        connectedPeers.add(peer);
      }
      if (connState === 'failed' || connState === 'closed') {
        self._handleMediaPeerState(kind, peer, connState);
      } else {
        self._syncMediaPeerDisconnectGrace(kind, peer);
      }
    };
  };

  // ICE and aggregate PeerConnection state are separate state machines. A
  // DTLS/transport disconnect can make connectionState disconnected while ICE
  // remains connected, so grace must remain active until neither is down.
  HamiClient.prototype._syncMediaPeerDisconnectGrace = function (kind, peer) {
    var isPublisher = kind === 'publisher';
    var peerField = isPublisher ? 'publishPC' : 'pc';
    var activeField = isPublisher ? '_publisherActive' : '_viewerActive';
    var timerField = isPublisher ? '_publisherDisconnectTimer' : '_viewerDisconnectTimer';
    if (this[peerField] !== peer) return;
    if (!this.autoReconnect || !this[activeField] || this._state === 'left') return;

    var disconnected = peer.iceConnectionState === 'disconnected' ||
      peer.connectionState === 'disconnected';
    if (disconnected) {
      if (this[timerField] === null) {
        var self = this;
        this[timerField] = this._setTimer(function () {
          self[timerField] = null;
          if (self._state !== 'left' && self[activeField] &&
              self[peerField] === peer &&
              (peer.iceConnectionState === 'disconnected' ||
               peer.connectionState === 'disconnected')) {
            self._beginMediaReconnect(kind, peer);
          }
        }, RECONNECT_GRACE_MS);
      }
    } else if (this[timerField] !== null) {
      this._clearTimer(this[timerField]);
      this[timerField] = null;
    }
  };

  HamiClient.prototype._handleMediaPeerState = function (kind, peer, state) {
    var isPublisher = kind === 'publisher';
    var peerField = isPublisher ? 'publishPC' : 'pc';
    var activeField = isPublisher ? '_publisherActive' : '_viewerActive';
    var timerField = isPublisher ? '_publisherDisconnectTimer' : '_viewerDisconnectTimer';
    if (this[peerField] !== peer) return;

    if (this.autoReconnect && this[activeField] && this._state !== 'left') {
      if (state === 'failed' || state === 'closed') {
        if (this[timerField] !== null) {
          this._clearTimer(this[timerField]);
          this[timerField] = null;
        }
        this._beginMediaReconnect(kind, peer);
      } else {
        this._syncMediaPeerDisconnectGrace(kind, peer);
      }
    } else if (state === 'failed') {
      this._reportFailedPeer(kind, peer);
    }

    if (this.onConnectionState) this.onConnectionState(state);
  };

  // Without autoReconnect. ICE and the connection both fail: report it once.
  HamiClient.prototype._reportFailedPeer = function (kind, peer) {
    if (this.autoReconnect || this._state === 'left' || failedPeers.has(peer) ||
        !this[kind === 'publisher' ? '_publisherActive' : '_viewerActive']) return;
    failedPeers.add(peer);
    this._reportConnectionFailure(kind);
  };

  HamiClient.prototype._beginMediaReconnect = function (kind, peer) {
    var isPublisher = kind === 'publisher';
    var peerField = isPublisher ? 'publishPC' : 'pc';
    var activeField = isPublisher ? '_publisherActive' : '_viewerActive';
    var promiseField = isPublisher ? '_publisherReconnectPromise' : '_viewerReconnectPromise';
    var generationField = isPublisher ? '_publisherReconnectGeneration' : '_viewerReconnectGeneration';
    if (!this.autoReconnect || this._state === 'left' || !this[activeField] ||
        this[peerField] !== peer || this[promiseField]) return;
    // A connection that never worked will probably fail again. Say so at once,
    // and count it, so that the next tries come later and end.
    if (connectedPeers.has(peer)) this._failedConnections[kind] = 0;
    else this._failedConnections[kind]++;
    var report = this._failedConnections[kind] === 1;
    this._startMediaRecovery(kind, peer, false);
    // Last, because onError may call stopPublishing(), which ends the recovery.
    if (report) this._reportConnectionFailure(kind);
  };

  // settled means that the caller already waited for late tracks.
  HamiClient.prototype._startMediaRecovery = function (kind, peer, settled) {
    var promiseField = kind === 'publisher' ? '_publisherReconnectPromise' : '_viewerReconnectPromise';
    var generation = this[kind === 'publisher' ? '_publisherReconnectGeneration' : '_viewerReconnectGeneration'];
    var self = this;
    var task = Promise.resolve().then(function () {
      return self._recoverMediaPeer(kind, peer, generation, settled);
    });
    this[promiseField] = task;
    task.then(function () {
      if (self[promiseField] === task) self[promiseField] = null;
    }, function (error) {
      if (self[promiseField] === task) self[promiseField] = null;
      self._reportReconnectFailure(error);
    });
    return task;
  };

  // Resolve the selected tracks against the server's member list. The server
  // refuses a request that names even one track it does not have.
  HamiClient.prototype._refreshSelectedTracks = async function () {
    var selected = (this._subscriptionTracks || []).concat(this._missingTracks);
    var members = null;
    try { members = (await this.getMembers()).members; } catch (_) { /* the join reports it */ }
    return Array.isArray(members)
      ? Object.assign(matchTracks(selected, members), { known: true })
      : { available: this._subscriptionTracks || [], missing: this._missingTracks, incomplete: false, known: false };
  };

  HamiClient.prototype._recoverMediaPeer = async function (kind, peer, generation, settled) {
    var isPublisher = kind === 'publisher';
    var peerField = isPublisher ? 'publishPC' : 'pc';
    var activeField = isPublisher ? '_publisherActive' : '_viewerActive';
    var generationField = isPublisher ? '_publisherReconnectGeneration' : '_viewerReconnectGeneration';
    if (this[peerField] !== peer) return;
    try {
      if (isPublisher) {
        await this._post('/publisher/leave', {
          room_id: this.room,
          publisher_id: this.publisherID,
          session_id: this._sessionID,
          token: this.token
        });
      } else if (this.viewerLeavePath && this.viewerID && this.subscriberID) {
        await this._post(this.viewerLeavePath, {
          room_id: this.room,
          viewer_id: this.viewerID,
          subscriber_id: this.subscriberID,
          token: this.token
        });
      }
    } catch (_) {
      // A failed cleanup request must not prevent the bounded reconnect path.
    }
    if (this[generationField] !== generation || this._state === 'left' ||
        this[peerField] !== peer) return;
    this[activeField] = true;
    this[peerField] = null;
    if (peer) closePeer(peer);
    this._state = isPublisher
      ? (this.pc ? 'watching' : 'idle')
      : (this.publishPC ? 'live' : 'idle');

    var lastError = null;
    for (var attempt = Math.max(0, this._failedConnections[kind] - 1); attempt < RECONNECT_MAX_ATTEMPTS; attempt++) {
      if (this[generationField] !== generation || this._state === 'left' || !this[activeField]) return;
      if (attempt > 0) await this._reconnectDelay(kind, attempt);
      if (this[generationField] !== generation || this._state === 'left' || !this[activeField]) return;
      try {
        if (isPublisher) {
          await this._publishStream(this._localStream, this._screenTrack || this._cameraTrack);
        } else if (this._legacyViewerJoin) {
          await this.join();
        } else {
          var refreshed = await this._refreshSelectedTracks();
          if (this[generationField] !== generation || this._state === 'left') return;
          // Tracks register one by one, so give late ones about two seconds.
          // Without room events nothing announces a publisher that returns.
          var late = refreshed.incomplete || (refreshed.missing.length > 0 && !this._eventSource);
          if (refreshed.available.length === 0 || (late && !settled && attempt < 4)) {
            throw HamiError('TRACK_UNAVAILABLE', 'a selected track is not available');
          }
          await this.subscribeTracks(refreshed.available, {
            layer: this._subscriptionLayer,
            switching: settled === true,
            _legacyTransceivers: this._subscriptionUsesLegacyTransceivers === true,
            _missingTracks: refreshed.missing
          });
          // Without an open event stream, nothing else reports that a track is back.
          if (!this._eventSource || this._eventSource.readyState !== 1) {
            refreshed.missing.forEach(function (track) { this._resubscribeAfterRejoin(track.publisherID, true); }, this);
          }
        }
        return;
      } catch (error) {
        lastError = error;
        if (error && !error.retryable && (error.code === 'AUTH_ERROR' || error.code === 'INVALID_CONFIG' ||
            error.code === 'UNSUPPORTED_PLATFORM' || error.code === 'CLIENT_LEFT')) break;
      }
    }

    if (this[generationField] === generation && this._state !== 'left') {
      this[activeField] = false;
      this._failedConnections[kind] = 0;
      this._reportReconnectFailure(lastError || HamiError('RECONNECT_FAILED', 'automatic media reconnect failed'));
    }
  };

  HamiClient.prototype._reconnectDelay = function (kind, attempt) {
    var baseMs = Math.min(250 * Math.pow(2, attempt - 1), 4000);
    var delayMs = Math.round(baseMs * (0.75 + Math.random() * 0.5));
    var self = this;
    return new Promise(function (resolve) {
      var cancelField = kind === 'publisher' ? '_publisherRetryCancel' : '_viewerRetryCancel';
      var timer = null;
      function finish() {
        if (timer !== null) self._clearTimer(timer);
        if (self[cancelField] === cancel) self[cancelField] = null;
        resolve();
      }
      var cancel = finish;
      timer = self._setTimer(finish, delayMs);
      self[cancelField] = cancel;
    });
  };

  HamiClient.prototype._cancelReconnectDelay = function (kind) {
    var cancelField = kind === 'publisher' ? '_publisherRetryCancel' : '_viewerRetryCancel';
    if (this[cancelField]) this[cancelField]();
  };

  HamiClient.prototype._reportConnectionFailure = function (kind) {
    this._reportReconnectFailure(HamiError('CONNECTION_FAILED', 'the ' + kind +
      ' media connection failed: check that the server\'s UDP ports are open and that its advertised address is right'));
  };

  HamiClient.prototype._reportReconnectFailure = function (error) {
    if (this.onError) {
      this.onError(error);
    } else if (global.console && typeof global.console.error === 'function') {
      global.console.error('HamiSDK: media connection problem:', scrubDetail(error && error.message));
    }
  };

  HamiClient.prototype._fetchWithTimeout = async function (url, init) {
    if (!this._fetch) throw HamiError('UNSUPPORTED_PLATFORM', 'fetch is not available in this runtime');
    if (typeof global.AbortController !== 'function') {
      throw HamiError('UNSUPPORTED_PLATFORM', 'AbortController is required for bounded Hami Media requests');
    }
    var controller = new global.AbortController();
    var timeoutMs = this.requestTimeoutMs;
    var timeout = global.setTimeout(function () { controller.abort(); }, timeoutMs);
    try {
      return await this._fetch(url, Object.assign({}, init || {}, { signal: controller.signal }));
    } catch (error) {
      if (controller.signal.aborted) {
        throw HamiError('REQUEST_TIMEOUT', 'Hami Media request timed out after ' + Math.round(timeoutMs / 1000) + ' seconds');
      }
      throw error;
    } finally {
      global.clearTimeout(timeout);
    }
  };

  HamiClient.prototype._post = async function (path, body) {
    if (!this._fetch) throw HamiError('UNSUPPORTED_PLATFORM', 'fetch is not available in this runtime');
    var requirement = this._tokenRequirement(path, body);
    await this._ensureToken(requirement.roles, requirement.subject, 'expired', null, requirement.room);
    body.token = this.token;
    var res;
    try {
      res = await this._fetchWithTimeout(this.serverUrl + path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
    } catch (e) {
      if (e && e.code === 'REQUEST_TIMEOUT') throw e;
      throw HamiError('NETWORK_ERROR', scrubDetail(e && e.message));
    }
    if (res.status === 401) {
      var failedToken = this.token;
      var refreshedToken = await this._ensureToken(
        requirement.roles,
        requirement.subject,
        'unauthorized',
        failedToken,
        requirement.room
      );
      body.token = refreshedToken;
      try {
        res = await this._fetchWithTimeout(this.serverUrl + path, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
        });
      } catch (e) {
        if (e && e.code === 'REQUEST_TIMEOUT') throw e;
      throw HamiError('NETWORK_ERROR', scrubDetail(e && e.message));
      }
    }
    if (res.status === 401) {
      var authMessage = path === '/viewer'
        ? 'viewer token rejected; it may be expired or its subject may not match the Viewer ID'
        : path === '/publisher'
          ? 'publisher token rejected; it may be expired or its subject or role may not match the publisher'
          : 'invalid or expired token';
      throw HamiError('AUTH_ERROR', authMessage);
    }
    if (!res.ok) {
      var errText = '';
      try { var errBody = await res.json(); errText = errBody.error || ''; } catch (_) {}
      throw HamiError('SERVER_ERROR', 'POST ' + path + ' failed: ' + res.status + ' ' + errText);
    }
    return res.json();
  };

  HamiClient.prototype._tokenRequirement = function (path, body) {
    if (path === '/publisher' || path === '/publisher/leave') {
      return { roles: ['publish'], subject: body.publisher_id || this.publisherID, room: this.room };
    }
    if (path === '/viewer' || path === '/viewer/leave' || path === this.viewerLeavePath) {
      return { roles: ['subscribe'], subject: body.viewer_id || this.viewerID, room: this.room };
    }
    if (path.indexOf('/peer-signal') >= 0) {
      return {
        roles: body.kind === 'offer' ? ['publish', 'relay'] : ['subscribe'],
        subject: body.kind === 'offer'
          ? (this.publisherID || this.viewerID)
          : (this.viewerID || this.publisherID),
        room: this.room
      };
    }
    return {
      roles: ['publish', 'subscribe'],
      subject: this.publisherID || this.viewerID,
      room: this.room
    };
  };

  HamiClient.prototype._tokenIsValid = function (token, roles, subject, room) {
    var claims = decodeTokenClaims(token);
    if (!claims || claims.room !== (room || this.room) ||
        claims.sub !== subject || !Number.isFinite(claims.exp) ||
        claims.exp <= Math.floor(Date.now() / 1000) ||
        !Array.isArray(claims.roles)) {
      return false;
    }
    return roles.some(function (role) { return claims.roles.indexOf(role) >= 0; });
  };

  HamiClient.prototype._ensureToken = async function (roles, subject, reason, failedToken, room) {
    roles = Array.isArray(roles) ? roles : [roles];
    room = room || this.room;
    if (this._tokenIsValid(this.token, roles, subject, room) &&
        (!failedToken || this.token !== failedToken)) {
      return this.token;
    }
    if (!this.tokenProvider) {
      throw HamiError('AUTH_ERROR', 'token is expired or does not match the required room, subject, and role');
    }
    // Share a refresh in progress. Its token can lack the role needed here,
    // because it was requested for another operation.
    while (this._tokenRefreshPromise) {
      var sharedToken = await this._tokenRefreshPromise;
      if (this._tokenIsValid(sharedToken, roles, subject, room)) return sharedToken;
    }

    var self = this;
    var refresh = Promise.resolve().then(async function () {
      var token;
      try {
        token = await withTimeout(self.tokenProvider({
          room: room,
          subject: subject,
          role: roles.length === 1 ? roles[0] : roles.join('|'),
          reason: reason
        }), self.requestTimeoutMs, 'tokenProvider did not answer in time');
      } catch (error) {
        var refreshError = HamiError('AUTH_ERROR', 'token refresh failed: ' + scrubDetail(error && error.message));
        // The backend may only be unreachable, so reconnection tries again.
        refreshError.retryable = true;
        throw refreshError;
      }
      if (!self._tokenIsValid(token, roles, subject, room)) {
        throw HamiError('AUTH_ERROR', 'refreshed token does not match the required room, subject, role, or expiry');
      }
      self.token = token;
      return token;
    });
    this._tokenRefreshPromise = refresh;
    try {
      return await refresh;
    } finally {
      if (this._tokenRefreshPromise === refresh) this._tokenRefreshPromise = null;
    }
  };

  HamiClient.prototype._get = async function (path, roles, subject, room) {
    if (!this._fetch) throw HamiError('UNSUPPORTED_PLATFORM', 'fetch is not available in this runtime');
    room = room || this.room;
    await this._ensureToken(roles, subject, 'expired', null, room);
    var url = this.serverUrl + path + '?token=' + encodeURIComponent(this.token);
    var res;
    try { res = await this._fetchWithTimeout(url); }
    catch (e) { if (e && e.code === 'REQUEST_TIMEOUT') throw e; throw HamiError('NETWORK_ERROR', scrubDetail(e && e.message)); }
    if (res.status === 401) {
      var failedToken = this.token;
      await this._ensureToken(roles, subject, 'unauthorized', failedToken, room);
      url = this.serverUrl + path + '?token=' + encodeURIComponent(this.token);
      try { res = await this._fetchWithTimeout(url); }
      catch (e) { if (e && e.code === 'REQUEST_TIMEOUT') throw e; throw HamiError('NETWORK_ERROR', scrubDetail(e && e.message)); }
    }
    if (res.status === 401) {
      throw HamiError('AUTH_ERROR', 'token rejected; it may be expired, for another room, or missing the required role');
    }
    if (!res.ok) throw HamiError('SERVER_ERROR', 'GET ' + path + ' failed: ' + res.status);
    return res.json();
  };

  // publish() creates a PeerConnection and negotiates a publish
  // offer (sendonly). The token must grant "publish" role.
  HamiClient.prototype.publish = async function (stream) {
    var publishing = this.publishPC;
    var task = this._publishStream(stream, null);
    if (!publishing) this._publishTask = task;
    return task;
  };

  // resumeVideoTrack is set only by reconnect: a screen share or replaced
  // camera must survive recovery instead of reverting to the original track.
  HamiClient.prototype._publishStream = async function (stream, resumeVideoTrack) {
    if (!stream || typeof stream.getTracks !== 'function') throw HamiError('INVALID_CONFIG', 'a MediaStream is required');
    if (!this.publisherID) throw HamiError('INVALID_CONFIG', 'publisherID is required before publish()');
    if (this.publishPC) throw HamiError('ALREADY_PUBLISHING', 'this client is already publishing');
    var tracks = stream.getTracks();
    if (!tracks || tracks.length === 0) throw HamiError('INVALID_CONFIG', 'the MediaStream has no tracks');

    var publishPC = this._pcFactory(this.getRTCConfiguration());
    this.publishPC = publishPC;
    var self = this;
    var registered = false;
    this._attachMediaPeerListeners('publisher', publishPC);
    this._localStream = stream;
    var reconnectGeneration = this._publisherReconnectGeneration;
    function requireActive() {
      if (reconnectGeneration !== self._publisherReconnectGeneration || self._state === 'left') {
        throw HamiError('CLIENT_LEFT', 'publishing was cancelled by leave');
      }
    }

    try {
      var resumeSender = null;
      tracks.forEach(function (track) {
        if (track.kind === 'audio') track.enabled = !self._audioMuted;
        if (track.kind === 'video') track.enabled = !self._videoMuted;
        var init = { direction: 'sendonly' };
        // Viewers' browsers keep the lips and the voice in step only for tracks of one stream.
        if (typeof global.MediaStream === 'function' && stream instanceof global.MediaStream) init.streams = [stream];
        if (track.kind === 'video' && self.simulcast) init.sendEncodings = simulcastEncodingParameters();
        var transceiver = publishPC.addTransceiver(track, init);
        if (track.kind === 'video') {
          setH264CodecPreference(transceiver);
          self._sentVideos.set(track.id, { peer: publishPC, sender: transceiver.sender, paused: new Set(), off: new Set(), busy: false });
          if (!resumeVideoTrack) self._cameraTrack = track;
          else if (!resumeSender && resumeVideoTrack !== track) resumeSender = transceiver.sender;
        }
      });
      // Replace before negotiation so the original track ID stays stable and
      // no frame of the original source is sent.
      if (resumeSender) {
        resumeVideoTrack.enabled = !this._videoMuted;
        await resumeSender.replaceTrack(resumeVideoTrack);
      }

      var offer = await untilClosed(publishPC, publishPC.createOffer());
      await untilClosed(publishPC, publishPC.setLocalDescription(offer));
      await untilClosed(publishPC, waitForIceGatheringComplete(publishPC, this.iceGatheringTimeoutMs));
      requireActive();
      var localSDP = publishPC.localDescription && publishPC.localDescription.sdp;
      if (!localSDP) throw HamiError('SDP_ERROR', 'local SDP offer is missing after ICE gathering');

      var ans = await this._post('/publisher', {
        room_id: this.room,
        publisher_id: this.publisherID,
        offer: localSDP,
        renditions: this.simulcast ? LAYERS.slice() : [],
        token: this.token,
        display_name: this.displayName,
        session_id: this._sessionID
      });
      registered = true;
      if (!ans.answer) throw HamiError('SERVER_ERROR', 'publish answer missing');
      requireActive();
      var answerSDP = this.opusDTX ? withOpusDTX(ans.answer) : ans.answer;
      await untilClosed(publishPC, publishPC.setRemoteDescription({ type: 'answer', sdp: answerSDP }));
      requireActive();
      this._state = 'live';
      this._publisherActive = true;
      if (!this._eventsDemand && this._mayAskForDemand(this._eventsRoom || this.room)) this.connectEvents();
      return { published: tracks.length, simulcast: this.simulcast, renditions: this.simulcast ? LAYERS.slice() : [] };
    } catch (error) {
      if (registered) {
        try { await this._post('/publisher/leave', { room_id: this.room, publisher_id: this.publisherID, session_id: this._sessionID, token: this.token }); }
        catch (_) { /* best-effort server cleanup */ }
      }
      closePeer(publishPC);
      if (this.publishPC === publishPC) this.publishPC = null;
      this._state = this._state === 'left' ? 'left' : (this.pc ? 'watching' : 'idle');
      throw error;
    }
  };

  HamiClient.prototype.replaceVideoTrack = async function (track) {
    if (!track || track.kind !== 'video') {
      throw HamiError('INVALID_TRACK', 'a video MediaStreamTrack is required');
    }
    if (!this.publishPC) throw HamiError('NOT_PUBLISHING', 'publish first');
    var sender = this.publishPC.getSenders().find(function (candidate) {
      return candidate.track && candidate.track.kind === 'video';
    });
    if (!sender) throw HamiError('NO_VIDEO_SENDER', 'no video sender found');
    track.enabled = !this._videoMuted;
    await sender.replaceTrack(track);
    this._cameraTrack = track;
    return { replaced: true };
  };

  // subscribeTracks() creates one recv-only PeerConnection for a bounded set
  // of publisher tracks. subscribe() uses the same path with one track.
  HamiClient.prototype.subscribeTracks = async function (tracks, options) {
    options = options || {};
    if (!this.viewerID) throw HamiError('INVALID_CONFIG', 'viewerID is required before subscribe()');
    if (!Array.isArray(tracks) || tracks.length === 0) throw HamiError('INVALID_CONFIG', 'tracks must contain at least one track');
    if (tracks.length > 20) throw HamiError('INVALID_CONFIG', 'tracks is limited to 20 entries');
    if (this.pc) throw HamiError('ALREADY_SUBSCRIBED', 'this client already has an active viewer connection');
    // layer is 'single' after a join without simulcast. That is no request.
    var requestedLayer = options.layer || (this.layer === 'single' ? this._subscriptionLayer : this.layer);
    if (LAYERS.indexOf(requestedLayer) === -1) throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    tracks.forEach(function (entry) {
      if (!entry || typeof entry.publisherID !== 'string' || !entry.publisherID ||
          typeof entry.trackID !== 'string' || !entry.trackID) {
        throw HamiError('INVALID_CONFIG', 'each track requires publisherID and trackID');
      }
    });
    var memberTracks = null;
    if (tracks.some(function (entry) { return !entry || !entry.kind; }) &&
        options._legacyTransceivers !== true) {
      if (typeof this.getMembers !== 'function') {
        throw HamiError('INVALID_CONFIG', 'track kind is required when room member metadata is unavailable');
      }
      var members = await this.getMembers();
      memberTracks = [];
      (members.members || []).forEach(function (member) {
        (member.tracks || []).forEach(function (track) {
          memberTracks.push({ publisherID: member.id, trackID: track.id, kind: track.kind });
        });
      });
    }

    var keys = [];
    var seen = {};
    for (var i = 0; i < tracks.length; i++) {
      var entry = tracks[i];
      if (!entry || typeof entry.publisherID !== 'string' || !entry.publisherID ||
          typeof entry.trackID !== 'string' || !entry.trackID) {
        throw HamiError('INVALID_CONFIG', 'each track requires publisherID and trackID');
      }
      var kind = entry.kind;
      if (!kind && memberTracks) {
        var metadata = memberTracks.find(function (item) {
          return item.publisherID === entry.publisherID && item.trackID === entry.trackID;
        });
        kind = metadata && metadata.kind;
      }
      if (options._legacyTransceivers !== true && kind !== 'audio' && kind !== 'video') {
        throw HamiError('INVALID_TRACK', 'track kind must be audio or video and match room member metadata');
      }
      var key = { publisher_id: entry.publisherID, track_id: entry.trackID };
      if (kind === 'video' || options._legacyTransceivers === true) key.layer = requestedLayer;
      var identity = key.publisher_id + '\u0000' + key.track_id + '\u0000' + (key.layer || '');
      if (!seen[identity]) {
        seen[identity] = true;
        keys.push({ key: key, kind: kind });
      }
    }
    if (keys.length === 0) throw HamiError('INVALID_CONFIG', 'tracks must contain at least one unique track');

    this.subscriberID = this.subscriberID || this.viewerID;
    this._publisherID = keys[0].key.publisher_id;
    this._trackID = keys[0].key.track_id;
    var pc = this._pcFactory(this.getRTCConfiguration());
    this.pc = pc;
    var self = this;
    var registered = false;
    var viewerTrackMetadata = new WeakMap();
    pc.ontrack = function (ev) {
      if (self.pc !== pc || self._state === 'left') return;
      if (self.onTrack) {
        var selectedTrack = ev.transceiver
          ? (viewerTrackMetadata.get(ev.transceiver) || null)
          : null;
        self.onTrack(
          ev.track,
          ev.streams,
          ev.transceiver ? ev.transceiver.mid : null,
          selectedTrack
        );
      }
    };
    this._attachMediaPeerListeners('viewer', pc);
    var reconnectGeneration = this._viewerReconnectGeneration;
    function requireActive() {
      if (reconnectGeneration !== self._viewerReconnectGeneration || self._state === 'left') {
        throw HamiError('CLIENT_LEFT', 'subscription was cancelled by leave');
      }
    }

    try {
      if (options._legacyTransceivers === true) {
        pc.addTransceiver('video', { direction: 'recvonly' });
        pc.addTransceiver('audio', { direction: 'recvonly' });
      } else {
        for (var ti = 0; ti < keys.length; ti++) {
          var receiveTransceiver = pc.addTransceiver(keys[ti].kind, { direction: 'recvonly' });
          viewerTrackMetadata.set(receiveTransceiver, {
            publisherID: keys[ti].key.publisher_id,
            trackID: keys[ti].key.track_id,
            kind: keys[ti].kind
          });
        }
      }
      var offer = await untilClosed(pc, pc.createOffer());
      await untilClosed(pc, pc.setLocalDescription(offer));
      await untilClosed(pc, waitForIceGatheringComplete(pc, this.iceGatheringTimeoutMs));
      requireActive();
      var localSDP = pc.localDescription && pc.localDescription.sdp;
      if (!localSDP) throw HamiError('SDP_ERROR', 'local SDP offer is missing after ICE gathering');

      var ans = await this._post('/viewer', {
        room_id: this.room,
        viewer_id: this.viewerID,
        subscriber_id: this.subscriberID,
        key: keys.length === 1 ? keys[0].key : undefined,
        keys: keys.length > 1 ? keys.map(function (item) { return item.key; }) : undefined,
        offer: localSDP,
        token: this.token,
        switching: options.switching === true
      });
      registered = true;
      if (!ans.answer) throw HamiError('SERVER_ERROR', 'subscribe answer missing');
      requireActive();
      await untilClosed(pc, pc.setRemoteDescription({ type: 'answer', sdp: ans.answer }));
      requireActive();
      this._state = 'watching';
      this._viewerActive = true;
      this.layer = ans.layer || 'single';
      this.renditionDecision = ans.rendition_decision || null;
      this._subscriptionLayer = requestedLayer;
      this._subscriptionTracks = keys.map(function (item) {
        return {
          publisherID: item.key.publisher_id,
          trackID: item.key.track_id,
          kind: item.kind
        };
      });
      this._missingTracks = options._missingTracks || [];
      this._subscriptionUsesLegacyTransceivers = options._legacyTransceivers === true;
      this._legacyViewerJoin = false;
      return { room: this.room, layer: this.layer, renditionDecision: this.renditionDecision };
    } catch (error) {
      if (registered) {
        try { await this._post('/viewer/leave', { room_id: this.room, viewer_id: this.viewerID, subscriber_id: this.subscriberID, token: this.token }); }
        catch (_) { /* best-effort server cleanup */ }
      }
      closePeer(pc);
      if (this.pc === pc) this.pc = null;
      this._state = this._state === 'left' ? 'left' : (this.publishPC ? 'live' : 'idle');
      throw error;
    }
  };

  // Legacy one-track API delegates to the shared multi-track lifecycle.
  HamiClient.prototype.subscribe = async function (publisherID, trackID, options) {
    if (typeof publisherID !== 'string' || !publisherID) throw HamiError('INVALID_CONFIG', 'publisherID is required before subscribe()');
    if (typeof trackID !== 'string' || !trackID) throw HamiError('INVALID_CONFIG', 'trackID is required before subscribe()');
    var legacyOptions = Object.assign({}, options || {}, { _legacyTransceivers: true });
    return this.subscribeTracks([{ publisherID: publisherID, trackID: trackID }], legacyOptions);
  };

  // For backward compatibility: join() now calls subscribe() on a default track.
  HamiClient.prototype.join = async function () {
    if (this.pc) throw HamiError('ALREADY_JOINED', 'already joined room ' + this.room);
    this.viewerID = this.viewerID || 'viewer-' + Date.now();
    this.subscriberID = this.subscriberID || this.viewerID;
    this._publisherID = 'default';
    this._trackID = 'video-0';
    var pc = this._pcFactory(this.getRTCConfiguration());
    this.pc = pc;
    var self = this;
    pc.ontrack = function (ev) {
      if (self.pc !== pc || self._state === 'left') return;
      if (self.onTrack) {
        self.onTrack(ev.track, ev.streams, ev.transceiver ? ev.transceiver.mid : null);
      }
    };
    this._attachMediaPeerListeners('viewer', pc);
    var reconnectGeneration = this._viewerReconnectGeneration;
    var registered = false;
    function requireActive() {
      if (reconnectGeneration !== self._viewerReconnectGeneration || self._state === 'left') {
        throw HamiError('CLIENT_LEFT', 'subscription was cancelled by leave');
      }
    }
    this._legacyViewerJoin = true;
    try {
      pc.addTransceiver('video', { direction: 'recvonly' });
      pc.addTransceiver('audio', { direction: 'recvonly' });
      var offer = await untilClosed(pc, pc.createOffer());
      await untilClosed(pc, pc.setLocalDescription(offer));
      await untilClosed(pc, waitForIceGatheringComplete(pc, this.iceGatheringTimeoutMs));
      requireActive();
      var localSDP = pc.localDescription && pc.localDescription.sdp;
      if (!localSDP) throw HamiError('SDP_ERROR', 'local SDP offer is missing after ICE gathering');
      var ans = await this._post('/viewer', {
        room_id: this.room, viewer_id: this.viewerID, subscriber_id: this.subscriberID,
        key: { publisher_id: 'default', track_id: 'video-0' }, offer: localSDP, token: this.token
      });
      registered = true;
      if (!ans.answer) throw HamiError('SERVER_ERROR', 'subscribe answer missing');
      await untilClosed(pc, pc.setRemoteDescription({ type: 'answer', sdp: ans.answer }));
      requireActive();
      this._state = 'watching';
      this._viewerActive = true;
      return { room: this.room, layer: this.layer };
    } catch (error) {
      if (registered) {
        try { await this._post('/viewer/leave', { room_id: this.room, viewer_id: this.viewerID, subscriber_id: this.subscriberID, token: this.token }); }
        catch (_) { /* best-effort server cleanup */ }
      }
      closePeer(pc);
      if (this.pc === pc) this.pc = null;
      this._state = this._state === 'left' ? 'left' : (this.publishPC ? 'live' : 'idle');
      throw error;
    }
  };

  // S5: mute/unmute toggles track.enabled without renegotiation.
  HamiClient.prototype.muteAudio = function (muted) {
    this._audioMuted = Boolean(muted);
    if (!this.publishPC) return;
    this.publishPC.getSenders().forEach(function (s) {
      if (s.track && s.track.kind === 'audio') s.track.enabled = !this._audioMuted;
    }, this);
  };

  HamiClient.prototype.muteVideo = function (muted) {
    this._videoMuted = Boolean(muted);
    if (!this.publishPC) return;
    this.publishPC.getSenders().forEach(function (s) {
      if (s.track && s.track.kind === 'video') s.track.enabled = !this._videoMuted;
    }, this);
  };

  HamiClient.prototype._stopScreenTracks = function () {
    var stream = this._screenStream;
    var track = this._screenTrack;
    this._screenStream = null;
    this._screenTrack = null;
    if (track) {
      try { track.onended = null; } catch (_) {}
      try { if (typeof track.stop === 'function') track.stop(); } catch (_) {}
    }
    if (stream && typeof stream.getTracks === 'function') {
      stream.getTracks().forEach(function (t) {
        if (t === track) return;
        try { t.onended = null; } catch (_) {}
        try { if (typeof t.stop === 'function') t.stop(); } catch (_) {}
      });
    }
  };

  // S6: screen share with replaceTrack.
  HamiClient.prototype.shareScreen = async function () {
    if (!this.publishPC) throw HamiError('NOT_PUBLISHING', 'publish first');
    var generation = this._publisherReconnectGeneration; // leave and stop change it
    var screenStream = await navigator.mediaDevices.getDisplayMedia({ video: true });
    var screenTrack;
    try {
      screenTrack = screenStream.getVideoTracks()[0];
      if (!screenTrack) throw HamiError('NO_VIDEO_TRACK', 'display media returned no video track');
      // Publishing can stop or reconnect while the user chooses a screen.
      var publishPC = this.publishPC;
      if (!publishPC || generation !== this._publisherReconnectGeneration) {
        throw HamiError('NOT_PUBLISHING', 'publishing stopped before the screen was chosen');
      }
      screenTrack.enabled = !this._videoMuted;
      var sender = publishPC.getSenders().find(function (s) {
        return s.track && s.track.kind === 'video';
      });
      if (!sender) throw HamiError('NO_VIDEO_SENDER', 'no video sender found');
      await sender.replaceTrack(screenTrack);
      if (this.publishPC !== publishPC || generation !== this._publisherReconnectGeneration) {
        throw HamiError('NOT_PUBLISHING', 'publishing stopped before the screen was shared');
      }
    } catch (err) {
      if (typeof screenStream.getTracks === 'function') {
        screenStream.getTracks().forEach(function (t) { try { t.stop(); } catch (_) {} });
      }
      throw err;
    }
    this._stopScreenTracks();
    this._screenStream = screenStream;
    this._screenTrack = screenTrack;
    var self = this;
    screenTrack.onended = function () {
      var activePC = self.publishPC;
      if (self._screenTrack === screenTrack) {
        self._screenStream = null;
        self._screenTrack = null;
      }
      // Return to camera when screen share stops
      if (activePC && self._cameraTrack) {
        var currentSender = activePC.getSenders().find(function (s) {
          return s.track === screenTrack || (s.track && s.track.kind === 'video');
        });
        if (currentSender) {
          self._cameraTrack.enabled = !self._videoMuted;
          currentSender.replaceTrack(self._cameraTrack);
        }
      }
    };
    return { sharing: true };
  };

  HamiClient.prototype.stopScreenShare = async function () {
    try {
      if (!this.publishPC || !this._cameraTrack) return;
      var sender = this.publishPC.getSenders().find(function (s) {
        return s.track && s.track.kind === 'video';
      });
      if (sender) {
        this._cameraTrack.enabled = !this._videoMuted;
        await sender.replaceTrack(this._cameraTrack);
      }
    } finally {
      this._stopScreenTracks();
    }
  };

  // S7: stop going live without leaving the room.
  HamiClient.prototype.stopPublishing = async function () {
    if (!this.publishPC && !this._publisherActive && !this._publisherReconnectPromise) return;
    this._publisherActive = false;
    this._failedConnections.publisher = 0;
    this._publisherReconnectGeneration++;
    this._cancelReconnectDelay('publisher');
    if (this._publisherDisconnectTimer !== null) {
      this._clearTimer(this._publisherDisconnectTimer);
      this._publisherDisconnectTimer = null;
    }
    this._stopScreenTracks();
    // Stop sending before the request: the server may be slow to answer.
    var peer = this.publishPC;
    if (peer) closePeer(peer);
    this._sentVideos.clear();
    this._pauseLayers([], 0);
    var cancelled = [this._publishTask, this._publisherReconnectPromise];
    var leaveError = null;
    try {
      await this._post('/publisher/leave', {
        room_id: this.room,
        publisher_id: this.publisherID,
        session_id: this._sessionID,
        token: this.token
      });
    } catch (error) {
      leaveError = error;
    }
    // Their cleanup must finish first, or it would remove the next publish().
    await Promise.all(cancelled.map(function (task) { return task && task.catch(ignore); }));
    if (this.publishPC === peer) this.publishPC = null;
    if (this._state !== 'left') this._state = this.pc ? 'watching' : 'idle';
    if (leaveError) throw leaveError;
  };

  // _pauseLayers stops the video that, as the server says, no viewer needs. The
  // pause ends after expiresMs, so a lost message cannot keep the video off.
  HamiClient.prototype._pauseLayers = function (paused, expiresMs) {
    if (this._pauseTimer !== null) this._clearTimer(this._pauseTimer);
    this._pauseTimer = null;
    if (paused.length > 0) {
      var self = this;
      this._pauseTimer = this._setTimer(function () { self._pauseLayers([], 0); }, expiresMs);
    }
    this._sentVideos.forEach(function (video, trackID) {
      video.paused = new Set(paused.filter(function (entry) { return entry.track_id === trackID; })
        .map(function (entry) { return entry.layer || ''; }));
      syncPausedLayers(video);
    });
  };

  // _mayAskForDemand reports whether an event stream for room can also say what
  // nobody watches. The server tells only the publisher itself, and a stream
  // must not need more than the token that room events need.
  HamiClient.prototype._mayAskForDemand = function (room) {
    return this.pauseUnwatched && room === this.room && this.publisherID !== '' &&
      (!this.viewerID || this.viewerID === this.publisherID) && (this._publisherActive || this.hasRole('publish'));
  };

  // S8: connect to the SSE event stream for presence and chat.
  HamiClient.prototype.connectEvents = function (room) {
    var eventsRoom = room || this.room;
    this._eventsReconnectGeneration++;
    if (this._eventsReconnectTimer !== null) {
      this._clearTimer(this._eventsReconnectTimer);
      this._eventsReconnectTimer = null;
    }
    if (this._eventSource) {
      try { this._eventSource.close(); } catch (_) {}
      this._eventSource = null;
    }
    this._pauseLayers([], 0); // until the new stream says otherwise
    this._eventsDemand = false;
    if (this._eventsRoom !== eventsRoom) this._eventMembers.clear();
    this._eventsRoom = eventsRoom;
    this._eventsReconnectAttempt = 0;
    this._openEventSource(eventsRoom, this._eventsReconnectGeneration, 0);
  };

  HamiClient.prototype._openEventSource = async function (room, generation, attempt) {
    if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
    var self = this;
    try {
      var demand = this._mayAskForDemand(room);
      if (demand) {
        try { await this._ensureToken(['publish'], this.publisherID, 'expired', null, room); }
        catch (_) { demand = false; } // room events need less
      }
      if (!demand) await this._ensureToken(['subscribe'], this.viewerID || this.publisherID, 'expired', null, room);
      if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
      var url = this.serverUrl + '/rooms/' + encodeURIComponent(room) +
                '/events?token=' + encodeURIComponent(this.token) + (demand ? '&demand=1' : '');
      var source;
      if (this._eventSourceFactory) source = this._eventSourceFactory(url);
      else {
        if (typeof global.EventSource !== 'function') throw HamiError('UNSUPPORTED_PLATFORM', 'EventSource is not available; provide eventSourceFactory');
        source = new global.EventSource(url);
      }
      if (generation !== this._eventsReconnectGeneration || this._state === 'left') {
        try { source.close(); } catch (_) {}
        return;
      }
      this._eventSource = source;
      this._eventsDemand = demand;
      source.onopen = function () {
        if (self._eventSource !== source || generation !== self._eventsReconnectGeneration) return;
        self._rehydrateEventMembers(room, generation);
      };
      source.addEventListener('publisher-joined', function (ev) {
        var data = JSON.parse(ev.data);
        self._noteEventMember(data);
        if (self.onMemberJoined) self.onMemberJoined(data);
        // Human continuity: if a publisher we watch rejoins/replaces its
        // session (second device, reconnect), our subscription still points
        // at the dead track. Refresh track IDs and resubscribe same layer.
        var joinedID = data && (data.id || data.publisher_id || data.publisherID);
        if (joinedID && (self.pc || self._viewerReconnectPromise) &&
            (self._subscriptionTracks || []).concat(self._missingTracks).some(isFrom(joinedID))) {
          self._resubscribeAfterRejoin(joinedID);
        }
      });
      source.addEventListener('publisher-left', function (ev) {
        var data = JSON.parse(ev.data);
        if (data) {
          self._eventMembers.delete(data.id);
          self._rejoining.delete(data.id);
          if (self._departedMembers) self._departedMembers.add(data.id);
        }
        if (self.onMemberLeft) self.onMemberLeft(data);
      });
      source.addEventListener('chat', function (ev) {
        var data = JSON.parse(ev.data);
        var chatID = data && data.id
          ? String(data.id)
          : [data && data.from, data && data.text, data && data.at].join('|');
        if (self._chatSeenIDs.has(chatID)) return;
        self._chatSeenIDs.add(chatID);
        self._chatSeenOrder.push(chatID);
        if (self._chatSeenOrder.length > 1024) {
          var expiredID = self._chatSeenOrder.shift();
          self._chatSeenIDs.delete(expiredID);
        }
        if (self.onChat) self.onChat(data);
      });
      source.addEventListener('peer-signal', function (ev) {
        var data;
        try { data = JSON.parse(ev.data); }
        catch (_) {
          if (self.onError) self.onError(HamiError('SIGNAL_ERROR', 'invalid peer signal event'));
          return;
        }
        if (self.onPeerSignal) self.onPeerSignal(data);
      });
      source.addEventListener('publisher-demand', function (ev) {
        var data = JSON.parse(ev.data);
        if (self._eventSource !== source || !demand || data.publisher_id !== self.publisherID) return;
        self._pauseLayers(data.paused || [], data.expires_ms);
      });
      source.onerror = function () {
        if (self._eventSource !== source || generation !== self._eventsReconnectGeneration) return;
        self._pauseLayers([], 0); // the server cannot announce the next viewer now
        self._handleEventStreamFailure(room, generation, self._eventsReconnectAttempt);
      };
    } catch (error) {
      if (generation === this._eventsReconnectGeneration && this._state !== 'left') {
        this._handleEventStreamFailure(room, generation, attempt, error);
      }
    }
  };

  HamiClient.prototype._rehydrateEventMembers = async function (room, generation) {
    if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
    var before = this._eventMemberOrder;
    var departed = this._departedMembers = new Set();
    try {
      var result = await this.getMembers(room);
      if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
      // Healthy again: the retry limit counts consecutive failures only.
      this._eventsReconnectAttempt = 0;
      var members = result.members || [];
      // Report members that left while the stream was down. One that joined
      // after this request started may be missing from its answer.
      this._eventMembers.forEach(function (known, id) {
        if (known.order > before || members.some(function (member) { return member.id === id; })) return;
        this._eventMembers.delete(id);
        if (this.onMemberLeft) this.onMemberLeft({ id: id });
      }, this);
      members.forEach(function (member) {
        if (departed.has(member.id)) return; // left after the list was made
        var rejoined = this._rejoinedUnseen(member, before > 0);
        this._noteEventMember(member);
        if (this.onMemberJoined) this.onMemberJoined(member);
        if (rejoined) this._resubscribeAfterRejoin(member.id);
      }, this);
    } catch (error) {
      if (generation === this._eventsReconnectGeneration && this._state !== 'left') {
        this._handleEventStreamFailure(room, generation, this._eventsReconnectAttempt, error);
      }
    } finally {
      if (this._departedMembers === departed) this._departedMembers = null;
    }
  };

  HamiClient.prototype._noteEventMember = function (member) {
    if (member && member.id) {
      this._eventMembers.set(member.id, { order: ++this._eventMemberOrder, joinedAt: member.joined_at });
    }
  };

  // Report whether a watched publisher joined again while the event stream was
  // down. Its new tracks can have the same IDs, so its join time counts too.
  HamiClient.prototype._rejoinedUnseen = function (member, seenBefore) {
    var watched = (this._subscriptionTracks || []).filter(isFrom(member.id));
    var missing = this._missingTracks.filter(isFrom(member.id));
    if ((!this.pc && !this._viewerReconnectPromise) || watched.length + missing.length === 0) return false;
    var known = this._eventMembers.get(member.id);
    var sent = matchTracks(watched.concat(missing), [member]).available;
    return (known ? known.joinedAt !== member.joined_at : seenBefore) || sent.length !== watched.length ||
      sent.some(function (track, index) { return track.trackID !== watched[index].trackID; });
  };

  HamiClient.prototype._handleEventStreamFailure = function (room, generation, attempt, error) {
    if (generation !== this._eventsReconnectGeneration ||
        this._state === 'left' || this._eventsReconnectTimer !== null) return;
    if (this.autoReconnect || !this._eventSource || this._eventSource.readyState === 2) this._eventsDemand = false;
    if (!this.autoReconnect) {
      // EventSource retries a dropped connection itself. Report only a stream
      // that could not start or that the browser gave up on.
      if (this.onError && (error || !this._eventSource || this._eventSource.readyState === 2)) {
        this.onError(error || HamiError('SSE_ERROR', 'event stream closed'));
      }
      return;
    }
    if (this._eventSource) {
      try { this._eventSource.close(); } catch (_) {}
      this._eventSource = null;
    }
    if (this.onError) {
      this.onError(error || HamiError('SSE_ERROR', 'event stream disconnected'));
    }
    if (attempt >= EVENTS_RECONNECT_MAX_ATTEMPTS) {
      this._reportReconnectFailure(error || HamiError('RECONNECT_FAILED', 'event stream reconnect failed'));
      return;
    }
    var nextAttempt = attempt + 1;
    var baseMs = Math.min(250 * Math.pow(2, attempt), 4000);
    var delayMs = Math.round(baseMs * (0.75 + Math.random() * 0.5));
    var self = this;
    this._eventsReconnectTimer = this._setTimer(function () {
      self._eventsReconnectTimer = null;
      if (generation !== self._eventsReconnectGeneration || self._state === 'left') return;
      self._eventsReconnectAttempt = nextAttempt;
      self._openEventSource(room, generation, nextAttempt);
    }, delayMs);
  };

  // sendPeerSignal() exchanges bounded SDP offer/answer messages through
  // the room control plane. Media and DataChannels stay peer-to-peer.
  HamiClient.prototype.sendPeerSignal = async function (to, signalID, kind, sdp) {
    if (typeof to !== 'string' || !to || to.length > 128) {
      throw HamiError('INVALID_SIGNAL', 'to must be a participant identity');
    }
    if (typeof signalID !== 'string' || !signalID || signalID.length > 128) {
      throw HamiError('INVALID_SIGNAL', 'signalID must be a bounded non-empty string');
    }
    if (kind !== 'offer' && kind !== 'answer') {
      throw HamiError('INVALID_SIGNAL', 'kind must be offer or answer');
    }
    var canOffer = this.hasRole('publish') || this.hasRole('relay');
    if ((kind === 'offer' && !canOffer) || (kind === 'answer' && !this.hasRole('subscribe'))) {
      throw HamiError('AUTH_ERROR', 'token does not grant the required role for peer signaling');
    }
    if (typeof sdp !== 'string' || !sdp || sdp.length > 48 * 1024) {
      throw HamiError('INVALID_SIGNAL', 'SDP is empty or exceeds 48 KiB');
    }
    return this._post('/rooms/' + encodeURIComponent(this.room) + '/peer-signal', {
      token: this.token,
      to: to,
      signal_id: signalID,
      kind: kind,
      sdp: sdp
    });
  };

  // hasRole checks the signed token's declared role claims. The server
  // independently verifies these permissions; this is an early client guard.
  HamiClient.prototype.hasRole = function (role) {
    if (typeof role !== 'string' || !role) return false;
    var claims = decodeTokenClaims(this.token);
    return Boolean(claims && Array.isArray(claims.roles) && claims.roles.indexOf(role) >= 0);
  };

  // Return the validated ICE configuration derived from this participant's token.
  HamiClient.prototype.getRTCConfiguration = function () {
    return this.rtcConfiguration ? Object.assign({}, this.rtcConfiguration) : iceConfigFromToken(this.token);
  };

  // S10: send a chat message.
  HamiClient.prototype.sendChat = async function (text) {
    var sender = this.displayName || this.publisherID || this.viewerID || 'anonymous';
    var messageID = sender + ':' + Date.now() + ':' + (++this._chatSequence);
    return this._post('/rooms/' + encodeURIComponent(this.room) + '/chat', {
      token: this.token,
      text: text,
      from: sender,
      id: messageID
    });
  };

  // S8: get the member list.
  HamiClient.prototype.getMembers = async function (room) {
    return this._get(
      '/rooms/' + encodeURIComponent(room || this.room) + '/members',
      ['subscribe'],
      this.viewerID || this.publisherID,
      room || this.room
    );
  };

  // switchLayer() replaces this subscriber with one bound to the requested RID.

  // getPeers returns the authenticated live peer roster and explicit relay capability.
  HamiClient.prototype.getPeers = async function (room) {
    return this._get(
      '/rooms/' + encodeURIComponent(room || this.room) + '/peers',
      ['subscribe'],
      this.viewerID || this.publisherID,
      room || this.room
    );
  };

  // A publisher that rejoins gets new server tracks, so this viewer must join
  // them again. Its old connection stays up until they are ready. waiting means
  // that nobody rejoined yet: act only when a missing track is back.
  HamiClient.prototype._resubscribeAfterRejoin = async function (publisherID, waiting) {
    if (waiting && this._rejoining.has(publisherID)) return;
    this._rejoining.set(publisherID, { checks: 0, waiting: waiting === true });
    if (this._resubscribing) return; // the loop below takes it
    this._resubscribing = true;
    var self = this;
    try {
      while (this._rejoining.size > 0 && this._state !== 'left') {
        while (this._viewerReconnectPromise) await this._viewerReconnectPromise.catch(ignore);
        var checked = Array.from(this._rejoining);
        var refreshed = await this._refreshSelectedTracks();
        // A recovery, a layer switch or the application's own subscribe is running.
        var busy = this._viewerReconnectPromise || (this.pc && !this._viewerActive);
        var ready = false;
        if (!busy) checked.forEach(function (item) {
          var id = item[0];
          var state = item[1];
          if (self._rejoining.get(id) !== state) return; // it left or joined again
          var found = refreshed.available.filter(isFrom(id)).length;
          var late = refreshed.missing.some(isFrom(id));
          if (state.waiting && found > (self._subscriptionTracks || []).filter(isFrom(id)).length) {
            state.waiting = false;
            state.checks = 0;
          }
          // Tracks register one by one. Give late ones two seconds, then
          // continue with what the publisher actually sends.
          if (refreshed.known && !state.waiting && found && (!late || state.checks >= 4)) {
            ready = true;
          } else if ((found || late) && state.checks++ < REJOIN_MAX_CHECKS) {
            return; // check again
          } else if (late && !found && self.onError) {
            self.onError(HamiError('TRACK_UNAVAILABLE', 'a selected publisher did not return'));
          }
          self._rejoining.delete(id);
        });
        if (ready) {
          if (this.pc) await this._startMediaRecovery('viewer', this.pc, true).catch(ignore); // reported by its owner
        } else if (!this._viewerReconnectPromise) {
          var delayMs = 4000;
          this._rejoining.forEach(function (state) {
            delayMs = Math.min(delayMs, 500 * Math.pow(2, Math.floor(state.checks / 4)));
          });
          if (this._rejoining.size > 0) await new Promise(function (r) { setTimeout(r, delayMs); });
        }
      }
    } finally {
      this._resubscribing = false;
    }
  };

  HamiClient.prototype.switchLayer = async function (layer) {
    if (LAYERS.indexOf(layer) === -1) throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    // One viewer operation runs at a time. Interrupting a recovery loses tracks.
    while (this._viewerReconnectPromise) {
      await withTimeout(this._viewerReconnectPromise.catch(ignore), this.requestTimeoutMs, 'the viewer is still reconnecting');
    }
    if (!this.pc || !this._viewerActive || !this._publisherID || !this._trackID) throw HamiError('NOT_JOINED', 'subscribe() first');
    if (this.layer === layer) return { layer: this.layer, switchMs: 0 };
    var self = this;
    var task = this._switchLayer(layer);
    function release() {
      if (self._viewerReconnectPromise !== task) return;
      self._viewerReconnectPromise = null;
      // The connection can fail while the switch holds back its recovery.
      var peer = self.pc;
      if (!peer) return;
      if (peer.iceConnectionState === 'failed' || peer.connectionState === 'failed') {
        self._beginMediaReconnect('viewer', peer);
        self._reportFailedPeer('viewer', peer);
      } else {
        self._syncMediaPeerDisconnectGrace('viewer', peer);
      }
    }
    this._viewerReconnectPromise = task;
    task.then(release, release);
    return task;
  };

  HamiClient.prototype._switchLayer = async function (layer) {
    var started = Date.now();
    var generation = this._viewerReconnectGeneration; // leave changes it
    var peer = this.pc;
    var refreshed = null;
    if (this._subscriptionTracks) {
      // Check first, so that a publisher that left cannot end this viewer.
      refreshed = await this._refreshSelectedTracks();
      if (this.pc !== peer || generation !== this._viewerReconnectGeneration) throw HamiError('NOT_JOINED', 'subscribe() first');
      if (refreshed.available.length === 0) throw HamiError('TRACK_UNAVAILABLE', 'no selected track is available');
    }
    this._viewerActive = false;
    if (this._viewerDisconnectTimer !== null) {
      this._clearTimer(this._viewerDisconnectTimer);
      this._viewerDisconnectTimer = null;
    }
    try {
      await this._post('/viewer/leave', {
        room_id: this.room,
        viewer_id: this.viewerID,
        subscriber_id: this.subscriberID,
        token: this.token
      });
    } catch (error) {
      // The old subscription is still live, so it must stay recoverable.
      if (this.pc && this._state !== 'left') this._viewerActive = true;
      throw error;
    }
    if (generation !== this._viewerReconnectGeneration) throw HamiError('CLIENT_LEFT', 'the layer switch was cancelled by leave');
    closePeer(peer);
    this.pc = null;
    this._state = 'idle';
    this._legacyViewerJoin = false;
    try {
      if (refreshed) {
        await this.subscribeTracks(refreshed.available, {
          layer: layer,
          switching: true,
          _legacyTransceivers: this._subscriptionUsesLegacyTransceivers === true,
          _missingTracks: refreshed.missing
        });
      } else {
        await this.subscribe(this._publisherID, this._trackID, { layer: layer, switching: true });
      }
    } catch (error) {
      // The old connection is gone, so a host that rejoined just now or a short
      // network problem must not end the viewer.
      if (!this.autoReconnect || !refreshed || generation !== this._viewerReconnectGeneration) throw error;
      this._subscriptionLayer = layer;
      await this._recoverMediaPeer('viewer', null, generation, false);
      if (!this.pc) throw error;
    }
    return { layer: this.layer, switchMs: Date.now() - started };
  };

  // S11: state accessor.
  HamiClient.prototype.getState = function () {
    return this._state;
  };

  // leave closes all connections and event streams.
  HamiClient.prototype.leave = async function () {
    this._state = 'left';
    this._publisherActive = false;
    this._viewerActive = false;
    this._publisherReconnectGeneration++;
    this._viewerReconnectGeneration++;
    this._cancelReconnectDelay('publisher');
    this._cancelReconnectDelay('viewer');
    if (this._publisherDisconnectTimer !== null) {
      this._clearTimer(this._publisherDisconnectTimer);
      this._publisherDisconnectTimer = null;
    }
    if (this._viewerDisconnectTimer !== null) {
      this._clearTimer(this._viewerDisconnectTimer);
      this._viewerDisconnectTimer = null;
    }
    // Stop media and events first. The server may never answer, and the camera
    // must not stay on air until it does.
    var publishing = this.publishPC;
    var viewing = this.pc;
    [publishing, viewing].forEach(function (peer) {
      if (peer) closePeer(peer);
    });
    this._sentVideos.clear();
    this._pauseLayers([], 0);
    if (this._eventSource) { this._eventSource.close(); this._eventSource = null; }
    this._stopScreenTracks();
    var requests = [];
    if (publishing) {
      requests.push(this._post('/publisher/leave', {
        room_id: this.room,
        publisher_id: this.publisherID,
        session_id: this._sessionID,
        token: this.token
      }).catch(function () { /* best effort */ }));
    }
    if (viewing && this.viewerLeavePath && this.viewerID && this.subscriberID) {
      requests.push(this._post(this.viewerLeavePath, {
        room_id: this.room,
        viewer_id: this.viewerID,
        subscriber_id: this.subscriberID,
        token: this.token
      }).catch(function (e) {
        console.warn('HamiSDK: viewer leave failed:', scrubDetail(e.message));
      }));
    }
    await Promise.all(requests);
    this.publishPC = null;
    this.pc = null;
    this._eventMembers.clear();
    this._rejoining.clear();
    this._eventsRoom = null;
    this._subscriptionTracks = null;
    this._missingTracks = [];
    this._subscriptionUsesLegacyTransceivers = false;
    this._localStream = null;
    this._cameraTrack = null;
  };

  function iceConfigFromToken(token) {
    var claims = decodeTokenClaims(token);
    if (!claims || !claims.turn_url || !claims.turn_username || !claims.turn_credential) {
      return { iceServers: [] };
    }
    return {
      iceTransportPolicy: 'all', // TURN is a fallback, never a trap: direct/srflx first
      iceServers: [{
        urls: claims.turn_url,
        username: claims.turn_username,
        credential: claims.turn_credential,
      }],
    };
  }

  function decodeTokenClaims(token) {
    if (typeof token !== 'string') return null;
    var parts = token.split('.');
    if (parts.length !== 2) return null;
    try {
      var payload = parts[0].replace(/-/g, '+').replace(/_/g, '/');
      while (payload.length % 4) payload += '=';
      return JSON.parse(global.atob(payload));
    } catch (_) {
      return null;
    }
  }

  HamiClient.VERSION = VERSION;
  HamiClient.LAYERS = LAYERS;
  HamiClient.scrubDetail = scrubDetail;
  HamiClient.HamiError = HamiError;
  HamiClient.setH264CodecPreference = setH264CodecPreference;
  // Low-end dignity formula (own derivation, launch-safe pure helper):
  // choose the richest rendition whose bitrate fits 70% of measured
  // downlink after reserving 32kbps audio + 8kbps chat/presence, so a
  // weak phone keeps sound, chat and a moving face instead of freezing
  // on a flagship picture. Deadline discard: a frame older than two
  // frame intervals plus 120ms is worth less than the next keyframe.
  function dignityTier(input) {
    input = input || {};
    var down = Math.max(0, Number(input.downlinkKbps) || 0);
    var budget = Math.max(0, down * 0.7 - 40);
    if (budget >= 1500) return { layer: 'top', fps: 30, audioKbps: 32, posterThumbs: false, budgetKbps: Math.round(budget) };
    if (budget >= 500) return { layer: 'middle', fps: 30, audioKbps: 24, posterThumbs: true, budgetKbps: Math.round(budget) };
    if (budget >= 180) return { layer: 'base', fps: 15, audioKbps: 16, posterThumbs: true, budgetKbps: Math.round(budget) };
    return { layer: 'audio-poster', fps: 0, audioKbps: 12, posterThumbs: true, budgetKbps: Math.round(budget) };
  }
  function shouldDiscardFrame(frameAgeMs, fps) {
    var interval = fps > 0 ? 1000 / fps : 1000 / 15;
    return Number(frameAgeMs) > interval * 2 + 120;
  }
  HamiClient.dignityTier = dignityTier;
  HamiClient.shouldDiscardFrame = shouldDiscardFrame;
  HamiClient.simulcastEncodingParameters = simulcastEncodingParameters;
  global.HamiClient = HamiClient;
  if (typeof module !== 'undefined' && module.exports) module.exports = HamiClient;
})(typeof window !== 'undefined' ? window : globalThis);
