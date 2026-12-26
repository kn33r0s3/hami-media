// The pictures of the hosts, for one or up to ten people.
import { face, h } from './ui.js';

export class Stage {
  #tiles = new Map();
  #person;
  #onBlocked;

  #own;

  // person(id) gives the name of a host. onBlocked: the browser wants a tap
  // before it plays sound. own: the ID of the person who sees this stage as a
  // host; nobody wants to hear the own voice.
  constructor({ person, onBlocked, own = '' }) {
    this.#person = person;
    this.#onBlocked = onBlocked;
    this.#own = own;
    this.sound = true;
    this.element = h('div', { class: 'stage' });
  }

  update(tiles) {
    for (const [id, tile] of this.#tiles) {
      if (tiles.some(entry => entry.id === id)) continue;
      tile.video.srcObject = null;
      tile.element.remove();
      this.#tiles.delete(id);
    }
    for (const entry of tiles) {
      const tile = this.#tiles.get(entry.id) || this.#add(entry.id);
      if (tile.video.srcObject !== entry.stream) {
        tile.video.srcObject = entry.stream;
        this.#play(tile.video);
      }
      tile.element.classList.toggle('no-picture', !entry.video);
    }
    this.element.dataset.count = String(this.#tiles.size);
    this.rename();
  }

  rename() {
    for (const [id, tile] of this.#tiles) {
      const person = this.#person(id);
      tile.name.textContent = person.name;
      tile.face.replaceChildren(face(person, 'large'));
    }
  }

  setSound(on) {
    this.sound = on;
    for (const [id, { video }] of this.#tiles) {
      video.muted = !on || id === this.#own;
      this.#play(video);
    }
  }

  // The front camera looks right to oneself only like in a mirror.
  setMirror(on) {
    this.#tiles.get(this.#own)?.video.classList.toggle('mirror', on);
  }

  #add(id) {
    const video = h('video', { autoplay: true, playsInline: true, muted: !this.sound || id === this.#own, disableRemotePlayback: true });
    // A picture of nearly the same shape as the screen may fill it.
    const fit = () => {
      const shape = video.videoWidth / video.videoHeight;
      const place = video.clientWidth / video.clientHeight;
      video.classList.toggle('fill', shape > 0 && place > 0 && Math.abs(Math.log(shape / place)) < 0.4);
    };
    video.addEventListener('resize', fit);
    video.addEventListener('playing', fit);
    const tile = { video, name: h('figcaption', { class: 'tile-name' }), face: h('div', { class: 'tile-face' }) };
    tile.element = h('figure', { class: 'tile' }, video, tile.face, tile.name);
    tile.watcher = new ResizeObserver(fit);
    tile.watcher.observe(video);
    this.#tiles.set(id, tile);
    this.element.append(tile.element);
    return tile;
  }

  #play(video) {
    video.play()?.catch(error => {
      if (error.name !== 'NotAllowedError' || video.muted) return;
      video.muted = true;
      video.play()?.catch(() => {});
      this.#onBlocked?.();
    });
  }
}
