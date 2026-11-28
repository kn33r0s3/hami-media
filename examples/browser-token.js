window.requestBrowserToken = async function (role, subject, serverURL) {
  const response = await fetch(new URL('/browser-token', serverURL), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ role, subject })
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
