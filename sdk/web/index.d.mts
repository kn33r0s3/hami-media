// Types for the ES module entry point. TypeScript reads index.d.ts as CommonJS,
// so the default export must be declared again here.
import { HamiClient } from './index.js';

export * from './index.js';
export default HamiClient;
