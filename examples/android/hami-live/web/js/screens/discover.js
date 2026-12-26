// The start page: who is live now, and who was live lately.
import { api } from '../api.js';
import { ago, badge, button, face, h, icon, put } from '../ui.js';

const REFRESH = 15000;

export function discover(app) {
  let filter = { q: '', category: '' };
  let timer = null;
  let typing = null;
  let request = 0;
  let last = '';

  const results = h('div', { class: 'rooms', 'aria-live': 'polite', 'aria-busy': 'true' }, skeletons());
  const chips = h('div', { class: 'chips', role: 'group', 'aria-label': 'Categories' });
  const search = h('input', {
    type: 'search', placeholder: 'Search rooms and people', 'aria-label': 'Search rooms and people', maxLength: 60, autocomplete: 'off', enterKeyHint: 'search',
    oninput() {
      clearTimeout(typing);
      typing = setTimeout(() => change({ q: search.value.trim() }), 300);
    }
  });

  function drawChips() {
    put(chips, ['', ...app.config.categories].map(category => h('button', {
      type: 'button', class: 'chip', 'aria-pressed': String(filter.category === category), onclick: () => change({ category })
    }, category || 'Everything')));
  }

  function change(part) {
    filter = { ...filter, ...part };
    last = '';
    drawChips();
    load();
  }

  async function load() {
    clearTimeout(timer);
    const number = ++request;
    try {
      const answer = await api('GET', '/rooms?' + new URLSearchParams(filter));
      if (number !== request) return;
      // Redrawing only on a change keeps the focus and the scroll position.
      const text = JSON.stringify(answer);
      if (text !== last) draw(answer);
      last = text;
    } catch (error) {
      if (number !== request) return;
      if (!last) put(results, h('div', { class: 'empty', role: 'alert' }, h('h2', {}, 'The rooms could not be loaded'), h('p', {}, error.message), button('Try again', load, 'primary')));
    } finally {
      results.removeAttribute('aria-busy');
      if (number === request) timer = setTimeout(() => { if (document.visibilityState === 'visible') load(); }, REFRESH);
    }
  }

  function draw({ rooms, more }) {
    const live = rooms.filter(room => room.state !== 'offline');
    const earlier = rooms.filter(room => room.state === 'offline');
    const searching = filter.q || filter.category;
    put(results,
      live.length > 0 && [h('h2', {}, 'Live now'), h('div', { class: 'cards' }, live.map(card))],
      live.length === 0 && h('div', { class: 'empty' }, h('span', { class: 'empty-mark', 'aria-hidden': 'true' }, icon('live')),
        h('h2', {}, searching ? 'Nothing live matches this' : 'Nobody is live right now'),
        h('p', {}, searching ? 'Try another word or category.' : 'Broadcasts appear here as soon as somebody goes live.'),
        !searching && button('Start a broadcast', () => app.go('/studio'), 'live')),
      earlier.length > 0 && [h('h2', {}, 'Live lately'), h('div', { class: 'list' }, earlier.map(row))],
      more && h('p', { class: 'hint' }, 'There are more rooms. Search or choose a category to find them.'));
  }

  const link = (room, kind, ...content) => h('a', { href: '/r/' + room.id, class: kind, onclick(event) { event.preventDefault(); app.go('/r/' + room.id); } }, content);

  function card(room) {
    return link(room, 'card', h('span', { class: 'cover cover-' + app.config.categories.indexOf(room.category) }, face(room.owner, 'large'),
      badge(room.state === 'live' ? 'Live' : 'Back soon', room.state === 'live' ? 'live' : 'warn'), h('span', { class: 'cover-viewers' }, icon('people'), String(room.viewers))),
      h('span', { class: 'card-title', dir: 'auto' }, room.title), h('span', { class: 'card-owner' }, h('bdi', {}, room.owner.name), ' · ', room.category));
  }

  function row(room) {
    return link(room, 'row', face(room.owner), h('span', { class: 'row-text' }, h('span', { class: 'card-title', dir: 'auto' }, room.title), h('span', { class: 'card-owner' }, h('bdi', {}, room.owner.name), ' · ', ago(room.lastLiveAt))));
  }

  const seen = () => { if (document.visibilityState === 'visible') load(); };
  document.addEventListener('visibilitychange', seen);
  drawChips();
  load();

  return {
    title: '',
    element: h('div', { class: 'page' }, h('header', { class: 'page-head' }, h('h1', {}, 'Discover'), h('div', { class: 'search' }, icon('search'), search)), chips, results),
    close() {
      request++;
      clearTimeout(timer);
      clearTimeout(typing);
      document.removeEventListener('visibilitychange', seen);
    }
  };
}

const skeletons = () => h('div', { class: 'cards', 'aria-label': 'Loading' }, [1, 2, 3, 4].map(() => h('span', { class: 'card skeleton' }, h('span', { class: 'cover' }), h('span', { class: 'line' }), h('span', { class: 'line short' }))));
