// One person on stage: camera, microphone, and the connection that sends them.
// It says "live" only while the server really receives something.

const CHECK = 2000;
const CHECK_SOON = 200; // as long as the person waits to be live
const SILENT = 6000; // nothing sent for so long: there is a problem
const STUCK = 12000; // and for so long: connect again
const RESTART = [2000, 5000, 10000, 20000, 30000];
const TURN = 1500; // longest wait until the camera has turned its picture
const SOUND = { echoCancellation: true, noiseSuppression: true, autoGainControl: true };

export const QUALITIES = {
  high: { long: 1280, short: 720, label: 'High (720p)' },
  medium: { long: 960, short: 540, label: 'Medium (540p)' },
  low: { long: 640, short: 360, label: 'Low (360p, saves data)' }
};

const CLOSED = new Error('closed');
const AWAY = 'Back in a moment';
// With many hosts each picture is shown small, and every viewer loads all of them.
const SIZES = ['low', 'medium', 'high'];
const largest = hosts => hosts > 4 ? 'low' : hosts > 2 ? 'medium' : 'high';

const FINAL = ['NOT_ON_STAGE', 'NOT_LIVE', 'ROOM_NOT_FOUND', 'REMOVED_FROM_ROOM', 'STUDIO_REPLACED', 'ACCOUNT_SUSPENDED', 'SESSION_REQUIRED', 'AUTH_ERROR', 'INVALID_CONFIG', 'UNSUPPORTED_PLATFORM'];
const MAX_INITIAL_ATTEMPTS = 5;

// What a person can do about it.
export function deviceProblem(error, kind) {
  const what = kind === 'camera' ? 'camera' : 'microphone';
  if (error?.name === 'NotAllowedError' || error?.name === 'SecurityError') return { code: 'DENIED', message: 'Hami Live may not use your ' + what + '. Please allow it in the settings and try again.' };
  if (error?.name === 'NotFoundError' || error?.name === 'OverconstrainedError') return { code: 'MISSING', message: 'No ' + what + ' was found.' };
  if (error?.name === 'NotReadableError' || error?.name === 'AbortError') return { code: 'BUSY', message: 'Another app is using your ' + what + '. Please close it and try again.' };
  return { code: 'UNSUPPORTED', message: 'This browser cannot use your ' + what + '.' };
}

// States: off, preview, starting, live, paused, reconnecting, failed, ended.
export class Publisher {
  #HamiClient;
  #devices;
  #getToken;
  #makeCard;
  #onChange;
  #client = null;
  #access = null;
  #card = null; // the picture that is sent while the camera is off
  #outgoing = null; // the stream that the SDK sends
  #processedTrack = null; // optional processed video track (e.g. DeepAR or color look)
  #options = {};
  #before = 'preview'; // the state before the app went to the background
  #timer = null;
  #restart = null;
  #restarts = 0;
  #sent = { bytes: 0, at: 0, frames: 0 };
  #worked = false;
  #working = Promise.resolve(); // camera changes wait for each other
  #turned = false; // this camera swaps width and height
  #closed = false; // it is over: nothing may open a device any more
  #attempt = 0; // grows with each connection that is begun; an older one gives up
  #stale = false; // the connection could not take the new picture
  #visit = 0; // grows when the devices are closed; what was opened for an earlier visit is stopped

  #allowed;

  // devices: navigator.mediaDevices. allowed(kind) resolves to true if the
  // person has already allowed this device. makeCard(text): { track, stop() },
  // a picture for viewers without a camera image.
  constructor({ HamiClient, devices, allowed = async () => false, getToken, makeCard, onChange }) {
    this.#HamiClient = HamiClient;
    this.#devices = devices;
    this.#allowed = allowed;
    this.#getToken = getToken;
    this.#makeCard = makeCard;
    this.#onChange = onChange;
    this.state = 'off';
    this.message = '';
    this.stream = new MediaStream(); // for the own preview
    this.camera = { on: false, wanted: true, problem: null, id: '', facing: 'user' };
    this.microphone = { on: false, wanted: true, problem: null };
    this.quality = 'high';
    this.hosts = 1;
    this.upright = true;
    this.stats = null;
  }

  get isOnAir() {
    return Boolean(this.#client);
  }

  // Will it connect again by itself?
  get isTrying() {
    return this.#timer !== null;
  }

  #changed() {
    this.#onChange?.();
  }

  #set(state, message = '') {
    if (this.state === state && this.message === message) return;
    this.state = state;
    this.message = message;
    this.#changed();
  }

  // --- camera and microphone --------------------------------------------------

  async open({ quality = this.quality, upright = this.upright, cameraId = '', facing = this.camera.facing } = {}) {
    this.#closed = false;
    Object.assign(this, { quality, upright });
    Object.assign(this.camera, { id: cameraId, facing });
    if (!this.#devices?.getUserMedia) {
      this.camera.problem = this.microphone.problem = deviceProblem(null, 'camera');
      return this.#changed();
    }
    // One question for both. If that fails, find out which of them works.
    try {
      const both = await this.#ask({ audio: SOUND, video: this.#wish() });
      this.#useMicrophone(both.getAudioTracks()[0]);
      await this.#useCamera(both.getVideoTracks()[0]);
    } catch (error) {
      if (error === CLOSED) return;
      if (deviceProblem(error, 'camera').code === 'DENIED') {
        // One refusal refuses both. Do not ask again; open what is allowed.
        if (await this.#allowed('microphone')) await this.#openMicrophone();
        else this.microphone.problem = deviceProblem(error, 'microphone');
        if (await this.#allowed('camera')) await this.#openCamera();
        else this.camera.problem = deviceProblem(error, 'camera');
      } else {
        await this.#openMicrophone();
        await this.#openCamera();
      }
    }
    if (this.state === 'off') this.#set('preview');
    this.#changed();
  }

  // The person may leave while the browser is still asking or opening.
  async #ask(constraints) {
    if (this.#closed) throw CLOSED;
    const visit = this.#visit;
    const stream = await this.#devices.getUserMedia(constraints);
    if (visit === this.#visit) return stream;
    for (const track of stream.getTracks()) track.stop();
    throw CLOSED;
  }

  #wish(turned = false) {
    const { long, short } = QUALITIES[SIZES[Math.min(SIZES.indexOf(this.quality), SIZES.indexOf(largest(this.hosts)))]];
    const [width, height] = this.upright !== turned ? [short, long] : [long, short];
    const { id, facing } = this.camera;
    return { width: { ideal: width }, height: { ideal: height }, frameRate: { ideal: 30, max: 30 }, ...(id ? { deviceId: { exact: id } } : { facingMode: facing }) };
  }

  async #openCamera() {
    try {
      await this.#useCamera((await this.#ask({ video: this.#wish() })).getVideoTracks()[0]);
    } catch (error) {
      if (error === CLOSED) return;
      this.camera.on = false;
      this.camera.problem = deviceProblem(error, 'camera');
    }
  }

  async #openMicrophone() {
    try {
      this.#useMicrophone((await this.#ask({ audio: SOUND })).getAudioTracks()[0]);
    } catch (error) {
      if (error === CLOSED) return;
      this.microphone.on = false;
      this.microphone.problem = deviceProblem(error, 'microphone');
    }
  }

  async #useCamera(track) {
    // An upright phone turns the picture by itself, and then the sizes that were
    // asked for are the wrong way round.
    const visit = this.#visit;
    const lies = () => {
      const { width, height } = track.getSettings?.() || {};
      return Boolean(width && height && width !== height && (height > width) !== this.upright);
    };
    if (lies()) {
      await track.applyConstraints(this.#wish(true)).catch(() => {});
      // The settings follow a little later than the picture.
      for (let waited = 0; lies() && waited < TURN; waited += 50) await new Promise(resolve => setTimeout(resolve, 50));
      this.#turned = !lies();
      if (!this.#turned) await track.applyConstraints(this.#wish()).catch(() => {});
    }
    if (visit !== this.#visit) {
      track.stop();
      throw CLOSED;
    }
    this.#dropCamera();
    track.onended = () => this.#lost(track);
    this.stream.addTrack(track);
    Object.assign(this.camera, { on: true, problem: null, facing: track.getSettings?.().facingMode || this.camera.facing });
    if (this.camera.id) this.camera.id = track.getSettings?.().deviceId || this.camera.id;
    await this.#show(track);
  }

  #useMicrophone(track) {
    const old = this.stream.getAudioTracks()[0];
    if (old) {
      this.stream.removeTrack(old);
      old.onended = null;
      old.stop();
    }
    track.enabled = this.microphone.wanted;
    track.onended = () => this.#lost(track);
    this.stream.addTrack(track);
    Object.assign(this.microphone, { on: true, problem: null });
    if (this.#client) this.#sendMicrophone(track);
  }

  // The SDK has no call for this. When it reconnects, it takes the tracks from
  // the outgoing stream again. Without a microphone until now, connect anew.
  #sendMicrophone(track) {
    const sender = this.#client.publishPC?.getSenders().find(item => item.track?.kind === 'audio');
    if (!sender) return void this.#connect();
    for (const old of this.#outgoing.getAudioTracks()) this.#outgoing.removeTrack(old);
    this.#outgoing.addTrack(track);
    sender.replaceTrack(track).catch(() => {});
  }

  #dropCamera() {
    for (const track of this.stream.getVideoTracks()) {
      track.onended = null;
      this.stream.removeTrack(track);
      track.stop();
    }
    this.camera.on = false;
  }

  // A device was unplugged, or the permission was taken away.
  #lost(track) {
    if (!this.stream.getTracks().includes(track)) return;
    const device = track.kind === 'video' ? this.camera : this.microphone;
    device.problem = { code: 'LOST', message: 'Your ' + (track.kind === 'video' ? 'camera' : 'microphone') + ' was disconnected.' };
    device.on = false;
    this.stream.removeTrack(track);
    if (track.kind === 'video') this.#queue(() => this.#show(null));
    this.#changed();
  }

  // Sends this camera track, or else a card with the person's name.
  async #show(track, text) {
    if (!this.#client) return;
    let next = track;
    const old = this.#card;
    this.#card = null;
    if (!next) {
      this.#card = this.#makeCard(text);
      next = this.#card.track;
    }
    try {
      await this.#client.replaceVideoTrack(next);
    } catch {
      // There is no connection just now. The SDK would come back with the old
      // picture, perhaps with a camera that was turned off: connect anew instead.
      this.#stale = true;
    }
    old?.stop();
  }

  #queue(work) {
    const result = this.#working.then(work).finally(() => {
      const stale = this.#stale;
      this.#stale = false;
      if (stale && this.#client) this.#connect();
    });
    this.#working = result.catch(() => {});
    return result.finally(() => this.#changed());
  }

  setMicrophone(on) {
    this.microphone.wanted = on;
    const track = this.stream.getAudioTracks()[0];
    if (track) track.enabled = on;
    this.#client?.muteAudio(!on);
    this.#changed();
    return on && !track ? this.#queue(() => this.#openMicrophone()) : Promise.resolve();
  }

  // Off means off: the camera is released, not only hidden.
  setCamera(on) {
    this.camera.wanted = on;
    this.#changed();
    return this.#queue(async () => {
      if (on === this.camera.on) return;
      if (on) return this.#openCamera();
      await this.#show(null);
      this.#dropCamera();
    });
  }

  // Many phones cannot open two cameras at once, so the old one closes first.
  useCamera({ id = '', facing = this.camera.facing } = {}) {
    return this.#queue(async () => {
      Object.assign(this.camera, { id, facing });
      if (!this.camera.on) return;
      this.#dropCamera();
      await this.#openCamera();
      if (!this.camera.on) await this.#show(null);
    });
  }

  flip() {
    return this.useCamera({ facing: this.camera.facing === 'environment' ? 'user' : 'environment' });
  }

  setPicture({ quality = this.quality, upright = this.upright }) {
    Object.assign(this, { quality, upright });
    return this.useCamera({ id: this.camera.id });
  }

  // How many hosts are on stage. Changes the size without closing the camera.
  shareStage(hosts) {
    const before = largest(this.hosts);
    this.hosts = hosts;
    if (largest(hosts) === before || !this.camera.on) return Promise.resolve();
    return this.#queue(async () => {
      const track = this.stream.getVideoTracks()[0];
      const { width, height } = track?.getSettings?.() || {};
      // Ask in the way that gave the present picture: some phones turn it.
      if (track) await track.applyConstraints(this.#wish(this.#turned && width !== height)).catch(() => {});
    });
  }

  async cameras() {
    const devices = await this.#devices?.enumerateDevices?.().catch(() => []) || [];
    return devices.filter(device => device.kind === 'videoinput').map((device, index) => ({ id: device.deviceId, label: device.label || 'Camera ' + (index + 1) }));
  }

  // --- on air ------------------------------------------------------------------

  // options: more settings for HamiClient, for example simulcast.
  async start(options = {}) {
    this.#options = options;
    this.#set('starting');
    this.#restarts = 0;
    this.#look();
    await this.#connect();
  }

  #look() {
    clearTimeout(this.#timer);
    this.#timer = setTimeout(() => this.#check().finally(() => { if (this.#timer !== null) this.#look(); }), this.state === 'live' ? CHECK : CHECK_SOON);
  }

  async #connect() {
    clearTimeout(this.#restart);
    const attempt = ++this.#attempt;
    await this.#leave();
    if (attempt !== this.#attempt || this.state === 'ended' || this.state === 'off') return;
    try {
      const access = await this.#getToken();
      if (attempt !== this.#attempt) return;
      this.#access = access;
      const client = this.#client = new this.#HamiClient({
        serverUrl: access.serverUrl,
        token: access.token,
        room: access.room,
        publisherID: access.participantId,
        viewerID: access.participantId,
        displayName: access.displayName || '',
        autoReconnect: true,
        ...this.#options,
        // Without sound nothing would be sent, and nothing would prove that this works.
        pauseUnwatched: Boolean(this.#options.pauseUnwatched && this.stream.getAudioTracks().length),
        tokenProvider: async () => {
          try { return (await this.#getToken()).token; } catch (error) {
            if (this.#client === client && FINAL.includes(error.code)) this.stop('failed', error.message);
            throw error;
          }
        },
        onError: error => { if (this.#client === client) this.#sdkError(error); }
      });
      const outgoing = this.#outgoing = new MediaStream(this.stream.getAudioTracks());
      const track = this.#processedTrack || this.stream.getVideoTracks()[0];
      if (!track) this.#card = this.#makeCard(this.state === 'paused' ? AWAY : undefined);
      outgoing.addTrack(track || this.#card.track);
      client.muteAudio(!this.microphone.wanted);
      this.#sent = { bytes: 0, at: 0, since: performance.now(), frames: 0 };
      await client.publish(outgoing);
      if (this.#client !== client) return;
      client.connectEvents();
    } catch (error) {
      if (attempt === this.#attempt) this.#failed(error);
    }
  }

  // Swaps the outgoing video track (for example a DeepAR or color-look canvas track)
  // while keeping the original microphone audio track intact. Passing null restores
  // the raw camera track (or the name card if the camera is off).
  async setProcessedVideoTrack(track) {
    this.#processedTrack = track || null;
    if (this.state === 'paused' || !this.#client) return;
    const next = this.#processedTrack || this.stream.getVideoTracks()[0];
    if (next) return this.#show(next);
    return this.#show(null);
  }

  // The server's limits, in words. The SDK passes on the answer's status.
  #reason(error) {
    if (/ 503 /.test(error?.message || '')) return 'No more hosts can join right now. Trying again…';
    if (error?.code === 'CONNECTION_FAILED' || error?.code === 'RECONNECT_FAILED') {
      return 'This network does not let live video through. Another Wi-Fi or mobile data may work.';
    }
    if (error?.code === 'NETWORK_ERROR' || error?.code === 'REQUEST_TIMEOUT') {
      return 'Cannot reach the media server right now. Check your connection and try again.';
    }
    if (error?.code === 'SERVER_ERROR' || error?.code === 'SDP_ERROR') {
      return error.message || 'The media server could not start this broadcast.';
    }
    return (error?.name === 'Error' || error?.name === 'HamiError') && error.message
      ? error.message
      : 'The broadcast could not be started. Trying again…';
  }

  #sdkError(error) {
    if (error?.code === 'CONNECTION_FAILED' && !this.#worked) {
      this.#set('failed', 'This network does not let live video through. Another Wi-Fi or mobile data may work.');
    } else if (['RECONNECT_FAILED', 'AUTH_ERROR', 'UNSUPPORTED_PLATFORM', 'INVALID_CONFIG'].includes(error?.code) && !this.#client?.publishPC) {
      this.#failed(error);
    }
  }

  #failed(error) {
    if (['ended', 'off', 'paused'].includes(this.state)) return;
    if (FINAL.includes(error?.code)) return this.stop('failed', this.#reason(error));
    if (!this.#worked && this.#restarts >= MAX_INITIAL_ATTEMPTS) {
      clearTimeout(this.#restart);
      this.#restart = null;
      return this.#set('failed', this.#reason(error));
    }
    const delay = error?.code === 'STUCK' && !this.#restarts ? 0 : RESTART[Math.min(this.#restarts, RESTART.length - 1)];
    this.#restarts++;
    this.#set(this.#worked ? 'reconnecting' : 'failed', this.#worked ? '' : this.#reason(error));
    clearTimeout(this.#restart);
    this.#restart = setTimeout(() => this.#connect(), delay);
  }

  retry() {
    this.#set('reconnecting');
    this.#restarts = 0;
    return this.#connect();
  }

  // The only proof of being live is that more and more is sent over a
  // connection that works.
  async #check() {
    const client = this.#client;
    const report = await client?.publishPC?.getStats().catch(() => null);
    if (!client || this.#client !== client || this.state === 'paused') return;
    const now = performance.now();
    const next = { bytes: 0, frames: 0, width: 0, height: 0, fps: 0, roundTrip: 0, limited: '' };
    report?.forEach(entry => {
      if (entry.type === 'outbound-rtp') {
        next.bytes += entry.bytesSent || 0;
        if (entry.kind === 'video') {
          next.frames += entry.framesEncoded || 0;
          if ((entry.frameHeight || 0) * (entry.frameWidth || 0) > next.width * next.height) Object.assign(next, { width: entry.frameWidth, height: entry.frameHeight });
          if (entry.qualityLimitationReason && entry.qualityLimitationReason !== 'none') next.limited = entry.qualityLimitationReason;
        }
      } else if (entry.type === 'remote-inbound-rtp' && entry.roundTripTime) next.roundTrip = Math.max(next.roundTrip, Math.round(entry.roundTripTime * 1000));
    });
    const old = this.#sent;
    const state = client.publishPC?.iceConnectionState;
    const connected = state === 'connected' || state === 'completed';
    const grown = connected && next.bytes > old.bytes;
    if (old.at && now > old.at) {
      next.kbps = Math.max(0, Math.round((next.bytes - old.bytes) * 8 / (now - old.at)));
      next.fps = Math.max(0, Math.round((next.frames - old.frames) * 1000 / (now - old.at)));
    }
    this.#sent = { bytes: next.bytes, frames: next.frames, at: now, since: grown ? now : old.since };
    this.stats = next;
    if (grown) {
      this.#worked = true;
      this.#restarts = 0;
      this.#set('live');
    } else if (now - old.since > STUCK && client.publishPC) {
      return this.#failed({ code: 'STUCK' });
    } else if (now - old.since > SILENT && this.state !== 'failed') {
      this.#set(this.#worked ? 'reconnecting' : 'starting', this.#worked ? '' : 'This takes longer than usual.');
    }
    this.#changed();
  }

  async #leave() {
    const client = this.#client;
    this.#client = null;
    this.#outgoing = null;
    this.#card?.stop();
    this.#card = null;
    await client?.leave().catch(() => {});
  }

  // Ends sending and releases camera and microphone, whatever else happens.
  async stop(state = 'ended', message = '') {
    clearTimeout(this.#timer);
    clearTimeout(this.#restart);
    this.#timer = null;
    this.#attempt++;
    this.#closed = true;
    this.closeDevices();
    this.#set(state, message);
    await this.#leave();
  }

  closeDevices() {
    this.#visit++;
    for (const track of this.stream.getTracks()) {
      track.onended = null;
      this.stream.removeTrack(track);
      track.stop();
    }
    this.camera.on = this.microphone.on = false;
    this.#changed();
  }

  // --- the app goes to the background -------------------------------------------

  // Phones take the camera away then. Viewers see a card instead of a frozen
  // picture, and nothing is recorded that the person does not see.
  async suspend() {
    if (this.state === 'off' || this.state === 'ended' || this.state === 'paused') return;
    this.#before = this.state;
    this.#set('paused');
    this.#client?.muteAudio(true);
    await this.#queue(async () => {
      if (this.#client) await this.#show(null, AWAY);
      this.closeDevices();
    });
  }

  async resume() {
    if (this.state !== 'paused') return;
    const onAir = Boolean(this.#client);
    this.#set(onAir ? 'reconnecting' : this.#before);
    await this.#queue(async () => {
      await this.#openMicrophone();
      if (this.camera.wanted) await this.#openCamera();
      if (onAir && !this.camera.on) await this.#show(null);
    });
    if (!onAir) return;
    this.#client?.muteAudio(!this.microphone.wanted);
    // The server may have given up this connection meanwhile: find out soon.
    this.#sent.since = performance.now() - STUCK + 5000;
    if (!this.#client?.publishPC) await this.#connect();
  }
}
