// Whole journeys through the real page, the real server, the real media server
// and a real browser. Playing means here: new decoded pictures and new sound.
//   npm run test:e2e        needs Go (or HAMI_MEDIA_BINARY) and Chromium
import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { chromium, hamiLive, sleep, until } from './browser.mjs';

const PASSWORD = 'a quiet mountain road';
let shared;
let browsers;
let people = 0;

before(async () => {
  [shared, ...browsers] = await Promise.all([hamiLive(), chromium(), chromium()]);
}, { timeout: 180000 });

after(async () => {
  await Promise.all([shared, ...browsers || []].map(entry => entry?.stop()));
});

// A page on which somebody is signed in, and the person's name.
async function account(service, browser, address = '/you', name = 'Person ' + ++people) {
  const page = await (await browser.person(service.url)).page('/you');
  await page.press('Create account', '.tabs');
  await page.fill('Your name', name);
  await page.fill('User name', name.toLowerCase().replace(/[^a-z0-9]/g, ''));
  await page.fill('Password', PASSWORD);
  await page.press('Create account', 'form');
  await page.seeText('.profile', name);
  if (address !== '/you') await page.goto(address);
  return Object.assign(page, { name });
}

const live = page => page.see(`document.querySelector('.pills .badge.live')?.innerText.startsWith('Live')`, 25000);

// Somebody who is on air, and the address of the broadcast.
async function host(service, browser, title, settings = {}) {
  const page = await account(service, browser, '/studio');
  await page.see(`document.querySelector('.preview video')?.videoWidth > 0`);
  await page.fill('Title', title);
  for (const [label, value] of Object.entries(settings)) await page.choose(label, value);
  await page.press('Go live', '.form');
  await live(page);
  page.address = '/r/' + (await page.run('location.pathname')).split('/').pop();
  return page;
}

const visitor = async (service, browser, address) => (await browser.person(service.url, { devices: false })).page(address);
const say = async (page, text) => { await page.write('.chat-input', text); await page.enter(); };
const hears = (page, text, timeout) => page.seeText('.chat-list', text, timeout);
const tiles = page => page.run(`document.querySelectorAll('.tile').length`);
const clean = (...pages) => assert.deepEqual(pages.flatMap(page => page.problems), []);
const request = (page, method, path, body) => {
  const payload = body === undefined ? 'undefined' : JSON.stringify(JSON.stringify(body));
  return page.run(`(() => { const options = { method: ${JSON.stringify(method)}, headers: { 'X-Hami-Live': '1' } }; const body = ${payload}; if (body !== undefined) { options.headers['Content-Type'] = 'application/json'; options.body = body; } return fetch(${JSON.stringify('/api' + path)}, options).then(async response => ({ status: response.status, body: await response.json() })); })()`);
};

describe('Hami Live', { concurrency: 1, timeout: 240000 }, () => {
  test('administrators can inspect release checks with honest evidence', async () => {
    const service = await hamiLive();
    try {
      const page = await account(service, browsers[0], '/you', 'Release Operator');
      service.command('grant-admin', 'releaseoperator');
      await page.goto('/you');
      await page.press('Reports and broadcasts');
      await page.press('Release verification');
      await page.seeText('.admin', 'SFU control connection');
      await page.seeText('.admin', 'Android and browser media');
      await page.seeText('.admin', 'NOT VERIFIED');
      await page.seeText('.admin', 'Last verified: Never');
      await page.seeText('.admin', 'Requirement: cross-client');
      await page.seeText('.admin', 'Component:');
      await page.seeText('.admin', 'Environment: No recorded environment');
      await page.seeText('.admin', 'Reason:');
      await page.press('Back to administration');
      await page.seeText('.admin', 'Reports');
      clean(page);
    } finally {
      await service.stop();
    }
  });

  test('a visitor finds a broadcast, watches, writes, and sees its end', async () => {
    const creator = await host(shared, browsers[0], 'Evening <b>songs</b>');
    const guest = await visitor(shared, browsers[1], '/');
    await guest.press('Evening <b>songs</b>', '.rooms');
    const seen = await guest.plays();
    assert.ok(seen.width > 0 && seen.sound > 0);
    await guest.see(`document.querySelector('.watch').dataset.state === 'playing'`, 1000);
    assert.equal(await guest.run(`document.querySelector('.room-head strong').innerText`), 'Evening <b>songs</b>', 'a title is text, never markup');
    await creator.seeText('.pills', '1');
    await say(guest, 'नमस्ते! <img src=x onerror=alert(1)> 🎶');
    await hears(creator, 'नमस्ते! <img src=x onerror=alert(1)> 🎶');
    await say(creator, 'Welcome');
    await hears(guest, 'Welcome');
    assert.match(await guest.text('.chat-list'), /Host/);
    await creator.press('End', '.bar');
    await creator.press('End broadcast', 'dialog');
    await creator.seeText('.notice', 'Your camera and microphone are off');
    assert.equal(await creator.run('devicesOn()'), 0, 'camera and microphone are really off');
    await guest.seeText('.veil', 'This broadcast has ended');
    const rooms = await fetch(shared.url + '/api/rooms').then(answer => answer.json());
    assert.equal(rooms.rooms.find(room => room.title.startsWith('Evening')).state, 'offline');
    // Whoever stayed on the page sees the next broadcast.
    await creator.press('Go live again', '.notice');
    await creator.see(`document.querySelector('.preview video')?.videoWidth > 0`);
    await creator.press('Go live', '.form');
    await live(creator);
    await guest.plays();
    await say(guest, 'here again');
    await hears(creator, 'here again');
    // Another page and back: the browser kept this one, but not its connections.
    await guest.run('window.kept = true');
    await guest.goto('/icon.svg');
    await guest.run('history.back()').catch(() => {});
    await guest.plays();
    assert.equal(await guest.run('window.kept'), true);
    clean(creator, guest);
  });

  test('a viewer joins the stage; the host takes the seat back', async () => {
    const creator = await host(shared, browsers[0], 'Open stage');
    await creator.run(`(() => {
      const play = HTMLMediaElement.prototype.play;
      let blocked = false;
      HTMLMediaElement.prototype.play = function () {
        if (!blocked && this.closest('.tile') && !this.muted && this.srcObject) {
          blocked = true;
          return Promise.reject(new DOMException('A gesture is required', 'NotAllowedError'));
        }
        return play.call(this);
      };
    })()`);
    const guest = await visitor(shared, browsers[1], creator.address);
    await guest.plays();
    const singer = await account(shared, browsers[1], creator.address);
    await singer.plays();
    await singer.press('Ask to join the stage');
    await creator.press('Accept', '.request');
    await creator.see(`!document.querySelector('.request')`, 2000);
    await singer.press('Go on stage now', 'dialog');
    await singer.see(`document.querySelector('.preview video')?.videoWidth > 0`);
    await singer.press('Go on stage', '.form');
    await singer.see(`document.querySelectorAll('.tile').length === 2`);
    await singer.plays(); // the host
    await creator.see(`document.querySelectorAll('.tile').length === 2`);
    await creator.press('Turn the sound on', '.tools');
    assert.deepEqual(await creator.run(`[...document.querySelectorAll('.tile video')].map(video => video.muted)`), [true, false], 'the creator hears the co-host but not themselves');
    await creator.plays(); // the co-host
    await guest.see(`document.querySelectorAll('.tile').length === 2`);
    await guest.plays();
    assert.deepEqual(await guest.run(`[...document.querySelectorAll('.tile-name')].map(entry => entry.innerText).sort()`), [creator.name, singer.name].sort());
    await creator.press('People', '.tools');
    await creator.press('Take the seat back', 'dialog');
    await singer.seeText('.notice', 'You are not on air any more');
    assert.equal(await singer.run('devicesOn()'), 0);
    await guest.see(`document.querySelectorAll('.tile').length === 1`);
    await guest.plays();
    clean(creator, guest, singer);
  });

  test('publishers in one room have independent real media audiences', { timeout: 180000 }, async () => {
    const service = await hamiLive();
    try {
      const creator = await host(service, browsers[0], 'Independent streams');
      const singer = await account(service, browsers[1], creator.address, 'Stream B');
      await singer.plays();
      await singer.press('Ask to join the stage');
      await creator.press('Accept', '.request');
      await singer.press('Go on stage now', 'dialog');
      await singer.see(`document.querySelector('.preview video')?.videoWidth > 0`);
      await singer.press('Go on stage', '.form');
      await live(singer);
      await creator.see(`document.querySelectorAll('.tile').length === 2`);

      const roomId = creator.address.split('/').pop();
      const ownerId = (await request(creator, 'GET', '/session')).body.user.id;
      const singerId = (await request(singer, 'GET', '/session')).body.user.id;
      await creator.press('Manage who can watch your stream', '.tools');
      await creator.press('Only invited people', 'dialog');
      const locked = await request(creator, 'PATCH', `/rooms/${roomId}/streams/${singerId}/audience`, { mode: 'invited' });
      assert.equal(locked.status, 200);

      const viewerA = await account(service, browsers[0], '/you', 'Viewer A');
      const viewerB = await account(service, browsers[1], '/you', 'Viewer B');
      const both = await account(service, browsers[0], '/you', 'Viewer Both');
      const memberOnly = await account(service, browsers[1], '/you', 'Viewer None');
      const username = name => name.toLowerCase().replace(/[^a-z0-9]/g, '');
      const ownerPath = `/rooms/${roomId}/streams/${ownerId}/audience`;
      const singerPath = `/rooms/${roomId}/streams/${singerId}/audience`;
      for (const path of [ownerPath, singerPath]) assert.equal((await request(creator, 'PATCH', path, { mode: 'invited' })).status, 200);
      for (const [path, name] of [[ownerPath, 'Viewer A'], [ownerPath, 'Viewer Both'], [singerPath, 'Viewer B'], [singerPath, 'Viewer Both']]) {
        assert.equal((await request(creator, 'PUT', path, { username: username(name) })).status, 200);
      }

      await Promise.all([viewerA.goto(creator.address), viewerB.goto(creator.address), both.goto(creator.address), memberOnly.goto(creator.address)]);
      const [seenA, seenB, seenBoth] = await Promise.all([viewerA.plays(), viewerB.plays(), both.plays()]);
      assert.ok(seenA.width > 0 && seenA.sound > 0, 'viewer A receives decoded video and audio');
      assert.ok(seenB.width > 0 && seenB.sound > 0, 'viewer B receives decoded video and audio');
      assert.ok(seenBoth.width > 0 && seenBoth.sound > 0, 'the dual-authorized viewer receives real media');
      assert.equal(await tiles(viewerA), 1);
      assert.equal(await tiles(viewerB), 1);
      assert.equal(await tiles(both), 2);
      assert.deepEqual((await viewerA.run(`[...document.querySelectorAll('.tile-name')].map(entry => entry.innerText).sort()`)), [creator.name]);
      assert.deepEqual((await viewerB.run(`[...document.querySelectorAll('.tile-name')].map(entry => entry.innerText).sort()`)), [singer.name]);
      await memberOnly.see(`document.querySelectorAll('.tile').length === 0`);

      await both.press('Choose streams to watch', '.tools');
      await both.run(`(() => { const labels = [...document.querySelectorAll('dialog label.check')]; const label = labels.find(entry => entry.innerText.trim() === ${JSON.stringify(singer.name)}); const input = label?.querySelector('input'); input.checked = false; input.dispatchEvent(new Event('change', { bubbles: true })); })()`);
      assert.deepEqual(await both.run(`[...document.querySelectorAll('dialog label.check')].map(label => [label.innerText.trim(), label.querySelector('input').checked])`), [[creator.name, true], [singer.name, false]]);
      await both.press('Apply selection', 'dialog');
      await both.see(`document.querySelectorAll('.tile').length === 1`);
      assert.deepEqual(await both.run(`[...document.querySelectorAll('.tile-name')].map(entry => entry.innerText)`), [creator.name], 'a viewer can switch to one authorized stream');
      await both.press('Choose streams to watch', '.tools');
      await both.press('Watch all allowed', 'dialog');
      await both.see(`document.querySelectorAll('.tile').length === 2`);

      const revoked = await request(creator, 'DELETE', ownerPath, { username: username('Viewer Both') });
      assert.equal(revoked.status, 200);
      assert.equal(revoked.body.mediaStopped, true, 'the old dual-stream subscriber was stopped');
      await both.see(`document.querySelectorAll('.tile').length === 1`, 18000);
      assert.deepEqual(await both.run(`[...document.querySelectorAll('.tile-name')].map(entry => entry.innerText)`), [singer.name]);
      assert.ok((await viewerB.plays()).width > 0, 'revoking A does not interrupt B or B viewers');
      const deniedOldToken = await request(viewerA, 'POST', `/rooms/${roomId}/token`, { role: 'subscribe', publishers: [ownerId] });
      assert.equal(deniedOldToken.status, 200, 'viewer A keeps their separate grant');

      clean(creator, singer, viewerA, viewerB, both, memberOnly);
    } finally {
      await service.stop();
    }
  });

  test('a canvas look reaches the viewer while creator microphone audio continues', { timeout: 180000 }, async () => {
    const service = await hamiLive();
    try {
      const creator = await account(service, browsers[0], '/studio', 'Filtered Host');
      await creator.see(`document.querySelector('.preview video')?.videoWidth > 0`);
      await creator.fill('Title', 'Processed picture');
      const rawTrack = await creator.run(`(() => {
        const video = document.querySelector('.preview video');
        document.querySelector('.more-settings').open = true;
        const select = document.querySelector('[aria-label="Look or effect"]');
        const id = video.srcObject.getVideoTracks()[0].id;
        select.value = 'mono';
        select.dispatchEvent(new Event('change', { bubbles: true }));
        return id;
      })()`);
      await creator.see(`(() => {
        const track = document.querySelector('.preview video')?.srcObject?.getVideoTracks()[0];
        return Boolean(track && track.id !== ${JSON.stringify(rawTrack)} && !window.sourceVideoTrackIds().includes(track.id));
      })()`, 15000);
      const processedTrack = await creator.run(`document.querySelector('.preview video').srcObject.getVideoTracks()[0].id`);
      assert.notEqual(processedTrack, rawTrack, 'the preview uses a new canvas-captured track');

      await creator.press('Go live', '.form');
      await live(creator);
      const address = '/r/' + (await creator.run('location.pathname.split("/").pop()'));
      const viewer = await account(service, browsers[1], '/you', 'Filter Viewer');
      await viewer.goto(address);
      const seen = await viewer.plays();
      assert.ok(seen.width > 0 && seen.sound > 0, 'the viewer decodes processed video and microphone audio');
      const sent = await creator.media('outbound');
      assert.ok(sent.frames > 0 && sent.bytes > 0, 'the creator sends encoded video from the live publisher');
      clean(creator, viewer);
    } finally {
      await service.stop();
    }
  });

  test('a private room opens only with its invitation', async () => {
    const creator = await host(shared, browsers[0], 'Family', { 'Who can watch': 'private' });
    const code = await creator.run(`fetch('/api/rooms/${'${location.pathname.split("/").pop()}'}/invite', { method: 'POST', headers: { 'X-Hami-Live': '1' }, body: '{}' }).then(answer => answer.json()).then(({ code }) => code)`.replace("'/api/rooms/${location.pathname.split(\"/\").pop()}/invite'", '`/api/rooms/${location.pathname.split("/").pop()}/invite`'));
    const stranger = await account(shared, browsers[1], creator.address);
    await stranger.seeText('.veil', 'This room is not available');
    const friend = await visitor(shared, browsers[1], creator.address + '#invite=' + code);
    await friend.press('Sign in', '.veil');
    await friend.press('Create account', '.tabs');
    await friend.fill('Your name', 'A friend');
    await friend.fill('User name', 'afriend');
    await friend.fill('Password', PASSWORD);
    await friend.press('Create account', 'form');
    await friend.plays();
    assert.equal(await friend.run('location.hash'), '', 'the invitation does not stay in the address');
    assert.ok(!(await fetch(shared.url + '/api/rooms').then(answer => answer.text())).includes('Family'));
    clean(creator, stranger, friend);
  });

  test('the host removes somebody, who sees nothing any more', async () => {
    const creator = await host(shared, browsers[0], 'Calm talk');
    const [troll, guest] = await Promise.all([visitor(shared, browsers[1], creator.address), visitor(shared, browsers[1], creator.address)]);
    await Promise.all([troll.plays(), guest.plays()]);
    await say(troll, 'something rude');
    await hears(guest, 'something rude');
    await creator.press('Options for the message of Guest', '.chat-list');
    await creator.press('Remove Guest', 'dialog');
    await creator.press('Remove', 'dialog .dialog-buttons');
    await troll.seeText('.veil', 'You cannot watch this room');
    assert.equal(await tiles(troll), 0);
    await guest.see(`!document.querySelector('.chat-list').innerText.includes('something rude')`);
    await guest.plays();
    await troll.goto(creator.address);
    await troll.seeText('.veil', 'removed you');
    clean(creator, troll, guest);
  });

  test('leaving the studio and dialogs answer once', async () => {
    const page = await account(shared, browsers[0], '/');
    await page.press('Go live', '.nav');
    await page.see(`document.querySelector('.preview video')?.videoWidth > 0`);
    await page.press('Turn the camera off', '.preview');
    await page.press('Turn the camera on', '.preview');
    await page.see(`document.querySelector('.preview video')?.videoWidth > 0`);
    await page.fill('Title', 'Twice');
    await page.press('Go live', '.form');
    await live(page);
    const address = await page.run('location.pathname');
    await page.run('history.back()');
    await page.see(`document.querySelectorAll('dialog[open]').length === 1`);
    await page.run('history.back()');
    await sleep(500);
    assert.deepEqual(await page.run(`[location.pathname, document.querySelectorAll('dialog[open]').length, Boolean(document.querySelector('.on-air'))]`), [address, 1, true]);
    await page.press('Cancel', 'dialog');
    assert.equal(await page.run('location.pathname'), address);
    await live(page);
    await page.press('End', '.bar');
    await page.press('End broadcast', 'dialog');
    await page.seeText('.notice', 'Your camera and microphone are off');
    await page.goto('/you');
    await page.press('New room');
    await page.fill('Title', 'Only one');
    await page.run(`(() => { const save = [...document.querySelectorAll('dialog button')].find(entry => entry.innerText === 'Save'); save.click(); save.click(); })()`);
    await page.see(`!document.querySelector('dialog[open]')`);
    assert.equal((await page.run(`fetch('/api/rooms/mine').then(answer => answer.json())`)).rooms.filter(room => room.title === 'Only one').length, 1);
    clean(page);
  });

  test('two broadcasts at the same time have nothing to do with each other', async () => {
    const [songs, news] = [await host(shared, browsers[0], 'Songs at night'), await host(shared, browsers[0], 'News at night', { 'Category': 'Talk' })];
    const [fan, reader] = await Promise.all([visitor(shared, browsers[1], songs.address), visitor(shared, browsers[1], news.address)]);
    await Promise.all([fan.plays(), reader.plays()]);
    await say(fan, 'only for the songs');
    await hears(songs, 'only for the songs');
    await say(reader, 'only for the news');
    await hears(news, 'only for the news');
    for (const [page, foreign] of [[songs, 'news'], [fan, 'news'], [news, 'songs'], [reader, 'songs']]) {
      assert.ok(!(await page.text('.chat-list')).includes('only for the ' + foreign));
      await page.see(`document.querySelector('.pills .pill').innerText.trim() === '1'`, 3000); // one viewer each
    }
    // One ends and its room is deleted; the other does not notice.
    await songs.run(`fetch('/api' + location.pathname.replace('/studio/', '/rooms/'), { method: 'DELETE', headers: { 'X-Hami-Live': '1' }, body: '{}' })`);
    await fan.seeText('.veil', 'closed');
    await songs.seeText('.notice', 'You are not on air any more');
    assert.equal(await songs.run('devicesOn()'), 0);
    await reader.plays(3000);
    await fan.goto(songs.address);
    await fan.seeText('.veil', 'This room is not available');
    clean(songs, news, fan, reader);
  });

  test('sound only, a camera that is off, and a muted microphone', async () => {
    const creator = await host(shared, browsers[0], 'Radio hour');
    const guest = await visitor(shared, browsers[1], creator.address);
    await guest.plays();
    await guest.press('Picture and data', '.tools');
    await guest.press('Sound only', 'dialog');
    await guest.see(`document.querySelector('.tile')?.classList.contains('no-picture')`);
    const quiet = async () => { const first = (await guest.media('inbound')).sound; await sleep(1500); return (await guest.media('inbound')).sound - first; };
    await until(async () => await quiet() > 0, 'sound without a picture');
    await guest.see(`document.querySelector('.watch').dataset.state === 'playing'`);
    await creator.press('Turn the microphone off', '.tools');
    await sleep(1000);
    assert.ok(await quiet() < 0.001, 'nobody hears a muted microphone');
    await creator.press('Turn the microphone on', '.tools');
    await guest.press('Picture and data', '.tools');
    await guest.press('Automatic', 'dialog');
    await guest.plays();
    await creator.press('Turn the camera off', '.tools');
    await until(async () => await creator.run('devicesOn()') === 1, 'the camera is released');
    await guest.plays(); // the card with the name
    await creator.press('Turn the camera on', '.tools');
    await until(async () => await creator.run('devicesOn()') === 2, 'the camera is back');
    await guest.plays();
    clean(creator, guest);
  });

  test('a second device takes over; signing out ends the broadcast', async () => {
    const phone = await host(shared, browsers[0], 'Moving house');
    const guest = await visitor(shared, browsers[1], phone.address);
    await guest.plays();
    const laptop = await (await browsers[1].person(shared.url)).page('/you');
    await laptop.fill('User name', phone.name.toLowerCase().replace(/[^a-z0-9]/g, ''));
    await laptop.fill('Password', PASSWORD);
    await laptop.press('Sign in', 'form');
    await laptop.seeText('.profile', phone.name);
    await laptop.goto(phone.address.replace('/r/', '/studio/'));
    await laptop.see(`document.querySelector('.preview video')?.videoWidth > 0`);
    await laptop.press('Continue the broadcast here', '.form');
    await phone.seeText('.notice', 'You continued this broadcast on another device');
    assert.equal(await phone.run('devicesOn()'), 0);
    await live(laptop);
    await guest.plays(30000);
    await laptop.run(`fetch('/api/session', { method: 'DELETE', headers: { 'X-Hami-Live': '1' }, body: '{}' })`); // another tab
    await laptop.seeText('.notice', 'You are not on air any more');
    assert.equal(await laptop.run('devicesOn()'), 0);
    clean(phone, laptop, guest);
  });

  test('host and viewer survive a restart of the media server and of this server', { timeout: 180000 }, async () => {
    const service = await hamiLive();
    try {
      const creator = await host(service, browsers[0], 'Through the storm');
      const guest = await visitor(service, browsers[1], creator.address);
      await guest.plays();
      await say(guest, 'before');
      await hears(creator, 'before');

      // The application server: the picture must not even notice.
      await service.app.stop();
      await sleep(1500);
      await guest.plays(3000);
      await service.startApp();
      await say(guest, 'after the restart');
      await hears(creator, 'after the restart', 25000);
      await hears(creator, 'before');
      await guest.plays(3000);

      // The media server: everything is cut, and comes back without a hand.
      await service.media.stop();
      await sleep(2000);
      await say(creator, 'the chat goes on');
      await hears(guest, 'the chat goes on');
      await service.startMedia();
      await guest.plays(60000);
      await live(creator);
      clean(creator, guest);
    } catch (error) {
      console.log(service.logs());
      throw error;
    } finally {
      await service.stop();
    }
  });

  test('a refused camera and a full broadcast are explained', async () => {
    const service = await hamiLive({ mediaArgs: ['-max-subscribers', '1'] });
    try {
      const shy = await (await browsers[0].person(service.url, { devices: false })).page('/you');
      await shy.press('Create account', '.tabs');
      await shy.fill('Your name', 'Shy');
      await shy.fill('User name', 'shy');
      await shy.fill('Password', PASSWORD);
      await shy.press('Create account', 'form');
      await shy.seeText('.profile', 'Shy');
      await shy.goto('/studio');
      await shy.run(`navigator.mediaDevices.getUserMedia = async () => { throw new DOMException('no', 'NotAllowedError'); }`);
      await shy.press('Turn on camera and microphone');
      await shy.seeText('.preview-note', 'Please allow it in the settings');
      await shy.fill('Title', 'Never');
      await shy.press('Go live', '.form');
      await shy.seeText('.toasts', 'turn on your camera or your microphone first');
      assert.equal((await fetch(service.url + '/api/rooms').then(answer => answer.json())).rooms.length, 0);
      const creator = await host(service, browsers[0], 'Small hall');
      const first = await visitor(service, browsers[1], creator.address);
      await first.plays();
      const second = await visitor(service, browsers[1], creator.address);
      await second.seeText('.veil', 'full right now');
      await first.close();
      await second.plays(40000); // it tries again by itself
      clean(shy, creator, second);
    } finally {
      await service.stop();
    }
  });
});
