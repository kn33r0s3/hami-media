// Watching one broadcast: stage, chat, and what to do when something fails.
import { api } from '../api.js';
import { Chat } from '../chat.js';
import { RoomFeed } from '../feed.js';
import { isApp, keepAwake } from '../native.js';
import { Stage } from '../stage.js';
import { Viewer } from '../viewer.js';
import { ago, ask, badge, button, count, face, field, h, icon, iconButton, menu, put, setIcon, sure, toast } from '../ui.js';
import { messageMenu, report, shareRoom } from './room.js';

const TEXTS = {
  connecting: ['Connecting…'], authenticating: ['Opening the broadcast…'], joining: ['Waiting for the picture…'], reconnecting: ['Connecting again…'],
  degraded: ['Weak connection'], failed: ['No connection']
};
const HIDDEN = 10000; // the Android app stops watching after this time in the background

export function watch(app, roomId) {
  let room = null;
  let feed = null;
  let viewer = null;
  let chat = null;
  let closed = false;
  let paused = false;
  let hiddenTimer = null;
  let connection = 'connecting';
  let present = null; // the hosts whose studio is open
  let streamList = [];
  let selectedPublishers = [];
  let manuallySelected = false;

  const stage = new Stage({ person: id => room?.stage.find(host => host.id === id) || { id, name: 'Host' }, onBlocked: () => { sound(false); toast('Tap the speaker to hear the sound.'); } });
  const veil = h('div', { class: 'veil', role: 'status' });
  const head = h('div', { class: 'room-head' });
  const pills = h('div', { class: 'pills' });
  const side = h('aside', { class: 'side' });
  const soundButton = iconButton('sound', 'Turn the sound off', () => sound(!stage.sound));
  const streamsButton = iconButton('people', 'Choose streams to watch', chooseStreams);
  const chatButton = iconButton('chat', 'Hide the chat', () => { element.classList.toggle('no-chat'); setIcon(chatButton, 'chat', element.classList.contains('no-chat') ? 'Show the chat' : 'Hide the chat'); }, 'chat-toggle');
  const handButton = iconButton('hand', 'Ask to join the stage', askForSeat);
  const tools = h('div', { class: 'tools' }, soundButton, streamsButton, iconButton('gauge', 'Picture and data', quality), handButton, chatButton, iconButton('share', 'Share', () => shareRoom(room)), iconButton('more', 'More', more));
  const element = h('div', { class: 'watch' },
    h('div', { class: 'theatre' }, stage.element, veil, h('header', { class: 'bar' }, iconButton('back', 'Back', () => app.back()), head, pills), tools), side);

  function sound(on) {
    stage.setSound(on);
    setIcon(soundButton, on ? 'sound' : 'silent', on ? 'Turn the sound off' : 'Turn the sound on');
  }

  // --- the room ----------------------------------------------------------------

  async function enter() {
    clearTimeout(hiddenTimer);
    tools.hidden = false;
    delete veil.dataset.key;
    say('Opening the room…');
    try {
      const invite = /^#invite=([\w-]{8,64})$/.exec(location.hash)?.[1];
      if (invite && app.hasAccount) {
        room = (await api('POST', '/rooms/' + roomId + '/join', { invite })).room;
        app.rename('/r/' + roomId);
      } else {
        room = (await api('GET', '/rooms/' + roomId)).room;
      }
    } catch (error) {
      if (closed) return;
      if (location.hash.startsWith('#invite=') && !app.hasAccount && error.code === 'ROOM_NOT_FOUND') return invited();
      return over(error.code === 'OFFLINE' ? 'No connection' : 'This room is not available', error.message, error.code === 'OFFLINE' && button('Try again', enter, 'primary'));
    }
    if (closed) return;
    app.title(room.title);
    try {
      await app.ensureUser();
    } catch (error) {
      return over('No connection', error.message, button('Try again', enter, 'primary'));
    }
    if (closed) return;
    await refreshStreams();
    if (closed) return;
    draw();
    if (!room.broadcast || room.broadcast.state === 'ended') return offline();
    chat = new Chat({ roomId, me: () => app.user, limit: app.config.limits.message, onMenu: message => messageMenu(app, room, room.you, message, chat) });
    put(side, chat.element);
    listen();
    play();
  }

  function listen() {
    feed?.close();
    feed = new RoomFeed(roomId, {
      on: {
        connection: state => { connection = state; allowChat(); },
        hello: ({ room: next, messages, hosts }) => { room = next; present = hosts; chat.load(messages); update(); },
        room: change => { Object.assign(room, change); update(); },
        stage: ({ stage: hosts }) => { room.stage = hosts; stage.rename(); update(); refreshStreams().catch(error => toast(error.message, 'bad')); },
        you: you => { const before = room.you; room.you = you; if (you.stage !== before.stage) seat(you.stage); update(); },
        viewers: ({ viewers, hosts }) => { room.viewers = viewers; present = hosts; drawPills(); show(); },
        broadcast: broadcast => { room.broadcast = broadcast; update(); },
        'stream-access': () => { refreshStreams().catch(error => toast(error.message, 'bad')); },
        message: message => chat.add(message),
        'message-removed': removed => chat.remove(removed),
        gone: (code, message) => {
          stop();
          if (code === 'SESSION_REQUIRED') return over('You are signed out', message, button('Watch as a guest', enter, 'primary'));
          over(code === 'REMOVED_FROM_ROOM' ? 'You cannot watch this room' : 'This room is closed', message);
        }
      }
    });
  }

  function update() {
    draw();
    allowChat();
    if (room.broadcast?.state === 'ended') {
      viewer?.stop();
      viewer = null;
      return ended();
    }
    if (!viewer && !paused) {
      // The host is on air again.
      tools.hidden = false;
      play();
    }
    viewer?.setBroadcast(room.broadcast?.state || 'live');
    show();
  }

  function allowChat() {
    if (!chat) return;
    const { canChat } = room.you;
    const over = room.broadcast?.state === 'ended';
    chat.set({
      allowed: canChat && !over, connected: connection === 'open' || connection === 'connecting',
      reason: canChat && !over ? '' : over ? 'The broadcast has ended.' : room.chat === 'off' ? 'The host has turned the chat off.' : room.chat === 'accounts' ? 'Sign in to write in this room.' : ''
    });
  }

  // --- the picture ---------------------------------------------------------------

  function play() {
    viewer = new Viewer({
      HamiClient: app.HamiClient, onChange: show,
      publishers: selectedPublishers,
      getToken: publishers => api('POST', '/rooms/' + roomId + '/token', { role: 'subscribe', publishers: publishers || [] })
    });
    viewer.start({ soundOnly: Boolean(savedChoice()) });
    keepAwake(true);
  }

  async function refreshStreams() {
    const { streams = [] } = await api('GET', '/rooms/' + roomId + '/streams');
    streamList = streams;
    const allowed = streams.filter(stream => stream.allowed).map(stream => stream.id);
    selectedPublishers = manuallySelected ? selectedPublishers.filter(id => allowed.includes(id)) : allowed;
    streamsButton.hidden = streams.length < 2;
    await viewer?.setPublishers(selectedPublishers);
  }

  async function chooseStreams() {
    const allowed = streamList.filter(stream => stream.allowed).map(stream => stream.id);
    const chosen = new Set(selectedPublishers);
    const choices = streamList.map(stream => {
      const check = h('input', {
        type: 'checkbox', checked: chosen.has(stream.id), disabled: !stream.allowed,
        onchange: event => event.target.checked ? chosen.add(stream.id) : chosen.delete(stream.id)
      });
      return h('label', { class: 'check' }, check, h('span', {}, stream.name, stream.allowed ? '' : ' — invitation required'));
    });
    const result = await ask({
      title: 'Choose streams',
      text: 'Each checked creator uses one video and one audio track. You can watch up to ' + allowed.length + ' streams you are allowed to receive.',
      content: field('Available creators', h('div', { class: 'form' }, choices)),
      buttons: [['Cancel', null, 'quiet'], ['Watch all allowed', () => allowed, 'quiet'], ['Apply selection', () => [...chosen], 'primary']]
    });
    if (result === null) return;
    manuallySelected = true;
    selectedPublishers = result;
    await viewer?.setPublishers(selectedPublishers);
  }

  function show() {
    if (!viewer || closed || paused || room.broadcast?.state === 'ended') return;
    stage.update([...viewer.tiles.values()]);
    const { state, message } = viewer;
    element.dataset.state = state;
    drawPills();
    if (state === 'playing') return say('');
    if (state === 'waiting' || away()) return say(away() ? 'The host is away for a moment' : 'The broadcast starts soon', 'The picture appears by itself.');
    const [title] = TEXTS[state] || ['Connecting…'];
    say(title, message, state === 'failed' && button('Try again', () => viewer.retry(), 'primary'), state === 'degraded');
  }

  // A host whose phone died is gone long before the connection says so.
  const away = () => room.broadcast?.state === 'interrupted' || (connection === 'open' && present?.length === 0 && viewer?.state !== 'failed' && viewer?.state !== 'playing');

  function say(title, text = '', extra = null, light = false) {
    const key = title + text;
    if (veil.dataset.key === key) return;
    veil.dataset.key = key;
    veil.className = 'veil ' + (title ? light ? 'light' : 'shown' : '');
    put(veil, title && h('strong', {}, title), text && h('span', {}, text), extra);
  }

  function over(title, text, extra) {
    delete veil.dataset.key;
    say(title, text, h('div', { class: 'veil-buttons' }, extra, button('Discover', () => app.go('/'), 'quiet')));
    tools.hidden = true;
    put(pills);
  }

  function invited() {
    over('You are invited to a private room', 'Please sign in to open it. An account takes a few seconds.', button('Sign in', () => app.signIn(), 'primary'));
  }

  function offline() {
    draw();
    over(room.title, room.lastLiveAt ? 'Not live right now. The last broadcast was ' + ago(room.lastLiveAt) + '.' : 'Not live right now.', room.isOwner && button('Go live', () => app.go('/studio/' + roomId), 'live'));
    // The page notices by itself when the broadcast starts.
    hiddenTimer = setTimeout(async () => {
      const next = await api('GET', '/rooms/' + roomId).catch(() => null);
      if (closed) return;
      if (next?.room.broadcast && next.room.broadcast.state !== 'ended') { tools.hidden = false; enter(); } else if (next) { room = next.room; offline(); } else offline();
    }, 15000);
  }

  function ended() {
    keepAwake(false);
    stage.update([]);
    const reason = { host: 'Thank you for watching.', host_away: 'The host did not come back.', admin: 'It was ended by the people who run this service.' }[room.broadcast.reason] || '';
    over('This broadcast has ended', reason);
  }

  function stop() {
    feed?.close();
    viewer?.stop();
    keepAwake(false);
    clearTimeout(hiddenTimer);
  }

  // --- what one can press ----------------------------------------------------------

  function draw() {
    put(head, face(room.owner), h('div', {}, h('strong', { dir: 'auto' }, room.title), h('span', {}, h('bdi', {}, room.owner.name), ' @' + room.owner.username)));
    drawPills();
    const { stage: seatState, role } = room.you;
    handButton.hidden = role === 'owner' || !app.config.capabilities.cohosts || !room.broadcast || room.broadcast.state === 'ended';
    handButton.classList.toggle('on', seatState === 'pending' || seatState === 'approved');
    setIcon(handButton, seatState === 'approved' ? 'live' : 'hand', { approved: 'Go on stage', pending: 'Withdraw your request' }[seatState] || 'Ask to join the stage');
  }

  function drawPills() {
    const state = viewer?.state === 'playing' ? 'live' : room.broadcast?.state;
    // Not “live” over a picture that stands still.
    const stuck = ['reconnecting', 'failed'].includes(viewer?.state) || (viewer && away());
    put(pills, state === 'live' && !stuck && badge('Live', 'live'), (state === 'interrupted' || (state === 'live' && stuck)) && badge(viewer?.state === 'failed' ? 'No picture' : 'Back soon', 'warn'), room.visibility === 'private' && badge('Private'),
      (state === 'live' || state === 'interrupted') && h('span', { class: 'pill', title: count(room.viewers, 'person is watching', 'people are watching') }, icon('people'), String(room.viewers)));
  }

  function seat(state) {
    if (state === 'approved') {
      menu('You may join the stage', [['live', 'Go on stage now', () => app.go('/studio/' + roomId)], ['close', 'Give the seat back', () => api('DELETE', '/rooms/' + roomId + '/stage')]]);
    } else if (state === 'declined') toast('The host did not accept your request this time.');
  }

  async function askForSeat() {
    if (!app.hasAccount) {
      return menu('Join the stage', [['person', 'Sign in or create an account', () => app.signIn('/r/' + roomId)]]);
    }
    try {
      if (room.you.stage === 'approved') return seat('approved');
      if (room.you.stage === 'pending') {
        await api('DELETE', '/rooms/' + roomId + '/stage');
        return toast('Your request was withdrawn.');
      }
      await api('POST', '/rooms/' + roomId + '/stage');
      toast('Your request was sent to the host.', 'good');
    } catch (error) {
      toast(error.message, 'bad');
    }
  }

  function savedChoice() {
    try { return localStorage.getItem('sound-only') === '1'; } catch { return false; }
  }

  function quality() {
    const choose = on => {
      try { localStorage.setItem('sound-only', on ? '1' : '0'); } catch { /* the choice lasts for this broadcast */ }
      return viewer?.setSoundOnly(on);
    };
    const { stats } = viewer || {};
    menu('Picture and data', [
      ['camera', 'Automatic: the best picture for your connection' + (viewer?.soundOnly ? '' : ' ✓'), () => choose(false)],
      ['sound', 'Sound only: uses very little data' + (viewer?.soundOnly ? ' ✓' : ''), () => choose(true)],
      stats && ['gauge', 'Now: ' + stats.kbps + ' kbit/s' + (stats.width ? ', ' + stats.width + ' × ' + stats.height : ''), () => {}, 'info']
    ]);
  }

  function more() {
    menu(room.title, [
      room.description && ['chat', room.description, () => {}, 'info'],
      ['people', 'Hosts: ' + room.stage.map(host => host.name).join(', '), () => {}, 'info'],
      room.isOwner && ['live', 'Open the studio', () => app.go('/studio/' + roomId)],
      room.you.role === 'member' && ['close', 'Leave this private room', async () => { await api('DELETE', '/rooms/' + roomId + '/membership'); app.go('/'); }],
      room.you.canModerate && !room.isOwner && ['shield', 'End this broadcast', async () => { if (await sure('End this broadcast?', 'It ends for everybody, also for the host.', 'End broadcast')) await api('DELETE', '/rooms/' + roomId + '/broadcast'); }, 'danger'],
      !room.isOwner && ['flag', 'Report this broadcast', () => report(app, room)]
    ]);
  }

  // --- the app goes to the background ------------------------------------------------

  // A browser tab may go on playing sound. The Android app stops, because the
  // system would freeze it anyway.
  const visibility = () => {
    if (!isApp || (!viewer && !paused)) return;
    clearTimeout(hiddenTimer);
    if (document.visibilityState === 'hidden') {
      hiddenTimer = setTimeout(() => { paused = true; viewer.stop(); }, HIDDEN);
    } else if (paused) {
      paused = false;
      if (room.broadcast && room.broadcast.state !== 'ended') play();
    }
  };
  document.addEventListener('visibilitychange', visibility);
  const leavePage = () => stop();
  window.addEventListener('pagehide', leavePage);

  enter();
  return {
    title: '', full: true, element,
    close() {
      closed = true;
      stop();
      document.removeEventListener('visibilitychange', visibility);
      window.removeEventListener('pagehide', leavePage);
    }
  };
}
