# Hami Node.js backend client

The package exposes ESM JavaScript with TypeScript declarations and has no
runtime dependencies. It supports Node.js 20 or later.

```ts
import { readFile } from 'node:fs/promises';
import { createClient } from 'hami-media-server-sdk';

const client = createClient({
  baseURL: process.env.HAMI_URL!,
  adminKey: process.env.HAMI_ADMIN_KEY,
  hmacKey: await readFile(process.env.HAMI_SFU_HMAC_KEY_FILE!),
});

await client.createRoom('team-a', 'H264');
const publishToken = client.issueToken('team-a', 'publisher-1', 'publish', 600);
```

Keep the admin key, HMAC key, and TURN REST secret on the backend; never send
them to a browser. Publish tokens also grant subscribe access for room events
and chat. The token format matches the Hami serve API HMAC-SHA256 verifier and
is limited to 24 hours. API calls use a
10-second timeout by default; set `timeoutMs` to override it. Non-success HTTP
responses throw `HamiAPIError` with the status and server error message.

Set `turnURL` and `turnRESTSecret` together to include Pion-compatible TURN
REST credentials in issued tokens:

```ts
const client = createClient({
  baseURL: process.env.HAMI_URL!,
  adminKey: process.env.HAMI_ADMIN_KEY,
  hmacKey: await readFile(process.env.HAMI_SFU_HMAC_KEY_FILE!),
  turnURL: process.env.HAMI_TURN_URL,
  turnRESTSecret: process.env.HAMI_TURN_REST_SECRET,
});
```

The TURN REST secret must contain at least 32 bytes and is backend-only. When
TURN credentials are enabled, token lifetimes are capped at 10 minutes. Do not
send the TURN REST secret to a browser; only the short-lived username and
credential are embedded in the signed token.

`revokeToken(token)` uses the authenticated admin API to deny that token on
future requests. The server stores only its SHA-256 fingerprint, bounded to
10,000 entries until the token expires; expired entries are pruned when
capacity is needed. Revocations are process-local
and are lost on restart; they do not terminate already-established peer
connections. Keep token TTLs short, and rotate the HMAC key to invalidate all
tokens during an incident.

The SDK covers room lifecycle, token issuance/revocation, health, and
statistics. It does not provide browser WebRTC functionality.
