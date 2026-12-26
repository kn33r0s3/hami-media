'use strict';

const HamiClient = require('./hami.js');
const HamiLiveState = require('./livestate.js');
const HamiPeerTree = require('./peertree.js');
const HamiDirectPeer = require('./hami-direct.js');

// Preserve the historical CommonJS default (the HamiClient constructor) while
// exposing the same named helpers as the ESM entry point.
Object.assign(HamiClient, {
  default: HamiClient, // for compilers that read `require(...).default`
  HamiClient,
  HamiDirectPeer,
  HamiLiveState,
  HamiPeerTree
});

module.exports = HamiClient;
