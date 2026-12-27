# API

Status: updated 9 Dec 2026. Covers the M7-H proof-harness API and the
browser-facing serve mode. The machine-readable serve-mode schema is
[`openapi.yaml`](../openapi.yaml). Independent API review remains owed.

## Deployment boundary

The M7-H listener is inherited by the child process from its local
harness and is loopback-only. Its process Bearer token authenticates that
parent process and must not be exposed to browsers.

The serve mode (`-mode=serve`) opens its own listener on `--serve-listen`
(default `127.0.0.1:8080`). Browser clients authenticate with HMAC
tokens (see `docs/api-auth.md`), not the process bearer token.

## Authentication

**M7-H mode:** Every endpoint takes the server's bearer token:
`Authorization: Bearer <token>` (passed on fd 4). Without it: **401**.

**Serve mode:** Browser media/state endpoints take an HMAC token in the JSON
request body (`"token"` field) or query parameter (`?token=`). Browser client
tokens are minted with `-mode=mint-browser-token` or by the loopback-only
development helper. Tokens are HMAC-SHA256 scoped to room, identity, roles,
and expiry — see `docs/api-auth.md`. A token may also carry
`publisher_scope: true` and a `publishers` array; the SFU then permits viewer
subscriptions only to those exact publisher IDs and filters member and
publisher-presence discovery accordingly. An absent scope keeps the legacy
room-wide behavior. `GET /metrics` is the exception: it requires the separate
server-side `HAMI_ADMIN_KEY` bearer credential.

For a same-machine browser test, `-mode=serve` also provides
`POST /browser-token` when its HTTP listener is bound to a loopback
address. The streamer and viewer pages request short-lived tokens
automatically when their token fields are empty. Publisher tokens grant
publish plus subscribe (needed for room events and chat); viewer tokens
grant subscribe only. Relay tokens carry relay plus subscribe and are for the
experimental direct-peer signaling path.
The endpoint accepts only same-origin requests with a loopback origin
and loopback client; servers listening on non-loopback addresses refuse
token minting.
Remote deployments should continue to issue tokens through the operator
CLI and provide them to the browser explicitly. The Hami Live backend sets
`-browser-token-publisher-scope=true` and passes its current allowlist with
`-browser-token-publishers=<comma-separated IDs>`; an explicitly empty list
denies every publisher. `/viewer` checks every requested key against the
signed scope before taking a subscriber slot or creating a PeerConnection.

## Browser signaling contract (serve mode)

One `serve` process owns a room registry and a separate media router per
room. The configured `HAMI_SFU_ROOM` (default `default`) is created at
startup; additional rooms are managed through the authenticated admin API.
Room IDs in browser signaling requests are optional for compatibility: when
omitted, the server uses the room claim in the token. If supplied, the room
must match that claim.

To mint a browser token for a non-default room, include `room_id`:

```json
{"room_id":"team-a","role":"publish","subject":"streamer-1"}
```

Room lifecycle endpoints are available only when `HAMI_ADMIN_KEY` is set to
at least 32 bytes. Send it as `Authorization: Bearer <admin-key>`:

| Method + path | Purpose |
|---|---|
| `POST /admin/rooms` | Create `{"name":"team-a","codec":"H264"}`. |
| `GET /admin/rooms` | List room IDs. |
| `DELETE /admin/rooms/{room}` | Close and remove that room and its media resources. |

`-max-rooms` bounds room count; `-max-publishers` and `-max-subscribers`
are process-wide admission limits. `-max-room-publishers` and
`-max-room-subscribers` optionally impose lower per-room limits. The room
count ceiling is an operational guard, not a measured capacity claim; see
the current limitations and benchmark status before choosing production
values.

### POST /publisher

Publish media tracks. Requires a publish token.

**Request:**
```json
{
  "room_id": "team-a",
  "publisher_id": "streamer-1",
  "offer": "<SDP offer string>",
  "token": "<HMAC publish token>",
  "display_name": "Alice"
}
```

**Response (200):**
```json
{
  "answer": "<SDP answer string>"
}
```

A publisher that joins again with the same identity replaces its previous
connection.

**Errors:** 400 (bad request), 401 (invalid token), 429 (join rate limit
reached), 503 (publisher limit reached, or no free UDP media port).

### POST /publisher/leave

Stop publishing without leaving the room. Removes the publisher's
tracks from every viewer. Requires a publish token.

**Request:**
```json
{
  "room_id": "team-a",
  "publisher_id": "streamer-1",
  "token": "<HMAC publish token>"
}
```

**Response (200):**
```json
{
  "left": "streamer-1"
}
```

### POST /viewer

Subscribe to a publisher's tracks. Requires a subscribe token.

**Request:**
```json
{
  "room_id": "team-a",
  "viewer_id": "viewer-1",
  "subscriber_id": "viewer-1-streamer-1",
  "key": {
    "publisher_id": "streamer-1",
    "track_id": "<video track id from GET /rooms/{room}/members>"
  },
  "offer": "<SDP offer string>",
  "token": "<HMAC subscribe token>"
}
```
`viewer_id` must match the subscribe token subject. `subscriber_id` is an
optional unique connection ID used when one viewer subscribes to multiple
publishers; older clients may omit it.

For multiple tracks or publishers, send `keys` instead of `key`. The server
uses one PeerConnection and one viewer lifecycle for the complete set. Keys
are ordered to match the viewer's receive transceivers. The browser SDK
requests its current rendition for each video track and leaves audio tracks
unlayered; `switchLayer` rebuilds the same selected track set at the requested
video rendition:
```json
{
  "room_id": "team-a",
  "viewer_id": "viewer-1",
  "subscriber_id": "viewer-1-pk",
  "keys": [
    {"publisher_id": "host-1", "track_id": "video-track", "layer": "top"},
    {"publisher_id": "host-1", "track_id": "audio-track"},
    {"publisher_id": "host-2", "track_id": "video-track", "layer": "top"},
    {"publisher_id": "host-2", "track_id": "audio-track"}
  ],
  "offer": "<SDP offer string>",
  "token": "<HMAC subscribe token>"
}
```
`keys` is bounded to 20 entries (up to ten camera tracks and ten microphone tracks). Duplicate track keys are ignored. The legacy
single `key` field remains supported for existing SDK and integration clients.
Direct protocol clients must create one receive transceiver per unique key in
the same order and with the corresponding audio/video kind; the answer's media
sections follow that request order. The browser SDK can resolve omitted kinds
from the authenticated room member list. When switching rendition, the SDK
preserves every selected track; audio remains subscribed and is not assigned a
video layer.

**Response (200):**
```json
{
  "answer": "<SDP answer string>"
}
```

The request waits up to 10 seconds for a track whose publisher is still
connecting. A waiting request holds no subscriber slot.

**Errors:** 400 (invalid request), 401 (invalid token), 403 (`subscriber_id`
belongs to another viewer or the token does not permit a requested publisher),
404 (publisher or track not found), 429 (join rate limit reached), 503
(subscriber limit reached, or no free UDP media port).

### POST /viewer/leave

Remove one viewer subscription. `room_id` is optional when the token already
identifies the room.

**Request:**
```json
{
  "room_id": "team-a",
  "viewer_id": "viewer-1",
  "subscriber_id": "viewer-1-streamer-1",
  "token": "<HMAC subscribe token>"
}
```

**Response (200):** `{"left":true}` when a subscription was removed;
`{"left":false}` when it was already absent.

### GET /rooms/{room}/members?token=\<subscribe-token\>

Returns the list of live publishers and their registered media tracks that the
token's publisher scope permits. Legacy tokens without a publisher scope keep
the room-wide response.
Track IDs are assigned by WebRTC at runtime; clients should select the
publisher's track whose `kind` is `video` rather than assuming a fixed ID.
Immediately after a publisher joins, its `tracks` list may still be empty
while its media tracks are being registered.

**Response (200):**
```json
{
  "members": [
    {
      "id": "streamer-1",
      "name": "Alice",
      "room": "default",
      "joined_at": "2026-11-26T12:00:00Z",
      "tracks": [
        {"id": "runtime-track-id", "kind": "video"},
        {"id": "runtime-audio-id", "kind": "audio"}
      ]
    }
  ]
}
```

### GET /rooms/{room}/events?token=\<subscribe-token\>

Server-Sent Events stream. Events:

- `publisher-joined` — data: `{"id":"...","name":"...","room":"...","joined_at":"...","tracks":[]}`. Scoped tokens receive this event only for permitted publisher IDs. Fetch the member list to discover tracks after registration.
- `publisher-left` — data: `{"id":"..."}`; scoped tokens receive it only for permitted publisher IDs.
- `chat` — data: `{"from":"...","text":"...","at":"..."}`
- `peer-signal` — direct-peer SDP offer/answer, delivered only to its
  intended recipient. Do not relay or log this event to other room members.
- `publisher-demand` — data:
  `{"publisher_id":"...","paused":[{"track_id":"...","layer":"middle"}],"expires_ms":15000}`.
  Only a stream opened with `&demand=1` and a publish token receives it, and
  only for the token's own subject. `paused` is the complete list of video that
  no viewer needs now; `layer` is absent without simulcast. The publisher may
  stop sending it, and must send it again when a later event omits it, after
  `expires_ms` without a new event, and when the stream ends. The server repeats
  a pause every 5 seconds. When a viewer subscribes, it sends a list without
  the layers that this viewer needs at once.

On connect, the last 50 chat messages are replayed.

### GET /rooms/{room}/peers?token=\<subscribe-token\>

Returns participants that currently have a live Hami peer-signaling event
stream. It is not the application's complete or persistent room-member list.
Relay capability is true when an active connection for that participant has
a signed relay role.

**Response (200):**
```json
{
  "self": "viewer-1",
  "peers": [
    {"id": "publisher-1", "can_relay": false},
    {"id": "relay-1", "can_relay": true}
  ]
}
```

### POST /rooms/{room}/peer-signal

Send an authenticated direct-peer SDP offer or answer through the room control
plane. Only SDP signaling traverses Hami; media and DataChannels are
peer-to-peer when ICE establishes a direct path. TURN can still carry media.

**Request:**
```json
{
  "token": "<HMAC token>",
  "to": "relay-1",
  "signal_id": "unique-signal-id",
  "kind": "offer",
  "sdp": "<SDP offer or answer>"
}
```

Offers require a publish or relay token. Answers require a subscribe-capable
token. The sender identity is derived from the signed token, not the request.
The target must have a live peer-signaling stream. The server forwards the
signal only to that recipient.

**Response (202):** `{"accepted":"unique-signal-id"}`

**Errors:** 400 (invalid target, signal ID, kind, or SDP), 401 (invalid role,
room, identity, or expiry), 409 (target offline), 429 (6,000/minute per client
IP or 600/minute per signed token subject), 503 (recipient signaling queue
unavailable/full).

The browser helper HamiDirectPeer is experimental. Its peer-tree planner is
not a server-enforced production relay scheduler. See
[agent integration](agent-integration.md) and
[known limitations](known-limitations.md).

### POST /rooms/{room}/chat

Send a chat message. Either publish or subscribe token accepted.

**Request:**
```json
{
  "token": "<HMAC token>",
  "id": "chat-message-001",
  "text": "Hello everyone!",
  "from": "Alice"
}
```

**Response (200):** `{"sent":"ok"}`

**Errors:** 400 (empty/oversized text, display label or message ID), 401 (bad token), 429 (rate limited). Message IDs are limited to 256 UTF-8 bytes and display labels to 128 UTF-8 bytes; text is limited to 300 bytes. `from` is a user-visible display label, not an authenticated identity claim.

### GET /health

**Response (200):** `{"status":"ready"}`

### GET /stats

The browser server returns aggregate counts without room names by default.
Send `Authorization: Bearer <admin-key>` to include the per-room breakdown.
Room IDs are otherwise available only through the authenticated room-management
API. This preserves the public aggregate stats response without disclosing the
room list.

**Example response (200; illustrative values), admin-authenticated:**
```json
{
  "active_rooms": 2,
  "publishers": 1,
  "subscribers": 2,
  "tracks": 3,
  "subscriptions": 2,
  "rtp_ingress_packets": 100,
  "rtp_ingress_payload_bytes": 24000,
  "rtp_forwarded_packets": 180,
  "rtp_forwarded_payload_bytes": 43200,
  "rtp_queue_drops": 0,
  "rtp_queue_depth": 0,
  "rtp_forward_write_samples": 180,
  "rtp_forward_write_mean_ns": 12000,
  "rtp_queue_wait_samples": 180,
  "rtp_queue_wait_mean_ns": 9000,
  "process_cpu_seconds": 18.7,
  "process_heap_alloc_bytes": 7340032,
  "process_goroutines": 42,
  "rooms": [
    {
      "room_id":"default","publishers":0,"subscribers":0,"tracks":0,"subscriptions":0,
      "rtp_ingress_packets":0,"rtp_ingress_payload_bytes":0,
      "rtp_forwarded_packets":0,"rtp_forwarded_payload_bytes":0,
      "rtp_queue_drops":0,"rtp_queue_depth":0,
      "rtp_forward_write_samples":0,"rtp_forward_write_mean_ns":0,
      "rtp_queue_wait_samples":0,"rtp_queue_wait_mean_ns":0
    },
    {
      "room_id":"team-a","publishers":1,"subscribers":2,"tracks":3,"subscriptions":2,
      "rtp_ingress_packets":100,"rtp_ingress_payload_bytes":24000,
      "rtp_forwarded_packets":180,"rtp_forwarded_payload_bytes":43200,
      "rtp_queue_drops":0,"rtp_queue_depth":0,
      "rtp_forward_write_samples":180,"rtp_forward_write_mean_ns":12000,
      "rtp_queue_wait_samples":180,"rtp_queue_wait_mean_ns":9000
    }
  ]
}
```

Without an admin key, the same response contains aggregate fields and
`"rooms": null`.
Ingress/forwarded byte counters cover RTP payload bytes, not IP/UDP/RTP headers.
Write and queue-wait means are cumulative per-room averages since process start;
queue depth is a snapshot. CPU seconds, heap allocation, and goroutine count are
process-wide snapshots and are not room-attributed. These counters do not provide
latency percentiles or establish sustained media capacity by themselves.

## M7-H Endpoints (all on the fd-3 listener, loopback by deployment)

| Method + path | Purpose |
|---|---|
| `GET /health` | `{"status":"ready"}`. Returns ready unconditionally — it does not check dependencies (job 14.4 partial). |
| `POST /publisher` | Publish a track (offer/answer exchange). |
| `GET /publisher/ready` | Publisher readiness. |
| `POST /viewer` | Subscribe a viewer to a track. |
| `GET /stats` | Server stats (rooms, publishers, viewers, forwarding counts). |
| `GET /receive-stats` | Publisher receive statistics. |
| `GET /heap-profile` | Go heap profile (bounded, local file). |
| `GET /goroutine-profile` | Goroutine profile (local file only). |
| `GET /cpu-profile` | CPU profile, bounded duration (max enforced, rejects over-limit requests). |
| `POST /cleanup` | Remove stale publishers/tracks; returns cleanup verification. |
| `POST /shutdown` | Graceful shutdown. |
| `GET /metrics` | Prometheus metrics on the inherited loopback listener; no M7-H Bearer token. |

## Metrics endpoints

In browser `serve` mode, `GET /metrics` is mounted on the serve listener and
requires `Authorization: Bearer <HAMI_ADMIN_KEY>`. It fails closed when the
key is not configured. Keep this key on trusted server-side infrastructure;
never put it in browser code or application bundles.

The separate proof/harness metrics listener enabled with
`-metrics-listen 127.0.0.1:9464` remains loopback-only and is rejected
otherwise (pinned by `TestMetricsEndpointIsLoopbackOnlyAndServesPrometheus`).
It exposes Prometheus `hami_sfu_rtp_*` metrics. The M7-H inherited listener's
`/metrics` route is also loopback-only and is not Bearer-protected.

## Request limits

- A browser signaling body may be at most 128 KiB (`maxServeRequestBytes`);
  a larger one gets 400 `request body exceeds 131072 bytes`. SDP and chat
  fields have stricter limits. The limit applies before the token is checked,
  because the token is inside the body.
- A client has 15 seconds to send a whole request, and an unused connection is
  closed after 3 minutes. Neither limit ends an open `/events` stream.
- `display_name` may be at most 256 bytes.
- Publisher and viewer joins are limited to 600 requests/minute per client IP
  and 60/minute per signed token subject. Peer signaling is limited to
  6,000/minute per client IP and 600/minute per signed token subject. Exceeding either
  limit returns 429. Use a stable application account identifier as the token
  subject when the per-account limit should correspond to an account.
- One token subject may hold 16 open `/events` streams in a room. A further
  stream closes the oldest one if that has been open for at least 30 seconds,
  and otherwise gets 429. Give each participant its own subject.
- The client IP is the connection's `RemoteAddr`. `X-Forwarded-For` is used only
  when that address is listed in `HAMI_TRUSTED_PROXY_CIDRS`. Without that
  setting, all requests through a reverse proxy share the proxy's IP limit.
- Chat messages are capped at 300 bytes and rate-limited at 120
  messages/minute per signed subject in each room and 6,000 messages/minute
  per IP.
- The production admin API supports room create/list/delete when the admin
  key is configured. Participant kick/mute/permission controls and webhooks
  are not exposed by the live admin handler.
- Direct peer signaling is implemented; it is a rendezvous/control path, not
  an SFU subscription or a production relay-tree orchestration service.

## Errors

Errors are JSON (`{"error": "..."}`), with `status` set to
`ABORTED-BY-HOST` when the host watchdog aborts a run (job 18.4).
