// Stand-ins for the browser and for hami-media-client.
import { mock } from 'node:test';

export class FakeTrack {
  static count = 0;
  constructor(kind, settings = {}) {
    Object.assign(this, { kind, id: kind + '-' + ++FakeTrack.count, readyState: 'live', enabled: true, settings, onended: null });
  }
  getSettings() { return this.settings; }
  async applyConstraints({ width, height }) { this.settings = this.turn ? this.turn(width.ideal, height.ideal) : { ...this.settings, width: width.ideal, height: height.ideal }; }
  stop() { this.readyState = 'ended'; }
}

export class FakeStream {
  constructor(tracks = []) { this.tracks = [...tracks]; }
  getTracks() { return [...this.tracks]; }
  getAudioTracks() { return this.tracks.filter(track => track.kind === 'audio'); }
  getVideoTracks() { return this.tracks.filter(track => track.kind === 'video'); }
  addTrack(track) { this.tracks.push(track); }
  removeTrack(track) { this.tracks = this.tracks.filter(entry => entry !== track); }
}

globalThis.MediaStream = FakeStream;

// A client whose media the test controls: it grows while `flowing` is true.
export function fakeHami() {
  const clients = [];
  class Client {
    constructor(options) {
      Object.assign(this, { options, left: false, subscribed: null, published: null, flowing: { video: Client.flows, audio: Client.flows }, counts: { video: 0, audio: 0, bytes: 0 }, calls: [] });
      this.members = Client.members;
      clients.push(this);
    }
    connectEvents() { this.calls.push('events'); }
    async getMembers() { return { members: Client.members }; }
    async subscribeTracks(tracks) {
      if (Client.refuse) throw Client.refuse;
      this.subscribed = tracks;
      this.received = tracks.map(track => ({ ...track, track: new FakeTrack(track.kind) }));
      this.pc = { getStats: async () => this.#report() };
      for (const { track, publisherID, trackID, kind } of this.received) this.options.onTrack(track, [], '0', { publisherID, trackID, kind });
    }
    async publish(stream) {
      if (Client.refuse) throw Client.refuse;
      this.published = stream;
      const senders = stream.getTracks().map(track => ({ track, replaceTrack: async next => { this.track = next; } }));
      this.publishPC = { iceConnectionState: 'connected', getSenders: () => senders, getStats: async () => this.#report() };
    }
    #report() {
      const report = new Map();
      if (this.flowing.video) this.counts.video += 5;
      if (this.flowing.audio) this.counts.audio += 5;
      if (this.flowing.video || this.flowing.audio) this.counts.bytes += 5000;
      for (const { track, kind } of this.received || []) {
        report.set(track.id, { type: 'inbound-rtp', kind, trackIdentifier: track.id, bytesReceived: this.counts.bytes, framesDecoded: this.counts.video, packetsReceived: this.counts.audio, frameWidth: 640, frameHeight: 360 });
      }
      if (this.published) report.set('out', { type: 'outbound-rtp', kind: 'video', bytesSent: this.counts.bytes, framesEncoded: this.counts.video, frameWidth: 720, frameHeight: 1280 });
      return report;
    }
    async replaceVideoTrack(track) {
      if (!this.publishPC) throw Object.assign(new Error('publish first'), { code: 'NOT_PUBLISHING' });
      this.sent = track;
      this.calls.push('replace');
    }
    muteAudio(muted) { this.muted = muted; }
    async leave() { this.left = true; }
  }
  Client.members = [];
  Client.flows = true; // does media arrive on a new client?
  Client.refuse = null;
  return { Client, clients };
}

// Time that the test moves on. Promises in between get their turn.
export function clock(t) {
  mock.timers.enable({ apis: ['setTimeout', 'setInterval', 'Date'] });
  let now = 1000;
  const real = performance.now;
  performance.now = () => now;
  t.after(() => { mock.timers.reset(); performance.now = real; });
  const settle = async () => { for (let i = 0; i < 30; i++) await Promise.resolve(); await new Promise(resolve => setImmediate(resolve)); };
  return async ms => {
    await settle();
    for (let left = ms; left > 0; left -= 50) {
      now += 50;
      mock.timers.tick(50);
      await settle();
    }
  };
}
