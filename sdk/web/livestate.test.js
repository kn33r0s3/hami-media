'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const HamiLiveState = require('./livestate.js');

const { KIND_SNAPSHOT, KIND_REPLACE } = HamiLiveState;

test('browser framing is byte-compatible with the Go HLS1 header', () => {
  const wire = new Uint8Array(HamiLiveState.encode({
    epoch: 2n,
    sequence: 9n,
    capturedAtUnixNano: 123456789n,
    kind: KIND_SNAPSHOT,
    payload: new Uint8Array([1, 2, 3, 4])
  }));
  assert.equal(wire.byteLength, 40);
  assert.deepEqual(Array.from(wire.slice(0, 8)), [72, 76, 83, 49, 1, 1, 0, 0]);
  const view = new DataView(wire.buffer);
  assert.equal(view.getBigUint64(8), 2n);
  assert.equal(view.getBigUint64(16), 9n);
  assert.equal(view.getBigInt64(24), 123456789n);
  assert.equal(view.getUint32(32), 4);
  const decoded = HamiLiveState.decode(wire);
  assert.deepEqual(Array.from(decoded.payload), [1, 2, 3, 4]);
});

test('decoder respects typed-array offsets and lengths', () => {
  const frame = HamiLiveState.encode({
    epoch: 1, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array([8, 9])
  });
  const padded = new Uint8Array(frame.byteLength + 10);
  padded.set(new Uint8Array(frame), 5);
  const decoded = HamiLiveState.decode(padded.subarray(5, 5 + frame.byteLength));
  assert.deepEqual(Array.from(decoded.payload), [8, 9]);
});

test('receiver accepts snapshots and skips stale or missing volatile states', () => {
  const receiver = new HamiLiveState.Receiver();
  assert.equal(receiver.apply({ epoch: 1, sequence: 2, kind: KIND_REPLACE, payload: new Uint8Array([2]) }), 'need-snapshot');
  assert.equal(receiver.apply({ epoch: 1, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array([1]) }), 'accepted');
  assert.equal(receiver.apply({ epoch: 1, sequence: 7, kind: KIND_REPLACE, payload: new Uint8Array([7]) }), 'accepted');
  assert.equal(receiver.apply({ epoch: 1, sequence: 6, kind: KIND_REPLACE, payload: new Uint8Array([6]) }), 'ignored-stale');
  assert.equal(receiver.apply({ epoch: 1, sequence: 99, kind: KIND_SNAPSHOT, payload: new Uint8Array([0]) }), 'ignored-stale');
  const state = receiver.getState();
  assert.equal(state.sequence, 7n);
  assert.deepEqual(Array.from(state.payload), [7]);
});

test('new epoch requires a snapshot and old-epoch replay cannot roll back', () => {
  const receiver = new HamiLiveState.Receiver();
  receiver.apply({ epoch: 4, sequence: 10, kind: KIND_SNAPSHOT, payload: new Uint8Array([4]) });
  assert.equal(receiver.apply({ epoch: 5, sequence: 1, kind: KIND_REPLACE, payload: new Uint8Array([5]) }), 'need-snapshot');
  assert.equal(receiver.apply({ epoch: 5, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array([5]) }), 'accepted');
  assert.equal(receiver.apply({ epoch: 4, sequence: 99, kind: KIND_SNAPSHOT, payload: new Uint8Array([4]) }), 'ignored-stale');
  assert.equal(receiver.getState().epoch, 5n);
});

test('receiver returns defensive payload copies', () => {
  const receiver = new HamiLiveState.Receiver();
  receiver.apply({ epoch: 1, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array([4, 5]) });
  const state = receiver.getState();
  state.payload[0] = 0;
  assert.deepEqual(Array.from(receiver.getState().payload), [4, 5]);
});

test('malformed, invalid and oversize frames are rejected', () => {
  assert.throws(() => HamiLiveState.decode(new Uint8Array(4)), /truncated/);
  assert.throws(() => HamiLiveState.encode({
    epoch: 1, sequence: 1, kind: KIND_SNAPSHOT,
    payload: new Uint8Array(HamiLiveState.MAX_PAYLOAD_BYTES + 1)
  }), /maximum size/);
  assert.throws(() => HamiLiveState.encode({
    epoch: 0, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array()
  }), /epoch/);
  const badVersion = new Uint8Array(HamiLiveState.encode({
    epoch: 1, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array()
  }));
  badVersion[4] = 2;
  assert.throws(() => HamiLiveState.decode(badVersion), error => error.code === 'UNSUPPORTED_VERSION');
});

test('P2P state channel is unordered and zero-retransmission', () => {
  const calls = [];
  const pc = {
    createDataChannel(label, options) {
      calls.push({ label, options });
      return { label, readyState: 'open', send() {} };
    }
  };
  const dc = HamiLiveState.createReplaceableStateChannel(pc, 'state');
  assert.equal(dc.label, 'state');
  assert.deepEqual(calls[0].options, { ordered: false, maxRetransmits: 0 });
});

test('sendState requires open channel and sends complete binary state', () => {
  let sent;
  const channel = { readyState: 'open', send(data) { sent = data; } };
  HamiLiveState.sendState(channel, {
    epoch: 1, sequence: 3, kind: KIND_REPLACE, payload: new Uint8Array([3])
  });
  assert.deepEqual(Array.from(new Uint8Array(sent).slice(HEADER_SIZE_PLACEHOLDER())), [3]);
  assert.throws(() => HamiLiveState.sendState({ readyState: 'connecting', send() {} }, {
    epoch: 1, sequence: 4, kind: KIND_REPLACE, payload: new Uint8Array([4])
  }), error => error.code === 'DATA_CHANNEL_CLOSED');
});

function HEADER_SIZE_PLACEHOLDER() {
  return HamiLiveState.HEADER_SIZE;
}

test('bound data channel applies state and ignores replay', () => {
  const receiver = new HamiLiveState.Receiver();
  const channel = {};
  const accepted = [];
  HamiLiveState.bindStateReceiver(channel, receiver, {
    onState(state) { accepted.push(state.sequence); }
  });
  assert.equal(channel.binaryType, 'arraybuffer');
  channel.onmessage({ data: HamiLiveState.encode({
    epoch: 1, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array([1])
  }) });
  channel.onmessage({ data: HamiLiveState.encode({
    epoch: 1, sequence: 1, kind: KIND_SNAPSHOT, payload: new Uint8Array([1])
  }) });
  assert.deepEqual(accepted, [1n]);
});
