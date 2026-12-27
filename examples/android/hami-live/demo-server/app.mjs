// The rules of Hami Live and its HTTP API: who may do what.
import { createHash, randomBytes, scrypt as scryptCallback, timingSafeEqual } from 'node:crypto';
import { promisify } from 'node:util';
import { ApiError, addressGroup, asText, cleanLine, cleanText, clientAddress, length, readCookie, readJSON, sendJSON } from './http.mjs';
import { newId } from './store.mjs';

export const VERSION = '1.0.0-rc.1';
export const CATEGORIES = ['Community', 'Talk', 'Music', 'Gaming', 'Learning', 'Sports', 'Technology', 'Arts'];
export const REASONS = ['spam', 'abuse', 'violence', 'sexual', 'illegal', 'other'];
export const MAX_HOSTS = 10;
export const LIMITS = {
  title: 60, description: 280, name: 32, bio: 160, message: 500, messageLines: 8, note: 500, password: 10, rooms: 20, hosts: MAX_HOSTS
};

const DAY = 24 * 60 * 60 * 1000;
const SESSION = 30 * DAY; // since the last use
const GUEST_SESSION = 2 * DAY;
const LISTED = 30 * DAY; // how long an ended broadcast stays in the directory
const HISTORY = 50;
const ASK_AGAIN = 60000; // after the owner declined a request
const RESERVED = new Set(['admin', 'administrator', 'hami', 'hamilive', 'hami-live', 'hami_live', 'moderator', 'official', 'owner', 'root', 'staff', 'support', 'system']);
const PASSWORD_COST = { N: 32768, r: 8, p: 3 };
const MAX_HASHING = 4;

// Release gates require evidence from the named procedure for the running
// version. A test's existence or a previous run cannot certify this process.
const RELEASE_GATES = [
  ['source', 'Source integrity', 'Branch, manifest, atlas and repository checks', 'Run the source manifest and atlas checks on the deployed source.'],
  ['go-build', 'Go build and tests', 'Go build, vet, tests and race tests', 'Run the Go validation suite on the deployed source.'],
  ['frontend-build', 'Frontend build', 'Hami Live frontend build and checks', 'Build the current app and run its checks.'],
  ['package', 'SDK package', 'Clean ESM, CommonJS and TypeScript consumer checks', 'Install the packed SDK in a clean consumer and test imports.'],
  ['android-build', 'Android build', 'Fresh APK build and artifact hash', 'Build the app with the actual backend origin and record the APK hash.'],
  ['android-install', 'Android installation', 'Device or emulator install and app launch', 'Install the fresh APK and record device, Android and WebView versions.'],
  ['backend-api', 'Application API', 'Backend integration tests and health', 'Run the backend suite and inspect readiness.'],
  ['persistence', 'Database persistence', 'Migration, backup and restart recovery', 'Test migration, backup, restoration and a backend restart on the deployment.'],
  ['room-provisioning', 'SFU room provisioning', 'Authenticated create, use and delete', 'Provision and clean up a media room through the app.'],
  ['tokens', 'Token security', 'Role, room, subject and expiry authorization', 'Test wrong-role, wrong-room, wrong-subject and expired tokens.'],
  ['accounts', 'Accounts and sessions', 'Sign-in, guest access, expiry and revocation', 'Run account and session lifecycle tests.'],
  ['rooms', 'Rooms and isolation', 'Create, discover, join, isolate and leave', 'Run multi-room and authorization journeys.'],
  ['media', 'Live audio and video', 'Publisher to decoded and audible viewer', 'Run real media playback tests and record the source and receiver.'],
  ['cross-client', 'Android and browser media', 'Media in both directions on the same deployment', 'Run Android-to-browser and browser-to-Android media journeys.'],
  ['chat', 'Chat', 'Authenticated sender and delivered messages', 'Test chat both ways on the shared deployment.'],
  ['controls', 'Host and viewer controls', 'Mute, unmute, moderation and leave', 'Exercise controls with real participants and confirm cleanup.'],
  ['recovery', 'Recovery', 'Reconnect, token refresh, restart and cleanup', 'Run recovery journeys and check for stale participants.'],
  ['ice', 'Network and ICE', 'Candidate selection and UDP media reachability', 'Record selected candidates and decoded media on the intended network.'],
  ['turn', 'TURN relay', 'Allocation, permission refresh and relayed media', 'When configured, test a relay-only call on the intended network.'],
  ['browser', 'Browser media', 'Browser execution and decoded media', 'Run the browser journeys and record browser versions.'],
  ['deployment', 'Deployment', 'Bind, HTTPS, canonical origin and firewall', 'Verify the actual origin, TLS, binds and firewall on the deployment.'],
  ['secrets', 'Secret protection', 'Permissions and client-bundle leak checks', 'Run the leak scan and inspect deployment file permissions.'],
  ['security', 'Security', 'Authorization, validation, rate limits and independent review', 'Run security tests and arrange the outstanding independent review.'],
  ['dependencies', 'Dependency security', 'Current vulnerability scan', 'Run the repository vulnerability scan with a supported toolchain.'],
  ['operations', 'Operations', 'Restart, logs, readiness, backup and shutdown', 'Exercise the documented operation and recovery procedures.'],
  ['performance', 'Performance', 'Host, swap, CPU, memory, delivery and latency measurements', 'Measure a bounded workload with host conditions and receiver evidence.'],
  ['accessibility', 'Usability and device behavior', 'Permissions, navigation, background, rotation and accessibility', 'Exercise the app on supported physical devices.'],
  ['capacity', 'Capacity targets (engine track)', 'Room identities and active-media capacity are separate', 'Follow the T05 measurement ladder on named hardware.'],
  ['comparison', 'LiveKit comparison (engine track)', 'Frozen T09 preregistration and matched Linux runs', 'Use the required dedicated Linux host and separate generator.'],
  ['research', 'Experimental transport research (outside release)', 'Direct peer, peer tree and broadcast research', 'Keep optional prototypes separate from the supported SFU path.']
];

// Ownership labels describe the requirement, not proof that it was tested.
const RELEASE_COMPONENTS = {
  source: 'Repository and source manifest',
  'go-build': 'Hami Media server',
  'frontend-build': 'Hami Live frontend',
  package: 'Hami Media browser SDK',
  'android-build': 'Hami Live Android app',
  'android-install': 'Hami Live Android app and device',
  'backend-api': 'Hami Live application backend',
  persistence: 'Hami Live SQLite store',
  'room-provisioning': 'Hami Live backend and Hami Media room API',
  tokens: 'Hami Live backend and Hami Media token verifier',
  accounts: 'Hami Live application backend',
  rooms: 'Hami Live backend and Hami Media rooms',
  media: 'HamiClient and Hami Media SFU',
  'cross-client': 'Hami Live Android, browser and Hami Media SFU',
  chat: 'Hami Live application backend and frontend',
  controls: 'Hami Live frontend and application backend',
  recovery: 'HamiClient, Hami Live and Hami Media',
  ice: 'Hami Media and deployment network',
  turn: 'Hami Media and TURN relay',
  browser: 'Hami Live browser and Hami Media SFU',
  deployment: 'Hami Live, Hami Media and deployment infrastructure',
  secrets: 'Hami Live and Hami Media deployment',
  security: 'Hami Live, Hami Media and deployment',
  dependencies: 'Hami Media and Hami Live dependencies',
  operations: 'Hami Live and Hami Media operations',
  performance: 'Hami Live and Hami Media deployment',
  accessibility: 'Hami Live frontend and devices',
  capacity: 'Hami Media capacity measurement',
  comparison: 'Hami Media benchmark tooling',
  research: 'Hami experimental transport research'
};

// burst: how many at once; everyMs: then one more after each of these times.
export const RATES = {
  // Many phones share the address of their mobile network.
  guest: { burst: 120, everyMs: 500 },
  signup: { burst: 30, everyMs: 10000 },
  loginName: { burst: 10, everyMs: 30000 },
  loginAddress: { burst: 60, everyMs: 5000 },
  room: { burst: 5, everyMs: 120000 },
  golive: { burst: 10, everyMs: 10000 },
  token: { burst: 30, everyMs: 1000 },
  events: { burst: 30, everyMs: 1000 },
  chat: { burst: 6, everyMs: 1500 },
  guestChat: { burst: 3, everyMs: 3000 },
  stage: { burst: 5, everyMs: 15000 },
  profile: { burst: 10, everyMs: 6000 },
  report: { burst: 5, everyMs: 300000 },
  invite: { burst: 20, everyMs: 5000 }
};

const scrypt = promisify(scryptCallback);
const sha256 = value => createHash('sha256').update(value).digest('hex');

function tooLong(what, limit) {
  return new ApiError(400, 'TOO_LONG', what + ' may have at most ' + limit + ' characters.');
}

export class Passwords {
  #running = 0;
  #queue = [];
  #cost;

  constructor(cost = PASSWORD_COST) {
    this.#cost = cost;
  }

  // Hashing is expensive on purpose, so only a few run at the same time.
  async #derive(password, salt, { N, r, p }) {
    if (this.#queue.length > 100) throw new ApiError(503, 'BUSY', 'Many people are signing in right now. Please try again in a moment.', { retryAfter: 5 });
    while (this.#running >= MAX_HASHING) await new Promise(resolve => this.#queue.push(resolve));
    this.#running++;
    try {
      return await scrypt(password, salt, 64, { N, r, p, maxmem: 256 * N * r });
    } finally {
      this.#running--;
      this.#queue.shift()?.();
    }
  }

  async hash(password) {
    const { N, r, p } = this.#cost;
    const salt = randomBytes(16).toString('base64url');
    return ['scrypt', N, r, p, salt, (await this.#derive(password, salt, this.#cost)).toString('hex')].join('$');
  }

  // An unknown account takes as long as a wrong password.
  async verify(password, stored) {
    const { N: usual, r: blocks, p: rounds } = this.#cost;
    const [, N, r, p, salt, hash] = (stored || ['scrypt', usual, blocks, rounds, 'AAAAAAAAAAAAAAAAAAAAAA', '00'.repeat(64)].join('$')).split('$');
    const derived = await this.#derive(password, salt, { N: Number(N), r: Number(r), p: Number(p) });
    const same = timingSafeEqual(derived, Buffer.from(hash, 'hex'));
    return Boolean(stored) && same;
  }

  isOutdated(stored) {
    const { N, r, p } = this.#cost;
    return !stored.startsWith(['scrypt', N, r, p, ''].join('$'));
  }
}

export function checkPassword(value, username) {
  if (typeof value !== 'string' || length(value) < LIMITS.password || value.length > 128) {
    throw new ApiError(400, 'INVALID_PASSWORD', 'Please choose a password of ' + LIMITS.password + ' to 128 characters.');
  }
  if (username && value.toLowerCase().includes(username.toLowerCase())) {
    throw new ApiError(400, 'INVALID_PASSWORD', 'Please choose a password that does not contain your user name.');
  }
  return value;
}

// options: store, media, feed, broadcasts, limits, passwords, now, log,
//   publicUrl, cookie, trustedProxies, transport (what /api/health reports).
export function createApp(options) {
  const { store, media, feed, broadcasts, limits, passwords, now = Date.now, log = () => {} } = options;

  // --- people and sessions -------------------------------------------------

  const publicUser = user => ({ id: user.id, name: user.name, username: user.username, kind: user.kind });
  const ownUser = user => ({ ...publicUser(user), email: user.email, bio: user.bio, isAdmin: user.is_admin === 1 });
  const userById = id => store.one('SELECT * FROM users WHERE id = ?', asText(id));

  function cookie(value, seconds) {
    return options.cookie + '=' + value + '; Path=/; HttpOnly; SameSite=Strict; Max-Age=' + seconds + (options.cookie.startsWith('__Host-') ? '; Secure' : '');
  }

  const lifetime = user => user.kind === 'guest' ? GUEST_SESSION : SESSION;

  function openSession(context, user) {
    const token = randomBytes(32).toString('base64url');
    store.run('INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)', sha256(token), user.id, now(), now() + lifetime(user));
    if (context.sessionHash) endSession(context.user.id, context.sessionHash);
    context.response.setHeader('Set-Cookie', cookie(token, lifetime(user) / 1000));
  }

  // Nothing goes on that this session began: events, pictures, or a broadcast
  // that nobody could end any more.
  function endSession(userId, hash) {
    store.run('DELETE FROM sessions WHERE token_hash = ?', hash);
    const rooms = feed.endSession(hash);
    for (const { room_id: id, media_room: name } of store.all('SELECT room_id, media_room FROM broadcasts WHERE ended_at IS NULL')) {
      if (rooms.has(id) || media.knows(name, userId, hash)) media.cutOff(name, userId, { session: hash }).catch(() => log('could not cut off an ended session'));
    }
  }

  function endSessions(userId, except = '') {
    for (const { token_hash: hash } of store.all('SELECT token_hash FROM sessions WHERE user_id = ? AND token_hash <> ?', userId, except)) endSession(userId, hash);
  }

  function readSession(context) {
    const token = readCookie(context.request, options.cookie);
    if (!/^[A-Za-z0-9_-]{43}$/.test(token)) return;
    const hash = sha256(token);
    const row = store.one('SELECT sessions.expires_at AS session_expires_at, users.* FROM sessions JOIN users ON users.id = sessions.user_id WHERE token_hash = ?', hash);
    if (!row || row.session_expires_at <= now() || row.suspended_at) return;
    context.user = row;
    context.sessionHash = hash;
    if (row.session_expires_at < now() + lifetime(row) * 29 / 30) {
      store.run('UPDATE sessions SET expires_at = ? WHERE token_hash = ?', now() + lifetime(row), hash);
      context.response.setHeader('Set-Cookie', cookie(token, lifetime(row) / 1000));
    }
  }

  function person(context) {
    if (!context.user) throw new ApiError(401, 'SESSION_REQUIRED', 'Please sign in or continue as a guest.');
    return context.user;
  }

  function account(context) {
    if (person(context).kind !== 'account') throw new ApiError(403, 'ACCOUNT_REQUIRED', 'Please create an account to do this. It takes a few seconds.');
    return context.user;
  }

  function admin(context) {
    if (!account(context).is_admin) throw new ApiError(403, 'NOT_ALLOWED', 'You are not allowed to do this.');
    return context.user;
  }

  // Each try counts before the password is hashed, or a thousand tries at the
  // same moment would all be hashed. The right password gives the try back.
  async function provePassword(password, stored, address, name, wrong) {
    const slow = 'Too many wrong passwords. Please wait a moment.';
    limits.take('loginAddress', address, slow);
    limits.take('loginName', name, slow);
    if (!await passwords.verify(password.slice(0, 128), stored)) throw wrong;
    limits.give('loginAddress', address);
    limits.give('loginName', name);
  }

  function newUsername(value) {
    const username = asText(value).trim().toLowerCase();
    if (!/^[a-z0-9][a-z0-9_-]{2,31}$/.test(username)) {
      throw new ApiError(400, 'INVALID_USERNAME', 'A user name has 3 to 32 characters: letters a to z, digits, _ and -.');
    }
    if (RESERVED.has(username) || store.one('SELECT 1 FROM users WHERE username = ?', username)) {
      throw new ApiError(409, 'USERNAME_TAKEN', 'This user name is taken. Please choose another one.');
    }
    return username;
  }

  function newName(value, fallback) {
    const name = cleanLine(value) || fallback;
    if (length(name) > LIMITS.name) throw tooLong('Your name', LIMITS.name);
    if (RESERVED.has(name.toLowerCase().replace(/[^\p{L}]/gu, ''))) throw new ApiError(409, 'NAME_RESERVED', 'This name is reserved. Please choose another one.');
    return name;
  }

  function note(actor, action, roomId, target, detail = '') {
    store.run('INSERT INTO moderation (at, actor_id, action, room_id, target, detail) VALUES (?, ?, ?, ?, ?, ?)', now(), actor.id, action, roomId, target, detail);
    log(action, { room: roomId, target });
  }

  // --- rooms ----------------------------------------------------------------

  function roleIn(room, user) {
    if (!user) return '';
    if (room.owner_id === user.id) return 'owner';
    return store.one('SELECT role FROM members WHERE room_id = ? AND user_id = ?', room.id, user.id)?.role || '';
  }

  const isRemoved = (roomId, userId) => Boolean(store.one('SELECT 1 FROM removals WHERE room_id = ? AND user_id = ?', roomId, userId));

  // The room as far as this person may know about it.
  function enter(context) {
    const { user } = context;
    const room = store.one('SELECT rooms.*, users.name AS owner_name, users.username AS owner_username, users.suspended_at AS owner_suspended_at FROM rooms JOIN users ON users.id = rooms.owner_id WHERE rooms.id = ?', context.id);
    const role = room ? roleIn(room, user) : '';
    const everywhere = Boolean(user?.is_admin);
    if (!room || (!everywhere && (room.owner_suspended_at || (room.visibility === 'private' && !role)))) {
      throw new ApiError(404, 'ROOM_NOT_FOUND', 'This room does not exist any more, or it is private.');
    }
    if (user && !everywhere && isRemoved(room.id, user.id)) {
      throw new ApiError(403, 'REMOVED_FROM_ROOM', 'The host has removed you from this room.');
    }
    return { room, role, user, broadcast: broadcasts.running(room.id) };
  }

  function owned(context) {
    account(context);
    const place = enter(context);
    if (place.role !== 'owner') throw new ApiError(403, 'NOT_ALLOWED', 'Only the owner of this room can do this.');
    return place;
  }

  function moderated(context) {
    person(context);
    const place = enter(context);
    if (place.role !== 'owner' && !place.user.is_admin) throw new ApiError(403, 'NOT_ALLOWED', 'Only the owner of this room can do this.');
    return place;
  }

  const isHost = role => role === 'owner' || role === 'cohost';

  function audienceMode(roomId, publisherId) {
    return store.one('SELECT mode FROM stream_audiences WHERE room_id = ? AND publisher_id = ?', roomId, publisherId)?.mode || 'room';
  }

  function canViewStream(place, publisherId) {
    const { room, user } = place;
    if (!user) return false;
    if (publisherId === user.id || user.id === room.owner_id || user.is_admin) return true;
    if (audienceMode(room.id, publisherId) === 'room') return true;
    return Boolean(store.one('SELECT 1 FROM stream_audience_grants WHERE room_id = ? AND publisher_id = ? AND viewer_id = ?', room.id, publisherId, user.id));
  }

  function canManageAudience(place, publisherId) {
    return Boolean(place.user && (place.user.id === publisherId || place.user.id === place.room.owner_id || place.user.is_admin));
  }

  function streamView(place, publisher) {
    const manage = canManageAudience(place, publisher.id);
    const stream = {
      id: publisher.id,
      name: publisher.name,
      username: publisher.username,
      role: publisher.role,
      audience: audienceMode(place.room.id, publisher.id),
      allowed: canViewStream(place, publisher.id),
      canManage: manage
    };
    if (manage) {
      stream.grants = store.all(`SELECT users.id, users.name, users.username FROM stream_audience_grants
        JOIN users ON users.id = stream_audience_grants.viewer_id WHERE room_id = ? AND publisher_id = ? ORDER BY users.username`, place.room.id, publisher.id);
    }
    return stream;
  }

  function roomStreams(place) {
    return { streams: stageOf(place.room).map(publisher => streamView(place, publisher)) };
  }

  function allowedPublisherIDs(place, requested) {
    const available = new Set(roomStreams(place).streams.filter(stream => stream.allowed).map(stream => stream.id));
    if (requested === undefined) return [...available];
    if (!Array.isArray(requested) || requested.length > MAX_HOSTS) {
      throw new ApiError(400, 'INVALID_STREAMS', 'Choose up to ' + MAX_HOSTS + ' streams.');
    }
    const selected = new Set();
    for (const id of requested) {
      if (typeof id !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(id) || selected.has(id)) {
        throw new ApiError(400, 'INVALID_STREAMS', 'This stream selection is not valid.');
      }
      if (!available.has(id)) throw new ApiError(403, 'STREAM_NOT_ALLOWED', 'You do not have access to one of those streams.');
      selected.add(id);
    }
    return [...selected];
  }

  function managedStream(context) {
    const place = enter(context);
    person(context);
    const publisher = stageOf(place.room).find(entry => entry.id === context.publisher);
    if (!publisher) throw new ApiError(404, 'STREAM_NOT_FOUND', 'This stream is not on stage now.');
    if (!canManageAudience(place, publisher.id)) throw new ApiError(403, 'NOT_ALLOWED', 'Only this creator, the room owner, or a room administrator can manage this audience.');
    return { place, publisher };
  }

  function audienceTarget(input) {
    const username = asText(input.username).trim().toLowerCase();
    if (!/^[a-z0-9][a-z0-9_-]{2,31}$/.test(username)) {
      throw new ApiError(400, 'INVALID_USERNAME', 'Enter an account user name with 3 to 32 letters, digits, _ or -.');
    }
    const target = store.one("SELECT id, name, username FROM users WHERE username = ? AND kind = 'account'", username);
    if (!target) throw new ApiError(404, 'ACCOUNT_NOT_FOUND', 'That account could not be found.');
    return target;
  }

  function card(room, broadcast, user) {
    const running = broadcasts.describe(broadcast);
    const state = !running || running.state === 'starting' ? 'offline' : running.state;
    return {
      id: room.id, title: room.title, category: room.category, description: room.description, visibility: room.visibility,
      owner: { id: room.owner_id, name: room.owner_name, username: room.owner_username },
      state, startedAt: state === 'offline' ? null : running.startedAt,
      viewers: state === 'offline' ? 0 : feed.viewers(room.id),
      lastLiveAt: room.last_live_at, isOwner: room.owner_id === user?.id
    };
  }

  function stageOf(room) {
    const cohosts = store.all(`SELECT users.id, users.name, users.username FROM members JOIN users ON users.id = members.user_id
      WHERE members.room_id = ? AND members.role = 'cohost' ORDER BY members.joined_at`, room.id);
    return [{ id: room.owner_id, name: room.owner_name, username: room.owner_username, role: 'owner' }, ...cohosts.map(user => ({ ...user, role: 'cohost' }))];
  }

  function standing({ room, role, user, broadcast }) {
    const asked = user && store.one('SELECT state FROM stage_requests WHERE room_id = ? AND user_id = ?', room.id, user.id);
    return {
      role: role || 'viewer',
      stage: isHost(role) ? 'approved' : asked?.state || 'none',
      canPublish: isHost(role),
      canModerate: role === 'owner' || Boolean(user?.is_admin),
      canChat: Boolean(user && broadcast) && (room.chat === 'everyone' || (room.chat === 'accounts' && user.kind === 'account') || isHost(role))
    };
  }

  function detail(place) {
    const { room, role, user, broadcast } = place;
    return {
      ...card(room, broadcast, user),
      chat: room.chat,
      broadcast: broadcasts.describe(broadcast || broadcasts.latest(room.id)),
      stage: stageOf(room),
      you: standing(place),
      ...(role === 'owner' ? { invite: room.invite, requests: requestsOf(room) } : {})
    };
  }

  function requestsOf(room) {
    return store.all(`SELECT users.id, users.name, users.username, stage_requests.at FROM stage_requests JOIN users ON users.id = stage_requests.user_id
      WHERE room_id = ? AND state = 'pending' ORDER BY at`, room.id).map(({ at, ...user }) => ({ user, at }));
  }

  const roomById = id => store.one('SELECT rooms.*, users.name AS owner_name, users.username AS owner_username, users.suspended_at AS owner_suspended_at FROM rooms JOIN users ON users.id = rooms.owner_id WHERE rooms.id = ?', id);

  // Tells everybody in the room what they see now.
  function announceRoom(id) {
    const room = roomById(id);
    if (!room) return;
    const broadcast = broadcasts.running(id);
    const { title, category, description, visibility } = room;
    feed.send(id, 'room', { title, category, description, visibility, chat: room.chat });
    feed.send(id, 'stage', { stage: stageOf(room) });
    feed.send(id, 'requests', { requests: requestsOf(room) }, { to: room.owner_id });
    announceStanding(room, broadcast);
  }

  function announceStanding(room, broadcast, userId) {
    feed.sendEach(room.id, 'you', id => {
      const user = (!userId || id === userId) && userById(id);
      return user ? standing({ room, role: roleIn(room, user), user, broadcast }) : null;
    });
  }

  function roomInput(input, current = {}) {
    const title = input.title === undefined ? current.title : cleanLine(input.title);
    if (!title || length(title) < 3) throw new ApiError(400, 'INVALID_TITLE', 'Please give your room a title with at least 3 characters.');
    if (length(title) > LIMITS.title) throw tooLong('The title', LIMITS.title);
    const description = input.description === undefined ? current.description || '' : cleanText(input.description);
    if (length(description) > LIMITS.description) throw tooLong('The description', LIMITS.description);
    const pick = (name, allowed, fallback) => {
      const value = input[name] === undefined ? current[name] || fallback : input[name];
      if (!allowed.includes(value)) throw new ApiError(400, 'INVALID_' + name.toUpperCase(), 'This choice is not available.');
      return value;
    };
    return {
      title, description,
      category: pick('category', CATEGORIES, CATEGORIES[0]),
      visibility: pick('visibility', ['public', 'private'], 'public'),
      chat: pick('chat', ['everyone', 'accounts', 'off'], 'everyone')
    };
  }

  async function closeRoom(room, reason) {
    const broadcast = broadcasts.running(room.id);
    const result = broadcast ? await broadcasts.end(broadcast, reason) : { mediaStopped: true };
    feed.dismiss(room.id, 'closed', { reason });
    store.run('DELETE FROM rooms WHERE id = ?', room.id);
    return result.mediaStopped;
  }

  // --- stage and removal ----------------------------------------------------

  // Takes a seat away: the rule first, then the connection.
  async function leaveStage(room, userId) {
    const changed = room.visibility === 'private'
      ? store.run("UPDATE members SET role = 'member' WHERE room_id = ? AND user_id = ? AND role = 'cohost'", room.id, userId)
      : store.run("DELETE FROM members WHERE room_id = ? AND user_id = ? AND role = 'cohost'", room.id, userId);
    if (!changed) return { left: false, mediaStopped: true };
    feed.setHost(room.id, userId, false);
    announceRoom(room.id);
    return { left: true, mediaStopped: await cutOff(room.id, userId, { viewing: false }) };
  }

  async function cutOff(roomId, userId, what) {
    const broadcast = broadcasts.running(roomId);
    if (!broadcast) return true;
    try {
      await media.cutOff(broadcast.media_room, userId, what);
      return true;
    } catch {
      return false; // the signaling proxy refuses this person from now on
    }
  }

  async function enforceStreamAudience(room, publisherId) {
    const broadcast = broadcasts.running(room.id);
    if (broadcast) {
      const subscriptions = store.all(`SELECT user_id, subscriber_id, publishers FROM connections
        WHERE media_room = ? AND subscriber_id <> '' ORDER BY user_id, subscriber_id`, broadcast.media_room);
      const denied = new Map();
      for (const { user_id: userId, publishers } of subscriptions) {
        let selected;
        try { selected = publishers ? JSON.parse(publishers) : null; } catch { selected = null; }
        if (selected && !selected.includes(publisherId)) continue;
        const user = userById(userId);
        if (!user || user.suspended_at || isRemoved(room.id, user.id)) denied.set(userId, true);
        else if (!canViewStream({ room, user, role: roleIn(room, user), broadcast }, publisherId)) denied.set(userId, true);
      }
      let mediaStopped = true;
      const viewers = [...denied.keys()];
      for (let start = 0; start < viewers.length; start += 32) {
        const results = await Promise.all(viewers.slice(start, start + 32).map(userId => cutOff(room.id, userId, { sending: false, publishers: [publisherId] })));
        if (results.some(result => !result)) mediaStopped = false;
      }
      feed.send(room.id, 'stream-access', { publisherId });
      return mediaStopped;
    }
    feed.send(room.id, 'stream-access', { publisherId });
    return true;
  }

  async function removePerson(room, target, actor, deleteMessages) {
    if (target.id === room.owner_id) throw new ApiError(400, 'NOT_ALLOWED', 'The owner cannot be removed from the own room.');
    const broadcast = broadcasts.latest(room.id);
    store.tx(() => {
      store.run('INSERT INTO removals (room_id, user_id, removed_by, at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING', room.id, target.id, actor.id, now());
      store.run('DELETE FROM members WHERE room_id = ? AND user_id = ?', room.id, target.id);
      store.run('DELETE FROM stage_requests WHERE room_id = ? AND user_id = ?', room.id, target.id);
      if (deleteMessages && broadcast) {
        store.run('UPDATE messages SET removed_at = ? WHERE broadcast_id = ? AND user_id = ? AND removed_at IS NULL', now(), broadcast.id, target.id);
      }
    });
    note(actor, 'person removed', room.id, target.id);
    if (deleteMessages) feed.send(room.id, 'message-removed', { userId: target.id });
    feed.dismiss(room.id, 'removed', {}, target.id);
    announceRoom(room.id);
    return cutOff(room.id, target.id);
  }

  async function suspend(target, actor, reason) {
    if (target.is_admin) throw new ApiError(400, 'NOT_ALLOWED', 'An administrator cannot be suspended here.');
    store.run('UPDATE users SET suspended_at = ? WHERE id = ?', now(), target.id);
    note(actor, 'account suspended', null, target.id, reason);
    for (const room of store.all('SELECT id FROM rooms WHERE owner_id = ?', target.id)) {
      const broadcast = broadcasts.running(room.id);
      if (broadcast) await broadcasts.end(broadcast, 'admin');
    }
    for (const roomId of feed.roomsOf(target.id)) {
      feed.dismiss(roomId, 'removed', {}, target.id);
      await cutOff(roomId, target.id);
    }
    endSessions(target.id);
  }

  // --- chat -----------------------------------------------------------------

  const messageColumns = `messages.seq, messages.client_id, messages.text, messages.at, users.id AS user_id, users.name, users.username, users.kind, users.is_admin,
    CASE WHEN rooms.owner_id = users.id THEN 'owner' WHEN members.role = 'cohost' THEN 'cohost' ELSE '' END AS role`;
  const messageTables = `messages JOIN users ON users.id = messages.user_id JOIN broadcasts ON broadcasts.id = messages.broadcast_id
    JOIN rooms ON rooms.id = broadcasts.room_id LEFT JOIN members ON members.room_id = rooms.id AND members.user_id = users.id`;
  const messageView = row => ({
    seq: row.seq, id: row.client_id, text: row.text, at: row.at,
    user: { id: row.user_id, name: row.name, username: row.username, kind: row.kind, role: row.role || (row.is_admin ? 'admin' : '') }
  });

  function history(broadcast, before = Number.MAX_SAFE_INTEGER) {
    if (!broadcast) return { messages: [], more: false };
    const rows = store.all(`SELECT ${messageColumns} FROM ${messageTables} WHERE messages.broadcast_id = ? AND messages.seq < ? AND messages.removed_at IS NULL
      ORDER BY messages.seq DESC LIMIT ?`, broadcast.id, before, HISTORY + 1);
    return { messages: rows.slice(0, HISTORY).reverse().map(messageView), more: rows.length > HISTORY };
  }

  function removeMessage(room, seq, actor) {
    const message = store.one('SELECT messages.*, broadcasts.room_id FROM messages JOIN broadcasts ON broadcasts.id = messages.broadcast_id WHERE seq = ?', seq);
    if (!message || message.room_id !== room.id) throw new ApiError(404, 'MESSAGE_NOT_FOUND', 'This message does not exist any more.');
    if (message.user_id !== actor.id && room.owner_id !== actor.id && !actor.is_admin) {
      throw new ApiError(403, 'NOT_ALLOWED', 'You can remove only your own messages.');
    }
    if (store.run('UPDATE messages SET removed_at = ? WHERE seq = ? AND removed_at IS NULL', now(), seq)) {
      if (message.user_id !== actor.id) note(actor, 'message removed', room.id, message.user_id, 'message ' + seq);
      feed.send(room.id, 'message-removed', { seq });
    }
  }

  // --- the API ----------------------------------------------------------------

  let healthy = { at: 0, ready: false };
  async function mediaWorks() {
    if (now() - healthy.at > 5000) healthy = { at: now(), ready: await media.check() };
    return healthy.ready;
  }

  function mediaTransportStatus(ready) {
    return !ready ? 'media_unavailable' : options.transport.publicAddress ? 'configured_not_verified'
      : options.transport.privateNetwork ? 'private_network' : 'this_computer_only';
  }

  const routes = {
    'GET /health': async () => {
      const ready = await mediaWorks();
      return {
        ok: true, app: 'hami-live', version: VERSION, mediaConfigured: ready,
        publicIceConfigured: options.transport.publicAddress, privateNetwork: options.transport.privateNetwork, turnConfigured: options.transport.turn,
        // Settings are not proof: only two devices on different networks are.
        publicMediaReady: false, mediaTransportStatus: mediaTransportStatus(ready)
      };
    },

    // For monitoring: an error status as long as people cannot use the service.
    'GET /ready': async () => {
      const failed = [];
      try { store.run("INSERT INTO settings (name, value) VALUES ('checked', ?1) ON CONFLICT (name) DO UPDATE SET value = ?1", String(now())); } catch { failed.push('database'); }
      const [works, answers] = await Promise.all([mediaWorks(), options.transport.turn ? media.relayAnswers() : true]);
      if (!works) failed.push('media');
      if (!answers) failed.push('relay');
      // `ready` covers application dependencies only. Public media needs independent
      // cross-network evidence, which configuration and an HTTP health probe cannot prove.
      return [failed.length ? 503 : 200, {
        ready: failed.length === 0, failed, publicMediaReady: false, mediaTransportStatus: mediaTransportStatus(works)
      }];
    },

    'GET /config': ({ user }) => ({
      app: 'hami-live', version: VERSION, api: 1,
      // Clients show only what is named here. A later server can add to it.
      capabilities: {
        accounts: true, guests: true, privateRooms: true, cohosts: MAX_HOSTS - 1, chat: true, reports: true, passwordRecovery: false,
        media: { transports: ['sfu'], simulcast: true, pauseUnwatched: true, soundOnly: true }
      },
      categories: CATEGORIES, reportReasons: REASONS, limits: LIMITS, links: options.links, user: user ? ownUser(user) : null
    }),

    'POST /session/guest': async context => {
      if (context.user) return { user: ownUser(context.user) };
      limits.take('guest', context.addressGroup, 'Too many new guests from your network. Please wait a moment, or sign in.');
      const { displayName } = await context.input();
      const user = { id: newId('guest'), kind: 'guest', name: newName(displayName, 'Guest ' + randomBytes(2).toString('hex').toUpperCase()) };
      store.tx(() => {
        store.run("INSERT INTO users (id, kind, name, created_at) VALUES (?, 'guest', ?, ?)", user.id, user.name, now());
        openSession(context, user);
      });
      return [201, { user: ownUser(userById(user.id)) }];
    },

    'GET /session': ({ user }) => ({ user: user ? ownUser(user) : null }),

    'DELETE /session': context => {
      if (context.user) endSession(context.user.id, context.sessionHash);
      context.response.setHeader('Set-Cookie', cookie('', 0));
      return { signedOut: true };
    },

    'DELETE /sessions': context => {
      endSessions(person(context).id);
      context.response.setHeader('Set-Cookie', cookie('', 0));
      return { signedOut: true };
    },

    'POST /auth/signup': async context => {
      const input = await context.input();
      const username = newUsername(input.username);
      const password = checkPassword(input.password, username);
      const name = newName(input.displayName, username);
      limits.take('signup', context.addressGroup, 'Too many new accounts from your network. Please try again later.');
      const hash = await passwords.hash(password);
      const user = { id: newId('user'), kind: 'account' };
      store.tx(() => {
        newUsername(username); // somebody may have taken it while the password was hashed
        store.run("INSERT INTO users (id, kind, username, name, password, created_at) VALUES (?, 'account', ?, ?, ?, ?)", user.id, username, name, hash, now());
        openSession(context, user);
      });
      return [201, { user: ownUser(userById(user.id)) }];
    },

    'POST /auth/login': async context => {
      const input = await context.input();
      // Accounts of the first version may use their e-mail address too.
      const name = asText(input.username).trim().toLowerCase().slice(0, 254);
      const user = store.one("SELECT * FROM users WHERE kind = 'account' AND (username = ? OR email = ?)", name, name);
      const given = asText(input.password).slice(0, 128);
      await provePassword(given, user?.password, context.addressGroup, context.addressGroup + ' ' + name,
        new ApiError(401, 'WRONG_CREDENTIALS', 'The user name or the password is wrong.'));
      if (user.suspended_at) throw new ApiError(403, 'ACCOUNT_SUSPENDED', 'This account is suspended. Please contact the people who run this service.');
      if (passwords.isOutdated(user.password)) store.run('UPDATE users SET password = ? WHERE id = ? AND password = ?', await passwords.hash(given), user.id, user.password);
      openSession(context, user);
      return { user: ownUser(user) };
    },

    'PATCH /account': async context => {
      const user = person(context);
      limits.take('profile', user.id, 'You are changing this very often. Please wait a moment.');
      const input = await context.input();
      const name = input.displayName === undefined ? user.name : newName(input.displayName, '');
      if (!name) throw new ApiError(400, 'INVALID_NAME', 'Please enter a name.');
      const bio = input.bio === undefined ? user.bio : cleanText(input.bio);
      if (length(bio) > LIMITS.bio) throw tooLong('The text about you', LIMITS.bio);
      // New addresses are not taken: nobody could check them.
      const email = input.email === '' ? null : user.email;
      store.run('UPDATE users SET name = ?, bio = ?, email = ? WHERE id = ?', name, bio, email, user.id);
      for (const roomId of name === user.name ? [] : feed.roomsOf(user.id)) {
        const room = roomById(roomId);
        if (isHost(roleIn(room, user))) feed.send(roomId, 'stage', { stage: stageOf(room) });
        else if (store.one("SELECT 1 FROM stage_requests WHERE room_id = ? AND user_id = ? AND state = 'pending'", roomId, user.id)) {
          feed.send(roomId, 'requests', { requests: requestsOf(room) }, { to: room.owner_id });
        }
      }
      return { user: ownUser(userById(user.id)) };
    },

    'POST /account/password': async context => {
      const user = account(context);
      const input = await context.input();
      await provePassword(asText(input.current), user.password, context.addressGroup, user.id, new ApiError(403, 'WRONG_CREDENTIALS', 'Your current password is wrong.'));
      const hash = await passwords.hash(checkPassword(input.password, user.username));
      store.tx(() => {
        store.run('UPDATE users SET password = ? WHERE id = ?', hash, user.id);
        endSessions(user.id, context.sessionHash);
      });
      return { user: ownUser(user) };
    },

    'DELETE /account': async context => {
      const user = account(context);
      const input = await context.input();
      await provePassword(asText(input.password), user.password, context.addressGroup, user.id, new ApiError(403, 'WRONG_CREDENTIALS', 'Your password is wrong.'));
      for (const room of store.all('SELECT * FROM rooms WHERE owner_id = ?', user.id)) await closeRoom(room, 'account');
      const rooms = feed.roomsOf(user.id);
      for (const roomId of rooms) await cutOff(roomId, user.id);
      store.run('DELETE FROM users WHERE id = ?', user.id);
      for (const roomId of rooms) {
        feed.dismiss(roomId, 'removed', {}, user.id);
        feed.send(roomId, 'message-removed', { userId: user.id });
        announceRoom(roomId);
      }
      context.response.setHeader('Set-Cookie', cookie('', 0));
      log('account deleted');
      return { deleted: true };
    },

    'GET /rooms': ({ query, user }) => {
      const words = cleanLine(query.get('q')).slice(0, 60);
      const like = '%' + words.replace(/[\\%_]/g, '\\$&') + '%';
      const category = CATEGORIES.includes(query.get('category')) ? query.get('category') : '';
      const rows = store.all(`SELECT rooms.*, users.name AS owner_name, users.username AS owner_username
        FROM rooms JOIN users ON users.id = rooms.owner_id LEFT JOIN broadcasts ON broadcasts.room_id = rooms.id AND broadcasts.ended_at IS NULL
        WHERE rooms.visibility = 'public' AND users.suspended_at IS NULL AND (broadcasts.live_at IS NOT NULL OR rooms.last_live_at > ?1)
          AND (?2 = '' OR rooms.category = ?2) AND (?3 = '%%' OR rooms.title LIKE ?3 ESCAPE '\\' OR users.name LIKE ?3 ESCAPE '\\' OR users.username LIKE ?3 ESCAPE '\\')
        ORDER BY broadcasts.live_at IS NULL, rooms.last_live_at DESC LIMIT 101`, now() - LISTED, category, like);
      const cards = rows.slice(0, 100).map(room => card(room, broadcasts.running(room.id), user));
      const live = cards.filter(room => room.state !== 'offline').sort((a, b) => b.viewers - a.viewers || b.startedAt - a.startedAt);
      return { rooms: query.get('live') === '1' ? live : [...live, ...cards.filter(room => room.state === 'offline')], liveCount: live.length, more: rows.length > 100 };
    },

    'GET /rooms/mine': context => {
      const user = account(context);
      return {
        rooms: store.all(`SELECT rooms.*, users.name AS owner_name, users.username AS owner_username FROM rooms JOIN users ON users.id = rooms.owner_id
          WHERE rooms.owner_id = ?1 OR (users.suspended_at IS NULL AND rooms.id IN (SELECT room_id FROM members WHERE user_id = ?1))
          ORDER BY rooms.owner_id <> ?1, rooms.created_at DESC`, user.id).map(room => card(room, broadcasts.running(room.id), user))
      };
    },

    'POST /rooms': async context => {
      const user = account(context);
      const room = { id: newId('room'), ...roomInput(await context.input()) };
      if (store.one('SELECT COUNT(*) AS count FROM rooms WHERE owner_id = ?', user.id).count >= LIMITS.rooms) {
        throw new ApiError(409, 'TOO_MANY_ROOMS', 'You have ' + LIMITS.rooms + ' rooms already. Please delete one first.');
      }
      limits.take('room', user.id, 'You are creating rooms very fast. Please wait a moment.');
      store.run('INSERT INTO rooms (id, owner_id, title, category, description, visibility, chat, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
        room.id, user.id, room.title, room.category, room.description, room.visibility, room.chat, now());
      context.id = room.id;
      return [201, { room: detail(enter(context)) }];
    },

    'GET /rooms/:id': context => ({ room: detail(enter(context)) }),

    'PATCH /rooms/:id': async context => {
      owned(context);
      const input = await context.input();
      const { room } = owned(context);
      const next = roomInput(input, room);
      store.run('UPDATE rooms SET title = ?, category = ?, description = ?, visibility = ?, chat = ? WHERE id = ?',
        next.title, next.category, next.description, next.visibility, next.chat, room.id);
      if (next.visibility === 'private' && room.visibility === 'public') await sendAwayStrangers(room);
      announceRoom(room.id);
      return { room: detail(enter(context)) };
    },

    'DELETE /rooms/:id': async context => {
      const { room, user } = moderated(context);
      if (room.owner_id !== user.id) note(user, 'room deleted', room.id, room.owner_id, room.title);
      return { deleted: true, mediaStopped: await closeRoom(room, 'room_deleted') };
    },

    'POST /rooms/:id/invite': context => {
      const { room, user } = owned(context);
      limits.take('invite', user.id, 'Please wait a moment.');
      const code = randomBytes(12).toString('base64url');
      store.run('UPDATE rooms SET invite = ? WHERE id = ?', code, room.id);
      return { code };
    },

    'DELETE /rooms/:id/invite': context => {
      store.run('UPDATE rooms SET invite = NULL WHERE id = ?', owned(context).room.id);
      return { code: null };
    },

    'POST /rooms/:id/join': async context => {
      const user = account(context);
      const { invite } = await context.input();
      limits.take('invite', user.id, 'Too many tries. Please wait a moment.');
      const room = store.one('SELECT id, invite, owner_id FROM rooms WHERE id = ?', context.id);
      const genuine = room?.invite && typeof invite === 'string' && sha256(invite) === sha256(room.invite);
      if (room && isRemoved(room.id, user.id)) throw new ApiError(403, 'REMOVED_FROM_ROOM', 'The host has removed you from this room.');
      if (!genuine && !(room && roleIn(room, user))) throw new ApiError(404, 'ROOM_NOT_FOUND', 'This invitation is not valid any more.');
      if (room.owner_id !== user.id) store.run("INSERT INTO members (room_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?) ON CONFLICT DO NOTHING", room.id, user.id, now());
      return { room: detail(enter(context)) };
    },

    'DELETE /rooms/:id/membership': async context => {
      const { room, role, user } = enter({ ...context, user: account(context) });
      if (role === 'owner') throw new ApiError(400, 'NOT_ALLOWED', 'This is your own room. You can delete it instead.');
      const { mediaStopped } = await leaveStage(room, user.id);
      store.run('DELETE FROM members WHERE room_id = ? AND user_id = ?', room.id, user.id);
      store.run('DELETE FROM stage_requests WHERE room_id = ? AND user_id = ?', room.id, user.id);
      if (room.visibility === 'private') {
        feed.dismiss(room.id, 'closed', { reason: 'left' }, user.id);
        await cutOff(room.id, user.id);
      }
      return { left: true, mediaStopped };
    },

    'POST /rooms/:id/broadcast': async context => {
      const { room, user } = owned(context);
      limits.take('golive', user.id, 'Please wait a moment before you start again.');
      const { created } = await broadcasts.start(room);
      announceStanding(room, broadcasts.running(room.id));
      return [created ? 201 : 200, { room: detail(enter(context)) }];
    },

    'DELETE /rooms/:id/broadcast': async context => {
      const { room, user, broadcast } = moderated(context);
      if (!broadcast) return { ended: true, mediaStopped: true, summary: null };
      const byAdmin = room.owner_id !== user.id;
      if (byAdmin) note(user, 'broadcast ended', room.id, room.owner_id);
      return { ended: true, ...await broadcasts.end(broadcast, byAdmin ? 'admin' : 'host') };
    },

    'POST /rooms/:id/token': async context => {
      person(context);
      const input = await context.input();
      const { role: wanted, studio } = input;
      const { role, user, broadcast } = enter(context);
      if (wanted !== 'publish' && wanted !== 'subscribe') throw new ApiError(400, 'INVALID_ROLE', 'This request is not valid.');
      if (!broadcast) throw new ApiError(409, 'NOT_LIVE', 'This broadcast has ended.');
      limits.take('token', user.id, 'Too many tries. Please wait a moment.');
      if (wanted === 'publish') {
        if (!isHost(role)) throw new ApiError(403, 'NOT_ON_STAGE', 'You need a seat on stage to send your picture.');
        if (!/^[A-Za-z0-9-]{8,64}$/.test(asText(studio))) throw new ApiError(400, 'INVALID_STUDIO', 'This request is not valid.');
        broadcasts.claimStudio(broadcast, user.id, studio);
      }
      const publishers = allowedPublisherIDs({ room: roomById(context.id), role, user, broadcast }, wanted === 'subscribe' ? input.publishers : undefined);
      const token = await media.token({ room: broadcast.media_room, subject: user.id, role: wanted, publishers });
      return {
        token, room: broadcast.media_room, participantId: user.id,
        serverUrl: context.origin + '/media/' + media.id
      };
    },

    'GET /rooms/:id/streams': context => {
      person(context);
      return roomStreams(enter(context));
    },

    'PATCH /rooms/:id/streams/:publisher/audience': async context => {
      const { place, publisher } = managedStream(context);
      const { mode } = await context.input();
      if (mode !== 'room' && mode !== 'invited') throw new ApiError(400, 'INVALID_AUDIENCE', 'Choose people in the room or people you invite.');
      store.run(`INSERT INTO stream_audiences (room_id, publisher_id, mode, updated_at) VALUES (?, ?, ?, ?)
        ON CONFLICT (room_id, publisher_id) DO UPDATE SET mode = excluded.mode, updated_at = excluded.updated_at`,
      place.room.id, publisher.id, mode, now());
      const mediaStopped = await enforceStreamAudience(place.room, publisher.id);
      return { stream: streamView(place, publisher), mediaStopped };
    },

    'PUT /rooms/:id/streams/:publisher/audience': async context => {
      const { place, publisher } = managedStream(context);
      const target = audienceTarget(await context.input());
      if (audienceMode(place.room.id, publisher.id) !== 'invited') {
        throw new ApiError(409, 'AUDIENCE_IS_OPEN', 'Set this stream to invited people before adding an audience member.');
      }
      store.run(`INSERT INTO stream_audience_grants (room_id, publisher_id, viewer_id, granted_by, granted_at) VALUES (?, ?, ?, ?, ?)
        ON CONFLICT (room_id, publisher_id, viewer_id) DO UPDATE SET granted_by = excluded.granted_by, granted_at = excluded.granted_at`,
      place.room.id, publisher.id, target.id, place.user.id, now());
      const mediaStopped = await enforceStreamAudience(place.room, publisher.id);
      return { stream: streamView(place, publisher), mediaStopped };
    },

    'DELETE /rooms/:id/streams/:publisher/audience': async context => {
      const { place, publisher } = managedStream(context);
      const target = audienceTarget(await context.input());
      store.run('DELETE FROM stream_audience_grants WHERE room_id = ? AND publisher_id = ? AND viewer_id = ?', place.room.id, publisher.id, target.id);
      const mediaStopped = await enforceStreamAudience(place.room, publisher.id);
      return { stream: streamView(place, publisher), mediaStopped };
    },

    'GET /rooms/:id/events': context => {
      const user = person(context);
      const place = enter(context);
      limits.take('events', user.id, 'Too many tries. Please wait a moment.');
      if (feed.isFull) throw new ApiError(503, 'BUSY', 'Hami Live is full right now. Please try again in a moment.', { retryAfter: 30 });
      const studio = isHost(place.role) ? String(context.query.get('studio') || '').slice(0, 64) : '';
      const current = place.broadcast || broadcasts.latest(place.room.id);
      feed.open(context.response, {
        roomId: place.room.id, userId: user.id, session: context.sessionHash, host: studio !== '', studio,
        hello: { room: detail(place), ...history(current), now: now() }
      });
      if (place.broadcast && studio && broadcasts.isReplaced(place.broadcast, user.id, studio)) {
        feed.send(place.room.id, 'replaced', { studio }, { to: stream => stream.userId === user.id && stream.studio === studio });
      }
    },

    'POST /rooms/:id/presence': async context => {
      const user = person(context);
      const { stream } = await context.input();
      if (!feed.touch(context.id, user.id, stream)) throw new ApiError(410, 'STREAM_CLOSED', 'Please connect again.');
      return {};
    },

    'GET /rooms/:id/messages': context => {
      person(context);
      const { room } = enter(context);
      const before = Number(context.query.get('before'));
      return history(broadcasts.latest(room.id), Number.isSafeInteger(before) && before > 0 ? before : undefined);
    },

    'POST /rooms/:id/messages': async context => {
      person(context);
      const input = await context.input();
      const place = enter(context);
      const { room, user, broadcast } = place;
      if (!broadcast) throw new ApiError(409, 'NOT_LIVE', 'The chat is open while the broadcast runs.');
      if (!standing(place).canChat) {
        throw new ApiError(403, 'CHAT_CLOSED', room.chat === 'accounts' ? 'In this room only people with an account can write.' : 'The host has turned the chat off.');
      }
      const id = asText(input.id);
      if (!/^[A-Za-z0-9-]{8,64}$/.test(id)) throw new ApiError(400, 'INVALID_ID', 'This request is not valid.');
      const text = cleanText(input.text);
      if (!text) throw new ApiError(400, 'EMPTY_MESSAGE', 'Please write something first.');
      if (length(text) > LIMITS.message) throw tooLong('A message', LIMITS.message);
      if (text.split('\n').length > LIMITS.messageLines) throw new ApiError(400, 'TOO_LONG', 'A message may have at most ' + LIMITS.messageLines + ' lines.');
      const find = () => store.one(`SELECT ${messageColumns} FROM ${messageTables} WHERE messages.broadcast_id = ? AND messages.user_id = ? AND messages.client_id = ?`, broadcast.id, user.id, id);
      const repeated = find();
      if (repeated) return { message: messageView(repeated) }; // the answer to the first try was lost
      limits.take(user.kind === 'guest' ? 'guestChat' : 'chat', user.id, 'You are writing very fast. Please wait a moment.');
      store.run('INSERT INTO messages (broadcast_id, user_id, client_id, text, at) VALUES (?, ?, ?, ?, ?)', broadcast.id, user.id, id, text, now());
      const message = messageView(find());
      feed.send(room.id, 'message', message, { id: message.seq });
      return [201, { message }];
    },

    'DELETE /rooms/:id/messages/:target': context => {
      person(context);
      const { room, user } = enter(context);
      removeMessage(room, Number(context.target) || 0, user);
      return { removed: true };
    },

    'POST /rooms/:id/stage': context => {
      const user = account(context);
      const { room, role, broadcast } = enter(context);
      if (isHost(role)) return { stage: 'approved' };
      if (!broadcast) throw new ApiError(409, 'NOT_LIVE', 'You can ask for a seat while the broadcast runs.');
      const asked = store.one('SELECT * FROM stage_requests WHERE room_id = ? AND user_id = ?', room.id, user.id);
      if (asked?.state === 'pending') return [202, { stage: 'pending' }];
      if (asked && now() - asked.at < ASK_AGAIN) throw new ApiError(429, 'TOO_MANY_REQUESTS', 'The host declined. You can ask again in a minute.', { retryAfter: Math.ceil((ASK_AGAIN - now() + asked.at) / 1000) });
      limits.take('stage', user.id, 'Please wait a moment before you ask again.');
      if (requestsOf(room).length >= 50) throw new ApiError(409, 'STAGE_FULL', 'Many people are waiting already. Please try again later.');
      store.run(`INSERT INTO stage_requests (room_id, user_id, state, at) VALUES (?, ?, 'pending', ?)
        ON CONFLICT DO UPDATE SET state = 'pending', at = excluded.at`, room.id, user.id, now());
      announceRequests(room, user.id);
      return [202, { stage: 'pending' }];
    },

    'DELETE /rooms/:id/stage': async context => {
      const user = account(context);
      const { room, role } = enter(context);
      if (role === 'owner') throw new ApiError(400, 'NOT_ALLOWED', 'The owner always has a seat. You can end the broadcast instead.');
      if (role === 'cohost') return { stage: 'none', ...await leaveStage(room, user.id) };
      store.run("DELETE FROM stage_requests WHERE room_id = ? AND user_id = ? AND state = 'pending'", room.id, user.id);
      announceRequests(room, user.id);
      return { stage: 'none' };
    },

    'POST /rooms/:id/stage/:target': async context => {
      owned(context);
      const { decision } = await context.input();
      const { room } = owned(context);
      if (decision !== 'approve' && decision !== 'decline') throw new ApiError(400, 'INVALID_DECISION', 'This request is not valid.');
      const changed = store.tx(() => {
        const pending = store.one("SELECT 1 FROM stage_requests WHERE room_id = ? AND user_id = ? AND state = 'pending'", room.id, context.target);
        if (!pending) return false;
        if (decision === 'decline') {
          store.run("UPDATE stage_requests SET state = 'declined', at = ? WHERE room_id = ? AND user_id = ?", now(), room.id, context.target);
          return true;
        }
        if (stageOf(room).length >= MAX_HOSTS) throw new ApiError(409, 'STAGE_FULL', 'All ' + MAX_HOSTS + ' seats on your stage are taken.');
        store.run('DELETE FROM stage_requests WHERE room_id = ? AND user_id = ?', room.id, context.target);
        store.run(`INSERT INTO members (room_id, user_id, role, joined_at) VALUES (?, ?, 'cohost', ?)
          ON CONFLICT DO UPDATE SET role = 'cohost', joined_at = excluded.joined_at`, room.id, context.target, now());
        return true;
      });
      if (!changed && !store.one("SELECT 1 FROM members WHERE room_id = ? AND user_id = ? AND role = 'cohost'", room.id, context.target)) {
        throw new ApiError(409, 'NOT_WAITING', 'This person is not waiting any more.');
      }
      feed.send(room.id, 'stage', { stage: stageOf(room) });
      announceRequests(room, context.target);
      return { requests: requestsOf(room), stage: stageOf(room) };
    },

    'DELETE /rooms/:id/stage/:target': async context => {
      const { room } = owned(context);
      if (context.target === room.owner_id) throw new ApiError(400, 'NOT_ALLOWED', 'You cannot take your own seat away.');
      return leaveStage(room, context.target);
    },

    'GET /rooms/:id/people': context => {
      const { room } = owned(context);
      const list = sql => store.all(`SELECT users.id, users.name, users.username, users.kind FROM users JOIN ${sql} ORDER BY users.name LIMIT 500`, room.id);
      return {
        requests: requestsOf(room),
        cohosts: list("members ON members.user_id = users.id AND members.room_id = ? AND members.role = 'cohost'"),
        members: list("members ON members.user_id = users.id AND members.room_id = ? AND members.role = 'member'"),
        removed: list('removals ON removals.user_id = users.id AND removals.room_id = ?')
      };
    },

    'POST /rooms/:id/removals': async context => {
      moderated(context);
      const { userId, deleteMessages } = await context.input();
      const { room, user } = moderated(context);
      const target = userById(userId);
      if (!target) throw new ApiError(404, 'PERSON_NOT_FOUND', 'This person does not exist any more.');
      return { removed: true, mediaStopped: await removePerson(room, target, user, deleteMessages === true) };
    },

    'DELETE /rooms/:id/removals/:target': context => {
      const { room, user } = moderated(context);
      if (store.run('DELETE FROM removals WHERE room_id = ? AND user_id = ?', room.id, context.target)) note(user, 'person allowed again', room.id, context.target);
      return { removed: false };
    },

    'POST /reports': async context => {
      const user = person(context);
      const input = await context.input();
      const { room } = enter({ ...context, id: asText(input.roomId) });
      if (!REASONS.includes(input.reason)) throw new ApiError(400, 'INVALID_REASON', 'Please choose a reason.');
      const text = cleanText(input.note);
      if (length(text) > LIMITS.note) throw tooLong('Your note', LIMITS.note);
      const message = input.message === undefined ? null : store.one(`SELECT messages.seq, messages.text, messages.user_id FROM messages
        JOIN broadcasts ON broadcasts.id = messages.broadcast_id WHERE messages.seq = ? AND broadcasts.room_id = ?`, Number(input.message) || 0, room.id);
      const target = message ? message.user_id : userById(input.userId)?.id ?? room.owner_id;
      limits.take('report', user.id, 'You sent several reports already. Please wait a moment.');
      store.run(`INSERT INTO reports (reporter_id, room_id, user_id, message_seq, message_text, room_title, reason, note, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        user.id, room.id, target, message?.seq ?? null, message?.text ?? null, room.title, input.reason, text, now());
      return [201, { reported: true }];
    },

    'GET /admin/overview': context => {
      admin(context);
      const count = (sql, ...values) => store.one('SELECT COUNT(*) AS count FROM ' + sql, ...values).count;
      const running = store.all(`SELECT rooms.*, users.name AS owner_name, users.username AS owner_username FROM rooms JOIN users ON users.id = rooms.owner_id
        JOIN broadcasts ON broadcasts.room_id = rooms.id AND broadcasts.ended_at IS NULL ORDER BY broadcasts.created_at`);
      return {
        mediaReady: broadcasts.mediaReady,
        accounts: count("users WHERE kind = 'account'"), suspended: count('users WHERE suspended_at IS NOT NULL'),
        rooms: count('rooms'), openReports: count('reports WHERE resolved_at IS NULL'),
        broadcasts: running.map(room => ({ ...card(room, broadcasts.running(room.id), context.user), broadcast: broadcasts.describe(broadcasts.running(room.id)) }))
      };
    },

    'GET /admin/verification': async context => {
      admin(context);
      let database = false;
      try { database = store.one('SELECT 1 AS ok')?.ok === 1; } catch { /* Report the failure without exposing database details. */ }
      const mediaReady = await media.check().catch(() => false);
      const verifiedAt = new Date(now()).toISOString();
      // This is the application server environment only; it does not claim to
      // identify or verify a separately hosted media server or a client device.
      const environment = `Hami Live ${VERSION}; Node.js ${process.versions.node}; ${process.platform}/${process.arch} application server`;
      const live = (id, title, component, ok, explanation, evidence, next) => ({
        id, title, component, status: ok ? 'PASS' : 'FAIL', explanation: explanation[ok ? 0 : 1],
        reason: ok ? null : explanation[1], evidence, verifiedAt, environment, next
      });
      const checks = [
        live('database-read', 'Database read', 'Hami Live SQLite store', database,
          ['The application database answered a read.', 'The application database did not answer a read.'], 'SQLite SELECT 1 (live)', 'Verify writes, migrations, backup and restart separately.'),
        live('media-control', 'SFU control connection', 'Hami Live backend and Hami Media control API', mediaReady,
          ['The admin room list and a signed subscriber-token members request succeeded.', 'The admin room list or signed subscriber-token members request failed.'],
          'Media.check (live)', 'Check media service health, admin credentials and signing-key agreement; verify media delivery separately.'),
        ...RELEASE_GATES.map(([id, title, evidence, next]) => ({
          id, title, component: RELEASE_COMPONENTS[id], status: 'NOT VERIFIED',
          explanation: 'No current deployment-specific evidence is attached to this check.',
          reason: 'No current deployment-specific evidence is attached to this check.', evidence, verifiedAt: null, environment: null, next
        }))
      ];
      return { checkedAt: verifiedAt, checks };
    },

    'GET /admin/reports': context => {
      admin(context);
      const open = context.query.get('status') !== 'resolved';
      return {
        reports: store.all(`SELECT reports.*, reporter.name AS reporter_name, target.name AS target_name, target.username AS target_username, target.suspended_at
          FROM reports LEFT JOIN users AS reporter ON reporter.id = reports.reporter_id LEFT JOIN users AS target ON target.id = reports.user_id
          WHERE (reports.resolved_at IS NULL) = ? ORDER BY reports.at DESC LIMIT 200`, open ? 1 : 0).map(row => ({
          id: row.id, at: row.at, reason: row.reason, note: row.note, roomId: row.room_id, roomTitle: row.room_title, message: row.message_text,
          reporter: row.reporter_name, target: row.user_id && { id: row.user_id, name: row.target_name, username: row.target_username, suspended: Boolean(row.suspended_at) },
          resolvedAt: row.resolved_at, resolution: row.resolution
        }))
      };
    },

    'POST /admin/reports/:id': async context => {
      const actor = admin(context);
      const { action } = await context.input();
      const report = store.one('SELECT * FROM reports WHERE id = ?', Number(context.id) || 0);
      if (!report) throw new ApiError(404, 'REPORT_NOT_FOUND', 'This report does not exist any more.');
      const room = report.room_id && store.one('SELECT * FROM rooms WHERE id = ?', report.room_id);
      if (action === 'remove_message') {
        if (room && report.message_seq) removeMessage(room, report.message_seq, actor);
      } else if (action === 'end_broadcast') {
        const broadcast = room && broadcasts.running(room.id);
        if (broadcast) {
          note(actor, 'broadcast ended', room.id, room.owner_id, 'report ' + report.id);
          await broadcasts.end(broadcast, 'admin');
        }
      } else if (action === 'suspend_user') {
        const target = report.user_id && userById(report.user_id);
        if (target) await suspend(target, actor, 'report ' + report.id);
      } else if (action !== 'dismiss') {
        throw new ApiError(400, 'INVALID_ACTION', 'This request is not valid.');
      }
      store.run('UPDATE reports SET resolved_at = ?, resolved_by = ?, resolution = ? WHERE id = ? AND resolved_at IS NULL', now(), actor.id, action, report.id);
      return { resolved: true };
    },

    'PUT /admin/users/:id/suspension': async context => {
      const actor = admin(context);
      const { reason } = await context.input();
      const target = userById(context.id);
      if (!target) throw new ApiError(404, 'PERSON_NOT_FOUND', 'This person does not exist any more.');
      await suspend(target, actor, cleanLine(reason).slice(0, 200));
      return { suspended: true };
    },

    'DELETE /admin/users/:id/suspension': context => {
      const actor = admin(context);
      if (store.run('UPDATE users SET suspended_at = NULL WHERE id = ?', context.id)) note(actor, 'suspension lifted', null, context.id);
      return { suspended: false };
    }
  };

  function announceRequests(room, userId) {
    feed.send(room.id, 'requests', { requests: requestsOf(room) }, { to: room.owner_id });
    announceStanding(room, broadcasts.running(room.id), userId);
  }

  // A public room became private while people were watching.
  async function sendAwayStrangers(room) {
    const people = new Set(media.people(broadcasts.running(room.id)?.media_room));
    feed.sendEach(room.id, '', id => { people.add(id); });
    await Promise.all([...people].filter(userId => !roleIn(room, { id: userId })).map(userId => {
      feed.dismiss(room.id, 'closed', { reason: 'private' }, userId);
      return cutOff(room.id, userId);
    }));
  }

  broadcasts.onEnd = announceRoom;
  broadcasts.onWithdrawn = announceRoom;
  broadcasts.onAbsent = async (roomId, userId) => {
    const room = store.one('SELECT * FROM rooms WHERE id = ?', roomId);
    if (room) await leaveStage(room, userId);
  };

  const table = Object.entries(routes).map(([route, handler]) => {
    const [method, path] = route.split(' ');
    return { method, handler, pattern: new RegExp('^/api' + path.replace(/:(\w+)/g, '(?<$1>[A-Za-z0-9_-]{1,64})') + '$') };
  });

  // --- the way in -------------------------------------------------------------

  function originOf(request) {
    return options.publicUrl || 'http://' + request.headers.host;
  }

  // The session cookie goes along with every request to this origin, so a
  // request that changes something must show that the own page made it.
  function requireOwnPage(request) {
    const { origin } = request.headers;
    if (request.headers['x-hami-live'] !== '1' || (origin && origin !== originOf(request))) {
      throw new ApiError(403, 'FOREIGN_REQUEST', 'This request did not come from Hami Live.');
    }
  }

  async function api(context) {
    const { request, response, path } = context;
    const matching = table.filter(entry => entry.pattern.test(path));
    const entry = matching.find(({ method }) => method === (request.method === 'HEAD' ? 'GET' : request.method));
    if (!entry) {
      throw matching.length ? new ApiError(405, 'METHOD_NOT_ALLOWED', 'This request is not valid.')
        : new ApiError(404, 'NOT_FOUND', 'This version of Hami Live is out of date. Please update or reload it.');
    }
    if (entry.method !== 'GET') requireOwnPage(request);
    readSession(context);
    Object.assign(context, entry.pattern.exec(path).groups);
    const result = await entry.handler(context);
    if (result === undefined) return; // the handler keeps the connection
    const [status, value] = Array.isArray(result) ? result : [200, result];
    sendJSON(response, status, value);
  }

  // May this person use this media room now? The media token alone does not say
  // so: it stays valid for minutes after a seat was taken away, and it is part
  // of addresses, so it could leak. Only its owner's session can use it.
  function allowMedia(path, claims, user, body) {
    if (user?.id !== claims.sub) throw new ApiError(401, 'SESSION_REQUIRED', 'sign in again');
    const broadcast = broadcasts.byMediaRoom(claims.room);
    const refuse = new ApiError(403, 'NOT_ALLOWED', 'this broadcast is not open for you');
    if (!broadcast || isRemoved(broadcast.room_id, user.id)) throw refuse;
    const room = roomById(broadcast.room_id);
    if (!room || room.owner_suspended_at) throw refuse;
    const role = roleIn(room, user);
    if (path === '/publisher' && !isHost(role)) throw refuse;
    if (room.visibility === 'private' && !role && !user.is_admin) throw refuse;
    if (path === '/viewer') {
      const keys = Array.isArray(body?.keys) ? body.keys : body?.key ? [body.key] : [];
      const publisherIDs = keys.map(key => key && typeof key === 'object' && typeof key.publisher_id === 'string' ? key.publisher_id : '');
      if (publisherIDs.length === 0 || publisherIDs.some(id => !id)) {
        throw new ApiError(400, 'INVALID_SUBSCRIPTION', 'Choose at least one stream to watch.');
      }
      const place = { room, role, user, broadcast };
      const activePublishers = new Set(stageOf(room).map(publisher => publisher.id));
      for (const publisherId of publisherIDs) {
        const signedScope = claims.publisher_scope === true;
        const listed = !signedScope || (Array.isArray(claims.publishers) && claims.publishers.includes(publisherId));
        if (!listed || !activePublishers.has(publisherId) || !canViewStream(place, publisherId)) {
          throw new ApiError(403, 'STREAM_NOT_ALLOWED', 'You do not have access to one of the requested streams.');
        }
      }
    }
  }

  return async function handle(request, response, url) {
    const address = clientAddress(request, options.trustedProxies);
    const proxied = /^\/media\/([A-Za-z0-9_-]{1,64})(\/.*)$/.exec(url.pathname);
    if (proxied) {
      if (proxied[1] !== media.id) throw new ApiError(404, 'NOT_FOUND', 'Route not found.');
      const context = { request, response, user: null, sessionHash: '' };
      readSession(context);
      return media.proxy(request, response, {
        path: proxied[2], search: url.search, address, session: context.sessionHash,
        allow: (claims, requestInfo) => {
          const present = { request, response, user: null, sessionHash: '' };
          readSession(present); // it may have ended meanwhile
          allowMedia(proxied[2], claims, present.user, requestInfo?.body);
        }
      });
    }
    return api({
      request, response, path: url.pathname, query: url.searchParams, addressGroup: addressGroup(address), origin: originOf(request),
      input: () => readJSON(request), user: null, sessionHash: ''
    });
  };
}
