// One person watching one broadcast. It finds the hosts' tracks, keeps them
// playing, and says only what really arrives.

const CHECK = 1000; // between two looks at what arrives
const CHECK_SOON = 200; // as long as somebody waits for the picture
const FRESH = 2200; // media newer than this counts as playing
const STALE = 6000; // older than this means that the connection has a problem
const STUCK = 20000; // nothing for so long although the host is on air: start again
const TRACKS_LATE = [300, 600, 1200, 2400]; // a host's tracks are registered one by one
const RESTART = [2000, 5000, 10000, 20000, 30000];
const LOOK_AGAIN = 5000; // for a picture or sound that the server does not know yet; then less and less often
const SWITCH = 5000; // longest wait for the new connection before the old one is left
const MAX_HOSTS = 10;

const BLOCKED = 'This network does not let live video through. Another Wi-Fi or mobile data may work.';
const FINAL = ['REMOVED_FROM_ROOM', 'ROOM_NOT_FOUND', 'ACCOUNT_SUSPENDED', 'STUDIO_REPLACED', 'SESSION_REQUIRED'];

const wait = ms => new Promise(resolve => setTimeout(resolve, ms));

// States: connecting, authenticating, joining, waiting, playing, degraded,
// reconnecting, failed, ended.
export class Viewer {
  #HamiClient;
  #getToken;
  #onChange;
  #exclude;
  #publishers = null;
  #current = null; // the connection whose media is shown
  #next = null; // a connection that is being prepared
  #timer = null;
  #restart = null;
  #restarts = 0;
  #broadcast = 'live';
  #stopped = true;
  #syncing = null;
  #again = false;
  #sound = false; // sound only
  #blocked = false; // this network does not let media through
  #checking = false;
  #attempt = 0; // grows with each connection that is begun; an older one gives up
  #missing = { since: 0, wait: LOOK_AGAIN };

  // getToken(): { token, room, participantId, serverUrl }. exclude: the ID of a
  // host who watches the others.
  constructor({ HamiClient, getToken, onChange, exclude = '', publishers = null }) {
    this.#HamiClient = HamiClient;
    this.#getToken = getToken;
    this.#onChange = onChange;
    this.#exclude = exclude;
    this.#publishers = this.#normalizePublishers(publishers);
    this.state = 'connecting';
    this.message = '';
    this.tiles = new Map(); // host ID -> { id, stream, video, pictureAt, soundAt, … }
    this.stats = null;
  }

  get soundOnly() {
    return this.#sound;
  }

  start({ soundOnly = false } = {}) {
    this.#stopped = false;
    this.#sound = soundOnly;
    this.#set('connecting');
    this.#look();
    return this.#connect();
  }

  // Tells whether the server considers the broadcast as running.
  setBroadcast(state) {
    if (this.#broadcast === state) return;
    this.#broadcast = state;
    this.#missing = { since: performance.now(), wait: LOOK_AGAIN };
    if (state === 'ended') this.stop('ended');
    else if (state === 'live') this.#current ? this.sync() : this.retry();
  }

  async setSoundOnly(value) {
    if (this.#sound === value || this.#stopped) return;
    this.#sound = value;
    await this.sync();
  }

  setPublishers(publishers) {
    const next = this.#normalizePublishers(publishers);
    if (next === null ? this.#publishers === null : this.#publishers && next.length === this.#publishers.length && next.every(id => this.#publishers.includes(id))) return;
    this.#publishers = next;
    if (!this.#stopped) return this.retry();
  }

  #normalizePublishers(publishers) {
    if (publishers === null || publishers === undefined) return null;
    if (!Array.isArray(publishers)) return [];
    return [...new Set(publishers.filter(id => typeof id === 'string' && id))].slice(0, MAX_HOSTS);
  }

  retry() {
    clearTimeout(this.#restart);
    this.#restarts = 0;
    this.#blocked = false;
    return this.#connect();
  }

  async stop(state = 'ended', message = '') {
    if (this.#stopped) return;
    this.#stopped = true;
    clearTimeout(this.#timer);
    clearTimeout(this.#restart);
    const open = [this.#current, this.#next].filter(Boolean);
    this.#current = this.#next = null;
    this.tiles.clear();
    this.#set(state, message, true);
    await Promise.all(open.map(connection => this.#leave(connection)));
  }

  #set(state, message = '', always = false) {
    if (this.state === state && this.message === message && !always) return;
    this.state = state;
    this.message = message;
    this.#onChange?.();
  }

  // A complete new start, for example after the SDK gave up.
  async #connect() {
    if (this.#stopped) return;
    const attempt = ++this.#attempt;
    await this.#drop();
    if (this.#stopped || attempt !== this.#attempt) return;
    this.#set(this.#restarts ? 'reconnecting' : 'authenticating');
    try {
      const connection = await this.#open();
      if (this.#stopped || attempt !== this.#attempt) return this.#leave(connection);
      await this.#drop(); // one that was prepared meanwhile
      if (this.#stopped || attempt !== this.#attempt) return this.#leave(connection);
      this.#current = connection;
      this.#missing = { since: performance.now(), wait: LOOK_AGAIN };
      if (this.state === 'authenticating') this.#set('joining');
      await this.sync();
    } catch (error) {
      if (attempt === this.#attempt) this.#failed(error);
    }
  }

  async #drop() {
    const open = [this.#current, this.#next].filter(Boolean);
    this.#current = this.#next = null;
    await Promise.all(open.map(connection => this.#leave(connection)));
  }

  #leave(connection) {
    connection.client.autoReconnect = false;
    return connection.client.leave().catch(() => {});
  }

  async #open() {
    const access = await this.#getToken(this.#publishers);
    const connection = { client: null, key: '', tiles: new Map() };
    const mine = () => !this.#stopped && (this.#current === connection || this.#next === connection);
    connection.client = new this.#HamiClient({
      serverUrl: access.serverUrl,
      token: access.token,
      room: access.room,
      viewerID: access.participantId,
      subscriberID: access.participantId + '.' + crypto.randomUUID().slice(0, 13),
      autoReconnect: true,
      tokenProvider: async () => (await this.#getToken(this.#publishers)).token,
      onTrack: (track, streams, mid, selected) => { if (mine() && selected) this.#take(connection, track, selected); },
      onMemberJoined: () => { if (mine()) this.sync(); },
      onMemberLeft: member => { if (mine() && connection === this.#current) this.#hostLeft(member?.id); },
      onError: error => { if (mine()) this.#sdkError(connection, error); }
    });
    connection.client.connectEvents();
    return connection;
  }

  // Joins what the hosts send now. If a host was added, a second connection is
  // prepared first, so that the picture of the others does not stop.
  sync() {
    if (this.#syncing) {
      this.#again = true;
      return this.#syncing;
    }
    const attempt = this.#attempt;
    this.#syncing = (async () => {
      do {
        this.#again = false;
        await this.#join();
      } while (this.#again && !this.#stopped);
    })().catch(error => {
      // An error of a connection that was given up says nothing about the new one.
      this.#again = attempt !== this.#attempt;
      if (!this.#again) this.#failed(error);
    }).finally(() => {
      this.#syncing = null;
      if (this.#again && !this.#stopped) return this.sync();
    });
    return this.#syncing;
  }

  async #join() {
    const connection = this.#current;
    if (!connection || this.#stopped) return;
    let tracks = [];
    for (const delay of [0, ...TRACKS_LATE]) {
      await wait(delay);
      if (this.#current !== connection || this.#stopped) return;
      const { members = [] } = await connection.client.getMembers();
      const hosts = members.filter(member => member.id !== this.#exclude && (this.#publishers === null || this.#publishers.includes(member.id))).slice(0, MAX_HOSTS);
      tracks = hosts.flatMap(member => (member.tracks || [])
        .filter(track => track.kind === 'audio' || (track.kind === 'video' && !this.#sound))
        .map(track => ({ publisherID: member.id, trackID: track.id, kind: track.kind })));
      const complete = hosts.every(member => (member.tracks || []).some(track => track.kind === 'audio') && (member.tracks || []).some(track => track.kind === 'video'));
      if (hosts.length && complete) break;
      if (!hosts.length && delay) return this.#nobody();
    }
    if (this.#current !== connection || this.#stopped) return;
    if (!tracks.length) return this.#nobody();
    const wanted = tracks.map(track => track.publisherID + ' ' + track.kind).sort();
    if (connection.key) {
      const have = new Set(connection.key.split('\n'));
      // A host who left and comes back is joined again by the SDK.
      if (!connection.empty && wanted.every(entry => have.has(entry)) && (!this.#sound || ![...have].some(entry => entry.endsWith(' video')))) return;
      return this.#replace(tracks, wanted);
    }
    await this.#subscribe(connection, tracks, wanted);
    if (this.state === 'authenticating' || this.state === 'waiting') this.#set('joining');
  }

  async #subscribe(connection, tracks, wanted) {
    connection.key = wanted.join('\n');
    connection.since = performance.now();
    try {
      await connection.client.subscribeTracks(tracks);
    } catch (error) {
      connection.key = '';
      throw error;
    }
  }

  async #replace(tracks, wanted) {
    const next = await this.#open();
    if (this.#stopped) return next.client.leave().catch(() => {});
    this.#next = next;
    const old = this.#current;
    try {
      await this.#subscribe(next, tracks, wanted);
      const until = performance.now() + SWITCH;
      while (performance.now() < until && !this.#stopped && !await arrives(next)) await wait(100);
    } catch (error) {
      if (this.#next === next) this.#next = null;
      this.#leave(next);
      throw error;
    }
    if (this.#stopped || this.#next !== next) return this.#leave(next);
    this.#next = null;
    this.#current = next;
    this.tiles = next.tiles;
    this.#onChange?.();
    if (old) this.#leave(old);
  }

  #take(connection, track, { publisherID, kind }) {
    let tile = connection.tiles.get(publisherID);
    if (!tile) connection.tiles.set(publisherID, tile = { id: publisherID, stream: new MediaStream(), video: false, frames: 0, packets: 0, pictureAt: 0, soundAt: 0 });
    // After a reconnection the old track of this kind is dead.
    for (const old of tile.stream.getTracks()) if (old.kind === kind) tile.stream.removeTrack(old);
    tile.stream.addTrack(track);
    tile.video = tile.stream.getVideoTracks().length > 0;
    if (connection === this.#current) {
      this.tiles = connection.tiles;
      this.#onChange?.();
    }
  }

  #hostLeft(id) {
    if (this.#current?.tiles.delete(id)) this.#onChange?.();
    if (!this.#current?.tiles.size) this.#nobody();
  }

  #nobody() {
    if (!this.#stopped) this.#set('waiting');
  }

  #sdkError(connection, error) {
    const code = error?.code;
    if (code === 'CONNECTION_FAILED') this.#blocked = !connection.worked;
    if (['RECONNECT_FAILED', 'AUTH_ERROR', 'UNSUPPORTED_PLATFORM'].includes(code) || (code === 'SERVER_ERROR' && !connection.client.pc)) this.#failed(error);
  }

  #failed(error) {
    if (this.#stopped) return;
    if (error?.code === 'NOT_LIVE') return this.#nobody();
    if (FINAL.includes(error?.code)) return this.stop('failed', error.message);
    const delay = RESTART[Math.min(this.#restarts++, RESTART.length - 1)];
    const full = / 503 /.test(error?.message || ''); // the SDK passes on the answer's status
    this.#set('failed', this.#blocked ? BLOCKED : full ? 'This broadcast is full right now. Trying again…' : 'The connection was lost. Trying again…');
    clearTimeout(this.#restart);
    this.#restart = setTimeout(() => this.#connect(), delay);
  }

  #look() {
    clearTimeout(this.#timer);
    this.#timer = setTimeout(() => this.#check().finally(() => { if (!this.#stopped) this.#look(); }), this.state === 'playing' ? CHECK : CHECK_SOON);
  }

  // Looks at what has arrived since the last time.
  async #check() {
    const connection = this.#current;
    if (!connection || this.#stopped || this.#checking) return;
    if (!connection.key) return this.#seek(connection, performance.now());
    this.#checking = true;
    try {
      const stats = await measure(connection);
      if (this.#current !== connection || this.#stopped) return;
      this.stats = stats;
      this.#seek(connection, performance.now());
      this.#judge(connection, performance.now());
    } finally {
      this.#checking = false;
    }
  }

  // The server knows a track only when its first packet comes, and says nothing
  // about it. After a pause of the host, the sound may come long after the picture.
  // And messages about hosts can get lost or come late.
  #seek(connection, now) {
    if (this.#broadcast !== 'live' || this.state === 'failed' || this.#syncing) return; // or it tries already
    const complete = connection.tiles.size > 0 && [...connection.tiles.values()].every(({ stream }) => stream.getAudioTracks().length && (this.#sound || stream.getVideoTracks().length));
    if (complete) this.#missing = { since: now, wait: LOOK_AGAIN };
    else if (now - this.#missing.since > this.#missing.wait) {
      this.#missing = { since: now, wait: Math.min(60000, this.#missing.wait * 2) };
      connection.empty = connection.tiles.size === 0;
      this.sync();
    }
  }

  #judge(connection, now) {
    const tiles = [...connection.tiles.values()];
    const picture = Math.max(0, ...tiles.map(tile => tile.pictureAt));
    const sound = Math.max(0, ...tiles.map(tile => tile.soundAt));
    const newest = Math.max(picture, sound);
    const age = now - (newest || connection.since);
    if (newest && age < FRESH) {
      connection.worked = true;
      this.#blocked = false;
      this.#restarts = 0;
      const pictures = tiles.some(tile => tile.video);
      if (!pictures || now - picture < FRESH) return this.#set('playing');
      if (picture || now - connection.since > STALE) return this.#set('degraded', 'The picture has stopped. The sound goes on.');
      return;
    }
    if (newest && age < STALE) return this.#set('degraded', 'The connection is weak.');
    if (this.#broadcast === 'interrupted' || !tiles.length) return this.#nobody();
    if (this.state === 'failed') return;
    if (age > STUCK) return this.#failed({ code: 'STUCK' });
    if (newest) this.#set('reconnecting');
    else if (this.#blocked) this.#set('failed', BLOCKED);
    else if (age > STALE) this.#set('joining', 'This takes longer than usual.');
  }
}

// Notes when each host's picture and sound last grew.
async function measure(connection) {
  const report = await connection.client.pc?.getStats().catch(() => null);
  const totals = { kbps: 0, width: 0, height: 0, lost: 0 };
  if (!report) return null;
  const now = performance.now();
  let bytes = 0;
  const byTrack = new Map();
  report.forEach(entry => {
    if (entry.type !== 'inbound-rtp') return;
    byTrack.set(entry.trackIdentifier, entry);
    bytes += entry.bytesReceived || 0;
    totals.lost += entry.packetsLost || 0;
    if (entry.kind === 'video' && entry.frameWidth) Object.assign(totals, { width: entry.frameWidth, height: entry.frameHeight });
  });
  for (const tile of connection.tiles.values()) {
    const entry = kind => byTrack.get(tile.stream.getTracks().find(track => track.kind === kind)?.id);
    const [frames, packets] = [entry('video')?.framesDecoded || 0, entry('audio')?.packetsReceived || 0];
    if (frames > 0 && frames !== tile.frames) tile.pictureAt = now;
    if (packets > 0 && packets !== tile.packets) tile.soundAt = now;
    tile.frames = frames;
    tile.packets = packets;
  }
  if (connection.bytes !== undefined && now > connection.measured) totals.kbps = Math.max(0, Math.round((bytes - connection.bytes) * 8 / (now - connection.measured)));
  connection.bytes = bytes;
  connection.measured = now;
  return totals;
}

async function arrives(connection) {
  await measure(connection);
  const tiles = [...connection.tiles.values()];
  return tiles.length > 0 && tiles.every(tile => (tile.video ? tile.pictureAt : tile.soundAt) > 0);
}
