// The event stream that every person in a room has open: it carries chat and
// changes of the room, and it is how the viewers are counted.
import { randomUUID } from 'node:crypto';

const HEARTBEAT = 20000;
const PRESENT = 75000; // since the last sign of life
const MAX_UNSENT_BYTES = 256 * 1024;
const MAX_STREAMS_EACH = 5; // per person and room, for several tabs and devices
const MAX_STREAMS = 20000;
const COUNT_DELAY = 1000;

export class Feed {
  #rooms = new Map(); // room ID -> Set of streams
  #counts = new Map(); // room ID -> { viewers, hosts, at }: the last count, and when
  #countTimers = new Map();
  #now;
  #timer;
  #countDelay;
  #stopped = false;

  constructor({ now = Date.now, heartbeat = HEARTBEAT, countDelay = COUNT_DELAY, onViewers = () => {} } = {}) {
    this.#now = now;
    this.#countDelay = countDelay;
    this.onViewers = onViewers;
    this.#timer = setInterval(() => this.#beat(), heartbeat);
    this.#timer.unref();
  }

  get people() {
    return this.#rooms.size;
  }

  // host: this stream belongs to somebody on stage, who is not a viewer.
  #total = 0;

  get isFull() {
    return this.#total >= MAX_STREAMS;
  }

  open(response, { roomId, userId, session = '', host = false, studio = '', hello }) {
    const stream = { id: randomUUID(), response, roomId, userId, session, host, studio, seen: this.#now() };
    const streams = this.#rooms.get(roomId) || new Set();
    const own = [...streams].filter(other => other.userId === userId);
    if (own.length >= MAX_STREAMS_EACH) this.#close(own[0]);
    this.#rooms.set(roomId, streams.add(stream));
    this.#total++;
    response.writeHead(200, { 'Content-Type': 'text/event-stream; charset=utf-8', 'Cache-Control': 'no-store', 'X-Accel-Buffering': 'no' });
    response.on('close', () => this.#forget(stream));
    this.#write(stream, format('hello', { stream: stream.id, hosts: this.hosts(roomId), ...hello }));
    this.#countSoon(roomId);
    return stream;
  }

  // to: a person's ID, or a function that chooses streams.
  send(roomId, event, data, { to, id } = {}) {
    const text = format(event, data, id);
    for (const stream of [...this.#rooms.get(roomId) || []]) {
      if (to === undefined || (typeof to === 'function' ? to(stream) : stream.userId === to)) this.#write(stream, text);
    }
  }

  // Tells each person something of their own. make(user ID) answers what, or null.
  sendEach(roomId, event, make) {
    const texts = new Map();
    for (const stream of [...this.#rooms.get(roomId) || []]) {
      if (!texts.has(stream.userId)) {
        const data = make(stream.userId);
        texts.set(stream.userId, data && format(event, data));
      }
      if (texts.get(stream.userId)) this.#write(stream, texts.get(stream.userId));
    }
  }

  // Sends a last event and closes the streams of one person, or of everybody.
  dismiss(roomId, event, data, to) {
    this.send(roomId, event, data, { to });
    for (const stream of [...this.#rooms.get(roomId) || []]) {
      if (to === undefined || stream.userId === to) this.#close(stream);
    }
  }

  // Closes everything that a session has open, and answers in which rooms that was.
  endSession(session) {
    const rooms = new Set();
    for (const streams of [...this.#rooms.values()]) {
      for (const stream of [...streams]) {
        if (stream.session !== session) continue;
        rooms.add(stream.roomId);
        this.#write(stream, format('signed-out', {}));
        this.#close(stream);
      }
    }
    return rooms;
  }

  setHost(roomId, userId, host) {
    for (const stream of this.#rooms.get(roomId) || []) if (stream.userId === userId) stream.host = host;
    this.#countSoon(roomId);
  }

  // The client says that it is still there.
  touch(roomId, userId, id) {
    for (const stream of this.#rooms.get(roomId) || []) {
      if (stream.id === id && stream.userId === userId) {
        stream.seen = this.#now();
        return true;
      }
    }
    return false;
  }

  isHere(roomId, userId) {
    return [...this.#rooms.get(roomId) || []].some(stream => stream.userId === userId);
  }

  // Who has a studio open in this room now. When a host's phone dies, this is
  // known at once, and the media server needs half a minute to notice.
  hosts(roomId) {
    return [...new Set([...this.#rooms.get(roomId) || []].filter(stream => stream.host).map(stream => stream.userId))].sort();
  }

  roomsOf(userId) {
    return [...this.#rooms].filter(([, streams]) => [...streams].some(stream => stream.userId === userId)).map(([roomId]) => roomId);
  }

  viewers(roomId) {
    const streams = [...this.#rooms.get(roomId) || []];
    const hosts = new Set(streams.filter(stream => stream.host).map(stream => stream.userId));
    return new Set(streams.map(stream => stream.userId).filter(userId => !hosts.has(userId))).size;
  }

  stop() {
    this.#stopped = true;
    clearInterval(this.#timer);
    for (const timer of this.#countTimers.values()) clearTimeout(timer);
    for (const roomId of [...this.#rooms.keys()]) this.dismiss(roomId, 'bye', {});
  }

  #write(stream, text) {
    if (stream.response.destroyed || stream.response.writableEnded) return this.#forget(stream);
    stream.response.write(text);
    if (stream.response.writableLength > MAX_UNSENT_BYTES) stream.response.destroy();
  }

  #close(stream) {
    this.#forget(stream);
    stream.response.end();
  }

  #forget(stream) {
    const streams = this.#rooms.get(stream.roomId);
    if (!streams?.delete(stream)) return;
    this.#total--;
    if (streams.size === 0) this.#rooms.delete(stream.roomId);
    this.#countSoon(stream.roomId);
  }

  // The first change is told at once. In a burst, one number per second is enough.
  #countSoon(roomId) {
    if (this.#stopped || this.#countTimers.has(roomId)) return;
    const wait = (this.#counts.get(roomId)?.at || 0) + this.#countDelay - Date.now();
    const timer = setTimeout(() => {
      this.#countTimers.delete(roomId);
      const viewers = this.viewers(roomId);
      const hosts = this.hosts(roomId);
      const before = this.#counts.get(roomId);
      const changed = before?.viewers !== viewers || before.hosts.join() !== hosts.join();
      if (this.#rooms.has(roomId)) this.#counts.set(roomId, { viewers, hosts, at: Date.now() });
      else this.#counts.delete(roomId);
      if (!changed) return;
      this.send(roomId, 'viewers', { viewers, hosts });
      this.onViewers(roomId, viewers);
    }, Math.max(10, wait));
    timer.unref();
    this.#countTimers.set(roomId, timer);
  }

  #beat() {
    const oldest = this.#now() - PRESENT;
    for (const streams of [...this.#rooms.values()]) {
      for (const stream of [...streams]) {
        if (stream.seen < oldest) this.#close(stream);
        else this.#write(stream, ': still here\n\n');
      }
    }
  }
}

function format(event, data, id) {
  return (id === undefined ? '' : 'id: ' + id + '\n') + 'event: ' + event + '\ndata: ' + JSON.stringify(data) + '\n\n';
}
