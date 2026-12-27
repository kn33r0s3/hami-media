// The studio: prepare camera and microphone, go live, talk with the audience,
// and end the broadcast.
import { api } from '../api.js';
import { makeCard } from '../card.js';
import { Chat } from '../chat.js';
import { RoomFeed } from '../feed.js';
import { allowed, isApp, keepAwake, openSettings } from '../native.js';
import { COLOR_LOOKS, DEEPAR_EFFECTS, EffectPipeline, isDeepAREffect } from '../effects.js';
import { Publisher, QUALITIES } from '../publisher.js';
import { Stage } from '../stage.js';
import { Viewer } from '../viewer.js';
import { action, ask, badge, button, choice, clock, count, face, field, h, icon, iconButton, menu, put, setIcon, sure, toast } from '../ui.js';
import { messageMenu, removePerson, shareRoom } from './room.js';

const isPhone = () => isApp || matchMedia('(pointer: coarse) and (hover: none)').matches;
// Three picture sizes at once work with this format of the encoder only.
const canAdapt = () => Boolean(globalThis.RTCRtpSender?.getCapabilities?.('video')?.codecs.some(codec => codec.mimeType === 'video/H264' && /42001f/.test(codec.sdpFmtpLine || '')));

export function studio(app, roomId) {
  if (!app.hasAccount) return signInFirst(app, roomId);
  let room = null;
  let feed = null;
  let others = null; // the pictures of the co-hosts
  let chat = null;
  let closed = false;
  let onAir = false;
  let leaving = false;
  let clockOffset = 0;
  let timer = null;
  let meter = null;
  const id = crypto.randomUUID(); // this place, in case the same person continues on another device
  const element = h('div', { class: 'studio' });

  const effects = new EffectPipeline();
  let selectedEffect = 'none';
  let deeparLicense = '';
  let effectWork = Promise.resolve();
  let effectRevision = 0;
  let effectPreview = null;
  let effectPreviewTrack = null;
  let effectPreviewAudio = [];
  const previewStream = () => {
    const track = effects.activeTrack;
    if (!track) {
      effectPreview = null;
      effectPreviewTrack = null;
      effectPreviewAudio = [];
      return publisher.stream;
    }
    const audio = publisher.stream.getAudioTracks();
    if (track !== effectPreviewTrack || audio.length !== effectPreviewAudio.length || audio.some((entry, index) => entry !== effectPreviewAudio[index])) {
      effectPreview = new MediaStream([track, ...audio]);
      effectPreviewTrack = track;
      effectPreviewAudio = audio;
    }
    return effectPreview;
  };

  async function selectEffect(nextEffect) {
    const revision = ++effectRevision;
    const work = effectWork.catch(() => {}).then(async () => {
      if (closed || revision !== effectRevision) return false;
      if (nextEffect !== 'none' && !publisher.camera.on) {
        effects.stop();
        await publisher.setProcessedVideoTrack(null);
        return true;
      }
      const result = await effects.apply(nextEffect, publisher.stream, { licenseKey: deeparLicense });
      if (closed || revision !== effectRevision) return false;
      await publisher.setProcessedVideoTrack(result.videoTrack);
      selectedEffect = result.effectId;
      draw();
      return true;
    });
    effectWork = work.catch(() => {});
    try { return await work; } catch (error) {
      if (revision === effectRevision) toast(error.message || 'Could not apply effect.', 'bad');
      return false;
    }
  }

  function reapplyEffect() {
    if (selectedEffect === 'none') return Promise.resolve(true);
    return selectEffect(selectedEffect);
  }

  function makeEffectSelect() {
    return h('select', {
      'aria-label': 'Look or effect',
      value: selectedEffect,
      onchange: async event => {
        const next = event.target.value;
        if (!await selectEffect(next)) event.target.value = selectedEffect;
      }
    },
      h('optgroup', { label: 'Color looks' }, Object.values(COLOR_LOOKS).map(entry => h('option', { value: entry.id, selected: entry.id === selectedEffect }, entry.label))),
      h('optgroup', { label: 'DeepAR effects' }, Object.values(DEEPAR_EFFECTS).map(entry => h('option', { value: entry.id, disabled: !entry.available, selected: entry.id === selectedEffect }, entry.label))));
  }

  const token = () => api('POST', '/rooms/' + room.id + '/token', { role: 'publish', studio: id });
  const publisher = new Publisher({
    HamiClient: app.HamiClient, devices: navigator.mediaDevices, allowed, onChange: () => draw(),
    makeCard: text => makeCard(app.user.name, text, publisher.upright),
    getToken: async () => ({ ...await token(), displayName: app.user.name })
  });
  let draw = () => {};

  // --- before going live ------------------------------------------------------------

  async function prepare() {
    put(element, h('div', { class: 'page' }, h('p', { class: 'loading' }, 'Opening the studio…')));
    let mine = [];
    try {
      [mine, room] = await Promise.all([api('GET', '/rooms/mine').then(answer => answer.rooms.filter(entry => entry.isOwner)), roomId ? api('GET', '/rooms/' + roomId).then(answer => answer.room) : null]);
    } catch (error) {
      return put(element, h('div', { class: 'page notice' }, h('h1', {}, 'The studio cannot open'), h('p', {}, error.message), button('Try again', prepare, 'primary'), button('Discover', () => app.go('/'), 'quiet')));
    }
    if (closed) return;
    if (room && !room.you.canPublish) {
      return put(element, h('div', { class: 'page notice' }, h('h1', {}, 'You have no seat on this stage'), h('p', {}, 'Ask the host for a seat while the broadcast runs.'), button('Watch the broadcast', () => app.go('/r/' + roomId), 'primary')));
    }
    const owner = !room || room.you.role === 'owner';
    const running = room?.broadcast && room.broadcast.state !== 'ended';

    const video = h('video', { autoplay: true, playsInline: true, muted: true });
    video.srcObject = publisher.stream;
    const level = h('span', { class: 'level' });
    const notice = h('div', { class: 'preview-note', role: 'status' });
    const [mic, camera, flip] = deviceButtons(() => openDevices());
    const cameraChoice = h('select', { 'aria-label': 'Camera', onchange: () => publisher.useCamera({ id: cameraChoice.value }).then(reapplyEffect) });
    const preview = h('div', { class: 'preview' }, video, notice, h('div', { class: 'preview-tools' }, mic, h('span', { class: 'meter', 'aria-hidden': 'true' }, level), camera, flip));

    const limits = app.config.limits;
    const title = h('input', { type: 'text', maxLength: limits.title, value: room?.title || '', placeholder: 'What is your broadcast about?', autocomplete: 'off' });
    const category = choice('category', app.config.categories.map(name => [name, name]), room?.category || app.config.categories[0]);
    const visibility = choice('visibility', [['public', 'Everybody'], ['private', 'Only people I invite']], room?.visibility || 'public');
    const chatMode = choice('chat', [['everyone', 'Everybody'], ['accounts', 'Only people with an account'], ['off', 'Nobody']], room?.chat || 'everyone');
    const quality = choice('quality', Object.entries(QUALITIES).map(([name, { label }]) => [name, label]), publisher.quality, () => publisher.setPicture({ quality: quality.value }));
    const shape = choice('shape', [['upright', 'Upright, for phones'], ['wide', 'Wide']], isPhone() ? 'upright' : 'wide', () => publisher.setPicture({ upright: shape.value === 'upright' }));
    const saving = h('input', { type: 'checkbox', checked: true });
    const adapting = h('input', { type: 'checkbox' });
    const effectChoice = makeEffectSelect();
    const licenseInput = h('input', {
      type: 'password', autocomplete: 'off', value: deeparLicense,
      placeholder: 'DeepAR Web license key (not saved)',
      oninput: () => { deeparLicense = licenseInput.value; }
    });
    const which = choice('room', [['', 'A new room'], ...mine.map(entry => [entry.id, entry.title])], room?.id || '', () => app.go('/studio' + (which.value ? '/' + which.value : ''), { replace: true }));

    const start = action(h('button', { type: 'button', class: 'button live wide' }, icon('live'), !owner ? 'Go on stage' : running ? 'Continue the broadcast here' : 'Go live'), async () => {
      if (!publisher.microphone.on && !publisher.camera.on) throw new Error('Please turn on your camera or your microphone first.');
      if (owner) {
        const settings = { title: title.value, category: category.value, visibility: visibility.value, chat: chatMode.value };
        room = (await (room ? api('PATCH', '/rooms/' + room.id, settings) : api('POST', '/rooms', settings))).room;
        if (closed) return;
        room = (await api('POST', '/rooms/' + room.id + '/broadcast')).room;
        if (closed) return void api('DELETE', '/rooms/' + room.id + '/broadcast').catch(() => {});
      }
      if (closed) return;
      stopMeter();
      app.rename('/studio/' + room.id);
      perform({ pauseUnwatched: saving.checked, simulcast: adapting.checked && canAdapt() });
    });

    title.addEventListener('keydown', event => { if (event.key === 'Enter' && !event.isComposing) start.click(); });
    put(element, h('div', { class: 'page studio-setup' }, h('header', { class: 'page-head' }, iconButton('back', 'Back', () => app.back()), h('h1', {}, owner ? 'Go live' : 'Join the stage of ' + room.owner.name)),
      h('div', { class: 'studio-columns' }, preview, h('div', { class: 'form' },
        owner && [mine.length > 0 && field('Room', which), field('Title', title), h('div', { class: 'form-row' }, field('Category', category), field('Who can watch', visibility)), field('Who can write', chatMode)],
        h('details', { class: 'more-settings' }, h('summary', {}, 'Picture & effects'), h('div', { class: 'form' }, field('Camera', cameraChoice), h('div', { class: 'form-row' }, field('Quality', quality), field('Shape', shape)),
          field('Look or effect', effectChoice), field('DeepAR key (optional)', licenseInput),
          h('label', { class: 'check' }, saving, 'Send no picture while nobody is watching. This saves data and battery.'),
          canAdapt() && h('label', { class: 'check' }, adapting, 'Send three sizes, so that viewers with a slow connection get a smaller picture. Needs a fast connection and computer.'))),
        start))));

    draw = () => {
      const { camera: eye, microphone: ear } = publisher;
      const previewMedia = previewStream();
      if (video.srcObject !== previewMedia) video.srcObject = previewMedia;
      updateDevices(mic, camera, flip);
      video.classList.toggle('mirror', eye.facing !== 'environment');
      preview.classList.toggle('no-picture', !eye.on);
      const problem = (eye.wanted && eye.problem) || (ear.wanted && ear.problem);
      if (problem) {
        put(notice, h('p', {}, problem.message), button('Try again', openDevices, 'primary'), isApp && problem.code === 'DENIED' && button('Open settings', async () => openSettings(), 'quiet'));
      } else if (publisher.state === 'off') {
        put(notice, h('p', {}, 'Hami Live needs your camera and microphone. You decide what is sent: nothing is live before you press “' + (owner ? 'Go live' : 'Go on stage') + '”.'), button('Turn on camera and microphone', openDevices, 'primary'));
      } else put(notice, !eye.on && h('p', {}, 'Your camera is off. Viewers see your name.'));
    };

    async function openDevices() {
      await publisher.open({ quality: quality.value, upright: shape.value === 'upright' });
      if (closed) return publisher.closeDevices();
      await reapplyEffect();
      const cameras = await publisher.cameras();
      put(cameraChoice, h('option', { value: '' }, 'Automatic'), cameras.filter(entry => entry.id).map(entry => h('option', { value: entry.id }, entry.label)));
      flip.hidden = cameras.length < 2 && !isPhone();
      startMeter(level);
    }

    flip.hidden = true;
    draw();
    // Who allowed it before need not be asked again.
    if (await allowed('camera') && await allowed('microphone') && !closed && publisher.state === 'off') await openDevices();
  }

  // Each press does what the button says at that moment.
  function deviceButtons(open) {
    const turn = work => () => publisher.state === 'off' && open ? open() : work(publisher);
    return [iconButton('mic', 'Turn the microphone off', turn(({ microphone }) => publisher.setMicrophone(!(microphone.on && microphone.wanted)))),
      iconButton('camera', 'Turn the camera off', () => turn(({ camera }) => publisher.setCamera(!camera.on).then(() => { if (publisher.camera.wanted && publisher.camera.problem) toast(publisher.camera.problem.message, 'bad'); }))().then(reapplyEffect)),
      iconButton('flip', 'Switch the camera', () => publisher.flip().then(reapplyEffect))];
  }

  function updateDevices(mic, camera, flip) {
    const { camera: eye, microphone: ear } = publisher;
    const [hears, sees] = [ear.on && ear.wanted, eye.on];
    setIcon(mic, hears ? 'mic' : 'micoff', hears ? 'Turn the microphone off' : 'Turn the microphone on');
    setIcon(camera, sees ? 'camera' : 'cameraoff', sees ? 'Turn the camera off' : 'Turn the camera on');
    mic.classList.toggle('off', !hears);
    camera.classList.toggle('off', !sees);
    flip.disabled = !sees;
  }

  // Shows that the microphone hears something.
  function startMeter(level) {
    stopMeter();
    const [track] = publisher.stream.getAudioTracks();
    if (!track || !globalThis.AudioContext) return;
    const audio = new AudioContext();
    const analyser = audio.createAnalyser();
    analyser.fftSize = 512;
    audio.createMediaStreamSource(new MediaStream([track])).connect(analyser);
    const values = new Uint8Array(analyser.fftSize);
    const reading = setInterval(() => {
      analyser.getByteTimeDomainData(values);
      const loud = Math.sqrt(values.reduce((sum, value) => sum + (value - 128) ** 2, 0) / values.length) / 40;
      level.style.transform = 'scaleY(' + Math.min(1, loud).toFixed(2) + ')';
    }, 100);
    meter = () => { clearInterval(reading); audio.close().catch(() => {}); };
  }

  function stopMeter() {
    meter?.();
    meter = null;
  }

  // --- on air ----------------------------------------------------------------------------

  function perform(options) {
    onAir = true;
    keepAwake(true);
    window.addEventListener('beforeunload', warn);
    const owner = room.you.role === 'owner';
    const stage = new Stage({ own: app.user.id, person: who => room.stage.find(host => host.id === who) || { id: who, name: 'Host' },
      onBlocked: () => { sound(false); toast('Tap the speaker to hear the other hosts.'); } });
    const speaker = iconButton('sound', 'Turn the sound off', () => sound(!stage.sound));
    function sound(on) {
      stage.setSound(on);
      setIcon(speaker, on ? 'sound' : 'silent', on ? 'Turn the sound off' : 'Turn the sound on');
    }
    const veil = h('div', { class: 'veil', role: 'status' });
    const pills = h('div', { class: 'pills' });
    const health = h('p', { class: 'health', role: 'status' });
    const [mic, camera, flip] = deviceButtons();
    const audience = iconButton('people', 'Manage who can watch your stream', () => manageAudience(app.user.id));
    const effectPicker = button('Effects', () => {
      const select = makeEffectSelect();
      const keyInput = h('input', {
        type: 'password', autocomplete: 'off', value: deeparLicense,
        placeholder: 'DeepAR Web license key (not saved)',
        oninput: () => { deeparLicense = keyInput.value; }
      });
      ask({
        title: 'Effects & looks',
        content: h('div', { class: 'form' },
          field('Look or effect', select),
          field('DeepAR key (for DeepAR effects)', keyInput),
          isDeepAREffect(selectedEffect) && h('p', { class: 'hint' }, 'DeepAR runs in-browser and sends the processed video to viewers.')),
        buttons: [['Done', null, 'primary']]
      });
    }, 'quiet small');
    const people = iconButton('people', 'People', showPeople);
    const waiting = h('div', { class: 'requests' });
    const end = action(h('button', { type: 'button', class: 'button live' }, owner ? 'End' : 'Leave stage'), finish);
    const side = h('aside', { class: 'side' });
    chat = new Chat({ roomId: room.id, me: () => app.user, limit: app.config.limits.message, onMenu: message => messageMenu(app, room, room.you, message, chat) });
    put(side, waiting, chat.element);
    put(element, h('div', { class: 'watch on-air' },
      h('div', { class: 'theatre' }, stage.element, veil, h('header', { class: 'bar' }, h('div', { class: 'room-head' }, h('div', {}, h('strong', { dir: 'auto' }, room.title), health)), pills, end),
        h('div', { class: 'tools' }, mic, camera, flip, speaker, audience, effectPicker, owner && people, iconButton('share', 'Share', () => shareRoom(room)))), side));
    document.body.classList.add('full');
    flip.hidden = !isPhone();
    publisher.cameras().then(cameras => { flip.hidden = cameras.length < 2 && !isPhone(); });

    const confirmed = () => publisher.state === 'live' && room.broadcast?.state === 'live';

    draw = () => {
      // A rule ended it, for example a lost seat: then nothing is tried again.
      if (publisher.state === 'failed' && !publisher.isOnAir && !publisher.isTrying) return lost(publisher.message, !app.user);
      updateDevices(mic, camera, flip);
      stage.update([{ id: app.user.id, stream: previewStream(), video: publisher.camera.on }, ...others?.tiles.values() || []]);
      stage.setMirror(publisher.camera.facing !== 'environment');
      const { state, message, stats } = publisher;
      const live = confirmed();
      const seconds = room.broadcast?.startedAt ? (Date.now() + clockOffset - room.broadcast.startedAt) / 1000 : 0;
      put(pills, badge(live ? 'Live ' + clock(Math.max(0, seconds)) : state === 'paused' ? 'Paused' : state === 'failed' ? 'Not live' : 'Connecting', live ? 'live' : 'warn'),
        h('span', { class: 'pill', title: count(room.viewers, 'person is watching', 'people are watching') }, icon('people'), String(room.viewers)));
      const texts = {
        starting: ['Going live…', message], reconnecting: ['Connecting again…', 'Viewers will see you again in a moment.'], failed: ['You are not live', message],
        paused: ['Paused', 'Viewers see that you will be back in a moment.']
      }[state] || (live || !room.broadcast ? null : ['Going live…', '']);
      const key = JSON.stringify(texts);
      if (veil.dataset.key !== key) {
        veil.dataset.key = key;
        veil.className = 'veil ' + (texts ? 'shown' : '');
        put(veil, texts && [h('strong', {}, texts[0]), texts[1] && h('span', {}, texts[1]), state === 'failed' && button('Try again', () => publisher.retry(), 'primary')]);
      }
      const weak = stats?.fps > 0 && stats.limited === 'bandwidth' && Math.min(stats.width, stats.height) < 360;
      const lost = [publisher.camera, publisher.microphone].find(device => device.wanted && device.problem)?.problem;
      health.textContent = !live ? '' : lost ? lost.message : !publisher.microphone.wanted || !publisher.microphone.on ? 'Your microphone is off' : weak ? 'Your connection is weak'
        : stats?.fps ? 'Good connection' : room.viewers === 0 && options.pauseUnwatched ? 'Your picture starts with the first viewer' : '';
      health.title = stats?.fps ? stats.width + ' × ' + stats.height + ', ' + stats.fps + ' pictures per second, ' + stats.kbps + ' kbit/s' : '';
    };

    function requests() {
      const list = room.requests || [];
      people.dataset.count = list.length || '';
      put(waiting, list.slice(0, 3).map(({ user }) => h('div', { class: 'request' }, face(user), h('p', {}, h('strong', { dir: 'auto' }, user.name), ' wants to join the stage'),
        button('Accept', () => decide(user, 'approve'), 'primary small'), button('Decline', () => decide(user, 'decline'), 'quiet small'))));
    }

    const decide = (user, decision) => api('POST', '/rooms/' + room.id + '/stage/' + user.id, { decision });

    // A co-host needs to see and hear the others.
    function watchOthers() {
      const wanted = room.stage.length > 1;
      if (wanted && !others) {
        others = new Viewer({ HamiClient: app.HamiClient, getToken: token, exclude: app.user.id,
          publishers: room.stage.filter(host => host.id !== app.user.id).map(host => host.id), onChange: () => draw() });
        others.start();
      } else if (!wanted && others) {
        others.stop();
        others = null;
      }
    }

    function refreshOthers() {
      if (!others) return;
      api('GET', '/rooms/' + room.id + '/streams').then(({ streams }) => {
        if (others) return others.setPublishers(streams.filter(stream => stream.allowed && stream.id !== app.user.id).map(stream => stream.id));
      }).catch(error => toast(error.message, 'bad'));
    }

    function update() {
      if (room.broadcast?.state === 'ended') return over();
      publisher.shareStage(room.stage.length);
      chat.set({ allowed: room.you.canChat, connected: feed.state !== 'reconnecting' });
      requests();
      watchOthers();
      draw();
    }

    async function manageAudience(publisherId) {
      try {
        const { streams } = await api('GET', '/rooms/' + room.id + '/streams');
        const stream = streams.find(entry => entry.id === publisherId);
        if (!stream?.canManage) throw new Error('You cannot manage this stream audience.');
        const path = '/rooms/' + room.id + '/streams/' + publisherId + '/audience';
        const apply = async mode => {
          const result = await api('PATCH', path, { mode });
          if (!result.mediaStopped) toast('The audience rule changed, but one or more old media connections could not be closed.', 'bad');
          else toast(mode === 'room' ? 'People in the room can watch this stream.' : 'Only invited people can watch this stream.', 'good');
        };
        const entries = [
          ['people', (stream.audience === 'room' ? '✓ ' : '') + 'People in the room', () => apply('room')],
          ['lock', (stream.audience === 'invited' ? '✓ ' : '') + 'Only invited people', () => apply('invited')],
          ['person', 'Invite an account by username', async () => {
            const username = h('input', { type: 'text', autocomplete: 'off', maxlength: 32, placeholder: 'Account username' });
            await ask({
              title: 'Invite to ' + stream.name + '’s stream',
              text: 'Inviting switches this stream to invited viewers.',
              content: field('Username', username),
              buttons: [['Cancel', null, 'quiet'], ['Invite', async () => {
                if (stream.audience !== 'invited') await apply('invited');
                const result = await api('PUT', path, { username: username.value });
                if (!result.mediaStopped) toast('Access was granted, but one or more old media connections could not be closed.', 'bad');
                else toast('Invited @' + username.value.trim().toLowerCase() + '.', 'good');
                return true;
              }, 'primary']]
            });
          }]
        ];
        if (stream.audience === 'invited') {
          entries.push(['close', 'Remove an account by username', async () => {
            const username = h('input', { type: 'text', autocomplete: 'off', maxlength: 32, placeholder: 'Account username' });
            await ask({
              title: 'Remove an invited viewer',
              content: field('Username', username),
              buttons: [['Cancel', null, 'quiet'], ['Remove access', async () => {
                const result = await api('DELETE', path, { username: username.value });
                if (!result.mediaStopped) toast('Access was removed, but one or more old media connections could not be closed.', 'bad');
                else toast('Removed @' + username.value.trim().toLowerCase() + '.', 'good');
                return true;
              }, 'danger']]
            });
          }]);
          entries.push(...(stream.grants || []).slice(0, 50).map(grant => ['close', 'Remove @' + grant.username, async () => {
            const result = await api('DELETE', path, { username: grant.username });
            if (!result.mediaStopped) toast('Access was removed, but an old media connection may still be closing.', 'bad');
          }, 'danger']));
        }
        await menu('Audience for ' + stream.name, entries);
      } catch (error) {
        toast(error.message, 'bad');
      }
    }

    feed = new RoomFeed(room.id, {
      studio: id,
      on: {
        connection: () => update(),
        hello: ({ room: next, messages, now }) => { room = next; clockOffset = now - Date.now(); chat.load(messages); update(); },
        room: change => { Object.assign(room, change); update(); },
        stage: ({ stage: hosts }) => { room.stage = hosts; stage.rename(); update(); refreshOthers(); },
        you: you => { room.you = you; if (!you.canPublish) return lost('The host has taken your seat on the stage back.'); update(); },
        viewers: ({ viewers }) => { room.viewers = viewers; draw(); },
        requests: ({ requests: list }) => {
          const known = new Set((room.requests || []).map(entry => entry.user.id));
          for (const { user } of list) if (!known.has(user.id)) toast(user.name + ' wants to join the stage.');
          room.requests = list;
          requests();
        },
        broadcast: broadcast => { room.broadcast = broadcast; others?.setBroadcast(broadcast.state); update(); },
        'stream-access': () => refreshOthers(),
        message: message => chat.add(message),
        'message-removed': removed => chat.remove(removed),
        replaced: ({ studio: old }) => { if (old === id) lost('You continued this broadcast on another device.'); },
        gone: (code, message) => lost(message, code === 'SESSION_REQUIRED')
      }
    });
    timer = setInterval(() => draw(), 1000);
    draw();
    publisher.start(options);
  }

  const warn = event => event.preventDefault();

  async function showPeople() {
    const { requests: list, cohosts, members, removed } = await api('GET', '/rooms/' + room.id + '/people');
    const line = (user, ...buttons) => h('div', { class: 'person' }, face(user), h('span', { dir: 'auto' }, user.name), buttons);
    const part = (title, users, ...make) => users.length > 0 && [h('h3', {}, title), users.map(user => line(user, ...make.map(entry => entry(user))))];
    const run = (label, work, kind) => user => button(label, async () => { await work(user); document.querySelector('dialog[open]')?.close(); }, kind + ' small');
    const path = '/rooms/' + room.id;
    const content = [
      part('Waiting for a seat', list.map(entry => entry.user), run('Accept', user => api('POST', path + '/stage/' + user.id, { decision: 'approve' }), 'primary'), run('Decline', user => api('POST', path + '/stage/' + user.id, { decision: 'decline' }), 'quiet')),
      part('On stage with you', cohosts, run('Audience', user => manageAudience(user.id), 'quiet'), run('Take the seat back', user => api('DELETE', path + '/stage/' + user.id), 'danger')),
      part('Members of this private room', members, run('Remove', user => removePerson(room, user), 'danger')),
      part('Removed people', removed, run('Allow again', user => api('DELETE', path + '/removals/' + user.id), 'quiet'))
    ].filter(Boolean);
    ask({ title: 'People', content: h('div', { class: 'people' }, content.length ? content : h('p', {}, 'Nobody is waiting, and you are alone on stage.')), buttons: [['Close', null, 'quiet']] });
  }

  // --- the end --------------------------------------------------------------------------------

  function release() {
    window.removeEventListener('beforeunload', warn);
    clearInterval(timer);
    stopMeter();
    effects.stop();
    keepAwake(false);
    onAir = false;
    draw = () => {};
    const stopped = [publisher.stop(), others?.stop()];
    others = null;
    feed?.close();
    feed = null;
    return Promise.all(stopped);
  }

  async function finish() {
    if (room.you.role !== 'owner') {
      if (!await sure('Leave the stage?', 'You give your seat back. You can go on watching.', 'Leave stage')) return false;
      await release();
      await api('DELETE', '/rooms/' + room.id + '/stage').catch(() => {});
      app.go('/r/' + room.id, { replace: true });
      return true;
    }
    if (!await sure('End the broadcast?', 'It ends for everybody who is watching.', 'End broadcast')) return false;
    // Camera and microphone first: they must be off even if the server is slow.
    await release();
    let result = null;
    let problem = '';
    try { result = await api('DELETE', '/rooms/' + room.id + '/broadcast'); } catch (error) { problem = error.message; }
    summary(result, problem);
    return true;
  }

  function summary(result, problem) {
    const off = publisher.stream.getTracks().every(track => track.readyState === 'ended');
    const { seconds = 0, peakViewers = 0, messages = 0 } = result?.summary || {};
    document.body.classList.remove('full');
    put(element, h('div', { class: 'page notice' }, h('span', { class: 'empty-mark', 'aria-hidden': 'true' }, icon('check')), h('h1', {}, 'Your broadcast has ended'),
      h('p', {}, off ? 'Your camera and microphone are off.' : 'Please close this page to turn your camera off.', ' ',
        problem ? 'The server did not answer: ' + problem + ' It ends the broadcast by itself within two minutes.' : result?.mediaStopped === false ? 'The video server is slow to answer. It stops by itself.' : ''),
      result?.summary && h('dl', { class: 'numbers' }, [[clock(seconds), 'on air'], [peakViewers, 'viewers at most'], [messages, messages === 1 ? 'message' : 'messages']].map(([value, label]) => h('div', {}, h('dd', {}, String(value)), h('dt', {}, label)))),
      button('Discover', () => app.go('/'), 'primary'), button('Go live again', () => app.go('/studio/' + room.id, { replace: true }), 'quiet')));
  }

  // It ended without this person: another device, the owner, or the server.
  async function lost(message, signedOut = false) {
    if (!onAir) return;
    await release();
    document.body.classList.remove('full');
    put(element, h('div', { class: 'page notice' }, h('h1', {}, 'You are not on air any more'), h('p', {}, message, ' Your camera and microphone are off.'),
      signedOut ? button('Sign in', () => app.signIn('/studio/' + room.id), 'primary') : button('Watch the broadcast', () => app.go('/r/' + room.id), 'primary'), button('Discover', () => app.go('/'), 'quiet')));
  }

  function over() {
    if (!onAir) return;
    const reason = { host_away: 'The server got no picture from you for two minutes and ended the broadcast.', admin: 'The people who run this service ended this broadcast.', room_deleted: 'This room was deleted.' }[room.broadcast.reason];
    lost(reason || 'The broadcast was ended.');
  }

  const visibility = () => {
    if (!isPhone()) return;
    if (document.visibilityState === 'hidden') publisher.suspend();
    else publisher.resume();
  };
  document.addEventListener('visibilitychange', visibility);
  const leavePage = () => publisher.stop();
  window.addEventListener('pagehide', leavePage);

  prepare();
  return {
    title: 'Studio', element,
    async mayLeave() {
      if (!onAir) return true;
      if (leaving) return false; // the question is still open
      leaving = true;
      try {
        await finish();
        return false; // finish() shows what comes next
      } finally {
        leaving = false;
      }
    },
    close() {
      closed = true;
      release();
      document.body.classList.remove('full');
      document.removeEventListener('visibilitychange', visibility);
      window.removeEventListener('pagehide', leavePage);
    }
  };
}

function signInFirst(app, roomId) {
  return {
    title: 'Go live',
    element: h('div', { class: 'page notice' }, h('span', { class: 'empty-mark', 'aria-hidden': 'true' }, icon('live')), h('h1', {}, 'Go live with an account'),
      h('p', {}, 'Your viewers should know who is broadcasting. An account takes a few seconds and needs no e-mail address.'),
      button('Sign in or create an account', () => app.signIn('/studio' + (roomId ? '/' + roomId : '')), 'primary'))
  };
}
