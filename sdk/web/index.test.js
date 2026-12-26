'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');

test('CommonJS package entry keeps HamiClient default and exposes named helpers', () => {
  const HamiClient = require('./index.cjs');
  assert.equal(typeof HamiClient, 'function');
  assert.equal(HamiClient.HamiClient, HamiClient);
  assert.equal(HamiClient.default, HamiClient);
  assert.equal(typeof HamiClient.HamiDirectPeer, 'function');
  assert.equal(typeof HamiClient.HamiLiveState.encode, 'function');
  assert.equal(typeof HamiClient.HamiPeerTree.planFanout, 'function');
});

test('ESM package entry exposes the same named helpers and default client', async () => {
  const api = await import('./index.mjs');
  assert.equal(typeof api.default, 'function');
  assert.equal(api.HamiClient, api.default);
  assert.equal(typeof api.HamiDirectPeer, 'function');
  assert.equal(typeof api.HamiLiveState.encode, 'function');
  assert.equal(typeof api.HamiPeerTree.planFanout, 'function');
});
