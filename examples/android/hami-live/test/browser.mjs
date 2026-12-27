// For the end-to-end tests: Chromium over its DevTools protocol, and a complete
// Hami Live (media server, application server) on this computer. The browser is
// headless and silent, and its camera and microphone are simulated.
import { execFileSync, spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { findChrome } from '../../../../test/chrome-path.mjs';

const APP = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const running = new Set();
process.on('exit', () => { for (const child of running) child.kill('SIGKILL'); });

export const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

export async function until(check, what, timeout = 15000) {
  const end = Date.now() + timeout;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > end) throw new Error('waited in vain for: ' + what);
    await sleep(80);
  }
}

function start(command, args, options) {
  const child = spawn(command, args, options);
  running.add(child);
  child.gone = new Promise(resolve => child.on('exit', () => { running.delete(child); resolve(); }));
  child.stop = async (signal = 'SIGKILL') => { child.kill(signal); await child.gone; };
  return child;
}

async function freePort() {
  const server = net.createServer();
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  await new Promise(resolve => server.close(resolve));
  return port;
}

// HAMI_MEDIA_BINARY, or the media server of this repository, built once.
let binary = process.env.HAMI_MEDIA_BINARY || '';
export function mediaBinary() {
  if (binary) return binary;
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'hami-live-e2e-'));
  binary = path.join(folder, 'hami-media');
  execFileSync('go', ['build', '-o', binary, '.'], { cwd: path.join(APP, '../../..'), stdio: 'inherit' });
  process.on('exit', () => fs.rmSync(folder, { recursive: true, force: true }));
  return binary;
}

export async function hamiLive({ mediaArgs = [], env: more = {} } = {}) {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'hami-live-e2e-'));
  const [mediaPort, port] = [await freePort(), await freePort()];
  const file = name => path.join(folder, name);
  fs.writeFileSync(file('hmac.key'), randomBytes(32).toString('hex'), { mode: 0o600 });
  const env = {
    PATH: process.env.PATH, HOME: process.env.HOME, HAMI_ADMIN_KEY: randomBytes(32).toString('hex'), HAMI_SFU_HMAC_KEY_FILE: file('hmac.key'),
    HAMI_MEDIA_PUBLIC_URL: 'http://127.0.0.1:' + mediaPort, HAMI_MEDIA_BINARY: mediaBinary(), HAMI_LIVE_PORT: String(port), HAMI_LIVE_DATABASE_PATH: file('live.sqlite'), ...more
  };
  const service = { url: 'http://localhost:' + port, env, folder };
  const log = name => ['ignore', fs.openSync(file(name), 'a'), fs.openSync(file(name), 'a')];
  const answers = address => until(() => fetch(address).then(answer => answer.ok, () => false), address);
  service.startMedia = async () => {
    service.media = start(env.HAMI_MEDIA_BINARY, ['-mode', 'serve', '-serve-listen', '127.0.0.1:' + mediaPort, '-max-room-publishers=10', ...mediaArgs], { env, stdio: log('media.log') });
    await answers('http://127.0.0.1:' + mediaPort + '/health');
  };
  service.startApp = async () => {
    service.app = start(process.execPath, ['demo-server/server.mjs'], { cwd: APP, env, stdio: log('app.log') });
    await answers(service.url + '/api/config');
  };
  service.command = (...words) => execFileSync(process.execPath, ['demo-server/server.mjs', ...words], { cwd: APP, env }).toString();
  service.logs = () => ['media.log', 'app.log'].map(name => '--- ' + name + '\n' + fs.readFileSync(file(name), 'utf8').slice(-1500)).join('\n');
  service.stop = async () => {
    await Promise.all([service.media?.stop(), service.app?.stop()]);
    fs.rmSync(folder, { recursive: true, force: true });
  };
  service.command('init');
  await service.startMedia();
  await service.startApp();
  return service;
}

// What the tests need to know about connections, without a word in the product.
const WATCHER = `{
  const Original = RTCPeerConnection, peers = [], streams = [];
  window.RTCPeerConnection = function (...options) { const peer = new Original(...options); peers.push(peer); return peer; };
  window.RTCPeerConnection.prototype = Original.prototype;
  const open = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
  navigator.mediaDevices.getUserMedia = async options => { const stream = await open(options); streams.push(stream); return stream; };
  window.sourceVideoTrackIds = () => streams.flatMap(stream => stream.getVideoTracks().map(track => track.id));
  // Pictures that each tile has really shown, not only decoded.
  window.shown = () => [...document.querySelectorAll('.tile:not(.no-picture) video')].map(video => video.getVideoPlaybackQuality().totalVideoFrames);
  window.devicesOn = () => streams.flatMap(stream => stream.getTracks()).filter(track => track.readyState === 'live').length;
  window.media = async direction => {
    const all = { frames: 0, sound: 0, bytes: 0, width: 0, height: 0, codecs: [] };
    for (const peer of peers) {
      if (peer.connectionState === 'closed') continue;
      const report = await peer.getStats();
      report.forEach(entry => {
        if (entry.type !== direction + '-rtp') return;
        all.frames += entry.framesDecoded || entry.framesEncoded || 0;
        all.sound += entry.totalAudioEnergy || 0;
        all.bytes += entry.bytesReceived || entry.bytesSent || 0;
        if (entry.frameWidth) Object.assign(all, { width: entry.frameWidth, height: entry.frameHeight });
        const codec = report.get(entry.codecId)?.mimeType;
        if (codec) all.codecs.push(codec);
      });
    }
    return all;
  };
}`;

export async function chromium({ args = [] } = {}) {
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'hami-live-chromium-'));
  const child = start(findChrome(), ['--headless=new', '--mute-audio', '--no-first-run', '--use-fake-device-for-media-stream',
    '--disable-background-timer-throttling', '--disable-renderer-backgrounding', '--disable-backgrounding-occluded-windows',
    ...(process.env.CI ? ['--no-sandbox'] : []), ...args, '--user-data-dir=' + profile, '--remote-debugging-port=0', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  const address = await new Promise((resolve, reject) => {
    let text = '';
    child.stderr.on('data', chunk => { text += chunk; const found = /ws:\/\/\S+/.exec(text); if (found) resolve(found[0]); });
    child.gone.then(() => reject(new Error('Chromium did not start: ' + text.slice(-400))));
  });
  const socket = new WebSocket(address);
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  const waiting = new Map();
  const listeners = new Set();
  let last = 0;
  socket.onmessage = ({ data }) => {
    const message = JSON.parse(data);
    if (!message.id) return listeners.forEach(listener => listener(message));
    const { resolve, reject } = waiting.get(message.id);
    waiting.delete(message.id);
    if (message.error) reject(new Error(message.error.message));
    else resolve(message.result);
  };
  const call = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
    waiting.set(++last, { resolve, reject });
    socket.send(JSON.stringify({ id: last, method, params, sessionId }));
  });
  return {
    // A person with an own browser: own cookies, own storage.
    async person(origin, { devices = true } = {}) {
      const { browserContextId } = await call('Target.createBrowserContext');
      await call('Browser.grantPermissions', { origin, browserContextId, permissions: ['clipboardReadWrite', 'clipboardSanitizedWrite', ...(devices ? ['audioCapture', 'videoCapture'] : [])] });
      return { page: (address = '/', size) => openPage({ call, listeners }, browserContextId, origin + address, size) };
    },
    async stop() {
      socket.close();
      await child.stop();
      fs.rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    }
  };
}

async function openPage({ call, listeners }, browserContextId, address, { width = 390, height = 844, phone = true } = {}) {
  const { targetId } = await call('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await call('Target.attachToTarget', { targetId, flatten: true });
  const send = (method, params) => call(method, params, sessionId);
  const problems = [];
  listeners.add(({ sessionId: from, method, params }) => {
    if (from !== sessionId) return;
    if (method === 'Runtime.exceptionThrown') problems.push(params.exceptionDetails.exception?.description || params.exceptionDetails.text);
    if (method === 'Log.entryAdded' && params.entry.source === 'security') problems.push(params.entry.text);
  });
  for (const domain of ['Runtime', 'Page', 'Log']) await send(domain + '.enable');
  await send('Page.addScriptToEvaluateOnNewDocument', { source: WATCHER });
  await send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: phone });
  if (phone) await send('Emulation.setTouchEmulationEnabled', { enabled: true });

  const page = {
    problems,
    async run(expression) {
      const { result, exceptionDetails } = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true });
      if (exceptionDetails) throw new Error((exceptionDetails.exception?.description || exceptionDetails.text) + '\nin: ' + expression.slice(0, 200));
      return result.value;
    },
    // Waits until the expression is true, and answers its value.
    see: (expression, timeout) => until(() => page.run(expression).catch(() => null), expression, timeout),
    text: selector => page.run(`document.querySelector(${JSON.stringify(selector)})?.innerText || ''`),
    seeText: (selector, words, timeout) => page.see(`(document.querySelector(${JSON.stringify(selector)})?.innerText || '').includes(${JSON.stringify(words)})`, timeout),
    async goto(url) {
      await send('Page.navigate', { url: url.startsWith('/') ? new URL(url, address).href : url });
      await page.see(`document.readyState === 'complete' && location.href !== 'about:blank'`);
    },
    // Presses what a person would press: a visible, enabled control with this name.
    async press(name, within = 'body') {
      const point = await page.see(`(() => {
        const controls = [...document.querySelectorAll(${JSON.stringify(within + ' button, ' + within + ' a')})].filter(entry => entry.offsetParent !== null && !entry.disabled);
        const label = entry => (entry.getAttribute('aria-label') || entry.innerText).trim();
        const control = controls.find(entry => label(entry) === ${JSON.stringify(name)}) || controls.find(entry => label(entry).startsWith(${JSON.stringify(name)})) || controls.find(entry => label(entry).includes(${JSON.stringify(name)}));
        if (!control) return null;
        control.scrollIntoView({ block: 'center', behavior: 'instant' });
        const box = control.getBoundingClientRect();
        const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
        return control.contains(document.elementFromPoint(x, y)) && { x, y };
      })()`, 8000).catch(async () => {
        if (process.env.E2E_SCREENSHOT) await page.screenshot(process.env.E2E_SCREENSHOT);
        throw new Error('cannot press “' + name + '” in ' + within + '; there is: ' + (await page.text(within)).slice(0, 300));
      });
      for (const type of ['mousePressed', 'mouseReleased']) await send('Input.dispatchMouseEvent', { type, ...point, button: 'left', clickCount: 1 });
    },
    async write(selector, text) {
      await page.see(`(() => { const field = document.querySelector(${JSON.stringify(selector)}); field?.focus(); field?.select?.(); return document.activeElement === field; })()`);
      await send('Input.insertText', { text });
    },
    // The field with this label.
    async fill(label, text) {
      await page.see(`(() => { const field = [...document.querySelectorAll('.field')].find(entry => entry.querySelector('.field-label').innerText === ${JSON.stringify(label)})?.querySelector('input, textarea'); field?.focus(); field?.select?.(); return Boolean(field) && document.activeElement === field; })()`);
      await send('Input.insertText', { text });
    },
    choose: (label, value) => page.run(`(() => { const field = [...document.querySelectorAll('.field')].find(entry => entry.querySelector('.field-label').innerText === ${JSON.stringify(label)}).querySelector('select'); field.value = ${JSON.stringify(value)}; field.dispatchEvent(new Event('change')); })()`),
    async enter() {
      for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: type === 'keyDown' ? '\r' : undefined });
    },
    media: direction => page.run(`media('${direction}')`),
    // Are new pictures on the screen, in every tile, and is new sound arriving?
    async plays(timeout = 15000) {
      const look = async () => ({ ...await page.media('inbound'), shown: await page.run('shown()') });
      const end = Date.now() + timeout;
      let before = await look();
      for (;;) {
        await sleep(400);
        const now = await look();
        const moves = now.shown.length > 0 && now.shown.length === before.shown.length && now.shown.every((count, index) => count > before.shown[index]);
        if (moves && now.frames > before.frames && now.sound > before.sound) return now;
        if (Date.now() > end) throw new Error('nothing is playing: ' + JSON.stringify(now) + ' ' + await page.text('.veil'));
        // A new connection, or a new tile, counts from zero.
        if (now.frames < before.frames || now.shown.length !== before.shown.length || now.shown.some((count, index) => count < before.shown[index])) before = now;
      }
    },
    async screenshot(file) {
      fs.writeFileSync(file, Buffer.from((await send('Page.captureScreenshot', { format: 'png' })).data, 'base64'));
    },
    send,
    close: () => call('Target.closeTarget', { targetId })
  };
  await page.goto(address);
  return page;
}
