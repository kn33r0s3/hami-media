import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { randomUUID } from 'node:crypto';

import { createClient } from '../sdk/node/index.js';

function required(name) {
  const value = process.env[name];
  if (!value || !value.trim()) throw new Error(`${name} is required`);
  return value;
}

function readSigningKey() {
  const keyFile = process.env.HAMI_SFU_HMAC_KEY_FILE;
  const keyValue = process.env.HAMI_SFU_HMAC_KEY;
  if (Boolean(keyFile) === Boolean(keyValue)) {
    throw new Error('Set exactly one of HAMI_SFU_HMAC_KEY_FILE or HAMI_SFU_HMAC_KEY');
  }
  return keyFile ? readFile(keyFile) : Buffer.from(keyValue, 'utf8');
}

function htmlEscape(value) {
  return value.replace(/[&<>"']/g, character => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  })[character]);
}

const mediaURL = new URL(process.env.HAMI_URL || 'http://127.0.0.1:8080');
if (!['http:', 'https:'].includes(mediaURL.protocol) ||
    !['localhost', '127.0.0.1', '[::1]'].includes(mediaURL.hostname) ||
    mediaURL.pathname !== '/' || mediaURL.search || mediaURL.hash) {
  throw new Error('This quickstart requires a loopback HAMI_URL base URI, such as http://127.0.0.1:8080');
}
const adminKey = required('HAMI_ADMIN_KEY');
if (Buffer.byteLength(adminKey) < 32) throw new Error('HAMI_ADMIN_KEY must be at least 32 bytes');

const client = createClient({
  baseURL: mediaURL.origin,
  adminKey,
  hmacKey: await readSigningKey(),
});
const room = `quickstart-${randomUUID()}`;
const publisherID = 'quickstart-publisher';
const viewerID = 'quickstart-viewer';

await client.createRoom(room, 'H264');
let dashboard;
let shuttingDown = false;

try {
  const publishToken = client.issueToken(room, publisherID, 'publish', 600);
  const viewerToken = client.issueToken(room, viewerID, 'subscribe', 600);
  const publisherLink = new URL('/examples/streamer.html', mediaURL);
  publisherLink.searchParams.set('room', room);
  publisherLink.searchParams.set('streamer_id', publisherID);
  publisherLink.hash = new URLSearchParams({ token: publishToken }).toString();
  const viewerLink = new URL('/examples/viewer.html', mediaURL);
  viewerLink.searchParams.set('room', room);
  viewerLink.searchParams.set('viewer_id', viewerID);
  viewerLink.hash = new URLSearchParams({ token: viewerToken }).toString();

  dashboard = createServer((request, response) => {
    if (request.method !== 'GET' || request.url !== '/') {
      response.writeHead(404);
      response.end('Not found');
      return;
    }
    response.writeHead(200, {
      'Cache-Control': 'no-store',
      'Content-Security-Policy': "default-src 'none'; base-uri 'none'; frame-ancestors 'none'",
      'Content-Type': 'text/html; charset=utf-8',
      'Referrer-Policy': 'no-referrer',
      'X-Content-Type-Options': 'nosniff',
    });
    response.end(`<!doctype html>
<html lang="en"><meta charset="utf-8"><title>Hami SDK quickstart</title>
<h1>Hami SDK quickstart</h1>
<p>Room: <code>${htmlEscape(room)}</code></p>
<p>Tokens expire in 10 minutes. Open the publisher first and allow camera/microphone access.</p>
<ul>
  <li><a href="${htmlEscape(publisherLink.href)}" target="_blank" rel="noopener noreferrer">Open camera publisher</a></li>
  <li><a href="${htmlEscape(viewerLink.href)}" target="_blank" rel="noopener noreferrer">Open viewer</a></li>
</ul>
<p>This local dashboard is bound to 127.0.0.1. Do not expose it to a network.</p>
</html>`);
  });
  dashboard.listen(0, '127.0.0.1');
  await new Promise((resolveListen, rejectListen) => {
    dashboard.once('listening', resolveListen);
    dashboard.once('error', rejectListen);
  });
  const { port } = dashboard.address();
  console.log(`Quickstart dashboard: http://127.0.0.1:${port}/`);
  console.log(`Temporary room ${room} will be deleted when this process exits.`);
} catch (error) {
  await client.deleteRoom(room).catch(cleanupError => {
    console.error('Failed to clean up quickstart room:', cleanupError.message);
  });
  throw error;
}

async function shutdown() {
  if (shuttingDown) return;
  shuttingDown = true;
  if (dashboard?.listening) {
    await new Promise(resolveClose => dashboard.close(resolveClose));
  }
  try {
    await client.deleteRoom(room);
    console.log(`Deleted temporary room ${room}.`);
  } catch (error) {
    console.error('Failed to delete quickstart room:', error.message);
    process.exitCode = 1;
  }
}

process.once('SIGINT', () => { void shutdown(); });
process.once('SIGTERM', () => { void shutdown(); });
