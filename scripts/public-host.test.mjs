import test from 'node:test';
import assert from 'node:assert/strict';
import { buildHostPlan, detectLanIPv4, parseArgs } from './public-host.mjs';

test('parseArgs handles defaults, LAN, TURN, and example modes', () => {
  const def = parseArgs([]);
  assert.equal(def.app, 'live');
  assert.equal(def.mode, 'public');

  const custom = parseArgs([
    '--app', 'examples',
    '--lan',
    '--turn-url', 'turn:relay.example:3478',
    '--turn-username', 'u1',
    '--turn-password', 'p1'
  ]);
  assert.equal(custom.app, 'examples');
  assert.equal(custom.mode, 'lan');
  assert.equal(custom.turnUrl, 'turn:relay.example:3478');
  assert.equal(custom.turnUsername, 'u1');
  assert.equal(custom.turnPassword, 'p1');
});

test('detectLanIPv4 picks primary non-loopback IPv4 interface', () => {
  const ip = detectLanIPv4({
    lo0: [{ family: 'IPv4', internal: true, address: '127.0.0.1' }],
    utun3: [{ family: 'IPv4', internal: false, address: '10.9.0.2' }],
    en0: [{ family: 'IPv4', internal: false, address: '192.168.1.42' }]
  });
  assert.equal(ip, '192.168.1.42');
});

test('buildHostPlan configures static TURN, public ICE, and LAN modes accurately', () => {
  const turnPlan = buildHostPlan(parseArgs([
    '--turn-url', 'turn:relay.example:3478',
    '--turn-username', 'demo',
    '--turn-password', 'secret'
  ]), {});
  assert.equal(turnPlan.hasTurn, true);
  assert.equal(turnPlan.env.HAMI_SFU_TURN_URL, 'turn:relay.example:3478');
  assert.equal(turnPlan.env.HAMI_SFU_TURN_USERNAME, 'demo');
  assert.equal(turnPlan.env.HAMI_SFU_TURN_PASSWORD, 'secret');
  assert.match(turnPlan.mediaTransport, /TURN relay configured/);

  const lanPlan = buildHostPlan(parseArgs(['--app', 'examples', '--lan']), {}, { lanIp: '192.168.1.42' });
  assert.equal(lanPlan.liveHost, '0.0.0.0');
  assert.equal(lanPlan.mediaBind, '0.0.0.0:8080');
  assert.equal(lanPlan.env.HAMI_SFU_ICE_PRIVATE_NETWORK, 'true');
  assert.equal(lanPlan.env.HAMI_SFU_ICE_PUBLIC_IP, '192.168.1.42');
  assert.match(lanPlan.mediaTransport, /LAN ICE configured/);
});
