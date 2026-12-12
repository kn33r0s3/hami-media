# Hami Live — Android Hami-media client

Hami Live is an Android vessel for the existing Hami-media platform, not a standalone streaming implementation. It does not ship another media server, signaling protocol, WebRTC engine, or cloned streamer/viewer page.

## Hami-media integration

The Android UI runs the repository's **actual `HamiClient` SDK**. Gradle copies `sdk/web/hami.js` from the repository root into generated app assets before packaging; there is no maintained SDK fork.

The app uses the existing SDK and Go/Pion SFU for all media operations:

- Camera and microphone capture through WebView media APIs after Android runtime permission.
- Publishing through `HamiClient.publish()` and Hami's `/publisher` path.
- Room membership and presence through `getMembers()` and `connectEvents()`.
- Publisher track discovery followed by `subscribeTracks()` for both audio and video through `/viewer`.
- Existing SDK `autoReconnect`, `muteAudio()`, `muteVideo()`, `sendChat()` and `leave()` APIs.
- Local capture tracks are stopped when leaving.

No LiveKit, Agora, Twilio, alternate SFU or custom WebRTC peer is included.

## Build

Requirements: Android Studio compatible with Android Gradle Plugin 9.5.0, JDK 17, Android SDK Platform 36 and Build Tools 36.0.0, Gradle 9.6 or newer (wrapper properties pin 9.9.4).

Open `examples/android/hami-live` as an Android Studio project. It is intentionally nested inside the repository so its build can consume `../../../sdk/web/hami.js`. Build the `app` debug variant; output is `app/build/outputs/apk/debug/app-debug.apk`.

The wrapper distribution properties are included, but the wrapper JAR and launcher scripts are not. Use Android Studio Gradle integration or a locally installed Gradle 9.9.4+.

## Run a real session

1. Deploy `hami-media -mode serve` behind a trusted HTTPS reverse proxy.
2. Configure publicly reachable ICE addressing and route the configured UDP range; configure TURN for restrictive networks as required.
3. Use a trusted application backend to authenticate the person and issue short-lived room/subject/role-scoped Hami tokens. Never put HMAC/admin keys in the APK.
4. Enter the Hami HTTPS origin, room, participant ID and display name.
5. Tap **Go Live**, paste a publish token and grant camera/microphone access.
6. On another device, enter the same server/room, use a distinct viewer participant ID, tap **Watch Live**, paste a subscribe token, and select the publisher. The app discovers the real audio/video track IDs and subscribes using HamiClient.
7. Use mute/chat and stop or leave to release Hami sessions and local capture.

Tokens remain in memory only; the sample does not implement product login or a production token issuer. Those belong to the embedding app backend.

## Limits and evidence

This is an Android WebView client of Hami's browser JavaScript SDK, not a native Kotlin WebRTC SDK. Real-device verification is still required for WebView permissions, camera/mic selection, encoding, lifecycle, audio routing and vendor behavior. The first demo is foreground-only. A health check or HTTPS-only tunnel is not proof of WebRTC media connectivity; test a publisher and viewer on separate devices/networks and verify decoded audio/video over ICE/TURN.

No APK build, emulator test or physical-device media test is claimed for this source change.

See `TASK-ANCHOR.md` for T06 scope and acceptance evidence.
