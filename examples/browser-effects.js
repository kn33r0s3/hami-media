// Shared video effects helper for standalone browser examples (canvas color looks + DeepAR Web SDK).
// Keeps DeepAR SDK loading, canvas capture, track cleanup, and constraint restoration in one place.
(function (root, factory) {
  var api = factory(root);
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  }
  if (root) {
    root.HamiBrowserEffects = api;
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function (root) {
  'use strict';

  var DEEPAR_VERSION = '5.6.22';
  var DEEPAR_SCRIPT_URL = 'https://cdn.jsdelivr.net/npm/deepar@' + DEEPAR_VERSION + '/js/deepar.js';

  var FILTER_PRESETS = {
    none: { id: 'none', label: 'None', css: 'none' },
    natural: { id: 'natural', label: 'Natural glow', css: 'brightness(1.06) saturate(1.12)' },
    warm: { id: 'warm', label: 'Warm', css: 'sepia(0.16) saturate(1.12)' },
    cool: { id: 'cool', label: 'Cool', css: 'saturate(0.92) hue-rotate(12deg) contrast(1.04)' },
    vivid: { id: 'vivid', label: 'Vivid', css: 'saturate(1.28) contrast(1.06)' },
    soft: { id: 'soft', label: 'Soft', css: 'brightness(1.05) contrast(0.92) saturate(1.04)' },
    mono: { id: 'mono', label: 'Monochrome', css: 'grayscale(1)' },
    sepia: { id: 'sepia', label: 'Sepia', css: 'sepia(0.8)' },
    vintage: { id: 'vintage', label: 'Vintage', css: 'sepia(0.28) contrast(1.08) saturate(0.82)' }
  };

  var DEEPAR_EFFECTS = {
    'deepar-aviators': {
      id: 'deepar-aviators',
      label: 'Aviators (DeepAR sample)',
      url: 'https://cdn.jsdelivr.net/npm/deepar@' + DEEPAR_VERSION + '/effects/aviators'
    }
  };

  var deepARLoader = null;

  function isColorPreset(effectId) {
    return Object.prototype.hasOwnProperty.call(FILTER_PRESETS, effectId);
  }

  function isDeepAREffect(effectId) {
    return Object.prototype.hasOwnProperty.call(DEEPAR_EFFECTS, effectId);
  }

  function isValidEffect(effectId) {
    return isColorPreset(effectId) || isDeepAREffect(effectId);
  }

  function getEffectLabel(effectId) {
    if (isDeepAREffect(effectId)) return DEEPAR_EFFECTS[effectId].label;
    if (isColorPreset(effectId)) return FILTER_PRESETS[effectId].label;
    return String(effectId || 'None');
  }

  function populateEffectSelect(selectEl) {
    if (!selectEl || !selectEl.ownerDocument) return;
    var doc = selectEl.ownerDocument;
    selectEl.textContent = '';

    var noneOpt = doc.createElement('option');
    noneOpt.value = 'none';
    noneOpt.textContent = FILTER_PRESETS.none.label;
    selectEl.appendChild(noneOpt);

    var colorGroup = doc.createElement('optgroup');
    colorGroup.label = 'Quick color looks';
    Object.keys(FILTER_PRESETS).forEach(function (id) {
      if (id === 'none') return;
      var opt = doc.createElement('option');
      opt.value = id;
      opt.textContent = FILTER_PRESETS[id].label;
      colorGroup.appendChild(opt);
    });
    selectEl.appendChild(colorGroup);

    var deeparGroup = doc.createElement('optgroup');
    deeparGroup.label = 'DeepAR effects';
    Object.keys(DEEPAR_EFFECTS).forEach(function (id) {
      var opt = doc.createElement('option');
      opt.value = id;
      opt.textContent = DEEPAR_EFFECTS[id].label;
      deeparGroup.appendChild(opt);
    });
    selectEl.appendChild(deeparGroup);
  }

  function defaultLoadDeepARSDK() {
    if (root.deepar && typeof root.deepar.initialize === 'function') {
      return Promise.resolve(root.deepar);
    }
    if (deepARLoader) return deepARLoader;
    deepARLoader = new Promise(function (resolve, reject) {
      var script = root.document.createElement('script');
      script.src = DEEPAR_SCRIPT_URL;
      script.async = true;
      script.onload = function () {
        if (!root.deepar || typeof root.deepar.initialize !== 'function') {
          deepARLoader = null;
          reject(new Error('DeepAR SDK loaded without its initialize API'));
          return;
        }
        resolve(root.deepar);
      };
      script.onerror = function () {
        deepARLoader = null;
        reject(new Error('Could not load the DeepAR Web SDK from jsDelivr'));
      };
      root.document.head.appendChild(script);
    });
    return deepARLoader;
  }

  async function defaultCreateSourceVideo(stream) {
    var video = root.document.createElement('video');
    video.muted = true;
    video.playsInline = true;
    video.autoplay = true;
    video.srcObject = new root.MediaStream([stream.getVideoTracks()[0]]);
    try {
      await video.play();
      if (video.readyState < 2 || !video.videoWidth || !video.videoHeight) {
        await new Promise(function (resolve, reject) {
          var timer = root.setTimeout(function () {
            clean();
            reject(new Error('Timed out waiting for camera frames'));
          }, 5000);
          function checkReady() {
            if (video.readyState >= 2 && video.videoWidth > 0 && video.videoHeight > 0) {
              clean();
              resolve();
            }
          }
          function clean() {
            root.clearTimeout(timer);
            video.removeEventListener('loadedmetadata', checkReady);
            video.removeEventListener('loadeddata', checkReady);
          }
          video.addEventListener('loadedmetadata', checkReady);
          video.addEventListener('loadeddata', checkReady);
          checkReady();
        });
      }
      return video;
    } catch (err) {
      video.pause();
      video.srcObject = null;
      throw err;
    }
  }

  function createVideoEffectPipeline(options) {
    var opts = options || {};
    var getSourceStream = opts.getSourceStream;
    var getLicenseKey = opts.getLicenseKey || function () { return ''; };
    var isCameraMuted = opts.isCameraMuted || function () { return false; };
    var isScreenSharing = opts.isScreenSharing || function () { return false; };
    var loadDeepARSDK = opts.loadDeepARSDK || defaultLoadDeepARSDK;
    var createSourceVideo = opts.createSourceVideo || defaultCreateSourceVideo;
    var createCanvas = opts.createCanvas || function () { return root.document.createElement('canvas'); };

    var activeId = 'none';
    var filterRenderPreset = 'natural';
    var filterSourceVideo = null;
    var filterCanvas = null;
    var filterContext = null;
    var filterCaptureStream = null;
    var filterVideoTrack = null;
    var filterTimer = null;

    var deepARInstance = null;
    var deepARSourceVideo = null;
    var deepARCanvasStream = null;
    var deepARVideoTrack = null;
    var deepAREffectID = null;
    var originalCameraConstraints = null;

    function stopFilterPipeline() {
      if (filterTimer !== null) {
        root.clearTimeout(filterTimer);
        filterTimer = null;
      }
      if (filterCaptureStream) {
        filterCaptureStream.getTracks().forEach(function (track) { track.stop(); });
        filterCaptureStream = null;
      }
      if (filterSourceVideo) {
        filterSourceVideo.pause();
        filterSourceVideo.srcObject = null;
        filterSourceVideo = null;
      }
      filterCanvas = null;
      filterContext = null;
      filterVideoTrack = null;
    }

    function stopDeepARPipeline() {
      if (deepARCanvasStream) {
        deepARCanvasStream.getTracks().forEach(function (track) { track.stop(); });
        deepARCanvasStream = null;
      }
      if (deepARInstance) {
        try { deepARInstance.shutdown(); } catch (_) {}
        deepARInstance = null;
      }
      if (deepARSourceVideo) {
        deepARSourceVideo.pause();
        deepARSourceVideo.srcObject = null;
        deepARSourceVideo = null;
      }
      deepARVideoTrack = null;
      deepAREffectID = null;
    }

    async function restoreCameraConstraints() {
      if (!originalCameraConstraints) return;
      var source = typeof getSourceStream === 'function' ? getSourceStream() : null;
      var track = source && source.getVideoTracks()[0];
      if (track && track.applyConstraints) {
        await track.applyConstraints(originalCameraConstraints);
      }
      originalCameraConstraints = null;
    }

    function drawFilterFrame() {
      if (!filterContext || !filterSourceVideo || !filterCanvas) return;
      if (!isCameraMuted() && !isScreenSharing() && filterSourceVideo.readyState >= 2) {
        filterContext.filter = FILTER_PRESETS[filterRenderPreset].css;
        filterContext.drawImage(filterSourceVideo, 0, 0, filterCanvas.width, filterCanvas.height);
        filterContext.filter = 'none';
      }
      filterTimer = root.setTimeout(drawFilterFrame, 1000 / 24);
    }

    function buildOutputStream(videoTrack, sourceStream) {
      var audioTracks = sourceStream && sourceStream.getAudioTracks ? sourceStream.getAudioTracks() : [];
      if (typeof root.MediaStream === 'function') {
        return new root.MediaStream([videoTrack].concat(audioTracks));
      }
      return {
        getVideoTracks: function () { return [videoTrack]; },
        getAudioTracks: function () { return audioTracks; },
        getTracks: function () { return [videoTrack].concat(audioTracks); }
      };
    }

    async function startFilterPipeline(effectId, sourceStream) {
      if (filterVideoTrack) {
        filterRenderPreset = effectId;
        return buildOutputStream(filterVideoTrack, sourceStream);
      }
      var sourceVideo = await createSourceVideo(sourceStream);
      var captureStream = null;
      try {
        var scale = Math.min(1, 960 / (sourceVideo.videoWidth || 960));
        var canvas = createCanvas();
        if (!canvas || !canvas.captureStream) {
          throw new Error('This browser does not support live canvas video');
        }
        canvas.width = Math.max(2, Math.round((sourceVideo.videoWidth || 640) * scale));
        canvas.height = Math.max(2, Math.round((sourceVideo.videoHeight || 360) * scale));
        var context = canvas.getContext('2d', { alpha: false });
        if (!context || !('filter' in context)) {
          throw new Error('This browser does not support canvas color filters');
        }
        captureStream = canvas.captureStream(24);
        var videoTrack = captureStream.getVideoTracks()[0];
        if (!videoTrack) throw new Error('Could not create filtered video track');

        filterRenderPreset = effectId;
        filterSourceVideo = sourceVideo;
        filterCanvas = canvas;
        filterContext = context;
        filterCaptureStream = captureStream;
        filterVideoTrack = videoTrack;
        drawFilterFrame();
        return buildOutputStream(videoTrack, sourceStream);
      } catch (err) {
        if (captureStream) captureStream.getTracks().forEach(function (track) { track.stop(); });
        sourceVideo.pause();
        sourceVideo.srcObject = null;
        throw err;
      }
    }

    async function startDeepARPipeline(effectId, sourceStream) {
      var effect = DEEPAR_EFFECTS[effectId];
      if (!effect) throw new Error('Unknown DeepAR effect');
      var licenseKey = String(getLicenseKey() || '').trim();
      if (!licenseKey) {
        throw new Error('Enter a DeepAR Web license key before selecting this effect');
      }
      if (deepARInstance) {
        if (deepAREffectID !== effectId) {
          await deepARInstance.switchEffect(effect.url);
          deepAREffectID = effectId;
        }
        return buildOutputStream(deepARVideoTrack, sourceStream);
      }

      var cameraTrack = sourceStream.getVideoTracks()[0];
      if (!originalCameraConstraints && cameraTrack.getConstraints) {
        originalCameraConstraints = cameraTrack.getConstraints();
      }
      if (cameraTrack.applyConstraints) {
        await cameraTrack.applyConstraints({
          width: { ideal: 640 },
          height: { ideal: 360 },
          frameRate: { ideal: 24 }
        });
      }

      var sourceVideo = null;
      var engine = null;
      var captureStream = null;
      try {
        var sdk = await loadDeepARSDK();
        sourceVideo = await createSourceVideo(sourceStream);
        var canvas = createCanvas();
        canvas.width = 1280;
        canvas.height = 720;
        engine = await sdk.initialize({
          licenseKey: licenseKey,
          canvas: canvas,
          effect: effect.url,
          additionalOptions: {
            cameraConfig: { disableDefaultCamera: true }
          }
        });
        engine.setVideoElement(sourceVideo, true);
        var outputCanvas = engine.getCanvas ? engine.getCanvas() : canvas;
        if (!outputCanvas || !outputCanvas.captureStream) {
          throw new Error('DeepAR did not provide a capturable canvas');
        }
        captureStream = outputCanvas.captureStream(24);
        var videoTrack = captureStream.getVideoTracks()[0];
        if (!videoTrack) throw new Error('DeepAR did not produce a video track');

        deepARInstance = engine;
        deepARSourceVideo = sourceVideo;
        deepARCanvasStream = captureStream;
        deepARVideoTrack = videoTrack;
        deepAREffectID = effectId;
        return buildOutputStream(videoTrack, sourceStream);
      } catch (err) {
        if (captureStream) captureStream.getTracks().forEach(function (track) { track.stop(); });
        if (engine) {
          try { engine.shutdown(); } catch (_) {}
        }
        if (sourceVideo) {
          sourceVideo.pause();
          sourceVideo.srcObject = null;
        }
        await restoreCameraConstraints();
        throw err;
      }
    }

    async function apply(effectId) {
      if (!isValidEffect(effectId)) {
        throw new Error('Unknown video effect: ' + effectId);
      }
      var sourceStream = typeof getSourceStream === 'function' ? getSourceStream() : null;
      if (!sourceStream || !sourceStream.getVideoTracks || !sourceStream.getVideoTracks().length) {
        throw new Error('Camera video is not available');
      }

      if (effectId === 'none') {
        await restoreCameraConstraints();
        stopFilterPipeline();
        stopDeepARPipeline();
        activeId = 'none';
        var rawTrack = sourceStream.getVideoTracks()[0];
        return { effectId: 'none', stream: sourceStream, previewStream: sourceStream, videoTrack: rawTrack };
      }

      if (isDeepAREffect(effectId)) {
        var deeparStream = await startDeepARPipeline(effectId, sourceStream);
        stopFilterPipeline();
        activeId = effectId;
        return { effectId: effectId, stream: deeparStream, previewStream: deepARCanvasStream, videoTrack: deepARVideoTrack };
      }

      var filteredStream = await startFilterPipeline(effectId, sourceStream);
      await restoreCameraConstraints();
      stopDeepARPipeline();
      activeId = effectId;
      return { effectId: effectId, stream: filteredStream, previewStream: filteredStream, videoTrack: filterVideoTrack };
    }

    async function stop() {
      stopFilterPipeline();
      stopDeepARPipeline();
      await restoreCameraConstraints();
      activeId = 'none';
    }

    function setPaused(paused) {
      if (deepARInstance && typeof deepARInstance.setPaused === 'function') {
        deepARInstance.setPaused(Boolean(paused));
      }
    }

    function getActivePreviewStream() {
      if (deepARCanvasStream) return deepARCanvasStream;
      if (filterCaptureStream) return filterCaptureStream;
      return typeof getSourceStream === 'function' ? getSourceStream() : null;
    }

    return {
      apply: apply,
      stop: stop,
      setPaused: setPaused,
      getActivePreviewStream: getActivePreviewStream,
      getActiveEffectId: function () { return activeId; },
      hasActiveFilterPipeline: function () { return Boolean(filterVideoTrack); },
      hasActiveDeepAR: function () { return Boolean(deepARInstance); }
    };
  }

  return {
    DEEPAR_VERSION: DEEPAR_VERSION,
    DEEPAR_SCRIPT_URL: DEEPAR_SCRIPT_URL,
    FILTER_PRESETS: FILTER_PRESETS,
    DEEPAR_EFFECTS: DEEPAR_EFFECTS,
    isColorPreset: isColorPreset,
    isDeepAREffect: isDeepAREffect,
    isValidEffect: isValidEffect,
    getEffectLabel: getEffectLabel,
    populateEffectSelect: populateEffectSelect,
    createVideoEffectPipeline: createVideoEffectPipeline
  };
});
