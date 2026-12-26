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

  // Single-offer signaling does not trickle ICE candidates. Wait until the
  // candidate gathering phase completes and send localDescription.sdp.
  function waitForIceGatheringComplete(pc, timeoutMs) {
    if (!pc || pc.iceGatheringState === 'complete') return Promise.resolve();
    var timeout = Number.isFinite(timeoutMs) && timeoutMs > 0 ? timeoutMs : 8000;
    return new Promise(function (resolve, reject) {
      var previousHandler = pc.onicegatheringstatechange;
      var timer = global.setTimeout(function () {
        cleanup();
        reject(HamiError('ICE_GATHERING_TIMEOUT', 'ICE candidate gathering did not complete before timeout'));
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
    this._sessionID = 'sess-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 10);
    this.pc = null;
    this.publishPC = null; // separate PC for publishing
    this._subscriptionTracks = null;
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
    this._publisherReconnectPromise = null;
    this._viewerReconnectPromise = null;
    this._publisherDisconnectTimer = null;
    this._viewerDisconnectTimer = null;
    this._publisherRetryCancel = null;
    this._viewerRetryCancel = null;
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
      self._handleMediaPeerState(kind, peer, peer.iceConnectionState);
    };
    peer.onconnectionstatechange = function () {
      var connState = peer.connectionState;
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
    }

    if (this.onConnectionState) this.onConnectionState(state);
  };

  HamiClient.prototype._beginMediaReconnect = function (kind, peer) {
    var isPublisher = kind === 'publisher';
    var peerField = isPublisher ? 'publishPC' : 'pc';
    var activeField = isPublisher ? '_publisherActive' : '_viewerActive';
    var promiseField = isPublisher ? '_publisherReconnectPromise' : '_viewerReconnectPromise';
    var generationField = isPublisher ? '_publisherReconnectGeneration' : '_viewerReconnectGeneration';
    if (!this.autoReconnect || this._state === 'left' || !this[activeField] ||
        this[peerField] !== peer || this[promiseField]) return;

    var self = this;
    var generation = this[generationField];
    var task = Promise.resolve().then(function () {
      return self._recoverMediaPeer(kind, peer, generation);
    });
    this[promiseField] = task;
    task.then(function () {
      if (self[promiseField] === task) self[promiseField] = null;
    }, function (error) {
      if (self[promiseField] === task) self[promiseField] = null;
      self._reportReconnectFailure(error);
    });
  };

  HamiClient.prototype._recoverMediaPeer = async function (kind, peer, generation) {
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
    try { peer.close(); } catch (_) { /* already closed */ }
    this._state = isPublisher
      ? (this.pc ? 'watching' : 'idle')
      : (this.publishPC ? 'live' : 'idle');

    var lastError = null;
    for (var attempt = 0; attempt < RECONNECT_MAX_ATTEMPTS; attempt++) {
      if (this[generationField] !== generation || this._state === 'left' || !this[activeField]) return;
      if (attempt > 0) await this._reconnectDelay(kind, attempt);
      if (this[generationField] !== generation || this._state === 'left' || !this[activeField]) return;
      try {
        if (isPublisher) {
          await this.publish(this._localStream);
        } else if (this._legacyViewerJoin) {
          await this.join();
        } else {
          await this.subscribeTracks(this._subscriptionTracks, {
            layer: this._subscriptionLayer,
            _legacyTransceivers: this._subscriptionUsesLegacyTransceivers === true
          });
        }
        return;
      } catch (error) {
        lastError = error;
        if (error && (error.code === 'AUTH_ERROR' || error.code === 'INVALID_CONFIG' ||
            error.code === 'UNSUPPORTED_PLATFORM' || error.code === 'CLIENT_LEFT')) break;
      }
    }

    if (this[generationField] === generation && this._state !== 'left') {
      this[activeField] = false;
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

  HamiClient.prototype._reportReconnectFailure = function (error) {
    if (this.onError) {
      this.onError(error);
    } else if (global.console && typeof global.console.error === 'function') {
      global.console.error('HamiSDK: automatic media reconnect failed:', scrubDetail(error && error.message));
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
    if (this._tokenRefreshPromise) {
      var sharedToken = await this._tokenRefreshPromise;
      if (this._tokenIsValid(sharedToken, roles, subject, room)) return sharedToken;
      throw HamiError('AUTH_ERROR', 'refreshed token does not match the required room, subject, and role');
    }

    var self = this;
    var refresh = Promise.resolve().then(async function () {
      var token;
      try {
        token = await self.tokenProvider({
          room: room,
          subject: subject,
          role: roles.length === 1 ? roles[0] : roles.join('|'),
          reason: reason
        });
      } catch (error) {
        throw HamiError('AUTH_ERROR', 'token refresh failed: ' + scrubDetail(error && error.message));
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

    try {
      tracks.forEach(function (track) {
        if (track.kind === 'audio') track.enabled = !self._audioMuted;
        if (track.kind === 'video') track.enabled = !self._videoMuted;
        var init = { direction: 'sendonly' };
        if (track.kind === 'video' && self.simulcast) init.sendEncodings = simulcastEncodingParameters();
        var transceiver = publishPC.addTransceiver(track, init);
        if (track.kind === 'video') {
          setH264CodecPreference(transceiver);
          self._cameraTrack = track;
        }
      });

      var offer = await publishPC.createOffer();
      await publishPC.setLocalDescription(offer);
      await waitForIceGatheringComplete(publishPC, this.iceGatheringTimeoutMs);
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
      await publishPC.setRemoteDescription({ type: 'answer', sdp: ans.answer });
      if (reconnectGeneration !== this._publisherReconnectGeneration || this._state === 'left') {
        throw HamiError('CLIENT_LEFT', 'publishing was cancelled by leave');
      }
      this._state = 'live';
      this._publisherActive = true;
      return { published: tracks.length, simulcast: this.simulcast, renditions: this.simulcast ? LAYERS.slice() : [] };
    } catch (error) {
      if (registered) {
        try { await this._post('/publisher/leave', { room_id: this.room, publisher_id: this.publisherID, session_id: this._sessionID, token: this.token }); }
        catch (_) { /* best-effort server cleanup */ }
      }
      try { publishPC.close(); } catch (_) { /* already closed */ }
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
    var requestedLayer = options.layer || this.layer;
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
      var offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      await waitForIceGatheringComplete(pc, this.iceGatheringTimeoutMs);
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
      await pc.setRemoteDescription({ type: 'answer', sdp: ans.answer });
      if (reconnectGeneration !== this._viewerReconnectGeneration || this._state === 'left') {
        throw HamiError('CLIENT_LEFT', 'subscription was cancelled by leave');
      }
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
      this._subscriptionUsesLegacyTransceivers = options._legacyTransceivers === true;
      this._legacyViewerJoin = false;
      return { room: this.room, layer: this.layer, renditionDecision: this.renditionDecision };
    } catch (error) {
      if (registered) {
        try { await this._post('/viewer/leave', { room_id: this.room, viewer_id: this.viewerID, subscriber_id: this.subscriberID, token: this.token }); }
        catch (_) { /* best-effort server cleanup */ }
      }
      try { pc.close(); } catch (_) { /* already closed */ }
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
      if (self.onTrack) {
        self.onTrack(ev.track, ev.streams, ev.transceiver ? ev.transceiver.mid : null);
      }
    };
    this._attachMediaPeerListeners('viewer', pc);
    var reconnectGeneration = this._viewerReconnectGeneration;
    this._legacyViewerJoin = true;
    try {
      pc.addTransceiver('video', { direction: 'recvonly' });
      pc.addTransceiver('audio', { direction: 'recvonly' });
      var offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      await waitForIceGatheringComplete(pc, this.iceGatheringTimeoutMs);
      var localSDP = pc.localDescription && pc.localDescription.sdp;
      if (!localSDP) throw HamiError('SDP_ERROR', 'local SDP offer is missing after ICE gathering');
      var ans = await this._post('/viewer', {
        room_id: this.room, viewer_id: this.viewerID, subscriber_id: this.subscriberID,
        key: { publisher_id: 'default', track_id: 'video-0' }, offer: localSDP, token: this.token
      });
      if (!ans.answer) throw HamiError('SERVER_ERROR', 'subscribe answer missing');
      await pc.setRemoteDescription({ type: 'answer', sdp: ans.answer });
      if (reconnectGeneration !== this._viewerReconnectGeneration || this._state === 'left') {
        throw HamiError('CLIENT_LEFT', 'subscription was cancelled by leave');
      }
      this._state = 'watching';
      this._viewerActive = true;
      return { room: this.room, layer: this.layer };
    } catch (error) {
      try { await this._post('/viewer/leave', { room_id: this.room, viewer_id: this.viewerID, subscriber_id: this.subscriberID, token: this.token }); } catch (_) {}
      try { pc.close(); } catch (_) {}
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
    var screenStream = await navigator.mediaDevices.getDisplayMedia({ video: true });
    var screenTrack = screenStream.getVideoTracks()[0];
    if (!screenTrack) {
      if (typeof screenStream.getTracks === 'function') {
        screenStream.getTracks().forEach(function (t) { try { t.stop(); } catch (_) {} });
      }
      throw HamiError('NO_VIDEO_TRACK', 'display media returned no video track');
    }
    screenTrack.enabled = !this._videoMuted;
    var sender = this.publishPC.getSenders().find(function (s) {
      return s.track && s.track.kind === 'video';
    });
    if (!sender) {
      if (typeof screenStream.getTracks === 'function') {
        screenStream.getTracks().forEach(function (t) { try { t.stop(); } catch (_) {} });
      }
      throw HamiError('NO_VIDEO_SENDER', 'no video sender found');
    }
    try {
      await sender.replaceTrack(screenTrack);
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
    this._publisherReconnectGeneration++;
    this._cancelReconnectDelay('publisher');
    if (this._publisherDisconnectTimer !== null) {
      this._clearTimer(this._publisherDisconnectTimer);
      this._publisherDisconnectTimer = null;
    }
    this._stopScreenTracks();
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
    if (this.publishPC) {
      var peer = this.publishPC;
      try { peer.close(); } catch (e) { /* already closed */ }
      if (this.publishPC === peer) this.publishPC = null;
    }
    this._state = this.pc ? 'watching' : 'idle';
    if (leaveError) throw leaveError;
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
    this._eventsRoom = eventsRoom;
    this._eventsReconnectAttempt = 0;
    this._openEventSource(eventsRoom, this._eventsReconnectGeneration, 0);
  };

  HamiClient.prototype._openEventSource = async function (room, generation, attempt) {
    if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
    var self = this;
    try {
      await this._ensureToken(['subscribe'], this.viewerID || this.publisherID, 'expired', null, room);
      if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
      var url = this.serverUrl + '/rooms/' + encodeURIComponent(room) +
                '/events?token=' + encodeURIComponent(this.token);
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
      source.onopen = function () {
        if (self._eventSource !== source || generation !== self._eventsReconnectGeneration) return;
        self._eventsReconnectAttempt = 0;
        self._rehydrateEventMembers(room, generation);
      };
      source.addEventListener('publisher-joined', function (ev) {
        var data = JSON.parse(ev.data);
        if (self.onMemberJoined) self.onMemberJoined(data);
        // Human continuity: if a publisher we watch rejoins/replaces its
        // session (second device, reconnect), our subscription still points
        // at the dead track. Refresh track IDs and resubscribe same layer.
        var joinedID = data && (data.id || data.publisher_id || data.publisherID);
        if (joinedID && self.pc && self._subscriptionTracks &&
            self._subscriptionTracks.some(function (t) { return t.publisherID === joinedID; })) {
          self._resubscribeAfterRejoin(joinedID);
        }
      });
      source.addEventListener('publisher-left', function (ev) {
        var data = JSON.parse(ev.data);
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
      source.onerror = function () {
        if (self._eventSource !== source || generation !== self._eventsReconnectGeneration) return;
        self._handleEventStreamFailure(room, generation, attempt);
      };
    } catch (error) {
      if (generation === this._eventsReconnectGeneration && this._state !== 'left') {
        this._handleEventStreamFailure(room, generation, attempt, error);
      }
    }
  };

  HamiClient.prototype._rehydrateEventMembers = async function (room, generation) {
    if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
    try {
      var result = await this.getMembers(room);
      if (generation !== this._eventsReconnectGeneration || this._state === 'left') return;
      (result.members || []).forEach(function (member) {
        if (this.onMemberJoined) this.onMemberJoined(member);
      }, this);
    } catch (error) {
      if (generation === this._eventsReconnectGeneration && this._state !== 'left') {
        this._handleEventStreamFailure(room, generation, this._eventsReconnectAttempt, error);
      }
    }
  };

  HamiClient.prototype._handleEventStreamFailure = function (room, generation, attempt, error) {
    if (!this.autoReconnect || generation !== this._eventsReconnectGeneration ||
        this._state === 'left' || this._eventsReconnectTimer !== null) return;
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

  HamiClient.prototype._resubscribeAfterRejoin = async function (publisherID) {
    if (this._resubscribing) return;
    this._resubscribing = true;
    try {
      var layer = this._subscriptionLayer || this.layer || 'top';
      var oldTracks = (this._subscriptionTracks || []).slice();
      var members = [];
      for (var i = 0; i < 20; i++) {
        var result = await this.getMembers();
        members = result.members || [];
        var member = members.find(function (m) { return m.id === publisherID; });
        if (member && (member.tracks || []).some(function (t) { return t.kind === 'video'; })) break;
        await new Promise(function (r) { setTimeout(r, 500); });
      }
      var fresh = [];
      oldTracks.forEach(function (t) {
        if (t.publisherID !== publisherID) { fresh.push(t); return; }
        var m = members.find(function (x) { return x.id === publisherID; });
        var track = m && (m.tracks || []).find(function (x) { return x.kind === t.kind; });
        if (track) fresh.push({ publisherID: publisherID, trackID: track.id, kind: t.kind });
      });
      if (!fresh.length || !this.pc) return;
      try {
        await this._post('/viewer/leave', {
          room_id: this.room, viewer_id: this.viewerID,
          subscriber_id: this.subscriberID, token: this.token
        });
      } catch (_) { /* replacement may already have evicted us */ }
      try { this.pc.close(); } catch (_) {}
      this.pc = null;
      this._subscriptionTracks = null;
      await this.subscribeTracks(fresh, { layer: layer, switching: true });
    } catch (error) {
      if (this.onError) this.onError(error);
    } finally {
      this._resubscribing = false;
    }
  };

  HamiClient.prototype.switchLayer = async function (layer) {
    if (LAYERS.indexOf(layer) === -1) throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    if (!this.pc || !this._publisherID || !this._trackID) throw HamiError('NOT_JOINED', 'subscribe() first');
    if (this.layer === layer) return { layer: this.layer, switchMs: 0 };
    var started = Date.now();
    var tracks = this._subscriptionTracks && this._subscriptionTracks.slice();
    var usesLegacyTransceivers = this._subscriptionUsesLegacyTransceivers === true;
    this._viewerActive = false;
    this._viewerReconnectGeneration++;
    this._cancelReconnectDelay('viewer');
    if (this._viewerDisconnectTimer !== null) {
      this._clearTimer(this._viewerDisconnectTimer);
      this._viewerDisconnectTimer = null;
    }
    await this._post('/viewer/leave', {
      room_id: this.room,
      viewer_id: this.viewerID,
      subscriber_id: this.subscriberID,
      token: this.token
    });
    this.pc.close();
    this.pc = null;
    this._state = 'idle';
    this._subscriptionTracks = null;
    this._subscriptionUsesLegacyTransceivers = false;
    this._legacyViewerJoin = false;
    if (tracks && tracks.length > 0) {
      await this.subscribeTracks(tracks, {
        layer: layer,
        switching: true,
        _legacyTransceivers: usesLegacyTransceivers
      });
    } else {
      await this.subscribe(this._publisherID, this._trackID, { layer: layer, switching: true });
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
    if (this.publishPC) {
      try {
        await this._post('/publisher/leave', {
          room_id: this.room,
          publisher_id: this.publisherID,
          session_id: this._sessionID,
          token: this.token
        });
      } catch (e) { /* best effort */ }
      try { this.publishPC.close(); } catch (e) { /* already closed */ }
      this.publishPC = null;
    }
    if (this.pc) {
      if (this.viewerLeavePath && this.viewerID && this.subscriberID) {
        try {
          await this._post(this.viewerLeavePath, {
            room_id: this.room,
            viewer_id: this.viewerID,
            subscriber_id: this.subscriberID,
            token: this.token
          });
        } catch (e) {
          console.warn('HamiSDK: viewer leave failed:', scrubDetail(e.message));
        }
      }
      try { this.pc.close(); } catch (e) { /* already closed */ }
      this.pc = null;
    }
    if (this._eventSource) { this._eventSource.close(); this._eventSource = null; }
    this._eventsRoom = null;
    this._subscriptionTracks = null;
    this._subscriptionUsesLegacyTransceivers = false;
    this._stopScreenTracks();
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
