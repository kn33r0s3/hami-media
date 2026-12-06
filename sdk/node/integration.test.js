import assert from 'node:assert/strict';
import { spawn, execFile } from 'node:child_process';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { once } from 'node:events';

import { createClient } from './index.js';

const execFileAsync = promisify(execFile);
const repositoryRoot = resolve(fileURLToPath(new URL('../..', import.meta.url)));
const hmacKey = '0123456789abcdef0123456789abcdef';
const adminKey = 'integration-admin-key-with-at-least-32-bytes';

async function reservePort() {
  const net = await import('node:net');
  const server = net.createServer();
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();
  await new Promise((resolveClose, rejectClose) => {
    server.close(error => error ? rejectClose(error) : resolveClose());
  });
  return port;
}

async function waitForReady(client, child, readStderr) {
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`Hami server exited: ${readStderr()}`);
    try {
      await client.health();
      return;
    } catch {
      await new Promise(resolveDelay => setTimeout(resolveDelay, 100));
    }
  }
  throw new Error(`Hami server did not become ready: ${readStderr()}`);
}

const tempDir = await mkdtemp(join(tmpdir(), 'hami-node-sdk-'));
const binary = join(tempDir, 'hami-media');
let child;
let quickstartProcess;
let stderr = '';
try {
  await execFileAsync('go', ['build', '-o', binary, '.'], { cwd: repositoryRoot, maxBuffer: 8 << 20 });
  const port = await reservePort();
  child = spawn(binary, ['-mode=serve', `-serve-listen=127.0.0.1:${port}`], {
    cwd: repositoryRoot,
    env: { ...process.env, HAMI_ADMIN_KEY: adminKey, HAMI_SFU_HMAC_KEY: hmacKey },
    stdio: ['ignore', 'ignore', 'pipe'],
  });
  child.stderr.setEncoding('utf8');
  child.stderr.on('data', chunk => { stderr = (stderr + chunk).slice(-8192); });

  const client = createClient({
    baseURL: `http://127.0.0.1:${port}`,
    adminKey,
    hmacKey: `${hmacKey}\n`,
    timeoutMs: 2000,
  });
  await waitForReady(client, child, () => stderr);
  const room = 'node-sdk-integration';
  await client.createRoom(room, 'H264');
  assert.ok((await client.listRooms()).includes(room));

  const publishToken = client.issueToken(room, 'publisher-1', 'publish', 600);
  const chatResponse = await fetch(`http://127.0.0.1:${port}/rooms/${room}/chat`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token: publishToken, text: 'integration check', from: 'Node SDK test' }),
  });
  assert.equal(chatResponse.status, 200);

  const subscribeToken = client.issueToken(room, 'viewer-1', 'subscribe', 600);
  const membersResponse = await fetch(`http://127.0.0.1:${port}/rooms/${room}/members`, {
    headers: { Authorization: `Bearer ${subscribeToken}` },
  });
  assert.equal(membersResponse.status, 200);
  assert.equal((await membersResponse.json()).members.length, 0);

  const turnClient = createClient({
    baseURL: `http://127.0.0.1:${port}`,
    hmacKey,
    turnURL: 'turn:relay.example.test:3478',
    turnRESTSecret: 'turn-rest-secret-with-at-least-32-bytes',
    timeoutMs: 2000,
  });
  const turnToken = turnClient.issueToken(room, 'viewer-turn', 'subscribe', 3600);
  const turnMembersResponse = await fetch(`http://127.0.0.1:${port}/rooms/${room}/members`, {
    headers: { Authorization: `Bearer ${turnToken}` },
  });
  assert.equal(turnMembersResponse.status, 200);
  const unauthenticatedRevokeResponse = await fetch(`http://127.0.0.1:${port}/admin/tokens/revoke`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token: turnToken }),
  });
  assert.equal(unauthenticatedRevokeResponse.status, 401);
  await client.revokeToken(turnToken);
  await client.revokeToken(turnToken);
  const revokedMembersResponse = await fetch(`http://127.0.0.1:${port}/rooms/${room}/members`, {
    headers: { Authorization: `Bearer ${turnToken}` },
  });
  assert.equal(revokedMembersResponse.status, 401);

  const stats = await client.stats();
  assert.ok(stats.active_rooms >= 2);
  await client.deleteRoom(room);
  assert.equal((await client.listRooms()).includes(room), false);

  quickstartProcess = spawn(process.execPath, ['examples/sdk-quickstart.mjs'], {
    cwd: repositoryRoot,
    env: {
      ...process.env,
      HAMI_URL: `http://127.0.0.1:${port}`,
      HAMI_ADMIN_KEY: adminKey,
      HAMI_SFU_HMAC_KEY: hmacKey,
      HAMI_SFU_HMAC_KEY_FILE: '',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let quickstartOutput = '';
  let quickstartError = '';
  quickstartProcess.stdout.setEncoding('utf8');
  quickstartProcess.stderr.setEncoding('utf8');
  quickstartProcess.stdout.on('data', chunk => { quickstartOutput += chunk; });
  quickstartProcess.stderr.on('data', chunk => { quickstartError += chunk; });
  const dashboardURL = await new Promise((resolveDashboard, rejectDashboard) => {
    const deadline = setTimeout(() => rejectDashboard(new Error(`quickstart did not start: ${quickstartError}`)), 30_000);
    const inspect = () => {
      const match = quickstartOutput.match(/Quickstart dashboard: (http:\/\/127\.0\.0\.1:\d+\/)/);
      if (match) {
        clearTimeout(deadline);
        resolveDashboard(match[1]);
      }
    };
    quickstartProcess.stdout.on('data', inspect);
    quickstartProcess.once('exit', code => {
      clearTimeout(deadline);
      rejectDashboard(new Error(`quickstart exited with ${code}: ${quickstartError}`));
    });
    inspect();
  });
  const dashboardResponse = await fetch(dashboardURL);
  assert.equal(dashboardResponse.status, 200);
  const dashboardHTML = await dashboardResponse.text();
  const quickstartRoom = dashboardHTML.match(/<code>(quickstart-[^<]+)<\/code>/)?.[1];
  assert.ok(quickstartRoom, 'dashboard should expose the temporary room name');
  assert.match(dashboardHTML, /\/examples\/streamer\.html\?room=/);
  assert.match(dashboardHTML, /\/examples\/viewer\.html\?room=/);
  assert.match(dashboardHTML, /#token=/);

  const quickstartExited = once(quickstartProcess, 'exit');
  quickstartProcess.kill('SIGTERM');
  await quickstartExited;
  quickstartProcess = null;
  assert.equal((await client.listRooms()).includes(quickstartRoom), false);
  console.log('NODE SDK SERVER INTEGRATION PASS');
} finally {
  if (quickstartProcess && quickstartProcess.exitCode === null) {
    const quickstartExited = once(quickstartProcess, 'exit');
    quickstartProcess.kill('SIGTERM');
    await quickstartExited;
  }
  if (child && child.exitCode === null) {
    const exited = once(child, 'exit');
    child.kill('SIGTERM');
    await exited;
  }
  await rm(tempDir, { recursive: true, force: true });
}
