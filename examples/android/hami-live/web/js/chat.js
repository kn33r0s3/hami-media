// The chat of one room. It shows what is not sent yet, and what could not be sent.
import { api } from './api.js';
import { badge, h, iconButton, put } from './ui.js';

const KEEP = 150;

// People whose messages this person does not want to see, on this device.
function hiddenPeople() {
  try { return JSON.parse(localStorage.getItem('hidden-people')) || []; } catch { return []; }
}
const ROLES = { owner: ['Host', 'host'], cohost: ['Co-host', 'host'], admin: ['Admin', 'admin'] };

export class Chat {
  #roomId;
  #me;
  #onMenu;
  #rows = new Map(); // number of the message -> element
  #limit;
  #hidden = new Set(hiddenPeople());

  // onMenu(message): what this person can do with a message.
  constructor({ roomId, me, limit, onMenu }) {
    this.#roomId = roomId;
    this.#me = me;
    this.#limit = limit;
    this.#onMenu = onMenu;
    this.list = h('div', { class: 'chat-list', role: 'log', 'aria-label': 'Chat', tabIndex: 0, onscroll: () => { if (this.#atEnd()) this.fresh.hidden = true; } });
    this.fresh = h('button', { type: 'button', class: 'chat-fresh', hidden: true, onclick: () => this.#toEnd() }, 'New messages');
    this.note = h('p', { class: 'chat-note', role: 'status' });
    this.input = h('input', {
      type: 'text', class: 'chat-input', placeholder: 'Say something…', 'aria-label': 'Your message', autocomplete: 'off', enterKeyHint: 'send', maxLength: limit * 2,
      onkeydown: event => { if (event.key === 'Enter' && !event.isComposing) this.#submit(); }
    });
    this.form = h('div', { class: 'chat-form' }, this.input, iconButton('send', 'Send', () => this.#submit(), 'primary'));
    this.element = h('section', { class: 'chat' }, h('div', { class: 'chat-scroll' }, this.list, this.fresh), this.note, this.form);
  }

  // Everything the server knows now. Messages that are still being sent stay.
  load(messages) {
    const waiting = [...this.list.querySelectorAll('.waiting, .unsent')];
    this.#rows.clear();
    this.list.replaceChildren();
    for (const message of messages) if (!this.#hidden.has(message.user.id)) this.#append(message);
    for (const row of waiting) if (![...this.list.children].some(other => other.dataset.id === row.dataset.id)) this.list.append(row);
    this.#toEnd();
  }

  add(message) {
    const end = this.#atEnd();
    if (this.#rows.has(message.seq) || this.#hidden.has(message.user.id)) return;
    this.list.querySelector('[data-id="' + CSS.escape(message.id) + '"].waiting')?.remove();
    this.#append(message);
    while (this.#rows.size > KEEP) this.#drop(this.#rows.keys().next().value);
    if (end || message.user.id === this.#me().id) this.#toEnd();
    else this.fresh.hidden = false;
  }

  remove({ seq, userId }) {
    if (seq) this.#drop(seq);
    if (userId) for (const row of [...this.list.children]) if (row.dataset.user === userId) this.#drop(Number(row.dataset.seq)) || row.remove();
  }

  hide(userId) {
    this.#hidden.add(userId);
    this.remove({ userId });
    try { localStorage.setItem('hidden-people', JSON.stringify([...this.#hidden].slice(-500))); } catch { /* only until the page closes */ }
  }

  // allowed: may this person write now? reason: why not.
  set({ allowed, reason = '', connected }) {
    this.form.hidden = !allowed;
    this.input.disabled = !allowed;
    this.note.textContent = connected ? reason : 'The chat is reconnecting…';
  }

  #append(message) {
    const row = this.#row(message.user, message.text);
    Object.assign(row.dataset, { seq: message.seq, id: message.id, user: message.user.id });
    row.append(h('button', { type: 'button', class: 'chat-more', 'aria-label': 'Options for the message of ' + message.user.name, onclick: () => this.#onMenu(message) }, '⋯'));
    this.#rows.set(message.seq, row);
    this.list.append(row);
  }

  #row(user, text) {
    const [label, kind] = ROLES[user.role] || (user.kind === 'guest' ? ['Guest', 'guest'] : []);
    return h('div', { class: 'chat-row' }, h('p', {}, h('strong', { dir: 'auto' }, user.name), label && badge(label, kind), h('span', { class: 'chat-text', dir: 'auto' }, text)));
  }

  #drop(seq) {
    const row = this.#rows.get(seq);
    if (!row) return false;
    row.remove();
    return this.#rows.delete(seq);
  }

  #atEnd() {
    return this.list.scrollHeight - this.list.scrollTop - this.list.clientHeight < 60;
  }

  #toEnd() {
    this.fresh.hidden = true;
    this.list.scrollTop = this.list.scrollHeight;
  }

  #submit() {
    const text = this.input.value.trim();
    if (!text) return;
    if ([...text].length > this.#limit) {
      this.note.textContent = 'A message may have at most ' + this.#limit + ' characters. This one has ' + [...text].length + '.';
      return;
    }
    this.input.value = '';
    this.note.textContent = '';
    const row = this.#row({ ...this.#me(), role: '', kind: '' }, text);
    row.dataset.id = crypto.randomUUID();
    this.list.append(row);
    this.#toEnd();
    this.#send(row, text);
  }

  // The ID makes it safe to try again: the server keeps a message only once.
  async #send(row, text) {
    row.className = 'chat-row waiting';
    row.querySelector('.chat-again')?.remove();
    try {
      const { message } = await api('POST', '/rooms/' + this.#roomId + '/messages', { id: row.dataset.id, text });
      row.remove();
      this.add(message);
    } catch (error) {
      row.className = 'chat-row unsent';
      const again = h('span', { class: 'chat-again', role: 'alert' });
      const retry = ['OFFLINE', 'TOO_MANY_REQUESTS', 'UNKNOWN', 'INTERNAL_ERROR'].includes(error.code);
      put(again, 'Not sent. ' + error.message + ' ', retry && h('button', { type: 'button', onclick: () => this.#send(row, text) }, 'Try again'), ' ',
        h('button', { type: 'button', onclick: () => row.remove() }, 'Discard'));
      row.append(again);
      this.#toEnd();
    }
  }
}
