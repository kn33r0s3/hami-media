'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const effects = require('./browser-effects.js');

function makeFakeTrack(kind = 'video') {
  const constraintsApplied = [];
  return {
    kind,
    stopped: false,
    stop() { this.stopped = true; },
    getConstraints() { return { width: 1280, height: 720 }; },
    async applyConstraints(c) { constraintsApplied.push(c); },
    constraintsApplied
  };
}

function makeFakeStream(videoTrack, audioTrack) {
  const v = videoTrack ? [videoTrack] : [];
  const a = audioTrack ? [audioTrack] : [];
  return {
    getVideoTracks: () => v,
    getAudioTracks: () => a,
    getTracks: () => v.concat(a)
  };
}

test('effect descriptors classify color presets and DeepAR effects', () => {
  assert.equal(effects.isColorPreset('natural'), true);
  assert.equal(effects.isDeepAREffect('deepar-aviators'), true);
  assert.equal(effects.isValidEffect('none'), true);
  assert.equal(effects.isValidEffect('nonexistent'), false);
  assert.equal(effects.getEffectLabel('deepar-aviators'), 'Aviators (DeepAR sample)');
  assert.equal(effects.getEffectLabel('warm'), 'Warm');
});

test('DeepAR effect requires a license key and restores camera constraints on stop', async () => {
  const rawVideo = makeFakeTrack('video');
  const rawAudio = makeFakeTrack('audio');
  const sourceStream = makeFakeStream(rawVideo, rawAudio);
  let licenseKey = '';
  let initialized = null;
  let shutdownCalled = false;
  let pausedStates = [];
  const outputTrack = makeFakeTrack('video');

  const pipeline = effects.createVideoEffectPipeline({
    getSourceStream: () => sourceStream,
    getLicenseKey: () => licenseKey,
    loadDeepARSDK: async () => ({
      async initialize(cfg) {
        initialized = cfg;
        return {
          setVideoElement() {},
          getCanvas: () => ({
            captureStream: () => makeFakeStream(outputTrack)
          }),
          setPaused(v) { pausedStates.push(v); },
          shutdown() { shutdownCalled = true; }
        };
      }
    }),
    createSourceVideo: async () => ({ videoWidth: 640, videoHeight: 360, readyState: 2, pause() {}, srcObject: null }),
    createCanvas: () => ({ width: 0, height: 0 })
  });

  await assert.rejects(
    () => pipeline.apply('deepar-aviators'),
    /Enter a DeepAR Web license key/
  );

  licenseKey = 'test-domain-key';
  const result = await pipeline.apply('deepar-aviators');
  assert.equal(result.effectId, 'deepar-aviators');
  assert.equal(result.videoTrack, outputTrack);
  assert.equal(initialized.licenseKey, 'test-domain-key');
  assert.equal(rawVideo.constraintsApplied.length, 1);

  pipeline.setPaused(true);
  pipeline.setPaused(false);
  assert.deepEqual(pausedStates, [true, false]);

  await pipeline.stop();
  assert.equal(shutdownCalled, true);
  assert.equal(outputTrack.stopped, true);
  assert.equal(rawVideo.constraintsApplied.length, 2);
  assert.deepEqual(rawVideo.constraintsApplied[1], { width: 1280, height: 720 });
});

test('canvas color filter pipeline creates, switches, and stops processed video track', async () => {
  const rawVideo = makeFakeTrack('video');
  const sourceStream = makeFakeStream(rawVideo, makeFakeTrack('audio'));
  const filteredTrack = makeFakeTrack('video');

  const pipeline = effects.createVideoEffectPipeline({
    getSourceStream: () => sourceStream,
    createSourceVideo: async () => ({ videoWidth: 1280, videoHeight: 720, readyState: 2, pause() {}, srcObject: null }),
    createCanvas: () => ({
      width: 0,
      height: 0,
      getContext: () => ({ filter: 'none', drawImage() {} }),
      captureStream: () => makeFakeStream(filteredTrack)
    })
  });

  const warm = await pipeline.apply('warm');
  assert.equal(warm.effectId, 'warm');
  assert.equal(warm.videoTrack, filteredTrack);
  assert.equal(pipeline.hasActiveFilterPipeline(), true);

  const mono = await pipeline.apply('mono');
  assert.equal(mono.effectId, 'mono');
  assert.equal(mono.videoTrack, filteredTrack);

  const cleared = await pipeline.apply('none');
  assert.equal(cleared.effectId, 'none');
  assert.equal(cleared.videoTrack, rawVideo);
  assert.equal(filteredTrack.stopped, true);
  assert.equal(pipeline.hasActiveFilterPipeline(), false);
});
