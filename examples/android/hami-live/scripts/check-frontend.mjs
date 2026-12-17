import { existsSync, readFileSync } from 'node:fs';
import { Script } from 'node:vm';

const appRoot = new URL('../', import.meta.url);
const html = readFileSync(new URL('../app/src/main/assets/index.html', import.meta.url), 'utf8');
const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)];

if (scripts.length !== 1) {
  throw new Error('Expected one inline Hami Live application script and one separately loaded package bundle.');
}
new Script(scripts[0][1], { filename: 'app/src/main/assets/index.html' });

const entry = readFileSync(new URL('../app/src/main/js/hami-live-entry.js', import.meta.url), 'utf8');
if (!/from\s+['"]hami-media-client['"]/.test(entry)) {
  throw new Error('Hami Live must import the repository-owned hami-media-client package.');
}

for (const required of [
  'new HamiClient(clientOptions(',
  'const stageSubscriptions = new Map()',
  'stageClient.subscribeTracks(',
  "waitForIceConnection(stageClient.pc, 'viewer')",
  'releaseStagePublisher(publisherID)',
  'toggleStageAudio()',
  'stageFeedCount',
  'client.publish(localStream)',
  'directoryClient.getMembers(roomId)',
  'client.sendChat(text)',
  'active.leave()',
  'tokenProvider',
  "currentMode === 'publish' ? 'publish'",
  'API_TIMEOUT',
  "waitForIceConnection(client.publishPC, 'publisher')",
  'health.publicIceConfigured === true',
  'SIGNALING ONLY',
  'autoReconnect: true',
  'mediaSessionGeneration',
  'onTrack:',
  'memberRefreshTimer = window.setInterval',
  'WAITING FOR MEDIA',
  'session/guest',
  '/api/auth/signup',
  '/api/auth/login',
  'continueGuest',
  'authenticate(mode)',
  'api/bootstrap',
  'CREATE ACCOUNT',
  'CONTINUE AS GUEST',
  'Sign in, create an account, or continue as a guest.',
  'api(\'/api/rooms',
  'deviceKey: deviceKey()',
  'sessionStorage.setItem',
  'presenceSource',
  'SAMPLE ROOM',
  'MEDIA OFFLINE',
  'Public SFU ICE is configured.',
  'Live publish/watch is disabled here to prevent a guaranteed connection timeout.',
  'Publisher transport is connected. Check a separate viewer for actual playback.',
]) {
  if (!scripts[0][1].includes(required)) {
    throw new Error('Hami Live customer flow is missing required behavior: ' + required);
  }
}


const sdkSource = readFileSync(new URL('../../../../sdk/web/hami.js', import.meta.url), 'utf8');
if (!sdkSource.includes('viewerTrackMetadata.set(receiveTransceiver, {') ||
    !sdkSource.includes('viewerTrackMetadata.get(ev.transceiver)') ||
    !sdkSource.includes('selectedTrack\n        );')) {
  throw new Error('HamiClient must associate each received transceiver with its exact publisher-scoped selected track.');
}
if (!scripts[0][1].includes('subscriberID: stageSubscriberID') ||
    !scripts[0][1].includes('stageClient.subscribeTracks(selectedTracks)') ||
    !scripts[0][1].includes('onTrack: (track, _streams, _mid, selectedTrack)') ||
    !scripts[0][1].includes('stageSubscriptions.get(selectedTrack.publisherID)') ||
    scripts[0][1].includes('stageTracksByMid') ||
    scripts[0][1].includes('stageTrackOwners.get(track.id)')) {
  throw new Error('The ten-host stage must route by the exact selected track metadata returned by HamiClient.');
}if (/\bsubscriber\b/.test(scripts[0][1])) {
  throw new Error('The old single-subscriber lifecycle must not remain in the Hami Live page.');
}
if (!scripts[0][1].includes('const active = [stageClient, client].filter(Boolean)') ||
    !scripts[0][1].includes('stageSyncGeneration++') ||
    !scripts[0][1].includes('stageClient = null') ||
    !scripts[0][1].includes('memberRefreshTimer !== null') ||
    !scripts[0][1].includes('mediaSessionGeneration++') ||
    scripts[0][1].includes('entry.client')) {
  throw new Error('Hami Live pagehide cleanup must close the shared stage client and directory client and invalidate pending callbacks.');
}
if (!html.includes('aspect-ratio:9/16') ||
    !scripts[0][1].includes('width: {ideal: 720}') ||
    !scripts[0][1].includes('height: {ideal: 1280}')) {
  throw new Error('Hami Live must preserve its portrait 9:16 capture and viewing layout.');
}

if (scripts[0][1].includes('Your room is live.')) {
  throw new Error('Hami Live must not call a publisher live before remote playback is confirmed.');
}
if (scripts[0][1].includes('remoteVideo') || scripts[0][1].includes('let subscriber = null;') ||
    scripts[0][1].includes('waitForRemoteTrack(')) {
  throw new Error('Hami Live viewer must render independent per-publisher stage feeds, not a single selected subscriber.');
}

if (/new\s+RTCPeerConnection\s*\(/.test(html) ||
    /RTCPeerConnection/.test(entry)) {
  throw new Error('Hami Live must not implement or instantiate a second WebRTC client.');
}

for (const forbidden of [
  'Hami server origin',
  'Short-lived Hami token',
  'tokenIssuerUrl',
  'appSessionToken',
  'cfg.serverUrl',
  'cfg.room',
  'cfg.participantId'
]) {
  if (html.includes(forbidden)) {
    throw new Error('Customer UI must not require or expose developer media configuration: ' + forbidden);
  }
}

if (!html.includes('YOUR HAMI IDENTITY') || !html.includes('CREATE ACCOUNT') ||
    !html.includes('CONTINUE AS GUEST') || !html.includes('id=\"loginEmail\"') ||
    !html.includes('id=\"signupEmail\"') ||
    !html.includes('id=\"signupUsername\"') ||
    !html.includes('Username or email')) {
  throw new Error('Hami Live must expose its app-owned sign-in, sign-up and guest entry forms.');
}

const mainActivity = readFileSync(
  new URL('../app/src/main/java/org/hamisystems/hamilive/MainActivity.java', import.meta.url), 'utf8');
if (!mainActivity.includes('BuildConfig.HAMI_LIVE_API_ORIGIN') ||
    !mainActivity.includes('settings.setDomStorageEnabled(true)') ||
    /new EditText|EditText\s+/.test(mainActivity)) {
  throw new Error('Android must use build-time app configuration, persistent WebView storage and no customer server form.');
}

const backendPath = new URL('../demo-server/server.mjs', import.meta.url);
const backend = readFileSync(backendPath, 'utf8');
for (const required of ['scryptCallback', 'timingSafeEqual', 'derivePasswordHash', 'passwordMatches', 'normalizeUsername', "'/api/auth/signup'", "'/api/auth/login'"]) {
  if (!backend.includes(required)) throw new Error('App account flow is missing secure credential behavior: ' + required);
}
const seedPath = new URL('../demo-server/demo-database.json', import.meta.url);
if (!existsSync(backendPath) || !existsSync(seedPath)) {
  throw new Error('The app-owned JSON demo backend and sample database must be present.');
}
const database = JSON.parse(readFileSync(seedPath, 'utf8'));
if (database.schemaVersion !== 1 ||
    !Array.isArray(database.users) || database.users.length < 5 ||
    !Array.isArray(database.rooms) || database.rooms.length < 5 ||
    !Array.isArray(database.memberships) ||
    !database.users.every(user => user.sample === true) ||
    !database.rooms.every(room => room.isSeed === true)) {
  throw new Error('The demo database must contain clearly marked sample profiles, rooms and memberships.');
}

console.log('Hami Live frontend check: PASS (customer flow, JSON demo data, HamiClient-only media boundary).');
