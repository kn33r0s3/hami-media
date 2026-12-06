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

  var VERSION = '0.4.0';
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
    this._baseSubscriberID = this.subscriberID;
    this.viewerLeavePath = opts.viewerLeavePath || '';
    this.displayName = opts.displayName || '';
    this.simulcast = opts.simulcast === true;
    this.pc = null;
    this._subscriptions = new Map();
    this._subscriptionSequence = 0;
    this.publishPC = null; // separate PC for publishing
    this.layer = 'top';
    this.renditionDecision = null;
    this.onTrack = opts.onTrack || null;
    this.onConnectionState = opts.onConnectionState || null;
    this.onError = opts.onError || null;
    this.onMemberJoined = opts.onMemberJoined || null;
    this.onMemberLeft = opts.onMemberLeft || null;
    this.onChat = opts.onChat || null;
    this._pcFactory = opts.pcFactory || function (config) { return new RTCPeerConnection(config); };
    this._fetch = opts.fetchImpl || fetch.bind(global);
    this._getUserMedia = opts.getUserMedia || (navigator.mediaDevices && navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices));
    this._eventSource = null;
    this._localStream = null;
    this._cameraTrack = null;
    this._screenTrack = null;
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

  HamiClient.prototype._stopLocalMediaTracks = function () {
    var tracks = new Set();
    if (this._localStream && this._localStream.getTracks) {
      this._localStream.getTracks().forEach(function (track) { tracks.add(track); });
    }
    if (this._cameraTrack) tracks.add(this._cameraTrack);
    if (this._screenTrack) {
      this._screenTrack.onended = null;
      tracks.add(this._screenTrack);
    }
    tracks.forEach(function (track) {
      if (track && typeof track.stop === 'function') track.stop();
    });
    this._localStream = null;
    this._cameraTrack = null;
    this._screenTrack = null;
  };

  // publish() creates a PeerConnection and negotiates a publish
  // offer (sendonly). The token must grant "publish" role.
  HamiClient.prototype.publish = async function (stream) {
    if (!stream) throw HamiError('INVALID_CONFIG', 'a MediaStream is required');
    if (this.publishPC) throw HamiError('ALREADY_PUBLISHING', 'already publishing');
    this._localStream = stream;
    var publishPC = null;
    var self = this;
    var signalingAttempted = false;
    try {
      publishPC = this._pcFactory(iceConfigFromToken(this.token));
      this.publishPC = publishPC;
      publishPC.oniceconnectionstatechange = function () {
        if (self.publishPC === publishPC && self.onConnectionState) {
          self.onConnectionState(publishPC.iceConnectionState);
        }
      };
      stream.getTracks().forEach(function (track) {
        if (track.kind === 'audio') track.enabled = !self._audioMuted;
        if (track.kind === 'video') track.enabled = !self._videoMuted;
        var init = { direction: 'sendonly' };
        if (track.kind === 'video' && self.simulcast) {
          init.sendEncodings = simulcastEncodingParameters();
        }
        var transceiver = self.publishPC.addTransceiver(track, init);
        if (track.kind === 'video') {
          setH264CodecPreference(transceiver);
          self._cameraTrack = track;
        }
      });

      var offer = await this.publishPC.createOffer();
      await this.publishPC.setLocalDescription(offer);
      signalingAttempted = true;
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
    } catch (error) {
      if (signalingAttempted) {
        try {
          await this._post('/publisher/leave', {
            room_id: this.room,
            publisher_id: this.publisherID,
            token: this.token
          });
        } catch (cleanupError) {
          console.warn('HamiSDK: failed to clean up rejected publication:', scrubDetail(cleanupError.message));
        }
      }
      if (publishPC) {
        try { publishPC.close(); } catch (closeError) { /* already closed */ }
      }
      if (this.publishPC === publishPC) this.publishPC = null;
      this._stopLocalMediaTracks();
      this._state = this._subscriptions.size > 0 ? 'watching' : 'idle';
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

  HamiClient.prototype._syncSubscriptionAliases = function () {
    var latest = null;
    this._subscriptions.forEach(function (subscription) {
      latest = subscription;
    });
    this.pc = latest ? latest.pc : null;
    this.subscriberID = latest ? latest.subscriberID : this._baseSubscriberID;
    this._publisherID = latest ? latest.publisherID : '';
    this._trackID = latest ? latest.trackID : '';
    if (!this.publishPC) this._state = latest ? 'watching' : 'idle';
  };

  // subscribe() creates an independent PeerConnection for this publisher track.
  HamiClient.prototype.subscribe = async function (publisherID, trackID, options) {
    options = options || {};
    var requestedLayer = options.layer || '';
    if (requestedLayer && LAYERS.indexOf(requestedLayer) === -1) {
      throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    }
    var subscriberID = options.subscriptionID || options.subscriberID;
    if (!subscriberID && this._subscriptions.size === 0 && this._baseSubscriberID) {
      subscriberID = this._baseSubscriberID;
    }
    if (!subscriberID) {
      this._subscriptionSequence += 1;
      subscriberID = [
        this.viewerID || 'viewer',
        publisherID,
        trackID,
        this._subscriptionSequence
      ].join(':');
    }
    if (this._subscriptions.has(subscriberID)) {
      throw HamiError('ALREADY_SUBSCRIBED', 'subscription already exists: ' + subscriberID);
    }

    var subscription = {
      subscriberID: subscriberID,
      publisherID: publisherID,
      trackID: trackID,
      pc: this._pcFactory(iceConfigFromToken(this.token)),
      layer: requestedLayer,
      renditionDecision: null
    };
    var pc = subscription.pc;
    this._subscriptions.set(subscriberID, subscription);
    this._syncSubscriptionAliases();
    var self = this;
    var serverRegistered = false;
    var key = { publisher_id: publisherID, track_id: trackID };
    if (requestedLayer) key.layer = requestedLayer;
    var request = {
      room_id: this.room,
      viewer_id: this.viewerID,
      subscriber_id: subscriberID,
      key: key,
      offer: '',
      token: this.token,
      switching: options.switching === true
    };

    try {
      pc.ontrack = function (ev) {
        if (self.onTrack) {
          self.onTrack(ev.track, ev.streams, {
            subscriptionID: subscriberID,
            publisherID: publisherID,
            trackID: trackID
          });
        }
      };
      pc.oniceconnectionstatechange = function () {
        var details = {
          subscriptionID: subscriberID,
          publisherID: publisherID,
          trackID: trackID
        };
        if (self.onConnectionState) self.onConnectionState(pc.iceConnectionState, details);
        if (pc.iceConnectionState === 'failed' && self.onError) {
          self.onError(HamiError('CONNECTION_FAILED', 'subscription connection failed: ' + subscriberID));
        }
      };
      pc.addTransceiver('video', { direction: 'recvonly' });
      pc.addTransceiver('audio', { direction: 'recvonly' });
      var offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      request.offer = offer.sdp;
      var ans = await this._post('/viewer', request);
      serverRegistered = true;
      if (!ans.answer) throw HamiError('SERVER_ERROR', 'subscribe answer missing');
      await pc.setRemoteDescription({ type: 'answer', sdp: ans.answer });
      subscription.layer = ans.layer || 'single';
      subscription.renditionDecision = ans.rendition_decision || null;
      this.layer = subscription.layer;
      this.renditionDecision = subscription.renditionDecision;
      this._state = 'watching';
      return {
        room: this.room,
        layer: subscription.layer,
        renditionDecision: subscription.renditionDecision,
        subscriptionID: subscriberID
      };
    } catch (error) {
      if (serverRegistered) {
        try {
          await this._post(this.viewerLeavePath || '/viewer/leave', {
            room_id: this.room,
            viewer_id: this.viewerID,
            subscriber_id: subscriberID,
            token: this.token
          });
        } catch (cleanupError) {
          console.warn('HamiSDK: failed to clean up rejected subscription:', scrubDetail(cleanupError.message));
        }
      }
      try { pc.close(); } catch (closeError) { /* already closed */ }
      this._subscriptions.delete(subscriberID);
      this._syncSubscriptionAliases();
      throw error;
    }
  };

  HamiClient.prototype.unsubscribe = async function (subscriptionID) {
    if (!subscriptionID) {
      if (this._subscriptions.size === 1) {
        this._subscriptions.forEach(function (subscription) {
          subscriptionID = subscription.subscriberID;
        });
      } else if (this._subscriptions.size > 1) {
        throw HamiError('SUBSCRIPTION_ID_REQUIRED', 'specify the subscriptionID to unsubscribe');
      } else {
        return false;
      }
    }
    var subscription = this._subscriptions.get(subscriptionID);
    if (!subscription) return false;
    var leaveError = null;
    try {
      await this._post(this.viewerLeavePath || '/viewer/leave', {
        room_id: this.room,
        viewer_id: this.viewerID,
        subscriber_id: subscriptionID,
        token: this.token
      });
    } catch (error) {
      leaveError = error;
    } finally {
      try { subscription.pc.close(); } catch (closeError) { /* already closed */ }
      this._subscriptions.delete(subscriptionID);
      this._syncSubscriptionAliases();
    }
    if (leaveError) throw leaveError;
    return true;
  };

  HamiClient.prototype.join = async function () {
    if (this._subscriptions.size > 0) {
      throw HamiError('ALREADY_JOINED', 'already joined room ' + this.room);
    }
    return this.subscribe('default', 'video-0', {
      subscriptionID: this._baseSubscriberID || this.viewerID || 'viewer-' + Date.now(),
      legacy: true
    });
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
    if (!sender) {
      screenTrack.stop();
      throw HamiError('NO_VIDEO_SENDER', 'no video sender found');
    }
    try {
      await sender.replaceTrack(screenTrack);
    } catch (error) {
      screenTrack.stop();
      throw error;
    }
    this._screenTrack = screenTrack;
    var self = this;
    screenTrack.onended = function () {
      // Return to camera when screen share stops
      if (self._cameraTrack) {
        sender.replaceTrack(self._cameraTrack).catch(function (error) {
          if (self.onError) self.onError(HamiError('TRACK_REPLACE_FAILED', scrubDetail(error.message)));
        });
      }
      self._screenTrack = null;
    };
    return { sharing: true };
  };

  HamiClient.prototype.stopScreenShare = async function () {
    if (this.publishPC && this._cameraTrack) {
      var sender = this.publishPC.getSenders().find(function (s) {
        return s.track && s.track.kind === 'video';
      });
      if (sender) {
        this._cameraTrack.enabled = !this._videoMuted;
        await sender.replaceTrack(this._cameraTrack);
      }
    }
    if (this._screenTrack) {
      this._screenTrack.onended = null;
      this._screenTrack.stop();
      this._screenTrack = null;
    }
  };

  // S7: stop going live without leaving the room.
  HamiClient.prototype.stopPublishing = async function () {
    if (!this.publishPC) return;
    var leaveError = null;
    try {
      await this._post('/publisher/leave', {
        room_id: this.room,
        publisher_id: this.publisherID,
        token: this.token
      });
    } catch (error) {
      leaveError = error;
    }
    try { this.publishPC.close(); } catch (closeError) { /* already closed */ }
    this.publishPC = null;
    this._stopLocalMediaTracks();
    this._state = this._subscriptions.size > 0 ? 'watching' : 'idle';
    if (leaveError) throw leaveError;
  };

  // S8: connect to the SSE event stream for presence and chat.
  HamiClient.prototype.connectEvents = function (room) {
    var self = this;
    var url = this.serverUrl + '/rooms/' + encodeURIComponent(room || this.room) +
              '/events';
    var controller = new AbortController();
    var closed = false;
    this._eventSource = { close: function () { closed = true; controller.abort(); } };

    function dispatchEvent(block) {
      var eventName = 'message';
      var dataLines = [];
      block.split(/\r?\n/).forEach(function (line) {
        if (line.indexOf('event:') === 0) eventName = line.slice(6).trim();
        else if (line.indexOf('data:') === 0) dataLines.push(line.slice(5).trim());
      });
      if (dataLines.length === 0) return;
      var data = JSON.parse(dataLines.join('\n'));
      if (eventName === 'publisher-joined' && self.onMemberJoined) self.onMemberJoined(data);
      else if (eventName === 'publisher-left' && self.onMemberLeft) self.onMemberLeft(data);
      else if (eventName === 'chat' && self.onChat) self.onChat(data);
    }

    async function consumeEvents() {
      while (!closed) {
        try {
          var response = await self._fetch(url, {
            headers: { Authorization: 'Bearer ' + self.token },
            signal: controller.signal
          });
          if (response.status === 401) {
            if (self.onError) self.onError(HamiError('AUTH_ERROR', 'subscribe token rejected; it may be expired or missing permission'));
            return;
          }
          if (!response.ok || !response.body || !response.body.getReader) {
            throw new Error('event stream request failed: ' + response.status);
          }
          var reader = response.body.getReader();
          var decoder = new TextDecoder();
          var buffer = '';
          while (!closed) {
            var chunk = await reader.read();
            if (chunk.done) break;
            buffer += decoder.decode(chunk.value, { stream: true });
            var boundary;
            while ((boundary = buffer.search(/\r?\n\r?\n/)) >= 0) {
              var block = buffer.slice(0, boundary);
              var delimiter = buffer.slice(boundary).match(/^\r?\n\r?\n/)[0];
              buffer = buffer.slice(boundary + delimiter.length);
              dispatchEvent(block);
            }
          }
        } catch (error) {
          if (closed) return;
          if (self.onError) self.onError(HamiError('SSE_ERROR', scrubDetail(error.message)));
        }
        if (!closed) await new Promise(function (resolve) { setTimeout(resolve, 1000); });
      }
    }
    consumeEvents();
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
              '/members';
    var res;
    try {
      res = await this._fetch(url, { headers: { Authorization: 'Bearer ' + this.token } });
    } catch (e) {
      throw HamiError('NETWORK_ERROR', scrubDetail(e.message));
    }
    if (res.status === 401) {
      throw HamiError('AUTH_ERROR', 'subscribe token rejected; it may be expired, for another room, or missing subscribe permission');
    }
    if (!res.ok) throw HamiError('SERVER_ERROR', 'GET members failed: ' + res.status);
    return res.json();
  };

  // switchLayer() replaces only the selected subscription with the requested RID.
  HamiClient.prototype.switchLayer = async function (layer, subscriptionID) {
    if (LAYERS.indexOf(layer) === -1) throw HamiError('INVALID_LAYER', 'layer must be one of ' + LAYERS.join(', '));
    var subscription;
    if (subscriptionID) subscription = this._subscriptions.get(subscriptionID);
    else if (this._subscriptions.size === 1) this._subscriptions.forEach(function (item) { subscription = item; });
    if (!subscription) {
      if (this._subscriptions.size === 0) throw HamiError('NOT_JOINED', 'subscribe() first');
      throw HamiError('SUBSCRIPTION_ID_REQUIRED', 'specify the subscriptionID to switch when multiple subscriptions are active');
    }
    if (subscription.layer === layer) return { layer: layer, switchMs: 0, subscriptionID: subscription.subscriberID };
    var started = Date.now();
    var publisherID = subscription.publisherID;
    var trackID = subscription.trackID;
    var id = subscription.subscriberID;
    await this.unsubscribe(id);
    await this.subscribe(publisherID, trackID, { layer: layer, switching: true, subscriptionID: id });
    return { layer: layer, switchMs: Date.now() - started, subscriptionID: id };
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
      } catch (e) {
        console.warn('HamiSDK: publisher leave failed:', scrubDetail(e.message));
      }
      try { this.publishPC.close(); } catch (e) { /* already closed */ }
      this.publishPC = null;
    }
    this._stopLocalMediaTracks();
    var subscriptionIDs = Array.from(this._subscriptions.keys());
    for (var i = 0; i < subscriptionIDs.length; i += 1) {
      try {
        await this.unsubscribe(subscriptionIDs[i]);
      } catch (e) {
        console.warn('HamiSDK: viewer leave failed:', scrubDetail(e.message));
      }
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
