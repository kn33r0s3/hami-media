// The application's data in one SQLite file: accounts, sessions, rooms, broadcasts, chat, reports.
import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { DatabaseSync } from 'node:sqlite';

const DAY = 24 * 60 * 60 * 1000;
const KEEP_MESSAGES = 30 * DAY;
const KEEP_IDLE_GUESTS = DAY;
const KEEP_REPORTS = 180 * DAY;

// One entry per version. Never change an entry that was released; add the next one.
const MIGRATIONS = [`
CREATE TABLE settings (name TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE users (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('account', 'guest')),
  username TEXT UNIQUE,
  email TEXT UNIQUE,
  name TEXT NOT NULL,
  bio TEXT NOT NULL DEFAULT '',
  password TEXT,
  is_admin INTEGER NOT NULL DEFAULT 0,
  suspended_at INTEGER,
  created_at INTEGER NOT NULL,
  CHECK (kind = 'guest' OR (username IS NOT NULL AND password IS NOT NULL))
) STRICT;
CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_expiry ON sessions (expires_at);
CREATE TABLE rooms (
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  category TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  visibility TEXT NOT NULL CHECK (visibility IN ('public', 'private')),
  chat TEXT NOT NULL CHECK (chat IN ('everyone', 'accounts', 'off')),
  invite TEXT,
  created_at INTEGER NOT NULL,
  last_live_at INTEGER
) STRICT;
CREATE INDEX rooms_owner ON rooms (owner_id);
CREATE INDEX rooms_recent ON rooms (visibility, last_live_at);
CREATE TABLE members (
  room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('member', 'cohost')),
  joined_at INTEGER NOT NULL,
  PRIMARY KEY (room_id, user_id)
) STRICT;
CREATE INDEX members_user ON members (user_id);
CREATE TABLE stage_requests (
  room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  state TEXT NOT NULL CHECK (state IN ('pending', 'declined')),
  at INTEGER NOT NULL,
  PRIMARY KEY (room_id, user_id)
) STRICT;
CREATE TABLE removals (
  room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  removed_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  at INTEGER NOT NULL,
  PRIMARY KEY (room_id, user_id)
) STRICT;
-- One live session of a room. media_room names its room on the media server.
CREATE TABLE broadcasts (
  id TEXT PRIMARY KEY,
  room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
  media_server TEXT NOT NULL,
  media_room TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  live_at INTEGER,
  seen_at INTEGER NOT NULL,
  ended_at INTEGER,
  end_reason TEXT,
  peak_viewers INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX broadcasts_running ON broadcasts (room_id) WHERE ended_at IS NULL;
CREATE INDEX broadcasts_room ON broadcasts (room_id, created_at);
CREATE TABLE messages (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  broadcast_id TEXT NOT NULL REFERENCES broadcasts (id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  client_id TEXT NOT NULL,
  text TEXT NOT NULL,
  at INTEGER NOT NULL,
  removed_at INTEGER,
  UNIQUE (broadcast_id, user_id, client_id)
) STRICT;
CREATE INDEX messages_broadcast ON messages (broadcast_id, seq);
CREATE INDEX messages_user ON messages (user_id);
CREATE TABLE reports (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  reporter_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  room_id TEXT REFERENCES rooms (id) ON DELETE SET NULL,
  user_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  message_seq INTEGER,
  message_text TEXT,
  room_title TEXT NOT NULL,
  reason TEXT NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  resolved_at INTEGER,
  resolved_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  resolution TEXT
) STRICT;
CREATE INDEX reports_open ON reports (resolved_at, at);
-- Who is connected to the media server. subscriber_id is empty for a sender.
CREATE TABLE connections (
  media_room TEXT NOT NULL,
  user_id TEXT NOT NULL,
  subscriber_id TEXT NOT NULL,
  session TEXT NOT NULL,
  PRIMARY KEY (media_room, user_id, subscriber_id)
) STRICT;
-- What owners, administrators and the operator did.
CREATE TABLE moderation (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  actor_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  action TEXT NOT NULL,
  room_id TEXT,
  target TEXT,
  detail TEXT NOT NULL DEFAULT ''
) STRICT;
`, `
ALTER TABLE connections ADD COLUMN publishers TEXT NOT NULL DEFAULT '';
CREATE TABLE stream_audiences (
  room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
  publisher_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  mode TEXT NOT NULL CHECK (mode IN ('room', 'invited')),
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (room_id, publisher_id)
) STRICT;
CREATE TABLE stream_audience_grants (
  room_id TEXT NOT NULL,
  publisher_id TEXT NOT NULL,
  viewer_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  granted_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  granted_at INTEGER NOT NULL,
  PRIMARY KEY (room_id, publisher_id, viewer_id),
  FOREIGN KEY (room_id, publisher_id) REFERENCES stream_audiences (room_id, publisher_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX stream_audience_viewer ON stream_audience_grants (viewer_id, room_id);
`];

export const newId = prefix => prefix + '-' + randomBytes(12).toString('hex');

export class Store {
  #db;
  #statements = new Map();
  #inTransaction = false;

  constructor(file) {
    this.file = file;
    if (file !== ':memory:') fs.mkdirSync(path.dirname(file), { recursive: true, mode: 0o700 });
    this.#db = new DatabaseSync(file);
    this.#db.exec('PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL; PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;');
    if (file !== ':memory:') fs.chmodSync(file, 0o600);
    this.#migrate();
  }

  #migrate() {
    const version = this.one('PRAGMA user_version').user_version;
    if (version > MIGRATIONS.length) {
      throw new Error('This database was written by a newer version of Hami Live (' + version + ').');
    }
    const copy = this.file + '.before-version-' + MIGRATIONS.length;
    if (version > 0 && version < MIGRATIONS.length && !fs.existsSync(copy)) this.backup(copy);
    for (let next = version; next < MIGRATIONS.length; next++) {
      this.tx(() => this.#db.exec(MIGRATIONS[next] + 'PRAGMA user_version = ' + (next + 1)));
    }
    this.instance = this.one('SELECT value FROM settings WHERE name = ?', 'instance')?.value;
    if (!this.instance) {
      this.instance = randomBytes(4).toString('hex');
      this.run('INSERT INTO settings (name, value) VALUES (?, ?)', 'instance', this.instance);
    }
  }

  #prepare(sql) {
    let statement = this.#statements.get(sql);
    if (!statement) this.#statements.set(sql, statement = this.#db.prepare(sql));
    return statement;
  }

  one(sql, ...values) { return this.#prepare(sql).get(...values); }
  all(sql, ...values) { return this.#prepare(sql).all(...values); }
  run(sql, ...values) { return Number(this.#prepare(sql).run(...values).changes); }

  // All of fn's changes, or none of them. fn must not wait for anything.
  tx(fn) {
    if (this.#inTransaction) return fn();
    this.#db.exec('BEGIN IMMEDIATE');
    this.#inTransaction = true;
    try {
      const result = fn();
      this.#db.exec('COMMIT');
      return result;
    } catch (error) {
      this.#db.exec('ROLLBACK');
      throw error;
    } finally {
      this.#inTransaction = false;
    }
  }

  // A complete, consistent copy, also while the server runs.
  backup(target) {
    if (fs.existsSync(target)) throw new Error('This file exists already: ' + target);
    this.#db.prepare('VACUUM INTO ?').run(target);
    fs.chmodSync(target, 0o600);
  }

  // Two servers on one file would each see only half of the viewers.
  claim(now = Date.now()) {
    const other = JSON.parse(this.one('SELECT value FROM settings WHERE name = ?', 'running')?.value || '{}');
    if (other.pid && other.pid !== process.pid && now - other.at < 15000 && isRunning(other.pid)) {
      throw Object.assign(new Error('Another Hami Live server (process ' + other.pid + ') is using this database.'), { inUse: true });
    }
    this.run('INSERT INTO settings (name, value) VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET value = excluded.value',
      'running', JSON.stringify({ pid: process.pid, at: now }));
  }

  release() {
    this.run('DELETE FROM settings WHERE name = ?', 'running');
  }

  // Without a running broadcast, the media room is gone, and so are they.
  dropOldConnections() {
    this.run('DELETE FROM connections WHERE media_room NOT IN (SELECT media_room FROM broadcasts WHERE ended_at IS NULL)');
  }

  cleanUp(now = Date.now()) {
    this.tx(() => {
      this.dropOldConnections();
      this.run('DELETE FROM sessions WHERE expires_at <= ?', now);
      this.run('DELETE FROM messages WHERE at < ?', now - KEEP_MESSAGES);
      this.run('DELETE FROM reports WHERE resolved_at < ?', now - KEEP_REPORTS);
      this.run(`DELETE FROM users WHERE kind = 'guest' AND suspended_at IS NULL AND created_at < ?
        AND NOT EXISTS (SELECT 1 FROM sessions WHERE user_id = users.id)
        AND NOT EXISTS (SELECT 1 FROM messages WHERE user_id = users.id)`, now - KEEP_IDLE_GUESTS);
    });
  }

  close() {
    this.#db.close();
  }
}

function isRunning(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return error.code === 'EPERM';
  }
}

// The first versions of Hami Live kept everything in one JSON file. Accounts,
// their rooms and co-hosts move over; samples, guests and sessions do not. The
// file itself stays as it is.
export function importJSON(store, file, categories) {
  if (store.one("SELECT 1 FROM settings WHERE name = 'imported'") || store.one('SELECT 1 FROM users LIMIT 1') || !fs.existsSync(file)) return null;
  const old = JSON.parse(fs.readFileSync(file, 'utf8'));
  const when = text => Date.parse(text) || Date.now();
  const accounts = (old.users || []).filter(user => user.kind === 'account' && user.sample !== true && user.passwordHash);
  const known = new Set(accounts.map(user => user.id));
  const rooms = (old.rooms || []).filter(room => room.isSeed !== true && known.has(room.hostUserId));
  store.tx(() => {
    // Only once: later, an empty table means that people deleted their accounts.
    store.run('INSERT INTO settings (name, value) VALUES (?, ?)', 'imported', new Date().toISOString());
    for (const user of accounts) {
      store.run('INSERT INTO users (id, kind, username, email, name, bio, password, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
        user.id, 'account', user.username, user.email || null, user.displayName || user.username, user.bio || '',
        ['scrypt', 16384, 8, 1, user.passwordSalt, user.passwordHash].join('$'), when(user.createdAt));
    }
    for (const room of rooms) {
      store.run('INSERT INTO rooms (id, owner_id, title, category, description, visibility, chat, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
        room.id, room.hostUserId, String(room.title).slice(0, 60), categories.includes(room.category) ? room.category : categories[0],
        '', 'public', 'everyone', when(room.createdAt));
      for (const member of old.memberships || []) {
        if (member.roomId === room.id && member.role === 'host' && member.userId !== room.hostUserId && known.has(member.userId)) {
          store.run('INSERT OR IGNORE INTO members (room_id, user_id, role, joined_at) VALUES (?, ?, ?, ?)', room.id, member.userId, 'cohost', Date.now());
        }
      }
    }
  });
  return { accounts: accounts.length, rooms: rooms.length };
}
