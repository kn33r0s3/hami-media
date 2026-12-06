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

  var VERSION = '0.3.1';
  var LAYERS = ['base', 'middle', 'top']; // 180p15, 360p30, 720p30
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

  // setH264CodecPreference sets codec preferences to H.264 profile 42001f
  // on the video transceiver before createOffer (S2, D13).
  function setH264CodecPreference(transceiver) {
    if (!transceiver || !transceiver.setCodecPreferences) return;
    if (!RTCRtpSender || !RTCRtpSender.getCapabilities) return;
    var caps = RTCRtpSender.getCapabilities('video');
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
    if (!opts.token) throw HamiError('INVALID_CONFIG', 'token is required');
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
    this.room = opts.room;
    this.publisherID = opts.publisherID || '';
    this.viewerID = opts.viewerID || '';
    this.subscriberID = opts.subscriberID || this.viewerID;
    this.viewerLeavePath = opts.viewerLeavePath || '';
    this.displayName = opts.displayName || '';
    this.simulcast = opts.simulcast === true;
    this.pc = null;
    this.publishPC = null; // separate PC for publishing
    this.layer = 'top';
    this.renditionDecision = null;
    this.onTrack = opts.onTrack || null;
    this.onConnectionState = opts.onConnectionState || null;
    this.onError = opts.onError || null;
    this.onMemberJoined = opts.onMemberJoined || null;
    this.onMemberLeft = opts.onMemberLeft || null;
    this.onChat = opts.onChat || null;
    this.onPeerSignal = opts.onPeerSignal || null;
    this._pcFactory = opts.pcFactory || function (config) { return new RTCPeerConnection(config); };
    this._fetch = opts.fetchImpl || fetch.bind(global);
    this._getUserMedia = opts.getUserMedia || (navigator.mediaDevices && navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices));
    this._eventSource = null;
    this._localStream = null;
    this._cameraTrack = null;
    this._audioMuted = false;
    this._videoMuted = false;
    this._state = 'idle'; // idle, watching, live, left
  }

  HamiClient.prototype._post = async function (path, body) {
    var res;
    try {
      res = await this._fetch(this.serverUrl + path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
    } catch (e) {
      throw HamiError('NETWORK_ERROR', scrubDetail(e.message));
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

  // publish() creates a PeerConnection and negotiates a publish
  // offer (sendonly). The token must grant "publish" role.
  HamiClient.prototype.publish = async function (stream) {
    if (!stream) throw HamiError('INVALID_CONFIG', 'a MediaStream is required');
    this.publishPC = this._pcFactory(iceConfigFromToken(this.token));
    var self = this;
    var publishPC = this.publishPC;
    publishPC.oniceconnectionstatechange = function () {
      if (self.publishPC === publishPC && self.onConnectionState) {
        self.onConnectionState(publishPC.iceConnectionState);
      }
    };
    this._localStream = stream;

    stream.getTracks().forEach(function (track) {
      if (track.kind === 'audio') track.enabled = !self._audioMuted;
      if (track.kind === 'video') track.enabled = !self._videoMuted;
      var init = { direction: 'sendonly' };
      if (track.kind === 'video' && self.simulcast) {
        init.sendEncodings = simulcastEncodingParameters();
      }
      var transceiver = self.publishPC.addTransceiver(track, init);
      // S2: set H.264 42001f preference on video transceivers
      if (track.kind === 'video') {
        setH264CodecPreference(transceiver);
        self._cameraTrack = track;
      }
    });

    var offer = await this.publishPC.createOffer();
    await this.publishPC.setLocalDescription(offer);
    var ans = await this._post('/publisher', {
      room_id: this.room,
      publisher_id: this.publisherID,
      offer: offer.sdp,
      renditions: this.simulcast ? LAYERS.slice() : [],
      token: this.token,
      display_name: this.displayName
    });
    if (!ans.answer) throw HamiError('SERVER_ERROR', 'publish answer missing');
    await this.publishPC.setRemoteDescription({ type: 'answer', sdp: ans.answer });
    this._state = 'live';
    return {
      published: stream.getTracks().length,
      simulcast: this.simulcast,
      renditions: this.simulcast ? LAYERS.slice() : []
    };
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

  // subscribe() creates a PeerConnection and negotiates a subscribe
  // offer (recvonly). The token must grant "subscribe" role.
  HamiClient.prototype.subscribe = async function (publisherID, trackID, options) {
    options = options || {};
    var requestedLayer = options.layer || this.layer;
    if (LAYERS.indexOf(requestedLayer) === -1) {
      throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    }
    this._publisherID = publisherID;
    this._trackID = trackID;
    this.pc = this._pcFactory(iceConfigFromToken(this.token));
    var self = this;
    var pc = this.pc;
    this.pc.ontrack = function (ev) { if (self.onTrack) self.onTrack(ev.track, ev.streams); };
    this.pc.oniceconnectionstatechange = function () {
      if (self.pc === pc && self.onConnectionState) self.onConnectionState(pc.iceConnectionState);
    };
    this.pc.addTransceiver('video', { direction: 'recvonly' });
    this.pc.addTransceiver('audio', { direction: 'recvonly' });
    var offer = await this.pc.createOffer();
    await this.pc.setLocalDescription(offer);
    var key = { publisher_id: publisherID, track_id: trackID };
    key.layer = requestedLayer;
    var ans = await this._post('/viewer', {
      room_id: this.room,
      viewer_id: this.viewerID,
      subscriber_id: this.subscriberID,
      key: key,
      offer: offer.sdp,
      token: this.token,
      switching: options.switching === true
    });
    if (!ans.answer) throw HamiError('SERVER_ERROR', 'subscribe answer missing');
    await this.pc.setRemoteDescription({ type: 'answer', sdp: ans.answer });
    this._state = 'watching';
    this.layer = ans.layer || 'single';
    this.renditionDecision = ans.rendition_decision || null;
    return { room: this.room, layer: this.layer, renditionDecision: this.renditionDecision };
  };

  // For backward compatibility: join() now calls subscribe() on a default track.
  HamiClient.prototype.join = async function () {
    // Legacy path — not used by the new streamer/viewer pages.
    if (this.pc) throw HamiError('ALREADY_JOINED', 'already joined room ' + this.room);
    this.pc = this._pcFactory(iceConfigFromToken(this.token));
    var self = this;
    this.pc.ontrack = function (ev) { if (self.onTrack) self.onTrack(ev.track, ev.streams); };
    this.pc.addTransceiver('video', { direction: 'recvonly' });
    this.pc.addTransceiver('audio', { direction: 'recvonly' });
    var offer = await this.pc.createOffer();
    await this.pc.setLocalDescription(offer);
    var ans = await this._post('/viewer', {
      room_id: this.room,
      viewer_id: this.viewerID || 'viewer-' + Date.now(),
      key: { publisher_id: 'default', track_id: 'video-0' },
      offer: offer.sdp,
      token: this.token
    });
    if (!ans.answer) throw HamiError('SERVER_ERROR', 'subscribe answer missing');
    await this.pc.setRemoteDescription({ type: 'answer', sdp: ans.answer });
    this._state = 'watching';
    return { room: this.room, layer: this.layer };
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

  // S6: screen share with replaceTrack.
  HamiClient.prototype.shareScreen = async function () {
    if (!this.publishPC) throw HamiError('NOT_PUBLISHING', 'publish first');
    var screenStream = await navigator.mediaDevices.getDisplayMedia({ video: true });
    var screenTrack = screenStream.getVideoTracks()[0];
    screenTrack.enabled = !this._videoMuted;
    var sender = this.publishPC.getSenders().find(function (s) {
      return s.track && s.track.kind === 'video';
    });
    if (!sender) throw HamiError('NO_VIDEO_SENDER', 'no video sender found');
    await sender.replaceTrack(screenTrack);
    var self = this;
    screenTrack.onended = function () {
      // Return to camera when screen share stops
      if (self._cameraTrack) {
        sender.replaceTrack(self._cameraTrack);
      }
    };
    return { sharing: true };
  };

  HamiClient.prototype.stopScreenShare = async function () {
    if (!this.publishPC || !this._cameraTrack) return;
    var sender = this.publishPC.getSenders().find(function (s) {
      return s.track && s.track.kind === 'video';
    });
    if (sender) {
      this._cameraTrack.enabled = !this._videoMuted;
      await sender.replaceTrack(this._cameraTrack);
    }
  };

  // S7: stop going live without leaving the room.
  HamiClient.prototype.stopPublishing = async function () {
    if (!this.publishPC) return;
    await this._post('/publisher/leave', {
      room_id: this.room,
      publisher_id: this.publisherID,
      token: this.token
    });
    try { this.publishPC.close(); } catch (e) { /* already closed */ }
    this.publishPC = null;
    this._state = this.pc ? 'watching' : 'idle';
  };

  // S8: connect to the SSE event stream for presence and chat.
  HamiClient.prototype.connectEvents = function (room) {
    var self = this;
    var url = this.serverUrl + '/rooms/' + encodeURIComponent(room || this.room) +
              '/events?token=' + encodeURIComponent(this.token);
    this._eventSource = new EventSource(url);

    this._eventSource.addEventListener('publisher-joined', function (ev) {
      var data = JSON.parse(ev.data);
      if (self.onMemberJoined) self.onMemberJoined(data);
    });
    this._eventSource.addEventListener('publisher-left', function (ev) {
      var data = JSON.parse(ev.data);
      if (self.onMemberLeft) self.onMemberLeft(data);
    });
    this._eventSource.addEventListener('chat', function (ev) {
      var data = JSON.parse(ev.data);
      if (self.onChat) self.onChat(data);
    });
    this._eventSource.addEventListener('peer-signal', function (ev) {
      var data;
      try { data = JSON.parse(ev.data); }
      catch (_) {
        if (self.onError) self.onError(HamiError('SIGNAL_ERROR', 'invalid peer signal event'));
        return;
      }
      if (self.onPeerSignal) self.onPeerSignal(data);
    });
    this._eventSource.onerror = function () {
      if (self.onError) self.onError(HamiError('SSE_ERROR', 'event stream disconnected'));
    };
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
    return iceConfigFromToken(this.token);
  };

  // S10: send a chat message.
  HamiClient.prototype.sendChat = async function (text) {
    return this._post('/rooms/' + encodeURIComponent(this.room) + '/chat', {
      token: this.token,
      text: text,
      from: this.displayName || this.publisherID || this.viewerID || 'anonymous'
    });
  };

  // S8: get the member list.
  HamiClient.prototype.getMembers = async function (room) {
    var url = this.serverUrl + '/rooms/' + encodeURIComponent(room || this.room) +
              '/members?token=' + encodeURIComponent(this.token);
    var res;
    try {
      res = await this._fetch(url);
    } catch (e) {
      throw HamiError('NETWORK_ERROR', scrubDetail(e.message));
    }
    if (res.status === 401) {
      throw HamiError('AUTH_ERROR', 'subscribe token rejected; it may be expired, for another room, or missing subscribe permission');
    }
    if (!res.ok) throw HamiError('SERVER_ERROR', 'GET members failed: ' + res.status);
    return res.json();
  };

  // switchLayer() replaces this subscriber with one bound to the requested RID.

  // getPeers returns the authenticated live peer roster and explicit relay capability.
  HamiClient.prototype.getPeers = async function (room) {
    var url = this.serverUrl + '/rooms/' + encodeURIComponent(room || this.room) +
              '/peers?token=' + encodeURIComponent(this.token);
    var res;
    try { res = await this._fetch(url); }
    catch (e) { throw HamiError('NETWORK_ERROR', scrubDetail(e.message)); }
    if (res.status === 401) throw HamiError('AUTH_ERROR', 'peer roster requires a valid subscribe token');
    if (!res.ok) throw HamiError('SERVER_ERROR', 'GET peers failed: ' + res.status);
    return res.json();
  };

  HamiClient.prototype.switchLayer = async function (layer) {
    if (LAYERS.indexOf(layer) === -1) throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    if (!this.pc || !this._publisherID || !this._trackID) throw HamiError('NOT_JOINED', 'subscribe() first');
    if (this.layer === layer) return { layer: this.layer, switchMs: 0 };
    var started = Date.now();
    await this._post('/viewer/leave', {
      room_id: this.room,
      viewer_id: this.viewerID,
      subscriber_id: this.subscriberID,
      token: this.token
    });
    this.pc.close();
    this.pc = null;
    this._state = 'idle';
    await this.subscribe(this._publisherID, this._trackID, { layer: layer, switching: true });
    return { layer: layer, switchMs: Date.now() - started };
  };

  // S11: state accessor.
  HamiClient.prototype.getState = function () {
    return this._state;
  };

  // leave closes all connections and event streams.
  HamiClient.prototype.leave = async function () {
    if (this.publishPC) {
      try {
        await this._post('/publisher/leave', {
          room_id: this.room,
          publisher_id: this.publisherID,
          token: this.token
        });
      } catch (e) { /* best effort */ }
      try { this.publishPC.close(); } catch (e) { /* already closed */ }
      this.publishPC = null;
    }
    if (this.pc) {
      if (this.viewerLeavePath && this.subscriberID) {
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
    this._state = 'left';
  };

  function iceConfigFromToken(token) {
    var claims = decodeTokenClaims(token);
    if (!claims || !claims.turn_url || !claims.turn_username || !claims.turn_credential) {
      return { iceServers: [] };
    }
    return {
      iceTransportPolicy: 'relay',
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
  HamiClient.simulcastEncodingParameters = simulcastEncodingParameters;
  global.HamiClient = HamiClient;
  if (typeof module !== 'undefined' && module.exports) module.exports = HamiClient;
})(typeof window !== 'undefined' ? window : globalThis);
