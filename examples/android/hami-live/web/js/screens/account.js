// Signing in, and everything about the own account and rooms.
import { api } from '../api.js';
import { ago, ask, badge, button, choice, face, field, h, icon, menu, put, sure, toast } from '../ui.js';
import { shareRoom } from './room.js';

export function account(app) {
  const element = h('div', { class: 'page account' });
  const draw = () => app.hasAccount ? own() : enter();

  // --- signing in -------------------------------------------------------------------

  function enter(creating = false) {
    const limits = app.config.limits;
    const username = h('input', { type: 'text', autocomplete: 'username', autocapitalize: 'none', spellcheck: false, maxLength: creating ? 32 : 254 });
    const password = h('input', { type: 'password', autocomplete: creating ? 'new-password' : 'current-password', maxLength: 128 });
    // A typing mistake in a new password would lock its owner out.
    const reveal = h('label', { class: 'check' }, h('input', { type: 'checkbox', onchange: event => { password.type = event.target.checked ? 'text' : 'password'; } }), 'Show the password');
    const name = h('input', { type: 'text', autocomplete: 'nickname', maxLength: limits.name });
    const problem = h('p', { class: 'problem', role: 'alert' });
    // If the answer to a sign-up was lost, the account may exist already.
    let unsure = '';
    async function send(body) {
      try {
        return await api('POST', creating ? '/auth/signup' : '/auth/login', body);
      } catch (error) {
        if (error.code === 'USERNAME_TAKEN' && unsure === body.username) return api('POST', '/auth/login', body);
        if (error.code === 'OFFLINE') unsure = body.username;
        throw error;
      }
    }
    const submit = h('button', { type: 'submit', class: 'button primary wide' }, creating ? 'Create account' : 'Sign in');
    const form = h('form', {
      class: 'form',
      async onsubmit(event) {
        event.preventDefault();
        if (submit.disabled) return;
        submit.disabled = true;
        problem.textContent = '';
        try {
          const { user } = await send(
            { username: username.value, password: password.value, ...(creating ? { displayName: name.value } : {}) });
          app.setUser(user);
          const next = app.afterSignIn;
          app.afterSignIn = '';
          if (next) app.go(next, { replace: true });
          else draw();
        } catch (error) {
          problem.textContent = error.message;
          submit.disabled = false;
        }
      }
    },
    creating && field('Your name', name, 'This is what others see.'),
    field('User name', username, creating && 'Letters a to z, digits, _ and -. You sign in with it.'),
    field('Password', password, creating && 'At least ' + limits.password + ' characters.'), reveal,
    creating && !app.config.capabilities.passwordRecovery && h('p', { class: 'hint' }, 'Please keep your password safe. This service cannot send you a new one; only the people who run it can reset it.'),
    problem, submit);
    put(element, h('h1', {}, creating ? 'Create your account' : 'Welcome to Hami Live'),
      h('div', { class: 'tabs', role: 'group', 'aria-label': 'Sign in or create an account' },
        h('button', { type: 'button', 'aria-pressed': String(!creating), onclick: () => enter(false) }, 'Sign in'), h('button', { type: 'button', 'aria-pressed': String(creating), onclick: () => enter(true) }, 'Create account')),
      form, app.user ? guest() : h('p', { class: 'hint' }, 'You can watch public broadcasts without an account.'), about());
  }

  function guest() {
    return h('section', { class: 'card-box' }, h('div', { class: 'person' }, face(app.user), h('span', { dir: 'auto' }, app.user.name), badge('Guest'), button('Change name', rename, 'quiet small')),
      h('p', { class: 'hint' }, 'You are using Hami Live as a guest. Signing in replaces this guest.'));
  }

  async function rename() {
    const name = h('input', { type: 'text', value: app.user.name, maxLength: app.config.limits.name });
    await form('Your name', [field('Name', name)], 'Save', async () => { app.setUser((await api('PATCH', '/account', { displayName: name.value })).user); draw(); });
  }

  // A dialog whose button sends something. It stays open if that fails.
  function form(title, content, label, send, kind = 'primary') {
    const problem = h('p', { class: 'problem', role: 'alert' });
    return ask({
      title, content: h('div', { class: 'form' }, content, problem),
      buttons: [['Cancel', null, 'quiet'], [label, async () => {
        try { await send(); return true; } catch (error) { problem.textContent = error.message; return undefined; }
      }, kind]]
    });
  }

  // --- the own account ------------------------------------------------------------------

  function own() {
    const { user } = app;
    const rooms = h('div', { class: 'list' }, h('p', { class: 'loading' }, 'Loading your rooms…'));
    put(element,
      h('header', { class: 'profile' }, face(user, 'large'), h('div', {}, h('h1', { dir: 'auto' }, user.name), h('p', {}, '@' + user.username, user.isAdmin && [' ', badge('Admin', 'admin')]), user.bio && h('p', { class: 'bio', dir: 'auto' }, user.bio)), button('Edit', edit, 'quiet small')),
      h('section', {}, h('div', { class: 'section-head' }, h('h2', {}, 'My rooms'), button('New room', () => editRoom(null, load), 'quiet small')), rooms),
      user.isAdmin && h('section', {}, h('h2', {}, 'Administration'), button('Reports and broadcasts', () => app.go('/admin'), 'quiet')),
      h('section', {}, h('h2', {}, 'Security'), h('div', { class: 'button-row' }, button('Change password', changePassword, 'quiet'),
        button('Sign out', signOut, 'quiet'), button('Sign out on all devices', everywhere, 'quiet'), button('Delete account', remove, 'danger-text'))),
      about());
    async function load() {
      try {
        const list = (await api('GET', '/rooms/mine')).rooms;
        put(rooms, list.length ? list.map(row) : h('p', { class: 'hint' }, 'You have no rooms yet. You can also create one when you go live.'));
      } catch (error) {
        put(rooms, h('p', { class: 'problem' }, error.message));
      }
    }
    function row(room) {
      const state = { live: badge('Live', 'live'), interrupted: badge('Back soon', 'warn') }[room.state] || h('span', { class: 'hint' }, room.lastLiveAt ? 'Live ' + ago(room.lastLiveAt) : 'Never live');
      return h('div', { class: 'row' }, h('a', { href: '/r/' + room.id, class: 'row-text', onclick(event) { event.preventDefault(); app.go('/r/' + room.id); } },
        h('span', { class: 'card-title', dir: 'auto' }, room.title), h('span', { class: 'card-owner' }, room.isOwner ? '' : [h('bdi', {}, room.owner.name), ' · '], state, room.visibility === 'private' && [' ', badge('Private')])),
      room.isOwner && h('button', { type: 'button', class: 'round', title: 'Options', 'aria-label': 'Options for ' + room.title, onclick: () => options(room) }, icon('more')));
    }
    async function options(entry) {
      const { room } = await api('GET', '/rooms/' + entry.id);
      menu(room.title, [
        ['live', 'Go live', () => app.go('/studio/' + room.id)],
        ['chat', 'Edit', () => editRoom(room, load)],
        ['share', 'Share', () => shareRoom(room)],
        room.visibility === 'private' && ['lock', room.invite ? 'New invitation link (the old one stops working)' : 'Create an invitation link', () => invite(room)],
        ['bin', 'Delete', async () => {
          if (!await sure('Delete “' + room.title + '”?', 'The room, its chat and a running broadcast are gone for good.', 'Delete')) return;
          await api('DELETE', '/rooms/' + room.id);
          toast('The room was deleted.', 'good');
          load();
        }, 'danger']
      ]);
    }
    load();
  }

  async function invite(room) {
    if (room.invite && !await sure('Make a new link?', 'People with the old link who have not joined yet cannot use it any more.', 'New link', 'primary')) return;
    const { code } = await api('POST', '/rooms/' + room.id + '/invite');
    await shareRoom({ ...room, invite: code });
  }

  async function editRoom(room, done) {
    const { limits, categories } = app.config;
    const title = h('input', { type: 'text', value: room?.title || '', maxLength: limits.title });
    const description = h('textarea', { rows: 3, value: room?.description || '', maxLength: limits.description });
    const category = choice('category', categories.map(name => [name, name]), room?.category || categories[0]);
    const visibility = choice('visibility', [['public', 'Everybody'], ['private', 'Only people I invite']], room?.visibility || 'public');
    const chat = choice('chat', [['everyone', 'Everybody'], ['accounts', 'Only people with an account'], ['off', 'Nobody']], room?.chat || 'everyone');
    await form(room ? 'Edit room' : 'New room', [field('Title', title), field('Description', description), field('Category', category), field('Who can watch', visibility), field('Who can write', chat)], 'Save', async () => {
      const body = { title: title.value, description: description.value, category: category.value, visibility: visibility.value, chat: chat.value };
      await (room ? api('PATCH', '/rooms/' + room.id, body) : api('POST', '/rooms', body));
      done();
    });
  }

  async function edit() {
    const { limits } = app.config;
    const name = h('input', { type: 'text', value: app.user.name, maxLength: limits.name });
    const bio = h('textarea', { rows: 2, value: app.user.bio, maxLength: limits.bio });
    const forget = h('input', { type: 'checkbox' });
    await form('Your profile', [field('Name', name), field('About you', bio), app.user.email && h('label', { class: 'check' }, forget, 'Delete my e-mail address ' + app.user.email + '. After that I sign in with my user name @' + app.user.username + '.')], 'Save', async () => {
      app.setUser((await api('PATCH', '/account', { displayName: name.value, bio: bio.value, ...(forget.checked ? { email: '' } : {}) })).user);
      draw();
    });
  }

  async function changePassword() {
    const current = h('input', { type: 'password', autocomplete: 'current-password', maxLength: 128 });
    const next = h('input', { type: 'password', autocomplete: 'new-password', maxLength: 128 });
    const done = await form('Change password', [field('Current password', current), field('New password', next, 'At least ' + app.config.limits.password + ' characters. You are signed out on all other devices.')], 'Change', () => api('POST', '/account/password', { current: current.value, password: next.value }));
    if (done) toast('Your password was changed.', 'good');
  }

  async function signOut() {
    await api('DELETE', '/session');
    app.setUser(null);
    draw();
  }

  async function everywhere() {
    if (!await sure('Sign out on all devices?', 'Also on this one.', 'Sign out', 'primary')) return;
    await api('DELETE', '/sessions');
    app.setUser(null);
    draw();
  }

  async function remove() {
    const password = h('input', { type: 'password', autocomplete: 'current-password', maxLength: 128 });
    const done = await form('Delete your account?', [h('p', {}, 'Your rooms, your messages and your profile are deleted for good.'), field('Your password', password)], 'Delete for good', () => api('DELETE', '/account', { password: password.value }), 'danger');
    if (!done) return;
    app.setUser(null);
    toast('Your account was deleted.', 'good');
    draw();
  }

  function about() {
    const { links = {} } = app.config;
    const names = { privacy: 'Privacy', terms: 'Rules', contact: 'Contact' };
    return h('footer', { class: 'about' }, Object.keys(names).filter(name => links[name]).map(name => [h('a', { href: links[name], target: '_blank', rel: 'noopener noreferrer' }, names[name]), ' · ']), 'Hami Live ' + app.config.version);
  }

  draw();
  return { title: app.hasAccount ? 'You' : 'Sign in', element };
}
