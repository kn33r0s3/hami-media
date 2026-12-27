# Hami Live

Live broadcasts with picture, sound and chat, for browsers and Android. Hami Live is an application; the
video runs on [Hami Media](../../../README.md), which it uses only through the `hami-media-client` package
and the media server's HTTP interface.

- **Viewers** find a broadcast, watch and chat, without an account.
- **Creators** go live from a browser or a phone, share a link, invite people to the stage (ten at most),
  open a room only for invited people, and moderate their chat.
- **The people who run it** see reports, end broadcasts and suspend accounts.

[CAPABILITIES.md](CAPABILITIES.md) says for each feature whether it is ready, what was tested, and what is
missing. In short: everything works on one computer and in an Android emulator. It has **not** been tested
with phones, on a public server, or with many viewers.

The creator studio's **Picture & effects** panel includes eight browser-rendered color looks and the
DeepAR Aviators sample. The color looks process the camera preview and publisher video through a canvas;
the original microphone track remains in the publisher path. Aviators loads the pinned DeepAR Web SDK
on demand and requires a DeepAR license authorized for the actual host. The studio does not save the
license value. The other 16 DeepAR catalogue entries are shown as unavailable because their licensed
effect files have not been supplied. Unit tests cover track selection and cleanup; they do not prove a
licensed DeepAR session. A local Chromium journey verifies that a canvas-captured look reaches a viewer
through the real local SFU while microphone audio continues; this does not prove public remote delivery.
The temporary public HTTPS preview does not expose the SFU's UDP media sockets.

## Try it on this computer

You need Go 1.26, Node.js 22.13 or newer, and npm. In the repository's main folder:

```bash
go build -o hami-media .
```

```bash
cd examples/android/hami-live && npm ci && npm run build
```

```bash
npm run dev
```

Open <http://localhost:18090>, create an account and go live. Open the same address in another browser to
watch. Browsers allow the camera only on `localhost` and on HTTPS addresses, so other devices need a real
[deployment](../../../deploy/README.md).

## Parts

| Folder | What it is |
|---|---|
| `web/` | The page: `index.html`, `app.css` and `js/`. Browsers and the Android app show the same page. |
| `demo-server/` | The application server: accounts, rooms, access, chat, moderation, storage. It needs no package besides Node.js. |
| `app/` | The Android app: one activity that shows the page and handles camera, microphone, links and the back button. |
| `test/` | End-to-end tests with a real browser and a real media server. |

`npm run build` puts the finished page into `app/build/generated/hamiLiveAssets`, for the server and for the
Android app. (`app/src/main/assets/index.html` is the page of the first version. Nothing uses it any more
except a server of that version that still runs from this folder.)

**Who owns what.** Hami Live owns accounts, rooms, access, chat and moderation. Hami Media owns media rooms,
connections, forwarding and media tokens. A room of Hami Live is permanent. Each broadcast of it gets its
own media room, named `hl-<installation>-<random>`, and `broadcasts.media_room` in the database connects
the two. When a broadcast ends, its media room is deleted, and old media tokens are worthless.

**Separate audiences on one stage.** Every stage publisher has its own audience policy: `room` (the
backwards-compatible default) or `invited` (only the creator, room owner, administrators, and explicitly
granted accounts). A private-room membership by itself does not grant access to an invited-only stream.
Creators manage their stream from the on-air studio; viewers can choose which permitted streams to receive.
Hami Live signs each issued token with the permitted publisher IDs, rechecks current grants at its media
proxy, and cuts off subscriptions that included a revoked publisher. The event feed then refreshes the
viewer's selection; when one PeerConnection carried multiple publishers, it reconnects with only the
remaining allowed streams. Hami Media enforces the signed list before it allocates a viewer PeerConnection
and filters member discovery. One viewer connection can carry selected tracks from multiple publishers;
it does not subscribe to the whole room by default. A production-path Chromium E2E test uses two real
publishers and separate viewer accounts to verify selective audio/video, switching, and revocation on one
host. The app currently caps the stage at ten publishers. This local integration capability does not
establish public network delivery or the 19,000-participant capacity target.

**Requests.** The page talks only to its own origin: `/api/…` for the application, and `/media/<server>/…`,
which passes on the few media requests that the browser SDK needs. For each of them the server checks the
session, the room, the publisher audience and the seat on the stage again, so a media token alone opens
nothing. The video itself goes directly between the browser and the media server (UDP), or through a TURN
relay.

## Settings

[demo-server/.env.example](demo-server/.env.example) lists all settings. The important ones:

| Setting | Meaning |
|---|---|
| `HAMI_LIVE_PUBLIC_URL` | The public `https://` address. Required as soon as other devices use the server. |
| `HAMI_LIVE_DATABASE_PATH` | The SQLite file. If it is missing, the server does not start; create it once with `init`. |
| `HAMI_LIVE_TRUSTED_PROXIES` | Reverse proxies that report the visitor's address. With a public address: this computer. |
| `HAMI_MEDIA_PUBLIC_URL`, `HAMI_ADMIN_KEY`, `HAMI_MEDIA_BINARY`, `HAMI_SFU_HMAC_KEY_FILE` | How to reach the media server, its admin key, and its program and key for signing media tokens. |

Keys stay on the server. The page and the Android app contain none.

## Commands for operators

They work while the server runs, with the same settings as the server:

```bash
node --env-file=.env demo-server/server.mjs backup /safe/place/live.sqlite
```

Without `HAMI_LIVE_DATABASE_PATH`, as after `npm run dev`, they use `.data/hami-live.sqlite`.

| Command | Effect |
|---|---|
| `init` | creates a new, empty database |
| `backup <file>` | writes a complete copy |
| `reset-password <user name>` | sets a new random password and signs the person out everywhere |
| `grant-admin <user name>`, `revoke-admin <user name>` | who may see reports and suspend accounts |
| `delete-account <user name>` | deletes the person, the rooms and the messages |

`GET /api/ready` reports application dependency readiness and the failing parts (`database`, `media`,
`relay`). A 200 means those checks passed; it does **not** mean public WebRTC works. The response also
includes `publicMediaReady: false` and `mediaTransportStatus`; the endpoint has no cross-network evidence
ingestion and never promotes public delivery from configuration alone. Use `GET /api/health` to inspect
the current transport configuration.

An administrator can open **You → Reports and broadcasts → Release verification** in the browser or the
Android app. Each row shows its requirement ID, component, status, verification time, evidence,
environment, reason and next action. The database-read and SFU-control rows execute live checks; their
environment identifies the application server only. Other release gates remain **NOT VERIFIED** with no
claimed environment until deployment-specific evidence can be attached;
the screen does not turn past test results or configuration into a release pass. The control check verifies
the admin room list and a signed-token members request, not room creation or audio/video delivery. The
verification API uses the existing administrator session and never returns credentials.

## Storage

One SQLite file, one server process. A second server on the same file refuses to start. Messages are deleted
after 30 days, resolved reports after 180 days, and guests who wrote nothing two days after their last visit. Passwords are stored
as scrypt hashes, sessions as SHA-256 hashes. A new version upgrades the file by itself and first writes a
copy next to it (`….before-version-N`).

If the setting points to a JSON file of the first version, its accounts, rooms and co-hosts are copied into
a new SQLite file next to it. The JSON file stays unchanged.

## Android app

You need JDK 17 or newer and the Android SDK (platform 36). The server's address is part of the app:

```bash
./gradlew :app:assembleDebug -PhamiLiveApiOrigin=https://live.example.com
```

For a server on your own computer, use `-PhamiLiveApiOrigin=http://localhost:18090` and run
`adb reverse tcp:18090 tcp:18090`. In the emulator, live video then also needs a media server that the
emulator can reach.

**Release.** Create one signing key, keep it safe, and never put it into the repository: without it, nobody
can install an update.

```bash
HAMI_LIVE_KEYSTORE=/safe/place/hami-live.jks HAMI_LIVE_KEYSTORE_PASSWORD=… HAMI_LIVE_KEY_ALIAS=… HAMI_LIVE_KEY_PASSWORD=… HAMI_LIVE_VERSION_CODE=11 ./gradlew :app:assembleRelease -PhamiLiveApiOrigin=https://live.example.com
```

- A release build fails without an `https://` address. Without a signing key it produces an unsigned file.
- `HAMI_LIVE_VERSION_CODE` must rise with every release.
- The same source and key give the same file, byte for byte.
- To open links to rooms in the app, give the server the certificate's fingerprint
  (`HAMI_LIVE_ANDROID_CERT_SHA256`, from `keytool -list -v -keystore …`).

## Tests

| Command | What it tests |
|---|---|
| `npm run check` | That the parts agree, the server's rules, and the page's connection logic. Needs only Node.js. |
| `npm run test:e2e` | Thirteen journeys with Chromium, a simulated camera and the real media server: watching, chat, stage, independent publisher audiences, processed canvas video, private rooms, removal, two devices, and restarts of both servers. Needs Go or `HAMI_MEDIA_BINARY`, and Chromium from Playwright's cache or `HAMI_E2E_CHROME`. |
| `./gradlew :app:assembleDebug` | Builds the Android app; needs JDK 17 or newer and Android SDK platform 36. |
| `./gradlew :app:testDebugUnitTest` | Runs Android unit tests. There are currently no Android unit-test sources, so Gradle reports `NO-SOURCE`. |

The files with names like `…-20261215.md` and `TASK-ANCHOR.md` are records of the first version from
December 2026. They do not describe the present state.
