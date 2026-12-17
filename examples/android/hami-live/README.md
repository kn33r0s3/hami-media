# Hami Live — independent application using Hami Media

Hami Live is the repository's customer-facing demo application. It owns its own interface, guest profiles, room catalogue, memberships and app-side room placement. It uses the repository's hami-media-client package as its only media client.

Hami Live does not implement WebRTC, signaling, a second SFU, or a media vendor integration. Publishing, subscription, room-member media discovery, chat transport, reconnect and leave are handled by the existing HamiClient API imported from the package.

## Customer experience

A customer opens Hami Live and can create an app account with a display name, email address, optional username and password, sign in with that email or username and password, or continue as a guest. The backend derives a unique app username from the email address when the customer does not provide one. Each account has its own stable Hami Live user ID and can create separate app sessions on different devices. They see a room directory, can join an available room, or name and start a room of their own. They never enter a server URL, media room ID, participant ID, Hami token, admin key, or HMAC secret.

The Android app is configured once by the app operator at build time with the Hami Live application backend origin. The app backend selects the Hami Media server. This demo currently configures one media server (primary); a later multi-server app can replace the placement policy behind the same app API without changing the customer experience.

## Architecture and ownership

- app/src/main/assets/index.html owns the customer-facing Hami Live interface and calls the HamiClient package.
- app/src/main/js/hami-live-entry.js imports HamiClient from hami-media-client. The Android Gradle build bundles the root package; no SDK copy is maintained in this app.
- demo-server/server.mjs is the application backend. It owns email/username account records, salted scrypt password hashes, temporary guest and account sessions, application room metadata, room membership, one-server placement, token issuance orchestration and the same-origin media HTTP proxy.
- demo-server/demo-database.json is the versioned sample seed: five illustrative profiles, five sample rooms and sample memberships. All seed users and rooms are explicitly marked as sample data.
- demo-server/data/demo-database.json is the runtime JSON store created on first start. It is ignored by Git so local users and room changes do not leak into the sample seed.
- app/src/main/java/org/hamisystems/hamilive/MainActivity.java is the Android WebView shell. It reads the app backend origin from the build configuration and supplies camera/microphone permission handling.

The backend creates media rooms through Hami's existing authenticated /admin/rooms API and mints browser-scoped media credentials, including short-lived TURN REST claims when configured, through the existing Hami executable's -mode=mint-browser-token command. It does not implement a second token format or sign media tokens in JavaScript.

The media HTTP proxy at /media/:serverId/* forwards Hami signaling and REST requests to the media server assigned to that app room. The demo registry contains one server named primary today; app-side room placement is the extension point for later nodes. WebRTC media still travels over the ICE-selected network path between the client and Hami Media; the HTTP proxy is not a UDP/TURN tunnel.

## Run the web demo

Requirements: Node.js 22 or newer, npm, and a built Hami Media executable with its server-side signing key.

From this directory:

~~~sh
npm install
npm run check
npm run build
cp demo-server/.env.example .env
~~~

Set the values in .env in the process environment (or export them in your service manager). Start the app backend:

~~~sh
set -a
. ./.env
set +a
npm run start:demo
~~~

Open the app backend origin in a browser. It serves Hami Live, its JSON-backed API and the HamiClient bundle from one origin. A reverse proxy should provide HTTPS in deployment. When binding beyond loopback, set `HAMI_LIVE_PUBLIC_URL` to that exact canonical HTTPS origin; the backend refuses a public bind without it so Host headers cannot choose the media URL or same-origin authority.

### Backend configuration

| Variable | Meaning |
|---|---|
| HAMI_LIVE_PUBLIC_URL | Required canonical HTTPS origin when HAMI_LIVE_HOST is not loopback. Set this to the public reverse-proxy origin; it anchors same-origin checks and HamiClient's media route instead of trusting request Host headers. |
| HAMI_LIVE_HOST | App backend bind address (default 0.0.0.0). |
| HAMI_LIVE_PORT | App backend port (default 18080). |
| HAMI_LIVE_DATABASE_PATH | Runtime JSON database path (default demo-server/data/demo-database.json). |
| HAMI_MEDIA_SERVER_ID | App-side name for the currently configured media server (default primary). |
| HAMI_MEDIA_PUBLIC_URL | Hami Media public HTTP(S) origin used by the app's media proxy and live presence checks. |
| HAMI_MEDIA_ADMIN_URL | Hami Media admin API origin. It may be a private management address. Defaults to the public URL. |
| HAMI_ADMIN_KEY | Server-only credential for Hami's existing authenticated room management API. |
| HAMI_MEDIA_BINARY | Path to the Hami Media executable, used by the existing token signer. |
| HAMI_SFU_HMAC_KEY_FILE | Server-only Hami token signing key file. |
| HAMI_SFU_ICE_PUBLIC_IP | Public IP advertised by the SFU for browser ICE candidates. It must route to the SFU host. |
| HAMI_SFU_ICE_PORT_MIN / HAMI_SFU_ICE_PORT_MAX | Public inbound UDP candidate range; open the full range at the host firewall, cloud firewall and upstream NAT. |
| HAMI_SFU_TURN_URL / HAMI_SFU_TURN_REST_SECRET_FILE | Optional reachable TURN relay and REST credential secret for NAT-restricted clients. |

Never copy HAMI_ADMIN_KEY or HAMI_SFU_HMAC_KEY_FILE contents into the app, the seed JSON, client JavaScript, logs, or a mobile build.

The app backend must receive the same ICE/TURN configuration indicators as the SFU so `/api/health` can distinguish control-plane readiness from media transport configuration. `mediaConfigured` means the app can mint a browser token, reach the ready SFU, authenticate the room-admin request, and use that token to read the members endpoint of a real SFU room. This catches a stale or mismatched HMAC key between the API and running SFU. Browser tokens carry TURN REST claims when TURN is configured. `publicIceConfigured` means the public IP and UDP range are present; `turnConfigured` reports TURN REST settings. `configured_not_verified` is not proof that the firewall, NAT, TURN listener, relay allocation or remote ICE path works. Hami Live disables publish/watch when public ICE configuration is absent instead of leaving users waiting on an impossible connection.

## Build the Android app

Set the app backend origin when building. It must be an HTTPS origin with no path, query or fragment.

With Gradle and the Android SDK installed, build from the repository root:

~~~sh
gradle -p examples/android/hami-live -PhamiLiveApiOrigin=https://live.example.com :app:assembleDebug
~~~

Alternatively, export HAMI_LIVE_API_ORIGIN and omit the -P argument. The repository now includes the Gradle wrapper launcher/JAR for Gradle 9.9.4; run `./gradlew app:assembleDebug`.

That is the only deployment endpoint supplied to the Android application. The media server URL, room placement, tokens and secrets remain owned by the app backend. A build with no configured app origin shows an operator configuration notice; it does not ask a customer to configure infrastructure.

## Morning portrait demo

The Hami Live demo is available on:

- Loopback: `http://127.0.0.1:18180`
- LAN: `http://192.168.254.32:18180`
- Public URL: none verified; the Quick Tunnel was HTTP/DNS 000 and HTTP signaling/UDP media are separate

Current process IDs: Hami SFU `67135` on TCP 8080, demo backend `70235` on TCP 18180, coturn `43409` on TCP/UDP 3478. Stop only processes started for this task with `kill 70235 67135 43409` if cleanup is needed; leave any pre-existing process on 18080 intact.

Host steps:

1. Open the loopback or LAN URL in a browser.
2. Continue as guest or sign in.
3. Create or open a room.
4. Join as host and publish the fake portrait source if a real camera is unavailable.

Viewer steps:

1. Open a second browser tab or same-Wi-Fi device.
2. Join the same room as viewer.
3. Verify portrait decoding, chat, mute/unmute, leave/rejoin and host-drop state from the live stats and evidence logs.

Phone: no adb device or emulator binary was available. Install the fresh APK manually:
`adb install -r -g app/build/outputs/apk/debug/app-debug.apk`, then open it and open the LAN URL. A phone camera remains unverified until installed and tested on-device.

Evidence: `evidence-20261215-night/` contains raw logs, screenshots, APK SHA, test counts and honest blockers.

## Product-ready browser proof table

| Area | Evidence status | Raw result |
|---|---|---|
| Host portrait 720x1280 | PASS synthetic/loopback | 252 encoded frames, ICE connected, fake-canvas labeled. |
| Viewer portrait decode | PASS synthetic/loopback | 389 decoded frames, 29.9955 fps, 720x1280, p99 50.1 ms. |
| Mute/unmute, leave/rejoin | PASS synthetic/loopback | Audio/video mute toggled; rejoin published; host/viewer leave completed. |
| Host drop/late join | PASS synthetic/loopback | Viewer post-drop publisher count 0 and late subscriber decoded live track. |
| Chat exact-once live 20+20 | PASS rebuilt bundle twice | Both sides sent/received 20 exact IDs; duplicate_events=0. |
| Co-host 2/5/10 decode | FAIL live | Seat approvals 9/10 pass; live multi-publisher media not measured twice. |
| Wrong/expired/wrong-room tokens | PASS | Wrong-room, wrong-token and expired token probes returned 401. |
| Seat 10 / 11th reject | PASS | 10 joins, 9 approvals, 10th approval 409 live/API. |
| Public tunnel | FAIL | Quick Tunnel DNS/HTTP 000; no public signaling/media claim. |
| TURN relay | FAIL | Coturn relay-only browser did not discover a video track. |
| 300 staged ramp | FAIL | No exact-mix, two-run, swapout-zero ramp evidence. |
| Android APK | PASS build / FAIL install | Fresh 947145-byte APK SHA-256 `48e59c5e7b09373f9b616bed9a2f9e83715732988a87d443184ee42c9000c08d`; no adb device/emulator available. |

## Demo data and production boundary

The seed JSON is for local demonstrations only. It uses example identities and rooms, not real accounts. Sample memberships and display profiles must never be interpreted as active viewers or active media publishers.

A room is labelled LIVE NOW only when the backend reads Hami Media's live member list and sees a publisher with an actual audio or video track. A sample room with no Hami publisher stays offline. Room creation provisions a real Hami media room first; only its application host can receive a publish token. A host token carries both `publish` and `subscribe` roles because the HamiClient room event stream requires subscribe permission while the user is publishing. Token refresh preserves that dual grant for the active host session. Viewers receive short-lived, room- and subject-scoped `subscribe`-only tokens.

The JSON runtime store is intentionally simple and single-process. Passwords are stored as salted scrypt hashes and never returned by account APIs, but this sample does not implement email verification, password reset/recovery, MFA, account linking, email verification, password reset/recovery, MFA, distributed session revocation across app instances, or distributed abuse controls. It is not a production identity provider, database, distributed session store, multi-writer store, or billion-user storage tier. For production, the application owner must replace it with durable transactional storage and a production identity service or fully reviewed account lifecycle (verified email, recovery, MFA, session revocation), reverse-proxy rate limits and abuse controls, backups, observability, and a tested high-availability app backend. The Hami Media SDK and HTTP API boundary remains the same.

This demo configures one Hami Media server. The mapping between an app room and its media server is app-owned. This does not implement cross-host SFU media migration or a multi-node Hami media data plane. Do not claim failover or capacity from the JSON demo.

## Validation and media reachability

npm run check verifies the package import boundary and runs the app backend's Node test suite. npm run build bundles the real root hami-media-client dependency.

The tests exercise app identities, sample data, room provisioning through the Hami admin API, publish/subscribe role enforcement, media token scope, proxy origin isolation and secret non-disclosure. They use a local fake Hami HTTP server for deterministic tests; they do not claim real network audio/video.

For real devices, the selected Hami Media deployment still needs HTTPS signaling, a publicly reachable ICE UDP range, correct routing/firewall rules, and TURN for restrictive networks. Prove audio and video between devices on separate networks before presenting the app as a working public live service. An HTTP-only preview gateway cannot carry SFU UDP or TURN media traffic.

The Hami Live app API wrapper aborts after 12 seconds. The `hami-media-client` SDK defaults to a 15-second HTTP request deadline (`requestTimeoutMs`, configurable up to 60 seconds). Publish and watch also have finite ICE and remote-track waits, so a signaling response is not shown as a successful live connection. See [`docs/public-media-deployment.md`](../../../docs/public-media-deployment.md) for the SFU UDP deployment contract.


## Named rooms, owners, co-hosts and viewers

A Hami Live room is a named audience space, not one publisher's private media session. The person who creates it is the **room owner** and receives the first host seat. A room has at most **10 approved host seats total**, including its owner (one owner plus up to nine co-hosts). Every approved host publishes with their own application identity into the same Hami room ID. Do not create a separate media room for each co-host.

Everyone else joins the named room as a viewer and receives a receive-only subscribe token. A viewer must first join the room and receive their receive-only session, then can request to join the stage. The backend rejects requests from users who have not joined. Only the room owner can approve or decline that request. Approval changes the app-side membership to host; only then will the app backend issue that user a publish+subscribe token for that same room. The viewer can then choose Join the stage and publish their own camera/microphone. A declined or pending viewer cannot publish.

The Hami Live viewer stage renders up to ten active host feeds simultaneously. It now uses one receive-only `HamiClient` subscription for the entire stage, with up to twenty selected tracks (one camera and one microphone track for each of ten publishers) over a single viewer PeerConnection. Hami Live maps each received track to its publisher tile using the exact publisher-scoped track metadata returned by HamiClient for that transceiver; it does not guess MID values from array positions or use a global track-ID lookup. Different publishers may reuse IDs such as `video`. The room-directory client remains separate for membership events and chat. All media still flows through the repository's `hami-media-client` package; the app does not create peer connections itself. Audio is muted by default and can be enabled for all stage tiles by the viewer. This removes the previous ten-PeerConnection-per-viewer multiplier, but it does not reduce media bitrate or forwarded track fanout. Five thousand viewers watching ten camera/microphone feeds would still mean up to 100,000 viewer-side track subscriptions; this is not a 5,000-viewer capacity claim. Real 2/5/10-host media decode still requires repeat device/network acceptance tests, and the SFU process must enforce `-max-room-publishers=10`.

Room cards identify the owner and show approved host seats versus current live publishers. The owner sees the pending co-host queue in the publisher studio. A room link such as /#room=room-id opens the same room for a viewer after sign-in. Leaving the studio stops that person's publisher; it does not create or delete the room. The owner can re-open their room from the directory.

### Enforcing the media limit

The app backend reserves no more than 10 approved host seats for one room and authorizes publishing only for the owner or an approved co-host. The Hami SFU must also enforce the hard active-publisher ceiling. Start the Hami serve process with:

~~~sh
hami-media -mode serve -serve-listen 0.0.0.0:8080 -max-room-publishers=10
~~~

Keep the process-wide max-publishers and max-subscribers limits set for the actual host. The per-room publisher flag does not increase those process-wide limits. Current default subscriber admission is not proof of the 5,000-viewer-per-room product target; that target still requires hardware-qualified capacity tests. Public ICE, reachable UDP and TURN configuration are also required before remote devices can exchange media.

This demo's JSON database is single-process sample storage. Its owner/host request workflow is application logic for the example; it is not a production identity service, transactional multi-instance database, distributed room placement service, or 5,000-viewer certification.


The room owner's studio shows the owner, approved co-host roster, live publisher count, and pending requests. An approved co-host can leave the stage and release their seat after HamiClient confirms the publisher leave. Closing a tab or losing network does not silently free an approved seat; the user must rejoin and leave cleanly. The current admin API does not terminate another user's active publisher, so this sample does not claim to provide an immediate owner-side kick.


### Preview-connected Android APK

The `.github/workflows/hami-live-preview-apk.yml` workflow is manual-only. In GitHub Actions, run **Hami Live connected test APK** and supply the exact HTTPS origin of the deployed Hami Live app backend. Before building, it requests `/api/health` and requires the app, Hami Media, public ICE and TURN configuration flags to be true. This is a configuration preflight, not proof that public UDP, TURN relay allocation or real device-to-device audio/video works. The standard CI artifact is explicitly named `hami-live-android-unconfigured-developer-shell-…`; it has no embedded app-service origin and is not a customer-ready APK. No default or temporary preview URL is used.

Hami Live media tokens are valid for one minute. The app-supplied `tokenProvider` refreshes HamiClient credentials as required. Co-host seat release is confirmed against Hami Media before the app frees the seat; if the media server cannot confirm publisher removal, the host seat remains reserved.
