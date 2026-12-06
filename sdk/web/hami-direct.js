(function (root) {
  'use strict';

  var LiveState = root.HamiLiveState;
  if (!LiveState && typeof require === 'function') LiveState = require('./livestate.js');
  if (!LiveState) throw new Error('HamiLiveState must be loaded before hami-direct.js');

  function HamiDirectPeer(client, options) {
    if (!client || typeof client.sendPeerSignal !== 'function') {
      throw new Error('HamiDirectPeer requires a HamiClient with peer signaling support');
    }
    options = options || {};
    this.client = client;
    this.options = options;
    this.sessions = new Map();
    this.onTrack = options.onTrack || null;
    this.onState = options.onState || null;
    this.onDataChannel = options.onDataChannel || null;
    this.onConnectionState = options.onConnectionState || null;
    this.onError = options.onError || null;
    this.authorizeIncomingOffer = options.authorizeIncomingOffer || null;
    this.previousSignalHandler = client.onPeerSignal;
    var self = this;
    client.onPeerSignal = function (signal) {
      if (typeof self.previousSignalHandler === 'function') {
        self.previousSignalHandler(signal);
      }
      self.handleSignal(signal).catch(function (error) {
        if (self.onError) self.onError(error);
      });
    };
    // A receiving participant may never call offer(); subscribe to room
    // signaling immediately so incoming offers can be answered.
    this._ensureEvents();
  }

  HamiDirectPeer.prototype._ensureEvents = function () {
    if (!this.client._eventSource && typeof this.client.connectEvents === 'function') {
      this.client.connectEvents();
    }
  };


  HamiDirectPeer.prototype.waitForSignalingReady = function (timeoutMs) {
    var source = this.client._eventSource;
    if (!source) return Promise.reject(new Error('room signaling event stream is not started'));
    if (source.readyState === 1) return Promise.resolve();
    return new Promise(function (resolve, reject) {
      var timeout = timeoutMs || 10000;
      var timer = root.setTimeout(function () {
        cleanup();
        reject(new Error('timed out waiting for the room signaling stream'));
      }, timeout);
      function cleanup() {
        root.clearTimeout(timer);
        if (source.removeEventListener) source.removeEventListener('open', onOpen);
        else if (source.onopen === onOpen) source.onopen = null;
      }
      function onOpen() {
        cleanup();
        resolve();
      }
      if (source.addEventListener) source.addEventListener('open', onOpen, { once: true });
      else {
        var previous = source.onopen;
        source.onopen = function (event) {
          if (typeof previous === 'function') previous.call(source, event);
          onOpen();
        };
      }
      if (source.readyState === 1) onOpen();
    });
  };

  HamiDirectPeer.prototype._newPeerConnection = function () {
    var configuration = typeof this.options.rtcConfiguration === 'function'
      ? this.options.rtcConfiguration()
      : (this.options.rtcConfiguration || this.client.getRTCConfiguration());
    configuration = Object.assign({}, configuration || {});
    // Direct is the default. TURN remains in iceServers as a fallback. Users
    // who need to hide peer IP addresses can explicitly select relayOnly.
    configuration.iceTransportPolicy = this.options.relayOnly === true ? 'relay' : 'all';
    var factory = this.options.pcFactory || this.client._pcFactory;
    if (typeof factory !== 'function') throw new Error('RTCPeerConnection factory is unavailable');
    return factory(configuration);
  };

  HamiDirectPeer.prototype._newSignalID = function () {
    var cryptoAPI = root.crypto;
    if (cryptoAPI && typeof cryptoAPI.randomUUID === 'function') return cryptoAPI.randomUUID();
    if (cryptoAPI && typeof cryptoAPI.getRandomValues === 'function') {
      var bytes = new Uint8Array(16);
      cryptoAPI.getRandomValues(bytes);
      return Array.from(bytes, function (value) { return value.toString(16).padStart(2, '0'); }).join('');
    }
    // The identifier is only a correlation key; authorization comes from the
    // signed room token and the peer connection's DTLS identity.
    return Date.now().toString(36) + '-' + Math.random().toString(36).slice(2);
  };

  HamiDirectPeer.prototype._bindStateChannel = function (session, channel) {
    if (!channel) return;
    session.dataChannel = channel;
    LiveState.bindStateReceiver(channel, session.receiver, {
      onState: function (state) {
        if (session.closed) return;
        if (this.onState) this.onState(session, state);
      }.bind(this),
      onSnapshotRequest: function (epoch, sequence) {
        if (this.options.onSnapshotRequest) this.options.onSnapshotRequest(session, epoch, sequence);
      }.bind(this),
      onError: function (error) {
        if (this.onError) this.onError(error);
      }.bind(this)
    });
    if (this.onDataChannel) this.onDataChannel(session, channel);
  };

  HamiDirectPeer.prototype._wirePeer = function (session) {
    var self = this;
    session.pc.ontrack = function (event) {
      if (self.onTrack) self.onTrack(session, event.track, event.streams || []);
    };
    session.pc.ondatachannel = function (event) {
      self._bindStateChannel(session, event.channel);
    };
    session.pc.onconnectionstatechange = function () {
      if (self.onConnectionState) self.onConnectionState(session, session.pc.connectionState);
    };
    session.pc.oniceconnectionstatechange = function () {
      if (self.options.onICEConnectionState) {
        self.options.onICEConnectionState(session, session.pc.iceConnectionState);
      }
    };
  };

  function waitForIceGatheringComplete(pc, timeoutMs) {
    if (pc.iceGatheringState === 'complete') return Promise.resolve();
    return new Promise(function (resolve, reject) {
      var timer = root.setTimeout(function () {
        cleanup();
        reject(new Error('ICE gathering timed out'));
      }, timeoutMs || 7000);
      function cleanup() {
        root.clearTimeout(timer);
        if (pc.removeEventListener) pc.removeEventListener('icegatheringstatechange', check);
        else pc.onicegatheringstatechange = null;
      }
      function check() {
        if (pc.iceGatheringState === 'complete') {
          cleanup();
          resolve();
        }
      }
      if (pc.addEventListener) pc.addEventListener('icegatheringstatechange', check);
      else pc.onicegatheringstatechange = check;
      check();
    });
  }

  HamiDirectPeer.prototype.offer = async function (targetIdentity, stream) {
    if (typeof targetIdentity !== 'string' || !targetIdentity || targetIdentity.length > 128) {
      throw new Error('targetIdentity must be a participant identity');
    }
    if (!stream || typeof stream.getTracks !== 'function') throw new Error('a MediaStream is required');
    var canInitiate = typeof this.client.hasRole === 'function' &&
      (this.client.hasRole('publish') || this.client.hasRole('relay'));
    if (!canInitiate) {
      throw new Error('publish or relay permission is required to initiate a direct peer offer');
    }
    this._ensureEvents();
    await this.waitForSignalingReady(this.options.signalingTimeoutMs);

    var signalID = this._newSignalID();
    var pc = this._newPeerConnection();
    var session = {
      id: signalID,
      peerID: targetIdentity,
      pc: pc,
      dataChannel: null,
      receiver: new LiveState.Receiver(),
      closed: false,
      initiated: true
    };
    this.sessions.set(signalID, session);
    this._wirePeer(session);

    stream.getTracks().forEach(function (track) {
      pc.addTrack(track, stream);
    });
    var channel = LiveState.createReplaceableStateChannel(pc, 'hami-state');
    this._bindStateChannel(session, channel);

    try {
      var offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      await waitForIceGatheringComplete(pc, this.options.iceGatheringTimeoutMs);
      var sdp = pc.localDescription && pc.localDescription.sdp;
      if (!sdp) throw new Error('local SDP offer is missing');
      await this.client.sendPeerSignal(targetIdentity, signalID, 'offer', sdp);
      return session;
    } catch (error) {
      this.close(signalID);
      throw error;
    }
  };

  HamiDirectPeer.prototype._acceptOffer = async function (signal) {
    if (this.sessions.has(signal.signal_id)) return this.sessions.get(signal.signal_id);
    // Fail closed: a participant must explicitly approve an incoming peer
    // offer before Hami creates a connection or accepts remote media tracks.
    if (typeof this.client.hasRole !== 'function' || !this.client.hasRole('subscribe')) {
      throw new Error('subscribe permission is required to accept a direct peer offer');
    }
    if (typeof this.authorizeIncomingOffer !== 'function') return null;
    var approved = await this.authorizeIncomingOffer({
      peerID: signal.from,
      signalID: signal.signal_id,
      kind: signal.kind
    });
    if (!approved) return null;
    var pc = this._newPeerConnection();
    var session = {
      id: signal.signal_id,
      peerID: signal.from,
      pc: pc,
      dataChannel: null,
      receiver: new LiveState.Receiver(),
      closed: false,
      initiated: false
    };
    this.sessions.set(session.id, session);
    this._wirePeer(session);
    try {
      await pc.setRemoteDescription({ type: 'offer', sdp: signal.sdp });
      var answer = await pc.createAnswer();
      await pc.setLocalDescription(answer);
      await waitForIceGatheringComplete(pc, this.options.iceGatheringTimeoutMs);
      var sdp = pc.localDescription && pc.localDescription.sdp;
      if (!sdp) throw new Error('local SDP answer is missing');
      await this.client.sendPeerSignal(signal.from, signal.signal_id, 'answer', sdp);
      return session;
    } catch (error) {
      this.close(session.id);
      throw error;
    }
  };

  HamiDirectPeer.prototype.handleSignal = async function (signal) {
    if (!signal || typeof signal !== 'object' ||
        typeof signal.from !== 'string' || typeof signal.signal_id !== 'string') {
      throw new Error('invalid peer signal');
    }
    if (signal.kind === 'offer') return this._acceptOffer(signal);
    if (signal.kind === 'answer') {
      var session = this.sessions.get(signal.signal_id);
      if (!session || !session.initiated || session.peerID !== signal.from) {
        return null;
      }
      await session.pc.setRemoteDescription({ type: 'answer', sdp: signal.sdp });
      return session;
    }
    return null;
  };

  HamiDirectPeer.prototype.sendState = function (signalID, frame) {
    var session = this.sessions.get(signalID);
    if (!session || session.closed || !session.dataChannel) {
      throw new Error('direct session has no open state channel');
    }
    LiveState.sendState(session.dataChannel, frame);
  };

  HamiDirectPeer.prototype.close = function (signalID) {
    var session = this.sessions.get(signalID);
    if (!session) return false;
    session.closed = true;
    try { if (session.dataChannel) session.dataChannel.close(); } catch (_) {}
    try { session.pc.close(); } catch (_) {}
    this.sessions.delete(signalID);
    return true;
  };

  HamiDirectPeer.prototype.closeAll = function () {
    var ids = Array.from(this.sessions.keys());
    for (var i = 0; i < ids.length; i++) this.close(ids[i]);
    if (this.client.onPeerSignal && this.client.onPeerSignal !== this.previousSignalHandler) {
      this.client.onPeerSignal = this.previousSignalHandler;
    }
  };

  root.HamiDirectPeer = HamiDirectPeer;
  if (typeof module !== 'undefined' && module.exports) module.exports = HamiDirectPeer;
})(typeof window !== 'undefined' ? window : globalThis);
