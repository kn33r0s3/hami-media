# Hami Live — Android client of Hami Media

Hami Live is an Android application shell around the repository's existing **Hami Media browser SDK package**. It is not another media server, WebRTC stack, signaling implementation, or SFU. The interface is portrait-first (9:16) for vertical live video.

## Package boundary

The app's JavaScript entrypoint imports `hami-media-client` from the root npm package:

```js
import HamiClient from 'hami-media-client';
```

The Android build resolves that package from the repository root using the local npm dependency `file:../../..`, then bundles the package entrypoint into generated WebView assets. It does not copy or maintain a fork of `sdk/web/hami.js`. The generated bundle lives under `app/build/` and is not committed.

External applications can install the same package from the public repository with an immutable commit pin:

```sh
npm install github:kn33r0s3/hami-media#<commit-sha>
```

The package exposes CommonJS, ESM and TypeScript entrypoints. Repository CI validates the packed npm artifact from a clean consumer project; the Android sample uses a local file dependency only to ensure it builds against the exact checkout being tested.

All media operations use the package's `HamiClient` and the deployed Hami Media SFU:

- Publisher media uses `HamiClient.publish()`.
- Room presence and publisher discovery use `getMembers()` and `connectEvents()`.
- Viewer subscriptions discover actual publisher audio/video track IDs and use `subscribeTracks()`.
- Mute, chat, reconnect and session cleanup use the existing SDK methods.
- Camera/microphone permissions are requested by Android only when a publisher starts capture. A viewer does not need capture permissions.

No LiveKit, Agora, Twilio, custom RTCPeerConnection, alternate SFU, or embedded Hami server is included.

## What Hami provides — and what the embedding app provides

Hami Media provides the media service, WebRTC signaling/media lifecycle, room-scoped media authorization and the browser client SDK. The deployed `hami-media -mode serve` server remains a separate process; the npm browser package is not a copy of that server and is not a native Kotlin SDK.

The embedding app owns account creation, sign-in, persistent user identity, application room policy and its trusted token-issuer backend. Hami Live can use either:
1. A short-lived Hami publish/subscribe token pasted into the demo; or
2. An existing app session token plus an app-owned HTTPS token endpoint.

The optional token endpoint contract used by this sample is:

```http
POST /api/hami-token
Authorization: Bearer <application-session-token>
Content-Type: application/json

{
  "room": "demo",
  "subject": "app-user-id",
  "role": "publish",
  "reason": "initial"
}
```

Return `200 application/json` with `{"token":"<short-lived Hami token>"}`. For SDK refresh calls, `reason` is `expired` or `unauthorized`; publisher authorization may use the Hami role claim `publish|subscribe`. The backend must authenticate the application session, derive or validate the subject from that session, authorize the requested room/role, and sign the Hami token with the server-side HMAC key. Do not trust a client-supplied subject by itself. Because the WebView document uses the Hami server origin, a separate app token endpoint must explicitly allow that origin through CORS for `POST`, `Authorization`, and `Content-Type`. The app session token is held in memory only and is cleared on leave.

This sample does not create its own account database or pretend that a Hami media token is a user login. Connect your real app authentication before production use.

## Build

Requirements:

- JDK 17 or newer.
- Android SDK Platform 36 and Build Tools 36.0.0.
- Android Gradle Plugin 9.5.0 and Gradle 9.9.4 or newer.
- Node.js 18 or newer and npm.

Open `examples/android/hami-live` in Android Studio, or run from that directory:

```sh
gradle --no-daemon assembleDebug
```

The Gradle build verifies the page JavaScript, installs the local `hami-media-client` package, bundles the package entrypoint with esbuild, and packages that generated bundle into the APK. Output:

```
app/build/outputs/apk/debug/app-debug.apk
```

The repository currently includes Gradle distribution properties but not the wrapper JAR/launcher scripts; use Android Studio's Gradle integration or an installed Gradle 9.9.4+.

## Run a real session

1. Deploy the Hami Media server using `hami-media -mode serve` behind trusted HTTPS.
2. Configure public ICE addressing and the Hami UDP media port range. Configure TURN for restrictive client networks.
3. Connect your application's existing sign-in/token endpoint, or use a short-lived Hami token for the demo.
4. Enter the Hami HTTPS origin, room, participant ID and display name.
5. Tap **Go Live**, grant Android camera/microphone permission when prompted, and start publishing.
6. On a second device, join the same server and room with a distinct participant ID, then tap **Watch Live** and select the publisher.
7. Verify real decoded audio/video, chat, mute, reconnection and leave. A health endpoint or HTTPS-only tunnel is not proof that UDP media is reachable.

## Verification limits

This is an Android WebView client of the Hami browser JavaScript SDK, not a native Kotlin WebRTC SDK. No APK, emulator, or physical-device media test is claimed until the Android CI build and real-device run complete. Physical-device camera, microphone, audio route, WebView version and separate-network ICE/TURN behavior still need field validation; public/mobile testing is subject to approval 7.9.
