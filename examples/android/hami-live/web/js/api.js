// Requests to the Hami Live server.

export class Failure extends Error {
  constructor(code, message, status = 0, retryAfter = 0) {
    super(message);
    this.code = code;
    this.status = status;
    this.retryAfter = retryAfter;
  }
}

const OFFLINE = 'Hami Live cannot be reached. Please check your internet connection.';

// onSignedOut runs when the server does not know this session any more.
export const hooks = { onSignedOut: () => {} };

export async function api(method, path, body, { timeout = 12000 } = {}) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeout);
  let response;
  let answer;
  try {
    response = await fetch('/api' + path, {
      method,
      headers: method === 'GET' ? {} : { 'X-Hami-Live': '1', 'Content-Type': 'application/json' },
      body: method === 'GET' ? undefined : JSON.stringify(body || {}),
      credentials: 'same-origin',
      signal: controller.signal
    });
    answer = await response.json().catch(() => null);
  } catch {
    throw new Failure('OFFLINE', controller.signal.aborted ? 'Hami Live does not answer. Please try again.' : OFFLINE);
  } finally {
    clearTimeout(timer);
  }
  if (response.ok && answer) return answer;
  if (answer?.code === 'SESSION_REQUIRED') hooks.onSignedOut();
  throw new Failure(answer?.code || 'UNKNOWN', answer?.error || 'Hami Live has a problem. Please try again in a moment.', response.status, answer?.retryAfter);
}
