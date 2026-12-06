(function (root) {
  'use strict';

  function planFanout(peers, rootID, maxChildren) {
    if (!Array.isArray(peers)) throw new TypeError('peers must be an array');
    if (typeof rootID !== 'string' || !rootID || rootID.length > 128) {
      throw new TypeError('rootID must be a bounded participant identity');
    }
    if (!Number.isInteger(maxChildren) || maxChildren < 1 || maxChildren > 16) {
      throw new RangeError('maxChildren must be an integer from 1 to 16');
    }

    var byID = new Map();
    peers.forEach(function (peer) {
      if (!peer || typeof peer.id !== 'string' || !peer.id || peer.id.length > 128) {
        throw new TypeError('every peer must have a bounded id');
      }
      if (byID.has(peer.id)) throw new TypeError('duplicate peer id: ' + peer.id);
      byID.set(peer.id, { id: peer.id, canRelay: peer.can_relay === true });
    });
    if (!byID.has(rootID)) throw new Error('root participant is not present in the peer roster');

    var children = Object.create(null);
    var parentByPeer = Object.create(null);
    var fallback = [];
    var queue = [{ id: rootID, childCount: 0 }];
    children[rootID] = [];

    var others = Array.from(byID.values())
      .filter(function (peer) { return peer.id !== rootID; })
      .sort(function (a, b) {
        if (a.canRelay !== b.canRelay) return a.canRelay ? -1 : 1;
        return a.id < b.id ? -1 : (a.id > b.id ? 1 : 0);
      });

    others.forEach(function (peer) {
      while (queue.length && queue[0].childCount >= maxChildren) queue.shift();
      if (!queue.length) {
        fallback.push(peer.id);
        return;
      }
      var parent = queue[0];
      children[parent.id].push(peer.id);
      parent.childCount++;
      parentByPeer[peer.id] = parent.id;
      if (peer.canRelay) {
        children[peer.id] = [];
        queue.push({ id: peer.id, childCount: 0 });
      }
    });

    return {
      rootID: rootID,
      maxChildren: maxChildren,
      children: children,
      parentByPeer: parentByPeer,
      fallback: fallback
    };
  }

  var api = { planFanout: planFanout };
  root.HamiPeerTree = api;
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
})(typeof window !== 'undefined' ? window : globalThis);
