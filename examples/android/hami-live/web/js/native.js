// What the Android app can do beyond a browser. In a browser, the page does
// it as well as the browser allows.
const shell = globalThis.HamiNative;

export const isApp = Boolean(shell);

let lock = null;
let awake = false;

async function hold() {
  if (!awake || lock || document.visibilityState !== 'visible') return;
  try {
    lock = await navigator.wakeLock?.request('screen') ?? null;
    lock?.addEventListener('release', () => { lock = null; });
  } catch { /* the browser refused; the screen follows its usual settings */ }
}

// Keeps the screen on while somebody watches or is on air.
export function keepAwake(on) {
  awake = on;
  if (shell) return shell.keepAwake(on);
  if (on) hold();
  else lock?.release().catch(() => {});
}

if (!shell) globalThis.document?.addEventListener('visibilitychange', hold);

// Resolves to true if the link was only copied.
export async function share(title, url) {
  if (shell) {
    shell.share(title, url);
    return false;
  }
  if (navigator.share && matchMedia('(pointer: coarse)').matches) {
    try {
      await navigator.share({ title, url });
      return false;
    } catch (error) {
      if (error.name === 'AbortError') return false;
    }
  }
  await navigator.clipboard.writeText(url);
  return true;
}

// Has the person allowed the camera or the microphone already?
export async function allowed(device) {
  if (shell) return shell.allowed(device);
  try {
    return (await navigator.permissions.query({ name: device })).state === 'granted';
  } catch {
    return false; // this browser does not tell
  }
}

// Android does not ask again after a permission was refused twice.
export function openSettings() {
  shell?.openSettings();
}
