// The event stream of one room: chat, stage, viewers. It recovers on its own
// and does not depend on the video connection.
import { api } from './api.js';

const PRESENCE = 30000;
const RETRY = [500, 1000, 2000, 4000, 8000, 15000];
const EVENTS = ['room', 'broadcast', 'stage', 'viewers', 'message', 'message-removed', 'you', 'requests', 'replaced', 'stream-access'];

// on: { connection(state), hello(data), gone(code, message), and one function
// for each of EVENTS }. Connection states: connecting, open, reconnecting.
export class RoomFeed {
  #on;
  #url;
  #source = null;
  #stream = '';
  #failures = 0;
  #retry = null;
  #presence = null;
  #closed = false;
  #wake = () => { if (this.#retry !== null) this.#open(); };

  constructor(roomId, { studio = '', on, EventSourceImpl = globalThis.EventSource } = {}) {
    this.roomId = roomId;
    this.state = 'connecting';
    this.#on = on;
    this.#url = '/api/rooms/' + roomId + '/events' + (studio ? '?studio=' + studio : '');
    this.EventSource = EventSourceImpl;
    globalThis.addEventListener?.('online', this.#wake);
    this.#open();
  }

  close() {
    this.#closed = true;
    globalThis.removeEventListener?.('online', this.#wake);
    clearTimeout(this.#retry);
    this.#drop();
  }

  #set(state) {
    if (this.state === state || this.#closed) return;
    this.state = state;
    this.#on.connection?.(state);
  }

  #drop() {
    clearInterval(this.#presence);
    this.#source?.close();
    this.#source = null;
    this.#stream = '';
  }

  #open() {
    clearTimeout(this.#retry);
    this.#retry = null;
    this.#drop();
    const source = this.#source = new this.EventSource(this.#url);
    const listen = (name, handle) => source.addEventListener(name, event => {
      if (this.#source === source) handle(JSON.parse(event.data));
    });
    listen('hello', data => {
      this.#failures = 0;
      this.#stream = data.stream;
      this.#presence = setInterval(() => this.#stillHere(), PRESENCE);
      this.#set('open');
      this.#on.hello?.(data);
    });
    for (const name of EVENTS) listen(name, data => this.#on[name]?.(data));
    listen('removed', () => this.#leave('REMOVED_FROM_ROOM', 'The host has removed you from this room.'));
    listen('closed', ({ reason }) => this.#leave('ROOM_CLOSED', reason === 'private' ? 'The host has made this room private.' : 'This room has been closed.'));
    listen('signed-out', () => this.#leave('SESSION_REQUIRED', 'You signed out on another page or device.'));
    listen('bye', () => this.#again());
    source.onerror = () => { if (this.#source === source) this.#ask(); };
  }

  // An event stream does not say why it failed, but the room does.
  async #ask() {
    this.#drop();
    this.#set('reconnecting');
    const attempt = ++this.#failures;
    if (attempt > 1) {
      try {
        await api('GET', '/rooms/' + this.roomId);
      } catch (error) {
        if (['ROOM_NOT_FOUND', 'REMOVED_FROM_ROOM', 'SESSION_REQUIRED'].includes(error.code)) return this.#leave(error.code, error.message);
      }
    }
    if (!this.#closed && !this.#source) this.#again();
  }

  #again() {
    this.#drop();
    this.#set('reconnecting');
    clearTimeout(this.#retry);
    const delay = RETRY[Math.min(this.#failures, RETRY.length - 1)];
    this.#retry = setTimeout(() => this.#open(), delay * (0.8 + Math.random() * 0.4));
  }

  #leave(code, message) {
    if (this.#closed) return;
    this.close();
    this.#on.gone?.(code, message);
  }

  // The server counts only people who are still there. It also notices here if
  // the stream is dead although nobody closed it.
  async #stillHere() {
    const stream = this.#stream;
    try {
      await api('POST', '/rooms/' + this.roomId + '/presence', { stream });
    } catch (error) {
      if (this.#stream === stream && !this.#closed && error.code !== 'OFFLINE') this.#again();
    }
  }
}
