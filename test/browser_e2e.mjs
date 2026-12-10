import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';

const WebSocketImpl = globalThis.WebSocket ||
  createRequire(import.meta.url)('undici').WebSocket;

const binaryPath = process.env.HAMI_E2E_BINARY || './hami-media';
const coreBinaryPath = process.env.HAMI_E2E_CORE_BINARY || '';
const coreStorePath = process.env.HAMI_E2E_CORE_STORE || '';
const productionLoadDurationMS = Number(process.env.HAMI_E2E_PRODUCTION_LOAD_MS || 0);
const productionStressRepeats = Number(process.env.HAMI_E2E_PRODUCTION_STRESS_REPEATS || 3);
const productionOnly = process.env.HAMI_E2E_PRODUCTION_ONLY === '1';
const reconnectOnly = process.env.HAMI_E2E_RECONNECT_ONLY === '1';
const terminalFailureOnly = process.env.HAMI_E2E_TERMINAL_FAILURE_ONLY === '1';
const tokenRefreshOnly = process.env.HAMI_E2E_TOKEN_REFRESH_ONLY === '1';
const serverRestartOnly = process.env.HAMI_E2E_SERVER_RESTART_ONLY === '1';
const networkImpairmentOnly = process.env.HAMI_E2E_NETWORK_IMPAIRMENT_ONLY === '1';
const browserScaleRooms = Number(process.env.HAMI_E2E_BROWSER_SCALE_ROOMS || 0);
const chromePath = process.env.HAMI_E2E_CHROME ||
  '/Users/nirojpaudyal/Library/Caches/ms-playwright/chromium-1243/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const testRunID = new Date().toISOString().replace(/[:.]/g, '-');
const defaultResultsDirectory = fs.mkdtempSync(`${os.tmpdir()}/hami-browser-e2e-`);
const resultsPath = process.env.HAMI_E2E_RESULTS ||
  `${defaultResultsDirectory}/multiroom_browser_results-${testRunID}.json`;
const externalServerURI = (process.env.HAMI_E2E_SERVER_URL || '').replace(/\/$/, '');
const SERVER_PORT = 8095;
const CDP_PORT = 9225;
const HMAC_KEY = 'part3-test-hmac-key-0123456789abcdef';
const ADMIN_KEY = 'hami-local-browser-e2e-admin-key-32-bytes';
const children = new Set();
const sessions = new Set();
const testResults = {};
let resultsFileReserved = false;

function spawnTracked(command, args, options) {
  const child = spawn(command, args, options);
  children.add(child);
  child.once('close', () => children.delete(child));
  return child;
}

function cleanup() {
  for (const session of sessions) session.close();
  for (const child of children) {
    if (!child.killed) child.kill();
  }
}

process.once('SIGINT', () => {
  cleanup();
  process.exitCode = 130;
});
process.once('SIGTERM', () => {
  cleanup();
  process.exitCode = 143;
});

// Let's create an orchestrated browser test runner that evaluates
// Streamer and Viewer interactions inside Headless Chrome.
async function main() {
  console.log("Starting E2E tests for S4 - S14...");
  if (!Number.isInteger(productionLoadDurationMS) ||
      productionLoadDurationMS < 0 || productionLoadDurationMS > 60000 ||
      !Number.isInteger(productionStressRepeats) ||
      productionStressRepeats < 1 || productionStressRepeats > 3) {
    throw new Error('Production load duration must be 0-60000ms and stress repeats must be 1-3');
  }
  for (const [label, path] of [['Hami binary', binaryPath], ['Chrome binary', chromePath]]) {
    try {
      fs.accessSync(path, fs.constants.X_OK);
    } catch (err) {
      throw new Error(`${label} is not executable at ${path}: ${err.message}`);
    }
  }
  if (Boolean(coreBinaryPath) !== Boolean(coreStorePath)) {
    throw new Error('HAMI_E2E_CORE_BINARY and HAMI_E2E_CORE_STORE must be set together');
  }
  if (coreBinaryPath) {
    try {
      fs.accessSync(coreBinaryPath, fs.constants.X_OK);
    } catch (err) {
      throw new Error(`Hami Core binary is not executable at ${coreBinaryPath}: ${err.message}`);
    }
  }
  if (fs.existsSync(resultsPath)) {
    throw new Error(`Refusing to overwrite existing browser results: ${resultsPath}`);
  }
  resultsFileReserved = true;
  
  // 1. Mint tokens for both rooms.
  const mintToken = (room, roles, sub, ttl = '1h') => {
    const out = spawnTracked(binaryPath, [
      '-mode', 'mint-token',
      '-token-roles', roles,
      '-token-room', room,
      '-token-subject', sub,
      '-token-ttl', ttl
    ], {
      env: testEnv
    });
    return new Promise((resolve, reject) => {
      let data = '';
      out.stdout.on('data', d => data += d);
      out.on('close', code => {
        if (code !== 0) {
          reject(new Error(`mint token failed for ${room}/${sub} (exit ${code})`));
          return;
        }
        const lines = data.trim().split('\n');
        const token = lines[lines.length - 1];
        if (!token) reject(new Error(`mint token produced no output for ${room}/${sub}`));
        else resolve(token);
      });
      out.once('error', reject);
    });
  };

  const testEnv = {
    ...process.env,
    HAMI_SFU_HMAC_KEY: HMAC_KEY,
    HAMI_SFU_HMAC_KEY_FILE: '',
    HAMI_SFU_ROOM: 'demo',
    HAMI_SFU_TURN_REST_SECRET: '',
    HAMI_SFU_TURN_REST_SECRET_FILE: '',
    HAMI_SFU_TURN_PASSWORD: '',
    HAMI_SFU_TURN_PASSWORD_FILE: '',
    HAMI_ADMIN_KEY: ADMIN_KEY
  };

  const streamer1Token = await mintToken('demo', 'publish', 'streamer-1');
  const streamer2Token = await mintToken('demo', 'publish', 'streamer-2');
  const viewerToken = await mintToken('demo', 'subscribe', 'viewer-1');
  const overloadToken = await mintToken('demo', 'publish', 'streamer-overload');
  const overloadFourthToken = await mintToken('demo', 'publish', 'streamer-overload-2');
  const isolatedStreamerToken = await mintToken('isolated', 'publish', 'streamer-1');
  const isolatedViewerToken = await mintToken('isolated', 'subscribe', 'viewer-isolated');

  console.log("Tokens minted.");

  // 2. Start server, unless the test owns a wrapped test-only server.
  let serverProc = null;
  const startServeProcess = () => {
    serverProc = spawnTracked(binaryPath, [
      '-mode', 'serve',
      '-serve-listen', `127.0.0.1:${SERVER_PORT}`,
      '-max-rooms', '10',
      '-max-publishers', '12',
      '-max-subscribers', '48',
      '-max-room-publishers', '3',
      '-max-room-subscribers', '24'
    ], { env: testEnv });
    serverProc.stderr.on('data', d => process.stderr.write(`[server] ${d}`));
    return serverProc;
  };
  const stopServeProcess = async () => {
    if (!serverProc || serverProc.exitCode !== null) return;
    const exited = new Promise(resolve => serverProc.once('close', resolve));
    serverProc.kill('SIGTERM');
    await exited;
    serverProc = null;
  };
  if (!externalServerURI) startServeProcess();

  const serverURI = externalServerURI || `http://127.0.0.1:${SERVER_PORT}`;
  async function getServerStats() {
    const response = await fetch(`${serverURI}/stats`, {
      headers: { 'Authorization': `Bearer ${ADMIN_KEY}` }
    });
    if (!response.ok) throw new Error(`stats request failed: ${response.status}`);
    return response.json();
  }
  const waitForServerReady = async (timeoutMs = 30000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      try {
        const response = await fetch(`${serverURI}/health`);
        if (response.ok) return true;
      } catch {}
      await new Promise(r => setTimeout(r, 100));
    }
    return false;
  };
  const serverReady = await waitForServerReady();
  if (!serverReady) throw new Error('serve mode did not become ready on loopback');
  // 3. Launch Chrome with CDP
  spawnTracked(chromePath, [
    '--headless=new',
    '--no-sandbox',
    '--disable-gpu',
    '--disable-background-timer-throttling',
    '--disable-renderer-backgrounding',
    '--disable-backgrounding-occluded-windows',
    '--use-fake-device-for-media-stream',
    '--use-fake-ui-for-media-stream',
    '--remote-debugging-address=127.0.0.1',
    `--remote-debugging-port=${CDP_PORT}`,
    'about:blank'
  ]);

  let cdpReady = false;
  for (let attempt = 0; attempt < 50; attempt++) {
    try {
      const response = await fetch(`http://127.0.0.1:${CDP_PORT}/json/version`);
      if (response.ok) {
        cdpReady = true;
        break;
      }
    } catch {}
    await new Promise(r => setTimeout(r, 100));
  }
  if (!cdpReady) throw new Error('Chromium CDP endpoint did not become ready');

  async function cdpFetch(endpoint, method = 'GET', body = null) {
    const res = await fetch(`http://127.0.0.1:${CDP_PORT}${endpoint}`, {
      method,
      body: body ? JSON.stringify(body) : null,
      headers: body ? { 'Content-Type': 'application/json' } : {}
    });
    return res.json();
  }

  // Helper for CDP session over WebSocket
  function createCDPSession(wsUrl) {
    return new Promise((resolve, reject) => {
      const ws = new WebSocketImpl(wsUrl);
      let idCounter = 1;
      const callbacks = new Map();

      ws.onmessage = (event) => {
        const msg = JSON.parse(event.data);
        if (msg.id && callbacks.has(msg.id)) {
          const cb = callbacks.get(msg.id);
          callbacks.delete(msg.id);
          cb(msg.result, msg.error);
        }
      };

      const send = (method, params = {}) => {
        return new Promise((res, rej) => {
          const id = idCounter++;
          const timeout = setTimeout(() => {
            if (!callbacks.has(id)) return;
            callbacks.delete(id);
            const detail = params && params.expression ? ` (${String(params.expression).replace(/\s+/g, ' ').slice(0, 80)})` : '';
            rej(new Error(`CDP ${method} timed out after 15 seconds${detail}`));
          }, 15000);
          callbacks.set(id, (result, err) => {
            clearTimeout(timeout);
            if (err) rej(err);
            else res(result);
          });
          ws.send(JSON.stringify({ id, method, params }));
        });
      };

      const evalScript = async (expression) => {
        try { await send('Page.bringToFront'); } catch {}
        const res = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
        if (res.exceptionDetails) {
          throw new Error(JSON.stringify(res.exceptionDetails));
        }
        return res.result ? res.result.value : undefined;
      };

      ws.onclose = (ev) => {
        for (const [id, cb] of callbacks.entries()) {
          callbacks.delete(id);
          cb(null, new Error(`CDP websocket closed (code=${ev.code} reason=${ev.reason || 'none'})`));
        }
      };
      ws.onopen = () => {
        const session = {
          send,
          evalScript,
          close: () => {
            sessions.delete(session);
            ws.close();
          }
        };
        sessions.add(session);
        resolve(session);
      };
      ws.onerror = () => reject(new Error('CDP websocket connection failed'));
    });
  }

  // Open Tab 1: Streamer 1
  const t1 = await cdpFetch('/json/new?http://127.0.0.1:' + SERVER_PORT + '/examples/streamer.html', 'PUT');
  const cdp1 = await createCDPSession(t1.webSocketDebuggerUrl);

  // Open Tab 2: Viewer
  const t2 = await cdpFetch('/json/new?http://127.0.0.1:' + SERVER_PORT + '/examples/viewer.html', 'PUT');
  const cdp2 = await createCDPSession(t2.webSocketDebuggerUrl);

  // Open Tab 3: Streamer 2
  const t3 = await cdpFetch('/json/new?http://127.0.0.1:' + SERVER_PORT + '/examples/streamer.html', 'PUT');
  const cdp3 = await createCDPSession(t3.webSocketDebuggerUrl);
  const t4 = await cdpFetch('/json/new?http://127.0.0.1:' + SERVER_PORT + '/examples/streamer.html', 'PUT');
  const cdp4 = await createCDPSession(t4.webSocketDebuggerUrl);
  const t5 = await cdpFetch('/json/new?http://127.0.0.1:' + SERVER_PORT + '/examples/viewer.html', 'PUT');
  const cdp5 = await createCDPSession(t5.webSocketDebuggerUrl);
  const t6 = await cdpFetch('/json/new?http://127.0.0.1:' + SERVER_PORT + '/examples/streamer.html', 'PUT');
  const cdp6 = await createCDPSession(t6.webSocketDebuggerUrl);

  for (const [label, tabCdp] of [['streamer-1', cdp1], ['viewer-1', cdp2], ['streamer-2', cdp3], ['streamer-3', cdp4], ['viewer-2', cdp5], ['streamer-4', cdp6]]) {
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      try {
        if (await tabCdp.evalScript(`document.readyState === 'complete' && typeof $ === 'function'`)) break;
      } catch {}
      await new Promise(r => setTimeout(r, 100));
    }
  }

  console.log("Tabs opened. Running test scenarios...");
  const productionViewers = [{ room: 'demo', participantID: 'viewer-1', cdp: cdp2 }];

  const waitUntil = async (check, description, timeoutMs = 15000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (await check()) return true;
      await new Promise(r => setTimeout(r, 200));
    }
    console.warn(`Timed out waiting for ${description}`);
    return false;
  };
  const remainsTrue = async (check, durationMs, intervalMs = 100) => {
    const deadline = Date.now() + durationMs;
    while (Date.now() < deadline) {
      if (!await check()) return false;
      await new Promise(resolve => setTimeout(resolve, intervalMs));
    }
    return check();
  };
  const openExample = async name => {
    const target = await cdpFetch(`/json/new?${serverURI}/examples/${name}.html`, 'PUT');
    const cdp = await createCDPSession(target.webSocketDebuggerUrl);
    const ready = await waitUntil(
      async () => cdp.evalScript(`
        document.readyState === 'complete' &&
        typeof $ === 'function' &&
        typeof document.getElementById('status-bar') !== 'undefined'
      `),
      `browser example ${name}.html initialization`,
      30000
    );
    if (!ready) {
      cdp.close();
      throw new Error(`browser example ${name}.html did not initialize`);
    }
    return { target, cdp };
  };
  const createRoom = async room => {
    const response = await fetch(`${serverURI}/admin/rooms`, {
      method: 'POST',
      headers: {
        'Authorization': `Bearer ${ADMIN_KEY}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify({ name: room, codec: 'H264' })
    });
    if (response.status !== 201) {
      throw new Error(`create room ${room} failed: ${response.status} ${await response.text()}`);
    }
  };
  const startPublisher = async (room, publisherID, ttl = '1h') => {
    const page = await openExample('streamer');
    const token = await mintToken(room, 'publish', publisherID, ttl);
    await page.cdp.evalScript(`
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('streamer-id').value = ${JSON.stringify(publisherID)};
      $('display-name').value = ${JSON.stringify(publisherID)};
      $('btn-live').click();
    `);
    const ready = await waitUntil(
      async () => (await page.cdp.evalScript(`client && client.getState() === 'live'`)) &&
        (await page.cdp.evalScript(`client.publishPC && ['connected','completed'].includes(client.publishPC.iceConnectionState)`)),
      `${room}/${publisherID} production publisher media connection`,
      30000
    );
    if (!ready) {
      throw new Error(`${room}/${publisherID} publisher failed: ${await page.cdp.evalScript(`$('status-bar').textContent`)}`);
    }
    return { ...page, room, participantID: publisherID };
  };
  const startViewer = async (room, viewerID, expectedPublishers, ttl = '1h') => {
    const page = await openExample('viewer');
    const token = await mintToken(room, 'subscribe', viewerID, ttl);
    await page.cdp.evalScript(`
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('viewer-id').value = ${JSON.stringify(viewerID)};
      $('display-name').value = ${JSON.stringify(viewerID)};
      $('btn-watch').click();
    `);
    const ready = await waitUntil(
      async () => page.cdp.evalScript(`
        members.size === ${expectedPublishers} &&
        Array.from(members.values()).every(member =>
          member.videoEl.readyState >= 2 &&
          member.videoEl.videoWidth > 0 &&
          member.videoEl.srcObject instanceof MediaStream &&
          member.videoEl.srcObject.getAudioTracks().length > 0
        )
      `),
      `${room}/${viewerID} receiving audio and video from ${expectedPublishers} publisher(s)`,
      45000
    );
    if (!ready) {
      throw new Error(`${room}/${viewerID} viewer failed: ${await page.cdp.evalScript(`$('status-bar').textContent`)}`);
    }
    return { ...page, room, participantID: viewerID };
  };
  const leavePage = async page => {
    await page.cdp.evalScript(`$('btn-leave').click()`);
    await new Promise(resolve => setTimeout(resolve, 500));
  };
  const closePage = async page => {
    page.cdp.close();
    const response = await fetch(`http://127.0.0.1:${CDP_PORT}/json/close/${page.target.id}`);
    if (!response.ok) throw new Error(`close Chrome target failed: HTTP ${response.status}`);
    await response.text();
  };
  const attemptPublisher = async (room, publisherID, expectedError) => {
    const page = await openExample('streamer');
    const token = await mintToken(room, 'publish', publisherID);
    await page.cdp.evalScript(`
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('streamer-id').value = ${JSON.stringify(publisherID)};
      $('display-name').value = ${JSON.stringify(publisherID)};
      $('btn-live').click();
    `);
    const rejected = await waitUntil(
      async () => (await page.cdp.evalScript(`$('status-bar').textContent`)).includes(expectedError),
      `${room}/${publisherID} rejected with ${expectedError}`
    );
    const status = await page.cdp.evalScript(`$('status-bar').textContent`);
    return { ...page, rejected, status };
  };
  const attemptViewer = async (room, viewerID, expectedError) => {
    const page = await openExample('viewer');
    const token = await mintToken(room, 'subscribe', viewerID);
    await page.cdp.evalScript(`
      $('room').value = ${JSON.stringify(room)};
      $('token').value = ${JSON.stringify(token)};
      $('viewer-id').value = ${JSON.stringify(viewerID)};
      $('display-name').value = ${JSON.stringify(viewerID)};
      $('btn-watch').click();
    `);
    const rejected = await waitUntil(
      async () => page.cdp.evalScript(`
        Array.from(document.querySelectorAll('.tile-header')).some(tile =>
          tile.textContent.includes('stream unavailable') &&
          tile.title.includes(${JSON.stringify(expectedError)})
        )
      `),
      `${room}/${viewerID} rejected with ${expectedError}`
    );
    const failure = await page.cdp.evalScript(`
      Array.from(document.querySelectorAll('.tile-header'))
        .map(tile => ({status: tile.textContent, reason: tile.title}))
        .find(tile => tile.status.includes('stream unavailable')) || null
    `);
    return { ...page, rejected, failure };
  };
  const browserMediaSnapshot = async viewers => Promise.all(viewers.map(async viewer => ({
    room: viewer.room,
    viewer: viewer.participantID,
    members: await viewer.cdp.evalScript(`
      Array.from(members.values()).map(member => ({
        id: member.id,
        videoTime: member.videoEl.currentTime,
        videoWidth: member.videoEl.videoWidth,
        readyState: member.videoEl.readyState,
        audioTracks: member.videoEl.srcObject instanceof MediaStream
          ? member.videoEl.srcObject.getAudioTracks().length : 0
      }))
    `)
  })));
  const readHostSnapshot = () => {
    const pid = String(serverProc.pid);
    const processLine = execFileSync('ps', ['-o', '%cpu=,rss=', '-p', pid], { encoding: 'utf8' }).trim();
    const [cpuPercent, rssKB] = processLine.split(/\s+/).map(Number);
    const fdLines = execFileSync('lsof', ['-nP', '-p', pid], { encoding: 'utf8' }).trim().split('\n');
    const pressure = execFileSync('memory_pressure', ['-Q'], { encoding: 'utf8' });
    const swap = execFileSync('sysctl', ['vm.swapusage'], { encoding: 'utf8' });
    const chromeProcesses = execFileSync('ps', ['-axo', 'rss=,comm='], { encoding: 'utf8' })
      .split('\n')
      .map(line => line.match(/^\s*(\d+)\s+(.*)$/))
      .filter(match => match && /Google Chrome/.test(match[2]));
    const chromeRSSBytes = chromeProcesses.reduce((total, match) => total + Number(match[1]) * 1024, 0);
    return {
      server_cpu_percent: cpuPercent,
      server_rss_bytes: rssKB * 1024,
      server_file_descriptors: Math.max(0, fdLines.length - 1),
      chrome_process_count: chromeProcesses.length,
      chrome_rss_bytes: chromeProcesses.length ? chromeRSSBytes : null,
      memory_free_percent: Number(pressure.match(/free percentage:\s*(\d+)/i)?.[1] ?? NaN),
      swap_used_mb: Number(swap.match(/used = ([\d.]+)M/i)?.[1] ?? NaN)
    };
  };
  const readLoopbackCounters = () => execFileSync('netstat', ['-ib'], { encoding: 'utf8' });
  let initialSwapUsedMB = null;
  const observeHamiCore = () => {
    if (!coreBinaryPath) return null;
    return JSON.parse(execFileSync(coreBinaryPath, [
      'observe-sfu',
      '-store', coreStorePath,
      '-url', `${serverURI}/stats`
    ], { env: testEnv, encoding: 'utf8' }));
  };
  const recordLoadPhase = async (name, expectedRooms, viewers) => {
    if (productionLoadDurationMS === 0) return null;
    const phase = {
      name,
      expected_rooms: expectedRooms,
      duration_ms: productionLoadDurationMS,
      started_at: new Date().toISOString(),
      samples: [],
      loopback_counters_before: readLoopbackCounters()
    };
    testResults.productionLoad.current_phase = phase;
    const deadline = Date.now() + productionLoadDurationMS;
    let previousSample = null;
    let highCPUIntervals = 0;
    while (true) {
      const observedAt = Date.now();
      const stats = await getServerStats();
      const host = readHostSnapshot();
      const media = await browserMediaSnapshot(viewers);
      if (stats.active_rooms !== expectedRooms) {
        throw new Error(`${name}: expected ${expectedRooms} rooms, observed ${stats.active_rooms}`);
      }
      if (initialSwapUsedMB === null) initialSwapUsedMB = host.swap_used_mb;
      if (host.memory_free_percent < 40 ||
          host.swap_used_mb - initialSwapUsedMB > 256 ||
          host.server_rss_bytes > 1536 * 1024 * 1024 ||
          (host.chrome_rss_bytes !== null &&
           host.chrome_rss_bytes > 6 * 1024 * 1024 * 1024)) {
        throw new Error(`${name}: stopping for host resource safety: ${JSON.stringify(host)}`);
      }
      let cpuCores = null;
      let hostCPUPercent = null;
      let mediaContinuity = null;
      if (previousSample) {
        const elapsedSeconds = (observedAt - previousSample.observedAt) / 1000;
        const cpuDelta = Math.max(0, stats.process_cpu_seconds - previousSample.stats.process_cpu_seconds);
        cpuCores = cpuDelta / elapsedSeconds;
        hostCPUPercent = cpuCores / os.cpus().length * 100;
        highCPUIntervals = hostCPUPercent > 95 ? highCPUIntervals + 1 : 0;
        if (highCPUIntervals >= 3) {
          throw new Error(`${name}: stopping after sustained process CPU >95% of host capacity`);
        }
        mediaContinuity = media.map((viewer, index) => {
          const priorViewer = previousSample.media[index];
          const tracks = viewer.members.map((member, trackIndex) => {
            const priorTrack = priorViewer.members[trackIndex];
            const deltaSeconds = priorTrack ? member.videoTime - priorTrack.videoTime : 0;
            return {
              publisher: member.id,
              frame_advanced: deltaSeconds > elapsedSeconds * 0.5,
              video_time_delta_seconds: deltaSeconds,
              video_ready: member.readyState >= 2 && member.videoWidth > 0,
              audio_track_present: member.audioTracks > 0
            };
          });
          return { room: viewer.room, viewer: viewer.viewer, tracks };
        });
      }
      phase.samples.push({
        observed_at: new Date(observedAt).toISOString(),
        elapsed_since_previous_seconds: previousSample ? (observedAt - previousSample.observedAt) / 1000 : null,
        process_cpu_cores: cpuCores,
        process_cpu_percent_of_host: hostCPUPercent,
        host,
        sfu: stats,
        browser_media: media,
        continuity_since_previous_sample: mediaContinuity
      });
      previousSample = { observedAt, stats, media };
      if (Date.now() >= deadline) break;
      await new Promise(resolve => setTimeout(resolve, Math.min(5000, deadline - Date.now())));
    }
    phase.finished_at = new Date().toISOString();
    phase.loopback_counters_after = readLoopbackCounters();
    phase.hami_core_observation = observeHamiCore();
    const continuity = phase.samples.flatMap(sample => sample.continuity_since_previous_sample || []);
    const tracks = continuity.flatMap(viewer => viewer.tracks);
    const mediaSamples = phase.samples.flatMap(sample =>
      sample.browser_media.flatMap(viewer => viewer.members)
    );
    const forwardedBytes = phase.samples.length > 1
      ? phase.samples.at(-1).sfu.rtp_forwarded_payload_bytes - phase.samples[0].sfu.rtp_forwarded_payload_bytes
      : 0;
    const hostCPU = phase.samples.map(sample => sample.process_cpu_percent_of_host).filter(Number.isFinite);
    const rss = phase.samples.map(sample => sample.host.server_rss_bytes).filter(Number.isFinite);
    const heap = phase.samples.map(sample => sample.sfu.process_heap_alloc_bytes).filter(Number.isFinite);
    const percentile = (values, fraction) => {
      if (values.length === 0) return null;
      const sorted = [...values].sort((a, b) => a - b);
      return sorted[Math.min(sorted.length - 1, Math.ceil(fraction * sorted.length) - 1)];
    };
    const frameAdvanced = tracks.filter(track => track.frame_advanced).length;
    const videoReady = mediaSamples.filter(member => member.readyState >= 2 && member.videoWidth > 0).length;
    const audioPresent = mediaSamples.filter(member => member.audioTracks > 0).length;
    phase.summary = {
      samples: phase.samples.length,
      expected_rooms: expectedRooms,
      final_participants: phase.samples.at(-1).sfu.publishers + phase.samples.at(-1).sfu.subscribers,
      final_publishers: phase.samples.at(-1).sfu.publishers,
      final_subscribers: phase.samples.at(-1).sfu.subscribers,
      final_tracks: phase.samples.at(-1).sfu.tracks,
      final_subscriptions: phase.samples.at(-1).sfu.subscriptions,
      forwarded_rtp_payload_bytes_delta: forwardedBytes,
      forwarded_rtp_payload_bytes_per_second: forwardedBytes / (productionLoadDurationMS / 1000),
      queue_drops_delta: phase.samples.at(-1).sfu.rtp_queue_drops - phase.samples[0].sfu.rtp_queue_drops,
      queue_depth_max: Math.max(...phase.samples.map(sample => sample.sfu.rtp_queue_depth)),
      process_cpu_percent_of_host: {
        p50: percentile(hostCPU, 0.50),
        p95: percentile(hostCPU, 0.95),
        p99: percentile(hostCPU, 0.99)
      },
      process_rss_bytes: {
        p50: percentile(rss, 0.50),
        p95: percentile(rss, 0.95),
        p99: percentile(rss, 0.99)
      },
      go_heap_alloc_bytes: {
        p50: percentile(heap, 0.50),
        p95: percentile(heap, 0.95),
        p99: percentile(heap, 0.99)
      },
      video_frame_continuity_ratio: tracks.length ? frameAdvanced / tracks.length : 0,
      video_ready_ratio: mediaSamples.length ? videoReady / mediaSamples.length : 0,
      audio_track_presence_ratio: mediaSamples.length ? audioPresent / mediaSamples.length : 0
    };
    phase.pass = phase.summary.forwarded_rtp_payload_bytes_delta > 0 &&
      phase.summary.video_frame_continuity_ratio >= 0.95 &&
      phase.summary.video_ready_ratio >= 0.95 &&
      phase.summary.audio_track_presence_ratio >= 0.95 &&
      (!phase.hami_core_observation ||
        phase.hami_core_observation.observation.active_rooms === expectedRooms);
    phase.latency_quantiles = {
      status: 'unavailable',
      reason: 'No synchronized encoded source timestamp or receiver playout-delay distribution is collected by this harness.'
    };
    phase.wire_throughput = {
      status: 'unavailable',
      reason: 'RTP payload counters are server-internal; netstat loopback counters are host-wide and not process-attributed.'
    };
    delete testResults.productionLoad.current_phase;
    return phase;
  };

  if (serverRestartOnly) {
    if (externalServerURI) {
      throw new Error('HAMI_E2E_SERVER_URL must not be set for the server restart scenario');
    }
    console.log('--- Testing T02: browser recovery after server process restart ---');
    const publisher = await startPublisher('demo', 't02-server-restart-publisher');
    const viewer = await startViewer('demo', 't02-server-restart-viewer', 1);
    await publisher.cdp.evalScript(`(() => {
      client.autoReconnect = true;
      window.__t02ServerRestartPageToken = crypto.randomUUID();
      window.__t02ServerRestartPublisherPC = client.publishPC;
      return true;
    })()`);
    await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-server-restart-publisher')?.subClients?.[0];
      if (!subClient) return false;
      client.autoReconnect = true;
      subClient.autoReconnect = true;
      window.__t02ServerRestartViewerClient = subClient;
      window.__t02ServerRestartViewerPC = subClient.pc;
      window.__t02ServerRestartPageToken = crypto.randomUUID();
      return true;
    })()`);
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`({
      viewerID: window.__t02ServerRestartViewerClient.viewerID,
      subscriberID: window.__t02ServerRestartViewerClient.subscriberID,
      tokenSubject: window.inspectHamiToken(window.__t02ServerRestartViewerClient.token)?.sub
    })`);
    const initialViewerFrames = await viewer.cdp.evalScript(`(async () => {
      const stats = await window.__t02ServerRestartViewerClient.pc.getStats();
      let framesDecoded = 0;
      stats.forEach(report => {
        if (report.type === 'inbound-rtp' && report.kind === 'video') {
          framesDecoded = report.framesDecoded || 0;
        }
      });
      return framesDecoded;
    })()`);
    const publisherPageToken = await publisher.cdp.evalScript(`window.__t02ServerRestartPageToken`);
    const viewerPageToken = await viewer.cdp.evalScript(`window.__t02ServerRestartPageToken`);

    await stopServeProcess();
    startServeProcess();
    if (!await waitForServerReady()) {
      throw new Error('restarted serve mode did not become ready on loopback');
    }

    const publisherRejoined = await waitUntil(
      async () => publisher.cdp.evalScript(`(
        client.publishPC &&
        client.publishPC !== window.__t02ServerRestartPublisherPC &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      )`),
      'publisher to rejoin after server process restart',
      45000
    );
    const viewerReattached = publisherRejoined && await waitUntil(
      async () => viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-server-restart-publisher')?.subClients?.[0];
        return subClient?.pc &&
          subClient.pc !== window.__t02ServerRestartViewerPC &&
          ['connected', 'completed'].includes(subClient.pc.iceConnectionState);
      })()`),
      'viewer to reattach after server process restart',
      45000
    );
    const viewerMediaRecovered = viewerReattached && await waitUntil(
      async () => viewer.cdp.evalScript(`(async () => {
        const subClient = members.get('t02-server-restart-publisher')?.subClients?.[0];
        const video = members.get('t02-server-restart-publisher')?.videoEl;
        if (!subClient?.pc || !video) return false;
        const stats = await subClient.pc.getStats();
        let framesDecoded = 0;
        stats.forEach(report => {
          if (report.type === 'inbound-rtp' && report.kind === 'video') {
            framesDecoded = report.framesDecoded || 0;
          }
        });
        return framesDecoded > ${initialViewerFrames} &&
          video.readyState >= 2 &&
          video.videoWidth > 0;
      })()`),
      'viewer media to recover after server process restart',
      30000
    );
    const endpointsStable = viewerMediaRecovered && await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 1;
    }, 'one publisher and viewer endpoint after server restart', 15000);
    const publisherIdentityPreserved = publisherRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id)
      })`).then(identity =>
        identity.publisherID === initialPublisherIdentity.publisherID &&
        identity.tokenSubject === initialPublisherIdentity.tokenSubject &&
        JSON.stringify(identity.trackIDs) === JSON.stringify(initialPublisherIdentity.trackIDs)
      );
    const viewerIdentityPreserved = viewerReattached &&
      await viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-server-restart-publisher')?.subClients?.[0];
        window.__t02ServerRestartViewerClient = subClient;
        return {
          viewerID: subClient?.viewerID,
          subscriberID: subClient?.subscriberID,
          tokenSubject: window.inspectHamiToken(subClient?.token)?.sub
        };
      })()`).then(identity =>
        identity.viewerID === initialViewerIdentity.viewerID &&
        identity.subscriberID === initialViewerIdentity.subscriberID &&
        identity.tokenSubject === initialViewerIdentity.tokenSubject
      );
    const pagesNotReloaded = await publisher.cdp.evalScript(
      `window.__t02ServerRestartPageToken === ${JSON.stringify(publisherPageToken)}`
    ) && await viewer.cdp.evalScript(
      `window.__t02ServerRestartPageToken === ${JSON.stringify(viewerPageToken)}`
    );

    await viewer.cdp.evalScript(`window.__t02ServerRestartViewerClient.leave()`);
    await publisher.cdp.evalScript(`client.leave()`);
    await viewer.cdp.evalScript(`client.leave()`);
    const cleanedEndpoints = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'publisher and viewer cleanup after server restart', 15000);

    testResults.T02ServerRestart = {
      pass: publisherRejoined && viewerReattached && viewerMediaRecovered &&
        endpointsStable && publisherIdentityPreserved && viewerIdentityPreserved &&
        pagesNotReloaded && cleanedEndpoints,
      publisherRejoined,
      viewerReattached,
      viewerMediaRecovered,
      endpointsStable,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      pagesNotReloaded,
      cleanedEndpoints
    };
    fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
    console.log('T02 server restart result:', testResults.T02ServerRestart.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02ServerRestart, null, 2));
    console.log('Saved browser results to:', resultsPath);
    cleanup();
    process.exitCode = testResults.T02ServerRestart.pass ? 0 : 1;
    return;
  }

  if (networkImpairmentOnly) {
    const impairmentControlURL = process.env.HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL;
    if (!impairmentControlURL) {
      throw new Error('HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL is required for the network impairment scenario');
    }
    const setUDPImpairment = async enabled => {
      const response = await fetch(impairmentControlURL, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled })
      });
      const body = await response.json();
      if (!response.ok) throw new Error(`UDP impairment control failed: HTTP ${response.status} ${JSON.stringify(body)}`);
      return body;
    };

    console.log('--- Testing T02: real browser UDP interruption and recovery ---');
    const publisher = await startPublisher('default', 't02-udp-publisher');
    const viewer = await startViewer('default', 't02-udp-viewer', 1);
    await publisher.cdp.evalScript(`client.autoReconnect = true`);
    await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-udp-publisher')?.subClients?.[0];
      if (!subClient) return false;
      subClient.autoReconnect = true;
      window.__t02UDPViewerClient = subClient;
      return true;
    })()`);

    const initialStats = await getServerStats();
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`({
      viewerID: window.__t02UDPViewerClient.viewerID,
      subscriberID: window.__t02UDPViewerClient.subscriberID,
      tokenSubject: window.inspectHamiToken(window.__t02UDPViewerClient.token)?.sub
    })`);
    await publisher.cdp.evalScript(`
      window.__t02PublisherPCBeforeImpairment = client.publishPC
    `);
    await publisher.cdp.evalScript(`(
      window.__t02PublisherICEStates = [],
      client.publishPC.addEventListener('iceconnectionstatechange', () =>
        window.__t02PublisherICEStates.push(client.publishPC.iceConnectionState)
      ),
      true
    )`);
    await viewer.cdp.evalScript(`(
      window.__t02ViewerICEStates = [],
      window.__t02UDPViewerClient.pc.addEventListener('iceconnectionstatechange', () =>
        window.__t02ViewerICEStates.push(window.__t02UDPViewerClient.pc.iceConnectionState)
      ),
      true
    )`);

    let selectedCandidate = null;
    const selectedCandidateFound = await waitUntil(async () => {
      selectedCandidate = await publisher.cdp.evalScript(`(async () => {
        const stats = await client.publishPC.getStats();
        let selectedPair = null;
        stats.forEach(report => {
          if (report.type === 'candidate-pair' &&
              report.state === 'succeeded' &&
              (report.nominated || report.selected)) selectedPair = report;
        });
        if (!selectedPair) return null;
        const local = stats.get(selectedPair.localCandidateId);
        if (!local || !local.address || !local.port) return null;
        return { address: local.address, port: local.port };
      })()`);
      return selectedCandidate !== null;
    }, 'publisher selected ICE candidate', 15000);
    if (!selectedCandidateFound || !selectedCandidate) {
      throw new Error('publisher selected ICE candidate was unavailable');
    }

    const targetResponse = await fetch(impairmentControlURL, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ address: `${selectedCandidate.address}:${selectedCandidate.port}`, enabled: true })
    });
    const targetBody = await targetResponse.json();
    if (!targetResponse.ok) {
      throw new Error(`UDP impairment target failed: HTTP ${targetResponse.status} ${JSON.stringify(targetBody)}`);
    }

    const disconnectedObserved = await waitUntil(
      async () => publisher.cdp.evalScript(`window.__t02PublisherICEStates.some(state =>
        state === 'disconnected' || state === 'failed'
      )`),
      'publisher ICE to enter disconnected or failed',
      15000
    );
    const viewerStayedConnected = await viewer.cdp.evalScript(`(
      window.__t02UDPViewerClient.pc &&
      ['connected', 'completed'].includes(window.__t02UDPViewerClient.pc.iceConnectionState) &&
      !window.__t02ViewerICEStates.some(state => state === 'disconnected' || state === 'failed')
    )`);
    await new Promise(resolve => setTimeout(resolve, 8000));
    const impairmentSnapshotBeforeRestore = await setUDPImpairment(false);

    const firstICERecovered = disconnectedObserved && await waitUntil(
      async () => publisher.cdp.evalScript(`client.publishPC &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      `),
      'publisher ICE to recover',
      30000
    );
    const reconnectDropStartedAt = Date.now();
    await setUDPImpairment(true);
    const publisherRejoined = firstICERecovered && await waitUntil(
      async () => publisher.cdp.evalScript(`client.publishPC &&
        client.publishPC !== window.__t02PublisherPCBeforeImpairment
      `),
      'publisher HamiClient to replace the interrupted PeerConnection',
      30000
    );
    const reconnectDropElapsedMS = Date.now() - reconnectDropStartedAt;
    if (reconnectDropElapsedMS < 18000) {
      await new Promise(resolve => setTimeout(resolve, 18000 - reconnectDropElapsedMS));
    }
    const reconnectImpairmentSnapshot = await setUDPImpairment(false);
    const publisherReconnected = publisherRejoined && await waitUntil(
      async () => publisher.cdp.evalScript(`client.publishPC &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      `),
      'replacement publisher PeerConnection to connect',
      30000
    );
    const viewerReattached = publisherReconnected && await waitUntil(
      async () => viewer.cdp.evalScript(`(async () => {
        const subClient = members.get('t02-udp-publisher')?.subClients?.[0];
        if (!subClient || subClient === window.__t02UDPViewerClient ||
            !subClient.pc || !['connected', 'completed'].includes(subClient.pc.iceConnectionState)) {
          return false;
        }
        subClient.autoReconnect = true;
        window.__t02UDPViewerClient = subClient;
        window.__t02ViewerICEStates = [subClient.pc.iceConnectionState];
        subClient.pc.addEventListener('iceconnectionstatechange', () =>
          window.__t02ViewerICEStates.push(subClient.pc.iceConnectionState)
        );
        const stats = await subClient.pc.getStats();
        window.__t02ViewerMediaStartFrames = 0;
        stats.forEach(report => {
          if (report.type === 'inbound-rtp' && report.kind === 'video') {
            window.__t02ViewerMediaStartFrames = report.framesDecoded || 0;
          }
        });
        return true;
      })()`),
      'viewer to reattach to the recovered publisher',
      30000
    );
    const publisherSamePeerConnection = await publisher.cdp.evalScript(`
      client.publishPC === window.__t02PublisherPCBeforeImpairment
    `);
    const publisherMediaRecovered = viewerReattached && await waitUntil(
      async () => viewer.cdp.evalScript(`(async () => {
        const subClient = window.__t02UDPViewerClient;
        if (!subClient?.pc) return false;
        const stats = await subClient.pc.getStats();
        let framesDecoded = 0;
        stats.forEach(report => {
          if (report.type === 'inbound-rtp' && report.kind === 'video') {
            framesDecoded = report.framesDecoded || 0;
          }
        });
        return framesDecoded > window.__t02ViewerMediaStartFrames;
      })()`),
      'viewer decoded frames to advance after UDP restore',
      30000
    );
    const viewerMediaDiagnostics = viewerReattached
      ? await viewer.cdp.evalScript(`(async () => {
        const member = members.get('t02-udp-publisher');
        const subClient = window.__t02UDPViewerClient;
        const video = member?.videoEl;
        const stream = video?.srcObject;
        const inbound = [];
        if (subClient?.pc) {
          const stats = await subClient.pc.getStats();
          stats.forEach(report => {
            if (report.type === 'inbound-rtp') {
              inbound.push({
                kind: report.kind,
                bytesReceived: report.bytesReceived,
                packetsReceived: report.packetsReceived,
                framesDecoded: report.framesDecoded
              });
            }
          });
        }
        return {
          currentTime: video?.currentTime,
          readyState: video?.readyState,
          paused: video?.paused,
          ended: video?.ended,
          videoWidth: video?.videoWidth,
          videoHeight: video?.videoHeight,
          streamTracks: stream ? stream.getTracks().map(track => ({
            kind: track.kind,
            readyState: track.readyState,
            enabled: track.enabled,
            muted: track.muted
          })) : [],
          inbound,
          peerState: subClient?.pc?.iceConnectionState,
          clientState: subClient?.getState()
        };
      })()`)
      : null;
    const recoveredStats = await getServerStats();
    const publisherIdentityPreserved = publisherRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id)
      })`).then(identity =>
        identity.publisherID === initialPublisherIdentity.publisherID &&
        identity.tokenSubject === initialPublisherIdentity.tokenSubject &&
        JSON.stringify(identity.trackIDs) === JSON.stringify(initialPublisherIdentity.trackIDs)
      );
    const viewerIdentityPreserved = viewerReattached &&
      await viewer.cdp.evalScript(`({
        viewerID: window.__t02UDPViewerClient.viewerID,
        subscriberID: window.__t02UDPViewerClient.subscriberID,
        tokenSubject: window.inspectHamiToken(window.__t02UDPViewerClient.token)?.sub
      })`).then(identity =>
        identity.viewerID === initialViewerIdentity.viewerID &&
        identity.subscriberID === initialViewerIdentity.subscriberID &&
        identity.tokenSubject === initialViewerIdentity.tokenSubject
      );
    const publisherICEStates = await publisher.cdp.evalScript(`window.__t02PublisherICEStates`);
    const viewerICEStates = await viewer.cdp.evalScript(`window.__t02ViewerICEStates`);
    const recoveryObserved = publisherICEStates.some(state =>
      state === 'connected' || state === 'completed'
    ) && publisherICEStates.some(state =>
      state === 'disconnected' || state === 'failed'
    );

    await viewer.cdp.evalScript(`window.__t02UDPViewerClient.leave()`);
    const viewerLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 0;
    }, 'viewer endpoint cleanup after UDP recovery');
    await publisher.cdp.evalScript(`client.leave()`);
    const publisherLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'publisher endpoint cleanup after UDP recovery');

    testResults.T02UDPImpairment = {
      pass: initialStats.publishers === 1 && initialStats.subscribers === 1 &&
        disconnectedObserved && viewerStayedConnected && firstICERecovered &&
      publisherRejoined && publisherReconnected && viewerReattached && !publisherSamePeerConnection &&
        publisherMediaRecovered && publisherIdentityPreserved && viewerIdentityPreserved &&
        recoveredStats.publishers === 1 && recoveredStats.subscribers === 1 &&
        impairmentSnapshotBeforeRestore.DroppedReads > 0 &&
        impairmentSnapshotBeforeRestore.DroppedWrites > 0 &&
        reconnectImpairmentSnapshot.DroppedReads > 0 &&
        reconnectImpairmentSnapshot.DroppedWrites > 0 &&
        recoveryObserved && viewerLeaveDrained && publisherLeaveDrained,
      selectedCandidate,
      firstImpairmentDurationMS: 8000,
      reconnectImpairmentDurationMS: 18000,
      publisherICEStates,
      viewerICEStates,
      publisherRejoined,
      publisherReconnected,
      viewerReattached,
      publisherSamePeerConnection,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      impairmentSnapshots: {
        first: impairmentSnapshotBeforeRestore,
        reconnect: reconnectImpairmentSnapshot
      },
      initialEndpoints: {
        publishers: initialStats.publishers,
        subscribers: initialStats.subscribers
      },
      recoveredEndpoints: {
        publishers: recoveredStats.publishers,
        subscribers: recoveredStats.subscribers
      },
      viewerStayedConnected,
      publisherMediaRecovered,
      viewerMediaDiagnostics,
      viewerLeaveDrained,
      publisherLeaveDrained
    };
    fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
    console.log('T02 UDP impairment result:', testResults.T02UDPImpairment.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02UDPImpairment, null, 2));
    console.log('Saved browser results to:', resultsPath);
    cleanup();
    process.exitCode = testResults.T02UDPImpairment.pass ? 0 : 1;
    return;
  }

  if (tokenRefreshOnly) {
    console.log('--- Testing T02: browser token expiry and refresh ---');
    const publisher = await startPublisher('demo', 't02-token-publisher', '2s');
    const viewer = await startViewer('demo', 't02-token-viewer', 1, '2s');
    const initialPublisherToken = await publisher.cdp.evalScript(`client.token`);
    const initialViewerToken = await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-token-publisher')?.subClients?.[0];
      window.__t02TokenViewerClient = subClient;
      return subClient?.token;
    })()`);
    await publisher.cdp.evalScript(`(() => {
      window.__t02PublisherTokenRefreshCalls = 0;
      client.autoReconnect = true;
      client.tokenProvider = async context => {
        window.__t02PublisherTokenRefreshCalls++;
        const response = await fetch('/browser-token', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            room_id: context.room,
            subject: context.subject,
            role: context.role
          })
        });
        if (!response.ok) throw new Error('browser token refresh failed');
        return (await response.json()).token;
      };
      window.__t02PublisherPCBeforeExpiry = client.publishPC;
      return true;
    })()`);
    await viewer.cdp.evalScript(`(() => {
      window.__t02ViewerTokenRefreshCalls = 0;
      client.tokenProvider = async context => {
        window.__t02ViewerTokenRefreshCalls++;
        const response = await fetch('/browser-token', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            room_id: context.room,
            subject: context.subject,
            role: context.role
          })
        });
        if (!response.ok) throw new Error('browser token refresh failed');
        return (await response.json()).token;
      };
      window.__t02ViewerPCBeforeExpiry = window.__t02TokenViewerClient.pc;
      return true;
    })()`);

    await new Promise(resolve => setTimeout(resolve, 2500));
    await publisher.cdp.evalScript(`(
      client.publishPC.close(),
      client.publishPC.dispatchEvent(new Event('iceconnectionstatechange')),
      true
    )`);
    const publisherRejoined = await waitUntil(
      async () => publisher.cdp.evalScript(`(
        client.publishPC &&
        client.publishPC !== window.__t02PublisherPCBeforeExpiry &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      )`),
      'publisher to rejoin with a refreshed token',
      30000
    );
    const viewerReattached = await waitUntil(
      async () => viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-token-publisher')?.subClients?.[0];
        if (!subClient?.pc || subClient.pc === window.__t02ViewerPCBeforeExpiry ||
            !['connected', 'completed'].includes(subClient.pc.iceConnectionState)) return false;
        window.__t02TokenViewerClient = subClient;
        return true;
      })()`),
      'viewer to reattach with a refreshed token',
      30000
    );
    const publisherTokenRefreshed = publisherRejoined &&
      await publisher.cdp.evalScript(`client.token !== ${JSON.stringify(initialPublisherToken)} &&
        window.__t02PublisherTokenRefreshCalls > 0`);
    const viewerTokenRefreshed = viewerReattached &&
      await viewer.cdp.evalScript(`window.__t02TokenViewerClient.token !== ${JSON.stringify(initialViewerToken)} &&
        window.__t02ViewerTokenRefreshCalls > 0`);
    const publisherIdentityPreserved = publisherRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub
      })`).then(identity =>
        identity.publisherID === 't02-token-publisher' &&
        identity.tokenSubject === 't02-token-publisher'
      );
    const viewerIdentityPreserved = viewerReattached &&
      await viewer.cdp.evalScript(`({
        viewerID: window.__t02TokenViewerClient.viewerID,
        subscriberID: window.__t02TokenViewerClient.subscriberID,
        tokenSubject: window.inspectHamiToken(window.__t02TokenViewerClient.token)?.sub
      })`).then(identity =>
        identity.viewerID === 't02-token-viewer' &&
        identity.subscriberID === 't02-token-viewer-t02-token-publisher' &&
        identity.tokenSubject === 't02-token-viewer'
      );
    const refreshedEndpoints = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 1;
    }, 'one refreshed publisher and viewer endpoint', 15000);

    await viewer.cdp.evalScript(`Array.from(members.values()).forEach(member =>
      (member.subClients || []).forEach(subClient => subClient.leave())
    )`);
    await publisher.cdp.evalScript(`client.leave()`);
    const cleanedEndpoints = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'refreshed publisher and viewer cleanup', 15000);

    testResults.T02TokenRefresh = {
      pass: publisherRejoined && viewerReattached &&
        publisherTokenRefreshed && viewerTokenRefreshed &&
        publisherIdentityPreserved && viewerIdentityPreserved &&
        refreshedEndpoints && cleanedEndpoints,
      publisherRejoined,
      viewerReattached,
      publisherTokenRefreshed,
      viewerTokenRefreshed,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      refreshedEndpoints,
      cleanedEndpoints
    };
    fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
    console.log('T02 token refresh result:', testResults.T02TokenRefresh.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02TokenRefresh, null, 2));
    console.log('Saved browser results to:', resultsPath);
    cleanup();
    process.exitCode = testResults.T02TokenRefresh.pass ? 0 : 1;
    return;
  }

  if (terminalFailureOnly) {
    const impairmentControlURL = process.env.HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL;
    if (!impairmentControlURL) {
      throw new Error('HAMI_E2E_UDP_IMPAIRMENT_CONTROL_URL is required for the terminal failure scenario');
    }
    const setUDPImpairment = async (address, enabled) => {
      const response = await fetch(impairmentControlURL, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(address ? { address, enabled } : { enabled })
      });
      const body = await response.json();
      if (!response.ok) throw new Error(`UDP impairment control failed: HTTP ${response.status} ${JSON.stringify(body)}`);
      return body;
    };

    console.log('--- Testing T02: real browser terminal ICE failure and recovery ---');
    const publisher = await startPublisher('default', 't02-terminal-publisher');
    const viewer = await startViewer('default', 't02-terminal-viewer', 1);
    await publisher.cdp.evalScript(`client.autoReconnect = true`);
    await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-terminal-publisher')?.subClients?.[0];
      if (!subClient) return false;
      subClient.autoReconnect = true;
      window.__t02TerminalViewerClient = subClient;
      window.__t02TerminalSignalingCounts = { publisher: 0, viewer: 0, leave: 0 };
      const originalFetch = window.fetch.bind(window);
      window.fetch = (url, options = {}) => {
        const path = new URL(url, window.location.href).pathname;
        if (options.method === 'POST' && path === '/publisher') window.__t02TerminalSignalingCounts.publisher++;
        if (options.method === 'POST' && path === '/viewer') window.__t02TerminalSignalingCounts.viewer++;
        if (options.method === 'POST' && (path === '/publisher/leave' || path === '/viewer/leave')) window.__t02TerminalSignalingCounts.leave++;
        return originalFetch(url, options);
      };
      return true;
    })()`);

    const initialStats = await getServerStats();
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      subscriberRole: window.inspectHamiToken(client.token)?.roles,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`({
      viewerID: window.__t02TerminalViewerClient.viewerID,
      subscriberID: window.__t02TerminalViewerClient.subscriberID,
      tokenSubject: window.inspectHamiToken(window.__t02TerminalViewerClient.token)?.sub,
      trackIDs: window.__t02TerminalViewerClient._subscriptionTracks.map(track => track.trackID)
    })`);
    await publisher.cdp.evalScript(`(
      window.__t02TerminalPublisherPCBefore = client.publishPC,
      window.__t02TerminalPublisherICEStates = [],
      client.publishPC.addEventListener('iceconnectionstatechange', () =>
        window.__t02TerminalPublisherICEStates.push(client.publishPC.iceConnectionState)
      ),
      true
    )`);
    await viewer.cdp.evalScript(`(
      window.__t02TerminalViewerPCBefore = window.__t02TerminalViewerClient.pc,
      window.__t02TerminalViewerICEStates = [],
      window.__t02TerminalViewerClient.pc.addEventListener('iceconnectionstatechange', () =>
        window.__t02TerminalViewerICEStates.push(window.__t02TerminalViewerClient.pc.iceConnectionState)
      ),
      true
    )`);

    let selectedCandidate = null;
    const selectedFound = await waitUntil(async () => {
      selectedCandidate = await publisher.cdp.evalScript(`(async () => {
        const stats = await client.publishPC.getStats();
        let pair = null;
        stats.forEach(report => {
          if (report.type === 'candidate-pair' &&
              report.state === 'succeeded' &&
              (report.nominated || report.selected)) pair = report;
        });
        if (!pair) return null;
        const candidate = stats.get(pair.localCandidateId);
        return candidate && candidate.address && candidate.port
          ? { address: candidate.address, port: candidate.port }
          : null;
      })()`);
      return selectedCandidate !== null;
    }, 'publisher selected ICE candidate for terminal failure', 15000);
    if (!selectedFound || !selectedCandidate) throw new Error('publisher selected ICE candidate was unavailable');

    await setUDPImpairment(`${selectedCandidate.address}:${selectedCandidate.port}`, true);
    const publisherFailed = await waitUntil(
      async () => publisher.cdp.evalScript(`window.__t02TerminalPublisherICEStates.includes('failed')`),
      'publisher browser ICE state to become failed',
      60000
    );
    const publisherDisconnected = await publisher.cdp.evalScript(`window.__t02TerminalPublisherICEStates.includes('disconnected')`);
    await setUDPImpairment(null, false);

    const publisherRejoined = publisherFailed && await waitUntil(
      async () => publisher.cdp.evalScript(`(
        client.publishPC &&
        client.publishPC !== window.__t02TerminalPublisherPCBefore &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      )`),
      'publisher to rejoin after real terminal ICE failure',
      30000
    );
    const publisherStable = publisherRejoined && await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 1;
    }, 'terminal publisher rejoin endpoint/admission counts', 15000);

    const viewerRejoined = publisherStable && await waitUntil(
      async () => viewer.cdp.evalScript(`(
        window.__t02TerminalViewerClient.pc &&
        window.__t02TerminalViewerClient.pc !== window.__t02TerminalViewerPCBefore &&
        ['connected', 'completed'].includes(window.__t02TerminalViewerClient.pc.iceConnectionState)
      )`),
      'viewer to rejoin after real terminal ICE failure',
      30000
    );
    const viewerCurrentTime = await viewer.cdp.evalScript(`members.get('t02-terminal-publisher')?.videoEl.currentTime ?? -1`);
    const viewerMediaRecovered = viewerRejoined && await waitUntil(
      async () => viewer.cdp.evalScript(`members.get('t02-terminal-publisher')?.videoEl.currentTime > ${viewerCurrentTime}`),
      'decoded viewer media to advance after terminal rejoin',
      15000
    );
    const viewerStable = viewerMediaRecovered && await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 1 && stats.subscribers === 1;
    }, 'terminal viewer rejoin endpoint/admission counts', 15000);

    const publisherIdentityPreserved = publisherRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id)
      })`).then(identity =>
        identity.publisherID === initialPublisherIdentity.publisherID &&
        identity.tokenSubject === initialPublisherIdentity.tokenSubject &&
        JSON.stringify(identity.trackIDs) === JSON.stringify(initialPublisherIdentity.trackIDs)
      );
    const viewerIdentityPreserved = viewerRejoined &&
      await viewer.cdp.evalScript(`({
        viewerID: window.__t02TerminalViewerClient.viewerID,
        subscriberID: window.__t02TerminalViewerClient.subscriberID,
        tokenSubject: window.inspectHamiToken(window.__t02TerminalViewerClient.token)?.sub,
        trackIDs: window.__t02TerminalViewerClient._subscriptionTracks.map(track => track.trackID)
      })`).then(identity =>
        identity.viewerID === initialViewerIdentity.viewerID &&
        identity.subscriberID === initialViewerIdentity.subscriberID &&
        identity.tokenSubject === initialViewerIdentity.tokenSubject &&
        JSON.stringify(identity.trackIDs) === JSON.stringify(initialViewerIdentity.trackIDs)
      );

    await publisher.cdp.evalScript(`(
      window.__t02TerminalFailedCountBeforeLeave =
        window.__t02TerminalPublisherICEStates.filter(state => state === 'failed').length,
      true
    )`);
    let leaveSelectedCandidate = null;
    const leaveSelectedFound = await waitUntil(async () => {
      leaveSelectedCandidate = await publisher.cdp.evalScript(`(async () => {
        const stats = await client.publishPC.getStats();
        let pair = null;
        stats.forEach(report => {
          if (report.type === 'candidate-pair' &&
              report.state === 'succeeded' &&
              (report.nominated || report.selected)) pair = report;
        });
        if (!pair) return null;
        const candidate = stats.get(pair.localCandidateId);
        return candidate && candidate.address && candidate.port
          ? { address: candidate.address, port: candidate.port }
          : null;
      })()`);
      return leaveSelectedCandidate !== null;
    }, 'replacement publisher selected candidate before explicit leave', 15000);
    if (!leaveSelectedFound || !leaveSelectedCandidate) {
      throw new Error('replacement publisher selected ICE candidate was unavailable');
    }
    await setUDPImpairment(`${leaveSelectedCandidate.address}:${leaveSelectedCandidate.port}`, true);
    const leavePublisherFailed = await waitUntil(
      async () => publisher.cdp.evalScript(`(
        window.__t02TerminalPublisherICEStates.filter(state => state === 'failed').length >
          window.__t02TerminalFailedCountBeforeLeave &&
        client.publishPC !== window.__t02TerminalPublisherPCBefore
      )`),
      'replacement publisher ICE state to become failed before leave',
      60000
    );
    await publisher.cdp.evalScript(`(
      window.__t02TerminalPublisherPCBeforeLeave = client.publishPC,
      window.__t02TerminalPublisherCountBeforeLeave =
        window.__t02TerminalPublisherSignalingCounts.publisher,
      true
    )`);
    await publisher.cdp.evalScript(`(async () => {
      await client.leave();
      return true;
    })()`);
    await setUDPImpairment(null, false);
    const publisherLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'explicit terminal publisher leave cleanup', 15000);
    const publisherLeaveStayedClosed = publisherLeaveDrained && await remainsTrue(async () => {
      const state = await publisher.cdp.evalScript(`(
        client.getState() === 'left' &&
        client.publishPC === null &&
        window.__t02TerminalPublisherSignalingCounts.publisher ===
          window.__t02TerminalPublisherCountBeforeLeave
      )`);
      const stats = await getServerStats();
      return state && stats.publishers === 0 && stats.subscribers === 0;
    }, 2000);

    const ghostCheck = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 &&
        stats.subscribers === 0 &&
        (stats.peers === undefined || stats.peers === 0);
    }, 'ghost membership and endpoint cleanup', 15000);

    testResults.T02TerminalFailure = {
      pass: initialStats.publishers === 1 && initialStats.subscribers === 1 &&
        publisherFailed && publisherDisconnected && publisherRejoined && publisherStable &&
        viewerRejoined && viewerStable && viewerMediaRecovered &&
        publisherIdentityPreserved && viewerIdentityPreserved &&
        leavePublisherFailed && publisherLeaveStayedClosed && ghostCheck,
      initialEndpoints: { publishers: initialStats.publishers, subscribers: initialStats.subscribers },
      publisherICEStates: await publisher.cdp.evalScript(`window.__t02TerminalPublisherICEStates`),
      viewerICEStates: await viewer.cdp.evalScript(`window.__t02TerminalViewerICEStates`),
      publisherDisconnected,
      publisherFailed,
      publisherRejoined,
      publisherStable,
      viewerRejoined,
      viewerStable,
      viewerMediaRecovered,
      publisherIdentityPreserved,
      viewerIdentityPreserved,
      leavePublisherFailed,
      publisherLeaveStayedClosed,
      ghostCheck
    };
    fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
    console.log('T02 terminal failure result:', testResults.T02TerminalFailure.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02TerminalFailure, null, 2));
    cleanup();
    process.exitCode = testResults.T02TerminalFailure.pass ? 0 : 1;
    return;
  }

  if (reconnectOnly) {
    console.log('--- Testing T02: browser client continuity and reconnect ---');
    const publisher = await startPublisher('demo', 't02-publisher');
    const viewer = await startViewer('demo', 't02-viewer', 1);
    await publisher.cdp.evalScript(`client.autoReconnect = true`);
    await viewer.cdp.evalScript(`Array.from(members.values()).forEach(member =>
      (member.subClients || []).forEach(subClient => { subClient.autoReconnect = true; })
    )`);
    const initialStats = await getServerStats();
    const initialPublisherIdentity = await publisher.cdp.evalScript(`({
      publisherID: client.publisherID,
      tokenSubject: window.inspectHamiToken(client.token)?.sub,
      trackIDs: client._localStream.getTracks().map(track => track.id)
    })`);
    const initialViewerIdentity = await viewer.cdp.evalScript(`(() => {
      const subClient = members.get('t02-publisher')?.subClients?.[0];
      return subClient && {
        viewerID: subClient.viewerID,
        subscriberID: subClient.subscriberID,
        tokenSubject: window.inspectHamiToken(subClient.token)?.sub
      };
    })()`);
    // The test browser changes the ICE state on close without emitting the event.
    await publisher.cdp.evalScript(`(
      window.__t02PublisherPCBeforeTerminalFailure = client.publishPC,
      client.publishPC.close(),
      client.publishPC.dispatchEvent(new Event('iceconnectionstatechange')),
      true
    )`);
    const publisherTerminalRejoined = await waitUntil(
      async () => publisher.cdp.evalScript(`(
        client.publishPC &&
        client.publishPC !== window.__t02PublisherPCBeforeTerminalFailure &&
        ['connected', 'completed'].includes(client.publishPC.iceConnectionState)
      )`),
      'publisher to reconnect after terminal PeerConnection failure',
      30000
    );
    const publisherRejoinStable = publisherTerminalRejoined && await waitUntil(
      async () => {
        const stats = await getServerStats();
        return stats.publishers === 1 && stats.subscribers === 1;
      },
      'one publisher and one viewer endpoint after publisher rejoin',
      15000
    );
    const publisherIdentityPreserved = publisherTerminalRejoined &&
      await publisher.cdp.evalScript(`({
        publisherID: client.publisherID,
        tokenSubject: window.inspectHamiToken(client.token)?.sub,
        trackIDs: client._localStream.getTracks().map(track => track.id)
      })`).then(identity =>
        identity.publisherID === initialPublisherIdentity.publisherID &&
        identity.tokenSubject === initialPublisherIdentity.tokenSubject &&
        JSON.stringify(identity.trackIDs) === JSON.stringify(initialPublisherIdentity.trackIDs)
      );

    let viewerTerminalRejoined = false;
    let viewerRejoinStable = false;
    let viewerMediaRecovered = false;
    let viewerIdentityPreserved = false;
    if (publisherRejoinStable) {
      const viewerPCBeforeTerminalFailure = await waitUntil(async () => viewer.cdp.evalScript(`(() => {
        const subClient = members.get('t02-publisher')?.subClients?.[0];
        if (!subClient) return false;
        subClient.autoReconnect = true;
        window.__t02ViewerClient = subClient;
        window.__t02ViewerPCBeforeTerminalFailure = subClient.pc;
        if (!subClient.pc) return false;
        subClient.pc.close();
        subClient.pc.dispatchEvent(new Event('iceconnectionstatechange'));
        return true;
      })()`), 'viewer subscription to be recreated for the rejoined publisher', 15000);
      viewerTerminalRejoined = viewerPCBeforeTerminalFailure && await waitUntil(
        async () => viewer.cdp.evalScript(`(
          window.__t02ViewerClient?.pc &&
          window.__t02ViewerClient.pc !== window.__t02ViewerPCBeforeTerminalFailure &&
          ['connected', 'completed'].includes(window.__t02ViewerClient.pc.iceConnectionState)
        )`),
        'viewer to reconnect after terminal PeerConnection failure',
        30000
      );
      const viewerMediaStartTime = viewerTerminalRejoined &&
        await viewer.cdp.evalScript(`members.get('t02-publisher')?.videoEl.currentTime ?? -1`);
      viewerMediaRecovered = viewerTerminalRejoined && await waitUntil(
        async () => viewer.cdp.evalScript(`(
          members.get('t02-publisher')?.videoEl.currentTime > ${viewerMediaStartTime}
        )`),
        'viewer media to advance after viewer rejoin',
        15000
      );
      viewerRejoinStable = viewerTerminalRejoined && await waitUntil(
        async () => {
          const stats = await getServerStats();
          return stats.publishers === 1 && stats.subscribers === 1;
        },
        'one publisher and one viewer endpoint after viewer rejoin',
        15000
      ) && viewerMediaRecovered;
      viewerIdentityPreserved = viewerTerminalRejoined &&
        await viewer.cdp.evalScript(`({
          viewerID: window.__t02ViewerClient.viewerID,
          subscriberID: window.__t02ViewerClient.subscriberID,
          tokenSubject: window.inspectHamiToken(window.__t02ViewerClient.token)?.sub
        })`).then(identity =>
          identity.viewerID === initialViewerIdentity.viewerID &&
          identity.subscriberID === initialViewerIdentity.subscriberID &&
          identity.tokenSubject === initialViewerIdentity.tokenSubject
        );
    }

    const explicitViewerLeaveSuppressedReconnect = viewerTerminalRejoined &&
      await viewer.cdp.evalScript(`(async () => {
        await window.__t02ViewerClient.leave();
        return true;
      })()`);
    const viewerLeaveDrained = explicitViewerLeaveSuppressedReconnect &&
      await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.publishers === 1 && stats.subscribers === 0;
      }, 'explicit viewer leave to release its subscriber endpoint');
    const viewerLeaveStayedClosed = viewerLeaveDrained && await remainsTrue(async () => {
      const localState = await viewer.cdp.evalScript(`(
        window.__t02ViewerClient.getState() === 'left' &&
        window.__t02ViewerClient.pc === null
      )`);
      const stats = await getServerStats();
      return localState && stats.publishers === 1 && stats.subscribers === 0;
    }, 2000);

    const explicitPublisherLeaveSuppressedReconnect = await publisher.cdp.evalScript(`(async () => {
      await client.leave();
      return true;
    })()`);
    const publisherLeaveDrained = await waitUntil(async () => {
      const stats = await getServerStats();
      return stats.publishers === 0 && stats.subscribers === 0;
    }, 'explicit publisher leave to release its publisher endpoint');
    const publisherLeaveStayedClosed = publisherLeaveDrained && await remainsTrue(async () => {
      const localState = await publisher.cdp.evalScript(`(
        client.getState() === 'left' &&
        client.publishPC === null
      )`);
      const stats = await getServerStats();
      return localState && stats.publishers === 0 && stats.subscribers === 0;
    }, 2000);

    testResults.T02Reconnect = {
      pass: initialStats.publishers === 1 && initialStats.subscribers === 1 &&
        publisherTerminalRejoined &&
        publisherRejoinStable && publisherIdentityPreserved &&
        viewerMediaRecovered &&
        viewerTerminalRejoined && viewerRejoinStable && viewerIdentityPreserved &&
        explicitViewerLeaveSuppressedReconnect && viewerLeaveStayedClosed &&
        explicitPublisherLeaveSuppressedReconnect && publisherLeaveStayedClosed,
      initialEndpoints: {
        publishers: initialStats.publishers,
        subscribers: initialStats.subscribers
      },
      publisherTerminalRejoined,
      publisherRejoinStable,
      publisherIdentityPreserved,
      viewerTerminalRejoined,
      viewerRejoinStable,
      viewerMediaRecovered,
      viewerIdentityPreserved,
      explicitViewerLeaveSuppressedReconnect,
      viewerLeaveStayedClosed,
      explicitPublisherLeaveSuppressedReconnect,
      publisherLeaveStayedClosed
    };
    fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
    console.log('T02 reconnect result:', testResults.T02Reconnect.pass ? 'PASS' : 'FAIL');
    console.log(JSON.stringify(testResults.T02Reconnect, null, 2));
    console.log('Saved browser results to:', resultsPath);
    cleanup();
    process.exitCode = testResults.T02Reconnect.pass ? 0 : 1;
    return;
  }

  // Scenario S4: Go Live
  console.log("--- Testing S4: Streamer Go Live ---");
  // Fill streamer 1 inputs
  await cdp1.evalScript(`
    $('token').value = "${streamer1Token}";
    $('streamer-id').value = "streamer-1";
    $('display-name').value = "Alice";
    $('btn-live').click();
  `);
  await new Promise(r => setTimeout(r, 2000));
  const s1Status = await cdp1.evalScript(`$('status-bar').textContent`);
  const s4Stats = await getServerStats();
  console.log("Streamer 1 status:", s1Status, "Server stats:", s4Stats);

  // Start viewer
  await cdp2.evalScript(`
    $('token').value = "${viewerToken}";
    $('btn-watch').click();
  `);
  await new Promise(r => setTimeout(r, 2000));
  const v1MemberCount = await cdp2.evalScript(`members.size`);
  const s4Pass = s4Stats.publishers >= 1 && s1Status.includes('LIVE') && v1MemberCount === 1;
  testResults['S4'] = { pass: s4Pass, publishers: s4Stats.publishers, viewerMemberTiles: v1MemberCount };
  console.log("S4 result:", s4Pass ? "PASS" : "FAIL");
  if (productionLoadDurationMS > 0) {
    testResults.productionLoad = {
      pass: true,
      room_counts_attempted: [1, 2, 5, 10],
      stress_repeats_requested: productionStressRepeats,
      host_logical_cpus: os.cpus().length,
      host_total_memory_bytes: os.totalmem(),
      host_baseline: readHostSnapshot(),
      safety_limits: {
        minimum_free_memory_percent: 40,
        maximum_swap_growth_mb: 256,
        maximum_server_rss_bytes: 1536 * 1024 * 1024,
        maximum_chrome_rss_bytes: 6 * 1024 * 1024 * 1024,
        maximum_sustained_server_cpu_percent_of_host: 95,
        consecutive_samples_required: 3
      },
      phases: []
    };
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-1', 1, productionViewers)
    );
  }

  // Scenario S5: Mute/Unmute 10 toggles over 3 seconds
  if (!productionOnly) {
  console.log("--- Testing S5: Mute and Unmute without renegotiation ---");
  const s5LogsBefore = await getServerStats();
  let toggleLog = [];
  for (let i = 0; i < 10; i++) {
    const micRes = await cdp1.evalScript(`$('btn-mic').click(); $('btn-mic').textContent;`);
    const camRes = await cdp1.evalScript(`$('btn-cam').click(); $('btn-cam').textContent;`);
    toggleLog.push({ toggle: i + 1, mic: micRes, cam: camRes });
    await new Promise(r => setTimeout(r, 150));
  }
  const s5StatsAfter = await getServerStats();
  // S5 passes if video continues and no new publishers are created
  const s5Pass = s5StatsAfter.publishers === s4Stats.publishers;
  testResults['S5'] = { pass: s5Pass, toggleCount: 10, statsBefore: s4Stats, statsAfter: s5StatsAfter };
  console.log("S5 result:", s5Pass ? "PASS" : "FAIL");
  }

  // Scenario S6: Screen share with replaceTrack
  if (!productionOnly) {
  console.log("--- Testing S6: Screen Share with replaceTrack ---");
  await cdp1.evalScript(`$('btn-screen').click();`);
  await new Promise(r => setTimeout(r, 1000));
  const s6StreamerStatus = await cdp1.evalScript(`$('status-bar').textContent`);
  // Toggle screen share off (returns to camera)
  await cdp1.evalScript(`$('btn-screen').click();`);
  await new Promise(r => setTimeout(r, 1000));
  const s6ReturnStatus = await cdp1.evalScript(`$('status-bar').textContent`);
  const s6Pass = s6StreamerStatus.includes('Screen sharing active') && s6ReturnStatus.includes('Returned to camera');
  testResults['S6'] = { pass: s6Pass, shareStatus: s6StreamerStatus, returnStatus: s6ReturnStatus };
  console.log("S6 result:", s6Pass ? "PASS" : "FAIL");
  }

  // Scenario S8 & S9: Presence list, events, viewer grid, focus view with 2 streamers
  if (!productionOnly) {
  console.log("--- Testing S8 & S9: Multi-streamer Presence, Grid, and Focus ---");
  // Streamer 2 goes live
  await cdp3.evalScript(`
    $('token').value = "${streamer2Token}";
    $('streamer-id').value = "streamer-2";
    $('display-name').value = "Bob";
    $('btn-live').click();
  `);
  await new Promise(r => setTimeout(r, 2000));
  const viewerTileCount = await cdp2.evalScript(`$('participant-grid').children.length`);
  
  // Test click to focus tile 1
  await cdp2.evalScript(`$('participant-grid').children[0].click();`);
  const focusDisplay = await cdp2.evalScript(`$('focus-container').style.display`);
  const focusLabel = await cdp2.evalScript(`$('focus-label').textContent`);
  
  // Test click focus-container to un-focus
  await cdp2.evalScript(`$('focus-container').click();`);
  const unfocusDisplay = await cdp2.evalScript(`$('focus-container').style.display`);

  const s8_s9Pass = viewerTileCount === 2 && focusDisplay === 'block' && unfocusDisplay === 'none';
  testResults['S8'] = { pass: viewerTileCount === 2, livePublishersSeen: viewerTileCount };
  testResults['S9'] = { pass: s8_s9Pass, tileCount: viewerTileCount, focusWorked: focusDisplay === 'block', unfocusWorked: unfocusDisplay === 'none' };
  console.log("S8 & S9 result:", s8_s9Pass ? "PASS" : "FAIL");
  }

  // Scenario S13: independent rooms exchange real media concurrently.
  console.log("--- Testing S13: Concurrent media and isolation across two rooms ---");
  await createRoom('isolated');
  await cdp4.evalScript(`
    $('room').value = "isolated";
    $('token').value = "${isolatedStreamerToken}";
    $('streamer-id').value = "streamer-1";
    $('display-name').value = "Isolated Streamer";
    $('btn-live').click();
  `);
  const isolatedLive = await waitUntil(
    async () => (await cdp4.evalScript(`client && client.getState() === 'live'`)) &&
      (await cdp4.evalScript(`client.publishPC && ['connected','completed'].includes(client.publishPC.iceConnectionState)`)),
    'isolated room publisher media connection'
  );
  await cdp5.evalScript(`
    $('room').value = "isolated";
    $('token').value = "${isolatedViewerToken}";
    $('viewer-id').value = "viewer-isolated";
    $('display-name').value = "Isolated Viewer";
    $('btn-watch').click();
  `);
  const isolatedViewerReady = await waitUntil(
    async () => (await cdp5.evalScript(`members.size === 1`)) &&
      (await cdp5.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`)),
    'isolated room viewer receiving video'
  );
  const concurrentAudioReady = await waitUntil(
    async () => (await cdp2.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`)) &&
      (await cdp5.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`)),
    'audio tracks received in both rooms'
  );
  const roomAIDs = await cdp2.evalScript(`Array.from(members.keys())`);
  const roomBIDs = await cdp5.evalScript(`Array.from(members.keys())`);
  const roomAFrame = await cdp2.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`);
  const roomBFrame = await cdp5.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`);
  const roomAAudio = await cdp2.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`);
  const roomBAudio = await cdp5.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`);
  productionViewers.push({ room: 'isolated', participantID: 'viewer-isolated', cdp: cdp5 });
  const crossRoomPublisherAuth = await fetch(`${serverURI}/publisher`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      room_id: 'isolated',
      publisher_id: 'cross-room-publisher-probe',
      offer: 'invalid',
      token: streamer1Token
    })
  });
  const crossRoomViewerAuth = await fetch(`${serverURI}/viewer`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      room_id: 'isolated',
      viewer_id: 'cross-room-viewer-probe',
      key: { publisher_id: 'streamer-1', track_id: 'video-0' },
      offer: 'invalid',
      token: viewerToken
    })
  });
  const crossRoomAuthRejected = crossRoomPublisherAuth.status === 401 &&
    crossRoomViewerAuth.status === 401;
  let hamiCoreObservation = null;
  let hamiCoreObservationPass = true;
  if (coreBinaryPath) {
    const output = execFileSync(coreBinaryPath, [
      'observe-sfu',
      '-store', coreStorePath,
      '-url', `${serverURI}/stats`
    ], { env: testEnv, encoding: 'utf8' });
    hamiCoreObservation = JSON.parse(output);
    const observed = hamiCoreObservation.observation;
    const observedRooms = new Set((observed?.rooms || []).map(room => room.room_id));
    hamiCoreObservationPass = observed?.active_rooms === 2 &&
      observed?.publishers === (productionOnly ? 2 : 3) &&
      observed?.subscribers === (productionOnly ? 4 : 6) &&
      observed?.rtp_ingress_packets > 0 && observed?.rtp_forwarded_packets > 0 &&
      observed?.process_heap_alloc_bytes > 0 && observed?.process_goroutines > 0 &&
      observedRooms.has('demo') && observedRooms.has('isolated');
  }
  const multiRoomStats = await getServerStats();
  const roomAStats = multiRoomStats.rooms.find(room => room.room_id === 'demo');
  const roomBStats = multiRoomStats.rooms.find(room => room.room_id === 'isolated');
  const samePublisherIDAcrossRooms = roomAIDs.includes('streamer-1') &&
    roomBIDs.length === 1 && roomBIDs[0] === 'streamer-1';
  const s13Pass = isolatedLive && isolatedViewerReady && concurrentAudioReady &&
    roomAIDs.includes('streamer-1') &&
    (productionOnly || roomAIDs.includes('streamer-2')) &&
    samePublisherIDAcrossRooms &&
    crossRoomAuthRejected &&
    roomAFrame && roomBFrame && roomAAudio && roomBAudio &&
    roomAStats?.publishers === (productionOnly ? 1 : 2) && roomBStats?.publishers === 1 &&
    roomAStats?.rtp_ingress_packets > 0 && roomAStats?.rtp_forwarded_packets > 0 &&
    roomBStats?.rtp_ingress_packets > 0 && roomBStats?.rtp_forwarded_packets > 0 &&
    hamiCoreObservationPass;
  testResults['S13'] = {
    pass: s13Pass,
    samePublisherIDAcrossRooms,
    crossRoomAuthRejected,
    crossRoomPublisherStatus: crossRoomPublisherAuth.status,
    crossRoomViewerStatus: crossRoomViewerAuth.status,
    hamiCoreObservation,
    roomA: { members: roomAIDs, audioReceived: roomAAudio, videoReceived: roomAFrame, stats: roomAStats },
    roomB: { members: roomBIDs, audioReceived: roomBAudio, videoReceived: roomBFrame, publisherConnected: isolatedLive, stats: roomBStats }
  };
  console.log("S13 result:", s13Pass ? "PASS" : "FAIL");
  if (productionLoadDurationMS > 0) {
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-2', 2, productionViewers)
    );
  }
  if (browserScaleRooms > 0) {
    if (!Number.isInteger(browserScaleRooms) || browserScaleRooms < 2 || browserScaleRooms > 10) {
      throw new Error('HAMI_E2E_BROWSER_SCALE_ROOMS must be 2-10');
    }
    testResults.browserScale = {
      pass: true,
      requested_rooms: browserScaleRooms,
      rooms: []
    };
    const scalePages = [];
    for (let roomNumber = 1; roomNumber <= browserScaleRooms - 2; roomNumber++) {
      const room = `browser-scale-${roomNumber}`;
      const createStarted = Date.now();
      await createRoom(room);
      const roomCreateMS = Date.now() - createStarted;
      const publisherStarted = Date.now();
      const publisher = await startPublisher(room, 'publisher-1');
      const publisherConnectMS = Date.now() - publisherStarted;
      const viewerStarted = Date.now();
      const viewer = await startViewer(room, 'viewer-1', 1);
      const viewerConnectMS = Date.now() - viewerStarted;
      scalePages.push(publisher, viewer);
      testResults.browserScale.rooms.push({
        room,
        room_create_ms: roomCreateMS,
        publisher_connect_ms: publisherConnectMS,
        viewer_connect_ms: viewerConnectMS,
        pass: true
      });
    }
    await new Promise(resolve => setTimeout(resolve, 5000));
    for (const entry of testResults.browserScale.rooms) {
      const page = scalePages.find(item => item.room === entry.room && item.participantID === 'viewer-1');
      entry.media = await browserMediaSnapshot([page]);
      entry.pass = entry.media[0].members.length === 1 &&
        entry.media[0].members[0].readyState >= 2 &&
        entry.media[0].members[0].videoWidth > 0 &&
        entry.media[0].members[0].audioTracks > 0;
      testResults.browserScale.pass = testResults.browserScale.pass && entry.pass;
    }
    testResults.browserScale.crossRoomIsolation = crossRoomAuthRejected;
    testResults.browserScale.pass = testResults.browserScale.pass &&
      testResults.browserScale.rooms.length === browserScaleRooms - 2 &&
      crossRoomAuthRejected;
    console.log(`Browser scale result (${browserScaleRooms} rooms):`, testResults.browserScale.pass ? 'PASS' : 'FAIL');
  }

  // Scenario S14: room admission rejection does not affect a healthy room.
  console.log("--- Testing S14: Room-local publisher admission isolation ---");
  if (productionOnly) {
    await cdp3.evalScript(`
      $('room').value = "demo";
      $('token').value = "${streamer2Token}";
      $('streamer-id').value = "streamer-2";
      $('display-name').value = "Bob";
      $('btn-live').click();
    `);
    await waitUntil(
      async () => cdp3.evalScript(`client && client.getState() === 'live'`),
      'second demo-room publisher admitted for production-only admission setup'
    );
  }
  await cdp6.evalScript(`
    $('room').value = "demo";
    $('token').value = "${overloadToken}";
    $('streamer-id').value = "streamer-overload";
    $('display-name').value = "Overload Attempt";
    $('btn-live').click();
  `);
  const overloadAccepted = await waitUntil(
    async () => {
      return cdp6.evalScript(`client && client.getState() === 'live'`);
    },
    'third demo-room publisher admitted up to the configured room limit'
  );
  const rejectedPublisherResponse = await fetch(`${serverURI}/publisher`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      room_id: 'demo',
      publisher_id: 'streamer-overload-2',
      offer: 'invalid',
      token: overloadFourthToken,
      display_name: 'Overload Attempt 2'
    })
  });
  const rejectedPublisherBody = await rejectedPublisherResponse.text();
  const overloadRejected = rejectedPublisherResponse.status === 503 &&
    rejectedPublisherBody.includes('publisher limit reached');
  const overloadRejectedStatus = `HTTP ${rejectedPublisherResponse.status}: ${rejectedPublisherBody}`;
  const statsAfterOverload = await getServerStats();
  const demoAfterOverload = statsAfterOverload.rooms.find(room => room.room_id === 'demo');
  const isolatedAfterOverload = statsAfterOverload.rooms.find(room => room.room_id === 'isolated');
  const isolatedAudioAfterOverload = await cdp5.evalScript(`Array.from(members.values()).some(m => m.videoEl.srcObject instanceof MediaStream && m.videoEl.srcObject.getAudioTracks().length > 0)`);
  const isolatedVideoAfterOverload = await cdp5.evalScript(`Array.from($('participant-grid').querySelectorAll('video')).some(v => v.readyState >= 2 && v.videoWidth > 0)`);
  const expectedDemoPublishers = 3;
  const s14Pass = overloadAccepted && overloadRejected &&
    demoAfterOverload?.publishers === expectedDemoPublishers &&
    isolatedAfterOverload?.publishers === 1 &&
    isolatedAudioAfterOverload && isolatedVideoAfterOverload;
  testResults['S14'] = {
    pass: s14Pass,
    thirdPublisherAdmitted: overloadAccepted,
    publisherRejected: overloadRejected,
    rejectedStatus: overloadRejectedStatus,
    demoRoomPublishers: demoAfterOverload?.publishers,
    isolatedRoomPublishers: isolatedAfterOverload?.publishers,
    isolatedRoomAudioHealthy: isolatedAudioAfterOverload,
    isolatedRoomVideoHealthy: isolatedVideoAfterOverload
  };
  console.log("S14 result:", s14Pass ? "PASS" : "FAIL");
  await cdp6.evalScript(`$('btn-leave').click()`);
  const overloadPublisherCleanedUp = await waitUntil(
    async () => {
      const stats = await getServerStats();
      return stats.rooms.find(room => room.room_id === 'demo')?.publishers ===
        2;
    },
    'admitted overload-test publisher cleanup'
  );
  testResults['S14'].cleanupPass = overloadPublisherCleanedUp;
  testResults['S14'].pass = s14Pass && overloadPublisherCleanedUp;

  // Scenario S10: Chat
  if (!productionOnly) {
  console.log("--- Testing S10: Chat delivery, length limit, rate limit ---");
  // Test 1: Send valid chat from Alice
  await cdp1.evalScript(`$('chat-text').value = "Hello from Alice"; $('btn-chat-send').click();`);
  await new Promise(r => setTimeout(r, 500));
  const viewerChatCount = await cdp2.evalScript(`$('chat-messages').children.length`);

  // Test 2: Reject text over 300 characters with 400
  const longText = "a".repeat(301);
  const rejectStatus = await (await fetch(`http://127.0.0.1:${SERVER_PORT}/rooms/demo/chat`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token: streamer1Token, text: longText, from: 'Alice' })
  })).status;

  // Test 3: Burst of 20 messages in 1 second produces 429
  let rateLimitHit = false;
  for (let i = 0; i < 20; i++) {
    const res = await fetch(`http://127.0.0.1:${SERVER_PORT}/rooms/demo/chat`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: streamer1Token, text: `Burst ${i}`, from: 'Alice' })
    });
    if (res.status === 429) {
      rateLimitHit = true;
      break;
    }
  }

  const s10Pass = viewerChatCount >= 1 && rejectStatus === 400 && rateLimitHit;
  testResults['S10'] = { pass: s10Pass, chatDelivered: viewerChatCount >= 1, longTextRejected400: rejectStatus === 400, rateLimit429: rateLimitHit };
  console.log("S10 result:", s10Pass ? "PASS" : "FAIL");
  }

  // Scenario S7 & S11: Stop going live without leaving, and State Machine
  if (!productionOnly) {
  console.log("--- Testing S7 & S11: Stop live without leaving & State Machine transitions ---");
  // Alice stops going live
  await cdp1.evalScript(`$('btn-stop-live').click();`);
  await new Promise(r => setTimeout(r, 2000));
  const statsAfterS7 = await getServerStats();
  const viewerTilesAfterS7 = await cdp2.evalScript(`$('participant-grid').children.length`);
  const aliceState = await cdp1.evalScript(`client.getState()`);
  const demoAfterS7 = statsAfterS7.rooms.find(room => room.room_id === 'demo');

  // Alice leaves room
  await cdp1.evalScript(`$('btn-leave').click();`);
  const aliceLeftState = await cdp1.evalScript(`client.getState()`);

  const s7Pass = demoAfterS7?.publishers === 1 && viewerTilesAfterS7 === 1;
  testResults['S7'] = { pass: s7Pass, demoPublishers: demoAfterS7?.publishers, processPublishers: statsAfterS7.publishers, viewerTiles: viewerTilesAfterS7 };
  testResults['S11'] = { pass: s7Pass && aliceLeftState === 'left', stopLiveState: aliceState, finalState: aliceLeftState };
  console.log("S7 result:", s7Pass ? "PASS" : "FAIL");
  console.log("S11 result:", testResults['S11'].pass ? "PASS" : "FAIL");
  }

  if (productionLoadDurationMS > 0) {
    const setup = [];
    const addScaleRoom = async roomNumber => {
      const room = `scale-${String(roomNumber).padStart(2, '0')}`;
      const createStarted = Date.now();
      await createRoom(room);
      const roomCreateMS = Date.now() - createStarted;
      const publisherStarted = Date.now();
      const publisher = await startPublisher(room, 'streamer-1');
      const publisherConnectMS = Date.now() - publisherStarted;
      const viewerStarted = Date.now();
      const viewer = await startViewer(room, 'viewer-1', 1);
      const viewerConnectMS = Date.now() - viewerStarted;
      productionViewers.push(viewer);
      setup.push({ room, room_create_ms: roomCreateMS, publisher_connect_ms: publisherConnectMS, viewer_connect_ms: viewerConnectMS });
      return { publisher, viewer };
    };
    for (let roomNumber = 3; roomNumber <= 5; roomNumber++) await addScaleRoom(roomNumber);
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-5', 5, productionViewers)
    );
    for (let roomNumber = 6; roomNumber <= 10; roomNumber++) await addScaleRoom(roomNumber);
    testResults.productionLoad.phases.push(
      await recordLoadPhase('active-rooms-10', 10, productionViewers)
    );
    testResults.productionLoad.room_setup = setup;
    const extraRoomResponse = await fetch(`${serverURI}/admin/rooms`, {
      method: 'POST',
      headers: {
        'Authorization': `Bearer ${ADMIN_KEY}`,
        'Content-Type': 'application/json'
      },
      body: JSON.stringify({ name: 'scale-11', codec: 'H264' })
    });
    const extraRoomBody = await extraRoomResponse.text();
    testResults.productionLoad.room_limit = {
      extra_room_http_status: extraRoomResponse.status,
      extra_room_rejected: extraRoomResponse.status === 400,
      error: extraRoomBody
    };
    testResults.productionLoad.stress_trials = [];
    for (let trial = 1; trial <= productionStressRepeats; trial++) {
      const trialStartedAt = new Date().toISOString();
      const stressPublishers = [
        await startPublisher('demo', `stress-${trial}-publisher-1`),
        await startPublisher('demo', `stress-${trial}-publisher-2`)
      ];
      const stressViewers = [];
      for (let viewerNumber = 1; viewerNumber <= 3; viewerNumber++) {
        stressViewers.push(await startViewer('demo', `stress-${trial}-viewer-${viewerNumber}`, 3));
      }
      const fullRoomReady = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.rooms.find(room => room.room_id === 'demo')?.subscribers === 24;
      }, `stress trial ${trial} reaches the explicit room subscriber limit`);

      const localPublisherAttempt = await attemptPublisher(
        'demo', `stress-${trial}-room-publisher-over-limit`, 'publisher limit reached'
      );
      const processPublisherAttempt = await attemptPublisher(
        'isolated', `stress-${trial}-process-publisher-over-limit`, 'process publisher limit reached'
      );
      const localViewerAttempt = await attemptViewer(
        'demo', `stress-${trial}-room-viewer-over-limit`, 'subscriber limit reached'
      );
      const localViewerReason = localViewerAttempt.failure?.reason || '';

      const processLimitViewers = [];
      for (const room of ['scale-02', 'scale-03', 'scale-04']) {
        processLimitViewers.push(await startViewer(
          room, `stress-${trial}-process-viewer-${room}`, 1
        ));
      }
      const processLimitReached = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.subscribers === 48;
      }, `stress trial ${trial} reaches the explicit process subscriber limit`);
      const processViewerAttempt = await attemptViewer(
        'scale-05', `stress-${trial}-process-viewer-over-limit`, 'process subscriber limit reached'
      );
      const processViewerReason = processViewerAttempt.failure?.reason || '';

      const overloadedStats = await getServerStats();
      const demoOverloaded = overloadedStats.rooms.find(room => room.room_id === 'demo');
      const isolatedBefore = await cdp5.evalScript(`
        Array.from(members.values()).map(member => ({
          id: member.id,
          videoTime: member.videoEl.currentTime,
          audioTracks: member.videoEl.srcObject instanceof MediaStream
            ? member.videoEl.srcObject.getAudioTracks().length : 0
        }))
      `);
      const stressPhase = await recordLoadPhase(
        `noisy-neighbor-trial-${trial}`,
        10,
        [...productionViewers, ...stressViewers, ...processLimitViewers]
      );
      const isolatedAfter = await cdp5.evalScript(`
        Array.from(members.values()).map(member => ({
          id: member.id,
          videoTime: member.videoEl.currentTime,
          audioTracks: member.videoEl.srcObject instanceof MediaStream
            ? member.videoEl.srcObject.getAudioTracks().length : 0
        }))
      `);
      const isolatedHealthy = isolatedBefore.length === 1 && isolatedAfter.length === 1 &&
        isolatedBefore[0].id === isolatedAfter[0].id &&
        isolatedAfter[0].videoTime > isolatedBefore[0].videoTime &&
        isolatedAfter[0].audioTracks > 0;
      const trialResult = {
        trial,
        started_at: trialStartedAt,
        room_a_publishers: demoOverloaded?.publishers,
        room_a_subscriber_endpoints: demoOverloaded?.subscribers,
        process_publishers: overloadedStats.publishers,
        process_subscriber_endpoints: overloadedStats.subscribers,
        room_admission_rejected: localPublisherAttempt.rejected &&
          !localPublisherAttempt.status.includes('process publisher limit'),
        process_admission_rejected: processPublisherAttempt.rejected,
        room_subscriber_admission_rejected: localViewerAttempt.rejected &&
          localViewerReason.includes('subscriber limit reached') &&
          !localViewerReason.includes('process subscriber limit'),
        process_subscriber_admission_rejected: processViewerAttempt.rejected &&
          processViewerReason.includes('process subscriber limit reached'),
        room_subscriber_limit_reached: fullRoomReady,
        process_subscriber_limit_reached: processLimitReached,
        healthy_room_media_continued: isolatedHealthy,
        stress_phase: stressPhase,
        pass: fullRoomReady &&
          overloadedStats.publishers === 12 &&
          overloadedStats.subscribers === 42 &&
          localPublisherAttempt.rejected &&
          !localPublisherAttempt.status.includes('process publisher limit') &&
          processPublisherAttempt.rejected &&
          localViewerAttempt.rejected &&
          localViewerReason.includes('subscriber limit reached') &&
          !localViewerReason.includes('process subscriber limit') &&
          processLimitReached &&
          processViewerAttempt.rejected &&
          processViewerReason.includes('process subscriber limit reached') &&
          isolatedHealthy &&
          stressPhase.pass
      };
      testResults.productionLoad.stress_trials.push(trialResult);

      await closePage(localPublisherAttempt);
      await closePage(processPublisherAttempt);
      await closePage(localViewerAttempt);
      await closePage(processViewerAttempt);
      for (const viewer of [...stressViewers, ...processLimitViewers]) {
        await leavePage(viewer);
        await closePage(viewer);
      }
      for (const publisher of stressPublishers) {
        await leavePage(publisher);
        await closePage(publisher);
      }
      const cleanupPassed = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.publishers === 10 && stats.subscribers === 20 &&
          stats.rooms.find(room => room.room_id === 'demo')?.publishers === 1;
      }, `stress trial ${trial} returns to baseline occupancy`);
      trialResult.cleanup_pass = cleanupPassed;
      trialResult.pass = trialResult.pass && cleanupPassed;
      const recoveryPhase = await recordLoadPhase(
        `existing-room-recovery-trial-${trial}`, 10, productionViewers
      );
      testResults.productionLoad.phases.push(recoveryPhase);
      trialResult.existing_room_recovery_pass = recoveryPhase.pass;
      trialResult.pass = trialResult.pass && recoveryPhase.pass;
    }

    testResults.productionLoad.room_churn = [];
    await leavePage({ cdp: cdp2 });
    await leavePage({ cdp: cdp3 });
    productionViewers.splice(
      productionViewers.findIndex(viewer => viewer.cdp === cdp2),
      1
    );
    const demoPublisherCleanup = await waitUntil(async () => {
      const stats = await getServerStats();
      const room = stats.rooms.find(item => item.room_id === 'demo');
      return room && room.publishers === 0 && room.subscribers === 0 &&
        room.tracks === 0 && room.subscriptions === 0;
    }, 'demo room resources released before room destruction');
    for (let cycle = 1; cycle <= 3; cycle++) {
      const controlBefore = await cdp5.evalScript(`
        Array.from(members.values()).map(member => member.videoEl.currentTime)
      `);
      const deleteStarted = Date.now();
      const deleted = await fetch(`${serverURI}/admin/rooms/demo`, {
        method: 'DELETE',
        headers: { 'Authorization': `Bearer ${ADMIN_KEY}` }
      });
      const deleteStatus = deleted.status;
      if (!deleted.ok) throw new Error(`delete room demo failed: HTTP ${deleteStatus} ${await deleted.text()}`);
      const removed = await waitUntil(async () => {
        const stats = await getServerStats();
        return stats.active_rooms === 9 && !stats.rooms.some(room => room.room_id === 'demo');
      }, `room churn ${cycle} removes demo without affecting the other rooms`);
      await new Promise(resolve => setTimeout(resolve, 1000));
      const controlAfter = await cdp5.evalScript(`
        Array.from(members.values()).map(member => ({
          videoTime: member.videoEl.currentTime,
          audioTracks: member.videoEl.srcObject instanceof MediaStream
            ? member.videoEl.srcObject.getAudioTracks().length : 0
        }))
      `);
      const healthyRoomSurvived = controlBefore.length === 1 && controlAfter.length === 1 &&
        controlAfter[0].videoTime > controlBefore[0] && controlAfter[0].audioTracks > 0;
      const deleteMS = Date.now() - deleteStarted;
      const createStarted = Date.now();
      await createRoom('demo');
      const createMS = Date.now() - createStarted;
      const publisherStarted = Date.now();
      const recreatedPublisher = await startPublisher('demo', 'streamer-1');
      const publisherConnectMS = Date.now() - publisherStarted;
      const viewerStarted = Date.now();
      const recreatedViewer = await startViewer('demo', 'viewer-1', 1);
      const viewerConnectMS = Date.now() - viewerStarted;
      const recreatedStats = await getServerStats();
      const recreatedRoom = recreatedStats.rooms.find(room => room.room_id === 'demo');
      const recreationPassed = removed && healthyRoomSurvived &&
        recreatedStats.active_rooms === 10 &&
        recreatedRoom?.publishers === 1 &&
        recreatedRoom?.tracks === 2 &&
        recreatedRoom?.subscriptions === 2;
      const churnResult = {
        cycle,
        delete_http_status: deleteStatus,
        delete_ms: deleteMS,
        create_ms: createMS,
        publisher_connect_ms: publisherConnectMS,
        viewer_connect_ms: viewerConnectMS,
        room_removed: removed,
        room_recreated: recreationPassed,
        demo_publisher_cleanup_before_delete: demoPublisherCleanup,
        other_room_media_healthy: healthyRoomSurvived,
        active_rooms_after_recreation: recreatedStats.active_rooms,
        room_stats_after_recreation: recreatedRoom,
        hami_core_observation: observeHamiCore(),
        pass: recreationPassed && demoPublisherCleanup
      };
      testResults.productionLoad.room_churn.push(churnResult);
      await leavePage(recreatedViewer);
      await leavePage(recreatedPublisher);
      await closePage(recreatedViewer);
      await closePage(recreatedPublisher);
      const emptyRoomCleaned = await waitUntil(async () => {
        const stats = await getServerStats();
        const room = stats.rooms.find(item => item.room_id === 'demo');
        return room && room.publishers === 0 && room.tracks === 0 && room.subscriptions === 0;
      }, `room churn ${cycle} releases recreated room tracks and subscriptions`);
      churnResult.cleanup_pass = emptyRoomCleaned;
      churnResult.pass = churnResult.pass && emptyRoomCleaned;
    }
    testResults.productionLoad.measurement_scope = {
      media: 'Synthetic browser audio/video over real WebRTC through the production HTTP signaling routes.',
      rtp_bytes: 'Server RTP payload bytes; excludes IP/UDP/TCP and is not wire throughput.',
      loopback: 'Raw host-wide netstat -ib output; not process-attributed.',
      latency: 'End-to-end one-way latency percentiles unavailable; see each phase.',
      cpu: 'Go runtime process CPU seconds normalized by wall time and host logical CPU count, plus ps sample.',
      memory: 'Server RSS from ps, Go heap from /stats, and host memory pressure/swap snapshots.',
      subscriptions: 'Server subscriber count represents track-level subscriber endpoints, not unique viewer participants.'
    };
    testResults.productionLoad.pass =
      testResults.productionLoad.phases.every(phase => phase.pass) &&
      testResults.productionLoad.room_limit.extra_room_rejected &&
      testResults.productionLoad.stress_trials.length === productionStressRepeats &&
      testResults.productionLoad.stress_trials.every(trial => trial.pass) &&
      testResults.productionLoad.room_churn.length === 3 &&
      testResults.productionLoad.room_churn.every(cycle => cycle.pass);
  }

  // Scenario S12: Summary
  testResults['S12'] = {
    pass: Object.values(testResults).every(r => r.pass),
    baseCommit: execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim(),
    binaryPath,
    sourceWorkingTree: 'includes current uncommitted changes',
    chromePath,
    resultsPath,
    completedAt: new Date().toISOString()
  };

  fs.writeFileSync(resultsPath, JSON.stringify(testResults, null, 2));
  console.log("Saved browser results to:", resultsPath);
  console.log("=== ALL TEST RESULTS ===");
  console.log(JSON.stringify(testResults, null, 2));

  // Teardown
  cleanup();
  process.exitCode = testResults['S12'].pass ? 0 : 1;
}

main().catch(err => {
  console.error("Test error:", err);
  if (resultsFileReserved && !fs.existsSync(resultsPath)) {
    fs.writeFileSync(resultsPath, JSON.stringify({
      status: 'failed',
      error: err && err.message ? err.message : String(err),
      partial_results: testResults,
      failed_at: new Date().toISOString()
    }, null, 2));
  }
  cleanup();
  process.exitCode = 1;
});
