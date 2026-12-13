import { readFileSync } from 'node:fs';
import { Script } from 'node:vm';

const htmlPath = new URL('../app/src/main/assets/index.html', import.meta.url);
const html = readFileSync(htmlPath, 'utf8');
const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)];

if (scripts.length !== 1) {
  throw new Error('Expected exactly one inline Hami Live application script.');
}
new Script(scripts[0][1], { filename: 'app/src/main/assets/index.html' });

if (!html.includes('HamiClient') || !html.includes('subscribeTracks')) {
  throw new Error('The app page is missing the HamiClient publish/subscribe integration.');
}
if (!html.includes('memberRefreshTimer = window.setInterval') ||
    !html.includes('watchButton.disabled = !hasVideoTrack') ||
    !html.includes("'WAITING FOR MEDIA'")) {
  throw new Error('The viewer must wait for real publisher video tracks and refresh room media readiness.');
}
if (!html.includes('mediaSessionGeneration') ||
    !html.includes("'PUBLISH FAILED' : 'VIEWER FAILED'") ||
    !html.includes('void cleanup(false).then')) {
  throw new Error('Terminal ICE failure must release the failed media session and return the user to setup.');
}
if (!html.includes('aspect-ratio:9/16') || !html.includes('width: {ideal: 720}') ||
    !html.includes('height: {ideal: 1280}')) {
  throw new Error('Hami Live must preserve its portrait 9:16 capture and viewing layout.');
}
if (/new\s+RTCPeerConnection\s*\(/.test(html)) {
  throw new Error('The app must not create its own WebRTC PeerConnection.');
}

const entry = readFileSync(new URL('../app/src/main/js/hami-live-entry.js', import.meta.url), 'utf8');
if (!/from\s+['"]hami-media-client['"]/.test(entry)) {
  throw new Error('The app entrypoint must import the hami-media-client package.');
}
console.log('Hami Live frontend check: PASS (package import, inline script syntax, HamiClient boundary).');
