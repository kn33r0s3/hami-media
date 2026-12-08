import './hami.js';
import './livestate.js';
import './peertree.js';
import './hami-direct.js';

const HamiClient = globalThis.HamiClient;
const HamiDirectPeer = globalThis.HamiDirectPeer;
const HamiLiveState = globalThis.HamiLiveState;
const HamiPeerTree = globalThis.HamiPeerTree;

if (typeof HamiClient !== 'function') {
  throw new Error('HamiClient failed to initialise');
}
if (typeof HamiDirectPeer !== 'function' || !HamiLiveState || !HamiPeerTree) {
  throw new Error('Hami peer/state helpers failed to initialise');
}

export { HamiClient, HamiDirectPeer, HamiLiveState, HamiPeerTree };
export default HamiClient;
