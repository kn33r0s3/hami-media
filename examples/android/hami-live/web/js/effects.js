// Studio video effects: local color looks (canvas) and on-demand DeepAR Web SDK.
// Unavailable DeepAR catalog entries are marked explicitly and never faked.

export const DEEPAR_VERSION = '5.6.22';
export const DEEPAR_SCRIPT_URL = `https://cdn.jsdelivr.net/npm/deepar@${DEEPAR_VERSION}/js/deepar.js`;

export const COLOR_LOOKS = {
  none: { id: 'none', label: 'No filter', css: '', available: true },
  natural: { id: 'natural', label: 'Natural glow', css: 'brightness(1.06) saturate(1.12)', available: true },
  warm: { id: 'warm', label: 'Warm', css: 'sepia(0.18) saturate(1.22) brightness(1.03)', available: true },
  cool: { id: 'cool', label: 'Cool', css: 'saturate(0.92) hue-rotate(12deg) contrast(1.04)', available: true },
  vivid: { id: 'vivid', label: 'Vivid', css: 'saturate(1.28) contrast(1.06)', available: true },
  soft: { id: 'soft', label: 'Soft', css: 'brightness(1.05) contrast(0.92) saturate(1.04)', available: true },
  mono: { id: 'mono', label: 'Monochrome', css: 'grayscale(1)', available: true },
  sepia: { id: 'sepia', label: 'Sepia', css: 'sepia(0.8)', available: true },
  vintage: { id: 'vintage', label: 'Vintage', css: 'sepia(0.28) contrast(1.08) saturate(0.82)', available: true }
};

export const DEEPAR_EFFECTS = {
  'deepar-aviators': {
    id: 'deepar-aviators',
    label: 'Aviators (DeepAR sample)',
    url: `https://cdn.jsdelivr.net/npm/deepar@${DEEPAR_VERSION}/effects/aviators`,
    available: true
  },
  'natural-glow': { id: 'natural-glow', label: 'Natural Glow (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'soft-glam': { id: 'soft-glam', label: 'Soft Glam Makeup (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'sunglasses-try-on': { id: 'sunglasses-try-on', label: 'Sunglasses Try-On (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'eyewear-try-on': { id: 'eyewear-try-on', label: 'Everyday Eyewear Try-On (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'jewelry-try-on': { id: 'jewelry-try-on', label: 'Jewelry Try-On (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'festival-glitter': { id: 'festival-glitter', label: 'Festival Glitter (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'seasonal-festive': { id: 'seasonal-festive', label: 'Seasonal Festive (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'face-paint': { id: 'face-paint', label: 'Face Paint (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'party-confetti': { id: 'party-confetti', label: 'Party Confetti (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'animal-ears': { id: 'animal-ears', label: 'Animal Ears (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'fantasy-crown': { id: 'fantasy-crown', label: 'Fantasy Crown (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'retro-film': { id: 'retro-film', label: 'Retro Film Look (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'cartoon-style': { id: 'cartoon-style', label: 'Cartoon Style (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'background-scene': { id: 'background-scene', label: 'Background Scene (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'sports-fan': { id: 'sports-fan', label: 'Sports Fan (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' },
  'brand-try-on': { id: 'brand-try-on', label: 'Branded Product Try-On (unavailable: licensed effect asset not supplied)', url: null, available: false, reason: 'Licensed .deepar effect asset not supplied' }
};

export function isDeepAREffect(effectId) {
  return Object.prototype.hasOwnProperty.call(DEEPAR_EFFECTS, effectId);
}

export function getEffectDescriptor(effectId) {
  if (isDeepAREffect(effectId)) return DEEPAR_EFFECTS[effectId];
  return COLOR_LOOKS[effectId] || null;
}

let deeparLoader = null;

function defaultLoadDeepARSDK() {
  if (globalThis.deepar && typeof globalThis.deepar.initialize === 'function') {
    return Promise.resolve(globalThis.deepar);
  }
  if (deeparLoader) return deeparLoader;
  deeparLoader = new Promise((resolve, reject) => {
    const script = document.createElement('script');
    script.src = DEEPAR_SCRIPT_URL;
    script.async = true;
    script.onload = () => {
      if (!globalThis.deepar || typeof globalThis.deepar.initialize !== 'function') {
        deeparLoader = null;
        reject(new Error('DeepAR SDK loaded without its initialize API.'));
        return;
      }
      resolve(globalThis.deepar);
    };
    script.onerror = () => {
      deeparLoader = null;
      reject(new Error('Could not load the DeepAR Web SDK from jsDelivr.'));
    };
    document.head.appendChild(script);
  });
  return deeparLoader;
}

async function defaultCreateVideo(stream) {
  const video = document.createElement('video');
  video.muted = true;
  video.playsInline = true;
  video.autoplay = true;
  video.srcObject = stream;
  try {
    await video.play();
  } catch (error) {
    video.pause();
    video.srcObject = null;
    throw error;
  }
  return video;
}

export class EffectPipeline {
  #loadSDK;
  #createCanvas;
  #createVideo;
  #raf;
  #cancelRaf;
  #currentId = 'none';
  #deepar = null;
  #sourceVideo = null;
  #canvasStream = null;
  #videoTrack = null;
  #inputTrack = null;
  #frameHandle = null;

  constructor({
    loadSDK = defaultLoadDeepARSDK,
    createCanvas = () => document.createElement('canvas'),
    createVideo = defaultCreateVideo,
    requestFrame = fn => globalThis.requestAnimationFrame(fn),
    cancelFrame = id => globalThis.cancelAnimationFrame(id)
  } = {}) {
    this.#loadSDK = loadSDK;
    this.#createCanvas = createCanvas;
    this.#createVideo = createVideo;
    this.#raf = requestFrame;
    this.#cancelRaf = cancelFrame;
  }

  get currentId() {
    return this.#currentId;
  }

  get activeTrack() {
    return this.#videoTrack;
  }

  async apply(effectId, sourceStream, { licenseKey = '' } = {}) {
    const descriptor = getEffectDescriptor(effectId);
    if (!descriptor) throw new Error('Unknown video effect.');
    if (!descriptor.available) {
      throw new Error(descriptor.reason || 'This effect is unavailable.');
    }
    if (effectId === 'none') {
      this.stop();
      this.#currentId = 'none';
      return { effectId: 'none', videoTrack: null };
    }
    if (!sourceStream || !sourceStream.getVideoTracks().length) {
      throw new Error('Turn on your camera before selecting an effect.');
    }
    if (isDeepAREffect(effectId)) {
      return this.#applyDeepAR(descriptor, sourceStream, String(licenseKey || '').trim());
    }
    return this.#applyColorLook(descriptor, sourceStream);
  }

  async #applyDeepAR(descriptor, sourceStream, licenseKey) {
    if (!licenseKey) {
      throw new Error('Enter a DeepAR Web license key for this domain before selecting a DeepAR effect.');
    }
    const inputTrack = sourceStream.getVideoTracks()[0];
    if (this.#deepar && this.#videoTrack && this.#inputTrack === inputTrack) {
      if (this.#currentId !== descriptor.id) {
        await this.#deepar.switchEffect(descriptor.url);
        this.#currentId = descriptor.id;
      }
      return { effectId: descriptor.id, videoTrack: this.#videoTrack };
    }

    const videoOnly = new MediaStream([inputTrack]);
    let sourceVideo = null;
    let engine = null;
    let captureStream = null;
    try {
      const sdk = await this.#loadSDK();
      sourceVideo = await this.#createVideo(videoOnly);
      const canvas = this.#createCanvas();
      canvas.width = 1280;
      canvas.height = 720;
      engine = await sdk.initialize({
        licenseKey,
        canvas,
        effect: descriptor.url,
        additionalOptions: { cameraConfig: { disableDefaultCamera: true } }
      });
      engine.setVideoElement(sourceVideo, true);
      const outputCanvas = engine.getCanvas?.() || canvas;
      if (!outputCanvas?.captureStream) {
        throw new Error('DeepAR did not provide a capturable canvas.');
      }
      captureStream = outputCanvas.captureStream(24);
      const videoTrack = captureStream.getVideoTracks()[0];
      if (!videoTrack) throw new Error('DeepAR did not produce a video track.');

      this.#dispose();
      this.#deepar = engine;
      this.#sourceVideo = sourceVideo;
      this.#canvasStream = captureStream;
      this.#videoTrack = videoTrack;
      this.#inputTrack = inputTrack;
      this.#currentId = descriptor.id;
      return { effectId: descriptor.id, videoTrack };
    } catch (error) {
      captureStream?.getTracks().forEach(track => track.stop());
      try { engine?.shutdown?.(); } catch {}
      if (sourceVideo) {
        sourceVideo.pause?.();
        sourceVideo.srcObject = null;
      }
      throw error;
    }
  }

  async #applyColorLook(descriptor, sourceStream) {
    const rawTrack = sourceStream.getVideoTracks()[0];
    const settings = rawTrack.getSettings?.() || {};
    const canvas = this.#createCanvas();
    canvas.width = settings.width || 1280;
    canvas.height = settings.height || 720;
    const context = canvas.getContext('2d');
    if (!context || !canvas.captureStream || !('filter' in context)) {
      throw new Error('This browser cannot render live canvas video looks.');
    }
    const sourceVideo = await this.#createVideo(new MediaStream([rawTrack]));
    let captureStream = null;
    try {
      captureStream = canvas.captureStream(24);
      const videoTrack = captureStream.getVideoTracks()[0];
      if (!videoTrack) throw new Error('Could not create processed video track for look.');

      this.#dispose();
      this.#sourceVideo = sourceVideo;
      this.#canvasStream = captureStream;
      this.#videoTrack = videoTrack;
      this.#inputTrack = rawTrack;
      this.#currentId = descriptor.id;

      const draw = () => {
        if (this.#currentId !== descriptor.id || this.#sourceVideo !== sourceVideo) return;
        if (sourceVideo.readyState >= 2 && sourceVideo.videoWidth > 0 && sourceVideo.videoHeight > 0) {
          try {
            context.filter = descriptor.css || 'none';
            context.drawImage(sourceVideo, 0, 0, canvas.width, canvas.height);
          } catch { /* wait for the next camera frame */ }
        }
        this.#frameHandle = this.#raf(draw);
      };
      this.#frameHandle = this.#raf(draw);
      return { effectId: descriptor.id, videoTrack };
    } catch (error) {
      captureStream?.getTracks().forEach(track => track.stop());
      sourceVideo.pause?.();
      sourceVideo.srcObject = null;
      throw error;
    }
  }

  #dispose() {
    if (this.#frameHandle !== null) {
      try { this.#cancelRaf(this.#frameHandle); } catch {}
      this.#frameHandle = null;
    }
    if (this.#canvasStream) {
      this.#canvasStream.getTracks().forEach(track => track.stop());
      this.#canvasStream = null;
    }
    if (this.#deepar) {
      try { this.#deepar.shutdown?.(); } catch {}
      this.#deepar = null;
    }
    if (this.#sourceVideo) {
      this.#sourceVideo.pause?.();
      this.#sourceVideo.srcObject = null;
      this.#sourceVideo = null;
    }
    this.#videoTrack = null;
    this.#inputTrack = null;
  }

  stop() {
    this.#dispose();
    this.#currentId = 'none';
  }
}
