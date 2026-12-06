(function (root) {
  'use strict';

  var VERSION = 1;
  var HEADER_SIZE = 36;
  var MAX_PAYLOAD_BYTES = 60 * 1024;
  var MAGIC = [0x48, 0x4c, 0x53, 0x31]; // HLS1
  var KIND_SNAPSHOT = 1;
  var KIND_REPLACE = 2;

  function fail(message, code) {
    var error = new Error(message);
    error.code = code || 'INVALID_FRAME';
    throw error;
  }

  function toUint64(value, field, allowZero) {
    var result;
    try {
      result = typeof value === 'bigint' ? value : BigInt(value);
    } catch (_) {
      fail(field + ' must be an unsigned 64-bit integer', 'INVALID_FIELD');
    }
    if (result < (allowZero ? 0n : 1n) || result > 0xffffffffffffffffn) {
      fail(field + ' is outside the unsigned 64-bit range', 'INVALID_FIELD');
    }
    return result;
  }

  function toInt64(value, field) {
    var result;
    try {
      result = typeof value === 'bigint' ? value : BigInt(value);
    } catch (_) {
      fail(field + ' must be a signed 64-bit integer', 'INVALID_FIELD');
    }
    if (result < -0x8000000000000000n || result > 0x7fffffffffffffffn) {
      fail(field + ' is outside the signed 64-bit range', 'INVALID_FIELD');
    }
    return result;
  }

  function asBytes(payload) {
    if (payload instanceof Uint8Array) {
      return new Uint8Array(payload.buffer, payload.byteOffset, payload.byteLength);
    }
    if (payload instanceof ArrayBuffer) return new Uint8Array(payload);
    if (ArrayBuffer.isView(payload)) {
      return new Uint8Array(payload.buffer, payload.byteOffset, payload.byteLength);
    }
    fail('payload must be a Uint8Array, ArrayBuffer, or ArrayBuffer view', 'INVALID_FIELD');
  }

  function validate(frame) {
    if (!frame || typeof frame !== 'object') fail('frame must be an object');
    var epoch = toUint64(frame.epoch, 'epoch', false);
    var sequence = toUint64(frame.sequence, 'sequence', false);
    var capturedAt = toInt64(frame.capturedAtUnixNano == null ? 0 : frame.capturedAtUnixNano, 'capturedAtUnixNano');
    if (frame.kind !== KIND_SNAPSHOT && frame.kind !== KIND_REPLACE) {
      fail('kind must be snapshot (1) or replace (2)', 'INVALID_FIELD');
    }
    var payload = asBytes(frame.payload);
    if (payload.byteLength > MAX_PAYLOAD_BYTES) fail('payload exceeds maximum size', 'PAYLOAD_TOO_LARGE');
    return { epoch: epoch, sequence: sequence, capturedAt: capturedAt, kind: frame.kind, payload: payload };
  }

  function encode(frame) {
    var value = validate(frame);
    var output = new Uint8Array(HEADER_SIZE + value.payload.byteLength);
    var view = new DataView(output.buffer);
    for (var i = 0; i < MAGIC.length; i++) output[i] = MAGIC[i];
    output[4] = VERSION;
    output[5] = value.kind;
    // Reserved bytes 6..7 remain zero.
    view.setBigUint64(8, value.epoch, false);
    view.setBigUint64(16, value.sequence, false);
    view.setBigInt64(24, value.capturedAt, false);
    view.setUint32(32, value.payload.byteLength, false);
    output.set(value.payload, HEADER_SIZE);
    return output.buffer;
  }

  function decode(input) {
    var bytes = asBytes(input);
    if (bytes.byteLength < HEADER_SIZE) fail('frame is truncated', 'MALFORMED_FRAME');
    for (var i = 0; i < MAGIC.length; i++) {
      if (bytes[i] !== MAGIC[i]) fail('invalid frame magic', 'MALFORMED_FRAME');
    }
    if (bytes[4] !== VERSION) fail('unsupported frame version', 'UNSUPPORTED_VERSION');
    if (bytes[6] !== 0 || bytes[7] !== 0) fail('reserved header bits must be zero', 'MALFORMED_FRAME');
    var view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    var length = view.getUint32(32, false);
    if (length > MAX_PAYLOAD_BYTES) fail('payload exceeds maximum size', 'PAYLOAD_TOO_LARGE');
    if (bytes.byteLength !== HEADER_SIZE + length) fail('frame length does not match header', 'MALFORMED_FRAME');
    var frame = {
      epoch: view.getBigUint64(8, false),
      sequence: view.getBigUint64(16, false),
      capturedAtUnixNano: view.getBigInt64(24, false),
      kind: bytes[5],
      payload: new Uint8Array(bytes.slice(HEADER_SIZE))
    };
    validate(frame);
    return frame;
  }

  function Receiver() {
    this.current = null;
  }

  Receiver.prototype.apply = function (frame) {
    var value = validate(frame);
    var current = this.current;
    if (!current) {
      if (value.kind !== KIND_SNAPSHOT) return 'need-snapshot';
      this.current = copyState(value);
      return 'accepted';
    }
    if (value.epoch < current.epoch) return 'ignored-stale';
    if (value.epoch > current.epoch) {
      if (value.kind !== KIND_SNAPSHOT) return 'need-snapshot';
      this.current = copyState(value);
      return 'accepted';
    }
    if (value.sequence <= current.sequence) return 'ignored-stale';
    // Complete replacement states can safely skip missing sequence numbers.
    this.current = copyState(value);
    return 'accepted';
  };

  Receiver.prototype.getState = function () {
    return this.current ? copyState(this.current) : null;
  };

  function copyState(value) {
    return {
      epoch: value.epoch,
      sequence: value.sequence,
      capturedAtUnixNano: value.capturedAt,
      kind: value.kind,
      payload: new Uint8Array(value.payload)
    };
  }

  function createReplaceableStateChannel(peerConnection, label) {
    if (!peerConnection || typeof peerConnection.createDataChannel !== 'function') {
      fail('a valid RTCPeerConnection is required', 'INVALID_PEER_CONNECTION');
    }
    return peerConnection.createDataChannel(label || 'hami-state', {
      ordered: false,
      maxRetransmits: 0
    });
  }

  function sendState(dataChannel, frame) {
    if (!dataChannel || dataChannel.readyState !== 'open') {
      fail('data channel is not open', 'DATA_CHANNEL_CLOSED');
    }
    dataChannel.send(encode(frame));
  }

  function bindStateReceiver(dataChannel, receiver, handlers) {
    if (!dataChannel || !receiver || typeof receiver.apply !== 'function') {
      fail('data channel and receiver are required', 'INVALID_BINDING');
    }
    handlers = handlers || {};
    dataChannel.binaryType = 'arraybuffer';
    dataChannel.onmessage = function (event) {
      try {
        var frame = decode(event.data);
        var result = receiver.apply(frame);
        if (result === 'accepted' && typeof handlers.onState === 'function') {
          handlers.onState(receiver.getState());
        } else if (result === 'need-snapshot' && typeof handlers.onSnapshotRequest === 'function') {
          handlers.onSnapshotRequest(frame.epoch, frame.sequence);
        }
      } catch (error) {
        if (typeof handlers.onError === 'function') handlers.onError(error);
      }
    };
  }

  var api = {
    VERSION: VERSION,
    HEADER_SIZE: HEADER_SIZE,
    MAX_PAYLOAD_BYTES: MAX_PAYLOAD_BYTES,
    KIND_SNAPSHOT: KIND_SNAPSHOT,
    KIND_REPLACE: KIND_REPLACE,
    encode: encode,
    decode: decode,
    Receiver: Receiver,
    createReplaceableStateChannel: createReplaceableStateChannel,
    sendState: sendState,
    bindStateReceiver: bindStateReceiver
  };

  root.HamiLiveState = api;
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
})(typeof window !== 'undefined' ? window : globalThis);
