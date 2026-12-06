import assert from 'node:assert/strict';
import { test } from 'node:test';

import HamiClient, { LAYERS } from './index.mjs';

test('ESM entry exposes the same browser client and rendition list', () => {
  assert.equal(typeof HamiClient, 'function');
  assert.deepEqual(LAYERS, ['base', 'middle', 'top']);
  assert.equal(HamiClient.VERSION, '0.4.0');
});
