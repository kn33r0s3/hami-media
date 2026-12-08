import './hami.js';

const HamiClient = globalThis.HamiClient;
if (typeof HamiClient !== 'function') {
  throw new Error('HamiClient failed to initialise');
}

export { HamiClient };
export default HamiClient;
