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

**Requests.** The page talks only to its own origin: `/api/…` for the application, and `/media/<server>/…`,
which passes on the few media requests that the browser SDK needs. For each of them the server checks the
session, the room and the seat on the stage again, so a media token alone opens nothing. The video itself
goes directly between the browser and the media server (UDP), or through a TURN relay.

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

`GET /api/ready` answers with an error status and the failing part (`database`, `media`, `relay`) as long as
people cannot use the service. Use it for monitoring. `GET /api/health` describes the configuration.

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
| `npm run test:e2e` | Ten journeys with Chromium, a simulated camera and the real media server: watching, chat, stage, private rooms, removal, two devices, restarts of both servers. Needs Go or `HAMI_MEDIA_BINARY`, and Chromium from Playwright's cache or `HAMI_E2E_CHROME`. |

The files with names like `…-20261215.md` and `TASK-ANCHOR.md` are records of the first version from
December 2026. They do not describe the present state.
