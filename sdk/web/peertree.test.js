'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { planFanout } = require('./peertree.js');

test('planner creates a deterministic bounded relay tree', () => {
  const peers = [
    { id: 'root', can_relay: false },
    { id: 'a', can_relay: true }, { id: 'b', can_relay: true },
    { id: 'c', can_relay: true }, { id: 'd', can_relay: true },
    { id: 'e', can_relay: true }, { id: 'f', can_relay: true }
  ];
  const plan = planFanout(peers, 'root', 2);
  assert.deepEqual(plan.children.root, ['a', 'b']);
  assert.deepEqual(plan.children.a, ['c', 'd']);
  assert.deepEqual(plan.children.b, ['e', 'f']);
  assert.ok(Object.values(plan.children).every(children => children.length <= 2));
  assert.deepEqual(plan.fallback, []);
});

test('relay peers are preferred as parents and viewers stay leaves', () => {
  const peers = [
    { id: 'root', can_relay: false },
    { id: 'leaf-a', can_relay: false }, { id: 'leaf-b', can_relay: false },
    { id: 'leaf-c', can_relay: false }, { id: 'relay-d', can_relay: true },
    { id: 'leaf-e', can_relay: false }
  ];
  const plan = planFanout(peers, 'root', 2);
  assert.deepEqual(plan.children.root, ['relay-d', 'leaf-a']);
  assert.deepEqual(plan.children['relay-d'], ['leaf-b', 'leaf-c']);
  assert.deepEqual(plan.fallback, ['leaf-e']);
  assert.equal(plan.children['leaf-a'], undefined);
});

test('planner output is invariant to peer roster ordering', () => {
  const peers = [
    { id: 'root', can_relay: false }, { id: 'one', can_relay: true },
    { id: 'two', can_relay: false }, { id: 'three', can_relay: true },
    { id: 'four', can_relay: false }
  ];
  assert.deepEqual(planFanout(peers, 'root', 2), planFanout(peers.slice().reverse(), 'root', 2));
});

test('planner rejects invalid rosters, duplicates and invalid limits', () => {
  assert.throws(() => planFanout(null, 'root', 2), /array/);
  assert.throws(() => planFanout([{ id: 'root', can_relay: false }], 'missing', 2), /not present/);
  assert.throws(() => planFanout([
    { id: 'root', can_relay: false },
    { id: 'root', can_relay: true }
  ], 'root', 2), /duplicate/);
  assert.throws(() => planFanout([{ id: 'root', can_relay: false }], 'root', 0), /maxChildren/);
});

test('every non-root peer is assigned once or sent to fallback', () => {
  const peers = [
    { id: 'root', can_relay: false }, { id: 'a', can_relay: false },
    { id: 'b', can_relay: true }, { id: 'c', can_relay: false },
    { id: 'd', can_relay: true }, { id: 'e', can_relay: false },
    { id: 'f', can_relay: false }, { id: 'g', can_relay: true }
  ];
  const plan = planFanout(peers, 'root', 1);
  const assigned = Object.keys(plan.parentByPeer);
  assert.equal(new Set(assigned).size, assigned.length);
  assert.equal(assigned.length + plan.fallback.length, peers.length - 1);
  assert.ok(Object.values(plan.parentByPeer).every(parent => plan.children[parent]));
});
