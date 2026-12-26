window.parseHamiServerURI = function (value) {
  const raw = typeof value === 'string' ? value.trim() : '';
  if (!raw) {
    throw new Error('Enter a complete server URI, including http:// or https://.');
  }
  let url;
  try {
    url = new URL(raw);
  } catch {
    throw new Error('Invalid server URI. For IPv6, use brackets, for example http://[2001:db8::1]:8080.');
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw new Error('Server URI must start with http:// or https://.');
  }
  if (url.pathname !== '/' || url.search || url.hash) {
    throw new Error('Enter the server base URI only, not a page URL or token link.');
  }
  return url.origin;
};

window.inspectHamiToken = function (token) {
  const payload = typeof token === 'string' ? token.split('.')[0] : '';
  if (!payload) return null;
  const base64 = payload.replace(/-/g, '+').replace(/_/g, '/');
  const padded = base64 + '='.repeat((4 - base64.length % 4) % 4);
  try {
    const bytes = Uint8Array.from(atob(padded), character => character.charCodeAt(0));
    return JSON.parse(new TextDecoder().decode(bytes));
  } catch {
    return null;
  }
};

// Return token if it can still join this room as this participant, else ''.
// Pages use it to join again without asking for the invite link a second time.
window.reusableHamiToken = function (token, room, subject) {
  const claims = window.inspectHamiToken(token);
  return claims && claims.room === room && claims.sub === subject &&
    claims.exp > Math.floor(Date.now() / 1000) ? token : '';
};

window.checkHamiServer = async function (serverURI, signal) {
  try {
    const response = await fetch(new URL('/health', serverURI), {
      cache: 'no-store',
      signal
    });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const health = await response.json();
    if (health.status !== 'ready') throw new Error('server did not report ready');
  } catch (error) {
    const detail = error.name === 'AbortError' ? 'request timed out after 8 seconds' : error.message;
    throw new Error(
      `HTTP check failed: ${detail}. Verify network access to ${serverURI}; media also needs the advertised UDP port range or TURN.`
    );
  }
};

window.requestBrowserToken = async function (role, subject, serverURL, room) {
  const serverURI = window.parseHamiServerURI(serverURL);
  const response = await fetch(new URL('/browser-token', serverURI), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ role, subject, room_id: room || undefined })
  });
  let result;
  try {
    result = await response.json();
  } catch {
    throw new Error(`Local token request failed (${response.status})`);
  }
  if (!response.ok) {
    const message = result && typeof result.error === 'string'
      ? result.error
      : `Local token request failed (${response.status})`;
    throw new Error(`${message}. Enter a token manually for remote servers.`);
  }
  if (typeof result.token !== 'string' || !result.token) {
    throw new Error('Local token response did not contain a token');
  }
  return result.token;
};
