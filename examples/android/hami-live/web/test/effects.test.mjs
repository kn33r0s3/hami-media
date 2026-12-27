import assert from 'node:assert/strict';
import { test } from 'node:test';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { FakeStream, FakeTrack } from './fakes.mjs';
import { COLOR_LOOKS, DEEPAR_EFFECTS, EffectPipeline, getEffectDescriptor } from '../js/effects.js';

globalThis.MediaStream ??= FakeStream;

function makeFakeCanvas(track) {
  const ctx = { filter: '', draws: 0, drawImage() { this.draws++; } };
  return {
    width: 0,
    height: 0,
    getContext: () => ctx,
    captureStream: () => new FakeStream([track])
  };
}

test('effect catalog separates available DeepAR/color looks from unavailable assets', () => {
  const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../../..');
  const catalog = JSON.parse(fs.readFileSync(path.join(root, 'deepar/catalog.json'), 'utf8'));
  assert.deepEqual(Object.keys(DEEPAR_EFFECTS).sort(), catalog.effects.map(effect => effect.id).sort());
  assert.equal(Object.values(DEEPAR_EFFECTS).filter(effect => effect.available).length, 1);
  assert.equal(Object.values(DEEPAR_EFFECTS).filter(effect => !effect.available).length, 16);
  assert.equal(COLOR_LOOKS.warm.available, true);
  assert.equal(COLOR_LOOKS.natural.available, true);
  assert.equal(DEEPAR_EFFECTS['deepar-aviators'].available, true);
  assert.equal(DEEPAR_EFFECTS['natural-glow'].available, false);
  assert.match(getEffectDescriptor('natural-glow').reason, /asset not supplied/);
});

test('unavailable or unlicensed DeepAR effects fail honestly without fabricating video', async () => {
  const pipeline = new EffectPipeline({
    loadSDK: async () => { throw new Error('should not load'); },
    createCanvas: () => makeFakeCanvas(new FakeTrack('video')),
    createVideo: () => ({ pause() {}, srcObject: null })
  });
  const stream = new FakeStream([new FakeTrack('video'), new FakeTrack('audio')]);
  await assert.rejects(pipeline.apply('natural-glow', stream), /asset not supplied/);
  await assert.rejects(pipeline.apply('deepar-aviators', stream, { licenseKey: '' }), /license key/);
  assert.equal(pipeline.currentId, 'none');
});

test('failed DeepAR switch keeps the current processed track alive', async () => {
  const deeparTrack = new FakeTrack('video');
  const colorTrack = new FakeTrack('video');
  const stream = new FakeStream([new FakeTrack('video'), new FakeTrack('audio')]);
  const pipeline = new EffectPipeline({
    loadSDK: async () => { throw new Error('DeepAR CDN unavailable'); },
    createCanvas: () => makeFakeCanvas(colorTrack),
    createVideo: () => ({ pause() {}, srcObject: null }),
    requestFrame: () => 1,
    cancelFrame: () => {}
  });
  const applied = await pipeline.apply('warm', stream);
  assert.equal(applied.videoTrack, colorTrack);
  await assert.rejects(pipeline.apply('deepar-aviators', stream, { licenseKey: 'test-key' }), /CDN unavailable/);
  assert.equal(pipeline.activeTrack, colorTrack);
  assert.equal(colorTrack.readyState, 'live');
  assert.equal(pipeline.currentId, 'warm');
});

test('changing cameras replaces the DeepAR source and shuts down the old renderer', async () => {
  const tracks = [new FakeTrack('video'), new FakeTrack('video')];
  let initialized = 0;
  let shutdown = 0;
  const pipeline = new EffectPipeline({
    loadSDK: async () => ({
      async initialize() {
        const output = new FakeTrack('video');
        initialized++;
        return { setVideoElement() {}, getCanvas: () => makeFakeCanvas(output), shutdown() { shutdown++; } };
      }
    }),
    createCanvas: () => makeFakeCanvas(new FakeTrack('video')),
    createVideo: () => ({ pause() {}, srcObject: null })
  });
  const audio = new FakeTrack('audio');
  const first = await pipeline.apply('deepar-aviators', new FakeStream([tracks[0], audio]), { licenseKey: 'test-key' });
  const second = await pipeline.apply('deepar-aviators', new FakeStream([tracks[1], audio]), { licenseKey: 'test-key' });
  assert.notEqual(second.videoTrack, first.videoTrack);
  assert.equal(initialized, 2);
  assert.equal(shutdown, 1);
  assert.equal(first.videoTrack.readyState, 'ended');
  assert.equal(pipeline.currentId, 'deepar-aviators');
});

test('DeepAR Aviators produces a processed video track and cleans up on switch and stop', async () => {
  const deeparTrack = new FakeTrack('video');
  const lookTrack = new FakeTrack('video');
  let shutdownCount = 0;
  let initializedWith = null;
  let frameId = 0;

  const pipeline = new EffectPipeline({
    loadSDK: async () => ({
      async initialize(config) {
        initializedWith = config;
        return {
          setVideoElement() {},
          getCanvas: () => makeFakeCanvas(deeparTrack),
          shutdown() { shutdownCount++; }
        };
      }
    }),
    createCanvas: () => makeFakeCanvas(lookTrack),
    createVideo: () => ({ pause() {}, srcObject: null }),
    requestFrame: () => ++frameId,
    cancelFrame: () => {}
  });

  const audio = new FakeTrack('audio');
  const camera = new FakeTrack('video');
  const stream = new FakeStream([camera, audio]);

  const applied = await pipeline.apply('deepar-aviators', stream, { licenseKey: 'test-key-value' });
  assert.equal(applied.videoTrack, deeparTrack);
  assert.equal(initializedWith.effect, DEEPAR_EFFECTS['deepar-aviators'].url);
  assert.equal(pipeline.currentId, 'deepar-aviators');
  assert.equal(audio.readyState, 'live');

  // Switching to a color look shuts down DeepAR cleanly and produces a canvas track.
  const lookApplied = await pipeline.apply('warm', stream);
  assert.equal(shutdownCount, 1);
  assert.equal(deeparTrack.readyState, 'ended');
  assert.equal(lookApplied.videoTrack, lookTrack);
  assert.equal(audio.readyState, 'live');

  // Switching back to none stops the look track cleanly without touching camera/audio.
  const cleared = await pipeline.apply('none', stream);
  assert.equal(cleared.videoTrack, null);
  assert.equal(lookTrack.readyState, 'ended');
  assert.equal(camera.readyState, 'live');
  assert.equal(audio.readyState, 'live');
});
