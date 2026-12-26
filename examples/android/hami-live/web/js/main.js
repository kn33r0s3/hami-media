// Hami Live's page: who is using it, which screen is open, and how to move.
import HamiClient from 'hami-media-client';
import { api, hooks } from './api.js';
import { isApp } from './native.js';
import { account } from './screens/account.js';
import { admin } from './screens/admin.js';
import { discover } from './screens/discover.js';
import { studio } from './screens/studio.js';
import { watch } from './screens/watch.js';
import { button, h, icon, put } from './ui.js';

const API = 1; // the version of the server's interface that this page understands

// A screen is a function (app, ...parts of the address) that returns
// { element, title, full?, close?(), mayLeave?() }.
const SCREENS = [
  [/^\/$/, discover, 'home'],
  [/^\/r\/([\w-]{1,64})\/?$/, watch, 'home'],
  [/^\/studio(?:\/([\w-]{1,64}))?\/?$/, studio, 'studio'],
  [/^\/you\/?$/, account, 'you'],
  [/^\/admin\/?$/, admin, 'you']
];

const root = document.getElementById('app');
const view = h('main', { class: 'view', id: 'view' });
const nav = h('nav', { class: 'nav', 'aria-label': 'Main' });
let screen = null;
let path = '';

export const app = {
  HamiClient,
  user: null,
  config: null,

  setUser(user) {
    this.user = user;
    drawNav();
  },

  // Watching and chatting work without an account.
  async ensureUser() {
    if (!this.user) this.setUser((await api('POST', '/session/guest', {})).user);
    return this.user;
  },

  // Opens the sign-in page, and comes back to this address afterwards.
  signIn(next = location.pathname + location.hash) {
    this.afterSignIn = next;
    return this.go('/you');
  },

  get hasAccount() {
    return this.user?.kind === 'account';
  },

  async go(to, { replace = false } = {}) {
    if (screen?.mayLeave && !await screen.mayLeave()) return false;
    const depth = (history.state?.depth || 0) + (replace ? 0 : 1);
    history[replace ? 'replaceState' : 'pushState']({ depth }, '', to);
    open();
    return true;
  },

  // Back inside the app, or to the start page if this was the first page.
  back() {
    if (history.state?.depth > 0) history.back();
    else this.go('/', { replace: true });
  },

  // The open screen has a new address.
  rename(to) {
    history.replaceState(history.state, '', to);
    path = location.pathname;
  },

  // Shows the same address again, for example after signing in.
  reload() {
    open();
  },

  title(text) {
    document.title = text ? text + ' · Hami Live' : 'Hami Live';
  }
};

function drawNav() {
  const here = SCREENS.find(([pattern]) => pattern.test(location.pathname))?.[2];
  const entry = (name, to, symbol, label, kind = '') => h('a', {
    href: to, class: 'nav-item ' + kind, 'aria-current': here === name ? 'page' : undefined,
    onclick(event) { event.preventDefault(); app.go(to); }
  }, icon(symbol), h('span', {}, label));
  put(nav, h('a', { href: '/', class: 'brand', onclick(event) { event.preventDefault(); app.go('/'); } }, h('span', { class: 'mark', 'aria-hidden': 'true' }, 'H'), 'Hami Live'),
    entry('home', '/', 'home', 'Discover'), entry('studio', '/studio', 'live', 'Go live', 'live'), entry('you', '/you', 'person', app.hasAccount ? 'You' : 'Sign in'));
}

function open() {
  screen?.close?.();
  path = location.pathname;
  const [pattern, make] = SCREENS.find(([entry]) => entry.test(path)) || [];
  screen = make ? make(app, ...pattern.exec(path).slice(1)) : missing();
  document.body.classList.toggle('full', Boolean(screen.full));
  app.title(screen.title);
  put(view, screen.element);
  drawNav();
  window.scrollTo(0, 0);
}

function missing() {
  return { title: 'Not found', element: h('div', { class: 'page notice' }, h('h1', {}, 'This page does not exist'), button('Go to Discover', () => app.go('/'), 'primary')) };
}

window.addEventListener('popstate', async () => {
  const to = location.pathname + location.hash;
  if (screen?.mayLeave && to !== path) {
    // Stay on this address until the person has decided.
    const leaving = screen;
    history.pushState({ depth: (history.state?.depth || 0) + 1 }, '', path);
    if (!await leaving.mayLeave()) return;
    history.replaceState({ depth: history.state?.depth || 0 }, '', to);
  }
  open();
});

// The browser kept this page while another one was open. Its connections are closed.
window.addEventListener('pageshow', event => { if (event.persisted && screen) open(); });

// The Android back button. Answers whether the page used it.
window.HamiLiveBack = () => {
  const dialog = [...document.querySelectorAll('dialog[open]')].at(-1);
  if (dialog) dialog.close();
  else if (location.pathname === '/' && !screen?.mayLeave) return false;
  else app.back();
  return true;
};

// The Android app opens a shared link.
window.HamiLiveOpen = address => { app.go(address); };

hooks.onSignedOut = () => {
  if (app.user) app.setUser(null);
};

// The keyboard leaves little room on a phone.
const writes = target => target.matches?.('input:not([type="checkbox"]), textarea');
document.addEventListener('focusin', event => document.body.classList.toggle('typing', writes(event.target)));
document.addEventListener('focusout', () => document.body.classList.remove('typing'));

let again = null;

async function begin() {
  clearTimeout(again);
  document.body.classList.toggle('in-app', isApp);
  try {
    const config = await api('GET', '/config');
    if (config.app !== 'hami-live' || config.api !== API) throw new Error('This version of Hami Live does not fit the server. Please ' + (isApp ? 'update the app.' : 'reload the page.'));
    app.config = config;
    app.setUser(config.user);
    put(root, view, nav);
    open();
  } catch (error) {
    put(root, h('div', { class: 'page notice' }, h('span', { class: 'mark', 'aria-hidden': 'true' }, 'H'), h('h1', {}, 'Hami Live cannot start'), h('p', {}, error.message), button('Try again', begin, 'primary')));
    if (error.code) again = setTimeout(begin, 10000);
  }
}

begin();
