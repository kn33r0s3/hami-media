// The life of a broadcast: from "Go live" to its end, and what the media server
// really does in between.
import { randomBytes } from 'node:crypto';
import { ApiError } from './http.mjs';

const AWAY = 120000; // a broadcast without any publisher ends after this time
const SEAT = 300000; // a co-host who never came loses the seat after this time
const ASKING = 60000; // a request for a seat counts so long after its sender has left
const BUSY_PAUSE = 2500; // between two looks at the media server
const IDLE_PAUSE = 20000;

export class Broadcasts {
  #store;
  #media;
  #feed;
  #now;
  #away;
  #states = new Map(); // broadcast ID -> { state, seen, saved, peak }
  #studios = new Map(); // broadcast ID and person -> { current, earlier }
  #started; // before, nobody could be seen
  #timer = null;
  #pass = null;
  #stopped = false;
  #misses = 0; // looks in a row that the media server did not answer
  #present = new Map(); // room and co-host -> when the studio was last open

  constructor({ store, media, feed, now = Date.now, away = AWAY, log = () => {} }) {
    this.#store = store;
    this.#media = media;
    this.#feed = feed;
    this.#now = now;
    this.#started = now();
    this.#away = away;
    this.log = log;
    this.mediaReady = false;
    this.onEnd = () => {}; // (room ID) after a broadcast has ended
    this.onAbsent = async () => {}; // (room ID, co-host's ID) who left without a word
    this.onWithdrawn = () => {}; // (room ID) after a request was dropped
    this.prefix = 'hl-' + store.instance + '-';
    feed.onViewers = (roomId, viewers) => {
      const broadcast = this.running(roomId);
      if (broadcast) this.#stateOf(broadcast).peak = Math.max(this.#stateOf(broadcast).peak, viewers);
    };
    media.changed = () => this.#schedule(300);
  }

  running(roomId) {
    return this.#store.one('SELECT * FROM broadcasts WHERE room_id = ? AND ended_at IS NULL', roomId);
  }

  // The broadcast that runs, or else the last one.
  latest(roomId) {
    return this.#store.one('SELECT * FROM broadcasts WHERE room_id = ? ORDER BY ended_at IS NOT NULL, created_at DESC LIMIT 1', roomId);
  }

  byMediaRoom(name) {
    return this.#store.one('SELECT * FROM broadcasts WHERE media_room = ? AND ended_at IS NULL', name);
  }

  #stateOf(broadcast) {
    let entry = this.#states.get(broadcast.id);
    if (!entry) {
      // While this server was off, nobody could see the host. That is not their fault.
      entry = { state: broadcast.live_at ? 'interrupted' : 'starting', seen: this.#now(), saved: broadcast.seen_at, peak: broadcast.peak_viewers };
      this.#states.set(broadcast.id, entry);
    }
    return entry;
  }

  describe(broadcast) {
    if (!broadcast) return null;
    return {
      id: broadcast.id,
      state: broadcast.ended_at ? 'ended' : this.#stateOf(broadcast).state,
      startedAt: broadcast.live_at,
      endedAt: broadcast.ended_at,
      reason: broadcast.end_reason
    };
  }

  async start(room) {
    const running = this.running(room.id);
    if (running) return { broadcast: running, created: false };
    const now = this.#now();
    const id = 'cast-' + randomBytes(12).toString('hex');
    const name = this.prefix + randomBytes(12).toString('hex');
    this.#store.run('INSERT INTO broadcasts (id, room_id, media_server, media_room, created_at, seen_at) VALUES (?, ?, ?, ?, ?, ?)',
      id, room.id, this.#media.id, name, now, now);
    try {
      await this.#media.createRoom(name);
    } catch (error) {
      this.#store.run('DELETE FROM broadcasts WHERE id = ?', id);
      throw error;
    }
    const broadcast = this.running(room.id);
    if (broadcast?.id !== id) throw new ApiError(409, 'NOT_LIVE', 'This broadcast was ended while it was starting.');
    this.#announce(broadcast);
    this.#schedule(500);
    this.log('broadcast started', { room: room.id, broadcast: id });
    return { broadcast, created: true };
  }

  // Ends it for everybody at once. Reports whether the media server confirmed
  // that nothing is sent any more; if not, the next look cleans up.
  async end(broadcast, reason) {
    const now = this.#now();
    const { peak } = this.#stateOf(broadcast);
    const ended = this.#store.tx(() => {
      const changed = this.#store.run('UPDATE broadcasts SET ended_at = ?, end_reason = ?, peak_viewers = ? WHERE id = ? AND ended_at IS NULL',
        now, reason, peak, broadcast.id);
      if (changed) {
        // Seats belong to one broadcast. In a private room, people stay members.
        this.#store.run('DELETE FROM stage_requests WHERE room_id = ?', broadcast.room_id);
        this.#store.run(`DELETE FROM members WHERE room_id = ?1 AND role = 'cohost' AND (SELECT visibility FROM rooms WHERE id = ?1) = 'public'`, broadcast.room_id);
        this.#store.run(`UPDATE members SET role = 'member' WHERE room_id = ? AND role = 'cohost'`, broadcast.room_id);
        if (broadcast.live_at) this.#store.run('UPDATE rooms SET last_live_at = ? WHERE id = ?', now, broadcast.room_id);
      }
      return changed;
    });
    const row = this.#store.one('SELECT * FROM broadcasts WHERE id = ?', broadcast.id);
    if (ended) {
      this.#states.delete(broadcast.id);
      for (const key of this.#studios.keys()) if (key.startsWith(broadcast.id + ' ')) this.#studios.delete(key);
      for (const key of this.#present.keys()) if (key.startsWith(broadcast.room_id + ' ')) this.#present.delete(key);
      this.#announce(row);
      this.onEnd(broadcast.room_id);
      this.log('broadcast ended', { room: broadcast.room_id, broadcast: broadcast.id, reason });
    }
    let mediaStopped = true;
    try { await this.#media.deleteRoom(broadcast.media_room); } catch { mediaStopped = false; }
    const messages = this.#store.one('SELECT COUNT(*) AS count FROM messages WHERE broadcast_id = ? AND removed_at IS NULL', broadcast.id).count;
    return {
      mediaStopped,
      summary: { seconds: row?.live_at ? Math.round((row.ended_at - row.live_at) / 1000) : 0, peakViewers: row?.peak_viewers || 0, messages }
    };
  }

  // One person publishes from one place. The place that asked last wins, and
  // the earlier one is told, so that two devices do not fight.
  claimStudio(broadcast, userId, studio) {
    const key = broadcast.id + ' ' + userId;
    const known = this.#studios.get(key);
    if (known?.current === studio) return;
    if (known?.earlier.has(studio)) throw new ApiError(409, 'STUDIO_REPLACED', 'You continued on another device.');
    if (known) {
      known.earlier.add(known.current);
      this.#feed.send(broadcast.room_id, 'replaced', { studio: known.current }, { to: stream => stream.userId === userId && stream.studio === known.current });
      known.current = studio;
    } else {
      this.#studios.set(key, { current: studio, earlier: new Set() });
    }
  }

  isReplaced(broadcast, userId, studio) {
    return Boolean(this.#studios.get(broadcast.id + ' ' + userId)?.earlier.has(studio));
  }

  #announce(broadcast) {
    this.#feed.send(broadcast.room_id, 'broadcast', this.describe(broadcast));
  }

  begin() {
    this.#schedule(0);
  }

  async stop() {
    this.#stopped = true;
    clearTimeout(this.#timer);
    await this.#pass;
  }

  #schedule(delay) {
    if (this.#stopped) return;
    clearTimeout(this.#timer);
    this.#timer = setTimeout(() => { this.look().catch(error => this.log('look failed', { error: error.message })); }, delay);
    this.#timer.unref();
  }

  // Compares the running broadcasts with what the media server reports.
  async look() {
    if (this.#pass) return this.#pass;
    this.#pass = this.#look();
    try {
      await this.#pass;
    } finally {
      this.#pass = null;
      let busy = true;
      try { busy = Boolean(this.#store.one('SELECT 1 FROM broadcasts WHERE ended_at IS NULL LIMIT 1') || this.#feed.people); } catch { /* the next look reports it */ }
      this.#schedule(busy ? BUSY_PAUSE : IDLE_PAUSE);
    }
  }

  async #look() {
    const names = this.#store.all('SELECT media_room FROM broadcasts WHERE ended_at IS NULL').map(row => row.media_room);
    let rooms = null;
    try { rooms = await this.#media.rooms(); } catch { /* the time without the media server does not count as away */ }
    if (this.mediaReady !== Boolean(rooms)) {
      this.mediaReady = Boolean(rooms);
      this.log(rooms ? 'media server is ready' : 'media server is not reachable');
    }
    this.#misses = rooms ? 0 : this.#misses + 1;
    const now = this.#now();
    for (const broadcast of this.#store.all('SELECT * FROM broadcasts WHERE ended_at IS NULL')) {
      const entry = this.#stateOf(broadcast);
      const media = rooms?.get(broadcast.media_room);
      if (rooms && !media && names.includes(broadcast.media_room)) {
        // The media server was restarted. With the same room, clients can come back.
        await this.#media.createRoom(broadcast.media_room).catch(() => {});
      }
      const onAir = Boolean(media && media.publishers > 0 && media.tracks > 0);
      if (onAir || !rooms) entry.seen = now;
      const state = !rooms && this.#misses < 3 ? entry.state : onAir ? 'live' : broadcast.live_at ? 'interrupted' : 'starting';
      const first = onAir && !broadcast.live_at;
      if (first) {
        this.#store.run('UPDATE broadcasts SET live_at = ? WHERE id = ?', now, broadcast.id);
        this.#store.run('UPDATE rooms SET last_live_at = ? WHERE id = ?', now, broadcast.room_id);
      }
      if (now - entry.saved > 10000 && entry.saved !== entry.seen) {
        entry.saved = entry.seen;
        this.#store.run('UPDATE broadcasts SET seen_at = ?, peak_viewers = ? WHERE id = ?', entry.seen, entry.peak, broadcast.id);
      }
      if (now - entry.seen > this.#away) {
        await this.end(broadcast, 'host_away');
      } else if (state !== entry.state) {
        entry.state = state;
        this.#announce(first ? { ...broadcast, live_at: now } : broadcast);
      }
      await this.#freeSeats(broadcast.room_id, now);
    }
    // Media rooms of this app that no broadcast uses are left over from a crash.
    for (const name of rooms?.keys() || []) {
      if (name.startsWith(this.prefix) && !this.byMediaRoom(name)) await this.#media.deleteRoom(name).catch(() => {});
    }
  }

  // A co-host who closed the app must not keep the seat from others, and the
  // owner should not accept somebody who is not there any more.
  async #freeSeats(roomId, now) {
    for (const { user_id: userId, at } of this.#store.all("SELECT user_id, at FROM stage_requests WHERE room_id = ? AND state = 'pending'", roomId)) {
      const key = roomId + ' ' + userId;
      if (this.#feed.isHere(roomId, userId)) this.#present.set(key, now);
      else if (now - Math.max(at, this.#started, this.#present.get(key) || 0) > ASKING) {
        this.#present.delete(key);
        this.#store.run('DELETE FROM stage_requests WHERE room_id = ? AND user_id = ?', roomId, userId);
        this.onWithdrawn(roomId);
      }
    }
    const here = new Set(this.#feed.hosts(roomId));
    for (const { user_id: userId, joined_at: since } of this.#store.all("SELECT user_id, joined_at FROM members WHERE room_id = ? AND role = 'cohost'", roomId)) {
      const key = roomId + ' ' + userId;
      if (here.has(userId)) this.#present.set(key, now);
      const last = this.#present.get(key);
      if (last ? now - last > this.#away : now - Math.max(since, this.#started) > SEAT) {
        this.#present.delete(key);
        await this.onAbsent(roomId, userId);
      }
    }
  }
}
