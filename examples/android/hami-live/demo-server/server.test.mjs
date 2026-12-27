import assert from 'node:assert/strict';
import { execFile, spawnSync } from 'node:child_process';
import dgram from 'node:dgram';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { addressGroup, addressList, cleanLine, cleanText, clientAddress } from './http.mjs';
import { createHamiLive, databaseFiles, publicOrigin, transport } from './server.mjs';
import { Store, importJSON } from './store.mjs';
import { PASSWORD, Person, fakeMedia, start } from './testing.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const folder = t => {
  const made = fs.mkdtempSync(path.join(os.tmpdir(), 'hami-live-test-'));
  t.after(() => fs.rmSync(made, { recursive: true, force: true }));
  return made;
};
const refused = async (promise, status, code) => {
  const answer = await promise;
  assert.deepEqual([answer.status, answer.code], [status, code], JSON.stringify(answer.body));
  return answer;
};
const messageId = () => 'message-' + Math.random().toString(36).slice(2, 12);

test('release verification is admin-only and never turns missing proof into a pass', async t => {
  const world = await start(t);
  await refused(world.person().try('GET', '/admin/verification'), 401, 'SESSION_REQUIRED');
  await refused((await world.member()).try('GET', '/admin/verification'), 403, 'NOT_ALLOWED');
  const admin = await world.admin();
  const result = await admin.ok('GET', '/admin/verification');
  assert.ok(result.checks.length >= 20);
  assert.equal(new Set(result.checks.map(check => check.id)).size, result.checks.length);
  for (const check of result.checks) {
    assert.ok(['PASS', 'FAIL', 'BLOCKED', 'NOT VERIFIED'].includes(check.status));
    assert.ok(check.id && check.title && check.component && check.explanation && check.evidence && check.next);
    if (check.status === 'PASS' || check.status === 'FAIL') {
      assert.ok(check.verifiedAt);
      assert.match(check.environment, /Node\.js .*application server/);
    } else {
      assert.equal(check.verifiedAt, null);
      assert.equal(check.environment, null, 'missing evidence cannot acquire a current environment');
    }
    if (check.status === 'PASS') assert.equal(check.reason, null);
    else assert.ok(check.reason, 'an unsuccessful or unverified check explains why');
  }
  assert.equal(result.checks.find(check => check.id === 'database-read').status, 'PASS');
  assert.equal(result.checks.find(check => check.id === 'media-control').status, 'PASS');
  assert.equal(result.checks.find(check => check.id === 'cross-client').status, 'NOT VERIFIED');
  assert.doesNotMatch(JSON.stringify(result), /the-admin-key|\/not\/used|\.genuine/);
  world.media.down = true;
  const failed = (await admin.ok('GET', '/admin/verification')).checks.find(check => check.id === 'media-control');
  assert.equal(failed.status, 'FAIL');
  assert.ok(failed.reason);
});

// --- accounts and sessions ---------------------------------------------------

test('an account can sign up, sign in and sign out', async t => {
  const world = await start(t);
  const person = world.person();
  const { user } = await person.ok('POST', '/auth/signup', { username: 'Sita', password: PASSWORD, displayName: 'सीता', email: 'ignored@example.com' });
  assert.deepEqual({ ...user, id: '' }, { id: '', name: 'सीता', username: 'sita', kind: 'account', email: null, bio: '', isAdmin: false });
  assert.equal((await person.ok('GET', '/session')).user.id, user.id);
  await person.ok('DELETE', '/session');
  assert.equal((await person.ok('GET', '/session')).user, null);
  assert.equal((await world.person().ok('POST', '/auth/login', { username: ' SITA ', password: PASSWORD })).user.id, user.id);
});

test('an account of the first version can still use its e-mail address, or remove it', async t => {
  const world = await start(t);
  const person = await world.member('sita');
  world.store.run("UPDATE users SET email = 'sita@example.com'");
  const login = () => world.person().try('POST', '/auth/login', { username: 'Sita@Example.com', password: PASSWORD });
  assert.equal((await login()).body.user.email, 'sita@example.com');
  assert.equal((await person.ok('PATCH', '/account', { displayName: 'Sita', email: 'other@example.com' })).user.email, 'sita@example.com', 'a new address is not taken');
  await person.ok('PATCH', '/account', { email: '' });
  await refused(login(), 401, 'WRONG_CREDENTIALS');
});

test('the session is an HttpOnly cookie, and only its hash is stored', async t => {
  const world = await start(t);
  const response = await world.person().raw('POST', '/api/auth/signup', { username: 'sita', password: PASSWORD });
  const cookie = response.headers.get('set-cookie');
  assert.match(cookie, /^hami_live=[\w-]{43}; Path=\/; HttpOnly; SameSite=Strict; Max-Age=2592000$/);
  const token = cookie.split(/[=;]/)[1];
  assert.ok(!(await response.text()).includes(token));
  assert.ok(!JSON.stringify([world.store.all('SELECT * FROM sessions'), world.store.all('SELECT * FROM users')]).includes(token));
});

test('behind HTTPS the cookie is bound to the host and to secure connections', async t => {
  const world = await start(t, { env: { HAMI_LIVE_PUBLIC_URL: 'https://live.example.com' } });
  const response = await world.person().raw('POST', '/api/session/guest', {});
  assert.match(response.headers.get('set-cookie'), /^__Host-hami_live=[\w-]{43}; Path=\/; HttpOnly; SameSite=Strict; Max-Age=\d+; Secure$/);
});

test('a session is extended while it is used and ends after 30 days without use', async t => {
  const world = await start(t);
  const person = await world.member();
  const day = 24 * 60 * 60 * 1000;
  world.later(20 * day);
  assert.match((await person.raw('GET', '/api/session')).headers.get('set-cookie'), /Max-Age=2592000/);
  world.later(20 * day);
  assert.ok((await person.ok('GET', '/session')).user, 'still signed in 40 days after the sign-in');
  world.later(31 * day);
  assert.equal((await person.ok('GET', '/session')).user, null);
  const guest = await world.guest();
  world.later(day);
  assert.ok((await guest.ok('GET', '/session')).user);
  world.later(2 * day);
  assert.equal((await guest.ok('GET', '/session')).user, null, 'a guest is forgotten sooner');
});

test('a new password ends all other sessions', async t => {
  const world = await start(t);
  const phone = await world.member('sita');
  const laptop = world.person();
  await laptop.ok('POST', '/auth/login', { username: 'sita', password: PASSWORD });
  await refused(phone.try('POST', '/account/password', { current: 'wrong password', password: 'another long one' }), 403, 'WRONG_CREDENTIALS');
  await phone.ok('POST', '/account/password', { current: PASSWORD, password: 'another long one' });
  assert.ok((await phone.ok('GET', '/session')).user);
  assert.equal((await laptop.ok('GET', '/session')).user, null);
  await refused(laptop.try('POST', '/auth/login', { username: 'sita', password: PASSWORD }), 401, 'WRONG_CREDENTIALS');
  await laptop.ok('POST', '/auth/login', { username: 'sita', password: 'another long one' });
});

test('signing out everywhere ends every session of the person', async t => {
  const world = await start(t);
  const phone = await world.member('sita');
  const laptop = world.person();
  await laptop.ok('POST', '/auth/login', { username: 'sita', password: PASSWORD });
  await laptop.ok('DELETE', '/sessions');
  assert.equal((await phone.ok('GET', '/session')).user, null);
});

test('names, user names and passwords are checked', async t => {
  const world = await start(t);
  await world.member('sita');
  const signup = input => world.person().try('POST', '/auth/signup', { username: 'gita', password: PASSWORD, ...input });
  for (const username of ['ab', 'a'.repeat(33), 'with space', 'नाम', '-lead', '', undefined]) await refused(signup({ username }), 400, 'INVALID_USERNAME');
  for (const username of ['sita', 'SITA', 'admin', 'Support']) await refused(signup({ username }), 409, 'USERNAME_TAKEN');
  for (const password of ['short', 'x'.repeat(129), 12345678901, undefined, 'my gita password']) await refused(signup({ password }), 400, 'INVALID_PASSWORD');
  await refused(signup({ displayName: 'x'.repeat(33) }), 400, 'TOO_LONG');
  for (const displayName of ['Hami Live', 'ADMIN!', 'S.u.p.p.o.r.t', 'Moderator 1']) await refused(signup({ displayName }), 409, 'NAME_RESERVED');
  await refused(world.person().try('POST', '/session/guest', { displayName: 'Hami' }), 409, 'NAME_RESERVED');
});

test('an unknown account and a wrong password get the same answer', async t => {
  const world = await start(t);
  await world.member('sita');
  const answers = await Promise.all([{ username: 'sita', password: 'wrong password' }, { username: 'nobody', password: 'wrong password' }]
    .map(input => world.person().try('POST', '/auth/login', input)));
  assert.deepEqual(answers[0], answers[1]);
  assert.equal(answers[0].status, 401);
});

test('wrong passwords slow down only the address that sends them', async t => {
  const world = await start(t, { env: { HAMI_LIVE_PUBLIC_URL: 'https://live.example.com' }, rates: { loginName: { burst: 3, everyMs: 60000 } } });
  const from = address => new Person(world, { 'X-Forwarded-For': address });
  await from('198.51.100.7').ok('POST', '/auth/signup', { username: 'sita', password: PASSWORD });
  const guess = () => from('203.0.113.9').try('POST', '/auth/login', { username: 'sita', password: 'wrong password' });
  for (let i = 0; i < 3; i++) await refused(guess(), 401, 'WRONG_CREDENTIALS');
  const answer = await refused(guess(), 429, 'TOO_MANY_REQUESTS');
  assert.ok(answer.body.retryAfter > 0);
  await from('198.51.100.7').ok('POST', '/auth/login', { username: 'sita', password: PASSWORD });
});

test('a thousand guesses at the same moment are not a thousand chances', async t => {
  const world = await start(t, { rates: { loginName: { burst: 5, everyMs: 60000 } } });
  await world.member('sita');
  const answers = await Promise.all(Array.from({ length: 60 }, () => world.person().try('POST', '/auth/login', { username: 'sita', password: 'wrong password' })));
  assert.equal(answers.filter(answer => answer.status === 401).length, 5);
  assert.equal(answers.filter(answer => answer.status === 429).length, 55);
  await refused(world.person().try('POST', '/auth/login', { username: 'sita', password: PASSWORD }), 429, 'TOO_MANY_REQUESTS');
  world.later(61000);
  for (let i = 0; i < 20; i++) await world.person().ok('POST', '/auth/login', { username: 'sita', password: PASSWORD }); // the right password costs nothing
});

test('an old password hash still works and is replaced at the next sign-in', async t => {
  const world = await start(t, { passwordCost: { N: 32768, r: 8, p: 3 } });
  await world.member('sita');
  const { scryptSync } = await import('node:crypto');
  const old = ['scrypt', 16384, 8, 1, 'oldsaltoldsaltoldsalt1', scryptSync(PASSWORD, 'oldsaltoldsaltoldsalt1', 64).toString('hex')].join('$');
  world.store.run('UPDATE users SET password = ?', old);
  await world.person().ok('POST', '/auth/login', { username: 'sita', password: PASSWORD });
  assert.match(world.store.one('SELECT password FROM users').password, /^scrypt\$32768\$8\$3\$/);
  await world.person().ok('POST', '/auth/login', { username: 'sita', password: PASSWORD });
});

test('deleting an account removes the person, the rooms and the messages', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const other = await world.broadcast();
  await owner.ok('POST', '/rooms/' + other.id + '/messages', { id: messageId(), text: 'hello' });
  const viewer = await world.guest();
  const events = await viewer.listen(id);
  await refused(owner.try('DELETE', '/account', { password: 'wrong password' }), 403, 'WRONG_CREDENTIALS');
  await owner.ok('DELETE', '/account', { password: PASSWORD });
  assert.equal((await events.next('broadcast')).reason, 'account');
  assert.ok(await events.ended());
  await refused(viewer.try('GET', '/rooms/' + id), 404, 'ROOM_NOT_FOUND');
  assert.equal(world.store.one('SELECT COUNT(*) AS n FROM messages').n, 0);
  assert.equal(world.store.one('SELECT COUNT(*) AS n FROM users WHERE id = ?', owner.me.id).n, 0);
  assert.equal(world.media.appRooms().length, 1, 'only the other broadcast is left on the media server');
});

test('a guest keeps one identity, and guests without use are forgotten', async t => {
  const world = await start(t);
  const guest = await world.guest('  Ram \u202e\u200b Bahadur ');
  assert.equal(guest.me.name, 'Ram Bahadur');
  assert.equal((await guest.ok('POST', '/session/guest', { displayName: 'Other' })).user.id, guest.me.id);
  world.later(32 * 24 * 60 * 60 * 1000);
  world.store.cleanUp(Date.now() + 32 * 24 * 60 * 60 * 1000);
  assert.equal(world.store.one('SELECT COUNT(*) AS n FROM users').n, 0);
});

test('new guests are limited per address, not for everybody', async t => {
  const world = await start(t, { env: { HAMI_LIVE_PUBLIC_URL: 'https://live.example.com' }, rates: { guest: { burst: 2, everyMs: 60000 } } });
  const from = address => new Person(world, { 'X-Forwarded-For': address }).try('POST', '/session/guest', {});
  for (const status of [201, 201, 429]) assert.equal((await from('203.0.113.9')).status, status);
  assert.equal((await from('203.0.113.10')).status, 201);
  // One IPv6 customer has a whole network.
  for (const [address, status] of [['2001:db8:1:2::1', 201], ['2001:db8:1:2::2', 201], ['2001:db8:1:2:9::3', 429], ['2001:db8:1:3::1', 201]]) {
    assert.equal((await from(address)).status, status, address);
  }
});

test('what a session began ends with it: broadcast, picture and events', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const studio = await owner.listen(id, '?studio=' + owner.studio);
  const laptop = world.person();
  laptop.me = (await laptop.ok('POST', '/auth/login', { username: owner.me.username, password: PASSWORD })).user;
  await laptop.watch(id, owner.me.id + '.laptop');
  const media = () => world.media.rooms.get(mediaRoom);
  const settle = async ready => { for (let i = 0; i < 100 && !ready(); i++) await new Promise(resolve => setTimeout(resolve, 10)); assert.ok(ready()); };
  await laptop.ok('DELETE', '/session');
  await settle(() => media().viewers.size === 0);
  assert.equal(media().publishers.size, 1, 'the phone is still on air');
  // Somebody changes the password on another device: the phone is out.
  await laptop.ok('POST', '/auth/login', { username: owner.me.username, password: PASSWORD });
  await laptop.ok('POST', '/account/password', { current: PASSWORD, password: 'another long one' });
  await studio.next('signed-out');
  assert.ok(await studio.ended());
  await settle(() => media().publishers.size === 0);
  assert.equal((await owner.signal('/publisher', { room_id: mediaRoom, publisher_id: owner.me.id, token: owner.publishToken })).status, 401);
});

test('a media token is worth nothing without the session of its owner', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const thief = await world.guest();
  const offer = { room_id: mediaRoom, publisher_id: owner.me.id, offer: 'sdp', token: owner.publishToken };
  assert.equal((await thief.signal('/publisher', offer)).status, 401);
  assert.equal((await world.person().signal('/publisher', offer)).status, 401);
  assert.equal((await thief.raw('GET', `/media/primary/rooms/${mediaRoom}/members?token=${owner.publishToken}`)).status, 401);
  assert.equal((await owner.signal('/publisher', offer)).status, 200);
  assert.ok(id);
});

// --- requests from elsewhere ---------------------------------------------------

test('a foreign page cannot change anything with the visitor\'s cookie', async t => {
  const world = await start(t);
  const person = await world.member();
  for (const headers of [{ 'X-Hami-Live': '' }, { Origin: 'https://evil.example' }, { Origin: 'null' }]) {
    await refused(person.try('POST', '/rooms', { title: 'Evening songs' }, headers), 403, 'FOREIGN_REQUEST');
  }
  assert.equal((await person.try('POST', '/rooms', { title: 'Evening songs' }, { Origin: world.url })).status, 201);
});

test('a host name of somebody else does not reach a local server', async t => {
  const world = await start(t);
  const status = await new Promise(resolve => {
    http.get(world.url + '/api/config', { headers: { Host: 'evil.example' } }, response => { response.resume(); resolve(response.statusCode); });
  });
  assert.equal(status, 403);
});

test('pages forbid inline scripts, foreign resources and frames', async t => {
  const world = await start(t);
  for (const url of ['/', '/r/room-123']) {
    const response = await fetch(world.url + url);
    const policy = response.headers.get('content-security-policy');
    assert.equal(response.status, 200);
    assert.match(policy, /default-src 'none'; script-src 'self' 'wasm-unsafe-eval' https:\/\/cdn\.jsdelivr\.net\/npm\/deepar@5\.6\.22\/js\/deepar\.js; style-src 'self';/);
    assert.match(policy, /connect-src 'self' https:\/\/cdn\.jsdelivr\.net\/npm\/deepar@5\.6\.22\/;/);
    assert.match(policy, /frame-ancestors 'none'/);
    assert.ok(!policy.includes("'unsafe-eval'"));
    assert.ok(!policy.includes("'unsafe-inline'"));
    assert.equal(response.headers.get('x-content-type-options'), 'nosniff');
  }
  // Android opens links to rooms in the app only if the server vouches for it.
  assert.equal((await fetch(world.url + '/.well-known/assetlinks.json')).status, 404);
  const print = Array(32).fill('AB').join(':');
  const linked = await start(t, { env: { HAMI_LIVE_ANDROID_CERT_SHA256: print } });
  const [statement] = await (await fetch(linked.url + '/.well-known/assetlinks.json')).json();
  assert.deepEqual(statement.target, { namespace: 'android_app', package_name: 'org.hamisystems.hamilive', sha256_cert_fingerprints: [print] });
  assert.equal((await fetch(world.url + '/../server.mjs')).status, 404);
  assert.equal((await fetch(world.url + '/', { method: 'POST' })).status, 404);
});

test('the page shows the links of the people who run the service', async t => {
  const links = async env => (await (await start(t, { env })).person().ok('GET', '/config')).links;
  assert.deepEqual(await links({}), {});
  assert.deepEqual(await links({ HAMI_LIVE_PRIVACY_URL: 'https://example.com/privacy', HAMI_LIVE_CONTACT_URL: 'mailto:help@example.com' }), { privacy: 'https://example.com/privacy', contact: 'mailto:help@example.com' });
  await assert.rejects(links({ HAMI_LIVE_TERMS_URL: 'javascript:alert(1)' }), /must start with https/);
});

test('odd and oversized requests get an answer and do no harm', async t => {
  const world = await start(t);
  const person = await world.member();
  await refused(person.try('POST', '/rooms', '{broken'), 400, 'INVALID_JSON');
  await refused(person.try('POST', '/rooms', '[]'), 400, 'INVALID_JSON');
  await refused(person.try('POST', '/rooms', JSON.stringify({ title: 'x'.repeat(40000) })), 413, 'BODY_TOO_LARGE');
  await refused(person.try('GET', '/bootstrap'), 404, 'NOT_FOUND');
  await refused(person.try('DELETE', '/config'), 405, 'METHOD_NOT_ALLOWED');
  await refused(person.try('POST', '/rooms', { title: { toString: 'x' } }), 400, 'INVALID_TITLE');
  assert.equal(world.logged.filter(([text]) => text === 'error').length, 0);
});

test('nothing public names the media server, its keys or the database', async t => {
  const world = await start(t);
  const { id } = await world.broadcast();
  const guest = await world.guest();
  const answers = [];
  for (const path of ['/health', '/config', '/rooms', '/rooms/' + id]) answers.push(await guest.ok('GET', path));
  const token = await guest.token(id);
  answers.push({ ...token, token: '' });
  const text = JSON.stringify(answers);
  for (const secret of ['the-admin-key', '/not/used', world.media.url, 'memory']) assert.ok(!text.includes(secret), secret);
  assert.equal(token.serverUrl, world.url + '/media/primary');
});

// --- rooms and who may enter ---------------------------------------------------

test('only an account can create a room or go live', async t => {
  const world = await start(t);
  const guest = await world.guest();
  await refused(world.person().try('POST', '/rooms', { title: 'Evening songs' }), 401, 'SESSION_REQUIRED');
  await refused(guest.try('POST', '/rooms', { title: 'Evening songs' }), 403, 'ACCOUNT_REQUIRED');
  const { owner, id } = await world.broadcast();
  for (const person of [guest, await world.member()]) {
    const code = person === guest ? 'ACCOUNT_REQUIRED' : 'NOT_ALLOWED';
    await refused(person.try('POST', '/rooms/' + id + '/broadcast'), 403, code);
    await refused(person.try('PATCH', '/rooms/' + id, { title: 'Mine now' }), 403, code);
  }
  await refused((await world.member()).try('DELETE', '/rooms/' + id), 403, 'NOT_ALLOWED');
  await refused((await world.member()).try('DELETE', '/rooms/' + id + '/broadcast'), 403, 'NOT_ALLOWED');
  assert.equal((await owner.ok('GET', '/rooms/' + id)).room.title, 'Evening songs');
});

test('a room has a checked title, category, description and settings', async t => {
  const world = await start(t);
  const owner = await world.member();
  const { room } = await owner.ok('POST', '/rooms', { title: '  भजन \u200b सन्ध्या ', category: 'Music', description: 'One\r\n\r\n\r\n\r\nTwo', chat: 'accounts', visibility: 'private' });
  assert.deepEqual([room.title, room.category, room.description, room.chat, room.visibility, room.state], ['भजन सन्ध्या', 'Music', 'One\n\nTwo', 'accounts', 'private', 'offline']);
  for (const [input, code] of [[{ title: 'ab' }, 'INVALID_TITLE'], [{ title: 'x'.repeat(61) }, 'TOO_LONG'], [{ category: 'Nonsense' }, 'INVALID_CATEGORY'], [{ visibility: 'secret' }, 'INVALID_VISIBILITY'], [{ description: 'x'.repeat(281) }, 'TOO_LONG']]) {
    await refused(owner.try('PATCH', '/rooms/' + room.id, input), 400, code);
  }
  assert.equal((await owner.ok('PATCH', '/rooms/' + room.id, { title: 'New title' })).room.category, 'Music');
});

test('the directory shows live rooms first, finds them, and never invents one', async t => {
  const world = await start(t);
  const visitor = world.person();
  assert.deepEqual(await visitor.ok('GET', '/rooms'), { rooms: [], liveCount: 0, more: false });
  const music = await world.broadcast({ title: 'Evening songs', category: 'Music' });
  const talk = await world.broadcast({ title: '100% talk', category: 'Talk' });
  await world.broadcast({ title: 'Family only', visibility: 'private' });
  const silent = await world.member();
  const { room } = await silent.ok('POST', '/rooms', { title: 'Never live' });
  await silent.ok('POST', '/rooms/' + room.id + '/broadcast'); // started, but no camera yet
  await music.owner.ok('DELETE', '/rooms/' + music.id + '/broadcast');
  const { rooms, liveCount } = await visitor.ok('GET', '/rooms');
  assert.deepEqual(rooms.map(entry => [entry.id, entry.state]), [[talk.id, 'live'], [music.id, 'offline']]);
  assert.equal(liveCount, 1);
  const search = async query => (await visitor.ok('GET', '/rooms?' + new URLSearchParams(query))).rooms.map(entry => entry.id);
  assert.deepEqual(await search({ q: 'EVENING' }), [music.id]);
  assert.deepEqual(await search({ q: '0%' }), [talk.id]);
  assert.deepEqual(await search({ q: '_' }), []);
  assert.deepEqual(await search({ q: talk.owner.me.name }), [talk.id]);
  assert.deepEqual(await search({ category: 'Music' }), [music.id]);
  assert.deepEqual(await search({ live: '1' }), [talk.id]);
});

test('a private room does not exist for others until they have the invitation', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast({ visibility: 'private' });
  const [guest, friend] = [await world.guest(), await world.member()];
  for (const person of [guest, friend, world.person()]) await refused(person.try('GET', '/rooms/' + id), 404, 'ROOM_NOT_FOUND');
  await refused(friend.try('POST', '/rooms/' + id + '/token', { role: 'subscribe' }), 404, 'ROOM_NOT_FOUND');
  await refused(friend.try('GET', '/rooms/' + id + '/events'), 404, 'ROOM_NOT_FOUND');
  await refused(friend.try('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'hi' }), 404, 'ROOM_NOT_FOUND');
  await refused(friend.try('POST', '/reports', { roomId: id, reason: 'spam' }), 404, 'ROOM_NOT_FOUND');
  await refused(friend.try('POST', '/rooms/' + id + '/join', {}), 404, 'ROOM_NOT_FOUND');
  const { code } = await owner.ok('POST', '/rooms/' + id + '/invite');
  await refused(guest.try('POST', '/rooms/' + id + '/join', { invite: code }), 403, 'ACCOUNT_REQUIRED');
  await refused(friend.try('POST', '/rooms/' + id + '/join', { invite: code + 'x' }), 404, 'ROOM_NOT_FOUND');
  const { room } = await friend.ok('POST', '/rooms/' + id + '/join', { invite: code });
  assert.equal(room.you.role, 'member');
  assert.equal(room.invite, undefined, 'only the owner sees the invitation');
  assert.equal((await friend.watch(id)).status, 200);
  assert.deepEqual((await friend.ok('GET', '/rooms/mine')).rooms.map(entry => entry.id), [id]);
  await owner.ok('DELETE', '/rooms/' + id + '/invite');
  await refused((await world.member()).try('POST', '/rooms/' + id + '/join', { invite: code }), 404, 'ROOM_NOT_FOUND');
  // The friend leaves again.
  await friend.ok('DELETE', '/rooms/' + id + '/membership');
  await refused(friend.try('GET', '/rooms/' + id), 404, 'ROOM_NOT_FOUND');
  assert.equal(world.media.rooms.get(world.broadcasts.running(id).media_room).viewers.size, 0);
});

test('making a room private sends everybody away who is not a member', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const guest = await world.guest();
  await guest.watch(id);
  const events = await guest.listen(id);
  await owner.ok('PATCH', '/rooms/' + id, { visibility: 'private' });
  assert.equal((await events.next('closed')).reason, 'private');
  assert.equal(world.media.rooms.get(mediaRoom).viewers.size, 0);
  assert.equal((await guest.signal('/viewer', { room_id: mediaRoom, viewer_id: guest.me.id, subscriber_id: 'again', token: guest.viewToken })).status, 403);
});

// --- broadcasts and the media server --------------------------------------------

test('a broadcast is live only while the media server sees a publisher', async t => {
  const world = await start(t);
  const owner = await world.member();
  const { room } = await owner.ok('POST', '/rooms', { title: 'Evening songs' });
  assert.equal((await owner.ok('GET', '/rooms/' + room.id)).room.broadcast, null);
  const events = await owner.listen(room.id, '?studio=' + owner.studio);
  await owner.ok('POST', '/rooms/' + room.id + '/broadcast');
  assert.equal((await events.next('broadcast')).state, 'starting');
  assert.equal((await events.next('you')).canChat, true);
  await world.look();
  assert.equal((await owner.ok('GET', '/rooms/' + room.id)).room.state, 'offline', 'nobody sees it before there is a picture');
  await owner.publish(room.id);
  await world.look();
  const live = await events.next('broadcast');
  assert.equal(live.state, 'live');
  assert.ok(live.startedAt > 0);
  await owner.signal('/publisher/leave', { room_id: world.broadcasts.running(room.id).media_room, publisher_id: owner.me.id, token: owner.publishToken });
  await world.look();
  assert.equal((await events.next('broadcast')).state, 'interrupted');
});

test('ending a broadcast closes its media room and tells everybody', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const guest = await world.guest();
  const events = await guest.listen(id);
  await owner.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'Thank you' });
  await new Promise(resolve => setTimeout(resolve, 100)); // until the viewers are counted
  world.later(65000);
  await world.look();
  const answer = await owner.ok('DELETE', '/rooms/' + id + '/broadcast');
  assert.equal(answer.mediaStopped, true);
  assert.deepEqual([answer.summary.peakViewers, answer.summary.messages], [1, 1]);
  assert.ok(answer.summary.seconds >= 65 && answer.summary.seconds < 70, String(answer.summary.seconds));
  assert.ok(!world.media.rooms.has(mediaRoom));
  const ended = await events.next('broadcast');
  assert.deepEqual([ended.state, ended.reason], ['ended', 'host']);
  await refused(guest.try('POST', '/rooms/' + id + '/token', { role: 'subscribe' }), 409, 'NOT_LIVE');
  assert.equal((await owner.ok('DELETE', '/rooms/' + id + '/broadcast')).ended, true, 'ending twice is fine');
  // The next broadcast has another media room, so old tokens are worthless.
  await owner.ok('POST', '/rooms/' + id + '/broadcast');
  assert.notEqual(world.broadcasts.running(id).media_room, mediaRoom);
});

test('starting twice at the same time gives one broadcast', async t => {
  const world = await start(t);
  const owner = await world.member();
  const { room } = await owner.ok('POST', '/rooms', { title: 'Evening songs' });
  const answers = await Promise.all([1, 2, 3].map(() => owner.try('POST', '/rooms/' + room.id + '/broadcast')));
  assert.deepEqual(answers.map(answer => answer.status).sort(), [200, 200, 201]);
  assert.equal(world.media.appRooms().length, 1);
});

test('without the media server nobody goes live, and nothing is left behind', async t => {
  const world = await start(t);
  const owner = await world.member();
  const { room } = await owner.ok('POST', '/rooms', { title: 'Evening songs' });
  world.media.down = true;
  await refused(owner.try('POST', '/rooms/' + room.id + '/broadcast'), 503, 'MEDIA_UNAVAILABLE');
  assert.equal(world.broadcasts.running(room.id), undefined);
  assert.equal((await owner.ok('GET', '/health')).mediaConfigured, false);
  world.media.down = false;
  assert.equal((await owner.try('POST', '/rooms/' + room.id + '/broadcast')).status, 201);
});

test('after a restart of the media server the broadcast goes on in the same media room', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const events = await owner.listen(id, '?studio=' + owner.studio);
  world.media.restart();
  assert.equal((await owner.signal('/publisher', { room_id: mediaRoom, publisher_id: owner.me.id, token: owner.publishToken })).status, 404);
  await world.look();
  assert.equal((await events.next('broadcast')).state, 'interrupted');
  assert.equal((await owner.signal('/publisher', { room_id: mediaRoom, publisher_id: owner.me.id, token: owner.publishToken })).status, 200);
  await world.look();
  assert.equal((await events.next('broadcast')).state, 'live');
});

test('a broadcast whose host stays away ends; time without the media server does not count', async t => {
  const world = await start(t, { away: 60000 });
  const { id, mediaRoom } = await world.broadcast();
  world.media.down = true;
  for (let i = 0; i < 5; i++) { world.later(50000); await world.look(); }
  assert.ok(world.broadcasts.running(id), 'the media server was down for 250 seconds');
  world.media.down = false;
  world.media.rooms.get(mediaRoom).publishers.clear();
  world.later(50000);
  await world.look();
  assert.ok(world.broadcasts.running(id));
  world.later(20000);
  await world.look();
  assert.equal(world.broadcasts.running(id), undefined);
  assert.equal(world.broadcasts.latest(id).end_reason, 'host_away');
  assert.ok(!world.media.rooms.has(mediaRoom));
});

test('left-over media rooms of this app are deleted, others are not', async t => {
  const world = await start(t);
  const { mediaRoom } = await world.broadcast();
  const name = world.broadcasts.prefix + 'leftover';
  for (const room of [name, 'hl-otherapp-1', 'somebody-else']) await world.media.sign && world.media.rooms.set(room, { publishers: new Set(), viewers: new Map(), streams: new Set() });
  await world.look();
  assert.deepEqual(world.media.appRooms().sort(), [mediaRoom, 'hl-otherapp-1', 'somebody-else'].sort());
});

test('a broadcast that could not be closed on the media server is closed later', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  world.media.down = true;
  assert.equal((await owner.ok('DELETE', '/rooms/' + id + '/broadcast')).mediaStopped, false);
  world.media.down = false;
  await world.look();
  assert.ok(!world.media.rooms.has(mediaRoom));
});

test('the second device of a host takes over and the first one is told', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const first = await owner.listen(id, '?studio=' + owner.studio);
  await owner.token(id, 'publish', 'studio-second');
  assert.equal((await first.next('replaced')).studio, owner.studio);
  await refused(owner.try('POST', '/rooms/' + id + '/token', { role: 'publish', studio: owner.studio }), 409, 'STUDIO_REPLACED');
  await owner.token(id, 'publish', 'studio-second');
  const again = await owner.listen(id, '?studio=' + owner.studio);
  assert.equal((await again.next('replaced')).studio, owner.studio, 'also after a reconnection');
});

test('a restart of this server keeps broadcasts, seats, chat and sessions', async t => {
  const media = await fakeMedia();
  t.after(() => media.close());
  const database = path.join(folder(t), 'live.sqlite');
  const before = await start(t, { media, database });
  const { owner, id } = await before.broadcast();
  await owner.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'before the restart' });
  await before.close();
  const after = await start(t, { media, database });
  owner.world = after;
  await after.look();
  const events = await owner.listen(id, '?studio=' + owner.studio);
  assert.equal(events.hello.room.state, 'live');
  assert.deepEqual(events.hello.messages.map(message => message.text), ['before the restart']);
  assert.equal((await owner.publish(id)).status, 200);
});

// --- signaling proxy --------------------------------------------------------------

test('the signaling proxy passes on only what the app needs', async t => {
  const world = await start(t);
  const { owner, mediaRoom, id } = await world.broadcast();
  const guest = await world.guest();
  const { token } = await guest.token(id);
  const status = async (method, path, body) => (await guest.raw(method, '/media/primary' + path, body)).status;
  assert.equal(await status('GET', `/rooms/${mediaRoom}/members?token=${token}`), 200);
  assert.equal(await status('GET', `/rooms/live/members?token=${token}`), 401);
  for (const [method, path] of [['GET', '/stats'], ['GET', '/health'], ['GET', '/metrics'], ['GET', '/admin/rooms'], ['DELETE', '/admin/rooms/live'], ['GET', `/rooms/${mediaRoom}/peers?token=${token}`]]) {
    assert.equal(await status(method, path), 404, path);
  }
  for (const path of [`/rooms/${mediaRoom}/chat`, `/rooms/${mediaRoom}/peer-signal`, '/browser-token']) assert.equal(await status('POST', path, { token }), 404, path);
  assert.equal((await fetch(world.url + '/media/other/publisher', { method: 'POST' })).status, 404);
  const answer = await guest.raw('GET', `/media/primary/rooms/${mediaRoom}/members?token=${token}`);
  assert.equal(answer.headers.get('access-control-allow-origin'), null);
  assert.equal((await guest.signal('/publisher', { room_id: mediaRoom, publisher_id: guest.me.id, token })).status, 403);
  assert.equal((await guest.signal('/viewer', { token: 'nonsense' })).status, 401);
  assert.ok(owner.publishToken);
});

test('a media event stream that falls silent is closed, so that the client connects again', async t => {
  const world = await start(t, { silence: 150 });
  const { id, mediaRoom } = await world.broadcast();
  const guest = await world.guest();
  const { token } = await guest.token(id);
  const stream = await guest.raw('GET', `/media/primary/rooms/${mediaRoom}/events?token=${token}`);
  const began = Date.now();
  await assert.rejects(async () => { for await (const chunk of stream.body) assert.ok(chunk); });
  assert.ok(Date.now() - began < 2000);
});

test('the media server learns the address of the client, not of the proxy', async t => {
  const world = await start(t, { env: { HAMI_LIVE_PUBLIC_URL: 'https://live.example.com' } });
  const { id } = await world.broadcast();
  const guest = await world.guest();
  guest.headers = { 'X-Forwarded-For': '6.6.6.6, 203.0.113.9' };
  await guest.watch(id);
  assert.equal(world.media.requests.findLast(request => request.path === '/viewer').headers['x-forwarded-for'], '203.0.113.9');
});

test('a token that is still valid does not help after the seat is gone', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const singer = await world.member();
  await refused(singer.try('POST', '/rooms/' + id + '/token', { role: 'publish', studio: singer.studio }), 403, 'NOT_ON_STAGE');
  await singer.ok('POST', '/rooms/' + id + '/stage');
  await owner.ok('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'approve' });
  assert.equal((await singer.publish(id)).status, 200);
  assert.deepEqual(await owner.ok('DELETE', `/rooms/${id}/stage/${singer.me.id}`), { left: true, mediaStopped: true });
  assert.deepEqual([...world.media.rooms.get(mediaRoom).publishers], [owner.me.id]);
  assert.equal((await singer.signal('/publisher', { room_id: mediaRoom, publisher_id: singer.me.id, token: singer.publishToken })).status, 403);
  assert.equal((await singer.watch(id)).status, 200, 'watching is still allowed');
});

// --- stage --------------------------------------------------------------------------

test('a viewer asks for a seat, the owner decides, and everybody sees the stage', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const [guest, singer] = [await world.guest(), await world.member()];
  await refused(guest.try('POST', '/rooms/' + id + '/stage'), 403, 'ACCOUNT_REQUIRED');
  const studio = await owner.listen(id, '?studio=' + owner.studio);
  const [watching, asking] = [await guest.listen(id), await singer.listen(id)];
  assert.equal((await singer.ok('POST', '/rooms/' + id + '/stage')).stage, 'pending');
  assert.equal((await singer.ok('POST', '/rooms/' + id + '/stage')).stage, 'pending');
  assert.deepEqual((await studio.next('requests')).requests.map(request => request.user.id), [singer.me.id]);
  assert.equal(watching.count('requests'), 0, 'only the owner sees who is waiting');
  await refused(singer.try('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'approve' }), 403, 'NOT_ALLOWED');
  await owner.ok('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'approve' });
  assert.deepEqual((await studio.next('requests')).requests, [], 'nobody waits any more');
  assert.equal((await asking.next('you', you => you.stage === 'approved')).canPublish, true);
  assert.deepEqual((await watching.next('stage')).stage.map(host => [host.id, host.role]), [[owner.me.id, 'owner'], [singer.me.id, 'cohost']]);
  assert.equal((await singer.ok('DELETE', '/rooms/' + id + '/stage')).left, true);
  assert.equal((await watching.next('stage')).stage.length, 1);
});

test('seats end with the broadcast, and a co-host who left without a word loses the seat', async t => {
  const world = await start(t, { away: 60000 });
  const { owner, id, mediaRoom } = await world.broadcast({ visibility: 'private' });
  const { code } = await owner.ok('POST', '/rooms/' + id + '/invite');
  const [singer, late] = [await world.member(), await world.member()];
  for (const person of [singer, late]) {
    await person.ok('POST', '/rooms/' + id + '/join', { invite: code });
    await person.ok('POST', '/rooms/' + id + '/stage');
    await owner.ok('POST', `/rooms/${id}/stage/${person.me.id}`, { decision: 'approve' });
  }
  const seats = async () => (await owner.ok('GET', '/rooms/' + id)).room.stage.map(host => host.id);
  const studio = await singer.listen(id, '?studio=' + singer.studio);
  await singer.publish(id);
  await world.look();
  studio.close();
  await new Promise(resolve => setTimeout(resolve, 50));
  world.later(50000);
  await world.look();
  assert.equal((await seats()).length, 3, 'a short absence is no problem');
  world.later(20000);
  await world.look();
  assert.deepEqual(await seats(), [owner.me.id, late.me.id]);
  assert.deepEqual([...world.media.rooms.get(mediaRoom).publishers], [owner.me.id]);
  world.later(300000);
  await world.look();
  assert.deepEqual(await seats(), [owner.me.id], 'who never comes loses the seat after five minutes');
  await late.ok('POST', '/rooms/' + id + '/stage');
  await owner.ok('POST', `/rooms/${id}/stage/${late.me.id}`, { decision: 'approve' });
  const watching = await late.listen(id);
  await owner.ok('DELETE', '/rooms/' + id + '/broadcast');
  assert.equal((await watching.next('you')).canPublish, false);
  assert.deepEqual(await seats(), [owner.me.id]);
  assert.equal((await late.ok('GET', '/rooms/' + id)).room.you.role, 'member', 'still a member of the private room');
});

test('after a refusal one can ask again only after a minute', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const singer = await world.member();
  await singer.ok('POST', '/rooms/' + id + '/stage');
  await owner.ok('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'decline' });
  await refused(singer.try('POST', '/rooms/' + id + '/stage'), 429, 'TOO_MANY_REQUESTS');
  world.later(61000);
  assert.equal((await singer.ok('POST', '/rooms/' + id + '/stage')).stage, 'pending');
  await singer.ok('DELETE', '/rooms/' + id + '/stage');
  await refused(owner.try('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'approve' }), 409, 'NOT_WAITING');
});

test('a request for a seat disappears after its sender has left', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const studio = await owner.listen(id, '?studio=' + owner.studio);
  const [gone, here] = [await world.member(), await world.member()];
  const streams = [await gone.listen(id), await here.listen(id)];
  for (const person of [gone, here]) await person.ok('POST', '/rooms/' + id + '/stage');
  await world.look();
  streams[0].close();
  await new Promise(resolve => setTimeout(resolve, 50));
  world.later(50000);
  await world.look();
  assert.equal((await owner.ok('GET', '/rooms/' + id)).room.requests.length, 2, 'a short break is no problem');
  world.later(20000);
  await world.look();
  for (let i = 1; i <= 3; i++) await studio.next('requests'); // one, two, and one again
  assert.deepEqual(studio.last('requests').requests.map(({ user }) => user.id), [here.me.id]);
});

test('a stage has at most ten seats, also when many are approved at once', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const people = await Promise.all(Array.from({ length: 11 }, () => world.member()));
  for (const person of people) await person.ok('POST', '/rooms/' + id + '/stage');
  const answers = await Promise.all(people.map(person => owner.try('POST', `/rooms/${id}/stage/${person.me.id}`, { decision: 'approve' })));
  assert.equal(answers.filter(answer => answer.status === 200).length, 9);
  assert.equal(answers.filter(answer => answer.code === 'STAGE_FULL').length, 2);
  assert.equal((await owner.ok('GET', '/rooms/' + id)).room.stage.length, 10);
});

// --- chat ------------------------------------------------------------------------------

test('messages carry the real sender, in order, once', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const guest = await world.guest('Ram');
  const events = await guest.listen(id);
  const sent = { id: messageId(), text: 'नमस्ते '.repeat(20).trim(), from: 'Somebody else', user: { name: 'Fake' } };
  const { message } = await guest.ok('POST', '/rooms/' + id + '/messages', sent);
  assert.deepEqual({ ...message, seq: 0, at: 0 }, { seq: 0, at: 0, id: sent.id, text: sent.text, user: { id: guest.me.id, name: 'Ram', username: null, kind: 'guest', role: '' } });
  const repeated = await guest.try('POST', '/rooms/' + id + '/messages', sent);
  assert.deepEqual([repeated.status, repeated.body.message.seq], [200, message.seq]);
  await owner.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'Welcome' });
  assert.equal((await events.next('message')).seq, message.seq);
  const second = await events.next('message');
  assert.equal(second.user.role, 'owner');
  assert.ok(second.seq > message.seq);
  assert.equal(events.count('message'), 2);
  const late = await owner.listen(id);
  assert.deepEqual(late.hello.messages.map(entry => entry.text), [sent.text, 'Welcome']);
});

test('messages are checked and limited, and the host can close the chat', async t => {
  const world = await start(t, { rates: { guestChat: { burst: 2, everyMs: 60000 } } });
  const { owner, id } = await world.broadcast();
  const guest = await world.guest();
  const say = (text, person = guest) => person.try('POST', '/rooms/' + id + '/messages', { id: messageId(), text });
  for (const text of ['', '   \n ', '\u200b\u2800', undefined]) await refused(say(text), 400, 'EMPTY_MESSAGE');
  await refused(say('x'.repeat(501)), 400, 'TOO_LONG');
  await refused(say(Array(10).fill('x').join('\n')), 400, 'TOO_LONG');
  await refused(guest.try('POST', '/rooms/' + id + '/messages', { id: 'short', text: 'x' }), 400, 'INVALID_ID');
  assert.equal((await say('क'.repeat(500))).status, 201);
  assert.equal((await say('<img src=x onerror=alert(1)>')).body.message.text, '<img src=x onerror=alert(1)>');
  await refused(say('too fast'), 429, 'TOO_MANY_REQUESTS');
  await owner.ok('PATCH', '/rooms/' + id, { chat: 'accounts' });
  await refused(say('hello'), 403, 'CHAT_CLOSED');
  assert.equal((await say('hello', await world.member())).status, 201);
  await owner.ok('PATCH', '/rooms/' + id, { chat: 'off' });
  await refused(say('hello', await world.member()), 403, 'CHAT_CLOSED');
  assert.equal((await say('hello', owner)).status, 201);
  await owner.ok('DELETE', '/rooms/' + id + '/broadcast');
  await refused(say('hello', owner), 409, 'NOT_LIVE');
});

test('older messages can be read page by page', async t => {
  const world = await start(t, { rates: { chat: { burst: 1000, everyMs: 1 } } });
  const { owner, id } = await world.broadcast();
  for (let i = 1; i <= 120; i++) await owner.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'number ' + i });
  const { hello } = await owner.listen(id);
  assert.deepEqual([hello.messages.length, hello.messages[0].text, hello.messages.at(-1).text, hello.more], [50, 'number 71', 'number 120', true]);
  const second = await owner.ok('GET', `/rooms/${id}/messages?before=${hello.messages[0].seq}`);
  const third = await owner.ok('GET', `/rooms/${id}/messages?before=${second.messages[0].seq}`);
  assert.deepEqual([third.messages.length, third.messages[0].text, third.more], [20, 'number 1', false]);
});

test('one can remove the own message, the owner every message', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const other = await world.broadcast();
  const [ram, gita] = [await world.guest('Ram'), await world.guest('Gita')];
  const say = async (person, text) => (await person.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text })).message.seq;
  const [first, second] = [await say(ram, 'one'), await say(ram, 'two')];
  const events = await gita.listen(id);
  await refused(gita.try('DELETE', `/rooms/${id}/messages/${first}`), 403, 'NOT_ALLOWED');
  await refused(other.owner.try('DELETE', `/rooms/${other.id}/messages/${first}`), 404, 'MESSAGE_NOT_FOUND');
  await ram.ok('DELETE', `/rooms/${id}/messages/${first}`);
  await owner.ok('DELETE', `/rooms/${id}/messages/${second}`);
  assert.deepEqual([(await events.next('message-removed')).seq, (await events.next('message-removed')).seq], [first, second]);
  assert.deepEqual((await gita.listen(id)).hello.messages, []);
});

// --- viewers ------------------------------------------------------------------------------

test('viewers are different people who are really there, without the hosts', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const studio = await owner.listen(id, '?studio=' + owner.studio);
  const [ram, gita] = [await world.guest(), await world.guest()];
  const tabs = [await ram.listen(id), await ram.listen(id)];
  await gita.listen(id);
  assert.deepEqual(await studio.next('viewers', ({ viewers }) => viewers === 2), { viewers: 2, hosts: [owner.me.id] });
  assert.equal((await owner.ok('GET', '/rooms/' + id)).room.viewers, 2);
  assert.equal((await world.person().ok('GET', '/rooms')).rooms[0].viewers, 2);
  tabs[0].close();
  await new Promise(resolve => setTimeout(resolve, 150));
  assert.equal(world.feed.viewers(id), 2, 'the second tab is still open');
  tabs[1].close();
  assert.equal((await studio.next('viewers', ({ viewers }) => viewers === 1)).viewers, 1);
  // Viewers learn at once that the host's page is gone.
  const watching = await gita.listen(id);
  assert.deepEqual(watching.hello.hosts, [owner.me.id]);
  studio.close();
  await watching.next('viewers', ({ hosts }) => hosts.length === 0);
});

test('somebody who vanished without a word is not counted for long', async t => {
  const { Feed } = await import('./feed.mjs');
  let now = 0;
  const feed = new Feed({ now: () => now, heartbeat: 10 });
  t.after(() => feed.stop());
  const response = () => ({ writeHead() {}, write() {}, on() {}, end() { this.writableEnded = true; }, writableLength: 0 });
  const [silent, present] = ['silent', 'present'].map(userId => feed.open(response(), { roomId: 'r', userId, hello: {} }));
  assert.equal(feed.viewers('r'), 2);
  now = 70000;
  assert.ok(feed.touch('r', 'present', present.id));
  assert.ok(!feed.touch('r', 'present', silent.id), 'only the own stream');
  now = 80000;
  await new Promise(resolve => setTimeout(resolve, 50));
  assert.equal(feed.viewers('r'), 1);
  assert.ok(silent.response.writableEnded);
});

test('a client that does not read is cut off', async () => {
  const { Feed } = await import('./feed.mjs');
  const feed = new Feed();
  let destroyed = false;
  const slow = { writeHead() {}, on() {}, end() {}, writableLength: 0, write(text) { this.writableLength += text.length; }, destroy() { destroyed = this.destroyed = true; } };
  feed.open(slow, { roomId: 'r', userId: 'u', hello: {} });
  for (let i = 0; i < 300; i++) feed.send('r', 'message', { text: 'x'.repeat(1000) });
  assert.ok(destroyed);
  assert.equal(feed.viewers('r'), 0);
  feed.stop();
});

test('one person cannot open streams without end', async t => {
  const world = await start(t);
  const { id } = await world.broadcast();
  const guest = await world.guest();
  const streams = [];
  for (let i = 0; i < 6; i++) streams.push(await guest.listen(id));
  assert.ok(await streams[0].ended());
  assert.ok(!streams[1].closed);
});

// --- moderation -----------------------------------------------------------------------------

test('a removed person is gone at once: events, media, chat and new tokens', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const [troll, guest] = [await world.guest('Troll'), await world.guest()];
  await troll.watch(id);
  await troll.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'rude' });
  const [events, watching] = [await troll.listen(id), await guest.listen(id)];
  const media = await troll.raw('GET', `/media/primary/rooms/${mediaRoom}/events?token=${troll.viewToken}`);
  await refused(guest.try('POST', `/rooms/${id}/removals`, { userId: troll.me.id }), 403, 'NOT_ALLOWED');
  await refused(owner.try('POST', `/rooms/${id}/removals`, { userId: owner.me.id }), 400, 'NOT_ALLOWED');
  assert.deepEqual(await owner.ok('POST', `/rooms/${id}/removals`, { userId: troll.me.id, deleteMessages: true }), { removed: true, mediaStopped: true });
  await events.next('removed');
  assert.ok(await events.ended());
  assert.equal((await watching.next('message-removed')).userId, troll.me.id);
  assert.equal(world.media.rooms.get(mediaRoom).viewers.size, 0);
  await assert.rejects(async () => { for await (const chunk of media.body) assert.ok(chunk); }, 'the media event stream is cut');
  for (const [method, path, body] of [['GET', ''], ['POST', '/token', { role: 'subscribe' }], ['GET', '/events'], ['POST', '/messages', { id: messageId(), text: 'x' }]]) {
    await refused(troll.try(method, '/rooms/' + id + path, body), 403, 'REMOVED_FROM_ROOM');
  }
  assert.equal((await troll.signal('/viewer', { room_id: mediaRoom, viewer_id: troll.me.id, subscriber_id: 'x', token: troll.viewToken })).status, 403);
  assert.deepEqual((await owner.ok('GET', `/rooms/${id}/people`)).removed.map(person => person.id), [troll.me.id]);
  await owner.ok('DELETE', `/rooms/${id}/removals/${troll.me.id}`);
  assert.equal((await troll.watch(id)).status, 200);
});

test('reports reach an administrator, who can act on them', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const [guest, admin] = [await world.guest('Ram'), await world.admin()];
  const { message } = await owner.ok('POST', '/rooms/' + id + '/messages', { id: messageId(), text: 'something bad' });
  await refused(guest.try('POST', '/reports', { roomId: id, reason: 'because' }), 400, 'INVALID_REASON');
  await guest.ok('POST', '/reports', { roomId: id, message: message.seq, reason: 'abuse', note: 'Please look' });
  await guest.ok('POST', '/reports', { roomId: id, reason: 'violence' });
  await owner.ok('DELETE', `/rooms/${id}/messages/${message.seq}`);
  for (const person of [guest, owner]) {
    for (const [method, path] of [['GET', '/admin/reports'], ['GET', '/admin/overview'], ['POST', '/admin/reports/1'], ['PUT', '/admin/users/' + guest.me.id + '/suspension'], ['DELETE', '/admin/users/' + guest.me.id + '/suspension']]) {
      await refused(person.try(method, path, method === 'GET' ? undefined : {}), 403, person === guest ? 'ACCOUNT_REQUIRED' : 'NOT_ALLOWED');
    }
  }
  const { reports } = await admin.ok('GET', '/admin/reports');
  assert.deepEqual(reports.map(report => [report.reason, report.message, report.target.id, report.reporter]), [['violence', null, owner.me.id, 'Ram'], ['abuse', 'something bad', owner.me.id, 'Ram']]);
  assert.equal((await admin.ok('GET', '/admin/overview')).broadcasts[0].id, id);
  await admin.ok('POST', '/admin/reports/' + reports[1].id, { action: 'dismiss' });
  const events = await guest.listen(id);
  await admin.ok('POST', '/admin/reports/' + reports[0].id, { action: 'end_broadcast' });
  assert.equal((await events.next('broadcast')).reason, 'admin');
  assert.equal((await admin.ok('GET', '/admin/reports')).reports.length, 0);
  assert.equal((await admin.ok('GET', '/admin/reports?status=resolved')).reports.length, 2);
  assert.deepEqual(world.store.all('SELECT action FROM moderation').map(row => row.action), ['broadcast ended']);
});

test('a suspended account is out everywhere until the suspension is lifted', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const admin = await world.admin();
  const events = await owner.listen(id, '?studio=' + owner.studio);
  await admin.ok('PUT', `/admin/users/${owner.me.id}/suspension`, { reason: 'spam' });
  assert.equal((await events.next('broadcast')).reason, 'admin');
  await events.next('removed');
  assert.equal(world.media.appRooms().length, 0);
  assert.equal((await owner.ok('GET', '/session')).user, null);
  await refused(owner.try('POST', '/auth/login', { username: owner.me.username, password: PASSWORD }), 403, 'ACCOUNT_SUSPENDED');
  await refused(owner.try('POST', '/auth/login', { username: owner.me.username, password: 'wrong password' }), 401, 'WRONG_CREDENTIALS');
  await refused(world.person().try('GET', '/rooms/' + id), 404, 'ROOM_NOT_FOUND');
  assert.equal((await world.person().ok('GET', '/rooms')).rooms.length, 0);
  await refused(admin.try('PUT', `/admin/users/${admin.me.id}/suspension`, {}), 400, 'NOT_ALLOWED');
  await admin.ok('DELETE', `/admin/users/${owner.me.id}/suspension`);
  await owner.ok('POST', '/auth/login', { username: owner.me.username, password: PASSWORD });
});

test('an administrator can close a room, but not take it over', async t => {
  const world = await start(t);
  const { id } = await world.broadcast({ visibility: 'private' });
  const admin = await world.admin();
  assert.equal((await admin.ok('GET', '/rooms/' + id)).room.you.canPublish, false);
  await refused(admin.try('PATCH', '/rooms/' + id, { title: 'Mine' }), 403, 'NOT_ALLOWED');
  await refused(admin.try('POST', '/rooms/' + id + '/token', { role: 'publish', studio: admin.studio }), 403, 'NOT_ON_STAGE');
  assert.deepEqual(await admin.ok('DELETE', '/rooms/' + id), { deleted: true, mediaStopped: true });
  assert.equal(world.media.appRooms().length, 0);
});

test('a database that is busy for a while does not stop the server', async t => {
  const file = path.join(folder(t), 'live.sqlite');
  new Store(file).close();
  const { DatabaseSync } = await import('node:sqlite');
  const logged = [];
  const app = createHamiLive({ env: { HAMI_LIVE_DATABASE_PATH: file }, pages: new Map(), claimEvery: 50, log: text => logged.push(text) });
  t.after(() => app.close());
  app.store.one('PRAGMA busy_timeout = 20');
  const other = new DatabaseSync(file);
  other.exec('BEGIN IMMEDIATE');
  await new Promise(resolve => setTimeout(resolve, 300));
  assert.ok(logged.includes('the database cannot be written'));
  other.exec('ROLLBACK');
  other.close();
  logged.length = 0;
  await new Promise(resolve => setTimeout(resolve, 200));
  assert.deepEqual(logged, []);
});

test('a viewer may leave while the database cannot be written', async t => {
  const file = path.join(folder(t), 'live.sqlite');
  const world = await start(t, { database: file });
  const { id, mediaRoom } = await world.broadcast();
  const viewer = await world.guest('Ann');
  await viewer.watch(id);
  world.store.one('PRAGMA busy_timeout = 20');
  const { DatabaseSync } = await import('node:sqlite');
  const other = new DatabaseSync(file);
  other.exec('BEGIN IMMEDIATE');
  const left = await viewer.signal('/viewer/leave', { room_id: mediaRoom, viewer_id: viewer.me.id, subscriber_id: viewer.me.id + '.1', token: viewer.viewToken });
  other.exec('ROLLBACK');
  other.close();
  assert.equal(left.status, 200);
  assert.equal((await viewer.try('GET', '/session')).status, 200, 'the server lives');
});

test('an account that was deleted does not come back from the old JSON file', t => {
  const at = folder(t);
  const old = path.join(at, 'demo-database.json');
  fs.writeFileSync(old, JSON.stringify({ users: [{ id: 'user-1', kind: 'account', username: 'anna', displayName: 'Anna', passwordHash: '00', passwordSalt: 'x' }], rooms: [] }));
  const store = new Store(path.join(at, 'live.sqlite'));
  t.after(() => store.close());
  assert.equal(importJSON(store, old, ['Community']).accounts, 1);
  store.run('DELETE FROM users');
  assert.equal(importJSON(store, old, ['Community']), null);
  assert.equal(store.one('SELECT COUNT(*) AS n FROM users').n, 0);
});

test('the server also starts through a link to its folder', t => {
  const at = folder(t);
  fs.symlinkSync(path.join(HERE, '..'), path.join(at, 'current'));
  const file = path.join(at, 'live.sqlite');
  const run = spawnSync(process.execPath, [path.join(at, 'current/demo-server/server.mjs'), 'init'], { env: { ...process.env, HAMI_LIVE_DATABASE_PATH: file }, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  assert.ok(fs.existsSync(file), 'the command did its work');
});

test('the media server gets only what was checked, not a second key in another spelling', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const viewer = await world.guest('Ann');
  const { token, room } = await viewer.token(id);
  const joined = { room_id: room, viewer_id: viewer.me.id, subscriber_id: 'one', key: { publisher_id: owner.me.id, track_id: 'video-0' }, offer: 'sdp', token };
  const other = (await owner.token(id, 'publish')).token;
  await viewer.signal('/viewer', JSON.stringify({ ...joined, TOKEN: other, ſubscriber_id: 'two', Subscriber_ID: 'three', roles: ['publish'] }));
  assert.deepEqual(world.media.requests.at(-1).body, joined);
  for (const subscriber_id of [' one', 'a b', 7, '', 'x'.repeat(200), null]) {
    assert.equal((await viewer.signal('/viewer', { ...joined, subscriber_id })).status, 400, JSON.stringify(subscriber_id));
  }
  const members = await viewer.raw('GET', `/media/primary/rooms/${room}/members?token=${token}&token=${other}&TOKEN=${other}&x=1`);
  assert.equal(members.status, 200);
  assert.equal((await viewer.raw('GET', `/media/primary/rooms/${room}/members?token=${token};a&token=${other}`)).status, 401, 'Go would skip the first one');
});

test('streams in one private room have independent publisher audiences and revocation', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast({ visibility: 'private' });
  const { code: invite } = await owner.ok('POST', '/rooms/' + id + '/invite');
  const cohost = await world.member('streamer_b');
  await cohost.ok('POST', '/rooms/' + id + '/join', { invite });
  await cohost.ok('POST', '/rooms/' + id + '/stage');
  await owner.ok('POST', '/rooms/' + id + '/stage/' + cohost.me.id, { decision: 'approve' });
  assert.equal((await cohost.publish(id)).status, 200);

  const viewerA = await world.member('viewer_a');
  const viewerB = await world.member('viewer_b');
  const both = await world.member('viewer_both');
  const memberOnly = await world.member('viewer_member_only');
  for (const viewer of [viewerA, viewerB, both, memberOnly]) await viewer.ok('POST', '/rooms/' + id + '/join', { invite });

  await owner.ok('PATCH', `/rooms/${id}/streams/${owner.me.id}/audience`, { mode: 'invited' });
  await cohost.ok('PATCH', `/rooms/${id}/streams/${cohost.me.id}/audience`, { mode: 'invited' });
  await owner.ok('PUT', `/rooms/${id}/streams/${owner.me.id}/audience`, { username: viewerA.me.username });
  await owner.ok('PUT', `/rooms/${id}/streams/${owner.me.id}/audience`, { username: both.me.username });
  await cohost.ok('PUT', `/rooms/${id}/streams/${cohost.me.id}/audience`, { username: viewerB.me.username });
  await cohost.ok('PUT', `/rooms/${id}/streams/${cohost.me.id}/audience`, { username: both.me.username });

  const streamsFor = async viewer => new Map((await viewer.ok('GET', `/rooms/${id}/streams`)).streams.map(stream => [stream.id, stream]));
  assert.equal((await streamsFor(viewerA)).get(owner.me.id).allowed, true);
  assert.equal((await streamsFor(viewerA)).get(cohost.me.id).allowed, false);
  assert.equal((await streamsFor(viewerB)).get(cohost.me.id).allowed, true);
  assert.equal((await streamsFor(viewerB)).get(owner.me.id).allowed, false);
  assert.equal((await streamsFor(both)).get(owner.me.id).allowed, true);
  assert.equal((await streamsFor(both)).get(cohost.me.id).allowed, true);
  assert.equal((await streamsFor(memberOnly)).get(owner.me.id).allowed, false, 'private-room membership alone does not grant stream access');

  const tokenA = await viewerA.token(id, 'subscribe', undefined, [owner.me.id]);
  const tokenB = await viewerB.token(id, 'subscribe', undefined, [cohost.me.id]);
  const tokenBoth = await both.token(id, 'subscribe', undefined, [owner.me.id, cohost.me.id]);
  const claims = token => JSON.parse(Buffer.from(token.token.split('.')[0], 'base64url'));
  assert.deepEqual(claims(tokenA).publishers, [owner.me.id]);
  assert.deepEqual(claims(tokenB).publishers, [cohost.me.id]);
  assert.deepEqual(claims(tokenBoth).publishers, [owner.me.id, cohost.me.id]);
  assert.deepEqual(claims(await memberOnly.token(id)).publishers, [], 'a room member without grants gets an empty signed publisher scope');

  assert.equal((await viewerA.watch(id, 'viewer-a', [owner.me.id])).status, 200);
  assert.equal((await viewerB.watch(id, 'viewer-b', [cohost.me.id])).status, 200);
  assert.equal((await both.watch(id, 'viewer-both', [owner.me.id, cohost.me.id])).status, 200);
  const mediaRoomState = world.media.rooms.get(mediaRoom);
  assert.deepEqual([...mediaRoomState.viewers.values()].sort(), [both.me.id, viewerA.me.id, viewerB.me.id].sort());

  const upstreamViewerRequests = world.media.requests.filter(request => request.path === '/viewer').length;
  const attack = await viewerA.signal('/viewer', {
    room_id: mediaRoom, viewer_id: viewerA.me.id, subscriber_id: 'viewer-a-attack',
    key: { publisher_id: cohost.me.id, track_id: 'v' }, offer: 'sdp', token: tokenA.token
  });
  assert.equal(attack.status, 403, 'the application rejects a requested publisher outside the token and grant');
  assert.equal(world.media.requests.filter(request => request.path === '/viewer').length, upstreamViewerRequests, 'denial happens before media signaling');
  const memberAttack = await memberOnly.signal('/viewer', {
    room_id: mediaRoom, viewer_id: memberOnly.me.id, subscriber_id: 'member-only-attack',
    key: { publisher_id: owner.me.id, track_id: 'v' }, offer: 'sdp', token: (await memberOnly.token(id)).token
  });
  assert.equal(memberAttack.status, 403, 'a private-room member cannot bypass the stream grant with a direct request');

  const events = await both.listen(id);
  const revoked = await owner.ok('DELETE', `/rooms/${id}/streams/${owner.me.id}/audience`, { username: both.me.username });
  assert.equal(revoked.mediaStopped, true, 'the existing viewer endpoint is stopped on revocation');
  await events.next('stream-access', data => data.publisherId === owner.me.id);
  assert.equal(mediaRoomState.viewers.has('viewer-both'), false, 'the existing multi-stream subscription is closed');
  assert.equal([...mediaRoomState.viewers.values()].includes(viewerB.me.id), true, 'another stream audience keeps watching');
  const oldTokenAttempt = await both.signal('/viewer', {
    room_id: mediaRoom, viewer_id: both.me.id, subscriber_id: 'viewer-both-stale',
    key: { publisher_id: owner.me.id, track_id: 'v' }, offer: 'sdp', token: tokenBoth.token
  });
  assert.equal(oldTokenAttempt.status, 403, 'current application policy defeats a still-valid old token');

  assert.equal((await both.watch(id, 'viewer-both-rejoined', [cohost.me.id])).status, 200, 'a viewer can reconnect to the stream that remains authorized');
  const ownerLeave = await owner.signal('/publisher/leave', { room_id: mediaRoom, publisher_id: owner.me.id, token: owner.publishToken });
  assert.equal(ownerLeave.status, 200);
  assert.deepEqual([...mediaRoomState.publishers], [cohost.me.id], 'stopping publisher A leaves B on air');
  assert.ok([...mediaRoomState.viewers.values()].includes(viewerB.me.id), 'publisher A stopping does not cut off B viewers');
  assert.equal((await owner.publish(id)).status, 200);
  assert.deepEqual([...mediaRoomState.publishers].sort(), [owner.me.id, cohost.me.id].sort(), 'publisher A restarts without a duplicate publication');

  const late = await world.member('late_viewer');
  await late.ok('POST', '/rooms/' + id + '/join', { invite });
  await cohost.ok('PUT', `/rooms/${id}/streams/${cohost.me.id}/audience`, { username: late.me.username });
  assert.equal((await late.watch(id, 'late-viewer', [cohost.me.id])).status, 200, 'a late viewer can join an authorized stream');
  events.close();
});

test('who is connected is still known after a restart of this server', async t => {
  const at = folder(t);
  const media = await fakeMedia();
  t.after(() => media.close());
  const options = { media, database: path.join(at, 'live.sqlite') };
  const before = await start(t, options);
  const { owner, id, mediaRoom } = await before.broadcast();
  const people = [await before.guest('Removed'), await before.guest('Stranger'), await before.member('leaving')];
  for (const person of people) await person.watch(id);
  await before.close();
  const world = await start(t, options);
  for (const person of [owner, ...people]) person.world = world;
  const connected = () => [...media.rooms.get(mediaRoom).viewers.values()];
  assert.equal((await owner.ok('POST', `/rooms/${id}/removals`, { userId: people[0].me.id })).mediaStopped, true);
  assert.deepEqual(connected(), [people[1].me.id, people[2].me.id]);
  await people[2].ok('DELETE', '/session');
  for (let i = 0; i < 50 && connected().length > 1; i++) await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(connected(), [people[1].me.id]);
  await owner.ok('PATCH', '/rooms/' + id, { visibility: 'private' });
  assert.deepEqual(connected(), [], 'also somebody without an open event stream');
  await owner.ok('DELETE', '/rooms/' + id + '/broadcast');
  assert.equal(world.store.one('SELECT COUNT(*) AS n FROM connections').n, 0);
});

test('a removal also wins against a connection that is just being made', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const singer = await world.member();
  await singer.ok('POST', `/rooms/${id}/stage`);
  await owner.ok('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'approve' });
  const viewer = await world.guest('Ann');
  const room = world.media.rooms.get(mediaRoom);
  for (const [person, path, join] of [[viewer, '/viewer', () => viewer.watch(id)], [singer, '/publisher', () => singer.publish(id)]]) {
    world.media.slow = path;
    const joining = join();
    await new Promise(resolve => setTimeout(resolve, 100));
    await owner.ok('POST', `/rooms/${id}/removals`, { userId: person.me.id });
    assert.equal((await joining).status, 403);
  }
  assert.equal(room.viewers.size, 0);
  assert.deepEqual([...room.publishers], [owner.me.id]);
});

test('signing out on one device while it joins leaves the other one on air', async t => {
  const world = await start(t);
  const { owner, id, mediaRoom } = await world.broadcast();
  const phone = new Person(world);
  phone.me = (await phone.ok('POST', '/auth/login', { username: owner.me.username, password: PASSWORD })).user;
  world.media.slow = '/viewer';
  const joining = phone.watch(id, owner.me.id + '.phone');
  await new Promise(resolve => setTimeout(resolve, 100));
  await phone.ok('DELETE', '/session');
  assert.equal((await joining).status, 401);
  const room = world.media.rooms.get(mediaRoom);
  assert.deepEqual([[...room.publishers], room.viewers.size], [[owner.me.id], 0]);
});

test('a co-host and somebody who asks keep their place over a restart', async t => {
  const media = await fakeMedia();
  t.after(() => media.close());
  const options = { media, database: path.join(folder(t), 'live.sqlite') };
  const before = await start(t, options);
  const { owner, id, mediaRoom } = await before.broadcast();
  const [singer, asking] = [await before.member(), await before.member()];
  for (const person of [singer, asking]) await person.ok('POST', `/rooms/${id}/stage`);
  await owner.ok('POST', `/rooms/${id}/stage/${singer.me.id}`, { decision: 'approve' });
  await singer.publish(id);
  before.store.run('UPDATE members SET joined_at = joined_at - 600000');
  before.store.run('UPDATE stage_requests SET at = at - 600000');
  await before.close();
  const world = await start(t, options);
  await world.look();
  assert.equal(media.rooms.get(mediaRoom).publishers.size, 2);
  assert.equal(world.store.one("SELECT COUNT(*) AS n FROM stage_requests WHERE state = 'pending'").n, 1);
  world.later(310000);
  await world.look();
  assert.equal(media.rooms.get(mediaRoom)?.publishers.has(singer.me.id), false, 'but not for ever');
});

test('connections of a media room that is gone are forgotten', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  await (await world.guest('Ann')).watch(id);
  world.media.down = true;
  await owner.ok('DELETE', `/rooms/${id}/broadcast`);
  world.media.restart();
  world.media.down = false;
  world.store.cleanUp();
  assert.equal(world.store.one('SELECT COUNT(*) AS n FROM connections').n, 0);
});

test('a host can come back after a long break of this server', async t => {
  const at = folder(t);
  const media = await fakeMedia();
  t.after(() => media.close());
  const options = { media, database: path.join(at, 'live.sqlite') };
  const before = await start(t, options);
  const { id } = await before.broadcast();
  await before.close();
  media.restart();
  const store = new Store(options.database);
  store.run('UPDATE broadcasts SET seen_at = seen_at - 600000, live_at = live_at - 600000');
  store.close();
  const world = await start(t, options);
  await world.look();
  assert.ok(world.broadcasts.running(id));
  world.later(130000);
  await world.look();
  assert.equal(world.broadcasts.running(id), undefined, 'but not for ever');
});

test('a new name is told to the room without telling everybody everything', async t => {
  const world = await start(t);
  const { owner, id } = await world.broadcast();
  const [stream, viewer] = [await owner.listen(id), await world.guest('Ann')];
  const own = await viewer.listen(id);
  await viewer.ok('PATCH', '/account', { displayName: 'Anna' });
  await owner.ok('PATCH', '/account', { displayName: 'The host' });
  assert.equal((await stream.next('stage', ({ stage }) => stage[0].name === 'The host')).stage.length, 1);
  await own.next('stage');
  assert.equal(own.count('you'), 0);
  assert.equal(own.count('stage'), 1, 'only the change on stage');
  const answers = [];
  for (let i = 0; i < 40; i++) answers.push((await viewer.try('PATCH', '/account', { displayName: 'Name ' + i })).status);
  assert.ok(answers.includes(429));
});

// --- settings, storage and the operator's commands --------------------------------------------

test('a server for others needs its public HTTPS address', () => {
  assert.equal(publicOrigin({}), '');
  assert.equal(publicOrigin({ HAMI_LIVE_HOST: '127.0.0.1' }), '');
  assert.equal(publicOrigin({ HAMI_LIVE_HOST: '0.0.0.0', HAMI_LIVE_PUBLIC_URL: 'https://live.example.com/' }), 'https://live.example.com');
  for (const env of [{ HAMI_LIVE_HOST: '0.0.0.0' }, { HAMI_LIVE_HOST: '192.168.1.5' }]) assert.throws(() => publicOrigin(env), /HAMI_LIVE_PUBLIC_URL is required/);
  for (const url of ['http://live.example.com', 'https://live.example.com/app', 'https://user@live.example.com', 'nonsense']) {
    assert.throws(() => publicOrigin({ HAMI_LIVE_PUBLIC_URL: url }), /HAMI_LIVE_PUBLIC_URL must be/, url);
  }
});

test('the health answer tells a public address from a private one', () => {
  const at = (address, more = {}) => transport({ HAMI_SFU_ICE_PUBLIC_IP: address, HAMI_SFU_ICE_PORT_MIN: '40000', HAMI_SFU_ICE_PORT_MAX: '49151', ...more });
  for (const address of ['8.8.8.8', '2400:cb00::1']) assert.equal(at(address).publicAddress, true, address);
  for (const address of ['10.1.2.3', '192.168.1.1', '127.0.0.1', '100.64.0.1', '203.0.113.5', '224.0.0.1', '255.255.255.255', '::1', 'fe80::1', 'fd00::1', '2001:db8::1', '::ffff:8.8.8.8', 'live.example.com', '']) {
    assert.equal(at(address).publicAddress, false, address);
  }
  assert.equal(at('8.8.8.8', { HAMI_SFU_ICE_PORT_MAX: '1' }).publicAddress, false);
  assert.equal(at('192.168.1.1', { HAMI_SFU_ICE_PRIVATE_NETWORK: 'true' }).privateNetwork, true);
  assert.equal(at('8.8.8.8', { HAMI_SFU_TURN_URL: 'turn:t', HAMI_SFU_TURN_REST_SECRET_FILE: '/f' }).turn, true);
  assert.equal(at('8.8.8.8', { HAMI_SFU_TURN_URL: 'turn:t', HAMI_SFU_TURN_USERNAME: 'u', HAMI_SFU_TURN_PASSWORD: 'p' }).turn, true);
});

test('health says that the media server accepts the tokens of this backend', async t => {
  const world = await start(t);
  const health = await world.person().ok('GET', '/health');
  assert.deepEqual([health.ok, health.mediaConfigured, health.mediaTransportStatus], [true, true, 'this_computer_only']);
  world.media.sign = () => Buffer.from(JSON.stringify({ room: 'live', sub: 'x' })).toString('base64url') + '.otherkey';
  world.later(6000);
  assert.equal((await world.person().ok('GET', '/health')).mediaConfigured, false);
});

test('monitoring gets an error status while people cannot use the service', async t => {
  const world = await start(t);
  const initial = await world.person().ok('GET', '/ready');
  assert.deepEqual([initial.ready, initial.publicMediaReady, initial.mediaTransportStatus], [true, false, 'this_computer_only']);
  assert.equal((await world.person().try('GET', '/ready')).status, 200);
  assert.equal((await fetch(world.url + '/api/ready', { method: 'HEAD' })).status, 200, 'some monitors ask this way');
  world.media.down = true;
  world.later(6000);
  const answer = await world.person().try('GET', '/ready');
  assert.deepEqual([answer.status, answer.body.failed], [503, ['media']]);
  assert.deepEqual([answer.body.publicMediaReady, answer.body.mediaTransportStatus], [false, 'media_unavailable']);
  assert.equal((await world.person().try('GET', '/health')).status, 200);
});

test('a signer that fails says why in the log, and nothing to the visitor', async t => {
  const world = await start(t);
  const { id } = await world.broadcast();
  const guest = await world.guest();
  world.media.sign = () => { throw Object.assign(new Error('exit 1'), { stderr: 'heap limit\nHAMI_SFU_TURN_LISTEN is required in TURN REST mode\n' }); };
  const answer = await refused(guest.try('POST', '/rooms/' + id + '/token', { role: 'subscribe' }), 503, 'MEDIA_UNAVAILABLE');
  assert.ok(!JSON.stringify(answer.body).includes('TURN'));
  assert.deepEqual(world.logged.at(-1), ['media token could not be signed', { reason: 'HAMI_SFU_TURN_LISTEN is required in TURN REST mode' }]);
});

test('monitoring also asks the relay server, if there is one', async t => {
  const relay = dgram.createSocket('udp4');
  await new Promise(resolve => relay.bind(0, '127.0.0.1', resolve));
  t.after(() => relay.close());
  let answering = true;
  relay.on('message', (message, from) => {
    if (!answering) return;
    const answer = Buffer.from(message);
    answer.writeUInt16BE(0x0101, 0); // binding success
    relay.send(answer, from.port, from.address);
  });
  const ready = async () => {
    const world = await start(t, { env: { HAMI_SFU_TURN_URL: 'turn:127.0.0.1:' + relay.address().port + '?transport=udp', HAMI_SFU_TURN_REST_SECRET_FILE: '/f' } });
    return (await world.person().try('GET', '/ready')).body.failed;
  };
  assert.deepEqual(await ready(), []);
  answering = false;
  assert.deepEqual(await ready(), ['relay']);
});

test('a missing database is an error, not a new empty service', async t => {
  const file = path.join(folder(t), 'live.sqlite');
  const run = (...words) => promisify(execFile)(process.execPath, [path.join(HERE, 'server.mjs'), ...words], { env: { PATH: process.env.PATH, HAMI_LIVE_DATABASE_PATH: file, HAMI_LIVE_PORT: '1' } });
  await assert.rejects(run(), /There is no database at .*live\.sqlite/);
  await assert.rejects(run('grant-admin', 'sita'), /There is no database/);
  assert.ok(!fs.existsSync(file));
  await run('init');
  assert.ok(fs.existsSync(file));
  await assert.rejects(run('init'), /exists already/);
});

test('the client address comes from trusted proxies only', () => {
  const from = (remoteAddress, forwarded, trusted) => clientAddress({ socket: { remoteAddress }, headers: { 'x-forwarded-for': forwarded } }, addressList(trusted));
  assert.equal(from('203.0.113.9', '1.1.1.1', '127.0.0.1'), '203.0.113.9');
  assert.equal(from('::ffff:127.0.0.1', '6.6.6.6, 203.0.113.9', '127.0.0.1'), '203.0.113.9');
  assert.equal(from('127.0.0.1', '203.0.113.9, 10.0.0.2', '127.0.0.1 10.0.0.0/8'), '203.0.113.9');
  assert.equal(from('127.0.0.1', undefined, '127.0.0.1'), '127.0.0.1');
  assert.equal(from('127.0.0.1', 'unknown', '127.0.0.1'), '127.0.0.1');
  assert.throws(() => addressList('300.1.1.1'));
  assert.equal(addressGroup('2001:db8:1:2:3::4'), '2001:db8:1:2::/64');
  assert.equal(addressGroup('2001:db8::4'), '2001:db8:0:0::/64');
});

test('text is cleaned without damaging Nepali or emoji', () => {
  assert.equal(cleanLine('  र्‍याम\t👩‍👩‍👧  '), 'र्‍याम 👩‍👩‍👧');
  assert.equal(cleanLine('\u200b\u3164\u2800'), '');
  assert.equal(cleanLine('Admin\u202enimdA'), 'AdminnimdA');
  assert.equal(cleanText('a\r\nb\n\n\n\nc\u0000'), 'a\nb\n\nc');
});

test('the old JSON database moves over once and stays as it was', t => {
  const file = path.join(folder(t), 'demo-database.json');
  const account = (id, username) => ({ id, username, displayName: username.toUpperCase(), kind: 'account', email: username + '@example.com', passwordSalt: 'saltsaltsaltsaltsalt12', passwordHash: 'ab'.repeat(64), createdAt: '2026-12-01T00:00:00Z' });
  const old = {
    schemaVersion: 1, sessions: [{ tokenHash: 'x', userId: 'user-1', expiresAt: 1 }],
    users: [account('user-1', 'sita'), account('user-2', 'ram'), { id: 'guest-1', kind: 'guest', displayName: 'Guest' }, { id: 'sample-1', kind: 'sample', sample: true, displayName: 'Ava' }],
    rooms: [{ id: 'songs', title: 'Songs', category: 'Music', hostUserId: 'user-1', createdAt: '2026-12-02T00:00:00Z' }, { id: 'sample', title: 'Sample', hostUserId: 'sample-1', isSeed: true }, { id: 'of-guest', title: 'Guest room', hostUserId: 'guest-1' }],
    memberships: [{ roomId: 'songs', userId: 'user-1', role: 'host' }, { roomId: 'songs', userId: 'user-2', role: 'host' }, { roomId: 'songs', userId: 'guest-1', role: 'host' }]
  };
  fs.writeFileSync(file, JSON.stringify(old));
  const files = databaseFiles({ HAMI_LIVE_DATABASE_PATH: file });
  assert.deepEqual(files, { file: file.replace('.json', '.sqlite'), old: file });
  const store = new Store(files.file);
  assert.deepEqual(importJSON(store, files.old, ['Community', 'Music']), { accounts: 2, rooms: 1 });
  assert.equal(importJSON(store, files.old, ['Community']), null);
  assert.deepEqual(store.all('SELECT id FROM users ORDER BY id').map(row => row.id), ['user-1', 'user-2']);
  assert.deepEqual(store.all('SELECT room_id, user_id, role FROM members').map(row => ({ ...row })), [{ room_id: 'songs', user_id: 'user-2', role: 'cohost' }]);
  store.close();
  assert.deepEqual(JSON.parse(fs.readFileSync(file)), old);
  if (process.platform !== 'win32') assert.equal(fs.statSync(files.file).mode & 0o777, 0o600);
});

test('a newer database is refused and a second server on the same file too', t => {
  const file = path.join(folder(t), 'live.sqlite');
  const store = new Store(file);
  store.run('INSERT INTO settings (name, value) VALUES (?, ?)', 'running', JSON.stringify({ pid: process.ppid, at: Date.now() }));
  assert.throws(() => store.claim(), /Another Hami Live server/);
  store.run('UPDATE settings SET value = ? WHERE name = ?', JSON.stringify({ pid: 999999999, at: Date.now() }), 'running');
  store.claim(); // that process does not exist any more
  store.one('PRAGMA user_version = 99');
  store.close();
  assert.throws(() => new Store(file), /newer version/);
});

test('the operator can back up, reset a password and appoint administrators', async t => {
  const made = folder(t);
  const file = path.join(made, 'live.sqlite');
  const world = await start(t, { database: file });
  const person = await world.member('sita');
  const run = (...words) => promisify(execFile)(process.execPath, [path.join(HERE, 'server.mjs'), ...words], { env: { ...process.env, HAMI_LIVE_DATABASE_PATH: file } });
  await run('grant-admin', 'sita');
  assert.equal((await person.ok('GET', '/session')).user.isAdmin, true);
  await run('revoke-admin', 'sita');
  assert.equal((await person.ok('GET', '/session')).user.isAdmin, false);
  const { stdout } = await run('reset-password', 'sita');
  const password = stdout.trim().split(': ').at(-1);
  assert.equal((await person.ok('GET', '/session')).user, null);
  await person.ok('POST', '/auth/login', { username: 'sita', password });
  await run('backup', path.join(made, 'copy.sqlite'));
  const copy = new Store(path.join(made, 'copy.sqlite'));
  assert.equal(copy.one('SELECT username FROM users').username, 'sita');
  copy.close();
  await assert.rejects(run('backup', path.join(made, 'copy.sqlite')), /exists already/);
  await assert.rejects(run('reset-password', 'nobody'), /no account/);
  await run('delete-account', 'sita');
  assert.equal(world.store.one('SELECT COUNT(*) AS n FROM users').n, 0);
  assert.equal((await person.ok('GET', '/session')).user, null);
  await assert.rejects(run('nonsense'), /Commands:/);
});

test('the example settings name every setting and contain no secret', () => {
  const sources = fs.readdirSync(HERE).filter(name => name.endsWith('.mjs') && !name.includes('test')).map(name => fs.readFileSync(path.join(HERE, name), 'utf8')).join('\n');
  const used = new Set([...sources.matchAll(/env\.(HAMI_[A-Z0-9_]+)/g)].map(match => match[1]));
  const example = fs.readFileSync(path.join(HERE, '.env.example'), 'utf8');
  const named = new Set([...example.matchAll(/^#? ?(HAMI_[A-Z0-9_]+)=/gm)].map(match => match[1]));
  assert.deepEqual([...used].filter(name => !named.has(name)), []);
  for (const line of example.split('\n')) if (/^[^#]*(KEY|SECRET)=./.test(line)) assert.fail(line);
});
