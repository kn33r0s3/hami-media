# Task anchor — Hami Live Android Hami-media client

- **Track:** T06 — Developer SDK, integration and importability (position 7/11).
- **Scope:** Android WebView vessel integrating the existing browser SDK, publish/subscribe discovery, per-subscription cleanup, token handling, reconnection, and deployment contract.
- **Existing owners:** `sdk/web/hami.js` (`HamiClient`), `sdk/web/index.mjs`, `sdk/web/index.d.ts`, `serve.go` (`/publisher`, `/viewer`, `/viewer/leave` and room APIs), and the Pion SFU router. Gradle packages the root `sdk/web/hami.js` directly; no SDK fork is maintained.
- **Classification:** HamiClient publishing, multi-track subscription, room events, chat and cleanup already exist. The Android WebView vessel is new. Physical-device behavior remains unverified; this is not a native Kotlin SDK.
- **Acceptance:** build APK; install on device; publish camera and microphone through HamiClient to an actual Hami `serve`; subscribe from a second device/network to decoded audio and video; verify room discovery, chat, mute, reconnect and leave; record Android/WebView versions and ICE/TURN path. Public/mobile field testing remains subject to approval 7.9.
- **Boundary:** all new application files stay under `examples/android/hami-live/` plus source-manifest entries. Do not change Go media transport, room ownership, signaling, token roles or existing browser SDK for this demo.
