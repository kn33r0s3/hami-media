#!/usr/bin/env node
// Cross-platform (macOS, Linux, Windows) one-command launcher for hosting
// Hami Live or the standalone Hami Media examples on a personal PC or server.
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
export const REPO_ROOT = path.resolve(SCRIPT_DIR, '..');

export function parseArgs(argv) {
  const opts = {
    app: 'live',
    mode: 'public',
    port: null,
    mediaPort: null,
    publicUrl: '',
    publicIp: '',
    portMin: '30000',
    portMax: '30100',
    turnUrl: '',
    turnUsername: '',
    turnPassword: '',
    turnRestSecret: '',
    tunnel: 'auto',
    dryRun: false,
    help: false
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    const next = () => {
      if (i + 1 >= argv.length) throw new Error(`Missing value for ${arg}`);
      return argv[++i];
    };
    if (arg === '--help' || arg === '-h') opts.help = true;
    else if (arg === '--dry-run') opts.dryRun = true;
    else if (arg === '--lan') opts.mode = 'lan';
    else if (arg === '--public') opts.mode = 'public';
    else if (arg === '--local') opts.mode = 'local';
    else if (arg === '--no-tunnel') opts.tunnel = 'none';
    else if (arg === '--app') opts.app = next();
    else if (arg === '--mode') opts.mode = next();
    else if (arg === '--port') opts.port = Number(next());
    else if (arg === '--media-port') opts.mediaPort = Number(next());
    else if (arg === '--public-url') opts.publicUrl = next();
    else if (arg === '--public-ip') opts.publicIp = next();
    else if (arg === '--port-min') opts.portMin = next();
    else if (arg === '--port-max') opts.portMax = next();
    else if (arg === '--turn-url') opts.turnUrl = next();
    else if (arg === '--turn-username') opts.turnUsername = next();
    else if (arg === '--turn-password') opts.turnPassword = next();
    else if (arg === '--turn-rest-secret') opts.turnRestSecret = next();
    else if (arg === '--tunnel') opts.tunnel = next();
    else throw new Error(`Unknown argument: ${arg}`);
  }
  if (!['live', 'examples'].includes(opts.app)) {
    throw new Error(`--app must be "live" or "examples" (got ${opts.app})`);
  }
  if (!['public', 'lan', 'local'].includes(opts.mode)) {
    throw new Error(`--mode must be "public", "lan", or "local" (got ${opts.mode})`);
  }
  return opts;
}

export function detectLanIPv4(interfaces = os.networkInterfaces()) {
  const candidates = [];
  for (const [name, list] of Object.entries(interfaces || {})) {
    for (const entry of list || []) {
      if (!entry || entry.internal || entry.family !== 'IPv4') continue;
      if (entry.address.startsWith('169.254.')) continue;
      const priority = /^(en|eth|wlan|wl|wi-fi)/i.test(name) ? 0 : 1;
      candidates.push({ address: entry.address, priority });
    }
  }
  candidates.sort((a, b) => a.priority - b.priority);
  return candidates[0]?.address || '';
}

export async function detectPublicIPv4(fetchImpl = globalThis.fetch) {
  const res = await fetchImpl('https://api.ipify.org?format=text', { signal: AbortSignal.timeout(5000) });
  if (!res.ok) throw new Error(`Public IP lookup failed with HTTP ${res.status}`);
  const ip = (await res.text()).trim();
  if (net.isIPv4(ip) === false) throw new Error(`Public IP lookup returned invalid IPv4: ${ip}`);
  return ip;
}

function commandExists(name) {
  const checker = process.platform === 'win32' ? 'where' : 'which';
  const result = spawnSync(checker, [name], { stdio: 'ignore' });
  return result.status === 0;
}

function findFreePort(host, preferred) {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', err => {
      if (preferred !== 0 && err.code === 'EADDRINUSE') {
        findFreePort(host, 0).then(resolve, reject);
        return;
      }
      reject(err);
    });
    server.listen(preferred, host, () => {
      const addr = server.address();
      server.close(() => resolve(addr.port));
    });
  });
}

function ensureSecretFile(filePath, bytes = 32) {
  if (!fs.existsSync(filePath)) {
    fs.writeFileSync(filePath, randomBytes(bytes).toString('hex') + '\n', { mode: 0o600 });
  }
  return filePath;
}

export function buildHostPlan(opts, env = process.env, detected = {}) {
  const mediaPort = opts.mediaPort || (opts.app === 'examples' ? 8080 : 8090);
  const livePort = opts.port || 18090;
  const turnUrl = opts.turnUrl || env.HAMI_SFU_TURN_URL || '';
  const turnUsername = opts.turnUsername || env.HAMI_SFU_TURN_USERNAME || '';
  const turnPassword = opts.turnPassword || env.HAMI_SFU_TURN_PASSWORD || '';
  const turnPasswordFile = env.HAMI_SFU_TURN_PASSWORD_FILE || '';
  const turnRestSecret = opts.turnRestSecret || env.HAMI_SFU_TURN_REST_SECRET || '';
  const turnRestSecretFile = env.HAMI_SFU_TURN_REST_SECRET_FILE || '';

  const resolvedIP = opts.publicIp === 'auto'
    ? (detected.publicIp || '')
    : (opts.publicIp || env.HAMI_SFU_ICE_PUBLIC_IP || (opts.mode === 'lan' ? (detected.lanIp || '') : ''));

  const bindAll = opts.mode === 'lan' || (opts.mode === 'public' && Boolean(opts.publicUrl));
  const liveHost = bindAll ? '0.0.0.0' : '127.0.0.1';
  const mediaBind = opts.app === 'examples' && bindAll ? `0.0.0.0:${mediaPort}` : `127.0.0.1:${mediaPort}`;

  const childEnv = {
    ...env,
    HAMI_SFU_ROOM: opts.app === 'live' ? (env.HAMI_SFU_ROOM || 'live') : (env.HAMI_SFU_ROOM || 'demo'),
    HAMI_LIVE_HOST: liveHost,
    HAMI_LIVE_PORT: String(livePort),
    HAMI_MEDIA_PUBLIC_URL: `http://127.0.0.1:${mediaPort}`
  };

  if (resolvedIP) {
    childEnv.HAMI_SFU_ICE_PUBLIC_IP = resolvedIP;
    childEnv.HAMI_SFU_ICE_PORT_MIN = String(opts.portMin);
    childEnv.HAMI_SFU_ICE_PORT_MAX = String(opts.portMax);
    if (opts.mode === 'lan') {
      childEnv.HAMI_SFU_ICE_PRIVATE_NETWORK = 'true';
    }
  }
  if (turnUrl) childEnv.HAMI_SFU_TURN_URL = turnUrl;
  if (turnUsername) childEnv.HAMI_SFU_TURN_USERNAME = turnUsername;
  if (turnPassword) childEnv.HAMI_SFU_TURN_PASSWORD = turnPassword;
  if (turnPasswordFile) childEnv.HAMI_SFU_TURN_PASSWORD_FILE = turnPasswordFile;
  if (turnRestSecret) childEnv.HAMI_SFU_TURN_REST_SECRET = turnRestSecret;
  if (turnRestSecretFile) childEnv.HAMI_SFU_TURN_REST_SECRET_FILE = turnRestSecretFile;

  const hasStaticTurn = Boolean(turnUrl && turnUsername && (turnPassword || turnPasswordFile));
  const hasRestTurn = Boolean(turnUrl && (turnRestSecret || turnRestSecretFile));
  const hasTurn = hasStaticTurn || hasRestTurn;
  const hasPublicIce = Boolean(resolvedIP && opts.mode !== 'lan');

  return {
    app: opts.app,
    mode: opts.mode,
    mediaPort,
    livePort,
    liveHost,
    mediaBind,
    resolvedIP,
    hasTurn,
    hasPublicIce,
    mediaTransport: hasTurn
      ? 'TURN relay configured (works across NAT/CGNAT)'
      : hasPublicIce
        ? `Public ICE configured (${resolvedIP} UDP ${opts.portMin}-${opts.portMax})`
        : opts.mode === 'lan' && resolvedIP
          ? `LAN ICE configured (${resolvedIP} UDP ${opts.portMin}-${opts.portMax})`
          : 'Loopback-only ICE (remote media needs --turn-url or --public-ip with forwarded UDP)',
    env: childEnv
  };
}

function printHelp() {
  console.log(`Usage: node scripts/public-host.mjs [options]

Cross-platform (macOS, Linux, Windows) one-command launcher for Hami Live and Hami Media examples.

Options:
  --app live|examples       What to host (default: live)
  --public | --lan | --local  Network mode (default: public)
  --public-url <url>        Existing HTTPS URL (skips cloudflared/ngrok tunnel)
  --public-ip auto|<ip>     Public IPv4 for direct UDP ICE (use "auto" to look up)
  --port-min <n>            UDP ICE min port (default: 30000)
  --port-max <n>            UDP ICE max port (default: 30100)
  --turn-url <url>          TURN server URL (e.g. turn:relay.example:3478)
  --turn-username <user>    Static TURN username
  --turn-password <pass>    Static TURN password (or set HAMI_SFU_TURN_PASSWORD)
  --turn-rest-secret <sec>  TURN REST shared secret (or HAMI_SFU_TURN_REST_SECRET_FILE)
  --no-tunnel               Do not start cloudflared/ngrok automatically
  --port <n>                Preferred app port (examples: media port; live: web port)
  --media-port <n>          Preferred media SFU port (live mode)
  --dry-run                 Print resolved config without starting processes
`);
}

function ensureBuiltBinary() {
  const ext = process.platform === 'win32' ? '.exe' : '';
  const binPath = path.join(REPO_ROOT, 'hami-media' + ext);
  if (fs.existsSync(binPath)) return binPath;
  console.log('Building hami-media binary...');
  const res = spawnSync('go', ['build', '-o', binPath, '.'], { cwd: REPO_ROOT, stdio: 'inherit' });
  if (res.status !== 0) throw new Error('go build failed');
  return binPath;
}

async function waitForHttp(url, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.ok) return await res.json();
    } catch {}
    await new Promise(r => setTimeout(r, 400));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

async function startTunnel(targetPort) {
  if (commandExists('cloudflared')) {
    return new Promise((resolve, reject) => {
      const child = spawn('cloudflared', ['tunnel', '--no-autoupdate', '--url', `http://127.0.0.1:${targetPort}`], {
        stdio: ['ignore', 'pipe', 'pipe']
      });
      let logs = '';
      const onData = chunk => {
        logs += chunk.toString();
        const match = logs.match(/https:\/\/[a-z0-9-]+\.trycloudflare\.com/);
        if (match) resolve({ child, url: match[0] });
      };
      child.stdout.on('data', onData);
      child.stderr.on('data', onData);
      child.on('exit', code => reject(new Error(`cloudflared exited (${code})`)));
      setTimeout(() => reject(new Error('Timed out waiting for cloudflared URL')), 30000);
    });
  }
  throw new Error('cloudflared not found. Install cloudflared or pass --public-url <https://...>');
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    printHelp();
    return;
  }

  const detected = {};
  if (opts.mode === 'lan') {
    detected.lanIp = detectLanIPv4();
    if (!detected.lanIp && !opts.publicIp) {
      throw new Error('Could not detect a non-loopback LAN IPv4 address; pass --public-ip <lan-ip>');
    }
  }
  if (opts.publicIp === 'auto') {
    detected.publicIp = await detectPublicIPv4();
  }

  const plan = buildHostPlan(opts, process.env, detected);
  if (opts.dryRun) {
    console.log(JSON.stringify({
      app: plan.app,
      mode: plan.mode,
      mediaBind: plan.mediaBind,
      liveHost: plan.liveHost,
      livePort: plan.livePort,
      resolvedIP: plan.resolvedIP || null,
      hasTurn: plan.hasTurn,
      hasPublicIce: plan.hasPublicIce,
      mediaTransport: plan.mediaTransport
    }, null, 2));
    return;
  }

  const binPath = ensureBuiltBinary();
  const stateDir = opts.app === 'live'
    ? path.join(REPO_ROOT, 'examples/android/hami-live/.data')
    : fs.mkdtempSync(path.join(os.tmpdir(), 'hami-examples-host-'));
  fs.mkdirSync(stateDir, { recursive: true, mode: 0o700 });

  const hmacFile = ensureSecretFile(path.join(stateDir, 'hmac.key'));
  const adminFile = ensureSecretFile(path.join(stateDir, 'admin.key'));
  plan.env.HAMI_SFU_HMAC_KEY_FILE = hmacFile;
  plan.env.HAMI_ADMIN_KEY = fs.readFileSync(adminFile, 'utf8').trim();
  plan.mediaPort = await findFreePort('127.0.0.1', plan.mediaPort);
  plan.mediaBind = opts.app === 'examples' && plan.liveHost === '0.0.0.0'
    ? `0.0.0.0:${plan.mediaPort}`
    : `127.0.0.1:${plan.mediaPort}`;
  plan.env.HAMI_MEDIA_PUBLIC_URL = `http://127.0.0.1:${plan.mediaPort}`;

  const children = [];
  let tunnelChild = null;
  const stopAll = () => {
    if (tunnelChild) tunnelChild.kill('SIGTERM');
    for (const c of children) c.kill('SIGTERM');
  };
  process.on('SIGINT', () => { stopAll(); process.exit(0); });
  process.on('SIGTERM', () => { stopAll(); process.exit(0); });

  let targetPort = plan.mediaPort;
  let publicUrl = opts.publicUrl;
  let livePort = plan.livePort;

  if (opts.app === 'live') {
    livePort = await findFreePort(plan.liveHost, plan.livePort);
    plan.env.HAMI_LIVE_PORT = String(livePort);
    targetPort = livePort;
  }

  if (opts.mode === 'public' && !publicUrl && opts.tunnel !== 'none') {
    const tunnel = await startTunnel(targetPort);
    tunnelChild = tunnel.child;
    publicUrl = tunnel.url;
    if (opts.app === 'live') {
      plan.env.HAMI_LIVE_PUBLIC_URL = publicUrl;
    }
  } else if (opts.mode === 'lan' && !publicUrl && opts.app === 'live' && plan.resolvedIP) {
    plan.env.HAMI_LIVE_PUBLIC_URL = `http://${plan.resolvedIP}:${livePort}`;
  } else if (publicUrl && opts.app === 'live') {
    plan.env.HAMI_LIVE_PUBLIC_URL = publicUrl;
  }

  const sfu = spawn(binPath, ['-mode', 'serve', '-serve-listen', plan.mediaBind, '-max-room-publishers=10'], {
    cwd: REPO_ROOT,
    env: plan.env,
    stdio: 'inherit'
  });
  children.push(sfu);
  await waitForHttp(`http://127.0.0.1:${plan.mediaPort}/health`);

  if (opts.app === 'live') {
    const liveDir = path.join(REPO_ROOT, 'examples/android/hami-live');
    const app = spawn(process.execPath, ['demo-server/server.mjs'], {
      cwd: liveDir,
      env: plan.env,
      stdio: 'inherit'
    });
    children.push(app);
    await waitForHttp(`http://127.0.0.1:${livePort}/api/health`);
  }

  console.log('\n=== Hami Host Ready ===');
  console.log('App:             ' + opts.app);
  console.log('Mode:            ' + opts.mode);
  console.log('Media transport: ' + plan.mediaTransport);
  if (opts.app === 'live') {
    console.log('Local URL:       http://localhost:' + livePort);
    if (publicUrl) console.log('Public URL:      ' + publicUrl);
    else if (opts.mode === 'lan' && plan.resolvedIP) console.log('LAN URL:         http://' + plan.resolvedIP + ':' + livePort);
  } else {
    const base = publicUrl || (opts.mode === 'lan' && plan.resolvedIP ? `http://${plan.resolvedIP}:${plan.mediaPort}` : `http://localhost:${plan.mediaPort}`);
    console.log('Streamer:        ' + base + '/examples/streamer.html');
    console.log('Viewer:          ' + base + '/examples/viewer.html');
    console.log('Direct Peer:     ' + base + '/examples/direct-peer.html');
    console.log('Relay Tree:      ' + base + '/examples/relay-tree.html');
    console.log('Feed:            ' + base + '/examples/feed.html');
  }
  console.log('Press Ctrl+C to stop.\n');
}

const isMain = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  main().catch(err => {
    console.error('public-host error:', err.message);
    process.exit(1);
  });
}
