// Things that must agree across the parts of Hami Live, and rules for its page.
// Fast, and without a browser; npm run test:e2e shows that the page works.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const app = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = file => fs.readFileSync(path.join(app, file), 'utf8');
const list = (folder, ending) => fs.readdirSync(path.join(app, folder), { recursive: true }).filter(name => name.endsWith(ending)).map(name => path.join(folder, name));

const html = read('web/index.html');
const page = list('web/js', '.js').map(file => [file, read(file)]);
const server = read('demo-server/server.mjs');
const activity = read('app/src/main/java/org/hamisystems/hamilive/MainActivity.java');
const manifest = read('app/src/main/AndroidManifest.xml');
const gradle = read('app/build.gradle.kts');

// One media engine: only hami-media-client makes connections.
for (const [file, source] of page) {
  assert.ok(!/new\s+(?:\w+\.)?(?:webkit)?RTCPeerConnection/.test(source), file + ' must leave connections to hami-media-client');
  assert.ok(!/\b(?:inner|outer)HTML\b|insertAdjacentHTML|document\.write|\beval\(|new Function/.test(source), file + ' must show text as text');
}
assert.match(read('web/js/main.js'), /from 'hami-media-client'/);
assert.equal(JSON.parse(read('package.json')).dependencies['hami-media-client'], 'file:../../..');

// The content security policy allows no inline code, so there must be none.
assert.ok(!/<script(?![^>]*\ssrc=)|<style|\son\w+=|\sstyle=/i.test(html), 'web/index.html must have no inline script or style');

// Browsers get the page from the server, Android from the app: with the same rules.
const joined = activity.replace(/"\s*\+\s*"/g, '');
const policy = /'Content-Security-Policy': "([^"]+)"/.exec(server)[1];
assert.ok(joined.includes('"' + policy + '"'), 'server.mjs and MainActivity.java must have the same content security policy');
const screens = /const SCREEN = \/\^\\\/(.+)\$\/;/.exec(server)[1].replaceAll('\\/', '/');
assert.ok(activity.includes('Pattern.compile("/' + screens.replace(/^\(\?:/, '(?:') + '")'), 'server.mjs and MainActivity.java must know the same addresses');
const files = [...html.matchAll(/(?:href|src)="(\/[^"]+)"/g)].map(match => match[1]);
for (const file of files) {
  assert.ok(activity.includes('"' + file + '"'), 'MainActivity.java does not serve ' + file);
  assert.ok(server.includes("'" + file.slice(1) + "'"), 'server.mjs does not serve ' + file);
}

// The app asks for what it needs, and for nothing else.
assert.deepEqual([...manifest.matchAll(/uses-permission android:name="android\.permission\.(\w+)"/g)].map(match => match[1]).sort(), ['CAMERA', 'INTERNET', 'MODIFY_AUDIO_SETTINGS', 'RECORD_AUDIO']);
assert.match(read('app/src/main/res/xml/network_security_config.xml'), /<base-config cleartextTrafficPermitted="false"/);
assert.match(activity, /setWebContentsDebuggingEnabled\(BuildConfig\.DEBUG\)/);

// Keys stay on the server.
for (const [file, source] of [...page, ['MainActivity.java', activity], ['build.gradle.kts', gradle]]) {
  assert.ok(!/HAMI_ADMIN_KEY|HAMI_SFU_/.test(source), file + ' must not know about the server\'s keys');
}

const { version } = JSON.parse(read('package.json'));
assert.ok(read('demo-server/app.mjs').includes("VERSION = '" + version + "'"), 'app.mjs must have version ' + version);
assert.ok(gradle.includes('versionName = "' + version + '"'), 'build.gradle.kts must have version ' + version);

console.log('Hami Live ' + version + ': the parts agree.');
