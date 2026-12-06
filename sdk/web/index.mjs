import './hami.js';

const HamiClient = globalThis.HamiClient;
if (typeof HamiClient !== 'function') {
  throw new Error('Hami browser SDK failed to initialize');
}

export const LAYERS = HamiClient.LAYERS;
export default HamiClient;
