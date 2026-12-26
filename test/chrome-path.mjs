// Shared by every browser script: HAMI_E2E_CHROME wins, otherwise the newest
// Chromium in the Playwright cache, so a browser update cannot break them.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const cacheDirectory = process.env.PLAYWRIGHT_BROWSERS_PATH || (process.platform === 'darwin'
  ? path.join(os.homedir(), 'Library/Caches/ms-playwright')
  : path.join(os.homedir(), '.cache/ms-playwright'));
const macExecutable = 'Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const executables = process.platform === 'darwin'
  ? [`chrome-mac-arm64/${macExecutable}`, `chrome-mac-x64/${macExecutable}`]
  : ['chrome-linux64/chrome', 'chrome-linux/chrome'];

export function findChrome() {
  if (process.env.HAMI_E2E_CHROME) return process.env.HAMI_E2E_CHROME;
  let revisions = [];
  try {
    revisions = fs.readdirSync(cacheDirectory)
      .map(name => /^chromium-(\d+)$/.exec(name))
      .filter(Boolean)
      .sort((a, b) => Number(b[1]) - Number(a[1]));
  } catch {}
  for (const [directory] of revisions) {
    for (const executable of executables) {
      const candidate = path.join(cacheDirectory, directory, executable);
      if (fs.existsSync(candidate)) return candidate;
    }
  }
  throw new Error(`No Chromium found in ${cacheDirectory}; set HAMI_E2E_CHROME to its executable`);
}
